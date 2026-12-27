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
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

func sampleErrorReport(grouped bool) trace.ErrorReport {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	st := store.New(store.Config{})
	st.AppendBatch([]parser.Entry{
		{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", TraceID: "0e5daabbccddeeff001122334455661b", Message: "slow seq scan on order_items (missing index)"},
		{Time: base.Add(613 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "postgres", TraceID: "0e5daabbccddeeff001122334455661b", Message: "slow seq scan on order_items (missing index)"},
		{Time: base.Add(750 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "payment", TraceID: "76f3cc95746c1855ec16566f5ebff4b0", Message: "charge gateway | timeout"},
	})
	return trace.AnalyzeErrors(st, trace.ErrorQuery{Group: grouped})
}

func TestRenderErrorsJSONSchema(t *testing.T) {
	t.Run("grouped JSON has exact keys and empty entries array", func(t *testing.T) {
		var buf bytes.Buffer
		err := RenderErrors(&buf, sampleErrorReport(true), Options{Format: FormatJSON, IsTTY: true})
		if err != nil {
			t.Fatalf("RenderErrors err = %v", err)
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
		wantKeys := []string{"affected_traces", "by_service", "entries", "groups", "total_errors"}
		if !slices.Equal(keys, wantKeys) {
			t.Fatalf("top-level keys = %v, want %v", keys, wantKeys)
		}

		entries, ok := raw["entries"].([]any)
		if !ok || len(entries) != 0 {
			t.Fatalf("entries = %#v, want empty []", raw["entries"])
		}
		groups, ok := raw["groups"].([]any)
		if !ok || len(groups) != 2 {
			t.Fatalf("groups = %#v, want 2 items", raw["groups"])
		}
		g0 := groups[0].(map[string]any)
		gKeys := make([]string, 0, len(g0))
		for k := range g0 {
			gKeys = append(gKeys, k)
		}
		slices.Sort(gKeys)
		wantGroupKeys := []string{"count", "max_delta_ms", "pattern", "sample_trace_id", "service"}
		if !slices.Equal(gKeys, wantGroupKeys) {
			t.Fatalf("group keys = %v, want %v", gKeys, wantGroupKeys)
		}
		if g0["service"] != "postgres" || g0["count"].(float64) != 2 || g0["max_delta_ms"].(float64) != 613 {
			t.Errorf("unexpected group[0]: %#v", g0)
		}
	})

	t.Run("zero errors encodes empty arrays and empty map", func(t *testing.T) {
		var buf bytes.Buffer
		if err := RenderErrors(&buf, trace.ErrorReport{}, Options{Format: FormatJSON}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(buf.String(), `"by_service": {}`) ||
			!strings.Contains(buf.String(), `"groups": []`) ||
			!strings.Contains(buf.String(), `"entries": []`) {
			t.Errorf("empty JSON should not emit nulls:\n%s", buf.String())
		}
	})
}

func TestRenderErrorsTerminalMarkdownAndSanitization(t *testing.T) {
	t.Run("plain ungrouped and grouped tables emit zero ANSI", func(t *testing.T) {
		var plain bytes.Buffer
		err := RenderErrors(&plain, sampleErrorReport(false), Options{Format: FormatAuto, IsTTY: false, Location: time.UTC})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(plain.String(), "\x1b") {
			t.Fatalf("plain output emitted ANSI:\n%q", plain.String())
		}
		for _, want := range []string{
			"3 errors across 2 traces (postgres: 2, payment: 1)",
			"TIME", "SVC", "TRACE", "DELTA", "MESSAGE",
			"613ms",
			"slow seq scan on order_items (missing index)",
		} {
			if !strings.Contains(plain.String(), want) {
				t.Errorf("plain ungrouped missing %q:\n%s", want, plain.String())
			}
		}

		var grouped bytes.Buffer
		err = RenderErrors(&grouped, sampleErrorReport(true), Options{Format: FormatPlain, ASCII: true})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(grouped.String(), "\x1b") {
			t.Fatalf("plain grouped emitted ANSI:\n%q", grouped.String())
		}
		for _, want := range []string{
			"COUNT", "SVC", "SAMPLE TRACE", "MAX DELTA", "PATTERN",
			"613ms",
			"---",
		} {
			if !strings.Contains(grouped.String(), want) {
				t.Errorf("plain grouped missing %q:\n%s", want, grouped.String())
			}
		}
	})

	t.Run("TTY styles output; NoColor disables ANSI", func(t *testing.T) {
		th := theme.Default(true)
		var ttyBuf bytes.Buffer
		if err := RenderErrors(&ttyBuf, sampleErrorReport(false), Options{Format: FormatAuto, IsTTY: true, Width: 90, Theme: &th, Location: time.UTC}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(ttyBuf.String(), "\x1b") {
			t.Fatalf("expected ANSI styling in TTY mode:\n%s", ttyBuf.String())
		}
		stripped := ingest.StripControl(ttyBuf.String())
		if !strings.Contains(stripped, "3 errors across 2 traces (postgres: 2, payment: 1)") {
			t.Errorf("stripped TTY missing header:\n%s", stripped)
		}

		var ncBuf bytes.Buffer
		if err := RenderErrors(&ncBuf, sampleErrorReport(false), Options{Format: FormatAuto, IsTTY: true, Width: 90, NoColor: true, Theme: &th}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(ncBuf.String(), "\x1b") {
			t.Fatalf("NoColor emitted ANSI:\n%q", ncBuf.String())
		}
	})

	t.Run("Markdown escapes pipes and strips control sequences", func(t *testing.T) {
		rep := sampleErrorReport(false)
		rep.Groups[0].Pattern = "bad\x1b[31m | msg\x1b]52;c;evil\x07\nline2"
		var md bytes.Buffer
		if err := RenderErrors(&md, rep, Options{Format: FormatMarkdown, IsTTY: true}); err != nil {
			t.Fatal(err)
		}
		out := md.String()
		if strings.ContainsAny(out, "\x1b\x07") || strings.Contains(out, "]52;") {
			t.Fatalf("Markdown leaked control chars:\n%q", out)
		}
		for _, want := range []string{
			"- **Total errors:** 3",
			"- **Affected traces:** 2",
			"- **By service:** postgres: 2, payment: 1",
			"| Count | Service | Sample Trace | Max Delta | Pattern |",
			`bad \| msg line2`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("Markdown missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("nil writer returns ErrNilWriter", func(t *testing.T) {
		if err := RenderErrors(nil, trace.ErrorReport{}, Options{}); !errors.Is(err, ErrNilWriter) {
			t.Errorf("RenderErrors(nil) = %v, want ErrNilWriter", err)
		}
	})
}
