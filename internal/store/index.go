package store

import (
	"sort"
	"strings"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

const (
	initialSeqQueueCap = 2
	minShrinkQueueCap  = 64
	mapResetThreshold  = 1024
)

// CorrelationIndex maps normalized correlation IDs (Entry.TraceID) to the
// ordered sequence IDs of live entries currently in the ring buffer.
//
// It is eviction-safe: removing evicted sequence IDs pops from the front of the
// per-trace queue in O(1), shrinks oversized queues when they drain, deletes
// empty trace keys immediately, and resets the backing map after draining from
// a large peak so sustained floods of unique trace IDs cannot leak memory.
//
// CorrelationIndex is not safe for concurrent use; callers requiring
// concurrency should use Store.
type CorrelationIndex struct {
	byTrace  map[string]*seqQueue
	peakKeys int
}

// NewCorrelationIndex returns an empty CorrelationIndex.
func NewCorrelationIndex() *CorrelationIndex {
	return &CorrelationIndex{
		byTrace: make(map[string]*seqQueue),
	}
}

// Add associates seq with traceID. Calls with an empty traceID or seq == 0 are
// ignored.
func (idx *CorrelationIndex) Add(traceID string, seq uint64) {
	if idx == nil || traceID == "" || seq == 0 {
		return
	}
	q, ok := idx.byTrace[traceID]
	if !ok {
		q = &seqQueue{}
		idx.byTrace[traceID] = q
		if len(idx.byTrace) > idx.peakKeys {
			idx.peakKeys = len(idx.byTrace)
		}
	}
	q.push(seq)
}

// Remove disassociates seq from traceID.
//
// During normal ring-buffer FIFO eviction, seq is at the front of traceID's
// queue and removal completes in O(1). If called out of order, Remove falls
// back to scanning the queue so remaining order is preserved without panicking.
// Empty trace keys are deleted immediately.
func (idx *CorrelationIndex) Remove(traceID string, seq uint64) {
	if idx == nil || traceID == "" || seq == 0 {
		return
	}
	q, ok := idx.byTrace[traceID]
	if !ok {
		return
	}
	if !q.remove(seq) {
		return
	}
	if q.count == 0 {
		delete(idx.byTrace, traceID)
		if len(idx.byTrace) == 0 && idx.peakKeys >= mapResetThreshold {
			idx.byTrace = make(map[string]*seqQueue)
			idx.peakKeys = 0
		}
	}
}

// Seqs returns a defensive copy of the live sequence IDs for traceID in
// insertion order, or nil if traceID has no live entries.
func (idx *CorrelationIndex) Seqs(traceID string) []uint64 {
	if idx == nil || traceID == "" {
		return nil
	}
	q, ok := idx.byTrace[traceID]
	if !ok || q.count == 0 {
		return nil
	}
	return q.copyAll()
}

// Count returns the number of live entries indexed under traceID.
func (idx *CorrelationIndex) Count(traceID string) int {
	if idx == nil || traceID == "" {
		return 0
	}
	q, ok := idx.byTrace[traceID]
	if !ok {
		return 0
	}
	return q.count
}

// TraceCount returns the number of distinct trace IDs currently indexed.
func (idx *CorrelationIndex) TraceCount() int {
	if idx == nil {
		return 0
	}
	return len(idx.byTrace)
}

// TraceIDs returns all distinct live trace IDs currently indexed, sorted
// ascending.
func (idx *CorrelationIndex) TraceIDs() []string {
	if idx == nil || len(idx.byTrace) == 0 {
		return nil
	}
	ids := make([]string, 0, len(idx.byTrace))
	for id, q := range idx.byTrace {
		if q.count > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Strings(ids)
	return ids
}

// MatchTraceID resolves query against live trace IDs in idx.
// An exact match always wins and returns (query, nil). Otherwise, all live
// trace IDs starting with query are collected and sorted ascending:
//   - single match: returns (match, nil)
//   - zero matches (or empty query): returns ("", nil)
//   - multiple matches: returns ("", sortedMatches)
func (idx *CorrelationIndex) MatchTraceID(query string) (matched string, ambiguous []string) {
	if idx == nil || query == "" || len(idx.byTrace) == 0 {
		return "", nil
	}
	if q, ok := idx.byTrace[query]; ok && q.count > 0 {
		return query, nil
	}
	var matches []string
	for id, q := range idx.byTrace {
		if q.count > 0 && strings.HasPrefix(id, query) {
			matches = append(matches, id)
		}
	}
	switch len(matches) {
	case 0:
		return "", nil
	case 1:
		return matches[0], nil
	default:
		sort.Strings(matches)
		return "", matches
	}
}

// Clear removes all indexed trace IDs and releases backing map memory.
func (idx *CorrelationIndex) Clear() {
	if idx == nil {
		return
	}
	idx.byTrace = make(map[string]*seqQueue)
	idx.peakKeys = 0
}

// seqQueue is a compact circular queue of uint64 sequence IDs that grows on
// demand and shrinks when occupancy drops well below capacity.
type seqQueue struct {
	buf   []uint64
	head  int
	count int
}

func (q *seqQueue) push(seq uint64) {
	if len(q.buf) == 0 {
		q.buf = make([]uint64, initialSeqQueueCap)
	} else if q.count == len(q.buf) {
		q.resize(len(q.buf) * 2)
	}
	tail := (q.head + q.count) % len(q.buf)
	q.buf[tail] = seq
	q.count++
}

func (q *seqQueue) remove(seq uint64) bool {
	if q.count == 0 {
		return false
	}
	// Fast path: FIFO ring eviction always removes the oldest seq at head.
	if q.buf[q.head] == seq {
		q.buf[q.head] = 0
		q.head = (q.head + 1) % len(q.buf)
		q.count--
		q.maybeShrink()
		return true
	}

	// Defensive fallback for out-of-order removal: locate and compact.
	n := len(q.buf)
	found := -1
	for i := 1; i < q.count; i++ {
		if q.buf[(q.head+i)%n] == seq {
			found = i
			break
		}
	}
	if found < 0 {
		return false
	}
	for i := found; i < q.count-1; i++ {
		dst := (q.head + i) % n
		src := (q.head + i + 1) % n
		q.buf[dst] = q.buf[src]
	}
	last := (q.head + q.count - 1) % n
	q.buf[last] = 0
	q.count--
	q.maybeShrink()
	return true
}

func (q *seqQueue) maybeShrink() {
	if q.count == 0 {
		q.buf = nil
		q.head = 0
		return
	}
	if len(q.buf) >= minShrinkQueueCap && q.count <= len(q.buf)/4 {
		q.resize(len(q.buf) / 2)
	}
}

func (q *seqQueue) resize(newCap int) {
	newBuf := make([]uint64, newCap)
	firstLen := len(q.buf) - q.head
	if firstLen > q.count {
		firstLen = q.count
	}
	copy(newBuf, q.buf[q.head:q.head+firstLen])
	if firstLen < q.count {
		copy(newBuf[firstLen:], q.buf[:q.count-firstLen])
	}
	q.buf = newBuf
	q.head = 0
}

func (q *seqQueue) at(i int) uint64 {
	return q.buf[(q.head+i)%len(q.buf)]
}

func (q *seqQueue) copyAll() []uint64 {
	out := make([]uint64, q.count)
	firstLen := len(q.buf) - q.head
	if firstLen > q.count {
		firstLen = q.count
	}
	copy(out, q.buf[q.head:q.head+firstLen])
	if firstLen < q.count {
		copy(out[firstLen:], q.buf[:q.count-firstLen])
	}
	return out
}

// ServiceSummary describes live entry and error counts for a single service.
type ServiceSummary struct {
	Name       string
	Count      int
	ErrorCount int
}

type serviceCounts struct {
	count      int
	errorCount int
}

// ServiceIndex tracks live entry and error counts per distinct non-empty
// service name (Entry.Service).
//
// Like CorrelationIndex, it is eviction-safe: decrementing counts on ring
// eviction deletes empty service keys immediately and resets the backing map
// after draining from a high-cardinality peak.
//
// ServiceIndex is not safe for concurrent use; callers requiring concurrency
// should use Store.
type ServiceIndex struct {
	byService map[string]*serviceCounts
	peakKeys  int
}

// NewServiceIndex returns an empty ServiceIndex.
func NewServiceIndex() *ServiceIndex {
	return &ServiceIndex{
		byService: make(map[string]*serviceCounts),
	}
}

// Add records a live entry for service with severity level. Entries with an
// empty service name are ignored.
func (idx *ServiceIndex) Add(service string, level parser.Level) {
	if idx == nil || service == "" {
		return
	}
	c, ok := idx.byService[service]
	if !ok {
		c = &serviceCounts{}
		idx.byService[service] = c
		if len(idx.byService) > idx.peakKeys {
			idx.peakKeys = len(idx.byService)
		}
	}
	c.count++
	if level == parser.LevelError {
		c.errorCount++
	}
}

// Remove decrements counts for an evicted entry belonging to service with
// severity level. Empty service keys are deleted immediately.
func (idx *ServiceIndex) Remove(service string, level parser.Level) {
	if idx == nil || service == "" {
		return
	}
	c, ok := idx.byService[service]
	if !ok {
		return
	}
	if c.count > 0 {
		c.count--
	}
	if level == parser.LevelError && c.errorCount > 0 {
		c.errorCount--
	}
	if c.count == 0 {
		delete(idx.byService, service)
		if len(idx.byService) == 0 && idx.peakKeys >= mapResetThreshold {
			idx.byService = make(map[string]*serviceCounts)
			idx.peakKeys = 0
		}
	}
}

// Summaries returns all indexed services sorted ascending by Name.
func (idx *ServiceIndex) Summaries() []ServiceSummary {
	if idx == nil || len(idx.byService) == 0 {
		return nil
	}
	out := make([]ServiceSummary, 0, len(idx.byService))
	for name, c := range idx.byService {
		if c.count <= 0 {
			continue
		}
		out = append(out, ServiceSummary{
			Name:       name,
			Count:      c.count,
			ErrorCount: c.errorCount,
		})
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

// Count returns the number of distinct non-empty services currently indexed.
func (idx *ServiceIndex) Count() int {
	if idx == nil {
		return 0
	}
	return len(idx.byService)
}

// Clear removes all indexed services and releases backing map memory.
func (idx *ServiceIndex) Clear() {
	if idx == nil {
		return
	}
	idx.byService = make(map[string]*serviceCounts)
	idx.peakKeys = 0
}

// ErrorIndex tracks the strictly ascending sequence IDs of live ERROR entries
// currently retained in the ring buffer.
//
// Like CorrelationIndex, it is eviction-safe: pushing appends in O(1), FIFO
// ring eviction pops from the front in O(1), and Next/Prev locate adjacent
// errors via binary search in O(log E) with zero allocations.
//
// ErrorIndex is not safe for concurrent use; callers requiring concurrency
// should use Store.
type ErrorIndex struct {
	seqs seqQueue
}

// NewErrorIndex returns an empty ErrorIndex.
func NewErrorIndex() *ErrorIndex {
	return &ErrorIndex{}
}

// Add records a live error sequence ID. Calls with seq == 0 are ignored.
func (idx *ErrorIndex) Add(seq uint64) {
	if idx == nil || seq == 0 {
		return
	}
	idx.seqs.push(seq)
}

// Remove removes an evicted error sequence ID. Calls with seq == 0 are ignored.
func (idx *ErrorIndex) Remove(seq uint64) {
	if idx == nil || seq == 0 {
		return
	}
	idx.seqs.remove(seq)
}

// Count returns the number of live error entries currently indexed.
func (idx *ErrorIndex) Count() int {
	if idx == nil {
		return 0
	}
	return idx.seqs.count
}

// Seqs returns a defensive copy of all live error sequence IDs in ascending
// order, or nil when no errors are indexed.
func (idx *ErrorIndex) Seqs() []uint64 {
	if idx == nil || idx.seqs.count == 0 {
		return nil
	}
	return idx.seqs.copyAll()
}

// Clear removes all indexed error sequence IDs and releases backing memory.
func (idx *ErrorIndex) Clear() {
	if idx == nil {
		return
	}
	idx.seqs = seqQueue{}
}

func (idx *ErrorIndex) boundedLen(maxSeq uint64) int {
	if idx == nil || idx.seqs.count == 0 {
		return 0
	}
	if maxSeq == 0 {
		return idx.seqs.count
	}
	return sort.Search(idx.seqs.count, func(i int) bool {
		return idx.seqs.at(i) > maxSeq
	})
}

// Next returns the first live error sequence ID strictly greater than afterSeq
// (and <= maxSeq when maxSeq > 0). If no error follows afterSeq, it wraps to
// the earliest live error in range:
//   - found == false: no live errors exist in range
//   - found == true, seq == afterSeq, wrapped == false: afterSeq is the sole error
//   - found == true, wrapped == true: wrapped from the bottom to the first error
func (idx *ErrorIndex) Next(afterSeq, maxSeq uint64) (seq uint64, wrapped bool, found bool) {
	n := idx.boundedLen(maxSeq)
	if n == 0 {
		return 0, false, false
	}
	pos := sort.Search(n, func(i int) bool {
		return idx.seqs.at(i) > afterSeq
	})
	if pos < n {
		return idx.seqs.at(pos), false, true
	}
	first := idx.seqs.at(0)
	if first == afterSeq {
		return first, false, true
	}
	return first, true, true
}

// Prev returns the last live error sequence ID strictly less than beforeSeq
// (and <= maxSeq when maxSeq > 0). When beforeSeq == 0, it returns the latest
// error in range without wrapping. If no error precedes beforeSeq, it wraps to
// the latest live error in range:
//   - found == false: no live errors exist in range
//   - found == true, seq == beforeSeq, wrapped == false: beforeSeq is the sole error
//   - found == true, wrapped == true: wrapped from the top to the last error
func (idx *ErrorIndex) Prev(beforeSeq, maxSeq uint64) (seq uint64, wrapped bool, found bool) {
	n := idx.boundedLen(maxSeq)
	if n == 0 {
		return 0, false, false
	}
	if beforeSeq == 0 {
		return idx.seqs.at(n - 1), false, true
	}
	pos := sort.Search(n, func(i int) bool {
		return idx.seqs.at(i) >= beforeSeq
	})
	if pos > 0 {
		return idx.seqs.at(pos - 1), false, true
	}
	last := idx.seqs.at(n - 1)
	if last == beforeSeq {
		return last, false, true
	}
	return last, true, true
}
