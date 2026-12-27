# Supported formats

TracePipe parses JSON and logfmt (`key=value`) log records automatically and keeps unstructured or malformed lines intact without dropping or crashing.

## Loggers

- **Go**: `log/slog` (JSON and text), `zap`, `zerolog`, `logrus` (JSON and text), `klog`
- **Node.js**: `pino`, `Bunyan`
- **Systemd**: `journalctl -o json`
- **logfmt**: whitespace-separated `key=value` lines (Heroku, Fly, Vector, Grafana/Loki, `slog`/`logrus` text handlers)
- **Plain text / mixed streams**: preserved verbatim with fallback metadata extracted from recognized prefixes.

## Prefix stripping and fallbacks

Before JSON or logfmt parsing, TracePipe strips ANSI and control sequences (including those hidden inside JSON string escapes) and recognizes these leading prefixes in order:

1. **Docker Compose**: `<container> | ` (e.g. `api-1 | ...`) — container name kept verbatim as the `service` fallback.
2. **Kubernetes timestamps**: leading RFC 3339 / RFC 3339 Nano timestamp — kept as the `time` fallback.
3. **klog headers**: `Lmmdd hh:mm:ss.uuuuuu <pid> <file>:<line>] ` — maps `I` -> `INFO`, `W` -> `WARN`, `E`/`F` -> `ERROR` as the `level` fallback.

Parsed JSON or logfmt fields take precedence over prefix fallbacks.

## logfmt auto-detection

When a line does not start with `{`, TracePipe parses it as logfmt if every token is a valid `key=value` pair with at least 2 distinct keys matching `[A-Za-z_][A-Za-z0-9_.-]*` and bare non-space or double-quoted values (`\"`, `\\`, `\n`, `\t`, `\r`). Leading `{` always goes through JSON parsing; stray text or unterminated quotes fall back to a raw entry with no loss. Parsed logfmt pairs map through the same alias, timestamp, level, and duration rules as JSON.

## Field aliases

First valid match wins, left to right. Dotted keys check literal top-level keys first (e.g. `"service.name"`), then traverse nested objects (e.g. `{"service": {"name": "..."}}`).

| Field | Keys (in priority order) |
|---|---|
| `time` | `time`, `ts`, `timestamp`, `@timestamp`, `datetime`, `__REALTIME_TIMESTAMP` |
| `level` | `level`, `lvl`, `severity`, `log.level`, `PRIORITY` |
| `message` | `msg`, `message`, `event`, `log.msg`, `MESSAGE` |
| `service` | `service`, `service.name`, `app`, `logger`, `_SYSTEMD_UNIT`, `SYSLOG_IDENTIFIER`, `_COMM`, Bunyan `name`*, Compose prefix |
| `correlation` | `trace_id`, `traceId`, `request_id`, `req_id`, `reqId`, `correlation_id`, `x-request-id` |
| `span` | `span_id`, `spanId` |
| `parent span` | `parent_span_id`, `parentSpanId` |
| `duration` (ms) | `duration_ms`, `latency_ms`, `elapsed_ms` |
| `duration` | `duration`, `elapsed`, `latency` |
| `span start` | `start_time`, `start` |

\* Bunyan's `name` key is used as a `service` fallback only when the record matches Bunyan's schema (integer `v`, numeric `level` 10-60, and `hostname` or `pid`), so generic `name` fields are not misclassified.

## Level mapping

- String levels (case-insensitive): `TRACE` -> `DEBUG`; `DEBUG`/`DBG` -> `DEBUG`; `INFO`/`INF` -> `INFO`; `WARN`/`WARNING`/`WRN` -> `WARN`; `ERROR`/`ERR`/`DPANIC`/`FATAL`/`PANIC` -> `ERROR`.
- Numeric levels (`pino`, `Bunyan`): `10` and `20` -> `DEBUG`, `30` -> `INFO`, `40` -> `WARN`, `50` and `60` -> `ERROR`.
- Journald (`PRIORITY` field, kept separate from pino/Bunyan): `"0"`-`"3"` -> `ERROR`, `"4"` -> `WARN`, `"5"`-`"6"` -> `INFO`, `"7"` -> `DEBUG`.

## Timestamps and durations

- **Timestamps**: accepts RFC 3339, ISO 8601, and Unix epoch numbers in seconds, milliseconds, or microseconds (such as journald `__REALTIME_TIMESTAMP`). Entries without a timestamp show no time and stay in stream order.
- **Explicit ms keys** (`duration_ms`, `latency_ms`, `elapsed_ms`): parsed as milliseconds.
- **Duration strings** (`duration`, `elapsed`, `latency`): Go duration syntax (e.g. `125ms`, `1.5s`, `2m3s`).
- **Numeric `duration`/`elapsed`/`latency`**: unit is inferred only when the logger schema is unambiguous:
  - `zap` (`ts` numeric + lowercase `level` + `msg` + `caller`/`logger`): seconds (`float64`).
  - `zerolog` (lowercase `level` + `time` + `message`, no `msg`): milliseconds.
  - `slog` (RFC 3339 `time` + uppercase `level` + `msg`): nanoseconds (`int64`).
  - Ambiguous numeric values are ignored rather than guessed.
- **Span start**: uses `start_time`/`start` when present; otherwise `start = time - duration` (log assumed written when the span ended).

## Multiline stacks and continuations

- Go panics (`panic: ...` and goroutine stacks) and Python tracebacks (`Traceback (most recent call last): ...`) are grouped onto their parent log entry and shown in the inspector's stack view.
- Indented non-blank continuation lines following a recognized `klog` entry (without a new prefix, JSON object, or stack start) attach to that `klog` entry.
- Multiline groups are bounded at 512 lines and `1 MiB` per record.
