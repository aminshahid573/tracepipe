package store

import (
	"slices"
	"time"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

const (
	// MinSlowTraces is the minimum number of completed traces required before
	// rolling p95 slow-trace flagging activates (per docs/spec.md).
	MinSlowTraces = 20

	// DefaultSlowWindow is the default number of recent completed traces kept
	// in the rolling p95 window.
	DefaultSlowWindow = 1000

	// DefaultSlowPendingCap bounds the number of incomplete (pending) trace IDs
	// retained simultaneously so floods of unique single-line trace IDs cannot
	// grow memory without bound.
	DefaultSlowPendingCap = 2048
)

// SlowStats is a point-in-time snapshot of the rolling trace latency p95.
// Ready is true only once at least MinSlowTraces completed traces are in the
// rolling window.
type SlowStats struct {
	CompletedTraces int
	P95             time.Duration
	Ready           bool
}

// IsSlow reports whether a completed trace duration strictly exceeds the
// rolling p95 threshold. Always returns false when Ready is false or d < 0.
func (s SlowStats) IsSlow(d time.Duration) bool {
	return s.Ready && d >= 0 && d > s.P95
}

type traceTiming struct {
	hasTiming   bool
	minStart    time.Time
	maxEnd      time.Time
	timedCount  int
	hasDuration bool
	maxDuration time.Duration
}

func (tt *traceTiming) addEntry(e parser.Entry) {
	dur := time.Duration(0)
	if e.HasDuration {
		dur = e.Duration
		if dur < 0 {
			dur = 0
		}
		if !tt.hasDuration || dur > tt.maxDuration {
			tt.maxDuration = dur
		}
		tt.hasDuration = true
	}

	var start, end time.Time
	hasTiming := false
	switch {
	case e.HasStartTime:
		start = e.StartTime
		if e.HasDuration {
			end = start.Add(dur)
		} else {
			end = start
		}
		hasTiming = true
	case e.HasTime:
		if e.HasDuration {
			end = e.Time
			start = e.Time.Add(-dur)
		} else {
			start = e.Time
			end = e.Time
		}
		hasTiming = true
	}

	if hasTiming {
		if !tt.hasTiming {
			tt.minStart = start
			tt.maxEnd = end
			tt.hasTiming = true
		} else {
			if start.Before(tt.minStart) {
				tt.minStart = start
			}
			if end.After(tt.maxEnd) {
				tt.maxEnd = end
			}
		}
		tt.timedCount++
	}
}

func (tt traceTiming) completed() bool {
	return tt.hasDuration || tt.timedCount >= 2
}

func (tt traceTiming) duration() (time.Duration, bool) {
	if !tt.completed() {
		return 0, false
	}
	if tt.hasTiming {
		d := tt.maxEnd.Sub(tt.minStart)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return tt.maxDuration, true
}

// TraceDuration computes a trace's canonical duration from entries using the
// spec timing rules (StartTime / Time +/- Duration). Returns (duration, true)
// when entries form a measurable trace (at least one entry with HasDuration, or
// at least two timestamped entries), and (0, false) otherwise.
func TraceDuration(entries []StoredEntry) (time.Duration, bool) {
	if len(entries) == 0 {
		return 0, false
	}
	var tt traceTiming
	for i := range entries {
		tt.addEntry(entries[i].Entry)
	}
	return tt.duration()
}

type completedTraceSlot struct {
	traceID  string
	timing   traceTiming
	duration time.Duration
}

type pendingTraceNode struct {
	traceID string
	timing  traceTiming
	prev    *pendingTraceNode
	next    *pendingTraceNode
}

// SlowTracker maintains a bounded rolling window of completed trace durations
// to compute the rolling p95 latency threshold.
//
// Completion and duration rules:
//   - Entries with an empty TraceID are ignored.
//   - Per-entry timing follows docs/spec.md: StartTime + Duration (when
//     StartTime exists), Time - Duration .. Time (when Time and Duration
//     exist), point marker at Time/StartTime (when no Duration), or untimed
//     Duration (when only Duration exists). Negative durations are clamped to 0.
//   - A trace becomes completed once it has at least one entry with
//     HasDuration or at least two timestamped entries. While incomplete (e.g. a
//     single point-marker line), it is held in a bounded FIFO pending map
//     capped at pendingCap.
//   - Under floods of unique incomplete trace IDs, once the pending map reaches
//     pendingCap, the oldest pending trace is evicted in O(1) before inserting
//     the new trace so memory stays strictly bounded.
//   - Once completed, a trace enters the circular rolling window (capacity
//     windowSize, >= MinSlowTraces), evicting the oldest completed trace when
//     full. Subsequent spans for an already-completed trace still in the window
//     update its bounds and duration in place without creating duplicates.
//
// SlowTracker is not safe for concurrent use on its own; callers should hold a
// write lock around Record/Clear and may call Snapshot under a read lock
// because Snapshot is strictly read-only.
type SlowTracker struct {
	windowSize int
	pendingCap int

	completed     []completedTraceSlot
	completedHead int // index of oldest slot when count == windowSize
	completedCnt  int
	completedIdx  map[string]int

	pending     map[string]*pendingTraceNode
	pendingHead *pendingTraceNode // oldest pending trace
	pendingTail *pendingTraceNode // newest pending trace
}

// NewSlowTracker constructs a SlowTracker retaining at most windowSize
// completed traces and at most pendingCap incomplete traces. Non-positive
// arguments use DefaultSlowWindow / DefaultSlowPendingCap; windowSize is
// floored at MinSlowTraces.
func NewSlowTracker(windowSize, pendingCap int) *SlowTracker {
	if windowSize <= 0 {
		windowSize = DefaultSlowWindow
	}
	if windowSize < MinSlowTraces {
		windowSize = MinSlowTraces
	}
	if pendingCap <= 0 {
		pendingCap = DefaultSlowPendingCap
	}
	return &SlowTracker{
		windowSize:   windowSize,
		pendingCap:   pendingCap,
		completed:    make([]completedTraceSlot, windowSize),
		completedIdx: make(map[string]int),
		pending:      make(map[string]*pendingTraceNode),
	}
}

// Record updates per-trace timing state for entry in O(1) time without sorting.
func (t *SlowTracker) Record(entry parser.Entry) {
	if t == nil || entry.TraceID == "" {
		return
	}
	id := entry.TraceID

	// Fast path: trace already completed and present in the rolling window.
	if slotIdx, ok := t.completedIdx[id]; ok {
		slot := &t.completed[slotIdx]
		slot.timing.addEntry(entry)
		if dur, ok := slot.timing.duration(); ok {
			slot.duration = dur
		}
		return
	}

	// Trace is currently pending completion.
	if node, ok := t.pending[id]; ok {
		node.timing.addEntry(entry)
		if dur, done := node.timing.duration(); done {
			t.removePending(node)
			t.insertCompleted(id, node.timing, dur)
		}
		return
	}

	// Brand-new trace ID.
	var tt traceTiming
	tt.addEntry(entry)
	if dur, done := tt.duration(); done {
		t.insertCompleted(id, tt, dur)
		return
	}

	t.insertPending(id, tt)
}

func (t *SlowTracker) insertCompleted(id string, tt traceTiming, dur time.Duration) {
	var slotIdx int
	if t.completedCnt < t.windowSize {
		slotIdx = (t.completedHead + t.completedCnt) % t.windowSize
		t.completedCnt++
	} else {
		// Evict oldest completed trace at completedHead.
		slotIdx = t.completedHead
		oldID := t.completed[slotIdx].traceID
		if oldID != "" {
			delete(t.completedIdx, oldID)
		}
		t.completedHead = (t.completedHead + 1) % t.windowSize
	}
	t.completed[slotIdx] = completedTraceSlot{
		traceID:  id,
		timing:   tt,
		duration: dur,
	}
	t.completedIdx[id] = slotIdx
}

func (t *SlowTracker) insertPending(id string, tt traceTiming) {
	if len(t.pending) >= t.pendingCap && t.pendingHead != nil {
		t.removePending(t.pendingHead)
	}
	node := &pendingTraceNode{
		traceID: id,
		timing:  tt,
		prev:    t.pendingTail,
	}
	if t.pendingTail != nil {
		t.pendingTail.next = node
	} else {
		t.pendingHead = node
	}
	t.pendingTail = node
	t.pending[id] = node
}

func (t *SlowTracker) removePending(node *pendingTraceNode) {
	if node == nil {
		return
	}
	delete(t.pending, node.traceID)
	if node.prev != nil {
		node.prev.next = node.next
	} else {
		t.pendingHead = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else {
		t.pendingTail = node.prev
	}
	node.prev = nil
	node.next = nil
}

// PercentileDuration returns the pct-th percentile (0..100) from a
// non-decreasing slice of durations using exact nearest-rank indexing:
// idx = ceil(pct/100 * n) - 1 = (pct*n + 99)/100 - 1.
// Returns 0 if sorted is empty.
func PercentileDuration(sorted []time.Duration, pct int) time.Duration {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if pct <= 0 {
		return sorted[0]
	}
	if pct >= 100 {
		return sorted[n-1]
	}
	rankIdx := (pct*n+99)/100 - 1
	if rankIdx < 0 {
		rankIdx = 0
	}
	if rankIdx >= n {
		rankIdx = n - 1
	}
	return sorted[rankIdx]
}

// Snapshot returns a read-only SlowStats snapshot over the current rolling
// window of completed traces. Safe to call under an RLock.
//
// When CompletedTraces >= MinSlowTraces, P95 is computed using
// PercentileDuration (exact nearest-rank indexing).
func (t *SlowTracker) Snapshot() SlowStats {
	if t == nil || t.completedCnt == 0 {
		return SlowStats{}
	}
	n := t.completedCnt
	if n < MinSlowTraces {
		return SlowStats{
			CompletedTraces: n,
			Ready:           false,
		}
	}

	durs := make([]time.Duration, n)
	for i := 0; i < n; i++ {
		idx := (t.completedHead + i) % t.windowSize
		durs[i] = t.completed[idx].duration
	}
	slices.Sort(durs)

	return SlowStats{
		CompletedTraces: n,
		P95:             PercentileDuration(durs, 95),
		Ready:           true,
	}
}

// CompletedCount returns the number of completed traces currently in the
// rolling window.
func (t *SlowTracker) CompletedCount() int {
	if t == nil {
		return 0
	}
	return t.completedCnt
}

// PendingCount returns the number of incomplete traces currently tracked in
// the bounded pending map.
func (t *SlowTracker) PendingCount() int {
	if t == nil {
		return 0
	}
	return len(t.pending)
}

// WindowSize returns the configured completed-trace rolling window capacity.
func (t *SlowTracker) WindowSize() int {
	if t == nil {
		return 0
	}
	return t.windowSize
}

// PendingCap returns the configured cap on simultaneously tracked pending
// traces.
func (t *SlowTracker) PendingCap() int {
	if t == nil {
		return 0
	}
	return t.pendingCap
}

// Clear resets all completed and pending trace tracking state and releases map
// backing memory.
func (t *SlowTracker) Clear() {
	if t == nil {
		return
	}
	clear(t.completed)
	t.completedHead = 0
	t.completedCnt = 0
	t.completedIdx = make(map[string]int)
	t.pending = make(map[string]*pendingTraceNode)
	t.pendingHead = nil
	t.pendingTail = nil
}
