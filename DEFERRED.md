# Deferred work

## Open
<!-- ## [DEF-001] Title
- Found during: task ID
- Area: file
- What and why:
- Solve in: task or milestone
- Risk if ignored: Low / Medium / High, one line -->

## [DEF-001] Parse klog severity prefixes (I1223 ...])
- Found during: M1.3
- Area: internal/ingest/multiline.go
- What and why: Kubernetes components emit klog lines (e.g. `I1223 10:00:07.290000 1 leaderelection.go:258] ...`) after the RFC 3339 timestamp; stripping/extracting klog level and source is out of scope for M1.3 and left intact in Record.Text for raw fallback.
- Solve in: post-M1 (if klog level extraction is desired)
- Risk if ignored: Low, klog lines remain readable as raw fallback entries with their Kubernetes timestamp fallback.

## Resolved
