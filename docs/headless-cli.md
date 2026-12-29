# Headless CLI

TracePipe runs non-interactively for scripts, CI, and piping. These commands share the v1 ingest, control-sequence stripping, field aliases, trace reconstruction, and filter engine with the TUI.

## Global rules

- **Input**: optional `[file...]` positional args (plus repeatable `--file`). Glob patterns (`*`, `?`, `[`) expand to sorted, deduplicated files. Multiple files merge chronologically and ignore stdin. Omit files to read stdin, including live streams.
- **Streams**: primary output goes to `stdout`; errors and warnings go to `stderr`. Untrusted log text is stripped of ANSI and control sequences before rendering or copying.
- **Formats**:
  - TTY `stdout`: Lip Gloss styled output using the active palette, `--ascii` / locale-detected ASCII icons.
  - Piped `stdout`, `--no-color`, `NO_COLOR=1`, or `--theme no-color`: plain text with zero ANSI codes.
  - `--json`: strict JSON (streaming JSONL for `filter`).
  - `--md`: GitHub-flavored Markdown.
  - `--json` and `--md` are mutually exclusive.
- **Exit codes**: `0` success (including zero matches), `1` runtime/I/O error, AI provider/network/auth error (for `ask`), or `--fail-on-error` with `total_errors > 0`, `2` requested trace ID not found or CLI usage error (unknown command/flag, invalid value, conflicting format flags, terminal stdin with no files).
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

## `tracepipe errors [file...]`

Extract `ERROR`-level entries across stdin or chronologically merged files.

| Flag | Meaning |
|---|---|
| `--svc <name>` | Service name (repeatable or comma-separated) |
| `--since <duration>` | Go duration (e.g. `15m`, `1h`) relative to the newest entry timestamp |
| `--group` | Deduplicate by service and normalized message pattern |
| `--limit <N>` | Maximum number of rows or groups to display |
| `--fail-on-error` | Exit `1` when `total_errors > 0` (output is still written to `stdout`) |

Default output prints `<N> errors across <M> traces (<svc>: <count>, ...)` followed by an aligned `TIME | SVC | TRACE | DELTA | MESSAGE` table (or `COUNT | SVC | SAMPLE TRACE | MAX DELTA | PATTERN` with `--group`), where `DELTA` and `MAX DELTA` measure the inter-entry timestamp delta from the previous matching error row. Zero errors exits `0` even with `--fail-on-error`.

```sh
tracepipe errors --since 15m app.log
tracepipe errors --svc postgres,payment --group --fail-on-error app.log
cat app.log | tracepipe errors --json | jq .
tracepipe errors --md app.log worker.json
```

`--md` emits a summary bullet list and the grouped error table.

`--json` schema:

```json
{
  "total_errors": 18,
  "affected_traces": 4,
  "by_service": {"postgres": 7, "payment": 5, "orders": 4, "api-gateway": 2},
  "groups": [
    {
      "pattern": "slow seq scan on order_items (missing index)",
      "count": 2,
      "service": "postgres",
      "sample_trace_id": "0e5d...1b",
      "max_delta_ms": 613
    }
  ],
  "entries": []
}
```

## `tracepipe stats [file...]`

Summarize all ingested entries with overall totals, per-service latency percentiles, and the top 3 slowest traces.

Default output prints `entries: <N> · traces: <T> · errors: <E> (<pct>%) · window: <dur>`, a per-service table (`SVC | ENTRIES | ERR | ERR% | P50 | P95 | MAX`), and the top 3 slowest traces (`TRACE | TOTAL | SPANS | ERR | ROOT MESSAGE`).

```sh
tracepipe stats app.log worker.json
cat app.log | tracepipe stats --json | jq .
tracepipe stats --md app.log
```

`--md` emits both the per-service table and the top 3 slowest traces table.

`--json` schema:

```json
{
  "window_seconds": 60,
  "total_entries": 206,
  "total_traces": 33,
  "error_count": 18,
  "error_rate_pct": 8.7,
  "services": [
    {"name": "postgres", "entries": 54, "errors": 7, "p50_ms": 34, "p95_ms": 613, "max_ms": 662}
  ],
  "slowest_traces": [
    {"trace_id": "76f3cc95...", "total_ms": 803, "spans": 7, "errors": 3, "root_message": "POST /v1/checkout failed"}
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

## `tracepipe ask "<question>" [file...]`

Diagnose piped stdin, files, or glob-matched logs using the configured `[ai]` provider in `config.toml`, default cloud redaction, `<untrusted_log_data>` prompt-injection framing, a 32 KB context budget, and the strict read-only analysis tool whitelist (`waterfall`, `trace`, `grep`, `errors`, `stats`, `diff`, `burst`). Zero-config startup never loads AI or makes network requests until `ask` executes without `--redact`.

| Flag | Meaning |
|---|---|
| `--trace <id>` | Anchor diagnosis context to a trace ID (exact or unambiguous prefix; exits `2` if missing or ambiguous) |
| `--redact` | Dry-run: print redaction counts and the redacted/framed context without initializing a provider or making any network call (exits `0`) |

```sh
cat app.log | tracepipe ask "why did checkout fail?"
tracepipe ask "summarize postgres latency" "/var/log/app/*.log"
tracepipe ask "explain this failure" --trace 76f3cc95 app.log --md
tracepipe ask "why did checkout fail?" app.log --json | jq .
tracepipe ask "check redaction" --redact app.log
```

- `--md`: emits plain sanitized GitHub-flavored Markdown directly to `stdout` with zero ANSI codes.
- `--no-color`, `NO_COLOR=1`, or piped `stdout`: emits plain sanitized text with zero ANSI codes.
- `--redact`: prints redaction statistics and the `<untrusted_log_data>` block without calling any provider; cannot be combined with `--json` or `--md`.
- Exit codes: `0` success (including `--redact`), `1` provider, network, auth, or unconfigured AI error (sanitized and redacted on `stderr`), `2` usage error (missing/empty question, conflicting format flags, unmatched glob, terminal stdin with no files, or missing/ambiguous `--trace`).

`--json` schema:

```json
{
  "question": "why did checkout fail?",
  "provider": "ollama",
  "model": "devstral-small-2",
  "tools_used": ["waterfall(76f3cc95)", "grep(timeout)"],
  "cited_traces": ["76f3cc95746c1855ec16566f5ebff4b0"],
  "answer_markdown": "## Root Cause\n..."
}
```

## `tracepipe completion bash|zsh|fish`

Print the shell completion script to `stdout` and exit `0`. Missing or unsupported shells, extra arguments, or `--json`/`--md` print usage to `stderr` and exit `2`.

- **Homebrew**: `brew install aminshahid573/tracepipe/tracepipe` installs Bash, Zsh, and Fish completions automatically (Bash completion requires the `bash-completion` package to be installed and sourced; Zsh requires `compinit` after `brew shellenv`).
- **`go install` and raw release archives**: run the one-time setup for your shell below (Bash requires `bash-completion`):

```sh
# Bash (requires bash-completion)
source <(tracepipe completion bash)

# Zsh (with compinit enabled)
autoload -Uz compinit && compinit
source <(tracepipe completion zsh)

# Fish
tracepipe completion fish | source
```

To persist completions across shell sessions, write the output to your shell's completion directory (for example `"${fpath[1]}/_tracepipe"` for Zsh or `~/.config/fish/completions/tracepipe.fish` for Fish).
