# Deferred work

## Open
> Constraint on DEF-009: it records a rejected design. Do not implement, plan, propose, or spend time evaluating it in any milestone or task unless the human explicitly overrides this constraint by naming DEF-009 in a direct instruction.

<!-- ## [DEF-001] Title
- Found during: task ID
- Area: file
- What and why:
- Solve in: task or milestone
- Risk if ignored: Low / Medium / High, one line -->

## [DEF-010] Optional SSH demo server using Wish v2 (skipped for v1)
- Found during: M5.5
- Area: cmd/tracepipe/main.go, internal/demo/, internal/ui/
- What and why: Spec lists an optional read-only SSH demo server (no shell, connection and idle limits) using `charm.land/wish/v2 v2.0.6`. Skipped for v1: it needs a new direct dependency (wish/v2, verified only via `go list -m -versions`, never compiled) plus SSH host-key, auth, listener, connection-limit and idle-timeout handling, for a showcase feature that does not help debug real logs.
- Solve in: post-v1, only if explicitly requested
- Constraint: Do not implement or plan in M5 or any v1 milestone without an explicit human instruction naming DEF-010 and overriding this deferral.
- Risk if ignored: None; `--demo` runs locally and covers the demo goal.

## [DEF-009] Make built-in table columns removable / pre-checked in the pin picker (REJECTED - DO NOT IMPLEMENT)
- Found during: M5.1
- Area: internal/ui/components/table/, internal/ui/overlays/field_picker.go, internal/ui/pin.go
- What and why: Considered showing TIME, SVC, LVL, TRACE, DELTA and MESSAGE as pre-checked entries in the FieldPicker so users could uncheck built-in columns. Rejected: the standard columns are hardcoded in table/render.go, so this is a ~600-900 line redesign of column layout, styles, picker and tests, with little functional benefit.
- Constraint: DO NOT IMPLEMENT. This entry is only a record of the decision. No agent may implement it, plan it, propose it for a milestone, or evaluate it in any session. Only an explicit human instruction that names DEF-009 and overrides this constraint may reopen it.
- Solve in: never
- Risk if ignored: None; the current table and custom pinned columns work as designed.

## Resolved

## [DEF-007] User-editable custom theme files and in-TUI theme editor
- Found during: M4.2
- Area: internal/config/, internal/theme/, internal/ui/overlays/theme_picker.go, internal/ui/overlays/theme_editor.go, internal/ui/theme.go, cmd/tracepipe/main.go
- What and why: TracePipe shipped only the 8 built-in palettes with no user-editable custom theme files or in-TUI theme editor.
- Resolved: Added `$XDG_CONFIG_HOME/tracepipe/themes/*.toml` (`config.ResolveThemesDir`) flat-TOML custom theme parsing, `#rgb`/`#rrggbb` validation, missing-role fallback to `tracepipe-conduit`, built-in collision protection, atomic save/delete, and registry lookup in `internal/theme`; added a Crush-style `"User"` section, `"New Theme…"` action, fuzzy filter, and delete confirmation to `ThemePicker`; added the grouped-role in-TUI `ThemeEditor` (Brand / Foregrounds / Backgrounds / Semantic) with live preview, inline hex validation, `esc` rollback, and async `tea.Cmd` persistence; wired startup loading from `config.toml` and `--theme`.

## [DEF-008] Persist selected theme across restarts
- Found during: M4.2
- Area: internal/config/, cmd/tracepipe/main.go, internal/ui/app.go, internal/ui/preferences.go
- What and why: Theme changes made in the interactive theme picker applied only to the current session.
- Resolved: Added optional flat-TOML persistence at `$XDG_CONFIG_HOME/tracepipe/config.toml` (fallback `~/.config/tracepipe/config.toml`) in `internal/config`, loaded silently on startup with fallback to defaults on missing/unreadable/invalid files and written atomically via `tea.Cmd` only when the user commits in `ThemePicker` or `Preferences`; `--theme` overrides the saved theme for that run without rewriting `config.toml`.

## [DEF-006] Add in-TUI session preferences (including configurable context radius ±N)
- Found during: M3.6
- Area: internal/ui/context.go, internal/ui/overlays/preferences.go, internal/ui/preferences.go
- What and why: Context view used a fixed `ContextRadius = 5` and table time display was fixed to local time.
- Resolved: Added the Crush-style `Preferences` modal reachable via `ctrl+p` ("Preferences", keeping "Themes" separate) with live-previewed context radius (`±1`–`±25`, default `5`), `Local`/`UTC` table time display (while the inspector retains the original timestamp and zone), reset-to-defaults, `esc` rollback without writing, and `enter` commit with async config persistence.

## [DEF-005] Map journald JSON field aliases
- Found during: M3.1 (real-log testing with journalctl)
- Area: internal/parser/aliases.go, internal/parser/normalize.go
- What and why: `journalctl -o json` emits uppercase fields (`MESSAGE`, `PRIORITY`, `__REALTIME_TIMESTAMP`, `_SYSTEMD_UNIT`, `SYSLOG_IDENTIFIER`, `_COMM`) that were not mapped.
- Resolved: Appended journald aliases after existing logger keys in `internal/parser/aliases.go`, mapped syslog `PRIORITY` (`"0"`–`"7"`) explicitly without colliding with pino/Bunyan `10`–`60`, extended exact decimal Unix timestamp parsing in `internal/parser/normalize.go` to support microseconds (`1e14 <= v < 1e17`), documented the aliases in `docs/spec.md`, and added journald, precedence, `RawTimeField`, and boundary tests.

## [DEF-004] Zebra striping strobes on fast-scrolling transparent terminals
- Found during: M2.2
- Area: internal/ui/components/table/render.go
- What and why: rows keep a stable stripe per entry, but the pattern shifts on every scroll update, which reads as flicker at high ingest rates, especially with transparent/blurred terminal backgrounds.
- Resolved: switched table zebra striping to on-screen row index (`i%2`) so the stripe stays fixed while entries scroll through it, with selected rows overriding.

## [DEF-003] Group generic indented klog continuation lines
- Found during: DEF-001
- Area: internal/ingest/multiline.go, internal/parser/normalize.go
- What and why: Go panics and Python tracebacks following a klog line already grouped onto the klog parent entry, while generic indented continuation lines from multiline `klog.Infof("...\n  ...")` messages stayed separate to avoid mis-attaching plain indented lines in mixed Kubernetes streams.
- Resolved: Added `groupKlogContinuation` state and `canAttachKlogContinuation` in `Grouper.Push` to attach indented, non-blank continuation lines (without recognized Compose/k8s/klog prefixes, JSON objects, or stack starts) only onto a preceding recognized klog entry with non-empty text, sanitizing with `StripLineControl` while preserving untrusted `Raw` and enforcing existing group line/byte caps, and documented the rule in `docs/spec.md`.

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
