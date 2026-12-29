package render

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestRenderAskJSONExactSchema(t *testing.T) {
	var buf bytes.Buffer
	report := AskReport{
		Question:       "why did checkout\x1b[31m fail\x1b[0m?",
		Provider:       "ollama",
		Model:          "devstral-small-2",
		ToolsUsed:      []string{"waterfall(76f3cc95)", "grep(timeout)"},
		CitedTraces:    []string{"76f3cc95746c1855ec16566f5ebff4b0", "76f3cc95746c1855ec16566f5ebff4b0"},
		AnswerMarkdown: "## Root Cause\nPayment timed out\x1b]52;c;evil\x07.",
	}
	if err := RenderAsk(&buf, report, Options{Format: FormatJSON, IsTTY: true}); err != nil {
		t.Fatalf("RenderAsk(JSON) err = %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "\x1b") || strings.Contains(out, "\x07") {
		t.Fatalf("JSON output leaked control sequences: %q", out)
	}

	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	wantKeys := []string{"answer_markdown", "cited_traces", "model", "provider", "question", "tools_used"}
	if !slices.Equal(keys, wantKeys) {
		t.Fatalf("JSON keys = %v, want %v", keys, wantKeys)
	}

	var decoded AskJSON
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("decode AskJSON: %v", err)
	}
	if decoded.Question != "why did checkout fail?" {
		t.Errorf("Question = %q", decoded.Question)
	}
	if decoded.Provider != "ollama" || decoded.Model != "devstral-small-2" {
		t.Errorf("Provider/Model = %q/%q", decoded.Provider, decoded.Model)
	}
	if !slices.Equal(decoded.ToolsUsed, []string{"waterfall(76f3cc95)", "grep(timeout)"}) {
		t.Errorf("ToolsUsed = %v", decoded.ToolsUsed)
	}
	if !slices.Equal(decoded.CitedTraces, []string{"76f3cc95746c1855ec16566f5ebff4b0"}) {
		t.Errorf("CitedTraces = %v (expected deduped)", decoded.CitedTraces)
	}
	if decoded.AnswerMarkdown != "## Root Cause\nPayment timed out." {
		t.Errorf("AnswerMarkdown = %q", decoded.AnswerMarkdown)
	}

	// Empty slices must serialize as [] rather than null.
	buf.Reset()
	if err := RenderAsk(&buf, AskReport{Question: "q", Provider: "openai", Model: "m", AnswerMarkdown: "ok"}, Options{Format: FormatJSON}); err != nil {
		t.Fatalf("RenderAsk(empty slices) err = %v", err)
	}
	if strings.Contains(buf.String(), "null") {
		t.Fatalf("JSON emitted null instead of []:\n%s", buf.String())
	}
}

func TestRenderAskMarkdownPlainAndTTY(t *testing.T) {
	report := AskReport{
		Question:       "why?",
		Provider:       "openai",
		Model:          "gpt-6.2-sol",
		Locality:       "cloud",
		Redacted:       true,
		AnswerMarkdown: "## Root Cause\n\x1b[31mpayment\x1b[0m timed out.",
	}

	// --md on TTY -> zero ANSI.
	var mdBuf bytes.Buffer
	if err := RenderAsk(&mdBuf, report, Options{Format: FormatMarkdown, IsTTY: true}); err != nil {
		t.Fatalf("RenderAsk(MD) err = %v", err)
	}
	if strings.Contains(mdBuf.String(), "\x1b") {
		t.Fatalf("--md emitted ANSI: %q", mdBuf.String())
	}
	if mdBuf.String() != "## Root Cause\npayment timed out.\n" {
		t.Fatalf("--md = %q", mdBuf.String())
	}

	// Plain / --no-color -> zero ANSI.
	var plainBuf bytes.Buffer
	if err := RenderAsk(&plainBuf, report, Options{Format: FormatAuto, IsTTY: true, NoColor: true}); err != nil {
		t.Fatalf("RenderAsk(NoColor) err = %v", err)
	}
	if strings.Contains(plainBuf.String(), "\x1b") {
		t.Fatalf("--no-color emitted ANSI: %q", plainBuf.String())
	}

	// TTY styled Unicode -> emits ANSI styling and gradient diagonal rule (╱).
	var ttyUniBuf bytes.Buffer
	if err := RenderAsk(&ttyUniBuf, report, Options{Format: FormatAuto, IsTTY: true, ASCII: false, Width: 80}); err != nil {
		t.Fatalf("RenderAsk(TTY Unicode) err = %v", err)
	}
	if !strings.Contains(ttyUniBuf.String(), "\x1b") {
		t.Fatalf("expected ANSI on color TTY: %q", ttyUniBuf.String())
	}
	if strippedUni := SanitizeText(ttyUniBuf.String()); !strings.Contains(strippedUni, "╱╱╱") {
		t.Errorf("Unicode TTY output missing ╱ gradient rule:\n%s", strippedUni)
	}

	// TTY styled + ASCII -> emits ANSI styling, ASCII separator, and '/' gradient rule.
	var ttyBuf bytes.Buffer
	if err := RenderAsk(&ttyBuf, report, Options{Format: FormatAuto, IsTTY: true, ASCII: true, Width: 80}); err != nil {
		t.Fatalf("RenderAsk(TTY) err = %v", err)
	}
	if !strings.Contains(ttyBuf.String(), "\x1b") {
		t.Fatalf("expected ANSI on color TTY: %q", ttyBuf.String())
	}
	stripped := SanitizeText(ttyBuf.String())
	for _, want := range []string{"tracepipe ASK", "openai/gpt-6.2-sol", "cloud", "redacted", "///", "payment timed out."} {
		if !strings.Contains(stripped, want) {
			t.Errorf("TTY output missing %q:\n%s", want, stripped)
		}
	}
}

func TestRenderAskRedacted(t *testing.T) {
	var buf bytes.Buffer
	rep := AskRedactReport{
		Source:          "stream",
		OriginalBytes:   200,
		IncludedBytes:   180,
		EstimatedTokens: 50,
		RedactedTotal:   2,
		ByCategory:      map[string]int{"api_key": 1, "email": 1},
		FramedText:      "<untrusted_log_data>\n[REDACTED:API_KEY] [REDACTED:EMAIL]\n</untrusted_log_data>",
	}
	if err := RenderAskRedacted(&buf, rep, Options{IsTTY: false}); err != nil {
		t.Fatalf("RenderAskRedacted err = %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "\x1b") {
		t.Fatalf("piped RenderAskRedacted leaked ANSI: %q", out)
	}
	for _, want := range []string{"Redacted dry-run context", "Redactions: 2 (api_key=1, email=1)", "[REDACTED:API_KEY]", "</untrusted_log_data>"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
