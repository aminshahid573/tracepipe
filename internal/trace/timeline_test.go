package trace

import (
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
)

func baseTime() time.Time {
	return time.Date(2026, 12, 23, 10, 0, 20, 0, time.UTC)
}

func makeStored(seq uint64, e parser.Entry) store.StoredEntry {
	return store.StoredEntry{Seq: seq, Entry: e}
}

func TestTimingRules(t *testing.T) {
	t0 := baseTime()

	t.Run("explicit start_time and duration take precedence over time", func(t *testing.T) {
		// Entry.Time differs slightly from StartTime + Duration; StartTime + Duration must win.
		tr := Build("tr-1", []store.StoredEntry{
			makeStored(1, parser.Entry{
				TraceID:      "tr-1",
				SpanID:       "sp-1",
				Time:         t0.Add(700 * time.Millisecond),
				HasTime:      true,
				StartTime:    t0,
				HasStartTime: true,
				Duration:     620 * time.Millisecond,
				HasDuration:  true,
			}),
		})

		sp := tr.Spans[0]
		if !sp.HasTiming {
			t.Fatal("HasTiming = false, want true")
		}
		if sp.IsPoint {
			t.Fatal("IsPoint = true, want false")
		}
		if !sp.Start.Equal(t0) {
			t.Errorf("Start = %v, want %v", sp.Start, t0)
		}
		wantEnd := t0.Add(620 * time.Millisecond)
		if !sp.End.Equal(wantEnd) {
			t.Errorf("End = %v, want %v", sp.End, wantEnd)
		}
		if sp.Duration != 620*time.Millisecond {
			t.Errorf("Duration = %v, want 620ms", sp.Duration)
		}
		if sp.Offset != 0 {
			t.Errorf("Offset = %v, want 0", sp.Offset)
		}
		if sp.SelfTime != 620*time.Millisecond {
			t.Errorf("SelfTime = %v, want 620ms", sp.SelfTime)
		}
	})

	t.Run("explicit start_time without duration is a point marker at start_time", func(t *testing.T) {
		tr := Build("tr-1", []store.StoredEntry{
			makeStored(1, parser.Entry{
				TraceID:      "tr-1",
				SpanID:       "sp-1",
				Time:         t0.Add(500 * time.Millisecond),
				HasTime:      true,
				StartTime:    t0.Add(100 * time.Millisecond),
				HasStartTime: true,
			}),
		})

		sp := tr.Spans[0]
		if !sp.HasTiming {
			t.Fatal("HasTiming = false, want true")
		}
		if !sp.IsPoint {
			t.Fatal("IsPoint = false, want true")
		}
		want := t0.Add(100 * time.Millisecond)
		if !sp.Start.Equal(want) || !sp.End.Equal(want) {
			t.Errorf("Start/End = (%v, %v), want both %v", sp.Start, sp.End, want)
		}
		if sp.Duration != 0 || sp.SelfTime != 0 {
			t.Errorf("Duration/SelfTime = (%v, %v), want (0, 0)", sp.Duration, sp.SelfTime)
		}
		if tr.HasDurations {
			t.Error("HasDurations = true, want false")
		}
	})

	t.Run("time and duration without start_time derive start as time minus duration", func(t *testing.T) {
		tr := Build("tr-1", []store.StoredEntry{
			makeStored(1, parser.Entry{
				TraceID:     "tr-1",
				SpanID:      "sp-1",
				Time:        t0.Add(45 * time.Millisecond),
				HasTime:     true,
				Duration:    35 * time.Millisecond,
				HasDuration: true,
			}),
		})

		sp := tr.Spans[0]
		if !sp.HasTiming || sp.IsPoint {
			t.Fatalf("HasTiming=%v IsPoint=%v, want true/false", sp.HasTiming, sp.IsPoint)
		}
		wantStart := t0.Add(10 * time.Millisecond)
		wantEnd := t0.Add(45 * time.Millisecond)
		if !sp.Start.Equal(wantStart) || !sp.End.Equal(wantEnd) {
			t.Errorf("Start/End = (%v, %v), want (%v, %v)", sp.Start, sp.End, wantStart, wantEnd)
		}
		if tr.Duration != 35*time.Millisecond {
			t.Errorf("Trace.Duration = %v, want 35ms", tr.Duration)
		}
	})

	t.Run("time without duration is a point marker at time", func(t *testing.T) {
		tr := Build("tr-1", []store.StoredEntry{
			makeStored(1, parser.Entry{
				TraceID: "tr-1",
				SpanID:  "sp-evt",
				Time:    t0.Add(598 * time.Millisecond),
				HasTime: true,
			}),
		})

		sp := tr.Spans[0]
		if !sp.HasTiming || !sp.IsPoint {
			t.Fatalf("HasTiming=%v IsPoint=%v, want true/true", sp.HasTiming, sp.IsPoint)
		}
		want := t0.Add(598 * time.Millisecond)
		if !sp.Start.Equal(want) || !sp.End.Equal(want) {
			t.Errorf("Start/End = (%v, %v), want (%v, %v)", sp.Start, sp.End, want, want)
		}
		if !tr.HasTimeline || tr.Duration != 0 {
			t.Errorf("HasTimeline=%v Duration=%v, want true/0", tr.HasTimeline, tr.Duration)
		}
	})

	t.Run("explicit zero duration is not a point marker", func(t *testing.T) {
		tr := Build("tr-1", []store.StoredEntry{
			makeStored(1, parser.Entry{
				TraceID:     "tr-1",
				SpanID:      "sp-zero",
				Time:        t0,
				HasTime:     true,
				Duration:    0,
				HasDuration: true,
			}),
		})

		sp := tr.Spans[0]
		if sp.IsPoint {
			t.Error("IsPoint = true, want false for explicit 0ms duration")
		}
		if !tr.HasDurations {
			t.Error("HasDurations = false, want true")
		}
		if sp.Duration != 0 || sp.SelfTime != 0 {
			t.Errorf("Duration/SelfTime = (%v, %v), want (0, 0)", sp.Duration, sp.SelfTime)
		}
	})

	t.Run("negative duration is clamped to zero", func(t *testing.T) {
		tr := Build("tr-1", []store.StoredEntry{
			makeStored(1, parser.Entry{
				TraceID:     "tr-1",
				SpanID:      "sp-neg",
				Time:        t0.Add(100 * time.Millisecond),
				HasTime:     true,
				Duration:    -50 * time.Millisecond,
				HasDuration: true,
			}),
		})

		sp := tr.Spans[0]
		if sp.Duration != 0 {
			t.Errorf("Duration = %v, want 0", sp.Duration)
		}
		if !sp.Start.Equal(sp.End) {
			t.Errorf("Start %v != End %v after clamping negative duration", sp.Start, sp.End)
		}
		if sp.SelfTime != 0 {
			t.Errorf("SelfTime = %v, want 0", sp.SelfTime)
		}
	})

	t.Run("missing both time and start_time yields untimed span", func(t *testing.T) {
		tr := Build("tr-1", []store.StoredEntry{
			makeStored(1, parser.Entry{
				TraceID:     "tr-1",
				SpanID:      "sp-untimed",
				Duration:    40 * time.Millisecond,
				HasDuration: true,
			}),
		})

		sp := tr.Spans[0]
		if sp.HasTiming {
			t.Error("HasTiming = true, want false")
		}
		if tr.HasTimeline {
			t.Error("Trace.HasTimeline = true, want false")
		}
		if sp.Duration != 40*time.Millisecond || sp.SelfTime != 40*time.Millisecond {
			t.Errorf("Duration/SelfTime = (%v, %v), want (40ms, 40ms)", sp.Duration, sp.SelfTime)
		}
		if sp.Offset != 0 {
			t.Errorf("Offset = %v, want 0", sp.Offset)
		}
	})
}

func TestSelfTimeClampingAndUnion(t *testing.T) {
	t0 := baseTime()

	t.Run("overlapping parallel children are unioned without double subtraction", func(t *testing.T) {
		tr := Build("tr-overlap", []store.StoredEntry{
			makeStored(1, parser.Entry{
				TraceID:      "tr-overlap",
				SpanID:       "root",
				StartTime:    t0,
				HasStartTime: true,
				Duration:     500 * time.Millisecond,
				HasDuration:  true,
			}),
			makeStored(2, parser.Entry{
				TraceID:      "tr-overlap",
				SpanID:       "c1",
				ParentSpanID: "root",
				StartTime:    t0.Add(10 * time.Millisecond),
				HasStartTime: true,
				Duration:     190 * time.Millisecond, // [10, 200]
				HasDuration:  true,
			}),
			makeStored(3, parser.Entry{
				TraceID:      "tr-overlap",
				SpanID:       "c2",
				ParentSpanID: "root",
				StartTime:    t0.Add(100 * time.Millisecond),
				HasStartTime: true,
				Duration:     380 * time.Millisecond, // [100, 480] -> union [10, 480] = 470ms
				HasDuration:  true,
			}),
		})

		root := tr.Roots[0]
		if root.SelfTime != 30*time.Millisecond {
			t.Errorf("root.SelfTime = %v, want 30ms", root.SelfTime)
		}
	})

	t.Run("clock skew child extending outside parent is clamped and SelfTime never negative", func(t *testing.T) {
		tr := Build("tr-skew", []store.StoredEntry{
			makeStored(1, parser.Entry{
				TraceID:      "tr-skew",
				SpanID:       "root",
				StartTime:    t0.Add(50 * time.Millisecond),
				HasStartTime: true,
				Duration:     100 * time.Millisecond, // [50, 150]
				HasDuration:  true,
			}),
			// Starts 20ms before parent, ends inside parent at 100ms -> clamped [50, 100] = 50ms
			makeStored(2, parser.Entry{
				TraceID:      "tr-skew",
				SpanID:       "early",
				ParentSpanID: "root",
				StartTime:    t0.Add(30 * time.Millisecond),
				HasStartTime: true,
				Duration:     70 * time.Millisecond, // [30, 100]
				HasDuration:  true,
			}),
			// Starts inside parent at 120ms, ends 40ms after parent -> clamped [120, 150] = 30ms
			makeStored(3, parser.Entry{
				TraceID:      "tr-skew",
				SpanID:       "late",
				ParentSpanID: "root",
				StartTime:    t0.Add(120 * time.Millisecond),
				HasStartTime: true,
				Duration:     70 * time.Millisecond, // [120, 190]
				HasDuration:  true,
			}),
		})

		// Trace bounds span all timed spans: [30, 190] = 160ms.
		if !tr.Start.Equal(t0.Add(30 * time.Millisecond)) {
			t.Errorf("Trace.Start = %v, want %v", tr.Start, t0.Add(30*time.Millisecond))
		}
		if !tr.End.Equal(t0.Add(190 * time.Millisecond)) {
			t.Errorf("Trace.End = %v, want %v", tr.End, t0.Add(190*time.Millisecond))
		}
		if tr.Duration != 160*time.Millisecond {
			t.Errorf("Trace.Duration = %v, want 160ms", tr.Duration)
		}

		root := tr.Roots[0]
		if root.Offset != 20*time.Millisecond {
			t.Errorf("root.Offset = %v, want 20ms", root.Offset)
		}
		// Clamped union is [50, 100] (50ms) + [120, 150] (30ms) = 80ms -> SelfTime = 20ms.
		if root.SelfTime != 20*time.Millisecond {
			t.Errorf("root.SelfTime = %v, want 20ms", root.SelfTime)
		}
		for _, sp := range tr.Spans {
			if sp.Offset < 0 {
				t.Errorf("span %s has negative Offset %v", sp.SpanID, sp.Offset)
			}
			if sp.SelfTime < 0 {
				t.Errorf("span %s has negative SelfTime %v", sp.SpanID, sp.SelfTime)
			}
		}
	})

	t.Run("child completely enclosing parent clamps SelfTime to zero", func(t *testing.T) {
		tr := Build("tr-enclose", []store.StoredEntry{
			makeStored(1, parser.Entry{
				TraceID:      "tr-enclose",
				SpanID:       "parent",
				StartTime:    t0.Add(50 * time.Millisecond),
				HasStartTime: true,
				Duration:     100 * time.Millisecond, // [50, 150]
				HasDuration:  true,
			}),
			makeStored(2, parser.Entry{
				TraceID:      "tr-enclose",
				SpanID:       "child",
				ParentSpanID: "parent",
				StartTime:    t0,
				HasStartTime: true,
				Duration:     300 * time.Millisecond, // [0, 300] encloses parent
				HasDuration:  true,
			}),
		})

		parent := tr.Roots[0]
		if parent.SelfTime != 0 {
			t.Errorf("parent.SelfTime = %v, want 0 (never negative)", parent.SelfTime)
		}
	})
}

func TestTraceApplySlowAndEffectiveDuration(t *testing.T) {
	t0 := baseTime()

	// Nil receiver must not panic.
	var nilTrace *Trace
	nilTrace.ApplySlow(store.SlowStats{CompletedTraces: 25, P95: 100 * time.Millisecond, Ready: true})
	if _, ok := nilTrace.EffectiveDuration(); ok {
		t.Fatal("nilTrace.EffectiveDuration() ok = true, want false")
	}

	// Standard timed trace (620ms).
	slowTrace := Build("tr-slow", []store.StoredEntry{
		makeStored(1, parser.Entry{
			TraceID:      "tr-slow",
			SpanID:       "root",
			StartTime:    t0,
			HasStartTime: true,
			Duration:     620 * time.Millisecond,
			HasDuration:  true,
		}),
	})

	// Below 20 completed traces -> never flagged slow.
	slowTrace.ApplySlow(store.SlowStats{CompletedTraces: 19, P95: 0, Ready: false})
	if slowTrace.Slow || slowTrace.SlowSampleCount != 19 {
		t.Fatalf("below threshold ApplySlow: slow=%v samples=%d, want false/19", slowTrace.Slow, slowTrace.SlowSampleCount)
	}

	// Equal to p95 -> not flagged slow.
	slowTrace.ApplySlow(store.SlowStats{CompletedTraces: 20, P95: 620 * time.Millisecond, Ready: true})
	if slowTrace.Slow {
		t.Fatal("trace equal to p95 must not be flagged slow")
	}

	// Strictly greater than p95 -> flagged slow.
	slowTrace.ApplySlow(store.SlowStats{CompletedTraces: 21, P95: 100 * time.Millisecond, Ready: true})
	if !slowTrace.Slow || slowTrace.SlowP95 != 100*time.Millisecond || slowTrace.SlowSampleCount != 21 {
		t.Fatalf("above p95 ApplySlow: slow=%v p95=%v samples=%d, want true/100ms/21",
			slowTrace.Slow, slowTrace.SlowP95, slowTrace.SlowSampleCount)
	}

	// Single point marker without duration has no measurable duration -> never slow.
	pointOnly := Build("tr-point", []store.StoredEntry{
		makeStored(1, parser.Entry{TraceID: "tr-point", Time: t0, HasTime: true}),
	})
	if _, ok := pointOnly.EffectiveDuration(); ok {
		t.Fatal("single point marker EffectiveDuration() ok = true, want false")
	}
	pointOnly.ApplySlow(store.SlowStats{CompletedTraces: 25, P95: 0, Ready: true})
	if pointOnly.Slow {
		t.Fatal("single point marker must not be flagged slow")
	}

	// Untimed trace with explicit durations uses max span duration.
	untimedDur := Build("tr-untimed-dur", []store.StoredEntry{
		makeStored(1, parser.Entry{TraceID: "tr-untimed-dur", Duration: 50 * time.Millisecond, HasDuration: true}),
		makeStored(2, parser.Entry{TraceID: "tr-untimed-dur", Duration: 300 * time.Millisecond, HasDuration: true}),
	})
	if d, ok := untimedDur.EffectiveDuration(); !ok || d != 300*time.Millisecond {
		t.Fatalf("untimed EffectiveDuration() = (%v, %v), want (300ms, true)", d, ok)
	}
	untimedDur.ApplySlow(store.SlowStats{CompletedTraces: 20, P95: 100 * time.Millisecond, Ready: true})
	if !untimedDur.Slow {
		t.Fatal("untimed duration-only trace above p95 should be flagged slow")
	}
}
