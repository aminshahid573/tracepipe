package overlays

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	preferencesMaxWidth  = 56
	preferencesMaxHeight = 16
	preferencesTitle     = "Preferences"
	preferencesSection   = "Session"

	// PrefRowContextRadius selects the ±N context radius preference.
	PrefRowContextRadius = 0
	// PrefRowTimeZone selects the Local / UTC table time display toggle.
	PrefRowTimeZone = 1
	// PrefRowBackground selects the Solid / Transparent background toggle.
	PrefRowBackground = 2
	// PrefRowReset selects the reset-to-defaults action row.
	PrefRowReset = 3

	prefRowCount = 4
)

// Preferences is a standalone Crush-style modal dialog for editing session
// preferences (context radius ±N, Local/UTC time display, Solid/Transparent
// background, and reset to defaults). Themes remain in the separate Themes
// picker command.
type Preferences struct {
	termW         int
	termH         int
	theme         theme.Theme
	cursor        int
	offset        int
	contextRadius int
	timeZone      config.TimeZone
	transparent   bool
}

// NewPreferences creates a Preferences dialog styled for light or dark mode.
func NewPreferences(isDark bool) Preferences {
	return NewPreferencesWithTheme(theme.Default(isDark))
}

// NewPreferencesWithTheme creates a Preferences dialog styled with t.
func NewPreferencesWithTheme(t theme.Theme) Preferences {
	p := Preferences{
		contextRadius: config.DefaultContextRadius,
		timeZone:      config.TimeZoneLocal,
	}
	p.SetTheme(t)
	return p
}

// SetDark updates the dialog's default light/dark theme.
func (p *Preferences) SetDark(isDark bool) {
	p.SetTheme(theme.Default(isDark).WithASCII(p.theme.IsASCII()).WithTransparent(p.theme.IsTransparent()))
}

// SetTheme updates the dialog's cached theme.
func (p *Preferences) SetTheme(t theme.Theme) {
	p.theme = t
}

// SetSize updates the host terminal dimensions and keeps the selected row visible.
func (p *Preferences) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	p.termW = termW
	p.termH = termH
	p.ensureVisible()
}

// Open initializes the dialog with the current session values and resets
// selection to the first row.
func (p *Preferences) Open(radius int, tz config.TimeZone, transparent bool) {
	p.contextRadius = config.ClampContextRadius(radius)
	if parsed, ok := config.ParseTimeZone(string(tz)); ok {
		p.timeZone = parsed
	} else {
		p.timeZone = config.TimeZoneLocal
	}
	p.transparent = transparent
	p.cursor = PrefRowContextRadius
	p.offset = 0
	p.ensureVisible()
}

// Cursor returns the currently highlighted preference row index.
func (p Preferences) Cursor() int { return p.cursor }

// Offset returns the current top visible body row index.
func (p Preferences) Offset() int { return p.offset }

// ContextRadius returns the currently edited context radius (1..25).
func (p Preferences) ContextRadius() int { return p.contextRadius }

// TimeZone returns the currently edited table time display setting.
func (p Preferences) TimeZone() config.TimeZone { return p.timeZone }

// Transparent returns the currently edited background transparency setting.
func (p Preferences) Transparent() bool { return p.transparent }

// IsAtDefaults reports whether all settings in Preferences equal their defaults.
func (p Preferences) IsAtDefaults() bool {
	return p.contextRadius == config.DefaultContextRadius &&
		p.timeZone == config.TimeZoneLocal &&
		!p.transparent
}

// MoveUp moves selection up by one row, wrapping from the first row to the last.
func (p *Preferences) MoveUp() {
	if p.cursor <= 0 {
		p.cursor = prefRowCount - 1
	} else {
		p.cursor--
	}
	p.ensureVisible()
}

// MoveDown moves selection down by one row, wrapping from the last row to the first.
func (p *Preferences) MoveDown() {
	if p.cursor >= prefRowCount-1 {
		p.cursor = 0
	} else {
		p.cursor++
	}
	p.ensureVisible()
}

// AdjustLeft decrements the context radius (clamped at 1) or toggles time zone
// or background transparency depending on the selected row, reporting whether
// any value changed.
func (p *Preferences) AdjustLeft() bool {
	switch p.cursor {
	case PrefRowContextRadius:
		next := config.ClampContextRadius(p.contextRadius - 1)
		if next == p.contextRadius {
			return false
		}
		p.contextRadius = next
		return true
	case PrefRowTimeZone:
		p.toggleTimeZone()
		return true
	case PrefRowBackground:
		p.transparent = !p.transparent
		return true
	default:
		return false
	}
}

// AdjustRight increments the context radius (clamped at 25) or toggles time
// zone or background transparency depending on the selected row, reporting
// whether any value changed.
func (p *Preferences) AdjustRight() bool {
	switch p.cursor {
	case PrefRowContextRadius:
		next := config.ClampContextRadius(p.contextRadius + 1)
		if next == p.contextRadius {
			return false
		}
		p.contextRadius = next
		return true
	case PrefRowTimeZone:
		p.toggleTimeZone()
		return true
	case PrefRowBackground:
		p.transparent = !p.transparent
		return true
	default:
		return false
	}
}

// Activate handles space on the selected row: toggles Time display or
// Background, or triggers Reset to defaults in-place. Returns whether any
// value changed.
func (p *Preferences) Activate() bool {
	switch p.cursor {
	case PrefRowTimeZone:
		p.toggleTimeZone()
		return true
	case PrefRowBackground:
		p.transparent = !p.transparent
		return true
	case PrefRowReset:
		return p.ResetToDefaults()
	default:
		return false
	}
}

// ResetToDefaults restores context radius (5), time display (Local), and
// background (Solid) in-place, reporting whether any value changed.
func (p *Preferences) ResetToDefaults() bool {
	if p.IsAtDefaults() {
		return false
	}
	p.contextRadius = config.DefaultContextRadius
	p.timeZone = config.TimeZoneLocal
	p.transparent = false
	return true
}

func (p *Preferences) toggleTimeZone() {
	if p.timeZone == config.TimeZoneUTC {
		p.timeZone = config.TimeZoneLocal
	} else {
		p.timeZone = config.TimeZoneUTC
	}
}

// PlainText renders an unstyled summary for zero-size fallback views.
func (p Preferences) PlainText() string {
	ic := p.theme.Icons
	var b strings.Builder
	b.WriteString(preferencesTitle + "\n\n")

	rows := p.rowItems(true)
	for i, it := range rows {
		prefix := "  "
		if i == p.cursor {
			prefix = "> "
		}
		if it.Info != "" {
			fmt.Fprintf(&b, "%s%s  %s\n", prefix, it.Label, it.Info)
		} else {
			fmt.Fprintf(&b, "%s%s\n", prefix, it.Label)
		}
	}
	b.WriteString("\n" + ic.ArrowLeft + "/" + ic.ArrowRight + " change" + ic.Sep + "enter apply" + ic.Sep + "esc cancel")
	return b.String()
}

// Render draws the centered Preferences modal and returns its styled content
// and top-left (x, y) placement. Every cell carries an explicit theme
// background (unless NO_COLOR is active).
func (p Preferences) Render() (content string, x, y int) {
	if p.termW <= 0 || p.termH <= 0 {
		return "", 0, 0
	}

	lay := p.resolveLayout()
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0
	}

	allRows := p.buildBodyLines(lay.BodyW)
	totalBody := len(allRows)

	offset := p.offset
	maxOff := max(totalBody-lay.BodyH, 0)
	if offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}

	blank := p.theme.Dialog.Surface.Render(strings.Repeat(" ", lay.BodyW))
	body := make([]string, lay.BodyH)
	for i := 0; i < lay.BodyH; i++ {
		idx := offset + i
		if idx < totalBody {
			body[i] = allRows[idx]
		} else {
			body[i] = blank
		}
	}

	ic := p.theme.Icons
	hints := []Hint{
		{Key: ic.ArrowUp + "/" + ic.ArrowDown, Desc: "move"},
		{Key: ic.ArrowLeft + "/" + ic.ArrowRight, Desc: "change"},
		{Key: "enter", Desc: "apply"},
		{Key: "esc", Desc: "cancel"},
	}

	content, x, y, _ = RenderDialog(p.theme, lay, DialogSpec{
		Title:        preferencesTitle,
		BodyLines:    body,
		ScrollTotal:  totalBody,
		ScrollOffset: offset,
		Hints:        hints,
		MaxWidth:     preferencesMaxWidth,
		MaxHeight:    preferencesMaxHeight,
	})
	return content, x, y
}

func (p Preferences) useExpandedBody() bool {
	return p.termH >= 15 && p.termW >= 24
}

func (p Preferences) naturalBodyLines() int {
	if p.useExpandedBody() {
		return 6 // section header + radius + time display + background + blank gap + reset action
	}
	return prefRowCount
}

func (p Preferences) bodyIndexForCursor() int {
	if !p.useExpandedBody() {
		return p.cursor
	}
	switch p.cursor {
	case PrefRowContextRadius:
		return 1
	case PrefRowTimeZone:
		return 2
	case PrefRowBackground:
		return 3
	default:
		return 5
	}
}

func (p Preferences) resolveLayout() DialogLayout {
	return ComputeDialogLayout(
		p.termW,
		p.termH,
		preferencesMaxWidth,
		preferencesMaxHeight,
		p.naturalBodyLines(),
		false,
		true,
	)
}

func (p *Preferences) ensureVisible() {
	if p.cursor < 0 {
		p.cursor = 0
	}
	if p.cursor >= prefRowCount {
		p.cursor = prefRowCount - 1
	}

	lay := p.resolveLayout()
	bodyH := lay.BodyH
	if bodyH <= 0 {
		p.offset = 0
		return
	}

	totalBody := p.naturalBodyLines()
	if totalBody <= bodyH {
		p.offset = 0
		return
	}

	rowIdx := p.bodyIndexForCursor()
	if p.cursor == 0 && p.useExpandedBody() && bodyH >= 2 {
		p.offset = 0
	} else {
		if rowIdx < p.offset {
			p.offset = rowIdx
		}
		if rowIdx >= p.offset+bodyH {
			p.offset = rowIdx - bodyH + 1
		}
	}

	maxOff := max(totalBody-bodyH, 0)
	if p.offset > maxOff {
		p.offset = maxOff
	}
	if p.offset < 0 {
		p.offset = 0
	}
}

func (p Preferences) rowItems(wide bool) [prefRowCount]ListItem {
	ic := p.theme.Icons
	pm := ic.PlusMinus
	if pm == "" {
		pm = "+/-"
	}

	leftArrow, rightArrow := "‹", "›"
	if p.theme.IsASCII() {
		leftArrow, rightArrow = "<", ">"
	}

	unit := "lines"
	if p.contextRadius == 1 {
		unit = "line"
	}
	radiusVal := fmt.Sprintf("%s%d", pm, p.contextRadius)
	if wide {
		radiusVal = fmt.Sprintf("%s %s%d %s %s", leftArrow, pm, p.contextRadius, unit, rightArrow)
	}

	tzLabel := p.timeZone.DisplayName()
	tzVal := tzLabel
	if wide {
		tzVal = fmt.Sprintf("%s %s %s", leftArrow, tzLabel, rightArrow)
	}

	bgLabel := "Solid"
	if p.transparent {
		bgLabel = "Transparent"
	}
	bgVal := bgLabel
	if wide {
		bgVal = fmt.Sprintf("%s %s %s", leftArrow, bgLabel, rightArrow)
	}

	return [prefRowCount]ListItem{
		{Label: "Context radius", Info: radiusVal},
		{Label: "Time display", Info: tzVal},
		{Label: "Background", Info: bgVal},
		{Label: "Reset to defaults"},
	}
}

func (p Preferences) buildBodyLines(width int) []string {
	if width <= 0 {
		return nil
	}
	wide := width >= 30
	items := p.rowItems(wide)
	r0 := renderPreferenceRow(p.theme, items[PrefRowContextRadius], p.cursor == PrefRowContextRadius, width)
	r1 := renderPreferenceRow(p.theme, items[PrefRowTimeZone], p.cursor == PrefRowTimeZone, width)
	r2 := renderPreferenceRow(p.theme, items[PrefRowBackground], p.cursor == PrefRowBackground, width)
	r3 := renderPreferenceRow(p.theme, items[PrefRowReset], p.cursor == PrefRowReset, width)

	if !p.useExpandedBody() {
		return []string{r0, r1, r2, r3}
	}

	blank := p.theme.Dialog.Surface.Render(strings.Repeat(" ", width))
	return []string{
		RenderSectionRule(p.theme, preferencesSection, width),
		r0,
		r1,
		r2,
		blank,
		r3,
	}
}

// renderPreferenceRow renders one preference row to exactly width cells with
// explicit backgrounds. Unlike RenderListRow, the value column is preserved
// even on narrow widths so the user can always see the active setting value.
// Under NO_COLOR, a leading "> " marks the selected row.
func renderPreferenceRow(t theme.Theme, item ListItem, selected bool, width int) string {
	if width <= 0 {
		return ""
	}
	ds := t.Dialog
	rowStyle := ds.NormalRow
	valStyle := ds.SecondaryText
	if selected {
		rowStyle = ds.SelectedRow
		valStyle = ds.SelectedRowInfo
	}

	label := sanitizeLine(item.Label)
	val := sanitizeLine(item.Info)

	leftPad := " "
	rightPad := " "
	if t.IsNoColor() {
		if selected {
			leftPad = "> "
		} else {
			leftPad = "  "
		}
	}
	if width < 4 {
		leftPad = ""
		rightPad = ""
	} else if width < 6 {
		rightPad = ""
	}

	innerW := width - lipgloss.Width(leftPad) - lipgloss.Width(rightPad)
	if innerW <= 0 {
		return rowStyle.Render(padRightTextWithIcons(leftPad, width, t.Icons))
	}

	valRendered := ""
	valW := 0
	if val != "" && innerW >= 8 {
		maxVal := innerW / 2
		if maxVal < 4 {
			maxVal = 4
		}
		trimmedVal := truncateTextWithIcons(val, maxVal, t.Icons)
		valW = lipgloss.Width(trimmedVal) + 1
		if valW < innerW {
			valRendered = rowStyle.Render(" ") + valStyle.Render(trimmedVal)
		} else {
			valW = 0
		}
	}

	labelAvail := innerW - valW
	trimmedLabel := truncateTextWithIcons(label, labelAvail, t.Icons)
	labelW := lipgloss.Width(trimmedLabel)
	gapW := innerW - labelW - valW
	if gapW < 0 {
		gapW = 0
	}

	var b strings.Builder
	if leftPad != "" {
		b.WriteString(rowStyle.Render(leftPad))
	}
	b.WriteString(rowStyle.Render(trimmedLabel))
	if gapW > 0 {
		b.WriteString(rowStyle.Render(strings.Repeat(" ", gapW)))
	}
	b.WriteString(valRendered)
	if rightPad != "" {
		b.WriteString(rowStyle.Render(rightPad))
	}
	return b.String()
}
