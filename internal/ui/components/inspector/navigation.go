package inspector

// SetMode switches between ModeFormatted and ModeRaw, resetting scroll offsets
// when the mode actually changes.
func (m *Model) SetMode(mode Mode) bool {
	if m.mode == mode {
		return false
	}
	m.mode = mode
	m.offset = 0
	m.hOffset = 0
	m.clampOffsets()
	return true
}

// ToggleMode alternates between ModeFormatted and ModeRaw.
func (m *Model) ToggleMode() {
	if m.mode == ModeRaw {
		m.SetMode(ModeFormatted)
	} else {
		m.SetMode(ModeRaw)
	}
}

// ResetScroll resets vertical and horizontal scroll offsets to zero.
func (m *Model) ResetScroll() {
	m.offset = 0
	m.hOffset = 0
}

// ScrollUp scrolls vertically upward by n lines and reports whether offset changed.
func (m *Model) ScrollUp(n int) bool {
	if n <= 0 || m.offset <= 0 {
		return false
	}
	prev := m.offset
	m.offset -= n
	if m.offset < 0 {
		m.offset = 0
	}
	return m.offset != prev
}

// ScrollDown scrolls vertically downward by n lines and reports whether offset changed.
func (m *Model) ScrollDown(n int) bool {
	if n <= 0 {
		return false
	}
	maxOff := m.maxOffset()
	if m.offset >= maxOff {
		return false
	}
	prev := m.offset
	m.offset += n
	if m.offset > maxOff {
		m.offset = maxOff
	}
	return m.offset != prev
}

// HalfPageUp scrolls up by half of the visible body height (at least 1).
func (m *Model) HalfPageUp() bool {
	step := m.BodyHeight() / 2
	if step < 1 {
		step = 1
	}
	return m.ScrollUp(step)
}

// HalfPageDown scrolls down by half of the visible body height (at least 1).
func (m *Model) HalfPageDown() bool {
	step := m.BodyHeight() / 2
	if step < 1 {
		step = 1
	}
	return m.ScrollDown(step)
}

// PageUp scrolls up by one full body page (at least 1).
func (m *Model) PageUp() bool {
	step := m.BodyHeight()
	if step < 1 {
		step = 1
	}
	return m.ScrollUp(step)
}

// PageDown scrolls down by one full body page (at least 1).
func (m *Model) PageDown() bool {
	step := m.BodyHeight()
	if step < 1 {
		step = 1
	}
	return m.ScrollDown(step)
}

// GotoTop jumps to the top body line.
func (m *Model) GotoTop() bool {
	if m.offset == 0 {
		return false
	}
	m.offset = 0
	return true
}

// GotoBottom jumps to the bottom body line.
func (m *Model) GotoBottom() bool {
	maxOff := m.maxOffset()
	if m.offset == maxOff {
		return false
	}
	m.offset = maxOff
	return true
}

// ScrollLeft scrolls horizontally left by n cells in ModeRaw.
func (m *Model) ScrollLeft(n int) bool {
	if m.mode != ModeRaw || n <= 0 || m.hOffset <= 0 {
		return false
	}
	prev := m.hOffset
	m.hOffset -= n
	if m.hOffset < 0 {
		m.hOffset = 0
	}
	return m.hOffset != prev
}

// ScrollRight scrolls horizontally right by n cells in ModeRaw.
func (m *Model) ScrollRight(n int) bool {
	if m.mode != ModeRaw || n <= 0 {
		return false
	}
	maxH := m.maxHorizOffset()
	if m.hOffset >= maxH {
		return false
	}
	prev := m.hOffset
	m.hOffset += n
	if m.hOffset > maxH {
		m.hOffset = maxH
	}
	return m.hOffset != prev
}

// ScrollLineStart jumps to column 0 in ModeRaw.
func (m *Model) ScrollLineStart() bool {
	if m.mode != ModeRaw || m.hOffset == 0 {
		return false
	}
	m.hOffset = 0
	return true
}

// ScrollLineEnd jumps to the rightmost horizontal offset in ModeRaw.
func (m *Model) ScrollLineEnd() bool {
	if m.mode != ModeRaw {
		return false
	}
	maxH := m.maxHorizOffset()
	if m.hOffset == maxH {
		return false
	}
	m.hOffset = maxH
	return true
}

func (m Model) maxOffset() int {
	lay := m.activeLayout()
	total := m.TotalLines()
	if total <= lay.BodyH || lay.BodyH <= 0 {
		return 0
	}
	return total - lay.BodyH
}

func (m Model) maxHorizOffset() int {
	if m.mode != ModeRaw {
		return 0
	}
	bodyW := m.rawLayout.BodyW
	if bodyW <= 0 || m.rawMaxWidth <= bodyW {
		return 0
	}
	return m.rawMaxWidth - bodyW
}

func (m *Model) clampOffsets() {
	maxOff := m.maxOffset()
	if m.offset > maxOff {
		m.offset = maxOff
	}
	if m.offset < 0 {
		m.offset = 0
	}

	maxH := m.maxHorizOffset()
	if m.hOffset > maxH {
		m.hOffset = maxH
	}
	if m.hOffset < 0 {
		m.hOffset = 0
	}
}
