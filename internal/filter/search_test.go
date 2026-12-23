package filter

import (
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	logparser "github.com/aminshahid573/tracepipe/internal/parser"
)

func TestSearchPlainCaseInsensitiveAndUnicode(t *testing.T) {
	s, err := CompileSearch("Payment Failed", false)
	if err != nil {
		t.Fatalf("CompileSearch plain failed: %v", err)
	}
	if !s.Active() || s.Regex() || s.Query() != "Payment Failed" {
		t.Fatalf("unexpected search metadata: active=%v regex=%v query=%q", s.Active(), s.Regex(), s.Query())
	}

	cases := []struct {
		line string
		want bool
	}{
		{`{"msg":"PAYMENT FAILED for order 42"}`, true},
		{`{"msg":"payment failed"}`, true},
		{`{"msg":"PaYmEnT fAiLeD"}`, true},
		{`{"msg":"payment succeeded"}`, false},
		{`short`, false},
	}
	for _, tc := range cases {
		if got := s.MatchLine(tc.line); got != tc.want {
			t.Errorf("MatchLine(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}

	// Non-letter first character exercises the IndexByte ASCII fast path.
	sym, err := CompileSearch(":500,", false)
	if err != nil {
		t.Fatalf("CompileSearch symbol failed: %v", err)
	}
	if !sym.MatchLine(`{"status":500,"msg":"err"}`) {
		t.Fatal("expected symbol-prefixed plain query to match")
	}
	if sym.MatchLine(`{"status":200,"msg":"ok"}`) {
		t.Fatal("unexpected match for symbol-prefixed plain query")
	}

	// Non-ASCII Unicode folding fallback.
	uni, err := CompileSearch("CAFÉ", false)
	if err != nil {
		t.Fatalf("CompileSearch unicode failed: %v", err)
	}
	if !uni.MatchLine(`order at café downtown`) {
		t.Fatal("expected unicode plain query to fold case")
	}
	if uni.MatchLine(`order at diner downtown`) {
		t.Fatal("unexpected unicode plain match")
	}

	// Plain mode treats regex metacharacters as literal text.
	lit, err := CompileSearch("[err](500)+", false)
	if err != nil {
		t.Fatalf("CompileSearch literal metachars failed: %v", err)
	}
	if !lit.MatchLine(`prefix [ERR](500)+ suffix`) {
		t.Fatal("plain mode should match regex metacharacters literally")
	}
}

func TestSearchRegexCaseSensitivityAndErrors(t *testing.T) {
	re, err := CompileSearch(`status":5\d{2}`, true)
	if err != nil {
		t.Fatalf("CompileSearch regex failed: %v", err)
	}
	if !re.Active() || !re.Regex() || re.Query() != `status":5\d{2}` {
		t.Fatalf("unexpected regex metadata: active=%v regex=%v query=%q", re.Active(), re.Regex(), re.Query())
	}

	if !re.MatchLine(`{"status":503,"msg":"unavailable"}`) {
		t.Fatal("expected regex to match 503")
	}
	if re.MatchLine(`{"STATUS":503,"msg":"unavailable"}`) {
		t.Fatal("regex should be case-sensitive by default")
	}
	if re.MatchLine(`{"status":200,"msg":"ok"}`) {
		t.Fatal("regex should not match 200")
	}

	// (?i) enables case-insensitive regex matching.
	ci, err := CompileSearch(`(?i)status":5\d{2}`, true)
	if err != nil {
		t.Fatalf("CompileSearch (?i) regex failed: %v", err)
	}
	if !ci.MatchLine(`{"STATUS":502,"msg":"bad gateway"}`) {
		t.Fatal("expected (?i) regex to match uppercase STATUS")
	}

	// Invalid regexes return errors without panicking.
	for _, bad := range []string{"[unclosed", "(abc", "*invalid", `(?P<bad`} {
		if _, err := CompileSearch(bad, true); err == nil {
			t.Errorf("CompileSearch(%q, true) succeeded, want error", bad)
		}
	}
}

func TestSearchEmptyQueryInactive(t *testing.T) {
	for _, isRegex := range []bool{false, true} {
		s, err := CompileSearch("", isRegex)
		if err != nil {
			t.Fatalf("CompileSearch(\"\", %v) err = %v", isRegex, err)
		}
		if s.Active() {
			t.Fatalf("empty query (regex=%v) reported Active() == true", isRegex)
		}
		if !s.MatchEntry(logparser.Entry{Message: "anything"}) {
			t.Fatalf("inactive search (regex=%v) must match all entries", isRegex)
		}
	}
}

func TestSearchMatchesSanitizedRawIncludingUnrenderedFieldsAndANSI(t *testing.T) {
	// Raw line with:
	// - raw ANSI splitting a word ("pay\x1b[31mment")
	// - JSON-escaped ANSI inside an unrendered JSON field ("user_id":"\u001b[33musr_99\u001b[0m")
	// - unrendered field ("http_status":503) not displayed in table columns
	raw := "\x1b[31m" + `{"level":"error","service":"checkout","msg":"pay` + "\x1b[32m" + `ment declined","http_status":503,"user_id":"\u001b[33musr_99\u001b[0m"}` + "\x1b[0m"
	entry := logparser.ParseLine(ingest.Line{
		Text:    ingest.StripLineControl(raw),
		Raw:     raw,
		LineNum: 1,
	})

	// Matches word split by raw ANSI sequence.
	sPay, _ := CompileSearch("payment declined", false)
	if !sPay.MatchEntry(entry) {
		t.Fatalf("expected sanitized Raw match for 'payment declined'; raw=%q", entry.Raw)
	}

	// Matches unrendered JSON field value even when not shown in table columns,
	// with JSON-escaped ANSI stripped.
	sUser, _ := CompileSearch("usr_99", false)
	if !sUser.MatchEntry(entry) {
		t.Fatal("expected sanitized Raw match for unrendered field 'usr_99'")
	}

	// Matches unrendered JSON key+value not shown in table columns.
	sStatus, _ := CompileSearch(`"http_status":503`, false)
	if !sStatus.MatchEntry(entry) {
		t.Fatal("expected sanitized Raw match for unrendered JSON key/value")
	}

	// Raw and JSON-escaped ANSI codes must NOT produce false matches.
	for _, ansiToken := range []string{"31m", "32m", "33m", `\u001b`} {
		sAnsi, _ := CompileSearch(ansiToken, false)
		if sAnsi.MatchEntry(entry) {
			t.Errorf("search for ANSI control artifact %q should not match sanitized Raw", ansiToken)
		}
	}

	// Regex anchors operate on the sanitized Raw line, not isolated Message.
	reStartMsg, _ := CompileSearch(`^payment`, true)
	if reStartMsg.MatchEntry(entry) {
		t.Error("regex ^payment should not match a JSON object raw line starting with '{'")
	}
	reStartJSON, _ := CompileSearch(`^\{`, true)
	if !reStartJSON.MatchEntry(entry) {
		t.Error("regex ^\\{ should match sanitized JSON raw line")
	}
}

func TestSearchFallbackVisibleFieldsWhenRawEmpty(t *testing.T) {
	entry := logparser.Entry{
		Time:         time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC),
		HasTime:      true,
		Level:        logparser.LevelError,
		Service:      "payments",
		Message:      "gateway timeout",
		TraceID:      "tr-998877",
		SpanID:       "sp-1122",
		ParentSpanID: "sp-0001",
		Stack:        "goroutine 1 [running]:\nmain.charge()",
		Source:       "prod-east.log",
		Fields: map[string]any{
			"http_code": json.Number("504"),
			"nested": map[string]any{
				"region": "us-east-1",
				"retry":  true,
			},
			"tags": []any{"critical", 42},
		},
	}

	queries := []string{
		"GATEWAY TIMEOUT",
		"payments",
		"error",
		"ERR",
		"tr-998877",
		"sp-1122",
		"sp-0001",
		"main.charge",
		"prod-east.log",
		"504",
		"us-east-1",
		"critical",
	}
	for _, q := range queries {
		s, err := CompileSearch(q, false)
		if err != nil {
			t.Fatalf("CompileSearch(%q) err = %v", q, err)
		}
		if !s.MatchEntry(entry) {
			t.Errorf("fallback search %q did not match entry", q)
		}
	}

	noMatch, _ := CompileSearch("nonexistent-token", false)
	if noMatch.MatchEntry(entry) {
		t.Error("fallback search matched absent token")
	}
}

func TestFilterPackageHasNoUIImports(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob failed: %v", err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.Contains(p, "charm.land/") || strings.Contains(p, "bubbletea") ||
				strings.Contains(p, "bubbles") || strings.Contains(p, "lipgloss") {
				t.Errorf("%s imports forbidden UI package %q", name, p)
			}
		}
	}
}

func FuzzCompileAndMatchSearch(f *testing.F) {
	f.Add("error", false, `{"level":"error","msg":"payment failed"}`)
	f.Add(`(?i)err.*5\d\d`, true, `{"level":"ERROR","status":503}`)
	f.Add("[unclosed", true, `{"msg":"[unclosed"}`)
	f.Add("CAFÉ", false, `café latte`)
	f.Add("", true, "")
	f.Add("secret", false, "\x1b[31msec\x1b[0mret")

	f.Fuzz(func(t *testing.T, query string, isRegex bool, raw string) {
		s, err := CompileSearch(query, isRegex)
		if err != nil {
			if !isRegex {
				t.Fatalf("plain CompileSearch(%q) returned unexpected error: %v", query, err)
			}
			return
		}
		_ = s.MatchLine(raw)
		_ = s.MatchEntry(logparser.Entry{Raw: raw, Message: raw})
		_ = s.MatchEntry(logparser.Entry{Message: raw, Service: query})
	})
}

func makeBenchmarkEntries(n int) []logparser.Entry {
	entries := make([]logparser.Entry, n)
	for i := range entries {
		level := "info"
		msg := "request handled"
		if i%500 == 0 {
			level = "error"
			msg = "payment charge failed timeout"
		}
		raw := fmt.Sprintf(`{"time":"2026-12-23T10:00:00.000Z","level":"%s","service":"orders","trace_id":"trace-%06d","msg":"%s","status":200}`,
			level, i, msg)
		entries[i] = logparser.Entry{
			Level:   logparser.LevelInfo,
			Service: "orders",
			Message: msg,
			Raw:     raw,
		}
	}
	return entries
}

func BenchmarkSearch100kPlain(b *testing.B) {
	entries := makeBenchmarkEntries(100_000)
	s, err := CompileSearch("payment charge failed", false)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for range b.N {
		hits := 0
		for i := range entries {
			if s.MatchEntry(entries[i]) {
				hits++
			}
		}
		if hits != 200 {
			b.Fatalf("hits = %d, want 200", hits)
		}
	}
}

func BenchmarkSearch100kRegex(b *testing.B) {
	entries := makeBenchmarkEntries(100_000)
	s, err := CompileSearch(`"level":"error".*timeout`, true)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for range b.N {
		hits := 0
		for i := range entries {
			if s.MatchEntry(entries[i]) {
				hits++
			}
		}
		if hits != 200 {
			b.Fatalf("hits = %d, want 200", hits)
		}
	}
}
