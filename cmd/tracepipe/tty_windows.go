//go:build windows

package main

import (
	"os"
	"syscall"
)

func isTerminalFile(f *os.File) bool {
	if f == nil {
		return false
	}
	var mode uint32
	err := syscall.GetConsoleMode(syscall.Handle(f.Fd()), &mode)
	return err == nil
}
