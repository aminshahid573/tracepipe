# Deferred work

## Open
<!-- ## [DEF-001] Title
- Found during: task ID
- Area: file
- What and why:
- Solve in: task or milestone
- Risk if ignored: Low / Medium / High, one line -->

## [DEF-004] Zebra striping strobes on fast-scrolling transparent terminals
- Found during: M2.2
- Area: internal/ui/components/table/render.go
- What and why: rows keep a stable stripe per entry, but the pattern shifts on every scroll update, which reads as flicker at high ingest rates, especially with transparent/blurred terminal backgrounds. Also the footer truncates instead of hiding on narrow terminals.
- Solve in: M4.1 (theme engine) as a configurable/disabled stripe, or M2.3 if it gets in the way of navigation.
- Risk if ignored: Low, cosmetic eye strain only.

## [DEF-003] Group generic indented klog continuation lines
- Found during: DEF-001
- Area: internal/ingest/multiline.go
- What and why: Go panics and Python tracebacks following a klog line already group onto the klog parent entry, but generic indented continuation lines from multiline `klog.Infof("...\n  ...")` messages are not grouped to avoid mis-attaching plain indented lines in mixed Kubernetes streams.
- Solve in: post-M1 (if generic klog multiline grouping is desired)
- Risk if ignored: Low, continuation lines stay visible as individual entries in stream order without loss.

## Resolved

## [DEF-002] Expose ring buffer byte cap (128 MiB default) as a CLI flag
- Found during: M1.6
- Area: internal/store/ringbuffer.go, cmd/tracepipe/main.go
- What and why: `store.DefaultMaxBytes` is 128 MiB and configurable via `store.Config.MaxBytes`, but had no CLI flag.
- Resolved: Exposed `--max-bytes` in `cmd/tracepipe/main.go` (default `store.DefaultMaxBytes` / 128 MiB, accepting positive byte counts and IEC/SI suffixes), wired it into `store.Config.MaxBytes` alongside `--buffer`, and added flag parsing, validation, and store byte-eviction tests.

## [DEF-001] Parse klog severity prefixes (I1223 ...])
- Found during: M1.3
- Area: internal/ingest/multiline.go, internal/parser/normalize.go
- What and why: Kubernetes components emit klog lines (e.g. `I1223 10:00:07.290000 1 leaderelection.go:258] ...`) after the RFC 3339 timestamp (or standalone).
- Resolved: Stripped klog headers in `ingest.StripPrefix`, mapped `I->INFO`, `W->WARN`, `E->ERROR`, `F->ERROR` via trusted `Record.LevelFallback`, kept header-only klog lines in `Grouper`, and applied `LevelFallback` in `parser.ParseRecord` / `ParseLine` (keeping `file:line` in `Raw` rather than polluting `Service` or `Source`).
