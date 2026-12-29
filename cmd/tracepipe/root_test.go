package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	logparser "github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/render"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui"
)

func TestGlobalFormatAndNoColorFlags(t *testing.T) {
	t.Run("parse --no-color, --json, and --md individually", func(t *testing.T) {
		cfg, err := parseFlags([]string{"--no-color"})
		if err != nil {
			t.Fatalf("parseFlags(--no-color) err = %v", err)
		}
		if !cfg.NoColor || cfg.Format != render.FormatAuto {
			t.Errorf("got NoColor=%v Format=%v, want true/auto", cfg.NoColor, cfg.Format)
		}

		cfg, err = parseFlags([]string{"--json"})
		if err != nil {
			t.Fatalf("parseFlags(--json) err = %v", err)
		}
		if !cfg.JSON || cfg.Markdown || cfg.Format != render.FormatJSON {
			t.Errorf("got JSON=%v Markdown=%v Format=%v, want true/false/json", cfg.JSON, cfg.Markdown, cfg.Format)
		}

		cfg, err = parseFlags([]string{"--md"})
		if err != nil {
			t.Fatalf("parseFlags(--md) err = %v", err)
		}
		if cfg.JSON || !cfg.Markdown || cfg.Format != render.FormatMarkdown {
			t.Errorf("got JSON=%v Markdown=%v Format=%v, want false/true/md", cfg.JSON, cfg.Markdown, cfg.Format)
		}
	})

	t.Run("--json and --md are mutually exclusive and exit 2", func(t *testing.T) {
		if _, err := parseFlags([]string{"--json", "--md"}); err == nil {
			t.Fatal("parseFlags(--json --md) succeeded, want error")
		}

		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:           strings.NewReader(`{"msg":"hi"}` + "\n"),
			stdinIsTerminal: func() bool { return false },
			stdout:          &out,
			stderr:          &errOut,
			openTTY: func() (*os.File, *os.File, error) {
				t.Fatal("openTTY must not be called when --json and --md conflict")
				return nil, nil, nil
			},
		}
		code := run([]string{"--json", "--md"}, deps)
		if code != exitUsage {
			t.Fatalf("exit code = %d, want %d", code, exitUsage)
		}
		if out.Len() != 0 {
			t.Errorf("unexpected stdout: %q", out.String())
		}
		if !strings.Contains(errOut.String(), "mutually exclusive") || !strings.Contains(errOut.String(), "Usage:") {
			t.Errorf("stderr missing conflict message or usage:\n%s", errOut.String())
		}
	})

	t.Run("--json or --md on bare interactive TUI root exits 2", func(t *testing.T) {
		for _, fl := range []string{"--json", "--md"} {
			var out, errOut bytes.Buffer
			deps := runtimeDeps{
				stdin:           strings.NewReader(`{"msg":"hi"}` + "\n"),
				stdinIsTerminal: func() bool { return false },
				stdout:          &out,
				stderr:          &errOut,
				openTTY: func() (*os.File, *os.File, error) {
					t.Fatalf("openTTY must not be called for %s on bare root", fl)
					return nil, nil, nil
				},
			}
			code := run([]string{fl}, deps)
			if code != exitUsage {
				t.Fatalf("run(%s) exit code = %d, want %d", fl, code, exitUsage)
			}
			if out.Len() != 0 {
				t.Errorf("run(%s) unexpected stdout: %q", fl, out.String())
			}
			if !strings.Contains(errOut.String(), "headless") || !strings.Contains(errOut.String(), "Usage:") {
				t.Errorf("run(%s) stderr unexpected:\n%s", fl, errOut.String())
			}
		}
	})

	t.Run("--help and --version still work with --json/--md/--no-color", func(t *testing.T) {
		for _, args := range [][]string{
			{"--json", "--help"},
			{"--md", "--version"},
			{"--no-color", "--help"},
			{"--no-color", "--version"},
		} {
			var out, errOut bytes.Buffer
			deps := runtimeDeps{
				stdin:            strings.NewReader(""),
				stdinIsTerminal:  func() bool { return true },
				stdout:           &out,
				stderr:           &errOut,
				stdoutIsTerminal: func() bool { return true },
				stdoutWidth:      func() int { return 80 },
			}
			if code := run(args, deps); code != exitOK {
				t.Fatalf("run(%v) exit = %d, want 0 (stderr=%q)", args, code, errOut.String())
			}
			if errOut.Len() != 0 {
				t.Errorf("run(%v) unexpected stderr: %q", args, errOut.String())
			}
			if out.Len() == 0 {
				t.Errorf("run(%v) produced empty stdout", args)
			}
		}
	})
}

func TestNoColorFlagDrivesTUIAndCLIOutput(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TRACEPIPE_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LANG", "en_US.UTF-8")

	t.Run("TUI --no-color overrides saved config theme and --theme", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "tracepipe", "config.toml")
		if err := config.Save(cfgPath, config.Config{
			Theme:         "gruvbox-dark",
			ContextRadius: 5,
			TimeZone:      config.TimeZoneLocal,
		}); err != nil {
			t.Fatal(err)
		}

		for _, args := range [][]string{
			{"--no-color"},
			{"--no-color", "--theme", "nostromo"},
		} {
			var gotModel ui.Model
			deps := newTestDeps(t, strings.NewReader(`{"msg":"hi"}`+"\n"), false, func(m tea.Model, _, _ io.Writer) error {
				gotModel = m.(ui.Model)
				return nil
			})
			deps.configPath = func() (string, error) { return cfgPath, nil }

			if code := run(args, deps); code != exitOK {
				t.Fatalf("run(%v) exit = %d, want 0", args, code)
			}
			if !gotModel.Theme().IsNoColor() || gotModel.Theme().Name() != "no-color" {
				t.Errorf("run(%v) TUI theme = %q (noColor=%v), want no-color (true)",
					args, gotModel.Theme().Name(), gotModel.Theme().IsNoColor())
			}
			if gotModel.SavedTheme() != "gruvbox-dark" {
				t.Errorf("run(%v) SavedTheme = %q, want gruvbox-dark", args, gotModel.SavedTheme())
			}
		}
	})

	t.Run("CLI --no-color on TTY emits zero ANSI for help, version, and errors", func(t *testing.T) {
		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:            strings.NewReader(""),
			stdinIsTerminal:  func() bool { return true },
			stdout:           &out,
			stderr:           &errOut,
			stdoutIsTerminal: func() bool { return true },
			stderrIsTerminal: func() bool { return true },
			stdoutWidth:      func() int { return 90 },
			stderrWidth:      func() int { return 90 },
		}

		for _, args := range [][]string{
			{"--no-color", "--help"},
			{"--no-color", "-h"},
			{"--no-color", "--theme", "nostromo", "--help"},
		} {
			out.Reset()
			errOut.Reset()
			if code := run(args, deps); code != exitOK {
				t.Fatalf("run(%v) exit = %d, want 0", args, code)
			}
			if strings.Contains(out.String(), "\x1b") {
				t.Fatalf("run(%v) emitted ANSI on TTY:\n%q", args, out.String())
			}
			assertContainsAllFlags(t, strings.Join(args, " "), out.String())
		}

		out.Reset()
		if code := run([]string{"--no-color", "--version"}, deps); code != exitOK {
			t.Fatalf("--no-color --version exit = %d, want 0", code)
		}
		if got, want := out.String(), "tracepipe "+version+"\n"; got != want {
			t.Fatalf("--no-color --version = %q, want %q", got, want)
		}

		errOut.Reset()
		if code := run([]string{"--no-color", "--bogus"}, deps); code != exitUsage {
			t.Fatalf("--no-color --bogus exit = %d, want 2", code)
		}
		if strings.Contains(errOut.String(), "\x1b") {
			t.Fatalf("--no-color --bogus stderr emitted ANSI:\n%q", errOut.String())
		}
	})
}

func TestRuntimeDepsRenderOptsResolution(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	cfgPath := filepath.Join(t.TempDir(), "tracepipe", "config.toml")
	if err := config.Save(cfgPath, config.Config{
		Theme:         "deckard",
		ContextRadius: 5,
		TimeZone:      config.TimeZoneLocal,
	}); err != nil {
		t.Fatal(err)
	}

	nostromo, err := theme.ByName("nostromo")
	if err != nil {
		t.Fatal(err)
	}
	noColor := theme.NoColor()

	baseDeps := runtimeDeps{
		stdoutIsTerminal: func() bool { return true },
		stdoutWidth:      func() int { return 100 },
		configPath:       func() (string, error) { return cfgPath, nil },
	}

	// TTY auto uses saved config theme when --theme omitted.
	opts := baseDeps.renderOpts(cliConfig{Format: render.FormatAuto}, nil)
	if opts.EffectiveFormat() != render.FormatTTY || opts.ResolvedTheme().Name() != "deckard" {
		t.Errorf("saved config TTY opts = (%v, %q), want (tty, deckard)", opts.EffectiveFormat(), opts.ResolvedTheme().Name())
	}

	// Explicit --theme overrides saved config theme.
	opts = baseDeps.renderOpts(cliConfig{Format: render.FormatAuto, Theme: &nostromo, ASCII: true}, nil)
	if opts.EffectiveFormat() != render.FormatTTY || opts.ResolvedTheme().Name() != "nostromo" || !opts.ResolvedTheme().IsASCII() {
		t.Errorf("explicit theme TTY opts = (%v, %q, ascii=%v)", opts.EffectiveFormat(), opts.ResolvedTheme().Name(), opts.ResolvedTheme().IsASCII())
	}

	// --no-color forces plain zero-ANSI on TTY.
	opts = baseDeps.renderOpts(cliConfig{Format: render.FormatAuto, NoColor: true, Theme: &nostromo}, nil)
	if opts.EffectiveFormat() != render.FormatPlain || !opts.ResolvedTheme().IsNoColor() {
		t.Errorf("--no-color opts = (%v, noColor=%v), want (plain, true)", opts.EffectiveFormat(), opts.ResolvedTheme().IsNoColor())
	}

	// --theme no-color forces plain zero-ANSI on TTY.
	opts = baseDeps.renderOpts(cliConfig{Format: render.FormatAuto, Theme: &noColor}, nil)
	if opts.EffectiveFormat() != render.FormatPlain || !opts.ResolvedTheme().IsNoColor() {
		t.Errorf("--theme no-color opts = (%v, noColor=%v), want (plain, true)", opts.EffectiveFormat(), opts.ResolvedTheme().IsNoColor())
	}

	// Piped stdout forces plain zero-ANSI even with explicit color theme.
	pipedDeps := baseDeps
	pipedDeps.stdoutIsTerminal = func() bool { return false }
	opts = pipedDeps.renderOpts(cliConfig{Format: render.FormatAuto, Theme: &nostromo}, nil)
	if opts.EffectiveFormat() != render.FormatPlain || !opts.ResolvedTheme().IsNoColor() {
		t.Errorf("piped opts = (%v, noColor=%v), want (plain, true)", opts.EffectiveFormat(), opts.ResolvedTheme().IsNoColor())
	}

	// NO_COLOR=1 forces plain zero-ANSI on TTY.
	t.Setenv("NO_COLOR", "1")
	opts = baseDeps.renderOpts(cliConfig{Format: render.FormatAuto, Theme: &nostromo}, nil)
	if opts.EffectiveFormat() != render.FormatPlain || !opts.ResolvedTheme().IsNoColor() {
		t.Errorf("NO_COLOR opts = (%v, noColor=%v), want (plain, true)", opts.EffectiveFormat(), opts.ResolvedTheme().IsNoColor())
	}
}

func TestExitCodeHelpersAndSubcommandDispatchContract(t *testing.T) {
	if got := exitCode(nil); got != exitOK {
		t.Errorf("exitCode(nil) = %d, want 0", got)
	}
	if got := exitCode(flag.ErrHelp); got != exitOK {
		t.Errorf("exitCode(flag.ErrHelp) = %d, want 0", got)
	}
	if got := exitCode(pflag.ErrHelp); got != exitOK {
		t.Errorf("exitCode(pflag.ErrHelp) = %d, want 0", got)
	}
	if got := exitCode(runtimeError(errors.New("disk full"))); got != exitRuntime {
		t.Errorf("exitCode(runtimeError) = %d, want 1", got)
	}
	if got := exitCode(failOnErrorExit()); got != exitRuntime {
		t.Errorf("exitCode(failOnErrorExit) = %d, want 1", got)
	}
	if got := exitCode(errors.New("unwrapped")); got != exitRuntime {
		t.Errorf("exitCode(unwrapped) = %d, want 1", got)
	}
	if got := exitCode(usageError(errors.New("bad arg"))); got != exitUsage {
		t.Errorf("exitCode(usageError) = %d, want 2", got)
	}
	if got := exitCode(notFoundError("trace abc not found")); got != exitUsage {
		t.Errorf("exitCode(notFoundError) = %d, want 2", got)
	}

	// Verify shared Cobra plumbing with a synthetic probe subcommand (without
	// shipping any production subcommands in M8.1).
	runWithProbe := func(args []string, runFn func(state *rootState, out io.Writer) error) (int, string, string) {
		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:           strings.NewReader(""),
			stdinIsTerminal: func() bool { return false },
			stdout:          &out,
			stderr:          &errOut,
		}
		rootCmd, state := newRootCommand(deps, nil, "")
		rootCmd.AddCommand(&cobra.Command{
			Use: "probe",
			RunE: func(_ *cobra.Command, _ []string) error {
				return runFn(state, deps.stdout)
			},
		})
		rootCmd.SetArgs(args)

		targetCmd, err := rootCmd.ExecuteC()
		if targetCmd == nil {
			targetCmd = rootCmd
		}
		state.finalizeFlags(targetCmd)
		if err == nil {
			return exitOK, out.String(), errOut.String()
		}
		var ce *cliError
		if errors.As(err, &ce) {
			if msg := ce.Error(); msg != "" {
				writeCLIError(deps.stderr, msg, deps.stderrOpts(state.cfg))
			}
			if ce.showUsage {
				_, _ = io.WriteString(deps.stderr, "\n")
				writeUsageWithOpts(deps.stderr, deps.stderrOpts(state.cfg))
			}
			return ce.code, out.String(), errOut.String()
		}
		return exitCode(err), out.String(), errOut.String()
	}

	// notFoundError -> exit 2, error on stderr, no usage dump.
	code, stdout, stderr := runWithProbe([]string{"probe", "--json"}, func(s *rootState, _ io.Writer) error {
		if s.cfg.Format != render.FormatJSON {
			t.Errorf("probe got Format=%v, want json", s.cfg.Format)
		}
		return notFoundError("trace deadbeef not found")
	})
	if code != exitUsage || stdout != "" || !strings.Contains(stderr, "trace deadbeef not found") || strings.Contains(stderr, "Usage:") {
		t.Errorf("notFoundError: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// failOnErrorExit -> exit 1, stdout preserved, stderr empty.
	code, stdout, stderr = runWithProbe([]string{"probe", "--md"}, func(s *rootState, w io.Writer) error {
		if s.cfg.Format != render.FormatMarkdown {
			t.Errorf("probe got Format=%v, want md", s.cfg.Format)
		}
		_, _ = io.WriteString(w, "# Errors\n")
		return failOnErrorExit()
	})
	if code != exitRuntime || stdout != "# Errors\n" || stderr != "" {
		t.Errorf("failOnErrorExit: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	// Conflicting --json --md on subcommand -> rejected in PersistentPreRunE with exit 2 + usage.
	code, stdout, stderr = runWithProbe([]string{"probe", "--json", "--md"}, func(_ *rootState, _ io.Writer) error {
		t.Fatal("subcommand RunE must not execute when --json and --md conflict")
		return nil
	})
	if code != exitUsage || stdout != "" || !strings.Contains(stderr, "mutually exclusive") || !strings.Contains(stderr, "Usage:") {
		t.Errorf("conflict: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestCLIWarningSanitizationAndStyling(t *testing.T) {
	malicious := "\x1b[33mslow\x1b]52;c;bad\x07\x1b[0m\nline"

	plain := renderCLIWarning(malicious, cliOutputOpts{IsTTY: false, NoColor: true})
	if strings.ContainsAny(plain, "\x1b\x07") {
		t.Fatalf("plain warning leaked control sequences: %q", plain)
	}
	if plain != "tracepipe: warning: slow line\n" {
		t.Errorf("plain warning = %q, want %q", plain, "tracepipe: warning: slow line\n")
	}

	styled := renderCLIWarning(malicious, cliOutputOpts{IsTTY: true, NoColor: false})
	if !strings.Contains(styled, "\x1b") {
		t.Fatalf("expected ANSI styling on TTY warning: %q", styled)
	}
	if strings.Contains(styled, "\x07") || strings.Contains(styled, "]52;") {
		t.Fatalf("styled warning leaked OSC sequence: %q", styled)
	}
	if got := ingest.StripControl(styled); got != "tracepipe: warning: slow line\n" {
		t.Errorf("stripped styled warning = %q, want %q", got, "tracepipe: warning: slow line\n")
	}
}

func TestHeadlessInputLoadingPipeline(t *testing.T) {
	t.Run("stdin strips control sequences and groups panics", func(t *testing.T) {
		input := strings.Join([]string{
			"\x1b[31m" + `{"time":"2026-12-23T10:00:01Z","level":"INFO","service":"api","msg":"ok \u001b[32mclean\u001b[0m","trace_id":"tr-1"}` + "\x1b[0m",
			`{"time":"2026-12-23T10:00:02Z","level":"ERROR","service":"api","msg":"crash","trace_id":"tr-1"}`,
			`panic: boom`,
			`goroutine 1 [running]:`,
			`main.handle()`,
			"\t/app/main.go:42 +0x10",
		}, "\n") + "\n"

		deps := runtimeDeps{
			stdin:           strings.NewReader(input),
			stdinIsTerminal: func() bool { return false },
		}
		cfg := cliConfig{Buffer: store.DefaultMaxEntries, MaxBytes: store.DefaultMaxBytes}
		st, err := loadHeadlessStore(context.Background(), cfg, nil, deps)
		if err != nil {
			t.Fatalf("loadHeadlessStore err = %v", err)
		}
		entries := st.Slice(0, st.Len())
		if len(entries) != 2 {
			t.Fatalf("got %d entries, want 2", len(entries))
		}
		if strings.Contains(entries[0].Entry.Message, "\x1b") || entries[0].Entry.Message != "ok clean" {
			t.Errorf("entry[0].Message = %q, want %q", entries[0].Entry.Message, "ok clean")
		}
		if entries[1].Entry.Level != logparser.LevelError || entries[1].Entry.Stack == "" {
			t.Errorf("entry[1] = (level=%v stack=%q), want ERROR with grouped stack", entries[1].Entry.Level, entries[1].Entry.Stack)
		}
	})

	t.Run("files merge chronologically with --file before positional and ignore stdin", func(t *testing.T) {
		dir := t.TempDir()
		f1 := filepath.Join(dir, "f1.jsonl")
		f2 := filepath.Join(dir, "f2.jsonl")
		f3 := filepath.Join(dir, "f3.jsonl")

		writeTempFile(t, f1, `{"time":"2026-12-23T10:00:02Z","msg":"same-f1"}`+"\n")
		writeTempFile(t, f2, `{"time":"2026-12-23T10:00:01Z","msg":"early-f2"}`+"\n"+`{"time":"2026-12-23T10:00:02Z","msg":"same-f2"}`+"\n")
		writeTempFile(t, f3, `{"time":"2026-12-23T10:00:02Z","msg":"same-f3"}`+"\n")

		files, err := resolveInputFiles([]string{f1, f2}, []string{f3})
		if err != nil {
			t.Fatalf("resolveInputFiles err = %v", err)
		}
		deps := runtimeDeps{
			stdin:           failOnReadReader{t: t},
			stdinIsTerminal: func() bool { return true },
		}
		cfg := cliConfig{Buffer: store.DefaultMaxEntries, MaxBytes: store.DefaultMaxBytes}
		st, err := loadHeadlessStore(context.Background(), cfg, files, deps)
		if err != nil {
			t.Fatalf("loadHeadlessStore err = %v", err)
		}
		got := st.Slice(0, st.Len())
		want := []string{"early-f2", "same-f1", "same-f2", "same-f3"}
		if len(got) != len(want) {
			t.Fatalf("got %d entries, want %d", len(got), len(want))
		}
		for i, w := range want {
			if got[i].Entry.Message != w {
				t.Errorf("entry[%d].Message = %q, want %q", i, got[i].Entry.Message, w)
			}
		}
	})

	t.Run("respects --buffer and --max-bytes caps", func(t *testing.T) {
		var b strings.Builder
		for i := 0; i < 8; i++ {
			b.WriteString(`{"msg":"entry"}` + "\n")
		}
		deps := runtimeDeps{
			stdin:           strings.NewReader(b.String()),
			stdinIsTerminal: func() bool { return false },
		}
		st, err := loadHeadlessStore(context.Background(), cliConfig{Buffer: 3, MaxBytes: store.DefaultMaxBytes}, nil, deps)
		if err != nil {
			t.Fatalf("loadHeadlessStore err = %v", err)
		}
		if stats := st.Stats(); stats.TotalIngested != 8 || stats.LiveEntries != 3 {
			t.Errorf("stats = %+v, want TotalIngested=8 LiveEntries=3", stats)
		}
	})

	t.Run("no files with terminal stdin exits 2", func(t *testing.T) {
		deps := runtimeDeps{
			stdin:           strings.NewReader(""),
			stdinIsTerminal: func() bool { return true },
		}
		_, err := loadHeadlessStore(context.Background(), cliConfig{Buffer: 100, MaxBytes: store.DefaultMaxBytes}, nil, deps)
		if exitCode(err) != exitUsage {
			t.Fatalf("exitCode(err) = %d (err=%v), want 2", exitCode(err), err)
		}
	})

	t.Run("missing file exits 1", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.log")
		deps := runtimeDeps{
			stdin:           strings.NewReader(""),
			stdinIsTerminal: func() bool { return true },
		}
		_, err := loadHeadlessStore(context.Background(), cliConfig{Buffer: 100, MaxBytes: store.DefaultMaxBytes}, []string{missing}, deps)
		if exitCode(err) != exitRuntime {
			t.Fatalf("exitCode(err) = %d (err=%v), want 1", exitCode(err), err)
		}
	})

	t.Run("canceled context exits 1", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		deps := runtimeDeps{
			stdin:           strings.NewReader(`{"msg":"hi"}` + "\n"),
			stdinIsTerminal: func() bool { return false },
		}
		err := streamHeadlessEntries(ctx, nil, deps, func(logparser.Entry) error { return nil })
		if exitCode(err) != exitRuntime {
			t.Fatalf("exitCode(err) = %d (err=%v), want 1", exitCode(err), err)
		}
	})
}

func TestPackageDependencyBoundaries(t *testing.T) {
	domainDirs := []string{
		filepath.Join("..", "..", "internal", "ingest"),
		filepath.Join("..", "..", "internal", "parser"),
		filepath.Join("..", "..", "internal", "store"),
		filepath.Join("..", "..", "internal", "trace"),
		filepath.Join("..", "..", "internal", "filter"),
	}
	forbiddenDomain := []string{
		"charm.land/bubbletea",
		"charm.land/bubbles",
		"charm.land/lipgloss",
		"charm.land/fantasy",
		"charm.land/glamour",
		"github.com/spf13/cobra",
		"github.com/spf13/pflag",
	}

	checkDir := func(dir string, forbidden []string) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir %s: %v", dir, err)
		}
		fset := token.NewFileSet()
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			path := filepath.Join(dir, e.Name())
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
		}
	}

	for _, dir := range domainDirs {
		checkDir(dir, forbiddenDomain)
	}

	renderDir := filepath.Join("..", "..", "internal", "render")
	forbiddenRender := []string{
		"charm.land/bubbletea",
		"charm.land/bubbles",
		"github.com/spf13/cobra",
		"github.com/spf13/pflag",
		"github.com/aminshahid573/tracepipe/internal/ui",
	}
	checkDir(renderDir, forbiddenRender)
}

func TestResolveInputFilesGlobExpansionDedupAndErrors(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.log")
	b := filepath.Join(dir, "b.log")
	c := filepath.Join(dir, "c.log")
	z := filepath.Join(dir, "z.jsonl")
	for _, p := range []string{c, a, b, z} {
		writeTempFile(t, p, `{"msg":"ok"}`+"\n")
	}

	t.Run("multi-match glob sorted deterministically", func(t *testing.T) {
		got, err := resolveInputFiles(nil, []string{filepath.Join(dir, "*.log")})
		if err != nil {
			t.Fatalf("resolveInputFiles err = %v", err)
		}
		want := []string{a, b, c}
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})

	t.Run("deduplicates and preserves --file before positional order", func(t *testing.T) {
		got, err := resolveInputFiles(
			[]string{c, filepath.Join(dir, "*.jsonl")},
			[]string{filepath.Join(dir, "*.log"), a, filepath.Join(dir, ".", "z.jsonl")},
		)
		if err != nil {
			t.Fatalf("resolveInputFiles err = %v", err)
		}
		want := []string{c, z, a, b}
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})

	t.Run("non-glob missing file passes through for runtime open error", func(t *testing.T) {
		missing := filepath.Join(dir, "does-not-exist.log")
		got, err := resolveInputFiles(nil, []string{missing})
		if err != nil {
			t.Fatalf("resolveInputFiles(missing non-glob) err = %v", err)
		}
		if len(got) != 1 || got[0] != missing {
			t.Fatalf("got %v, want [%q]", got, missing)
		}
	})

	t.Run("unmatched glob and bad glob pattern return sanitized errors", func(t *testing.T) {
		unmatchedWithCtrl := filepath.Join(dir, "\x1b]52;c;evil\x07*.none")
		if _, err := resolveInputFiles([]string{unmatchedWithCtrl}, nil); err == nil {
			t.Fatal("expected error for unmatched glob")
		} else if strings.ContainsAny(err.Error(), "\x1b\x07") || !strings.Contains(err.Error(), "no files matched") {
			t.Errorf("unexpected unmatched glob error: %q", err.Error())
		}

		badPatternWithANSI := filepath.Join(dir, "\x1b[31m[unclosed*.none\x1b[0m")
		if _, err := resolveInputFiles(nil, []string{badPatternWithANSI}); err == nil {
			t.Fatal("expected error for invalid glob syntax")
		} else if strings.Contains(err.Error(), "\x1b") || !strings.Contains(err.Error(), "invalid file pattern") {
			t.Errorf("unexpected invalid glob error: %q", err.Error())
		}
	})
}

func TestHeadlessSubcommandsGlobExpansion(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "01-api.jsonl")
	f2 := filepath.Join(dir, "02-pay.jsonl")

	writeTempFile(t, f1, strings.Join([]string{
		`{"time":"2026-12-23T10:00:01Z","level":"INFO","service":"api","msg":"start","trace_id":"aaaa1111","span_id":"s1","duration_ms":20}`,
		`{"time":"2026-12-23T10:00:04Z","level":"INFO","service":"api","msg":"ok","trace_id":"bbbb2222","span_id":"s3","duration_ms":10}`,
	}, "\n")+"\n")
	writeTempFile(t, f2, strings.Join([]string{
		`{"time":"2026-12-23T10:00:02Z","level":"ERROR","service":"payment","msg":"timeout","trace_id":"aaaa1111","span_id":"s2","parent_span_id":"s1","duration_ms":50}`,
		`{"time":"2026-12-23T10:00:05Z","level":"INFO","service":"payment","msg":"charged","trace_id":"bbbb2222","span_id":"s4","parent_span_id":"s3","duration_ms":15}`,
	}, "\n")+"\n")

	glob := filepath.Join(dir, "*.jsonl")
	noMatchGlob := filepath.Join(dir, "*.missing")

	runCmd := func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:           failOnReadReader{t: t},
			stdinIsTerminal: func() bool { return true },
			stdout:          &out,
			stderr:          &errOut,
		}
		code := run(args, deps)
		return code, out.String(), errOut.String()
	}

	// stats with positional glob
	code, out, errOut := runCmd("stats", "--json", glob)
	if code != exitOK || errOut != "" || !strings.Contains(out, `"total_entries": 4`) {
		t.Fatalf("stats glob: code=%d err=%q out=%s", code, errOut, out)
	}

	// filter with --file glob
	code, out, errOut = runCmd("filter", "--lvl", "err", "--json", "--file", glob)
	if code != exitOK || errOut != "" || !strings.Contains(out, `"timeout"`) || strings.Contains(out, `"charged"`) {
		t.Fatalf("filter --file glob: code=%d err=%q out=%s", code, errOut, out)
	}

	// errors with positional glob
	code, out, errOut = runCmd("errors", "--json", glob)
	if code != exitOK || errOut != "" || !strings.Contains(out, `"total_errors": 1`) {
		t.Fatalf("errors glob: code=%d err=%q out=%s", code, errOut, out)
	}

	// trace with positional glob
	code, out, errOut = runCmd("trace", "aaaa1111", "--json", glob)
	if code != exitOK || errOut != "" || !strings.Contains(out, `"span_count": 2`) {
		t.Fatalf("trace glob: code=%d err=%q out=%s", code, errOut, out)
	}

	// diff with positional glob
	code, out, errOut = runCmd("diff", "bbbb2222", "aaaa1111", "--json", glob)
	if code != exitOK || errOut != "" || !strings.Contains(out, `"base_trace_id"`) {
		t.Fatalf("diff glob: code=%d err=%q out=%s", code, errOut, out)
	}

	// --no-tui with positional glob
	code, out, errOut = runCmd("--no-tui", "--json", glob)
	if code != exitOK || errOut != "" || len(strings.Split(strings.TrimSpace(out), "\n")) != 4 {
		t.Fatalf("--no-tui glob: code=%d err=%q out=%s", code, errOut, out)
	}

	// Unmatched globs exit 2 with usage across headless subcommands and --no-tui.
	for _, args := range [][]string{
		{"stats", noMatchGlob},
		{"filter", "--file", noMatchGlob},
		{"errors", noMatchGlob},
		{"trace", "aaaa1111", noMatchGlob},
		{"diff", "aaaa1111", "bbbb2222", noMatchGlob},
		{"--no-tui", noMatchGlob},
	} {
		code, out, errOut = runCmd(args...)
		if code != exitUsage || out != "" || !strings.Contains(errOut, "no files matched") || !strings.Contains(errOut, "Usage:") {
			t.Errorf("unmatched %v: code=%d out=%q err=%q", args, code, out, errOut)
		}
	}
}
