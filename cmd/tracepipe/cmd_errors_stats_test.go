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

const sampleErrorsStatsLogs = "" +
	`{"time":"2026-12-23T10:00:00.000Z","level":"ERROR","service":"postgres","msg":"old timeout on 10.0.0.1","trace_id":"old11111111111111111111111111111","span_id":"old-1","duration_ms":100}` + "\n" +
	`{"time":"2026-12-23T10:10:00.000Z","level":"INFO","service":"api-gateway","msg":"POST /v1/checkout","trace_id":"aaaa1111222233334444555566667777","span_id":"r1","duration_ms":50}` + "\n" +
	`{"time":"2026-12-23T10:10:10.100Z","level":"ERROR","service":"postgres","msg":"slow seq scan on order_items (missing index)","trace_id":"bbbb1111222233334444555566667777","span_id":"pg1","parent_span_id":"r2","duration_ms":100}` + "\n" +
	`{"time":"2026-12-23T10:10:10.713Z","level":"ERROR","service":"postgres","msg":"slow seq scan on order_items (missing index)","trace_id":"cccc1111222233334444555566667777","span_id":"pg2","duration_ms":662}` + "\n" +
	`{"time":"2026-12-23T10:10:10.783Z","level":"ERROR","service":"payment","msg":"charge order 1042 failed after 669ms","trace_id":"bbbb1111222233334444555566667777","span_id":"pay1","parent_span_id":"r2","duration_ms":669}` + "\n" +
	`{"time":"2026-12-23T10:10:10.803Z","level":"ERROR","service":"api-gateway","msg":"POST /v1/checkout failed","trace_id":"bbbb1111222233334444555566667777","span_id":"r2","duration_ms":803}` + "\n" +
	`{"time":"2026-12-23T10:10:11.000Z","level":"ERROR","service":"payment","msg":"charge order 2099 failed after 310ms","trace_id":"dddd1111222233334444555566667777","span_id":"pay2","duration_ms":310}` + "\n" +
	`{"time":"2026-12-23T10:11:00.000Z","level":"INFO","service":"auth","msg":"verify jwt","trace_id":"eeee1111222233334444555566667777","span_id":"a1","duration_ms":12}` + "\n"

const sampleZeroErrorLogs = "" +
	`{"time":"2026-12-23T10:00:00.000Z","level":"INFO","service":"api-gateway","msg":"ok","trace_id":"t-ok-1","duration_ms":10}` + "\n" +
	`{"time":"2026-12-23T10:00:05.000Z","level":"WARN","service":"auth","msg":"slow token","trace_id":"t-ok-2","duration_ms":40}` + "\n"

func TestErrorsSubcommandFlagsFormatsAndExitCodes(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TRACEPIPE_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LANG", "en_US.UTF-8")

	t.Run("plain piped output shows header and entry table with zero ANSI", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"errors"}, sampleErrorsStatsLogs, false, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(stdout, "\x1b") {
			t.Fatalf("piped stdout emitted ANSI:\n%q", stdout)
		}
		for _, want := range []string{
			"6 errors across 4 traces (postgres: 3, payment: 2, api-gateway: 1)",
			"TIME", "SVC", "TRACE", "DELTA", "MESSAGE",
			"613ms",
			"slow seq scan on order_items (missing index)",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("errors plain missing %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("--since --svc --group --limit and exact --json schema", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{
			"errors", "--since", "5m", "--svc", "postgres,payment", "--group", "--limit", "2", "--json",
		}, sampleErrorsStatsLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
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
		wantKeys := []string{"affected_traces", "by_service", "entries", "groups", "total_errors"}
		if !slices.Equal(keys, wantKeys) {
			t.Fatalf("JSON keys = %v, want %v", keys, wantKeys)
		}

		var payload render.ErrorsJSON
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("decode ErrorsJSON: %v", err)
		}
		if payload.TotalErrors != 4 || payload.AffectedTraces != 3 {
			t.Errorf("totals = (%d, %d), want (4, 3)", payload.TotalErrors, payload.AffectedTraces)
		}
		if payload.ByService["postgres"] != 2 || payload.ByService["payment"] != 2 || len(payload.ByService) != 2 {
			t.Errorf("by_service = %v, want postgres:2 payment:2", payload.ByService)
		}
		if len(payload.Groups) != 2 || len(payload.Entries) != 0 {
			t.Errorf("groups=%d entries=%d, want 2/0", len(payload.Groups), len(payload.Entries))
		}
		if payload.Groups[0].Service != "postgres" || payload.Groups[0].MaxDeltaMS != 613 {
			t.Errorf("group[0] = %+v, want postgres max_delta_ms=613", payload.Groups[0])
		}
		if payload.Groups[1].Service != "payment" || payload.Groups[1].Pattern != "charge order <num> failed after <dur>" {
			t.Errorf("group[1] = %+v", payload.Groups[1])
		}
	})

	t.Run("--group plain output renders grouped columns", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"errors", "--since", "5m", "--group"}, sampleErrorsStatsLogs, false, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		for _, want := range []string{"COUNT", "SVC", "SAMPLE TRACE", "MAX DELTA", "PATTERN", "613ms"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("grouped output missing %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("--md emits summary bullet list and grouped table with zero ANSI", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"errors", "--since", "5m", "--md"}, sampleErrorsStatsLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(stdout, "\x1b") {
			t.Fatalf("--md emitted ANSI:\n%q", stdout)
		}
		for _, want := range []string{
			"- **Total errors:** 5",
			"- **Affected traces:** 3",
			"| Count | Service | Sample Trace | Max Delta | Pattern |",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("--md missing %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("--fail-on-error exits 1 when total_errors > 0 and 0 when zero errors", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"errors", "--fail-on-error", "--json"}, sampleErrorsStatsLogs, false, 100)
		if code != exitRuntime || stderr != "" {
			t.Fatalf("--fail-on-error with errors: exit=%d stderr=%q, want exit=1 empty stderr", code, stderr)
		}
		var payload render.ErrorsJSON
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil || payload.TotalErrors != 6 {
			t.Fatalf("stdout JSON should still be emitted on --fail-on-error: err=%v payload=%+v", err, payload)
		}

		// Zero errors exits 0 even with --fail-on-error.
		code, stdout, stderr = runHeadless([]string{"errors", "--fail-on-error", "--json"}, sampleZeroErrorLogs, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("zero errors with --fail-on-error: exit=%d stderr=%q, want 0", code, stderr)
		}
		if !strings.Contains(stdout, `"total_errors": 0`) || !strings.Contains(stdout, `"groups": []`) || !strings.Contains(stdout, `"entries": []`) {
			t.Errorf("unexpected zero-error JSON:\n%s", stdout)
		}
	})

	t.Run("TTY styling vs --no-color vs NO_COLOR=1", func(t *testing.T) {
		code, ttyOut, stderr := runHeadless([]string{"errors"}, sampleErrorsStatsLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("TTY exit=%d stderr=%q", code, stderr)
		}
		if !strings.Contains(ttyOut, "\x1b") {
			t.Fatalf("expected ANSI styling in TTY mode:\n%s", ttyOut)
		}

		code, noColorOut, stderr := runHeadless([]string{"errors", "--no-color"}, sampleErrorsStatsLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("--no-color exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(noColorOut, "\x1b") {
			t.Fatalf("--no-color emitted ANSI:\n%q", noColorOut)
		}

		t.Setenv("NO_COLOR", "1")
		code, envOut, stderr := runHeadless([]string{"errors"}, sampleErrorsStatsLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("NO_COLOR exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(envOut, "\x1b") {
			t.Fatalf("NO_COLOR=1 emitted ANSI:\n%q", envOut)
		}
	})
}

func TestStatsSubcommandFormatsAndTTY(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TRACEPIPE_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LANG", "en_US.UTF-8")

	// Use the 60s window portion (drop the 10:00:00 line so window is 60s).
	lines := strings.Split(strings.TrimSpace(sampleErrorsStatsLogs), "\n")
	sixtySecLogs := strings.Join(lines[1:], "\n") + "\n"

	t.Run("piped plain output renders exact header and both tables with zero ANSI", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"stats"}, sixtySecLogs, false, 110)
		if code != exitOK || stderr != "" {
			t.Fatalf("exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(stdout, "\x1b") {
			t.Fatalf("piped stats emitted ANSI:\n%q", stdout)
		}
		for _, want := range []string{
			"entries: 7 · traces: 5 · errors: 5 (71.4%) · window: 60s",
			"SVC", "ENTRIES", "ERR", "ERR%", "P50", "P95", "MAX",
			"TRACE", "TOTAL", "SPANS", "ROOT MESSAGE",
			"803ms", "POST /v1/checkout failed",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stats plain missing %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("--json matches exact schema and caps slowest_traces to 3", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"stats", "--json"}, sixtySecLogs, true, 100)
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
		wantKeys := []string{
			"error_count", "error_rate_pct", "services", "slowest_traces",
			"total_entries", "total_traces", "window_seconds",
		}
		if !slices.Equal(keys, wantKeys) {
			t.Fatalf("JSON keys = %v, want %v", keys, wantKeys)
		}

		var payload render.StatsJSON
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("decode StatsJSON: %v", err)
		}
		if payload.WindowSeconds != 60 || payload.TotalEntries != 7 || payload.TotalTraces != 5 || payload.ErrorCount != 5 || payload.ErrorRatePct != 71.4 {
			t.Errorf("unexpected stats totals: %+v", payload)
		}
		if len(payload.SlowestTraces) != 3 {
			t.Fatalf("len(SlowestTraces) = %d, want 3", len(payload.SlowestTraces))
		}
		if payload.SlowestTraces[0].TraceID != "bbbb1111222233334444555566667777" || payload.SlowestTraces[0].TotalMS != 803 || payload.SlowestTraces[0].Spans != 3 || payload.SlowestTraces[0].Errors != 3 {
			t.Errorf("slowest[0] = %+v", payload.SlowestTraces[0])
		}
	})

	t.Run("--md emits both tables with zero ANSI", func(t *testing.T) {
		code, stdout, stderr := runHeadless([]string{"stats", "--md"}, sixtySecLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("--md exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(stdout, "\x1b") {
			t.Fatalf("--md emitted ANSI:\n%q", stdout)
		}
		for _, want := range []string{
			"| Service | Entries | Errors | Err% | P50 | P95 | Max |",
			"| Trace | Total | Spans | Errors | Root Message |",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("--md missing %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("TTY vs --no-color vs NO_COLOR=1", func(t *testing.T) {
		code, ttyOut, stderr := runHeadless([]string{"stats"}, sixtySecLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("TTY exit=%d stderr=%q", code, stderr)
		}
		if !strings.Contains(ttyOut, "\x1b") {
			t.Fatalf("expected ANSI styling in TTY stats:\n%s", ttyOut)
		}
		if !strings.Contains(ingest.StripControl(ttyOut), "entries: 7 · traces: 5 · errors: 5 (71.4%) · window: 60s") {
			t.Errorf("stripped TTY header mismatch:\n%s", ingest.StripControl(ttyOut))
		}

		code, noColorOut, stderr := runHeadless([]string{"stats", "--no-color"}, sixtySecLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("--no-color exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(noColorOut, "\x1b") {
			t.Fatalf("--no-color emitted ANSI:\n%q", noColorOut)
		}

		t.Setenv("NO_COLOR", "1")
		code, envOut, stderr := runHeadless([]string{"stats"}, sixtySecLogs, true, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("NO_COLOR exit=%d stderr=%q", code, stderr)
		}
		if strings.Contains(envOut, "\x1b") {
			t.Fatalf("NO_COLOR=1 emitted ANSI:\n%q", envOut)
		}
	})
}

func TestErrorsAndStatsMultiFileAndFlagFileInput(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "a.jsonl")
	f2 := filepath.Join(dir, "b.jsonl")

	writeTempFile(t, f1,
		`{"time":"2026-12-23T10:00:00.000Z","level":"ERROR","service":"api","msg":"err a","trace_id":"tr-a","duration_ms":50}`+"\n"+
			`{"time":"2026-12-23T10:00:02.000Z","level":"INFO","service":"api","msg":"ok","trace_id":"tr-c","duration_ms":20}`+"\n",
	)
	writeTempFile(t, f2,
		`{"time":"2026-12-23T10:00:00.400Z","level":"ERROR","service":"db","msg":"err b","trace_id":"tr-b","duration_ms":120}`+"\n",
	)

	var out, errOut bytes.Buffer
	deps := runtimeDeps{
		stdin:           failOnReadReader{t: t}, // stdin must be ignored when files are given
		stdinIsTerminal: func() bool { return true },
		stdout:          &out,
		stderr:          &errOut,
	}

	code := run([]string{"errors", "--file", f1, f2, "--json"}, deps)
	if code != exitOK || errOut.Len() != 0 {
		t.Fatalf("errors multi-file exit=%d stderr=%q", code, errOut.String())
	}
	var errPayload render.ErrorsJSON
	if err := json.Unmarshal(out.Bytes(), &errPayload); err != nil {
		t.Fatalf("invalid errors JSON: %v\n%s", err, out.String())
	}
	if errPayload.TotalErrors != 2 || len(errPayload.Entries) != 2 {
		t.Fatalf("unexpected errors payload: %+v", errPayload)
	}
	// Chronological merge places db (10:00:00.400) right after api (10:00:00.000) -> 400ms delta.
	if errPayload.Entries[1].DeltaMS == nil || *errPayload.Entries[1].DeltaMS != 400 {
		t.Errorf("entry[1].DeltaMS = %v, want 400", errPayload.Entries[1].DeltaMS)
	}

	out.Reset()
	errOut.Reset()
	code = run([]string{"stats", "--file", f1, f2, "--json"}, deps)
	if code != exitOK || errOut.Len() != 0 {
		t.Fatalf("stats multi-file exit=%d stderr=%q", code, errOut.String())
	}
	var stPayload render.StatsJSON
	if err := json.Unmarshal(out.Bytes(), &stPayload); err != nil {
		t.Fatalf("invalid stats JSON: %v\n%s", err, out.String())
	}
	if stPayload.TotalEntries != 3 || stPayload.TotalTraces != 3 || stPayload.ErrorCount != 2 || stPayload.WindowSeconds != 2 {
		t.Errorf("unexpected stats payload: %+v", stPayload)
	}
}

func TestErrorsAndStatsExitCodesHelpAndSanitization(t *testing.T) {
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
			name:           "errors invalid --since exits 2",
			args:           []string{"errors", "--since", "notaduration"},
			stdin:          sampleErrorsStatsLogs,
			wantCode:       exitUsage,
			wantErrContain: "invalid duration",
			wantUsage:      true,
		},
		{
			name:           "errors negative --since exits 2",
			args:           []string{"errors", "--since", "-5m"},
			stdin:          sampleErrorsStatsLogs,
			wantCode:       exitUsage,
			wantErrContain: "must be > 0",
			wantUsage:      true,
		},
		{
			name:           "errors non-positive --limit exits 2",
			args:           []string{"errors", "--limit", "0"},
			stdin:          sampleErrorsStatsLogs,
			wantCode:       exitUsage,
			wantErrContain: "must be > 0",
			wantUsage:      true,
		},
		{
			name:           "errors empty --svc exits 2",
			args:           []string{"errors", "--svc", "postgres,"},
			stdin:          sampleErrorsStatsLogs,
			wantCode:       exitUsage,
			wantErrContain: "cannot contain empty values",
			wantUsage:      true,
		},
		{
			name:           "errors terminal stdin with no files exits 2",
			args:           []string{"errors"},
			stdinTTY:       true,
			wantCode:       exitUsage,
			wantErrContain: "stdin is a terminal",
			wantUsage:      true,
		},
		{
			name:           "stats terminal stdin with no files exits 2",
			args:           []string{"stats"},
			stdinTTY:       true,
			wantCode:       exitUsage,
			wantErrContain: "stdin is a terminal",
			wantUsage:      true,
		},
		{
			name:           "stats conflicting --json --md exits 2",
			args:           []string{"stats", "--json", "--md"},
			stdin:          sampleErrorsStatsLogs,
			wantCode:       exitUsage,
			wantErrContain: "mutually exclusive",
			wantUsage:      true,
		},
		{
			name:           "errors missing file exits 1",
			args:           []string{"errors", filepath.Join(t.TempDir(), "missing.log")},
			stdinTTY:       true,
			wantCode:       exitRuntime,
			wantErrContain: "missing.log",
			wantUsage:      false,
		},
		{
			name:           "stats missing file exits 1",
			args:           []string{"stats", filepath.Join(t.TempDir(), "missing.log")},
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
				t.Fatalf("exit = %d, want %d (stdout=%q stderr=%q)", code, tc.wantCode, out.String(), errOut.String())
			}
			if out.Len() != 0 {
				t.Errorf("expected empty stdout on error, got %q", out.String())
			}
			if !strings.Contains(errOut.String(), tc.wantErrContain) {
				t.Errorf("stderr missing %q:\n%s", tc.wantErrContain, errOut.String())
			}
			if strings.Contains(errOut.String(), "Usage:") != tc.wantUsage {
				t.Errorf("stderr Usage presence = %v, want %v:\n%s", strings.Contains(errOut.String(), "Usage:"), tc.wantUsage, errOut.String())
			}
		})
	}

	// --help / -h exits 0 and documents errors and stats under Commands:.
	for _, args := range [][]string{
		{"errors", "--help"},
		{"errors", "-h"},
		{"stats", "--help"},
		{"stats", "-h"},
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
		for _, want := range []string{"Commands:", "errors [file...]", "stats [file...]"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("run(%v) help missing %q:\n%s", args, want, out.String())
			}
		}
	}

	// Control sequences in untrusted log content are stripped across all output formats.
	malicious := "\x1b[31m" + `{"time":"2026-12-23T10:00:00Z","level":"ERROR","service":"pay\u001b[31m","msg":"boom \u001b]52;c;evil\u0007\u001b[0m","trace_id":"t-evil-1","duration_ms":25}` + "\x1b[0m\n"
	for _, args := range [][]string{
		{"errors"},
		{"errors", "--group"},
		{"errors", "--json"},
		{"errors", "--md"},
		{"stats"},
		{"stats", "--json"},
		{"stats", "--md"},
	} {
		code, stdout, stderr := runHeadless(args, malicious, false, 100)
		if code != exitOK || stderr != "" {
			t.Fatalf("run(%v) exit=%d stderr=%q", args, code, stderr)
		}
		if strings.ContainsAny(stdout, "\x1b\x07") || strings.Contains(stdout, "]52;") {
			t.Fatalf("run(%v) leaked control sequences:\n%q", args, stdout)
		}
	}
}
