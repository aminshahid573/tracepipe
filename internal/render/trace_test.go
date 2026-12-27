package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

func buildSampleRichTrace() *trace.Trace {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	entries := []store.StoredEntry{
		{
			Seq: 1,
			Entry: parser.Entry{
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "root-1",
				Service:      "api-gateway",
				Level:        parser.LevelError,
				Message:      "POST /v1/checkout failed",
				StartTime:    base,
				HasStartTime: true,
				Duration:     803 * time.Millisecond,
				HasDuration:  true,
			},
		},
		{
			Seq: 2,
			Entry: parser.Entry{
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "auth-1",
				ParentSpanID: "root-1",
				Service:      "auth",
				Level:        parser.LevelInfo,
				Message:      "verify jwt",
				StartTime:    base.Add(5 * time.Millisecond),
				HasStartTime: true,
				Duration:     18 * time.Millisecond,
				HasDuration:  true,
			},
		},
		{
			Seq: 3,
			Entry: parser.Entry{
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "orders-1",
				ParentSpanID: "root-1",
				Service:      "orders",
				Level:        parser.LevelError,
				Message:      "create order",
				StartTime:    base.Add(25 * time.Millisecond),
				HasStartTime: true,
				Duration:     760 * time.Millisecond,
				HasDuration:  true,
			},
		},
		{
			Seq: 4,
			Entry: parser.Entry{
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "pg-1",
				ParentSpanID: "orders-1",
				Service:      "postgres",
				Level:        parser.LevelInfo,
				Message:      "insert order row",
				StartTime:    base.Add(30 * time.Millisecond),
				HasStartTime: true,
				Duration:     80 * time.Millisecond,
				HasDuration:  true,
			},
		},
		{
			Seq: 5,
			Entry: parser.Entry{
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "pay-1",
				ParentSpanID: "orders-1",
				Service:      "payment",
				Level:        parser.LevelError,
				Message:      "charge gateway timeout",
				StartTime:    base.Add(114 * time.Millisecond),
				HasStartTime: true,
				Duration:     669 * time.Millisecond,
				HasDuration:  true,
			},
		},
		{
			Seq: 6,
			Entry: parser.Entry{
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "evt-1",
				ParentSpanID: "orders-1",
				Service:      "orders",
				Level:        parser.LevelWarn,
				Message:      "retrying payment",
				Time:         base.Add(400 * time.Millisecond),
				HasTime:      true,
			},
		},
	}
	return trace.Build("76f3cc95746c1855ec16566f5ebff4b0", entries)
}

func TestRenderTraceJSONSchemaAndEmptySlices(t *testing.T) {
	tr := buildSampleRichTrace()

	var buf bytes.Buffer
	if err := RenderTrace(&buf, tr, Options{Format: FormatJSON, IsTTY: true}); err != nil {
		t.Fatalf("RenderTrace JSON err = %v", err)
	}
	if strings.Contains(buf.String(), "\x1b") {
		t.Fatalf("JSON output leaked ANSI:\n%s", buf.String())
	}

	var raw map[string]any
	if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, buf.String())
	}

	wantTopKeys := []string{
		"critical_path_count",
		"error_count",
		"services",
		"span_count",
		"spans",
		"total_ms",
		"trace_id",
	}
	gotTopKeys := make([]string, 0, len(raw))
	for k := range raw {
		gotTopKeys = append(gotTopKeys, k)
	}
	slices.Sort(gotTopKeys)
	if !slices.Equal(gotTopKeys, wantTopKeys) {
		t.Fatalf("top-level JSON keys = %v, want %v", gotTopKeys, wantTopKeys)
	}

	var decoded TraceJSON
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal TraceJSON: %v", err)
	}
	if decoded.TraceID != "76f3cc95746c1855ec16566f5ebff4b0" {
		t.Errorf("trace_id = %q", decoded.TraceID)
	}
	if decoded.TotalMS != 803 || decoded.SpanCount != 6 || decoded.ErrorCount != 3 {
		t.Errorf("counts = (total=%d spans=%d err=%d), want (803, 6, 3)", decoded.TotalMS, decoded.SpanCount, decoded.ErrorCount)
	}
	if decoded.CriticalPathCount != len(tr.CriticalPath) || decoded.CriticalPathCount == 0 {
		t.Errorf("critical_path_count = %d, want %d (>0)", decoded.CriticalPathCount, len(tr.CriticalPath))
	}
	wantSvcs := []string{"api-gateway", "auth", "orders", "postgres", "payment"}
	if !slices.Equal(decoded.Services, wantSvcs) {
		t.Errorf("services = %v, want %v", decoded.Services, wantSvcs)
	}

	rawSpans, ok := raw["spans"].([]any)
	if !ok || len(rawSpans) != 6 {
		t.Fatalf("spans len = %d, want 6", len(rawSpans))
	}
	wantSpanKeys := []string{
		"duration_ms",
		"is_critical",
		"is_error",
		"is_point",
		"level",
		"message",
		"offset_ms",
		"parent_id",
		"service",
		"span_id",
	}
	firstSpan := rawSpans[0].(map[string]any)
	gotSpanKeys := make([]string, 0, len(firstSpan))
	for k := range firstSpan {
		gotSpanKeys = append(gotSpanKeys, k)
	}
	slices.Sort(gotSpanKeys)
	if !slices.Equal(gotSpanKeys, wantSpanKeys) {
		t.Fatalf("span JSON keys = %v, want %v", gotSpanKeys, wantSpanKeys)
	}

	// Verify payment span fields specifically.
	var paySpan *TraceSpanJSON
	var pointSpan *TraceSpanJSON
	for i := range decoded.Spans {
		if decoded.Spans[i].SpanID == "pay-1" {
			paySpan = &decoded.Spans[i]
		}
		if decoded.Spans[i].SpanID == "evt-1" {
			pointSpan = &decoded.Spans[i]
		}
	}
	if paySpan == nil {
		t.Fatal("missing pay-1 span")
	}
	if paySpan.ParentID != "orders-1" || paySpan.Service != "payment" || paySpan.Level != "ERR" ||
		paySpan.Message != "charge gateway timeout" || paySpan.OffsetMS != 114 || paySpan.DurationMS != 669 ||
		paySpan.IsPoint || !paySpan.IsError || !paySpan.IsCritical {
		t.Errorf("unexpected pay-1 span: %+v", paySpan)
	}
	if pointSpan == nil || !pointSpan.IsPoint || pointSpan.DurationMS != 0 || pointSpan.Level != "WRN" {
		t.Errorf("unexpected evt-1 point span: %+v", pointSpan)
	}

	// Empty / nil trace encodes [] rather than null.
	buf.Reset()
	if err := RenderTrace(&buf, nil, Options{Format: FormatJSON}); err != nil {
		t.Fatalf("RenderTrace(nil) JSON err = %v", err)
	}
	if !strings.Contains(buf.String(), `"services": []`) || !strings.Contains(buf.String(), `"spans": []`) {
		t.Errorf("nil trace JSON should emit [] not null:\n%s", buf.String())
	}
}

func TestRenderTraceMarkdown(t *testing.T) {
	tr := buildSampleRichTrace()

	var buf bytes.Buffer
	if err := RenderTrace(&buf, tr, Options{Format: FormatMarkdown, IsTTY: true}); err != nil {
		t.Fatalf("RenderTrace Markdown err = %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "\x1b") {
		t.Fatalf("Markdown output leaked ANSI:\n%s", out)
	}
	if !strings.HasPrefix(out, "### Trace #76f3cc95 (803ms · 3 errors)\n") {
		t.Errorf("unexpected Markdown header:\n%s", out)
	}
	if !strings.Contains(out, "| Span | Service | Level | Offset | Duration | Critical |") {
		t.Errorf("missing Markdown table header:\n%s", out)
	}
	if !strings.Contains(out, "| payment | ERR | +114ms | 669ms | yes |") {
		t.Errorf("missing payment row in Markdown:\n%s", out)
	}
	if !strings.Contains(out, "| orders | WRN | +400ms | point | no |") {
		t.Errorf("missing point event row in Markdown:\n%s", out)
	}

	// FormatTraceMarkdownBounded matches RenderTrace Markdown when unbounded.
	full, copied, truncated := FormatTraceMarkdownBounded(tr, false, 0)
	if full != out || copied != 6 || truncated {
		t.Fatalf("unbounded FormatTraceMarkdownBounded: copied=%d truncated=%v match=%v", copied, truncated, full == out)
	}

	// Bounded truncation stops cleanly on whole table-row boundaries.
	lines := strings.Split(strings.TrimSuffix(full, "\n"), "\n")
	// Header + blank + table header + separator + 2 data rows = 6 lines.
	capTwoRows := len(strings.Join(lines[:6], "\n")) + 1
	part, partCopied, partTrunc := FormatTraceMarkdownBounded(tr, false, capTwoRows)
	if !partTrunc || partCopied != 2 || len(part) > capTwoRows {
		t.Fatalf("bounded 2 rows: copied=%d truncated=%v len=%d cap=%d", partCopied, partTrunc, len(part), capTwoRows)
	}
	if !strings.HasSuffix(part, "\n") || strings.Count(strings.TrimSuffix(part, "\n"), "\n")+1 != 6 {
		t.Errorf("bounded output did not end on clean row boundary:\n%s", part)
	}

	// Cap smaller than header + first row returns empty with truncated=true.
	none, noneCopied, noneTrunc := FormatTraceMarkdownBounded(tr, false, 10)
	if !noneTrunc || noneCopied != 0 || none != "" {
		t.Fatalf("tiny cap: out=%q copied=%d truncated=%v, want empty/0/true", none, noneCopied, noneTrunc)
	}
}

func TestRenderTraceTTYPlainASCIIAndWidths(t *testing.T) {
	tr := buildSampleRichTrace()

	// TTY styled mode emits ANSI and expected header/columns/point marker.
	var ttyBuf bytes.Buffer
	if err := RenderTrace(&ttyBuf, tr, Options{Format: FormatAuto, IsTTY: true, Width: 100}); err != nil {
		t.Fatalf("RenderTrace TTY err = %v", err)
	}
	if !strings.Contains(ttyBuf.String(), "\x1b") {
		t.Fatalf("expected ANSI codes in TTY output:\n%s", ttyBuf.String())
	}
	stripped := ingest.StripControl(ttyBuf.String())
	wantHeader := "tracepipe WATERFALL #76f3cc95746c1855ec16566f5ebff4b0 · 6 spans · 3 err · 5 svcs · 803ms · crit~:"
	if !strings.Contains(stripped, wantHeader) {
		t.Errorf("TTY header mismatch:\ngot:\n%s\nwant prefix: %q", stripped, wantHeader)
	}
	for _, want := range []string{"SPAN", "DUR", "OFFSET", "◆", "!*", "charge gateway timeout", "669ms", "+114ms"} {
		if !strings.Contains(stripped, want) {
			t.Errorf("TTY output missing %q:\n%s", want, stripped)
		}
	}

	// Verify Unicode legend line is right-aligned with leading ─ rule filling the left side.
	wantUnicodeLegend := "█ crit~  ▓ err  ━ span  ◆ point  ! error  * critical"
	ttyLines := strings.Split(strings.TrimSuffix(stripped, "\n"), "\n")
	lastUnicode := ttyLines[len(ttyLines)-1]
	if gotW := lipgloss.Width(lastUnicode); gotW != 100 {
		t.Errorf("Unicode legend visual width = %d, want 100 (%q)", gotW, lastUnicode)
	}
	if !strings.HasSuffix(lastUnicode, wantUnicodeLegend) {
		t.Errorf("Unicode legend should be right-aligned with suffix %q, got %q", wantUnicodeLegend, lastUnicode)
	}
	unicodeLead := strings.TrimSuffix(lastUnicode, wantUnicodeLegend)
	if len(unicodeLead) == 0 || strings.Trim(unicodeLead, "─") != "" {
		t.Errorf("Unicode legend should have leading ─ rule characters, got prefix %q in %q", unicodeLead, lastUnicode)
	}

	// Piped / plain mode emits zero ANSI.
	var plainBuf bytes.Buffer
	if err := RenderTrace(&plainBuf, tr, Options{Format: FormatAuto, IsTTY: false, Width: 100}); err != nil {
		t.Fatalf("RenderTrace plain err = %v", err)
	}
	if strings.Contains(plainBuf.String(), "\x1b") {
		t.Fatalf("plain output emitted ANSI:\n%q", plainBuf.String())
	}
	if plainBuf.String() != stripped {
		t.Errorf("plain output differs from stripped TTY output:\nplain:\n%s\nstripped:\n%s", plainBuf.String(), stripped)
	}

	// ASCII plain mode emits pure 7-bit printable ASCII + newlines and right-aligned '-' rule legend.
	var asciiBuf bytes.Buffer
	if err := RenderTrace(&asciiBuf, tr, Options{Format: FormatPlain, ASCII: true, Width: 100}); err != nil {
		t.Fatalf("RenderTrace ASCII err = %v", err)
	}
	for i, b := range asciiBuf.Bytes() {
		if b != '\n' && (b < 0x20 || b > 0x7e) {
			t.Fatalf("ASCII output has non-ASCII byte 0x%02x at %d:\n%s", b, i, asciiBuf.String())
		}
	}
	wantASCIILegend := "# crit~  ! err  = span  * point  ! error  * critical"
	asciiLines := strings.Split(strings.TrimSuffix(asciiBuf.String(), "\n"), "\n")
	lastASCII := asciiLines[len(asciiLines)-1]
	if gotW := lipgloss.Width(lastASCII); gotW != 100 {
		t.Errorf("ASCII legend visual width = %d, want 100 (%q)", gotW, lastASCII)
	}
	if !strings.HasSuffix(lastASCII, wantASCIILegend) {
		t.Errorf("ASCII legend should be right-aligned with suffix %q, got %q", wantASCIILegend, lastASCII)
	}
	asciiLead := strings.TrimSuffix(lastASCII, wantASCIILegend)
	if len(asciiLead) == 0 || strings.Trim(asciiLead, "-") != "" {
		t.Errorf("ASCII legend should have leading - rule characters, got prefix %q in %q", asciiLead, lastASCII)
	}

	// Edge widths (negative, 0, tiny, narrow bar widths, medium, wide) must never panic,
	// leak ANSI in plain mode, or exceed terminal width on the legend line.
	for _, w := range []int{-10, 0, 1, 5, 11, 24, 36, 40, 52, 58, 80, 160} {
		var wb bytes.Buffer
		if err := RenderTrace(&wb, tr, Options{Format: FormatPlain, Width: w}); err != nil {
			t.Fatalf("RenderTrace width=%d err = %v", w, err)
		}
		if strings.Contains(wb.String(), "\x1b") {
			t.Fatalf("RenderTrace width=%d plain emitted ANSI", w)
		}
		if wb.Len() == 0 {
			t.Fatalf("RenderTrace width=%d produced empty output", w)
		}
		if w > 0 {
			lines := strings.Split(strings.TrimSuffix(wb.String(), "\n"), "\n")
			last := lines[len(lines)-1]
			if lw := lipgloss.Width(last); lw > w {
				t.Errorf("RenderTrace width=%d last line width %d exceeds %d: %q", w, lw, w, last)
			}
		}
	}

	// Direct guard checks on renderTraceLegendLine for zero/negative/narrow widths.
	stPlain := makeTraceTermStyles(theme.NoColor(), tr.ID)
	for _, w := range []int{-5, 0} {
		if got := renderTraceLegendLine(stPlain, theme.UnicodeIcons(), w); got != "" {
			t.Errorf("renderTraceLegendLine(width=%d) = %q, want empty", w, got)
		}
	}
	for _, w := range []int{1, 10, 30, 52, 53, 80} {
		got := renderTraceLegendLine(stPlain, theme.UnicodeIcons(), w)
		if lw := lipgloss.Width(got); lw > w {
			t.Errorf("renderTraceLegendLine(width=%d) width %d exceeds %d: %q", w, lw, w, got)
		}
	}
}

func TestRenderTraceFallbacksWhenSpanMetadataAbsent(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name        string
		entries     []store.StoredEntry
		wantContain string
	}{
		{
			name: "arrival list without timestamps",
			entries: []store.StoredEntry{
				{Seq: 1, Entry: parser.Entry{TraceID: "tr-notime", Service: "api", Message: "first"}},
				{Seq: 2, Entry: parser.Entry{TraceID: "tr-notime", Service: "db", Message: "second"}},
			},
			wantContain: "Arrival-order list: missing timestamps",
		},
		{
			name: "flat event timeline without span IDs or durations",
			entries: []store.StoredEntry{
				{Seq: 1, Entry: parser.Entry{TraceID: "tr-events", Service: "api", Message: "start", Time: base, HasTime: true}},
				{Seq: 2, Entry: parser.Entry{TraceID: "tr-events", Service: "api", Message: "done", Time: base.Add(50 * time.Millisecond), HasTime: true}},
			},
			wantContain: "Flat event timeline: no span_id/spanId",
		},
		{
			name: "nested point timeline without durations",
			entries: []store.StoredEntry{
				{Seq: 1, Entry: parser.Entry{TraceID: "tr-nested", SpanID: "s1", Service: "api", Message: "root", Time: base, HasTime: true}},
				{Seq: 2, Entry: parser.Entry{TraceID: "tr-nested", SpanID: "s2", ParentSpanID: "s1", Service: "db", Message: "child", Time: base.Add(10 * time.Millisecond), HasTime: true}},
			},
			wantContain: "Nested point timeline: no duration fields",
		},
		{
			name: "flat duration bars without parent links",
			entries: []store.StoredEntry{
				{Seq: 1, Entry: parser.Entry{TraceID: "tr-flat", Service: "api", Message: "a", Time: base.Add(20 * time.Millisecond), HasTime: true, Duration: 20 * time.Millisecond, HasDuration: true}},
				{Seq: 2, Entry: parser.Entry{TraceID: "tr-flat", Service: "db", Message: "b", Time: base.Add(50 * time.Millisecond), HasTime: true, Duration: 30 * time.Millisecond, HasDuration: true}},
			},
			wantContain: "Flat duration bars: no span_id/spanId or parent_span_id/parentSpanId",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := trace.Build("", tc.entries)
			var plainBuf, mdBuf bytes.Buffer
			if err := RenderTrace(&plainBuf, tr, Options{Format: FormatPlain, Width: 100}); err != nil {
				t.Fatalf("plain err = %v", err)
			}
			if !strings.Contains(plainBuf.String(), tc.wantContain) {
				t.Errorf("plain output missing fallback note %q:\n%s", tc.wantContain, plainBuf.String())
			}
			if err := RenderTrace(&mdBuf, tr, Options{Format: FormatMarkdown}); err != nil {
				t.Fatalf("md err = %v", err)
			}
			if !strings.Contains(mdBuf.String(), tc.wantContain) {
				t.Errorf("markdown output missing fallback note %q:\n%s", tc.wantContain, mdBuf.String())
			}
		})
	}
}

func TestRenderTraceSanitizesControlSequencesAndNilWriter(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	tr := trace.Build("tr\x1b[31m-evil\x1b[0m", []store.StoredEntry{
		{
			Seq: 1,
			Entry: parser.Entry{
				TraceID:      "tr\x1b[31m-evil\x1b[0m",
				SpanID:       "sp\x1b]52;c;bad\x071",
				Service:      "pay\x1b[31m|svc",
				Level:        parser.LevelError,
				Message:      "boom\x1b]52;c;evil\x07\nnext | pipe",
				StartTime:    base,
				HasStartTime: true,
				Duration:     25 * time.Millisecond,
				HasDuration:  true,
			},
		},
	})

	if err := RenderTrace(nil, tr, Options{Format: FormatPlain}); !errors.Is(err, ErrNilWriter) {
		t.Fatalf("RenderTrace(nil) err = %v, want ErrNilWriter", err)
	}

	th := theme.Default(true)
	for _, opts := range []Options{
		{Format: FormatPlain, Width: 100},
		{Format: FormatTTY, IsTTY: true, Theme: &th, Width: 100},
		{Format: FormatJSON},
		{Format: FormatMarkdown},
	} {
		var buf bytes.Buffer
		if err := RenderTrace(&buf, tr, opts); err != nil {
			t.Fatalf("format=%v err = %v", opts.Format, err)
		}
		out := buf.String()
		if strings.Contains(out, "\x07") || strings.Contains(out, "]52;") {
			t.Errorf("format=%v leaked OSC sequence:\n%q", opts.Format, out)
		}
		if opts.Format != FormatTTY && strings.Contains(out, "\x1b") {
			t.Errorf("format=%v leaked ESC:\n%q", opts.Format, out)
		}
		if opts.Format == FormatMarkdown && !strings.Contains(out, `pay\|svc`) {
			t.Errorf("Markdown did not escape pipe in service:\n%s", out)
		}
	}
}
