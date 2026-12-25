//go:build windows

package main

import "os/exec"

// detachTTY is a no-op on Windows because POSIX Setsid is unavailable;
// POSIX no-TTY isolation tests in e2e_test.go skip on Windows.
func detachTTY(*exec.Cmd) {}
