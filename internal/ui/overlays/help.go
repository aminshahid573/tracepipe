package overlays

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	// DefaultWheelLines is the number of help lines scrolled per mouse wheel notch.
	DefaultWheelLines = 3

	helpTwoColMinWidth = 64
	helpMaxModalWidth  = DefaultDialogMaxWidth
)

// HelpItem represents a single key-binding help entry.
type HelpItem struct {
	Key  string
	Desc string
}

// HelpSection groups related HelpItems under a section heading.
type HelpSection struct {
	Title string
	Items []HelpItem
}

type helpRow struct {
	section bool
	blank   bool
	key     string
	desc    string
}

// Help is a standalone, scrollable floating help overlay built on TracePipe's
// Crush-inspired dialog chrome.
//
// It owns its scroll state and layout sizing, renders solely from cached
// Theme styles, and emits explicit theme backgrounds on every cell (unless
// NO_COLOR is active).
type Help struct {
	sections []HelpSection
	termW    int
	termH    int
	theme    theme.Theme
	offset   int
}

// NewHelp creates a Help overlay displaying sections in light or dark mode.
func NewHelp(isDark bool, sections []HelpSection) Help {
	return NewHelpWithTheme(theme.Default(isDark), sections)
}

// NewHelpWithTheme creates a Help overlay displaying sections styled with t.
func NewHelpWithTheme(t theme.Theme, sections []HelpSection) Help {
	copied := make([]HelpSection, len(sections))
	for i, sec := range sections {
		items := make([]HelpItem, len(sec.Items))
		for j, it := range sec.Items {
			items[j] = HelpItem{
				Key:  sanitizeLine(it.Key),
				Desc: sanitizeLine(it.Desc),
			}
		}
		copied[i] = HelpSection{
			Title: sanitizeLine(sec.Title),
			Items: items,
		}
	}
	return Help{
		sections: copied,
		theme:    t,
	}
}

// SetDark updates the overlay's light/dark theme mode.
func (h *Help) SetDark(isDark bool) {
	h.SetTheme(theme.Default(isDark).WithASCII(h.theme.IsASCII()))
}

// SetTheme updates the overlay's cached theme.
func (h *Help) SetTheme(t theme.Theme) {
	h.theme = t
}

// SetSections replaces the displayed help sections while preserving scroll
// bounds.
func (h *Help) SetSections(sections []HelpSection) {
	copied := make([]HelpSection, len(sections))
	for i, sec := range sections {
		items := make([]HelpItem, len(sec.Items))
		for j, it := range sec.Items {
			items[j] = HelpItem{
				Key:  sanitizeLine(it.Key),
				Desc: sanitizeLine(it.Desc),
			}
		}
		copied[i] = HelpSection{
			Title: sanitizeLine(sec.Title),
			Items: items,
		}
	}
	h.sections = copied
	h.clampOffset()
}

// SetSize updates the host terminal dimensions and clamps the scroll offset.
func (h *Help) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	h.termW = termW
	h.termH = termH
	h.clampOffset()
}

// ResetScroll returns the help scroll offset to the top.
func (h *Help) ResetScroll() {
	h.offset = 0
}

// Offset returns the current top body line index.
func (h Help) Offset() int {
	return h.offset
}

// TotalLines returns the number of body lines for the current layout width.
func (h Help) TotalLines() int {
	_, _, total := h.resolveLayout()
	return total
}

// BodyHeight returns the number of visible body rows for the current terminal size.
func (h Help) BodyHeight() int {
	lay, _, _ := h.resolveLayout()
	return lay.BodyH
}

// ScrollUp scrolls up by n lines and reports whether the offset changed.
func (h *Help) ScrollUp(n int) bool {
	if n <= 0 || h.offset <= 0 {
		return false
	}
	prev := h.offset
	h.offset -= n
	if h.offset < 0 {
		h.offset = 0
	}
	return h.offset != prev
}

// ScrollDown scrolls down by n lines and reports whether the offset changed.
func (h *Help) ScrollDown(n int) bool {
	if n <= 0 {
		return false
	}
	maxOff := h.maxOffset()
	if h.offset >= maxOff {
		return false
	}
	prev := h.offset
	h.offset += n
	if h.offset > maxOff {
		h.offset = maxOff
	}
	return h.offset != prev
}

// HalfPageUp scrolls up by half of the visible body height (at least 1).
func (h *Help) HalfPageUp() bool {
	lay, _, _ := h.resolveLayout()
	step := lay.BodyH / 2
	if step < 1 {
		step = 1
	}
	return h.ScrollUp(step)
}

// HalfPageDown scrolls down by half of the visible body height (at least 1).
func (h *Help) HalfPageDown() bool {
	lay, _, _ := h.resolveLayout()
	step := lay.BodyH / 2
	if step < 1 {
		step = 1
	}
	return h.ScrollDown(step)
}

// PageUp scrolls up by one full body page (at least 1).
func (h *Help) PageUp() bool {
	lay, _, _ := h.resolveLayout()
	step := lay.BodyH
	if step < 1 {
		step = 1
	}
	return h.ScrollUp(step)
}

// PageDown scrolls down by one full body page (at least 1).
func (h *Help) PageDown() bool {
	lay, _, _ := h.resolveLayout()
	step := lay.BodyH
	if step < 1 {
		step = 1
	}
	return h.ScrollDown(step)
}

// GotoTop jumps to the top of the help content.
func (h *Help) GotoTop() bool {
	if h.offset == 0 {
		return false
	}
	h.offset = 0
	return true
}

// GotoBottom jumps to the bottom of the help content.
func (h *Help) GotoBottom() bool {
	maxOff := h.maxOffset()
	if h.offset == maxOff {
		return false
	}
	h.offset = maxOff
	return true
}

// PlainText renders an unstyled text summary for zero-size fallback views.
func (h Help) PlainText() string {
	var b strings.Builder
	b.WriteString("Help\n")
	for _, sec := range h.sections {
		b.WriteByte('\n')
		b.WriteString(sec.Title)
		b.WriteByte('\n')
		for _, it := range sec.Items {
			fmt.Fprintf(&b, "  %-14s %s\n", it.Key, it.Desc)
		}
	}
	b.WriteString("\nesc close" + h.theme.Icons.Sep + "? close")
	return b.String()
}

func (h Help) resolveLayout() (lay DialogLayout, twoCol bool, totalBody int) {
	if h.termW <= 0 || h.termH <= 0 {
		return DialogLayout{}, false, 0
	}

	// Probe width with single-column height to decide whether two-column layout fits.
	singleRows := flattenSections(h.sections)
	probe := ComputeDialogLayout(h.termW, h.termH, helpMaxModalWidth, 0, len(singleRows), false, true)
	twoCol = probe.Bordered && probe.ContentW >= helpTwoColMinWidth && len(h.sections) >= 2

	if twoCol {
		left, right := splitTwoColumns(h.sections)
		totalBody = max(len(left), len(right))
	} else {
		totalBody = len(singleRows)
	}

	lay = ComputeDialogLayout(h.termW, h.termH, helpMaxModalWidth, 0, totalBody, false, true)
	// If adding the scrollbar pushed usable content width below the two-column
	// threshold, fall back cleanly to a single column so key/desc columns never cramp.
	if twoCol && lay.BodyW < helpTwoColMinWidth {
		twoCol = false
		totalBody = len(singleRows)
		lay = ComputeDialogLayout(h.termW, h.termH, helpMaxModalWidth, 0, totalBody, false, true)
	}
	return lay, twoCol, totalBody
}

func (h Help) maxOffset() int {
	lay, _, total := h.resolveLayout()
	if total <= lay.BodyH || lay.BodyH <= 0 {
		return 0
	}
	return total - lay.BodyH
}

func (h *Help) clampOffset() {
	maxOff := h.maxOffset()
	if h.offset > maxOff {
		h.offset = maxOff
	}
	if h.offset < 0 {
		h.offset = 0
	}
}

// Render renders the help modal and returns its styled content and top-left
// (x, y) placement within the terminal grid. Every cell carries an explicit
// background color (unless NO_COLOR is active).
func (h Help) Render() (content string, x, y int) {
	lay, twoCol, totalBody := h.resolveLayout()
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0
	}

	offset := h.offset
	if maxOff := h.maxOffset(); offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}

	ds := h.theme.Dialog
	var renderedBody []string
	if twoCol {
		left, right := splitTwoColumns(h.sections)
		gapW := 3
		leftW := (lay.BodyW - gapW) / 2
		rightW := lay.BodyW - gapW - leftW
		leftKeyW := computeKeyColWidth(left, leftW)
		rightKeyW := computeKeyColWidth(right, rightW)
		gap := ds.Surface.Render(strings.Repeat(" ", gapW))

		renderedBody = make([]string, totalBody)
		for i := 0; i < totalBody; i++ {
			var lRow, rRow helpRow
			if i < len(left) {
				lRow = left[i]
			} else {
				lRow = helpRow{blank: true}
			}
			if i < len(right) {
				rRow = right[i]
			} else {
				rRow = helpRow{blank: true}
			}
			lStr := h.renderRow(lRow, leftW, leftKeyW)
			rStr := h.renderRow(rRow, rightW, rightKeyW)
			renderedBody[i] = lStr + gap + rStr
		}
	} else {
		rows := flattenSections(h.sections)
		keyW := computeKeyColWidth(rows, lay.BodyW)
		renderedBody = make([]string, len(rows))
		for i, r := range rows {
			renderedBody[i] = h.renderRow(r, lay.BodyW, keyW)
		}
	}

	end := offset + lay.BodyH
	if end > len(renderedBody) {
		end = len(renderedBody)
	}
	var visible []string
	if offset < end {
		visible = renderedBody[offset:end]
	}

	scrollable := totalBody > lay.BodyH
	titleInfo := ""
	if scrollable {
		titleInfo = fmt.Sprintf("%d-%d/%d", offset+1, end, totalBody)
	}

	var hints []Hint
	if scrollable {
		hints = []Hint{
			{Key: "j/k", Desc: "scroll"},
			{Key: "g/G", Desc: "top/bottom"},
			{Key: "esc", Desc: "close"},
			{Key: "?", Desc: "close"},
		}
	} else {
		hints = []Hint{
			{Key: "esc", Desc: "close"},
			{Key: "?", Desc: "close"},
		}
	}

	content, x, y, _ = RenderDialog(h.theme, lay, DialogSpec{
		Title:        "Help",
		TitleInfo:    titleInfo,
		BodyLines:    visible,
		ScrollTotal:  totalBody,
		ScrollOffset: offset,
		Hints:        hints,
		MaxWidth:     helpMaxModalWidth,
	})
	return content, x, y
}

func (h Help) renderRow(r helpRow, width, keyW int) string {
	if width <= 0 {
		return ""
	}
	ds := h.theme.Dialog
	if r.blank {
		return ds.Surface.Render(strings.Repeat(" ", width))
	}
	if r.section {
		return RenderSectionRule(h.theme, r.key, width)
	}
	if keyW <= 0 || keyW+2 >= width {
		return ds.SecondaryText.Render(padRightTextWithIcons(r.key+" "+r.desc, width, h.theme.Icons))
	}

	gapW := 2
	if keyW+gapW+3 > width {
		gapW = 1
	}
	kTxt := padRightTextWithIcons(r.key, keyW, h.theme.Icons)
	descW := width - keyW - gapW
	dTxt := padRightTextWithIcons(r.desc, descW, h.theme.Icons)
	return ds.PrimaryText.Render(kTxt) +
		ds.Surface.Render(strings.Repeat(" ", gapW)) +
		ds.SecondaryText.Render(dTxt)
}

func flattenSections(sections []HelpSection) []helpRow {
	var rows []helpRow
	for i, sec := range sections {
		if i > 0 {
			rows = append(rows, helpRow{blank: true})
		}
		rows = append(rows, helpRow{section: true, key: sec.Title})
		for _, it := range sec.Items {
			rows = append(rows, helpRow{key: it.Key, desc: it.Desc})
		}
	}
	return rows
}

func splitTwoColumns(sections []HelpSection) (left, right []helpRow) {
	n := len(sections)
	if n == 0 {
		return nil, nil
	}
	if n == 1 {
		return flattenSections(sections), nil
	}

	heights := make([]int, n)
	for i, sec := range sections {
		heights[i] = 1 + len(sec.Items)
	}

	// Partition sections into two columns minimizing the taller column height
	// while keeping section 0 on the left and preserving section order within
	// each column. For small section counts, search all non-empty splits;
	// fall back to greedy balancing for large lists.
	rightFlags := make([]bool, n)
	if n <= 16 {
		bestMask := 1
		bestMax := int(^uint(0) >> 1)
		bestDiff := int(^uint(0) >> 1)
		bestContiguous := false

		totalMasks := 1 << (n - 1)
		for mask := 1; mask < totalMasks; mask++ {
			leftH, leftCnt := heights[0], 1
			rightH, rightCnt := 0, 0
			for i := 1; i < n; i++ {
				if mask&(1<<(i-1)) != 0 {
					if rightCnt > 0 {
						rightH++
					}
					rightH += heights[i]
					rightCnt++
				} else {
					if leftCnt > 0 {
						leftH++
					}
					leftH += heights[i]
					leftCnt++
				}
			}

			m := max(leftH, rightH)
			diff := leftH - rightH
			if diff < 0 {
				diff = -diff
			}
			// Contiguous prefix/suffix split: all right bits form a suffix.
			contiguous := isContiguousSuffixMask(mask, n-1)

			better := false
			switch {
			case m != bestMax:
				better = m < bestMax
			case diff != bestDiff:
				better = diff < bestDiff
			case contiguous != bestContiguous:
				better = contiguous
			}
			if better {
				bestMax = m
				bestDiff = diff
				bestContiguous = contiguous
				bestMask = mask
			}
		}

		for i := 1; i < n; i++ {
			rightFlags[i] = bestMask&(1<<(i-1)) != 0
		}
	} else {
		leftH, leftCnt := heights[0], 1
		rightH, rightCnt := 0, 0
		for i := 1; i < n; i++ {
			addLeft := heights[i]
			if leftCnt > 0 {
				addLeft++
			}
			addRight := heights[i]
			if rightCnt > 0 {
				addRight++
			}
			if rightCnt == 0 || rightH+addRight <= leftH+addLeft {
				rightFlags[i] = true
				rightH += addRight
				rightCnt++
			} else {
				leftH += addLeft
				leftCnt++
			}
		}
	}

	leftSecs := make([]HelpSection, 0, n)
	rightSecs := make([]HelpSection, 0, n)
	for i, sec := range sections {
		if rightFlags[i] {
			rightSecs = append(rightSecs, sec)
		} else {
			leftSecs = append(leftSecs, sec)
		}
	}
	return flattenSections(leftSecs), flattenSections(rightSecs)
}

func isContiguousSuffixMask(mask, bits int) bool {
	seenRight := false
	for i := 0; i < bits; i++ {
		if mask&(1<<i) != 0 {
			seenRight = true
		} else if seenRight {
			return false
		}
	}
	return seenRight
}

func computeKeyColWidth(rows []helpRow, colW int) int {
	if colW <= 6 {
		return 0
	}
	maxKey := 0
	for _, r := range rows {
		if r.section || r.blank {
			continue
		}
		if w := lipgloss.Width(r.key); w > maxKey {
			maxKey = w
		}
	}
	maxAllowed := colW / 2
	if maxKey > maxAllowed {
		maxKey = maxAllowed
	}
	if maxKey < 4 {
		maxKey = 4
	}
	if maxKey > colW-3 {
		return 0
	}
	return maxKey
}
