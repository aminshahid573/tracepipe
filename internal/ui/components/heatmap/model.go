// Package heatmap renders TracePipe's compact 7-line 60-second live severity
// heatmap card from a precomputed store.HeatmapSnapshot. All binning and
// styled string assembly happens on state updates so View() only returns
// cached state.
package heatmap

import (
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

// CardHeight is the fixed outer row height of the compact rounded heatmap card
// (top border + 4 severity rows + time axis row + bottom border).
const CardHeight = 7

// Model is a standalone, cached 60-second severity heatmap card component.
//
// All glyph scaling and styled string assembly happens inside SetSnapshot,
// SetWidth, SetPaused, and SetTheme so View() is deterministic and performs
// zero I/O or heavy computation.
type Model struct {
	snapshot   store.HeatmapSnapshot
	width      int
	paused     bool
	theme      theme.Theme
	styles     *Styles
	rendered   string
	plain      string
	cacheValid bool
}

// New creates a heatmap Model using the default light or dark theme.
func New(isDark bool) Model {
	return NewWithTheme(theme.Default(isDark))
}

// NewWithTheme creates a heatmap Model styled with t.
func NewWithTheme(t theme.Theme) Model {
	st := StylesFromTheme(t)
	return Model{
		snapshot: store.NewHeatmapSnapshot(store.HeatmapSnapshot{}.WindowEnd()),
		theme:    t,
		styles:   &st,
	}
}

// SetTheme replaces the active theme and rebuilds cached rendered output.
func (m *Model) SetTheme(t theme.Theme) {
	m.theme = t
	st := StylesFromTheme(t)
	m.styles = &st
	m.rebuild()
}

// SetDark switches between default dark and light themes while preserving
// ASCII and transparent modes.
func (m *Model) SetDark(isDark bool) {
	m.SetTheme(theme.Default(isDark).WithASCII(m.theme.IsASCII()).WithTransparent(m.theme.IsTransparent()))
}

// SetWidth sets the outer card width in terminal cells (<= 0 clears output)
// and rebuilds cached output when changed.
func (m *Model) SetWidth(width int) {
	if width < 0 {
		width = 0
	}
	if m.cacheValid && m.width == width {
		return
	}
	m.width = width
	m.rebuild()
}

// SetPaused updates whether the heatmap card indicates paused/frozen state
// and rebuilds cached output when changed.
func (m *Model) SetPaused(paused bool) {
	if m.cacheValid && m.paused == paused {
		return
	}
	m.paused = paused
	m.rebuild()
}

// SetSnapshot updates the cached 60-second severity snapshot and rebuilds
// rendered output only when the snapshot changed or the cache is uninitialized.
func (m *Model) SetSnapshot(snap store.HeatmapSnapshot) {
	if m.cacheValid && m.snapshot == snap {
		return
	}
	m.snapshot = snap
	m.rebuild()
}

// Snapshot returns the currently cached 60-second heatmap snapshot.
func (m Model) Snapshot() store.HeatmapSnapshot {
	return m.snapshot
}

// HasActivity reports whether the cached 60-second window contains at least
// one severity-bucketed entry.
func (m Model) HasActivity() bool {
	return m.snapshot.HasActivity()
}

// Width returns the configured outer card width.
func (m Model) Width() int {
	return m.width
}

// Height returns the rendered card height (CardHeight when width > 0, else 0).
func (m Model) Height() int {
	if m.width <= 0 {
		return 0
	}
	return CardHeight
}

// Paused reports whether the card is currently displaying frozen/paused state.
func (m Model) Paused() bool {
	return m.paused
}

// View returns the pre-rendered 7-line rounded heatmap card from cached state.
func (m Model) View() string {
	return m.rendered
}

// PlainText returns the pre-rendered ANSI-free text representation of View().
func (m Model) PlainText() string {
	return m.plain
}
