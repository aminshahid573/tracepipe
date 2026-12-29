# Usage

## Stdin and files

TracePipe accepts piped stdin, positional file paths, or repeatable `--file` flags (including quoted glob patterns):

```sh
docker compose logs -f | tracepipe
tracepipe api.log worker.json
tracepipe --file api.log --file worker.json
tracepipe "/var/log/app/*.log"
tracepipe --follow "/var/log/app/*.log"
```

- Multiple files merge chronologically. Entries without a timestamp stay after the preceding entry from the same file.
- Glob patterns in positional arguments and `--file` are expanded deterministically in sorted order and deduplicated, preserving `--file` paths ahead of positional paths when breaking timestamp ties. An unmatched or invalid glob prints an error and exits `2`; a missing literal file keeps the runtime open error (`1`).
- If any file is given, stdin is ignored. `--demo` cannot be combined with input files or `--follow`.
- By default (`--follow` off), files are read to EOF and the UI stays open. Pass `--follow` to keep tailing all supplied files after the initial chronological merge (handling appended lines, in-place truncation, and rename/replace rotation while keeping the stream `LIVE`). `--follow` requires at least one input file and cannot be combined with `--no-tui`.

## Pause and EOF

- Press `space` to pause or resume the view. While paused, ingestion continues into the ring buffer and the top bar shows `PAUSED` with `+N new`.
- When stdin or file reading reaches EOF, the UI stays open so you can search, inspect, pivot traces, and export.

## JSON inspector

Press `enter` on any row (in the main table, trace view, waterfall, context, or diff view) to open the floating inspector.

![JSON inspector](screenshots/02-json-inspector.png)

- Displays syntax-highlighted JSON fields, grouped stack traces (Go panics / Python tracebacks), and the original timestamp with its original time zone.
- JSON view wraps to the terminal width.
- Press `r` or `tab` to toggle between structured JSON and the raw line view. In raw view, scroll horizontally with `h`/`left`, `l`/`right`, `0` (start), and `$` (end).
- Press `esc` to close.

## Trace pivot

Press `t` on any entry with a correlation ID (`trace_id`, `request_id`, etc.) to isolate that trace across all services.

![Trace view](screenshots/04-trace-view.png)

- Entries sort chronologically with right-aligned inter-event deltas.
- Entering trace view clears active search, expression, level, and service filters so you see the full request. Pressing `esc` restores the previous filters and scroll position.
- You can apply search (`/`), filter expressions (`f`), level toggles (`1`-`4`, `e`), or service filtering (`s`) inside trace view.

## Span waterfall

Press `w` from the main table or trace view to open the span waterfall for the selected trace.

![Span waterfall](screenshots/03-waterfall.png)

- Shows parent-child span nesting, start offsets, durations, error spans, and the critical path.
- If `start_time`/`start` is present, it is used; otherwise `start = time - duration`.
- Events without a duration render as point markers (`◆` / `*`). Missing parents are promoted to roots; cycles and duplicate span IDs are handled without hanging.
- If timestamps, span IDs, parent links, or durations are missing, a diagnostic banner explains which fallback view is shown.
- Press `t` to return to the flat trace table, `enter` to inspect the selected span, or `esc` to go back.

## Slow traces

After at least 20 completed traces, TracePipe tracks a rolling p95 trace duration. Traces exceeding the rolling p95 are flagged `SLOW` in the trace and waterfall views, along with the current p95 baseline and sample count.

## Surrounding context

Press `c` on an entry to view `±N` lines around it (default `±5`, configurable from `1` to `25` in Preferences).

![Surrounding context](screenshots/05-context.png)

- Context scopes to the same trace when the selected line has a correlation ID, otherwise to the same service (or global stream if neither is present).
- Press `c` on a different row inside context view to recenter around that row; press `c` on the anchor row or `esc` to exit.
- From context view, `t` pivots to the selected entry's trace and `w` opens its waterfall.

## Pinning JSON fields

Press `p` in any table view to open the field picker and pin custom JSON fields (including dotted nested paths such as `http.status` or `user.id`) as extra table columns.

- The picker discovers recent non-built-in JSON keys automatically and lets you type any field path manually.
- Toggle fields on or off in the picker; press `esc` to close.

## Two-trace diff

Compare two traces side by side (for example, a fast request against a slow or failing one):

1. Move to a line from the first trace and press `m` to mark it as Trace A.
2. Move to a line from the second trace and press `m` to mark it as Trace B. (Marking a third trace shifts B to A and stores the new trace as B; re-marking A or B unmarks it.)
3. Press `d` to open the diff view.

![Two-trace diff](screenshots/10-diff.png)

- Aligns spans across both traces, highlighting duration deltas, added/missing spans, and errors.
- Press `tab` to switch the active inspection side between Trace A and Trace B, then `enter` to inspect or `y`/`Y` to copy.
- Press `esc` to exit diff view.

## Copy and export

- `y`: copy the selected line to the clipboard via OSC 52 (sanitized JSON, or raw text when raw view is active in the inspector).
- `Y`: copy the active or selected trace as chronological JSONL via OSC 52 (sanitized, capped at `1 MiB` on whole-entry boundaries).
- `ctrl+p` -> **Copy Trace as Markdown**: immediately copy the active or selected trace as a sanitized GitHub-flavored Markdown table via OSC 52 (capped at `1 MiB` on whole-row boundaries).
- `ctrl+p` -> **Copy Incident Report (Markdown)**: manual user action that copies the latest AI root-cause summary combined with the active or selected trace waterfall as sanitized GitHub-flavored Markdown via OSC 52 (capped at `1 MiB` on whole-row boundaries).
- `ctrl+p` -> **Export Incident Report (.md)**: manual user action that opens the overwrite-safe export dialog (`tracepipe-incident-*.md` default) to write the combined AI root-cause summary and trace waterfall as sanitized Markdown without silently overwriting existing files.
- `x`: open the JSONL export dialog for the current view (filtered stream, paused snapshot, trace, waterfall, or context). Defaults to a timestamped `tracepipe-export-*.jsonl` filename. Existing files are never overwritten silently; TracePipe prompts for explicit confirmation before replacing a file.

## Transparent background

Open `ctrl+p` and run **Disable Background Color** (or set **Background: Transparent** in **Preferences**) to let your terminal background show through while keeping foreground colors, borders, pills, and selection highlights intact.

![Transparent background mode](screenshots/11-transparent.png)

## Heatmap

Press `h` in the main table (or `ctrl+p` → **Toggle Heatmap**) to show a compact 7-line activity card below the header and above the log table. It stays filter-accurate as you search, filter, or pick services, and freezes on pause (`space`).

![Live severity heatmap](screenshots/13-heatmap-severity.png)

- **Rows** (`ctrl+p` → **Heatmap Mode**): `severity` (default: `ERR`, `WRN`, `INF`, `DBG`) or `service` (top 4 services ranked by error count then volume, using stable per-service colors). Empty buckets render as `·` (ASCII `-`); non-zero buckets use `░ ▒ ▓ █` (ASCII `. : + #`) with per-row auto-scaling so a small `ERR` spike is never hidden by noisy `INF`/`DBG` traffic.
- **Time window** (`ctrl+p` → **Heatmap Resolution**): `60s` live (60 x 1s, receive time, matching the top-bar sparkline) or `60m` session/file (60 x 1m, log time).
- **Burst Summary** on the right: `PEAK N/s`, top bursting service (`BURST <service> (N)`), and an explain-burst hint. Hidden when the AI sidebar opens so the grid gets full width.
- **Scrub & jump**: `←`/`→` (or mouse click) selects a minute/second column, showing a hairline and `▼ <timestamp> · N ERR · M WRN` badge. `enter` jumps the table to that exact bucket; `esc` clears the selection first, then closes the heatmap.
- Automatically hidden in WATERFALL and DIFF and restored on return. On small terminals it auto-hides when width < 80 or when fewer than 12 log rows would remain.

![Heatmap service mode](screenshots/14-heatmap-service.png)

## AI assistant, natural-language filters, and `tracepipe ask`

Press `a` (or `ctrl+p` → **Toggle AI Sidebar**) to open the Crush-style AI diagnosis sidebar (40-column split on wide terminals, full-screen overlay under 110 columns). Zero-config startup never loads AI or makes network calls; setup appears only when you open AI or run `tracepipe ask`.

- **Providers & redaction**: supports OpenAI, Google Gemini, Anthropic, and OpenRouter using `$ENV_VAR` key templates (never plaintext keys in `config.toml`), plus local Ollama and LM Studio endpoints. Cloud calls redact API keys, JWTs, auth headers, passwords, emails, and IP addresses by default and wrap untrusted log data in `<untrusted_log_data>` framing within a 32 KB budget. Switch models at runtime with `M` (or `ctrl+o` in the sidebar).
- **Natural language → native filter (`/?`)**: press `/` then `?` followed by a description and `enter` (or `ctrl+p` → **Filter from Description**) to translate plain English such as `postgres errors over 500ms` into TracePipe's native filter expression (`svc:postgres lvl:error duration>500ms`). Every generated expression is validated with TracePipe's filter parser and shown in a confirmation modal where you can review or edit it before pressing `enter` to apply (`esc` cancels without changing filters).
- **One-key incident export**: run `ctrl+p` → **Copy Incident Report (Markdown)** or **Export Incident Report (.md)** to package the latest AI root-cause summary and selected trace waterfall together as sanitized GitHub-flavored Markdown. Export and clipboard actions are strictly manual user actions and are never exposed as AI tools.
- **Headless `tracepipe ask`**: diagnose logs non-interactively over stdin, files, or globs:

```sh
cat app.log | tracepipe ask "why did checkout fail?" --md
tracepipe ask "explain slow checkout" --trace 76f3cc95 app.log --json | jq .
tracepipe ask "preview redaction" --redact "/var/log/app/*.log"
```

See [docs/headless-cli.md](headless-cli.md) for the `tracepipe ask` flags, `--json` schema, and exit codes.

## Headless filtering (`filter` and `--no-tui`)

Stream filtered logs to stdout without opening a TTY:

```sh
kubectl logs -f api | tracepipe filter --lvl err --json | jq .
tracepipe filter --svc payment --min-delta 500 app.log
tracepipe filter --expr 'level:error status>=500 duration>=500ms' app.log worker.json
tracepipe --no-tui --md app.log
```

- All positional arguments (and repeatable `--file` flags) accept literal file paths or glob patterns (merged chronologically, ignoring stdin); omit files to stream stdin live.
- TTY stdout renders styled `TIME SVC LVL TRACE DELTA MESSAGE` rows; piped stdout, `--no-color`, or `NO_COLOR=1` emit plain zero-ANSI output.
- `--json` streams sanitized JSONL one line at a time without buffering the whole stream; `--md` emits a compact GitHub-flavored Markdown table.
- Exit codes: `0` on success (including zero matches), `1` on I/O errors, `2` on invalid flags/expressions/regex or terminal stdin with no files.
- See [docs/headless-cli.md](headless-cli.md) for `trace`, `errors`, `stats`, `diff`, `filter`, `--no-tui`, `completion`, and the full `--json` / `--md` schemas.
