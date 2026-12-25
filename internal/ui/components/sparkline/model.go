// Package sparkline renders TracePipe's compact 60-second volume and error
// sparkline component from a precomputed store.SparklineSnapshot. All binning
// and string rendering happens on state updates so View() only returns cached
// state.
package sparkline

import (
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

// Model is a standalone, cached 60-second sparkline component.
//
// All binning and styled string assembly happens inside SetSnapshot,
// SetBarWidth, SetShowLabel, and SetTheme so View() is deterministic and
// performs zero computation.
type Model struct {
	snapshot      store.SparklineSnapshot
	bins          []store.SparklineBin
	barWidth      int
	showLabel     bool
	theme         theme.Theme
	styles        *Styles
	rendered      string
	renderedWidth int
	plain         string
	cacheValid    bool
}

// New creates a sparkline Model using the default light or dark theme.
func New(isDark bool) Model {
	return NewWithTheme(theme.Default(isDark))
}

// NewWithTheme creates a sparkline Model styled with t.
func NewWithTheme(t theme.Theme) Model {
	st := StylesFromTheme(t)
	return Model{
		theme:  t,
		styles: &st,
	}
}

// SetTheme replaces the active theme and rebuilds cached rendered output.
func (m *Model) SetTheme(t theme.Theme) {
	m.theme = t
	st := StylesFromTheme(t)
	m.styles = &st
	m.rebuild()
}

// SetDark switches between default dark and light themes while preserving ASCII
// fallback mode.
func (m *Model) SetDark(isDark bool) {
	m.SetTheme(theme.Default(isDark).WithASCII(m.theme.IsASCII()))
}

// SetBarWidth sets the number of sparkline bar columns (<= 0 hides the
// component; values > store.SparklineWindow clamp to 60) and rebuilds cached
// output when changed.
func (m *Model) SetBarWidth(width int) {
	if width < 0 {
		width = 0
	}
	if width > store.SparklineWindow {
		width = store.SparklineWindow
	}
	if m.cacheValid && m.barWidth == width {
		return
	}
	m.barWidth = width
	m.rebuild()
}

// SetShowLabel toggles the leading "60s " window label and rebuilds cached
// output when changed.
func (m *Model) SetShowLabel(show bool) {
	if m.cacheValid && m.showLabel == show {
		return
	}
	m.showLabel = show
	m.rebuild()
}

// SetLayout configures both barWidth and showLabel in a single cache rebuild.
func (m *Model) SetLayout(barWidth int, showLabel bool) {
	if barWidth < 0 {
		barWidth = 0
	}
	if barWidth > store.SparklineWindow {
		barWidth = store.SparklineWindow
	}
	if m.cacheValid && m.barWidth == barWidth && m.showLabel == showLabel {
		return
	}
	m.barWidth = barWidth
	m.showLabel = showLabel
	m.rebuild()
}

// SetSnapshot updates the cached 60-second snapshot and rebuilds rendered
// output only when the snapshot changed or the cache is not yet initialized.
func (m *Model) SetSnapshot(snap store.SparklineSnapshot) {
	if m.cacheValid && m.snapshot == snap {
		return
	}
	m.snapshot = snap
	m.rebuild()
}

// Snapshot returns the currently cached 60-second store snapshot.
func (m Model) Snapshot() store.SparklineSnapshot {
	return m.snapshot
}

// Bins returns a defensive copy of the currently cached binned columns.
func (m Model) Bins() []store.SparklineBin {
	if len(m.bins) == 0 {
		return nil
	}
	out := make([]store.SparklineBin, len(m.bins))
	copy(out, m.bins)
	return out
}

// BarWidth returns the configured number of bar columns (0 when hidden).
func (m Model) BarWidth() int {
	return m.barWidth
}

// ShowLabel reports whether the leading "60s " label is enabled.
func (m Model) ShowLabel() bool {
	return m.showLabel
}

// HasActivity reports whether the cached 60-second window contains at least
// one entry.
func (m Model) HasActivity() bool {
	return m.snapshot.WindowTotal > 0
}

// WindowTotal returns the total entries in the cached 60-second window.
func (m Model) WindowTotal() uint64 {
	return m.snapshot.WindowTotal
}

// WindowError returns the total ERROR entries in the cached 60-second window.
func (m Model) WindowError() uint64 {
	return m.snapshot.WindowError
}

// View returns the pre-rendered single-line sparkline string from cached state.
func (m Model) View() string {
	return m.rendered
}

// Width returns the precomputed terminal cell width of View().
func (m Model) Width() int {
	return m.renderedWidth
}

// PlainText returns the pre-rendered ANSI-free text representation of View().
func (m Model) PlainText() string {
	return m.plain
}
