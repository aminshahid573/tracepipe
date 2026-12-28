package store

import (
	"encoding/json"
	"time"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

const (
	// DefaultMaxEntries is the default ring buffer capacity (matching --buffer
	// in docs/spec.md).
	DefaultMaxEntries = 100_000

	// DefaultMaxBytes is the default estimated memory cap for the ring buffer
	// (128 MiB) so floods of large lines (up to 1 MiB each) cannot exhaust
	// memory while still fitting ~100,000 typical JSON log entries.
	// Configurable via Config.MaxBytes and the --max-bytes CLI flag.
	DefaultMaxBytes int64 = 128 << 20

	initialRingCap = 1024

	// Conservative structural overhead constants used by EstimateEntryBytes.
	entryBaseBytes   int64 = 256
	mapHeaderBytes   int64 = 48
	mapEntryBytes    int64 = 32
	sliceHeaderBytes int64 = 24
	sliceElemBytes   int64 = 16
	scalarValueBytes int64 = 16
	maxEstimateDepth       = 32
)

// StoredEntry wraps a normalized parser.Entry with its store-assigned
// monotonic sequence number, receive timestamp, and estimated memory footprint
// in bytes.
type StoredEntry struct {
	// Seq is a 1-based strictly monotonic sequence ID assigned when the entry
	// is pushed into the ring buffer. Live entries in the buffer always occupy
	// a contiguous range [OldestSeq, NewestSeq].
	Seq uint64
	// Bytes is the estimated heap footprint of the entry computed at push time.
	Bytes int64
	// ReceivedAt records the wall-clock instant when the store ingested this
	// entry (used by 60s live receive-time visualizations). Zero when pushed
	// directly via RingBuffer.Push without a receive clock.
	ReceivedAt time.Time
	// Entry is the normalized log entry.
	Entry parser.Entry
}

// EvictReason identifies why an entry was evicted from the ring buffer.
type EvictReason uint8

const (
	// EvictByCount indicates eviction triggered by reaching MaxEntries.
	EvictByCount EvictReason = iota
	// EvictByBytes indicates eviction triggered by exceeding MaxBytes.
	EvictByBytes
)

// Eviction describes an entry removed from the ring buffer to make room for a
// newer entry.
type Eviction struct {
	Entry  StoredEntry
	Reason EvictReason
}

// RingBuffer is a bounded FIFO ring buffer of StoredEntry values capped by both
// entry count (MaxEntries) and estimated byte size (MaxBytes).
//
// RingBuffer is not safe for concurrent use; callers requiring concurrency
// should use Store.
type RingBuffer struct {
	buf        []StoredEntry
	maxEntries int
	maxBytes   int64
	head       int
	count      int
	liveBytes  int64
	nextSeq    uint64
	oldestSeq  uint64
	newestSeq  uint64
}

// NewRingBuffer returns a RingBuffer capped at maxEntries and maxBytes.
// Non-positive values fall back to DefaultMaxEntries and DefaultMaxBytes.
func NewRingBuffer(maxEntries int, maxBytes int64) *RingBuffer {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	initCap := initialRingCap
	if maxEntries < initCap {
		initCap = maxEntries
	}
	return &RingBuffer{
		buf:        make([]StoredEntry, initCap),
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		nextSeq:    1,
	}
}

// Push appends entry to the ring buffer, assigning it the next monotonic Seq,
// and returns the stored entry.
//
// If the buffer is at MaxEntries, the oldest entry is evicted first with
// EvictByCount. Then, while live entries remain and adding the new entry would
// exceed MaxBytes, oldest entries are evicted with EvictByBytes. Evicted slots
// are zeroed immediately so GC can reclaim references.
//
// Oversized single entry behavior: if a single entry's estimated byte size
// exceeds MaxBytes, all previously live entries are evicted (each reported with
// EvictByBytes) and the oversized entry is stored as the sole live entry
// (Len() == 1, Bytes() == entry.Bytes > MaxBytes) so it remains inspectable and
// Seq stays contiguous. The very next Push will evict the oversized entry with
// EvictByBytes, restoring Bytes() <= MaxBytes.
//
// If onEvict is non-nil, it is called once per evicted entry in FIFO order.
func (r *RingBuffer) Push(entry parser.Entry, onEvict func(Eviction)) StoredEntry {
	return r.PushAt(entry, time.Time{}, onEvict)
}

// PushAt behaves identically to Push and stamps ReceivedAt on the stored entry.
func (r *RingBuffer) PushAt(entry parser.Entry, receivedAt time.Time, onEvict func(Eviction)) StoredEntry {
	entryBytes := EstimateEntryBytes(entry)

	if r.count == r.maxEntries {
		r.evictOldest(EvictByCount, onEvict)
	}
	for r.count > 0 && r.liveBytes+entryBytes > r.maxBytes {
		r.evictOldest(EvictByBytes, onEvict)
	}

	if r.count == len(r.buf) && len(r.buf) < r.maxEntries {
		r.grow()
	}

	seq := r.nextSeq
	r.nextSeq++

	stored := StoredEntry{
		Seq:        seq,
		Bytes:      entryBytes,
		ReceivedAt: receivedAt,
		Entry:      entry,
	}

	tail := (r.head + r.count) % len(r.buf)
	r.buf[tail] = stored
	r.count++
	r.liveBytes += entryBytes
	if r.count == 1 {
		r.oldestSeq = seq
	}
	r.newestSeq = seq

	return stored
}

func (r *RingBuffer) evictOldest(reason EvictReason, onEvict func(Eviction)) {
	evicted := r.buf[r.head]
	r.buf[r.head] = StoredEntry{} // Release references for GC immediately.
	r.head = (r.head + 1) % len(r.buf)
	r.count--
	r.liveBytes -= evicted.Bytes
	if r.count == 0 {
		r.oldestSeq = 0
		r.newestSeq = 0
		r.liveBytes = 0
	} else {
		r.oldestSeq = r.buf[r.head].Seq
	}
	if onEvict != nil {
		onEvict(Eviction{
			Entry:  evicted,
			Reason: reason,
		})
	}
}

func (r *RingBuffer) grow() {
	newCap := len(r.buf) * 2
	if newCap > r.maxEntries {
		newCap = r.maxEntries
	}
	if newCap <= len(r.buf) {
		return
	}
	newBuf := make([]StoredEntry, newCap)
	firstLen := len(r.buf) - r.head
	if firstLen > r.count {
		firstLen = r.count
	}
	copy(newBuf, r.buf[r.head:r.head+firstLen])
	if firstLen < r.count {
		copy(newBuf[firstLen:], r.buf[:r.count-firstLen])
	}
	r.buf = newBuf
	r.head = 0
}

// Len returns the number of live entries currently in the ring buffer.
func (r *RingBuffer) Len() int {
	if r == nil {
		return 0
	}
	return r.count
}

// Cap returns the configured maximum entry capacity.
func (r *RingBuffer) Cap() int {
	if r == nil {
		return 0
	}
	return r.maxEntries
}

// Bytes returns the total estimated byte size of live entries in the buffer.
func (r *RingBuffer) Bytes() int64 {
	if r == nil {
		return 0
	}
	return r.liveBytes
}

// MaxBytes returns the configured byte cap.
func (r *RingBuffer) MaxBytes() int64 {
	if r == nil {
		return 0
	}
	return r.maxBytes
}

// OldestSeq returns the Seq of the oldest live entry, or 0 if empty.
func (r *RingBuffer) OldestSeq() uint64 {
	if r == nil || r.count == 0 {
		return 0
	}
	return r.oldestSeq
}

// NewestSeq returns the Seq of the newest live entry, or 0 if empty.
func (r *RingBuffer) NewestSeq() uint64 {
	if r == nil || r.count == 0 {
		return 0
	}
	return r.newestSeq
}

// Get returns the live entry with sequence ID seq in O(1) time.
// Returns (StoredEntry{}, false) if the buffer is empty or seq is evicted or
// not yet issued.
func (r *RingBuffer) Get(seq uint64) (StoredEntry, bool) {
	if r == nil || r.count == 0 || seq < r.oldestSeq || seq > r.newestSeq {
		return StoredEntry{}, false
	}
	offset := int(seq - r.oldestSeq)
	slot := (r.head + offset) % len(r.buf)
	return r.buf[slot], true
}

// At returns the live entry at logical index (0 = oldest, Len()-1 = newest) in
// O(1) time. Returns (StoredEntry{}, false) if index is out of bounds.
func (r *RingBuffer) At(index int) (StoredEntry, bool) {
	if r == nil || index < 0 || index >= r.count {
		return StoredEntry{}, false
	}
	slot := (r.head + index) % len(r.buf)
	return r.buf[slot], true
}

// Slice returns a newly allocated copy of live entries in logical range
// [start, end). Out-of-range bounds are clamped; empty or reversed ranges
// return nil.
func (r *RingBuffer) Slice(start, end int) []StoredEntry {
	if r == nil || r.count == 0 {
		return nil
	}
	if start < 0 {
		start = 0
	}
	if end > r.count {
		end = r.count
	}
	if start >= end {
		return nil
	}

	n := end - start
	out := make([]StoredEntry, n)
	firstSlot := (r.head + start) % len(r.buf)
	firstLen := len(r.buf) - firstSlot
	if firstLen > n {
		firstLen = n
	}
	copy(out, r.buf[firstSlot:firstSlot+firstLen])
	if firstLen < n {
		copy(out[firstLen:], r.buf[:n-firstLen])
	}
	return out
}

// Clear removes all live entries and shrinks the backing buffer back to its
// initial capacity while keeping Seq strictly monotonic so previously issued
// sequence IDs never collide with entries pushed after Clear.
func (r *RingBuffer) Clear() {
	if r == nil {
		return
	}
	initCap := initialRingCap
	if r.maxEntries < initCap {
		initCap = r.maxEntries
	}
	r.buf = make([]StoredEntry, initCap)
	r.head = 0
	r.count = 0
	r.liveBytes = 0
	r.oldestSeq = 0
	r.newestSeq = 0
}

// EstimateEntryBytes returns a deterministic, conservative estimate of the
// heap memory occupied by e (including StoredEntry overhead, strings, and
// recursive JSON Fields).
func EstimateEntryBytes(e parser.Entry) int64 {
	total := entryBaseBytes
	total += int64(len(e.Service))
	total += int64(len(e.Message))
	total += int64(len(e.TraceID))
	total += int64(len(e.SpanID))
	total += int64(len(e.ParentSpanID))
	total += int64(len(e.Stack))
	total += int64(len(e.Raw))
	total += int64(len(e.Source))
	if len(e.Fields) > 0 {
		total += estimateMapBytes(e.Fields, 0)
	}
	return total
}

func estimateMapBytes(m map[string]any, depth int) int64 {
	if len(m) == 0 {
		return 0
	}
	total := mapHeaderBytes
	if depth >= maxEstimateDepth {
		return total + int64(len(m))*mapEntryBytes
	}
	for k, v := range m {
		total += mapEntryBytes + int64(len(k)) + estimateValueBytes(v, depth+1)
	}
	return total
}

func estimateValueBytes(v any, depth int) int64 {
	switch val := v.(type) {
	case nil:
		return scalarValueBytes
	case string:
		return scalarValueBytes + int64(len(val))
	case json.Number:
		return scalarValueBytes + int64(len(val))
	case map[string]any:
		return estimateMapBytes(val, depth)
	case []any:
		total := sliceHeaderBytes
		if depth >= maxEstimateDepth {
			return total + int64(len(val))*sliceElemBytes
		}
		for _, elem := range val {
			total += sliceElemBytes + estimateValueBytes(elem, depth+1)
		}
		return total
	default:
		return scalarValueBytes
	}
}
