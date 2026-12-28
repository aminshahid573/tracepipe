package ui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/ingest"
)

const (
	maxExprCharLimit = 512
	maxExprChipWidth = 28

	exprInputPrompt      = "f> "
	exprInputPlaceholder = `level:error service:auth status>=500 duration>500ms "msg"`
)

type exprEditSnapshot struct {
	expr   filter.Expression
	scroll scrollSnapshot
}

func newExprInput() textinput.Model {
	ti := textinput.New()
	ti.Prompt = exprInputPrompt
	ti.Placeholder = exprInputPlaceholder
	ti.CharLimit = maxExprCharLimit
	ti.SetVirtualCursor(false)
	return ti
}

// ExprOpen reports whether the structured filter expression bar is open for editing.
func (m Model) ExprOpen() bool { return m.exprOpen }

// ExprQuery returns the current expression input text while editing, or the
// active compiled expression string otherwise.
func (m Model) ExprQuery() string {
	if m.exprOpen {
		return m.exprInput.Value()
	}
	return m.filter.expr.Raw()
}

// ExprErr returns the sanitized expression parse error string, if any.
func (m Model) ExprErr() string { return m.exprErr }

// ActiveExpr returns the currently active compiled structured filter expression.
func (m Model) ActiveExpr() filter.Expression { return m.filter.expr }

func (m *Model) applyExprInputStyles() {
	m.exprInput.Prompt = exprInputPrompt
	if m.exprErr != "" {
		m.exprInput.SetStyles(m.theme.Search.InputError)
		return
	}
	m.exprInput.SetStyles(m.theme.Search.InputExpr)
}

func (m Model) exprChipLabel() string {
	return m.exprChipLabelCapped(maxExprChipWidth)
}

func (m Model) exprChipLabelCapped(maxW int) string {
	if !m.filter.expr.Active() {
		return ""
	}
	q := sanitizeInline(m.filter.expr.Raw())
	return "expr:" + truncateInlineWithIcons(q, maxW, m.theme.Icons)
}

func (m *Model) openExpr() tea.Cmd {
	snap := m.captureScroll()
	if !m.filterActive() {
		saved := snap
		m.preFilterScroll = &saved
	}
	m.exprCancel = &exprEditSnapshot{
		expr:   m.filter.expr,
		scroll: snap,
	}
	m.exprOpen = true
	m.exprErr = ""
	m.exprInput.SetValue(m.filter.expr.Raw())
	m.exprInput.CursorEnd()
	cmd := m.exprInput.Focus()
	m.applyExprInputStyles()
	m.resizeTable()
	m.syncFromStore()
	return cmd
}

func (m Model) updateExprKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.ForceQuit):
		return m.initiateQuit()

	case key.Matches(msg, m.keys.Back):
		cmd := m.cancelExprEdit()
		return m, cmd

	case key.Matches(msg, m.keys.Confirm):
		if m.exprErr != "" {
			// Keep expression bar open on invalid syntax so the user can fix it or press esc.
			return m, nil
		}
		m.exprOpen = false
		m.exprInput.Blur()
		m.exprCancel = nil
		if !m.filterActive() {
			m.preFilterScroll = nil
		}
		m.resizeTable()
		cmd := m.flushPendingFilterDebounce()
		m.syncFromStore()
		m.updateEmptyText()
		return m, cmd
	}

	return m.updateExprInput(msg)
}

func (m Model) updateExprInput(msg tea.Msg) (tea.Model, tea.Cmd) {
	prevVal := m.exprInput.Value()
	var inputCmd tea.Cmd
	m.exprInput, inputCmd = m.exprInput.Update(msg)
	newVal := m.exprInput.Value()

	var exprCmd tea.Cmd
	if newVal != prevVal {
		exprCmd = m.applyExprQuery(newVal, true)
		m.applyExprInputStyles()
	}

	if inputCmd != nil && exprCmd != nil {
		return m, tea.Batch(inputCmd, exprCmd)
	}
	if exprCmd != nil {
		return m, exprCmd
	}
	return m, inputCmd
}

func (m *Model) applyExprQuery(raw string, debounce bool) tea.Cmd {
	compiled, err := filter.ParseExpression(raw)
	if err != nil {
		// Invalid input shows an error and keeps the last valid filter active.
		m.exprErr = ingest.StripControl(err.Error())
		return nil
	}
	m.exprErr = ""
	if compiled.Equal(m.filter.expr) {
		return nil
	}
	m.filter.expr = compiled
	if m.traceActive() {
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	if !m.filterActive() {
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	if debounce {
		return m.scheduleFilterScan()
	}
	return m.startFilterScan()
}

func (m *Model) cancelExprEdit() tea.Cmd {
	m.exprOpen = false
	m.exprInput.Blur()
	m.exprErr = ""

	saved := m.exprCancel
	m.exprCancel = nil
	if saved == nil {
		m.resizeTable()
		cmd := m.flushPendingFilterDebounce()
		m.syncFromStore()
		return cmd
	}

	m.exprInput.SetValue(saved.expr.Raw())
	m.applyExprInputStyles()
	m.resizeTable()

	if saved.expr.Equal(m.filter.expr) {
		m.table.RestorePosition(saved.scroll.follow, saved.scroll.selectedSeq, saved.scroll.cursor, saved.scroll.offset)
		if !m.filterActive() {
			m.preFilterScroll = nil
		}
		cmd := m.flushPendingFilterDebounce()
		m.syncFromStore()
		m.updateEmptyText()
		return cmd
	}

	m.filter.expr = saved.expr
	m.table.RestorePosition(saved.scroll.follow, saved.scroll.selectedSeq, saved.scroll.cursor, saved.scroll.offset)
	if m.traceActive() {
		m.resetFilterCache()
		if !m.filterActive() {
			m.preFilterScroll = nil
		}
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	if !m.filterActive() {
		m.resetFilterCache()
		m.preFilterScroll = nil
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	return m.startFilterScan()
}

func (m Model) renderExprBar(width, marginX, exprY int) (string, *tea.Cursor) {
	if width <= 0 {
		return "", nil
	}
	ss := m.theme.Search
	editing := m.exprOpen
	barStyle := ss.Bar
	mutedBarStyle := ss.Muted
	errBarStyle := ss.Error
	modeStyle := ss.ModeExpr
	if !editing {
		barStyle = ss.LockedBar
		mutedBarStyle = ss.LockedMuted
		modeStyle = ss.LockedMode
	}

	insetW := 1
	if width < 12 {
		insetW = 0
	}
	innerW := width - 2*insetW
	if innerW < 0 {
		innerW = 0
	}

	modeText := "[EXPR]"
	shortModeText := "[EX]"

	var rightStr string
	rightW := 0

	if innerW >= 10 {
		badge := modeText
		if innerW < 22 {
			badge = shortModeText
		}
		badgeRendered := barStyle.Render(" ") + modeStyle.Render(badge)
		badgeW := lipgloss.Width(badgeRendered)

		var detailRendered string
		maxRight := innerW / 2
		if editing && m.exprErr != "" {
			if innerW >= 38 {
				maxRight = (innerW * 3) / 5
			}
			avail := maxRight - badgeW
			if avail >= 6 {
				errTxt := truncateInlineWithIcons(" err: "+sanitizeInline(m.exprErr), avail, m.theme.Icons)
				detailRendered = errBarStyle.Render(errTxt)
			}
		} else if m.filterActive() {
			avail := maxRight - badgeW
			if avail >= 4 {
				var countTxt string
				if m.filter.pending && !m.filter.hasCachedSeqs {
					countTxt = " filtering" + m.theme.Icons.Ellipsis
				} else {
					countTxt = fmt.Sprintf(" %d/%d", m.table.TotalRows(), m.visibleSourceCount())
				}
				if lipgloss.Width(countTxt) <= avail {
					detailRendered = mutedBarStyle.Render(countTxt)
				}
			}
		}

		candidate := badgeRendered + detailRendered
		if cw := lipgloss.Width(candidate); cw < innerW-4 {
			rightStr = candidate
			rightW = cw
		} else if badgeW < innerW-4 {
			rightStr = badgeRendered
			rightW = badgeW
		}
	}

	leftW := innerW - rightW
	if leftW < 0 {
		leftW = 0
	}

	var leftStr string
	var cursor *tea.Cursor

	if !editing {
		prompt := exprInputPrompt
		query := sanitizeInline(m.filter.expr.Raw())
		promptW := lipgloss.Width(prompt)
		if leftW <= promptW {
			leftStr = renderSingleLineWithIcons(prompt+query, leftW, ss.LockedPrompt, m.theme.Icons)
		} else {
			leftStr = ss.LockedPrompt.Render(prompt) + renderSingleLineWithIcons(query, leftW-promptW, barStyle, m.theme.Icons)
		}
	} else {
		ti := m.exprInput
		promptW := lipgloss.Width(ti.Prompt)
		if leftW <= promptW+1 {
			leftStr = renderSingleLineWithIcons(ti.Prompt+sanitizeInline(ti.Value()), leftW, barStyle, m.theme.Icons)
		} else {
			ti.SetWidth(leftW - promptW - 1)
			leftStr = ti.View()
			if gotW := lipgloss.Width(leftStr); gotW > leftW {
				leftStr = lipgloss.NewStyle().MaxWidth(leftW).Render(leftStr)
				gotW = lipgloss.Width(leftStr)
				if gotW < leftW {
					leftStr += barStyle.Render(strings.Repeat(" ", leftW-gotW))
				}
			} else if gotW < leftW {
				leftStr += barStyle.Render(strings.Repeat(" ", leftW-gotW))
			}
			if c := ti.Cursor(); c != nil {
				c.X += marginX + insetW
				c.Y += exprY
				if c.X >= marginX+insetW && c.X < marginX+insetW+leftW && c.Y >= 0 && c.Y < m.height {
					cursor = c
				}
			}
		}
	}

	insetStr := ""
	if insetW > 0 {
		insetStr = barStyle.Render(" ")
	}
	line := insetStr + leftStr + rightStr + insetStr
	if w := lipgloss.Width(line); w < width {
		line += barStyle.Render(strings.Repeat(" ", width-w))
	} else if w > width {
		line = lipgloss.NewStyle().MaxWidth(width).Render(line)
		if w2 := lipgloss.Width(line); w2 < width {
			line += barStyle.Render(strings.Repeat(" ", width-w2))
		}
	}
	return line, cursor
}
