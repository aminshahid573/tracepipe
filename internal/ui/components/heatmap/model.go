// Package heatmap renders TracePipe's compact 7-line severity/service activity
// heatmap card from a precomputed store.HeatmapSnapshot. All binning, Burst
// Summary layout, scrub hairline/badge placement, and styled string assembly
// happen on state updates so View() only returns cached state.
package heatmap

import (
	"time"

	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

// CardHeight is the fixed outer row height of the compact rounded heatmap card
// (top border + 4 activity rows + time axis row + bottom border).
const CardHeight = 7

// Model is a standalone, cached heatmap card component supporting severity and
// service modes, 60s and 60m resolutions, Burst Summary, and bucket scrubbing.
//
// All glyph scaling and styled string assembly happen inside setters so View()
// is deterministic and performs zero I/O or heavy computation.
type Model struct {
	snapshot       store.HeatmapSnapshot
	width          int
	paused         bool
	hideSummary    bool
	selectedBucket int
	loc            *time.Location
	theme          theme.Theme
	styles         *Styles
	rendered       string
	plain          string
	cacheValid     bool

	// Cached card-local geometry updated on rebuild for O(1) mouse hit-testing.
	gridStartX     int
	gridBucketCols int
	gridW          int
	gridStartY     int
	gridEndY       int
	showSummary    bool
	summaryStartX  int
	summaryEndX    int
	explainHintY   int
}

// New creates a heatmap Model using the default light or dark theme.
func New(isDark bool) Model {
	return NewWithTheme(theme.Default(isDark))
}

// NewWithTheme creates a heatmap Model styled with t.
func NewWithTheme(t theme.Theme) Model {
	st := StylesFromTheme(t)
	return Model{
		snapshot:       store.NewHeatmapSnapshot(store.HeatmapSnapshot{}.WindowEnd()),
		selectedBucket: -1,
		loc:            time.Local,
		theme:          t,
		styles:         &st,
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

// SetLocation sets the display time zone used by the top scrub cursor badge.
// Passing nil falls back to time.Local.
func (m *Model) SetLocation(loc *time.Location) {
	if loc == nil {
		loc = time.Local
	}
	if m.cacheValid && m.loc == loc {
		return
	}
	m.loc = loc
	m.rebuild()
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

// SetHideSummary controls whether the right-side Burst Summary pane is hidden
// (for example, when the AI sidebar is open in M10).
func (m *Model) SetHideSummary(hide bool) {
	if m.cacheValid && m.hideSummary == hide {
		return
	}
	m.hideSummary = hide
	m.rebuild()
}

// HideSummary reports whether the right-side Burst Summary pane is suppressed.
func (m Model) HideSummary() bool {
	return m.hideSummary
}

// ShowingSummary reports whether the right-side Burst Summary pane is currently
// rendered at the configured width and hide flag.
func (m Model) ShowingSummary() bool {
	return m.showSummary
}

// SetSelectedBucket selects a 0-based bucket column (0..59) for scrubbing, or
// clears selection when idx < 0. Values >= 60 clamp to 59.
func (m *Model) SetSelectedBucket(idx int) {
	if idx < 0 {
		idx = -1
	} else if idx >= store.HeatmapBuckets {
		idx = store.HeatmapBuckets - 1
	}
	if m.cacheValid && m.selectedBucket == idx {
		return
	}
	m.selectedBucket = idx
	m.rebuild()
}

// ClearSelection clears any active scrub bucket selection.
func (m *Model) ClearSelection() {
	m.SetSelectedBucket(-1)
}

// SelectedBucket returns the active scrub bucket index (0..59), or -1 if none.
func (m Model) SelectedBucket() int {
	return m.selectedBucket
}

// BucketAt maps card-local coordinates (localX, localY) to the corresponding
// bucket index (0..59), returning ok=false when outside the time-series grid.
func (m Model) BucketAt(localX, localY int) (int, bool) {
	if !m.cacheValid || m.gridBucketCols <= 0 || m.gridW <= 0 {
		return -1, false
	}
	if localY < m.gridStartY || localY > m.gridEndY {
		return -1, false
	}
	relX := localX - m.gridStartX
	if relX < 0 || relX >= m.gridW {
		return -1, false
	}
	if m.gridBucketCols == store.HeatmapBuckets {
		col := ((relX+1)*store.HeatmapBuckets - 1) / m.gridW
		if col < 0 {
			col = 0
		}
		if col >= store.HeatmapBuckets {
			col = store.HeatmapBuckets - 1
		}
		return col, true
	}
	idx := (relX * store.HeatmapBuckets) / m.gridBucketCols
	if idx >= store.HeatmapBuckets {
		idx = store.HeatmapBuckets - 1
	}
	return idx, true
}

// ExplainBurstAt reports whether card-local coordinates (localX, localY) hit
// the "explain burst" action hint in the right-side Burst Summary pane.
func (m Model) ExplainBurstAt(localX, localY int) bool {
	if !m.cacheValid || !m.showSummary || m.summaryEndX <= m.summaryStartX {
		return false
	}
	return localY == m.explainHintY && localX >= m.summaryStartX && localX < m.summaryEndX
}

func (m Model) bucketOffset(col int) int {
	return bucketColOffset(col, m.gridBucketCols, m.gridW)
}

func bucketColOffset(col, bucketCols, gridW int) int {
	if bucketCols <= 0 || gridW <= 0 || col <= 0 {
		return 0
	}
	if col >= bucketCols {
		return gridW
	}
	return (col * gridW) / bucketCols
}

func bucketColWidth(col, bucketCols, gridW int) int {
	if bucketCols <= 0 || gridW <= 0 || col < 0 || col >= bucketCols {
		return 0
	}
	return bucketColOffset(col+1, bucketCols, gridW) - bucketColOffset(col, bucketCols, gridW)
}

// SetSnapshot updates the cached heatmap snapshot and rebuilds rendered output
// only when the snapshot changed or the cache is uninitialized.
func (m *Model) SetSnapshot(snap store.HeatmapSnapshot) {
	if m.cacheValid && m.snapshot == snap {
		return
	}
	m.snapshot = snap
	m.rebuild()
}

// Snapshot returns the currently cached heatmap snapshot.
func (m Model) Snapshot() store.HeatmapSnapshot {
	return m.snapshot
}

// HasActivity reports whether the cached window contains at least one entry.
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

func (m Model) location() *time.Location {
	if m.loc != nil {
		return m.loc
	}
	return time.Local
}
