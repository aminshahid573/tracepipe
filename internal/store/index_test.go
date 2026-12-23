package store

import (
	"fmt"
	"slices"
	"testing"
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
