# FAQ

## What does "zero-config" mean?

TracePipe requires no config file, daemon, port, collector, or schema mapping. Pipe logs or pass files and start exploring immediately. An optional `config.toml` is created only if you explicitly commit a change in Preferences, Themes, the Theme Editor, or the transparent background toggle; deleting it restores defaults.

## How much memory does TracePipe use?

Entries are stored in a bounded ring buffer capped by both entry count and estimated byte size:

- `--buffer` defaults to `100000` entries.
- `--max-bytes` defaults to `128MiB` (accepts plain integers or suffixes such as `64MiB`, `256MB`, `1GiB`).

When either limit is reached, the oldest entries are evicted. Per-line input is also capped at `1 MiB`.

## How does theme persistence work?

- Selecting a theme in `ctrl+p` -> **Themes** and pressing `enter` saves `theme = "<name>"` atomically to `config.toml`.
- Pressing `esc` rolls back the live preview without writing anything.
- Passing `--theme <name>` on the CLI overrides the saved theme (and `NO_COLOR`) for that run only without rewriting `config.toml`.
- Custom themes are saved as individual flat-TOML files in `themes/<slug>.toml`.

## How does clipboard copying (`y` / `Y`) work?

TracePipe uses OSC 52 terminal escape sequences (sanitized so untrusted log content cannot inject control sequences).

- `y` copies the selected line (JSON or raw when viewing raw mode in the inspector).
- `Y` copies the active or selected trace as chronological JSONL, capped at `1 MiB` on whole-entry boundaries.
- `ctrl+p` -> **Copy Trace as Markdown** immediately copies the active or selected trace as a GitHub-flavored Markdown table (capped at `1 MiB` on whole-row boundaries, without writing config).
- Your terminal emulator (and multiplexer such as `tmux`, if used) must allow OSC 52 clipboard writes.

## How do `--follow` and file globs work?

- By default, TracePipe reads input files chronologically to EOF and keeps the TUI open. Pass `--follow` to keep tailing all supplied files after the initial merge: new lines stream in while the status stays `LIVE` (not `EOF`), and TracePipe detects in-place truncation (such as `copytruncate`) as well as rename/replace rotation.
- Both positional file arguments and repeatable `--file` flags expand glob patterns (for example `tracepipe "/var/log/app/*.log"` or `tracepipe stats --file "/var/log/*.jsonl"`), even when quoted or invoked on shells that do not expand globs. Matches are sorted and deduplicated, preserving `--file`-before-positional order. Unmatched globs exit `2`.

## Why is the heatmap hidden?

The heatmap card needs room so the log table stays readable: it auto-hides when the terminal is narrower than 80 columns or when fewer than 12 log rows would remain after the 7-line card. It also hides automatically inside WATERFALL and DIFF views and returns when you press `esc` back. Press `h` or run `ctrl+p` → **Toggle Heatmap** to toggle it.

## What do PEAK and BURST in the heatmap mean?

`PEAK N/s` is the highest single-second activity rate in the 60s window (`N/m` in 60m mode). `BURST <service> (N)` is the service with the most errors in that window (or highest volume when there are no errors), with `N` being that count. Each row scales against its own peak, so a small `ERR` spike stays visible next to high-volume `INF`/`DBG` traffic.

## Why does a trace have no full waterfall?

A nested span waterfall needs timestamps, span IDs (`span_id`/`spanId`), parent links (`parent_span_id`/`parentSpanId`), and durations (`duration_ms`, `duration`, etc.). When fields are absent, TracePipe still opens the waterfall view in a degraded fallback mode and shows a diagnostic banner explaining what is missing:

- **Missing parent links / span IDs**: renders flat duration bars (missing parent targets are promoted to roots).
- **Missing durations**: renders point markers (`◆` / `*`) along the timeline; critical path is unavailable.
- **Missing timestamps**: renders an arrival-order list.

## Can I use TracePipe AI with a local model (Ollama or LM Studio)?

Yes. TracePipe AI is local-first and works with Ollama (`http://localhost:11434/v1`) and LM Studio (`http://localhost:1234/v1`) over their OpenAI-compatible endpoints with no API key required and zero cloud egress. The AI sidebar displays `local` in its header, and you can switch models at runtime with `M` (or `ctrl+o` inside the sidebar).

## How do cloud API keys (BYOK) work?

Cloud providers (OpenAI, Google Gemini, Anthropic, and OpenRouter) use environment-variable templates such as `$OPENAI_API_KEY`, `$GEMINI_API_KEY`, `$ANTHROPIC_API_KEY`, or `$OPENROUTER_API_KEY`. TracePipe refuses to store plaintext API keys in `config.toml` and resolves the `$ENV_VAR` at runtime only when you open AI or run `tracepipe ask`. If you never use AI, TracePipe never loads provider libraries or makes network requests on startup.

## What gets redacted before cloud AI calls, and can AI run commands or export files?

Cloud calls redact API keys, JWTs, `Authorization` headers, passwords, email addresses, and IPv4/IPv6 addresses by default (indicated by `redacted` in the sidebar header), frame untrusted log text inside `<untrusted_log_data>` tags to defend against prompt injection, and enforce a ~32 KB context budget (8 KB per read-only tool call). You can preview the exact redacted payload offline with `tracepipe ask "..." --redact app.log`. AI tools are restricted to a strict non-destructive whitelist (read-only analysis + reversible UI navigation/filtering with `esc` undo); file export, clipboard copy, config writes, and shell commands are never exposed to AI.
