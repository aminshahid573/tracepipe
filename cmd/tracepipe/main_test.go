package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/demo"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui"
)

func TestParseFlagsDefaultsAndValid(t *testing.T) {
	cfg, err := parseFlags(nil)
	if err != nil {
		t.Fatalf("parseFlags(nil) err = %v", err)
	}
	if cfg.Buffer != store.DefaultMaxEntries {
		t.Errorf("Buffer = %d, want %d", cfg.Buffer, store.DefaultMaxEntries)
	}
	if cfg.MaxBytes != store.DefaultMaxBytes {
		t.Errorf("MaxBytes = %d, want %d", cfg.MaxBytes, store.DefaultMaxBytes)
	}
	if len(cfg.Files) != 0 {
		t.Errorf("Files = %v, want empty", cfg.Files)
	}
	if cfg.Theme != nil {
		t.Errorf("Theme = %v, want nil (auto) when --theme is omitted", cfg.Theme.Name())
	}

	cfg, err = parseFlags([]string{
		"--buffer", "500",
		"--max-bytes", "64MiB",
		"--theme", "GRUVBOX-DARK",
		"--file", "first.log",
		"--file=second.log",
		"third.log",
		"fourth.log",
	})
	if err != nil {
		t.Fatalf("parseFlags valid err = %v", err)
	}
	if cfg.Buffer != 500 {
		t.Errorf("Buffer = %d, want 500", cfg.Buffer)
	}
	if cfg.MaxBytes != 64<<20 {
		t.Errorf("MaxBytes = %d, want %d", cfg.MaxBytes, int64(64<<20))
	}
	if cfg.Theme == nil || cfg.Theme.Name() != "gruvbox-dark" {
		t.Errorf("Theme = %v, want gruvbox-dark", cfg.Theme)
	}
	wantFiles := []string{"first.log", "second.log", "third.log", "fourth.log"}
	if len(cfg.Files) != len(wantFiles) {
		t.Fatalf("Files = %v, want %v", cfg.Files, wantFiles)
	}
	for i := range wantFiles {
		if cfg.Files[i] != wantFiles[i] {
			t.Errorf("Files[%d] = %q, want %q", i, cfg.Files[i], wantFiles[i])
		}
	}
}

func TestParseFlagsHelpAndVersion(t *testing.T) {
	cfg, err := parseFlags([]string{"--help"})
	if err != nil || !cfg.ShowHelp {
		t.Fatalf("--help: cfg=%+v err=%v", cfg, err)
	}

	_, err = parseFlags([]string{"-h"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("-h: err = %v, want flag.ErrHelp", err)
	}

	cfg, err = parseFlags([]string{"--version"})
	if err != nil || !cfg.ShowVersion {
		t.Fatalf("--version: cfg=%+v err=%v", cfg, err)
	}
}

func TestParseFlagsErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"unknown flag", []string{"--nope"}},
		{"buffer zero", []string{"--buffer", "0"}},
		{"buffer negative", []string{"--buffer", "-5"}},
		{"buffer non-int", []string{"--buffer", "abc"}},
		{"max-bytes zero", []string{"--max-bytes", "0"}},
		{"max-bytes negative", []string{"--max-bytes", "-1"}},
		{"max-bytes bad unit", []string{"--max-bytes", "10XB"}},
		{"max-bytes empty", []string{"--max-bytes", ""}},
		{"max-bytes overflow", []string{"--max-bytes", "999999999999999TiB"}},
		{"empty file flag", []string{"--file", ""}},
		{"whitespace file flag", []string{"--file", "   "}},
		{"unknown theme", []string{"--theme", "solarized"}},
		{"removed crush id charmtone-panther", []string{"--theme", "charmtone-panther"}},
		{"removed crush id keanu", []string{"--theme", "keanu"}},
		{"removed crush id kitt", []string{"--theme", "kitt"}},
		{"empty theme", []string{"--theme", ""}},
		{"whitespace theme", []string{"--theme", "   "}},
		{"demo with positional file", []string{"--demo", "app.log"}},
		{"demo with --file flag", []string{"--demo", "--file", "app.log"}},
		{"demo with --follow", []string{"--demo", "--follow"}},
		{"no-tui with --follow", []string{"--no-tui", "--follow", "app.log"}},
		{"follow with no files", []string{"--follow"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseFlags(tc.args); err == nil {
				t.Fatalf("parseFlags(%v) succeeded, want error", tc.args)
			}
		})
	}
}

func TestParseByteSize(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"1", 1},
		{"65536", 65536},
		{"512B", 512},
		{"64K", 64 << 10},
		{"64KiB", 64 << 10},
		{"64KB", 64_000},
		{"128m", 128 << 20},
		{"128MiB", 128 << 20},
		{"128MB", 128_000_000},
		{"2G", 2 << 30},
		{"2GiB", 2 << 30},
		{"2GB", 2_000_000_000},
		{"1TiB", 1 << 40},
		{"1TB", 1_000_000_000_000},
		{"  32 MiB ", 32 << 20},
	}

	for _, tc := range cases {
		got, err := parseByteSize(tc.in)
		if err != nil {
			t.Errorf("parseByteSize(%q) err = %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parseByteSize(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}

	// Overflow boundary: MaxInt64 with "B" succeeds, with "K" overflows.
	if got, err := parseByteSize("9223372036854775807"); err != nil || got != math.MaxInt64 {
		t.Errorf("MaxInt64: got=%d err=%v", got, err)
	}
	if _, err := parseByteSize("9223372036854775807K"); err == nil {
		t.Error("MaxInt64*K should overflow")
	}
}

func TestRunHelpAndVersionWithoutTTY(t *testing.T) {
	cases := []struct {
		name         string
		args         []string
		wantContains []string
	}{
		{
			name:         "--help",
			args:         []string{"--help"},
			wantContains: []string{"Usage:", "--demo", "--file", "--buffer", "--max-bytes", "--theme", "tracepipe-conduit", "deckard", "nostromo", "gruvbox-dark", "no-color", "--help", "--version"},
		},
		{
			name:         "-h",
			args:         []string{"-h"},
			wantContains: []string{"Usage:", "--demo", "--file", "--buffer", "--max-bytes", "--theme", "--help", "--version"},
		},
		{
			name:         "--version",
			args:         []string{"--version"},
			wantContains: []string{"tracepipe " + version + "\n"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			deps := runtimeDeps{
				stdin:           strings.NewReader(""),
				stdinIsTerminal: func() bool { return true },
				stdout:          &out,
				stderr:          &errOut,
				openTTY: func() (*os.File, *os.File, error) {
					t.Fatal("openTTY must not be called for --help / --version")
					return nil, nil, errors.New("no tty")
				},
				runProgram: func(tea.Model, io.Reader, io.Writer) error {
					t.Fatal("runProgram must not be called")
					return nil
				},
			}

			code := run(tc.args, deps)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0 (stderr=%q)", code, errOut.String())
			}
			if errOut.Len() != 0 {
				t.Errorf("unexpected stderr: %q", errOut.String())
			}
			for _, sub := range tc.wantContains {
				if !strings.Contains(out.String(), sub) {
					t.Errorf("stdout missing %q:\n%s", sub, out.String())
				}
			}
		})
	}
}

func TestResolveVersion(t *testing.T) {
	infoWith := func(ver string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: ver}}
	}

	cases := []struct {
		name     string
		injected string
		info     *debug.BuildInfo
		want     string
	}{
		{
			name:     "injected tag overrides BuildInfo",
			injected: "v1.2.3",
			info:     infoWith("v0.9.0"),
			want:     "v1.2.3",
		},
		{
			name:     "injected tag wins when BuildInfo is nil",
			injected: "v1.0.0",
			info:     nil,
			want:     "v1.0.0",
		},
		{
			name:     "dev falls back to BuildInfo tag",
			injected: "dev",
			info:     infoWith("v1.0.0"),
			want:     "v1.0.0",
		},
		{
			name:     "empty injected falls back to BuildInfo tag",
			injected: "",
			info:     infoWith("v1.0.0"),
			want:     "v1.0.0",
		},
		{
			name:     "devel BuildInfo falls back to dev",
			injected: "dev",
			info:     infoWith("(devel)"),
			want:     "dev",
		},
		{
			name:     "empty BuildInfo version falls back to dev",
			injected: "",
			info:     infoWith(""),
			want:     "dev",
		},
		{
			name:     "nil BuildInfo with dev falls back to dev",
			injected: "dev",
			info:     nil,
			want:     "dev",
		},
		{
			name:     "local VCS build falls back to dev",
			injected: "dev",
			info: &debug.BuildInfo{
				Main: debug.Module{Version: "v0.0.0-20261225182937-497a1871c4dc+dirty"},
				Settings: []debug.BuildSetting{
					{Key: "vcs", Value: "git"},
				},
			},
			want: "dev",
		},
		{
			name:     "dirty version falls back to dev",
			injected: "dev",
			info:     infoWith("v1.0.0+dirty"),
			want:     "dev",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveVersion(tc.injected, tc.info); got != tc.want {
				t.Errorf("resolveVersion(%q, %+v) = %q, want %q", tc.injected, tc.info, got, tc.want)
			}
		})
	}
}

func TestRunVersionWithInjectedVersion(t *testing.T) {
	prev := version
	version = "v1.0.0"
	t.Cleanup(func() { version = prev })

	var out, errOut bytes.Buffer
	deps := runtimeDeps{
		stdin:           strings.NewReader(""),
		stdinIsTerminal: func() bool { return true },
		stdout:          &out,
		stderr:          &errOut,
		openTTY: func() (*os.File, *os.File, error) {
			t.Fatal("openTTY must not be called for --version")
			return nil, nil, nil
		},
		runProgram: func(tea.Model, io.Reader, io.Writer) error {
			t.Fatal("runProgram must not be called for --version")
			return nil
		},
	}

	if code := run([]string{"--version"}, deps); code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr=%q)", code, errOut.String())
	}
	if errOut.Len() != 0 {
		t.Errorf("unexpected stderr: %q", errOut.String())
	}
	if got := out.String(); got != "tracepipe v1.0.0\n" {
		t.Errorf("stdout = %q, want %q", got, "tracepipe v1.0.0\n")
	}
}

func TestRunUnknownFlagExits2(t *testing.T) {
	var out, errOut bytes.Buffer
	deps := runtimeDeps{
		stdin:           strings.NewReader(""),
		stdinIsTerminal: func() bool { return false },
		stdout:          &out,
		stderr:          &errOut,
		openTTY: func() (*os.File, *os.File, error) {
			t.Fatal("openTTY should not be called on unknown flag")
			return nil, nil, nil
		},
	}

	code := run([]string{"--does-not-exist"}, deps)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if out.Len() != 0 {
		t.Errorf("unexpected stdout: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "Usage:") || !strings.Contains(errOut.String(), "--max-bytes") {
		t.Errorf("stderr missing usage:\n%s", errOut.String())
	}
}

func TestRunNoFilesStdinIsTerminal(t *testing.T) {
	var out, errOut bytes.Buffer
	deps := runtimeDeps{
		stdin:           strings.NewReader(""),
		stdinIsTerminal: func() bool { return true },
		stdout:          &out,
		stderr:          &errOut,
		openTTY: func() (*os.File, *os.File, error) {
			t.Fatal("openTTY should not be called when no files and stdin is a terminal")
			return nil, nil, nil
		},
	}

	code := run(nil, deps)
	if code == 0 {
		t.Fatal("expected non-zero exit code when no files and stdin is a terminal")
	}
	if !strings.Contains(errOut.String(), "Usage:") {
		t.Errorf("stderr should contain usage, got:\n%s", errOut.String())
	}
}

func TestRunNoTTYError(t *testing.T) {
	slogFixture := filepath.Join("..", "..", "testdata", "slog.jsonl")

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"stdin mode", nil},
		{"file mode", []string{slogFixture}},
		{"demo mode", []string{"--demo"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			deps := runtimeDeps{
				stdin:           strings.NewReader(`{"msg":"hi"}` + "\n"),
				stdinIsTerminal: func() bool { return false },
				stdout:          &out,
				stderr:          &errOut,
				openTTY: func() (*os.File, *os.File, error) {
					return nil, nil, errors.New("open /dev/tty: no such device or address")
				},
				runProgram: func(tea.Model, io.Reader, io.Writer) error {
					t.Fatal("runProgram must not be called when OpenTTY fails")
					return nil
				},
			}

			code := run(tc.args, deps)
			if code == 0 {
				t.Fatal("expected non-zero exit code when OpenTTY fails")
			}
			if !strings.Contains(errOut.String(), "TTY") {
				t.Errorf("stderr should clearly mention TTY, got:\n%s", errOut.String())
			}
		})
	}
}

func TestRunOpenFilesError(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.log")

	for _, arg := range []string{missing, dir} {
		var errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:           strings.NewReader(""),
			stdinIsTerminal: func() bool { return true },
			stdout:          io.Discard,
			stderr:          &errOut,
			openTTY: func() (*os.File, *os.File, error) {
				t.Fatal("openTTY should not be called if file open fails")
				return nil, nil, nil
			},
		}
		code := run([]string{arg}, deps)
		if code == 0 {
			t.Fatalf("run(%q) exit code = 0, want non-zero", arg)
		}
		if errOut.Len() == 0 {
			t.Fatalf("run(%q) wrote nothing to stderr", arg)
		}
	}
}

func TestRunClosesTTYFilesOnEveryExitPath(t *testing.T) {
	cases := []struct {
		name     string
		sameFile bool
		runErr   error
		wantCode int
	}{
		{"normal exit distinct fds", false, nil, 0},
		{"normal exit shared fd", true, nil, 0},
		{"interrupted exit", false, tea.ErrInterrupted, 0},
		{"program error", false, errors.New("render boom"), 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inR, inW, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer inW.Close()

			var outR, outW *os.File
			ttyIn := inR
			ttyOut := inR
			if !tc.sameFile {
				outR, outW, err = os.Pipe()
				if err != nil {
					inR.Close()
					t.Fatal(err)
				}
				defer outR.Close()
				ttyOut = outW
			}

			var errOut bytes.Buffer
			deps := runtimeDeps{
				stdin:           strings.NewReader(`{"msg":"ok"}` + "\n"),
				stdinIsTerminal: func() bool { return false },
				stdout:          io.Discard,
				stderr:          &errOut,
				openTTY: func() (*os.File, *os.File, error) {
					return ttyIn, ttyOut, nil
				},
				runProgram: func(tea.Model, io.Reader, io.Writer) error {
					return tc.runErr
				},
			}

			code := run(nil, deps)
			if code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d (stderr=%q)", code, tc.wantCode, errOut.String())
			}

			// Verify run() closed both ttyIn and ttyOut.
			if err := ttyIn.Close(); !errors.Is(err, os.ErrClosed) {
				t.Errorf("ttyIn was not closed by run(): Close() err = %v", err)
			}
			if !tc.sameFile {
				if err := ttyOut.Close(); !errors.Is(err, os.ErrClosed) {
					t.Errorf("ttyOut was not closed by run(): Close() err = %v", err)
				}
			}
		})
	}
}

func TestRunStdinModeIngestsAndStaysOpenAfterEOF(t *testing.T) {
	input := strings.Join([]string{
		`{"time":"2026-12-23T10:00:01Z","level":"INFO","service":"api","msg":"started","trace_id":"tr-1"}`,
		`{"time":"2026-12-23T10:00:02Z","level":"ERROR","service":"api","msg":"boom","trace_id":"tr-1"}`,
		`panic: nil pointer`,
		`goroutine 1 [running]:`,
		`main.handle()`,
		"\t/app/main.go:42 +0x10",
		`raw plain line`,
	}, "\n") + "\n"

	var finalModel ui.Model
	var gotEntries []store.StoredEntry
	deps := newTestDeps(t, strings.NewReader(input), false, func(m tea.Model, _, _ io.Writer) error {
		finalModel = driveUntilEOF(t, m.(ui.Model))
		gotEntries = finalModel.Store().Slice(0, finalModel.Store().Len())
		return nil
	})

	if code := run(nil, deps); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !finalModel.EOF() {
		t.Fatal("expected model to observe EOF")
	}
	if finalModel.Quitting() {
		t.Fatal("model must stay open after EOF")
	}
	if finalModel.IngestErr() != "" {
		t.Fatalf("unexpected ingest error: %q", finalModel.IngestErr())
	}
	if len(gotEntries) != 3 {
		t.Fatalf("got %d entries, want 3 (2 JSON + 1 raw, with panic grouped onto second JSON)", len(gotEntries))
	}
	if gotEntries[1].Entry.Stack == "" {
		t.Error("expected Go panic stack trace grouped onto second entry")
	}
	if gotEntries[2].Entry.Message != "raw plain line" {
		t.Errorf("entry[2].Message = %q, want %q", gotEntries[2].Entry.Message, "raw plain line")
	}
}

func TestRunStdinModeCancelUnblocksPollablePipe(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()

	// Write one line and intentionally keep pw open so stdin blocks in Read.
	if _, err := pw.WriteString(`{"msg":"live"}` + "\n"); err != nil {
		t.Fatal(err)
	}

	deps := newTestDeps(t, pr, false, func(m tea.Model, _, _ io.Writer) error {
		// Simulate immediate user quit while stdin is still open and blocked.
		return nil
	})

	done := make(chan int, 1)
	go func() {
		done <- run(nil, deps)
	}()

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run() blocked on open stdin pipe after UI quit")
	}
}

func TestRunStdinModeIdleFlushesPendingRecord(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()

	// Write a single log line and keep pw open (no second line, no EOF).
	// The idle flush timer must flush this pending grouped record into Store.
	if _, err := pw.WriteString(`{"level":"INFO","service":"api","msg":"single-live-line"}` + "\n"); err != nil {
		t.Fatal(err)
	}

	var gotEntries []store.StoredEntry
	deps := newTestDeps(t, pr, false, func(m tea.Model, _, _ io.Writer) error {
		st := m.(ui.Model).Store()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if st.Len() >= 1 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if st.Len() != 1 {
			t.Fatalf("expected 1 idle-flushed entry while stdin is still open, got %d", st.Len())
		}

		// Now write a burst with a Go panic and close pw; multiline grouping must still attach the stack.
		burst := strings.Join([]string{
			`{"level":"ERROR","service":"api","msg":"crash"}`,
			`panic: boom`,
			`goroutine 1 [running]:`,
			`main.handle()`,
			"\t/app/main.go:10 +0x1",
		}, "\n") + "\n"
		if _, err := pw.WriteString(burst); err != nil {
			t.Fatalf("write burst: %v", err)
		}
		_ = pw.Close()

		final := driveUntilEOF(t, m.(ui.Model))
		gotEntries = final.Store().Slice(0, final.Store().Len())
		return nil
	})

	if code := run(nil, deps); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if len(gotEntries) != 2 {
		t.Fatalf("got %d entries, want 2 (1 idle-flushed + 1 panic-grouped)", len(gotEntries))
	}
	if gotEntries[0].Entry.Message != "single-live-line" {
		t.Errorf("entry[0].Message = %q, want single-live-line", gotEntries[0].Entry.Message)
	}
	if gotEntries[1].Entry.Message != "crash" || gotEntries[1].Entry.Stack == "" {
		t.Errorf("entry[1] = (msg=%q stack=%q), want crash with grouped stack",
			gotEntries[1].Entry.Message, gotEntries[1].Entry.Stack)
	}
}

type failOnReadReader struct {
	t *testing.T
}

func (f failOnReadReader) Read([]byte) (int, error) {
	f.t.Error("stdin must be ignored when input files are given")
	return 0, io.EOF
}

func TestRunFileModeIgnoresStdinAndMergeOrderFlagBeforePositional(t *testing.T) {
	dir := t.TempDir()

	// Three files testing:
	// 1. Leading untimestamped entries: tie broken by input order (--file before positional).
	// 2. Chronological ordering across files.
	// 3. Equal timestamps: tie broken by input order (--file f1, --file f2, positional f3).
	f1 := filepath.Join(dir, "f1.jsonl")
	f2 := filepath.Join(dir, "f2.jsonl")
	f3 := filepath.Join(dir, "f3.jsonl")

	writeTempFile(t, f1, strings.Join([]string{
		`untime-f1`,
		`{"time":"2026-12-23T10:00:02Z","msg":"same-ts-f1"}`,
		`{"time":"2026-12-23T10:00:05Z","msg":"late-f1"}`,
	}, "\n")+"\n")

	writeTempFile(t, f2, strings.Join([]string{
		`untime-f2`,
		`{"time":"2026-12-23T10:00:01Z","msg":"early-f2"}`,
		`{"time":"2026-12-23T10:00:02Z","msg":"same-ts-f2"}`,
	}, "\n")+"\n")

	writeTempFile(t, f3, strings.Join([]string{
		`untime-f3`,
		`{"time":"2026-12-23T10:00:02Z","msg":"same-ts-f3"}`,
		`{"time":"2026-12-23T10:00:03Z","msg":"mid-f3"}`,
	}, "\n")+"\n")

	var gotEntries []store.StoredEntry
	// Pass stdinIsTerminal=true AND failOnReadReader to prove stdin is ignored.
	deps := newTestDeps(t, failOnReadReader{t: t}, true, func(m tea.Model, _, _ io.Writer) error {
		final := driveUntilEOF(t, m.(ui.Model))
		gotEntries = final.Store().Slice(0, final.Store().Len())
		return nil
	})

	args := []string{"--file", f1, "--file", f2, f3}
	if code := run(args, deps); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}

	wantOrder := []string{
		"untime-f1",
		"untime-f2",
		"untime-f3",
		"early-f2",
		"same-ts-f1",
		"same-ts-f2",
		"same-ts-f3",
		"mid-f3",
		"late-f1",
	}
	if len(gotEntries) != len(wantOrder) {
		t.Fatalf("got %d entries, want %d", len(gotEntries), len(wantOrder))
	}
	for i, want := range wantOrder {
		if got := gotEntries[i].Entry.Message; got != want {
			t.Errorf("entry[%d].Message = %q, want %q", i, got, want)
		}
	}
}

func TestRunBufferAndMaxBytesFlagsWiredIntoStore(t *testing.T) {
	t.Run("--buffer caps live entries", func(t *testing.T) {
		var b strings.Builder
		for i := 0; i < 10; i++ {
			b.WriteString(`{"msg":"entry"}` + "\n")
		}

		var stats store.Stats
		deps := newTestDeps(t, strings.NewReader(b.String()), false, func(m tea.Model, _, _ io.Writer) error {
			final := driveUntilEOF(t, m.(ui.Model))
			stats = final.Store().Stats()
			return nil
		})

		if code := run([]string{"--buffer", "3"}, deps); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if stats.TotalIngested != 10 {
			t.Errorf("TotalIngested = %d, want 10", stats.TotalIngested)
		}
		if stats.LiveEntries != 3 {
			t.Errorf("LiveEntries = %d, want 3", stats.LiveEntries)
		}
		if stats.EvictedByCount != 7 {
			t.Errorf("EvictedByCount = %d, want 7", stats.EvictedByCount)
		}
	})

	t.Run("--max-bytes caps ring buffer memory", func(t *testing.T) {
		payload := strings.Repeat("x", 1024)
		var b strings.Builder
		for i := 0; i < 10; i++ {
			b.WriteString(`{"msg":"` + payload + `"}` + "\n")
		}

		var stats store.Stats
		deps := newTestDeps(t, strings.NewReader(b.String()), false, func(m tea.Model, _, _ io.Writer) error {
			final := driveUntilEOF(t, m.(ui.Model))
			stats = final.Store().Stats()
			return nil
		})

		if code := run([]string{"--buffer", "100", "--max-bytes", "4KiB"}, deps); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if stats.TotalIngested != 10 {
			t.Errorf("TotalIngested = %d, want 10", stats.TotalIngested)
		}
		if stats.EvictedByBytes == 0 {
			t.Errorf("expected EvictedByBytes > 0, got stats=%+v", stats)
		}
		if stats.LiveBytes > 4<<10 {
			t.Errorf("LiveBytes = %d, want <= %d", stats.LiveBytes, 4<<10)
		}
	})
}

func TestRunThemeFlagPrecedenceAndAllBuiltins(t *testing.T) {
	allNames := append(append([]string(nil), theme.BuiltinNames()...), "no-color")
	for _, name := range allNames {
		t.Run("flag_"+name, func(t *testing.T) {
			t.Setenv("NO_COLOR", "")
			var gotTheme theme.Theme
			deps := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
				gotTheme = m.(ui.Model).Theme()
				return nil
			})
			if code := run([]string{"--theme", name}, deps); code != 0 {
				t.Fatalf("run(--theme %s) exit code = %d, want 0", name, code)
			}
			if gotTheme.Name() != name {
				t.Errorf("model theme = %q, want %q", gotTheme.Name(), name)
			}
		})
	}

	t.Run("explicit --theme overrides NO_COLOR env", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		var gotTheme theme.Theme
		deps := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
			gotTheme = m.(ui.Model).Theme()
			return nil
		})
		if code := run([]string{"--theme", "nostromo"}, deps); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if gotTheme.Name() != "nostromo" || gotTheme.IsNoColor() {
			t.Fatalf("expected --theme nostromo to win over NO_COLOR=1, got %q (noColor=%v)", gotTheme.Name(), gotTheme.IsNoColor())
		}
	})

	t.Run("envWithoutNoColor strips NO_COLOR for explicit color themes", func(t *testing.T) {
		in := []string{"TERM=xterm-256color", "NO_COLOR=1", "COLORTERM=truecolor", "NO_COLOR="}
		got := envWithoutNoColor(in)
		if len(got) != 2 || got[0] != "TERM=xterm-256color" || got[1] != "COLORTERM=truecolor" {
			t.Fatalf("envWithoutNoColor = %v, want [TERM=xterm-256color COLORTERM=truecolor]", got)
		}
	})

	t.Run("omitted --theme respects NO_COLOR env", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		var gotTheme theme.Theme
		deps := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
			gotTheme = m.(ui.Model).Theme()
			return nil
		})
		if code := run(nil, deps); code != 0 {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if !gotTheme.IsNoColor() {
			t.Fatalf("expected NO_COLOR=1 to select no-color when --theme omitted, got %q", gotTheme.Name())
		}
	})

	t.Run("unknown --theme exits 2 with usage", func(t *testing.T) {
		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:           strings.NewReader(`{"msg":"hi"}` + "\n"),
			stdinIsTerminal: func() bool { return false },
			stdout:          &out,
			stderr:          &errOut,
			openTTY: func() (*os.File, *os.File, error) {
				t.Fatal("openTTY must not be called on invalid --theme")
				return nil, nil, nil
			},
		}
		if code := run([]string{"--theme", "nope"}, deps); code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		if !strings.Contains(errOut.String(), "unknown theme") || !strings.Contains(errOut.String(), "Usage:") {
			t.Errorf("stderr missing error/usage:\n%s", errOut.String())
		}
	})
}

func TestRunASCIIFlagPrecedenceAndOrthogonalToNoColor(t *testing.T) {
	// --help documents --ascii.
	var helpBuf bytes.Buffer
	writeUsage(&helpBuf)
	if !strings.Contains(helpBuf.String(), "--ascii") {
		t.Fatalf("usage missing --ascii flag:\n%s", helpBuf.String())
	}

	cases := []struct {
		name        string
		args        []string
		env         map[string]string
		wantASCII   bool
		wantNoColor bool
		wantTheme   string
		wantDisplay string
	}{
		{
			name:        "explicit --ascii overrides TRACEPIPE_ASCII=0 and utf8",
			args:        []string{"--ascii"},
			env:         map[string]string{"TRACEPIPE_ASCII": "0", "TERM": "xterm-256color", "LANG": "en_US.UTF-8"},
			wantASCII:   true,
			wantNoColor: false,
			wantTheme:   "tracepipe-conduit",
			wantDisplay: "Tracepipe Conduit",
		},
		{
			name:        "explicit --ascii=false overrides TRACEPIPE_ASCII=1 dumb TERM and C locale",
			args:        []string{"--ascii=false"},
			env:         map[string]string{"TRACEPIPE_ASCII": "1", "TERM": "dumb", "LC_ALL": "C"},
			wantASCII:   false,
			wantNoColor: false,
			wantTheme:   "tracepipe-conduit",
			wantDisplay: "Tracepipe Conduit",
		},
		{
			name:        "TRACEPIPE_ASCII=1 overrides utf8 and xterm",
			env:         map[string]string{"TRACEPIPE_ASCII": "1", "TERM": "xterm-256color", "LANG": "en_US.UTF-8"},
			wantASCII:   true,
			wantNoColor: false,
			wantTheme:   "tracepipe-conduit",
			wantDisplay: "Tracepipe Conduit",
		},
		{
			name:        "TRACEPIPE_ASCII=0 overrides dumb TERM and C locale",
			env:         map[string]string{"TRACEPIPE_ASCII": "0", "TERM": "dumb", "LC_ALL": "C"},
			wantASCII:   false,
			wantNoColor: false,
			wantTheme:   "tracepipe-conduit",
			wantDisplay: "Tracepipe Conduit",
		},
		{
			name:        "auto-detect enables ASCII on TERM=dumb",
			env:         map[string]string{"TERM": "dumb", "LANG": "en_US.UTF-8"},
			wantASCII:   true,
			wantNoColor: false,
			wantTheme:   "tracepipe-conduit",
			wantDisplay: "Tracepipe Conduit",
		},
		{
			name:        "auto-detect enables ASCII on non-UTF-8 locale",
			env:         map[string]string{"TERM": "xterm-256color", "LC_ALL": "C"},
			wantASCII:   true,
			wantNoColor: false,
			wantTheme:   "tracepipe-conduit",
			wantDisplay: "Tracepipe Conduit",
		},
		{
			name:        "auto-detect stays Unicode on xterm-256color + UTF-8",
			env:         map[string]string{"TERM": "xterm-256color", "LANG": "en_US.UTF-8"},
			wantASCII:   false,
			wantNoColor: false,
			wantTheme:   "tracepipe-conduit",
			wantDisplay: "Tracepipe Conduit",
		},
		{
			name:        "ASCII orthogonal to NO_COLOR (both active)",
			args:        []string{"--ascii"},
			env:         map[string]string{"NO_COLOR": "1", "TERM": "xterm-256color", "LANG": "en_US.UTF-8"},
			wantASCII:   true,
			wantNoColor: true,
			wantTheme:   "no-color",
			wantDisplay: "No Color",
		},
		{
			name:        "--theme rose-pine --ascii keeps canonical ID and ASCII display name",
			args:        []string{"--theme", "rose-pine", "--ascii"},
			env:         map[string]string{"TERM": "xterm-256color", "LANG": "en_US.UTF-8"},
			wantASCII:   true,
			wantNoColor: false,
			wantTheme:   "rose-pine",
			wantDisplay: "Rose Pine",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range []string{"NO_COLOR", "TRACEPIPE_ASCII", "TERM", "LC_ALL", "LC_CTYPE", "LANG"} {
				t.Setenv(k, tc.env[k])
			}
			var got theme.Theme
			deps := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
				got = m.(ui.Model).Theme()
				return nil
			})
			if code := run(tc.args, deps); code != 0 {
				t.Fatalf("run(%v) exit code = %d, want 0", tc.args, code)
			}
			if got.IsASCII() != tc.wantASCII {
				t.Errorf("IsASCII() = %v, want %v", got.IsASCII(), tc.wantASCII)
			}
			if got.IsNoColor() != tc.wantNoColor {
				t.Errorf("IsNoColor() = %v, want %v", got.IsNoColor(), tc.wantNoColor)
			}
			if got.Name() != tc.wantTheme {
				t.Errorf("Name() = %q, want %q", got.Name(), tc.wantTheme)
			}
			if got.DisplayName() != tc.wantDisplay {
				t.Errorf("DisplayName() = %q, want %q", got.DisplayName(), tc.wantDisplay)
			}
		})
	}
}

func countDemoBackfillEntries() int {
	g := demo.New(demo.Config{Seed: 1})
	grouper := ingest.NewGrouper()
	var lineNum int64
	count := 0
	for _, lines := range g.InitialBatches() {
		for _, raw := range lines {
			lineNum++
			line := ingest.Line{
				Text:    ingest.StripLineControl(raw),
				Raw:     raw,
				LineNum: lineNum,
			}
			count += len(grouper.Push(line))
		}
		count += len(grouper.Flush())
	}
	return count
}

func TestRunDemoModeAllowsTerminalStdinAndPopulatesStoreFast(t *testing.T) {
	// Compute the exact grouped entry count of the 22-trace initial backfill
	// before starting the startup timer so we wait for all backfill entries
	// (including the second-to-last trace's grouped Go panic stack) rather than
	// snapshotting a partial IngestQueue.drainLoop flush.
	wantEntries := countDemoBackfillEntries()
	if wantEntries < 80 {
		t.Fatalf("countDemoBackfillEntries() = %d, want >= 80", wantEntries)
	}

	start := time.Now()
	var (
		gotMode    ui.SourceMode
		gotEOF     bool
		gotTheme   theme.Theme
		gotASCII   bool
		gotEntries []store.StoredEntry
		populateAt time.Duration
	)

	// Pass stdinIsTerminal=true and failOnReadReader to prove --demo works when
	// stdin is a terminal and ignores stdin completely.
	deps := newTestDeps(t, failOnReadReader{t: t}, true, func(m tea.Model, _, _ io.Writer) error {
		um := m.(ui.Model)
		gotMode = um.Mode()
		gotEOF = um.EOF()
		gotTheme = um.Theme()
		gotASCII = um.Theme().IsASCII()

		st := um.Store()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if st.Len() >= wantEntries {
				populateAt = time.Since(start)
				break
			}
			time.Sleep(time.Millisecond)
		}
		gotEntries = st.Slice(0, st.Len())
		return nil
	})

	if code := run([]string{"--demo", "--theme", "nostromo", "--ascii"}, deps); code != 0 {
		t.Fatalf("run(--demo) exit code = %d, want 0", code)
	}
	if gotMode != ui.ModeDemo {
		t.Errorf("model mode = %v, want %v", gotMode, ui.ModeDemo)
	}
	if gotEOF {
		t.Error("expected --demo to stream live (EOF == false)")
	}
	if gotTheme.Name() != "nostromo" || !gotASCII {
		t.Errorf("theme = (%q, ascii=%v), want (nostromo, true)", gotTheme.Name(), gotASCII)
	}
	if populateAt == 0 || populateAt >= 100*time.Millisecond {
		t.Errorf("demo store population took %v (entries=%d), want < 100ms", populateAt, len(gotEntries))
	}

	seenSvc := make(map[string]bool)
	var sawErr, sawSlow, sawStack bool
	for _, se := range gotEntries {
		e := se.Entry
		seenSvc[e.Service] = true
		if e.Level == parser.LevelError {
			sawErr = true
		}
		if e.HasDuration && e.Duration > 500*time.Millisecond {
			sawSlow = true
		}
		if e.Stack != "" {
			sawStack = true
		}
	}
	for _, svc := range demo.Services {
		if !seenSvc[svc] {
			t.Errorf("demo store missing service %q", svc)
		}
	}
	if !sawErr {
		t.Error("demo store missing ERROR entries")
	}
	if !sawSlow {
		t.Error("demo store missing slow (>500ms) spans")
	}
	if !sawStack {
		t.Error("demo store missing grouped Go panic stack (Entry.Stack)")
	}
}

func TestRunDemoWithFilesExits2(t *testing.T) {
	cases := [][]string{
		{"--demo", "app.log"},
		{"--demo", "--file", "app.log"},
	}
	for _, args := range cases {
		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:           strings.NewReader(""),
			stdinIsTerminal: func() bool { return true },
			stdout:          &out,
			stderr:          &errOut,
			openTTY: func() (*os.File, *os.File, error) {
				t.Fatal("openTTY must not be called when --demo is combined with files")
				return nil, nil, nil
			},
		}
		if code := run(args, deps); code != 2 {
			t.Fatalf("run(%v) exit code = %d, want 2", args, code)
		}
		if !strings.Contains(errOut.String(), "--demo") || !strings.Contains(errOut.String(), "Usage:") {
			t.Errorf("stderr for %v missing error/usage:\n%s", args, errOut.String())
		}
	}
}

func TestIsTerminalFileNonTerminals(t *testing.T) {
	if isTerminalFile(nil) {
		t.Error("nil file must not be detected as terminal")
	}

	devNull, err := os.Open(os.DevNull)
	if err == nil {
		defer devNull.Close()
		if isTerminalFile(devNull) {
			t.Errorf("%s must not be detected as terminal", os.DevNull)
		}
	}

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()
	if isTerminalFile(pr) || isTerminalFile(pw) {
		t.Error("pipe fd must not be detected as terminal")
	}
}

func newTestDeps(
	t *testing.T,
	stdin io.Reader,
	stdinIsTerm bool,
	runFn func(m tea.Model, in io.Writer, out io.Writer) error,
) runtimeDeps {
	t.Helper()
	var errOut bytes.Buffer
	t.Cleanup(func() {
		if errOut.Len() > 0 && t.Failed() {
			t.Logf("stderr:\n%s", errOut.String())
		}
	})
	return runtimeDeps{
		stdin:           stdin,
		stdinIsTerminal: func() bool { return stdinIsTerm },
		stdout:          io.Discard,
		stderr:          &errOut,
		openTTY: func() (*os.File, *os.File, error) {
			f, err := os.CreateTemp(t.TempDir(), "fake-tty-*")
			if err != nil {
				return nil, nil, err
			}
			return f, f, nil
		},
		runProgram: func(m tea.Model, _ io.Reader, out io.Writer) error {
			return runFn(m, out, out)
		},
	}
}

func driveUntilEOF(t *testing.T, m ui.Model) ui.Model {
	t.Helper()
	initCmd := m.Init()
	batch, ok := initCmd().(tea.BatchMsg)
	if !ok || len(batch) < 3 {
		t.Fatalf("unexpected Init batch: %#v", initCmd)
	}

	// Wait directly on the ingest-done cmd (batch[2]), which fires only after
	// all entries are flushed into Store.
	doneMsg := batch[2]()
	next, cmd := m.Update(doneMsg)
	if cmd != nil {
		t.Fatalf("IngestDoneMsg returned unexpected cmd: %v", cmd)
	}
	return next.(ui.Model)
}

func writeTempFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestRunLoadsSavedConfigAndRespectsThemeFlagOverride(t *testing.T) {
	t.Setenv("NO_COLOR", "")

	t.Run("applies saved theme, context_radius, time_zone, and transparent on startup", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "tracepipe", "config.toml")
		if err := config.Save(cfgPath, config.Config{
			Theme:         "gruvbox-dark",
			ContextRadius: 12,
			TimeZone:      config.TimeZoneUTC,
			Transparent:   true,
		}); err != nil {
			t.Fatalf("config.Save err = %v", err)
		}

		var gotModel ui.Model
		deps := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
			gotModel = m.(ui.Model)
			return nil
		})
		deps.configPath = func() (string, error) { return cfgPath, nil }

		if code := run(nil, deps); code != 0 {
			t.Fatalf("run exit code = %d, want 0", code)
		}
		if gotModel.Theme().Name() != "gruvbox-dark" {
			t.Errorf("Theme = %q, want gruvbox-dark", gotModel.Theme().Name())
		}
		if gotModel.SavedTheme() != "gruvbox-dark" {
			t.Errorf("SavedTheme = %q, want gruvbox-dark", gotModel.SavedTheme())
		}
		if gotModel.ContextRadius() != 12 {
			t.Errorf("ContextRadius = %d, want 12", gotModel.ContextRadius())
		}
		if gotModel.TimeZone() != config.TimeZoneUTC {
			t.Errorf("TimeZone = %q, want utc", gotModel.TimeZone())
		}
		if !gotModel.Transparent() || !gotModel.Theme().IsTransparent() {
			t.Errorf("Transparent = (%v, %v), want (true, true)", gotModel.Transparent(), gotModel.Theme().IsTransparent())
		}

		// Preserves transparent with --theme and --ascii flags.
		var overrideModel ui.Model
		deps2 := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
			overrideModel = m.(ui.Model)
			return nil
		})
		deps2.configPath = func() (string, error) { return cfgPath, nil }
		if code := run([]string{"--theme", "deckard", "--ascii"}, deps2); code != 0 {
			t.Fatalf("run --theme --ascii exit code = %d, want 0", code)
		}
		if overrideModel.Theme().Name() != "deckard" || !overrideModel.Theme().IsASCII() || !overrideModel.Theme().IsTransparent() {
			t.Errorf("override flags: name=%q ascii=%v transparent=%v",
				overrideModel.Theme().Name(), overrideModel.Theme().IsASCII(), overrideModel.Theme().IsTransparent())
		}

		// Preserves NO_COLOR alongside transparent.
		t.Setenv("NO_COLOR", "1")
		var ncModel ui.Model
		deps3 := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
			ncModel = m.(ui.Model)
			return nil
		})
		deps3.configPath = func() (string, error) { return cfgPath, nil }
		if code := run(nil, deps3); code != 0 {
			t.Fatalf("run NO_COLOR exit code = %d, want 0", code)
		}
		if !ncModel.Theme().IsNoColor() || !ncModel.Theme().IsTransparent() {
			t.Errorf("NO_COLOR + transparent: noColor=%v transparent=%v",
				ncModel.Theme().IsNoColor(), ncModel.Theme().IsTransparent())
		}
		t.Setenv("NO_COLOR", "")
	})

	t.Run("--theme overrides saved theme for that run without rewriting config.toml", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "tracepipe", "config.toml")
		saved := config.Config{
			Theme:         "gruvbox-dark",
			ContextRadius: 9,
			TimeZone:      config.TimeZoneUTC,
		}
		if err := config.Save(cfgPath, saved); err != nil {
			t.Fatalf("config.Save err = %v", err)
		}
		beforeBytes, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}

		var gotModel ui.Model
		deps := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
			gotModel = m.(ui.Model)
			return nil
		})
		deps.configPath = func() (string, error) { return cfgPath, nil }

		if code := run([]string{"--theme", "deckard"}, deps); code != 0 {
			t.Fatalf("run exit code = %d, want 0", code)
		}
		if gotModel.Theme().Name() != "deckard" {
			t.Errorf("Theme = %q, want deckard", gotModel.Theme().Name())
		}
		if gotModel.SavedTheme() != "gruvbox-dark" {
			t.Errorf("SavedTheme = %q, want gruvbox-dark", gotModel.SavedTheme())
		}
		afterBytes, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(afterBytes) != string(beforeBytes) {
			t.Errorf("--theme modified config.toml:\nbefore:\n%s\nafter:\n%s", beforeBytes, afterBytes)
		}
	})

	t.Run("missing or corrupt config falls back silently to defaults", func(t *testing.T) {
		corruptPath := filepath.Join(t.TempDir(), "corrupt.toml")
		writeTempFile(t, corruptPath, "theme = \"does-not-exist\"\ncontext_radius = -9\ntime_zone = \"venus\"\n")

		var gotModel ui.Model
		deps := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
			gotModel = m.(ui.Model)
			return nil
		})
		deps.configPath = func() (string, error) { return corruptPath, nil }

		if code := run(nil, deps); code != 0 {
			t.Fatalf("run exit code = %d, want 0", code)
		}
		if gotModel.Theme().Name() != "tracepipe-conduit" {
			t.Errorf("Theme = %q, want tracepipe-conduit", gotModel.Theme().Name())
		}
		if gotModel.SavedTheme() != "" {
			t.Errorf("SavedTheme = %q, want empty", gotModel.SavedTheme())
		}
		if gotModel.ContextRadius() != config.DefaultContextRadius {
			t.Errorf("ContextRadius = %d, want %d", gotModel.ContextRadius(), config.DefaultContextRadius)
		}
		if gotModel.TimeZone() != config.TimeZoneLocal {
			t.Errorf("TimeZone = %q, want local", gotModel.TimeZone())
		}
	})
}

func TestRunCustomThemesStartupConfigAndThemeFlag(t *testing.T) {
	t.Setenv("NO_COLOR", "")

	baseDir := t.TempDir()
	cfgPath := filepath.Join(baseDir, "config.toml")
	themesDir := filepath.Join(baseDir, "themes")
	if err := os.MkdirAll(themesDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Write one valid custom theme, one invalid hex file, and one built-in collision.
	writeTempFile(t, filepath.Join(themesDir, "aurora.toml"), "primary = \"#0af\"\nbg_base = \"#101820\"\n")
	writeTempFile(t, filepath.Join(themesDir, "broken.toml"), "primary = \"not-hex\"\n")
	writeTempFile(t, filepath.Join(themesDir, "deckard.toml"), "primary = \"#112233\"\n")

	if err := config.Save(cfgPath, config.Config{
		Theme:         "aurora",
		ContextRadius: 7,
		TimeZone:      config.TimeZoneLocal,
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("loads saved custom theme from config.toml on startup", func(t *testing.T) {
		var gotModel ui.Model
		deps := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
			gotModel = m.(ui.Model)
			return nil
		})
		deps.configPath = func() (string, error) { return cfgPath, nil }
		deps.themesDir = func() (string, error) { return themesDir, nil }

		if code := run(nil, deps); code != 0 {
			t.Fatalf("run exit code = %d, want 0", code)
		}
		if gotModel.Theme().Name() != "aurora" || !gotModel.Theme().IsCustom() {
			t.Fatalf("startup Theme = (%q, custom=%v), want (aurora, true)", gotModel.Theme().Name(), gotModel.Theme().IsCustom())
		}
		if gotModel.SavedTheme() != "aurora" {
			t.Errorf("SavedTheme = %q, want aurora", gotModel.SavedTheme())
		}
		if theme.FormatHexColor(gotModel.Theme().Palette.Primary) != "#00AAFF" {
			t.Errorf("Primary = %s, want #00AAFF", theme.FormatHexColor(gotModel.Theme().Palette.Primary))
		}
		if len(gotModel.CustomThemes()) != 1 || gotModel.CustomThemes()[0].Name() != "aurora" {
			t.Errorf("CustomThemes = %v, want only [aurora]", gotModel.CustomThemes())
		}
	})

	t.Run("--theme selects custom theme without rewriting config.toml", func(t *testing.T) {
		cfgPath2 := filepath.Join(t.TempDir(), "config.toml")
		if err := config.Save(cfgPath2, config.Config{Theme: "gruvbox-dark", ContextRadius: 5, TimeZone: config.TimeZoneLocal}); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(cfgPath2)

		var gotModel ui.Model
		deps := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
			gotModel = m.(ui.Model)
			return nil
		})
		deps.configPath = func() (string, error) { return cfgPath2, nil }
		deps.themesDir = func() (string, error) { return themesDir, nil }

		if code := run([]string{"--theme", "aurora"}, deps); code != 0 {
			t.Fatalf("run --theme aurora exit code = %d, want 0", code)
		}
		if gotModel.Theme().Name() != "aurora" || gotModel.SavedTheme() != "gruvbox-dark" {
			t.Fatalf("Theme=%q SavedTheme=%q, want aurora / gruvbox-dark", gotModel.Theme().Name(), gotModel.SavedTheme())
		}
		after, _ := os.ReadFile(cfgPath2)
		if string(after) != string(before) {
			t.Fatalf("--theme modified config.toml")
		}
	})

	t.Run("built-in deckard is never overridden by colliding deckard.toml", func(t *testing.T) {
		var gotModel ui.Model
		deps := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
			gotModel = m.(ui.Model)
			return nil
		})
		deps.themesDir = func() (string, error) { return themesDir, nil }

		if code := run([]string{"--theme", "deckard"}, deps); code != 0 {
			t.Fatalf("run --theme deckard exit code = %d, want 0", code)
		}
		if gotModel.Theme().IsCustom() || theme.FormatHexColor(gotModel.Theme().Palette.Primary) != "#00FF41" {
			t.Fatalf("deckard was overridden: custom=%v primary=%s",
				gotModel.Theme().IsCustom(), theme.FormatHexColor(gotModel.Theme().Palette.Primary))
		}
	})
}

func waitForStoreLen(t *testing.T, st *store.Store, want int, timeout time.Duration) []store.StoredEntry {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if st.Len() >= want {
			return st.Slice(0, st.Len())
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for store len >= %d; got %d", want, st.Len())
	return nil
}

func appendLineToFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRunGlobExpansionAndUnmatchedGlobExit2InTUI(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "01.jsonl")
	f2 := filepath.Join(dir, "02.jsonl")
	writeTempFile(t, f1, `{"time":"2026-12-23T10:00:02Z","msg":"from-01"}`+"\n")
	writeTempFile(t, f2, `{"time":"2026-12-23T10:00:01Z","msg":"from-02"}`+"\n")

	t.Run("positional glob merges chronologically to EOF", func(t *testing.T) {
		var gotEntries []store.StoredEntry
		var finalModel ui.Model
		deps := newTestDeps(t, failOnReadReader{t: t}, true, func(m tea.Model, _, _ io.Writer) error {
			finalModel = driveUntilEOF(t, m.(ui.Model))
			gotEntries = finalModel.Store().Slice(0, finalModel.Store().Len())
			return nil
		})

		if code := run([]string{filepath.Join(dir, "*.jsonl")}, deps); code != exitOK {
			t.Fatalf("exit code = %d, want 0", code)
		}
		if !finalModel.EOF() {
			t.Fatal("expected EOF == true when --follow is false")
		}
		if len(gotEntries) != 2 || gotEntries[0].Entry.Message != "from-02" || gotEntries[1].Entry.Message != "from-01" {
			t.Fatalf("unexpected merged entries: %+v", gotEntries)
		}
	})

	t.Run("unmatched glob exits 2 without opening TTY", func(t *testing.T) {
		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:           strings.NewReader(""),
			stdinIsTerminal: func() bool { return true },
			stdout:          &out,
			stderr:          &errOut,
			openTTY: func() (*os.File, *os.File, error) {
				t.Fatal("openTTY must not be called on unmatched glob")
				return nil, nil, nil
			},
		}
		code := run([]string{filepath.Join(dir, "*.nope")}, deps)
		if code != exitUsage {
			t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitUsage, errOut.String())
		}
		if !strings.Contains(errOut.String(), "no files matched") || !strings.Contains(errOut.String(), "Usage:") {
			t.Errorf("stderr unexpected:\n%s", errOut.String())
		}
	})
}

func TestRunFollowFlagValidationErrors(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "app.log")
	writeTempFile(t, f, `{"msg":"hi"}`+"\n")

	cases := []struct {
		name      string
		args      []string
		isTTY     bool
		wantInErr string
	}{
		{"demo with follow", []string{"--demo", "--follow"}, true, "--demo cannot be combined with --follow"},
		{"no-tui with follow", []string{"--no-tui", "--follow", f}, true, "--follow cannot be combined with --no-tui"},
		{"follow with no files piped stdin", []string{"--follow"}, false, "--follow requires at least one input file"},
		{"follow with no files terminal stdin", []string{"--follow"}, true, "--follow requires at least one input file"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			deps := runtimeDeps{
				stdin:           strings.NewReader(`{"msg":"stdin"}` + "\n"),
				stdinIsTerminal: func() bool { return tc.isTTY },
				stdout:          &out,
				stderr:          &errOut,
				openTTY: func() (*os.File, *os.File, error) {
					t.Fatal("openTTY must not be called on flag validation error")
					return nil, nil, nil
				},
			}
			code := run(tc.args, deps)
			if code != exitUsage {
				t.Fatalf("run(%v) exit = %d, want %d (stderr=%q)", tc.args, code, exitUsage, errOut.String())
			}
			if !strings.Contains(errOut.String(), tc.wantInErr) {
				t.Errorf("run(%v) stderr missing %q:\n%s", tc.args, tc.wantInErr, errOut.String())
			}
		})
	}
}

func TestRunFollowModeAppendsTruncationRotationAndCleanCancel(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "01-api.jsonl")
	f2 := filepath.Join(dir, "02-worker.jsonl")
	rotated := filepath.Join(dir, "02-worker.jsonl.1")

	writeTempFile(t, f1, `{"time":"2026-12-23T10:00:02Z","msg":"init-api-padding-00000000000000000000"}`+"\n")
	writeTempFile(t, f2, `{"time":"2026-12-23T10:00:01Z","msg":"init-worker"}`+"\n")

	var gotEntries []store.StoredEntry
	var eofDuringFollow bool

	deps := newTestDeps(t, failOnReadReader{t: t}, true, func(m tea.Model, _, _ io.Writer) error {
		model := m.(ui.Model)
		st := model.Store()

		// 1. Initial chronological merge arrives.
		initEntries := waitForStoreLen(t, st, 2, 3*time.Second)
		if initEntries[0].Entry.Message != "init-worker" || initEntries[1].Entry.Message != "init-api-padding-00000000000000000000" {
			t.Errorf("initial order unexpected: %+v", initEntries)
		}
		eofDuringFollow = model.EOF()

		// 2. Append lines after initial EOF.
		appendLineToFile(t, f1, `{"time":"2026-12-23T10:00:03Z","msg":"appended-api"}`+"\n")
		waitForStoreLen(t, st, 3, 3*time.Second)

		// 3. In-place truncation of f1 followed by shorter write.
		if err := os.Truncate(f1, 0); err != nil {
			return err
		}
		appendLineToFile(t, f1, `{"time":"2026-12-23T10:00:04Z","msg":"truncated-api"}`+"\n")
		waitForStoreLen(t, st, 4, 3*time.Second)

		// 4. Rename rotation of f2 followed by new file creation.
		if err := os.Rename(f2, rotated); err != nil {
			return err
		}
		writeTempFile(t, f2, `{"time":"2026-12-23T10:00:05Z","msg":"rotated-worker"}`+"\n")
		gotEntries = waitForStoreLen(t, st, 5, 3*time.Second)

		if model.EOF() {
			t.Error("model.EOF() became true while --follow was active")
		}
		// Returning simulates normal user quit; runTUI defer cancels ctx and
		// waits for ingestFilesFollow goroutine cleanup.
		return nil
	})

	done := make(chan int, 1)
	go func() {
		done <- run([]string{"--follow", filepath.Join(dir, "*.jsonl")}, deps)
	}()

	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("run(--follow) exit code = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run(--follow) hung during shutdown")
	}

	if eofDuringFollow {
		t.Fatal("model.EOF() was true after initial merge while --follow was active")
	}
	want := []string{
		"init-worker",
		"init-api-padding-00000000000000000000",
		"appended-api",
		"truncated-api",
		"rotated-worker",
	}
	if len(gotEntries) != len(want) {
		t.Fatalf("got %d entries, want %d", len(gotEntries), len(want))
	}
	for i, w := range want {
		if gotEntries[i].Entry.Message != w {
			t.Errorf("entry[%d].Message = %q, want %q", i, gotEntries[i].Entry.Message, w)
		}
	}
}
