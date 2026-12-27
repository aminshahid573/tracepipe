package parser_test

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
)

func assertLogfmtSanitized(t *testing.T, e parser.Entry) {
	t.Helper()
	assertNoControls(t, "Service", e.Service)
	assertNoControls(t, "Message", e.Message)
	assertNoControls(t, "TraceID", e.TraceID)
	assertNoControls(t, "SpanID", e.SpanID)
	assertNoControls(t, "ParentSpanID", e.ParentSpanID)
	assertNoControls(t, "Stack", e.Stack)
	assertNoControls(t, "Source", e.Source)
	if e.IsJSON && e.IsLogfmt {
		t.Fatalf("entry cannot be both JSON and logfmt")
	}
	if !e.HasStructuredFields() && e.Fields != nil {
		t.Fatalf("raw entry must have nil Fields, got %#v", e.Fields)
	}
	if e.HasDuration && e.Duration < 0 {
		t.Fatalf("negative duration: %v", e.Duration)
	}
	assertValueSanitized(t, "Fields", e.Fields)
}

func TestLogfmtRealisticLoggers(t *testing.T) {
	cases := []struct {
		name        string
		line        string
		wantTime    time.Time
		wantHasTime bool
		wantLevel   parser.Level
		wantService string
		wantMsg     string
		wantTrace   string
		wantSpan    string
		wantParent  string
		wantDur     time.Duration
		wantHasDur  bool
		wantStart   time.Time
		wantHasSt   bool
		wantFields  map[string]string
	}{
		{
			name:        "Go slog TextHandler",
			line:        `time=2026-12-23T10:00:01.123456Z level=INFO msg="checkout completed" service=orders trace_id=tr-slog-1 span_id=sp-2 parent_span_id=sp-1 duration=480ms status=200`,
			wantTime:    mustRFC3339(t, "2026-12-23T10:00:01.123456Z"),
			wantHasTime: true,
			wantLevel:   parser.LevelInfo,
			wantService: "orders",
			wantMsg:     "checkout completed",
			wantTrace:   "tr-slog-1",
			wantSpan:    "sp-2",
			wantParent:  "sp-1",
			wantDur:     480 * time.Millisecond,
			wantHasDur:  true,
			wantFields:  map[string]string{"status": "200"},
		},
		{
			name:        "Go logrus TextFormatter with quoted timestamp and latency",
			line:        `time="2026-12-23T10:00:02Z" level=warning app=billing msg="gateway retry" req_id=req-logrus-9 latency=1.2s attempt=3`,
			wantTime:    mustRFC3339(t, "2026-12-23T10:00:02Z"),
			wantHasTime: true,
			wantLevel:   parser.LevelWarn,
			wantService: "billing",
			wantMsg:     "gateway retry",
			wantTrace:   "req-logrus-9",
			wantDur:     1200 * time.Millisecond,
			wantHasDur:  true,
			wantFields:  map[string]string{"attempt": "3"},
		},
		{
			name:        "Grafana/Vector/Fly style with dotted and hyphenated keys",
			line:        `ts=1798020003010 lvl=err service.name=edge-proxy log.msg="upstream timeout" x-request-id=fly-77 spanId=sp-9 parentSpanId=sp-0 elapsed_ms=613.5 start_time=2026-12-23T10:00:02.3965Z host=api.example.com`,
			wantTime:    time.UnixMilli(1798020003010).UTC(),
			wantHasTime: true,
			wantLevel:   parser.LevelError,
			wantService: "edge-proxy",
			wantMsg:     "upstream timeout",
			wantTrace:   "fly-77",
			wantSpan:    "sp-9",
			wantParent:  "sp-0",
			wantDur:     613500 * time.Microsecond,
			wantHasDur:  true,
			wantStart:   mustRFC3339(t, "2026-12-23T10:00:02.3965Z"),
			wantHasSt:   true,
			wantFields:  map[string]string{"host": "api.example.com"},
		},
		{
			name:        "Heroku-like router style without msg preserves empty Message and all Fields",
			line:        `timestamp=2026-12-23T10:00:05.500Z severity=info service=router request_id=hk-11 method=POST path="/v1/charges?currency=USD&mode=live" status=201 duration_ms=42`,
			wantTime:    mustRFC3339(t, "2026-12-23T10:00:05.500Z"),
			wantHasTime: true,
			wantLevel:   parser.LevelInfo,
			wantService: "router",
			wantMsg:     "",
			wantTrace:   "hk-11",
			wantDur:     42 * time.Millisecond,
			wantHasDur:  true,
			wantFields: map[string]string{
				"method": "POST",
				"path":   "/v1/charges?currency=USD&mode=live",
				"status": "201",
			},
		},
		{
			name:        "journald aliases in logfmt",
			line:        `__REALTIME_TIMESTAMP=1798020003010123 PRIORITY=3 _SYSTEMD_UNIT=payments.service MESSAGE="worker exited"`,
			wantTime:    time.UnixMicro(1798020003010123).UTC(),
			wantHasTime: true,
			wantLevel:   parser.LevelError,
			wantService: "payments.service",
			wantMsg:     "worker exited",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := parser.ParseLine(ingest.Line{
				Text:    ingest.StripLineControl(tc.line),
				Raw:     tc.line,
				LineNum: 1,
			})
			assertLogfmtSanitized(t, e)

			if e.IsJSON {
				t.Errorf("IsJSON = true, want false")
			}
			if !e.IsLogfmt {
				t.Fatalf("IsLogfmt = false, want true")
			}
			if !e.HasStructuredFields() {
				t.Errorf("HasStructuredFields() = false, want true")
			}
			if e.Raw != tc.line {
				t.Errorf("Raw modified: got %q, want %q", e.Raw, tc.line)
			}
			if e.HasTime != tc.wantHasTime || (tc.wantHasTime && !e.Time.Equal(tc.wantTime)) {
				t.Errorf("Time = (%v, has=%v), want (%v, has=%v)", e.Time, e.HasTime, tc.wantTime, tc.wantHasTime)
			}
			if e.Level != tc.wantLevel {
				t.Errorf("Level = %v, want %v", e.Level, tc.wantLevel)
			}
			if e.Service != tc.wantService {
				t.Errorf("Service = %q, want %q", e.Service, tc.wantService)
			}
			if e.Message != tc.wantMsg {
				t.Errorf("Message = %q, want %q", e.Message, tc.wantMsg)
			}
			if e.TraceID != tc.wantTrace || e.SpanID != tc.wantSpan || e.ParentSpanID != tc.wantParent {
				t.Errorf("IDs = (trace=%q span=%q parent=%q), want (%q %q %q)",
					e.TraceID, e.SpanID, e.ParentSpanID, tc.wantTrace, tc.wantSpan, tc.wantParent)
			}
			if e.HasDuration != tc.wantHasDur || e.Duration != tc.wantDur {
				t.Errorf("Duration = (%v, has=%v), want (%v, has=%v)", e.Duration, e.HasDuration, tc.wantDur, tc.wantHasDur)
			}
			if e.HasStartTime != tc.wantHasSt || (tc.wantHasSt && !e.StartTime.Equal(tc.wantStart)) {
				t.Errorf("StartTime = (%v, has=%v), want (%v, has=%v)", e.StartTime, e.HasStartTime, tc.wantStart, tc.wantHasSt)
			}
			for k, wantV := range tc.wantFields {
				if got, ok := e.Fields[k]; !ok || got != wantV {
					t.Errorf("Fields[%q] = (%#v, ok=%v), want %q", k, got, ok, wantV)
				}
			}
		})
	}
}

func TestLogfmtQuotedEscapesAndBareValues(t *testing.T) {
	line := `level=info msg="say \"hi\" \\ line1\nline2\tcol\r" err= empty="" url=https://example.com/a?x=1&y=2 b64=YWJj== keep="\z"`
	e := parser.ParseRecord(ingest.Record{Text: line, Raw: line, LineNum: 1, LineCount: 1})
	assertLogfmtSanitized(t, e)

	if !e.IsLogfmt || e.IsJSON {
		t.Fatalf("got (IsLogfmt=%v, IsJSON=%v), want (true, false)", e.IsLogfmt, e.IsJSON)
	}
	wantMsg := "say \"hi\" \\ line1\nline2\tcol"
	if e.Message != wantMsg {
		t.Errorf("Message = %q, want %q", e.Message, wantMsg)
	}
	if e.Fields["err"] != "" {
		t.Errorf("Fields[err] = %#v, want empty string", e.Fields["err"])
	}
	if e.Fields["empty"] != "" {
		t.Errorf("Fields[empty] = %#v, want empty string", e.Fields["empty"])
	}
	if e.Fields["url"] != "https://example.com/a?x=1&y=2" {
		t.Errorf("Fields[url] = %#v", e.Fields["url"])
	}
	if e.Fields["b64"] != "YWJj==" {
		t.Errorf("Fields[b64] = %#v", e.Fields["b64"])
	}
	if e.Fields["keep"] != `\z` {
		t.Errorf("Fields[keep] = %#v, want %q", e.Fields["keep"], `\z`)
	}
}

func TestLogfmtControlSequenceSanitizationBothPaths(t *testing.T) {
	raw := "\x1b[31mlevel=error\x1b[0m service=\"edge\x07\r\" msg=\"\\u001b[31mred\\u001b[0m \\u001b]52;c;cHduZWQ=\\u0007ok \\\\u001b[32mlit\" trace_id=tr-\x1b[33m1\x1b[0m"

	check := func(t *testing.T, label string, e parser.Entry) {
		t.Helper()
		assertLogfmtSanitized(t, e)
		if !e.IsLogfmt || e.IsJSON {
			t.Fatalf("%s: expected IsLogfmt=true IsJSON=false, got (%v, %v)", label, e.IsLogfmt, e.IsJSON)
		}
		if e.Level != parser.LevelError {
			t.Errorf("%s: Level = %v, want ERROR", label, e.Level)
		}
		if e.Service != "edge" {
			t.Errorf("%s: Service = %q, want %q", label, e.Service, "edge")
		}
		wantMsg := `red ok \u001b[32mlit`
		if e.Message != wantMsg {
			t.Errorf("%s: Message = %q, want %q", label, e.Message, wantMsg)
		}
		if e.TraceID != "tr-1" {
			t.Errorf("%s: TraceID = %q, want %q", label, e.TraceID, "tr-1")
		}
		if e.Raw != raw {
			t.Errorf("%s: Raw was modified", label)
		}
	}

	// Direct ParseRecord path.
	direct := parser.ParseRecord(ingest.Record{Text: raw, Raw: raw, LineNum: 1, LineCount: 1})
	check(t, "direct ParseRecord", direct)

	// Full ingest.RecordReader -> ParseRecord path.
	rr := ingest.NewRecordReader(strings.NewReader(raw + "\n"))
	rec, err := rr.Next()
	if err != nil {
		t.Fatalf("RecordReader.Next() err = %v", err)
	}
	viaIngest := parser.ParseRecord(rec)
	check(t, "ingest -> parser", viaIngest)
}

func TestLogfmtAliasesPrecedenceAndVariants(t *testing.T) {
	t.Run("left-to-right alias precedence", func(t *testing.T) {
		line := `time=2026-12-23T10:00:01Z ts=1798020099 level=warn lvl=error msg="first" message="second" service=svc1 app=svc2 trace_id=tr1 request_id=tr2 span_id=sp1 spanId=sp2 parent_span_id=p1 parentSpanId=p2 duration_ms=15 duration=99ms start_time=2026-12-23T10:00:00.500Z start=2026-12-23T10:00:00.100Z`
		e := parser.ParseRecord(ingest.Record{Text: line, Raw: line})
		if !e.IsLogfmt {
			t.Fatal("expected IsLogfmt = true")
		}
		if !e.Time.Equal(mustRFC3339(t, "2026-12-23T10:00:01Z")) {
			t.Errorf("Time = %v", e.Time)
		}
		if e.Level != parser.LevelWarn || e.Message != "first" || e.Service != "svc1" {
			t.Errorf("got lvl=%v msg=%q svc=%q", e.Level, e.Message, e.Service)
		}
		if e.TraceID != "tr1" || e.SpanID != "sp1" || e.ParentSpanID != "p1" {
			t.Errorf("got ids=(%q, %q, %q)", e.TraceID, e.SpanID, e.ParentSpanID)
		}
		if !e.HasDuration || e.Duration != 15*time.Millisecond {
			t.Errorf("Duration = (%v, %v), want 15ms", e.Duration, e.HasDuration)
		}
		if !e.HasStartTime || !e.StartTime.Equal(mustRFC3339(t, "2026-12-23T10:00:00.500Z")) {
			t.Errorf("StartTime = (%v, %v)", e.StartTime, e.HasStartTime)
		}
	})

	t.Run("time variants and RawTimeField", func(t *testing.T) {
		cases := []struct {
			name    string
			line    string
			want    time.Time
			wantKey string
			wantNum bool
		}{
			{
				name:    "RFC3339Nano",
				line:    `time=2026-12-23T10:00:01.123456789Z msg=ok`,
				want:    mustRFC3339(t, "2026-12-23T10:00:01.123456789Z"),
				wantKey: "time",
			},
			{
				name:    "space-separated ISO with offset",
				line:    `time="2026-12-23 15:45:00 +05:45" msg=ok`,
				want:    mustRFC3339(t, "2026-12-23T10:00:00Z"),
				wantKey: "time",
			},
			{
				name:    "Go time.Time string format",
				line:    `time="2026-12-23 10:00:01.25 +0000 UTC" msg=ok`,
				want:    mustRFC3339(t, "2026-12-23T10:00:01.250Z"),
				wantKey: "time",
			},
			{
				name:    "space-separated UTC",
				line:    `datetime="2026-12-23 10:00:01.5 UTC" msg=ok`,
				want:    mustRFC3339(t, "2026-12-23T10:00:01.500Z"),
				wantKey: "datetime",
			},
			{
				name:    "Unix seconds float",
				line:    `ts=1798020001.105 msg=ok`,
				want:    time.Unix(1798020001, 105_000_000).UTC(),
				wantKey: "ts",
				wantNum: true,
			},
			{
				name:    "Unix milliseconds",
				line:    `timestamp=1798020003010 msg=ok`,
				want:    time.UnixMilli(1798020003010).UTC(),
				wantKey: "timestamp",
				wantNum: true,
			},
			{
				name:    "Unix microseconds",
				line:    `__REALTIME_TIMESTAMP=1798020003010123 MESSAGE=ok`,
				want:    time.UnixMicro(1798020003010123).UTC(),
				wantKey: "__REALTIME_TIMESTAMP",
				wantNum: true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				e := parser.ParseRecord(ingest.Record{Text: tc.line, Raw: tc.line})
				if !e.IsLogfmt || !e.HasTime || !e.Time.Equal(tc.want) {
					t.Fatalf("got (logfmt=%v hasTime=%v time=%v), want %v", e.IsLogfmt, e.HasTime, e.Time, tc.want)
				}
				key, _, isNum, ok := e.RawTimeField()
				if !ok || key != tc.wantKey || isNum != tc.wantNum {
					t.Errorf("RawTimeField = (%q, num=%v, ok=%v), want (%q, num=%v, true)", key, isNum, ok, tc.wantKey, tc.wantNum)
				}
			})
		}
	})

	t.Run("level variants", func(t *testing.T) {
		cases := []struct {
			line string
			want parser.Level
		}{
			{`level=trace msg=a`, parser.LevelDebug},
			{`level=DEBUG msg=a`, parser.LevelDebug},
			{`lvl=inf msg=a`, parser.LevelInfo},
			{`severity=WARNING msg=a`, parser.LevelWarn},
			{`log.level=fatal msg=a`, parser.LevelError},
			{`level=panic msg=a`, parser.LevelError},
			{`level=20 msg=a`, parser.LevelDebug},
			{`level=30 msg=a`, parser.LevelInfo},
			{`level=40 msg=a`, parser.LevelWarn},
			{`level=50 msg=a`, parser.LevelError},
			{`PRIORITY=3 MESSAGE=a`, parser.LevelError},
			{`PRIORITY=4 MESSAGE=a`, parser.LevelWarn},
			{`PRIORITY=6 MESSAGE=a`, parser.LevelInfo},
			{`PRIORITY=7 MESSAGE=a`, parser.LevelDebug},
		}
		for _, tc := range cases {
			e := parser.ParseRecord(ingest.Record{Text: tc.line, Raw: tc.line})
			if !e.IsLogfmt || e.Level != tc.want {
				t.Errorf("%q: got (logfmt=%v level=%v), want (true, %v)", tc.line, e.IsLogfmt, e.Level, tc.want)
			}
		}
	})

	t.Run("duration variants and ambiguous bare numeric ignored", func(t *testing.T) {
		cases := []struct {
			line    string
			want    time.Duration
			wantHas bool
		}{
			{`msg=a duration_ms=162`, 162 * time.Millisecond, true},
			{`msg=a latency_ms=42.5`, 42500 * time.Microsecond, true},
			{`msg=a elapsed_ms=125`, 125 * time.Millisecond, true},
			{`msg=a duration=480ms`, 480 * time.Millisecond, true},
			{`msg=a latency=1.2s`, 1200 * time.Millisecond, true},
			{`msg=a elapsed=250µs`, 250 * time.Microsecond, true},
			{`msg=a duration=42`, 0, false},
			{`msg=a duration_ms=-5`, 0, false},
		}
		for _, tc := range cases {
			e := parser.ParseRecord(ingest.Record{Text: tc.line, Raw: tc.line})
			if !e.IsLogfmt || e.HasDuration != tc.wantHas || e.Duration != tc.want {
				t.Errorf("%q: got (logfmt=%v dur=%v has=%v), want (true, %v, %v)",
					tc.line, e.IsLogfmt, e.Duration, e.HasDuration, tc.want, tc.wantHas)
			}
		}
	})
}

func TestLogfmtPrefixFallbacksAndMultilineStack(t *testing.T) {
	t.Run("Compose, k8s, and klog prefix fallbacks and overrides", func(t *testing.T) {
		// Compose + k8s fallback applied when absent from logfmt.
		line1 := `api-1 | 2026-12-23T10:00:07.015Z level=warn msg="slow call" duration=350ms`
		e1 := parser.ParseLine(ingest.Line{Text: line1, Raw: line1, LineNum: 1})
		if !e1.IsLogfmt || e1.Service != "api-1" || !e1.HasTime || !e1.Time.Equal(mustRFC3339(t, "2026-12-23T10:00:07.015Z")) || e1.Level != parser.LevelWarn {
			t.Fatalf("fallback entry mismatch: %+v", e1)
		}

		// Logfmt service and time override Compose and k8s fallbacks.
		line2 := `api-1 | 2026-12-23T10:00:07.015Z time=2026-12-23T10:00:08Z service=payments level=error msg="declined"`
		e2 := parser.ParseLine(ingest.Line{Text: line2, Raw: line2, LineNum: 2})
		if !e2.IsLogfmt || e2.Service != "payments" || !e2.Time.Equal(mustRFC3339(t, "2026-12-23T10:00:08Z")) || e2.Level != parser.LevelError {
			t.Fatalf("override entry mismatch: %+v", e2)
		}

		// klog severity fallback applied when level omitted, overridden when level present.
		line3 := `2026-12-23T10:00:07.290Z E1223 10:00:07.290000 1 controller.go:42] service=ctrl msg="sync error" trace_id=t-klog`
		e3 := parser.ParseLine(ingest.Line{Text: line3, Raw: line3, LineNum: 3})
		if !e3.IsLogfmt || e3.Level != parser.LevelError || e3.Service != "ctrl" || e3.TraceID != "t-klog" {
			t.Fatalf("klog fallback mismatch: %+v", e3)
		}

		line4 := `2026-12-23T10:00:07.290Z I1223 10:00:07.290000 1 controller.go:42] level=warn service=ctrl msg="retry"`
		e4 := parser.ParseLine(ingest.Line{Text: line4, Raw: line4, LineNum: 4})
		if !e4.IsLogfmt || e4.Level != parser.LevelWarn {
			t.Fatalf("klog override mismatch: %+v", e4)
		}
	})

	t.Run("Go panic stack groups onto logfmt parent via RecordReader", func(t *testing.T) {
		input := strings.Join([]string{
			`api-1 | time=2026-12-23T10:00:08Z level=error msg="handler panicked" trace_id=tr-panic`,
			`api-1 | panic: nil pointer dereference`,
			`api-1 | goroutine 7 [running]:`,
			`api-1 | main.handle()`,
			"api-1 | \t/app/main.go:55 +0x1c",
		}, "\n") + "\n"

		rr := ingest.NewRecordReader(strings.NewReader(input))
		rec, err := rr.Next()
		if err != nil {
			t.Fatalf("Next() err = %v", err)
		}
		e := parser.ParseRecord(rec)
		assertLogfmtSanitized(t, e)
		if !e.IsLogfmt || e.Service != "api-1" || e.Level != parser.LevelError || e.TraceID != "tr-panic" {
			t.Fatalf("unexpected logfmt panic parent: %+v", e)
		}
		if !strings.Contains(e.Stack, "panic: nil pointer dereference") || !strings.Contains(e.Stack, "goroutine 7 [running]:") {
			t.Errorf("missing grouped panic stack: %q", e.Stack)
		}
		if e.LineCount != 5 {
			t.Errorf("LineCount = %d, want 5", e.LineCount)
		}
	})
}

func TestLogfmtNegativeCasesStayJSONOrRawWithNoLoss(t *testing.T) {
	t.Run("leading brace stays on JSON or raw path", func(t *testing.T) {
		validJSON := `{"level":"info","msg":"json wins"}`
		e1 := parser.ParseRecord(ingest.Record{Text: validJSON, Raw: validJSON})
		if !e1.IsJSON || e1.IsLogfmt {
			t.Errorf("valid JSON: got (IsJSON=%v, IsLogfmt=%v), want (true, false)", e1.IsJSON, e1.IsLogfmt)
		}

		malformedBrace := `{level=info msg=should-stay-raw}`
		e2 := parser.ParseRecord(ingest.Record{Text: malformedBrace, Raw: malformedBrace})
		if e2.IsJSON || e2.IsLogfmt || e2.Fields != nil || e2.Message != malformedBrace {
			t.Errorf("malformed leading brace must stay raw: %+v", e2)
		}

		ansiLeadingBrace := "\x1b[32m{level=info msg=raw}\x1b[0m"
		e3 := parser.ParseRecord(ingest.Record{Text: ansiLeadingBrace, Raw: ansiLeadingBrace})
		if e3.IsJSON || e3.IsLogfmt || e3.Fields != nil {
			t.Errorf("ANSI-prefixed malformed brace must stay raw: %+v", e3)
		}
	})

	rawCases := []struct {
		name string
		line string
	}{
		{"empty line", ""},
		{"whitespace only", "   \t  "},
		{"plain text", "server started on port 8080"},
		{"single key=value", "level=info"},
		{"single quoted key=value", `msg="only one pair"`},
		{"repeated single key only", "level=info level=error"},
		{"leading digit key", "1key=val ok=2"},
		{"leading hyphen key", "-key=val ok=2"},
		{"leading dot key", ".key=val ok=2"},
		{"invalid symbol in key", "foo$bar=1 ok=2"},
		{"stray leading word", "hello level=info msg=world"},
		{"stray middle word", "level=info stray msg=world"},
		{"stray trailing word", "level=info msg=world trailing"},
		{"spaces around equals", "level = info msg = hello"},
		{"unterminated quote", `level=info msg="unterminated quote`},
		{"unterminated escape at EOL", `level=info msg="abc\`},
		{"trailing text after closing quote", `level=info msg="hello"world`},
		{"quote inside bare value", `level=info msg=foo"bar`},
		{"nginx access line", `10.0.0.14 - - [23/Dec/2026:10:00:10 +0000] "GET /healthz HTTP/1.1" 200 2 "-" "kube-probe/1.31"`},
		{"go signal panic line", `[signal SIGSEGV: segmentation violation code=0x1 addr=0x28 pc=0x7f3a1c]`},
		{"multiline bare text", "level=info\nmsg=secondline"},
	}

	for _, tc := range rawCases {
		t.Run(tc.name, func(t *testing.T) {
			e := parser.ParseRecord(ingest.Record{Text: tc.line, Raw: tc.line, LineNum: 1, LineCount: 1})
			assertLogfmtSanitized(t, e)
			if e.IsJSON || e.IsLogfmt || e.Fields != nil {
				t.Errorf("%q should stay raw, got IsJSON=%v IsLogfmt=%v Fields=%#v", tc.line, e.IsJSON, e.IsLogfmt, e.Fields)
			}
			if e.Raw != tc.line {
				t.Errorf("Raw lost: got %q, want %q", e.Raw, tc.line)
			}
			if e.Message != ingest.StripControl(tc.line) {
				t.Errorf("Message = %q, want %q", e.Message, ingest.StripControl(tc.line))
			}
		})
	}
}

func TestLogfmtIngestParserStoreEndToEndNoLoss(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "app-logfmt.log")
	f2 := filepath.Join(dir, "app-json.jsonl")

	f1Content := strings.Join([]string{
		`api-1 | time=2026-12-23T10:00:01Z level=info msg="request started" trace_id=tr-mix-1 span_id=sp-1`,
		`time=2026-12-23T10:00:03Z level=error service=payments msg="charge failed" trace_id=tr-mix-1 span_id=sp-3 parent_span_id=sp-1 duration=480ms status=502`,
		`level=info msg="unterminated quote stays visible`,
		`plain unstructured line`,
	}, "\n") + "\n"

	f2Content := strings.Join([]string{
		`{"time":"2026-12-23T10:00:02Z","level":"info","service":"auth","msg":"token ok","trace_id":"tr-mix-1","span_id":"sp-2","parent_span_id":"sp-1","duration_ms":25}`,
	}, "\n") + "\n"

	if err := os.WriteFile(f1, []byte(f1Content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte(f2Content), 0o600); err != nil {
		t.Fatal(err)
	}

	merger, err := ingest.OpenFiles([]string{f1, f2}, parser.ParseRecordWithTime)
	if err != nil {
		t.Fatalf("OpenFiles: %v", err)
	}
	defer func() { _ = merger.Close() }()

	st := store.New(store.Config{})
	for {
		entry, err := merger.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("merger.Next: %v", err)
		}
		assertLogfmtSanitized(t, entry)
		st.Append(entry)
	}

	if st.Len() != 5 {
		t.Fatalf("store.Len() = %d, want 5 (zero loss across logfmt, JSON, malformed, and plain)", st.Len())
	}

	// Chronological order across files: 10:00:01 (logfmt), 10:00:02 (JSON),
	// 10:00:03 (logfmt error), then untimestamped malformed + plain staying after 10:00:03.
	all := st.Slice(0, st.Len())
	wantMsgs := []string{
		"request started",
		"token ok",
		"charge failed",
		`level=info msg="unterminated quote stays visible`,
		"plain unstructured line",
	}
	for i, want := range wantMsgs {
		if all[i].Entry.Message != want {
			t.Errorf("entry[%d].Message = %q, want %q", i, all[i].Entry.Message, want)
		}
	}

	// Correlation index joins JSON and logfmt entries in the same trace.
	traceEntries := st.TraceEntries("tr-mix-1")
	if len(traceEntries) != 3 {
		t.Fatalf("TraceEntries(tr-mix-1) = %d, want 3 (2 logfmt + 1 JSON)", len(traceEntries))
	}
	if !traceEntries[0].Entry.IsLogfmt || !traceEntries[1].Entry.IsJSON || !traceEntries[2].Entry.IsLogfmt {
		t.Errorf("unexpected trace formats: (%v,%v) (%v,%v) (%v,%v)",
			traceEntries[0].Entry.IsLogfmt, traceEntries[0].Entry.IsJSON,
			traceEntries[1].Entry.IsLogfmt, traceEntries[1].Entry.IsJSON,
			traceEntries[2].Entry.IsLogfmt, traceEntries[2].Entry.IsJSON)
	}

	// Error index and service index include logfmt entries.
	if _, _, _, found := st.NextError(0, 0); !found {
		t.Error("expected logfmt ERROR entry in store ErrorIndex")
	}
	svcs := st.Services()
	seenSvc := make(map[string]bool, len(svcs))
	for _, s := range svcs {
		seenSvc[s.Name] = true
	}
	for _, want := range []string{"api-1", "auth", "payments"} {
		if !seenSvc[want] {
			t.Errorf("Services() missing %q (got %+v)", want, svcs)
		}
	}

	// Extra logfmt fields are valid JSON-serializable map entries.
	if b, err := json.Marshal(traceEntries[2].Entry.Fields); err != nil || !strings.Contains(string(b), `"status":"502"`) {
		t.Errorf("logfmt Fields JSON marshal failed: err=%v out=%s", err, b)
	}
}

func FuzzParseLogfmt(f *testing.F) {
	seeds := []string{
		`time=2026-12-23T10:00:01Z level=info service=api msg="hello world" trace_id=t1 duration=480ms`,
		`ts=1798020003010 lvl=err app=worker msg="quoted \"val\" \\ \n\t\r" elapsed_ms=12.5`,
		`api-1 | 2026-12-23T10:00:07Z level=warn msg="\u001b[31mred\u001b[0m" err=`,
		`level=info msg="unterminated`,
		`level=info msg="trailing"garbage`,
		`{level=info msg=brace}`,
		`only=one`,
		`plain text with no pairs`,
		"\x1b[31mlevel=error\x1b[0m msg=\"\x1b]52;c;abc\x07boom\"",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, input string) {
		direct := parser.ParseRecord(ingest.Record{
			Text:            input,
			Stack:           input,
			Raw:             input,
			Source:          input,
			ServiceFallback: input,
			LevelFallback:   input,
			LineNum:         1,
			LineCount:       1,
		})
		assertLogfmtSanitized(t, direct)
		assertValidLevel(t, direct.Level)

		rr := ingest.NewRecordReader(strings.NewReader(input))
		for {
			rec, err := rr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("RecordReader error: %v", err)
			}
			e := parser.ParseRecord(rec)
			assertLogfmtSanitized(t, e)
			assertValidLevel(t, e.Level)
		}
	})
}
