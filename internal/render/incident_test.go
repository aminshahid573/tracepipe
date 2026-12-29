package render

import (
	"strings"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

func buildSampleIncidentTrace() *trace.Trace {
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	entries := []store.StoredEntry{
		{
			Seq: 1,
			Entry: parser.Entry{
				Time:        base.Add(800 * time.Millisecond),
				HasTime:     true,
				Level:       parser.LevelError,
				Service:     "api|gateway\x1b[31m",
				TraceID:     "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:      "sp-root",
				Duration:    800 * time.Millisecond,
				HasDuration: true,
				Message:     "POST /checkout | failed\x1b]52;c;evil\x07",
			},
		},
		{
			Seq: 2,
			Entry: parser.Entry{
				Time:         base.Add(780 * time.Millisecond),
				HasTime:      true,
				Level:        parser.LevelError,
				Service:      "payment",
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "sp-pay",
				ParentSpanID: "sp-root",
				Duration:     669 * time.Millisecond,
				HasDuration:  true,
				Message:      "charge gateway timeout | retry=3",
			},
		},
	}
	return trace.Build("76f3cc95746c1855ec16566f5ebff4b0", entries)
}

func TestFormatIncidentMarkdownBoundedSanitizesAndCombines(t *testing.T) {
	tr := buildSampleIncidentTrace()
	summary := "## Root Cause\n\x1b[31mPayment\x1b[0m span `sp-pay` timed out after 669ms.\x1b]52;c;bad\x07"
	meta := IncidentMetadata{
		Provider: "openai|cloud",
		Model:    "gpt-6.2-sol",
		TraceID:  tr.ID,
	}

	out, rows, truncated := FormatIncidentMarkdownBounded(summary, tr, meta, false, 0)
	if truncated {
		t.Fatal("expected unbounded incident report not to truncate")
	}
	if rows != 2 {
		t.Fatalf("traceRows = %d, want 2", rows)
	}
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Fatalf("incident markdown leaked control sequences: %q", out)
	}
	for _, want := range []string{
		"## Incident Report",
		"### AI Root-Cause Summary",
		"Payment span `sp-pay` timed out after 669ms.",
		"### Trace #76f3cc95",
		"| Span | Service | Level | Offset | Duration | Critical |",
		`api\|gateway`,
		`POST /checkout \| failed`,
		`openai\|cloud/gpt-6.2-sol`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("incident markdown missing %q:\n%s", want, out)
		}
	}
}

func TestFormatIncidentMarkdownBoundedRespectsMaxBytesAndFallbacks(t *testing.T) {
	tr := buildSampleIncidentTrace()
	full, _, _ := FormatIncidentMarkdownBounded("Short root cause.", tr, IncidentMetadata{TraceID: tr.ID}, true, 0)

	// Cap tightly so only the first waterfall row fits (not both).
	capBytes := len(full) - 40
	capped, rows, truncated := FormatIncidentMarkdownBounded("Short root cause.", tr, IncidentMetadata{TraceID: tr.ID}, true, capBytes)
	if !truncated {
		t.Fatalf("expected truncation at %d bytes (full=%d)", capBytes, len(full))
	}
	if len(capped) > capBytes {
		t.Fatalf("capped len %d exceeds budget %d", len(capped), capBytes)
	}
	if rows >= 2 {
		t.Fatalf("expected fewer than 2 rows under tight cap, got %d", rows)
	}

	// Empty summary + valid trace still produces valid report with note.
	noAI, noAIRows, _ := FormatIncidentMarkdownBounded("", tr, IncidentMetadata{TraceID: tr.ID}, false, 0)
	if noAIRows != 2 || !strings.Contains(noAI, "_No AI diagnosis generated yet._") {
		t.Fatalf("unexpected no-AI fallback: rows=%d\n%s", noAIRows, noAI)
	}

	// Summary only + nil trace still produces valid report.
	aiOnly, aiOnlyRows, _ := FormatIncidentMarkdownBounded("Root cause only.", nil, IncidentMetadata{}, false, 0)
	if aiOnlyRows != 0 || !strings.Contains(aiOnly, "Root cause only.") {
		t.Fatalf("unexpected AI-only fallback: rows=%d\n%s", aiOnlyRows, aiOnly)
	}

	// Neither summary nor trace -> empty.
	empty, emptyRows, emptyTrunc := FormatIncidentMarkdownBounded("", nil, IncidentMetadata{}, false, 0)
	if empty != "" || emptyRows != 0 || emptyTrunc {
		t.Fatalf("expected empty output when both summary and trace absent, got %q %d %v", empty, emptyRows, emptyTrunc)
	}
}
