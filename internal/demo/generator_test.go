package demo_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/demo"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

func parseBatchesThroughPipeline(batches [][]string) []parser.Entry {
	grouper := ingest.NewGrouper()
	var out []parser.Entry
	var lineNum int64
	for _, batch := range batches {
		for _, raw := range batch {
			lineNum++
			line := ingest.Line{
				Text:    ingest.StripLineControl(raw),
				Raw:     raw,
				LineNum: lineNum,
			}
			for _, rec := range grouper.Push(line) {
				out = append(out, parser.ParseRecord(rec))
			}
		}
		for _, rec := range grouper.Flush() {
			out = append(out, parser.ParseRecord(rec))
		}
	}
	return out
}

func TestGeneratorDeterministicBackfill(t *testing.T) {
	fixedNow := func() time.Time {
		return time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)
	}

	g1 := demo.New(demo.Config{Seed: 42, Now: fixedNow})
	g2 := demo.New(demo.Config{Seed: 42, Now: fixedNow})

	b1 := g1.InitialBatches()
	b2 := g2.InitialBatches()

	if len(b1) != demo.DefaultInitialTraces {
		t.Fatalf("len(InitialBatches) = %d, want %d", len(b1), demo.DefaultInitialTraces)
	}
	if len(b1) != len(b2) {
		t.Fatalf("batch count mismatch: %d vs %d", len(b1), len(b2))
	}
	for i := range b1 {
		if len(b1[i]) != len(b2[i]) {
			t.Fatalf("batch[%d] line count mismatch: %d vs %d", i, len(b1[i]), len(b2[i]))
		}
		for j := range b1[i] {
			if b1[i][j] != b2[i][j] {
				t.Fatalf("batch[%d][%d] mismatch:\ngot:  %s\nwant: %s", i, j, b1[i][j], b2[i][j])
			}
		}
	}
}

func TestGeneratorBackfillBoundedAndNoBackfill(t *testing.T) {
	fixedNow := func() time.Time {
		return time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)
	}

	capped := demo.New(demo.Config{Seed: 7, Now: fixedNow, InitialTraces: 9999})
	if got := len(capped.InitialBatches()); got != demo.MaxInitialTraces {
		t.Fatalf("capped InitialBatches = %d, want %d", got, demo.MaxInitialTraces)
	}

	disabled := demo.New(demo.Config{Seed: 7, Now: fixedNow, NoBackfill: true})
	if got := len(disabled.InitialBatches()); got != 0 {
		t.Fatalf("NoBackfill InitialBatches = %d, want 0", got)
	}
}

func TestGeneratorBackfillChronologicalServicesLevelsStacksAndWaterfalls(t *testing.T) {
	fixedNow := func() time.Time {
		return time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)
	}
	g := demo.New(demo.Config{Seed: 12345, Now: fixedNow})
	batches := g.InitialBatches()

	entries := parseBatchesThroughPipeline(batches)
	if len(entries) == 0 {
		t.Fatal("expected non-empty parsed backfill entries")
	}

	st := store.New(store.Config{MaxEntries: 1000})
	st.AppendBatch(entries)

	// 1. Chronological order across the entire backfill, valid JSON, valid timestamps.
	for i, e := range entries {
		if !e.IsJSON {
			t.Errorf("entry[%d] is not JSON: raw=%q", i, e.Raw)
		}
		if !e.HasTime {
			t.Errorf("entry[%d] missing timestamp: raw=%q", i, e.Raw)
		}
		if e.Service == "" {
			t.Errorf("entry[%d] missing service: raw=%q", i, e.Raw)
		}
		if e.Message == "" {
			t.Errorf("entry[%d] missing message: raw=%q", i, e.Raw)
		}
		if e.Level == parser.LevelUnknown {
			t.Errorf("entry[%d] normalized to LevelUnknown: raw=%q", i, e.Raw)
		}
		if i > 0 && e.Time.Before(entries[i-1].Time) {
			t.Errorf("backfill out of chronological order at [%d]: %v < %v", i, e.Time, entries[i-1].Time)
		}
	}

	// 2. Verify all 5 services and all 4 normalized levels across all 5 logger
	// formats (slog, zap, zerolog, logrus, pino) actually normalize as expected.
	serviceLevels := make(map[string]map[parser.Level]int)
	var (
		sawSlogUpper    bool
		sawZapNumericTS bool
		sawZerologTrace bool
		sawLogrusWarn   bool
		sawPinoNumeric  map[int]bool = map[int]bool{}
		stackAttached   int
	)

	for _, e := range entries {
		if serviceLevels[e.Service] == nil {
			serviceLevels[e.Service] = make(map[parser.Level]int)
		}
		serviceLevels[e.Service][e.Level]++

		if e.Stack != "" {
			if e.Service != "orders" || e.Level != parser.LevelError {
				t.Errorf("unexpected stack on service=%q level=%v", e.Service, e.Level)
			}
			if !strings.Contains(e.Stack, "panic:") || !strings.Contains(e.Stack, "goroutine") {
				t.Errorf("attached stack missing Go panic lines: %q", e.Stack)
			}
			stackAttached++
		}

		// Verify logger-specific raw shapes normalized properly.
		switch e.Service {
		case "api-gateway":
			if lvl, ok := e.Fields["level"].(string); ok && lvl == "ERROR" && e.Level == parser.LevelError {
				sawSlogUpper = true
			}
		case "auth":
			if _, ok := e.Fields["ts"]; ok && e.HasTime && e.TraceID != "" && e.SpanID != "" {
				sawZapNumericTS = true
			}
		case "orders":
			if lvl, ok := e.Fields["level"].(string); ok && lvl == "trace" && e.Level == parser.LevelDebug {
				sawZerologTrace = true
			}
		case "postgres":
			if lvl, ok := e.Fields["level"].(string); ok && lvl == "warning" && e.Level == parser.LevelWarn {
				sawLogrusWarn = true
			}
		case "payment":
			if rawLvl, ok := e.Fields["level"]; ok {
				switch rawLvl {
				case parser.LevelDebug:
				default:
					if numStr := strings.TrimSpace(toString(rawLvl)); numStr != "" {
						switch numStr {
						case "20":
							if e.Level != parser.LevelDebug {
								t.Errorf("pino level 20 normalized to %v, want DEBUG", e.Level)
							}
							sawPinoNumeric[20] = true
						case "30":
							if e.Level != parser.LevelInfo {
								t.Errorf("pino level 30 normalized to %v, want INFO", e.Level)
							}
							sawPinoNumeric[30] = true
						case "40":
							if e.Level != parser.LevelWarn {
								t.Errorf("pino level 40 normalized to %v, want WARN", e.Level)
							}
							sawPinoNumeric[40] = true
						case "50":
							if e.Level != parser.LevelError {
								t.Errorf("pino level 50 normalized to %v, want ERROR", e.Level)
							}
							sawPinoNumeric[50] = true
						}
					}
				}
			}
		}
	}

	allLevels := []parser.Level{parser.LevelDebug, parser.LevelInfo, parser.LevelWarn, parser.LevelError}
	for _, svc := range demo.Services {
		lvls := serviceLevels[svc]
		if len(lvls) == 0 {
			t.Fatalf("missing service %q in backfill", svc)
		}
		for _, wantLvl := range allLevels {
			if lvls[wantLvl] == 0 {
				t.Errorf("service %q missing normalized level %s (got %v)", svc, wantLvl, lvls)
			}
		}
	}

	if !sawSlogUpper {
		t.Error("expected slog uppercase ERROR record on api-gateway")
	}
	if !sawZapNumericTS {
		t.Error("expected zap numeric ts + camelCase trace/span IDs on auth")
	}
	if !sawZerologTrace {
		t.Error("expected zerolog level:\"trace\" normalized to DEBUG on orders")
	}
	if !sawLogrusWarn {
		t.Error("expected logrus level:\"warning\" normalized to WARN on postgres")
	}
	for _, code := range []int{20, 30, 40, 50} {
		if !sawPinoNumeric[code] {
			t.Errorf("expected pino numeric level %d on payment", code)
		}
	}
	if stackAttached == 0 {
		t.Fatal("expected at least one Go panic stack attached via ingest.Grouper to Entry.Stack")
	}

	// 3. Validate every trace tree built by trace.Build and verify the most
	// recent backfill trace has a prominent ERROR + >500ms critical-path span.
	var traceOrder []string
	seenTraces := make(map[string]struct{})
	for _, e := range entries {
		if e.TraceID == "" {
			continue
		}
		if _, ok := seenTraces[e.TraceID]; !ok {
			seenTraces[e.TraceID] = struct{}{}
			traceOrder = append(traceOrder, e.TraceID)
		}
	}
	if len(traceOrder) < 18 {
		t.Fatalf("expected at least 18 traces in backfill, got %d", len(traceOrder))
	}

	sawPointMarker := false
	for _, tid := range traceOrder {
		tr := trace.Build(tid, st.TraceEntries(tid))
		if !tr.HasTimeline {
			t.Errorf("trace %s missing timeline", tid)
		}
		if !tr.HasSpanIDs || !tr.HasParentLinks {
			t.Errorf("trace %s missing span hierarchy: HasSpanIDs=%v HasParentLinks=%v", tid, tr.HasSpanIDs, tr.HasParentLinks)
		}
		if tr.OrphanCount != 0 || tr.CycleBreakCount != 0 || tr.DuplicateIDCount != 0 {
			t.Errorf("trace %s has malformed spans: orphans=%d cycles=%d dups=%d",
				tid, tr.OrphanCount, tr.CycleBreakCount, tr.DuplicateIDCount)
		}
		if len(tr.Roots) != 1 {
			t.Errorf("trace %s roots = %d, want 1", tid, len(tr.Roots))
		}
		for _, sp := range tr.Spans {
			if sp.IsPoint {
				sawPointMarker = true
			}
		}
	}
	if !sawPointMarker {
		t.Error("expected at least one point-marker span (without duration) in backfill")
	}

	// Most recent trace (traceOrder[len-1]) must be a prominent slow ERROR trace
	// with a >500ms critical-path ERROR span across all 5 services.
	latestID := traceOrder[len(traceOrder)-1]
	latestTrace := trace.Build(latestID, st.TraceEntries(latestID))
	if latestTrace.ErrorCount == 0 {
		t.Fatalf("latest backfill trace %s has ErrorCount=0, want > 0", latestID)
	}
	if latestTrace.ServiceCount != len(demo.Services) {
		t.Errorf("latest backfill trace %s ServiceCount = %d, want %d", latestID, latestTrace.ServiceCount, len(demo.Services))
	}
	foundSlowCritErr := false
	for _, sp := range latestTrace.Spans {
		if sp.Critical && sp.IsError && sp.Duration > 500*time.Millisecond && sp.Entry.Entry.Service == "payment" {
			foundSlowCritErr = true
			break
		}
	}
	if !foundSlowCritErr {
		t.Fatalf("latest backfill trace %s missing >500ms critical-path ERROR span on payment", latestID)
	}

	// Second-most-recent trace must have a >500ms Postgres ERROR critical-path
	// span AND an attached Go panic stack on orders.
	prevID := traceOrder[len(traceOrder)-2]
	prevTrace := trace.Build(prevID, st.TraceEntries(prevID))
	foundSlowPG := false
	foundStackInPrev := false
	for _, sp := range prevTrace.Spans {
		if sp.Critical && sp.IsError && sp.Duration > 500*time.Millisecond && sp.Entry.Entry.Service == "postgres" {
			foundSlowPG = true
		}
		if sp.Entry.Entry.Stack != "" {
			foundStackInPrev = true
		}
	}
	if !foundSlowPG {
		t.Errorf("second-latest backfill trace %s missing >500ms critical-path ERROR span on postgres", prevID)
	}
	if !foundStackInPrev {
		t.Errorf("second-latest backfill trace %s missing Go panic Entry.Stack", prevID)
	}
}

func TestGeneratorRunLiveStreamingAndCancel(t *testing.T) {
	now := time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)
	step := 0
	clock := func() time.Time {
		step++
		return now.Add(time.Duration(step) * 500 * time.Millisecond)
	}

	t.Run("stops after MaxLiveTraces", func(t *testing.T) {
		g := demo.New(demo.Config{
			Seed:          99,
			Now:           clock,
			InitialTraces: 4,
			Interval:      2 * time.Millisecond,
			MaxLiveTraces: 3,
		})
		var batches [][]string
		err := g.Run(context.Background(), func(lines []string) error {
			batches = append(batches, lines)
			return nil
		})
		if err != nil {
			t.Fatalf("Run err = %v, want nil", err)
		}
		if len(batches) != 7 {
			t.Fatalf("got %d batches, want 7 (4 initial + 3 live)", len(batches))
		}
	})

	t.Run("cancels promptly via context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		g := demo.New(demo.Config{
			Seed:          101,
			Now:           clock,
			InitialTraces: 3,
			Interval:      5 * time.Millisecond,
		})
		count := 0
		err := g.Run(ctx, func(lines []string) error {
			count++
			if count >= 5 {
				cancel()
			}
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run err = %v, want context.Canceled", err)
		}
		if count < 5 {
			t.Fatalf("count = %d, want >= 5", count)
		}
	})

	t.Run("propagates emit error immediately", func(t *testing.T) {
		wantErr := errors.New("sink closed")
		g := demo.New(demo.Config{
			Seed:          102,
			Now:           clock,
			InitialTraces: 5,
			Interval:      5 * time.Millisecond,
		})
		calls := 0
		err := g.Run(context.Background(), func(lines []string) error {
			calls++
			if calls == 2 {
				return wantErr
			}
			return nil
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("Run err = %v, want %v", err, wantErr)
		}
		if calls != 2 {
			t.Fatalf("calls = %d, want 2", calls)
		}
	})
}

func TestGeneratorStartupUnder100ms(t *testing.T) {
	start := time.Now()

	st := store.New(store.Config{MaxEntries: store.DefaultMaxEntries})
	q, err := store.NewIngestQueue(st, store.QueueConfig{Overflow: store.OverflowBlock})
	if err != nil {
		t.Fatalf("NewIngestQueue err = %v", err)
	}

	g := demo.New(demo.Config{Seed: 2026})
	grouper := ingest.NewGrouper()
	var lineNum int64
	ctx := context.Background()
	for _, batch := range g.InitialBatches() {
		for _, raw := range batch {
			lineNum++
			line := ingest.Line{
				Text:    ingest.StripLineControl(raw),
				Raw:     raw,
				LineNum: lineNum,
			}
			for _, rec := range grouper.Push(line) {
				if _, err := q.Submit(ctx, parser.ParseRecord(rec)); err != nil {
					t.Fatalf("Submit err = %v", err)
				}
			}
		}
		for _, rec := range grouper.Flush() {
			if _, err := q.Submit(ctx, parser.ParseRecord(rec)); err != nil {
				t.Fatalf("Submit err = %v", err)
			}
		}
	}
	if err := q.Close(); err != nil {
		t.Fatalf("Close err = %v", err)
	}

	elapsed := time.Since(start)
	if elapsed >= 100*time.Millisecond {
		t.Fatalf("demo backfill pipeline took %v, want < 100ms", elapsed)
	}
	if st.Len() < 80 {
		t.Fatalf("store.Len() = %d, want >= 80 demo entries", st.Len())
	}
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case interface{ String() string }:
		return x.String()
	default:
		return ""
	}
}
