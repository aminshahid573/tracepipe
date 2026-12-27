package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/render"
)

const sampleHeadlessLogs = "" +
	`{"time":"2026-12-23T10:00:00.057Z","level":"INFO","service":"api-gateway","msg":"POST /v1/checkout","trace_id":"f689aabbccddeeff00112233445566fa","span_id":"b-root","duration_ms":57}` + "\n" +
	`{"time":"2026-12-23T10:00:00.010Z","level":"INFO","service":"auth","msg":"verify jwt","trace_id":"f689aabbccddeeff00112233445566fa","span_id":"b-auth","parent_span_id":"b-root","duration_ms":8}` + "\n" +
	`{"time":"2026-12-23T10:00:00.057Z","level":"INFO","service":"payment","msg":"charge gateway","trace_id":"f689aabbccddeeff00112233445566fa","span_id":"b-pay","parent_span_id":"b-root","duration_ms":47}` + "\n" +
	`{"time":"2026-12-23T10:01:00.803Z","level":"ERROR","service":"api-gateway","msg":"POST /v1/checkout","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"t-root","duration_ms":803}` + "\n" +
	`{"time":"2026-12-23T10:01:00.023Z","level":"INFO","service":"auth","msg":"verify jwt","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"t-auth","parent_span_id":"t-root","duration_ms":18}` + "\n" +
	`{"time":"2026-12-23T10:01:00.785Z","level":"ERROR","service":"orders","msg":"create order","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"t-orders","parent_span_id":"t-root","duration_ms":760}` + "\n" +
	`{"time":"2026-12-23T10:01:00.110Z","level":"INFO","service":"postgres","msg":"insert order row","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"t-pg","parent_span_id":"t-orders","duration_ms":80}` + "\n" +
	`{"time":"2026-12-23T10:01:00.783Z","level":"ERROR","service":"payment","msg":"charge gateway","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"t-pay","parent_span_id":"t-orders","duration_ms":669}` + "\n" +
	`{"time":"2026-12-23T10:01:00.400Z","level":"WARN","service":"orders","msg":"retrying payment","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"t-evt","parent_span_id":"t-orders"}` + "\n" +
	`{"time":"2026-12-23T10:02:00.050Z","level":"INFO","service":"api-gateway","msg":"health","trace_id":"76f3deadbeef00001111222233334444","span_id":"h-root","duration_ms":5}` + "\n"

func runHeadless(args []string, stdin string, ttyOut bool, width int) (int, string, string) {
	var out, errOut bytes.Buffer
	deps := runtimeDeps{
		stdin:            strings.NewReader(stdin),
		stdinIsTerminal:  func() bool { return false },
		stdout:           &out,
		stderr:           &errOut,
		stdoutIsTerminal: func() bool { return ttyOut },
		stderrIsTerminal: func() bool { return false },
		stdoutWidth:      func() int { return width },
		stderrWidth:      func() int { return width },
	}
	code := run(args, deps)
	return code, out.String(), errOut.String()
}

func TestTraceSubcommandStdinPrefixJSONMarkdownAndTTY(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TRACEPIPE_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LANG", "en_US.UTF-8")

	t.Run("partial prefix match on piped stdout emits zero ANSI", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"trace", "76f3cc95"}, sampleHeadlessLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(stdout, "\x1b") {
			t.Fatalf("piped stdout emitted ANSI:\n%q", stdout)
		}
		for _, want := range []string{
			"tracepipe WATERFALL #76f3cc95746c1855ec16566f5ebff4b0",
			"6 spans",
			"3 err",
			"5 svcs",
			"803ms",
			"crit~:",
			"◆",
			"!*",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("plain trace missing %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("TTY default emits ANSI; --no-color and NO_COLOR emit zero ANSI", func(t *testing.T) {
		code, ttyOut, stderr := runHeadless([]string{"trace", "76f3cc95"}, sampleHeadlessLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("TTY exit=%d stderr=%q", code, stderr)
		}
		if !strings.Contains(ttyOut, "\x1b") {
			t.Fatalf("expected ANSI styling in TTY mode:\n%s", ttyOut)
		}
		if !strings.Contains(ingest.StripControl(ttyOut), "tracepipe WATERFALL #76f3cc95746c1855ec16566f5ebff4b0") {
			t.Errorf("unexpected stripped TTY output:\n%s", ingest.StripControl(ttyOut))
		}

		// --no-color on TTY -> zero ANSI
		code, noColorOut, stderr := runHeadless([]string{"trace", "--no-color", "76f3cc95"}, sampleHeadlessLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("--no-color exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(noColorOut, "\x1b") {
			t.Fatalf("--no-color on TTY emitted ANSI:\n%q", noColorOut)
		}

		// NO_COLOR=1 on TTY -> zero ANSI
		t.Setenv("NO_COLOR", "1")
		code, envNoColorOut, stderr := runHeadless([]string{"trace", "76f3cc95"}, sampleHeadlessLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("NO_COLOR exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(envNoColorOut, "\x1b") {
			t.Fatalf("NO_COLOR=1 on TTY emitted ANSI:\n%q", envNoColorOut)
		}
	})

	t.Run("--json matches exact schema", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"trace", "76f3cc95", "--json"}, sampleHeadlessLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("--json exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(stdout, "\x1b") {
			t.Fatalf("--json emitted ANSI:\n%q", stdout)
		}

		var raw map[string]any
		if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		keys := make([]string, 0, len(raw))
		for k := range raw {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		wantKeys := []string{"critical_path_count", "error_count", "services", "span_count", "spans", "total_ms", "trace_id"}
		if !slices.Equal(keys, wantKeys) {
			t.Fatalf("JSON keys = %v, want %v", keys, wantKeys)
		}

		var payload render.TraceJSON
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("decode TraceJSON: %v", err)
		}
		if payload.TraceID != "76f3cc95746c1855ec16566f5ebff4b0" || payload.TotalMS != 803 || payload.SpanCount != 6 || payload.ErrorCount != 3 {
			t.Errorf("unexpected payload: %+v", payload)
		}
	})

	t.Run("--md emits exact heading and table", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"--md", "trace", "76f3cc95"}, sampleHeadlessLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("--md exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(stdout, "\x1b") {
			t.Fatalf("--md emitted ANSI:\n%q", stdout)
		}
		if !strings.HasPrefix(stdout, "### Trace #76f3cc95 (803ms · 3 errors)\n") {
			t.Errorf("unexpected --md header:\n%s", stdout)
		}
		if !strings.Contains(stdout, "| Span | Service | Level | Offset | Duration | Critical |") {
			t.Errorf("missing --md table header:\n%s", stdout)
		}
	})
}

func TestDiffSubcommandStdinPrefixJSONMarkdownAndTTY(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TRACEPIPE_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LANG", "en_US.UTF-8")

	t.Run("piped default emits aligned table and zero ANSI", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"diff", "f689", "76f3cc95"}, sampleHeadlessLogs, false, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(stdout, "\x1b") {
			t.Fatalf("piped diff emitted ANSI:\n%q", stdout)
		}
		wantHeader := "DIFF  #f689…fa (57ms, OK)  ->  #76f3…b0 (803ms, 3 ERR)   [+746ms · 14.1x slower]"
		if !strings.Contains(stdout, wantHeader) {
			t.Errorf("diff header mismatch:\ngot:\n%s\nwant: %q", stdout, wantHeader)
		}
		for _, col := range []string{"SVC", "OPERATION", "BASE", "TARGET", "DELTA", "STATUS"} {
			if !strings.Contains(stdout, col) {
				t.Errorf("diff table missing column %q:\n%s", col, stdout)
			}
		}
	})

	t.Run("TTY vs --no-color vs NO_COLOR", func(t *testing.T) {
		code, ttyOut, stderr := runHeadless([]string{"diff", "f689", "76f3cc95"}, sampleHeadlessLogs, true, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("TTY exit=%d stderr=%q", code, stderr)
		}
		if !strings.Contains(ttyOut, "\x1b") {
			t.Fatalf("expected ANSI styling on TTY diff:\n%s", ttyOut)
		}

		code, noColorOut, stderr := runHeadless([]string{"diff", "--no-color", "f689", "76f3cc95"}, sampleHeadlessLogs, true, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("--no-color exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(noColorOut, "\x1b") {
			t.Fatalf("--no-color diff emitted ANSI:\n%q", noColorOut)
		}

		t.Setenv("NO_COLOR", "1")
		code, envOut, stderr := runHeadless([]string{"diff", "f689", "76f3cc95"}, sampleHeadlessLogs, true, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("NO_COLOR exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(envOut, "\x1b") {
			t.Fatalf("NO_COLOR=1 diff emitted ANSI:\n%q", envOut)
		}
	})

	t.Run("--json matches exact schema", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"diff", "f689", "76f3cc95", "--json"}, sampleHeadlessLogs, true, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("--json exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(stdout, "\x1b") {
			t.Fatalf("--json emitted ANSI:\n%q", stdout)
		}

		var raw map[string]any
		if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		keys := make([]string, 0, len(raw))
		for k := range raw {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		wantKeys := []string{"base_total_ms", "base_trace_id", "delta_ms", "ratio", "spans", "target_total_ms", "target_trace_id"}
		if !slices.Equal(keys, wantKeys) {
			t.Fatalf("JSON keys = %v, want %v", keys, wantKeys)
		}

		var payload render.DiffJSON
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("decode DiffJSON: %v", err)
		}
		if payload.BaseTotalMS != 57 || payload.TargetTotalMS != 803 || payload.DeltaMS != 746 || payload.Ratio != 14.1 {
			t.Errorf("unexpected totals: %+v", payload)
		}
		if len(payload.Spans) == 0 {
			t.Fatal("expected non-empty diff spans")
		}
	})

	t.Run("--md emits summary and sorts regressions by largest +delta_ms", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"diff", "f689", "76f3cc95", "--md"}, sampleHeadlessLogs, true, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("--md exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(stdout, "\x1b") {
			t.Fatalf("--md emitted ANSI:\n%q", stdout)
		}
		if !strings.Contains(stdout, "### Diff #f689…fa (57ms, OK) -> #76f3…b0 (803ms, 3 ERR) [+746ms · 14.1x slower]") {
			t.Errorf("unexpected --md summary:\n%s", stdout)
		}
		var rows []string
		for _, ln := range strings.Split(strings.TrimSpace(stdout), "\n") {
			if strings.HasPrefix(ln, "| ") && !strings.HasPrefix(ln, "| Service |") && !strings.HasPrefix(ln, "| --- |") {
				rows = append(rows, ln)
			}
		}
		if len(rows) < 2 {
			t.Fatalf("expected >= 2 markdown rows, got %d:\n%s", len(rows), stdout)
		}
		// Largest delta (+746ms on api-gateway) must appear before +10ms (auth).
		apiIdx, authIdx := -1, -1
		for i, r := range rows {
			if strings.Contains(r, "| api-gateway |") {
				apiIdx = i
			}
			if strings.Contains(r, "| auth |") {
				authIdx = i
			}
		}
		if apiIdx < 0 || authIdx < 0 || apiIdx >= authIdx {
			t.Errorf("expected api-gateway (+746ms) before auth (+10ms), got apiIdx=%d authIdx=%d:\n%s", apiIdx, authIdx, stdout)
		}
	})
}

func TestTraceAndDiffMultiFileAndFlagFileInput(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "part1.jsonl")
	f2 := filepath.Join(dir, "part2.jsonl")

	writeTempFile(t, f1,
		`{"time":"2026-12-23T10:00:00.050Z","level":"INFO","service":"api","msg":"root","trace_id":"aaaa1111","span_id":"r1","duration_ms":50}`+"\n"+
			`{"time":"2026-12-23T10:01:00.200Z","level":"ERROR","service":"api","msg":"root","trace_id":"bbbb2222","span_id":"r2","duration_ms":200}`+"\n",
	)
	writeTempFile(t, f2,
		`{"time":"2026-12-23T10:00:00.030Z","level":"INFO","service":"db","msg":"query","trace_id":"aaaa1111","span_id":"c1","parent_span_id":"r1","duration_ms":20}`+"\n"+
			`{"time":"2026-12-23T10:01:00.180Z","level":"ERROR","service":"db","msg":"query","trace_id":"bbbb2222","span_id":"c2","parent_span_id":"r2","duration_ms":160}`+"\n",
	)

	var out, errOut bytes.Buffer
	deps := runtimeDeps{
		stdin:           failOnReadReader{t: t}, // must ignore stdin when files are given
		stdinIsTerminal: func() bool { return true },
		stdout:          &out,
		stderr:          &errOut,
	}

	// trace combining --file and positional file
	code := run([]string{"trace", "aaaa", "--file", f1, f2, "--json"}, deps)
	if code != exitOK || errOut.Len() != 0 {
		t.Fatalf("trace multi-file exit=%d stderr=%q", code, errOut.String())
	}
	var trPayload render.TraceJSON
	if err := json.Unmarshal(out.Bytes(), &trPayload); err != nil {
		t.Fatalf("invalid trace JSON: %v\n%s", err, out.String())
	}
	if trPayload.TraceID != "aaaa1111" || trPayload.SpanCount != 2 || trPayload.TotalMS != 50 {
		t.Errorf("unexpected multi-file trace payload: %+v", trPayload)
	}

	// diff combining --file and positional file
	out.Reset()
	errOut.Reset()
	code = run([]string{"diff", "aaaa", "bbbb", "--file", f1, f2, "--json"}, deps)
	if code != exitOK || errOut.Len() != 0 {
		t.Fatalf("diff multi-file exit=%d stderr=%q", code, errOut.String())
	}
	var diffPayload render.DiffJSON
	if err := json.Unmarshal(out.Bytes(), &diffPayload); err != nil {
		t.Fatalf("invalid diff JSON: %v\n%s", err, out.String())
	}
	if diffPayload.BaseTraceID != "aaaa1111" || diffPayload.TargetTraceID != "bbbb2222" || diffPayload.DeltaMS != 150 || diffPayload.Ratio != 4.0 {
		t.Errorf("unexpected multi-file diff payload: %+v", diffPayload)
	}
}

func TestTraceAndDiffErrorAndExitCodeContract(t *testing.T) {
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
			name:           "trace missing ID exits 2 without usage dump",
			args:           []string{"trace", "deadbeef"},
			stdin:          sampleHeadlessLogs,
			wantCode:       exitUsage,
			wantErrContain: `trace "deadbeef" not found`,
			wantUsage:      false,
		},
		{
			name:           "trace ambiguous prefix exits 2 without usage dump",
			args:           []string{"trace", "76f3"},
			stdin:          sampleHeadlessLogs,
			wantCode:       exitUsage,
			wantErrContain: `ambiguous trace ID "76f3"`,
			wantUsage:      false,
		},
		{
			name:           "diff missing base ID exits 2 without usage dump",
			args:           []string{"diff", "nope", "76f3cc95"},
			stdin:          sampleHeadlessLogs,
			wantCode:       exitUsage,
			wantErrContain: `trace "nope" not found`,
			wantUsage:      false,
		},
		{
			name:           "diff missing target ID exits 2 without usage dump",
			args:           []string{"diff", "f689", "nope"},
			stdin:          sampleHeadlessLogs,
			wantCode:       exitUsage,
			wantErrContain: `trace "nope" not found`,
			wantUsage:      false,
		},
		{
			name:           "diff ambiguous prefix exits 2 without usage dump",
			args:           []string{"diff", "f689", "76f3"},
			stdin:          sampleHeadlessLogs,
			wantCode:       exitUsage,
			wantErrContain: `ambiguous trace ID "76f3"`,
			wantUsage:      false,
		},
		{
			name:           "trace missing required arg exits 2 with usage",
			args:           []string{"trace"},
			stdin:          sampleHeadlessLogs,
			wantCode:       exitUsage,
			wantErrContain: "requires a trace ID",
			wantUsage:      true,
		},
		{
			name:           "diff missing target arg exits 2 with usage",
			args:           []string{"diff", "f689"},
			stdin:          sampleHeadlessLogs,
			wantCode:       exitUsage,
			wantErrContain: "requires base and target",
			wantUsage:      true,
		},
		{
			name:           "trace no files and terminal stdin exits 2 with usage",
			args:           []string{"trace", "76f3cc95"},
			stdin:          "",
			stdinTTY:       true,
			wantCode:       exitUsage,
			wantErrContain: "stdin is a terminal",
			wantUsage:      true,
		},
		{
			name:           "diff conflicting --json --md exits 2 with usage",
			args:           []string{"diff", "--json", "--md", "f689", "76f3cc95"},
			stdin:          sampleHeadlessLogs,
			wantCode:       exitUsage,
			wantErrContain: "mutually exclusive",
			wantUsage:      true,
		},
		{
			name:           "trace unknown flag exits 2 with usage",
			args:           []string{"trace", "--bogus", "76f3cc95"},
			stdin:          sampleHeadlessLogs,
			wantCode:       exitUsage,
			wantErrContain: "unknown flag",
			wantUsage:      true,
		},
		{
			name:           "trace nonexistent file exits 1",
			args:           []string{"trace", "76f3cc95", filepath.Join(t.TempDir(), "does-not-exist.log")},
			stdin:          "",
			stdinTTY:       true,
			wantCode:       exitRuntime,
			wantErrContain: "does-not-exist.log",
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
				t.Fatalf("exit = %d, want %d (stdout=%q stderr=%q)", code, tc.wantCode, out.String(), errOut.String())
			}
			if out.Len() != 0 {
				t.Errorf("expected empty stdout on error, got %q", out.String())
			}
			if !strings.Contains(errOut.String(), tc.wantErrContain) {
				t.Errorf("stderr missing %q:\n%s", tc.wantErrContain, errOut.String())
			}
			hasUsage := strings.Contains(errOut.String(), "Usage:")
			if hasUsage != tc.wantUsage {
				t.Errorf("stderr Usage presence = %v, want %v:\n%s", hasUsage, tc.wantUsage, errOut.String())
			}
		})
	}
}

func TestTraceAndDiffHelpAndControlSequenceSanitization(t *testing.T) {
	// --help / -h on subcommands exits 0 without reading stdin.
	for _, args := range [][]string{
		{"trace", "--help"},
		{"trace", "-h"},
		{"diff", "--help"},
		{"diff", "-h"},
	} {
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
		if !strings.Contains(out.String(), "Usage:") || !strings.Contains(out.String(), "Commands:") {
			t.Errorf("run(%v) help missing Usage/Commands:\n%s", args, out.String())
		}
	}

	// Untrusted ANSI/OSC in log content and missing IDs is stripped in all formats.
	maliciousLogs := "\x1b[31m" + `{"time":"2026-12-23T10:00:00Z","level":"ERROR","service":"pay\u001b[31m","msg":"boom \u001b]52;c;evil\u0007\u001b[0m","trace_id":"t-clean-1"}` + "\x1b[0m\n"
	for _, args := range [][]string{
		{"trace", "t-clean-1"},
		{"trace", "t-clean-1", "--json"},
		{"trace", "t-clean-1", "--md"},
		{"diff", "t-clean-1", "t-clean-1"},
		{"diff", "t-clean-1", "t-clean-1", "--json"},
		{"diff", "t-clean-1", "t-clean-1", "--md"},
	} {
		code, stdout, stderr := runHeadless(args, maliciousLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("run(%v) exit=%d stderr=%q", args, code, stderr)
		}
		if strings.ContainsAny(stdout, "\x1b\x07") || strings.Contains(stdout, "]52;") {
			t.Fatalf("run(%v) leaked control sequences:\n%q", args, stdout)
		}
	}

	// Malicious missing ID query is sanitized in stderr error message.
	code, _, stderr := runHeadless([]string{"trace", "bad\x1b]52;c;evil\x07id"}, sampleHeadlessLogs, false, 100)
	if code != exitUsage {
		t.Fatalf("malicious missing ID exit=%d, want 2", code)
	}
	if strings.ContainsAny(stderr, "\x1b\x07") || strings.Contains(stderr, "]52;") {
		t.Fatalf("stderr leaked control sequences:\n%q", stderr)
	}
}
