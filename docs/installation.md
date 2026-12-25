# Installation

TracePipe is currently installed by building from source. Pre-built release packages and Homebrew formulas are planned for a later release.

## Requirements

- Go `1.27.0` or newer (`go.mod` targets `go 1.27.0`, toolchain `go1.27.5`).
- A C compiler is required only for `go test -race ./...` (`make race` / `make check`). Normal and release builds use pure Go (`CGO_ENABLED=0`).

## Build from source

```sh
git clone https://github.com/aminshahid573/tracepipe.git
cd tracepipe
make build
```

This writes the binary to `./tracepipe` in the repository root. Run it directly or move it onto your `PATH`:

```sh
./tracepipe --version
./tracepipe --demo
```

To build without `make`:

```sh
go build -o tracepipe ./cmd/tracepipe
```

## Verify the build

Run formatting, `go vet`, race tests, and a build:

```sh
make check
```

Individual targets in the `Makefile`:

| Target | Command |
|---|---|
| `make build` | `go build -o tracepipe ./cmd/tracepipe` |
| `make fmt` | Check `gofmt -l .` produces no output |
| `make vet` | `go vet ./...` |
| `make test` | `go test ./...` |
| `make race` | `go test -race ./...` |
| `make check` | `fmt`, `vet`, `race`, `build` |
| `make release VERSION=v1.0.0` | Static `CGO_ENABLED=0` build for host OS/arch |
| `make release-all VERSION=v1.0.0` | Cross-compile all 6 release targets into `dist/` |
| `make clean` | Remove `./tracepipe` and `dist/` |

For cross-compilation details, static linkage checks, and platform verification status, see [release.md](release.md).
