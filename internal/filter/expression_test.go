package filter

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	logparser "github.com/aminshahid573/tracepipe/internal/parser"
)

func parseTestLine(raw string) logparser.Entry {
	return logparser.ParseLine(ingest.Line{
		Text:    ingest.StripLineControl(raw),
		Raw:     raw,
		LineNum: 1,
	})
}

func TestExpressionSpecExampleAndSemantics(t *testing.T) {
	expr, err := ParseExpression(`level:error service:auth status>=500 duration>500ms "payment failed"`)
	if err != nil {
		t.Fatalf("ParseExpression failed: %v", err)
	}
	if !expr.Active() {
		t.Fatal("expected expression to be active")
	}
	if expr.TermCount() != 5 {
		t.Fatalf("TermCount() = %d, want 5", expr.TermCount())
	}

	matching := parseTestLine(`{"time":"2026-12-23T10:00:20.620Z","level":"error","service":"auth","msg":"POST /charge: payment failed upstream","status":502,"duration_ms":620}`)
	if !expr.MatchEntry(matching) {
		t.Fatal("expected matching entry to pass all 5 ANDed terms")
	}

	// Failing any single term must reject the entry (AND semantics).
	cases := []struct {
		name string
		line string
	}{
		{
			name: "wrong level",
			line: `{"level":"warn","service":"auth","msg":"payment failed","status":502,"duration_ms":620}`,
		},
		{
			name: "wrong service",
			line: `{"level":"error","service":"orders","msg":"payment failed","status":502,"duration_ms":620}`,
		},
		{
			name: "service prefix should not falsely match exact service",
			line: `{"level":"error","service":"auth-proxy","msg":"payment failed","status":502,"duration_ms":620}`,
		},
		{
			name: "status below threshold",
			line: `{"level":"error","service":"auth","msg":"payment failed","status":499,"duration_ms":620}`,
		},
		{
			name: "status missing",
			line: `{"level":"error","service":"auth","msg":"payment failed","duration_ms":620}`,
		},
		{
			name: "duration equal not strictly greater",
			line: `{"level":"error","service":"auth","msg":"payment failed","status":500,"duration_ms":500}`,
		},
		{
			name: "duration missing",
			line: `{"level":"error","service":"auth","msg":"payment failed","status":500}`,
		},
		{
			name: "missing phrase",
			line: `{"level":"error","service":"auth","msg":"payment succeeded","status":500,"duration_ms":620}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if expr.MatchEntry(parseTestLine(tc.line)) {
				t.Errorf("expected %s to fail expression %q", tc.name, expr.Raw())
			}
		})
	}
}

func TestExpressionEmptyAndWhitespaceInactive(t *testing.T) {
	for _, raw := range []string{"", "   ", "\t\n "} {
		expr, err := ParseExpression(raw)
		if err != nil {
			t.Fatalf("ParseExpression(%q) err = %v", raw, err)
		}
		if expr.Active() {
			t.Fatalf("ParseExpression(%q).Active() = true, want false", raw)
		}
		if expr.TermCount() != 0 || expr.Raw() != "" || expr.String() != "" {
			t.Fatalf("unexpected inactive expr metadata: count=%d raw=%q str=%q", expr.TermCount(), expr.Raw(), expr.String())
		}
		if !expr.MatchEntry(logparser.Entry{Message: "anything"}) {
			t.Fatalf("inactive expression must match every entry")
		}
	}
}

func TestExpressionCanonicalFieldsAndAliases(t *testing.T) {
	eDebug := parseTestLine(`{"level":"debug","service":"gateway","msg":"debug trace","duration":"50ms"}`)
	eInfo := parseTestLine(`{"level":"info","service":"auth","msg":"token verified","trace_id":"a94f1c8e2b0d","span_id":"sp-10","parent_span_id":"sp-01","duration_ms":120}`)
	eInfo.Source = "prod/auth.jsonl"
	eWarn := parseTestLine(`{"level":"warn","service":"orders","msg":"slow query","duration":"750ms"}`)
	eError := parseTestLine(`{"level":"fatal","service":"payment","msg":"card declined","latency_ms":1200}`)
	eUnknown := parseTestLine(`plain non-json line without level or duration`)

	// Level ordering and aliases (lvl, severity, fatal->error, dbg->debug, numeric).
	lvlGtInfo, err := ParseExpression("level>info")
	if err != nil {
		t.Fatalf("level>info err = %v", err)
	}
	if lvlGtInfo.MatchEntry(eDebug) || lvlGtInfo.MatchEntry(eInfo) || lvlGtInfo.MatchEntry(eUnknown) {
		t.Fatal("level>info should exclude debug, info, and unknown")
	}
	if !lvlGtInfo.MatchEntry(eWarn) || !lvlGtInfo.MatchEntry(eError) {
		t.Fatal("level>info should match warn and error")
	}

	lvlGteWarn, err := ParseExpression("lvl>=WRN")
	if err != nil {
		t.Fatalf("lvl>=WRN err = %v", err)
	}
	if lvlGteWarn.MatchEntry(eInfo) || !lvlGteWarn.MatchEntry(eWarn) || !lvlGteWarn.MatchEntry(eError) {
		t.Fatal("lvl>=WRN mismatch")
	}

	lvlLteInfo, err := ParseExpression("severity<=30")
	if err != nil {
		t.Fatalf("severity<=30 err = %v", err)
	}
	if !lvlLteInfo.MatchEntry(eDebug) || !lvlLteInfo.MatchEntry(eInfo) || lvlLteInfo.MatchEntry(eWarn) || lvlLteInfo.MatchEntry(eUnknown) {
		t.Fatal("severity<=30 mismatch")
	}

	lvlNeqErr, err := ParseExpression("level!=error")
	if err != nil {
		t.Fatalf("level!=error err = %v", err)
	}
	if !lvlNeqErr.MatchEntry(eInfo) || lvlNeqErr.MatchEntry(eError) || lvlNeqErr.MatchEntry(eUnknown) {
		t.Fatal("level!=error should match non-error known levels and exclude error/unknown")
	}

	// Service aliases and case-insensitive exact match.
	svcExpr, err := ParseExpression("svc:AUTH")
	if err != nil {
		t.Fatalf("svc:AUTH err = %v", err)
	}
	if !svcExpr.MatchEntry(eInfo) || svcExpr.MatchEntry(eWarn) || svcExpr.MatchEntry(eUnknown) {
		t.Fatal("svc:AUTH mismatch")
	}

	svcNeq, err := ParseExpression("app!=auth")
	if err != nil {
		t.Fatalf("app!=auth err = %v", err)
	}
	if svcNeq.MatchEntry(eInfo) || !svcNeq.MatchEntry(eWarn) || svcNeq.MatchEntry(eUnknown) {
		t.Fatal("app!=auth should exclude auth and untagged entries")
	}

	// Duration aliases (duration, dur, latency, elapsed) across all comparisons.
	durExpr, err := ParseExpression("dur>=120ms latency<1s")
	if err != nil {
		t.Fatalf("duration range err = %v", err)
	}
	if durExpr.MatchEntry(eDebug) || !durExpr.MatchEntry(eInfo) || !durExpr.MatchEntry(eWarn) || durExpr.MatchEntry(eError) || durExpr.MatchEntry(eUnknown) {
		t.Fatal("duration range mismatch")
	}

	durEq, err := ParseExpression("elapsed=1.2s")
	if err != nil {
		t.Fatalf("elapsed=1.2s err = %v", err)
	}
	if !durEq.MatchEntry(eError) || durEq.MatchEntry(eWarn) {
		t.Fatal("elapsed=1.2s mismatch")
	}

	// Message, trace, span, parent_span, source (: substring vs = exact).
	msgSub, err := ParseExpression(`msg:"verified"`)
	if err != nil {
		t.Fatalf("msg substring err = %v", err)
	}
	if !msgSub.MatchEntry(eInfo) || msgSub.MatchEntry(eWarn) {
		t.Fatal("msg:verified should substring match 'token verified'")
	}

	msgEq, err := ParseExpression(`message="verified"`)
	if err != nil {
		t.Fatalf("message exact err = %v", err)
	}
	if msgEq.MatchEntry(eInfo) {
		t.Fatal("message=\"verified\" should require exact match")
	}

	traceSub, err := ParseExpression(`trace:a94f1c8e span:sp-10 parent_span:sp-01 source:auth.jsonl`)
	if err != nil {
		t.Fatalf("trace/span/source err = %v", err)
	}
	if !traceSub.MatchEntry(eInfo) || traceSub.MatchEntry(eWarn) {
		t.Fatal("trace/span/parent_span/source mismatch")
	}
}

func TestExpressionJSONFieldsNestedTypesAndArrays(t *testing.T) {
	entry := parseTestLine(`{"level":"error","service":"api","msg":"upstream failed","status":503,"retry":true,"null_field":null,"http":{"method":"POST","status":503,"latency":"250ms"},"service.tier":"gold","tags":["critical","checkout",42],"host":"127.0.0.1:8080"}`)

	passing := []string{
		"status:503",
		"status=503.0",
		"status>=500 status<600",
		"status!=200",
		"http.status>=500 http.method:post",
		"http.latency>200ms http.latency<=1s",
		"service.tier:GOLD",
		"retry:true",
		"retry!=false",
		"null_field:null",
		"tags:checkout tags:42",
		"host:127.0.0.1:8080",
	}
	for _, raw := range passing {
		expr, err := ParseExpression(raw)
		if err != nil {
			t.Fatalf("ParseExpression(%q) err = %v", raw, err)
		}
		if !expr.MatchEntry(entry) {
			t.Errorf("expected %q to match entry", raw)
		}
	}

	failing := []string{
		"status:500",
		"status!=503",
		"status>503",
		"missing_field!=200",
		"http.method:GET",
		"http.latency>500ms",
		"retry:false",
		"null_field:something",
		"tags:absent",
		"http:POST", // nested object itself does not equal scalar
	}
	for _, raw := range failing {
		expr, err := ParseExpression(raw)
		if err != nil {
			t.Fatalf("ParseExpression(%q) err = %v", raw, err)
		}
		if expr.MatchEntry(entry) {
			t.Errorf("expected %q NOT to match entry", raw)
		}
	}

	// Synthetic entry with native Go numeric types (int, int64, uint64, float64).
	synth := logparser.Entry{
		Fields: map[string]any{
			"i":   int(10),
			"i64": int64(20),
			"u64": uint64(30),
			"f64": float64(40.5),
			"s":   "99",
		},
	}
	synthExpr, err := ParseExpression("i=10 i64>=20 u64<=30 f64>40 s>=99")
	if err != nil {
		t.Fatalf("synthExpr err = %v", err)
	}
	if !synthExpr.MatchEntry(synth) {
		t.Fatal("expected synthetic Go numeric fields to match")
	}
}

func TestExpressionNegationAndOperatorSpacingEdgeCases(t *testing.T) {
	eAuth502Slow := parseTestLine(`{"level":"error","service":"auth","msg":"payment failed timeout","status":502,"duration_ms":650}`)
	eAuth200Fast := parseTestLine(`{"level":"info","service":"auth","msg":"ok","status":200,"duration_ms":20}`)
	eHealth500 := parseTestLine(`{"level":"warn","service":"health","msg":"probe failed","status":500,"duration_ms":600}`)
	eNoStatus := parseTestLine(`{"level":"error","service":"worker","msg":"job crashed"}`)

	cases := []struct {
		name      string
		raw       string
		wantTerms int
		match     []logparser.Entry
		reject    []logparser.Entry
	}{
		{
			name:      "negated bare word",
			raw:       "!timeout",
			wantTerms: 1,
			match:     []logparser.Entry{eAuth200Fast, eHealth500, eNoStatus},
			reject:    []logparser.Entry{eAuth502Slow},
		},
		{
			name:      "negated quoted phrase",
			raw:       `!"payment failed"`,
			wantTerms: 1,
			match:     []logparser.Entry{eAuth200Fast, eHealth500},
			reject:    []logparser.Entry{eAuth502Slow},
		},
		{
			name:      "spaced comparison operators do not swallow adjacent tokens",
			raw:       `level > info status >= 500 duration > 500ms !service:health "payment failed"`,
			wantTerms: 5,
			match:     []logparser.Entry{eAuth502Slow},
			reject:    []logparser.Entry{eAuth200Fast, eHealth500, eNoStatus},
		},
		{
			name:      "mixed tight and spaced operators with negation",
			raw:       `!service:health level>info status >= 500 duration>500ms !ok`,
			wantTerms: 5,
			match:     []logparser.Entry{eAuth502Slow},
			reject:    []logparser.Entry{eAuth200Fast, eHealth500, eNoStatus},
		},
		{
			name:      "negated spaced comparison matches absent field too",
			raw:       `!status >= 500`,
			wantTerms: 1,
			match:     []logparser.Entry{eAuth200Fast, eNoStatus},
			reject:    []logparser.Entry{eAuth502Slow, eHealth500},
		},
		{
			name:      "bare word followed by negated term does not merge",
			raw:       `probe !service:auth`,
			wantTerms: 2,
			match:     []logparser.Entry{eHealth500},
			reject:    []logparser.Entry{eAuth502Slow, eAuth200Fast},
		},
		{
			name:      "spaced equality and inequality",
			raw:       `service = auth status != 200`,
			wantTerms: 2,
			match:     []logparser.Entry{eAuth502Slow},
			reject:    []logparser.Entry{eAuth200Fast, eHealth500, eNoStatus},
		},
		{
			name:      "asymmetric spacing around operators",
			raw:       `status >=500 duration> 500ms`,
			wantTerms: 2,
			match:     []logparser.Entry{eAuth502Slow, eHealth500},
			reject:    []logparser.Entry{eAuth200Fast, eNoStatus},
		},
		{
			name:      "negated level comparison matches unknown and lower levels",
			raw:       `!level>info`,
			wantTerms: 1,
			match:     []logparser.Entry{eAuth200Fast, parseTestLine("raw line")},
			reject:    []logparser.Entry{eAuth502Slow, eHealth500},
		},
		{
			name:      "negated duration comparison",
			raw:       `!duration>500ms`,
			wantTerms: 1,
			match:     []logparser.Entry{eAuth200Fast, eNoStatus},
			reject:    []logparser.Entry{eAuth502Slow, eHealth500},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expr, err := ParseExpression(tc.raw)
			if err != nil {
				t.Fatalf("ParseExpression(%q) err = %v", tc.raw, err)
			}
			if expr.TermCount() != tc.wantTerms {
				t.Fatalf("ParseExpression(%q).TermCount() = %d, want %d", tc.raw, expr.TermCount(), tc.wantTerms)
			}
			for i, e := range tc.match {
				if !expr.MatchEntry(e) {
					t.Errorf("case %q: expected match[%d] (%s) to match", tc.name, i, e.Raw)
				}
			}
			for i, e := range tc.reject {
				if expr.MatchEntry(e) {
					t.Errorf("case %q: expected reject[%d] (%s) NOT to match", tc.name, i, e.Raw)
				}
			}
		})
	}
}

func TestExpressionQuotingEscapesAndANSISanitization(t *testing.T) {
	raw := "\x1b[31m" + `{"level":"error","service":"checkout","msg":"quote \"here\" and path \\tmp","detail":"\u001b[32mpayment failed\u001b[0m"}` + "\x1b[0m"
	entry := parseTestLine(raw)

	expr, err := ParseExpression(`"payment failed" msg:'quote "here"' msg:"\\tmp"`)
	if err != nil {
		t.Fatalf("ParseExpression err = %v", err)
	}
	if !expr.MatchEntry(entry) {
		t.Fatal("expected quoted/escaped expression to match ANSI-sanitized entry")
	}

	rawQuote, err := ParseExpression(`"\"here\""`)
	if err != nil {
		t.Fatalf("ParseExpression escaped double quote err = %v", err)
	}
	if !rawQuote.MatchEntry(parseTestLine(`plain log with "here" inside`)) {
		t.Fatal("expected escaped double quote in expression to match plain line")
	}

	ansiExpr, err := ParseExpression(`"31m"`)
	if err != nil {
		t.Fatalf("ParseExpression err = %v", err)
	}
	if ansiExpr.MatchEntry(entry) {
		t.Fatal("ANSI escape code should not match sanitized entry")
	}
}

func TestExpressionParseErrors(t *testing.T) {
	badInputs := []struct {
		name    string
		input   string
		wantSub string
	}{
		{"unterminated double quote", `"payment failed`, "unterminated"},
		{"unterminated single quote", `'payment failed`, "unterminated"},
		{"unterminated escape", `"abc\`, "unterminated"},
		{"empty double quote term", `""`, "empty"},
		{"empty single quote term", `''`, "empty"},
		{"trailing quote chars", `"foo"bar`, "unexpected"},
		{"inline quote in bare word", `foo"bar"`, "unexpected quote"},
		{"missing value after colon", `level:`, "missing value"},
		{"space after colon", `level: error`, "missing value"},
		{"missing value after gte", `status>=`, "missing value"},
		{"missing value after spaced gte", `status >= `, "missing value"},
		{"missing value after gt", `duration>`, "missing value"},
		{"missing value after eq", `service=`, "missing value"},
		{"missing value after neq", `status!=`, "missing value"},
		{"missing field before colon", `:error`, "missing field"},
		{"missing field before gte", `>=500`, "missing field"},
		{"missing field before spaced gte", `>= 500`, "missing field"},
		{"missing field before neq", `!=200`, "missing field"},
		{"double operator", `status >= >= 500`, "unexpected operator"},
		{"operator before colon", `status >= :500`, "unexpected operator"},
		{"dangling negation", `!`, "expected term"},
		{"negation before space", `! service:auth`, "expected term"},
		{"double negation", `!!service:auth`, "unexpected"},
		{"invalid field name leading digit", `123:abc`, "invalid field name"},
		{"invalid field name leading dot", `.status:500`, "invalid field name"},
		{"invalid field name trailing dot", `http.:500`, "invalid field name"},
		{"invalid field name double dot", `http..status:500`, "invalid field name"},
		{"invalid field name slash", `a/b>=5`, "invalid field name"},
		{"invalid level literal", `level:verbose`, "invalid level"},
		{"invalid level empty quoted", `level:""`, "invalid level"},
		{"ordered operator on service", `service>auth`, "not supported"},
		{"ordered operator on msg", `msg>=hello`, "not supported"},
		{"ordered operator on trace", `trace<abc`, "not supported"},
		{"invalid duration unitless", `duration>500`, "invalid duration"},
		{"invalid duration negative", `duration>-5ms`, "invalid duration"},
		{"invalid duration text", `duration>fast`, "invalid duration"},
		{"invalid ordered value on json field", `status>=abc`, "invalid numeric or duration"},
		{"NaN ordered value on json field", `status>=NaN`, "invalid numeric or duration"},
		{"Inf ordered value on json field", `status>=Inf`, "invalid numeric or duration"},
		{"spaced operator followed by field expr fails cleanly", `status >= level:error`, "invalid numeric or duration"},
		{"control chars sanitized in error", "level:\x1b[31mbad\x1b[0m", "invalid level"},
	}

	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseExpression(tc.input)
			if err == nil {
				t.Fatalf("ParseExpression(%q) succeeded, want error containing %q", tc.input, tc.wantSub)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantSub)) {
				t.Errorf("ParseExpression(%q) err = %q, want substring %q", tc.input, err.Error(), tc.wantSub)
			}
			if strings.Contains(err.Error(), "\x1b") {
				t.Errorf("ParseExpression(%q) leaked control sequence in error: %q", tc.input, err.Error())
			}
		})
	}
}

func TestSanitizeErrTokenMultiByteBoundarySafe(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "short ascii unchanged",
			in:   "badlevel",
			want: "badlevel",
		},
		{
			name: "cjk crossing byte 32 stops on rune boundary",
			in:   "日本語エラーテスト文字列超過確認", // 14 CJK runes = 42 bytes; 10 runes = 30 bytes
			want: "日本語エラーテスト文...",
		},
		{
			name: "ascii plus cjk straddling byte 32",
			in:   strings.Repeat("a", 31) + "日本",
			want: strings.Repeat("a", 31) + "...",
		},
		{
			name: "ascii plus 4-byte emoji straddling byte 32",
			in:   strings.Repeat("a", 29) + "🔥🚀",
			want: strings.Repeat("a", 29) + "...",
		},
		{
			name: "zwj emoji cluster straddling byte 32 is not split",
			in:   strings.Repeat("a", 28) + "👨\u200d👩\u200d👧\u200d👦",
			want: strings.Repeat("a", 28) + "...",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sanitizeErrToken(tc.in)
			if !utf8.ValidString(got) {
				t.Fatalf("sanitizeErrToken(%q) produced invalid UTF-8: %q", tc.in, got)
			}
			if got != tc.want {
				t.Errorf("sanitizeErrToken(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// End-to-end ParseExpression error with CJK and emoji tokens past byte 32.
	for _, expr := range []string{
		"level:" + strings.Repeat("a", 31) + "日本語",
		"level:" + strings.Repeat("a", 29) + "🔥🚀",
		"duration>日本語エラーテスト文字列超過確認",
	} {
		_, err := ParseExpression(expr)
		if err == nil {
			t.Fatalf("ParseExpression(%q) succeeded, want error", expr)
		}
		if !utf8.ValidString(err.Error()) {
			t.Errorf("ParseExpression(%q) error contains invalid UTF-8: %q", expr, err.Error())
		}
		if !strings.Contains(err.Error(), "...") {
			t.Errorf("ParseExpression(%q) error expected truncated token with '...': %q", expr, err.Error())
		}
	}
}

func TestExpressionComposesWithMatcherAnd(t *testing.T) {
	expr, err := ParseExpression(`status>=500 duration>500ms`)
	if err != nil {
		t.Fatal(err)
	}
	srch, err := CompileSearch("payment", false)
	if err != nil {
		t.Fatal(err)
	}
	composed := And(ErrorsOnly(), NewServiceFilter("auth"), expr, srch)

	good := parseTestLine(`{"level":"error","service":"auth","msg":"payment failed","status":503,"duration_ms":600}`)
	badSvc := parseTestLine(`{"level":"error","service":"orders","msg":"payment failed","status":503,"duration_ms":600}`)
	badDur := parseTestLine(`{"level":"error","service":"auth","msg":"payment failed","status":503,"duration_ms":100}`)
	badSearch := parseTestLine(`{"level":"error","service":"auth","msg":"login failed","status":503,"duration_ms":600}`)

	if !composed.MatchEntry(good) {
		t.Fatal("composed matcher should match good entry")
	}
	if composed.MatchEntry(badSvc) || composed.MatchEntry(badDur) || composed.MatchEntry(badSearch) {
		t.Fatal("composed matcher should reject entries failing any individual predicate")
	}
}

func FuzzParseAndMatchExpression(f *testing.F) {
	f.Add(`level:error service:auth status>=500 duration>500ms "payment failed"`, `{"level":"error","service":"auth","status":502,"duration_ms":620,"msg":"payment failed"}`)
	f.Add(`!service:health level > info status >= 500`, `{"level":"warn","service":"orders","status":503,"msg":"boom"}`)
	f.Add(`"unterminated`, `plain text`)
	f.Add(`!`, "")
	f.Add(`status >= `, `{"status":500}`)
	f.Add(`http.status!=200 tags:critical`, `{"http":{"status":503},"tags":["critical"]}`)
	f.Add("level:\x1b[31merror\x1b[0m", "\x1b[31m{\"level\":\"error\"}\x1b[0m")

	f.Fuzz(func(t *testing.T, rawExpr string, rawLine string) {
		expr, err := ParseExpression(rawExpr)
		if err != nil {
			if strings.Contains(err.Error(), "\x1b") {
				t.Fatalf("error leaked ESC sequence: %q", err.Error())
			}
			return
		}
		entry := parseTestLine(rawLine)
		_ = expr.MatchEntry(entry)
		// Also verify synthetic entries with nil/populated Fields never panic.
		_ = expr.MatchEntry(logparser.Entry{
			Level:       logparser.LevelError,
			Service:     "auth",
			Message:     rawLine,
			Duration:    600 * time.Millisecond,
			HasDuration: true,
			Fields: map[string]any{
				"status": json.Number("503"),
				"nested": map[string]any{"k": rawLine},
			},
		})
	})
}

func BenchmarkExpression100k(b *testing.B) {
	entries := make([]logparser.Entry, 100_000)
	for i := range entries {
		lvl := logparser.LevelInfo
		svc := "orders"
		status := json.Number("200")
		dur := 40 * time.Millisecond
		msg := "request handled"
		if i%500 == 0 {
			lvl = logparser.LevelError
			svc = "auth"
			status = json.Number("503")
			dur = 620 * time.Millisecond
			msg = "payment failed upstream"
		}
		raw := fmt.Sprintf(`{"level":"%s","service":"%s","status":%s,"duration_ms":%d,"msg":"%s"}`,
			lvl.String(), svc, status.String(), dur/time.Millisecond, msg)
		entries[i] = logparser.Entry{
			Level:       lvl,
			Service:     svc,
			Message:     msg,
			Duration:    dur,
			HasDuration: true,
			IsJSON:      true,
			Fields:      map[string]any{"status": status},
			Raw:         raw,
		}
	}

	expr, err := ParseExpression(`level:error service:auth status>=500 duration>500ms "payment failed"`)
	if err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for range b.N {
		hits := 0
		for i := range entries {
			if expr.MatchEntry(entries[i]) {
				hits++
			}
		}
		if hits != 200 {
			b.Fatalf("hits = %d, want 200", hits)
		}
	}
}
