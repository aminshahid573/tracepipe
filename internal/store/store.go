package store

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

const (
	// DefaultQueueCapacity is the default bounded channel capacity for IngestQueue.
	DefaultQueueCapacity = 4096

	// DefaultBatchSize is the default maximum number of entries drained into a
	// single Store.AppendBatch call.
	DefaultBatchSize = 256
)

var (
	// ErrNilStore is returned when NewIngestQueue is called with a nil *Store.
	ErrNilStore = errors.New("store: nil store")

	// ErrClosed is returned when Submit is called on a closed or nil IngestQueue.
	ErrClosed = errors.New("store: queue closed")
)

// Config configures a Store.
type Config struct {
	// MaxEntries bounds the number of live entries retained in the ring buffer.
	// Values <= 0 default to DefaultMaxEntries (100,000).
	MaxEntries int

	// MaxBytes bounds the estimated heap bytes retained in the ring buffer.
	// Values <= 0 default to DefaultMaxBytes (128 MiB).
	MaxBytes int64

	// Now returns the current wall-clock time used for 60-second sparkline
	// ingestion bucketing. When nil, time.Now is used.
	Now func() time.Time
}

// Stats is a point-in-time snapshot of Store state and eviction/drop counters.
type Stats struct {
	TotalIngested  uint64
	LiveEntries    int
	LiveBytes      int64
	EvictedByCount uint64
	EvictedByBytes uint64
	Dropped        uint64
	OldestSeq      uint64
	NewestSeq      uint64
	ActiveTraces   int
}

// Store is a thread-safe log store pairing a bounded RingBuffer with an
// eviction-safe CorrelationIndex and a coalescing change notification channel.
type Store struct {
	mu             sync.RWMutex
	ring           *RingBuffer
	index          *CorrelationIndex
	services       *ServiceIndex
	errors         *ErrorIndex
	sparkline      *SparklineSampler
	slow           *SlowTracker
	nowFn          func() time.Time
	totalIngested  uint64
	evictedByCount uint64
	evictedByBytes uint64
	dropped        atomic.Uint64
	notifyCh       chan struct{}
}

// New creates a Store configured with cfg.
func New(cfg Config) *Store {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Store{
		ring:      NewRingBuffer(cfg.MaxEntries, cfg.MaxBytes),
		index:     NewCorrelationIndex(),
		services:  NewServiceIndex(),
		errors:    NewErrorIndex(),
		sparkline: NewSparklineSampler(),
		slow:      NewSlowTracker(DefaultSlowWindow, DefaultSlowPendingCap),
		nowFn:     nowFn,
		notifyCh:  make(chan struct{}, 1),
	}
}

// Append stores a single entry, updates the correlation index atomically on
// push and any resulting evictions, and signals Notify().
//
// Oversized single entry behavior follows RingBuffer.Push: if entry exceeds
// MaxBytes on its own, all prior live entries are evicted (incrementing
// EvictedByBytes for each) and the entry is kept as the sole live entry until
// the next append evicts it.
func (s *Store) Append(entry parser.Entry) StoredEntry {
	now := s.nowFn()
	s.mu.Lock()
	stored := s.appendLocked(entry, now)
	s.mu.Unlock()
	s.signal()
	return stored
}

// AppendBatch stores all entries in order under a single write lock, updating
// the correlation index atomically on each push and eviction, and signals
// Notify() once if entries is non-empty. Returns the first and last assigned
// Seq (or 0, 0 if entries is empty).
func (s *Store) AppendBatch(entries []parser.Entry) (firstSeq, lastSeq uint64) {
	if len(entries) == 0 {
		return 0, 0
	}
	now := s.nowFn()
	s.mu.Lock()
	for i := range entries {
		stored := s.appendLocked(entries[i], now)
		if i == 0 {
			firstSeq = stored.Seq
		}
		lastSeq = stored.Seq
	}
	s.mu.Unlock()
	s.signal()
	return firstSeq, lastSeq
}

func (s *Store) appendLocked(entry parser.Entry, now time.Time) StoredEntry {
	stored := s.ring.PushAt(entry, now, func(ev Eviction) {
		switch ev.Reason {
		case EvictByCount:
			s.evictedByCount++
		case EvictByBytes:
			s.evictedByBytes++
		}
		s.index.Remove(ev.Entry.Entry.TraceID, ev.Entry.Seq)
		s.services.Remove(ev.Entry.Entry.Service, ev.Entry.Entry.Level)
		if ev.Entry.Entry.Level == parser.LevelError {
			s.errors.Remove(ev.Entry.Seq)
		}
	})
	s.totalIngested++
	s.index.Add(stored.Entry.TraceID, stored.Seq)
	s.services.Add(stored.Entry.Service, stored.Entry.Level)
	isErr := stored.Entry.Level == parser.LevelError
	if isErr {
		s.errors.Add(stored.Seq)
	}
	s.sparkline.Record(now, isErr)
	s.slow.Record(stored.Entry)
	return stored
}

// RecordDropped adds n to the store's dropped-entry counter (used by overflow
// shedding policies) without taking the store lock, and signals Notify().
func (s *Store) RecordDropped(n uint64) {
	if n == 0 {
		return
	}
	s.dropped.Add(n)
	s.signal()
}

// Notify returns a 1-buffered coalescing channel that receives a signal when
// entries are appended, dropped, or reset. Consumers can wake on this channel
// without being flooded by per-line messages.
func (s *Store) Notify() <-chan struct{} {
	return s.notifyCh
}

func (s *Store) signal() {
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

// Len returns the number of currently live entries.
func (s *Store) Len() int {
	s.mu.RLock()
	n := s.ring.Len()
	s.mu.RUnlock()
	return n
}

// Stats returns a consistent point-in-time snapshot of store metrics.
func (s *Store) Stats() Stats {
	s.mu.RLock()
	st := Stats{
		TotalIngested:  s.totalIngested,
		LiveEntries:    s.ring.Len(),
		LiveBytes:      s.ring.Bytes(),
		EvictedByCount: s.evictedByCount,
		EvictedByBytes: s.evictedByBytes,
		Dropped:        s.dropped.Load(),
		OldestSeq:      s.ring.OldestSeq(),
		NewestSeq:      s.ring.NewestSeq(),
		ActiveTraces:   s.index.TraceCount(),
	}
	s.mu.RUnlock()
	return st
}

// Get returns the live entry with sequence ID seq, or (StoredEntry{}, false)
// if it has been evicted or has not been issued.
func (s *Store) Get(seq uint64) (StoredEntry, bool) {
	s.mu.RLock()
	e, ok := s.ring.Get(seq)
	s.mu.RUnlock()
	return e, ok
}

// At returns the live entry at logical index (0 = oldest, Len()-1 = newest).
func (s *Store) At(index int) (StoredEntry, bool) {
	s.mu.RLock()
	e, ok := s.ring.At(index)
	s.mu.RUnlock()
	return e, ok
}

// Slice returns a copy of live entries in logical range [start, end).
func (s *Store) Slice(start, end int) []StoredEntry {
	s.mu.RLock()
	out := s.ring.Slice(start, end)
	s.mu.RUnlock()
	return out
}

// SnapshotWindow atomically captures a consistent Stats snapshot and copies
// the logical range [start, end) computed by bounds(stats) under the same
// store read lock, preventing skew between Stats and the returned entries
// under concurrent appends and evictions.
//
// If bounds is nil, only Stats is returned with a nil slice.
//
// Concurrency contract: bounds executes while the store's read lock is held.
// Callers must keep bounds fast and pure, and must not block or call methods
// on the same Store (which can deadlock if a writer is waiting on the lock).
func (s *Store) SnapshotWindow(bounds func(Stats) (start, end int)) (Stats, []StoredEntry) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st := Stats{
		TotalIngested:  s.totalIngested,
		LiveEntries:    s.ring.Len(),
		LiveBytes:      s.ring.Bytes(),
		EvictedByCount: s.evictedByCount,
		EvictedByBytes: s.evictedByBytes,
		Dropped:        s.dropped.Load(),
		OldestSeq:      s.ring.OldestSeq(),
		NewestSeq:      s.ring.NewestSeq(),
		ActiveTraces:   s.index.TraceCount(),
	}
	if bounds == nil {
		return st, nil
	}
	start, end := bounds(st)
	return st, s.ring.Slice(start, end)
}

// SnapshotSeqs atomically captures a consistent Stats snapshot and resolves
// the sequence IDs returned by selectSeqs(stats) under the same store read
// lock. Any sequence ID that has been evicted or does not exist is skipped.
//
// If selectSeqs is nil, only Stats is returned with a nil slice.
//
// Concurrency contract: selectSeqs executes while the store's read lock is
// held. Callers must keep selectSeqs fast and pure, and must not block or
// call methods on the same Store.
func (s *Store) SnapshotSeqs(selectSeqs func(Stats) []uint64) (Stats, []StoredEntry) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st := Stats{
		TotalIngested:  s.totalIngested,
		LiveEntries:    s.ring.Len(),
		LiveBytes:      s.ring.Bytes(),
		EvictedByCount: s.evictedByCount,
		EvictedByBytes: s.evictedByBytes,
		Dropped:        s.dropped.Load(),
		OldestSeq:      s.ring.OldestSeq(),
		NewestSeq:      s.ring.NewestSeq(),
		ActiveTraces:   s.index.TraceCount(),
	}
	if selectSeqs == nil {
		return st, nil
	}
	seqs := selectSeqs(st)
	if len(seqs) == 0 {
		return st, nil
	}
	out := make([]StoredEntry, 0, len(seqs))
	for _, seq := range seqs {
		if e, ok := s.ring.Get(seq); ok {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return st, nil
	}
	return st, out
}

// Since returns live entries with Seq > afterSeq (up to limit entries, or all
// matching live entries when limit <= 0) along with evictedGap indicating
// whether one or more entries between afterSeq and the returned entries were
// evicted before this call.
//
// Edge-case semantics:
//   - Empty store: returns (nil, false).
//   - afterSeq >= NewestSeq (including afterSeq newer than newest or MaxUint64):
//     returns (nil, false).
//   - afterSeq+1 < OldestSeq (including afterSeq == 0 when OldestSeq > 1, or
//     any afterSeq older than the oldest live entry): sets evictedGap = true
//     and returns entries starting from OldestSeq (capped by limit).
//   - afterSeq+1 == OldestSeq or OldestSeq <= afterSeq < NewestSeq: sets
//     evictedGap = false and returns entries starting from afterSeq+1 (capped
//     by limit).
func (s *Store) Since(afterSeq uint64, limit int) (entries []StoredEntry, evictedGap bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	count := s.ring.Len()
	if count == 0 {
		return nil, false
	}
	newest := s.ring.NewestSeq()
	if afterSeq >= newest {
		return nil, false
	}
	oldest := s.ring.OldestSeq()

	var startIdx int
	if afterSeq+1 < oldest {
		evictedGap = true
		startIdx = 0
	} else {
		startIdx = int(afterSeq + 1 - oldest)
	}

	endIdx := count
	if limit > 0 && startIdx+limit < endIdx {
		endIdx = startIdx + limit
	}
	return s.ring.Slice(startIdx, endIdx), evictedGap
}

// TraceSeqs returns a copy of live sequence IDs indexed under traceID in order.
func (s *Store) TraceSeqs(traceID string) []uint64 {
	s.mu.RLock()
	seqs := s.index.Seqs(traceID)
	s.mu.RUnlock()
	return seqs
}

// TraceEntries returns all currently live entries matching traceID in arrival
// order, resolved atomically under the store read lock so evicted entries are
// never returned.
func (s *Store) TraceEntries(traceID string) []StoredEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	seqs := s.index.Seqs(traceID)
	if len(seqs) == 0 {
		return nil
	}
	out := make([]StoredEntry, 0, len(seqs))
	for _, seq := range seqs {
		if entry, ok := s.ring.Get(seq); ok {
			out = append(out, entry)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// SnapshotTrace atomically captures a consistent Stats snapshot and returns
// all currently live entries matching traceID in arrival order under the same
// store read lock.
func (s *Store) SnapshotTrace(traceID string) (Stats, []StoredEntry) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st := Stats{
		TotalIngested:  s.totalIngested,
		LiveEntries:    s.ring.Len(),
		LiveBytes:      s.ring.Bytes(),
		EvictedByCount: s.evictedByCount,
		EvictedByBytes: s.evictedByBytes,
		Dropped:        s.dropped.Load(),
		OldestSeq:      s.ring.OldestSeq(),
		NewestSeq:      s.ring.NewestSeq(),
		ActiveTraces:   s.index.TraceCount(),
	}
	seqs := s.index.Seqs(traceID)
	if len(seqs) == 0 {
		return st, nil
	}
	out := make([]StoredEntry, 0, len(seqs))
	for _, seq := range seqs {
		if entry, ok := s.ring.Get(seq); ok {
			out = append(out, entry)
		}
	}
	if len(out) == 0 {
		return st, nil
	}
	return st, out
}

// TraceLen returns the number of live entries indexed under traceID.
func (s *Store) TraceLen(traceID string) int {
	s.mu.RLock()
	n := s.index.Count(traceID)
	s.mu.RUnlock()
	return n
}

// TraceIDs returns all distinct live trace IDs currently indexed in the store,
// sorted ascending.
func (s *Store) TraceIDs() []string {
	s.mu.RLock()
	ids := s.index.TraceIDs()
	s.mu.RUnlock()
	return ids
}

// ErrorCount returns the number of live ERROR entries currently retained in
// the ring buffer.
func (s *Store) ErrorCount() int {
	s.mu.RLock()
	n := s.errors.Count()
	s.mu.RUnlock()
	return n
}

// ErrorEntries returns all currently live ERROR entries in ascending stream
// order, resolved atomically under the store read lock.
func (s *Store) ErrorEntries() []StoredEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	seqs := s.errors.Seqs()
	if len(seqs) == 0 {
		return nil
	}
	out := make([]StoredEntry, 0, len(seqs))
	for _, seq := range seqs {
		if entry, ok := s.ring.Get(seq); ok {
			out = append(out, entry)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ResolveTraceID resolves query against currently live trace IDs in the store.
// An exact match always wins and returns (query, nil). Otherwise, an
// unambiguous prefix match returns (matchedID, nil), zero matches return
// ("", nil), and multiple prefix matches return ("", sortedCandidates).
func (s *Store) ResolveTraceID(query string) (matched string, ambiguous []string) {
	s.mu.RLock()
	matched, ambiguous = s.index.MatchTraceID(query)
	s.mu.RUnlock()
	return matched, ambiguous
}

func (s *Store) statsLocked() Stats {
	return Stats{
		TotalIngested:  s.totalIngested,
		LiveEntries:    s.ring.Len(),
		LiveBytes:      s.ring.Bytes(),
		EvictedByCount: s.evictedByCount,
		EvictedByBytes: s.evictedByBytes,
		Dropped:        s.dropped.Load(),
		OldestSeq:      s.ring.OldestSeq(),
		NewestSeq:      s.ring.NewestSeq(),
		ActiveTraces:   s.index.TraceCount(),
	}
}

// NextError locates the next live ERROR entry strictly after afterSeq (and
// <= maxSeq when maxSeq > 0), wrapping to the earliest error in range when no
// later error exists. It also returns the store's current OldestSeq under the
// same read lock so callers can compute the target row index consistently.
func (s *Store) NextError(afterSeq, maxSeq uint64) (seq uint64, oldestSeq uint64, wrapped bool, found bool) {
	s.mu.RLock()
	oldestSeq = s.ring.OldestSeq()
	seq, wrapped, found = s.errors.Next(afterSeq, maxSeq)
	s.mu.RUnlock()
	return seq, oldestSeq, wrapped, found
}

// PrevError locates the previous live ERROR entry strictly before beforeSeq
// (and <= maxSeq when maxSeq > 0), wrapping to the latest error in range when
// no earlier error exists. It also returns the store's current OldestSeq under
// the same read lock.
func (s *Store) PrevError(beforeSeq, maxSeq uint64) (seq uint64, oldestSeq uint64, wrapped bool, found bool) {
	s.mu.RLock()
	oldestSeq = s.ring.OldestSeq()
	seq, wrapped, found = s.errors.Prev(beforeSeq, maxSeq)
	s.mu.RUnlock()
	return seq, oldestSeq, wrapped, found
}

// FindErrorInSeqs locates the next (forward == true) or previous (forward ==
// false) live ERROR entry in seqs relative to cursor, wrapping around the ends
// of seqs. Returns:
//   - found == false: no live ERROR entry exists in seqs
//   - found == true, idx == cursor, wrapped == false: seqs[cursor] is the sole error
//   - found == true, idx != cursor: target index and seq (wrapped == true if wrapped)
func (s *Store) FindErrorInSeqs(seqs []uint64, cursor int, forward bool) (idx int, seq uint64, wrapped bool, found bool) {
	if len(seqs) == 0 {
		return -1, 0, false, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.errors.Count() == 0 {
		return -1, 0, false, false
	}
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= len(seqs) {
		cursor = len(seqs) - 1
	}

	isErr := func(id uint64) bool {
		e, ok := s.ring.Get(id)
		return ok && e.Entry.Level == parser.LevelError
	}

	if forward {
		for i := cursor + 1; i < len(seqs); i++ {
			if isErr(seqs[i]) {
				return i, seqs[i], false, true
			}
		}
		for i := 0; i < cursor; i++ {
			if isErr(seqs[i]) {
				return i, seqs[i], true, true
			}
		}
	} else {
		for i := cursor - 1; i >= 0; i-- {
			if isErr(seqs[i]) {
				return i, seqs[i], false, true
			}
		}
		for i := len(seqs) - 1; i > cursor; i-- {
			if isErr(seqs[i]) {
				return i, seqs[i], true, true
			}
		}
	}

	if isErr(seqs[cursor]) {
		return cursor, seqs[cursor], false, true
	}
	return -1, 0, false, false
}

// FindFirstInHeatmapBucket locates the first live entry (bounded by Seq <=
// maxSeq when maxSeq > 0) falling inside [start, end) for heatmap resolution
// res. Returns its logical index relative to OldestSeq, its Seq, the total
// number of matching entries in that bucket, and whether any match was found.
func (s *Store) FindFirstInHeatmapBucket(
	res HeatmapResolution,
	start, end time.Time,
	maxSeq uint64,
) (idx int, seq uint64, count int, found bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	n := s.ring.Len()
	if n == 0 {
		return -1, 0, 0, false
	}
	oldest := s.ring.OldestSeq()
	limit := n
	if maxSeq > 0 {
		if maxSeq < oldest {
			return -1, 0, 0, false
		}
		if maxLimit := int(maxSeq-oldest) + 1; maxLimit < limit {
			limit = maxLimit
		}
	}
	idx = -1
	for i := 0; i < limit; i++ {
		e, ok := s.ring.At(i)
		if !ok {
			continue
		}
		if EntryInHeatmapBucket(e, res, start, end) {
			if !found {
				idx = i
				seq = e.Seq
				found = true
			}
			count++
		}
	}
	return idx, seq, count, found
}

// FindFirstInHeatmapBucketSeqs locates the first live entry in seqs falling
// inside [start, end) for heatmap resolution res, returning its index in seqs,
// its Seq, the total number of matching entries in that bucket, and found.
func (s *Store) FindFirstInHeatmapBucketSeqs(
	seqs []uint64,
	res HeatmapResolution,
	start, end time.Time,
) (idx int, seq uint64, count int, found bool) {
	if len(seqs) == 0 {
		return -1, 0, 0, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	idx = -1
	for i, id := range seqs {
		e, ok := s.ring.Get(id)
		if !ok {
			continue
		}
		if EntryInHeatmapBucket(e, res, start, end) {
			if !found {
				idx = i
				seq = id
				found = true
			}
			count++
		}
	}
	return idx, seq, count, found
}

// SnapshotContextByService atomically captures Stats and up to radius entries
// immediately before and up to radius entries immediately after anchorSeq that
// match service (bounded by Seq <= maxSeq when maxSeq > 0), returned in stream
// order. Reports anchorFound == false if anchorSeq is missing, evicted, above
// maxSeq, or does not belong to service.
func (s *Store) SnapshotContextByService(
	anchorSeq uint64,
	service string,
	radius int,
	maxSeq uint64,
) (Stats, []StoredEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st := s.statsLocked()
	if anchorSeq == 0 || service == "" || s.ring.Len() == 0 {
		return st, nil, false
	}
	if maxSeq > 0 && anchorSeq > maxSeq {
		return st, nil, false
	}
	anchor, ok := s.ring.Get(anchorSeq)
	if !ok || anchor.Entry.Service != service {
		return st, nil, false
	}
	if radius < 0 {
		radius = 0
	}

	oldest := s.ring.OldestSeq()
	anchorIdx := int(anchorSeq - oldest)
	endIdx := s.ring.Len()
	if maxSeq > 0 {
		if maxEnd := int(maxSeq-oldest) + 1; maxEnd < endIdx {
			endIdx = maxEnd
		}
	}

	before := make([]StoredEntry, 0, radius)
	for i := anchorIdx - 1; i >= 0 && len(before) < radius; i-- {
		if e, ok := s.ring.At(i); ok && e.Entry.Service == service {
			before = append(before, e)
		}
	}
	for i, j := 0, len(before)-1; i < j; i, j = i+1, j-1 {
		before[i], before[j] = before[j], before[i]
	}

	after := make([]StoredEntry, 0, radius)
	for i := anchorIdx + 1; i < endIdx && len(after) < radius; i++ {
		if e, ok := s.ring.At(i); ok && e.Entry.Service == service {
			after = append(after, e)
		}
	}

	out := make([]StoredEntry, 0, len(before)+1+len(after))
	out = append(out, before...)
	out = append(out, anchor)
	out = append(out, after...)
	return st, out, true
}

// SnapshotContextStream atomically captures Stats and up to radius entries
// immediately before and up to radius entries immediately after anchorSeq in
// the unfiltered stream (bounded by Seq <= maxSeq when maxSeq > 0). Reports
// anchorFound == false if anchorSeq is missing, evicted, or above maxSeq.
func (s *Store) SnapshotContextStream(
	anchorSeq uint64,
	radius int,
	maxSeq uint64,
) (Stats, []StoredEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	st := s.statsLocked()
	if anchorSeq == 0 || s.ring.Len() == 0 {
		return st, nil, false
	}
	if maxSeq > 0 && anchorSeq > maxSeq {
		return st, nil, false
	}
	if _, ok := s.ring.Get(anchorSeq); !ok {
		return st, nil, false
	}
	if radius < 0 {
		radius = 0
	}

	oldest := s.ring.OldestSeq()
	anchorIdx := int(anchorSeq - oldest)
	endIdx := s.ring.Len()
	if maxSeq > 0 {
		if maxEnd := int(maxSeq-oldest) + 1; maxEnd < endIdx {
			endIdx = maxEnd
		}
	}

	start := anchorIdx - radius
	if start < 0 {
		start = 0
	}
	end := anchorIdx + radius + 1
	if end > endIdx {
		end = endIdx
	}
	return st, s.ring.Slice(start, end), true
}

// Services returns live entry and error counts for every non-empty service
// currently present in the ring buffer, sorted ascending by service name.
func (s *Store) Services() []ServiceSummary {
	s.mu.RLock()
	out := s.services.Summaries()
	s.mu.RUnlock()
	return out
}

// Now returns the current wall-clock time from the store's configured clock.
func (s *Store) Now() time.Time {
	if s == nil || s.nowFn == nil {
		return time.Now()
	}
	return s.nowFn()
}

// Sparkline returns a read-only point-in-time snapshot of the trailing
// 60-second ingestion volume and error counts ending at the store's current
// clock. It never mutates sampler state under the read lock.
func (s *Store) Sparkline() SparklineSnapshot {
	now := s.nowFn()
	s.mu.RLock()
	snap := s.sparkline.Snapshot(now)
	s.mu.RUnlock()
	return snap
}

// SlowStats returns a read-only point-in-time snapshot of the rolling p95
// trace latency window. Ready is true only after at least MinSlowTraces
// completed traces have been recorded. It never mutates tracker state under
// the read lock.
func (s *Store) SlowStats() SlowStats {
	s.mu.RLock()
	snap := s.slow.Snapshot()
	s.mu.RUnlock()
	return snap
}

// Reset clears all live entries, resets the correlation, service, error,
// sparkline, and slow-trace latency state, and zeroes all Stats counters
// (TotalIngested, LiveEntries, LiveBytes, EvictedByCount, EvictedByBytes,
// Dropped, OldestSeq, NewestSeq, ActiveTraces) while keeping future Seq numbers
// strictly monotonic so previously observed sequence IDs never alias newly
// appended entries. Signals Notify().
func (s *Store) Reset() {
	s.mu.Lock()
	s.ring.Clear()
	s.index.Clear()
	s.services.Clear()
	s.errors.Clear()
	s.sparkline.Clear()
	s.slow.Clear()
	s.totalIngested = 0
	s.evictedByCount = 0
	s.evictedByBytes = 0
	s.dropped.Store(0)
	s.mu.Unlock()
	s.signal()
}

// OverflowPolicy controls what IngestQueue.Submit does when its bounded queue
// is full.
type OverflowPolicy uint8

const (
	// OverflowBlock applies backpressure by blocking Submit until queue space
	// opens, ctx is cancelled, or the queue is closed. No entries are dropped.
	OverflowBlock OverflowPolicy = iota

	// OverflowDropNewest sheds excess load immediately without blocking when
	// the queue is full and increments Store.Stats().Dropped.
	OverflowDropNewest
)

// QueueConfig configures an IngestQueue.
type QueueConfig struct {
	// Capacity is the bounded channel size between producers and the batch
	// drainer. Values <= 0 default to DefaultQueueCapacity (4096).
	Capacity int

	// BatchSize is the maximum number of entries collected per AppendBatch
	// call. Values <= 0 default to DefaultBatchSize (256).
	BatchSize int

	// Overflow controls behavior when the bounded queue is full. Defaults to
	// OverflowBlock.
	Overflow OverflowPolicy
}

// IngestQueue provides a bounded, backpressure-aware ingestion stage in front
// of Store with greedy batch draining.
//
// Concurrency and shutdown contract:
//   - Submit may be called concurrently from any number of producer goroutines.
//   - Close is idempotent and may be called concurrently with Submit.
//   - Close unblocks any blocked Submit calls via a dedicated done channel
//     before waiting for all in-flight senders to exit, then signals the drainer
//     to flush all already-enqueued entries into Store and waits until draining
//     completes. The data channel is never closed while senders are active.
//   - Every Submit call that returns (true, nil) is guaranteed to be persisted
//     in Store by the time Close returns.
//   - Any Submit call after Close begins returns (false, ErrClosed).
type IngestQueue struct {
	store     *Store
	ch        chan parser.Entry
	batchSize int
	overflow  OverflowPolicy

	// mu coordinates Submit (RLock) with Close (Lock) so no sender is active
	// when shutdown finishes. closing is closed before Close acquires Lock so
	// blocked OverflowBlock submitters unblock immediately without deadlock.
	mu        sync.RWMutex
	closed    bool
	closing   chan struct{}
	closeOnce sync.Once
	drained   chan struct{}
}

// NewIngestQueue starts a bounded ingestion queue feeding store.
// Returns ErrNilStore if store is nil.
func NewIngestQueue(store *Store, cfg QueueConfig) (*IngestQueue, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	capacity := cfg.Capacity
	if capacity <= 0 {
		capacity = DefaultQueueCapacity
	}
	batchSize := cfg.BatchSize
	if batchSize <= 0 {
		batchSize = DefaultBatchSize
	}
	q := &IngestQueue{
		store:     store,
		ch:        make(chan parser.Entry, capacity),
		batchSize: batchSize,
		overflow:  cfg.Overflow,
		closing:   make(chan struct{}),
		drained:   make(chan struct{}),
	}
	go q.drainLoop()
	return q, nil
}

// Submit enqueues entry according to the queue's OverflowPolicy.
//
// Return values:
//   - (true, nil): entry was accepted into the queue and will be flushed to
//     Store before Close returns.
//   - (false, nil): OverflowDropNewest was configured and the queue was full;
//     the entry was dropped and Store.Stats().Dropped was incremented.
//   - (false, ErrClosed): the queue is nil or has been closed.
//   - (false, ctx.Err()): OverflowBlock was configured and ctx was cancelled
//     before the entry could be enqueued.
func (q *IngestQueue) Submit(ctx context.Context, entry parser.Entry) (bool, error) {
	if q == nil {
		return false, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}

	q.mu.RLock()
	if q.closed {
		q.mu.RUnlock()
		return false, ErrClosed
	}
	select {
	case <-q.closing:
		q.mu.RUnlock()
		return false, ErrClosed
	default:
	}

	if q.overflow == OverflowDropNewest {
		select {
		case q.ch <- entry:
			q.mu.RUnlock()
			return true, nil
		default:
			q.mu.RUnlock()
			q.store.RecordDropped(1)
			return false, nil
		}
	}

	// OverflowBlock: honor already-cancelled ctx before attempting send.
	if err := ctx.Err(); err != nil {
		q.mu.RUnlock()
		return false, err
	}

	select {
	case q.ch <- entry:
		q.mu.RUnlock()
		return true, nil
	case <-q.closing:
		q.mu.RUnlock()
		return false, ErrClosed
	case <-ctx.Done():
		q.mu.RUnlock()
		return false, ctx.Err()
	}
}

// SubmitBatch enqueues entries in order according to the queue's
// OverflowPolicy while acquiring the queue read lock once for the batch.
//
// Return values:
//   - (n, nil): n entries were accepted into the queue (under
//     OverflowDropNewest, any remaining entries were dropped and recorded via
//     Store.RecordDropped).
//   - (n, ErrClosed): the queue is nil or closed before all entries could be
//     enqueued; the first n accepted entries will be flushed before Close
//     returns.
//   - (n, ctx.Err()): OverflowBlock was configured and ctx was cancelled after
//     n entries were enqueued.
func (q *IngestQueue) SubmitBatch(ctx context.Context, entries []parser.Entry) (int, error) {
	if q == nil {
		return 0, ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}

	q.mu.RLock()
	if q.closed {
		q.mu.RUnlock()
		return 0, ErrClosed
	}
	select {
	case <-q.closing:
		q.mu.RUnlock()
		return 0, ErrClosed
	default:
	}

	if len(entries) == 0 {
		q.mu.RUnlock()
		return 0, nil
	}

	if q.overflow == OverflowDropNewest {
		accepted := 0
		var dropped uint64
		for i := range entries {
			select {
			case q.ch <- entries[i]:
				accepted++
			default:
				dropped++
			}
		}
		q.mu.RUnlock()
		if dropped > 0 {
			q.store.RecordDropped(dropped)
		}
		return accepted, nil
	}

	// OverflowBlock: honor already-cancelled ctx before attempting sends.
	if err := ctx.Err(); err != nil {
		q.mu.RUnlock()
		return 0, err
	}

	accepted := 0
	for i := range entries {
		select {
		case q.ch <- entries[i]:
			accepted++
		case <-q.closing:
			q.mu.RUnlock()
			return accepted, ErrClosed
		case <-ctx.Done():
			q.mu.RUnlock()
			return accepted, ctx.Err()
		}
	}
	q.mu.RUnlock()
	return accepted, nil
}

// Close stops accepting new submissions, unblocks any blocked Submit callers
// with ErrClosed, waits for all already-enqueued entries to be flushed into
// Store, and returns nil. Safe to call multiple times or on a nil receiver.
func (q *IngestQueue) Close() error {
	if q == nil {
		return nil
	}
	q.closeOnce.Do(func() {
		// Unblock any blocked OverflowBlock submitters first.
		close(q.closing)

		// Wait until every in-flight Submit releases RLock and mark closed.
		q.mu.Lock()
		q.closed = true
		q.mu.Unlock()

		// No active or future senders exist; close ch so drainLoop finishes
		// draining all buffered entries and closes drained.
		close(q.ch)
	})
	<-q.drained
	return nil
}

func (q *IngestQueue) drainLoop() {
	defer close(q.drained)

	batch := make([]parser.Entry, 0, q.batchSize)
	for first := range q.ch {
		batch = append(batch[:0], first)
		for len(batch) < q.batchSize {
			select {
			case next, ok := <-q.ch:
				if !ok {
					q.store.AppendBatch(batch)
					clear(batch)
					return
				}
				batch = append(batch, next)
			default:
				goto flush
			}
		}
	flush:
		q.store.AppendBatch(batch)
		clear(batch)
	}
}
