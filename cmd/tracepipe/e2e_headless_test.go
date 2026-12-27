package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func headlessTestEnv(t *testing.T, extra ...string) []string {
	t.Helper()
	dir := t.TempDir()
	env := append(envWithoutNoColor(os.Environ()),
		"XDG_CONFIG_HOME="+dir,
		"HOME="+dir,
	)
	return append(env, extra...)
}

func runHeadlessCLI(t *testing.T, bin, stdin string, env []string, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	detachTTY(cmd)
	if env != nil {
		cmd.Env = env
	} else {
		cmd.Env = headlessTestEnv(t)
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err == nil {
		return 0, stdout.String(), stderr.String()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), stdout.String(), stderr.String()
	}
	t.Fatalf("exec %v failed unexpectedly: %v", args, err)
	return -1, stdout.String(), stderr.String()
}

func assertNoANSI(t *testing.T, label, s string) {
	t.Helper()
	if strings.Contains(s, "\x1b") {
		t.Fatalf("%s emitted unexpected ANSI escape sequence:\n%q", label, s)
	}
	if strings.Contains(s, "\x07") {
		t.Fatalf("%s emitted unexpected BEL control character:\n%q", label, s)
	}
}

func TestE2EHeadlessAllSubcommandsPipedJSONAndMarkdown(t *testing.T) {
	bin := buildTestBinary(t)
	spansFixture := filepath.Join("..", "..", "testdata", "spans.jsonl")
	baseEnv := headlessTestEnv(t)
	noColorEnv := headlessTestEnv(t, "NO_COLOR=1")

	t.Run("trace plain, --no-color, NO_COLOR, --json, and --md", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			env  []string
			args []string
		}{
			{"piped plain", baseEnv, []string{"trace", "a94f1c8e", spansFixture}},
			{"--no-color", baseEnv, []string{"trace", "--no-color", "a94f1c8e", spansFixture}},
			{"NO_COLOR=1", noColorEnv, []string{"trace", "a94f1c8e", spansFixture}},
		} {
			code, out, errOut := runHeadlessCLI(t, bin, "", tc.env, tc.args...)
			if code != 0 || errOut != "" {
				t.Fatalf("%s: code=%d stderr=%q", tc.name, code, errOut)
			}
			assertNoANSI(t, tc.name, out)
			if !strings.Contains(out, "WATERFALL") || !strings.Contains(out, "charge gateway timeout") {
				t.Errorf("%s output unexpected:\n%s", tc.name, out)
			}
		}

		code, out, errOut := runHeadlessCLI(t, bin, "", baseEnv, "trace", "a94f1c8e", "--json", spansFixture)
		if code != 0 || errOut != "" {
			t.Fatalf("trace --json: code=%d stderr=%q", code, errOut)
		}
		assertNoANSI(t, "trace --json", out)
		var payload struct {
			TraceID           string   `json:"trace_id"`
			TotalMS           int64    `json:"total_ms"`
			SpanCount         int      `json:"span_count"`
			ErrorCount        int      `json:"error_count"`
			CriticalPathCount int      `json:"critical_path_count"`
			Services          []string `json:"services"`
			Spans             []struct {
				SpanID     string `json:"span_id"`
				Service    string `json:"service"`
				Level      string `json:"level"`
				Message    string `json:"message"`
				DurationMS int64  `json:"duration_ms"`
				IsError    bool   `json:"is_error"`
				IsCritical bool   `json:"is_critical"`
			} `json:"spans"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("trace --json invalid JSON: %v\n%s", err, out)
		}
		if payload.TraceID != "a94f1c8e2b0d4f7a91c3e5b7d9f1a2c2" || payload.SpanCount != 6 || payload.ErrorCount != 3 || len(payload.Spans) != 6 {
			t.Errorf("trace --json payload unexpected: %+v", payload)
		}

		code, out, errOut = runHeadlessCLI(t, bin, "", baseEnv, "trace", "a94f1c8e", "--md", spansFixture)
		if code != 0 || errOut != "" {
			t.Fatalf("trace --md: code=%d stderr=%q", code, errOut)
		}
		assertNoANSI(t, "trace --md", out)
		if !strings.Contains(out, "### Trace #a94f1c8e") || !strings.Contains(out, "| Span | Service | Level | Offset | Duration | Critical |") {
			t.Errorf("trace --md output unexpected:\n%s", out)
		}
	})

	t.Run("diff plain, --no-color, NO_COLOR, --json, and --md", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			env  []string
			args []string
		}{
			{"piped plain", baseEnv, []string{"diff", "b102dead", "a94f1c8e", spansFixture}},
			{"--no-color", baseEnv, []string{"diff", "--no-color", "b102dead", "a94f1c8e", spansFixture}},
			{"NO_COLOR=1", noColorEnv, []string{"diff", "b102dead", "a94f1c8e", spansFixture}},
		} {
			code, out, errOut := runHeadlessCLI(t, bin, "", tc.env, tc.args...)
			if code != 0 || errOut != "" {
				t.Fatalf("%s: code=%d stderr=%q", tc.name, code, errOut)
			}
			assertNoANSI(t, tc.name, out)
			if !strings.Contains(out, "DIFF") || !strings.Contains(out, "DELTA") {
				t.Errorf("%s output unexpected:\n%s", tc.name, out)
			}
		}

		code, out, errOut := runHeadlessCLI(t, bin, "", baseEnv, "diff", "b102dead", "a94f1c8e", "--json", spansFixture)
		if code != 0 || errOut != "" {
			t.Fatalf("diff --json: code=%d stderr=%q", code, errOut)
		}
		assertNoANSI(t, "diff --json", out)
		var payload struct {
			BaseTraceID   string  `json:"base_trace_id"`
			TargetTraceID string  `json:"target_trace_id"`
			BaseTotalMS   int64   `json:"base_total_ms"`
			TargetTotalMS int64   `json:"target_total_ms"`
			DeltaMS       int64   `json:"delta_ms"`
			Ratio         float64 `json:"ratio"`
			Spans         []struct {
				Service string `json:"service"`
				Status  string `json:"status"`
			} `json:"spans"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("diff --json invalid JSON: %v\n%s", err, out)
		}
		if !strings.HasPrefix(payload.BaseTraceID, "b102") || !strings.HasPrefix(payload.TargetTraceID, "a94f") || len(payload.Spans) == 0 {
			t.Errorf("diff --json payload unexpected: %+v", payload)
		}

		code, out, errOut = runHeadlessCLI(t, bin, "", baseEnv, "diff", "b102dead", "a94f1c8e", "--md", spansFixture)
		if code != 0 || errOut != "" {
			t.Fatalf("diff --md: code=%d stderr=%q", code, errOut)
		}
		assertNoANSI(t, "diff --md", out)
		if !strings.Contains(out, "| Service | Operation | Base | Target | Delta | Status |") {
			t.Errorf("diff --md output unexpected:\n%s", out)
		}
	})

	t.Run("errors plain, --no-color, NO_COLOR, --json, and --md", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			env  []string
			args []string
		}{
			{"piped plain", baseEnv, []string{"errors", spansFixture}},
			{"--no-color --group", baseEnv, []string{"errors", "--no-color", "--group", "--svc", "payment,orders", "--limit", "2", spansFixture}},
			{"NO_COLOR=1", noColorEnv, []string{"errors", spansFixture}},
		} {
			code, out, errOut := runHeadlessCLI(t, bin, "", tc.env, tc.args...)
			if code != 0 || errOut != "" {
				t.Fatalf("%s: code=%d stderr=%q", tc.name, code, errOut)
			}
			assertNoANSI(t, tc.name, out)
			if !strings.Contains(out, "errors across") {
				t.Errorf("%s output unexpected:\n%s", tc.name, out)
			}
		}

		code, out, errOut := runHeadlessCLI(t, bin, "", baseEnv, "errors", "--group", "--json", spansFixture)
		if code != 0 || errOut != "" {
			t.Fatalf("errors --json: code=%d stderr=%q", code, errOut)
		}
		assertNoANSI(t, "errors --json", out)
		var payload struct {
			TotalErrors    int            `json:"total_errors"`
			AffectedTraces int            `json:"affected_traces"`
			ByService      map[string]int `json:"by_service"`
			Groups         []struct {
				Pattern string `json:"pattern"`
				Count   int    `json:"count"`
				Service string `json:"service"`
			} `json:"groups"`
			Entries []json.RawMessage `json:"entries"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("errors --json invalid JSON: %v\n%s", err, out)
		}
		if payload.TotalErrors != 3 || payload.AffectedTraces != 1 || len(payload.Groups) != 3 || payload.Entries == nil {
			t.Errorf("errors --json payload unexpected: %+v", payload)
		}

		code, out, errOut = runHeadlessCLI(t, bin, "", baseEnv, "errors", "--md", spansFixture)
		if code != 0 || errOut != "" {
			t.Fatalf("errors --md: code=%d stderr=%q", code, errOut)
		}
		assertNoANSI(t, "errors --md", out)
		if !strings.Contains(out, "- **Total errors:** 3") || !strings.Contains(out, "| Count | Service | Sample Trace | Max Delta | Pattern |") {
			t.Errorf("errors --md output unexpected:\n%s", out)
		}
	})

	t.Run("stats plain, --no-color, NO_COLOR, --json, and --md", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			env  []string
			args []string
		}{
			{"piped plain", baseEnv, []string{"stats", spansFixture}},
			{"--no-color", baseEnv, []string{"stats", "--no-color", spansFixture}},
			{"NO_COLOR=1", noColorEnv, []string{"stats", spansFixture}},
		} {
			code, out, errOut := runHeadlessCLI(t, bin, "", tc.env, tc.args...)
			if code != 0 || errOut != "" {
				t.Fatalf("%s: code=%d stderr=%q", tc.name, code, errOut)
			}
			assertNoANSI(t, tc.name, out)
			if !strings.Contains(out, "entries: 11") || !strings.Contains(out, "traces: 2") {
				t.Errorf("%s output unexpected:\n%s", tc.name, out)
			}
		}

		code, out, errOut := runHeadlessCLI(t, bin, "", baseEnv, "stats", "--json", spansFixture)
		if code != 0 || errOut != "" {
			t.Fatalf("stats --json: code=%d stderr=%q", code, errOut)
		}
		assertNoANSI(t, "stats --json", out)
		var payload struct {
			WindowSeconds int64   `json:"window_seconds"`
			TotalEntries  int     `json:"total_entries"`
			TotalTraces   int     `json:"total_traces"`
			ErrorCount    int     `json:"error_count"`
			ErrorRatePct  float64 `json:"error_rate_pct"`
			Services      []struct {
				Name    string `json:"name"`
				Entries int    `json:"entries"`
			} `json:"services"`
			SlowestTraces []struct {
				TraceID string `json:"trace_id"`
				TotalMS int64  `json:"total_ms"`
			} `json:"slowest_traces"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("stats --json invalid JSON: %v\n%s", err, out)
		}
		if payload.TotalEntries != 11 || payload.TotalTraces != 2 || payload.ErrorCount != 3 || len(payload.Services) == 0 || len(payload.SlowestTraces) != 2 {
			t.Errorf("stats --json payload unexpected: %+v", payload)
		}

		code, out, errOut = runHeadlessCLI(t, bin, "", baseEnv, "stats", "--md", spansFixture)
		if code != 0 || errOut != "" {
			t.Fatalf("stats --md: code=%d stderr=%q", code, errOut)
		}
		assertNoANSI(t, "stats --md", out)
		if !strings.Contains(out, "| Service | Entries | Errors | Err% | P50 | P95 | Max |") || !strings.Contains(out, "| Trace | Total | Spans | Errors | Root Message |") {
			t.Errorf("stats --md output unexpected:\n%s", out)
		}
	})

	t.Run("filter and --no-tui plain, --no-color, NO_COLOR, --json, and --md", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			env  []string
			args []string
		}{
			{"filter plain", baseEnv, []string{"filter", "--lvl", "err", "--svc", "payment,api-gateway", spansFixture}},
			{"filter --no-color", baseEnv, []string{"filter", "--no-color", "--lvl", "err", spansFixture}},
			{"filter NO_COLOR=1", noColorEnv, []string{"filter", "--lvl", "err", spansFixture}},
			{"--no-tui plain", baseEnv, []string{"--no-tui", spansFixture}},
			{"--no-tui --no-color", baseEnv, []string{"--no-tui", "--no-color", spansFixture}},
			{"--no-tui NO_COLOR=1", noColorEnv, []string{"--no-tui", spansFixture}},
		} {
			code, out, errOut := runHeadlessCLI(t, bin, "", tc.env, tc.args...)
			if code != 0 || errOut != "" {
				t.Fatalf("%s: code=%d stderr=%q", tc.name, code, errOut)
			}
			assertNoANSI(t, tc.name, out)
			if !strings.Contains(out, "charge gateway timeout") {
				t.Errorf("%s output missing expected entry:\n%s", tc.name, out)
			}
		}

		// filter --json streams valid JSONL
		code, out, errOut := runHeadlessCLI(t, bin, "", baseEnv, "filter", "--lvl", "err", "--expr", "status>=500", "--json", spansFixture)
		if code != 0 || errOut != "" {
			t.Fatalf("filter --json: code=%d stderr=%q", code, errOut)
		}
		assertNoANSI(t, "filter --json", out)
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 2 {
			t.Fatalf("filter --json got %d lines, want 2:\n%s", len(lines), out)
		}
		for i, line := range lines {
			var row struct {
				Level   string `json:"level"`
				Service string `json:"service"`
				Message string `json:"message"`
				Raw     string `json:"raw"`
			}
			if err := json.Unmarshal([]byte(line), &row); err != nil {
				t.Fatalf("filter --json line %d invalid JSON: %v\n%s", i, err, line)
			}
			if row.Level != "ERROR" || row.Raw == "" {
				t.Errorf("filter --json line %d unexpected: %+v", i, row)
			}
		}

		// --no-tui --json streams all 11 entries as JSONL
		code, out, errOut = runHeadlessCLI(t, bin, "", baseEnv, "--no-tui", "--json", spansFixture)
		if code != 0 || errOut != "" {
			t.Fatalf("--no-tui --json: code=%d stderr=%q", code, errOut)
		}
		assertNoANSI(t, "--no-tui --json", out)
		if got := len(strings.Split(strings.TrimSpace(out), "\n")); got != 11 {
			t.Errorf("--no-tui --json got %d lines, want 11", got)
		}

		// filter --md and --no-tui --md
		for _, args := range [][]string{
			{"filter", "--lvl", "err", "--md", spansFixture},
			{"--no-tui", "--md", spansFixture},
		} {
			code, out, errOut = runHeadlessCLI(t, bin, "", baseEnv, args...)
			if code != 0 || errOut != "" {
				t.Fatalf("%v: code=%d stderr=%q", args, code, errOut)
			}
			assertNoANSI(t, strings.Join(args, " "), out)
			if !strings.Contains(out, "| Time | Service | Level | Trace | Delta | Message |") {
				t.Errorf("%v missing markdown header:\n%s", args, out)
			}
		}
	})

	t.Run("completion bash, zsh, and fish", func(t *testing.T) {
		for _, tc := range []struct {
			shell  string
			marker string
		}{
			{"bash", "__start_tracepipe"},
			{"zsh", "#compdef tracepipe"},
			{"fish", "complete -c tracepipe"},
		} {
			code, out, errOut := runHeadlessCLI(t, bin, "", baseEnv, "completion", tc.shell)
			if code != 0 || errOut != "" {
				t.Fatalf("completion %s: code=%d stderr=%q", tc.shell, code, errOut)
			}
			assertNoANSI(t, "completion "+tc.shell, out)
			if !strings.Contains(out, tc.marker) {
				t.Errorf("completion %s missing %q", tc.shell, tc.marker)
			}
		}
	})
}

func TestE2EHeadlessStdinAndMultiFileMerge(t *testing.T) {
	bin := buildTestBinary(t)
	env := headlessTestEnv(t)

	spansData, err := os.ReadFile(filepath.Join("..", "..", "testdata", "spans.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	stdinText := string(spansData)

	// Stdin works for every data subcommand.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"trace", "a94f1c8e"}, "charge gateway timeout"},
		{[]string{"diff", "b102dead", "a94f1c8e"}, "DIFF"},
		{[]string{"errors"}, "3 errors across 1 trace"},
		{[]string{"stats"}, "entries: 11"},
		{[]string{"filter", "--svc", "auth"}, "verify jwt"},
		{[]string{"--no-tui"}, "POST /v1/checkout failed"},
	} {
		code, out, errOut := runHeadlessCLI(t, bin, stdinText, env, tc.args...)
		if code != 0 || errOut != "" {
			t.Fatalf("stdin %v: code=%d stderr=%q", tc.args, code, errOut)
		}
		assertNoANSI(t, "stdin "+strings.Join(tc.args, " "), out)
		if !strings.Contains(out, tc.want) {
			t.Errorf("stdin %v missing %q:\n%s", tc.args, tc.want, out)
		}
	}

	// Multi-file merge (--file + positional) merges chronologically and ignores stdin.
	dir := t.TempDir()
	f1 := filepath.Join(dir, "part1.jsonl")
	f2 := filepath.Join(dir, "part2.jsonl")
	writeTempFile(t, f1, strings.Join([]string{
		`{"time":"2026-12-23T10:00:02.000Z","level":"error","service":"payment","msg":"second-from-f1","trace_id":"t-merge-1","span_id":"s2","parent_span_id":"s1","duration_ms":200}`,
		`{"time":"2026-12-23T10:00:04.000Z","level":"info","service":"api","msg":"fourth-from-f1","trace_id":"t-merge-2","span_id":"s4","duration_ms":20}`,
	}, "\n")+"\n")
	writeTempFile(t, f2, strings.Join([]string{
		`{"time":"2026-12-23T10:00:01.000Z","level":"info","service":"api","msg":"first-from-f2","trace_id":"t-merge-1","span_id":"s1","duration_ms":50}`,
		`{"time":"2026-12-23T10:00:03.000Z","level":"error","service":"orders","msg":"third-from-f2","trace_id":"t-merge-2","span_id":"s3","duration_ms":100}`,
	}, "\n")+"\n")

	ignoredStdin := `{"time":"2026-12-23T10:00:00.000Z","level":"error","service":"stdin-svc","msg":"MUST_NOT_APPEAR","trace_id":"t-stdin"}` + "\n"

	code, out, errOut := runHeadlessCLI(t, bin, ignoredStdin, env, "--no-tui", "--json", "--file", f1, f2)
	if code != 0 || errOut != "" {
		t.Fatalf("multi-file --no-tui: code=%d stderr=%q", code, errOut)
	}
	if strings.Contains(out, "MUST_NOT_APPEAR") {
		t.Fatalf("stdin was not ignored when files were given:\n%s", out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	wantOrder := []string{"first-from-f2", "second-from-f1", "third-from-f2", "fourth-from-f1"}
	if len(lines) != len(wantOrder) {
		t.Fatalf("multi-file got %d lines, want %d:\n%s", len(lines), len(wantOrder), out)
	}
	for i, wantMsg := range wantOrder {
		var row struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal([]byte(lines[i]), &row); err != nil {
			t.Fatalf("line %d invalid JSON: %v", i, err)
		}
		if row.Message != wantMsg {
			t.Errorf("line %d msg = %q, want %q", i, row.Message, wantMsg)
		}
	}

	// Cross-file trace reconstruction & diff across f1 and f2.
	code, out, errOut = runHeadlessCLI(t, bin, ignoredStdin, env, "trace", "t-merge-1", "--json", "--file", f1, f2)
	if code != 0 || errOut != "" {
		t.Fatalf("multi-file trace: code=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(out, "first-from-f2") || !strings.Contains(out, "second-from-f1") || strings.Contains(out, "MUST_NOT_APPEAR") {
		t.Errorf("multi-file trace unexpected:\n%s", out)
	}

	code, out, errOut = runHeadlessCLI(t, bin, ignoredStdin, env, "diff", "t-merge-1", "t-merge-2", "--file", f1, f2)
	if code != 0 || errOut != "" {
		t.Fatalf("multi-file diff: code=%d stderr=%q", code, errOut)
	}
	if strings.Contains(out, "MUST_NOT_APPEAR") || !strings.Contains(out, "DIFF") {
		t.Errorf("multi-file diff unexpected:\n%s", out)
	}
}

func TestE2EHeadlessControlSequenceSanitization(t *testing.T) {
	bin := buildTestBinary(t)
	env := headlessTestEnv(t)

	// Mix raw CSI/OSC52 and JSON-escaped \u001b CSI/OSC52 in message, service, and trace_id.
	dirtyInput := strings.Join([]string{
		"\x1b[31m" + `{"time":"2026-12-23T10:00:01.000Z","level":"error","service":"pay\u001b[32mment","msg":"boom \u001b]52;c;cHduZWQ=\u0007 clean","trace_id":"tr-clean-1","span_id":"s1","duration_ms":120}` + "\x1b[0m",
		`{"time":"2026-12-23T10:00:02.000Z","level":"info","service":"api\u001b]52;c;bad\u0007","msg":"ok \u001b[1mplain\u001b[0m","trace_id":"tr-clean-2","span_id":"s2","duration_ms":30}`,
	}, "\n") + "\n"

	invocations := [][]string{
		{"trace", "tr-clean-1"},
		{"trace", "tr-clean-1", "--json"},
		{"trace", "tr-clean-1", "--md"},
		{"diff", "tr-clean-2", "tr-clean-1"},
		{"diff", "tr-clean-2", "tr-clean-1", "--json"},
		{"diff", "tr-clean-2", "tr-clean-1", "--md"},
		{"errors"},
		{"errors", "--json"},
		{"errors", "--md"},
		{"stats"},
		{"stats", "--json"},
		{"stats", "--md"},
		{"filter"},
		{"filter", "--json"},
		{"filter", "--md"},
		{"--no-tui"},
		{"--no-tui", "--json"},
		{"--no-tui", "--md"},
	}

	for _, args := range invocations {
		label := strings.Join(args, " ")
		code, out, errOut := runHeadlessCLI(t, bin, dirtyInput, env, args...)
		if code != 0 || errOut != "" {
			t.Fatalf("%s: code=%d stderr=%q", label, code, errOut)
		}
		assertNoANSI(t, label, out)
		if strings.Contains(out, "]52;") || strings.Contains(out, "\\u001b") || strings.Contains(out, "\\u0007") {
			t.Fatalf("%s leaked control sequence payload:\n%s", label, out)
		}
	}
}

func TestE2EHeadlessExitCodes(t *testing.T) {
	bin := buildTestBinary(t)
	env := headlessTestEnv(t)
	spansFixture := filepath.Join("..", "..", "testdata", "spans.jsonl")
	missingFile := filepath.Join(t.TempDir(), "missing.jsonl")

	ambigFile := filepath.Join(t.TempDir(), "ambig.jsonl")
	writeTempFile(t, ambigFile, strings.Join([]string{
		`{"time":"2026-12-23T10:00:01Z","level":"info","service":"api","msg":"a","trace_id":"abc111"}`,
		`{"time":"2026-12-23T10:00:02Z","level":"info","service":"api","msg":"b","trace_id":"abc222"}`,
	}, "\n")+"\n")

	// Exit 0 cases (including zero matches and --fail-on-error with zero errors).
	for _, args := range [][]string{
		{"filter", "--svc", "nonexistent-service", spansFixture},
		{"errors", "--svc", "auth", "--fail-on-error", spansFixture},
		{"completion", "bash"},
	} {
		code, _, errOut := runHeadlessCLI(t, bin, "", env, args...)
		if code != 0 || errOut != "" {
			t.Errorf("exit 0 case %v: code=%d stderr=%q", args, code, errOut)
		}
	}

	// Exit 1: --fail-on-error with total_errors > 0 still writes stdout and has empty stderr.
	code, out, errOut := runHeadlessCLI(t, bin, "", env, "errors", "--fail-on-error", "--json", spansFixture)
	if code != 1 {
		t.Fatalf("errors --fail-on-error code = %d, want 1", code)
	}
	if errOut != "" {
		t.Errorf("errors --fail-on-error unexpected stderr: %q", errOut)
	}
	if !strings.Contains(out, `"total_errors": 3`) {
		t.Errorf("errors --fail-on-error did not emit JSON report to stdout:\n%s", out)
	}

	// Exit 1: runtime/I/O error on missing file.
	for _, args := range [][]string{
		{"trace", "a94f1c8e", missingFile},
		{"diff", "b102dead", "a94f1c8e", missingFile},
		{"errors", missingFile},
		{"stats", missingFile},
		{"filter", missingFile},
		{"--no-tui", missingFile},
	} {
		code, out, errOut := runHeadlessCLI(t, bin, "", env, args...)
		if code != 1 || out != "" || errOut == "" {
			t.Errorf("missing file %v: code=%d stdout=%q stderr=%q, want code=1", args, code, out, errOut)
		}
	}

	// Exit 2: not-found / ambiguous trace IDs (no usage dump).
	for _, args := range [][]string{
		{"trace", "deadbeef9999", spansFixture},
		{"trace", "abc", ambigFile},
		{"diff", "a94f1c8e", "deadbeef9999", spansFixture},
		{"diff", "abc", "abc111", ambigFile},
	} {
		code, out, errOut := runHeadlessCLI(t, bin, "", env, args...)
		if code != 2 || out != "" || errOut == "" || strings.Contains(errOut, "Usage:") {
			t.Errorf("not-found/ambiguous %v: code=%d stdout=%q stderr=%q, want code=2 without Usage", args, code, out, errOut)
		}
	}

	// Exit 2: CLI usage errors (with Usage: on stderr).
	for _, args := range [][]string{
		{"trace"},
		{"diff", "a94f1c8e"},
		{"completion"},
		{"completion", "csh"},
		{"completion", "bash", "extra"},
		{"completion", "bash", "--json"},
		{"stats", "--json", "--md", spansFixture},
		{"errors", "--since", "notaduration", spansFixture},
		{"errors", "--limit", "0", spansFixture},
		{"filter", "--expr", "status>=", spansFixture},
		{"filter", "--grep", "[", spansFixture},
		{"filter", "--min-delta", "-5", spansFixture},
		{"--no-tui", "--demo"},
		{"--no-tui", "--json", "--md", spansFixture},
		{"--unknown-headless-flag"},
		{"stats", "--unknown-flag", spansFixture},
	} {
		code, out, errOut := runHeadlessCLI(t, bin, "", env, args...)
		if code != 2 || out != "" || !strings.Contains(errOut, "Usage:") {
			t.Errorf("usage error %v: code=%d stdout=%q stderr=%q, want code=2 with Usage", args, code, out, errOut)
		}
	}
}

func TestE2EDependencyBoundariesRecursive(t *testing.T) {
	checkTree := func(rootDir string, forbidden []string) {
		t.Helper()
		fset := token.NewFileSet()
		err := filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			for _, imp := range f.Imports {
				impPath := strings.Trim(imp.Path.Value, `"`)
				for _, bad := range forbidden {
					if impPath == bad || strings.HasPrefix(impPath, bad+"/") {
						t.Errorf("%s imports forbidden package %q", path, impPath)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", rootDir, err)
		}
	}

	forbiddenDomain := []string{
		"charm.land/bubbletea",
		"charm.land/bubbles",
		"charm.land/lipgloss",
		"github.com/spf13/cobra",
		"github.com/spf13/pflag",
	}
	for _, pkg := range []string{"ingest", "parser", "store", "trace", "filter"} {
		checkTree(filepath.Join("..", "..", "internal", pkg), forbiddenDomain)
	}

	forbiddenRender := []string{
		"charm.land/bubbletea",
		"charm.land/bubbles",
		"github.com/spf13/cobra",
		"github.com/spf13/pflag",
		"github.com/aminshahid573/tracepipe/internal/ui",
	}
	checkTree(filepath.Join("..", "..", "internal", "render"), forbiddenRender)
}
