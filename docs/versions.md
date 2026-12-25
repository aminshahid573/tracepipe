# Versions

## Verified and pinned in go.mod
- Go 1.27.5 toolchain (`toolchain go1.27.5`), `go 1.27.0` directive
- `charm.land/bubbletea/v2 v2.4.1` (M1.1, 2026-12-23)
- `charm.land/lipgloss/v2 v2.1.1` (M1.1, 2026-12-23)
- `charm.land/bubbles/v2 v2.2.2` (M1.1, 2026-12-23)
- `github.com/sahilm/fuzzy v0.1.3` (M5.6, 2026-12-25) — fuzzy search for the command palette

The three Charm libraries were verified via `go list -m -versions`, pinned in `go.mod` and `go.sum`, and compiled together in M1.1. `github.com/sahilm/fuzzy v0.1.3` was approved and added in M5.6 with no upgrades to existing dependencies.

## Recorded only, not yet in go.mod
- `charm.land/wish/v2 v2.0.6` — only for the SSH demo
- `charm.land/log/v2 v2.0.1` — only for diagnostics, to stderr or a file, never over the UI

These two versions were confirmed via `go list -m -versions` only and are intentionally excluded from `go.mod` (not compiled yet) so M1 avoids unused dependencies; add them with approval when the SSH demo or diagnostic logging is implemented.

## Policy
- After M1.1: no upgrades or new dependencies without approval.
- Libraries do not share version numbers.
- Use v2 APIs: tea.KeyPressMsg, tea.WindowSizeMsg, tea.View, tea.NewView, tea.OpenTTY, tea.RequestBackgroundColor.
- Check current docs when unsure. Never copy v1 examples.
- Use a Bubbles widget only when it fits.

## Theme provenance
- TracePipe's role-based palettes in `internal/theme/palettes.go` are adapted from Crush (`github.com/charmbracelet/crush`) as a design reference only (no Crush module dependency).
- Three themes use TracePipe-specific names and IDs (`tracepipe-conduit`, `deckard`, `nostromo`); see the Crush-to-TracePipe mapping table under Visual design in `docs/spec.md`.
