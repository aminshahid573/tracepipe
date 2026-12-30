# Changelog

All notable changes to TracePipe are documented in this file.

## [1.4.1] - 2026-12-30

### Fixed

- Interactive `f>` filter expression bar: typing an incomplete `field:` predicate (such as `level:` on `journalctl -f -o json`) no longer applies the intermediate bare word as a free-text filter and empties the table with `No entries match expr:level`. Pending draft scans are cancelled on syntax errors, and level fields show an inline `value: debug, info, warn, error` hint.

## [1.4.0] - 2026-12-29

### Added

- Explain Trace Diff (`a` inside DIFF view): pins active base/target trace IDs and the aligned diff summary into the AI sidebar with a focused instruction to pinpoint Trace B latency regressions and error changes citing exact `service`, `span_id`, and `duration`.
- Explain Heatmap Burst (`a` on a selected heatmap bucket or clicking `a · explain burst`): attaches `SelectedBucket` counts by level/service, sample trace IDs, and window bounds as pinned burst context with a focused root-trigger instruction and a new whitelisted read-only `burst` tool (redacted, `<untrusted_log_data>` framed, and 8 KB-capped).
- Headless `tracepipe ask "<question>" [file...]` subcommand supporting piped stdin, files, and glob patterns with optional `--trace <id>` context anchoring, `--json` (strict `question`, `provider`, `model`, `tools_used`, `cited_traces`, `answer_markdown` schema), `--md` (plain zero-ANSI Markdown), and `--redact` dry-run inspection without constructing a provider or making network calls.
- TUI natural-language → native filter (`/?` in search or `ctrl+p` → **Filter from Description**): translates plain-language queries into validated TracePipe filter expressions (`filter.ParseExpression`) shown for explicit user review and editing before applying.
- Manual one-key Incident Export in the `ctrl+p` command palette (**Copy Incident Report (Markdown)** and **Export Incident Report (.md)**) combining the latest AI root-cause summary with the selected trace waterfall as sanitized GitHub-flavored Markdown, with overwrite confirmation on existing files.
- Crush-style view-aware AI diagnosis sidebar (`a` / `ctrl+p` → **Toggle AI Sidebar**) with `$ENV_VAR` provider config (OpenAI, Gemini, Anthropic, OpenRouter, Ollama, LM Studio), cloud redaction on by default, `<untrusted_log_data>` framing, 32 KB context budget, streaming Markdown, and a strict non-destructive read-only + UI-action tool whitelist with `esc` undo.
- Public AI documentation (local Ollama/LM Studio setup, BYOK `$ENV_VAR`, redaction, tool whitelist, FAQ) and AI screenshots (`15-ai-sidebar.png`, `16-ai-diff-explain.png`, `17-ai-nl-filter.png`).

## [1.3.0] - 2026-12-29

### Added

- Live severity/service heatmap card (`h` or `ctrl+p` **Toggle Heatmap**) above the log table with per-row auto-scaled glyphs, receive-time 60s and log-time 60m windows, Burst Summary (`PEAK`, `BURST`), bucket scrubbing (`←`/`→`, mouse click), and jump-to-bucket.
- Read-only heatmap state accessors (`HeatmapActive`, `HeatmapMode`, `HeatmapResolution`, `SelectedBucket`) for upcoming AI burst analysis.

## [1.2.0] - 2026-12-28

### Added

- `--follow` flag for opt-in file tailing after the initial chronological merge, with partial-line assembly, in-place truncation handling, and rename/replace rotation detection. `EOF` stays false while following and Ctrl+C exits cleanly with the terminal restored.
- Glob expansion (`*`, `?`, `[`) for `--file` and positional file arguments across the TUI and all headless subcommands, with deterministic sorting and deduplication.

### Notes

- `--follow` is not supported with `--no-tui` (stdin streaming already covers live headless pipes), `--demo`, or when no input files are given.

## [1.1.0] - 2026-12-27

### Added

- Headless CLI subcommands for scripts, CI, and piping with TTY styling, plain zero-ANSI output (when piped, `--no-color`, or `NO_COLOR`), strict `--json`, and GitHub-flavored `--md`:
  - `trace <id>` for exact or prefix trace isolation, waterfall rendering, critical path, and fallback notes.
  - `diff <base> <target>` for comparing two traces and highlighting latency regressions and error changes.
  - `errors` (`--svc`, `--since`, `--group`, `--limit`, `--fail-on-error`) for error summaries, pattern grouping, and CI exit codes.
  - `stats` for stream totals, per-service latency percentiles (`p50`/`p95`/`max`), and top 3 slowest traces.
  - `filter` (`--svc`, `--lvl`, `--trace`, `--min-delta`, `--grep`, `--expr`) and root `--no-tui` for streaming filtered rows and JSONL.
  - `completion bash|zsh|fish` for shell tab completion; Homebrew installs completions automatically.
- Checksum-verified `install.sh` for Linux and macOS (SHA-256 check, binary install, and completion setup).
- Auto-detection and parsing for `logfmt` (`key=value`) log lines alongside JSON loggers.
- **Copy Trace as Markdown** action in the `ctrl+p` command palette.
- GitHub Actions CI workflow running formatting, `go vet`, race tests, and `CGO_ENABLED=0` cross-builds across Linux, macOS, and Windows (`amd64`, `arm64`).
- Repository community files, issue forms, pull request template, and user documentation.

### Changed

- Migrated CLI flag and command dispatch to Cobra while preserving all v1 TUI flags, usage output, and exit codes, and added global `--no-color`, `--json`, and `--md` flags.
- Debounced live filter and search updates in the TUI to keep typing responsive on large buffers.

## [1.0.0] - 2026-12-27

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
