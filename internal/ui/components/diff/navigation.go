package diff

import "github.com/aminshahid573/tracepipe/internal/ui/overlays"

// DefaultWheelLines is the number of rows scrolled per mouse wheel notch.
const DefaultWheelLines = overlays.DefaultWheelLines

// MoveDown moves the selected row cursor down by n rows.
func (m *Model) MoveDown(n int) bool {
	if n <= 0 || len(m.rows) == 0 {
		return false
	}
	oldCursor, oldOffset := m.cursor, m.offset
	m.cursor += n
	if m.cursor >= len(m.rows) {
		m.cursor = len(m.rows) - 1
	}
	m.clampViewport()
	m.syncSelectedSeqs()
	return m.cursor != oldCursor || m.offset != oldOffset
}

// MoveUp moves the selected row cursor up by n rows.
func (m *Model) MoveUp(n int) bool {
	if n <= 0 || len(m.rows) == 0 {
		return false
	}
	oldCursor, oldOffset := m.cursor, m.offset
	m.cursor -= n
	if m.cursor < 0 {
		m.cursor = 0
	}
	m.clampViewport()
	m.syncSelectedSeqs()
	return m.cursor != oldCursor || m.offset != oldOffset
}

// HalfPageDown scrolls cursor and viewport down by half a body page (at least 1).
func (m *Model) HalfPageDown() bool {
	step := m.BodyHeight() / 2
	if step < 1 {
		step = 1
	}
	return m.scrollBy(step)
}

// HalfPageUp scrolls cursor and viewport up by half a body page (at least 1).
func (m *Model) HalfPageUp() bool {
	step := m.BodyHeight() / 2
	if step < 1 {
		step = 1
	}
	return m.scrollBy(-step)
}

// PageDown scrolls cursor and viewport down by one full body page (at least 1).
func (m *Model) PageDown() bool {
	step := m.BodyHeight()
	if step < 1 {
		step = 1
	}
	return m.scrollBy(step)
}

// PageUp scrolls cursor and viewport up by one full body page (at least 1).
func (m *Model) PageUp() bool {
	step := m.BodyHeight()
	if step < 1 {
		step = 1
	}
	return m.scrollBy(-step)
}

// ScrollDown scrolls cursor and viewport down by lines rows (mouse wheel down).
func (m *Model) ScrollDown(lines int) bool {
	if lines <= 0 {
		return false
	}
	return m.scrollBy(lines)
}

// ScrollUp scrolls cursor and viewport up by lines rows (mouse wheel up).
func (m *Model) ScrollUp(lines int) bool {
	if lines <= 0 {
		return false
	}
	return m.scrollBy(-lines)
}

// GotoTop moves selection to the first diff row.
func (m *Model) GotoTop() bool {
	if len(m.rows) == 0 {
		return false
	}
	oldCursor, oldOffset := m.cursor, m.offset
	m.cursor = 0
	m.offset = 0
	m.syncSelectedSeqs()
	return m.cursor != oldCursor || m.offset != oldOffset
}

// GotoBottom moves selection to the last diff row.
func (m *Model) GotoBottom() bool {
	if len(m.rows) == 0 {
		return false
	}
	oldCursor, oldOffset := m.cursor, m.offset
	m.cursor = len(m.rows) - 1
	bh := m.BodyHeight()
	if bh <= 0 {
		m.offset = m.cursor
	} else {
		m.offset = len(m.rows) - bh
		if m.offset < 0 {
			m.offset = 0
		}
	}
	m.syncSelectedSeqs()
	return m.cursor != oldCursor || m.offset != oldOffset
}

// ClickRow selects the visible diff row at component-relative line relY.
func (m *Model) ClickRow(relY int) bool {
	if len(m.rows) == 0 || m.height <= 0 || m.width <= 0 {
		return false
	}
	lay := m.computeLayout()
	if lay.bodyH <= 0 {
		return false
	}
	if relY < lay.bodyStartY || relY >= lay.bodyStartY+lay.bodyH {
		return false
	}
	rowIdx := m.offset + (relY - lay.bodyStartY)
	if rowIdx < 0 || rowIdx >= len(m.rows) {
		return false
	}
	oldCursor := m.cursor
	m.cursor = rowIdx
	m.syncSelectedSeqs()
	return m.cursor != oldCursor
}

// JumpError moves selection to the next (forward == true) or previous
// (forward == false) diff row where either side has an error, wrapping around.
func (m *Model) JumpError(forward bool) (moved bool, wrapped bool, found bool) {
	n := len(m.rows)
	if n == 0 {
		return false, false, false
	}
	cur := m.cursor
	if cur < 0 {
		cur = 0
	}
	if cur >= n {
		cur = n - 1
	}

	target := -1
	if forward {
		for i := cur + 1; i < n; i++ {
			if m.rows[i].row.HasError() {
				target = i
				break
			}
		}
		if target < 0 {
			for i := 0; i < cur; i++ {
				if m.rows[i].row.HasError() {
					target = i
					wrapped = true
					break
				}
			}
		}
	} else {
		for i := cur - 1; i >= 0; i-- {
			if m.rows[i].row.HasError() {
				target = i
				break
			}
		}
		if target < 0 {
			for i := n - 1; i > cur; i-- {
				if m.rows[i].row.HasError() {
					target = i
					wrapped = true
					break
				}
			}
		}
	}

	if target < 0 {
		if m.rows[cur].row.HasError() {
			return false, false, true
		}
		return false, false, false
	}

	m.cursor = target
	bh := m.BodyHeight()
	if bh <= 0 {
		m.offset = m.cursor
	} else if m.cursor < m.offset || m.cursor >= m.offset+bh {
		m.offset = m.cursor - bh/2
		m.clampViewport()
	} else {
		m.clampViewport()
	}
	m.syncSelectedSeqs()
	return true, wrapped, true
}

func (m *Model) scrollBy(delta int) bool {
	if delta == 0 || len(m.rows) == 0 {
		return false
	}
	oldCursor, oldOffset := m.cursor, m.offset
	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(m.rows) {
		m.cursor = len(m.rows) - 1
	}
	bh := m.BodyHeight()
	if bh <= 0 {
		m.offset = m.cursor
	} else {
		m.offset += delta
		m.clampViewport()
	}
	m.syncSelectedSeqs()
	return m.cursor != oldCursor || m.offset != oldOffset
}

func (m *Model) clampViewport() {
	n := len(m.rows)
	if n == 0 {
		m.cursor = 0
		m.offset = 0
		return
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= n {
		m.cursor = n - 1
	}
	bh := m.BodyHeight()
	if bh <= 0 {
		m.offset = m.cursor
		return
	}
	maxOff := n - bh
	if maxOff < 0 {
		maxOff = 0
	}
	if m.offset < 0 {
		m.offset = 0
	}
	if m.offset > maxOff {
		m.offset = maxOff
	}
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+bh {
		m.offset = m.cursor - bh + 1
	}
	if m.offset < 0 {
		m.offset = 0
	}
	if m.offset > maxOff {
		m.offset = maxOff
	}
}

func (m *Model) syncSelectedSeqs() {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		m.selectedA = 0
		m.selectedB = 0
		return
	}
	r := m.rows[m.cursor].row
	if r.SpanA != nil {
		m.selectedA = r.SpanA.Entry.Seq
	} else {
		m.selectedA = 0
	}
	if r.SpanB != nil {
		m.selectedB = r.SpanB.Entry.Seq
	} else {
		m.selectedB = 0
	}
}
