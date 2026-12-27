package render

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
)

func sampleFilterEntries() []parser.Entry {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	return []parser.Entry{
		{
			Time:        t0,
			HasTime:     true,
			Level:       parser.LevelInfo,
			Service:     "api-gateway",
			TraceID:     "76f3cc95746c1855ec16566f5ebff4b0",
			SpanID:      "sp-root",
			Duration:    12 * time.Millisecond,
			HasDuration: true,
			Message:     "POST /v1/checkout",
			Fields: map[string]any{
				"status": json.Number("200"),
				"path":   "/v1/checkout",
			},
			IsJSON:  true,
			Raw:     `{"time":"2026-12-23T10:00:00Z","level":"INFO","service":"api-gateway","msg":"POST /v1/checkout","status":200}`,
			LineNum: 1,
		},
		{
			Time:         t0.Add(620 * time.Millisecond),
			HasTime:      true,
			Level:        parser.LevelError,
			Service:      "payment",
			TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
			SpanID:       "sp-pay",
			ParentSpanID: "sp-root",
			Duration:     610 * time.Millisecond,
			HasDuration:  true,
			Message:      "charge gateway timeout",
			Stack:        "goroutine 1:\nmain.charge()",
			Fields: map[string]any{
				"status": json.Number("504"),
			},
			IsJSON:    true,
			Raw:       `{"time":"2026-12-23T10:00:00.620Z","level":"ERROR","service":"payment","msg":"charge gateway timeout","status":504}`,
			Source:    "prod.log",
			LineNum:   2,
			Truncated: false,
		},
	}
}

func TestNewFilterWriterNilWriter(t *testing.T) {
	if _, err := NewFilterWriter(nil, Options{}); err != ErrNilWriter {
		t.Fatalf("NewFilterWriter(nil) err = %v, want ErrNilWriter", err)
	}
}

func TestFilterWriterZeroMatchesWritesNothing(t *testing.T) {
	for _, format := range []Format{FormatPlain, FormatTTY, FormatJSON, FormatMarkdown} {
		var buf bytes.Buffer
		fw, err := NewFilterWriter(&buf, Options{Format: format, IsTTY: format == FormatTTY, Width: 100})
		if err != nil {
			t.Fatalf("format %v: NewFilterWriter err = %v", format, err)
		}
		if fw.Count() != 0 || buf.Len() != 0 {
			t.Fatalf("format %v: expected zero output before WriteEntry, got count=%d len=%d", format, fw.Count(), buf.Len())
		}
	}
}

func TestFilterWriterJSONLStreamingAndSanitization(t *testing.T) {
	var buf bytes.Buffer
	fw, err := NewFilterWriter(&buf, Options{
		Format:   FormatJSON,
		IsTTY:    true,
		Location: time.UTC,
	})
	if err != nil {
		t.Fatalf("NewFilterWriter: %v", err)
	}

	entries := sampleFilterEntries()
	// Inject untrusted ANSI/OSC escapes into every string field including nested Fields and Raw.
	entries[1].Service = "pay\x1b[31mment"
	entries[1].Message = "boom\x1b]52;c;evil\x07\nline2"
	entries[1].Raw = "\x1b[31m" + entries[1].Raw + "\x1b]52;c;bad\x07\x1b[0m"
	entries[1].Fields = map[string]any{
		"note\x1b[31m": "val\x1b[32m",
		"nested": map[string]any{
			"arr": []any{"ok\x1b[33m", json.Number("504")},
		},
	}

	if err := fw.WriteEntry(entries[0]); err != nil {
		t.Fatalf("WriteEntry[0]: %v", err)
	}
	// Streaming check: first JSONL line must already be written before entry 2 arrives.
	if lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n"); len(lines) != 1 {
		t.Fatalf("after 1 entry expected 1 JSONL line immediately, got %d:\n%s", len(lines), buf.String())
	}

	if err := fw.WriteEntry(entries[1]); err != nil {
		t.Fatalf("WriteEntry[1]: %v", err)
	}
	if fw.Count() != 2 {
		t.Fatalf("Count() = %d, want 2", fw.Count())
	}

	rawOut := buf.String()
	if strings.ContainsAny(rawOut, "\x1b\x07") || strings.Contains(rawOut, "]52;") {
		t.Fatalf("JSONL output leaked control sequences:\n%q", rawOut)
	}

	lines := strings.Split(strings.TrimSuffix(rawOut, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d JSONL lines, want 2", len(lines))
	}

	var first, second FilterEntryJSON
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("decode line 0: %v\n%s", err, lines[0])
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("decode line 1: %v\n%s", err, lines[1])
	}

	if first.Service != "api-gateway" || first.Level != "INFO" || first.DeltaMS != nil {
		t.Errorf("unexpected first JSONL record: %+v", first)
	}
	if first.DurationMS == nil || *first.DurationMS != 12 {
		t.Errorf("first DurationMS = %v, want 12", first.DurationMS)
	}
	if second.Service != "payment" || second.Message != "boom line2" || second.Level != "ERROR" {
		t.Errorf("unexpected second sanitized fields: %+v", second)
	}
	if second.DeltaMS == nil || *second.DeltaMS != 620 {
		t.Errorf("second DeltaMS = %v, want 620", second.DeltaMS)
	}
	if second.DurationMS == nil || *second.DurationMS != 610 {
		t.Errorf("second DurationMS = %v, want 610", second.DurationMS)
	}
	if !strings.Contains(second.Raw, `"status":504`) {
		t.Errorf("second Raw missing original JSON content: %q", second.Raw)
	}
	if second.Fields["note"] != "val" {
		t.Errorf("second Fields[note] = %v, want %q", second.Fields["note"], "val")
	}
}

func TestFilterWriterMarkdownTableAndEscaping(t *testing.T) {
	var buf bytes.Buffer
	fw, err := NewFilterWriter(&buf, Options{
		Format:   FormatMarkdown,
		IsTTY:    true,
		Location: time.UTC,
	})
	if err != nil {
		t.Fatalf("NewFilterWriter: %v", err)
	}

	entries := sampleFilterEntries()
	entries[1].Message = "pipe | \x1b[31merror\x1b[0m\nnext"
	for _, e := range entries {
		if err := fw.WriteEntry(e); err != nil {
			t.Fatalf("WriteEntry: %v", err)
		}
	}

	out := buf.String()
	if strings.Contains(out, "\x1b") {
		t.Fatalf("Markdown output emitted ANSI:\n%q", out)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 Markdown lines (header + sep + 2 rows), got %d:\n%s", len(lines), out)
	}
	if lines[0] != "| Time | Service | Level | Trace | Delta | Message |" {
		t.Errorf("header = %q", lines[0])
	}
	if !strings.Contains(lines[2], "| 10:00:00.000 | api-gateway | INF |") {
		t.Errorf("row 0 unexpected: %q", lines[2])
	}
	if !strings.Contains(lines[3], "| 10:00:00.620 | payment | ERR |") ||
		!strings.Contains(lines[3], "| 620ms |") ||
		!strings.Contains(lines[3], `pipe \| error next`) {
		t.Errorf("row 1 unexpected: %q", lines[3])
	}
}

func TestFilterWriterTTYStyledVsPlainAndWriteEntryWithDelta(t *testing.T) {
	entries := sampleFilterEntries()
	entries[1].Message = "charge gateway \x1b[31mtimeout\x1b[0m"

	// Styled TTY mode emits ANSI and standard columns.
	var ttyBuf bytes.Buffer
	ttyFW, err := NewFilterWriter(&ttyBuf, Options{
		Format:   FormatAuto,
		IsTTY:    true,
		Width:    110,
		Location: time.UTC,
	})
	if err != nil {
		t.Fatalf("NewFilterWriter TTY: %v", err)
	}
	for _, e := range entries {
		if err := ttyFW.WriteEntry(e); err != nil {
			t.Fatalf("TTY WriteEntry: %v", err)
		}
	}
	if !strings.Contains(ttyBuf.String(), "\x1b") {
		t.Fatalf("expected ANSI styling in TTY mode:\n%s", ttyBuf.String())
	}
	plainFromTTY := ingest.StripControl(ttyBuf.String())
	for _, want := range []string{"TIME", "SVC", "LVL", "TRACE", "DELTA", "MESSAGE", "10:00:00.000", "api-gateway", "INF", "620ms", "charge gateway timeout"} {
		if !strings.Contains(plainFromTTY, want) {
			t.Errorf("stripped TTY output missing %q:\n%s", want, plainFromTTY)
		}
	}

	// Plain piped mode emits zero ANSI and does NOT truncate long messages.
	longMsg := strings.Repeat("abcdefghij", 15)
	entries[1].Message = longMsg
	var plainBuf bytes.Buffer
	plainFW, err := NewFilterWriter(&plainBuf, Options{
		Format:   FormatAuto,
		IsTTY:    false,
		Location: time.UTC,
	})
	if err != nil {
		t.Fatalf("NewFilterWriter plain: %v", err)
	}
	for _, e := range entries {
		if err := plainFW.WriteEntry(e); err != nil {
			t.Fatalf("plain WriteEntry: %v", err)
		}
	}
	if strings.Contains(plainBuf.String(), "\x1b") {
		t.Fatalf("piped plain output emitted ANSI:\n%q", plainBuf.String())
	}
	if !strings.Contains(plainBuf.String(), longMsg) {
		t.Errorf("piped plain output truncated message:\n%s", plainBuf.String())
	}

	// WriteEntryWithDelta renders the caller-supplied delta even on the first emitted row.
	var deltaBuf bytes.Buffer
	deltaFW, err := NewFilterWriter(&deltaBuf, Options{
		Format:   FormatPlain,
		IsTTY:    false,
		ASCII:    true,
		Location: time.UTC,
	})
	if err != nil {
		t.Fatalf("NewFilterWriter delta: %v", err)
	}
	if err := deltaFW.WriteEntryWithDelta(entries[1], 750*time.Millisecond, true); err != nil {
		t.Fatalf("WriteEntryWithDelta: %v", err)
	}
	if !strings.Contains(deltaBuf.String(), "750ms") || !strings.Contains(deltaBuf.String(), "#76f..b0") {
		t.Errorf("WriteEntryWithDelta output unexpected:\n%s", deltaBuf.String())
	}
}
