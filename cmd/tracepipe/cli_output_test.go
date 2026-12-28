package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

var allExpectedCLIFlags = []string{
	"--demo",
	"--file <path>",
	"--follow",
	"--buffer <N>",
	"--max-bytes <size>",
	"--theme <name>",
	"--ascii",
	"--help, -h",
	"--version",
}

func assertPureASCII(t *testing.T, label, s string) {
	t.Helper()
	for i := 0; i < len(s); i++ {
		if s[i] > 0x7e {
			t.Fatalf("%s contains non-ASCII byte 0x%02x in:\n%s", label, s[i], s)
		}
	}
}

func assertContainsAllFlags(t *testing.T, label, plain string) {
	t.Helper()
	for _, want := range append([]string{"Usage:", "Flags:"}, allExpectedCLIFlags...) {
		if !strings.Contains(plain, want) {
			t.Errorf("%s missing %q:\n%s", label, want, plain)
		}
	}
}

func TestCLIOutputPlainFallbackNoColorAndNonTTY(t *testing.T) {
	t.Run("non_tty_captures_emit_zero_ansi", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		t.Setenv("TRACEPIPE_ASCII", "")
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("LANG", "en_US.UTF-8")

		// --help on non-TTY
		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:            strings.NewReader(""),
			stdinIsTerminal:  func() bool { return false },
			stdout:           &out,
			stderr:           &errOut,
			stdoutIsTerminal: func() bool { return false },
			stderrIsTerminal: func() bool { return false },
			stdoutWidth:      func() int { return 100 },
			stderrWidth:      func() int { return 100 },
		}
		if code := run([]string{"--help"}, deps); code != 0 {
			t.Fatalf("--help exit = %d, want 0", code)
		}
		if strings.Contains(out.String(), "\x1b") {
			t.Fatalf("non-TTY --help emitted ANSI:\n%q", out.String())
		}
		assertContainsAllFlags(t, "non-TTY --help", out.String())

		// --version on non-TTY
		out.Reset()
		if code := run([]string{"--version"}, deps); code != 0 {
			t.Fatalf("--version exit = %d, want 0", code)
		}
		if got, want := out.String(), "tracepipe "+version+"\n"; got != want {
			t.Fatalf("non-TTY --version = %q, want %q", got, want)
		}

		// Unknown flag on redirected stderr (exit 2, zero ANSI)
		out.Reset()
		errOut.Reset()
		if code := run([]string{"--bogus"}, deps); code != 2 {
			t.Fatalf("unknown flag exit = %d, want 2", code)
		}
		if strings.Contains(errOut.String(), "\x1b") {
			t.Fatalf("non-TTY stderr emitted ANSI:\n%q", errOut.String())
		}
		assertContainsAllFlags(t, "non-TTY unknown flag", errOut.String())
	})

	t.Run("NO_COLOR_on_TTY_emits_zero_ansi_for_help_version_and_errors", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		t.Setenv("TRACEPIPE_ASCII", "")
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("LANG", "en_US.UTF-8")

		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:            strings.NewReader(""),
			stdinIsTerminal:  func() bool { return true },
			stdout:           &out,
			stderr:           &errOut,
			stdoutIsTerminal: func() bool { return true },
			stderrIsTerminal: func() bool { return true },
			stdoutWidth:      func() int { return 100 },
			stderrWidth:      func() int { return 100 },
		}

		if code := run([]string{"--help"}, deps); code != 0 {
			t.Fatalf("NO_COLOR --help exit = %d, want 0", code)
		}
		if strings.Contains(out.String(), "\x1b") {
			t.Fatalf("NO_COLOR TTY --help emitted ANSI:\n%q", out.String())
		}
		assertContainsAllFlags(t, "NO_COLOR --help", out.String())

		out.Reset()
		if code := run([]string{"-h"}, deps); code != 0 {
			t.Fatalf("NO_COLOR -h exit = %d, want 0", code)
		}
		if strings.Contains(out.String(), "\x1b") {
			t.Fatalf("NO_COLOR TTY -h emitted ANSI:\n%q", out.String())
		}

		out.Reset()
		if code := run([]string{"--version"}, deps); code != 0 {
			t.Fatalf("NO_COLOR --version exit = %d, want 0", code)
		}
		if got, want := out.String(), "tracepipe "+version+"\n"; got != want {
			t.Fatalf("NO_COLOR --version = %q, want %q", got, want)
		}

		errOut.Reset()
		if code := run([]string{"--nope"}, deps); code != 2 {
			t.Fatalf("NO_COLOR unknown flag exit = %d, want 2", code)
		}
		if strings.Contains(errOut.String(), "\x1b") {
			t.Fatalf("NO_COLOR TTY stderr emitted ANSI:\n%q", errOut.String())
		}
		assertContainsAllFlags(t, "NO_COLOR unknown flag", errOut.String())
	})
}

func TestCLIOutputIndependentColorAndASCIIAxes(t *testing.T) {
	t.Run("styled_tty_unicode_help_version_and_error", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		t.Setenv("TRACEPIPE_ASCII", "")
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("LANG", "en_US.UTF-8")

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

		if code := run([]string{"--help"}, deps); code != 0 {
			t.Fatalf("styled --help exit = %d, want 0", code)
		}
		rawHelp := out.String()
		if !strings.Contains(rawHelp, "\x1b") {
			t.Fatalf("expected ANSI colors on TTY --help:\n%q", rawHelp)
		}
		plainHelp := ingest.StripControl(rawHelp)
		assertContainsAllFlags(t, "styled --help", plainHelp)
		if !strings.Contains(plainHelp, "─") || !strings.Contains(plainHelp, "•") {
			t.Errorf("Unicode TTY --help expected Unicode rule/separator:\n%s", plainHelp)
		}

		// --version on TTY is styled and strips to exact "tracepipe <version>\n".
		out.Reset()
		if code := run([]string{"--version"}, deps); code != 0 {
			t.Fatalf("styled --version exit = %d, want 0", code)
		}
		if !strings.Contains(out.String(), "\x1b") {
			t.Fatalf("expected ANSI styling on TTY --version: %q", out.String())
		}
		if got, want := ingest.StripControl(out.String()), "tracepipe "+version+"\n"; got != want {
			t.Fatalf("stripped TTY --version = %q, want %q", got, want)
		}

		// Unknown flag error on TTY stderr is styled and exits 2.
		errOut.Reset()
		if code := run([]string{"--unknown-opt"}, deps); code != 2 {
			t.Fatalf("styled unknown flag exit = %d, want 2", code)
		}
		if !strings.Contains(errOut.String(), "\x1b") {
			t.Fatalf("expected ANSI styling on TTY error stderr: %q", errOut.String())
		}
		plainErr := ingest.StripControl(errOut.String())
		if !strings.Contains(plainErr, "tracepipe:") {
			t.Errorf("TTY error missing tracepipe prefix:\n%s", plainErr)
		}
		assertContainsAllFlags(t, "styled error usage", plainErr)
	})

	t.Run("ascii_fallback_allows_color_on_tty_with_pure_ascii_glyphs", func(t *testing.T) {
		cases := []struct {
			name string
			args []string
			env  map[string]string
		}{
			{
				name: "explicit --ascii with --help",
				args: []string{"--ascii", "--help"},
				env:  map[string]string{"NO_COLOR": "", "TRACEPIPE_ASCII": "", "TERM": "xterm-256color", "LANG": "en_US.UTF-8"},
			},
			{
				name: "explicit --ascii with -h",
				args: []string{"--ascii", "-h"},
				env:  map[string]string{"NO_COLOR": "", "TRACEPIPE_ASCII": "", "TERM": "xterm-256color", "LANG": "en_US.UTF-8"},
			},
			{
				name: "TRACEPIPE_ASCII=1",
				args: []string{"--help"},
				env:  map[string]string{"NO_COLOR": "", "TRACEPIPE_ASCII": "1", "TERM": "xterm-256color", "LANG": "en_US.UTF-8"},
			},
			{
				name: "TERM=dumb",
				args: []string{"--help"},
				env:  map[string]string{"NO_COLOR": "", "TRACEPIPE_ASCII": "", "TERM": "dumb", "LANG": "en_US.UTF-8"},
			},
			{
				name: "LC_ALL=C",
				args: []string{"--help"},
				env:  map[string]string{"NO_COLOR": "", "TRACEPIPE_ASCII": "", "TERM": "xterm-256color", "LC_ALL": "C", "LANG": "en_US.UTF-8"},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				for k, v := range tc.env {
					t.Setenv(k, v)
				}
				var out, errOut bytes.Buffer
				deps := runtimeDeps{
					stdin:            strings.NewReader(""),
					stdinIsTerminal:  func() bool { return false },
					stdout:           &out,
					stderr:           &errOut,
					stdoutIsTerminal: func() bool { return true },
					stderrIsTerminal: func() bool { return true },
					stdoutWidth:      func() int { return 80 },
					stderrWidth:      func() int { return 80 },
				}
				if code := run(tc.args, deps); code != 0 {
					t.Fatalf("%s exit = %d, want 0 (stderr=%q)", tc.name, code, errOut.String())
				}
				raw := out.String()
				if !strings.Contains(raw, "\x1b") {
					t.Fatalf("%s expected color on TTY without NO_COLOR", tc.name)
				}
				plain := ingest.StripControl(raw)
				assertPureASCII(t, tc.name, plain)
				assertContainsAllFlags(t, tc.name, plain)
				if !strings.Contains(plain, " | ") || !strings.Contains(plain, "---") {
					t.Errorf("%s expected ASCII separator and rule:\n%s", tc.name, plain)
				}
			})
		}
	})

	t.Run("explicit_no_color_theme_on_tty_emits_zero_ansi", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		t.Setenv("TRACEPIPE_ASCII", "")
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("LANG", "en_US.UTF-8")

		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:            strings.NewReader(""),
			stdinIsTerminal:  func() bool { return false },
			stdout:           &out,
			stderr:           &errOut,
			stdoutIsTerminal: func() bool { return true },
			stdoutWidth:      func() int { return 80 },
		}
		if code := run([]string{"--theme", "no-color", "--help"}, deps); code != 0 {
			t.Fatalf("exit = %d, want 0", code)
		}
		if strings.Contains(out.String(), "\x1b") {
			t.Fatalf("--theme no-color emitted ANSI:\n%q", out.String())
		}
		assertContainsAllFlags(t, "--theme no-color", out.String())
	})
}

func TestCLIOutputTinyZeroWidthAndStackedVsTwoColumnLayout(t *testing.T) {
	light := theme.Default(false)

	for _, w := range []int{-5, 0, 1, 5, 10, 20, 47} {
		for _, styled := range []bool{false, true} {
			opts := cliOutputOpts{
				IsTTY:   styled,
				Width:   w,
				ASCII:   !styled,
				NoColor: !styled,
				Theme:   &light,
			}
			out := renderUsage(opts)
			if !styled && strings.Contains(out, "\x1b") {
				t.Fatalf("width=%d plain emitted ANSI:\n%q", w, out)
			}
			plain := ingest.StripControl(out)
			assertContainsAllFlags(t, "stacked usage", plain)

			// Stacked layout: every flag sits on its own line without side-by-side description.
			for _, f := range allExpectedCLIFlags {
				if !strings.Contains(plain, "\n  "+f+"\n") {
					t.Errorf("width=%d styled=%v expected stacked flag line %q:\n%s", w, styled, f, plain)
				}
			}
		}
	}

	// Width >= 48 uses two-column layout.
	for _, w := range []int{48, 80, 120} {
		out := renderUsage(cliOutputOpts{IsTTY: true, Width: w})
		plain := ingest.StripControl(out)
		assertContainsAllFlags(t, "two-col usage", plain)
		if !strings.Contains(plain, "\n  --demo              Stream ") {
			t.Errorf("width=%d expected two-column layout for --demo:\n%s", w, plain)
		}
	}
}

func TestCLIOutputSanitizesUntrustedControlSequences(t *testing.T) {
	malicious := "\x1b[31mboom\x1b]52;c;bad\x07\x1b[0m\nnext"

	plainErr := renderCLIError(malicious, cliOutputOpts{IsTTY: false, NoColor: true})
	if strings.Contains(plainErr, "\x1b") || strings.Contains(plainErr, "\x07") {
		t.Fatalf("plain CLI error leaked control sequences: %q", plainErr)
	}
	if !strings.Contains(plainErr, "tracepipe: boom next") {
		t.Errorf("plain CLI error unexpected: %q", plainErr)
	}

	styledErr := renderCLIError(malicious, cliOutputOpts{IsTTY: true, NoColor: false})
	if strings.Contains(styledErr, "\x07") || strings.Contains(styledErr, "]52;") {
		t.Fatalf("styled CLI error leaked OSC sequence: %q", styledErr)
	}
	if got := ingest.StripControl(styledErr); got != "tracepipe: boom next\n" {
		t.Errorf("stripped styled CLI error = %q, want %q", got, "tracepipe: boom next\n")
	}

	plainVer := renderVersion("1.0\x1b[31m-evil\x1b[0m", cliOutputOpts{IsTTY: false, NoColor: true})
	if strings.Contains(plainVer, "\x1b") || plainVer != "tracepipe 1.0-evil\n" {
		t.Fatalf("plain version leaked control sequence: %q", plainVer)
	}
}
