package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/render"
)

const sampleFilterLogs = "" +
	`{"time":"2026-12-23T10:00:00.000Z","level":"INFO","service":"api-gateway","msg":"POST /v1/checkout","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"s1","duration_ms":10,"status":200}` + "\n" +
	`{"time":"2026-12-23T10:00:00.025Z","level":"WARN","service":"auth","msg":"jwks cache stale","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"s2","duration_ms":20,"status":200}` + "\n" +
	`{"time":"2026-12-23T10:00:00.650Z","level":"ERROR","service":"payment","msg":"charge gateway timeout","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"s3","duration_ms":610,"status":504}` + "\n" +
	`{"time":"2026-12-23T10:00:00.670Z","level":"ERROR","service":"orders","msg":"order failed: connection refused","trace_id":"f689aabbccddeeff00112233445566fa","span_id":"s4","duration_ms":45,"status":500}` + "\n" +
	`{"time":"2026-12-23T10:00:01.400Z","level":"INFO","service":"postgres","msg":"checkpoint complete","trace_id":"f689aabbccddeeff00112233445566fa","span_id":"s5","duration_ms":15,"status":200}` + "\n"

func decodeJSONLines(t *testing.T, s string) []render.FilterEntryJSON {
	t.Helper()
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	out := make([]render.FilterEntryJSON, 0, len(lines))
	for i, line := range lines {
		var rec render.FilterEntryJSON
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("JSONL line %d invalid: %v\nline=%q", i, err, line)
		}
		out = append(out, rec)
	}
	return out
}

func TestFilterSubcommandLiveStreamingBeforeEOF(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var errOut bytes.Buffer

	done := make(chan int, 1)
	go func() {
		deps := runtimeDeps{
			stdin:            inR,
			stdinIsTerminal:  func() bool { return false },
			stdout:           outW,
			stderr:           &errOut,
			stdoutIsTerminal: func() bool { return false },
			stderrIsTerminal: func() bool { return false },
		}
		code := run([]string{"filter", "--lvl", "err", "--json"}, deps)
		_ = outW.Close()
		done <- code
	}()

	// Write one matching ERROR line and a following INFO line (which flushes the
	// grouper's single-record lookahead) while keeping stdin open.
	lineCh := make(chan string, 1)
	readErrCh := make(chan error, 1)
	go func() {
		br := bufio.NewReader(outR)
		line, err := br.ReadString('\n')
		if err != nil {
			readErrCh <- err
			return
		}
		lineCh <- line
		_, _ = io.Copy(io.Discard, br)
	}()

	if _, err := io.WriteString(inW,
		`{"time":"2026-12-23T10:00:00Z","level":"ERROR","service":"payment","msg":"live timeout"}`+"\n"+
			`{"time":"2026-12-23T10:00:01Z","level":"INFO","service":"api","msg":"next"}`+"\n",
	); err != nil {
		t.Fatalf("write to stdin pipe: %v", err)
	}

	select {
	case err := <-readErrCh:
		t.Fatalf("read from stdout pipe: %v", err)
	case line := <-lineCh:
		var rec render.FilterEntryJSON
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode streamed JSONL: %v\n%q", err, line)
		}
		if rec.Message != "live timeout" || rec.Level != "ERROR" {
			t.Errorf("unexpected streamed record: %+v", rec)
		}
	case <-time.After(2 * time.Second):
		_ = inW.Close()
		t.Fatal("timed out waiting for streamed JSONL output before stdin EOF")
	}

	// Close stdin and verify clean exit 0.
	_ = inW.Close()
	select {
	case code := <-done:
		if code != exitOK || errOut.Len() != 0 {
			t.Fatalf("exit=%d stderr=%q, want 0/empty", code, errOut.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for filter command to exit after EOF")
	}
}

func TestFilterSubcommandFlagsAndComposition(t *testing.T) {
	t.Run("--lvl filters single and comma/repeatable levels", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"filter", "--lvl", "err", "--json"}, sampleFilterLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		recs := decodeJSONLines(t, stdout)
		if len(recs) != 2 {
			t.Fatalf("got %d records, want 2: %+v", len(recs), recs)
		}
		for _, r := range recs {
			if r.Level != "ERROR" {
				t.Errorf("got level %q, want ERROR", r.Level)
			}
		}

		code, stdout, stderr = runHeadless([]string{"filter", "--lvl", "warn,err", "--json"}, sampleFilterLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		if recs := decodeJSONLines(t, stdout); len(recs) != 3 {
			t.Fatalf("warn,err got %d records, want 3", len(recs))
		}
	})

	t.Run("--svc filters exact single and repeatable services", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"filter", "--svc", "payment", "--svc", "auth", "--json"}, sampleFilterLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		recs := decodeJSONLines(t, stdout)
		if len(recs) != 2 || recs[0].Service != "auth" || recs[1].Service != "payment" {
			t.Fatalf("unexpected --svc records: %+v", recs)
		}
	})

	t.Run("--trace matches exact or prefix only", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"filter", "--trace", "76f3cc95", "--json"}, sampleFilterLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		if recs := decodeJSONLines(t, stdout); len(recs) != 3 {
			t.Fatalf("prefix --trace got %d records, want 3", len(recs))
		}

		// Non-prefix substring must not match.
		code, stdout, stderr = runHeadless([]string{"filter", "--trace", "cc95", "--json"}, sampleFilterLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		if stdout != "" {
			t.Fatalf("non-prefix substring matched unexpectedly:\n%s", stdout)
		}
	})

	t.Run("--min-delta filters on inter-entry delta and agrees with rendered DELTA", func(t *testing.T) {
		// Inter-entry deltas in sampleFilterLogs:
		// 0: 10:00:00.000 (none)
		// 1: 10:00:00.025 (25ms)
		// 2: 10:00:00.650 (625ms) -> matches >= 500ms
		// 3: 10:00:00.670 (20ms)
		// 4: 10:00:01.400 (730ms) -> matches >= 500ms (even though duration_ms is only 15!)
		code, stdout, stderr := runHeadless([]string{"filter", "--min-delta", "500", "--json"}, sampleFilterLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		recs := decodeJSONLines(t, stdout)
		if len(recs) != 2 {
			t.Fatalf("--min-delta 500 got %d records, want 2: %+v", len(recs), recs)
		}
		if recs[0].Service != "payment" || recs[0].DeltaMS == nil || *recs[0].DeltaMS != 625 {
			t.Errorf("rec[0] = (svc=%q delta_ms=%v), want payment/625", recs[0].Service, recs[0].DeltaMS)
		}
		if recs[1].Service != "postgres" || recs[1].DeltaMS == nil || *recs[1].DeltaMS != 730 {
			t.Errorf("rec[1] = (svc=%q delta_ms=%v), want postgres/730", recs[1].Service, recs[1].DeltaMS)
		}

		// Verify plain rendered DELTA column shows the exact same 625ms and 730ms values.
		code, plainOut, stderr := runHeadless([]string{"filter", "--min-delta", "500"}, sampleFilterLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("plain --min-delta exit=%d stderr=%q", code, stderr)
		}
		if !strings.Contains(plainOut, "625ms") || !strings.Contains(plainOut, "730ms") {
			t.Errorf("plain rendered DELTA did not agree with --min-delta:\n%s", plainOut)
		}
		plainLines := strings.Split(strings.TrimSuffix(plainOut, "\n"), "\n")
		if len(plainLines) != 3 {
			t.Errorf("plain rendered line count = %d, want 3 (header + 2 rows):\n%s", len(plainLines), plainOut)
		}
		if strings.Contains(plainOut, "jwks cache stale") || strings.Contains(plainOut, "order failed") {
			t.Errorf("plain rendered output included sub-threshold rows:\n%s", plainOut)
		}
	})

	t.Run("--grep supports plain substring and RE2 regex", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"filter", "--grep", "timeout|refused", "--json"}, sampleFilterLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		recs := decodeJSONLines(t, stdout)
		if len(recs) != 2 || recs[0].Service != "payment" || recs[1].Service != "orders" {
			t.Fatalf("unexpected --grep regex matches: %+v", recs)
		}

		code, stdout, stderr = runHeadless([]string{"filter", "--grep", "jwks cache", "--json"}, sampleFilterLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		recs = decodeJSONLines(t, stdout)
		if len(recs) != 1 || recs[0].Service != "auth" {
			t.Fatalf("unexpected --grep substring match: %+v", recs)
		}
	})

	t.Run("--expr evaluates v1 structured expressions including duration>=Nms", func(t *testing.T) {
		code, stdout, stderr := runHeadless(
			[]string{"filter", "--expr", `level:error status>=500 duration>=500ms "charge gateway"`, "--json"},
			sampleFilterLogs, false, 100,
		)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		recs := decodeJSONLines(t, stdout)
		if len(recs) != 1 || recs[0].Service != "payment" {
			t.Fatalf("unexpected --expr matches: %+v", recs)
		}
	})

	t.Run("composed flags and --expr combine with AND semantics", func(t *testing.T) {
		// Both auth (10:00:00.025Z) and payment (10:00:00.650Z) match the stateless
		// predicates, yielding an inter-entry delta of 625ms for payment.
		code, stdout, stderr := runHeadless(
			[]string{
				"filter",
				"--trace", "76f3cc95",
				"--lvl", "warn,err",
				"--grep", "jwks|timeout",
				"--expr", "status>=200",
				"--min-delta", "500",
				"--json",
			},
			sampleFilterLogs, false, 100,
		)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		recs := decodeJSONLines(t, stdout)
		if len(recs) != 1 || recs[0].Service != "payment" || recs[0].DeltaMS == nil || *recs[0].DeltaMS != 625 {
			t.Fatalf("unexpected composed match: %+v", recs)
		}

		// When only one entry matches the stateless predicates, it has no prior
		// displayed row (blank DELTA), so --min-delta filters it out cleanly.
		code, stdout, stderr = runHeadless(
			[]string{
				"filter",
				"--trace", "76f3cc95",
				"--lvl", "err",
				"--min-delta", "500",
				"--json",
			},
			sampleFilterLogs, false, 100,
		)
		if code != exitOK || stdout != "" || stderr != "" {
			t.Fatalf("single-row --min-delta = (code=%d stdout=%q stderr=%q), want (0, empty, empty)", code, stdout, stderr)
		}
	})

	t.Run("zero matches exits 0 with empty stdout", func(t *testing.T) {
		for _, args := range [][]string{
			{"filter", "--svc", "nonexistent"},
			{"filter", "--svc", "nonexistent", "--json"},
			{"filter", "--svc", "nonexistent", "--md"},
		} {
			code, stdout, stderr := runHeadless(args, sampleFilterLogs, false, 100)
			if code != exitOK || stdout != "" || stderr != "" {
				t.Errorf("run(%v) = (code=%d stdout=%q stderr=%q), want (0, empty, empty)", args, code, stdout, stderr)
			}
		}
	})
}

func TestFilterSubcommandMultiFileMergeIgnoresStdin(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "a.log")
	f2 := filepath.Join(dir, "b.log")
	writeTempFile(t, f1,
		`{"time":"2026-12-23T10:00:02Z","level":"ERROR","service":"orders","msg":"from-f1-late"}`+"\n",
	)
	writeTempFile(t, f2,
		`{"time":"2026-12-23T10:00:01Z","level":"ERROR","service":"auth","msg":"from-f2-early"}`+"\n"+
			`{"time":"2026-12-23T10:00:02Z","level":"ERROR","service":"payment","msg":"from-f2-tie"}`+"\n",
	)

	var out, errOut bytes.Buffer
	deps := runtimeDeps{
		stdin:            failOnReadReader{t: t},
		stdinIsTerminal:  func() bool { return true },
		stdout:           &out,
		stderr:           &errOut,
		stdoutIsTerminal: func() bool { return false },
	}

	// --file f1 precedes positional f2 on timestamp ties, and all entries merge chronologically.
	code := run([]string{"filter", "--file", f1, "--lvl", "err", "--json", f2}, deps)
	if code != exitOK || errOut.Len() != 0 {
		t.Fatalf("exit=%d stderr=%q", code, errOut.String())
	}
	recs := decodeJSONLines(t, out.String())
	want := []string{"from-f2-early", "from-f1-late", "from-f2-tie"}
	if len(recs) != len(want) {
		t.Fatalf("got %d records, want %d: %+v", len(recs), len(want), recs)
	}
	for i, w := range want {
		if recs[i].Message != w {
			t.Errorf("rec[%d].Message = %q, want %q", i, recs[i].Message, w)
		}
	}
}

func TestFilterSubcommandFormatsTTYNoColorAndSanitization(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TRACEPIPE_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LANG", "en_US.UTF-8")

	t.Run("TTY styled vs piped vs --no-color vs NO_COLOR", func(t *testing.T) {
		code, ttyOut, stderr := runHeadless([]string{"filter", "--lvl", "err"}, sampleFilterLogs, true, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("TTY exit=%d stderr=%q", code, stderr)
		}
		if !strings.Contains(ttyOut, "\x1b") {
			t.Fatalf("expected ANSI styling on TTY:\n%s", ttyOut)
		}
		stripped := ingest.StripControl(ttyOut)
		for _, want := range []string{"TIME", "SVC", "LVL", "TRACE", "DELTA", "MESSAGE", "payment", "ERR", "orders"} {
			if !strings.Contains(stripped, want) {
				t.Errorf("stripped TTY output missing %q:\n%s", want, stripped)
			}
		}

		// Piped stdout -> zero ANSI.
		code, pipedOut, stderr := runHeadless([]string{"filter", "--lvl", "err"}, sampleFilterLogs, false, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("piped exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(pipedOut, "\x1b") {
			t.Fatalf("piped stdout emitted ANSI:\n%q", pipedOut)
		}

		// --no-color on TTY -> zero ANSI.
		code, noColorOut, stderr := runHeadless([]string{"filter", "--no-color", "--lvl", "err"}, sampleFilterLogs, true, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("--no-color exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(noColorOut, "\x1b") {
			t.Fatalf("--no-color emitted ANSI:\n%q", noColorOut)
		}

		// NO_COLOR=1 on TTY -> zero ANSI.
		t.Setenv("NO_COLOR", "1")
		code, envOut, stderr := runHeadless([]string{"filter", "--lvl", "err"}, sampleFilterLogs, true, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("NO_COLOR exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(envOut, "\x1b") {
			t.Fatalf("NO_COLOR=1 emitted ANSI:\n%q", envOut)
		}
	})

	t.Run("--md emits compact GFM table and strips control sequences", func(t *testing.T) {
		malicious := "\x1b[31m" + `{"time":"2026-12-23T10:00:00Z","level":"ERROR","service":"pay\u001b[31m","msg":"a | b \u001b]52;c;evil\u0007","trace_id":"76f3cc95746c1855"}` + "\x1b[0m\n"
		for _, args := range [][]string{
			{"filter"},
			{"filter", "--json"},
			{"filter", "--md"},
		} {
			code, stdout, stderr := runHeadless(args, malicious, false, 100)
			if code != exitOK || stderr != "" {
				t.Fatalf("run(%v) exit=%d stderr=%q", args, code, stderr)
			}
			if strings.ContainsAny(stdout, "\x1b\x07") || strings.Contains(stdout, "]52;") {
				t.Fatalf("run(%v) leaked control sequences:\n%q", args, stdout)
			}
		}

		code, mdOut, stderr := runHeadless([]string{"filter", "--md"}, malicious, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("--md exit=%d stderr=%q", code, stderr)
		}
		if !strings.HasPrefix(mdOut, "| Time | Service | Level | Trace | Delta | Message |\n| --- | --- | --- | --- | --- | --- |\n") {
			t.Errorf("unexpected --md header:\n%s", mdOut)
		}
		if !strings.Contains(mdOut, `a \| b`) {
			t.Errorf("--md failed to escape pipe delimiter:\n%s", mdOut)
		}
	})
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("broken pipe")
}

func TestFilterSubcommandExitCodes(t *testing.T) {
	cases := []struct {
		name           string
		args           []string
		stdin          string
		stdinTTY       bool
		wantCode       int
		wantErrContain string
		wantUsage      bool
	}{
		{
			name:           "terminal stdin with no files exits 2",
			args:           []string{"filter"},
			stdinTTY:       true,
			wantCode:       exitUsage,
			wantErrContain: "stdin is a terminal",
			wantUsage:      true,
		},
		{
			name:           "invalid --lvl exits 2",
			args:           []string{"filter", "--lvl", "bogus"},
			stdin:          sampleFilterLogs,
			wantCode:       exitUsage,
			wantErrContain: "invalid value",
			wantUsage:      true,
		},
		{
			name:           "empty --svc exits 2",
			args:           []string{"filter", "--svc", ""},
			stdin:          sampleFilterLogs,
			wantCode:       exitUsage,
			wantErrContain: "--svc",
			wantUsage:      true,
		},
		{
			name:           "empty --trace exits 2",
			args:           []string{"filter", "--trace", "   "},
			stdin:          sampleFilterLogs,
			wantCode:       exitUsage,
			wantErrContain: "--trace",
			wantUsage:      true,
		},
		{
			name:           "negative --min-delta exits 2",
			args:           []string{"filter", "--min-delta", "-10"},
			stdin:          sampleFilterLogs,
			wantCode:       exitUsage,
			wantErrContain: "--min-delta",
			wantUsage:      true,
		},
		{
			name:           "non-integer --min-delta exits 2",
			args:           []string{"filter", "--min-delta", "500ms"},
			stdin:          sampleFilterLogs,
			wantCode:       exitUsage,
			wantErrContain: "--min-delta",
			wantUsage:      true,
		},
		{
			name:           "invalid --grep regex exits 2",
			args:           []string{"filter", "--grep", "[unclosed"},
			stdin:          sampleFilterLogs,
			wantCode:       exitUsage,
			wantErrContain: "invalid --grep",
			wantUsage:      true,
		},
		{
			name:           "empty --grep exits 2",
			args:           []string{"filter", "--grep", ""},
			stdin:          sampleFilterLogs,
			wantCode:       exitUsage,
			wantErrContain: "--grep",
			wantUsage:      true,
		},
		{
			name:           "invalid --expr exits 2",
			args:           []string{"filter", "--expr", "level:nope"},
			stdin:          sampleFilterLogs,
			wantCode:       exitUsage,
			wantErrContain: "invalid --expr",
			wantUsage:      true,
		},
		{
			name:           "empty --expr exits 2",
			args:           []string{"filter", "--expr", "  "},
			stdin:          sampleFilterLogs,
			wantCode:       exitUsage,
			wantErrContain: "--expr",
			wantUsage:      true,
		},
		{
			name:           "conflicting --json --md exits 2",
			args:           []string{"filter", "--json", "--md"},
			stdin:          sampleFilterLogs,
			wantCode:       exitUsage,
			wantErrContain: "mutually exclusive",
			wantUsage:      true,
		},
		{
			name:           "unknown flag exits 2",
			args:           []string{"filter", "--bogus"},
			stdin:          sampleFilterLogs,
			wantCode:       exitUsage,
			wantErrContain: "unknown flag",
			wantUsage:      true,
		},
		{
			name:           "nonexistent file exits 1",
			args:           []string{"filter", filepath.Join(t.TempDir(), "missing.log")},
			stdinTTY:       true,
			wantCode:       exitRuntime,
			wantErrContain: "missing.log",
			wantUsage:      false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			deps := runtimeDeps{
				stdin:           strings.NewReader(tc.stdin),
				stdinIsTerminal: func() bool { return tc.stdinTTY },
				stdout:          &out,
				stderr:          &errOut,
			}
			code := run(tc.args, deps)
			if code != tc.wantCode {
				t.Fatalf("exit=%d, want %d (stdout=%q stderr=%q)", code, tc.wantCode, out.String(), errOut.String())
			}
			if out.Len() != 0 {
				t.Errorf("expected empty stdout on error, got %q", out.String())
			}
			if !strings.Contains(errOut.String(), tc.wantErrContain) {
				t.Errorf("stderr missing %q:\n%s", tc.wantErrContain, errOut.String())
			}
			if gotUsage := strings.Contains(errOut.String(), "Usage:"); gotUsage != tc.wantUsage {
				t.Errorf("stderr Usage presence = %v, want %v:\n%s", gotUsage, tc.wantUsage, errOut.String())
			}
		})
	}

	t.Run("stdout write error exits 1", func(t *testing.T) {
		var errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:           strings.NewReader(sampleFilterLogs),
			stdinIsTerminal: func() bool { return false },
			stdout:          failingWriter{},
			stderr:          &errOut,
		}
		code := run([]string{"filter", "--json"}, deps)
		if code != exitRuntime {
			t.Fatalf("exit=%d, want 1 (stderr=%q)", code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "broken pipe") {
			t.Errorf("stderr missing write error:\n%s", errOut.String())
		}
	})

	t.Run("filter --help and -h exit 0 without reading stdin", func(t *testing.T) {
		for _, args := range [][]string{{"filter", "--help"}, {"filter", "-h"}} {
			var out, errOut bytes.Buffer
			deps := runtimeDeps{
				stdin:           failOnReadReader{t: t},
				stdinIsTerminal: func() bool { return true },
				stdout:          &out,
				stderr:          &errOut,
			}
			if code := run(args, deps); code != exitOK || errOut.Len() != 0 {
				t.Fatalf("run(%v) exit=%d stderr=%q", args, code, errOut.String())
			}
			if !strings.Contains(out.String(), "filter [file...]") || !strings.Contains(out.String(), "--no-tui") {
				t.Errorf("help missing filter or --no-tui:\n%s", out.String())
			}
		}
	})
}

func TestRootNoTUIDispatch(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TRACEPIPE_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LANG", "en_US.UTF-8")

	t.Run("bare --no-tui streams stdin without opening TTY", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args []string
			tty  bool
		}{
			{"plain", []string{"--no-tui"}, false},
			{"tty", []string{"--no-tui"}, true},
			{"no-color", []string{"--no-tui", "--no-color"}, true},
			{"json", []string{"--no-tui", "--json"}, false},
			{"md", []string{"--no-tui", "--md"}, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var out, errOut bytes.Buffer
				deps := runtimeDeps{
					stdin:            strings.NewReader(sampleFilterLogs),
					stdinIsTerminal:  func() bool { return false },
					stdout:           &out,
					stderr:           &errOut,
					stdoutIsTerminal: func() bool { return tc.tty },
					stdoutWidth:      func() int { return 110 },
					openTTY: func() (*os.File, *os.File, error) {
						t.Fatal("openTTY must not be called with --no-tui")
						return nil, nil, nil
					},
				}
				code := run(tc.args, deps)
				if code != exitOK || errOut.Len() != 0 {
					t.Fatalf("run(%v) exit=%d stderr=%q", tc.args, code, errOut.String())
				}
				switch tc.name {
				case "json":
					if recs := decodeJSONLines(t, out.String()); len(recs) != 5 {
						t.Errorf("--no-tui --json got %d lines, want 5", len(recs))
					}
				case "md":
					if !strings.HasPrefix(out.String(), "| Time | Service | Level | Trace | Delta | Message |") {
						t.Errorf("--no-tui --md unexpected output:\n%s", out.String())
					}
				case "tty":
					if !strings.Contains(out.String(), "\x1b") {
						t.Errorf("--no-tui TTY expected ANSI styling:\n%s", out.String())
					}
				default:
					if strings.Contains(out.String(), "\x1b") {
						t.Errorf("--no-tui %s emitted ANSI:\n%q", tc.name, out.String())
					}
					if !strings.Contains(out.String(), "POST /v1/checkout") {
						t.Errorf("--no-tui %s missing expected entry:\n%s", tc.name, out.String())
					}
				}
			})
		}
	})

	t.Run("--no-tui merges positional and --file inputs and ignores stdin", func(t *testing.T) {
		dir := t.TempDir()
		f1 := filepath.Join(dir, "1.log")
		f2 := filepath.Join(dir, "2.log")
		writeTempFile(t, f1, `{"time":"2026-12-23T10:00:02Z","level":"INFO","service":"b","msg":"second"}`+"\n")
		writeTempFile(t, f2, `{"time":"2026-12-23T10:00:01Z","level":"INFO","service":"a","msg":"first"}`+"\n")

		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:           failOnReadReader{t: t},
			stdinIsTerminal: func() bool { return true },
			stdout:          &out,
			stderr:          &errOut,
			openTTY: func() (*os.File, *os.File, error) {
				t.Fatal("openTTY must not be called with --no-tui")
				return nil, nil, nil
			},
		}
		code := run([]string{"--no-tui", "--json", "--file", f1, f2}, deps)
		if code != exitOK || errOut.Len() != 0 {
			t.Fatalf("exit=%d stderr=%q", code, errOut.String())
		}
		recs := decodeJSONLines(t, out.String())
		if len(recs) != 2 || recs[0].Message != "first" || recs[1].Message != "second" {
			t.Fatalf("unexpected --no-tui merged records: %+v", recs)
		}
	})

	t.Run("--no-tui error cases exit 2 without opening TTY", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			args    []string
			wantErr string
		}{
			{"terminal stdin without files", []string{"--no-tui"}, "stdin is a terminal"},
			{"--no-tui with --demo", []string{"--no-tui", "--demo"}, "--demo cannot be combined with --no-tui"},
			{"--no-tui with --json --md", []string{"--no-tui", "--json", "--md"}, "mutually exclusive"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var out, errOut bytes.Buffer
				deps := runtimeDeps{
					stdin:           strings.NewReader(""),
					stdinIsTerminal: func() bool { return true },
					stdout:          &out,
					stderr:          &errOut,
					openTTY: func() (*os.File, *os.File, error) {
						t.Fatal("openTTY must not be called")
						return nil, nil, nil
					},
				}
				code := run(tc.args, deps)
				if code != exitUsage || out.Len() != 0 {
					t.Fatalf("exit=%d stdout=%q stderr=%q, want 2/empty", code, out.String(), errOut.String())
				}
				if !strings.Contains(errOut.String(), tc.wantErr) {
					t.Errorf("stderr missing %q:\n%s", tc.wantErr, errOut.String())
				}
			})
		}
	})
}

func TestFilterRenderAndDomainDependencyBoundaries(t *testing.T) {
	checkFile := func(relPath string, forbidden []string) {
		t.Helper()
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, relPath, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", relPath, err)
		}
		for _, imp := range f.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbidden {
				if impPath == bad || strings.HasPrefix(impPath, bad+"/") {
					t.Errorf("%s imports forbidden package %q", relPath, impPath)
				}
			}
		}
	}

	checkFile(filepath.Join("..", "..", "internal", "render", "filter.go"), []string{
		"charm.land/bubbletea",
		"charm.land/bubbles",
		"github.com/spf13/cobra",
		"github.com/spf13/pflag",
		"github.com/aminshahid573/tracepipe/internal/ui",
	})
	checkFile(filepath.Join("..", "..", "internal", "filter", "levels.go"), []string{
		"charm.land/bubbletea",
		"charm.land/bubbles",
		"charm.land/lipgloss",
		"github.com/spf13/cobra",
		"github.com/spf13/pflag",
	})
}
