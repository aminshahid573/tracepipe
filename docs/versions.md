# Versions

## Targets (not yet verified; check against official releases in M1.1)
- Go 1.27.5 toolchain, `go 1.27.0` directive
- charm.land/bubbletea/v2 v2.1.1
- charm.land/lipgloss/v2 v2.0.6
- charm.land/bubbles/v2 v2.1.0
- charm.land/wish/v2 only for the SSH demo
- Charm Log only for diagnostics, to stderr or a file, never over the UI

## Policy
- In M1.1: verify, check compatibility, pin in go.mod and go.sum, record the results here.
- After M1.1: no upgrades without approval.
- Libraries do not share version numbers.
- Use v2 APIs: tea.KeyPressMsg, tea.WindowSizeMsg, tea.View, tea.NewView, tea.OpenTTY, tea.RequestBackgroundColor.
- Check current docs when unsure. Never copy v1 examples.
- Use a Bubbles widget only when it fits.
