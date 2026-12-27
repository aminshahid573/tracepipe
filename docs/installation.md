# Installation

Release archives and the Homebrew formula are published automatically on tagged `v*` releases. The main repository (`aminshahid573/tracepipe`) must be public so Homebrew can download release archives from GitHub Releases.

## Homebrew (macOS / Linux)

```sh
brew install aminshahid573/tracepipe/tracepipe
```

Or tap first:

```sh
brew tap aminshahid573/tracepipe && brew install tracepipe
```

Verify the install:

```sh
tracepipe --version
```

Homebrew automatically installs Bash, Zsh, and Fish shell completions alongside the binary. Bash completion requires the `bash-completion` package to be installed and sourced in your shell profile (and Zsh requires `compinit` after `brew shellenv`).

## Prebuilt binaries (GitHub Releases)

Tagged releases publish static `CGO_ENABLED=0` archives (`tar.gz` for Linux/macOS, `zip` for Windows) for `linux`, `darwin`, and `windows` (`amd64` and `arm64`), along with `checksums.txt`, on [GitHub Releases](https://github.com/aminshahid573/tracepipe/releases).

Verify the downloaded archive against `checksums.txt`:

```sh
# Linux
sha256sum -c checksums.txt --ignore-missing

# macOS
shasum -a 256 -c checksums.txt --ignore-missing
```

Extract the binary onto your `PATH` and verify it runs:

```sh
tar -xzf tracepipe_<version>_<os>_<arch>.tar.gz
./tracepipe --version
```

Raw release archives do not install shell completions automatically; see [Headless CLI](headless-cli.md#tracepipe-completion-bashzshfish) for the one-time setup (Bash requires `bash-completion`).

## `go install`

Requires Go `1.27.0` or newer. Installs `tracepipe` into `$(go env GOPATH)/bin` (make sure that directory is on your `PATH`):

```sh
go install github.com/aminshahid573/tracepipe/cmd/tracepipe@v1.0.0
tracepipe --version
```

`--version` reads the module version from Go build info and reports the installed tag (for example `tracepipe v1.0.0`). `go install` does not install shell completions automatically; see [Headless CLI](headless-cli.md#tracepipe-completion-bashzshfish) for the one-time setup (Bash requires `bash-completion`).

## Build from source

### Requirements

- Go `1.27.0` or newer (`go.mod` targets `go 1.27.0`, toolchain `go1.27.5`).
- A C compiler is required only for `go test -race ./...` (`make race` / `make check`). Normal and release builds use pure Go (`CGO_ENABLED=0`).

### Build

```sh
git clone https://github.com/aminshahid573/tracepipe.git
cd tracepipe
make build
```

This writes `./tracepipe` in the repository root. Run it directly or move it onto your `PATH`:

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
