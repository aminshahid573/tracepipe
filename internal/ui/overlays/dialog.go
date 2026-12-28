package overlays

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	// DefaultDialogMaxWidth is the default outer width cap for Crush-style dialogs.
	DefaultDialogMaxWidth = 70

	minBorderedDialogW = 10
	minBorderedDialogH = 5

	titleRuleGlyph     = "╱"
	sectionRuleGlyph   = "─"
	scrollbarThumbIcon = "┃"
	scrollbarTrackIcon = "│"
	hintSeparatorText  = " • "
)

// Hint represents one key/description pair in a dialog footer hint line.
type Hint struct {
	Key  string
	Desc string
}

// DialogSpec describes the content and sizing parameters of a centered modal
// dialog framed with a rounded Primary border and Padding(1, 1) (shedding
// padding cleanly on cramped terminals, modeled on Crush's quit dialog frame).
type DialogSpec struct {
	// OmitTitle suppresses the built-in title row inside the frame (used by
	// compact inline cards such as the 7-line heatmap card that reuse
	// RenderDialog's rounded border and surface chrome directly).
	OmitTitle bool

	// Title is rendered in Primary on the top row, followed by a Primary->Secondary
	// diagonal rule filling the remaining content width.
	Title string

	// TitleInfo is optional right-aligned status text beside the title rule
	// (for example, a scroll range "1-14/22"). It is omitted cleanly when the
	// content width is too narrow to keep a gap after Title.
	TitleInfo string

	// InputLine is an optional single-line pre-rendered filter input row
	// (sized to ContentW).
	InputLine string

	// InputCursor is an optional cursor relative to InputLine (X, Y=0). When
	// non-nil and InputLine is displayed, RenderDialog translates it into
	// absolute terminal coordinates.
	InputCursor *tea.Cursor

	// BodyLines contains the visible body lines (each pre-rendered to BodyW).
	BodyLines []string

	// ScrollTotal and ScrollOffset drive the optional 1-column vertical
	// scrollbar on the right edge of the body. The scrollbar appears only when
	// ScrollTotal > BodyH.
	ScrollTotal  int
	ScrollOffset int

	// Hints are rendered on the bottom chrome line inside the dialog.
	Hints []Hint

	// MaxWidth and MaxHeight optionally cap the outer bordered dimensions.
	// MaxWidth <= 0 defaults to DefaultDialogMaxWidth; MaxHeight <= 0 uses
	// natural height capped to the terminal.
	MaxWidth  int
	MaxHeight int
}

// DialogLayout holds the computed cell geometry for a dialog.
type DialogLayout struct {
	Bordered      bool
	BoxW          int
	BoxH          int
	InnerW        int
	FramePadX     int
	FramePadY     int
	ContentW      int
	InputW        int
	BodyW         int
	BodyH         int
	ShowTitleGap  bool
	ShowInput     bool
	ShowInputGap  bool
	ShowHintsGap  bool
	ShowHints     bool
	ShowScrollbar bool
	X             int
	Y             int
	InputRowY     int
}

// ComputeDialogLayout calculates responsive modal dimensions and padding
// shedding for a dialog with naturalBodyH body rows inside a termW x termH
// terminal. The dialog shrinks vertically when naturalBodyH is smaller than
// maxH.
func ComputeDialogLayout(
	termW, termH int,
	maxW, maxH int,
	naturalBodyH int,
	hasInput, hasHints bool,
) DialogLayout {
	return computeDialogLayout(termW, termH, maxW, maxH, naturalBodyH, hasInput, hasHints, false)
}

// ComputeFixedDialogLayout calculates responsive modal dimensions with a fixed
// outer height up to maxH (clamped to the terminal), independent of totalBodyH.
// Filterable pickers use this so typing into the filter box never shrinks or
// jumps the modal vertically while still showing the scrollbar only when
// totalBodyH exceeds BodyH.
func ComputeFixedDialogLayout(
	termW, termH int,
	maxW, maxH int,
	totalBodyH int,
	hasInput, hasHints bool,
) DialogLayout {
	return computeDialogLayout(termW, termH, maxW, maxH, totalBodyH, hasInput, hasHints, true)
}

func computeDialogLayout(
	termW, termH int,
	maxW, maxH int,
	naturalBodyH int,
	hasInput, hasHints bool,
	fixedHeight bool,
) DialogLayout {
	if termW <= 0 || termH <= 0 {
		return DialogLayout{}
	}
	if maxW <= 0 {
		maxW = DefaultDialogMaxWidth
	}
	if naturalBodyH < 0 {
		naturalBodyH = 0
	}

	// Tiny terminal fallback: drop border to maximize usable cells.
	if termW < minBorderedDialogW || termH < minBorderedDialogH {
		bodyH := termH - 1 // title line
		showInput := false
		if hasInput && bodyH >= 2 {
			showInput = true
			bodyH--
		}
		if bodyH < 0 {
			bodyH = 0
		}
		showScroll := naturalBodyH > bodyH && termW >= 4 && bodyH > 0
		bodyW := termW
		if showScroll {
			bodyW--
		}
		return DialogLayout{
			Bordered:      false,
			BoxW:          termW,
			BoxH:          termH,
			InnerW:        termW,
			ContentW:      termW,
			InputW:        termW,
			BodyW:         bodyW,
			BodyH:         bodyH,
			ShowInput:     showInput,
			ShowScrollbar: showScroll,
			X:             0,
			Y:             0,
			InputRowY:     1,
		}
	}

	boxW := termW - 4
	if termW < 24 {
		boxW = termW
	} else if termW < 40 {
		boxW = termW - 2
	}
	if boxW > maxW {
		boxW = maxW
	}
	if boxW < minBorderedDialogW {
		boxW = minBorderedDialogW
	}
	if boxW > termW {
		boxW = termW
	}

	innerW := boxW - 2
	framePadX := 0
	if innerW >= 14 {
		framePadX = 1
	}
	contentW := innerW - 2*framePadX

	maxBoxH := termH
	if termH >= 10 {
		// Leave room for the app's 1-cell outer margins + header and footer.
		maxBoxH = termH - 4
	} else if termH >= 8 {
		maxBoxH = termH - 2
	}
	if maxH > 0 && maxH < maxBoxH {
		maxBoxH = maxH
	}
	if maxBoxH < minBorderedDialogH {
		maxBoxH = minBorderedDialogH
	}
	if maxBoxH > termH {
		maxBoxH = termH
	}

	availInner := maxBoxH - 2 // exclude top & bottom borders

	showInput := hasInput && availInner >= 3
	showHints := hasHints && availInner >= 4

	fixed := 1 // title line
	if showInput {
		fixed++
	}
	if showHints {
		fixed++
	}

	minBody := min(naturalBodyH, 3)
	if fixedHeight {
		minBody = 3
	}
	if minBody < 1 {
		minBody = 1
	}

	// Prefer Padding(1, 1) on the rounded frame (1 row top & bottom), shedding
	// vertical frame padding and internal gaps cleanly on short terminals.
	framePadY := 0
	if availInner-fixed >= minBody+2 {
		framePadY = 1
		fixed += 2
	}

	showTitleGap := false
	showInputGap := false
	showHintsGap := false
	if availInner-fixed >= minBody+1 {
		showTitleGap = true
		fixed++
	}
	if showInput && availInner-fixed >= minBody+1 {
		showInputGap = true
		fixed++
	}
	if showHints && availInner-fixed >= minBody+1 {
		showHintsGap = true
		fixed++
	}

	maxBodyH := availInner - fixed
	if maxBodyH < 1 {
		maxBodyH = 1
	}
	bodyH := maxBodyH
	if !fixedHeight {
		desiredBody := naturalBodyH
		if desiredBody < 1 {
			desiredBody = 1
		}
		if desiredBody < bodyH {
			bodyH = desiredBody
		}
	}

	boxH := 2 + fixed + bodyH
	if boxH > maxBoxH {
		boxH = maxBoxH
	}
	if boxH < minBorderedDialogH {
		boxH = minBorderedDialogH
	}

	showScroll := naturalBodyH > bodyH && contentW >= 6
	bodyW := contentW
	if showScroll {
		bodyW--
	}

	x := (termW - boxW) / 2
	y := (termH - boxH) / 2
	if termH >= 10 && y < 2 {
		y = 2
	} else if termH >= 8 && y < 1 {
		y = 1
	}
	if y+boxH > termH {
		y = termH - boxH
	}
	if y < 0 {
		y = 0
	}

	inputRowY := 1 + framePadY + 1 // top border + top padding + title
	if showTitleGap {
		inputRowY++
	}

	return DialogLayout{
		Bordered:      true,
		BoxW:          boxW,
		BoxH:          boxH,
		InnerW:        innerW,
		FramePadX:     framePadX,
		FramePadY:     framePadY,
		ContentW:      contentW,
		InputW:        contentW,
		BodyW:         bodyW,
		BodyH:         bodyH,
		ShowTitleGap:  showTitleGap,
		ShowInput:     showInput,
		ShowInputGap:  showInputGap,
		ShowHintsGap:  showHintsGap,
		ShowHints:     showHints,
		ShowScrollbar: showScroll,
		X:             x,
		Y:             y,
		InputRowY:     inputRowY,
	}
}

// ComputeCardLayout calculates geometry for an inline full-width rounded card
// (such as the 7-line heatmap card) reusing RenderDialog's border, horizontal
// padding, and surface chrome without modal centering or outer-margin insets.
func ComputeCardLayout(width, height int) DialogLayout {
	if width <= 0 || height <= 0 {
		return DialogLayout{}
	}
	if width < minBorderedDialogW || height < 3 {
		return DialogLayout{
			Bordered: false,
			BoxW:     width,
			BoxH:     height,
			InnerW:   width,
			ContentW: width,
			InputW:   width,
			BodyW:    width,
			BodyH:    height,
		}
	}
	innerW := width - 2
	framePadX := 0
	if innerW >= 14 {
		framePadX = 1
	}
	contentW := innerW - 2*framePadX
	bodyH := height - 2
	return DialogLayout{
		Bordered:  true,
		BoxW:      width,
		BoxH:      height,
		InnerW:    innerW,
		FramePadX: framePadX,
		FramePadY: 0,
		ContentW:  contentW,
		InputW:    contentW,
		BodyW:     contentW,
		BodyH:     bodyH,
	}
}

// RenderDialog draws a modal dialog using lay and spec with cached styles from
// t. Every cell carries an explicit theme background (unless t.IsNoColor()).
func RenderDialog(t theme.Theme, lay DialogLayout, spec DialogSpec) (content string, x, y int, cursor *tea.Cursor) {
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}

	ds := t.Dialog
	blankContent := ds.Surface.Render(strings.Repeat(" ", lay.ContentW))
	blankBody := ds.Surface.Render(strings.Repeat(" ", lay.BodyW))

	var sbCols []string
	if lay.ShowScrollbar {
		sbCols = RenderScrollbarColumn(t, lay.BodyH, spec.ScrollTotal, lay.BodyH, spec.ScrollOffset)
	}

	// Unbordered tiny-terminal fallback.
	if !lay.Bordered {
		lines := make([]string, 0, lay.BoxH)
		if !spec.OmitTitle {
			lines = append(lines, renderDialogTitleLine(t, spec.Title, spec.TitleInfo, lay.BoxW))
		}
		if lay.ShowInput {
			lines = append(lines, fitLineToSurface(spec.InputLine, lay.BoxW, ds.Surface))
			if spec.InputCursor != nil {
				c := *spec.InputCursor
				c.X += lay.X
				c.Y += lay.Y + lay.InputRowY
				if c.X >= lay.X && c.X < lay.X+lay.BoxW && c.Y >= lay.Y && c.Y < lay.Y+lay.BoxH {
					cursor = &c
				}
			}
		}
		for i := 0; i < lay.BodyH; i++ {
			var row string
			if i < len(spec.BodyLines) {
				row = fitLineToSurface(spec.BodyLines[i], lay.BodyW, ds.Surface)
			} else {
				row = blankBody
			}
			if lay.ShowScrollbar && i < len(sbCols) {
				row += sbCols[i]
			}
			lines = append(lines, row)
		}
		return strings.Join(lines, "\n"), lay.X, lay.Y, cursor
	}

	rows := make([]string, 0, lay.BoxH-2-2*lay.FramePadY)
	if !spec.OmitTitle {
		rows = append(rows, renderDialogTitleLine(t, spec.Title, spec.TitleInfo, lay.ContentW))
		if lay.ShowTitleGap {
			rows = append(rows, blankContent)
		}
	}
	if lay.ShowInput {
		rows = append(rows, fitLineToSurface(spec.InputLine, lay.InputW, ds.Surface))
		if spec.InputCursor != nil {
			c := *spec.InputCursor
			c.X += lay.X + 1 + lay.FramePadX
			c.Y += lay.Y + lay.InputRowY
			minX := lay.X + 1 + lay.FramePadX
			maxX := minX + lay.InputW
			if c.X >= minX && c.X < maxX && c.Y >= lay.Y+1+lay.FramePadY && c.Y < lay.Y+lay.BoxH-1-lay.FramePadY {
				cursor = &c
			}
		}
		if lay.ShowInputGap {
			rows = append(rows, blankContent)
		}
	}

	for i := 0; i < lay.BodyH; i++ {
		var row string
		if i < len(spec.BodyLines) {
			row = fitLineToSurface(spec.BodyLines[i], lay.BodyW, ds.Surface)
		} else {
			row = blankBody
		}
		if lay.ShowScrollbar && i < len(sbCols) {
			row += sbCols[i]
		}
		rows = append(rows, row)
	}
	if lay.ShowHintsGap {
		rows = append(rows, blankContent)
	}
	if lay.ShowHints {
		rows = append(rows, RenderHintLine(t, spec.Hints, lay.ContentW))
	}

	// Render with Lip Gloss RoundedBorder + Padding(framePadY, framePadX) from
	// cached theme.Dialog.Frame, matching Crush's quit dialog frame edges.
	frame := ds.Frame.Padding(lay.FramePadY, lay.FramePadX)
	rendered := frame.Render(strings.Join(rows, "\n"))
	return rendered, lay.X, lay.Y, cursor
}

func renderDialogTitleLine(t theme.Theme, title, titleInfo string, width int) string {
	if width <= 0 {
		return ""
	}
	ds := t.Dialog
	cleanTitle := sanitizeLine(title)
	cleanInfo := sanitizeLine(titleInfo)

	titleW := lipgloss.Width(cleanTitle)
	infoW := lipgloss.Width(cleanInfo)

	// Drop TitleInfo cleanly if it cannot sit next to Title with a 1-cell gap.
	if infoW > 0 && titleW+1+infoW > width {
		cleanInfo = ""
		infoW = 0
	}

	if titleW >= width {
		return ds.Title.Render(padRightTextWithIcons(cleanTitle, width, t.Icons))
	}

	// Reserve space for optional right-aligned TitleInfo + leading space.
	ruleArea := width - titleW
	infoRendered := ""
	if infoW > 0 {
		ruleArea -= infoW + 1
		infoRendered = ds.Surface.Render(" ") + ds.TitleInfo.Render(cleanInfo)
	}

	ruleGlyph := t.Icons.TitleRule
	if ruleGlyph == "" {
		ruleGlyph = titleRuleGlyph
	}

	var b strings.Builder
	b.WriteString(ds.Title.Render(cleanTitle))
	if ruleArea >= 2 {
		b.WriteString(ds.Surface.Render(" "))
		b.WriteString(t.RenderGradientRule(ruleArea-1, ruleGlyph, ds.TitleGradFrom, ds.TitleGradTo, ds.SurfaceBG))
	} else if ruleArea == 1 {
		b.WriteString(ds.Surface.Render(" "))
	}
	b.WriteString(infoRendered)
	return b.String()
}

// RenderSectionRule renders a Crush-style quiet section header: title followed
// by a subtle horizontal divider filling width.
func RenderSectionRule(t theme.Theme, title string, width int) string {
	if width <= 0 {
		return ""
	}
	ds := t.Dialog
	clean := sanitizeLine(title)
	tw := lipgloss.Width(clean)
	if tw >= width {
		return ds.SectionTitle.Render(padRightTextWithIcons(clean, width, t.Icons))
	}
	rem := width - tw
	if rem == 1 {
		return ds.SectionTitle.Render(clean) + ds.Surface.Render(" ")
	}
	ruleGlyph := t.Icons.SectionRule
	if ruleGlyph == "" {
		ruleGlyph = sectionRuleGlyph
	}
	return ds.SectionTitle.Render(clean) +
		ds.Surface.Render(" ") +
		ds.SectionRule.Render(strings.Repeat(ruleGlyph, rem-1))
}

// RenderScrollbarColumn returns height single-cell strings representing a thin
// vertical scrollbar. When total <= viewport or height <= 0, it returns nil.
func RenderScrollbarColumn(t theme.Theme, height, total, viewport, offset int) []string {
	if height <= 0 || viewport <= 0 || total <= viewport {
		return nil
	}
	thumbH := (height * viewport) / total
	if thumbH < 1 {
		thumbH = 1
	}
	if thumbH > height {
		thumbH = height
	}

	maxOff := total - viewport
	if offset < 0 {
		offset = 0
	}
	if offset > maxOff {
		offset = maxOff
	}

	trackSpace := height - thumbH
	thumbPos := 0
	if trackSpace > 0 && maxOff > 0 {
		thumbPos = (offset * trackSpace) / maxOff
		if thumbPos > trackSpace {
			thumbPos = trackSpace
		}
	}

	thumbGlyph := t.Icons.ScrollThumb
	if thumbGlyph == "" {
		thumbGlyph = scrollbarThumbIcon
	}
	trackGlyph := t.Icons.ScrollTrack
	if trackGlyph == "" {
		trackGlyph = scrollbarTrackIcon
	}
	thumbCell := t.Dialog.ScrollThumb.Render(thumbGlyph)
	trackCell := t.Dialog.ScrollTrack.Render(trackGlyph)

	col := make([]string, height)
	for i := range height {
		if i >= thumbPos && i < thumbPos+thumbH {
			col[i] = thumbCell
		} else {
			col[i] = trackCell
		}
	}
	return col
}

// RenderHintLine renders compact dot-separated dialog hints padded to width.
// If an "esc" hint exists and would be dropped due to narrow width, it is
// promoted to the front so the exit action remains visible.
func RenderHintLine(t theme.Theme, hints []Hint, width int) string {
	if width <= 0 {
		return ""
	}
	ds := t.Dialog
	line, keptEsc := packDialogHints(t, hints, width)
	if !keptEsc {
		for i, h := range hints {
			if isEscHint(h.Key) {
				reordered := make([]Hint, 0, len(hints))
				reordered = append(reordered, h)
				reordered = append(reordered, hints[:i]...)
				reordered = append(reordered, hints[i+1:]...)
				line, _ = packDialogHints(t, reordered, width)
				break
			}
		}
	}
	if w := lipgloss.Width(line); w < width {
		line += ds.Surface.Render(strings.Repeat(" ", width-w))
	}
	return line
}

func isEscHint(k string) bool {
	return strings.EqualFold(strings.TrimSpace(k), "esc")
}

func packDialogHints(t theme.Theme, hints []Hint, width int) (string, bool) {
	ds := t.Dialog
	hasEsc := false
	for _, h := range hints {
		if isEscHint(h.Key) {
			hasEsc = true
			break
		}
	}
	if width <= 0 {
		return "", !hasEsc
	}

	sepText := t.Icons.Sep
	if sepText == "" {
		sepText = hintSeparatorText
	}
	sep := ds.HintSep.Render(sepText)
	sepW := lipgloss.Width(sepText)

	ellipText := t.Icons.Ellipsis
	if ellipText == "" {
		ellipText = "…"
	}
	ellipW := lipgloss.Width(ellipText)
	ellipsis := ds.HintEllipsis.Render(ellipText)

	type seg struct {
		rendered   string
		width      int
		isEsc      bool
		isEllipsis bool
	}
	var segs []seg
	totalW := 0
	keptEsc := false

	for _, h := range hints {
		k := sanitizeLine(h.Key)
		d := sanitizeLine(h.Desc)
		if k == "" && d == "" {
			continue
		}
		var item string
		var itemW int
		switch {
		case k != "" && d != "":
			item = ds.HintKey.Render(k) + ds.Surface.Render(" ") + ds.HintDesc.Render(d)
			itemW = lipgloss.Width(k) + 1 + lipgloss.Width(d)
		case k != "":
			item = ds.HintKey.Render(k)
			itemW = lipgloss.Width(k)
		default:
			item = ds.HintDesc.Render(d)
			itemW = lipgloss.Width(d)
		}

		needed := itemW
		if len(segs) > 0 {
			needed += sepW
		}
		if totalW+needed > width {
			// Append ellipsis if room allows, without ever evicting an esc hint.
			for {
				tail := ellipsis
				tailW := ellipW
				if len(segs) > 0 {
					tail = ds.Surface.Render(" ") + ellipsis
					tailW = ellipW + 1
				}
				if totalW+tailW <= width {
					segs = append(segs, seg{rendered: tail, width: tailW, isEllipsis: true})
					totalW += tailW
					break
				}
				if len(segs) == 0 || segs[len(segs)-1].isEsc {
					break
				}
				last := segs[len(segs)-1]
				segs = segs[:len(segs)-1]
				totalW -= last.width
				if len(segs) > 0 {
					totalW -= sepW
				}
			}
			break
		}

		if len(segs) > 0 {
			totalW += sepW
		}
		esc := isEscHint(k)
		if esc {
			keptEsc = true
		}
		segs = append(segs, seg{rendered: item, width: itemW, isEsc: esc})
		totalW += itemW
	}

	var b strings.Builder
	for i, s := range segs {
		if i > 0 && !s.isEllipsis {
			b.WriteString(sep)
		}
		b.WriteString(s.rendered)
	}
	return b.String(), !hasEsc || keptEsc
}

func fitLineToSurface(line string, width int, surface lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	w := lipgloss.Width(line)
	if w > width {
		line = lipgloss.NewStyle().MaxWidth(width).TabWidth(1).Render(line)
		w = lipgloss.Width(line)
	}
	if w < width {
		line += surface.Render(strings.Repeat(" ", width-w))
	}
	return line
}

func sanitizeLine(s string) string {
	clean := ingest.StripControl(s)
	if !strings.ContainsAny(clean, "\r\n\t") {
		return clean
	}
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(clean)
}

func truncateText(s string, maxW int) string {
	return truncateTextWithIcons(s, maxW, theme.UnicodeIcons())
}

func truncateTextWithIcons(s string, maxW int, ic theme.Icons) string {
	return ic.Truncate(s, maxW)
}

func padRightText(s string, width int) string {
	return padRightTextWithIcons(s, width, theme.UnicodeIcons())
}

func padRightTextWithIcons(s string, width int, ic theme.Icons) string {
	if width <= 0 {
		return ""
	}
	trimmed := ic.Truncate(s, width)
	w := lipgloss.Width(trimmed)
	if w >= width {
		return trimmed
	}
	return trimmed + strings.Repeat(" ", width-w)
}
