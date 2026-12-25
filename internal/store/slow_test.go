package store

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

func TestSlowTrackerMinThresholdIdenticalAndOutlier(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	t.Run("fewer_than_20_completed_traces_never_slow", func(t *testing.T) {
		tr := NewSlowTracker(0, 0)
		if st := tr.Snapshot(); st.Ready || st.CompletedTraces != 0 || st.IsSlow(time.Second) {
			t.Fatalf("empty snapshot = %+v, want not ready", st)
		}

		for i := 1; i < MinSlowTraces; i++ {
			dur := 50 * time.Millisecond
			if i == MinSlowTraces-1 {
				dur = 10 * time.Second
			}
			tr.Record(parser.Entry{
				TraceID:     fmt.Sprintf("tr-%02d", i),
				Time:        base.Add(time.Duration(i) * time.Second),
				HasTime:     true,
				Duration:    dur,
				HasDuration: true,
			})
		}
		st := tr.Snapshot()
		if st.Ready || st.CompletedTraces != MinSlowTraces-1 {
			t.Fatalf("19-trace snapshot = %+v, want Ready=false CompletedTraces=19", st)
		}
		if st.IsSlow(10 * time.Second) {
			t.Fatal("IsSlow(10s) = true below MinSlowTraces, want false")
		}
	})

	t.Run("20_identical_latencies_never_slow_then_one_outlier_above_p95", func(t *testing.T) {
		tr := NewSlowTracker(0, 0)
		for i := 1; i <= MinSlowTraces; i++ {
			tr.Record(parser.Entry{
				TraceID:     fmt.Sprintf("eq-%02d", i),
				Time:        base.Add(time.Duration(i) * time.Second),
				HasTime:     true,
				Duration:    100 * time.Millisecond,
				HasDuration: true,
			})
		}

		st := tr.Snapshot()
		if !st.Ready || st.CompletedTraces != MinSlowTraces || st.P95 != 100*time.Millisecond {
			t.Fatalf("20 identical snapshot = %+v, want Ready=true CompletedTraces=20 P95=100ms", st)
		}
		if st.IsSlow(100 * time.Millisecond) {
			t.Fatal("identical 100ms trace should not be flagged SLOW when p95 is 100ms")
		}
		if st.IsSlow(99 * time.Millisecond) {
			t.Fatal("99ms trace should not be flagged SLOW when p95 is 100ms")
		}

		// Add one slow outlier -> 21 traces (20x 100ms, 1x 500ms); p95 stays 100ms.
		tr.Record(parser.Entry{
			TraceID:     "outlier-1",
			Time:        base.Add(30 * time.Second),
			HasTime:     true,
			Duration:    500 * time.Millisecond,
			HasDuration: true,
		})
		st = tr.Snapshot()
		if !st.Ready || st.CompletedTraces != 21 || st.P95 != 100*time.Millisecond {
			t.Fatalf("21-trace snapshot = %+v, want Ready=true CompletedTraces=21 P95=100ms", st)
		}
		if st.IsSlow(100 * time.Millisecond) {
			t.Fatal("100ms trace should not exceed p95=100ms")
		}
		if !st.IsSlow(500 * time.Millisecond) {
			t.Fatal("500ms outlier should exceed p95=100ms and be flagged SLOW")
		}
	})

	t.Run("exactly_20_traces_with_19_fast_and_1_outlier", func(t *testing.T) {
		tr := NewSlowTracker(0, 0)
		for i := 1; i <= 19; i++ {
			tr.Record(parser.Entry{
				TraceID:     fmt.Sprintf("fast-%02d", i),
				Time:        base.Add(time.Duration(i) * time.Second),
				HasTime:     true,
				Duration:    80 * time.Millisecond,
				HasDuration: true,
			})
		}
		tr.Record(parser.Entry{
			TraceID:     "slow-20",
			Time:        base.Add(25 * time.Second),
			HasTime:     true,
			Duration:    420 * time.Millisecond,
			HasDuration: true,
		})
		st := tr.Snapshot()
		if !st.Ready || st.CompletedTraces != 20 || st.P95 != 80*time.Millisecond {
			t.Fatalf("19+1 snapshot = %+v, want Ready=true CompletedTraces=20 P95=80ms", st)
		}
		if st.IsSlow(80 * time.Millisecond) {
			t.Fatal("80ms trace should not be slow")
		}
		if !st.IsSlow(420 * time.Millisecond) {
			t.Fatal("420ms trace should be slow above 80ms p95")
		}
	})
}

func TestSlowTrackerMultiSpanInPlaceUpdateAndCompletionRules(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	tr := NewSlowTracker(50, 50)

	// Empty TraceID entries are ignored.
	tr.Record(parser.Entry{Time: base, HasTime: true, Duration: 999 * time.Millisecond, HasDuration: true})
	if tr.CompletedCount() != 0 || tr.PendingCount() != 0 {
		t.Fatalf("empty TraceID mutated tracker: completed=%d pending=%d", tr.CompletedCount(), tr.PendingCount())
	}

	// Single point marker without duration stays pending (not completed).
	tr.Record(parser.Entry{TraceID: "ts-only", Time: base, HasTime: true})
	if tr.CompletedCount() != 0 || tr.PendingCount() != 1 {
		t.Fatalf("single point marker: completed=%d pending=%d, want 0/1", tr.CompletedCount(), tr.PendingCount())
	}

	// Second timestamped entry promotes ts-only from pending to completed (dur = 250ms).
	tr.Record(parser.Entry{TraceID: "ts-only", Time: base.Add(250 * time.Millisecond), HasTime: true})
	if tr.CompletedCount() != 1 || tr.PendingCount() != 0 {
		t.Fatalf("promoted ts-only: completed=%d pending=%d, want 1/0", tr.CompletedCount(), tr.PendingCount())
	}

	// Multi-span trace with child arriving before root counts once and updates in-place.
	tr.Record(parser.Entry{
		TraceID:     "multi",
		Time:        base.Add(45 * time.Millisecond),
		HasTime:     true,
		Duration:    35 * time.Millisecond,
		HasDuration: true,
	})
	tr.Record(parser.Entry{
		TraceID:      "multi",
		StartTime:    base,
		HasStartTime: true,
		Time:         base.Add(620 * time.Millisecond),
		HasTime:      true,
		Duration:     620 * time.Millisecond,
		HasDuration:  true,
	})
	if tr.CompletedCount() != 2 {
		t.Fatalf("multi-span trace counted as %d completed traces, want 2 total", tr.CompletedCount())
	}

	// Untimed duration-only and negative-duration entries never panic.
	tr.Record(parser.Entry{TraceID: "dur-only", Duration: 150 * time.Millisecond, HasDuration: true})
	tr.Record(parser.Entry{TraceID: "neg-dur", Duration: -50 * time.Millisecond, HasDuration: true})
	if tr.CompletedCount() != 4 {
		t.Fatalf("completed = %d, want 4", tr.CompletedCount())
	}

	// Fill 16 more fast traces (20ms) to reach 20 total; sorted durations include
	// 16x 20ms, 1x 0ms (neg-dur), 1x 150ms (dur-only), 1x 250ms (ts-only), 1x 620ms (multi).
	// Rank index for n=20 is 18 -> 250ms, so only 620ms exceeds p95!
	for i := 0; i < 16; i++ {
		tr.Record(parser.Entry{
			TraceID:     fmt.Sprintf("pad-%02d", i),
			Time:        base.Add(time.Duration(i+1) * time.Second),
			HasTime:     true,
			Duration:    20 * time.Millisecond,
			HasDuration: true,
		})
	}
	st := tr.Snapshot()
	if !st.Ready || st.CompletedTraces != 20 || st.P95 != 250*time.Millisecond {
		t.Fatalf("multi-shape snapshot = %+v, want Ready=true CompletedTraces=20 P95=250ms", st)
	}
	if !st.IsSlow(620 * time.Millisecond) {
		t.Fatal("620ms multi-span trace should be slow above 250ms p95")
	}
	if st.IsSlow(250 * time.Millisecond) {
		t.Fatal("250ms trace at p95 should not be slow")
	}
}

func TestSlowTrackerRollingWindowEviction(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	// Window of 20 completed traces.
	tr := NewSlowTracker(MinSlowTraces, 64)

	// Insert 20 slow traces (500ms) -> p95 = 500ms.
	for i := 0; i < 20; i++ {
		tr.Record(parser.Entry{
			TraceID:     fmt.Sprintf("slow-%02d", i),
			Time:        base.Add(time.Duration(i) * time.Second),
			HasTime:     true,
			Duration:    500 * time.Millisecond,
			HasDuration: true,
		})
	}
	if st := tr.Snapshot(); !st.Ready || st.P95 != 500*time.Millisecond {
		t.Fatalf("initial slow window = %+v, want P95=500ms", st)
	}

	// Push 19 fast traces (50ms): window now has 19x 50ms + 1x 500ms -> p95 drops to 50ms!
	for i := 0; i < 19; i++ {
		tr.Record(parser.Entry{
			TraceID:     fmt.Sprintf("fast-%02d", i),
			Time:        base.Add(time.Duration(100+i) * time.Second),
			HasTime:     true,
			Duration:    50 * time.Millisecond,
			HasDuration: true,
		})
	}
	st := tr.Snapshot()
	if st.CompletedTraces != 20 || st.P95 != 50*time.Millisecond {
		t.Fatalf("rolled window = %+v, want CompletedTraces=20 P95=50ms", st)
	}
	if !st.IsSlow(500 * time.Millisecond) {
		t.Fatal("500ms trace should now be flagged slow above rolled 50ms p95")
	}
}

func TestSlowTrackerPendingCapUnderUniqueTraceIDFlood(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	const pendingCap = 16
	tr := NewSlowTracker(MinSlowTraces, pendingCap)
	if tr.PendingCap() != pendingCap || tr.WindowSize() != MinSlowTraces {
		t.Fatalf("caps = (window=%d, pending=%d), want (%d, %d)", tr.WindowSize(), tr.PendingCap(), MinSlowTraces, pendingCap)
	}

	// Flood 500 unique single-line point-marker trace IDs (incomplete).
	const floodCount = 500
	for i := 0; i < floodCount; i++ {
		tr.Record(parser.Entry{
			TraceID: fmt.Sprintf("flood-%04d", i),
			Time:    base.Add(time.Duration(i) * time.Millisecond),
			HasTime: true,
		})
		if tr.PendingCount() > pendingCap {
			t.Fatalf("at i=%d: PendingCount()=%d exceeded cap %d", i, tr.PendingCount(), pendingCap)
		}
	}

	if tr.PendingCount() != pendingCap {
		t.Fatalf("after flood: PendingCount()=%d, want %d", tr.PendingCount(), pendingCap)
	}
	if tr.CompletedCount() != 0 {
		t.Fatalf("after incomplete flood: CompletedCount()=%d, want 0", tr.CompletedCount())
	}

	// An evicted old trace ID (flood-0000) arriving again starts fresh as a
	// single pending entry rather than completing immediately.
	tr.Record(parser.Entry{
		TraceID: "flood-0000",
		Time:    base.Add(10 * time.Second),
		HasTime: true,
	})
	if tr.CompletedCount() != 0 || tr.PendingCount() != pendingCap {
		t.Fatalf("re-seeing evicted flood-0000: completed=%d pending=%d, want 0/%d",
			tr.CompletedCount(), tr.PendingCount(), pendingCap)
	}

	// A recent retained pending trace ID (flood-0499) arriving with a second
	// timestamp DOES promote cleanly from pending to completed!
	tr.Record(parser.Entry{
		TraceID: "flood-0499",
		Time:    base.Add(12 * time.Second),
		HasTime: true,
	})
	if tr.CompletedCount() != 1 || tr.PendingCount() != pendingCap-1 {
		t.Fatalf("completing retained flood-0499: completed=%d pending=%d, want 1/%d",
			tr.CompletedCount(), tr.PendingCount(), pendingCap-1)
	}

	// Clear resets both completed and pending state cleanly.
	tr.Clear()
	if tr.CompletedCount() != 0 || tr.PendingCount() != 0 {
		t.Fatalf("after Clear: completed=%d pending=%d, want 0/0", tr.CompletedCount(), tr.PendingCount())
	}
}

func TestTraceDurationMatchesTrackerRules(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	if _, ok := TraceDuration(nil); ok {
		t.Fatal("empty entries should have ok=false")
	}
	// Single point marker without duration -> ok=false.
	if _, ok := TraceDuration([]StoredEntry{
		{Seq: 1, Entry: parser.Entry{TraceID: "t1", Time: base, HasTime: true}},
	}); ok {
		t.Fatal("single point marker should have ok=false")
	}
	// Two timestamped point markers -> ok=true, delta=125ms.
	if d, ok := TraceDuration([]StoredEntry{
		{Seq: 1, Entry: parser.Entry{TraceID: "t1", Time: base, HasTime: true}},
		{Seq: 2, Entry: parser.Entry{TraceID: "t1", Time: base.Add(125 * time.Millisecond), HasTime: true}},
	}); !ok || d != 125*time.Millisecond {
		t.Fatalf("two timestamps = (%v, %v), want (125ms, true)", d, ok)
	}
	// Explicit StartTime + Duration takes precedence.
	if d, ok := TraceDuration([]StoredEntry{
		{Seq: 1, Entry: parser.Entry{TraceID: "t1", StartTime: base, HasStartTime: true, Duration: 620 * time.Millisecond, HasDuration: true}},
		{Seq: 2, Entry: parser.Entry{TraceID: "t1", Time: base.Add(45 * time.Millisecond), HasTime: true, Duration: 35 * time.Millisecond, HasDuration: true}},
	}); !ok || d != 620*time.Millisecond {
		t.Fatalf("spans trace = (%v, %v), want (620ms, true)", d, ok)
	}
	// Untimed duration-only entries -> max duration.
	if d, ok := TraceDuration([]StoredEntry{
		{Seq: 1, Entry: parser.Entry{TraceID: "t1", Duration: 40 * time.Millisecond, HasDuration: true}},
		{Seq: 2, Entry: parser.Entry{TraceID: "t1", Duration: 190 * time.Millisecond, HasDuration: true}},
	}); !ok || d != 190*time.Millisecond {
		t.Fatalf("untimed durations = (%v, %v), want (190ms, true)", d, ok)
	}
}

func TestStoreSlowStatsIntegrationResetAndConcurrency(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	st := New(Config{MaxEntries: 200})

	batch := make([]parser.Entry, 0, 21)
	for i := 0; i < 20; i++ {
		batch = append(batch, parser.Entry{
			TraceID:     fmt.Sprintf("st-%02d", i),
			Time:        base.Add(time.Duration(i) * time.Second),
			HasTime:     true,
			Duration:    100 * time.Millisecond,
			HasDuration: true,
		})
	}
	batch = append(batch, parser.Entry{
		TraceID:     "st-slow",
		Time:        base.Add(25 * time.Second),
		HasTime:     true,
		Duration:    750 * time.Millisecond,
		HasDuration: true,
	})
	st.AppendBatch(batch)

	slow := st.SlowStats()
	if !slow.Ready || slow.CompletedTraces != 21 || slow.P95 != 100*time.Millisecond || !slow.IsSlow(750*time.Millisecond) {
		t.Fatalf("Store.SlowStats() = %+v, want Ready=true CompletedTraces=21 P95=100ms", slow)
	}

	// Concurrent reads and writes under -race.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			st.Append(parser.Entry{
				TraceID:     fmt.Sprintf("conc-%03d", i),
				Time:        base.Add(time.Duration(100+i) * time.Second),
				HasTime:     true,
				Duration:    time.Duration(50+i) * time.Millisecond,
				HasDuration: true,
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			_ = st.SlowStats()
		}
	}()
	wg.Wait()

	// Reset clears rolling p95 state.
	st.Reset()
	afterReset := st.SlowStats()
	if afterReset.Ready || afterReset.CompletedTraces != 0 || afterReset.P95 != 0 {
		t.Fatalf("after Reset SlowStats() = %+v, want zeroed", afterReset)
	}
}
