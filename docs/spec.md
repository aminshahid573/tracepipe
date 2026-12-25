# TracePipe specification

## Objective
A zero-config, single-binary TUI that turns mixed-format logs from stdin or files into a cross-service request debugger with a span waterfall. No ports, collectors, required config files or browser. All defaults work immediately with no config file; an optional small `config.toml` is created only when you explicitly commit a preference change, and deleting it restores defaults.

    docker compose logs -f | tracepipe
    kubectl logs -f api | tracepipe
    tracepipe app.log server.json
    tracepipe --demo

## Input
- Piped stdin, positional files, and --file (repeatable).
- Multiple files merge chronologically. Entries without a timestamp stay after the previous entry of the same file.
- If files are given, stdin is ignored.
- No files and stdin is a terminal: print usage, exit non-zero.
- No TTY for the UI: print a clear error, exit non-zero.
- The UI stays open after stdin reaches EOF.
- Handle lines over 64 KB. Truncate lines over 1 MiB and mark them.
- Ring buffer keeps 100000 entries by default (--buffer N) and has a byte cap so large lines cannot exhaust memory.
- Files are read to EOF; v1 does not follow them. The UI stays open after EOF, same as stdin.
- --help prints usage with every flag and exits 0. --version prints "tracepipe <version>" and exits 0. Unknown flags print usage and exit 2.

## Parsing
- Strip ANSI and other control sequences, including ones hidden in JSON escapes.
- Strip Docker Compose prefixes (api-1 | ) and Kubernetes timestamps; keep them as service and time fallbacks.
- Strip klog severity headers (`I`/`W`/`E`/`F`) as level fallbacks, and group indented non-blank continuation lines (without a recognized prefix, JSON object, or stack start) onto the preceding klog entry when it has non-empty text.
- Never drop or crash on non-JSON lines. Group Go panics and Python tracebacks with their parent entry.
- Keep the raw line.
- Support slog, zap, zerolog, pino, logrus and Bunyan.

## Field aliases (first match wins, left to right)
| Field | Keys |
|---|---|
| time | time, ts, timestamp, @timestamp, datetime, __REALTIME_TIMESTAMP (RFC 3339, ISO 8601, Unix s, ms or µs) |
| level | level, lvl, severity, log.level, PRIORITY |
| message | msg, message, event, log.msg, MESSAGE |
| service | service, service.name, app, logger, _SYSTEMD_UNIT, SYSLOG_IDENTIFIER, _COMM, Compose prefix |
| correlation | trace_id, traceId, request_id, req_id, reqId, correlation_id, x-request-id |
| span | span_id, spanId |
| parent span | parent_span_id, parentSpanId |
| duration | duration_ms, latency_ms, elapsed_ms (ms); duration, elapsed, latency (Go duration string) |
| span start | start_time, start |

- Numeric levels (pino, Bunyan): 10 and 20 = DEBUG, 30 = INFO, 40 = WARN, 50 and 60 = ERROR.
- Journald (`journalctl -o json`): `PRIORITY` maps syslog priorities `"0"`–`"3"` = ERROR, `"4"` = WARN, `"5"`–`"6"` = INFO, `"7"` = DEBUG (kept separate from pino/Bunyan 10–60).
- TRACE maps to DEBUG. FATAL and PANIC map to ERROR.
- A number in duration, elapsed or latency has an unknown unit: detect it per logger where known, otherwise ignore it.

## Timing rules
- If span start exists, use it. Otherwise start = time - duration (the log is assumed written when the span ends).
- Events without a duration are point markers.
- Missing parents become roots. Cycles and duplicate span IDs must not hang or crash.

## Keys
| Key | Action |
|---|---|
| j k, g G, ctrl+d ctrl+u, mouse wheel | move |
| enter | JSON inspector |
| space | pause or resume (ingestion continues, show +N new) |
| / | search and filter; ctrl+r toggles regex |
| 1 2 3 4 | toggle DEBUG, INFO, WARN, ERROR |
| e | errors only |
| t | isolate trace |
| w | waterfall |
| s | service picker |
| n N | next or previous error |
| c | context: ±N lines each side (default 5), same trace or service |
| y | copy selected line (JSON or raw, sanitized, OSC 52) |
| Y | copy active/selected trace as chronological JSONL (sanitized, OSC 52) |
| x | export filtered view as .jsonl; never overwrite silently |
| p | pin field as column |
| m, d | mark two traces, diff them |
| ? | help |
| esc | back, restoring filters and scroll position |
| q, ctrl+c | quit |

Search: plain search is case-insensitive and matches anywhere in the line. Regex is case-sensitive unless the pattern uses (?i).

## Screens
- Table columns: TIME, SVC, LVL, TRACE, delta, MESSAGE.
- Times show in local time by default (switchable to UTC in Preferences); the inspector always shows the original value and zone. Entries without a time show no time and keep stream order.
- Top bar: LIVE or PAUSED pill, level chips, count, 60 s volume and error sparkline.
- Footer: hints for the current context.
- Inspector: floating layer, highlighted JSON, stack trace, raw line.
- Inspector content wraps to the terminal width; the raw line view scrolls horizontally.
- Waterfall: parent-child nesting, start offsets, durations, errors, critical path. If span fields are missing, explain why.
- Trace view: chronological, right-aligned deltas.

## Power features
- Filter expressions: level:error service:auth status>=500 duration>500ms "payment failed". Terms are ANDed. Invalid input shows an error, keeps the last valid filter.
- Flag a trace SLOW when it exceeds the rolling p95, after at least 20 completed traces.
- Demo generator: API Gateway, Auth, Orders, Postgres, Payment, with errors and slow spans.
- Optional SSH demo server using Wish v2.

## Preferences
- Zero-config by default: TracePipe runs immediately with no config file (solid theme background, `±5` context radius, local time).
- Optional preferences file at `$XDG_CONFIG_HOME/tracepipe/config.toml` (fallback `~/.config/tracepipe/config.toml`) stores `theme`, `context_radius` (1–25, default 5), `time_zone` (`"local"` or `"utc"`), and `transparent` (`false` default = solid, `true` = disable background colors).
- Optional user custom theme files live in `$XDG_CONFIG_HOME/tracepipe/themes/*.toml` (fallback `~/.config/tracepipe/themes/*.toml`) as flat TOML using TracePipe's palette role names (`primary`, `secondary`, `accent`, `keyword`, `fg_base`..`fg_most_subtle`, `bg_base`..`bg_most_visible`, `on_primary`, `separator`, `destructive`, `error`, `warning`, `warning_subtle`, `info`, `success`, plus optional `display_name` and `is_dark`). Missing roles fall back to `tracepipe-conduit` defaults (no inheritance/merge logic); unreadable files, invalid hex values, invalid slugs, or names colliding with any of the 8 built-in themes are ignored cleanly.
- Written atomically only when the user commits a change in **Themes**, the in-TUI **Theme Editor**, **Preferences** (Context radius, Time display, Background: Solid / Transparent), or the **Disable/Enable Background Color** toggle (all opened from `ctrl+p`); cancelling with `esc` restores pre-open values without writing.
- Missing, unreadable, or invalid config values fall back silently to defaults; deleting the file restores all defaults. `--theme` overrides the saved theme for that run without rewriting `config.toml`.

## Visual design
- Restraint: rounded borders, subtle selection and zebra rows.
- Themes: tracepipe-conduit (default dark), rose-pine-dawn (light), gruvbox-dark, deckard, nostromo, rose-pine, rose-pine-moon, no-color (`NO_COLOR`), plus user-editable custom themes listed in the **User** section below **System** in the **Themes** picker.
- In-TUI Theme Editor: launched from **Themes** via **New Theme…** (clones the active palette) or `ctrl+e` on a custom theme; edits all 20 roles grouped under **Brand**, **Foregrounds**, **Backgrounds**, and **Semantic** with live `#rgb`/`#rrggbb` hex validation, live preview, atomic save (`ctrl+s`/`enter`), delete with confirmation (`ctrl+x`), and `esc` rollback without writing.
- Fill the screen with the theme's bgBase background by default; every foreground and background color comes from a theme role. Optional transparent mode (`transparent = true`, toggled via `ctrl+p` **Disable/Enable Background Color** or **Preferences**) omits canvas, surface, chrome, zebra, and modal background fills so the terminal background shows through while keeping foreground colors, borders, status pills, buttons, and selection highlights intact.
- Query terminal background once; pass an explicit theme struct.
- Levels: DEBUG slate, INFO sky, WARN amber, ERROR rose.
- Deltas: under 50ms teal, 50 to 500ms amber, over 500ms rose.
- Stable per-service colors. Short trace IDs like #a94f…c2.
- Work at 80x24 and 180x50. Safe wide-character truncation. ASCII icon fallback (auto-detected from non-UTF-8 locale or basic `TERM`, overridable via `TRACEPIPE_ASCII` or `--ascii`).
- Never rely on color alone.

| Crush display | Crush ID | TracePipe display | TracePipe ID | Action |
|---|---|---|---|---|
| Charmtone Pantera | charmtone-panther | Tracepipe Conduit | tracepipe-conduit | Rename (default dark) |
| Keanu | keanu | Deckard | deckard | Rename |
| KITT | kitt | Nostromo | nostromo | Rename |
| Gruvbox Dark | gruvbox-dark | Gruvbox Dark | gruvbox-dark | Keep |
| Rosé Pine | rose-pine | Rosé Pine | rose-pine | Keep |
| Rosé Pine Moon | rose-pine-moon | Rosé Pine Moon | rose-pine-moon | Keep |
| Rosé Pine Dawn | rose-pine-dawn | Rosé Pine Dawn | rose-pine-dawn | Keep |
| — | — | No Color | no-color | Keep |

## Performance targets
- Ingest at least 10k lines/s while the UI stays responsive.
- Search over 100k entries in under 100 ms.
- Startup with --demo in under 100 ms.

## Success
A new user installs with one command, runs --demo, spots an error within 3 seconds, presses t for the full request and w to find the slow span.
