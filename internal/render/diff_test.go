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

func buildSampleDiff() *trace.TraceDiff {
	baseTime := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	trA := trace.Build("f689aabbccddeeff00112233445566fa", []store.StoredEntry{
		{
			Seq: 1,
			Entry: parser.Entry{
				TraceID:      "f689aabbccddeeff00112233445566fa",
				SpanID:       "a-root",
				Service:      "api-gateway",
				Level:        parser.LevelInfo,
				Message:      "POST /v1/checkout",
				StartTime:    baseTime,
				HasStartTime: true,
				Duration:     57 * time.Millisecond,
				HasDuration:  true,
			},
		},
		{
			Seq: 2,
			Entry: parser.Entry{
				TraceID:      "f689aabbccddeeff00112233445566fa",
				SpanID:       "a-auth",
				ParentSpanID: "a-root",
				Service:      "auth",
				Level:        parser.LevelInfo,
				Message:      "verify jwt",
				StartTime:    baseTime.Add(2 * time.Millisecond),
				HasStartTime: true,
				Duration:     8 * time.Millisecond,
				HasDuration:  true,
			},
		},
		{
			Seq: 3,
			Entry: parser.Entry{
				TraceID:      "f689aabbccddeeff00112233445566fa",
				SpanID:       "a-pay",
				ParentSpanID: "a-root",
				Service:      "payment",
				Level:        parser.LevelInfo,
				Message:      "charge gateway",
				StartTime:    baseTime.Add(10 * time.Millisecond),
				HasStartTime: true,
				Duration:     47 * time.Millisecond,
				HasDuration:  true,
			},
		},
		{
			Seq: 4,
			Entry: parser.Entry{
				TraceID:      "f689aabbccddeeff00112233445566fa",
				SpanID:       "a-cache",
				ParentSpanID: "a-root",
				Service:      "cache",
				Level:        parser.LevelInfo,
				Message:      "warm session",
				StartTime:    baseTime.Add(5 * time.Millisecond),
				HasStartTime: true,
				Duration:     12 * time.Millisecond,
				HasDuration:  true,
			},
		},
	})

	trB := trace.Build("76f3cc95746c1855ec16566f5ebff4b0", []store.StoredEntry{
		{
			Seq: 10,
			Entry: parser.Entry{
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "b-root",
				Service:      "api-gateway",
				Level:        parser.LevelError,
				Message:      "POST /v1/checkout",
				StartTime:    baseTime.Add(time.Minute),
				HasStartTime: true,
				Duration:     803 * time.Millisecond,
				HasDuration:  true,
			},
		},
		{
			Seq: 11,
			Entry: parser.Entry{
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "b-auth",
				ParentSpanID: "b-root",
				Service:      "auth",
				Level:        parser.LevelInfo,
				Message:      "verify jwt",
				StartTime:    baseTime.Add(time.Minute + 2*time.Millisecond),
				HasStartTime: true,
				Duration:     5 * time.Millisecond,
				HasDuration:  true,
			},
		},
		{
			Seq: 12,
			Entry: parser.Entry{
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "b-pay",
				ParentSpanID: "b-root",
				Service:      "payment",
				Level:        parser.LevelError,
				Message:      "charge gateway",
				StartTime:    baseTime.Add(time.Minute + 114*time.Millisecond),
				HasStartTime: true,
				Duration:     669 * time.Millisecond,
				HasDuration:  true,
			},
		},
		{
			Seq: 13,
			Entry: parser.Entry{
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "b-retry",
				ParentSpanID: "b-root",
				Service:      "orders",
				Level:        parser.LevelError,
				Message:      "fallback retry",
				StartTime:    baseTime.Add(time.Minute + 785*time.Millisecond),
				HasStartTime: true,
				Duration:     18 * time.Millisecond,
				HasDuration:  true,
			},
		},
	})

	return trace.Diff(trA, trB)
}

func TestRenderDiffJSONSchemaAndStatuses(t *testing.T) {
	d := buildSampleDiff()

	var buf bytes.Buffer
	if err := RenderDiff(&buf, d, Options{Format: FormatJSON, IsTTY: true}); err != nil {
		t.Fatalf("RenderDiff JSON err = %v", err)
	}
	if strings.Contains(buf.String(), "\x1b") {
		t.Fatalf("JSON output leaked ANSI:\n%s", buf.String())
	}

	var raw map[string]any
	if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, buf.String())
	}

	wantTopKeys := []string{
		"base_total_ms",
		"base_trace_id",
		"delta_ms",
		"ratio",
		"spans",
		"target_total_ms",
		"target_trace_id",
	}
	gotTopKeys := make([]string, 0, len(raw))
	for k := range raw {
		gotTopKeys = append(gotTopKeys, k)
	}
	slices.Sort(gotTopKeys)
	if !slices.Equal(gotTopKeys, wantTopKeys) {
		t.Fatalf("top-level JSON keys = %v, want %v", gotTopKeys, wantTopKeys)
	}

	var decoded DiffJSON
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal DiffJSON: %v", err)
	}
	if decoded.BaseTraceID != "f689aabbccddeeff00112233445566fa" ||
		decoded.TargetTraceID != "76f3cc95746c1855ec16566f5ebff4b0" {
		t.Errorf("trace IDs = (%q, %q)", decoded.BaseTraceID, decoded.TargetTraceID)
	}
	if decoded.BaseTotalMS != 57 || decoded.TargetTotalMS != 803 || decoded.DeltaMS != 746 || decoded.Ratio != 14.1 {
		t.Errorf("totals = (base=%d target=%d delta=%d ratio=%.1f), want (57, 803, 746, 14.1)",
			decoded.BaseTotalMS, decoded.TargetTotalMS, decoded.DeltaMS, decoded.Ratio)
	}

	rawSpans := raw["spans"].([]any)
	wantSpanKeys := []string{"base_ms", "delta_ms", "operation", "service", "status", "target_ms"}
	firstSpan := rawSpans[0].(map[string]any)
	gotSpanKeys := make([]string, 0, len(firstSpan))
	for k := range firstSpan {
		gotSpanKeys = append(gotSpanKeys, k)
	}
	slices.Sort(gotSpanKeys)
	if !slices.Equal(gotSpanKeys, wantSpanKeys) {
		t.Fatalf("span JSON keys = %v, want %v", gotSpanKeys, wantSpanKeys)
	}

	byOp := make(map[string]DiffSpanJSON, len(decoded.Spans))
	for _, s := range decoded.Spans {
		byOp[s.Service+":"+s.Operation] = s
	}
	if pay := byOp["payment:charge gateway"]; pay.BaseMS != 47 || pay.TargetMS != 669 || pay.DeltaMS != 622 || pay.Status != "new_error" {
		t.Errorf("payment span = %+v", pay)
	}
	if auth := byOp["auth:verify jwt"]; auth.DeltaMS != -3 || auth.Status != "faster" {
		t.Errorf("auth span = %+v", auth)
	}
	if cache := byOp["cache:warm session"]; cache.BaseMS != 12 || cache.TargetMS != 0 || cache.DeltaMS != -12 || cache.Status != "removed" {
		t.Errorf("cache span = %+v", cache)
	}
	if retry := byOp["orders:fallback retry"]; retry.BaseMS != 0 || retry.TargetMS != 18 || retry.DeltaMS != 18 || retry.Status != "new_error" {
		t.Errorf("orders retry span = %+v", retry)
	}

	// Nil diff emits empty [] not null and ratio 0.
	buf.Reset()
	if err := RenderDiff(&buf, nil, Options{Format: FormatJSON}); err != nil {
		t.Fatalf("RenderDiff(nil) JSON err = %v", err)
	}
	if !strings.Contains(buf.String(), `"spans": []`) {
		t.Errorf("nil diff JSON should emit [] not null:\n%s", buf.String())
	}
}

func TestRenderDiffMarkdownSortedByLargestPositiveDelta(t *testing.T) {
	d := buildSampleDiff()

	var buf bytes.Buffer
	if err := RenderDiff(&buf, d, Options{Format: FormatMarkdown, IsTTY: true}); err != nil {
		t.Fatalf("RenderDiff Markdown err = %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "\x1b") {
		t.Fatalf("Markdown output leaked ANSI:\n%s", out)
	}
	if !strings.Contains(out, "### Diff #f689…fa (57ms, OK) -> #76f3…b0 (803ms, 3 ERR) [+746ms · 14.1x slower]") {
		t.Errorf("unexpected Markdown summary:\n%s", out)
	}

	lines := strings.Split(strings.TrimSpace(out), "\n")
	var dataRows []string
	for _, ln := range lines {
		if strings.HasPrefix(ln, "| ") && !strings.HasPrefix(ln, "| Service |") && !strings.HasPrefix(ln, "| --- |") {
			dataRows = append(dataRows, ln)
		}
	}
	if len(dataRows) != 5 {
		t.Fatalf("got %d markdown rows, want 5:\n%s", len(dataRows), out)
	}
	// Expected descending delta_ms order:
	// 1. api-gateway POST /v1/checkout (+746ms)
	// 2. payment charge gateway (+622ms)
	// 3. orders fallback retry (+18ms)
	// 4. auth verify jwt (-3ms)
	// 5. cache warm session (-12ms)
	wantOrder := []string{
		"| api-gateway | POST /v1/checkout |",
		"| payment | charge gateway |",
		"| orders | fallback retry |",
		"| auth | verify jwt |",
		"| cache | warm session |",
	}
	for i, wantPrefix := range wantOrder {
		if !strings.HasPrefix(dataRows[i], wantPrefix) {
			t.Errorf("row[%d] = %q, want prefix %q\nfull:\n%s", i, dataRows[i], wantPrefix, out)
		}
	}
}

func TestRenderDiffTTYPlainASCIIAndWidths(t *testing.T) {
	d := buildSampleDiff()

	// TTY styled output has ANSI and expected header/columns.
	var ttyBuf bytes.Buffer
	if err := RenderDiff(&ttyBuf, d, Options{Format: FormatAuto, IsTTY: true, Width: 100}); err != nil {
		t.Fatalf("RenderDiff TTY err = %v", err)
	}
	if !strings.Contains(ttyBuf.String(), "\x1b") {
		t.Fatalf("expected ANSI codes in TTY diff output:\n%s", ttyBuf.String())
	}
	stripped := ingest.StripControl(ttyBuf.String())
	wantHeader := "DIFF  #f689…fa (57ms, OK)  ->  #76f3…b0 (803ms, 3 ERR)   [+746ms · 14.1x slower]"
	if !strings.Contains(stripped, wantHeader) {
		t.Errorf("TTY diff header mismatch:\ngot:\n%s\nwant: %q", stripped, wantHeader)
	}
	for _, want := range []string{"SVC", "OPERATION", "BASE", "TARGET", "DELTA", "STATUS", "NEW ERR", "FASTER", "REMOVED"} {
		if !strings.Contains(stripped, want) {
			t.Errorf("TTY diff missing %q:\n%s", want, stripped)
		}
	}

	// Plain / piped mode has zero ANSI and matches stripped TTY output.
	var plainBuf bytes.Buffer
	if err := RenderDiff(&plainBuf, d, Options{Format: FormatAuto, IsTTY: false, Width: 100}); err != nil {
		t.Fatalf("RenderDiff plain err = %v", err)
	}
	if strings.Contains(plainBuf.String(), "\x1b") {
		t.Fatalf("plain diff emitted ANSI:\n%q", plainBuf.String())
	}
	if plainBuf.String() != stripped {
		t.Errorf("plain diff differs from stripped TTY diff:\nplain:\n%s\nstripped:\n%s", plainBuf.String(), stripped)
	}

	// ASCII mode emits pure 7-bit printable ASCII + newlines.
	var asciiBuf bytes.Buffer
	if err := RenderDiff(&asciiBuf, d, Options{Format: FormatPlain, ASCII: true, Width: 100}); err != nil {
		t.Fatalf("RenderDiff ASCII err = %v", err)
	}
	for i, b := range asciiBuf.Bytes() {
		if b != '\n' && (b < 0x20 || b > 0x7e) {
			t.Fatalf("ASCII diff has non-ASCII byte 0x%02x at %d:\n%s", b, i, asciiBuf.String())
		}
	}

	// Tiny, zero, and negative widths never panic and never emit ANSI in plain mode.
	for _, w := range []int{-5, 0, 1, 10, 30, 50, 80, 140} {
		var wb bytes.Buffer
		if err := RenderDiff(&wb, d, Options{Format: FormatPlain, Width: w}); err != nil {
			t.Fatalf("RenderDiff width=%d err = %v", w, err)
		}
		if strings.Contains(wb.String(), "\x1b") {
			t.Fatalf("RenderDiff width=%d plain emitted ANSI", w)
		}
		if wb.Len() == 0 {
			t.Fatalf("RenderDiff width=%d produced empty output", w)
		}
	}
}

func TestRenderDiffSanitizationAndNilWriter(t *testing.T) {
	baseTime := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	trA := trace.Build("a\x1b[31m-id", []store.StoredEntry{
		{Seq: 1, Entry: parser.Entry{TraceID: "a\x1b[31m-id", Service: "svc\x1b[31m|a", Message: "op\x1b]52;c;evil\x07\nline", StartTime: baseTime, HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true}},
	})
	trB := trace.Build("b\x1b[31m-id", []store.StoredEntry{
		{Seq: 2, Entry: parser.Entry{TraceID: "b\x1b[31m-id", Service: "svc\x1b[31m|a", Level: parser.LevelError, Message: "op\x1b]52;c;evil\x07\nline", StartTime: baseTime, HasStartTime: true, Duration: 20 * time.Millisecond, HasDuration: true}},
	})
	d := trace.Diff(trA, trB)

	if err := RenderDiff(nil, d, Options{Format: FormatPlain}); !errors.Is(err, ErrNilWriter) {
		t.Fatalf("RenderDiff(nil) err = %v, want ErrNilWriter", err)
	}

	th := theme.Default(true)
	for _, opts := range []Options{
		{Format: FormatPlain, Width: 100},
		{Format: FormatTTY, IsTTY: true, Theme: &th, Width: 100},
		{Format: FormatJSON},
		{Format: FormatMarkdown},
	} {
		var buf bytes.Buffer
		if err := RenderDiff(&buf, d, opts); err != nil {
			t.Fatalf("format=%v err = %v", opts.Format, err)
		}
		out := buf.String()
		if strings.Contains(out, "\x07") || strings.Contains(out, "]52;") {
			t.Errorf("format=%v leaked OSC sequence:\n%q", opts.Format, out)
		}
		if opts.Format != FormatTTY && strings.Contains(out, "\x1b") {
			t.Errorf("format=%v leaked ESC:\n%q", opts.Format, out)
		}
		if opts.Format == FormatMarkdown && !strings.Contains(out, `svc\|a`) {
			t.Errorf("Markdown did not escape pipe in service:\n%s", out)
		}
	}
}
