//go:build linux

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

const (
	ioctlTIOCGPTN   = 0x80045430
	ioctlTIOCSPTLCK = 0x40045431
)

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()

	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("PTY unavailable (open /dev/ptmx): %v", err)
	}

	var ptyNum uint32
	if _, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		ptmx.Fd(),
		ioctlTIOCGPTN,
		uintptr(unsafe.Pointer(&ptyNum)),
	); errno != 0 {
		_ = ptmx.Close()
		t.Skipf("PTY unavailable (TIOCGPTN): %v", errno)
	}

	var unlock int32
	if _, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		ptmx.Fd(),
		ioctlTIOCSPTLCK,
		uintptr(unsafe.Pointer(&unlock)),
	); errno != 0 {
		_ = ptmx.Close()
		t.Skipf("PTY unavailable (TIOCSPTLCK): %v", errno)
	}

	slavePath := fmt.Sprintf("/dev/pts/%d", ptyNum)
	pts, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = ptmx.Close()
		t.Skipf("PTY unavailable (open %s): %v", slavePath, err)
	}

	ws := winsize{Row: 24, Col: 80}
	_, _, _ = syscall.Syscall(
		syscall.SYS_IOCTL,
		pts.Fd(),
		syscall.TIOCSWINSZ,
		uintptr(unsafe.Pointer(&ws)),
	)

	t.Cleanup(func() {
		_ = pts.Close()
		_ = ptmx.Close()
	})
	return ptmx, pts
}

func getTermios(t *testing.T, f *os.File) syscall.Termios {
	t.Helper()
	var termios syscall.Termios
	if _, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		f.Fd(),
		syscall.TCGETS,
		uintptr(unsafe.Pointer(&termios)),
	); errno != 0 {
		t.Fatalf("TCGETS failed: %v", errno)
	}
	return termios
}

func waitForRawMode(t *testing.T, slave *os.File, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		termios := getTermios(t, slave)
		if termios.Lflag&(syscall.ICANON|syscall.ECHO) == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for TUI to enter raw mode")
}

func assertTerminalRestored(t *testing.T, slave *os.File, orig syscall.Termios) {
	t.Helper()
	got := getTermios(t, slave)
	if got.Lflag&syscall.ICANON == 0 || got.Lflag&syscall.ECHO == 0 {
		t.Fatalf("terminal not restored: Lflag=%#x (want ICANON|ECHO set; orig=%#x)", got.Lflag, orig.Lflag)
	}
}

type syncedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncedBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncedBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func drainPTYMaster(master *os.File) *syncedBuffer {
	out := &syncedBuffer{}
	go func() {
		_, _ = io.Copy(out, master)
	}()
	return out
}

// ptyTestEnv isolates PTY child processes from the developer's optional
// config.toml and NO_COLOR setting so tests always start from defaults.
func ptyTestEnv(t *testing.T, extra ...string) []string {
	t.Helper()
	dir := t.TempDir()
	env := append(envWithoutNoColor(os.Environ()),
		"XDG_CONFIG_HOME="+dir,
		"HOME="+dir,
	)
	return append(env, extra...)
}

func TestE2EPTYStdinIsTerminalPrintsUsage(t *testing.T) {
	master, slave := openPTY(t)
	_ = drainPTYMaster(master)
	bin := buildTestBinary(t)

	cmd := exec.Command(bin)
	cmd.Env = ptyTestEnv(t)
	cmd.Stdin = slave
	cmd.Stdout = slave
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() == 0 {
		t.Fatalf("expected non-zero exit when stdin is a terminal, got err=%v", err)
	}
	if !strings.Contains(stderr.String(), "Usage:") {
		t.Errorf("stderr missing Usage:\n%s", stderr.String())
	}
}

func TestE2EPTYPipedStdinEOFThenQuitRestoresTerminal(t *testing.T) {
	master, slave := openPTY(t)
	orig := getTermios(t, slave)
	ptyOut := drainPTYMaster(master)
	bin := buildTestBinary(t)

	fixtureBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "slog.jsonl"))
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bin)
	cmd.Env = ptyTestEnv(t)
	cmd.Stdin = bytes.NewReader(fixtureBytes)
	cmd.Stdout = slave
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    1,
	}

	if err := cmd.Start(); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	waitForRawMode(t, slave, 5*time.Second)

	// Wait briefly for EOF banner and verify process stays open past stdin EOF.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(ptyOut.String(), "[EOF]") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case err := <-waitCh:
		t.Fatalf("process exited prematurely after EOF: err=%v stderr=%q", err, stderr.String())
	case <-time.After(100 * time.Millisecond):
	}

	if _, err := master.Write([]byte("q")); err != nil {
		t.Fatalf("write q to PTY: %v", err)
	}

	// Wait for quit confirmation dialog and verify q alone does not exit.
	confirmDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(confirmDeadline) {
		if strings.Contains(ptyOut.String(), "Are you sure you want to quit?") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case err := <-waitCh:
		t.Fatalf("process exited on q without confirmation: err=%v stderr=%q", err, stderr.String())
	case <-time.After(50 * time.Millisecond):
	}

	if _, err := master.Write([]byte("y")); err != nil {
		t.Fatalf("write y to PTY: %v", err)
	}

	select {
	case err := <-waitCh:
		if err != nil {
			t.Fatalf("process exited with error after q+y: %v (stderr=%q)", err, stderr.String())
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("timed out waiting for process to exit after q+y")
	}

	assertTerminalRestored(t, slave, orig)
}

func TestE2EPTYFileModeCtrlCRestoresTerminal(t *testing.T) {
	master, slave := openPTY(t)
	orig := getTermios(t, slave)
	ptyOut := drainPTYMaster(master)
	bin := buildTestBinary(t)

	slogPath := filepath.Join("..", "..", "testdata", "slog.jsonl")
	zapPath := filepath.Join("..", "..", "testdata", "zap.jsonl")

	cmd := exec.Command(bin, "--file", slogPath, zapPath)
	cmd.Env = ptyTestEnv(t)
	cmd.Stdin = slave
	cmd.Stdout = slave
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    1,
	}

	if err := cmd.Start(); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	waitForRawMode(t, slave, 5*time.Second)

	// First ctrl+c opens the quit confirmation dialog without exiting.
	if _, err := master.Write([]byte{0x03}); err != nil {
		t.Fatalf("write first ctrl+c to PTY: %v", err)
	}
	confirmDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(confirmDeadline) {
		if strings.Contains(ptyOut.String(), "Are you sure you want to quit?") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case err := <-waitCh:
		t.Fatalf("process exited on first ctrl+c without confirmation: err=%v stderr=%q", err, stderr.String())
	case <-time.After(50 * time.Millisecond):
	}

	// Second ctrl+c force-quits cleanly.
	if _, err := master.Write([]byte{0x03}); err != nil {
		t.Fatalf("write second ctrl+c to PTY: %v", err)
	}

	select {
	case err := <-waitCh:
		if err != nil {
			t.Fatalf("process exited with error after ctrl+c ctrl+c: %v (stderr=%q)", err, stderr.String())
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("timed out waiting for process to exit after ctrl+c ctrl+c")
	}

	assertTerminalRestored(t, slave, orig)
}

func TestE2EPTYSIGTERMRestoresTerminal(t *testing.T) {
	master, slave := openPTY(t)
	orig := getTermios(t, slave)
	_ = drainPTYMaster(master)
	bin := buildTestBinary(t)

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()

	if _, err := pw.WriteString(`{"msg":"streaming"}` + "\n"); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bin)
	cmd.Env = ptyTestEnv(t)
	cmd.Stdin = pr
	cmd.Stdout = slave
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    1,
	}

	if err := cmd.Start(); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	waitForRawMode(t, slave, 5*time.Second)

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}

	select {
	case err := <-waitCh:
		if err != nil {
			t.Fatalf("process exited with error on SIGTERM: %v (stderr=%q)", err, stderr.String())
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("timed out waiting for process to exit after SIGTERM")
	}

	assertTerminalRestored(t, slave, orig)
}

func TestE2EPTYExplicitThemeOverridesNoColorEnv(t *testing.T) {
	master, slave := openPTY(t)
	orig := getTermios(t, slave)
	ptyOut := drainPTYMaster(master)
	bin := buildTestBinary(t)

	slogFixture := filepath.Join("..", "..", "testdata", "slog.jsonl")
	cmd := exec.Command(bin, "--theme", "nostromo", slogFixture)
	cmd.Env = ptyTestEnv(t, "NO_COLOR=1", "TERM=xterm-256color", "COLORTERM=truecolor")
	cmd.Stdin = slave
	cmd.Stdout = slave
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    1,
	}

	if err := cmd.Start(); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	waitForRawMode(t, slave, 5*time.Second)

	// Wait for nostromo's TrueColor BgBase (#080609 -> 48;2;8;6;9) to be rendered on the PTY.
	deadline := time.Now().Add(5 * time.Second)
	sawColor := false
	for time.Now().Before(deadline) {
		if strings.Contains(ptyOut.String(), "48;2;8;6;9") {
			sawColor = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if _, err := master.Write([]byte{0x03, 0x03}); err != nil {
		t.Fatalf("write ctrl+c ctrl+c: %v", err)
	}
	select {
	case err := <-waitCh:
		if err != nil {
			t.Fatalf("process exited with error: %v (stderr=%q)", err, stderr.String())
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("timed out waiting for exit")
	}

	assertTerminalRestored(t, slave, orig)
	if !sawColor {
		t.Fatalf("NO_COLOR=1 --theme nostromo did not emit nostromo TrueColor BgBase (48;2;8;6;9) on PTY; output len=%d", len(ptyOut.String()))
	}
}

func TestE2EPTYDemoModeRendersLiveAndQuitsCleanly(t *testing.T) {
	master, slave := openPTY(t)
	orig := getTermios(t, slave)
	ptyOut := drainPTYMaster(master)
	bin := buildTestBinary(t)

	// Stdin is the PTY slave (a terminal), proving --demo runs without piped input.
	cmd := exec.Command(bin, "--demo")
	cmd.Env = ptyTestEnv(t)
	cmd.Stdin = slave
	cmd.Stdout = slave
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	waitForRawMode(t, slave, 5*time.Second)

	// Wait for LIVE demo output showing errors/services from the backfill.
	deadline := time.Now().Add(3 * time.Second)
	sawLive := false
	for time.Now().Before(deadline) {
		out := ptyOut.String()
		if strings.Contains(out, "LIVE") && strings.Contains(out, "ERR") {
			sawLive = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !sawLive {
		_ = cmd.Process.Kill()
		t.Fatalf("timed out waiting for LIVE demo output with ERR rows (len=%d, stderr=%q)", len(ptyOut.String()), stderr.String())
	}

	// Quit cleanly via q + y and confirm terminal is restored.
	if _, err := master.Write([]byte("q")); err != nil {
		t.Fatalf("write q to PTY: %v", err)
	}
	confirmDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(confirmDeadline) {
		if strings.Contains(ptyOut.String(), "Are you sure you want to quit?") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := master.Write([]byte("y")); err != nil {
		t.Fatalf("write y to PTY: %v", err)
	}

	select {
	case err := <-waitCh:
		if err != nil {
			t.Fatalf("process exited with error after q+y: %v (stderr=%q)", err, stderr.String())
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("timed out waiting for --demo process to exit after q+y")
	}

	assertTerminalRestored(t, slave, orig)
}

func TestE2EPTYFollowModeAppendsAndCtrlCRestoresTerminal(t *testing.T) {
	master, slave := openPTY(t)
	orig := getTermios(t, slave)
	ptyOut := drainPTYMaster(master)
	bin := buildTestBinary(t)

	dir := t.TempDir()
	logPath := filepath.Join(dir, "app.jsonl")
	if err := os.WriteFile(logPath, []byte(`{"time":"2026-12-23T10:00:01Z","level":"INFO","service":"api","msg":"initial-follow-row"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bin, "--follow", filepath.Join(dir, "*.jsonl"))
	cmd.Env = ptyTestEnv(t)
	cmd.Stdin = slave
	cmd.Stdout = slave
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    1,
	}

	if err := cmd.Start(); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	waitForRawMode(t, slave, 5*time.Second)

	// Wait for the initial entry to render and confirm status is LIVE (not EOF).
	deadline := time.Now().Add(4 * time.Second)
	sawInitial := false
	for time.Now().Before(deadline) {
		out := ptyOut.String()
		if strings.Contains(out, "initial-follow-row") && strings.Contains(out, "LIVE") {
			sawInitial = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !sawInitial {
		_ = cmd.Process.Kill()
		t.Fatalf("timed out waiting for initial LIVE follow render (len=%d, stderr=%q)", len(ptyOut.String()), stderr.String())
	}

	// Append a new line after initial EOF and verify it renders live in the TUI.
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"time":"2026-12-23T10:00:02Z","level":"ERROR","service":"api","msg":"live-appended-row"}` + "\n"); err != nil {
		_ = f.Close()
		_ = cmd.Process.Kill()
		t.Fatal(err)
	}
	_ = f.Close()

	appendDeadline := time.Now().Add(4 * time.Second)
	sawAppended := false
	for time.Now().Before(appendDeadline) {
		if strings.Contains(ptyOut.String(), "live-appended-row") {
			sawAppended = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !sawAppended {
		_ = cmd.Process.Kill()
		t.Fatalf("timed out waiting for live-appended-row on PTY (len=%d, stderr=%q)", len(ptyOut.String()), stderr.String())
	}

	// Exit cleanly via ctrl+c ctrl+c and confirm terminal restoration.
	if _, err := master.Write([]byte{0x03}); err != nil {
		t.Fatalf("write first ctrl+c: %v", err)
	}
	confirmDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(confirmDeadline) {
		if strings.Contains(ptyOut.String(), "Are you sure you want to quit?") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := master.Write([]byte{0x03}); err != nil {
		t.Fatalf("write second ctrl+c: %v", err)
	}

	select {
	case err := <-waitCh:
		if err != nil {
			t.Fatalf("process exited with error after ctrl+c ctrl+c: %v (stderr=%q)", err, stderr.String())
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("timed out waiting for --follow process to exit after ctrl+c ctrl+c")
	}

	assertTerminalRestored(t, slave, orig)
}
