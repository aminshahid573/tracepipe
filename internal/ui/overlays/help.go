package overlays

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	// DefaultWheelLines is the number of help lines scrolled per mouse wheel notch.
	DefaultWheelLines = 3

	minBorderedW  = 10
	minBorderedH  = 5
	twoColMinCont = 66
	maxModalWidth = 84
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

type helpStyles struct {
	bg      lipgloss.Style
	border  lipgloss.Style
	title   lipgloss.Style
	section lipgloss.Style
	key     lipgloss.Style
	desc    lipgloss.Style
	muted   lipgloss.Style
	rule    lipgloss.Style
	scroll  lipgloss.Style
}

func buildHelpStyles(t theme.Theme) helpStyles {
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		return helpStyles{
			bg:      plain,
			border:  plain,
			title:   plain,
			section: plain,
			key:     plain,
			desc:    plain,
			muted:   plain,
			rule:    plain,
			scroll:  plain,
		}
	}
	p := t.Palette
	bg := p.BgLeastVisible
	return helpStyles{
		bg:      lipgloss.NewStyle().Background(bg),
		border:  lipgloss.NewStyle().Foreground(p.Primary).Background(bg),
		title:   lipgloss.NewStyle().Bold(true).Foreground(p.FgBase).Background(bg),
		section: lipgloss.NewStyle().Bold(true).Foreground(p.Accent).Background(bg),
		key:     lipgloss.NewStyle().Bold(true).Foreground(p.Primary).Background(bg),
		desc:    lipgloss.NewStyle().Foreground(p.FgBase).Background(bg),
		muted:   lipgloss.NewStyle().Foreground(p.FgMoreSubtle).Background(bg),
		rule:    lipgloss.NewStyle().Foreground(p.FgMostSubtle).Background(bg),
		scroll:  lipgloss.NewStyle().Bold(true).Foreground(p.Warning).Background(bg),
	}
}

// Help is a standalone, scrollable floating help overlay component.
//
// It owns its scroll state and layout sizing, renders solely from cached
// fields, and emits explicit theme backgrounds on every cell.
type Help struct {
	sections []HelpSection
	termW    int
	termH    int
	theme    theme.Theme
	styles   helpStyles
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
		styles:   buildHelpStyles(t),
	}
}

// SetDark updates the overlay's light/dark theme mode.
func (h *Help) SetDark(isDark bool) {
	h.SetTheme(theme.Default(isDark))
}

// SetTheme updates the overlay's cached theme styles.
func (h *Help) SetTheme(t theme.Theme) {
	h.theme = t
	h.styles = buildHelpStyles(t)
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
	lay := h.layout()
	return lay.totalBody
}

// BodyHeight returns the number of visible body rows for the current terminal size.
func (h Help) BodyHeight() int {
	lay := h.layout()
	return lay.bodyH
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
	step := h.layout().bodyH / 2
	if step < 1 {
		step = 1
	}
	return h.ScrollUp(step)
}

// HalfPageDown scrolls down by half of the visible body height (at least 1).
func (h *Help) HalfPageDown() bool {
	step := h.layout().bodyH / 2
	if step < 1 {
		step = 1
	}
	return h.ScrollDown(step)
}

// PageUp scrolls up by one full body page (at least 1).
func (h *Help) PageUp() bool {
	step := h.layout().bodyH
	if step < 1 {
		step = 1
	}
	return h.ScrollUp(step)
}

// PageDown scrolls down by one full body page (at least 1).
func (h *Help) PageDown() bool {
	step := h.layout().bodyH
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
	b.WriteString("TracePipe Help\n")
	for _, sec := range h.sections {
		b.WriteByte('\n')
		b.WriteString(sec.Title)
		b.WriteByte('\n')
		for _, it := range sec.Items {
			fmt.Fprintf(&b, "  %-14s %s\n", it.Key, it.Desc)
		}
	}
	b.WriteString("\n? / esc: close  q / ctrl+c: quit")
	return b.String()
}

type helpLayout struct {
	bordered  bool
	boxW      int
	boxH      int
	innerW    int
	padX      int
	contentW  int
	twoCol    bool
	showRule  bool
	showFoot  bool
	bodyH     int
	totalBody int
	x         int
	y         int
}

func (h Help) layout() helpLayout {
	if h.termW <= 0 || h.termH <= 0 {
		return helpLayout{}
	}

	if h.termW < minBorderedW || h.termH < minBorderedH {
		rows := flattenSections(h.sections)
		bodyH := h.termH - 1
		if bodyH < 0 {
			bodyH = 0
		}
		return helpLayout{
			bordered:  false,
			boxW:      h.termW,
			boxH:      h.termH,
			innerW:    h.termW,
			contentW:  h.termW,
			bodyH:     bodyH,
			totalBody: len(rows),
			x:         0,
			y:         0,
		}
	}

	boxW := h.termW - 4
	if h.termW < 24 {
		boxW = h.termW
	} else if h.termW < 40 {
		boxW = h.termW - 2
	}
	if boxW > maxModalWidth {
		boxW = maxModalWidth
	}
	if boxW < minBorderedW {
		boxW = minBorderedW
	}
	if boxW > h.termW {
		boxW = h.termW
	}

	innerW := boxW - 2
	padX := 0
	if innerW >= 14 {
		padX = 1
	}
	contentW := innerW - 2*padX
	twoCol := contentW >= twoColMinCont && len(h.sections) >= 2

	var totalBody int
	if twoCol {
		left, right := splitTwoColumns(h.sections)
		totalBody = max(len(left), len(right))
	} else {
		totalBody = len(flattenSections(h.sections))
	}

	maxBoxH := h.termH - 2
	if h.termH < 8 {
		maxBoxH = h.termH
	}
	if maxBoxH < minBorderedH {
		maxBoxH = minBorderedH
	}
	if maxBoxH > h.termH {
		maxBoxH = h.termH
	}

	// Natural height: 2 borders + 1 header + 1 rule + totalBody + 1 footer.
	showRule := maxBoxH >= 7
	showFoot := maxBoxH >= 6
	chrome := 2 + 1 // borders + header
	if showRule {
		chrome++
	}
	if showFoot {
		chrome++
	}

	boxH := chrome + totalBody
	if boxH > maxBoxH {
		boxH = maxBoxH
	}
	if boxH < minBorderedH {
		boxH = minBorderedH
	}
	bodyH := boxH - chrome
	if bodyH < 1 {
		bodyH = 1
	}

	x := (h.termW - boxW) / 2
	y := (h.termH - boxH) / 2
	if h.termH >= 8 && y < 1 {
		y = 1
	}
	if y+boxH > h.termH {
		y = h.termH - boxH
	}
	if y < 0 {
		y = 0
	}

	return helpLayout{
		bordered:  true,
		boxW:      boxW,
		boxH:      boxH,
		innerW:    innerW,
		padX:      padX,
		contentW:  contentW,
		twoCol:    twoCol,
		showRule:  showRule,
		showFoot:  showFoot,
		bodyH:     bodyH,
		totalBody: totalBody,
		x:         x,
		y:         y,
	}
}

func (h Help) maxOffset() int {
	lay := h.layout()
	if lay.totalBody <= lay.bodyH || lay.bodyH <= 0 {
		return 0
	}
	return lay.totalBody - lay.bodyH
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
// (x, y) placement within the terminal grid. Every cell of the returned box
// carries an explicit background color (unless NO_COLOR is active).
func (h Help) Render() (content string, x, y int) {
	lay := h.layout()
	if lay.boxW <= 0 || lay.boxH <= 0 {
		return "", 0, 0
	}

	bgStyle := h.styles.bg
	titleStyle := h.styles.title
	sectionStyle := h.styles.section
	keyStyle := h.styles.key
	descStyle := h.styles.desc
	mutedStyle := h.styles.muted
	ruleStyle := h.styles.rule
	scrollStyle := h.styles.scroll

	offset := h.offset
	if maxOff := h.maxOffset(); offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}

	// Tiny terminal fallback (no borders).
	if !lay.bordered {
		rows := flattenSections(h.sections)
		lines := make([]string, 0, lay.boxH)
		lines = append(lines, renderPaddedText("Help (?/esc)", lay.boxW, titleStyle))
		for i := 0; i < lay.bodyH; i++ {
			idx := offset + i
			if idx < len(rows) {
				lines = append(lines, renderSingleColRow(rows[idx], lay.boxW, 0, bgStyle, sectionStyle, keyStyle, descStyle))
			} else {
				lines = append(lines, bgStyle.Render(strings.Repeat(" ", lay.boxW)))
			}
		}
		return strings.Join(lines, "\n"), 0, 0
	}

	padStr := ""
	if lay.padX > 0 {
		padStr = bgStyle.Render(strings.Repeat(" ", lay.padX))
	}
	wrapInner := func(line string) string {
		return padStr + line + padStr
	}

	// Build body lines.
	var renderedBody []string
	if lay.twoCol {
		left, right := splitTwoColumns(h.sections)
		gapW := 3
		leftW := (lay.contentW - gapW) / 2
		rightW := lay.contentW - gapW - leftW
		leftKeyW := computeKeyColWidth(left, leftW)
		rightKeyW := computeKeyColWidth(right, rightW)
		gap := bgStyle.Render(strings.Repeat(" ", gapW))

		renderedBody = make([]string, lay.totalBody)
		for i := 0; i < lay.totalBody; i++ {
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
			lStr := renderSingleColRow(lRow, leftW, leftKeyW, bgStyle, sectionStyle, keyStyle, descStyle)
			rStr := renderSingleColRow(rRow, rightW, rightKeyW, bgStyle, sectionStyle, keyStyle, descStyle)
			renderedBody[i] = lStr + gap + rStr
		}
	} else {
		rows := flattenSections(h.sections)
		keyW := computeKeyColWidth(rows, lay.contentW)
		renderedBody = make([]string, len(rows))
		for i, r := range rows {
			renderedBody[i] = renderSingleColRow(r, lay.contentW, keyW, bgStyle, sectionStyle, keyStyle, descStyle)
		}
	}

	scrollable := lay.totalBody > lay.bodyH
	innerLines := make([]string, 0, lay.boxH-2)

	// Header line: title on left, optional scroll range on right.
	var scrollLabel string
	if scrollable {
		end := offset + lay.bodyH
		if end > lay.totalBody {
			end = lay.totalBody
		}
		scrollLabel = fmt.Sprintf("%d-%d/%d", offset+1, end, lay.totalBody)
	}
	innerLines = append(innerLines, wrapInner(renderSplitLine(
		"TracePipe Help", scrollLabel, lay.contentW, titleStyle, scrollStyle, bgStyle,
	)))

	// Optional divider rule.
	if lay.showRule {
		innerLines = append(innerLines, wrapInner(ruleStyle.Render(strings.Repeat("─", lay.contentW))))
	}

	// Visible body slice.
	blankContent := bgStyle.Render(strings.Repeat(" ", lay.contentW))
	for i := 0; i < lay.bodyH; i++ {
		idx := offset + i
		if idx < len(renderedBody) {
			innerLines = append(innerLines, wrapInner(renderedBody[idx]))
		} else {
			innerLines = append(innerLines, wrapInner(blankContent))
		}
	}

	// Optional modal footer hint line.
	if lay.showFoot {
		footText := "?/esc: close  q: quit"
		if scrollable {
			footText = "j/k: scroll  ?/esc: close  q: quit"
		}
		innerLines = append(innerLines, wrapInner(renderPaddedText(footText, lay.contentW, mutedStyle)))
	}

	// Draw explicit rounded border with modal background on every border cell.
	borderStyle := h.styles.border
	topBorder := borderStyle.Render("╭" + strings.Repeat("─", lay.innerW) + "╮")
	botBorder := borderStyle.Render("╰" + strings.Repeat("─", lay.innerW) + "╯")
	side := borderStyle.Render("│")

	out := make([]string, 0, lay.boxH)
	out = append(out, topBorder)
	for _, line := range innerLines {
		out = append(out, side+line+side)
	}
	out = append(out, botBorder)

	return strings.Join(out, "\n"), lay.x, lay.y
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
	if len(sections) == 0 {
		return nil, nil
	}
	if len(sections) == 1 {
		return flattenSections(sections), nil
	}

	// Partition sections into two columns minimizing the taller column height.
	bestSplit := 1
	bestMax := int(^uint(0) >> 1)
	for split := 1; split < len(sections); split++ {
		l := len(flattenSections(sections[:split]))
		r := len(flattenSections(sections[split:]))
		m := max(l, r)
		if m < bestMax {
			bestMax = m
			bestSplit = split
		}
	}
	return flattenSections(sections[:bestSplit]), flattenSections(sections[bestSplit:])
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

func renderSingleColRow(
	r helpRow,
	width int,
	keyW int,
	bgStyle, sectionStyle, keyStyle, descStyle lipgloss.Style,
) string {
	if width <= 0 {
		return ""
	}
	if r.blank {
		return bgStyle.Render(strings.Repeat(" ", width))
	}
	if r.section {
		return renderPaddedText(r.key, width, sectionStyle)
	}
	if keyW <= 0 || keyW+2 >= width {
		return renderPaddedText(r.key+" "+r.desc, width, descStyle)
	}

	kTxt := padRightText(r.key, keyW)
	descW := width - keyW - 1
	dTxt := padRightText(r.desc, descW)
	return keyStyle.Render(kTxt) + bgStyle.Render(" ") + descStyle.Render(dTxt)
}

func renderSplitLine(
	left, right string,
	width int,
	leftStyle, rightStyle, bgStyle lipgloss.Style,
) string {
	if width <= 0 {
		return ""
	}
	if right == "" {
		return renderPaddedText(left, width, leftStyle)
	}
	rW := lipgloss.Width(right)
	if rW+2 >= width {
		return renderPaddedText(left, width, leftStyle)
	}
	lAvail := width - rW - 1
	lTrim := truncateText(left, lAvail)
	lW := lipgloss.Width(lTrim)
	gap := width - lW - rW
	if gap < 1 {
		gap = 1
	}
	return leftStyle.Render(lTrim) + bgStyle.Render(strings.Repeat(" ", gap)) + rightStyle.Render(right)
}

func renderPaddedText(text string, width int, style lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	return style.Render(padRightText(text, width))
}

func sanitizeLine(s string) string {
	clean := ingest.StripControl(s)
	if !strings.ContainsAny(clean, "\r\n\t") {
		return clean
	}
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(clean)
}

func truncateText(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxW {
		return s
	}
	if maxW == 1 {
		return "…"
	}
	prefix := lipgloss.NewStyle().MaxWidth(maxW - 1).TabWidth(1).Render(s)
	return prefix + "…"
}

func padRightText(s string, width int) string {
	if width <= 0 {
		return ""
	}
	trimmed := truncateText(s, width)
	w := lipgloss.Width(trimmed)
	if w >= width {
		return trimmed
	}
	return trimmed + strings.Repeat(" ", width-w)
}
