package trace

import (
	"time"

	"github.com/aminshahid573/tracepipe/internal/store"
)

// Span is a single node in a reconstructed trace tree.
type Span struct {
	// Entry is the underlying stored log entry, preserving Seq for stable
	// correlation back to the store and JSON inspector.
	Entry store.StoredEntry

	// SpanID and ParentSpanID mirror Entry.Entry.SpanID and ParentSpanID.
	SpanID       string
	ParentSpanID string

	// Resolved timing computed according to docs/spec.md timing rules.
	Start     time.Time
	End       time.Time
	Duration  time.Duration
	Offset    time.Duration // Start - Trace.Start (0 when !HasTiming)
	SelfTime  time.Duration // Duration minus clamped union of direct timed children (never negative)
	HasTiming bool          // true when Start (and End) could be resolved
	IsPoint   bool          // true when the entry has no duration field

	// Tree structure.
	Parent   *Span
	Children []*Span
	Depth    int

	// Derived flags.
	IsError     bool // Entry.Entry.Level == parser.LevelError
	Critical    bool // selected by the critical-path heuristic
	Orphan      bool // non-empty ParentSpanID was not found in this trace
	DuplicateID bool // shares SpanID with an earlier canonical span in this trace
	CycleBroken bool // parent link was broken to eliminate a cycle

	inputIdx int
	flatIdx  int
}

// Trace is the reconstructed span tree, timeline bounds, and critical path for
// a single correlation ID. All derived fields are computed once by Build so
// callers (such as the waterfall view) never recompute domain logic in View().
type Trace struct {
	ID string

	// Roots holds top-level spans (true roots, orphans, and cycle-broken roots)
	// in canonical order.
	Roots []*Span

	// Spans holds every span in pre-order traversal order (parent before
	// children, siblings in canonical order).
	Spans []*Span

	// CriticalPath holds the spans marked Critical in pre-order traversal order.
	CriticalPath []*Span

	// Timeline bounds across all timed spans in the trace.
	Start       time.Time
	End         time.Time
	Duration    time.Duration
	HasTimeline bool

	// Summary counts.
	ServiceCount int
	ErrorCount   int

	// Structural diagnostics used for missing-field fallbacks and anomaly notes.
	HasSpanIDs       bool // at least one span has a non-empty SpanID
	HasParentLinks   bool // at least one span attached to a parent in the tree
	HasDurations     bool // at least one span has an explicit duration field
	OrphanCount      int
	DuplicateIDCount int
	CycleBreakCount  int

	// Slow-trace flag derived from rolling p95 latency (active once at least
	// store.MinSlowTraces completed traces have been observed).
	Slow            bool
	SlowP95         time.Duration
	SlowSampleCount int
}

// SpanCount returns the total number of spans in t (0 if t is nil).
func (t *Trace) SpanCount() int {
	if t == nil {
		return 0
	}
	return len(t.Spans)
}

// EffectiveDuration returns the trace's measurable duration using the same
// completion rule as store.SlowTracker: either a resolved timeline spanning at
// least one explicit duration or at least two timed spans, or the maximum
// explicit span duration when timestamps are absent.
func (t *Trace) EffectiveDuration() (time.Duration, bool) {
	if t == nil || len(t.Spans) == 0 {
		return 0, false
	}
	if t.HasTimeline {
		if t.HasDurations {
			return t.Duration, true
		}
		timed := 0
		for _, s := range t.Spans {
			if s.HasTiming {
				timed++
				if timed >= 2 {
					return t.Duration, true
				}
			}
		}
		return 0, false
	}
	if !t.HasDurations {
		return 0, false
	}
	var maxDur time.Duration
	for _, s := range t.Spans {
		if !s.IsPoint && s.Duration > maxDur {
			maxDur = s.Duration
		}
	}
	return maxDur, true
}

// ApplySlow evaluates t against stats and caches Slow, SlowP95, and
// SlowSampleCount on t so callers never recompute slow detection in View().
func (t *Trace) ApplySlow(stats store.SlowStats) {
	if t == nil {
		return
	}
	t.Slow = false
	t.SlowP95 = stats.P95
	t.SlowSampleCount = stats.CompletedTraces
	if !stats.Ready {
		return
	}
	if dur, ok := t.EffectiveDuration(); ok && stats.IsSlow(dur) {
		t.Slow = true
	}
}
