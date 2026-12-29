package aichat

import (
	"fmt"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type panelLayout struct {
	overlayBordered bool
	leftDivider     bool
	crushSidebar    bool
	innerW          int // left/main pane inner width (excluding leftDivider or right crushSidebar)
	innerH          int
	padX            int
	contentW        int
	sidebarX        int // 0-indexed X where Crush fullscreen right sidebar starts
	sidebarW        int // width of Crush fullscreen right sidebar (excluding divider)
	headerRows      int
	showChip        bool
	chipY           int // relative to panel top (0-indexed)
	showTopRule     bool
	bodyH           int
	bodyW           int
	showComposerDiv bool
	showSendBox     bool
	editorH         int
	inputY          int // relative to panel top (0-indexed)
	showHints       bool
}

func (m Model) computeLayout() panelLayout {
	if m.width <= 0 || m.height <= 0 {
		return panelLayout{}
	}

	// Wide fullscreen mode (overlay/fullscreen on >= 100 cols): Crush's exact
	// two-column layout — main chat + multiline editor on the left, 32-col
	// session/model/context sidebar on the right separated by a 1-col divider.
	crushSidebar := (m.overlay || m.fullscreen) && m.width >= crushSidebarMinTotalCols && m.height >= 10

	overlayBordered := false
	leftDivider := !m.overlay && !m.fullscreen && m.width >= 8

	innerW := m.width
	innerH := m.height
	sidebarX := -1
	sidebarW := 0
	if crushSidebar {
		sidebarW = crushSidebarWidth
		innerW = m.width - sidebarW - 1 // 1 col vertical divider
		sidebarX = innerW + 1
	} else if leftDivider {
		innerW = m.width - 1
	}

	padX := 0
	if innerW >= 16 {
		padX = 1
	}
	contentW := innerW - 2*padX
	if contentW < 1 {
		contentW = 1
	}

	// Split view (!overlay && !fullscreen): clean minimal 2-line top showing
	// ONLY the active log/context pill + muted rule (model name renders at the
	// end of each AI response like Crush). Narrow overlay (< 100 cols) keeps a
	// compact 1-line header + context pill; wide fullscreen uses Crush's right
	// sidebar with zero top header rows on the chat column.
	splitCompactTop := !m.overlay && !m.fullscreen
	headerRows := 0
	if !crushSidebar && !splitCompactTop {
		headerRows = 1
		if m.needsSubHeaderRow(contentW) && innerH >= 8 {
			headerRows = 2
		}
	}

	used := headerRows
	lay := panelLayout{
		overlayBordered: overlayBordered,
		leftDivider:     leftDivider,
		crushSidebar:    crushSidebar,
		innerW:          innerW,
		innerH:          innerH,
		padX:            padX,
		contentW:        contentW,
		sidebarX:        sidebarX,
		sidebarW:        sidebarW,
		headerRows:      headerRows,
		chipY:           -1,
		inputY:          -1,
	}

	if !crushSidebar {
		if innerH-used >= 4 {
			lay.showChip = true
			lay.chipY = used
			used++
		}
		if innerH-used >= 5 {
			lay.showTopRule = true
			used++
		}
	}

	// Borderless Crush-style multiline composer at the bottom: subtle divider
	// rule + 1..2-row textarea in split view (3..6 rows in fullscreen) + compact
	// right-aligned hints line.
	wantEditorH := m.input.Height()
	if wantEditorH < 1 {
		wantEditorH = 1
	}
	editorCap := editorMaxHeightSplit
	if m.overlay || m.fullscreen {
		editorCap = editorMaxHeightFull
		if crushSidebar && innerH >= 16 && wantEditorH < editorMinHeightFull {
			wantEditorH = editorMinHeightFull
		}
	}
	if wantEditorH > editorCap {
		wantEditorH = editorCap
	}
	// Reserve room for hints + divider while keeping chat visible.
	availForEditor := innerH - used - 1
	if availForEditor >= 1 {
		lay.showSendBox = true
		maxEd := availForEditor
		if innerH-used >= 5 {
			maxEd = innerH - used - 4 // keep >= 2 chat lines + divider + hints
			if maxEd < 1 {
				maxEd = 1
			}
		}
		if wantEditorH > maxEd {
			wantEditorH = maxEd
		}
		lay.editorH = wantEditorH
		used += lay.editorH
	}
	if lay.showSendBox && innerH-used >= 2 {
		lay.showComposerDiv = true
		used++
	}
	if lay.showSendBox && innerH-used >= 2 {
		lay.showHints = true
		used++
	}

	lay.bodyH = innerH - used
	if lay.bodyH < 0 {
		lay.bodyH = 0
	}
	lay.bodyW = contentW

	if lay.showSendBox {
		y := headerRows
		if lay.showChip {
			y++
		}
		if lay.showTopRule {
			y++
		}
		y += lay.bodyH
		if lay.showComposerDiv {
			y++
		}
		lay.inputY = y
	}
	return lay
}

// ContextChipRowY returns the 0-indexed Y offset of the context pill row inside
// the rendered panel (or -1 if hidden), enabling click-to-pin hit testing.
func (m Model) ContextChipRowY() int {
	lay := m.computeLayout()
	if lay.crushSidebar {
		return m.crushSidebarContextRowY()
	}
	return lay.chipY
}

// ContextChipHit reports whether a panel-relative click at (relX, relY) hits
// the active context pill (in split/compact mode) or the Active Context block
// in the Crush fullscreen right sidebar.
func (m Model) ContextChipHit(relX, relY int) bool {
	lay := m.computeLayout()
	if lay.crushSidebar {
		if relX < lay.sidebarX || relX >= lay.sidebarX+lay.sidebarW {
			return false
		}
		ctxY := m.crushSidebarContextRowY()
		return ctxY >= 0 && relY >= ctxY && relY <= ctxY+3
	}
	return lay.chipY >= 0 && relY == lay.chipY
}

func (m Model) needsSubHeaderRow(contentW int) bool {
	if !m.header.Configured {
		return false
	}
	// If brand + model + full status exceed contentW, split cleanly onto 2 lines
	// so provider/model, locality, redaction, and tokens are never clipped.
	brand := m.brandPlain()
	status := m.fullStatusPlain()
	pm := m.providerModelText()
	return lipgloss.Width(brand)+2+lipgloss.Width(pm)+2+lipgloss.Width(status) > contentW
}

func (m Model) brandPlain() string {
	if m.theme.IsASCII() {
		return "* AI ANALYST"
	}
	return "✦ AI ANALYST"
}

func (m Model) statusPlain() string {
	dot := " · "
	if m.theme.IsASCII() {
		dot = " - "
	}
	if !m.header.Configured {
		return "not configured"
	}
	loc := m.header.Locality
	if loc == "" {
		if m.header.Local {
			loc = "local"
		} else {
			loc = "cloud"
		}
	}
	if m.header.Streaming || m.HasSpinning() {
		if m.header.Redacted {
			return loc + dot + "redacted" + dot + "streaming"
		}
		return loc + dot + "streaming"
	}
	return loc + dot + m.redactionTag()
}

func (m Model) fullStatusPlain() string {
	dot := " · "
	if m.theme.IsASCII() {
		dot = " - "
	}
	if !m.header.Configured {
		return "not configured"
	}
	return fmt.Sprintf("%s%s~%d tok", m.statusPlain(), dot, m.header.EstTokens)
}

func (m Model) providerModelText() string {
	prov := sanitizeOneLine(m.header.Provider)
	mod := sanitizeOneLine(m.header.Model)
	switch {
	case prov != "" && mod != "":
		return prov + "/" + mod
	case prov != "":
		return prov
	case mod != "":
		return mod
	default:
		return "unconfigured"
	}
}

func (m Model) redactionTag() string {
	if m.header.Redacted {
		return "redacted"
	}
	if m.header.Local {
		return "LOCAL"
	}
	return "unredacted"
}

// View renders the AI panel strictly from cached state in O(visible lines).
func (m Model) View() string {
	rendered, _ := m.RenderWithCursor(0, 0)
	return rendered
}

// RenderWithCursor renders the AI panel and translates the prompt input cursor
// into absolute screen coordinates rooted at (originX, originY). It performs
// zero I/O, zero glamour rendering, and touches only visible cached lines.
func (m Model) RenderWithCursor(originX, originY int) (string, *tea.Cursor) {
	if m.width <= 0 || m.height <= 0 {
		return "", nil
	}
	lay := m.computeLayout()
	st := m.styles
	ic := m.theme.Icons
	panelBG := st.PanelBG

	padStr := ""
	if lay.padX > 0 {
		padStr = panelBG.Render(strings.Repeat(" ", lay.padX))
	}
	wrapContent := func(line string) string {
		if lay.padX <= 0 {
			return line
		}
		return padStr + line + padStr
	}

	rows := make([]string, 0, lay.innerH)

	// 1. Header rows (omitted from left column when Crush fullscreen right sidebar is active).
	if lay.headerRows > 0 {
		for _, hl := range m.renderHeaderLines(lay.contentW, lay.headerRows) {
			rows = append(rows, wrapContent(hl))
		}
	}

	// 2. Context pill (Header line 2 / pill row in compact/split mode).
	if lay.showChip {
		rows = append(rows, wrapContent(m.renderContextPill(lay.contentW)))
	}

	// 3. Muted horizontal rule separating header from messages.
	if lay.showTopRule {
		rule := ic.HeaderRule
		if rule == "" {
			rule = "-"
		}
		rows = append(rows, wrapContent(st.Rule.Render(strings.Repeat(rule, lay.contentW))))
	}

	// 4. Virtualized cached message viewport (strictly O(lay.bodyH)).
	if lay.bodyH > 0 {
		for _, bl := range m.renderVisibleBody(lay.bodyW, lay.bodyH) {
			rows = append(rows, wrapContent(bl))
		}
	}

	// 5. Borderless Crush-style multiline composer + translated cursor.
	if lay.showComposerDiv {
		rule := ic.HeaderRule
		if rule == "" {
			rule = "-"
		}
		rows = append(rows, wrapContent(st.Rule.Render(strings.Repeat(rule, lay.contentW))))
	}
	var cursor *tea.Cursor
	if lay.showSendBox {
		boxLines, cur := m.renderSendBox(lay.contentW, originX, originY, lay)
		for _, bl := range boxLines {
			rows = append(rows, wrapContent(bl))
		}
		cursor = cur
	}

	// 6. Right-aligned compact hints below composer.
	if lay.showHints {
		rows = append(rows, wrapContent(m.renderHints(lay.contentW, lay.crushSidebar)))
	}

	blankRow := panelBG.Render(strings.Repeat(" ", lay.innerW))
	for len(rows) < lay.innerH {
		rows = append(rows, blankRow)
	}
	if len(rows) > lay.innerH {
		rows = rows[:lay.innerH]
	}

	if lay.crushSidebar {
		sideRows := m.renderCrushSidebar(lay.sidebarW, lay.innerH)
		divGlyph := "│"
		if m.theme.IsASCII() {
			divGlyph = "|"
		}
		div := st.LeftDivider.Render(divGlyph)
		for i := range rows {
			rows[i] = rows[i] + div + sideRows[i]
		}
		return strings.Join(rows, "\n"), cursor
	}

	if lay.overlayBordered {
		return m.frameOverlayBorder(rows, lay.innerW), cursor
	}
	if lay.leftDivider {
		divGlyph := "│"
		if m.theme.IsASCII() {
			divGlyph = "|"
		}
		div := st.LeftDivider.Render(divGlyph)
		for i, r := range rows {
			rows[i] = div + r
		}
	}
	return strings.Join(rows, "\n"), cursor
}

func (m Model) frameOverlayBorder(innerRows []string, innerW int) string {
	bdr := m.theme.Icons.Border
	bdrStyle := m.styles.OverlayBorder

	topLine := bdrStyle.Render(bdr.TopLeft + strings.Repeat(bdr.Top, innerW) + bdr.TopRight)
	botLine := bdrStyle.Render(bdr.BottomLeft + strings.Repeat(bdr.Bottom, innerW) + bdr.BottomRight)
	leftEdge := bdrStyle.Render(bdr.Left)
	rightEdge := bdrStyle.Render(bdr.Right)

	out := make([]string, 0, len(innerRows)+2)
	out = append(out, topLine)
	for _, r := range innerRows {
		out = append(out, leftEdge+r+rightEdge)
	}
	out = append(out, botLine)
	return strings.Join(out, "\n")
}

func (m Model) renderBrandStyled() string {
	st := m.styles
	star := "✦ "
	if m.theme.IsASCII() {
		star = "* "
	}
	if m.theme.IsNoColor() {
		return star + "AI ANALYST"
	}
	panelBG := m.theme.Palette.BgBase
	if m.theme.IsTransparent() {
		panelBG = nil
	}
	title := m.theme.RenderBoldGradientText("AI ANALYST", m.theme.Palette.Primary, m.theme.Palette.Secondary, panelBG)
	return st.HeaderBrand.Render(star) + title
}

func (m Model) renderStatusStyled(includeTokens bool) string {
	st := m.styles
	dot := " · "
	if m.theme.IsASCII() {
		dot = " - "
	}
	if !m.header.Configured {
		return st.HeaderStatus.Render("not configured")
	}

	loc := m.header.Locality
	if loc == "" {
		if m.header.Local {
			loc = "local"
		} else {
			loc = "cloud"
		}
	}

	var b strings.Builder
	b.WriteString(st.HeaderStatus.Render(loc))
	if m.header.Streaming || m.HasSpinning() {
		if m.header.Redacted {
			b.WriteString(st.HeaderStatus.Render(dot))
			b.WriteString(st.HeaderRedacted.Render("redacted"))
		}
		b.WriteString(st.HeaderStatus.Render(dot))
		b.WriteString(st.HeaderStreaming.Render("streaming"))
	} else {
		b.WriteString(st.HeaderStatus.Render(dot))
		tag := m.redactionTag()
		switch {
		case m.header.Redacted:
			b.WriteString(st.HeaderRedacted.Render(tag))
		case m.header.Local:
			b.WriteString(st.HeaderLocal.Render(tag))
		default:
			b.WriteString(st.HeaderWarn.Render(tag))
		}
	}

	if includeTokens {
		b.WriteString(st.HeaderStatus.Render(dot))
		b.WriteString(st.HeaderTokens.Render(fmt.Sprintf("~%d tok", m.header.EstTokens)))
	}
	return b.String()
}

func (m Model) renderHeaderLines(width, rowCount int) []string {
	st := m.styles
	ic := m.theme.Icons
	dot := " · "
	if m.theme.IsASCII() {
		dot = " - "
	}

	brand := m.renderBrandStyled()
	brandW := lipgloss.Width(brand)

	if !m.header.Configured {
		right := st.HeaderStatus.Render("not configured")
		return []string{joinLeftRight(brand, right, width, st.PanelBG, ic)}
	}

	if rowCount <= 1 {
		pm := st.HeaderStatus.Render(dot) + st.HeaderModel.Render(m.providerModelText())
		left := brand + pm
		right := m.renderStatusStyled(true)
		return []string{joinLeftRight(left, right, width, st.PanelBG, ic)}
	}

	// Compact 2-line header for 40-col sidebars:
	// Line 1: `✦ AI ANALYST` left, right-aligned status (`local · streaming` / `cloud · redacted`)
	// Line 2: `<provider>/<model>` left, right-aligned `~N tok`
	status := m.renderStatusStyled(false)
	statusW := lipgloss.Width(status)
	var line1 string
	if brandW+1+statusW <= width {
		line1 = joinLeftRight(brand, status, width, st.PanelBG, ic)
	} else {
		// Ultra-narrow fallback: keep status visible with compact brand.
		shortBrand := st.HeaderBrand.Render(ic.Truncate(m.brandPlain(), max(width-statusW-1, 4)))
		line1 = joinLeftRight(shortBrand, status, width, st.PanelBG, ic)
	}

	tokStr := fmt.Sprintf("~%d tok", m.header.EstTokens)
	tokW := lipgloss.Width(tokStr)
	pmBudget := width - tokW - 1
	if pmBudget < 4 {
		pmBudget = width
	}
	left2 := st.HeaderModel.Render(ic.Truncate(m.providerModelText(), pmBudget))
	right2 := st.HeaderTokens.Render(tokStr)
	line2 := joinLeftRight(left2, right2, width, st.PanelBG, ic)

	return []string{line1, line2}
}

func joinLeftRight(left, right string, width int, bg lipgloss.Style, ic interface{ Truncate(string, int) string }) string {
	_ = ic
	if width <= 0 {
		return ""
	}
	lw := lipgloss.Width(left)
	rw := lipgloss.Width(right)
	if lw+1+rw <= width {
		return left + bg.Render(strings.Repeat(" ", width-lw-rw)) + right
	}
	if lw >= width {
		return padLine(left, width, bg)
	}
	gap := 1
	rem := width - lw - gap
	if rem <= 0 {
		return padLine(left, width, bg)
	}
	clippedRight := lipgloss.NewStyle().MaxWidth(rem).TabWidth(1).Render(right)
	out := left + bg.Render(" ") + clippedRight
	return padLine(out, width, bg)
}

// renderContextPill renders Header Line 2's active context chip as a sleek
// rounded pill, e.g. ` 22:01:51 · burst (3 ERR · 2 WRN) ` (no raw `[ctx: ...]`).
func (m Model) renderContextPill(width int) string {
	st := m.styles
	ic := m.theme.Icons
	dot := " · "
	if m.theme.IsASCII() {
		dot = " - "
	}

	kind := sanitizeOneLine(m.chip.Kind)
	if kind == "" {
		kind = "log"
	}
	target := sanitizeOneLine(m.chip.Target)
	if target == "" {
		target = "stream"
	}
	if m.theme.IsASCII() {
		kind = sanitizeNonASCII(kind)
		target = sanitizeNonASCII(target)
	}

	pillL, pillR := " ", " "
	if m.theme.IsNoColor() || m.theme.IsTransparent() {
		pillL, pillR = "(", ")"
	}
	if width < 8 {
		pillL, pillR = "", ""
	}

	pinText := ""
	if m.chip.Pinned {
		pinText = dot + "PIN"
	}

	// Build optional severity count suffix for burst/trace pills: "(3 ERR · 2 WRN)".
	var countPlain string
	var countStyled string
	if m.chip.HasCounts {
		errTxt := fmt.Sprintf("%d ERR", m.chip.ErrCount)
		wrnTxt := fmt.Sprintf("%d WRN", m.chip.WarnCount)
		countPlain = fmt.Sprintf(" (%s%s%s)", errTxt, dot, wrnTxt)
		countStyled = st.PillMuted.Render(" (") +
			st.PillErr.Render(errTxt) +
			st.PillMuted.Render(dot) +
			st.PillWarn.Render(wrnTxt) +
			st.PillMuted.Render(")")
	}

	// Compute target budget inside the pill so kind, counts, and PIN remain legible.
	shellW := lipgloss.Width(pillL) + lipgloss.Width(pillR)
	fixedW := shellW + lipgloss.Width(dot+kind) + lipgloss.Width(countPlain) + lipgloss.Width(pinText)
	if fixedW+4 > width && countPlain != "" {
		// Drop verbose counts only if extremely cramped.
		countPlain = ""
		countStyled = ""
		fixedW = shellW + lipgloss.Width(dot+kind) + lipgloss.Width(pinText)
	}

	maxTarget := width - fixedW
	if maxTarget < 4 {
		plain := target + dot + kind + countPlain + pinText
		pill := st.PillSurface.Render(pillL) +
			st.PillText.Render(ic.Truncate(plain, max(width-shellW, 1))) +
			st.PillSurface.Render(pillR)
		return padLine(pill, width, st.PanelBG)
	}

	shownTarget := ic.Truncate(target, maxTarget)
	var b strings.Builder
	b.WriteString(st.PillSurface.Render(pillL))
	b.WriteString(st.PillAccent.Render(shownTarget))
	b.WriteString(st.PillMuted.Render(dot))
	b.WriteString(st.PillText.Render(kind))
	if countStyled != "" {
		b.WriteString(countStyled)
	}
	if m.chip.Pinned {
		b.WriteString(st.PillMuted.Render(dot))
		b.WriteString(st.PillPinned.Render("PIN"))
	}
	b.WriteString(st.PillSurface.Render(pillR))

	return padLine(b.String(), width, st.PanelBG)
}

func (m Model) renderVisibleBody(bodyW, bodyH int) []string {
	st := m.styles
	ic := m.theme.Icons

	if len(m.items) == 0 || m.totalLines == 0 {
		return m.renderEmptyBody(bodyW, bodyH)
	}

	showScroll := m.totalLines > bodyH && bodyW >= 6
	contentW := bodyW
	if showScroll {
		contentW = bodyW - 1
	}

	startIdx := sort.Search(len(m.items), func(i int) bool {
		return m.prefixSums[i+1] > m.offset
	})

	thumbStart, thumbSize := 0, 0
	if showScroll {
		thumbStart, thumbSize = scrollbarGeometry(m.totalLines, bodyH, m.offset)
	}

	thumbGlyph := ic.ScrollThumb
	trackGlyph := ic.ScrollTrack
	if thumbGlyph == "" {
		thumbGlyph = "#"
	}
	if trackGlyph == "" {
		trackGlyph = "|"
	}

	out := make([]string, bodyH)
	for row := 0; row < bodyH; row++ {
		virtualY := m.offset + row
		var line string
		if virtualY >= m.totalLines {
			line = st.PanelBG.Render(strings.Repeat(" ", contentW))
		} else {
			for startIdx < len(m.items) && virtualY >= m.prefixSums[startIdx]+len(m.items[startIdx].cachedLines) {
				if startIdx+1 < len(m.items) && virtualY < m.prefixSums[startIdx+1] {
					break
				}
				startIdx++
			}
			if startIdx < len(m.items) {
				it := m.items[startIdx]
				rel := virtualY - m.prefixSums[startIdx]
				if rel >= 0 && rel < len(it.cachedLines) {
					line = padRenderedLine(it.cachedLines[rel], contentW, st.PanelBG)
				} else {
					line = st.PanelBG.Render(strings.Repeat(" ", contentW))
				}
			} else {
				line = st.PanelBG.Render(strings.Repeat(" ", contentW))
			}
		}

		if showScroll {
			if row >= thumbStart && row < thumbStart+thumbSize {
				line += st.ScrollThumb.Render(thumbGlyph)
			} else {
				line += st.ScrollTrack.Render(trackGlyph)
			}
		}
		out[row] = line
	}
	return out
}

func (m Model) renderEmptyBody(bodyW, bodyH int) []string {
	st := m.styles
	ic := m.theme.Icons
	var msgs []string
	if !m.header.Configured {
		msgs = []string{
			st.EmptyTitle.Render(ic.Truncate("AI Analyst not configured", bodyW)),
			st.EmptyMuted.Render(ic.Truncate("Press enter or ctrl+o to set up", bodyW)),
			st.EmptyMuted.Render(ic.Truncate("BYOK ($ENV_VAR) or local Ollama", bodyW)),
		}
	} else {
		msgs = []string{
			st.EmptyTitle.Render(ic.Truncate("Ready to analyze active view", bodyW)),
			st.EmptyMuted.Render(ic.Truncate("Context tracks cursor unless pinned", bodyW)),
			st.EmptyMuted.Render(ic.Truncate("ctrl+o model, ctrl+t pin", bodyW)),
		}
	}

	out := make([]string, bodyH)
	blank := st.PanelBG.Render(strings.Repeat(" ", bodyW))
	for i := 0; i < bodyH; i++ {
		if i < len(msgs) {
			out[i] = padLine(msgs[i], bodyW, st.PanelBG)
		} else {
			out[i] = blank
		}
	}
	return out
}

// renderSendBox draws Crush's borderless multiline textarea composer ("  > " /
// "::: ") at the bottom of the AI panel, with exact cursor translation across
// all visible editor lines.
func (m Model) renderSendBox(width, originX, originY int, lay panelLayout) ([]string, *tea.Cursor) {
	st := m.styles
	ic := m.theme.Icons
	editorH := lay.editorH
	if editorH < 1 {
		editorH = 1
	}

	ta := m.input
	if width <= promptWidthCols+1 {
		return []string{padLine(st.UserText.Render(ic.Truncate("> "+sanitizeOneLine(ta.Value()), width)), width, st.PanelBG)}, nil
	}
	ta.SetWidth(width)
	ta.SetHeight(editorH)
	// Match Crush's common.TextareaView: ellipsize placeholder to 1 line.
	phBudget := width - promptWidthCols - 1
	if phBudget < 1 {
		phBudget = 1
	}
	ta.Placeholder = ic.Truncate(ta.Placeholder, phBudget)

	rawLines := strings.Split(ta.View(), "\n")
	out := make([]string, editorH)
	blank := st.PanelBG.Render(strings.Repeat(" ", width))
	for i := 0; i < editorH; i++ {
		if i < len(rawLines) {
			out[i] = padRenderedLine(rawLines[i], width, st.PanelBG)
		} else {
			out[i] = blank
		}
	}

	var cursor *tea.Cursor
	if m.focused {
		if c := ta.Cursor(); c != nil {
			leftOff := lay.padX
			if lay.overlayBordered || lay.leftDivider {
				leftOff++
			}
			if c.Y < 0 {
				c.Y = 0
			}
			if c.Y >= editorH {
				c.Y = editorH - 1
			}
			c.X += originX + leftOff
			c.Y += originY + lay.inputY
			cursor = c
		}
	}
	return out, cursor
}

// renderHints renders right-aligned compact AI composer hints, leaving the
// left log pane's normal footer intact in split mode.
func (m Model) renderHints(width int, isCrushFullscreen bool) string {
	st := m.styles
	dot := " · "
	if m.theme.IsASCII() {
		dot = " - "
	}
	sep := st.HintSep.Render(dot)
	sepW := lipgloss.Width(dot)
	space := st.PanelBG.Render(" ")

	type hint struct {
		k, d string
	}
	var hints []hint
	switch {
	case m.header.Streaming || m.HasSpinning():
		hints = []hint{
			{k: "esc", d: "cancel"},
			{k: "tab", d: "logs"},
		}
	case !m.header.Configured:
		hints = []hint{
			{k: "ctrl+o", d: "setup"},
			{k: "esc", d: "close"},
		}
	case isCrushFullscreen:
		hints = []hint{
			{k: "enter", d: "send"},
			{k: "shift+enter", d: "newline"},
			{k: "ctrl+f", d: "split"},
			{k: "esc", d: "exit"},
		}
	default:
		if width >= 56 {
			hints = []hint{
				{k: "enter", d: "send"},
				{k: "shift+enter", d: "newline"},
				{k: "ctrl+f", d: "full"},
				{k: "esc", d: "close"},
			}
		} else {
			hints = []hint{
				{k: "enter", d: "send"},
				{k: "ctrl+f", d: "full"},
				{k: "esc", d: "close"},
			}
		}
	}

	var b strings.Builder
	used := 0
	count := 0
	for _, h := range hints {
		itemW := lipgloss.Width(h.k) + 1 + lipgloss.Width(h.d)
		needed := itemW
		if count > 0 {
			needed += sepW
		}
		if used+needed > width {
			continue
		}
		if count > 0 {
			b.WriteString(sep)
			used += sepW
		}
		b.WriteString(st.HintKey.Render(h.k))
		b.WriteString(space)
		b.WriteString(st.HintDesc.Render(h.d))
		used += itemW
		count++
	}
	if used < width {
		return st.PanelBG.Render(strings.Repeat(" ", width-used)) + b.String()
	}
	return b.String()
}

// crushSidebarContextRowY returns the 0-indexed row offset where the Active
// Context section begins inside the Crush fullscreen right sidebar.
func (m Model) crushSidebarContextRowY() int {
	// Rows: 0=brand, 1=subtitle, 2=blank, 3=model line, 4=provider, 5=status/tok, 6=blank, 7=Active Context
	if !m.header.Configured {
		return 6
	}
	return 7
}

// renderCrushSidebar draws Crush's right-side session/model/context sidebar in
// fullscreen AI mode strictly from cached state (zero I/O, zero store scans).
func (m Model) renderCrushSidebar(width, height int) []string {
	st := m.styles
	ic := m.theme.Icons
	panelBG := st.PanelBG

	padX := 1
	if width < 10 {
		padX = 0
	}
	contentW := width - 2*padX
	if contentW < 1 {
		contentW = 1
	}
	padStr := ""
	if padX > 0 {
		padStr = panelBG.Render(strings.Repeat(" ", padX))
	}
	line := func(rendered string) string {
		return padStr + padLine(rendered, contentW, panelBG) + padStr
	}
	blank := panelBG.Render(strings.Repeat(" ", width))

	dot := " · "
	modelGlyph := "◇"
	ctxGlyph := "●"
	okGlyph := "✓"
	failGlyph := "✗"
	if m.theme.IsASCII() {
		dot = " - "
		modelGlyph = "*"
		ctxGlyph = "*"
		okGlyph = "+"
		failGlyph = "x"
	}

	var rows []string

	// 1. Brand & session subtitle (top of sidebar like Crush logo/title).
	rows = append(rows, line(m.renderBrandStyled()))
	sub := "TracePipe Diagnosis"
	if m.header.Streaming || m.HasSpinning() {
		sub = "Streaming response..."
	}
	rows = append(rows, line(st.SidebarMuted.Render(ic.Truncate(sub, contentW))))
	rows = append(rows, blank)

	// 2. Model Info section (matching Crush common.ModelInfo).
	if !m.header.Configured {
		rows = append(rows, line(st.SidebarModelIcon.Render(modelGlyph+" ")+st.SidebarMuted.Render(ic.Truncate("Not configured", contentW-2))))
		rows = append(rows, line(st.SidebarMuted.Render(ic.Truncate("  Press ctrl+o to set up", contentW))))
	} else {
		modName := sanitizeOneLine(m.header.Model)
		if modName == "" {
			modName = "default"
		}
		provName := sanitizeOneLine(m.header.Provider)
		if m.theme.IsASCII() {
			modName = sanitizeNonASCII(modName)
			provName = sanitizeNonASCII(provName)
		}
		rows = append(rows, line(
			st.SidebarModelIcon.Render(modelGlyph+" ")+
				st.SidebarModelName.Render(ic.Truncate(modName, max(contentW-2, 1))),
		))
		if provName != "" {
			rows = append(rows, line(st.SidebarProvider.Render(ic.Truncate("  via "+provName, contentW))))
		} else {
			rows = append(rows, blank)
		}
		// Status + redaction + token count indented like Crush's token line.
		rows = append(rows, line(panelBG.Render("  ")+m.renderStatusStyled(true)))
	}
	rows = append(rows, blank)

	// 3. Active Context section (strictly from cached ContextChip).
	rows = append(rows, line(st.SidebarSection.Render("Active Context")))
	kind := sanitizeOneLine(m.chip.Kind)
	if kind == "" {
		kind = "log"
	}
	target := sanitizeOneLine(m.chip.Target)
	if target == "" {
		target = "stream"
	}
	if m.theme.IsASCII() {
		kind = sanitizeNonASCII(kind)
		target = sanitizeNonASCII(target)
	}
	rows = append(rows, line(
		panelBG.Render("  ")+
			st.HeaderTitle.Render(ctxGlyph+" ")+
			st.SidebarValue.Render(ic.Truncate(target+dot+kind, max(contentW-4, 1))),
	))
	if m.chip.HasCounts {
		errTxt := fmt.Sprintf("%d ERR", m.chip.ErrCount)
		wrnTxt := fmt.Sprintf("%d WRN", m.chip.WarnCount)
		rows = append(rows, line(
			panelBG.Render("    ")+
				st.SidebarErr.Render(errTxt)+
				st.SidebarMuted.Render(dot)+
				st.HeaderWarn.Render(wrnTxt),
		))
	}
	if m.chip.Pinned {
		rows = append(rows, line(panelBG.Render("    ")+st.HeaderWarn.Render("PINNED")+st.SidebarMuted.Render(" (ctrl+t unpin)")))
	} else {
		rows = append(rows, line(st.SidebarMuted.Render(ic.Truncate("    live (ctrl+t to pin)", contentW))))
	}
	rows = append(rows, blank)

	// 4. Tools section (like Crush's MCP/LSP list, ready for M10.3 tools).
	var toolItems []*MessageItem
	for _, it := range m.items {
		if it.Kind == KindTool {
			toolItems = append(toolItems, it)
		}
	}
	toolHeader := "Tools"
	if len(toolItems) > 0 {
		toolHeader = fmt.Sprintf("Tools (%d)", len(toolItems))
	}
	rows = append(rows, line(st.SidebarSection.Render(toolHeader)))
	if len(toolItems) == 0 {
		rows = append(rows, line(st.SidebarMuted.Render(ic.Truncate("  None run yet", contentW))))
	} else {
		shown := toolItems
		if len(shown) > 5 {
			shown = shown[len(shown)-5:]
		}
		for _, ti := range shown {
			icon := okGlyph
			iconStyle := st.HeaderRedacted
			if ti.Running {
				icon = spinnerGlyph(m.spinFrame, m.theme.IsASCII())
				iconStyle = st.Spinner
			} else if ti.Failed {
				icon = failGlyph
				iconStyle = st.SidebarErr
			}
			label := sanitizeOneLine(ti.ToolName)
			if ti.ToolArgs != "" {
				label += "(" + sanitizeOneLine(ti.ToolArgs) + ")"
			}
			if m.theme.IsASCII() {
				label = sanitizeNonASCII(label)
			}
			rows = append(rows, line(
				panelBG.Render("  ")+
					iconStyle.Render(icon+" ")+
					st.SidebarValue.Render(ic.Truncate(label, max(contentW-4, 1))),
			))
		}
	}
	rows = append(rows, blank)

	// 5. Shortcuts section (compact key reference when vertical room allows).
	if len(rows)+7 <= height {
		rows = append(rows, line(st.SidebarSection.Render("Shortcuts")))
		shortcuts := []struct{ k, d string }{
			{"ctrl+o", "Model / setup"},
			{"ctrl+t", "Pin/unpin context"},
			{"ctrl+f", "Split view"},
			{"ctrl+u", "Clear line"},
			{"shift+enter", "New line"},
			{"esc", "Cancel / exit"},
		}
		for _, sc := range shortcuts {
			if len(rows) >= height {
				break
			}
			left := panelBG.Render("  ") + st.SidebarKey.Render(sc.k)
			right := st.SidebarDesc.Render(sc.d)
			rows = append(rows, line(joinLeftRight(left, right, contentW, panelBG, ic)))
		}
	}

	for len(rows) < height {
		rows = append(rows, blank)
	}
	if len(rows) > height {
		rows = rows[:height]
	}
	return rows
}

func scrollbarGeometry(total, viewport, offset int) (thumbStart, thumbSize int) {
	if total <= viewport || viewport <= 0 {
		return 0, 0
	}
	thumbSize = (viewport * viewport) / total
	if thumbSize < 1 {
		thumbSize = 1
	}
	if thumbSize > viewport {
		thumbSize = viewport
	}
	maxOff := total - viewport
	track := viewport - thumbSize
	if maxOff > 0 && track > 0 {
		thumbStart = (offset * track) / maxOff
	}
	if thumbStart < 0 {
		thumbStart = 0
	}
	if thumbStart > track {
		thumbStart = track
	}
	return thumbStart, thumbSize
}

// PlainText returns a compact fallback representation when terminal dimensions
// have not yet arrived.
func (m Model) PlainText() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s - %s\n", m.brandPlain(), m.fullStatusPlain())
	fmt.Fprintf(&b, "%s - %s\n", sanitizeOneLine(m.chip.Target), sanitizeOneLine(m.chip.Kind))
	for _, it := range m.items {
		switch it.Kind {
		case KindUser:
			fmt.Fprintf(&b, "> %s\n", sanitizeOneLine(it.Content))
		case KindAssistant:
			b.WriteString(it.Content)
			if it.Cancelled {
				b.WriteString("\n... cancelled")
			}
			if it.ErrText != "" {
				fmt.Fprintf(&b, "\n! %s", it.ErrText)
			}
			b.WriteByte('\n')
		case KindTool:
			fmt.Fprintf(&b, "[tool] %s(%s)\n", sanitizeOneLine(it.ToolName), sanitizeOneLine(it.ToolArgs))
		case KindAction:
			fmt.Fprintf(&b, "-> %s\n", sanitizeOneLine(it.ActionText))
		}
	}
	return b.String()
}
