// Package inspector implements TracePipe's floating JSON log inspector
// component built on TracePipe's shared dialog chrome and theme roles.
package inspector

import (
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

const (
	// DefaultWheelLines is the number of vertical lines scrolled per mouse wheel notch.
	DefaultWheelLines = overlays.DefaultWheelLines

	// DefaultHorizStep is the number of columns scrolled per horizontal step in raw mode.
	DefaultHorizStep = 4

	maxModalWidth = 120

	// Upper bounds on formatted/wrapped lines keep huge entries (80 KB..1 MiB)
	// fast to prepare and bounded in memory.
	maxJSONLogicalLines = 2000
	maxFormattedLines   = 4000
	rawTabWidth         = 4
)

// Mode selects between the wrapped structured view and the horizontally
// scrollable raw line view.
type Mode uint8

const (
	// ModeFormatted displays metadata (original timestamp & zone),
	// syntax-highlighted JSON (or message for non-JSON), and stack traces,
	// wrapped to the dialog body width.
	ModeFormatted Mode = iota

	// ModeRaw displays the sanitized raw log line(s) without wrapping and with
	// horizontal scrolling.
	ModeRaw
)

// String returns a human-readable label for m.
func (m Mode) String() string {
	if m == ModeRaw {
		return "RAW"
	}
	return "JSON"
}

// Model is a standalone, scrollable floating log inspector component.
//
// It keeps a snapshot of the inspected StoredEntry so rendering stays stable
// even if the entry is later evicted from the ring buffer. Formatted/wrapped
// lines and raw-line metadata are precomputed on entry, size, and theme
// changes so Render() performs no heavy formatting or full-entry scanning.
type Model struct {
	entry    store.StoredEntry
	hasEntry bool
	mode     Mode
	termW    int
	termH    int
	theme    theme.Theme
	styles   *Styles
	offset   int
	hOffset  int

	formattedLayout    overlays.DialogLayout
	formattedLines     []string
	formattedTruncated bool

	rawLines    []string
	rawWidths   []int
	rawASCII    []bool
	rawMaxWidth int
	rawLayout   overlays.DialogLayout
}

// New creates a new inspector Model using the default light or dark theme.
func New(isDark bool) Model {
	return NewWithTheme(theme.Default(isDark))
}

// NewWithTheme creates a new inspector Model styled with t.
func NewWithTheme(t theme.Theme) Model {
	st := StylesFromTheme(t)
	return Model{
		theme:  t,
		styles: &st,
	}
}

// SetEntry loads a snapshot of entry into the inspector, resets to formatted
// view at the top-left origin, and rebuilds cached render data.
func (m *Model) SetEntry(entry store.StoredEntry) {
	m.entry = entry
	m.hasEntry = true
	m.mode = ModeFormatted
	m.offset = 0
	m.hOffset = 0
	m.prepareRawLines()
	m.rebuildFormattedCache()
	m.rebuildRawLayout()
}

// Clear removes the inspected entry and releases cached lines.
func (m *Model) Clear() {
	m.entry = store.StoredEntry{}
	m.hasEntry = false
	m.mode = ModeFormatted
	m.offset = 0
	m.hOffset = 0
	m.formattedLayout = overlays.DialogLayout{}
	m.formattedLines = nil
	m.formattedTruncated = false
	m.rawLines = nil
	m.rawWidths = nil
	m.rawASCII = nil
	m.rawMaxWidth = 0
	m.rawLayout = overlays.DialogLayout{}
}

// SetDark updates the inspector's default light/dark theme.
func (m *Model) SetDark(isDark bool) {
	m.SetTheme(theme.Default(isDark).WithASCII(m.theme.IsASCII()))
}

// SetTheme updates the inspector's cached theme and styles, rebuilding
// pre-styled formatted lines if an entry is loaded.
func (m *Model) SetTheme(t theme.Theme) {
	m.theme = t
	st := StylesFromTheme(t)
	m.styles = &st
	if m.hasEntry {
		m.rebuildFormattedCache()
	}
}

// SetSize updates the host terminal dimensions, recomputes cached layouts and
// wrapped lines, and clamps scroll offsets.
func (m *Model) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	changed := m.termW != termW || m.termH != termH
	m.termW = termW
	m.termH = termH
	if changed && m.hasEntry {
		m.rebuildFormattedCache()
		m.rebuildRawLayout()
	}
	m.clampOffsets()
}

// HasEntry reports whether an entry snapshot is currently loaded.
func (m Model) HasEntry() bool { return m.hasEntry }

// Entry returns the inspected entry snapshot.
func (m Model) Entry() store.StoredEntry { return m.entry }

// Mode returns the current inspector view mode (ModeFormatted or ModeRaw).
func (m Model) Mode() Mode { return m.mode }

// Offset returns the current top visible body line index.
func (m Model) Offset() int { return m.offset }

// HorizOffset returns the current horizontal scroll offset in cells (used in ModeRaw).
func (m Model) HorizOffset() int { return m.hOffset }

// FormattedTruncated reports whether the formatted view hit its line cap.
func (m Model) FormattedTruncated() bool { return m.formattedTruncated }

// TotalLines returns the number of scrollable body lines in the active mode.
func (m Model) TotalLines() int {
	if !m.hasEntry {
		return 0
	}
	if m.mode == ModeRaw {
		return len(m.rawLines)
	}
	return len(m.formattedLines)
}

// BodyHeight returns the number of visible body rows for the active mode.
func (m Model) BodyHeight() int {
	return m.activeLayout().BodyH
}

// BodyWidth returns the number of visible body columns for the active mode.
func (m Model) BodyWidth() int {
	return m.activeLayout().BodyW
}

// MaxRawWidth returns the widest sanitized raw line width in cells.
func (m Model) MaxRawWidth() int {
	return m.rawMaxWidth
}

func (m Model) activeLayout() overlays.DialogLayout {
	if m.mode == ModeRaw {
		return m.rawLayout
	}
	return m.formattedLayout
}
