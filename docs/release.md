# Release builds

TracePipe builds as a single pure-Go binary with `CGO_ENABLED=0` and no C toolchain or shared library runtime dependencies.

## Build commands

Build the host release binary:

    make release VERSION=v1.0.0

Cross-compile all six release targets into `dist/`:

    make release-all VERSION=v1.0.0

Manual command for a single target:

    CGO_ENABLED=0 GOOS=<os> GOARCH=<arch> go build -trimpath \
      -ldflags "-s -w -X main.version=<version>" \
      -o tracepipe ./cmd/tracepipe

Remove the local binary and `dist/` build outputs:

    make clean

Note: `go test -race ./...` requires cgo and a C compiler for local development; release binaries always use `CGO_ENABLED=0`.

## Verifying no CGO requirement

Check that no package in the dependency graph uses cgo files for any target:

    CGO_ENABLED=0 GOOS=<os> GOARCH=<arch> go list -deps \
      -f '{{if .CgoFiles}}{{.ImportPath}}: {{.CgoFiles}}{{end}}' ./cmd/tracepipe

Confirm static linkage on Linux binaries (`ldd` reports `not a dynamic executable` or `statically linked`) and verify build settings with `go version -m <binary>` (`CGO_ENABLED=0`).

## Platform verification status

| Target | Build (`CGO_ENABLED=0`) | `go vet` | Runtime execution |
|---|---|---|---|
| `linux/amd64` | Compiled | Verified | Run (host platform: tests, PTY e2e, `--version`, `--help`) |
| `linux/arm64` | Compiled only | Verified | Not run (no `linux/arm64` host) |
| `darwin/amd64` | Compiled only | Verified | Not run (no macOS host) |
| `darwin/arm64` | Compiled only | Verified | Not run (no macOS host) |
| `windows/amd64` | Compiled only | Verified | Not run (no Windows host) |
| `windows/arm64` | Compiled only | Verified | Not run (no Windows host) |

Only `linux/amd64` was executed. The other five targets (`linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`, `windows/arm64`) were cross-compiled and vetted only.

## Windows TTY behaviour

The notes below are based on code inspection (`cmd/tracepipe/tty_windows.go`, `cmd/tracepipe/main.go`, `charm.land/bubbletea/v2`, and `github.com/charmbracelet/ultraviolet`) and library documentation, not direct runtime testing on Windows:

- **Console detection and width**: `cmd/tracepipe/tty_windows.go` calls `GetConsoleMode` and `GetConsoleScreenBufferInfo` in `kernel32.dll` via `syscall` (no cgo) to detect whether a standard stream is a Windows console and read its window width.
- **Piped stdin with interactive UI**: `tea.OpenTTY()` (via `ultraviolet/tty_windows.go`) opens `CONIN$` and `CONOUT$` explicitly when starting the UI, keeping piped log input on stdin separate from interactive keyboard input and console rendering.
- **Virtual terminal mode**: Bubble Tea v2 enables `ENABLE_VIRTUAL_TERMINAL_INPUT`, `ENABLE_VIRTUAL_TERMINAL_PROCESSING`, and `DISABLE_NEWLINE_AUTO_RETURN` on console handles. Modern Windows Terminal / ConPTY (Windows 10 1903+ / Windows 11) is expected for full ANSI colors, Unicode glyphs, mouse wheel scrolling, and OSC 52 clipboard copy (`y` / `Y`). Older `cmd.exe` / conhost sessions may require `--ascii` or `NO_COLOR=1`.
- **MSYS2 / Git Bash (mintty)**: mintty emulates terminals over pipes rather than a Win32 console, so `GetConsoleMode` returns false and `CONIN$`/`CONOUT$` are unavailable. Run inside Windows Terminal, PowerShell, or native ConPTY instead.
- **Process signals and suspend**: `Ctrl+Z` process-group suspend is a no-op on Windows (`tea` / `ultraviolet` do not send `SIGTSTP`), and POSIX `Setsid` no-TTY isolation tests are skipped on Windows. Use `q` or `Ctrl+C` to exit.
- **Config paths**: optional preferences and custom themes resolve under `$XDG_CONFIG_HOME\tracepipe` when `XDG_CONFIG_HOME` is set, otherwise `%USERPROFILE%\.config\tracepipe` (via `os.UserHomeDir`).
