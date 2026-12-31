![TracePipe](docs/assets/banner.png)

<p align="center">
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white" alt="Go Version"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-yellow.svg" alt="License: MIT"></a>
  <a href="https://github.com/aminshahid573/tracepipe/pulls"><img src="https://img.shields.io/badge/PRs-welcome-brightgreen.svg" alt="PRs Welcome"></a>
</p>

## TracePipe

A terminal explorer for piped JSON logs. TracePipe is a single-binary TUI that turns mixed-format JSON logs from stdin or files into a cross-service request debugger with a span waterfall. Given one error line, reconstruct the full cross-service request, its span waterfall, and the slow or failing span. Pipe `docker compose logs`, `kubectl logs`, or pass log files directly—no ports, collectors, required config files, or browser.

![Tracepipe Demo](docs/assets/7ce2f89a-91fe-4ed8-81df-bb455556a46e-ezgif.com-optimize.gif)


## Quick start

```sh
tracepipe --demo
docker compose logs -f | tracepipe
kubectl logs -f api | tracepipe
tracepipe app.log server.json
tracepipe --follow "/var/log/app/*.log"
kubectl logs -f api | tracepipe filter --lvl err --json | jq .
tracepipe errors --group --fail-on-error app.log
tracepipe stats "/var/log/app/*.log"
tracepipe ask "why did checkout fail?" --trace 76f3cc95 app.log --md
```

### 3-second error path

Run `tracepipe --demo`, then:

1. Press `e` to show errors only.
2. Press `t` on an error line to isolate the full request across services.
3. Press `w` to open the span waterfall and spot the slow or failing span.
4. Press `esc` to step back with filters and scroll position restored.

## Install

Release packages and the Homebrew formula are published on tagged `v*` releases. The main repository must be public for Homebrew to download release archives.

### Homebrew (macOS / Linux)

```sh
brew install aminshahid573/tracepipe/tracepipe
```

Or tap first:

```sh
brew tap aminshahid573/tracepipe && brew install tracepipe
```

### Install script (Linux / macOS)

```sh
curl -fsSL -o install.sh https://github.com/aminshahid573/tracepipe/releases/download/v1.4.1/install.sh
sh install.sh
```

Verifies SHA-256 against `checksums.txt`, installs to `~/.local/bin` (override with `INSTALL_DIR`), and sets up Bash, Zsh, and Fish completions.

### Prebuilt binaries

Download archives (`linux`, `darwin`, `windows`; `amd64` and `arm64`) and `checksums.txt` from [GitHub Releases](https://github.com/aminshahid573/tracepipe/releases).

### `go install`

Requires Go 1.27+. Installs to `$(go env GOPATH)/bin` and reports the installed tag via `--version`. `@latest` resolves to the newest tag; use `@v1.4.1` to pin a release.

```sh
go install github.com/aminshahid573/tracepipe/cmd/tracepipe@latest
```

### From source

Requires Go 1.27+.

```sh
git clone https://github.com/aminshahid573/tracepipe.git
cd tracepipe
make build
./tracepipe --demo
```

See [docs/installation.md](docs/installation.md) for checksum verification, build checks, and static release builds.

## Features

- Reads piped stdin or multiple files merged chronologically; UI stays open after EOF.
- Normalizes `slog`, `zap`, `zerolog`, `pino`, `logrus`, Bunyan, `klog`, `journalctl -o json`, and `logfmt` (`key=value`) without dropping unstructured lines.
- Strips ANSI/control sequences, Docker Compose service prefixes, and Kubernetes timestamps; groups Go panics, Python tracebacks, and indented `klog` continuations.
- Isolates correlated requests (`t`), reconstructs parent-child span waterfalls with critical path (`w`), and flags traces exceeding rolling p95 (`SLOW`).
- Plain and regex search (`/`), structured filter expressions (`f`), level toggles (`1`-`4`, `e`), service picker (`s`), and pinned JSON columns (`p`).
- Floating JSON/raw inspector (`enter`), surrounding context (`c`), two-trace diff (`m`, `d`), OSC 52 copy (`y`, `Y`, and **Copy Trace as Markdown**), and safe JSONL export (`x`).
- Live severity/service heatmap card (`h`) with per-row auto-scaled glyphs, a 60s/60m window, Burst Summary, and bucket scrub/jump.
- View-aware AI diagnosis sidebar (`a`), Explain Trace Diff (`a` in diff view), Explain Heatmap Burst (`a` on a selected heatmap bucket or clicking `a · explain burst`), natural-language → native filter with confirmation (`/?`), manual one-key Incident Export (Markdown copy/file export), and headless `tracepipe ask` (`--json`, `--md`, `--redact`, `--trace`) with cloud redaction on by default, `$ENV_VAR` keys only, local Ollama/LM Studio support, and a strict non-destructive tool whitelist.
- Bounded ring buffer (`100000` entries and `128MiB` by default), works at `80x24`, supports `NO_COLOR` and ASCII fallback.

## Screenshots

![Main log table](docs/screenshots/01-main-table.png)

![JSON inspector](docs/screenshots/02-json-inspector.png)

![Trace view](docs/screenshots/04-trace-view.png)

![Span waterfall](docs/screenshots/03-waterfall.png)

![Live severity heatmap](docs/screenshots/13-heatmap-severity.png)

![Heatmap service mode](docs/screenshots/14-heatmap-service.png)

![AI diagnosis sidebar](docs/screenshots/15-ai-sidebar.png)

![Explain trace diff in AI sidebar](docs/screenshots/16-ai-diff-explain.png)

![Natural-language filter confirmation](docs/screenshots/17-ai-nl-filter.png)

## Keys

| Key | Action |
|---|---|
| `j` `k`, `up` `down`, `ctrl+d` `ctrl+u`, `pgup` `pgdn`, `g` `G`, `home` `end`, mouse wheel / click | Move, scroll, select row |
| `enter` | Open JSON inspector / apply |
| `r`, `tab` | Toggle JSON / raw view (inspector); switch Trace A/B side (diff) |
| `h` | Toggle heatmap (main table; `ctrl+p` also works) |
| `←` `→` | Scrub heatmap buckets (when open); `enter` jumps to bucket, `esc` clears selection then closes |
| `h` `l` (`left` `right`), `0` `$` | Scroll raw inspector line horizontally, start / end (inspector keeps `h`/`l` for scrolling) |
| `space` | Pause or resume stream (ingestion continues, shows `+N new`) |
| `/` | Search; `ctrl+r` toggles regex (`/?` translates natural language to a native filter with confirmation) |
| `f` | Filter expression |
| `a` | Open / focus AI assistant (or setup picker if unconfigured); pins active diff in DIFF view or selected heatmap bucket for burst diagnosis |
| `1` `2` `3` `4` | Toggle `DEBUG`, `INFO`, `WARN`, `ERROR` |
| `e` | Errors only |
| `s` | Service picker |
| `t` | Isolate trace |
| `w` | Span waterfall |
| `n` `N` | Next or previous error |
| `c` | Surrounding context (`±N` lines, default 5) |
| `y` | Copy selected line (sanitized, OSC 52) |
| `Y` | Copy active or selected trace as chronological JSONL (OSC 52) |
| `x` | Export filtered view as `.jsonl` (never overwrites silently) |
| `p` | Pin JSON field as column |
| `m`, `d` | Mark two traces, diff them |
| `ctrl+p` | Command palette |
| `?` | Help |
| `esc` | Back / clear, restoring filters and scroll position |
| `q`, `ctrl+c` | Quit |

See [docs/keybindings.md](docs/keybindings.md) for inspector keys, diff keys, and the full `ctrl+p` command list.

## Preferences and themes

TracePipe starts zero-config with auto dark/light theme detection (`tracepipe-conduit` on dark terminals, `rose-pine-dawn` on light terminals). Open `ctrl+p` for **Preferences** (context radius, Local/UTC time display, Solid/Transparent background), **Themes** (8 built-in palettes plus user themes), the in-TUI **Theme Editor**, and **Disable/Enable Background Color**. An optional `config.toml` is written only when you commit a change; `--theme <name>` overrides the saved theme for one run without writing config.

## Flags

| Flag | Default | Description |
|---|---|---|
| `--demo` | `false` | Stream built-in mixed-service demo logs (cannot combine with files, `--follow`, or `--no-tui`) |
| `--no-tui` | `false` | Stream headless filter output to stdout instead of launching the TUI (cannot combine with `--follow`) |
| `--file <path>` | — | Read log file or glob pattern to EOF (repeatable; ignores stdin) |
| `--follow` | `false` | Keep tailing input files for appended lines after initial EOF (handles truncation and rotation) |
| `--buffer <N>` | `100000` | Maximum buffered log entries |
| `--max-bytes <size>` | `128MiB` | Maximum ring buffer byte cap (integer or unit suffix like `64MiB`) |
| `--theme <name>` | auto | Override color theme for this run (`no-color` disables colors) |
| `--ascii` | auto | Force ASCII icons and borders (`--ascii=false` forces Unicode) |
| `--no-color` | `false` | Disable ANSI colors and styling (plain zero-ANSI output) |
| `--json` | `false` | Emit strict JSON / streaming JSONL for headless commands (mutually exclusive with `--md`) |
| `--md` | `false` | Emit GitHub-flavored Markdown for headless commands (mutually exclusive with `--json`) |
| `--help`, `-h` | — | Print usage and exit `0` |
| `--version` | — | Print `tracepipe <version>` and exit `0` |

## Documentation

- [Getting started](docs/getting-started.md) — first run with `--demo` and reading the screen
- [Installation](docs/installation.md) — Go toolchain requirements and build targets
- [Usage](docs/usage.md) — streams, files, inspector, trace view, waterfall, context, diff, copy, export
- [Headless CLI](docs/headless-cli.md) — `trace`, `errors`, `stats`, `diff`, `filter`, `ask`, `--no-tui`, `completion`, `--json`/`--md` schemas and exit codes
- [Configuration](docs/configuration.md) — `config.toml`, Preferences, Themes, Theme Editor, custom themes, `NO_COLOR`/ASCII
- [Keybindings](docs/keybindings.md) — full key reference and `ctrl+p` command palette
- [Supported formats](docs/supported-formats.md) — loggers, prefixes, field aliases, levels, timestamps, stacks
- [Filtering and search](docs/filtering-and-search.md) — plain/regex search, chips, filter expression syntax
- [Troubleshooting](docs/troubleshooting.md) — TTY errors, large lines, config errors, narrow terminals, Windows
- [FAQ](docs/faq.md) — memory bounds, persistence, clipboard copy, missing waterfalls
- [Release builds](docs/release.md) — `CGO_ENABLED=0` cross-builds and Windows TTY notes

## Platforms

TracePipe compiles with `CGO_ENABLED=0` for `linux`, `darwin`, and `windows` (`amd64` and `arm64`). Only `linux/amd64` has been executed and runtime-tested; the other five targets have been cross-compiled and vetted only. See [docs/release.md](docs/release.md) for platform status and Windows TTY notes.

## Acknowledgements

Built on the [Charmbracelet](https://charm.sh) Go ecosystem: [Bubble Tea v2](https://github.com/charmbracelet/bubbletea), [Bubbles v2](https://github.com/charmbracelet/bubbles), [Lip Gloss v2](https://github.com/charmbracelet/lipgloss), [Glamour v2](https://github.com/charmbracelet/glamour), and [Fantasy](https://github.com/charmbracelet/fantasy). The TUI chrome, dialogs, and theme roles take design inspiration from [Charmbracelet Crush](https://github.com/charmbracelet/crush). Fuzzy matching uses [sahilm/fuzzy](https://github.com/sahilm/fuzzy), and CLI dispatch uses [spf13/cobra](https://github.com/spf13/cobra).

## Community and contributing

- [Contributing](CONTRIBUTING.md) — local workflow, architecture rules, checks, and commit conventions
- [Code of conduct](CODE_OF_CONDUCT.md) — Contributor Covenant 2.1
- [Support](.github/SUPPORT.md) — troubleshooting pointers and issue links
- [Security policy](SECURITY.md) — private vulnerability reporting
- [Changelog](CHANGELOG.md) — release summary
- License: [MIT](LICENSE)
