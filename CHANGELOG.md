# Changelog

All notable changes to TracePipe are documented in this file.

## [Unreleased]

### Added

- GitHub Actions CI workflow running formatting, `go vet`, race tests, and `CGO_ENABLED=0` cross-builds across Linux, macOS, and Windows (`amd64`, `arm64`).
- Repository community files, issue forms, pull request template, and user documentation.

## [1.0.0] - Unreleased

### Added

- Piped stdin ingestion and chronological multi-file merging (`--file` and positional paths), keeping the UI open after EOF.
- Bounded line reader handling lines over 64 KB with 1 MiB truncation, control-sequence stripping (including JSON-escaped sequences), and bounded ring buffer (`--buffer`, `--max-bytes`) with eviction-safe correlation indexing.
- Prefix stripping and fallbacks for Docker Compose container names, Kubernetes RFC 3339 timestamps, and `klog` severity headers (`I`/`W`/`E`/`F`), plus multiline grouping for Go panics, Python tracebacks, and indented `klog` continuations.
- Zero-config JSON parser and field alias normalizer for `slog`, `zap`, `zerolog`, `pino`, `logrus`, Bunyan, and `journalctl -o json` with raw-line fallback for non-JSON lines.
- Virtualized log table with keyboard and mouse navigation, pause/resume (`+N new`), incremental plain and regex search (`/` / `ctrl+r`), level toggles (`1`-`4`), errors-only mode (`e`), service picker (`s`), structured filter expressions (`f`), and custom JSON field column pinning (`p`).
- Floating JSON and raw-line inspector (`enter`), chronological cross-service trace view with deltas (`t`), parent-child span waterfall with critical path and missing-field fallbacks (`w`), error jump (`n`/`N`), surrounding context (`c`), rolling p95 slow-trace flagging (`SLOW`), and side-by-side two-trace diff (`m`, `d`).
- 60 s volume and error sparkline, short trace ID badges, stable per-service and delta colors, OSC 52 clipboard copy for lines (`y`) and traces (`Y`), and overwrite-safe JSONL export (`x`).
- Built-in `--demo` generator streaming mixed-format logs across `api-gateway`, `auth`, `orders`, `postgres`, and `payment`.
- Fuzzy-searchable command palette (`ctrl+p`), 8 built-in themes with auto dark/light detection, `--theme` CLI override, `NO_COLOR` support, ASCII fallback (`--ascii` / `TRACEPIPE_ASCII`), and transparent background mode.
- Optional flat-TOML `config.toml` persistence for theme, context radius (`±1` to `±25`), Local/UTC table time display, and background mode, plus user-editable custom themes (`themes/*.toml`) and an in-TUI Theme Editor.
- Balanced two-column help overlay (`?`) and static `CGO_ENABLED=0` build targets for Linux, macOS, and Windows (`amd64`, `arm64`).
