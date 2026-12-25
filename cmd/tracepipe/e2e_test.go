package main

import (
	"bytes"
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func buildTestBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "tracepipe")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}
	return bin
}

func detachTTY(cmd *exec.Cmd) {
	if runtime.GOOS != "windows" {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
}

func TestE2EHelpVersionAndUnknownFlagsNoTTY(t *testing.T) {
	bin := buildTestBinary(t)

	t.Run("--help exits 0 with no TTY", func(t *testing.T) {
		cmd := exec.Command(bin, "--help")
		detachTTY(cmd)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("--help failed: %v (stderr=%q)", err, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("unexpected stderr: %q", stderr.String())
		}
		for _, flagName := range []string{"--demo", "--file", "--buffer", "--max-bytes", "--theme", "--help", "--version"} {
			if !strings.Contains(stdout.String(), flagName) {
				t.Errorf("--help output missing %s:\n%s", flagName, stdout.String())
			}
		}
	})

	t.Run("-h exits 0 with no TTY", func(t *testing.T) {
		cmd := exec.Command(bin, "-h")
		detachTTY(cmd)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("-h failed: %v (stderr=%q)", err, stderr.String())
		}
		if !strings.Contains(stdout.String(), "Usage:") {
			t.Errorf("-h output missing Usage:\n%s", stdout.String())
		}
	})

	t.Run("--version exits 0 with no TTY", func(t *testing.T) {
		cmd := exec.Command(bin, "--version")
		detachTTY(cmd)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("--version failed: %v (stderr=%q)", err, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("unexpected stderr: %q", stderr.String())
		}
		if stdout.String() != "tracepipe dev\n" {
			t.Errorf("--version = %q, want %q", stdout.String(), "tracepipe dev\n")
		}
	})

	t.Run("unknown flag exits 2 with usage", func(t *testing.T) {
		cmd := exec.Command(bin, "--unknown-flag")
		detachTTY(cmd)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
			t.Fatalf("err = %v, want exit code 2", err)
		}
		if stdout.Len() != 0 {
			t.Errorf("unexpected stdout: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "Usage:") {
			t.Errorf("stderr missing Usage:\n%s", stderr.String())
		}
	})

	t.Run("unknown --theme exits 2 with usage", func(t *testing.T) {
		cmd := exec.Command(bin, "--theme", "does-not-exist")
		detachTTY(cmd)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
			t.Fatalf("err = %v, want exit code 2", err)
		}
		if stdout.Len() != 0 {
			t.Errorf("unexpected stdout: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "unknown theme") || !strings.Contains(stderr.String(), "Usage:") {
			t.Errorf("stderr missing theme error or Usage:\n%s", stderr.String())
		}
	})
	t.Run("--demo with file exits 2 with usage", func(t *testing.T) {
		cmd := exec.Command(bin, "--demo", "app.log")
		detachTTY(cmd)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
			t.Fatalf("err = %v, want exit code 2", err)
		}
		if stdout.Len() != 0 {
			t.Errorf("unexpected stdout: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "--demo") || !strings.Contains(stderr.String(), "Usage:") {
			t.Errorf("stderr missing --demo error or Usage:\n%s", stderr.String())
		}
	})
}

func TestE2ENoTTYError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX Setsid no-TTY isolation test")
	}
	bin := buildTestBinary(t)
	slogFixture := filepath.Join("..", "..", "testdata", "slog.jsonl")

	t.Run("piped stdin without controlling TTY", func(t *testing.T) {
		cmd := exec.Command(bin)
		detachTTY(cmd)
		cmd.Stdin = strings.NewReader(`{"msg":"hello"}` + "\n")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr

		err := cmd.Run()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() == 0 {
			t.Fatalf("expected non-zero exit, got err=%v", err)
		}
		if !strings.Contains(stderr.String(), "TTY") {
			t.Errorf("stderr should mention TTY, got:\n%s", stderr.String())
		}
	})

	t.Run("file mode without controlling TTY", func(t *testing.T) {
		cmd := exec.Command(bin, slogFixture)
		detachTTY(cmd)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr

		err := cmd.Run()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() == 0 {
			t.Fatalf("expected non-zero exit, got err=%v", err)
		}
		if !strings.Contains(stderr.String(), "TTY") {
			t.Errorf("stderr should mention TTY, got:\n%s", stderr.String())
		}
	})

	t.Run("demo mode without controlling TTY", func(t *testing.T) {
		cmd := exec.Command(bin, "--demo")
		detachTTY(cmd)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr

		err := cmd.Run()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() == 0 {
			t.Fatalf("expected non-zero exit, got err=%v", err)
		}
		if !strings.Contains(stderr.String(), "TTY") {
			t.Errorf("stderr should mention TTY, got:\n%s", stderr.String())
		}
	})
}
