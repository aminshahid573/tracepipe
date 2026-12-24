package table

// DefaultWheelLines is the default number of rows scrolled per mouse wheel notch.
const DefaultWheelLines = 3

// Follow-mode transitions for navigation actions:
//
//   - MoveUp, HalfPageUp, PageUp, ScrollUp, GotoTop: disable follow so the
//     viewport stays anchored on the selected entry while new logs arrive.
//   - MoveDown, HalfPageDown, PageDown, ScrollDown: keep follow disabled while
//     above the final row; re-enable follow when the cursor reaches the last
//     row (totalRows - 1).
//   - GotoBottom: jump to the last row and re-enable follow.
//   - ClickRow: select a visible row and disable follow so the clicked entry
//     stays anchored; clicks on the header, padding, or out-of-bounds are
//     no-ops that leave follow unchanged.

// MoveDown moves the cursor down by n rows, clamped to the last row.
// Reaching the last row re-enables follow mode; otherwise follow is disabled.
func (m *Model) MoveDown(n int) bool {
	if n <= 0 || m.totalRows <= 0 {
		return false
	}

	oldCursor, oldOffset, oldFollow := m.cursor, m.offset, m.follow

	m.cursor += n
	if m.cursor >= m.totalRows {
		m.cursor = m.totalRows - 1
	}

	bh := m.BodyHeight()
	if bh <= 0 {
		m.offset = m.cursor
	} else {
		if m.cursor >= m.offset+bh {
			m.offset = m.cursor - bh + 1
		}
		m.clampOffset(bh)
	}

	m.follow = m.cursor == m.totalRows-1
	m.syncSelectedSeq(oldCursor)

	return m.cursor != oldCursor || m.offset != oldOffset || m.follow != oldFollow
}

// MoveUp moves the cursor up by n rows, clamped to row 0, and disables follow.
func (m *Model) MoveUp(n int) bool {
	if n <= 0 || m.totalRows <= 0 {
		return false
	}

	oldCursor, oldOffset, oldFollow := m.cursor, m.offset, m.follow

	m.follow = false
	m.cursor -= n
	if m.cursor < 0 {
		m.cursor = 0
	}

	bh := m.BodyHeight()
	if bh <= 0 {
		m.offset = m.cursor
	} else {
		if m.cursor < m.offset {
			m.offset = m.cursor
		}
		m.clampOffset(bh)
	}

	m.syncSelectedSeq(oldCursor)

	return m.cursor != oldCursor || m.offset != oldOffset || m.follow != oldFollow
}

// HalfPageDown scrolls the viewport and cursor down by half the visible body
// height (at least 1 row). Re-enables follow when reaching the last row.
func (m *Model) HalfPageDown() bool {
	step := m.BodyHeight() / 2
	if step < 1 {
		step = 1
	}
	return m.scrollBy(step)
}

// HalfPageUp scrolls the viewport and cursor up by half the visible body
// height (at least 1 row) and disables follow.
func (m *Model) HalfPageUp() bool {
	step := m.BodyHeight() / 2
	if step < 1 {
		step = 1
	}
	return m.scrollBy(-step)
}

// PageDown scrolls the viewport and cursor down by one full visible body
// height (at least 1 row). Re-enables follow when reaching the last row.
func (m *Model) PageDown() bool {
	step := m.BodyHeight()
	if step < 1 {
		step = 1
	}
	return m.scrollBy(step)
}

// PageUp scrolls the viewport and cursor up by one full visible body height
// (at least 1 row) and disables follow.
func (m *Model) PageUp() bool {
	step := m.BodyHeight()
	if step < 1 {
		step = 1
	}
	return m.scrollBy(-step)
}

// ScrollDown scrolls the viewport and cursor down by lines rows (mouse wheel
// down). Re-enables follow when reaching the last row.
func (m *Model) ScrollDown(lines int) bool {
	if lines <= 0 {
		return false
	}
	return m.scrollBy(lines)
}

// ScrollUp scrolls the viewport and cursor up by lines rows (mouse wheel up)
// and disables follow.
func (m *Model) ScrollUp(lines int) bool {
	if lines <= 0 {
		return false
	}
	return m.scrollBy(-lines)
}

// GotoTop jumps to the first live row (index 0) and disables follow.
func (m *Model) GotoTop() bool {
	if m.totalRows <= 0 {
		return false
	}

	oldCursor, oldOffset, oldFollow := m.cursor, m.offset, m.follow

	m.follow = false
	m.cursor = 0
	m.offset = 0
	if m.windowStart == 0 && len(m.rows) > 0 {
		m.selectedSeq = m.rows[0].Seq
	} else {
		m.selectedSeq = 0
	}

	return m.cursor != oldCursor || m.offset != oldOffset || m.follow != oldFollow
}

// GotoBottom jumps to the last live row and re-enables follow.
func (m *Model) GotoBottom() bool {
	oldCursor, oldOffset, oldFollow := m.cursor, m.offset, m.follow

	m.follow = true
	if m.totalRows <= 0 {
		m.cursor = 0
		m.offset = 0
		m.selectedSeq = 0
		return m.follow != oldFollow
	}

	m.cursor = m.totalRows - 1
	bh := m.BodyHeight()
	if bh <= 0 {
		m.offset = m.cursor
	} else {
		m.offset = m.totalRows - bh
		if m.offset < 0 {
			m.offset = 0
		}
	}

	if idx := m.cursor - m.windowStart; idx >= 0 && idx < len(m.rows) {
		m.selectedSeq = m.rows[idx].Seq
	} else {
		m.selectedSeq = 0
	}

	return m.cursor != oldCursor || m.offset != oldOffset || m.follow != oldFollow
}

// ClickRow selects the visible body row at table-relative line relY, where
// relY == 0 is the column header and relY >= 1 maps to visible body row
// relY - 1. Clicks on the header, blank padding below a short list, or
// out-of-bounds lines are ignored and return false. Valid clicks disable
// follow so the clicked row remains anchored.
func (m *Model) ClickRow(relY int) bool {
	bodyRow := relY - 1
	if bodyRow < 0 || bodyRow >= m.BodyHeight() || bodyRow >= len(m.rows) {
		return false
	}
	idx := m.windowStart + bodyRow
	if idx < 0 || idx >= m.totalRows {
		return false
	}

	oldCursor, oldFollow := m.cursor, m.follow
	m.cursor = idx
	m.follow = false
	m.selectedSeq = m.rows[bodyRow].Seq
	return m.cursor != oldCursor || m.follow != oldFollow
}

// JumpTo selects logical row idx (with sequence ID seq) and disables follow
// mode so the jumped-to entry remains anchored while new logs arrive. If idx
// is already visible in the current viewport, the scroll offset stays put;
// otherwise the viewport centers vertically on idx.
func (m *Model) JumpTo(idx int, seq uint64) bool {
	if m.totalRows <= 0 {
		return false
	}
	oldCursor, oldOffset, oldFollow, oldSeq := m.cursor, m.offset, m.follow, m.selectedSeq
	if idx < 0 {
		idx = 0
	}
	if idx >= m.totalRows {
		idx = m.totalRows - 1
	}

	m.follow = false
	m.cursor = idx
	m.selectedSeq = seq

	bh := m.BodyHeight()
	if bh <= 0 {
		m.offset = m.cursor
	} else if m.cursor < m.offset || m.cursor >= m.offset+bh {
		m.offset = m.cursor - bh/2
		m.clampOffset(bh)
	} else {
		m.clampOffset(bh)
	}

	return m.cursor != oldCursor || m.offset != oldOffset || m.follow != oldFollow || m.selectedSeq != oldSeq
}

func (m *Model) scrollBy(delta int) bool {
	if delta == 0 || m.totalRows <= 0 {
		return false
	}

	oldCursor, oldOffset, oldFollow := m.cursor, m.offset, m.follow

	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= m.totalRows {
		m.cursor = m.totalRows - 1
	}

	bh := m.BodyHeight()
	if bh <= 0 {
		m.offset = m.cursor
	} else {
		m.offset += delta
		m.clampOffset(bh)
		if m.cursor < m.offset {
			m.offset = m.cursor
		}
		if m.cursor >= m.offset+bh {
			m.offset = m.cursor - bh + 1
		}
		m.clampOffset(bh)
	}

	if delta < 0 {
		m.follow = false
	} else {
		m.follow = m.cursor == m.totalRows-1
	}

	m.syncSelectedSeq(oldCursor)

	return m.cursor != oldCursor || m.offset != oldOffset || m.follow != oldFollow
}

func (m *Model) clampOffset(bh int) {
	maxOffset := m.totalRows - bh
	if maxOffset < 0 {
		maxOffset = 0
	}
	if m.offset < 0 {
		m.offset = 0
	}
	if m.offset > maxOffset {
		m.offset = maxOffset
	}
}

func (m *Model) syncSelectedSeq(oldCursor int) {
	if m.totalRows <= 0 {
		m.selectedSeq = 0
		return
	}
	if idx := m.cursor - m.windowStart; idx >= 0 && idx < len(m.rows) {
		m.selectedSeq = m.rows[idx].Seq
		return
	}
	if !m.contiguous {
		// In opt-in non-contiguous (filtered) mode, Seq numbers have gaps and
		// cannot be inferred from cursor deltas. Clear selectedSeq so the next
		// ApplyFilteredSnapshot uses m.cursor and populates the exact Seq.
		m.selectedSeq = 0
		return
	}
	if m.selectedSeq == 0 {
		return
	}
	delta := m.cursor - oldCursor
	if delta > 0 {
		m.selectedSeq += uint64(delta)
	} else if delta < 0 {
		back := uint64(-delta)
		if back >= m.selectedSeq {
			m.selectedSeq = 0
		} else {
			m.selectedSeq -= back
		}
	}
}
