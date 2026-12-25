package overlays

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	themePickerMaxWidth  = DefaultDialogMaxWidth
	themePickerMaxHeight = 20
	themePickerCharLimit = 128

	themeDialogTitle  = "Themes"
	themeSectionTitle = "System"
	themeInputPrompt  = "> "
	themeInputSuggest = "Type to filter"
	themeCurrentTag   = "current"
)

// builtinThemeOrder lists all built-in themes shown in the System section of
// the picker: default dark and light palettes first, followed by the remaining
// built-in palettes and no-color.
var builtinThemeOrder = []string{
	"tracepipe-conduit",
	"rose-pine-dawn",
	"gruvbox-dark",
	"deckard",
	"nostromo",
	"rose-pine",
	"rose-pine-moon",
	"no-color",
}

type themeEntry struct {
	name                  string
	displayName           string
	asciiDisplayName      string
	lowerName             string
	lowerDisplayName      string
	lowerASCIIDisplayName string
	resolved              theme.Theme
}

// ThemePicker is a standalone, filterable modal dialog modeled on Crush's
// theme picker. It builds directly on TracePipe's shared dialog chrome
// (ComputeFixedDialogLayout, RenderDialog, RenderSectionRule) and caches all
// built-in themes from internal/theme.
type ThemePicker struct {
	termW       int
	termH       int
	theme       theme.Theme
	input       textinput.Model
	allEntries  []themeEntry
	visible     []themeEntry
	currentName string
	cursor      int
	offset      int
}

// NewThemePicker creates a ThemePicker styled for light or dark mode.
func NewThemePicker(isDark bool) ThemePicker {
	return NewThemePickerWithTheme(theme.Default(isDark))
}

// NewThemePickerWithTheme creates a ThemePicker styled with t.
func NewThemePickerWithTheme(t theme.Theme) ThemePicker {
	ti := textinput.New()
	ti.Prompt = themeInputPrompt
	ti.Placeholder = themeInputSuggest
	ti.CharLimit = themePickerCharLimit
	ti.SetVirtualCursor(false)

	entries := loadBuiltinThemeEntries()
	tp := ThemePicker{
		input:       ti,
		allEntries:  entries,
		currentName: t.Name(),
	}
	tp.SetTheme(t)
	tp.rebuildVisible()
	tp.selectByName(t.Name())
	return tp
}

func loadBuiltinThemeEntries() []themeEntry {
	entries := make([]themeEntry, 0, len(builtinThemeOrder))
	for _, name := range builtinThemeOrder {
		resolved, err := theme.ByName(name)
		if err != nil {
			continue
		}
		canon := resolved.Name()
		display := resolved.DisplayName()
		asciiDisplay := resolved.WithASCII(true).DisplayName()
		entries = append(entries, themeEntry{
			name:                  canon,
			displayName:           display,
			asciiDisplayName:      asciiDisplay,
			lowerName:             strings.ToLower(canon),
			lowerDisplayName:      strings.ToLower(display),
			lowerASCIIDisplayName: strings.ToLower(asciiDisplay),
			resolved:              resolved,
		})
	}
	return entries
}

// SetDark updates the picker's light/dark theme.
func (tp *ThemePicker) SetDark(isDark bool) {
	tp.SetTheme(theme.Default(isDark).WithASCII(tp.theme.IsASCII()))
}

// SetTheme updates the picker's cached theme and filter input styles.
func (tp *ThemePicker) SetTheme(t theme.Theme) {
	tp.theme = t
	tp.input.SetStyles(t.Dialog.Input)
}

// SetSize updates the host terminal dimensions and clamps the scroll window.
func (tp *ThemePicker) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	tp.termW = termW
	tp.termH = termH
	tp.ensureVisible()
}

// Open initializes the picker with current marked as the active theme, resets
// the filter input, positions the cursor on current, and focuses the input.
func (tp *ThemePicker) Open(current theme.Theme) tea.Cmd {
	tp.currentName = current.Name()
	tp.SetTheme(current)
	tp.input.SetValue("")
	tp.input.CursorEnd()
	cmd := tp.input.Focus()

	tp.rebuildVisible()
	tp.cursor = 0
	tp.offset = 0
	tp.selectByName(tp.currentName)
	tp.ensureVisible()
	return cmd
}

// Close blurs the filter text input.
func (tp *ThemePicker) Close() {
	tp.input.Blur()
}

// Focus focuses the filter text input.
func (tp *ThemePicker) Focus() tea.Cmd {
	return tp.input.Focus()
}

// UpdateInput forwards a Bubble Tea message (key press or paste) to the filter
// text input and refilters the visible themes when the query changes.
func (tp *ThemePicker) UpdateInput(msg tea.Msg) tea.Cmd {
	prev := tp.input.Value()
	var cmd tea.Cmd
	tp.input, cmd = tp.input.Update(msg)
	if tp.input.Value() != prev {
		tp.rebuildVisible()
		tp.cursor = 0
		tp.offset = 0
		tp.ensureVisible()
	}
	return cmd
}

// MoveUp moves the selection up by n rows and reports whether it moved.
// A single-step move from the first row wraps around to the last row.
func (tp *ThemePicker) MoveUp(n int) bool {
	if n <= 0 || len(tp.visible) == 0 {
		return false
	}
	if len(tp.visible) == 1 {
		return false
	}
	prev := tp.cursor
	if n == 1 && tp.cursor <= 0 {
		tp.cursor = len(tp.visible) - 1
	} else {
		tp.cursor -= n
		if tp.cursor < 0 {
			tp.cursor = 0
		}
	}
	tp.ensureVisible()
	return tp.cursor != prev
}

// MoveDown moves the selection down by n rows and reports whether it moved.
// A single-step move from the last row wraps around to the first row.
func (tp *ThemePicker) MoveDown(n int) bool {
	if n <= 0 || len(tp.visible) == 0 {
		return false
	}
	if len(tp.visible) == 1 {
		return false
	}
	prev := tp.cursor
	if n == 1 && tp.cursor >= len(tp.visible)-1 {
		tp.cursor = 0
	} else {
		tp.cursor += n
		if tp.cursor >= len(tp.visible) {
			tp.cursor = len(tp.visible) - 1
		}
	}
	tp.ensureVisible()
	return tp.cursor != prev
}

// PageUp moves up by one visible body page (at least 1 row) without wrapping.
func (tp *ThemePicker) PageUp() bool {
	if len(tp.visible) == 0 || tp.cursor <= 0 {
		return false
	}
	step := tp.bodyHeight()
	if step < 1 {
		step = 1
	}
	prev := tp.cursor
	tp.cursor -= step
	if tp.cursor < 0 {
		tp.cursor = 0
	}
	tp.ensureVisible()
	return tp.cursor != prev
}

// PageDown moves down by one visible body page (at least 1 row) without wrapping.
func (tp *ThemePicker) PageDown() bool {
	if len(tp.visible) == 0 || tp.cursor >= len(tp.visible)-1 {
		return false
	}
	step := tp.bodyHeight()
	if step < 1 {
		step = 1
	}
	prev := tp.cursor
	tp.cursor += step
	if tp.cursor >= len(tp.visible) {
		tp.cursor = len(tp.visible) - 1
	}
	tp.ensureVisible()
	return tp.cursor != prev
}

// GotoTop jumps to the first visible theme row.
func (tp *ThemePicker) GotoTop() bool {
	if len(tp.visible) == 0 || tp.cursor == 0 {
		return false
	}
	tp.cursor = 0
	tp.ensureVisible()
	return true
}

// GotoBottom jumps to the last visible theme row.
func (tp *ThemePicker) GotoBottom() bool {
	if len(tp.visible) == 0 || tp.cursor == len(tp.visible)-1 {
		return false
	}
	tp.cursor = len(tp.visible) - 1
	tp.ensureVisible()
	return true
}

// Confirm returns the highlighted theme and true when a theme row is visible.
// When the filter matches no themes, it returns (Theme{}, false) so the dialog
// stays open.
func (tp ThemePicker) Confirm() (theme.Theme, bool) {
	return tp.SelectedTheme()
}

// SelectedTheme returns the currently highlighted built-in theme, preserving
// the picker's active ASCII icon fallback and transparent background modes.
func (tp ThemePicker) SelectedTheme() (theme.Theme, bool) {
	if len(tp.visible) == 0 || tp.cursor < 0 || tp.cursor >= len(tp.visible) {
		return theme.Theme{}, false
	}
	return tp.visible[tp.cursor].resolved.WithASCII(tp.theme.IsASCII()).WithTransparent(tp.theme.IsTransparent()), true
}

// SelectedName returns the canonical ID of the highlighted theme.
func (tp ThemePicker) SelectedName() (string, bool) {
	if len(tp.visible) == 0 || tp.cursor < 0 || tp.cursor >= len(tp.visible) {
		return "", false
	}
	return tp.visible[tp.cursor].name, true
}

// CurrentName returns the committed active theme ID marked as current.
func (tp ThemePicker) CurrentName() string {
	return tp.currentName
}

// Query returns the current filter input text.
func (tp ThemePicker) Query() string {
	return tp.input.Value()
}

// Cursor returns the highlighted visible theme index.
func (tp ThemePicker) Cursor() int {
	return tp.cursor
}

// Offset returns the current top visible body row index (including the System
// section header row at index 0).
func (tp ThemePicker) Offset() int {
	return tp.offset
}

// VisibleCount returns the number of currently matching theme rows.
func (tp ThemePicker) VisibleCount() int {
	return len(tp.visible)
}

// PlainText renders an unstyled summary for zero-size fallback views.
func (tp ThemePicker) PlainText() string {
	var b strings.Builder
	b.WriteString(themeDialogTitle + "\n")
	fmt.Fprintf(&b, "> %s\n\n", sanitizeLine(tp.input.Value()))
	if len(tp.visible) == 0 {
		b.WriteString("  " + DefaultEmptyListMessage + "\n")
	} else {
		b.WriteString(themeSectionTitle + "\n")
		for i, entry := range tp.visible {
			prefix := "  "
			if i == tp.cursor {
				prefix = "> "
			}
			item := tp.entryToListItem(entry)
			if item.Info != "" {
				fmt.Fprintf(&b, "%s%s  (%s)\n", prefix, item.Label, item.Info)
			} else {
				fmt.Fprintf(&b, "%s%s\n", prefix, item.Label)
			}
		}
	}
	ic := tp.theme.Icons
	b.WriteString("\nenter confirm" + ic.Sep + "esc exit" + ic.Sep + ic.ArrowUp + "/" + ic.ArrowDown + " choose")
	return b.String()
}

// Render draws the centered theme picker dialog and returns its styled content,
// top-left (x, y) placement, and translated terminal cursor. Every cell carries
// an explicit theme background (unless NO_COLOR is active).
func (tp ThemePicker) Render() (content string, x, y int, cursor *tea.Cursor) {
	if tp.termW <= 0 || tp.termH <= 0 {
		return "", 0, 0, nil
	}

	lay := tp.resolveLayout()
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}

	totalBody := tp.totalBodyLines()
	offset := tp.offset
	maxOff := max(totalBody-lay.BodyH, 0)
	if offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}

	var body []string
	if len(tp.visible) == 0 {
		body = RenderList(tp.theme, nil, 0, 0, lay.BodyW, lay.BodyH, DefaultEmptyListMessage)
	} else {
		items := make([]ListItem, len(tp.visible))
		for i, entry := range tp.visible {
			items[i] = tp.entryToListItem(entry)
		}
		hideInfo := ShouldHideInfoColumn(items, lay.BodyW, DefaultInfoMaxPercent)
		blank := tp.theme.Dialog.Surface.Render(strings.Repeat(" ", lay.BodyW))
		body = make([]string, lay.BodyH)
		for i := 0; i < lay.BodyH; i++ {
			rowIdx := offset + i
			switch {
			case rowIdx == 0:
				body[i] = RenderSectionRule(tp.theme, themeSectionTitle, lay.BodyW)
			case rowIdx-1 < len(items):
				itemIdx := rowIdx - 1
				body[i] = renderThemeRow(tp.theme, items[itemIdx], itemIdx == tp.cursor, lay.BodyW, hideInfo)
			default:
				body[i] = blank
			}
		}
	}

	ic := tp.theme.Icons
	inputLine, inCur := tp.renderInputLine(lay.InputW)
	hints := []Hint{
		{Key: "enter", Desc: "confirm"},
		{Key: "esc", Desc: "exit"},
		{Key: ic.ArrowUp + "/" + ic.ArrowDown, Desc: "choose"},
	}

	return RenderDialog(tp.theme, lay, DialogSpec{
		Title:        themeDialogTitle,
		InputLine:    inputLine,
		InputCursor:  inCur,
		BodyLines:    body,
		ScrollTotal:  totalBody,
		ScrollOffset: offset,
		Hints:        hints,
		MaxWidth:     themePickerMaxWidth,
		MaxHeight:    themePickerMaxHeight,
	})
}

// renderThemeRow renders a Crush-style picker row with 1-cell horizontal
// padding and a Primary/OnPrimary fill on the selected row (no '>' or '●'
// prefixes in color mode). Under NO_COLOR, where color fills are disabled,
// a leading "> " marks the selected row so selection never relies on color.
func renderThemeRow(t theme.Theme, item ListItem, selected bool, width int, hideInfo bool) string {
	if width <= 0 {
		return ""
	}
	ds := t.Dialog
	rowStyle := ds.NormalRow
	infoStyle := ds.NormalRowInfo
	if selected {
		rowStyle = ds.SelectedRow
		infoStyle = ds.SelectedRowInfo
	}

	label := sanitizeLine(item.Label)
	info := ""
	if !hideInfo {
		info = sanitizeLine(item.Info)
	}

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

	infoRendered := ""
	infoW := 0
	if info != "" && innerW >= 6 {
		maxInfo := innerW / 2
		if maxInfo >= 2 {
			trimmedInfo := truncateTextWithIcons(info, maxInfo-1, t.Icons)
			infoW = lipgloss.Width(trimmedInfo) + 1
			infoRendered = rowStyle.Render(" ") + infoStyle.Render(trimmedInfo)
		}
	}

	labelAvail := innerW - infoW
	trimmedLabel := truncateTextWithIcons(label, labelAvail, t.Icons)
	labelW := lipgloss.Width(trimmedLabel)
	gapW := innerW - labelW - infoW
	if gapW < 0 {
		gapW = 0
	}

	return rowStyle.Render(leftPad+trimmedLabel+strings.Repeat(" ", gapW)) +
		infoRendered +
		rowStyle.Render(rightPad)
}

func (tp ThemePicker) renderInputLine(width int) (string, *tea.Cursor) {
	if width <= 0 {
		return "", nil
	}
	ds := tp.theme.Dialog
	ti := tp.input
	promptW := lipgloss.Width(ti.Prompt)
	if width <= promptW+1 {
		return ds.PrimaryText.Render(padRightTextWithIcons(sanitizeLine(ti.Prompt+ti.Value()), width, tp.theme.Icons)), nil
	}

	// textinput renders Prompt + (Width + 1) cells; reserve 1 cell for the cursor slot.
	ti.SetWidth(width - promptW - 1)
	line := ti.View()
	line = fitLineToSurface(line, width, ds.Surface)
	return line, ti.Cursor()
}

func (tp ThemePicker) entryToListItem(e themeEntry) ListItem {
	info := ""
	if strings.EqualFold(e.name, tp.currentName) {
		info = themeCurrentTag
	}
	label := e.displayName
	if tp.theme.IsASCII() {
		label = e.asciiDisplayName
	}
	return ListItem{
		Label: label,
		Info:  info,
	}
}

func (tp ThemePicker) totalBodyLines() int {
	if len(tp.visible) == 0 {
		return 0
	}
	return 1 + len(tp.visible) // "System" section header + matching themes
}

func (tp ThemePicker) resolveLayout() DialogLayout {
	return ComputeFixedDialogLayout(
		tp.termW,
		tp.termH,
		themePickerMaxWidth,
		themePickerMaxHeight,
		tp.totalBodyLines(),
		true,
		true,
	)
}

func (tp ThemePicker) bodyHeight() int {
	return tp.resolveLayout().BodyH
}

func (tp *ThemePicker) ensureVisible() {
	if len(tp.visible) == 0 {
		tp.cursor = 0
		tp.offset = 0
		return
	}
	if tp.cursor < 0 {
		tp.cursor = 0
	}
	if tp.cursor >= len(tp.visible) {
		tp.cursor = len(tp.visible) - 1
	}

	bodyH := tp.bodyHeight()
	if bodyH <= 0 {
		tp.offset = 0
		return
	}

	totalBody := tp.totalBodyLines()
	if totalBody <= bodyH {
		tp.offset = 0
		return
	}

	// Keep the "System" header visible whenever the first item is selected
	// (as long as the viewport has room for both header and first item).
	rowIdx := tp.cursor + 1
	if tp.cursor == 0 && bodyH >= 2 {
		tp.offset = 0
	} else {
		if rowIdx < tp.offset {
			tp.offset = rowIdx
		}
		if rowIdx >= tp.offset+bodyH {
			tp.offset = rowIdx - bodyH + 1
		}
	}

	maxOff := max(totalBody-bodyH, 0)
	if tp.offset > maxOff {
		tp.offset = maxOff
	}
	if tp.offset < 0 {
		tp.offset = 0
	}
}

func (tp *ThemePicker) selectByName(name string) {
	for i, e := range tp.visible {
		if strings.EqualFold(e.name, name) {
			tp.cursor = i
			return
		}
	}
	tp.cursor = 0
}

func (tp *ThemePicker) rebuildVisible() {
	query := strings.ToLower(strings.TrimSpace(sanitizeLine(tp.input.Value())))
	if query == "" {
		tp.visible = make([]themeEntry, len(tp.allEntries))
		copy(tp.visible, tp.allEntries)
		return
	}
	rows := make([]themeEntry, 0, len(tp.allEntries))
	for _, e := range tp.allEntries {
		if strings.Contains(e.lowerDisplayName, query) ||
			strings.Contains(e.lowerASCIIDisplayName, query) ||
			strings.Contains(e.lowerName, query) {
			rows = append(rows, e)
		}
	}
	tp.visible = rows
}
