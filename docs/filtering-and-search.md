# Filtering and search

Search, level toggles, service filtering, and filter expressions combine with AND semantics. Press `esc` to clear active filters step by step and restore scroll position.

## Plain and regex search (`/`)

Press `/` to open the search bar:

- **Plain mode (default)**: case-insensitive substring match anywhere in the sanitized log line.
- **Regex mode**: press `ctrl+r` while the search bar is open to toggle Go RE2 regular expressions. Regex is case-sensitive unless the pattern includes `(?i)`.
- Press `enter` to apply, `esc` to cancel/revert. Invalid regex displays an error and keeps the last valid search.

## Level chips and service picker

- `1` (`DEBUG`), `2` (`INFO`), `3` (`WARN`), `4` (`ERROR`): toggle individual severities on or off.
- `e`: toggle errors-only mode (pressing `e` again restores your previous level selection).
- `s`: open the service picker to filter to one or more services.

## Filter expressions (`f`)

Press `f` to enter structured filter expressions. Space-separated terms are combined with AND. Invalid syntax shows an error and keeps the last valid filter.

### Operators

| Operator | Meaning |
|---|---|
| `:` | Match (substring for text fields, exact for level/service/duration/JSON scalars) |
| `=` | Exact match |
| `!=` | Not equal (for JSON fields, requires the field to exist) |
| `>`, `>=`, `<`, `<=` | Ordered comparison for levels, durations, and numeric/duration JSON fields |

Whitespace is allowed around `=`, `!=`, `>`, `>=`, `<`, `<=` (e.g. `status >= 500`); `:` binds without spaces (`level:error`). Prefix any term with `!` to negate it (`!service:health`, `!"ok"`, `!status>=500`).

### Built-in predicates

| Predicate (case-insensitive) | Match rule |
|---|---|
| `level`, `lvl`, `severity` | Normalized level (`debug`, `info`, `warn`, `error`); supports ordered comparisons (`level>=warn`) |
| `service`, `svc`, `app` | Case-insensitive exact service name (`:`, `=`, `!=`) |
| `duration`, `dur`, `latency`, `elapsed` | Parsed entry duration compared against Go duration literals (`500ms`, `1.5s`, `2m`) |
| `msg`, `message` | Substring for `:`, exact for `=` / `!=` (case-insensitive) |
| `trace`, `trace_id`, `traceid`, `request_id` | Correlation ID (`:` substring, `=` / `!=` exact) |
| `span`, `span_id`, `spanid` | Span ID |
| `parent_span`, `parent_span_id`, `parentspanid` | Parent span ID |
| `source` | Source filename (in multi-file mode) |

### Arbitrary JSON fields and free text

- Any other key queries the parsed JSON object, including dotted nested paths (e.g. `status>=500`, `http.method:POST`, `user.admin=true`, `error!=null`). Matches typed numbers, booleans, `null`, case-insensitive strings, and scalar array elements.
- Bare words (`timeout`) or quoted phrases (`"payment failed"`, `'db error'`) match case-insensitively anywhere in the line, same as plain search.

### Examples

```text
level:error service:auth status>=500 duration>500ms "payment failed"
level>=warn !service:health
http.status>=500 http.method=POST
duration>=250ms trace:a94f
!level:debug "connection refused"
```

## Headless filtering (`tracepipe filter`)

Run the same filter engine non-interactively over stdin or merged files:

| Flag | Description |
|---|---|
| `--svc <name>` | Exact service name (repeatable or comma-separated) |
| `--lvl <level>` | Level name (`debug`, `info`, `warn`, `error`; repeatable or comma-separated) |
| `--trace <prefix>` | Correlation/trace ID or prefix |
| `--min-delta <ms>` | Minimum rendered inter-entry delta in integer milliseconds |
| `--grep <regex>` | Go RE2 regular expression or plain substring |
| `--expr <expression>` | Structured v1 filter expression (same syntax as `f`, including `duration>=500ms`) |

All supplied flags and `--expr` combine with AND semantics. Use `--json` for live streaming JSONL, `--md` for a Markdown table, or `--no-color` for plain text. Bare `tracepipe --no-tui [file...]` streams unfiltered headless output with the same format flags.

```sh
kubectl logs -f api | tracepipe filter --lvl err --json | jq .
tracepipe filter --svc payment --grep 'timeout|refused' app.log
tracepipe filter --min-delta 500 --expr 'status>=500' app.log worker.json
```
