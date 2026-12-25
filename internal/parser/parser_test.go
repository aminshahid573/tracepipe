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
)

func parseFixture(t *testing.T, name string) []parser.Entry {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", name)
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open fixture %s: %v", name, err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil {
			t.Errorf("close fixture %s: %v", name, cerr)
		}
	}()

	rr := ingest.NewRecordReader(f)
	var entries []parser.Entry
	for {
		rec, err := rr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read fixture %s: %v", name, err)
		}
		entries = append(entries, parser.ParseRecord(rec))
	}
	return entries
}

func assertNoControls(t *testing.T, label, s string) {
	t.Helper()
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 0x20 && c != '\t' && c != '\n') || c == 0x7F {
			t.Fatalf("%s contains disallowed control byte 0x%02x at offset %d in %q", label, c, i, s)
		}
		if c == 0xC2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9F {
			t.Fatalf("%s contains C1 control U+00%02X at offset %d in %q", label, s[i+1], i, s)
		}
	}
}

func assertEntrySanitized(t *testing.T, e parser.Entry) {
	t.Helper()
	assertNoControls(t, "Service", e.Service)
	assertNoControls(t, "Message", e.Message)
	assertNoControls(t, "TraceID", e.TraceID)
	assertNoControls(t, "SpanID", e.SpanID)
	assertNoControls(t, "ParentSpanID", e.ParentSpanID)
	assertNoControls(t, "Stack", e.Stack)
	assertNoControls(t, "Source", e.Source)
	if !e.IsJSON && e.Fields != nil {
		t.Fatalf("raw entry must have nil Fields, got %#v", e.Fields)
	}
	if e.HasDuration && e.Duration < 0 {
		t.Fatalf("negative duration: %v", e.Duration)
	}
	assertValueSanitized(t, "Fields", e.Fields)
}

func assertValueSanitized(t *testing.T, path string, v any) {
	t.Helper()
	switch val := v.(type) {
	case string:
		assertNoControls(t, path, val)
	case map[string]any:
		for k, elem := range val {
			assertNoControls(t, path+"[key]", k)
			assertValueSanitized(t, path+"."+k, elem)
		}
	case []any:
		for _, elem := range val {
			assertValueSanitized(t, path+"[]", elem)
		}
	}
}

func mustRFC3339(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return ts
}

func TestLevelStringAndShort(t *testing.T) {
	cases := []struct {
		lvl   parser.Level
		str   string
		short string
	}{
		{parser.LevelUnknown, "", "---"},
		{parser.LevelDebug, "DEBUG", "DBG"},
		{parser.LevelInfo, "INFO", "INF"},
		{parser.LevelWarn, "WARN", "WRN"},
		{parser.LevelError, "ERROR", "ERR"},
		{parser.Level(99), "", "---"},
	}
	for _, tc := range cases {
		if got := tc.lvl.String(); got != tc.str {
			t.Errorf("Level(%d).String() = %q, want %q", tc.lvl, got, tc.str)
		}
		if got := tc.lvl.Short(); got != tc.short {
			t.Errorf("Level(%d).Short() = %q, want %q", tc.lvl, got, tc.short)
		}
	}
}

func TestAliasPrecedence(t *testing.T) {
	t.Run("first match wins left to right", func(t *testing.T) {
		raw := `{
			"time":"2026-12-23T10:00:01Z",
			"ts":1798020099,
			"timestamp":"2026-12-23T10:00:02Z",
			"level":"warn",
			"lvl":"error",
			"severity":"debug",
			"msg":"primary msg",
			"message":"secondary msg",
			"event":"tertiary msg",
			"service":"svc-primary",
			"service.name":"svc-dotted",
			"app":"svc-app",
			"logger":"svc-logger",
			"trace_id":"tr-1",
			"traceId":"tr-2",
			"request_id":"tr-3",
			"span_id":"sp-1",
			"spanId":"sp-2",
			"parent_span_id":"psp-1",
			"parentSpanId":"psp-2",
			"duration_ms":11,
			"latency_ms":22,
			"duration":"33ms",
			"start_time":"2026-12-23T10:00:00.500Z",
			"start":"2026-12-23T10:00:00.100Z"
		}`
		e := parser.ParseRecord(ingest.Record{
			Text:            raw,
			Raw:             raw,
			ServiceFallback: "compose-fallback",
			TimeFallback:    mustRFC3339(t, "2026-12-23T09:00:00Z"),
			HasTimeFallback: true,
			LineNum:         1,
			LineCount:       1,
		})

		if !e.IsJSON {
			t.Fatal("expected IsJSON = true")
		}
		if !e.HasTime || !e.Time.Equal(mustRFC3339(t, "2026-12-23T10:00:01Z")) {
			t.Errorf("Time = %v (has=%v), want 10:00:01Z", e.Time, e.HasTime)
		}
		if e.Level != parser.LevelWarn {
			t.Errorf("Level = %v, want WARN", e.Level)
		}
		if e.Message != "primary msg" {
			t.Errorf("Message = %q, want %q", e.Message, "primary msg")
		}
		if e.Service != "svc-primary" {
			t.Errorf("Service = %q, want %q", e.Service, "svc-primary")
		}
		if e.TraceID != "tr-1" {
			t.Errorf("TraceID = %q, want %q", e.TraceID, "tr-1")
		}
		if e.SpanID != "sp-1" {
			t.Errorf("SpanID = %q, want %q", e.SpanID, "sp-1")
		}
		if e.ParentSpanID != "psp-1" {
			t.Errorf("ParentSpanID = %q, want %q", e.ParentSpanID, "psp-1")
		}
		if !e.HasDuration || e.Duration != 11*time.Millisecond {
			t.Errorf("Duration = %v (has=%v), want 11ms", e.Duration, e.HasDuration)
		}
		if !e.HasStartTime || !e.StartTime.Equal(mustRFC3339(t, "2026-12-23T10:00:00.500Z")) {
			t.Errorf("StartTime = %v (has=%v), want 10:00:00.500Z", e.StartTime, e.HasStartTime)
		}
	})

	t.Run("skips empty or invalid earlier aliases", func(t *testing.T) {
		raw := `{
			"time":"not-a-timestamp",
			"ts":null,
			"datetime":"2026-12-23T10:00:05Z",
			"level":"",
			"lvl":"unknown-level",
			"log.level":"ERR",
			"msg":"   ",
			"message":"",
			"log.msg":"fallback msg",
			"service":"",
			"service.name":"  ",
			"app":"my-app",
			"trace_id":"",
			"traceId":null,
			"x-request-id":"req-fallback",
			"duration_ms":-5,
			"elapsed":"250ms",
			"start_time":"",
			"start":1798020001.25
		}`
		e := parser.ParseRecord(ingest.Record{Text: raw, Raw: raw, LineNum: 1, LineCount: 1})

		if !e.HasTime || !e.Time.Equal(mustRFC3339(t, "2026-12-23T10:00:05Z")) {
			t.Errorf("Time = %v (has=%v), want 10:00:05Z", e.Time, e.HasTime)
		}
		if e.Level != parser.LevelError {
			t.Errorf("Level = %v, want ERROR", e.Level)
		}
		if e.Message != "fallback msg" {
			t.Errorf("Message = %q, want %q", e.Message, "fallback msg")
		}
		if e.Service != "my-app" {
			t.Errorf("Service = %q, want %q", e.Service, "my-app")
		}
		if e.TraceID != "req-fallback" {
			t.Errorf("TraceID = %q, want %q", e.TraceID, "req-fallback")
		}
		if !e.HasDuration || e.Duration != 250*time.Millisecond {
			t.Errorf("Duration = %v (has=%v), want 250ms", e.Duration, e.HasDuration)
		}
		if !e.HasStartTime || !e.StartTime.Equal(time.Unix(1798020001, 250_000_000).UTC()) {
			t.Errorf("StartTime = %v (has=%v), want 1798020001.25 UTC", e.StartTime, e.HasStartTime)
		}
	})

	t.Run("nested ECS/OTel dotted fields work alongside flat dotted keys", func(t *testing.T) {
		raw := `{"service":{"name":"checkout"},"log":{"level":"WARNING","msg":"nested ecs message"}}`
		e := parser.ParseRecord(ingest.Record{Text: raw, Raw: raw, LineNum: 1, LineCount: 1})
		if e.Service != "checkout" {
			t.Errorf("Service = %q, want %q", e.Service, "checkout")
		}
		if e.Level != parser.LevelWarn {
			t.Errorf("Level = %v, want WARN", e.Level)
		}
		if e.Message != "nested ecs message" {
			t.Errorf("Message = %q, want %q", e.Message, "nested ecs message")
		}
	})

	t.Run("every correlation alias resolves to TraceID", func(t *testing.T) {
		aliases := []string{
			"trace_id",
			"traceId",
			"request_id",
			"req_id",
			"reqId",
			"correlation_id",
			"x-request-id",
		}
		for _, key := range aliases {
			raw := `{"` + key + `":"id-` + key + `"}`
			e := parser.ParseRecord(ingest.Record{Text: raw, Raw: raw})
			want := "id-" + key
			if e.TraceID != want {
				t.Errorf("alias %q: TraceID = %q, want %q", key, e.TraceID, want)
			}
		}
	})

	t.Run("numeric correlation and span IDs stringify cleanly", func(t *testing.T) {
		raw := `{"req_id":987654321012345,"span_id":42,"parent_span_id":7}`
		e := parser.ParseRecord(ingest.Record{Text: raw, Raw: raw})
		if e.TraceID != "987654321012345" || e.SpanID != "42" || e.ParentSpanID != "7" {
			t.Errorf("got trace=%q span=%q parent=%q", e.TraceID, e.SpanID, e.ParentSpanID)
		}
	})
}

func TestBunyanServiceRule(t *testing.T) {
	t.Run("Bunyan-shaped record uses name as Service", func(t *testing.T) {
		raw := `{"name":"mailer","hostname":"mail-02","pid":881,"level":30,"msg":"queued","time":"2026-12-23T10:00:05.012Z","v":0}`
		e := parser.ParseRecord(ingest.Record{
			Text:            raw,
			Raw:             raw,
			ServiceFallback: "compose-mailer-1",
		})
		if e.Service != "mailer" {
			t.Errorf("Service = %q, want %q (Bunyan name should beat Compose fallback)", e.Service, "mailer")
		}
	})

	t.Run("Bunyan logger beats name when both present", func(t *testing.T) {
		raw := `{"name":"mailer","logger":"mailer.smtp","hostname":"mail-02","pid":881,"level":30,"msg":"queued","v":0}`
		e := parser.ParseRecord(ingest.Record{Text: raw, Raw: raw})
		if e.Service != "mailer.smtp" {
			t.Errorf("Service = %q, want %q", e.Service, "mailer.smtp")
		}
	})

	t.Run("non-Bunyan records with name do not use name as Service", func(t *testing.T) {
		cases := []struct {
			desc string
			raw  string
		}{
			{"plain name object", `{"name":"x"}`},
			{"generic log with user name", `{"level":"info","msg":"user created","name":"alice"}`},
			{"missing v (pino-like with user name)", `{"level":30,"time":1798020003010,"pid":1412,"hostname":"web-01","name":"alice","msg":"hi"}`},
			{"string level with v and hostname", `{"level":"info","v":0,"hostname":"h1","name":"alice","msg":"hi"}`},
			{"missing hostname and pid", `{"level":30,"v":0,"name":"alice","msg":"hi"}`},
			{"non-integer v", `{"level":30,"v":"0","hostname":"h1","pid":1,"name":"alice","msg":"hi"}`},
		}
		for _, tc := range cases {
			t.Run(tc.desc, func(t *testing.T) {
				e := parser.ParseRecord(ingest.Record{Text: tc.raw, Raw: tc.raw})
				if e.Service != "" {
					t.Errorf("Service = %q, want empty for non-Bunyan %s", e.Service, tc.raw)
				}
			})
		}
	})

	t.Run("non-Bunyan with name still falls back to Compose prefix", func(t *testing.T) {
		raw := `{"level":"info","msg":"user created","name":"alice"}`
		e := parser.ParseRecord(ingest.Record{
			Text:            raw,
			Raw:             raw,
			ServiceFallback: "users-1",
		})
		if e.Service != "users-1" {
			t.Errorf("Service = %q, want %q", e.Service, "users-1")
		}
	})
}

func TestDurationHeuristics(t *testing.T) {
	t.Run("explicit ms aliases and Go duration strings", func(t *testing.T) {
		cases := []struct {
			raw     string
			want    time.Duration
			wantHas bool
		}{
			{`{"duration_ms":0}`, 0, true},
			{`{"duration_ms":162}`, 162 * time.Millisecond, true},
			{`{"latency_ms":42.5}`, 42500 * time.Microsecond, true},
			{`{"elapsed_ms":"125"}`, 125 * time.Millisecond, true},
			{`{"duration":"1.5s"}`, 1500 * time.Millisecond, true},
			{`{"elapsed":"250µs"}`, 250 * time.Microsecond, true},
			{`{"latency":"0s"}`, 0, true},
			{`{"duration_ms":-10}`, 0, false},
			{`{"duration":"-5ms"}`, 0, false},
			{`{"duration":"not-a-dur"}`, 0, false},
			{`{"msg":"point event"}`, 0, false},
		}
		for _, tc := range cases {
			e := parser.ParseRecord(ingest.Record{Text: tc.raw, Raw: tc.raw})
			if e.HasDuration != tc.wantHas || e.Duration != tc.want {
				t.Errorf("%s: got (%v, %v), want (%v, %v)", tc.raw, e.Duration, e.HasDuration, tc.want, tc.wantHas)
			}
		}
	})

	t.Run("per-logger numeric duration detection", func(t *testing.T) {
		cases := []struct {
			desc    string
			raw     string
			want    time.Duration
			wantHas bool
		}{
			{
				desc:    "zap numeric duration in seconds",
				raw:     `{"level":"info","ts":1798020001.148,"logger":"auth.jwt","caller":"auth/verify.go:67","msg":"token verified","duration":0.222}`,
				want:    222 * time.Millisecond,
				wantHas: true,
			},
			{
				desc:    "zap integer duration in seconds",
				raw:     `{"level":"warn","ts":1798020001.5,"caller":"auth/verify.go:67","msg":"slow","latency":2}`,
				want:    2 * time.Second,
				wantHas: true,
			},
			{
				desc:    "zerolog numeric duration in milliseconds",
				raw:     `{"level":"info","service":"orders","time":"2026-12-23T10:00:02.180Z","message":"order created","duration":135.5}`,
				want:    135500 * time.Microsecond,
				wantHas: true,
			},
			{
				desc:    "slog integer duration in nanoseconds",
				raw:     `{"time":"2026-12-23T10:00:00.412890Z","level":"WARN","msg":"slow cache lookup","duration":162000000}`,
				want:    162 * time.Millisecond,
				wantHas: true,
			},
			{
				desc:    "slog float duration ignored conservatively",
				raw:     `{"time":"2026-12-23T10:00:00.412890Z","level":"WARN","msg":"slow cache lookup","duration":162.5}`,
				want:    0,
				wantHas: false,
			},
			{
				desc:    "ambiguous logrus-like JSON numeric duration ignored",
				raw:     `{"level":"info","msg":"stock reserved","time":"2026-12-23T10:00:04.210Z","app":"inventory","duration":48}`,
				want:    0,
				wantHas: false,
			},
			{
				desc:    "ambiguous pino numeric duration ignored",
				raw:     `{"level":30,"time":1798020003125,"pid":1412,"hostname":"web-01","msg":"done","duration":115}`,
				want:    0,
				wantHas: false,
			},
			{
				desc:    "ambiguous bare JSON numeric duration ignored",
				raw:     `{"duration":120,"elapsed":50}`,
				want:    0,
				wantHas: false,
			},
			{
				desc:    "ambiguous zap-like missing caller and logger ignored",
				raw:     `{"level":"info","ts":1798020001.148,"msg":"done","duration":0.5}`,
				want:    0,
				wantHas: false,
			},
			{
				desc:    "ambiguous numeric duration skipped in favor of next string alias",
				raw:     `{"level":"info","msg":"done","time":"2026-12-23T10:00:04Z","duration":120,"elapsed":"48ms"}`,
				want:    48 * time.Millisecond,
				wantHas: true,
			},
		}
		for _, tc := range cases {
			t.Run(tc.desc, func(t *testing.T) {
				e := parser.ParseRecord(ingest.Record{Text: tc.raw, Raw: tc.raw})
				if e.HasDuration != tc.wantHas || e.Duration != tc.want {
					t.Errorf("got (%v, has=%v), want (%v, has=%v)", e.Duration, e.HasDuration, tc.want, tc.wantHas)
				}
			})
		}
	})
}

func TestUnixTimestampMagnitudeAndFormats(t *testing.T) {
	cases := []struct {
		desc    string
		raw     string
		want    time.Time
		wantHas bool
	}{
		{
			desc:    "zap float Unix seconds exact ms",
			raw:     `{"ts":1798020001.105}`,
			want:    time.Unix(1798020001, 105_000_000).UTC(),
			wantHas: true,
		},
		{
			desc:    "pino int Unix milliseconds",
			raw:     `{"time":1798020003010}`,
			want:    time.UnixMilli(1798020003010).UTC(),
			wantHas: true,
		},
		{
			desc:    "fractional Unix milliseconds",
			raw:     `{"time":1798020003010.5}`,
			want:    time.Unix(1798020003, 10_500_000).UTC(),
			wantHas: true,
		},
		{
			desc:    "scientific notation Unix milliseconds",
			raw:     `{"time":1.79802000301e+12}`,
			want:    time.UnixMilli(1798020003010).UTC(),
			wantHas: true,
		},
		{
			desc:    "boundary just below 1e11 treated as seconds",
			raw:     `{"ts":99999999999}`,
			want:    time.Unix(99999999999, 0).UTC(),
			wantHas: true,
		},
		{
			desc:    "boundary at 1e11 treated as milliseconds",
			raw:     `{"ts":100000000000}`,
			want:    time.UnixMilli(100000000000).UTC(),
			wantHas: true,
		},
		{
			desc:    "boundary just below 1e14 treated as milliseconds",
			raw:     `{"ts":99999999999999}`,
			want:    time.UnixMilli(99999999999999).UTC(),
			wantHas: true,
		},
		{
			desc:    "boundary at 1e14 treated as microseconds",
			raw:     `{"ts":100000000000000}`,
			want:    time.UnixMicro(100000000000000).UTC(),
			wantHas: true,
		},
		{
			desc:    "journald stringified Unix microseconds exact",
			raw:     `{"__REALTIME_TIMESTAMP":"1798020003010123"}`,
			want:    time.UnixMicro(1798020003010123).UTC(),
			wantHas: true,
		},
		{
			desc:    "fractional Unix microseconds",
			raw:     `{"ts":1798020003010123.5}`,
			want:    time.Unix(1798020003, 10_123_500).UTC(),
			wantHas: true,
		},
		{
			desc:    "scientific notation Unix microseconds",
			raw:     `{"ts":1.798020003010123e+15}`,
			want:    time.UnixMicro(1798020003010123).UTC(),
			wantHas: true,
		},
		{
			desc:    "boundary just below 1e17 treated as microseconds",
			raw:     `{"ts":99999999999999999}`,
			want:    time.UnixMicro(99999999999999999).UTC(),
			wantHas: true,
		},
		{
			desc:    "boundary at 1e17 rejected as out of s/ms/µs range",
			raw:     `{"ts":100000000000000000}`,
			wantHas: false,
		},
		{
			desc:    "zero timestamp rejected",
			raw:     `{"ts":0}`,
			wantHas: false,
		},
		{
			desc:    "negative timestamp rejected",
			raw:     `{"ts":-1798020001}`,
			wantHas: false,
		},
		{
			desc:    "stringified Unix seconds",
			raw:     `{"ts":"1798020001.105"}`,
			want:    time.Unix(1798020001, 105_000_000).UTC(),
			wantHas: true,
		},
		{
			desc:    "ISO 8601 space separator and comma fraction",
			raw:     `{"datetime":"2026-12-23 10:00:00,250Z"}`,
			want:    mustRFC3339(t, "2026-12-23T10:00:00.250Z"),
			wantHas: true,
		},
		{
			desc:    "ISO 8601 compact offset",
			raw:     `{"timestamp":"2026-12-23T15:45:00+0545"}`,
			want:    mustRFC3339(t, "2026-12-23T10:00:00Z"),
			wantHas: true,
		},
		{
			desc:    "ISO 8601 without timezone defaults to UTC",
			raw:     `{"timestamp":"2026-12-23T10:00:00.5"}`,
			want:    mustRFC3339(t, "2026-12-23T10:00:00.500Z"),
			wantHas: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			e := parser.ParseRecord(ingest.Record{Text: tc.raw, Raw: tc.raw})
			if e.HasTime != tc.wantHas {
				t.Fatalf("HasTime = %v, want %v (Time=%v)", e.HasTime, tc.wantHas, e.Time)
			}
			if tc.wantHas && !e.Time.Equal(tc.want) {
				t.Errorf("Time = %v, want %v", e.Time, tc.want)
			}
		})
	}
}

func TestLevelsNumericStringsAndEmptyMessage(t *testing.T) {
	t.Run("numeric and numeric-string levels", func(t *testing.T) {
		cases := []struct {
			raw  string
			want parser.Level
		}{
			{`{"level":10}`, parser.LevelDebug},
			{`{"level":20}`, parser.LevelDebug},
			{`{"level":30}`, parser.LevelInfo},
			{`{"level":40}`, parser.LevelWarn},
			{`{"level":50}`, parser.LevelError},
			{`{"level":60}`, parser.LevelError},
			{`{"level":30.0}`, parser.LevelInfo},
			{`{"level":25}`, parser.LevelUnknown},
			{`{"level":70}`, parser.LevelUnknown},
			{`{"level":"10"}`, parser.LevelDebug},
			{`{"level":"20"}`, parser.LevelDebug},
			{`{"level":"30"}`, parser.LevelInfo},
			{`{"level":" 40 "}`, parser.LevelWarn},
			{`{"level":"50"}`, parser.LevelError},
			{`{"level":"60"}`, parser.LevelError},
			{`{"level":"25"}`, parser.LevelUnknown},
			{`{"level":"trace"}`, parser.LevelDebug},
			{`{"level":"DEBUG"}`, parser.LevelDebug},
			{`{"level":"info"}`, parser.LevelInfo},
			{`{"level":"warning"}`, parser.LevelWarn},
			{`{"level":"error"}`, parser.LevelError},
			{`{"level":"fatal"}`, parser.LevelError},
			{`{"level":"panic"}`, parser.LevelError},
			{`{"level":"dpanic"}`, parser.LevelError},
		}
		for _, tc := range cases {
			e := parser.ParseRecord(ingest.Record{Text: tc.raw, Raw: tc.raw})
			if e.Level != tc.want {
				t.Errorf("%s: Level = %v, want %v", tc.raw, e.Level, tc.want)
			}
		}
	})

	t.Run("empty message behavior", func(t *testing.T) {
		// Empty JSON object keeps IsJSON=true and Message="".
		e1 := parser.ParseRecord(ingest.Record{Text: `{}`, Raw: `{}`})
		if !e1.IsJSON || e1.Message != "" || e1.Fields == nil {
			t.Errorf("empty object: IsJSON=%v Message=%q Fields=%#v", e1.IsJSON, e1.Message, e1.Fields)
		}

		// JSON with empty msg and no other message alias keeps Message="".
		e2 := parser.ParseRecord(ingest.Record{Text: `{"level":"info","msg":"","status":200}`, Raw: `{"level":"info","msg":"","status":200}`})
		if !e2.IsJSON || e2.Message != "" || e2.Level != parser.LevelInfo {
			t.Errorf("empty msg: IsJSON=%v Message=%q Level=%v", e2.IsJSON, e2.Message, e2.Level)
		}

		// JSON with empty msg falls through to next message alias ("message").
		e3 := parser.ParseRecord(ingest.Record{Text: `{"msg":"","message":"real message"}`, Raw: `{"msg":"","message":"real message"}`})
		if !e3.IsJSON || e3.Message != "real message" {
			t.Errorf("msg fallthrough: IsJSON=%v Message=%q", e3.IsJSON, e3.Message)
		}

		// Non-JSON raw line uses sanitized text as Message.
		e4 := parser.ParseRecord(ingest.Record{Text: `plain log line`, Raw: `plain log line`})
		if e4.IsJSON || e4.Message != "plain log line" || e4.Fields != nil {
			t.Errorf("raw fallback: IsJSON=%v Message=%q Fields=%#v", e4.IsJSON, e4.Message, e4.Fields)
		}
	})
}

func TestControlSanitizationInDecodedJSON(t *testing.T) {
	// Include escapes that survive StripLineControl (\b, \f, \r) as well as
	// direct-call \u001b sequences and dirty keys.
	raw := `{"msg":"hi\b\f\r\u001b[31mred\u001b[0m","service":"edge\r\u0007","nested":{"\u001b[32mk":"v\b1","arr":["\u001b]52;c;abc\u0007ok"]}}`
	e := parser.ParseRecord(ingest.Record{
		Text:            raw,
		Raw:             raw,
		Stack:           "frame\x1b[31m1\x1b[0m\x07",
		Source:          "logs/\x1b[33mapp\x1b[0m\x07.log",
		ServiceFallback: "fb\x1b[36m-1\x1b[0m",
	})

	if !e.IsJSON {
		t.Fatal("expected IsJSON = true")
	}
	assertEntrySanitized(t, e)
	if e.Message != "hired" {
		t.Errorf("Message = %q, want %q", e.Message, "hired")
	}
	if e.Service != "edge" {
		t.Errorf("Service = %q, want %q", e.Service, "edge")
	}
	if e.Stack != "frame1" {
		t.Errorf("Stack = %q, want %q", e.Stack, "frame1")
	}
	if e.Source != "logs/app.log" {
		t.Errorf("Source = %q, want %q", e.Source, "logs/app.log")
	}
	nested, ok := e.Fields["nested"].(map[string]any)
	if !ok {
		t.Fatalf("nested field missing or wrong type: %#v", e.Fields["nested"])
	}
	if nested["k"] != "v1" {
		t.Errorf("nested[k] = %#v, want %q", nested["k"], "v1")
	}
	arr, ok := nested["arr"].([]any)
	if !ok || len(arr) != 1 || arr[0] != "ok" {
		t.Errorf("nested[arr] = %#v, want [ok]", nested["arr"])
	}
	// Raw stays unmodified.
	if e.Raw != raw {
		t.Errorf("Raw was modified: got %q", e.Raw)
	}
}

func TestParseLine(t *testing.T) {
	line := ingest.Line{
		Text:      `api-1 | 2026-12-23T10:00:07.015Z {"level":"warn","msg":"slow"}`,
		Raw:       `api-1 | 2026-12-23T10:00:07.015Z {"level":"warn","msg":"slow"}`,
		LineNum:   9,
		Truncated: true,
	}
	e := parser.ParseLine(line)
	if !e.IsJSON || e.Service != "api-1" || e.Level != parser.LevelWarn || e.Message != "slow" {
		t.Fatalf("unexpected ParseLine entry: %+v", e)
	}
	if !e.HasTime || !e.Time.Equal(mustRFC3339(t, "2026-12-23T10:00:07.015Z")) {
		t.Errorf("Time = %v (has=%v)", e.Time, e.HasTime)
	}
	if e.LineNum != 9 || e.LineCount != 1 || !e.Truncated {
		t.Errorf("meta mismatch: lineNum=%d lineCount=%d trunc=%v", e.LineNum, e.LineCount, e.Truncated)
	}
}

func TestFixtures(t *testing.T) {
	t.Run("slog.jsonl", func(t *testing.T) {
		entries := parseFixture(t, "slog.jsonl")
		if len(entries) != 4 {
			t.Fatalf("len = %d, want 4", len(entries))
		}
		wantLevels := []parser.Level{parser.LevelDebug, parser.LevelInfo, parser.LevelWarn, parser.LevelError}
		for i, e := range entries {
			assertEntrySanitized(t, e)
			if !e.IsJSON || !e.HasTime || e.Service != "api-gateway" || e.Level != wantLevels[i] {
				t.Errorf("entry %d: IsJSON=%v HasTime=%v Service=%q Level=%v", i, e.IsJSON, e.HasTime, e.Service, e.Level)
			}
		}
		if entries[1].TraceID != "t-slog-001" || entries[1].SpanID != "s-100" || entries[1].HasDuration {
			t.Errorf("entry 1 mismatch: %+v", entries[1])
		}
		if entries[2].ParentSpanID != "s-100" || !entries[2].HasDuration || entries[2].Duration != 162*time.Millisecond {
			t.Errorf("entry 2 mismatch: %+v", entries[2])
		}
		if entries[3].Duration != 106*time.Millisecond || entries[3].Fields["status"] != json.Number("503") {
			t.Errorf("entry 3 mismatch: dur=%v status=%#v", entries[3].Duration, entries[3].Fields["status"])
		}
	})

	t.Run("zap.jsonl", func(t *testing.T) {
		entries := parseFixture(t, "zap.jsonl")
		if len(entries) != 5 {
			t.Fatalf("len = %d, want 5", len(entries))
		}
		wantLevels := []parser.Level{parser.LevelDebug, parser.LevelInfo, parser.LevelWarn, parser.LevelError, parser.LevelError}
		wantSvcs := []string{"auth.jwt", "auth.jwt", "auth.rate", "auth.store", "auth.main"}
		for i, e := range entries {
			assertEntrySanitized(t, e)
			if !e.IsJSON || !e.HasTime || e.Level != wantLevels[i] || e.Service != wantSvcs[i] {
				t.Errorf("entry %d: IsJSON=%v HasTime=%v Level=%v Service=%q", i, e.IsJSON, e.HasTime, e.Level, e.Service)
			}
		}
		if !entries[0].Time.Equal(time.Unix(1798020001, 105_000_000).UTC()) {
			t.Errorf("entry 0 time = %v, want 1798020001.105 UTC", entries[0].Time)
		}
		if entries[1].TraceID != "t-zap-001" || !entries[1].HasDuration || entries[1].Duration != 43*time.Millisecond {
			t.Errorf("entry 1 mismatch: trace=%q dur=%v has=%v", entries[1].TraceID, entries[1].Duration, entries[1].HasDuration)
		}
		if !entries[3].HasDuration || entries[3].Duration != 222*time.Millisecond {
			t.Errorf("entry 3 duration = %v (has=%v), want 222ms", entries[3].Duration, entries[3].HasDuration)
		}
	})

	t.Run("zerolog.jsonl", func(t *testing.T) {
		entries := parseFixture(t, "zerolog.jsonl")
		if len(entries) != 6 {
			t.Fatalf("len = %d, want 6", len(entries))
		}
		// trace -> DEBUG, panic -> ERROR.
		wantLevels := []parser.Level{
			parser.LevelDebug, parser.LevelDebug, parser.LevelInfo,
			parser.LevelWarn, parser.LevelError, parser.LevelError,
		}
		for i, e := range entries {
			assertEntrySanitized(t, e)
			if !e.IsJSON || !e.HasTime || e.Service != "orders" || e.Level != wantLevels[i] || e.TraceID != "req-z-10" {
				t.Errorf("entry %d mismatch: level=%v svc=%q trace=%q", i, e.Level, e.Service, e.TraceID)
			}
		}
		if entries[0].Message != "entering checkout handler" {
			t.Errorf("entry 0 msg = %q", entries[0].Message)
		}
		if !entries[2].HasDuration || entries[2].Duration != 135*time.Millisecond {
			t.Errorf("entry 2 duration = %v (has=%v), want 135ms", entries[2].Duration, entries[2].HasDuration)
		}
		if !entries[4].HasDuration || entries[4].Duration != 370*time.Millisecond {
			t.Errorf("entry 4 duration = %v (has=%v), want 370ms", entries[4].Duration, entries[4].HasDuration)
		}
	})

	t.Run("pino.jsonl", func(t *testing.T) {
		entries := parseFixture(t, "pino.jsonl")
		if len(entries) != 6 {
			t.Fatalf("len = %d, want 6", len(entries))
		}
		wantLevels := []parser.Level{
			parser.LevelDebug, parser.LevelDebug, parser.LevelInfo,
			parser.LevelWarn, parser.LevelError, parser.LevelError,
		}
		for i, e := range entries {
			assertEntrySanitized(t, e)
			if !e.IsJSON || !e.HasTime || e.Service != "checkout-bff" || e.Level != wantLevels[i] {
				t.Errorf("entry %d mismatch: level=%v svc=%q hasTime=%v", i, e.Level, e.Service, e.HasTime)
			}
		}
		if !entries[0].Time.Equal(time.UnixMilli(1798020003010).UTC()) || entries[0].TraceID != "req-p-77" {
			t.Errorf("entry 0 mismatch: time=%v trace=%q", entries[0].Time, entries[0].TraceID)
		}
		if entries[4].TraceID != "req-p-78" || !entries[4].HasDuration || entries[4].Duration != 505*time.Millisecond {
			t.Errorf("entry 4 mismatch: trace=%q dur=%v", entries[4].TraceID, entries[4].Duration)
		}
	})

	t.Run("logrus.jsonl", func(t *testing.T) {
		entries := parseFixture(t, "logrus.jsonl")
		if len(entries) != 5 {
			t.Fatalf("len = %d, want 5", len(entries))
		}
		wantLevels := []parser.Level{
			parser.LevelDebug, parser.LevelInfo, parser.LevelWarn, parser.LevelError, parser.LevelError,
		}
		for i, e := range entries {
			assertEntrySanitized(t, e)
			if !e.IsJSON || !e.HasTime || e.Service != "inventory" || e.Level != wantLevels[i] {
				t.Errorf("entry %d mismatch: level=%v svc=%q", i, e.Level, e.Service)
			}
		}
		if entries[1].TraceID != "corr-lr-5" || !entries[1].HasDuration || entries[1].Duration != 48*time.Millisecond {
			t.Errorf("entry 1 mismatch: trace=%q dur=%v", entries[1].TraceID, entries[1].Duration)
		}
		if !entries[3].HasDuration || entries[3].Duration != 370*time.Millisecond {
			t.Errorf("entry 3 duration = %v, want 370ms", entries[3].Duration)
		}
	})

	t.Run("bunyan.jsonl", func(t *testing.T) {
		entries := parseFixture(t, "bunyan.jsonl")
		if len(entries) != 6 {
			t.Fatalf("len = %d, want 6", len(entries))
		}
		wantLevels := []parser.Level{
			parser.LevelDebug, parser.LevelDebug, parser.LevelInfo,
			parser.LevelWarn, parser.LevelError, parser.LevelError,
		}
		for i, e := range entries {
			assertEntrySanitized(t, e)
			if !e.IsJSON || !e.HasTime || e.Service != "mailer" || e.Level != wantLevels[i] {
				t.Errorf("entry %d mismatch: level=%v svc=%q hasTime=%v", i, e.Level, e.Service, e.HasTime)
			}
		}
		if entries[0].TraceID != "req-b-12" || entries[3].TraceID != "req-b-13" {
			t.Errorf("trace mismatch: e0=%q e3=%q", entries[0].TraceID, entries[3].TraceID)
		}
		if !entries[2].HasDuration || entries[2].Duration != 125*time.Millisecond {
			t.Errorf("entry 2 duration = %v (has=%v), want 125ms", entries[2].Duration, entries[2].HasDuration)
		}
	})

	t.Run("docker-compose.log", func(t *testing.T) {
		entries := parseFixture(t, "docker-compose.log")
		if len(entries) != 5 {
			t.Fatalf("len = %d, want 5", len(entries))
		}
		for _, e := range entries {
			assertEntrySanitized(t, e)
		}
		// Line 1: JSON without service -> Compose fallback "api-1".
		if !entries[0].IsJSON || entries[0].Service != "api-1" || entries[0].TraceID != "dc-trace-01" {
			t.Errorf("entry 0 mismatch: %+v", entries[0])
		}
		// Line 2: JSON service "auth-service" wins over Compose prefix "auth-1".
		if !entries[1].IsJSON || entries[1].Service != "auth-service" || entries[1].Duration != 18*time.Millisecond {
			t.Errorf("entry 1 mismatch: svc=%q dur=%v", entries[1].Service, entries[1].Duration)
		}
		// Line 3: raw postgres line keeps Compose fallback "postgres-1".
		if entries[2].IsJSON || entries[2].Service != "postgres-1" || !strings.Contains(entries[2].Message, "SELECT * FROM orders") {
			t.Errorf("entry 2 mismatch: isJSON=%v svc=%q msg=%q", entries[2].IsJSON, entries[2].Service, entries[2].Message)
		}
		// Line 4: worker-2 fallback + x-request-id correlation alias.
		if !entries[3].IsJSON || entries[3].Service != "worker-2" || entries[3].TraceID != "dc-trace-01" || entries[3].Level != parser.LevelError {
			t.Errorf("entry 3 mismatch: %+v", entries[3])
		}
		// Line 5: raw plain line with api-1 fallback.
		if entries[4].IsJSON || entries[4].Service != "api-1" || entries[4].Message != "plain warning line without json payload" {
			t.Errorf("entry 4 mismatch: %+v", entries[4])
		}
	})

	t.Run("k8s-mixed.log", func(t *testing.T) {
		entries := parseFixture(t, "k8s-mixed.log")
		if len(entries) != 5 {
			t.Fatalf("len = %d, want 5", len(entries))
		}
		for _, e := range entries {
			assertEntrySanitized(t, e)
		}
		// Line 1: JSON lacks time -> K8s timestamp fallback.
		if !entries[0].IsJSON || !entries[0].HasTime || !entries[0].Time.Equal(mustRFC3339(t, "2026-12-23T10:00:07.015432100Z")) {
			t.Errorf("entry 0 time mismatch: %v (has=%v)", entries[0].Time, entries[0].HasTime)
		}
		// Line 2: @timestamp beats K8s fallback; flat dotted log.level, service.name, log.msg, latency.
		if !entries[1].IsJSON || !entries[1].Time.Equal(mustRFC3339(t, "2026-12-23T10:00:07.175Z")) {
			t.Errorf("entry 1 time = %v, want @timestamp 10:00:07.175Z", entries[1].Time)
		}
		if entries[1].Level != parser.LevelWarn || entries[1].Service != "payments" || entries[1].Message != "provider latency high" || entries[1].Duration != 160*time.Millisecond {
			t.Errorf("entry 1 fields mismatch: lvl=%v svc=%q msg=%q dur=%v", entries[1].Level, entries[1].Service, entries[1].Message, entries[1].Duration)
		}
		// Line 3: klog line after K8s timestamp extracts INFO level and body after ']'.
		if entries[2].IsJSON || !entries[2].HasTime || !entries[2].Time.Equal(mustRFC3339(t, "2026-12-23T10:00:07.290112233Z")) ||
			entries[2].Level != parser.LevelInfo || entries[2].Message != "successfully renewed lease prod/payments" ||
			entries[2].Service != "" || !strings.Contains(entries[2].Raw, "leaderelection.go:258]") {
			t.Errorf("entry 2 mismatch: isJSON=%v time=%v level=%v svc=%q msg=%q raw=%q",
				entries[2].IsJSON, entries[2].Time, entries[2].Level, entries[2].Service, entries[2].Message, entries[2].Raw)
		}
		// Line 4: severity + event aliases + K8s fallback timestamp.
		if !entries[3].IsJSON || entries[3].Level != parser.LevelError || entries[3].Message != "charge failed" || entries[3].Duration != 597*time.Millisecond || !entries[3].Time.Equal(mustRFC3339(t, "2026-12-23T10:00:07.612987654Z")) {
			t.Errorf("entry 3 mismatch: %+v", entries[3])
		}
		// Line 5: plain line without timestamp.
		if entries[4].IsJSON || entries[4].HasTime || entries[4].Message != "plain line without kubernetes timestamp" {
			t.Errorf("entry 4 mismatch: %+v", entries[4])
		}
	})

	t.Run("go-panic.log", func(t *testing.T) {
		entries := parseFixture(t, "go-panic.log")
		if len(entries) != 3 {
			t.Fatalf("len = %d, want 3", len(entries))
		}
		for _, e := range entries {
			assertEntrySanitized(t, e)
			if !e.IsJSON || e.Service != "orders" {
				t.Errorf("unexpected entry: %+v", e)
			}
		}
		if entries[1].Level != parser.LevelError || entries[1].Message != "panic recovered in http handler" {
			t.Errorf("entry 1 mismatch: lvl=%v msg=%q", entries[1].Level, entries[1].Message)
		}
		if !strings.Contains(entries[1].Stack, "panic: runtime error") || !strings.Contains(entries[1].Stack, "goroutine 47 [running]:") {
			t.Errorf("entry 1 missing grouped panic stack: %q", entries[1].Stack)
		}
		if entries[1].LineCount != 13 {
			t.Errorf("entry 1 LineCount = %d, want 13", entries[1].LineCount)
		}
	})

	t.Run("python-traceback.log", func(t *testing.T) {
		entries := parseFixture(t, "python-traceback.log")
		if len(entries) != 3 {
			t.Fatalf("len = %d, want 3", len(entries))
		}
		for _, e := range entries {
			assertEntrySanitized(t, e)
			if !e.IsJSON || e.Service != "billing-worker" || e.TraceID != "py-trace-01" {
				t.Errorf("unexpected entry: %+v", e)
			}
		}
		if entries[1].Level != parser.LevelError || !strings.Contains(entries[1].Stack, "Traceback (most recent call last):") || !strings.Contains(entries[1].Stack, "TimeoutError:") {
			t.Errorf("entry 1 missing grouped python traceback: %q", entries[1].Stack)
		}
	})

	t.Run("nginx-raw.log", func(t *testing.T) {
		entries := parseFixture(t, "nginx-raw.log")
		if len(entries) != 5 {
			t.Fatalf("len = %d, want 5", len(entries))
		}
		for i, e := range entries {
			assertEntrySanitized(t, e)
			if e.IsJSON || e.Fields != nil || e.Level != parser.LevelUnknown || e.HasTime || e.Message == "" {
				t.Errorf("entry %d should be clean raw fallback: %+v", i, e)
			}
		}
		if !strings.Contains(entries[0].Message, "GET /healthz HTTP/1.1") {
			t.Errorf("entry 0 msg = %q", entries[0].Message)
		}
	})

	t.Run("malformed.log", func(t *testing.T) {
		entries := parseFixture(t, "malformed.log")
		// 11 lines minus 2 blank lines = 9 logical records (2 valid JSON, 7 raw fallback).
		if len(entries) != 9 {
			t.Fatalf("len = %d, want 9", len(entries))
		}
		for _, e := range entries {
			assertEntrySanitized(t, e)
		}
		if !entries[0].IsJSON || entries[0].Message != "before malformed lines" || entries[0].Service != "edge" {
			t.Errorf("entry 0 mismatch: %+v", entries[0])
		}
		for i := 1; i <= 7; i++ {
			if entries[i].IsJSON || entries[i].Fields != nil {
				t.Errorf("entry %d (%q) should be raw fallback, got IsJSON=%v", i, entries[i].Message, entries[i].IsJSON)
			}
		}
		if !entries[8].IsJSON || entries[8].Message != "recovered after malformed lines" || entries[8].Service != "edge" {
			t.Errorf("entry 8 mismatch: %+v", entries[8])
		}
	})

	t.Run("over64k.jsonl", func(t *testing.T) {
		entries := parseFixture(t, "over64k.jsonl")
		if len(entries) != 3 {
			t.Fatalf("len = %d, want 3", len(entries))
		}
		for i, e := range entries {
			assertEntrySanitized(t, e)
			if !e.IsJSON || e.Service != "ingest-api" || e.TraceID != "big-trace-01" || e.Truncated {
				t.Errorf("entry %d mismatch: isJSON=%v svc=%q trace=%q trunc=%v", i, e.IsJSON, e.Service, e.TraceID, e.Truncated)
			}
		}
		payload, ok := entries[1].Fields["payload"].(string)
		if !ok || len(payload) <= 64*1024 {
			t.Errorf("entry 1 payload len = %d, want > 64 KiB", len(payload))
		}
	})

	t.Run("ansi.log", func(t *testing.T) {
		entries := parseFixture(t, "ansi.log")
		if len(entries) != 5 {
			t.Fatalf("len = %d, want 5", len(entries))
		}
		for _, e := range entries {
			assertEntrySanitized(t, e)
		}
		if !entries[0].IsJSON || entries[0].Service != "api-1" || entries[0].Message != "colored ok" {
			t.Errorf("entry 0 mismatch: isJSON=%v svc=%q msg=%q", entries[0].IsJSON, entries[0].Service, entries[0].Message)
		}
		if !entries[1].IsJSON || entries[1].Level != parser.LevelError || entries[1].Message != "fake red error and osc52" {
			t.Errorf("entry 1 mismatch: isJSON=%v lvl=%v msg=%q", entries[1].IsJSON, entries[1].Level, entries[1].Message)
		}
		if entries[2].IsJSON || entries[2].Message != "plain line with clear screen and osc title" {
			t.Errorf("entry 2 mismatch: isJSON=%v msg=%q", entries[2].IsJSON, entries[2].Message)
		}
		if entries[3].IsJSON || entries[3].Message != "hyperlink click here and bell and bs and cr" {
			t.Errorf("entry 3 mismatch: isJSON=%v msg=%q", entries[3].IsJSON, entries[3].Message)
		}
		if !entries[4].IsJSON || entries[4].Level != parser.LevelWarn || entries[4].Message != "clean line after ansi" {
			t.Errorf("entry 4 mismatch: %+v", entries[4])
		}
	})

	t.Run("spans.jsonl", func(t *testing.T) {
		entries := parseFixture(t, "spans.jsonl")
		if len(entries) != 11 {
			t.Fatalf("len = %d, want 11", len(entries))
		}
		for _, e := range entries {
			assertEntrySanitized(t, e)
			if !e.IsJSON || !e.HasTime || e.TraceID == "" || e.SpanID == "" {
				t.Errorf("unexpected span entry: %+v", e)
			}
		}
		// Root span has explicit start_time and duration_ms.
		root := entries[0]
		if !root.HasStartTime || !root.StartTime.Equal(mustRFC3339(t, "2026-12-23T10:00:20.000Z")) {
			t.Errorf("root StartTime = %v (has=%v)", root.StartTime, root.HasStartTime)
		}
		if !root.HasDuration || root.Duration != 620*time.Millisecond || root.ParentSpanID != "" {
			t.Errorf("root mismatch: dur=%v has=%v parent=%q", root.Duration, root.HasDuration, root.ParentSpanID)
		}
		// Auth child uses camelCase traceId/spanId/parentSpanId and latency_ms.
		auth := entries[1]
		if auth.TraceID != root.TraceID || auth.SpanID != "sp-auth" || auth.ParentSpanID != "sp-root" || auth.Duration != 35*time.Millisecond {
			t.Errorf("auth mismatch: %+v", auth)
		}
		// Point marker (entry 5) has no duration.
		if entries[5].HasDuration {
			t.Errorf("point marker should have HasDuration=false, got %v", entries[5].Duration)
		}
	})
}

func mergeFixtures(t *testing.T, names ...string) []parser.Entry {
	t.Helper()
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = filepath.Join("..", "..", "testdata", name)
	}
	merger, err := ingest.OpenFiles(paths, parser.ParseRecordWithTime)
	if err != nil {
		t.Fatalf("OpenFiles(%v): %v", names, err)
	}
	defer func() {
		if cerr := merger.Close(); cerr != nil {
			t.Errorf("Close(%v): %v", names, cerr)
		}
	}()

	var out []parser.Entry
	for {
		e, err := merger.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Next(%v): %v", names, err)
		}
		out = append(out, e)
	}
	return out
}

func TestMultiFileFixtureMerge(t *testing.T) {
	t.Run("overlapping pino and logrus merge chronologically regardless of argument order", func(t *testing.T) {
		// logrus starts at 10:00:04.000Z, while pino spans 10:00:03.010Z..10:00:04.010Z.
		// Passing logrus first exercises true interleaving across Unix ms and RFC 3339.
		merged := mergeFixtures(t, "logrus.jsonl", "pino.jsonl")
		if len(merged) != 11 {
			t.Fatalf("len = %d, want 11", len(merged))
		}
		for i, e := range merged {
			assertEntrySanitized(t, e)
			if !e.HasTime {
				t.Fatalf("entry %d missing time", i)
			}
			if i > 0 && e.Time.Before(merged[i-1].Time) {
				t.Errorf("entry %d time %v < prev %v", i, e.Time, merged[i-1].Time)
			}
		}
		// Entries 0..4: pino (10:00:03.010..03.995)
		// Entry 5: logrus (10:00:04.000)
		// Entry 6: pino (10:00:04.010)
		// Entries 7..10: logrus (10:00:04.210..05.000)
		wantServices := []string{
			"checkout-bff", "checkout-bff", "checkout-bff", "checkout-bff", "checkout-bff",
			"inventory",
			"checkout-bff",
			"inventory", "inventory", "inventory", "inventory",
		}
		for i, wantSvc := range wantServices {
			if merged[i].Service != wantSvc {
				t.Errorf("entry %d Service = %q, want %q (time=%v)", i, merged[i].Service, wantSvc, merged[i].Time)
			}
		}
	})

	t.Run("mixed timestamped, fallback, malformed, and untimestamped fixtures", func(t *testing.T) {
		// Pass in reverse chronological order with an all-untimestamped file mixed in.
		merged := mergeFixtures(t, "malformed.log", "k8s-mixed.log", "nginx-raw.log", "docker-compose.log")
		wantTotal := 9 + 5 + 5 + 5
		if len(merged) != wantTotal {
			t.Fatalf("len = %d, want %d", len(merged), wantTotal)
		}

		// First 5 entries must be nginx-raw.log (leading untimestamped entries sort first).
		for i := 0; i < 5; i++ {
			if filepath.Base(merged[i].Source) != "nginx-raw.log" || merged[i].HasTime {
				t.Errorf("entry %d = (%s, hasTime=%v), want nginx-raw.log untimestamped", i, filepath.Base(merged[i].Source), merged[i].HasTime)
			}
		}

		// Remaining 19 entries must be chronologically non-decreasing across
		// timestamped entries, with untimestamped entries anchored after their
		// predecessor from the same file.
		var lastTS time.Time
		hasLast := false
		for i := 5; i < len(merged); i++ {
			e := merged[i]
			assertEntrySanitized(t, e)
			if !e.HasTime {
				if merged[i-1].Source != e.Source {
					t.Errorf("entry %d (%s) untimestamped did not stay after same file (prev=%s)",
						i, filepath.Base(e.Source), filepath.Base(merged[i-1].Source))
				}
				continue
			}
			if hasLast && e.Time.Before(lastTS) {
				t.Errorf("entry %d time %v < prev %v", i, e.Time, lastTS)
			}
			lastTS = e.Time
			hasLast = true
		}
	})

	t.Run("all 15 fixtures merge with zero lost entries and preserved per-file order", func(t *testing.T) {
		all := []string{
			"spans.jsonl",
			"ansi.log",
			"over64k.jsonl",
			"malformed.log",
			"nginx-raw.log",
			"python-traceback.log",
			"go-panic.log",
			"k8s-mixed.log",
			"docker-compose.log",
			"bunyan.jsonl",
			"logrus.jsonl",
			"pino.jsonl",
			"zerolog.jsonl",
			"zap.jsonl",
			"slog.jsonl",
		}

		// Build expected per-fixture counts and sequences individually.
		expectedByBase := make(map[string][]parser.Entry, len(all))
		wantTotal := 0
		for _, name := range all {
			entries := parseFixture(t, name)
			expectedByBase[name] = entries
			wantTotal += len(entries)
		}

		merged := mergeFixtures(t, all...)
		if len(merged) != wantTotal {
			t.Fatalf("merged len = %d, want %d", len(merged), wantTotal)
		}

		seenIdx := make(map[string]int, len(all))
		for i, e := range merged {
			assertEntrySanitized(t, e)
			base := filepath.Base(e.Source)
			idx := seenIdx[base]
			expected := expectedByBase[base]
			if idx >= len(expected) {
				t.Fatalf("entry %d: extra entry for %s", i, base)
			}
			want := expected[idx]
			if e.Raw != want.Raw || e.LineNum != want.LineNum || e.Message != want.Message || e.HasTime != want.HasTime {
				t.Errorf("entry %d (%s[%d]) mismatch: got (line=%d, msg=%q), want (line=%d, msg=%q)",
					i, base, idx, e.LineNum, e.Message, want.LineNum, want.Message)
			}
			if !e.HasTime && idx > 0 {
				if filepath.Base(merged[i-1].Source) != base {
					t.Errorf("entry %d (%s[%d]) untimestamped did not stay after previous entry of same file", i, base, idx)
				}
			}
			seenIdx[base] = idx + 1
		}

		for name, expected := range expectedByBase {
			if seenIdx[name] != len(expected) {
				t.Errorf("fixture %s emitted %d entries, want %d", name, seenIdx[name], len(expected))
			}
		}
	})
}

func assertValidLevel(t *testing.T, lvl parser.Level) {
	t.Helper()
	switch lvl {
	case parser.LevelUnknown, parser.LevelDebug, parser.LevelInfo, parser.LevelWarn, parser.LevelError:
	default:
		t.Fatalf("unexpected Level value %d", lvl)
	}
}

func TestKlogSeverityNormalization(t *testing.T) {
	cases := []struct {
		name     string
		line     string
		wantLvl  parser.Level
		wantMsg  string
		wantJSON bool
	}{
		{
			name:    "I maps to INFO",
			line:    "2026-12-23T10:00:07.290Z I1223 10:00:07.290000 1 leaderelection.go:258] renewed lease",
			wantLvl: parser.LevelInfo,
			wantMsg: "renewed lease",
		},
		{
			name:    "W maps to WARN",
			line:    "2026-12-23T10:00:07.290Z W1223 10:00:07.290000 1 controller.go:42] retrying",
			wantLvl: parser.LevelWarn,
			wantMsg: "retrying",
		},
		{
			name:    "E maps to ERROR",
			line:    "E1223 10:00:07.290000 1 reflector.go:147] watch failed",
			wantLvl: parser.LevelError,
			wantMsg: "watch failed",
		},
		{
			name:    "F maps to ERROR",
			line:    "F1223 10:00:07.290000 1 server.go:99] fatal error",
			wantLvl: parser.LevelError,
			wantMsg: "fatal error",
		},
		{
			name:    "header-only klog line preserves level and empty message",
			line:    "2026-12-23T10:00:07.290Z W1223 10:00:07.290000 1 server.go:99]",
			wantLvl: parser.LevelWarn,
			wantMsg: "",
		},
		{
			name:     "JSON payload without level uses klog fallback",
			line:     `2026-12-23T10:00:07.290Z E1223 10:00:07.290000 1 server.go:99] {"msg":"json body"}`,
			wantLvl:  parser.LevelError,
			wantMsg:  "json body",
			wantJSON: true,
		},
		{
			name:     "JSON payload level overrides klog fallback",
			line:     `2026-12-23T10:00:07.290Z I1223 10:00:07.290000 1 server.go:99] {"level":"warn","msg":"override"}`,
			wantLvl:  parser.LevelWarn,
			wantMsg:  "override",
			wantJSON: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := parser.ParseLine(ingest.Line{
				Text:    ingest.StripLineControl(tc.line),
				Raw:     tc.line,
				LineNum: 1,
			})
			assertEntrySanitized(t, e)
			assertValidLevel(t, e.Level)
			if e.Level != tc.wantLvl || e.Message != tc.wantMsg || e.IsJSON != tc.wantJSON {
				t.Errorf("ParseLine(%q) = (level=%v, msg=%q, isJSON=%v), want (%v, %q, %v)",
					tc.line, e.Level, e.Message, e.IsJSON, tc.wantLvl, tc.wantMsg, tc.wantJSON)
			}
		})
	}
}

func TestKlogMultilineStackSanitization(t *testing.T) {
	t.Run("ingest to parser keeps klog continuation Stack sanitized and Raw untrusted", func(t *testing.T) {
		rawLines := []string{
			"2026-12-23T10:00:07.290Z W1223 10:00:07.290000 1 controller.go:42] \x1b[33msync warning\x1b[0m",
			"  \x1b[31mpod=api-1\x1b[0m\x07",
			"  detail=\\\\u001b[32mkeep\\\\u001b[0m \\u001b[34mstrip\\u001b[0m",
		}
		input := strings.Join(rawLines, "\n") + "\n"

		rr := ingest.NewRecordReader(strings.NewReader(input))
		rec, err := rr.Next()
		if err != nil {
			t.Fatalf("Next() err = %v", err)
		}
		if _, err := rr.Next(); !errors.Is(err, io.EOF) {
			t.Fatalf("second Next() err = %v, want io.EOF", err)
		}

		e := parser.ParseRecord(rec)
		assertEntrySanitized(t, e)

		if e.IsJSON {
			t.Errorf("IsJSON = true, want false")
		}
		if e.Level != parser.LevelWarn {
			t.Errorf("Level = %v, want WARN", e.Level)
		}
		if !e.HasTime || !e.Time.Equal(mustRFC3339(t, "2026-12-23T10:00:07.290Z")) {
			t.Errorf("Time = (%v, %v), want 2026-12-23T10:00:07.290Z", e.Time, e.HasTime)
		}
		if e.Message != "sync warning" {
			t.Errorf("Message = %q, want %q", e.Message, "sync warning")
		}
		wantStack := "  pod=api-1\n  detail=\\\\u001b[32mkeep\\\\u001b[0m strip"
		if e.Stack != wantStack {
			t.Errorf("Stack:\n got: %q\nwant: %q", e.Stack, wantStack)
		}
		if strings.Contains(e.Stack, `\u001b[34m`) {
			t.Errorf("Stack retained JSON-escaped control sequence: %q", e.Stack)
		}
		if e.LineCount != 3 {
			t.Errorf("LineCount = %d, want 3", e.LineCount)
		}
		if e.Raw != strings.Join(rawLines, "\n") {
			t.Errorf("Raw did not preserve untrusted lines:\n got: %q\nwant: %q", e.Raw, strings.Join(rawLines, "\n"))
		}
	})

	t.Run("direct ParseRecord strips raw and JSON-escaped controls from Record.Stack", func(t *testing.T) {
		e := parser.ParseRecord(ingest.Record{
			Text:          "reconcile failed",
			Stack:         "  \x1b[31mraw\x1b[0m\n  \\\\u001b[32mescaped-backslash\n  \\u001b[33mjson-esc\\u001b[0m\\u0007",
			Raw:           "E1223 10:00:07.000000 1 c.go:1] reconcile failed\n  \x1b[31mraw\x1b[0m",
			LevelFallback: "ERROR",
			LineNum:       1,
			LineCount:     4,
		})
		assertEntrySanitized(t, e)
		wantStack := "  raw\n  \\\\u001b[32mescaped-backslash\n  json-esc"
		if e.Stack != wantStack {
			t.Errorf("Stack:\n got: %q\nwant: %q", e.Stack, wantStack)
		}
		if strings.Contains(e.Stack, `\u001b[33m`) || strings.Contains(e.Stack, `\u0007`) {
			t.Errorf("Stack retained JSON-escaped control sequence: %q", e.Stack)
		}
	})
}

func FuzzParseRecord(f *testing.F) {
	seeds := []string{
		`{"time":"2026-12-23T10:00:00Z","level":"info","service":"api","msg":"ok","trace_id":"t1","duration_ms":12}`,
		`{"level":30,"time":1798020003010,"pid":1,"hostname":"h","name":"svc","v":0,"msg":"bunyan"}`,
		`{"level":"error","ts":1798020001.105,"caller":"a.go:1","msg":"zap","duration":0.5}`,
		`{"msg":"\u001b[31mred\u001b[0m\b\f\r","nested":{"\u0007k":["\u009b2Jv"]}}`,
		`{"time":"2026-12-23T10:00:00Z"} trailing`,
		`[1,2,3]`,
		`null`,
		`"bare"`,
		`{}`,
		"\x1b[31mraw ansi\x1b[0m\x07\x08\r",
		"api-1 | 2026-12-23T10:00:00Z plain text",
		"2026-12-23T10:00:07.290112233Z I1223 10:00:07.290000       1 leaderelection.go:258] successfully renewed lease prod/payments",
		"W0105 09:12:33.123456 12345 controller.go:42] retrying reconcile",
		"E1223 10:00:08.000001 1 reflector.go:147]",
		"F1223 10:00:09.500000 102 server.go:99] {\"msg\":\"fatal\"}",
		`{"__REALTIME_TIMESTAMP":"1798020003010123","PRIORITY":"6","_SYSTEMD_UNIT":"sshd.service","SYSLOG_IDENTIFIER":"sshd","MESSAGE":"Accepted publickey for root"}`,
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, input string) {
		// Direct ParseRecord with untrusted text/stack/source/fallbacks.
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
		assertEntrySanitized(t, direct)
		assertValidLevel(t, direct.Level)

		// Full ingest -> parser pipeline.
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
			assertEntrySanitized(t, e)
			assertValidLevel(t, e.Level)
		}
	})
}

func TestEntryRawTimeField(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		wantHas bool
		wantKey string
		wantRaw string
		wantNum bool
		wantOK  bool
	}{
		{
			name:    "rfc3339 with offset",
			line:    `{"time":"2026-12-23T15:45:00.123+05:45","msg":"ok"}`,
			wantHas: true,
			wantKey: "time",
			wantRaw: "2026-12-23T15:45:00.123+05:45",
			wantNum: false,
			wantOK:  true,
		},
		{
			name:    "zap unix float seconds",
			line:    `{"ts":1798020001.105,"level":"info","msg":"zap"}`,
			wantHas: true,
			wantKey: "ts",
			wantRaw: "1798020001.105",
			wantNum: true,
			wantOK:  true,
		},
		{
			name:    "pino unix millis",
			line:    `{"time":1798020003010,"level":30,"msg":"pino"}`,
			wantHas: true,
			wantKey: "time",
			wantRaw: "1798020003010",
			wantNum: true,
			wantOK:  true,
		},
		{
			name:    "stringified unix timestamp",
			line:    `{"timestamp":"1798020003010","msg":"str-num"}`,
			wantHas: true,
			wantKey: "timestamp",
			wantRaw: "1798020003010",
			wantNum: true,
			wantOK:  true,
		},
		{
			name:    "skips invalid alias and picks next valid",
			line:    `{"time":"not-a-timestamp","@timestamp":"2026-12-23T10:00:07.175Z","msg":"fallback"}`,
			wantHas: true,
			wantKey: "@timestamp",
			wantRaw: "2026-12-23T10:00:07.175Z",
			wantNum: false,
			wantOK:  true,
		},
		{
			name:    "k8s prefix fallback without json time",
			line:    `2026-12-23T10:00:07.015432100Z {"level":"info","msg":"k8s"}`,
			wantHas: true,
			wantOK:  false,
		},
		{
			name:    "journald realtime microsecond timestamp",
			line:    `{"__REALTIME_TIMESTAMP":"1798020003010123","PRIORITY":"6","_SYSTEMD_UNIT":"sshd.service","MESSAGE":"Accepted publickey"}`,
			wantHas: true,
			wantKey: "__REALTIME_TIMESTAMP",
			wantRaw: "1798020003010123",
			wantNum: true,
			wantOK:  true,
		},
		{
			name:    "existing time alias wins over journald realtime timestamp",
			line:    `{"time":"2026-12-23T10:00:00Z","__REALTIME_TIMESTAMP":"1798020003010123","MESSAGE":"prefer time"}`,
			wantHas: true,
			wantKey: "time",
			wantRaw: "2026-12-23T10:00:00Z",
			wantNum: false,
			wantOK:  true,
		},
		{
			name:    "no timestamp at all",
			line:    `{"level":"info","msg":"no time"}`,
			wantHas: false,
			wantOK:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := parser.ParseLine(ingest.Line{Text: tc.line, Raw: tc.line, LineNum: 1})
			if e.HasTime != tc.wantHas {
				t.Fatalf("HasTime = %v, want %v", e.HasTime, tc.wantHas)
			}
			key, raw, isNum, ok := e.RawTimeField()
			if ok != tc.wantOK || key != tc.wantKey || raw != tc.wantRaw || isNum != tc.wantNum {
				t.Fatalf("RawTimeField() = (%q, %q, num=%v, ok=%v), want (%q, %q, num=%v, ok=%v)",
					key, raw, isNum, ok, tc.wantKey, tc.wantRaw, tc.wantNum, tc.wantOK)
			}
		})
	}
}

func TestIsBuiltinAliasKey(t *testing.T) {
	builtins := []string{
		"time", "ts", "timestamp", "@timestamp", "datetime", "__REALTIME_TIMESTAMP",
		"level", "lvl", "severity", "log.level", "PRIORITY",
		"msg", "message", "event", "log.msg", "MESSAGE",
		"service", "service.name", "app", "logger", "_SYSTEMD_UNIT", "SYSLOG_IDENTIFIER", "_COMM",
		"trace_id", "traceId", "request_id", "req_id", "reqId", "correlation_id", "x-request-id",
		"span_id", "spanId",
		"parent_span_id", "parentSpanId",
		"duration_ms", "latency_ms", "elapsed_ms",
		"duration", "elapsed", "latency",
	}
	for _, k := range builtins {
		if !parser.IsBuiltinAliasKey(k) {
			t.Errorf("IsBuiltinAliasKey(%q) = false, want true", k)
		}
	}

	custom := []string{
		"",
		"status",
		"http.status",
		"http.method",
		"service.version",
		"log.extra",
		"userId",
		"order_id",
		"TIME", // exact-case match only
	}
	for _, k := range custom {
		if parser.IsBuiltinAliasKey(k) {
			t.Errorf("IsBuiltinAliasKey(%q) = true, want false", k)
		}
	}
}

func TestJournaldNormalization(t *testing.T) {
	t.Run("realistic journalctl -o json entries", func(t *testing.T) {
		cases := []struct {
			name        string
			raw         string
			wantTime    time.Time
			wantLevel   parser.Level
			wantService string
			wantMsg     string
		}{
			{
				name: "INFO with _SYSTEMD_UNIT beating SYSLOG_IDENTIFIER and _COMM",
				raw: `{` +
					`"__CURSOR":"s=abc;i=1",` +
					`"__REALTIME_TIMESTAMP":"1798020003010123",` +
					`"__MONOTONIC_TIMESTAMP":"41234567",` +
					`"_HOSTNAME":"prod-web-01",` +
					`"_PID":"1240",` +
					`"_COMM":"sshd",` +
					`"SYSLOG_IDENTIFIER":"sshd-session",` +
					`"_SYSTEMD_UNIT":"sshd.service",` +
					`"PRIORITY":"6",` +
					`"MESSAGE":"Accepted publickey for deploy from 10.0.0.4 port 51234"` +
					`}`,
				wantTime:    time.UnixMicro(1798020003010123).UTC(),
				wantLevel:   parser.LevelInfo,
				wantService: "sshd.service",
				wantMsg:     "Accepted publickey for deploy from 10.0.0.4 port 51234",
			},
			{
				name: "WARN falling back to SYSLOG_IDENTIFIER over _COMM",
				raw: `{` +
					`"__REALTIME_TIMESTAMP":"1798020004500987",` +
					`"_COMM":"kernel",` +
					`"SYSLOG_IDENTIFIER":"systemd-oomd",` +
					`"PRIORITY":"4",` +
					`"MESSAGE":"Memory pressure above threshold on /user.slice"` +
					`}`,
				wantTime:    time.UnixMicro(1798020004500987).UTC(),
				wantLevel:   parser.LevelWarn,
				wantService: "systemd-oomd",
				wantMsg:     "Memory pressure above threshold on /user.slice",
			},
			{
				name: "ERROR falling back to _COMM when unit and syslog identifier absent",
				raw: `{` +
					`"__REALTIME_TIMESTAMP":"1798020005000001",` +
					`"_COMM":"postgres",` +
					`"PRIORITY":"3",` +
					`"MESSAGE":"FATAL: remaining connection slots are reserved"` +
					`}`,
				wantTime:    time.UnixMicro(1798020005000001).UTC(),
				wantLevel:   parser.LevelError,
				wantService: "postgres",
				wantMsg:     "FATAL: remaining connection slots are reserved",
			},
			{
				name: "DEBUG with empty _SYSTEMD_UNIT skips to SYSLOG_IDENTIFIER",
				raw: `{` +
					`"__REALTIME_TIMESTAMP":"1798020006000456",` +
					`"_SYSTEMD_UNIT":"   ",` +
					`"SYSLOG_IDENTIFIER":"dbus-daemon",` +
					`"_COMM":"dbus",` +
					`"PRIORITY":"7",` +
					`"MESSAGE":"Reloaded configuration"` +
					`}`,
				wantTime:    time.UnixMicro(1798020006000456).UTC(),
				wantLevel:   parser.LevelDebug,
				wantService: "dbus-daemon",
				wantMsg:     "Reloaded configuration",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				e := parser.ParseLine(ingest.Line{
					Text:    ingest.StripLineControl(tc.raw),
					Raw:     tc.raw,
					LineNum: 1,
				})
				assertEntrySanitized(t, e)
				if !e.IsJSON {
					t.Fatal("expected IsJSON = true")
				}
				if !e.HasTime || !e.Time.Equal(tc.wantTime) {
					t.Errorf("Time = %v (has=%v), want %v", e.Time, e.HasTime, tc.wantTime)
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
			})
		}
	})

	t.Run("syslog PRIORITY mapping isolated from pino and Bunyan levels", func(t *testing.T) {
		cases := []struct {
			raw  string
			want parser.Level
		}{
			{`{"PRIORITY":"0"}`, parser.LevelError},
			{`{"PRIORITY":"1"}`, parser.LevelError},
			{`{"PRIORITY":"2"}`, parser.LevelError},
			{`{"PRIORITY":"3"}`, parser.LevelError},
			{`{"PRIORITY":"4"}`, parser.LevelWarn},
			{`{"PRIORITY":"5"}`, parser.LevelInfo},
			{`{"PRIORITY":"6"}`, parser.LevelInfo},
			{`{"PRIORITY":"7"}`, parser.LevelDebug},
			{`{"PRIORITY":" 4 "}`, parser.LevelWarn},
			{`{"PRIORITY":0}`, parser.LevelError},
			{`{"PRIORITY":3}`, parser.LevelError},
			{`{"PRIORITY":4}`, parser.LevelWarn},
			{`{"PRIORITY":6}`, parser.LevelInfo},
			{`{"PRIORITY":7}`, parser.LevelDebug},
			// Non-syslog values on PRIORITY must not match pino/Bunyan or string levels.
			{`{"PRIORITY":"10"}`, parser.LevelUnknown},
			{`{"PRIORITY":"20"}`, parser.LevelUnknown},
			{`{"PRIORITY":"30"}`, parser.LevelUnknown},
			{`{"PRIORITY":"40"}`, parser.LevelUnknown},
			{`{"PRIORITY":"50"}`, parser.LevelUnknown},
			{`{"PRIORITY":"60"}`, parser.LevelUnknown},
			{`{"PRIORITY":30}`, parser.LevelUnknown},
			{`{"PRIORITY":"8"}`, parser.LevelUnknown},
			{`{"PRIORITY":"-1"}`, parser.LevelUnknown},
			{`{"PRIORITY":"06"}`, parser.LevelUnknown},
			{`{"PRIORITY":"info"}`, parser.LevelUnknown},
			{`{"PRIORITY":""}`, parser.LevelUnknown},
			{`{"PRIORITY":6.5}`, parser.LevelUnknown},
			// Syslog priority numbers on standard "level" must not match syslog mapping.
			{`{"level":"0"}`, parser.LevelUnknown},
			{`{"level":"3"}`, parser.LevelUnknown},
			{`{"level":"6"}`, parser.LevelUnknown},
			{`{"level":"7"}`, parser.LevelUnknown},
			{`{"level":3}`, parser.LevelUnknown},
			{`{"level":6}`, parser.LevelUnknown},
		}
		for _, tc := range cases {
			e := parser.ParseRecord(ingest.Record{Text: tc.raw, Raw: tc.raw})
			if e.Level != tc.want {
				t.Errorf("%s: Level = %v, want %v", tc.raw, e.Level, tc.want)
			}
		}
	})

	t.Run("ANSI and control escapes in MESSAGE and service fields are stripped", func(t *testing.T) {
		raw := `{"__REALTIME_TIMESTAMP":"1798020003010123","PRIORITY":"3","_SYSTEMD_UNIT":"app\u001b[31m.service\u001b[0m","MESSAGE":"boom\b\f\r\u001b[31m red \u001b]52;c;abc\u0007end"}`
		e := parser.ParseRecord(ingest.Record{Text: raw, Raw: raw, LineNum: 1, LineCount: 1})
		assertEntrySanitized(t, e)
		if !e.IsJSON {
			t.Fatal("expected IsJSON = true")
		}
		if e.Service != "app.service" {
			t.Errorf("Service = %q, want %q", e.Service, "app.service")
		}
		if e.Message != "boom red end" {
			t.Errorf("Message = %q, want %q", e.Message, "boom red end")
		}
		if e.Level != parser.LevelError {
			t.Errorf("Level = %v, want ERROR", e.Level)
		}
		if e.Raw != raw {
			t.Errorf("Raw was modified: got %q", e.Raw)
		}
	})

	t.Run("existing aliases retain precedence over journald aliases", func(t *testing.T) {
		raw := `{
			"datetime":"2026-12-23T10:00:01Z",
			"__REALTIME_TIMESTAMP":"1798020003010123",
			"log.level":"warn",
			"PRIORITY":"3",
			"log.msg":"canonical msg",
			"MESSAGE":"journald msg",
			"logger":"canonical-svc",
			"_SYSTEMD_UNIT":"journald.service",
			"SYSLOG_IDENTIFIER":"journald-ident",
			"_COMM":"journald-comm"
		}`
		e := parser.ParseRecord(ingest.Record{Text: raw, Raw: raw, LineNum: 1, LineCount: 1})
		if !e.HasTime || !e.Time.Equal(mustRFC3339(t, "2026-12-23T10:00:01Z")) {
			t.Errorf("Time = %v (has=%v), want 2026-12-23T10:00:01Z", e.Time, e.HasTime)
		}
		if e.Level != parser.LevelWarn {
			t.Errorf("Level = %v, want WARN", e.Level)
		}
		if e.Message != "canonical msg" {
			t.Errorf("Message = %q, want %q", e.Message, "canonical msg")
		}
		if e.Service != "canonical-svc" {
			t.Errorf("Service = %q, want %q", e.Service, "canonical-svc")
		}

		// Also verify pino numeric level beats PRIORITY.
		pinoRaw := `{"time":1798020003010,"__REALTIME_TIMESTAMP":"1798020009999999","level":30,"PRIORITY":"3","msg":"pino msg","MESSAGE":"journald msg","service":"pino-svc","_SYSTEMD_UNIT":"unit.service"}`
		pe := parser.ParseRecord(ingest.Record{Text: pinoRaw, Raw: pinoRaw})
		if !pe.HasTime || !pe.Time.Equal(time.UnixMilli(1798020003010).UTC()) {
			t.Errorf("pino Time = %v (has=%v), want 1798020003010ms", pe.Time, pe.HasTime)
		}
		if pe.Level != parser.LevelInfo {
			t.Errorf("pino Level = %v, want INFO", pe.Level)
		}
		if pe.Message != "pino msg" {
			t.Errorf("pino Message = %q, want %q", pe.Message, "pino msg")
		}
		if pe.Service != "pino-svc" {
			t.Errorf("pino Service = %q, want %q", pe.Service, "pino-svc")
		}
	})

	t.Run("journalctl -o cat plain text remains raw fallback", func(t *testing.T) {
		raw := "Started OpenSSH Daemon."
		e := parser.ParseLine(ingest.Line{Text: raw, Raw: raw, LineNum: 1})
		assertEntrySanitized(t, e)
		if e.IsJSON || e.Fields != nil || e.Message != raw || e.HasTime || e.Level != parser.LevelUnknown || e.Service != "" {
			t.Errorf("unexpected raw -o cat entry: %+v", e)
		}
	})
}
