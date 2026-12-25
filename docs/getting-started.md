# Getting started

## First run

Start the built-in demo stream:

```sh
tracepipe --demo
```

The demo generates mixed-format JSON logs (`slog`, `zap`, `zerolog`, `logrus`, `pino`) plus occasional Go panics across five services: `api-gateway`, `auth`, `orders`, `postgres`, and `payment`. An initial backfill of 22 traces loads immediately, followed by live traces.

![Main log table](screenshots/01-main-table.png)

## What to look for

- **Top bar**: stream status (`LIVE` or `PAUSED` with `+N new`), clickable/toggleable level chips (`DBG`, `INF`, `WRN`, `ERR`), visible/total entry count, and a 60 s volume and error sparkline.
- **Table columns**: `TIME`, `SVC`, `LVL`, `TRACE`, delta (`+ms`), and `MESSAGE`.
  - Services receive stable per-service colors.
  - Trace IDs display as short badges such as `#a94f…c2`.
  - Deltas highlight latency: under 50ms teal, 50-500ms amber, over 500ms rose.
- **Footer**: key hints for the active view and transient notices.

## 3-second error path

1. Press `e` to filter down to `ERROR` rows (or press `n` / `N` to jump directly between errors in the full stream).
2. Move to an error row with `j` / `k` and press `enter` to inspect its structured JSON and stack trace; press `esc` to close the inspector.
3. Press `t` on the error row to isolate its entire trace chronologically across all services. Active level/search filters are cleared for the trace view and restored on exit.
4. Press `w` to switch to the span waterfall. Bars show parent-child nesting, start offsets, durations, errors, and the critical path.
5. Press `esc` to return to the trace view, and `esc` again to return to the main stream at your prior filter state and scroll position.

## Next: real logs

Pipe any command or pass log files directly:

```sh
docker compose logs -f | tracepipe
kubectl logs -f deploy/api | tracepipe
tracepipe api.log worker.json
```

See [usage.md](usage.md) for pause/EOF behavior, context view, diffing, pinning, and export.

## ASCII and NO_COLOR mode

On basic terminals, non-UTF-8 locales, or with `NO_COLOR=1` and `--ascii`, TracePipe drops ANSI colors and switches to 7-bit ASCII borders, sparklines, and waterfall bars without relying on color alone:

```sh
NO_COLOR=1 tracepipe --demo --ascii
```

![ASCII and NO_COLOR mode](screenshots/12-ascii-no-color.png)
