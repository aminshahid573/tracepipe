package store

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

func TestSparklineSamplerBucketingAndPureDecay(t *testing.T) {
	base := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	s := NewSparklineSampler()

	// Empty sampler returns zero snapshot.
	if snap := s.Snapshot(base); snap.WindowTotal != 0 || snap.WindowError != 0 || snap.MaxTotal != 0 {
		t.Fatalf("empty snapshot = %+v, want zero", snap)
	}

	// Record 3 info + 1 error at t=0, and 2 errors at t=5s.
	s.Record(base, false)
	s.Record(base.Add(200*time.Millisecond), false)
	s.Record(base.Add(500*time.Millisecond), false)
	s.Record(base.Add(900*time.Millisecond), true)
	s.Record(base.Add(5*time.Second), true)
	s.Record(base.Add(5*time.Second+100*time.Millisecond), true)

	// Snapshot at t=5s: t=0 is at index 54, t=5s is at index 59.
	snap := s.Snapshot(base.Add(5 * time.Second))
	if snap.WindowTotal != 6 || snap.WindowError != 3 || snap.MaxTotal != 4 || snap.MaxError != 2 {
		t.Fatalf("t=5s summary = total:%d err:%d maxT:%d maxE:%d, want 6/3/4/2",
			snap.WindowTotal, snap.WindowError, snap.MaxTotal, snap.MaxError)
	}
	if snap.Buckets[54] != (SparklineBucket{Total: 4, Errors: 1}) {
		t.Errorf("Buckets[54] = %+v, want {4,1}", snap.Buckets[54])
	}
	if snap.Buckets[59] != (SparklineBucket{Total: 2, Errors: 2}) {
		t.Errorf("Buckets[59] = %+v, want {2,2}", snap.Buckets[59])
	}

	// Verify Snapshot is strictly pure (does not mutate internal state):
	// querying t=35s decays the returned snapshot without mutating sampler state,
	// so querying t=5s again still returns the identical snapshot.
	beforeHeadIdx := s.headIdx
	beforeHeadSec := s.headSec
	beforeBuckets := s.buckets

	decayed := s.Snapshot(base.Add(35 * time.Second))
	if decayed.Buckets[24] != (SparklineBucket{Total: 4, Errors: 1}) {
		t.Errorf("t=35s Buckets[24] = %+v, want {4,1}", decayed.Buckets[24])
	}
	if decayed.Buckets[29] != (SparklineBucket{Total: 2, Errors: 2}) {
		t.Errorf("t=35s Buckets[29] = %+v, want {2,2}", decayed.Buckets[29])
	}
	if decayed.Buckets[59] != (SparklineBucket{}) {
		t.Errorf("t=35s Buckets[59] = %+v, want zero", decayed.Buckets[59])
	}
	if s.headIdx != beforeHeadIdx || s.headSec != beforeHeadSec || s.buckets != beforeBuckets {
		t.Fatal("Snapshot mutated SparklineSampler internal state")
	}

	// At t=60s: t=0 has aged out (age=60), t=5s remains at index 4.
	partial := s.Snapshot(base.Add(60 * time.Second))
	if partial.WindowTotal != 2 || partial.WindowError != 2 {
		t.Fatalf("t=60s summary = total:%d err:%d, want 2/2", partial.WindowTotal, partial.WindowError)
	}
	if partial.Buckets[4] != (SparklineBucket{Total: 2, Errors: 2}) {
		t.Errorf("t=60s Buckets[4] = %+v, want {2,2}", partial.Buckets[4])
	}

	// At t=65s: all events aged out (shift == 60).
	expired := s.Snapshot(base.Add(65 * time.Second))
	if expired.WindowTotal != 0 || expired.WindowError != 0 || expired.MaxTotal != 0 {
		t.Fatalf("t=65s summary = %+v, want zero", expired)
	}
}

func TestSparklineSamplerJumpsBackwardsAndNilSafety(t *testing.T) {
	base := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	// Nil receiver safety.
	var nilSampler *SparklineSampler
	nilSampler.Record(base, true)
	nilSampler.Clear()
	if snap := nilSampler.Snapshot(base); snap.WindowTotal != 0 {
		t.Fatalf("nil Snapshot = %+v, want zero", snap)
	}

	s := NewSparklineSampler()
	s.Record(base.Add(10*time.Second), false)

	// Small backward jitter within 60 s updates historical bucket safely.
	s.Record(base.Add(7*time.Second), true)
	snap := s.Snapshot(base.Add(10 * time.Second))
	if snap.Buckets[56] != (SparklineBucket{Total: 1, Errors: 1}) || snap.Buckets[59] != (SparklineBucket{Total: 1, Errors: 0}) {
		t.Fatalf("backward jitter buckets = [56]:%+v [59]:%+v, want {1,1} and {1,0}",
			snap.Buckets[56], snap.Buckets[59])
	}

	// Snapshot with clock slightly behind headSec clamps to headSec instead of hiding data.
	behind := s.Snapshot(base.Add(8 * time.Second))
	if behind != snap {
		t.Fatalf("behind snapshot = %+v, want %+v", behind, snap)
	}

	// Very old timestamp (> 60 s behind headSec) is safely ignored.
	s.Record(base.Add(-2*time.Minute), true)
	if afterOld := s.Snapshot(base.Add(10 * time.Second)); afterOld.WindowTotal != 2 || afterOld.WindowError != 1 {
		t.Fatalf("old timestamp mutated window: %+v", afterOld)
	}

	// Large forward jump (1 year) clears ring in O(60) without hanging.
	future := base.Add(365 * 24 * time.Hour)
	s.Record(future, true)
	futureSnap := s.Snapshot(future)
	if futureSnap.WindowTotal != 1 || futureSnap.WindowError != 1 || futureSnap.Buckets[59] != (SparklineBucket{Total: 1, Errors: 1}) {
		t.Fatalf("large forward jump snapshot = %+v", futureSnap)
	}

	// Clear zeroes everything.
	s.Clear()
	if cleared := s.Snapshot(future); cleared.WindowTotal != 0 || cleared.WindowError != 0 {
		t.Fatalf("after Clear() snapshot = %+v, want zero", cleared)
	}
}

func TestSparklineSnapshotBinning(t *testing.T) {
	var empty SparklineSnapshot
	if bins := empty.Bin(0); bins != nil {
		t.Fatalf("Bin(0) = %v, want nil", bins)
	}
	if bins := empty.Bin(-5); bins != nil {
		t.Fatalf("Bin(-5) = %v, want nil", bins)
	}
	emptyBins := empty.Bin(10)
	if len(emptyBins) != 10 {
		t.Fatalf("len(empty.Bin(10)) = %d, want 10", len(emptyBins))
	}
	for i, b := range emptyBins {
		if b.Level != 0 || b.Total != 0 || b.HasErrors {
			t.Fatalf("empty bin[%d] = %+v, want zero", i, b)
		}
	}

	// Width > 60 clamps to SparklineWindow (60).
	if bins := empty.Bin(120); len(bins) != SparklineWindow {
		t.Fatalf("len(Bin(120)) = %d, want %d", len(bins), SparklineWindow)
	}

	// Build known 60 s snapshot:
	// - bin 0 (buckets 0..5): total=1 (12.5% of max 8 -> level 1)
	// - bin 1 (buckets 6..11): total=4, errors=1 (50% of max 8 -> level 4, HasErrors=true)
	// - bin 2 (buckets 12..17): total=0 (level 0)
	// - bin 9 (buckets 54..59): total=8 (100% of max 8 -> level 8)
	var snap SparklineSnapshot
	snap.Buckets[0] = SparklineBucket{Total: 1}
	snap.Buckets[6] = SparklineBucket{Total: 2}
	snap.Buckets[11] = SparklineBucket{Total: 2, Errors: 1}
	snap.Buckets[59] = SparklineBucket{Total: 8}

	bins := snap.Bin(10)
	if len(bins) != 10 {
		t.Fatalf("len(Bin(10)) = %d, want 10", len(bins))
	}
	if bins[0].Total != 1 || bins[0].Level != 1 || bins[0].HasErrors {
		t.Errorf("bin[0] = %+v, want Total:1 Level:1 HasErrors:false", bins[0])
	}
	if bins[1].Total != 4 || bins[1].Errors != 1 || bins[1].Level != 4 || !bins[1].HasErrors {
		t.Errorf("bin[1] = %+v, want Total:4 Errors:1 Level:4 HasErrors:true", bins[1])
	}
	if bins[2].Total != 0 || bins[2].Level != 0 || bins[2].HasErrors {
		t.Errorf("bin[2] = %+v, want zero", bins[2])
	}
	if bins[9].Total != 8 || bins[9].Level != 8 || bins[9].HasErrors {
		t.Errorf("bin[9] = %+v, want Total:8 Level:8 HasErrors:false", bins[9])
	}
}

func TestStoreSparklineEvictionResetAndConcurrency(t *testing.T) {
	var nowUnix atomic.Int64
	base := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	nowUnix.Store(base.Unix())

	st := New(Config{
		MaxEntries: 4, // Small ring buffer to verify sparkline survives ring evictions.
		Now: func() time.Time {
			return time.Unix(nowUnix.Load(), 0).UTC()
		},
	})

	// Append 10 entries (6 evicted from ring buffer, all 10 counted in sparkline).
	batch := make([]parser.Entry, 10)
	for i := range batch {
		lvl := parser.LevelInfo
		if i%3 == 0 {
			lvl = parser.LevelError // i = 0, 3, 6, 9 -> 4 errors
		}
		batch[i] = parser.Entry{Level: lvl, Message: "m"}
	}
	st.AppendBatch(batch)

	if st.Len() != 4 {
		t.Fatalf("st.Len() = %d, want 4", st.Len())
	}
	snap := st.Sparkline()
	if snap.WindowTotal != 10 || snap.WindowError != 4 {
		t.Fatalf("sparkline after eviction = total:%d err:%d, want 10/4", snap.WindowTotal, snap.WindowError)
	}

	// Advance clock by 20 s without appending; Sparkline() decays purely under RLock.
	nowUnix.Store(base.Add(20 * time.Second).Unix())
	decayed := st.Sparkline()
	if decayed.WindowTotal != 10 || decayed.Buckets[39].Total != 10 || decayed.Buckets[59].Total != 0 {
		t.Fatalf("decayed snapshot = total:%d b[39]:%+v b[59]:%+v",
			decayed.WindowTotal, decayed.Buckets[39], decayed.Buckets[59])
	}

	// Concurrent writers and readers under -race.
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			lvl := parser.LevelInfo
			if i%5 == 0 {
				lvl = parser.LevelError
			}
			st.Append(parser.Entry{Level: lvl, Message: "concurrent"})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = st.Sparkline()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = st.Sparkline().Bin(10)
		}
	}()
	wg.Wait()

	// Reset clears sparkline state.
	st.Reset()
	if resetSnap := st.Sparkline(); resetSnap.WindowTotal != 0 || resetSnap.WindowError != 0 {
		t.Fatalf("after Reset() sparkline = %+v, want zero", resetSnap)
	}
}
