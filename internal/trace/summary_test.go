package trace

import (
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
)

func TestNormalizeErrorPattern(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   "slow seq scan on order_items (missing index)",
			want: "slow seq scan on order_items (missing index)",
		},
		{
			in:   "POST /v1/checkout failed",
			want: "POST /v1/checkout failed",
		},
		{
			in:   "order 1042 failed after 613ms for 550e8400-e29b-41d4-a716-446655440000",
			want: "order <num> failed after <dur> for <uuid>",
		},
		{
			in:   "connect 10.0.1.42:5432 failed on tx deadbeef01234567 (0x1a2b)",
			want: "connect <ip>:<num> failed on tx <hex> (<hex>)",
		},
		{
			in:   "timeout at 2026-12-23T10:00:05.123Z",
			want: "timeout at <time>",
		},
		{
			in:   "deadlock detected",
			want: "deadlock detected",
		},
		{
			in:   "   \t\n  ",
			want: "(no message)",
		},
	}

	for _, tc := range cases {
		if got := NormalizeErrorPattern(tc.in); got != tc.want {
			t.Errorf("NormalizeErrorPattern(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAnalyzeErrorsInterEntryDeltaSinceGroupAndLimit(t *testing.T) {
	st := store.New(store.Config{})
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	st.AppendBatch([]parser.Entry{
		// Old error outside --since 5m (newest entry is base+10m).
		{
			Time:        base,
			HasTime:     true,
			Level:       parser.LevelError,
			Service:     "postgres",
			TraceID:     "tr-old",
			Message:     "connection timeout to 10.0.0.1",
			Duration:    999 * time.Millisecond,
			HasDuration: true,
		},
		// Matching error #1 (first matching row -> no inter-entry delta, even though Duration=500ms).
		{
			Time:        base.Add(6 * time.Minute),
			HasTime:     true,
			Level:       parser.LevelError,
			Service:     "postgres",
			TraceID:     "tr-1",
			Message:     "slow seq scan on order_items (missing index)",
			Duration:    500 * time.Millisecond,
			HasDuration: true,
		},
		// Non-error entry in between.
		{
			Time:    base.Add(6*time.Minute + 100*time.Millisecond),
			HasTime: true,
			Level:   parser.LevelInfo,
			Service: "api-gateway",
			TraceID: "tr-1",
			Message: "ok",
		},
		// Matching error #2 (inter-entry delta from matching error #1 = 250ms, NOT Duration=900ms).
		{
			Time:        base.Add(6*time.Minute + 250*time.Millisecond),
			HasTime:     true,
			Level:       parser.LevelError,
			Service:     "payment",
			TraceID:     "tr-2",
			Message:     "charge order 101 failed after 900ms",
			Duration:    900 * time.Millisecond,
			HasDuration: true,
		},
		// Matching error #3 (inter-entry delta from matching error #2 = 613ms; same pattern as #1).
		{
			Time:        base.Add(6*time.Minute + 863*time.Millisecond),
			HasTime:     true,
			Level:       parser.LevelError,
			Service:     "postgres",
			TraceID:     "tr-3",
			Message:     "slow seq scan on order_items (missing index)",
			Duration:    50 * time.Millisecond,
			HasDuration: true,
		},
		// Matching error #4 (inter-entry delta from matching error #3 = 400ms; same template as #2).
		{
			Time:        base.Add(6*time.Minute + 1263*time.Millisecond),
			HasTime:     true,
			Level:       parser.LevelError,
			Service:     "payment",
			TraceID:     "tr-3",
			Message:     "charge order 202 failed after 120ms",
			Duration:    120 * time.Millisecond,
			HasDuration: true,
		},
		// Newest entry (non-error) establishes --since anchor at base+10m.
		{
			Time:    base.Add(10 * time.Minute),
			HasTime: true,
			Level:   parser.LevelInfo,
			Service: "api-gateway",
			TraceID: "tr-latest",
			Message: "health",
		},
	})

	// --since 5m keeps the 4 recent errors (cutoff = base+5m).
	rep := AnalyzeErrors(st, ErrorQuery{Since: 5 * time.Minute})
	if rep.TotalErrors != 4 || rep.AffectedTraces != 3 {
		t.Fatalf("TotalErrors=%d AffectedTraces=%d, want 4/3", rep.TotalErrors, rep.AffectedTraces)
	}
	if len(rep.Entries) != 4 {
		t.Fatalf("len(Entries)=%d, want 4", len(rep.Entries))
	}
	// Verify inter-entry deltas (not Entry.Duration).
	if rep.Entries[0].HasDelta {
		t.Errorf("first matching error should not have delta, got %v", rep.Entries[0].Delta)
	}
	wantDeltas := []time.Duration{250 * time.Millisecond, 613 * time.Millisecond, 400 * time.Millisecond}
	for i, want := range wantDeltas {
		e := rep.Entries[i+1]
		if !e.HasDelta || e.Delta != want {
			t.Errorf("entry[%d] delta = (%v, %v), want (%v, true)", i+1, e.Delta, e.HasDelta, want)
		}
	}

	// Verify groups deduplicate by (service, pattern) and track max inter-entry delta.
	if len(rep.Groups) != 2 {
		t.Fatalf("len(Groups)=%d, want 2: %+v", len(rep.Groups), rep.Groups)
	}
	// postgres group has max delta 613ms (> payment 400ms), both count 2 -> postgres first.
	if rep.Groups[0].Service != "postgres" || rep.Groups[0].Count != 2 || rep.Groups[0].MaxDelta != 613*time.Millisecond || rep.Groups[0].SampleTraceID != "tr-3" {
		t.Errorf("group[0] = %+v, want postgres count=2 maxDelta=613ms sample=tr-3", rep.Groups[0])
	}
	if rep.Groups[1].Service != "payment" || rep.Groups[1].Count != 2 || rep.Groups[1].Pattern != "charge order <num> failed after <dur>" || rep.Groups[1].MaxDelta != 400*time.Millisecond {
		t.Errorf("group[1] = %+v, want payment count=2 normalized pattern maxDelta=400ms", rep.Groups[1])
	}

	// --group + --limit 1 omits Entries, caps Groups to 1, preserves TotalErrors=4.
	grouped := AnalyzeErrors(st, ErrorQuery{Since: 5 * time.Minute, Group: true, Limit: 1})
	if grouped.TotalErrors != 4 || len(grouped.Groups) != 1 || len(grouped.Entries) != 0 {
		t.Errorf("grouped limit=1: total=%d groups=%d entries=%d", grouped.TotalErrors, len(grouped.Groups), len(grouped.Entries))
	}

	// --svc payment recalculates inter-entry delta across only payment errors!
	svcRep := AnalyzeErrors(st, ErrorQuery{
		Services: filter.NewServiceFilter("payment"),
		Since:    5 * time.Minute,
	})
	if svcRep.TotalErrors != 2 || len(svcRep.Entries) != 2 {
		t.Fatalf("svc=payment: total=%d entries=%d, want 2/2", svcRep.TotalErrors, len(svcRep.Entries))
	}
	if svcRep.Entries[0].HasDelta {
		t.Errorf("svc=payment entry[0] should have no delta")
	}
	// Time between payment #1 (6m+250ms) and payment #2 (6m+1263ms) is 1013ms.
	if !svcRep.Entries[1].HasDelta || svcRep.Entries[1].Delta != 1013*time.Millisecond {
		t.Errorf("svc=payment entry[1] delta = (%v, %v), want (1013ms, true)", svcRep.Entries[1].Delta, svcRep.Entries[1].HasDelta)
	}
	if len(svcRep.Groups) != 1 || svcRep.Groups[0].MaxDelta != 1013*time.Millisecond {
		t.Errorf("svc=payment group max delta = %+v, want 1013ms", svcRep.Groups)
	}
}

func TestComputeStatsPercentilesWindowAndSlowestTraces(t *testing.T) {
	st := store.New(store.Config{})
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	st.AppendBatch([]parser.Entry{
		// Trace 1 (50ms)
		{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "t1", SpanID: "s1", Duration: 50 * time.Millisecond, HasDuration: true, Message: "GET /health"},
		// Trace 2 (800ms, 1 error)
		{Time: base.Add(10 * time.Second), HasTime: true, Level: parser.LevelError, Service: "api", TraceID: "t2", SpanID: "s2", Duration: 800 * time.Millisecond, HasDuration: true, Message: "POST /checkout failed"},
		{Time: base.Add(10 * time.Second), HasTime: true, Level: parser.LevelError, Service: "postgres", TraceID: "t2", SpanID: "s2b", ParentSpanID: "s2", Duration: 600 * time.Millisecond, HasDuration: true, Message: "seq scan"},
		// Trace 3 (300ms)
		{Time: base.Add(30 * time.Second), HasTime: true, Level: parser.LevelInfo, Service: "postgres", TraceID: "t3", SpanID: "s3", Duration: 300 * time.Millisecond, HasDuration: true, Message: "select items"},
		// Trace 4 (500ms)
		{Time: base.Add(60 * time.Second), HasTime: true, Level: parser.LevelInfo, Service: "postgres", TraceID: "t4", SpanID: "s4", Duration: 500 * time.Millisecond, HasDuration: true, Message: "update order"},
		// Untimed service entry (no durations)
		{Time: base.Add(60 * time.Second), HasTime: true, Level: parser.LevelInfo, Service: "cache", Message: "hit"},
	})

	stats := ComputeStats(st, 3)
	if stats.WindowSeconds != 60 {
		t.Errorf("WindowSeconds = %d, want 60", stats.WindowSeconds)
	}
	if stats.TotalEntries != 6 || stats.TotalTraces != 4 || stats.ErrorCount != 2 || stats.ErrorRatePct != 33.3 {
		t.Errorf("summary = %+v", stats)
	}
	if len(stats.Services) != 3 {
		t.Fatalf("len(Services) = %d, want 3", len(stats.Services))
	}

	// Find postgres metrics: durations [300ms, 500ms, 600ms] -> p50=500ms, p95=600ms, max=600ms.
	var pg, cache ServiceMetrics
	for _, sv := range stats.Services {
		switch sv.Name {
		case "postgres":
			pg = sv
		case "cache":
			cache = sv
		}
	}
	if pg.Entries != 3 || pg.Errors != 1 || !pg.HasDurations || pg.P50 != 500*time.Millisecond || pg.P95 != 600*time.Millisecond || pg.Max != 600*time.Millisecond {
		t.Errorf("postgres metrics = %+v", pg)
	}
	if cache.Entries != 1 || cache.HasDurations {
		t.Errorf("cache metrics = %+v", cache)
	}

	// Top 3 slowest traces: t2 (800ms), t4 (500ms), t3 (300ms); t1 (50ms) excluded.
	if len(stats.SlowestTraces) != 3 {
		t.Fatalf("len(SlowestTraces) = %d, want 3", len(stats.SlowestTraces))
	}
	if stats.SlowestTraces[0].TraceID != "t2" || stats.SlowestTraces[0].Total != 800*time.Millisecond || stats.SlowestTraces[0].Spans != 2 || stats.SlowestTraces[0].Errors != 2 || stats.SlowestTraces[0].RootMessage != "POST /checkout failed" {
		t.Errorf("slowest[0] = %+v", stats.SlowestTraces[0])
	}
	if stats.SlowestTraces[1].TraceID != "t4" || stats.SlowestTraces[2].TraceID != "t3" {
		t.Errorf("slowest order = %+v", stats.SlowestTraces)
	}

	// Nil store returns safe zero value.
	if zero := ComputeStats(nil, 3); zero.TotalEntries != 0 || len(zero.Services) != 0 {
		t.Errorf("ComputeStats(nil) = %+v", zero)
	}
	if zero := AnalyzeErrors(nil, ErrorQuery{}); zero.TotalErrors != 0 {
		t.Errorf("AnalyzeErrors(nil) = %+v", zero)
	}
}
