# Deferred work

## Open
<!-- ## [DEF-001] Title
- Found during: task ID
- Area: file
- What and why:
- Solve in: task or milestone
- Risk if ignored: Low / Medium / High, one line -->

## [DEF-002] Expose ring buffer byte cap (128 MiB default) as a CLI flag
- Found during: M1.6
- Area: internal/store/ringbuffer.go, cmd/tracepipe/main.go
- What and why: `store.DefaultMaxBytes` is 128 MiB and configurable via `store.Config.MaxBytes`, but `docs/spec.md` only defines `--buffer N` for entry count and does not specify a byte-cap CLI flag for v1.
- Solve in: post-M2 (if users need to tune the byte cap via CLI, e.g. `--max-bytes`)
- Risk if ignored: Low, 128 MiB comfortably fits ~100,000 typical JSON log entries while preventing OOM on floods of large (up to 1 MiB) lines.

## [DEF-003] Group generic indented klog continuation lines
- Found during: DEF-001
- Area: internal/ingest/multiline.go
- What and why: Go panics and Python tracebacks following a klog line already group onto the klog parent entry, but generic indented continuation lines from multiline `klog.Infof("...\n  ...")` messages are not grouped to avoid mis-attaching plain indented lines in mixed Kubernetes streams.
- Solve in: post-M1 (if generic klog multiline grouping is desired)
- Risk if ignored: Low, continuation lines stay visible as individual entries in stream order without loss.

## Resolved

## [DEF-001] Parse klog severity prefixes (I1223 ...])
- Found during: M1.3
- Area: internal/ingest/multiline.go, internal/parser/normalize.go
- What and why: Kubernetes components emit klog lines (e.g. `I1223 10:00:07.290000 1 leaderelection.go:258] ...`) after the RFC 3339 timestamp (or standalone).
- Resolved: Stripped klog headers in `ingest.StripPrefix`, mapped `I->INFO`, `W->WARN`, `E->ERROR`, `F->ERROR` via trusted `Record.LevelFallback`, kept header-only klog lines in `Grouper`, and applied `LevelFallback` in `parser.ParseRecord` / `ParseLine` (keeping `file:line` in `Raw` rather than polluting `Service` or `Source`).
