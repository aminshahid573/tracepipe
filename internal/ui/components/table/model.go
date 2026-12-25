package table

import (
	"strings"
	"time"

	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

// Model is a virtualized log table component.
//
// It caches only the currently visible viewport slice (at most BodyHeight()
// rows) plus the timestamp of the immediately preceding row (for DELTA on the
// top visible line). View() is pure and deterministic, performing no store
// access or I/O.
type Model struct {
	width        int
	height       int
	totalRows    int
	offset       int
	cursor       int
	follow       bool
	contiguous   bool
	selectedSeq  uint64
	anchorSeq    uint64
	markTraceA   string
	markTraceB   string
	windowStart  int
	rows         []store.StoredEntry
	hasPrevTime  bool
	prevTime     time.Time
	isDark       bool
	ascii        bool
	icons        theme.Icons
	styles       *Styles
	emptyText    string
	loc          *time.Location
	pinnedFields []string
}

// New creates a virtualized table model in follow mode with default styles.
func New(isDark bool) Model {
	return NewWithTheme(theme.Default(isDark))
}

// NewWithTheme creates a virtualized table model using the provided theme.
func NewWithTheme(t theme.Theme) Model {
	st := StylesFromTheme(t)
	return Model{
		follow:     true,
		contiguous: true,
		isDark:     t.IsDark(),
		ascii:      t.IsASCII(),
		icons:      t.Icons,
		styles:     &st,
		emptyText:  "Waiting for log entries...",
		loc:        time.Local,
	}
}

// SetSize updates the table's total width and height (1 header line + body rows).
func (m *Model) SetSize(width, height int) {
	if width < 0 {
		width = 0
	}
	if height < 0 {
		height = 0
	}
	m.width = width
	m.height = height
	m.clampViewport()
}

// SetDark updates the table's default light/dark styles.
func (m *Model) SetDark(isDark bool) {
	if m.isDark == isDark {
		return
	}
	m.SetTheme(theme.Default(isDark).WithASCII(m.ascii))
}

// SetTheme updates the table's cached styles from t.
func (m *Model) SetTheme(t theme.Theme) {
	m.isDark = t.IsDark()
	m.ascii = t.IsASCII()
	m.icons = t.Icons
	st := StylesFromTheme(t)
	m.styles = &st
}

// SetEmptyText sets the message displayed when TotalRows() == 0.
func (m *Model) SetEmptyText(text string) {
	m.emptyText = text
}

// SetLocation sets the time zone used for rendering TIME cells. Passing nil
// falls back to time.Local.
func (m *Model) SetLocation(loc *time.Location) {
	if loc == nil {
		loc = time.Local
	}
	m.loc = loc
}

// SetFollow enables or disables tail-following behavior.
func (m *Model) SetFollow(follow bool) {
	m.follow = follow
	m.clampViewport()
}

// SetAnchorSeq sets an optional anchor sequence ID highlighted in the 2-cell
// marker column ("* " when unselected, ">*" when selected). Pass 0 to clear.
func (m *Model) SetAnchorSeq(seq uint64) {
	m.anchorSeq = seq
}

// AnchorSeq returns the currently highlighted anchor sequence ID, or 0 if none.
func (m Model) AnchorSeq() uint64 { return m.anchorSeq }

// SetMarkedTraces sets up to two marked trace correlation IDs displayed in
// cell 1 of the 2-cell marker column (" A"/">A" and " B"/">B") on non-anchor
// rows so marked traces remain visible without relying on color alone.
func (m *Model) SetMarkedTraces(a, b string) {
	m.markTraceA = a
	m.markTraceB = b
}

// MarkedTraces returns the currently marked trace correlation IDs (A, B).
func (m Model) MarkedTraces() (string, string) {
	return m.markTraceA, m.markTraceB
}

// SetPinnedFields sets the ordered list of JSON field paths displayed as extra
// columns immediately before MESSAGE. Keys are sanitized of control sequences,
// trimmed, and deduplicated while preserving exact case and order.
func (m *Model) SetPinnedFields(fields []string) {
	if len(fields) == 0 {
		m.pinnedFields = nil
		return
	}
	seen := make(map[string]struct{}, len(fields))
	cleaned := make([]string, 0, len(fields))
	for _, f := range fields {
		key := strings.TrimSpace(sanitizeSingleLine(f))
		if key == "" {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		cleaned = append(cleaned, key)
	}
	if len(cleaned) == 0 {
		m.pinnedFields = nil
		return
	}
	m.pinnedFields = cleaned
}

// PinnedFields returns a defensive copy of the active pinned field paths in
// display order, or nil when no fields are pinned.
func (m Model) PinnedFields() []string {
	if len(m.pinnedFields) == 0 {
		return nil
	}
	out := make([]string, len(m.pinnedFields))
	copy(out, m.pinnedFields)
	return out
}

// FetchBounds computes the logical range [fetchStart, end) to read from a
// backing sequence of length totalRows starting at oldestSeq, along with the
// first visible row index windowStart.
//
// When windowStart > 0, fetchStart is windowStart-1 so the caller fetches one
// preceding entry to compute the DELTA for the top visible row without extra
// lookups. FetchBounds does not mutate m and is safe to invoke inside
// Store.SnapshotWindow's read-lock callback.
func (m Model) FetchBounds(totalRows int, oldestSeq uint64) (fetchStart, windowStart, end int) {
	_, windowStart, end = m.resolveViewport(totalRows, oldestSeq)
	if windowStart >= end {
		return 0, windowStart, windowStart
	}
	fetchStart = windowStart
	if windowStart > 0 {
		fetchStart = windowStart - 1
	}
	return fetchStart, windowStart, end
}

// ApplySnapshot updates the table's cached viewport from entries fetched for
// [fetchStart, end) corresponding to FetchBounds(totalRows, oldestSeq).
func (m *Model) ApplySnapshot(
	totalRows int,
	oldestSeq uint64,
	fetchStart int,
	windowStart int,
	fetched []store.StoredEntry,
) {
	m.contiguous = true
	cursor, offset, end := m.resolveViewport(totalRows, oldestSeq)
	m.totalRows = totalRows
	m.cursor = cursor
	m.offset = offset
	m.windowStart = windowStart
	m.hasPrevTime = false
	m.prevTime = time.Time{}
	m.rows = nil

	if totalRows <= 0 {
		m.selectedSeq = 0
		return
	}

	if windowStart < end && len(fetched) > 0 {
		visible := fetched
		if fetchStart < windowStart {
			prev := fetched[0]
			if prev.Entry.HasTime {
				m.hasPrevTime = true
				m.prevTime = prev.Entry.Time
			}
			visible = fetched[1:]
		}
		maxVisible := end - windowStart
		if len(visible) > maxVisible {
			visible = visible[:maxVisible]
		}
		if len(visible) > 0 {
			m.rows = visible
		}
	}

	if idx := m.cursor - m.windowStart; idx >= 0 && idx < len(m.rows) {
		m.selectedSeq = m.rows[idx].Seq
	} else if oldestSeq != 0 {
		m.selectedSeq = oldestSeq + uint64(m.cursor)
	}
}

// FetchFilteredBounds computes the logical range [fetchStart, end) to read from
// a non-contiguous filtered sequence of length totalRows, along with the first
// visible row index windowStart.
//
// When follow is false and anchorIdx >= 0, anchorIdx specifies the resolved
// logical index of the previously selected entry in the filtered slice so the
// selection remains anchored at its relative visual row across appends and
// evictions. When anchorIdx < 0, the current cursor and offset are preserved
// (clamped to [0, totalRows)). FetchFilteredBounds does not mutate m and is
// safe to invoke inside Store.SnapshotSeqs's read-lock callback.
func (m Model) FetchFilteredBounds(totalRows int, anchorIdx int) (fetchStart, windowStart, end int) {
	_, windowStart, end = m.resolveFilteredViewport(totalRows, anchorIdx)
	if windowStart >= end {
		return 0, windowStart, windowStart
	}
	fetchStart = windowStart
	if windowStart > 0 {
		fetchStart = windowStart - 1
	}
	return fetchStart, windowStart, end
}

// ApplyFilteredSnapshot opts into non-contiguous (filtered) row mode and
// updates the table's cached viewport from entries fetched for
// [fetchStart, end) corresponding to FetchFilteredBounds(totalRows, anchorIdx).
// Calling ApplySnapshot or SetWindow returns the table to the default
// contiguous path.
func (m *Model) ApplyFilteredSnapshot(
	totalRows int,
	anchorIdx int,
	fetchStart int,
	windowStart int,
	fetched []store.StoredEntry,
) {
	m.contiguous = false
	cursor, offset, end := m.resolveFilteredViewport(totalRows, anchorIdx)
	m.totalRows = totalRows
	m.cursor = cursor
	m.offset = offset
	m.windowStart = windowStart
	m.hasPrevTime = false
	m.prevTime = time.Time{}
	m.rows = nil

	if totalRows <= 0 {
		m.selectedSeq = 0
		return
	}

	if windowStart < end && len(fetched) > 0 {
		visible := fetched
		if fetchStart < windowStart {
			prev := fetched[0]
			if prev.Entry.HasTime {
				m.hasPrevTime = true
				m.prevTime = prev.Entry.Time
			}
			visible = fetched[1:]
		}
		maxVisible := end - windowStart
		if len(visible) > maxVisible {
			visible = visible[:maxVisible]
		}
		if len(visible) > 0 {
			m.rows = visible
		}
	}

	if idx := m.cursor - m.windowStart; idx >= 0 && idx < len(m.rows) {
		m.selectedSeq = m.rows[idx].Seq
	} else {
		m.selectedSeq = 0
	}
}

// RestorePosition restores a previously saved follow flag, selected sequence,
// cursor, and viewport offset (for example, when pressing esc to leave a
// filtered view). Callers should follow with a snapshot sync so bounds and
// materialized rows match the active dataset.
func (m *Model) RestorePosition(follow bool, selectedSeq uint64, cursor, offset int) {
	m.follow = follow
	m.selectedSeq = selectedSeq
	m.cursor = cursor
	m.offset = offset
}

// SetWindow sets the cached visible window directly for standalone callers and
// tests (where prevTime/hasPrevTime provide the timestamp of row windowStart-1).
func (m *Model) SetWindow(
	totalRows int,
	oldestSeq uint64,
	windowStart int,
	rows []store.StoredEntry,
	prevTime time.Time,
	hasPrevTime bool,
) {
	m.contiguous = true
	cursor, offset, end := m.resolveViewport(totalRows, oldestSeq)
	m.totalRows = totalRows
	m.cursor = cursor
	m.offset = offset
	m.windowStart = windowStart
	m.hasPrevTime = hasPrevTime
	m.prevTime = prevTime
	m.rows = nil

	if totalRows <= 0 {
		m.selectedSeq = 0
		return
	}

	if windowStart < end && len(rows) > 0 {
		maxVisible := end - windowStart
		if len(rows) > maxVisible {
			rows = rows[:maxVisible]
		}
		copied := make([]store.StoredEntry, len(rows))
		copy(copied, rows)
		m.rows = copied
	}

	if idx := m.cursor - m.windowStart; idx >= 0 && idx < len(m.rows) {
		m.selectedSeq = m.rows[idx].Seq
	} else if oldestSeq != 0 {
		m.selectedSeq = oldestSeq + uint64(m.cursor)
	}
}

func (m Model) resolveViewport(totalRows int, oldestSeq uint64) (cursor, offset, end int) {
	if totalRows <= 0 {
		return 0, 0, 0
	}

	bh := m.BodyHeight()
	if m.follow {
		cursor = totalRows - 1
		if bh <= 0 {
			return cursor, cursor, cursor
		}
		offset = totalRows - bh
		if offset < 0 {
			offset = 0
		}
		end = offset + bh
		if end > totalRows {
			end = totalRows
		}
		return cursor, offset, end
	}

	cursor = m.cursor
	offset = m.offset
	if m.selectedSeq != 0 && oldestSeq != 0 {
		if m.selectedSeq < oldestSeq {
			// Selected row was evicted from the ring buffer; clamp to oldest live entry.
			cursor = 0
			offset = 0
		} else {
			newCursor := int(m.selectedSeq - oldestSeq)
			if newCursor >= totalRows {
				newCursor = totalRows - 1
			}
			rel := m.cursor - m.offset
			cursor = newCursor
			offset = cursor - rel
		}
	}

	if cursor < 0 {
		cursor = 0
	}
	if cursor >= totalRows {
		cursor = totalRows - 1
	}

	if bh <= 0 {
		return cursor, cursor, cursor
	}

	maxOffset := totalRows - bh
	if maxOffset < 0 {
		maxOffset = 0
	}
	if offset < 0 {
		offset = 0
	}
	if offset > maxOffset {
		offset = maxOffset
	}
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+bh {
		offset = cursor - bh + 1
	}

	end = offset + bh
	if end > totalRows {
		end = totalRows
	}
	return cursor, offset, end
}

func (m Model) resolveFilteredViewport(totalRows int, anchorIdx int) (cursor, offset, end int) {
	if totalRows <= 0 {
		return 0, 0, 0
	}

	bh := m.BodyHeight()
	if m.follow {
		cursor = totalRows - 1
		if bh <= 0 {
			return cursor, cursor, cursor
		}
		offset = totalRows - bh
		if offset < 0 {
			offset = 0
		}
		end = offset + bh
		if end > totalRows {
			end = totalRows
		}
		return cursor, offset, end
	}

	cursor = m.cursor
	offset = m.offset
	if anchorIdx >= 0 {
		rel := m.cursor - m.offset
		cursor = anchorIdx
		if cursor >= totalRows {
			cursor = totalRows - 1
		}
		offset = cursor - rel
	}

	if cursor < 0 {
		cursor = 0
	}
	if cursor >= totalRows {
		cursor = totalRows - 1
	}

	if bh <= 0 {
		return cursor, cursor, cursor
	}

	maxOffset := totalRows - bh
	if maxOffset < 0 {
		maxOffset = 0
	}
	if offset < 0 {
		offset = 0
	}
	if offset > maxOffset {
		offset = maxOffset
	}
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+bh {
		offset = cursor - bh + 1
	}

	end = offset + bh
	if end > totalRows {
		end = totalRows
	}
	return cursor, offset, end
}

func (m *Model) clampViewport() {
	if m.totalRows <= 0 {
		m.cursor = 0
		m.offset = 0
		return
	}
	cursor, offset, _ := m.resolveViewport(m.totalRows, 0)
	m.cursor = cursor
	m.offset = offset
}

// Width returns the table width in terminal cells.
func (m Model) Width() int { return m.width }

// Height returns the total table height in terminal lines (including header).
func (m Model) Height() int { return m.height }

// BodyHeight returns the number of visible data rows (Height() - 1, >= 0).
func (m Model) BodyHeight() int {
	if m.height <= 1 {
		return 0
	}
	return m.height - 1
}

// TotalRows returns the total logical row count in the backing dataset.
func (m Model) TotalRows() int { return m.totalRows }

// Offset returns the 0-based logical index of the top visible row.
func (m Model) Offset() int { return m.offset }

// Cursor returns the 0-based logical index of the selected row.
func (m Model) Cursor() int { return m.cursor }

// Follow reports whether tail-following is active.
func (m Model) Follow() bool { return m.follow }

// SelectedSeq returns the sequence ID of the currently selected row, or 0 if none.
func (m Model) SelectedSeq() uint64 { return m.selectedSeq }

// VisibleCount returns the number of currently materialized visible rows.
func (m Model) VisibleCount() int { return len(m.rows) }

// SelectedEntry returns the currently selected StoredEntry if materialized.
func (m Model) SelectedEntry() (store.StoredEntry, bool) {
	idx := m.cursor - m.windowStart
	if idx < 0 || idx >= len(m.rows) {
		return store.StoredEntry{}, false
	}
	return m.rows[idx], true
}
