package store

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

func TestCorrelationIndexBasicAndDefensiveCopies(t *testing.T) {
	idx := NewCorrelationIndex()

	// Empty / invalid inputs are safe no-ops.
	idx.Add("", 1)
	idx.Add("t1", 0)
	if idx.TraceCount() != 0 || idx.Count("t1") != 0 || idx.Seqs("t1") != nil {
		t.Fatalf("expected empty index after invalid adds")
	}

	idx.Add("t1", 10)
	idx.Add("t2", 11)
	idx.Add("t1", 15)
	idx.Add("t1", 20)

	if idx.TraceCount() != 2 {
		t.Fatalf("TraceCount() = %d, want 2", idx.TraceCount())
	}
	if idx.Count("t1") != 3 || idx.Count("t2") != 1 || idx.Count("missing") != 0 {
		t.Fatalf("counts = (t1:%d, t2:%d, missing:%d), want (3, 1, 0)",
			idx.Count("t1"), idx.Count("t2"), idx.Count("missing"))
	}

	got := idx.Seqs("t1")
	want := []uint64{10, 15, 20}
	if !slices.Equal(got, want) {
		t.Fatalf("Seqs(t1) = %v, want %v", got, want)
	}

	// Mutating returned slice must not affect internal state.
	got[0] = 9999
	if !slices.Equal(idx.Seqs("t1"), want) {
		t.Fatalf("Seqs(t1) mutated through caller slice: %v", idx.Seqs("t1"))
	}

	// Nil receiver safety.
	var nilIdx *CorrelationIndex
	nilIdx.Add("t1", 1)
	nilIdx.Remove("t1", 1)
	nilIdx.Clear()
	if nilIdx.TraceCount() != 0 || nilIdx.Count("t1") != 0 || nilIdx.Seqs("t1") != nil {
		t.Fatal("nil CorrelationIndex should return zero values")
	}
}

func TestCorrelationIndexFIFOEvictionAndCleanup(t *testing.T) {
	idx := NewCorrelationIndex()

	for i := 1; i <= 1500; i++ {
		idx.Add(fmt.Sprintf("trace-%d", i), uint64(i))
	}
	if idx.TraceCount() != 1500 {
		t.Fatalf("TraceCount() = %d, want 1500", idx.TraceCount())
	}

	// Evict all 1500 traces in FIFO order.
	for i := 1; i <= 1500; i++ {
		idx.Remove(fmt.Sprintf("trace-%d", i), uint64(i))
	}
	if idx.TraceCount() != 0 {
		t.Fatalf("TraceCount() after full eviction = %d, want 0", idx.TraceCount())
	}
	if idx.peakKeys != 0 {
		t.Fatalf("peakKeys after map reset = %d, want 0", idx.peakKeys)
	}

	// Index remains usable after full drain + reset.
	idx.Add("fresh", 2000)
	if !slices.Equal(idx.Seqs("fresh"), []uint64{2000}) {
		t.Fatalf("Seqs(fresh) = %v, want [2000]", idx.Seqs("fresh"))
	}
}

func TestCorrelationIndexQueueWrapAndShrink(t *testing.T) {
	idx := NewCorrelationIndex()

	// Spike a single trace to 200 entries so seqQueue grows to cap 256.
	for i := uint64(1); i <= 200; i++ {
		idx.Add("hot-trace", i)
	}
	q := idx.byTrace["hot-trace"]
	peakCap := len(q.buf)
	if peakCap < 200 {
		t.Fatalf("expected queue cap >= 200, got %d", peakCap)
	}

	// Evict 180 from the front while pushing a few more to exercise wraparound + shrink.
	for i := uint64(1); i <= 180; i++ {
		idx.Remove("hot-trace", i)
	}
	if len(q.buf) >= peakCap {
		t.Fatalf("expected queue cap to shrink below %d after draining to 20, got %d", peakCap, len(q.buf))
	}

	for i := uint64(201); i <= 210; i++ {
		idx.Add("hot-trace", i)
	}
	got := idx.Seqs("hot-trace")
	if len(got) != 30 || got[0] != 181 || got[len(got)-1] != 210 {
		t.Fatalf("unexpected seqs after wrap+shrink: len=%d first=%d last=%d", len(got), got[0], got[len(got)-1])
	}

	// Remove remaining entries -> key deleted from map.
	for i := uint64(181); i <= 210; i++ {
		idx.Remove("hot-trace", i)
	}
	if idx.TraceCount() != 0 {
		t.Fatalf("TraceCount() = %d, want 0", idx.TraceCount())
	}
}

func TestCorrelationIndexOutOfOrderAndDuplicateRemove(t *testing.T) {
	idx := NewCorrelationIndex()
	idx.Add("t1", 1)
	idx.Add("t1", 2)
	idx.Add("t1", 3)
	idx.Add("t1", 4)

	// Missing trace, empty trace, zero seq, missing seq are all safe no-ops.
	idx.Remove("", 1)
	idx.Remove("t1", 0)
	idx.Remove("missing", 1)
	idx.Remove("t1", 99)

	// Remove middle element out-of-order.
	idx.Remove("t1", 3)
	if !slices.Equal(idx.Seqs("t1"), []uint64{1, 2, 4}) {
		t.Fatalf("after removing 3: %v, want [1 2 4]", idx.Seqs("t1"))
	}

	// Duplicate remove of 3 is a no-op.
	idx.Remove("t1", 3)
	if !slices.Equal(idx.Seqs("t1"), []uint64{1, 2, 4}) {
		t.Fatalf("after duplicate remove 3: %v, want [1 2 4]", idx.Seqs("t1"))
	}

	// Remove tail element out-of-order.
	idx.Remove("t1", 4)
	if !slices.Equal(idx.Seqs("t1"), []uint64{1, 2}) {
		t.Fatalf("after removing 4: %v, want [1 2]", idx.Seqs("t1"))
	}

	idx.Clear()
	if idx.TraceCount() != 0 || idx.Seqs("t1") != nil {
		t.Fatalf("expected empty index after Clear")
	}
}

func TestServiceIndexBasicEvictionAndMapReset(t *testing.T) {
	idx := NewServiceIndex()

	// Empty service names are ignored.
	idx.Add("", parser.LevelError)
	idx.Remove("", parser.LevelError)
	if idx.Count() != 0 || idx.Summaries() != nil {
		t.Fatalf("expected empty ServiceIndex after empty service add/remove")
	}

	idx.Add("payment", parser.LevelError)
	idx.Add("auth", parser.LevelInfo)
	idx.Add("payment", parser.LevelInfo)
	idx.Add("orders", parser.LevelWarn)

	want := []ServiceSummary{
		{Name: "auth", Count: 1, ErrorCount: 0},
		{Name: "orders", Count: 1, ErrorCount: 0},
		{Name: "payment", Count: 2, ErrorCount: 1},
	}
	if got := idx.Summaries(); !slices.Equal(got, want) {
		t.Fatalf("Summaries() = %+v, want %+v", got, want)
	}

	// Evict payment error -> count drops to 1, error count drops to 0.
	idx.Remove("payment", parser.LevelError)
	idx.Remove("missing", parser.LevelError)
	want2 := []ServiceSummary{
		{Name: "auth", Count: 1, ErrorCount: 0},
		{Name: "orders", Count: 1, ErrorCount: 0},
		{Name: "payment", Count: 1, ErrorCount: 0},
	}
	if got := idx.Summaries(); !slices.Equal(got, want2) {
		t.Fatalf("Summaries() after remove = %+v, want %+v", got, want2)
	}

	// Removing last entry deletes key.
	idx.Remove("payment", parser.LevelInfo)
	if idx.Count() != 2 {
		t.Fatalf("Count() = %d, want 2", idx.Count())
	}

	// High-cardinality spike and full drain resets backing map.
	idx.Clear()
	for i := 0; i < 1200; i++ {
		idx.Add(fmt.Sprintf("svc-%04d", i), parser.LevelInfo)
	}
	if idx.Count() != 1200 {
		t.Fatalf("Count() = %d, want 1200", idx.Count())
	}
	for i := 0; i < 1200; i++ {
		idx.Remove(fmt.Sprintf("svc-%04d", i), parser.LevelInfo)
	}
	if idx.Count() != 0 || idx.peakKeys != 0 {
		t.Fatalf("after drain: count=%d peakKeys=%d, want 0/0", idx.Count(), idx.peakKeys)
	}

	// Nil receiver safety.
	var nilIdx *ServiceIndex
	nilIdx.Add("api", parser.LevelError)
	nilIdx.Remove("api", parser.LevelError)
	nilIdx.Clear()
	if nilIdx.Count() != 0 || nilIdx.Summaries() != nil {
		t.Fatal("nil ServiceIndex should return zero values")
	}
}

func TestStoreServicesEvictionResetAndConcurrency(t *testing.T) {
	s := New(Config{MaxEntries: 4, MaxBytes: DefaultMaxBytes})
	s.AppendBatch([]parser.Entry{
		{Service: "auth", Level: parser.LevelError, Message: "e1"},
		{Service: "", Level: parser.LevelError, Message: "untagged"},
		{Service: "payment", Level: parser.LevelInfo, Message: "p1"},
		{Service: "payment", Level: parser.LevelError, Message: "p2"},
	})
	want := []ServiceSummary{
		{Name: "auth", Count: 1, ErrorCount: 1},
		{Name: "payment", Count: 2, ErrorCount: 1},
	}
	if got := s.Services(); !slices.Equal(got, want) {
		t.Fatalf("Services() = %+v, want %+v", got, want)
	}

	// Pushing 2 more evicts seq 1 (auth error) and seq 2 (untagged).
	s.AppendBatch([]parser.Entry{
		{Service: "orders", Level: parser.LevelInfo, Message: "o1"},
		{Service: "orders", Level: parser.LevelError, Message: "o2"},
	})
	wantAfterEvict := []ServiceSummary{
		{Name: "orders", Count: 2, ErrorCount: 1},
		{Name: "payment", Count: 2, ErrorCount: 1},
	}
	if got := s.Services(); !slices.Equal(got, wantAfterEvict) {
		t.Fatalf("Services() after count eviction = %+v, want %+v", got, wantAfterEvict)
	}

	// Byte eviction clears prior services.
	small := parser.Entry{Service: "api", Level: parser.LevelInfo, Message: "ok", Raw: "ok"}
	maxBytes := EstimateEntryBytes(small)*2 + 10
	bs := New(Config{MaxEntries: 20, MaxBytes: maxBytes})
	bs.Append(small)
	bs.Append(parser.Entry{Service: "huge", Level: parser.LevelError, Message: strings.Repeat("x", int(maxBytes)+200), Raw: "big"})
	wantByteEvict := []ServiceSummary{
		{Name: "huge", Count: 1, ErrorCount: 1},
	}
	if got := bs.Services(); !slices.Equal(got, wantByteEvict) {
		t.Fatalf("Services() after byte eviction = %+v, want %+v", got, wantByteEvict)
	}

	// Reset clears services.
	s.Reset()
	if got := s.Services(); got != nil {
		t.Fatalf("Services() after Reset = %+v, want nil", got)
	}

	// Concurrent append + Services reads stay race-free.
	cs := New(Config{MaxEntries: 16})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			cs.Append(parser.Entry{
				Service: fmt.Sprintf("svc-%d", i%5),
				Level:   parser.LevelError,
				Message: "msg",
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = cs.Services()
		}
	}()
	wg.Wait()
}

func TestErrorIndexNextPrevEvictionAndClear(t *testing.T) {
	var nilIdx *ErrorIndex
	if seq, wrapped, found := nilIdx.Next(0, 0); found || wrapped || seq != 0 {
		t.Fatalf("nil Next = (%d, %v, %v), want (0, false, false)", seq, wrapped, found)
	}
	if seq, wrapped, found := nilIdx.Prev(0, 0); found || wrapped || seq != 0 {
		t.Fatalf("nil Prev = (%d, %v, %v), want (0, false, false)", seq, wrapped, found)
	}

	idx := NewErrorIndex()
	idx.Add(0) // ignored
	if idx.Count() != 0 {
		t.Fatalf("Count after Add(0) = %d, want 0", idx.Count())
	}
	if _, _, found := idx.Next(5, 0); found {
		t.Fatal("empty Next should report found=false")
	}
	if _, _, found := idx.Prev(5, 0); found {
		t.Fatal("empty Prev should report found=false")
	}

	// Single error at seq 20.
	idx.Add(20)
	if seq, wrapped, found := idx.Next(10, 0); !found || wrapped || seq != 20 {
		t.Fatalf("single Next(10) = (%d, %v, %v), want (20, false, true)", seq, wrapped, found)
	}
	if seq, wrapped, found := idx.Next(20, 0); !found || wrapped || seq != 20 {
		t.Fatalf("single Next(20) = (%d, %v, %v), want (20, false, true)", seq, wrapped, found)
	}
	if seq, wrapped, found := idx.Next(25, 0); !found || !wrapped || seq != 20 {
		t.Fatalf("single Next(25) = (%d, %v, %v), want (20, true, true)", seq, wrapped, found)
	}
	if seq, wrapped, found := idx.Prev(25, 0); !found || wrapped || seq != 20 {
		t.Fatalf("single Prev(25) = (%d, %v, %v), want (20, false, true)", seq, wrapped, found)
	}
	if seq, wrapped, found := idx.Prev(20, 0); !found || wrapped || seq != 20 {
		t.Fatalf("single Prev(20) = (%d, %v, %v), want (20, false, true)", seq, wrapped, found)
	}
	if seq, wrapped, found := idx.Prev(10, 0); !found || !wrapped || seq != 20 {
		t.Fatalf("single Prev(10) = (%d, %v, %v), want (20, true, true)", seq, wrapped, found)
	}

	// Multiple errors: [10, 20, 30].
	idx.Clear()
	idx.Add(10)
	idx.Add(20)
	idx.Add(30)

	if seq, wrapped, found := idx.Next(10, 0); !found || wrapped || seq != 20 {
		t.Fatalf("Next(10) = (%d, %v, %v), want (20, false, true)", seq, wrapped, found)
	}
	if seq, wrapped, found := idx.Next(15, 0); !found || wrapped || seq != 20 {
		t.Fatalf("Next(15) = (%d, %v, %v), want (20, false, true)", seq, wrapped, found)
	}
	if seq, wrapped, found := idx.Next(30, 0); !found || !wrapped || seq != 10 {
		t.Fatalf("Next(30) = (%d, %v, %v), want (10, true, true)", seq, wrapped, found)
	}
	if seq, wrapped, found := idx.Prev(30, 0); !found || wrapped || seq != 20 {
		t.Fatalf("Prev(30) = (%d, %v, %v), want (20, false, true)", seq, wrapped, found)
	}
	if seq, wrapped, found := idx.Prev(10, 0); !found || !wrapped || seq != 30 {
		t.Fatalf("Prev(10) = (%d, %v, %v), want (30, true, true)", seq, wrapped, found)
	}
	if seq, wrapped, found := idx.Prev(0, 0); !found || wrapped || seq != 30 {
		t.Fatalf("Prev(0) = (%d, %v, %v), want (30, false, true)", seq, wrapped, found)
	}

	// Pause cap maxSeq = 20 restricts visible errors to [10, 20].
	if seq, wrapped, found := idx.Next(20, 20); !found || !wrapped || seq != 10 {
		t.Fatalf("Next(20, max=20) = (%d, %v, %v), want (10, true, true)", seq, wrapped, found)
	}
	if seq, wrapped, found := idx.Prev(10, 20); !found || !wrapped || seq != 20 {
		t.Fatalf("Prev(10, max=20) = (%d, %v, %v), want (20, true, true)", seq, wrapped, found)
	}
	if _, _, found := idx.Next(0, 5); found {
		t.Fatal("Next with maxSeq below all errors should report found=false")
	}

	// FIFO eviction removes head cleanly.
	idx.Remove(10)
	if idx.Count() != 2 {
		t.Fatalf("Count after Remove(10) = %d, want 2", idx.Count())
	}
	if seq, wrapped, found := idx.Next(30, 0); !found || !wrapped || seq != 20 {
		t.Fatalf("after evicting 10, Next(30) = (%d, %v, %v), want (20, true, true)", seq, wrapped, found)
	}

	idx.Clear()
	if idx.Count() != 0 {
		t.Fatalf("Count after Clear = %d, want 0", idx.Count())
	}
}

func TestStoreResolveTraceID(t *testing.T) {
	var nilIdx *CorrelationIndex
	if id, amb := nilIdx.MatchTraceID("abc"); id != "" || amb != nil {
		t.Fatalf("nil MatchTraceID = (%q, %v), want empty", id, amb)
	}

	s := New(Config{MaxEntries: 4, MaxBytes: DefaultMaxBytes})
	s.AppendBatch([]parser.Entry{
		{TraceID: "76f3cc95746c1855ec16566f5ebff4b0", Message: "m1"},
		{TraceID: "76f3aaaa111122223333444455556666", Message: "m2"},
		{TraceID: "f689", Message: "m3"},
		{TraceID: "f6891234", Message: "m4"},
	})

	// Empty query matches nothing.
	if id, amb := s.ResolveTraceID(""); id != "" || amb != nil {
		t.Fatalf("ResolveTraceID(\"\") = (%q, %v), want empty", id, amb)
	}

	// Exact match wins even when another trace shares the same prefix.
	if id, amb := s.ResolveTraceID("f689"); id != "f689" || amb != nil {
		t.Fatalf("ResolveTraceID(\"f689\") = (%q, %v), want (\"f689\", nil)", id, amb)
	}

	// Unambiguous partial prefix resolves to full trace ID.
	if id, amb := s.ResolveTraceID("76f3cc95"); id != "76f3cc95746c1855ec16566f5ebff4b0" || amb != nil {
		t.Fatalf("ResolveTraceID(\"76f3cc95\") = (%q, %v)", id, amb)
	}

	// Ambiguous prefix returns sorted candidates.
	id, amb := s.ResolveTraceID("76f3")
	wantAmb := []string{
		"76f3aaaa111122223333444455556666",
		"76f3cc95746c1855ec16566f5ebff4b0",
	}
	if id != "" || !slices.Equal(amb, wantAmb) {
		t.Fatalf("ResolveTraceID(\"76f3\") = (%q, %v), want (\"\", %v)", id, amb, wantAmb)
	}

	// Missing trace returns empty id and nil candidates.
	if id, amb := s.ResolveTraceID("deadbeef"); id != "" || amb != nil {
		t.Fatalf("ResolveTraceID(\"deadbeef\") = (%q, %v), want empty", id, amb)
	}

	// After FIFO eviction of "76f3cc95...", "76f3" uniquely resolves to "76f3aaaa...".
	s.Append(parser.Entry{TraceID: "abcd1234", Message: "m5"})
	if id, amb := s.ResolveTraceID("76f3"); id != "76f3aaaa111122223333444455556666" || amb != nil {
		t.Fatalf("after eviction ResolveTraceID(\"76f3\") = (%q, %v)", id, amb)
	}
}
