package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

func makeEntry(msg, traceID string) parser.Entry {
	return parser.Entry{
		Message: msg,
		TraceID: traceID,
		Raw:     msg,
	}
}

func TestRingBufferDefaultsAndNilSafety(t *testing.T) {
	r := NewRingBuffer(0, 0)
	if r.Cap() != DefaultMaxEntries {
		t.Fatalf("Cap() = %d, want %d", r.Cap(), DefaultMaxEntries)
	}
	if r.MaxBytes() != DefaultMaxBytes {
		t.Fatalf("MaxBytes() = %d, want %d", r.MaxBytes(), DefaultMaxBytes)
	}
	if r.Len() != 0 || r.Bytes() != 0 || r.OldestSeq() != 0 || r.NewestSeq() != 0 {
		t.Fatalf("empty ring state unexpected: len=%d bytes=%d oldest=%d newest=%d",
			r.Len(), r.Bytes(), r.OldestSeq(), r.NewestSeq())
	}

	rNeg := NewRingBuffer(-5, -100)
	if rNeg.Cap() != DefaultMaxEntries || rNeg.MaxBytes() != DefaultMaxBytes {
		t.Fatalf("negative defaults = (%d, %d), want (%d, %d)",
			rNeg.Cap(), rNeg.MaxBytes(), DefaultMaxEntries, DefaultMaxBytes)
	}

	var nilRing *RingBuffer
	if nilRing.Len() != 0 || nilRing.Cap() != 0 || nilRing.Bytes() != 0 || nilRing.MaxBytes() != 0 {
		t.Fatal("nil ring getters should return zero")
	}
	if nilRing.OldestSeq() != 0 || nilRing.NewestSeq() != 0 {
		t.Fatal("nil ring seqs should return zero")
	}
	if _, ok := nilRing.Get(1); ok {
		t.Fatal("nil ring Get should return false")
	}
	if _, ok := nilRing.At(0); ok {
		t.Fatal("nil ring At should return false")
	}
	if got := nilRing.Slice(0, 5); got != nil {
		t.Fatalf("nil ring Slice = %v, want nil", got)
	}
	nilRing.Clear() // must not panic
}

func TestRingBufferWraparoundAndCountEviction(t *testing.T) {
	const maxEntries = 5
	r := NewRingBuffer(maxEntries, DefaultMaxBytes)

	var evicted []Eviction
	for i := 1; i <= 18; i++ {
		stored := r.Push(makeEntry(fmt.Sprintf("msg-%d", i), "t1"), func(ev Eviction) {
			evicted = append(evicted, ev)
		})
		if stored.Seq != uint64(i) {
			t.Fatalf("push %d: Seq = %d, want %d", i, stored.Seq, i)
		}
	}

	if r.Len() != maxEntries {
		t.Fatalf("Len() = %d, want %d", r.Len(), maxEntries)
	}
	if r.OldestSeq() != 14 || r.NewestSeq() != 18 {
		t.Fatalf("range = [%d, %d], want [14, 18]", r.OldestSeq(), r.NewestSeq())
	}
	if len(evicted) != 13 {
		t.Fatalf("evicted len = %d, want 13", len(evicted))
	}
	for i, ev := range evicted {
		wantSeq := uint64(i + 1)
		if ev.Entry.Seq != wantSeq {
			t.Fatalf("evicted[%d].Seq = %d, want %d", i, ev.Entry.Seq, wantSeq)
		}
		if ev.Reason != EvictByCount {
			t.Fatalf("evicted[%d].Reason = %v, want EvictByCount", i, ev.Reason)
		}
	}

	// Evicted seqs and future seqs return false.
	for _, seq := range []uint64{0, 1, 13, 19, 100} {
		if _, ok := r.Get(seq); ok {
			t.Errorf("Get(%d) = true, want false", seq)
		}
	}

	// Live seqs and logical indices match.
	var wantBytes int64
	for i := 0; i < maxEntries; i++ {
		wantSeq := uint64(14 + i)
		wantMsg := fmt.Sprintf("msg-%d", wantSeq)

		bySeq, ok := r.Get(wantSeq)
		if !ok || bySeq.Entry.Message != wantMsg {
			t.Fatalf("Get(%d) = (%+v, %v), want message %q", wantSeq, bySeq, ok, wantMsg)
		}
		byIdx, ok := r.At(i)
		if !ok || byIdx.Seq != wantSeq || byIdx.Entry.Message != wantMsg {
			t.Fatalf("At(%d) = (%+v, %v), want seq %d msg %q", i, byIdx, ok, wantSeq, wantMsg)
		}
		wantBytes += bySeq.Bytes
	}
	if r.Bytes() != wantBytes {
		t.Fatalf("Bytes() = %d, want %d", r.Bytes(), wantBytes)
	}

	// Out-of-bounds At.
	if _, ok := r.At(-1); ok {
		t.Error("At(-1) = true, want false")
	}
	if _, ok := r.At(maxEntries); ok {
		t.Error("At(maxEntries) = true, want false")
	}
}

func TestRingBufferLazyGrowthAcrossWraparound(t *testing.T) {
	// maxEntries > initialRingCap (1024) forces multiple lazy doublings.
	const maxEntries = 2500
	r := NewRingBuffer(maxEntries, DefaultMaxBytes)

	// Trigger byte eviction before growth so head > 0 when grow() runs.
	smallCap := NewRingBuffer(3000, 10_000)
	for i := 0; i < 40; i++ {
		smallCap.Push(makeEntry(strings.Repeat("x", 400), ""), nil)
	}
	// Now push many tiny entries to exceed initial cap and trigger grow with head != 0.
	// Use a dedicated ring with larger byte cap after first wrap.
	rWrap := NewRingBuffer(2050, 2<<20)
	for i := 1; i <= 2500; i++ {
		rWrap.Push(makeEntry(fmt.Sprintf("e-%d", i), ""), nil)
	}
	if rWrap.Len() != 2050 {
		t.Fatalf("rWrap.Len() = %d, want 2050", rWrap.Len())
	}
	if rWrap.OldestSeq() != 451 || rWrap.NewestSeq() != 2500 {
		t.Fatalf("rWrap range = [%d, %d], want [451, 2500]", rWrap.OldestSeq(), rWrap.NewestSeq())
	}
	for i := 0; i < rWrap.Len(); i++ {
		got, ok := rWrap.At(i)
		wantSeq := uint64(451 + i)
		if !ok || got.Seq != wantSeq {
			t.Fatalf("rWrap.At(%d) = (%d, %v), want %d", i, got.Seq, ok, wantSeq)
		}
	}

	// Also test simple growth on r up to maxEntries.
	for i := 1; i <= maxEntries; i++ {
		r.Push(makeEntry(fmt.Sprintf("m-%d", i), ""), nil)
	}
	if r.Len() != maxEntries {
		t.Fatalf("r.Len() = %d, want %d", r.Len(), maxEntries)
	}
	if got, ok := r.Get(1); !ok || got.Entry.Message != "m-1" {
		t.Fatalf("r.Get(1) = (%+v, %v), want m-1", got, ok)
	}
	if got, ok := r.Get(uint64(maxEntries)); !ok || got.Entry.Message != fmt.Sprintf("m-%d", maxEntries) {
		t.Fatalf("r.Get(%d) = (%+v, %v)", maxEntries, got, ok)
	}
}

func TestRingBufferGrowWithNonZeroHead(t *testing.T) {
	// Force eviction by bytes while len(buf) == initialRingCap (1024), moving head > 0,
	// then grow past initialRingCap with small entries that fit in maxBytes.
	smallEntry := makeEntry("s", "")
	smallBytes := EstimateEntryBytes(smallEntry)
	// Choose maxBytes so 1200 small entries fit, while 2 huge entries force head > 0.
	maxBytes := smallBytes * 1300
	r := NewRingBuffer(1500, maxBytes)

	huge := makeEntry(strings.Repeat("H", int(maxBytes/2)), "")
	r.Push(huge, nil)
	r.Push(huge, nil) // evicts first huge entry, advancing head to 1

	if r.head == 0 {
		t.Fatalf("expected non-zero head after byte eviction, got head=0")
	}

	// Push 1100 small entries -> evicts remaining huge entry, then wraps and grows past 1024.
	var lastSeq uint64
	for i := 0; i < 1100; i++ {
		s := r.Push(makeEntry(fmt.Sprintf("s-%d", i), ""), nil)
		lastSeq = s.Seq
	}
	if r.Len() != 1100 {
		t.Fatalf("Len() = %d, want 1100", r.Len())
	}
	firstExpected := lastSeq - 1100 + 1
	if r.OldestSeq() != firstExpected {
		t.Fatalf("OldestSeq() = %d, want %d", r.OldestSeq(), firstExpected)
	}
	for i := 0; i < r.Len(); i++ {
		got, ok := r.At(i)
		if !ok || got.Seq != firstExpected+uint64(i) || got.Entry.Message != fmt.Sprintf("s-%d", i) {
			t.Fatalf("At(%d) = (%d, %q, %v), want (%d, %q)", i, got.Seq, got.Entry.Message, ok, firstExpected+uint64(i), fmt.Sprintf("s-%d", i))
		}
	}
}

func TestRingBufferByteCapAndOversizedSingleEntry(t *testing.T) {
	small := makeEntry("ok", "t-small")
	smallBytes := EstimateEntryBytes(small)

	// Allow 3 small entries, but not 4.
	maxBytes := smallBytes*3 + 10
	r := NewRingBuffer(100, maxBytes)

	var reasons []EvictReason
	var evictedSeqs []uint64
	onEvict := func(ev Eviction) {
		reasons = append(reasons, ev.Reason)
		evictedSeqs = append(evictedSeqs, ev.Entry.Seq)
	}

	for i := 0; i < 3; i++ {
		r.Push(small, onEvict)
	}
	if len(reasons) != 0 || r.Len() != 3 || r.Bytes() != smallBytes*3 {
		t.Fatalf("after 3 small: len=%d bytes=%d evictions=%d", r.Len(), r.Bytes(), len(reasons))
	}

	// 4th small entry triggers 1 EvictByBytes.
	r.Push(small, onEvict)
	if len(reasons) != 1 || reasons[0] != EvictByBytes || evictedSeqs[0] != 1 {
		t.Fatalf("after 4th small: reasons=%v seqs=%v", reasons, evictedSeqs)
	}
	if r.Len() != 3 || r.OldestSeq() != 2 || r.NewestSeq() != 4 {
		t.Fatalf("after 4th small: len=%d range=[%d,%d]", r.Len(), r.OldestSeq(), r.NewestSeq())
	}

	// Push an oversized single entry (> maxBytes): evicts all 3 live entries and
	// stays as the sole live entry.
	huge := makeEntry(strings.Repeat("Z", int(maxBytes)+200), "t-huge")
	hugeBytes := EstimateEntryBytes(huge)
	if hugeBytes <= maxBytes {
		t.Fatalf("test setup error: hugeBytes=%d <= maxBytes=%d", hugeBytes, maxBytes)
	}

	storedHuge := r.Push(huge, onEvict)
	if storedHuge.Seq != 5 {
		t.Fatalf("huge seq = %d, want 5", storedHuge.Seq)
	}
	if r.Len() != 1 || r.Bytes() != hugeBytes || r.OldestSeq() != 5 || r.NewestSeq() != 5 {
		t.Fatalf("after huge: len=%d bytes=%d range=[%d,%d]", r.Len(), r.Bytes(), r.OldestSeq(), r.NewestSeq())
	}
	if len(evictedSeqs) != 4 { // seq 1 earlier + seqs 2, 3, 4 now
		t.Fatalf("evictedSeqs = %v, want [1 2 3 4]", evictedSeqs)
	}
	if got, ok := r.Get(5); !ok || got.Entry.TraceID != "t-huge" {
		t.Fatalf("Get(5) = (%+v, %v), want t-huge", got, ok)
	}

	// Next small push evicts the oversized entry and restores Bytes() <= maxBytes.
	r.Push(small, onEvict)
	if r.Len() != 1 || r.Bytes() != smallBytes || r.OldestSeq() != 6 || r.NewestSeq() != 6 {
		t.Fatalf("after recovery push: len=%d bytes=%d range=[%d,%d]", r.Len(), r.Bytes(), r.OldestSeq(), r.NewestSeq())
	}
	if len(evictedSeqs) != 5 || evictedSeqs[4] != 5 || reasons[4] != EvictByBytes {
		t.Fatalf("expected seq 5 EvictByBytes, got seqs=%v reasons=%v", evictedSeqs, reasons)
	}
	if _, ok := r.Get(5); ok {
		t.Fatal("oversized seq 5 should be evicted")
	}
}

func TestRingBufferSliceAndClear(t *testing.T) {
	r := NewRingBuffer(4, DefaultMaxBytes)
	if got := r.Slice(0, 2); got != nil {
		t.Fatalf("empty Slice = %v, want nil", got)
	}

	// Push 6 so buffer wraps: live seqs [3, 4, 5, 6] with head = 2.
	for i := 1; i <= 6; i++ {
		r.Push(makeEntry(fmt.Sprintf("m%d", i), ""), nil)
	}

	// Full slice across wraparound.
	all := r.Slice(0, 4)
	if len(all) != 4 || all[0].Seq != 3 || all[1].Seq != 4 || all[2].Seq != 5 || all[3].Seq != 6 {
		t.Fatalf("Slice(0, 4) = %+v", all)
	}

	// Clamped bounds and reversed bounds.
	clamped := r.Slice(-10, 100)
	if len(clamped) != 4 || clamped[0].Seq != 3 || clamped[3].Seq != 6 {
		t.Fatalf("clamped Slice = %+v", clamped)
	}
	mid := r.Slice(1, 3)
	if len(mid) != 2 || mid[0].Seq != 4 || mid[1].Seq != 5 {
		t.Fatalf("Slice(1, 3) = %+v", mid)
	}
	if rev := r.Slice(3, 1); rev != nil {
		t.Fatalf("reversed Slice = %v, want nil", rev)
	}
	if eq := r.Slice(2, 2); eq != nil {
		t.Fatalf("empty range Slice = %v, want nil", eq)
	}

	// Clear resets live entries and keeps Seq monotonic.
	r.Clear()
	if r.Len() != 0 || r.Bytes() != 0 || r.OldestSeq() != 0 || r.NewestSeq() != 0 {
		t.Fatalf("after Clear: len=%d bytes=%d range=[%d,%d]", r.Len(), r.Bytes(), r.OldestSeq(), r.NewestSeq())
	}
	if _, ok := r.Get(6); ok {
		t.Fatal("Get(6) after Clear should return false")
	}
	next := r.Push(makeEntry("after-clear", ""), nil)
	if next.Seq != 7 {
		t.Fatalf("first Seq after Clear = %d, want 7 (monotonic)", next.Seq)
	}
}

func TestEstimateEntryBytes(t *testing.T) {
	empty := EstimateEntryBytes(parser.Entry{})
	if empty != entryBaseBytes {
		t.Fatalf("empty entry bytes = %d, want %d", empty, entryBaseBytes)
	}

	nested := parser.Entry{
		Service: "api",
		Message: "hello",
		Raw:     strings.Repeat("a", 1000),
		Fields: map[string]any{
			"k1": "value-1",
			"k2": json.Number("12345"),
			"k3": []any{"item", map[string]any{"inner": strings.Repeat("b", 500)}},
			"k4": nil,
			"k5": true,
		},
	}
	est := EstimateEntryBytes(nested)
	if est < 1500+entryBaseBytes {
		t.Fatalf("nested EstimateEntryBytes = %d, expected > %d", est, 1500+entryBaseBytes)
	}

	// Deeply nested structure should terminate cleanly without stack overflow.
	deep := map[string]any{"leaf": "ok"}
	for i := 0; i < 64; i++ {
		deep = map[string]any{"next": deep}
	}
	if deepEst := EstimateEntryBytes(parser.Entry{Fields: deep}); deepEst <= entryBaseBytes {
		t.Fatalf("deep EstimateEntryBytes = %d, want > %d", deepEst, entryBaseBytes)
	}
}
