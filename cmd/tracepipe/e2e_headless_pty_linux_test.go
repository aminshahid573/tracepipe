//go:build linux

package main

import (
	"bytes"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ingest"
)

func runHeadlessOnPTY(t *testing.T, bin string, env []string, stdinTTY bool, args ...string) (int, string, string) {
	t.Helper()
	master, slave := openPTY(t)

	var ptyBuf syncedBuffer
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		_, _ = io.Copy(&ptyBuf, master)
	}()

	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Stdout = slave
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if stdinTTY {
		cmd.Stdin = slave
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setsid:  true,
			Setctty: true,
			Ctty:    0,
		}
	} else {
		cmd.Stdin = strings.NewReader("")
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setsid:  true,
			Setctty: true,
			Ctty:    1,
		}
	}

	err := cmd.Run()
	_ = slave.Close()
	select {
	case <-drainDone:
	case <-time.After(2 * time.Second):
	}

	if err == nil {
		return 0, ptyBuf.String(), stderr.String()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), ptyBuf.String(), stderr.String()
	}
	t.Fatalf("exec %v on PTY failed unexpectedly: %v", args, err)
	return -1, ptyBuf.String(), stderr.String()
}

func TestE2EHeadlessPTYStylingNoColorAndCompletion(t *testing.T) {
	bin := buildTestBinary(t)
	spansFixture := filepath.Join("..", "..", "testdata", "spans.jsonl")

	colorEnv := ptyTestEnv(t, "TERM=xterm-256color", "COLORTERM=truecolor")
	noColorEnv := ptyTestEnv(t, "TERM=xterm-256color", "COLORTERM=truecolor", "NO_COLOR=1")

	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "trace", args: []string{"trace", "a94f1c8e", spansFixture}, want: "WATERFALL"},
		{name: "diff", args: []string{"diff", "b102dead", "a94f1c8e", spansFixture}, want: "DIFF"},
		{name: "errors", args: []string{"errors", spansFixture}, want: "errors across"},
		{name: "stats", args: []string{"stats", spansFixture}, want: "entries: 11"},
		{name: "filter", args: []string{"filter", "--lvl", "err", spansFixture}, want: "charge gateway timeout"},
		{name: "no-tui", args: []string{"--no-tui", spansFixture}, want: "POST /v1/checkout failed"},
	}

	for _, tc := range cases {
		t.Run(tc.name+"_tty_styled", func(t *testing.T) {
			code, out, errOut := runHeadlessOnPTY(t, bin, colorEnv, false, tc.args...)
			if code != 0 || errOut != "" {
				t.Fatalf("%s TTY: code=%d stderr=%q", tc.name, code, errOut)
			}
			if !strings.Contains(out, "\x1b[") {
				t.Fatalf("%s TTY expected Lip Gloss ANSI styling, got plain output:\n%s", tc.name, out)
			}
			plain := ingest.StripControl(out)
			if !strings.Contains(plain, tc.want) {
				t.Errorf("%s TTY stripped output missing %q:\n%s", tc.name, tc.want, plain)
			}
		})

		t.Run(tc.name+"_tty_NO_COLOR", func(t *testing.T) {
			code, out, errOut := runHeadlessOnPTY(t, bin, noColorEnv, false, tc.args...)
			if code != 0 || errOut != "" {
				t.Fatalf("%s NO_COLOR=1: code=%d stderr=%q", tc.name, code, errOut)
			}
			assertNoANSI(t, tc.name+" TTY NO_COLOR=1", out)
			if !strings.Contains(out, tc.want) {
				t.Errorf("%s NO_COLOR=1 output missing %q:\n%s", tc.name, tc.want, out)
			}
		})

		t.Run(tc.name+"_tty_no_color_flag", func(t *testing.T) {
			args := append([]string{"--no-color"}, tc.args...)
			code, out, errOut := runHeadlessOnPTY(t, bin, colorEnv, false, args...)
			if code != 0 || errOut != "" {
				t.Fatalf("%s --no-color: code=%d stderr=%q", tc.name, code, errOut)
			}
			assertNoANSI(t, tc.name+" TTY --no-color", out)
			if !strings.Contains(out, tc.want) {
				t.Errorf("%s --no-color output missing %q:\n%s", tc.name, tc.want, out)
			}
		})
	}

	t.Run("completion_bash_on_tty_emits_zero_ansi", func(t *testing.T) {
		code, out, errOut := runHeadlessOnPTY(t, bin, colorEnv, false, "completion", "bash")
		if code != 0 || errOut != "" {
			t.Fatalf("completion bash on TTY: code=%d stderr=%q", code, errOut)
		}
		assertNoANSI(t, "completion bash TTY", out)
		if !strings.Contains(out, "__start_tracepipe") {
			t.Errorf("completion bash on TTY missing __start_tracepipe")
		}
	})
}

func TestE2EHeadlessPTYTerminalStdinWithNoFilesExits2(t *testing.T) {
	bin := buildTestBinary(t)
	env := ptyTestEnv(t, "NO_COLOR=1")

	for _, args := range [][]string{
		{"trace", "a94f1c8e"},
		{"diff", "b102dead", "a94f1c8e"},
		{"errors"},
		{"stats"},
		{"filter"},
		{"--no-tui"},
	} {
		code, out, errOut := runHeadlessOnPTY(t, bin, env, true, args...)
		if code != 2 {
			t.Errorf("%v with TTY stdin: code=%d, want 2 (stdout=%q stderr=%q)", args, code, out, errOut)
		}
		if out != "" {
			t.Errorf("%v with TTY stdin unexpected stdout: %q", args, out)
		}
		if !strings.Contains(errOut, "Usage:") {
			t.Errorf("%v with TTY stdin stderr missing Usage:\n%s", args, errOut)
		}
	}
}
