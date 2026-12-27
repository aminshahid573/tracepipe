# Usage

## Stdin and files

TracePipe accepts piped stdin, positional file paths, or repeatable `--file` flags:

```sh
docker compose logs -f | tracepipe
tracepipe api.log worker.json
tracepipe --file api.log --file worker.json
```

- Multiple files merge chronologically. Entries without a timestamp stay after the preceding entry from the same file.
- When both `--file` and positional arguments are given, `--file` paths break timestamp ties ahead of positional paths.
- If any file is given, stdin is ignored. `--demo` cannot be combined with input files.
- Files are read to EOF (v1 does not tail files).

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
- `x`: open the JSONL export dialog for the current view (filtered stream, paused snapshot, trace, waterfall, or context). Defaults to a timestamped `tracepipe-export-*.jsonl` filename. Existing files are never overwritten silently; TracePipe prompts for explicit confirmation before replacing a file.

## Transparent background

Open `ctrl+p` and run **Disable Background Color** (or set **Background: Transparent** in **Preferences**) to let your terminal background show through while keeping foreground colors, borders, pills, and selection highlights intact.

![Transparent background mode](screenshots/11-transparent.png)
