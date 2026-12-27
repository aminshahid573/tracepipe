package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

func sampleStreamStats() trace.StreamStats {
	return trace.StreamStats{
		Window:        60 * time.Second,
		WindowSeconds: 60,
		TotalEntries:  206,
		TotalTraces:   33,
		ErrorCount:    18,
		ErrorRatePct:  8.7,
		Services: []trace.ServiceMetrics{
			{
				Name:         "postgres",
				Entries:      54,
				Errors:       7,
				ErrorRatePct: 13.0,
				HasDurations: true,
				P50:          34 * time.Millisecond,
				P95:          613 * time.Millisecond,
				Max:          662 * time.Millisecond,
			},
			{
				Name:         "cache",
				Entries:      20,
				Errors:       0,
				ErrorRatePct: 0.0,
				HasDurations: false,
			},
		},
		SlowestTraces: []trace.SlowTraceSummary{
			{
				TraceID:     "76f3cc95746c1855ec16566f5ebff4b0",
				Total:       803 * time.Millisecond,
				HasDuration: true,
				Spans:       7,
				Errors:      3,
				RootMessage: "POST /v1/checkout | failed",
			},
		},
	}
}

func TestRenderStatsJSONSchema(t *testing.T) {
	t.Run("exact schema keys and types", func(t *testing.T) {
		var buf bytes.Buffer
		if err := RenderStats(&buf, sampleStreamStats(), Options{Format: FormatJSON, IsTTY: true}); err != nil {
			t.Fatalf("RenderStats err = %v", err)
		}
		if strings.Contains(buf.String(), "\x1b") {
			t.Fatalf("--json emitted ANSI:\n%q", buf.String())
		}

		var raw map[string]any
		if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, buf.String())
		}
		keys := make([]string, 0, len(raw))
		for k := range raw {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		wantKeys := []string{
			"error_count", "error_rate_pct", "services", "slowest_traces",
			"total_entries", "total_traces", "window_seconds",
		}
		if !slices.Equal(keys, wantKeys) {
			t.Fatalf("top-level keys = %v, want %v", keys, wantKeys)
		}

		svcs := raw["services"].([]any)
		sv0 := svcs[0].(map[string]any)
		svKeys := make([]string, 0, len(sv0))
		for k := range sv0 {
			svKeys = append(svKeys, k)
		}
		slices.Sort(svKeys)
		wantSvcKeys := []string{"entries", "errors", "max_ms", "name", "p50_ms", "p95_ms"}
		if !slices.Equal(svKeys, wantSvcKeys) {
			t.Fatalf("service keys = %v, want %v", svKeys, wantSvcKeys)
		}

		slows := raw["slowest_traces"].([]any)
		tr0 := slows[0].(map[string]any)
		trKeys := make([]string, 0, len(tr0))
		for k := range tr0 {
			trKeys = append(trKeys, k)
		}
		slices.Sort(trKeys)
		wantTraceKeys := []string{"errors", "root_message", "spans", "total_ms", "trace_id"}
		if !slices.Equal(trKeys, wantTraceKeys) {
			t.Fatalf("slowest_traces keys = %v, want %v", trKeys, wantTraceKeys)
		}
	})

	t.Run("empty stats encodes empty arrays as []", func(t *testing.T) {
		var buf bytes.Buffer
		if err := RenderStats(&buf, trace.StreamStats{}, Options{Format: FormatJSON}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), `"services": []`) || !strings.Contains(buf.String(), `"slowest_traces": []`) {
			t.Errorf("empty stats JSON should encode [] not null:\n%s", buf.String())
		}
	})
}

func TestRenderStatsTerminalMarkdownAndSanitization(t *testing.T) {
	t.Run("plain output renders exact header and both tables with zero ANSI", func(t *testing.T) {
		var buf bytes.Buffer
		if err := RenderStats(&buf, sampleStreamStats(), Options{Format: FormatAuto, IsTTY: false}); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if strings.Contains(out, "\x1b") {
			t.Fatalf("plain stats emitted ANSI:\n%q", out)
		}
		for _, want := range []string{
			"entries: 206 · traces: 33 · errors: 18 (8.7%) · window: 60s",
			"SVC", "ENTRIES", "ERR", "ERR%", "P50", "P95", "MAX",
			"postgres", "54", "7", "13.0%", "34ms", "613ms", "662ms",
			"TRACE", "TOTAL", "SPANS", "ROOT MESSAGE",
			"803ms", "POST /v1/checkout | failed",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("plain stats missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("TTY emits ANSI; NoColor emits zero ANSI; ASCII uses pipe separators", func(t *testing.T) {
		th := theme.Default(true)
		var ttyBuf bytes.Buffer
		if err := RenderStats(&ttyBuf, sampleStreamStats(), Options{Format: FormatAuto, IsTTY: true, Width: 100, Theme: &th}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(ttyBuf.String(), "\x1b") {
			t.Fatalf("expected ANSI styling on TTY stats:\n%s", ttyBuf.String())
		}
		if !strings.Contains(ingest.StripControl(ttyBuf.String()), "entries: 206 · traces: 33 · errors: 18 (8.7%) · window: 60s") {
			t.Errorf("stripped TTY missing header:\n%s", ingest.StripControl(ttyBuf.String()))
		}

		var asciiBuf bytes.Buffer
		if err := RenderStats(&asciiBuf, sampleStreamStats(), Options{Format: FormatAuto, IsTTY: true, Width: 100, NoColor: true, ASCII: true}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(asciiBuf.String(), "\x1b") {
			t.Fatalf("NoColor emitted ANSI:\n%q", asciiBuf.String())
		}
		if !strings.Contains(asciiBuf.String(), "entries: 206 | traces: 33 | errors: 18 (8.7%) | window: 60s") {
			t.Errorf("ASCII header mismatch:\n%s", asciiBuf.String())
		}
	})

	t.Run("Markdown emits both tables, escapes pipes, and strips control sequences", func(t *testing.T) {
		s := sampleStreamStats()
		s.Services[0].Name = "pg\x1b[31m|db"
		s.SlowestTraces[0].RootMessage = "POST /v1/checkout | fail\x1b]52;c;evil\x07"

		var md bytes.Buffer
		if err := RenderStats(&md, s, Options{Format: FormatMarkdown, IsTTY: true}); err != nil {
			t.Fatal(err)
		}
		out := md.String()
		if strings.ContainsAny(out, "\x1b\x07") || strings.Contains(out, "]52;") {
			t.Fatalf("Markdown leaked control chars:\n%q", out)
		}
		for _, want := range []string{
			"| Service | Entries | Errors | Err% | P50 | P95 | Max |",
			"| Trace | Total | Spans | Errors | Root Message |",
			`pg\|db`,
			`POST /v1/checkout \| fail`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("Markdown missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("nil writer returns ErrNilWriter", func(t *testing.T) {
		if err := RenderStats(nil, trace.StreamStats{}, Options{}); !errors.Is(err, ErrNilWriter) {
			t.Errorf("RenderStats(nil) = %v, want ErrNilWriter", err)
		}
	})
}
