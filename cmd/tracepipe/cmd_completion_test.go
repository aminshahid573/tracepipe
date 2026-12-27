package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/aminshahid573/tracepipe/internal/ingest"
)

type completionFailWriter struct{}

func (completionFailWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestCompletionSubcommandGeneratesScripts(t *testing.T) {
	t.Setenv("NO_COLOR", "")

	cases := []struct {
		shell   string
		markers []string
	}{
		{
			shell:   "bash",
			markers: []string{"__start_tracepipe", "complete -o", "trace", "diff", "errors", "stats", "filter", "completion"},
		},
		{
			shell:   "zsh",
			markers: []string{"#compdef tracepipe", "_tracepipe"},
		},
		{
			shell:   "fish",
			markers: []string{"# fish completion for tracepipe", "__tracepipe_perform_completion", "complete -c tracepipe"},
		},
	}

	for _, tc := range cases {
		for _, isTTY := range []bool{false, true} {
			name := tc.shell
			if isTTY {
				name += "_tty"
			} else {
				name += "_piped"
			}
			t.Run(name, func(t *testing.T) {
				var out, errOut bytes.Buffer
				deps := runtimeDeps{
					stdin:            strings.NewReader(""),
					stdinIsTerminal:  func() bool { return true },
					stdout:           &out,
					stderr:           &errOut,
					stdoutIsTerminal: func() bool { return isTTY },
					stderrIsTerminal: func() bool { return isTTY },
					stdoutWidth:      func() int { return 100 },
					stderrWidth:      func() int { return 100 },
				}

				code := run([]string{"completion", tc.shell}, deps)
				if code != exitOK {
					t.Fatalf("completion %s exit = %d, want 0 (stderr=%q)", tc.shell, code, errOut.String())
				}
				if errOut.Len() != 0 {
					t.Errorf("unexpected stderr: %q", errOut.String())
				}
				script := out.String()
				if len(script) == 0 {
					t.Fatalf("completion %s emitted empty script", tc.shell)
				}
				if strings.Contains(script, "\x1b") {
					t.Fatalf("completion %s emitted ANSI escape sequences", tc.shell)
				}
				for _, m := range tc.markers {
					if !strings.Contains(script, m) {
						t.Errorf("completion %s missing marker %q", tc.shell, m)
					}
				}
			})
		}
	}
}

func TestCompletionSubcommandHelpAndDefaultDisabled(t *testing.T) {
	t.Setenv("NO_COLOR", "")

	var out, errOut bytes.Buffer
	deps := runtimeDeps{
		stdin:            strings.NewReader(""),
		stdinIsTerminal:  func() bool { return true },
		stdout:           &out,
		stderr:           &errOut,
		stdoutIsTerminal: func() bool { return false },
		stderrIsTerminal: func() bool { return false },
	}

	rootCmd, _ := newRootCommand(deps, nil, "")
	if !rootCmd.CompletionOptions.DisableDefaultCmd {
		t.Fatal("rootCmd.CompletionOptions.DisableDefaultCmd = false, want true")
	}
	completionCount := 0
	for _, sub := range rootCmd.Commands() {
		if sub.Name() == "completion" {
			completionCount++
		}
	}
	if completionCount != 1 {
		t.Fatalf("found %d completion subcommands, want 1", completionCount)
	}

	for _, args := range [][]string{
		{"completion", "--help"},
		{"completion", "-h"},
	} {
		out.Reset()
		errOut.Reset()
		if code := run(args, deps); code != exitOK {
			t.Fatalf("run(%v) exit = %d, want 0 (stderr=%q)", args, code, errOut.String())
		}
		if errOut.Len() != 0 {
			t.Errorf("run(%v) unexpected stderr: %q", args, errOut.String())
		}
		if !strings.Contains(out.String(), "Usage:") || !strings.Contains(out.String(), "completion <shell>") {
			t.Errorf("run(%v) usage missing completion entry:\n%s", args, out.String())
		}
	}
}

func TestCompletionSubcommandUsageAndRuntimeErrors(t *testing.T) {
	t.Setenv("NO_COLOR", "")

	badCases := []struct {
		name        string
		args        []string
		wantErrPart string
	}{
		{
			name:        "missing shell",
			args:        []string{"completion"},
			wantErrPart: "requires a shell argument",
		},
		{
			name:        "unsupported shell",
			args:        []string{"completion", "powershell"},
			wantErrPart: "unsupported shell",
		},
		{
			name:        "empty shell",
			args:        []string{"completion", ""},
			wantErrPart: "unsupported shell",
		},
		{
			name:        "extra args",
			args:        []string{"completion", "bash", "zsh"},
			wantErrPart: "single shell argument",
		},
		{
			name:        "json flag rejected",
			args:        []string{"completion", "bash", "--json"},
			wantErrPart: "not supported by completion",
		},
		{
			name:        "md flag rejected",
			args:        []string{"completion", "fish", "--md"},
			wantErrPart: "not supported by completion",
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			deps := runtimeDeps{
				stdin:            strings.NewReader(""),
				stdinIsTerminal:  func() bool { return false },
				stdout:           &out,
				stderr:           &errOut,
				stdoutIsTerminal: func() bool { return false },
				stderrIsTerminal: func() bool { return false },
			}
			code := run(tc.args, deps)
			if code != exitUsage {
				t.Fatalf("run(%v) exit = %d, want %d (stderr=%q)", tc.args, code, exitUsage, errOut.String())
			}
			if out.Len() != 0 {
				t.Errorf("run(%v) unexpected stdout: %q", tc.args, out.String())
			}
			stderr := errOut.String()
			if !strings.Contains(stderr, tc.wantErrPart) || !strings.Contains(stderr, "Usage:") {
				t.Errorf("run(%v) stderr missing %q or Usage:\n%s", tc.args, tc.wantErrPart, stderr)
			}
		})
	}

	t.Run("unsupported shell with control sequences is sanitized", func(t *testing.T) {
		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:            strings.NewReader(""),
			stdinIsTerminal:  func() bool { return false },
			stdout:           &out,
			stderr:           &errOut,
			stdoutIsTerminal: func() bool { return false },
			stderrIsTerminal: func() bool { return false },
		}
		badShell := "\x1b[31msh\x1b]52;c;evil\x07\x1b[0m"
		code := run([]string{"completion", badShell}, deps)
		if code != exitUsage {
			t.Fatalf("exit = %d, want %d", code, exitUsage)
		}
		stderr := errOut.String()
		if strings.ContainsAny(stderr, "\x1b\x07") || strings.Contains(stderr, "]52;") {
			t.Fatalf("stderr leaked control sequences: %q", stderr)
		}
		if ingest.StripControl(stderr) != stderr {
			t.Fatalf("stderr not clean after StripControl: %q", stderr)
		}
	})

	t.Run("writer failure exits 1", func(t *testing.T) {
		var errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:            strings.NewReader(""),
			stdinIsTerminal:  func() bool { return false },
			stdout:           completionFailWriter{},
			stderr:           &errOut,
			stdoutIsTerminal: func() bool { return false },
			stderrIsTerminal: func() bool { return false },
		}
		code := run([]string{"completion", "bash"}, deps)
		if code != exitRuntime {
			t.Fatalf("exit = %d, want %d (stderr=%q)", code, exitRuntime, errOut.String())
		}
		if !strings.Contains(errOut.String(), "write failed") {
			t.Errorf("stderr missing write error: %q", errOut.String())
		}
	})
}
