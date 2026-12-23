package ingest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readAllRecords(t *testing.T, rr *RecordReader) []Record {
	t.Helper()
	var recs []Record
	for {
		rec, err := rr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("unexpected error on record %d: %v", len(recs)+1, err)
		}
		recs = append(recs, rec)
	}
	return recs
}

func openFixture(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "testdata", name))
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	t.Cleanup(func() {
		if cerr := f.Close(); cerr != nil {
			t.Errorf("close %s: %v", name, cerr)
		}
	})
	return f
}

func TestStripPrefix(t *testing.T) {
	t.Run("docker compose prefix keeps container name verbatim", func(t *testing.T) {
		cases := []struct {
			name        string
			input       string
			wantService string
			wantBody    string
		}{
			{
				name:        "padded replica name with JSON",
				input:       `api-1       | {"msg":"ok"}`,
				wantService: "api-1",
				wantBody:    `{"msg":"ok"}`,
			},
			{
				name:        "single space padding with replica suffix preserved",
				input:       `worker-2 | plain line`,
				wantService: "worker-2",
				wantBody:    `plain line`,
			},
			{
				name:        "underscore and dot container name",
				input:       `proj_auth.1  | hello`,
				wantService: "proj_auth.1",
				wantBody:    "hello",
			},
			{
				name:        "preserves payload indentation after single separator space",
				input:       `worker-1  |   File "/app/tasks.py", line 10`,
				wantService: "worker-1",
				wantBody:    `  File "/app/tasks.py", line 10`,
			},
			{
				name:        "empty payload after pipe and space",
				input:       `api-1  | `,
				wantService: "api-1",
				wantBody:    "",
			},
			{
				name:        "empty payload immediately after pipe",
				input:       `api-1  |`,
				wantService: "api-1",
				wantBody:    "",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := StripPrefix(tc.input)
				if got.Service != tc.wantService {
					t.Errorf("Service = %q, want %q", got.Service, tc.wantService)
				}
				if got.Body != tc.wantBody {
					t.Errorf("Body = %q, want %q", got.Body, tc.wantBody)
				}
				if got.HasTime || !got.Time.IsZero() {
					t.Errorf("unexpected time fallback: %v (HasTime=%v)", got.Time, got.HasTime)
				}
			})
		}
	})

	t.Run("kubernetes timestamps parsed and stripped", func(t *testing.T) {
		cases := []struct {
			name     string
			input    string
			wantTime string
			wantBody string
		}{
			{
				name:     "UTC nanoseconds with JSON",
				input:    `2026-12-23T10:00:07.015432100Z {"msg":"hi"}`,
				wantTime: "2026-12-23T10:00:07.0154321Z",
				wantBody: `{"msg":"hi"}`,
			},
			{
				name:     "UTC whole seconds",
				input:    `2026-12-23T10:00:07Z plain message`,
				wantTime: "2026-12-23T10:00:07Z",
				wantBody: "plain message",
			},
			{
				name:     "numeric timezone offset preserves indentation",
				input:    `2026-12-23T15:45:07.500+05:45   File "/app/a.py", line 1`,
				wantTime: "2026-12-23T15:45:07.5+05:45",
				wantBody: `  File "/app/a.py", line 1`,
			},
			{
				name:     "timestamp alone with empty body",
				input:    `2026-12-23T10:00:07Z`,
				wantTime: "2026-12-23T10:00:07Z",
				wantBody: "",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := StripPrefix(tc.input)
				if got.Service != "" {
					t.Errorf("Service = %q, want empty", got.Service)
				}
				if !got.HasTime {
					t.Fatalf("HasTime = false, want true")
				}
				wantTS, err := time.Parse(time.RFC3339Nano, tc.wantTime)
				if err != nil {
					t.Fatalf("bad wantTime: %v", err)
				}
				if !got.Time.Equal(wantTS) {
					t.Errorf("Time = %v, want %v", got.Time, wantTS)
				}
				if got.Body != tc.wantBody {
					t.Errorf("Body = %q, want %q", got.Body, tc.wantBody)
				}
			})
		}
	})

	t.Run("compose prefix combined with timestamp (docker compose logs -t)", func(t *testing.T) {
		input := `api-1  | 2026-12-23T10:00:06.100000000Z {"msg":"combined"}`
		got := StripPrefix(input)
		wantTS := time.Date(2026, 12, 23, 10, 0, 6, 100_000_000, time.UTC)
		if got.Service != "api-1" {
			t.Errorf("Service = %q, want %q", got.Service, "api-1")
		}
		if !got.HasTime || !got.Time.Equal(wantTS) {
			t.Errorf("Time = (%v, %v), want (%v, true)", got.Time, got.HasTime, wantTS)
		}
		if got.Body != `{"msg":"combined"}` {
			t.Errorf("Body = %q", got.Body)
		}
	})

	t.Run("klog severity prefixes", func(t *testing.T) {
		cases := []struct {
			name        string
			in          string
			wantSvc     string
			wantHasTime bool
			wantLevel   string
			wantBody    string
		}{
			{
				name:        "k8s timestamp + I klog",
				in:          "2026-12-23T10:00:07.290112233Z I1223 10:00:07.290000       1 leaderelection.go:258] successfully renewed lease prod/payments",
				wantHasTime: true,
				wantLevel:   "INFO",
				wantBody:    "successfully renewed lease prod/payments",
			},
			{
				name:      "standalone W klog",
				in:        "W0105 09:12:33.123456 12345 controller.go:42] retrying reconcile",
				wantLevel: "WARN",
				wantBody:  "retrying reconcile",
			},
			{
				name:      "standalone E klog",
				in:        "E1223 10:00:08.000001       1 pkg/reflector.go:147] watch failed",
				wantLevel: "ERROR",
				wantBody:  "watch failed",
			},
			{
				name:      "standalone F klog maps to ERROR",
				in:        "F1223 10:00:09.500000     102 server.go:99] fatal bind error",
				wantLevel: "ERROR",
				wantBody:  "fatal bind error",
			},
			{
				name:        "compose + k8s timestamp + klog",
				in:          "kube-1 | 2026-12-23T10:00:07.290Z W1223 10:00:07.290000 1 main.go:10]   indented msg",
				wantSvc:     "kube-1",
				wantHasTime: true,
				wantLevel:   "WARN",
				wantBody:    "  indented msg",
			},
			{
				name:      "header-only klog without trailing space",
				in:        "I1223 10:00:07.290000       1 leaderelection.go:258]",
				wantLevel: "INFO",
				wantBody:  "",
			},
			{
				name:        "k8s timestamp + header-only klog with trailing space",
				in:          "2026-12-23T10:00:07.290Z E1223 10:00:07.290000 1 leaderelection.go:258] ",
				wantHasTime: true,
				wantLevel:   "ERROR",
				wantBody:    "",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := StripPrefix(tc.in)
				if got.Service != tc.wantSvc || got.HasTime != tc.wantHasTime || got.Level != tc.wantLevel || got.Body != tc.wantBody {
					t.Errorf("StripPrefix(%q) = %+v, want svc=%q hasTime=%v level=%q body=%q",
						tc.in, got, tc.wantSvc, tc.wantHasTime, tc.wantLevel, tc.wantBody)
				}
			})
		}
	})

	t.Run("non-matching prefixes stay untouched", func(t *testing.T) {
		inputs := []string{
			`{"time":"2026-12-23T10:00:00Z","msg":"json"}`,
			`  indented | not a compose prefix`,
			`api-1| no space before pipe`,
			`api-1 |no space after pipe`,
			`2026-12-23 10:00:06.210 UTC [51] LOG: postgres line`,
			`2026-99-99T10:00:07Z invalid date`,
			`10.0.0.14 - - [23/Dec/2026:10:00:10 +0000] "GET /healthz HTTP/1.1" 200 2`,
			`D1223 10:00:07.290000       1 leaderelection.go:258] unsupported severity D`,
			`I1323 10:00:07.290000       1 leaderelection.go:258] invalid month 13`,
			`I1223 25:00:07.290000       1 leaderelection.go:258] invalid hour 25`,
			`I1223 10:00:07.290000       1 leaderelection.go:abc] non-numeric line`,
			`I1223 10:00:07.290000       1 leaderelection.go:258]no-space-after-bracket`,
			`I1223 10:00:07.290000       1 leaderelection.go] missing line number`,
			``,
		}
		for _, in := range inputs {
			got := StripPrefix(in)
			if got.Service != "" || got.HasTime || got.Level != "" || got.Body != in {
				t.Errorf("StripPrefix(%q) = %+v, want untouched", in, got)
			}
		}
	})

	t.Run("header-only klog line is kept by grouper and not skipped as blank", func(t *testing.T) {
		input := strings.Join([]string{
			"2026-12-23T10:00:07.000Z I1223 10:00:07.000000       1 leaderelection.go:258]",
			"2026-12-23T10:00:08.000Z W1223 10:00:08.000000       1 leaderelection.go:259] ",
			"",
			"2026-12-23T10:00:09.000Z E1223 10:00:09.000000       1 leaderelection.go:260] after blank",
		}, "\n") + "\n"

		recs := readAllRecords(t, NewRecordReader(strings.NewReader(input)))
		if len(recs) != 3 {
			t.Fatalf("got %d records, want 3: %+v", len(recs), recs)
		}
		if recs[0].LevelFallback != "INFO" || recs[0].Text != "" || !recs[0].HasTimeFallback || recs[0].LineNum != 1 {
			t.Errorf("rec 0 = %+v, want INFO empty text with time", recs[0])
		}
		if recs[1].LevelFallback != "WARN" || recs[1].Text != "" || !recs[1].HasTimeFallback || recs[1].LineNum != 2 {
			t.Errorf("rec 1 = %+v, want WARN empty text with time", recs[1])
		}
		if recs[2].LevelFallback != "ERROR" || recs[2].Text != "after blank" || recs[2].LineNum != 4 {
			t.Errorf("rec 2 = %+v, want ERROR 'after blank' line 4", recs[2])
		}
	})

	t.Run("klog header flushes active stack trace and does not attach", func(t *testing.T) {
		input := strings.Join([]string{
			"2026-12-23T10:00:07.000Z E1223 10:00:07.000000 1 handler.go:12] request failed",
			"2026-12-23T10:00:07.001Z Traceback (most recent call last):",
			"2026-12-23T10:00:07.001Z   File \"app.py\", line 1",
			"2026-12-23T10:00:07.001Z ValueError: bad",
			"2026-12-23T10:00:07.002Z I1223 10:00:07.002000 1 handler.go:20]   indented next entry",
		}, "\n") + "\n"

		recs := readAllRecords(t, NewRecordReader(strings.NewReader(input)))
		if len(recs) != 2 {
			t.Fatalf("got %d records, want 2: %+v", len(recs), recs)
		}
		if recs[0].LevelFallback != "ERROR" || recs[0].Text != "request failed" || recs[0].LineCount != 4 {
			t.Errorf("rec 0 = %+v, want ERROR with 4-line traceback", recs[0])
		}
		if recs[1].LevelFallback != "INFO" || recs[1].Text != "  indented next entry" || recs[1].LineCount != 1 {
			t.Errorf("rec 1 = %+v, want separate INFO entry", recs[1])
		}
	})
}

func TestGrouperGoPanicEdgeCases(t *testing.T) {
	t.Run("orphan go panic keeps LineNum of first line and LineCount of grouped lines", func(t *testing.T) {
		input := strings.Join([]string{
			"panic: runtime error: index out of range",
			"",
			"goroutine 1 [running]:",
			"main.run()",
			"\t/app/main.go:42 +0x1a",
			`{"msg":"after orphan"}`,
		}, "\n") + "\n"

		recs := readAllRecords(t, NewRecordReader(strings.NewReader(input)))
		if len(recs) != 2 {
			t.Fatalf("got %d records, want 2: %+v", len(recs), recs)
		}

		orphan := recs[0]
		if orphan.LineNum != 1 {
			t.Errorf("orphan LineNum = %d, want 1", orphan.LineNum)
		}
		if orphan.LineCount != 5 {
			t.Errorf("orphan LineCount = %d, want 5", orphan.LineCount)
		}
		if orphan.Text != "panic: runtime error: index out of range" {
			t.Errorf("orphan Text = %q", orphan.Text)
		}
		wantStack := strings.Join([]string{
			"goroutine 1 [running]:",
			"main.run()",
			"\t/app/main.go:42 +0x1a",
		}, "\n")
		wantRaw := strings.Join([]string{
			"panic: runtime error: index out of range",
			"",
			"goroutine 1 [running]:",
			"main.run()",
			"\t/app/main.go:42 +0x1a",
		}, "\n")
		if orphan.Stack != wantStack {
			t.Errorf("orphan Stack:\n got: %q\nwant: %q", orphan.Stack, wantStack)
		}
		if orphan.Raw != wantRaw {
			t.Errorf("orphan Raw mismatch:\n got: %q\nwant: %q", orphan.Raw, wantRaw)
		}

		if recs[1].LineNum != 6 || recs[1].LineCount != 1 || recs[1].Text != `{"msg":"after orphan"}` || recs[1].Stack != "" {
			t.Errorf("record 2 = %+v", recs[1])
		}
	})

	t.Run("goroutine dump without panic header attaches to parent and handles multiple goroutines", func(t *testing.T) {
		input := strings.Join([]string{
			`{"level":"error","msg":"http: panic serving 127.0.0.1: boom"}`,
			"goroutine 12 [running]:",
			"net/http.(*conn).serve.func1()",
			"\t/usr/local/go/src/net/http/server.go:1947 +0xb0",
			"...additional frames elided...",
			"",
			"goroutine 1 [IO wait]:",
			"internal/poll.runtime_pollWait(0x7f, 0x72)",
			"\t/usr/local/go/src/runtime/netpoll.go:351 +0x85",
			"server restarted (port 8080)",
		}, "\n") + "\n"

		recs := readAllRecords(t, NewRecordReader(strings.NewReader(input)))
		if len(recs) != 2 {
			t.Fatalf("got %d records, want 2: %+v", len(recs), recs)
		}
		if recs[0].LineNum != 1 || recs[0].LineCount != 9 {
			t.Errorf("record 1 LineNum=%d LineCount=%d, want 1, 9", recs[0].LineNum, recs[0].LineCount)
		}
		if !strings.Contains(recs[0].Stack, "goroutine 1 [IO wait]:") {
			t.Errorf("record 1 Stack missing second goroutine: %q", recs[0].Stack)
		}
		// Plain log line ending with ')' must NOT be treated as a Go stack frame.
		if recs[1].LineNum != 10 || recs[1].LineCount != 1 || recs[1].Text != "server restarted (port 8080)" {
			t.Errorf("record 2 = %+v", recs[1])
		}
	})

	t.Run("fatal error with runtime stack and trailing blank line", func(t *testing.T) {
		input := strings.Join([]string{
			"fatal error: concurrent map writes",
			"",
			"runtime stack:",
			"runtime.throw({0x123, 0x15})",
			"\t/usr/local/go/src/runtime/panic.go:1067 +0x48",
			"",
			`{"msg":"next boot"}`,
		}, "\n") + "\n"

		recs := readAllRecords(t, NewRecordReader(strings.NewReader(input)))
		if len(recs) != 2 {
			t.Fatalf("got %d records, want 2: %+v", len(recs), recs)
		}
		// Trailing blank line (line 6) is discarded rather than attached to stack.
		if recs[0].LineNum != 1 || recs[0].LineCount != 5 {
			t.Errorf("record 1 LineNum=%d LineCount=%d, want 1, 5", recs[0].LineNum, recs[0].LineCount)
		}
		wantStack := strings.Join([]string{
			"runtime stack:",
			"runtime.throw({0x123, 0x15})",
			"\t/usr/local/go/src/runtime/panic.go:1067 +0x48",
		}, "\n")
		if recs[0].Stack != wantStack {
			t.Errorf("record 1 Stack:\n got: %q\nwant: %q", recs[0].Stack, wantStack)
		}
		if recs[1].LineNum != 7 || recs[1].Text != `{"msg":"next boot"}` {
			t.Errorf("record 2 = %+v", recs[1])
		}
	})
}

func TestGrouperPythonTracebackEdgeCases(t *testing.T) {
	t.Run("chained python traceback attaches as one stack", func(t *testing.T) {
		input := strings.Join([]string{
			`{"level":"error","msg":"worker crashed"}`,
			"Traceback (most recent call last):",
			`  File "/app/a.py", line 10, in load`,
			"    return int(raw)",
			"ValueError: invalid literal",
			"",
			"During handling of the above exception, another exception occurred:",
			"",
			"Traceback (most recent call last):",
			`  File "/app/b.py", line 25, in handle`,
			"    raise RuntimeError('failed')",
			"RuntimeError: failed",
			`{"level":"info","msg":"retrying"}`,
		}, "\n") + "\n"

		recs := readAllRecords(t, NewRecordReader(strings.NewReader(input)))
		if len(recs) != 2 {
			t.Fatalf("got %d records, want 2: %+v", len(recs), recs)
		}
		if recs[0].LineNum != 1 || recs[0].LineCount != 12 {
			t.Errorf("record 1 LineNum=%d LineCount=%d, want 1, 12", recs[0].LineNum, recs[0].LineCount)
		}
		if !strings.Contains(recs[0].Stack, "During handling of the above exception") ||
			!strings.HasSuffix(recs[0].Stack, "RuntimeError: failed") {
			t.Errorf("chained Stack = %q", recs[0].Stack)
		}
		if recs[1].LineNum != 13 || recs[1].LineCount != 1 || recs[1].Text != `{"level":"info","msg":"retrying"}` {
			t.Errorf("record 2 = %+v", recs[1])
		}
	})

	t.Run("orphan python traceback with bare exception preserves LineNum and LineCount", func(t *testing.T) {
		input := strings.Join([]string{
			"",
			"Traceback (most recent call last):",
			`  File "/app/iter.py", line 4, in next_item`,
			"    raise StopIteration",
			"StopIteration",
		}, "\n") + "\n"

		recs := readAllRecords(t, NewRecordReader(strings.NewReader(input)))
		if len(recs) != 1 {
			t.Fatalf("got %d records, want 1: %+v", len(recs), recs)
		}
		if recs[0].LineNum != 2 || recs[0].LineCount != 4 {
			t.Errorf("LineNum=%d LineCount=%d, want 2, 4", recs[0].LineNum, recs[0].LineCount)
		}
		if recs[0].Text != "Traceback (most recent call last):" {
			t.Errorf("Text = %q", recs[0].Text)
		}
		wantStack := strings.Join([]string{
			`  File "/app/iter.py", line 4, in next_item`,
			"    raise StopIteration",
			"StopIteration",
		}, "\n")
		if recs[0].Stack != wantStack {
			t.Errorf("Stack:\n got: %q\nwant: %q", recs[0].Stack, wantStack)
		}
		wantRaw := "Traceback (most recent call last):\n" + wantStack
		if recs[0].Raw != wantRaw {
			t.Errorf("Raw:\n got: %q\nwant: %q", recs[0].Raw, wantRaw)
		}
	})

	t.Run("truncated traceback interrupted by JSON recovers cleanly", func(t *testing.T) {
		input := strings.Join([]string{
			`{"level":"error","msg":"boom"}`,
			"Traceback (most recent call last):",
			`  File "/app/a.py", line 1, in f`,
			`{"level":"info","msg":"recovered"}`,
		}, "\n") + "\n"

		recs := readAllRecords(t, NewRecordReader(strings.NewReader(input)))
		if len(recs) != 2 {
			t.Fatalf("got %d records, want 2: %+v", len(recs), recs)
		}
		if recs[0].LineCount != 3 || recs[1].LineNum != 4 || recs[1].Text != `{"level":"info","msg":"recovered"}` {
			t.Errorf("records = %+v", recs)
		}
	})
}

func TestGrouperComposeMultilineAndIsolation(t *testing.T) {
	t.Run("same compose container groups panic and traceback preserving indentation", func(t *testing.T) {
		input := strings.Join([]string{
			`worker-1  | {"level":"error","msg":"job failed"}`,
			`worker-1  | Traceback (most recent call last):`,
			`worker-1  |   File "/app/tasks.py", line 10, in run`,
			`worker-1  |     do_work()`,
			`worker-1  | RuntimeError: timeout`,
		}, "\n") + "\n"

		recs := readAllRecords(t, NewRecordReader(strings.NewReader(input)))
		if len(recs) != 1 {
			t.Fatalf("got %d records, want 1: %+v", len(recs), recs)
		}
		if recs[0].ServiceFallback != "worker-1" {
			t.Errorf("ServiceFallback = %q, want %q", recs[0].ServiceFallback, "worker-1")
		}
		if recs[0].LineCount != 5 {
			t.Errorf("LineCount = %d, want 5", recs[0].LineCount)
		}
		if !strings.Contains(recs[0].Stack, `  File "/app/tasks.py"`) {
			t.Errorf("indentation lost in Stack: %q", recs[0].Stack)
		}
	})

	t.Run("different compose containers do not cross-attach panic", func(t *testing.T) {
		input := strings.Join([]string{
			`api-1     | {"level":"info","msg":"request ok"}`,
			`worker-2  | panic: nil pointer`,
			`worker-2  | goroutine 5 [running]:`,
			`worker-2  | main.work()`,
			"worker-2  | \t/app/work.go:12 +0x10",
		}, "\n") + "\n"

		recs := readAllRecords(t, NewRecordReader(strings.NewReader(input)))
		if len(recs) != 2 {
			t.Fatalf("got %d records, want 2: %+v", len(recs), recs)
		}
		if recs[0].ServiceFallback != "api-1" || recs[0].Stack != "" || recs[0].LineCount != 1 {
			t.Errorf("record 1 = %+v", recs[0])
		}
		if recs[1].ServiceFallback != "worker-2" || recs[1].LineNum != 2 || recs[1].LineCount != 4 {
			t.Errorf("record 2 = %+v", recs[1])
		}
	})
}

func TestGrouperLimitsAndTruncation(t *testing.T) {
	t.Run("max group lines truncates excess stack lines and recovers", func(t *testing.T) {
		g := NewGrouperWithLimits(4, DefaultMaxGroupBytes)
		lines := []Line{
			{Text: `{"level":"error","msg":"parent"}`, Raw: `{"level":"error","msg":"parent"}`, LineNum: 1},
			{Text: "panic: deep recursion", Raw: "panic: deep recursion", LineNum: 2},
			{Text: "goroutine 1 [running]:", Raw: "goroutine 1 [running]:", LineNum: 3},
			{Text: "main.f()", Raw: "main.f()", LineNum: 4},
			{Text: "\t/app/main.go:10 +0x1", Raw: "\t/app/main.go:10 +0x1", LineNum: 5},
			{Text: "main.f()", Raw: "main.f()", LineNum: 6},
			{Text: "\t/app/main.go:10 +0x1", Raw: "\t/app/main.go:10 +0x1", LineNum: 7},
			{Text: `{"level":"info","msg":"after"}`, Raw: `{"level":"info","msg":"after"}`, LineNum: 8},
		}

		var recs []Record
		for _, l := range lines {
			recs = append(recs, g.Push(l)...)
		}
		recs = append(recs, g.Flush()...)

		if len(recs) != 2 {
			t.Fatalf("got %d records, want 2", len(recs))
		}
		if !recs[0].Truncated {
			t.Errorf("record 1 Truncated = false, want true")
		}
		if recs[0].LineNum != 1 || recs[0].LineCount != 7 {
			t.Errorf("record 1 LineNum=%d LineCount=%d, want 1, 7", recs[0].LineNum, recs[0].LineCount)
		}
		// Retained 4 lines total: parent + 3 stack lines.
		if gotStackLines := len(strings.Split(recs[0].Stack, "\n")); gotStackLines != 3 {
			t.Errorf("retained stack lines = %d, want 3: %q", gotStackLines, recs[0].Stack)
		}
		if recs[1].Truncated || recs[1].LineNum != 8 || recs[1].Text != `{"level":"info","msg":"after"}` {
			t.Errorf("record 2 = %+v", recs[1])
		}
	})

	t.Run("max group bytes caps retained memory", func(t *testing.T) {
		g := NewGrouperWithLimits(100, 80)
		var recs []Record
		recs = append(recs, g.Push(Line{Text: "panic: overflow", Raw: "panic: overflow", LineNum: 1})...)
		recs = append(recs, g.Push(Line{Text: "goroutine 1 [running]:", Raw: "goroutine 1 [running]:", LineNum: 2})...)
		recs = append(recs, g.Push(Line{Text: "\t" + strings.Repeat("a", 100), Raw: "\t" + strings.Repeat("a", 100), LineNum: 3})...)
		recs = append(recs, g.Flush()...)

		if len(recs) != 1 {
			t.Fatalf("got %d records, want 1", len(recs))
		}
		if !recs[0].Truncated {
			t.Errorf("Truncated = false, want true")
		}
		if len(recs[0].Text)+len(recs[0].Stack) > 80 || len(recs[0].Raw) > 80 {
			t.Errorf("record exceeded byte cap: Text+Stack=%d Raw=%d", len(recs[0].Text)+len(recs[0].Stack), len(recs[0].Raw))
		}
	})

	t.Run("truncated input line marks record truncated", func(t *testing.T) {
		g := NewGrouper()
		recs := g.Push(Line{Text: `{"msg":"ok"}`, Raw: `{"msg":"ok"}`, LineNum: 1})
		recs = append(recs, g.Push(Line{Text: "panic: cut", Raw: "panic: cut", LineNum: 2, Truncated: true})...)
		recs = append(recs, g.Flush()...)
		if len(recs) != 1 || !recs[0].Truncated {
			t.Errorf("got %+v, want 1 truncated record", recs)
		}
	})
}

func TestRecordReaderErrorsAndEOF(t *testing.T) {
	t.Run("nil reader returns ErrNilReader without panicking", func(t *testing.T) {
		if _, err := NewRecordReader(nil).Next(); !errors.Is(err, ErrNilReader) {
			t.Fatalf("NewRecordReader(nil) err = %v, want ErrNilReader", err)
		}
		var nilRR *RecordReader
		if _, err := nilRR.Next(); !errors.Is(err, ErrNilReader) {
			t.Fatalf("nil RecordReader err = %v, want ErrNilReader", err)
		}
	})

	t.Run("empty input returns clean EOF repeatedly", func(t *testing.T) {
		rr := NewRecordReader(strings.NewReader(""))
		if _, err := rr.Next(); !errors.Is(err, io.EOF) {
			t.Fatalf("first Next err = %v, want io.EOF", err)
		}
		if _, err := rr.Next(); !errors.Is(err, io.EOF) {
			t.Fatalf("second Next err = %v, want io.EOF", err)
		}
	})

	t.Run("buffered record is flushed before returning read error", func(t *testing.T) {
		boom := errors.New("stream broken")
		rr := NewRecordReader(&errReader{
			data: []byte("first line\npartial"),
			err:  boom,
		})

		rec, err := rr.Next()
		if err != nil {
			t.Fatalf("record 1 err = %v, want nil", err)
		}
		if rec.Text != "first line" || rec.LineNum != 1 || rec.LineCount != 1 {
			t.Errorf("record 1 = %+v", rec)
		}

		_, err = rr.Next()
		if !errors.Is(err, boom) {
			t.Fatalf("record 2 err = %v, want %v", err, boom)
		}
	})
}

func TestRecordReaderFixtures(t *testing.T) {
	t.Run("docker-compose.log strips prefixes and keeps container names verbatim", func(t *testing.T) {
		recs := readAllRecords(t, NewRecordReader(openFixture(t, "docker-compose.log")))
		if len(recs) != 5 {
			t.Fatalf("got %d records, want 5", len(recs))
		}

		want := []struct {
			service string
			prefix  string
			isJSON  bool
		}{
			{"api-1", `{"time":"2026-12-23T10:00:06.100Z"`, true},
			{"auth-1", `{"time":"2026-12-23T10:00:06.130Z"`, true},
			{"postgres-1", `2026-12-23 10:00:06.210 UTC [51] LOG:`, false},
			{"worker-2", `{"time":"2026-12-23T10:00:06.590Z"`, true},
			{"api-1", `plain warning line without json payload`, false},
		}

		for i, w := range want {
			r := recs[i]
			if r.LineNum != int64(i+1) || r.LineCount != 1 {
				t.Errorf("record %d LineNum=%d LineCount=%d, want %d, 1", i+1, r.LineNum, r.LineCount, i+1)
			}
			if r.ServiceFallback != w.service {
				t.Errorf("record %d ServiceFallback = %q, want %q", i+1, r.ServiceFallback, w.service)
			}
			if r.HasTimeFallback {
				t.Errorf("record %d unexpected TimeFallback: %v", i+1, r.TimeFallback)
			}
			if r.Stack != "" {
				t.Errorf("record %d unexpected Stack: %q", i+1, r.Stack)
			}
			if !strings.HasPrefix(r.Text, w.prefix) {
				t.Errorf("record %d Text = %q, want prefix %q", i+1, r.Text, w.prefix)
			}
			if !strings.HasPrefix(r.Raw, w.service) {
				t.Errorf("record %d Raw did not preserve prefix: %q", i+1, r.Raw)
			}
			if w.isJSON {
				var obj map[string]any
				if err := json.Unmarshal([]byte(r.Text), &obj); err != nil {
					t.Errorf("record %d invalid JSON after prefix strip: %v", i+1, err)
				}
			}
		}
	})

	t.Run("k8s-mixed.log parses timestamps, klog severity prefixes, and plain bodies", func(t *testing.T) {
		recs := readAllRecords(t, NewRecordReader(openFixture(t, "k8s-mixed.log")))
		if len(recs) != 5 {
			t.Fatalf("got %d records, want 5", len(recs))
		}

		wantTimes := []string{
			"2026-12-23T10:00:07.015432100Z",
			"2026-12-23T10:00:07.180000000Z",
			"2026-12-23T10:00:07.290112233Z",
			"2026-12-23T10:00:07.612987654Z",
			"",
		}
		wantLevels := []string{
			"",
			"",
			"INFO",
			"",
			"",
		}
		wantTextPrefix := []string{
			`{"level":"info","service":"payments","msg":"charge started"`,
			`{"@timestamp":"2026-12-23T10:00:07.175Z","log.level":"warn"`,
			`successfully renewed lease prod/payments`,
			`{"severity":"ERROR","service":"payments","event":"charge failed"`,
			`plain line without kubernetes timestamp`,
		}

		for i := range recs {
			r := recs[i]
			if r.LineNum != int64(i+1) || r.LineCount != 1 {
				t.Errorf("record %d LineNum=%d LineCount=%d, want %d, 1", i+1, r.LineNum, r.LineCount, i+1)
			}
			if r.ServiceFallback != "" {
				t.Errorf("record %d unexpected ServiceFallback = %q", i+1, r.ServiceFallback)
			}
			if r.LevelFallback != wantLevels[i] {
				t.Errorf("record %d LevelFallback = %q, want %q", i+1, r.LevelFallback, wantLevels[i])
			}
			if wantTimes[i] == "" {
				if r.HasTimeFallback {
					t.Errorf("record %d HasTimeFallback = true, want false", i+1)
				}
			} else {
				wantTS, err := time.Parse(time.RFC3339Nano, wantTimes[i])
				if err != nil {
					t.Fatal(err)
				}
				if !r.HasTimeFallback || !r.TimeFallback.Equal(wantTS) {
					t.Errorf("record %d TimeFallback = (%v, %v), want (%v, true)", i+1, r.TimeFallback, r.HasTimeFallback, wantTS)
				}
			}
			if !strings.HasPrefix(r.Text, wantTextPrefix[i]) {
				t.Errorf("record %d Text = %q, want prefix %q", i+1, r.Text, wantTextPrefix[i])
			}
		}
	})

	t.Run("go-panic.log attaches panic to preceding error entry and keeps trailing info separate", func(t *testing.T) {
		recs := readAllRecords(t, NewRecordReader(openFixture(t, "go-panic.log")))
		if len(recs) != 3 {
			t.Fatalf("got %d records, want 3", len(recs))
		}

		// Record 1: preceding info entry.
		if recs[0].LineNum != 1 || recs[0].LineCount != 1 || recs[0].Stack != "" {
			t.Errorf("record 1 = %+v", recs[0])
		}
		if !strings.Contains(recs[0].Text, `"handling checkout"`) {
			t.Errorf("record 1 Text = %q", recs[0].Text)
		}

		// Record 2: error entry with 12-line Go panic attached (lines 2..14).
		r2 := recs[1]
		if r2.LineNum != 2 || r2.LineCount != 13 {
			t.Errorf("record 2 LineNum=%d LineCount=%d, want 2, 13", r2.LineNum, r2.LineCount)
		}
		if !strings.Contains(r2.Text, `"panic recovered in http handler"`) {
			t.Errorf("record 2 Text = %q", r2.Text)
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(r2.Text), &obj); err != nil {
			t.Errorf("record 2 parent Text is not valid JSON: %v", err)
		}
		stackLines := strings.Split(r2.Stack, "\n")
		if len(stackLines) != 12 {
			t.Fatalf("record 2 Stack has %d lines, want 12:\n%s", len(stackLines), r2.Stack)
		}
		if stackLines[0] != "panic: runtime error: invalid memory address or nil pointer dereference" {
			t.Errorf("stack line 0 = %q", stackLines[0])
		}
		if stackLines[1] != "[signal SIGSEGV: segmentation violation code=0x1 addr=0x28 pc=0x7f3a1c]" {
			t.Errorf("stack line 1 = %q", stackLines[1])
		}
		if stackLines[2] != "" {
			t.Errorf("stack line 2 = %q, want blank line", stackLines[2])
		}
		if stackLines[3] != "goroutine 47 [running]:" {
			t.Errorf("stack line 3 = %q", stackLines[3])
		}
		if stackLines[11] != "\t/usr/local/go/src/net/http/server.go:3454 +0x485" {
			t.Errorf("stack last line = %q", stackLines[11])
		}
		if rawLines := strings.Split(r2.Raw, "\n"); len(rawLines) != 13 {
			t.Errorf("record 2 Raw has %d lines, want 13", len(rawLines))
		}

		// Record 3: trailing info entry stays separate.
		if recs[2].LineNum != 15 || recs[2].LineCount != 1 || recs[2].Stack != "" {
			t.Errorf("record 3 = %+v", recs[2])
		}
		if !strings.Contains(recs[2].Text, `"server still accepting requests"`) {
			t.Errorf("record 3 Text = %q", recs[2].Text)
		}
	})

	t.Run("python-traceback.log attaches traceback to preceding error entry and keeps trailing info separate", func(t *testing.T) {
		recs := readAllRecords(t, NewRecordReader(openFixture(t, "python-traceback.log")))
		if len(recs) != 3 {
			t.Fatalf("got %d records, want 3", len(recs))
		}

		// Record 1: preceding info entry.
		if recs[0].LineNum != 1 || recs[0].LineCount != 1 || recs[0].Stack != "" {
			t.Errorf("record 1 = %+v", recs[0])
		}
		if !strings.Contains(recs[0].Text, `"picked up job"`) {
			t.Errorf("record 1 Text = %q", recs[0].Text)
		}

		// Record 2: error entry with 6-line Python traceback attached (lines 2..8).
		r2 := recs[1]
		if r2.LineNum != 2 || r2.LineCount != 7 {
			t.Errorf("record 2 LineNum=%d LineCount=%d, want 2, 7", r2.LineNum, r2.LineCount)
		}
		if !strings.Contains(r2.Text, `"unhandled exception in worker"`) {
			t.Errorf("record 2 Text = %q", r2.Text)
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(r2.Text), &obj); err != nil {
			t.Errorf("record 2 parent Text is not valid JSON: %v", err)
		}
		stackLines := strings.Split(r2.Stack, "\n")
		if len(stackLines) != 6 {
			t.Fatalf("record 2 Stack has %d lines, want 6:\n%s", len(stackLines), r2.Stack)
		}
		if stackLines[0] != "Traceback (most recent call last):" {
			t.Errorf("stack line 0 = %q", stackLines[0])
		}
		if stackLines[1] != `  File "/app/worker/tasks.py", line 118, in process_payment` {
			t.Errorf("stack line 1 = %q", stackLines[1])
		}
		if stackLines[5] != "TimeoutError: upstream payment provider timed out after 5000ms" {
			t.Errorf("stack last line = %q", stackLines[5])
		}
		if rawLines := strings.Split(r2.Raw, "\n"); len(rawLines) != 7 {
			t.Errorf("record 2 Raw has %d lines, want 7", len(rawLines))
		}

		// Record 3: trailing info entry stays separate.
		if recs[2].LineNum != 9 || recs[2].LineCount != 1 || recs[2].Stack != "" {
			t.Errorf("record 3 = %+v", recs[2])
		}
		if !strings.Contains(recs[2].Text, `"job moved to dead-letter queue"`) {
			t.Errorf("record 3 Text = %q", recs[2].Text)
		}
	})

	t.Run("nginx-raw.log produces 5 separate records without prefix or stack grouping", func(t *testing.T) {
		recs := readAllRecords(t, NewRecordReader(openFixture(t, "nginx-raw.log")))
		if len(recs) != 5 {
			t.Fatalf("got %d records, want 5", len(recs))
		}
		for i, r := range recs {
			if r.LineNum != int64(i+1) || r.LineCount != 1 || r.Stack != "" || r.ServiceFallback != "" || r.HasTimeFallback {
				t.Errorf("record %d = %+v", i+1, r)
			}
		}
	})

	t.Run("malformed.log skips blank lines and keeps all 9 non-blank lines separate", func(t *testing.T) {
		recs := readAllRecords(t, NewRecordReader(openFixture(t, "malformed.log")))
		wantLineNums := []int64{1, 2, 3, 4, 5, 6, 7, 10, 11}
		if len(recs) != len(wantLineNums) {
			t.Fatalf("got %d records, want %d", len(recs), len(wantLineNums))
		}
		for i, r := range recs {
			if r.LineNum != wantLineNums[i] || r.LineCount != 1 || r.Stack != "" {
				t.Errorf("record %d = LineNum:%d LineCount:%d Stack:%q, want LineNum:%d", i+1, r.LineNum, r.LineCount, r.Stack, wantLineNums[i])
			}
		}
	})

	t.Run("ansi.log sanitizes Text while keeping Raw untrusted and stripping compose prefix", func(t *testing.T) {
		recs := readAllRecords(t, NewRecordReader(openFixture(t, "ansi.log")))
		if len(recs) != 5 {
			t.Fatalf("got %d records, want 5", len(recs))
		}
		if recs[0].ServiceFallback != "api-1" {
			t.Errorf("record 1 ServiceFallback = %q, want %q", recs[0].ServiceFallback, "api-1")
		}
		wantJSON := `{"time":"2026-12-23T10:00:16.000Z","level":"info","msg":"colored ok"}`
		if recs[0].Text != wantJSON {
			t.Errorf("record 1 Text = %q, want %q", recs[0].Text, wantJSON)
		}
		if !bytes.Contains([]byte(recs[0].Raw), []byte("\x1b[36m")) {
			t.Errorf("record 1 Raw did not retain untrusted ANSI sequence")
		}
		for i, r := range recs {
			assertNoRawControls(t, r.Text)
			assertNoRawControls(t, r.Stack)
			if r.LineCount != 1 {
				t.Errorf("record %d LineCount = %d, want 1", i+1, r.LineCount)
			}
		}
	})
}

func isKnownPrefixLevel(lvl string) bool {
	switch lvl {
	case "", "INFO", "WARN", "ERROR":
		return true
	default:
		return false
	}
}

func FuzzStripPrefixAndGrouper(f *testing.F) {
	seeds := []string{
		`api-1  | {"msg":"ok"}`,
		`2026-12-23T10:00:07.015432100Z {"msg":"k8s"}`,
		`2026-12-23T10:00:07.290112233Z I1223 10:00:07.290000       1 leaderelection.go:258] renewed lease`,
		`W0105 09:12:33.123456 12345 controller.go:42] retrying`,
		`E1223 10:00:08.000001 1 reflector.go:147]`,
		`F1223 10:00:09.500000 102 server.go:99] fatal`,
		"{\"msg\":\"err\"}\npanic: boom\n[signal SIGSEGV]\n\ngoroutine 1 [running]:\nmain.main()\n\t/a.go:1 +0x1\n{\"msg\":\"ok\"}",
		"{\"msg\":\"err\"}\nTraceback (most recent call last):\n  File \"a.py\", line 1\n    x()\nValueError: bad\n",
		"\x1b[31mapi-1 | \x1b[0m2026-12-23T10:00:00Z   indented",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, data string) {
		pref := StripPrefix(StripLineControl(data))
		if !isKnownPrefixLevel(pref.Level) {
			t.Fatalf("unexpected Prefix.Level %q", pref.Level)
		}

		rr := NewRecordReader(strings.NewReader(data))
		for {
			rec, err := rr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if rec.LineNum < 1 {
				t.Fatalf("invalid LineNum %d", rec.LineNum)
			}
			if rec.LineCount < 1 {
				t.Fatalf("invalid LineCount %d", rec.LineCount)
			}
			if !isKnownPrefixLevel(rec.LevelFallback) {
				t.Fatalf("unexpected Record.LevelFallback %q", rec.LevelFallback)
			}
			assertNoRawControls(t, rec.Text)
			assertNoRawControls(t, rec.Stack)
		}
	})
}
