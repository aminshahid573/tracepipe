# Headless CLI

TracePipe runs non-interactively for scripts, CI, and piping. These commands share the v1 ingest, control-sequence stripping, field aliases, trace reconstruction, and filter engine with the TUI.

## Global rules

- **Input**: optional `[file...]` positional args (plus repeatable `--file`). Multiple files merge chronologically and ignore stdin. Omit files to read stdin, including live streams.
- **Streams**: primary output goes to `stdout`; errors and warnings go to `stderr`. Untrusted log text is stripped of ANSI and control sequences before rendering or copying.
- **Formats**:
  - TTY `stdout`: Lip Gloss styled output using the active palette, `--ascii` / locale-detected ASCII icons.
  - Piped `stdout`, `--no-color`, `NO_COLOR=1`, or `--theme no-color`: plain text with zero ANSI codes.
  - `--json`: strict JSON (streaming JSONL for `filter`).
  - `--md`: GitHub-flavored Markdown.
  - `--json` and `--md` are mutually exclusive.
- **Exit codes**: `0` success (including zero matches), `1` runtime/I/O error, `2` requested trace ID not found or CLI usage error (unknown command/flag, invalid value, conflicting format flags, terminal stdin with no files).
- Shared flags: `--file`, `--buffer`, `--max-bytes`, `--theme`, `--ascii`, `--no-color`, `--json`, `--md`, `--help`.

## `tracepipe trace <id> [file...]`

Isolate one request by exact trace ID or unambiguous partial prefix (for example `76f3cc95`). Missing or ambiguous IDs print an error to `stderr` and exit `2`.

Default output shows `tracepipe WATERFALL #<id> · N spans · M err · K svcs · <dur> · crit~:C`, followed by a static span tree with nesting, timeline bars scaled to terminal width, `DUR`, `OFFSET`, `!*` error/critical markers, `◆ point` events, and a right-aligned legend. When span or timing metadata is missing, a fallback note explains why a full waterfall is unavailable.

```sh
tracepipe trace 76f3cc95 app.log
tracepipe trace a94f1c8e --md testdata/spans.jsonl
tracepipe trace a94f1c8e --json testdata/spans.jsonl | jq .
```

`--md` emits `### Trace #<prefix> (<dur> · <N> errors)` followed by a table `Span | Service | Level | Offset | Duration | Critical`.

`--json` schema:

```json
{
  "trace_id": "76f3cc95746c1855ec16566f5ebff4b0",
  "total_ms": 803,
  "span_count": 7,
  "error_count": 3,
  "critical_path_count": 6,
  "services": ["api-gateway", "auth", "orders", "postgres", "payment"],
  "spans": [
    {
      "span_id": "8fc8311e838bafd1",
      "parent_id": "f8fc37e351e086f7",
      "service": "payment",
      "level": "ERR",
      "message": "charge gateway timeout",
      "offset_ms": 114,
      "duration_ms": 669,
      "is_point": false,
      "is_error": true,
      "is_critical": true
    }
  ]
}
```

## `tracepipe diff <base-id> <target-id> [file...]`

Compare two traces from the input using exact or unambiguous partial prefix IDs. Missing or ambiguous IDs print an error to `stderr` and exit `2`.

Default output shows `DIFF  #base (dur, status)  ->  #target (dur, status)   [+delta · Nx slower]` followed by an aligned `SVC | OPERATION | BASE | TARGET | DELTA | STATUS` table. In TTY mode, regressions, improvements, and new or resolved errors are colored.

```sh
tracepipe diff f689fa 76f3cc95 app.log
tracepipe diff a94f1c8e b102dead --md testdata/spans.jsonl
tracepipe diff a94f1c8e b102dead --json testdata/spans.jsonl | jq .
```

`--md` emits a diff summary line and a regression table sorted by largest `+delta_ms` descending.

`--json` schema:

```json
{
  "base_trace_id": "f689...fa",
  "target_trace_id": "76f3...b0",
  "base_total_ms": 57,
  "target_total_ms": 803,
  "delta_ms": 746,
  "ratio": 14.1,
  "spans": [
    {
      "service": "payment",
      "operation": "charge gateway",
      "base_ms": 47,
      "target_ms": 669,
      "delta_ms": 622,
      "status": "new_error"
    }
  ]
}
```

## `tracepipe filter [file...]` and `tracepipe --no-tui [file...]`

Stream matching rows without launching a TTY. All positional arguments are files (or stdin when omitted). `tracepipe --no-tui [file...]` runs the same unfiltered headless stream and supports `--json`, `--md`, and `--no-color`.

| Flag | Meaning |
|---|---|
| `--svc <name>` | Service name (repeatable or comma-separated) |
| `--lvl <level>` | Level name such as `err`, `warn`, `info`, `debug` (repeatable) |
| `--trace <id>` | Trace ID or prefix |
| `--min-delta <ms>` | Minimum inter-entry delta in integer milliseconds |
| `--grep <pattern>` | RE2 regular expression matched against the raw line |
| `--expr <expression>` | Structured filter expression (see [Filtering and search](filtering-and-search.md)) |

All filters combine with AND semantics. `--min-delta` and the rendered `DELTA` column both measure the time difference from the previous matching row; invalid expressions, regexes, or flag values exit `2`.

```sh
kubectl logs -f api | tracepipe filter --lvl err --json | jq .
tracepipe filter --svc payment --grep 'timeout|refused' app.log
tracepipe filter --min-delta 500 --expr 'status>=500' app.log worker.json
tracepipe --no-tui --md app.log
```

Default output is `TIME SVC LVL TRACE DELTA MESSAGE`, styled on a TTY and plain zero-ANSI when piped or with `--no-color` / `NO_COLOR=1`. `--json` streams one sanitized JSON object per line (`time`, `level`, `service`, `trace_id`, `span_id`, `parent_span_id`, `duration_ms`, `delta_ms`, `message`, `stack`, `source`, `line_num`, `truncated`, `fields`, `raw`) without buffering the stream; `--md` emits a compact `| Time | Service | Level | Trace | Delta | Message |` table.
