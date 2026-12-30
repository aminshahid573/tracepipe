package ui

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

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
	expr    filter.Expression
	settled filter.Expression
	scroll  scrollSnapshot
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
		expr:    m.filter.expr,
		settled: m.filter.expr,
		scroll:  snap,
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
		commitCmd := m.applyExpr(m.exprInput.Value(), false, false)
		if m.exprErr != "" {
			m.applyExprInputStyles()
			return m, nil
		}
		m.exprOpen = false
		m.exprInput.Blur()
		m.exprCancel = nil
		if !m.filterActive() {
			m.preFilterScroll = nil
		}
		m.resizeTable()
		flushCmd := m.flushPendingFilterDebounce()
		m.syncFromStore()
		m.updateEmptyText()
		return m, batchCmds(commitCmd, flushCmd)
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
		exprCmd = m.applyExpr(newVal, true, true)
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
	return m.applyExpr(raw, debounce, false)
}

func (m *Model) applyExpr(raw string, debounce, liveDraft bool) tea.Cmd {
	compiled, err := filter.ParseExpression(raw)
	if err != nil {
		// Invalid input shows an inline hint/error and keeps the last settled
		// filter active without letting an unfinished draft scan land.
		m.exprErr = formatExprErr(raw, err)
		if liveDraft {
			return m.cancelPendingExprDraft()
		}
		return nil
	}
	m.exprErr = ""
	if liveDraft && endsWithBareWord(raw) {
		// Defer live application when the draft ends in an unquoted bare word
		// (e.g. "level", "service", "status ") so typing a field:value or
		// comparison predicate never overwrites the active filter with an
		// accidental free-text scan. Pressing Enter still commits bare words.
		return m.cancelPendingExprDraft()
	}
	if compiled.Equal(m.filter.expr) {
		return nil
	}
	m.filter.expr = compiled
	if m.traceActive() {
		if m.exprOpen && m.exprCancel != nil {
			m.exprCancel.settled = compiled
		}
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	if !m.filterActive() {
		if m.exprOpen && m.exprCancel != nil {
			m.exprCancel.settled = compiled
		}
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	var cmd tea.Cmd
	if debounce {
		cmd = m.scheduleFilterScan()
	} else {
		cmd = m.startFilterScan()
	}
	if !m.filter.pending && m.exprOpen && m.exprCancel != nil {
		m.exprCancel.settled = compiled
	}
	return cmd
}

func (m *Model) cancelPendingExprDraft() tea.Cmd {
	if !m.filter.debouncePending && !m.filter.pending {
		return nil
	}
	var target filter.Expression
	if m.exprCancel != nil {
		target = m.exprCancel.settled
	}
	if m.filter.expr.Equal(target) {
		return nil
	}
	m.filter.expr = target
	if m.traceActive() || !m.filterActive() {
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	if m.filter.hasCachedSeqs {
		// Cached seqs for the settled filter were preserved untouched while the
		// aborted draft was debouncing/scanning; invalidate stale generations.
		m.filter.gen++
		m.filter.debouncePending = false
		m.filter.pending = false
		m.syncFromStore()
		m.updateEmptyText()
		return nil
	}
	return m.startFilterScan()
}

func formatExprErr(raw string, err error) string {
	msg := ingest.StripControl(err.Error())
	if strings.HasPrefix(msg, "missing value after ") {
		if field, ok := trailingMissingValueField(raw); ok && isCanonicalLevelField(field) {
			return "value: debug, info, warn, error"
		}
	}
	return msg
}

func isCanonicalLevelField(field string) bool {
	switch strings.ToLower(field) {
	case "level", "lvl", "severity":
		return true
	default:
		return false
	}
}

func trailingMissingValueField(raw string) (string, bool) {
	s := strings.TrimRightFunc(raw, unicode.IsSpace)
	if s == "" {
		return "", false
	}
	isColon := false
	switch {
	case strings.HasSuffix(s, ">="), strings.HasSuffix(s, "<="), strings.HasSuffix(s, "!="):
		s = s[:len(s)-2]
	case strings.HasSuffix(s, ":"):
		s = s[:len(s)-1]
		isColon = true
	case strings.HasSuffix(s, ">"), strings.HasSuffix(s, "<"), strings.HasSuffix(s, "="):
		s = s[:len(s)-1]
	default:
		return "", false
	}
	if !isColon {
		s = strings.TrimRightFunc(s, unicode.IsSpace)
	}
	if s == "" {
		return "", false
	}
	end := len(s)
	start := end
	for start > 0 {
		r, sz := utf8.DecodeLastRuneInString(s[:start])
		if unicode.IsSpace(r) {
			break
		}
		start -= sz
	}
	tok := strings.TrimPrefix(s[start:end], "!")
	if tok == "" {
		return "", false
	}
	return tok, true
}

// endsWithBareWord reports whether a valid expression string's final term is an
// unquoted bare word (for example "level", "status ", "!service", or
// "level:error status").
func endsWithBareWord(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	i := 0
	lastBare := false
	for i < len(s) {
		i = skipExprSpace(s, i)
		if i >= len(s) {
			break
		}
		if s[i] == '!' {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '"' || s[i] == '\'' {
			i = skipExprQuoted(s, i)
			lastBare = false
			continue
		}
		start := i
		for i < len(s) && !isExprSpaceAt(s, i) && s[i] != '"' && s[i] != '\'' {
			if _, ok := matchExprOpAt(s, i, true); ok {
				break
			}
			_, sz := utf8.DecodeRuneInString(s[i:])
			i += sz
		}
		if n, ok := matchExprOpAt(s, i, true); ok {
			isColon := n == 1 && s[i] == ':'
			i += n
			if !isColon {
				i = skipExprSpace(s, i)
			}
			i = skipExprValue(s, i)
			lastBare = false
			continue
		}
		if i == start {
			_, sz := utf8.DecodeRuneInString(s[i:])
			i += sz
			lastBare = false
			continue
		}
		saved := i
		j := skipExprSpace(s, i)
		if n, ok := matchExprOpAt(s, j, false); ok {
			i = skipExprSpace(s, j+n)
			i = skipExprValue(s, i)
			lastBare = false
			continue
		}
		i = saved
		lastBare = true
	}
	return lastBare
}

func isExprSpaceAt(s string, idx int) bool {
	if idx >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[idx:])
	return unicode.IsSpace(r)
}

func skipExprSpace(s string, i int) int {
	for i < len(s) {
		r, sz := utf8.DecodeRuneInString(s[i:])
		if !unicode.IsSpace(r) {
			break
		}
		i += sz
	}
	return i
}

func matchExprOpAt(s string, idx int, allowColon bool) (int, bool) {
	if idx >= len(s) {
		return 0, false
	}
	rem := s[idx:]
	if len(rem) >= 2 {
		switch rem[:2] {
		case ">=", "<=", "!=":
			return 2, true
		}
	}
	switch rem[0] {
	case '>', '<', '=':
		return 1, true
	case ':':
		if allowColon {
			return 1, true
		}
	}
	return 0, false
}

func skipExprQuoted(s string, i int) int {
	if i >= len(s) || (s[i] != '"' && s[i] != '\'') {
		return i
	}
	quote := s[i]
	i++
	for i < len(s) {
		if s[i] == '\\' {
			i++
			if i < len(s) {
				i++
			}
			continue
		}
		if s[i] == quote {
			return i + 1
		}
		_, sz := utf8.DecodeRuneInString(s[i:])
		i += sz
	}
	return i
}

func skipExprValue(s string, i int) int {
	if i >= len(s) {
		return i
	}
	if s[i] == '"' || s[i] == '\'' {
		return skipExprQuoted(s, i)
	}
	for i < len(s) && !isExprSpaceAt(s, i) {
		_, sz := utf8.DecodeRuneInString(s[i:])
		i += sz
	}
	return i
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
