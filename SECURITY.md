# Security Policy

## Supported versions

TracePipe is currently developed on `main` ahead of the `v1.0.0` release. Once tagged, security fixes apply to the latest `v1.x` release.

| Version | Supported |
|---|---|
| `main` / latest `v1.x` | Yes |
| Older releases | No |

## Reporting a vulnerability

Do not report security vulnerabilities in public GitHub issues.

Report vulnerabilities privately using [GitHub Security Advisories](https://github.com/aminshahid573/tracepipe/security/advisories/new) or contact `@aminshahid573` via GitHub.

Include:

- TracePipe version (`tracepipe --version`) or commit hash
- OS and terminal emulator
- Minimal reproduction steps and sanitized input
- Expected impact (for example terminal escape injection, clipboard injection, arbitrary file overwrite, or unbounded memory growth)

## Security boundaries

TracePipe treats all log input as untrusted:

- ANSI escapes and terminal control sequences—including ones encoded inside JSON strings—are stripped before rendering or copying via OSC 52.
- Line length, multiline stack grouping, config/theme reads, OSC 52 trace copies, and the in-memory ring buffer are bounded.
- JSONL exports never overwrite existing files silently.
