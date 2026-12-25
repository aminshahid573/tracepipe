package overlays

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/sahilm/fuzzy"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	themePickerMaxWidth  = DefaultDialogMaxWidth
	themePickerMaxHeight = 20
	themePickerCharLimit = 128

	themeDialogTitle     = "Themes"
	themeSystemSection   = "System"
	themeUserSection     = "User"
	themeInputPrompt     = "> "
	themeInputSuggest    = "Type to filter"
	themeCurrentTag      = "current"
	newThemeSentinelName = "__new_theme__"
	newThemeLabelBase    = "New Theme"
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

type themeEntryKind uint8

const (
	themeEntryNew themeEntryKind = iota
	themeEntrySystem
	themeEntryUser
)

type themeEntry struct {
	kind                  themeEntryKind
	name                  string
	displayName           string
	asciiDisplayName      string
	lowerName             string
	lowerDisplayName      string
	lowerASCIIDisplayName string
	resolved              theme.Theme
}

type themeVisibleRow struct {
	entry          themeEntry
	matchedIndexes []int
}

type themeBodyRowKind uint8

const (
	themeBodyRowSpacer themeBodyRowKind = iota
	themeBodyRowHeader
	themeBodyRowItem
)

type themeBodyRow struct {
	kind   themeBodyRowKind
	title  string
	visIdx int
}

// ThemePicker is a standalone, filterable modal dialog modeled on Crush's
// theme picker. It builds directly on TracePipe's shared dialog chrome
// (ComputeFixedDialogLayout, RenderDialog, RenderSectionRule), lists built-in
// themes under "System", custom themes under "User", and a "New Theme…" action
// at the top.
type ThemePicker struct {
	termW            int
	termH            int
	theme            theme.Theme
	input            textinput.Model
	systemEntries    []themeEntry
	userEntries      []themeEntry
	visible          []themeVisibleRow
	currentName      string
	cursor           int
	offset           int
	confirmingDelete bool
	deletingName     string
	deleteYes        bool

	selectedBtn   lipgloss.Style
	unselectedBtn lipgloss.Style
	warnStyle     lipgloss.Style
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

	tp := ThemePicker{
		input:       ti,
		currentName: t.Name(),
	}
	tp.SetTheme(t)
	return tp
}

var (
	builtinThemeEntriesOnce sync.Once
	builtinThemeEntriesData []themeEntry
)

func loadBuiltinThemeEntries() []themeEntry {
	builtinThemeEntriesOnce.Do(func() {
		entries := make([]themeEntry, 0, len(builtinThemeOrder))
		for _, name := range builtinThemeOrder {
			resolved, err := theme.ByName(name)
			if err != nil {
				continue
			}
			entries = append(entries, makeThemeEntry(themeEntrySystem, resolved))
		}
		builtinThemeEntriesData = entries
	})
	return builtinThemeEntriesData
}

func (tp *ThemePicker) ensureSystemEntries() {
	if tp.systemEntries == nil {
		tp.systemEntries = loadBuiltinThemeEntries()
	}
}

func makeThemeEntry(kind themeEntryKind, resolved theme.Theme) themeEntry {
	canon := resolved.Name()
	display := sanitizeLine(resolved.DisplayName())
	if display == "" {
		display = canon
	}
	asciiDisplay := sanitizeLine(resolved.WithASCII(true).DisplayName())
	if asciiDisplay == "" {
		asciiDisplay = canon
	}
	return themeEntry{
		kind:                  kind,
		name:                  canon,
		displayName:           display,
		asciiDisplayName:      asciiDisplay,
		lowerName:             strings.ToLower(canon),
		lowerDisplayName:      strings.ToLower(display),
		lowerASCIIDisplayName: strings.ToLower(asciiDisplay),
		resolved:              resolved,
	}
}

func newThemeActionEntry() themeEntry {
	uniLabel := newThemeLabelBase + theme.UnicodeIcons().Ellipsis
	asciiLabel := newThemeLabelBase + theme.ASCIIIcons().Ellipsis
	return themeEntry{
		kind:                  themeEntryNew,
		name:                  newThemeSentinelName,
		displayName:           uniLabel,
		asciiDisplayName:      asciiLabel,
		lowerName:             "new theme",
		lowerDisplayName:      strings.ToLower(uniLabel),
		lowerASCIIDisplayName: strings.ToLower(asciiLabel),
	}
}

// SetDark updates the picker's light/dark theme.
func (tp *ThemePicker) SetDark(isDark bool) {
	tp.SetTheme(theme.Default(isDark).WithASCII(tp.theme.IsASCII()).WithTransparent(tp.theme.IsTransparent()))
}

// SetTheme updates the picker's cached theme and filter input styles.
func (tp *ThemePicker) SetTheme(t theme.Theme) {
	tp.theme = t
	tp.input.SetStyles(t.Dialog.Input)
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		tp.selectedBtn = plain
		tp.unselectedBtn = plain
		tp.warnStyle = plain
		return
	}
	p := t.Palette
	tp.selectedBtn = lipgloss.NewStyle().
		Foreground(p.OnPrimary).
		Background(p.Primary).
		Bold(true)
	tp.unselectedBtn = t.On(p.FgBase, p.BgLessVisible)
	tp.warnStyle = t.On(p.Destructive, p.BgBase).Bold(true)
}

// SetCustomThemes replaces the custom themes shown in the "User" section,
// ignoring non-custom themes and names colliding with built-in palettes.
func (tp *ThemePicker) SetCustomThemes(custom []theme.Theme) {
	prevName, hasPrev := tp.SelectedName()
	prevIsNew := tp.SelectedIsNewTheme()

	seen := make(map[string]struct{}, len(custom))
	entries := make([]themeEntry, 0, len(custom))
	for _, th := range custom {
		if !th.IsCustom() || th.IsNoColor() {
			continue
		}
		canon := strings.ToLower(strings.TrimSpace(th.Name()))
		if theme.ValidateCustomName(canon) != nil {
			continue
		}
		if _, dup := seen[canon]; dup {
			continue
		}
		seen[canon] = struct{}{}
		entries = append(entries, makeThemeEntry(themeEntryUser, th))
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].name < entries[j].name
	})
	tp.userEntries = entries
	tp.rebuildVisible()
	switch {
	case prevIsNew && len(tp.visible) > 0 && tp.visible[0].entry.kind == themeEntryNew:
		tp.cursor = 0
	case hasPrev && tp.selectByName(prevName):
	case tp.selectByName(tp.currentName):
	default:
		tp.cursor = 0
	}
	tp.ensureVisible()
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
	tp.confirmingDelete = false
	tp.deletingName = ""
	tp.deleteYes = false
	tp.SetTheme(current)
	tp.input.SetValue("")
	tp.input.CursorEnd()
	cmd := tp.input.Focus()

	tp.rebuildVisible()
	tp.cursor = 0
	tp.offset = 0
	if !tp.selectByName(tp.currentName) {
		tp.selectFirstTheme()
	}
	tp.ensureVisible()
	return cmd
}

// OpenWithCustom updates the custom theme list and opens the picker on current.
func (tp *ThemePicker) OpenWithCustom(current theme.Theme, custom []theme.Theme) tea.Cmd {
	tp.SetCustomThemes(custom)
	return tp.Open(current)
}

// Refresh updates the active theme marker and custom theme list while keeping
// the picker open and moving selection to selectName when present.
func (tp *ThemePicker) Refresh(current theme.Theme, custom []theme.Theme, selectName string) {
	tp.currentName = current.Name()
	tp.confirmingDelete = false
	tp.deletingName = ""
	tp.deleteYes = false
	tp.SetTheme(current)
	tp.SetCustomThemes(custom)
	if selectName != "" && tp.selectByName(selectName) {
		tp.ensureVisible()
		return
	}
	if !tp.selectByName(tp.currentName) {
		tp.selectFirstTheme()
	}
	tp.ensureVisible()
}

// Close blurs the filter text input and clears transient confirmation state.
func (tp *ThemePicker) Close() {
	tp.confirmingDelete = false
	tp.deletingName = ""
	tp.deleteYes = false
	tp.input.Blur()
}

// Focus focuses the filter text input when not confirming deletion.
func (tp *ThemePicker) Focus() tea.Cmd {
	if tp.confirmingDelete {
		return nil
	}
	return tp.input.Focus()
}

// UpdateInput forwards a Bubble Tea message (key press or paste) to the filter
// text input and refilters the visible themes when the query changes.
func (tp *ThemePicker) UpdateInput(msg tea.Msg) tea.Cmd {
	if tp.confirmingDelete {
		return nil
	}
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

// EnterDeleteConfirm switches the picker into inline delete confirmation for
// the currently selected custom theme (Cancel selected by default). Returns
// false if the selected row is not a custom user theme.
func (tp *ThemePicker) EnterDeleteConfirm() bool {
	if !tp.SelectedIsCustom() {
		return false
	}
	tp.confirmingDelete = true
	tp.deletingName = tp.visible[tp.cursor].entry.name
	tp.deleteYes = false
	tp.input.Blur()
	return true
}

// ConfirmingDelete reports whether inline delete confirmation is active.
func (tp ThemePicker) ConfirmingDelete() bool { return tp.confirmingDelete }

// DeletingName returns the canonical name of the custom theme awaiting deletion.
func (tp ThemePicker) DeletingName() string { return tp.deletingName }

// SelectedDelete reports whether "Delete" is highlighted in delete confirmation.
func (tp ThemePicker) SelectedDelete() bool { return tp.deleteYes }

// ToggleDeleteConfirm toggles between "Delete" and "Cancel".
func (tp *ThemePicker) ToggleDeleteConfirm() { tp.deleteYes = !tp.deleteYes }

// SelectDeleteConfirm highlights "Delete".
func (tp *ThemePicker) SelectDeleteConfirm() { tp.deleteYes = true }

// SelectCancelConfirm highlights "Cancel".
func (tp *ThemePicker) SelectCancelConfirm() { tp.deleteYes = false }

// CancelDelete exits inline delete confirmation and refocuses the filter input.
func (tp *ThemePicker) CancelDelete() tea.Cmd {
	tp.confirmingDelete = false
	tp.deletingName = ""
	tp.deleteYes = false
	return tp.input.Focus()
}

// MoveUp moves the selection up by n rows and reports whether it moved.
// A single-step move from the first row wraps around to the last row.
func (tp *ThemePicker) MoveUp(n int) bool {
	if tp.confirmingDelete || n <= 0 || len(tp.visible) <= 1 {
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
	if tp.confirmingDelete || n <= 0 || len(tp.visible) <= 1 {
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
	if tp.confirmingDelete || len(tp.visible) == 0 || tp.cursor <= 0 {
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
	if tp.confirmingDelete || len(tp.visible) == 0 || tp.cursor >= len(tp.visible)-1 {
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

// GotoTop jumps to the first visible row.
func (tp *ThemePicker) GotoTop() bool {
	if tp.confirmingDelete || len(tp.visible) == 0 || tp.cursor == 0 {
		return false
	}
	tp.cursor = 0
	tp.ensureVisible()
	return true
}

// GotoBottom jumps to the last visible row.
func (tp *ThemePicker) GotoBottom() bool {
	if tp.confirmingDelete || len(tp.visible) == 0 || tp.cursor == len(tp.visible)-1 {
		return false
	}
	tp.cursor = len(tp.visible) - 1
	tp.ensureVisible()
	return true
}

// Confirm returns the highlighted theme and true when a theme row is selected.
// When "New Theme…" is selected or no rows match, it returns (Theme{}, false).
func (tp ThemePicker) Confirm() (theme.Theme, bool) {
	return tp.SelectedTheme()
}

// SelectedIsNewTheme reports whether the highlighted row is "New Theme…".
func (tp ThemePicker) SelectedIsNewTheme() bool {
	if len(tp.visible) == 0 || tp.cursor < 0 || tp.cursor >= len(tp.visible) {
		return false
	}
	return tp.visible[tp.cursor].entry.kind == themeEntryNew
}

// SelectedIsCustom reports whether the highlighted row is a user custom theme.
func (tp ThemePicker) SelectedIsCustom() bool {
	if len(tp.visible) == 0 || tp.cursor < 0 || tp.cursor >= len(tp.visible) {
		return false
	}
	return tp.visible[tp.cursor].entry.kind == themeEntryUser
}

// SelectedTheme returns the currently highlighted theme, preserving the
// picker's active ASCII icon fallback and transparent background modes.
// Returns (Theme{}, false) when "New Theme…" is highlighted or nothing matches.
func (tp ThemePicker) SelectedTheme() (theme.Theme, bool) {
	if len(tp.visible) == 0 || tp.cursor < 0 || tp.cursor >= len(tp.visible) {
		return theme.Theme{}, false
	}
	row := tp.visible[tp.cursor]
	if row.entry.kind == themeEntryNew {
		return theme.Theme{}, false
	}
	return row.entry.resolved.WithASCII(tp.theme.IsASCII()).WithTransparent(tp.theme.IsTransparent()), true
}

// SelectedName returns the canonical ID of the highlighted theme (or empty,
// false when "New Theme…" is highlighted or no rows match).
func (tp ThemePicker) SelectedName() (string, bool) {
	if len(tp.visible) == 0 || tp.cursor < 0 || tp.cursor >= len(tp.visible) {
		return "", false
	}
	row := tp.visible[tp.cursor]
	if row.entry.kind == themeEntryNew {
		return "", false
	}
	return row.entry.name, true
}

// CurrentName returns the committed active theme ID marked as current.
func (tp ThemePicker) CurrentName() string {
	return tp.currentName
}

// Query returns the current filter input text.
func (tp ThemePicker) Query() string {
	return tp.input.Value()
}

// Cursor returns the highlighted visible row index.
func (tp ThemePicker) Cursor() int {
	return tp.cursor
}

// Offset returns the current top visible body row index.
func (tp ThemePicker) Offset() int {
	return tp.offset
}

// VisibleCount returns the number of currently matching selectable rows
// (including "New Theme…" when matched).
func (tp ThemePicker) VisibleCount() int {
	return len(tp.visible)
}

// CustomCount returns the number of loaded custom themes in the User section.
func (tp ThemePicker) CustomCount() int {
	return len(tp.userEntries)
}

// PlainText renders an unstyled summary for zero-size fallback views.
func (tp ThemePicker) PlainText() string {
	ic := tp.theme.Icons
	var b strings.Builder
	if tp.confirmingDelete {
		b.WriteString("Delete Theme\n")
		fmt.Fprintf(&b, "Delete custom theme %q?\n\n", sanitizeLine(tp.deletingName))
		delBtn := "  Delete  "
		canBtn := "[ Cancel ]"
		if tp.deleteYes {
			delBtn = "[ Delete ]"
			canBtn = "  Cancel  "
		}
		b.WriteString(delBtn + "    " + canBtn + "\n")
		return b.String()
	}
	b.WriteString(themeDialogTitle + "\n")
	fmt.Fprintf(&b, "> %s\n\n", sanitizeLine(tp.input.Value()))
	if len(tp.visible) == 0 {
		b.WriteString("  " + DefaultEmptyListMessage + "\n")
	} else {
		for _, brow := range tp.bodyPlan() {
			switch brow.kind {
			case themeBodyRowSpacer:
				b.WriteByte('\n')
			case themeBodyRowHeader:
				b.WriteString(brow.title + "\n")
			case themeBodyRowItem:
				prefix := "  "
				if brow.visIdx == tp.cursor {
					prefix = "> "
				}
				item := tp.entryToListItem(tp.visible[brow.visIdx].entry)
				if item.Info != "" {
					fmt.Fprintf(&b, "%s%s  (%s)\n", prefix, item.Label, item.Info)
				} else {
					fmt.Fprintf(&b, "%s%s\n", prefix, item.Label)
				}
			}
		}
	}
	b.WriteString("\nenter confirm" + ic.Sep + "esc exit" + ic.Sep + ic.ArrowUp + "/" + ic.ArrowDown + " choose")
	if tp.SelectedIsCustom() {
		b.WriteString(ic.Sep + "ctrl+e edit" + ic.Sep + "ctrl+x delete")
	}
	return b.String()
}

// Render draws the centered theme picker dialog and returns its styled content,
// top-left (x, y) placement, and translated terminal cursor. Every cell carries
// an explicit theme background (unless NO_COLOR or transparent mode is active).
func (tp ThemePicker) Render() (content string, x, y int, cursor *tea.Cursor) {
	if tp.termW <= 0 || tp.termH <= 0 {
		return "", 0, 0, nil
	}
	if tp.confirmingDelete {
		return tp.renderDeleteConfirm()
	}

	lay := tp.resolveLayout()
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}

	plan := tp.bodyPlan()
	totalBody := len(plan)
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
		for i, row := range tp.visible {
			items[i] = tp.entryToListItem(row.entry)
		}
		hideInfo := ShouldHideInfoColumn(items, lay.BodyW, DefaultInfoMaxPercent)
		blank := tp.theme.Dialog.Surface.Render(strings.Repeat(" ", lay.BodyW))
		body = make([]string, lay.BodyH)
		for i := 0; i < lay.BodyH; i++ {
			rowIdx := offset + i
			if rowIdx >= len(plan) {
				body[i] = blank
				continue
			}
			brow := plan[rowIdx]
			switch brow.kind {
			case themeBodyRowSpacer:
				body[i] = blank
			case themeBodyRowHeader:
				body[i] = renderIndentedSectionRule(tp.theme, brow.title, lay.BodyW)
			case themeBodyRowItem:
				vis := tp.visible[brow.visIdx]
				body[i] = renderThemeRow(tp.theme, items[brow.visIdx], vis.matchedIndexes, brow.visIdx == tp.cursor, lay.BodyW, hideInfo)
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
	if tp.SelectedIsCustom() {
		hints = append(hints,
			Hint{Key: "ctrl+e", Desc: "edit"},
			Hint{Key: "ctrl+x", Desc: "del"},
		)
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

// renderIndentedSectionRule aligns a titled section rule with the 1-cell
// horizontal item inset used in Crush's Themes and Edit Theme dialogs.
func renderIndentedSectionRule(t theme.Theme, title string, width int) string {
	if width <= 0 {
		return ""
	}
	if width < 6 {
		return RenderSectionRule(t, title, width)
	}
	pad := t.Dialog.Surface.Render(" ")
	return pad + RenderSectionRule(t, title, width-2) + pad
}

func (tp ThemePicker) renderDeleteConfirm() (string, int, int, *tea.Cursor) {
	lay := ComputeDialogLayout(
		tp.termW,
		tp.termH,
		54,
		12,
		3,
		false,
		true,
	)
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}
	lay.ShowScrollbar = false
	lay.BodyW = lay.ContentW

	ds := tp.theme.Dialog
	prompt := fmt.Sprintf("Delete custom theme %q?", sanitizeLine(tp.deletingName))
	body := make([]string, 0, lay.BodyH)
	switch {
	case lay.BodyH >= 3:
		body = append(body,
			tp.warnStyle.Render(padRightTextWithIcons(prompt, lay.BodyW, tp.theme.Icons)),
			ds.Surface.Render(strings.Repeat(" ", lay.BodyW)),
			renderConfirmButtons(tp.theme, tp.selectedBtn, tp.unselectedBtn, "Delete", "Cancel", tp.deleteYes, lay.BodyW),
		)
	case lay.BodyH == 2:
		body = append(body,
			tp.warnStyle.Render(padRightTextWithIcons(prompt, lay.BodyW, tp.theme.Icons)),
			renderConfirmButtons(tp.theme, tp.selectedBtn, tp.unselectedBtn, "Delete", "Cancel", tp.deleteYes, lay.BodyW),
		)
	default:
		body = append(body, renderConfirmButtons(tp.theme, tp.selectedBtn, tp.unselectedBtn, "Delete", "Cancel", tp.deleteYes, lay.BodyW))
	}

	ic := tp.theme.Icons
	hints := []Hint{
		{Key: ic.ArrowLeft + "/" + ic.ArrowRight + "/tab", Desc: "switch"},
		{Key: "enter", Desc: "select"},
		{Key: "y/n", Desc: "confirm"},
		{Key: "esc", Desc: "cancel"},
	}

	content, x, y, _ := RenderDialog(tp.theme, lay, DialogSpec{
		Title:     "Delete Theme",
		BodyLines: body,
		Hints:     hints,
		MaxWidth:  54,
		MaxHeight: 12,
	})
	return content, x, y, nil
}

// renderConfirmButtons renders a centered pair of Crush-style confirmation
// buttons with explicit backgrounds in solid mode, zero BG SGR in transparent
// mode (except selected button fill), and bracket markers in NO_COLOR.
func renderConfirmButtons(
	t theme.Theme,
	selectedBtn, unselectedBtn lipgloss.Style,
	yesText, noText string,
	yesSelected bool,
	width int,
) string {
	if width <= 0 {
		return ""
	}
	ds := t.Dialog
	noColor := t.IsNoColor()

	yesLabel := "  " + yesText + "  "
	noLabel := "  " + noText + "  "
	gapW := 4
	if noColor {
		if yesSelected {
			yesLabel = "[ " + yesText + " ]"
			noLabel = "  " + noText + "  "
		} else {
			yesLabel = "  " + yesText + "  "
			noLabel = "[ " + noText + " ]"
		}
	}

	if lipgloss.Width(yesLabel)+gapW+lipgloss.Width(noLabel) > width {
		gapW = 2
		if noColor {
			if yesSelected {
				yesLabel = "[" + yesText + "]"
				noLabel = " " + noText + " "
			} else {
				yesLabel = " " + yesText + " "
				noLabel = "[" + noText + "]"
			}
		} else {
			yesLabel = " " + yesText + " "
			noLabel = " " + noText + " "
		}
	}
	if lipgloss.Width(yesLabel)+gapW+lipgloss.Width(noLabel) > width {
		gapW = 1
		if noColor {
			if yesSelected {
				yesLabel = "[Y]"
				noLabel = " N "
			} else {
				yesLabel = " Y "
				noLabel = "[N]"
			}
		} else {
			yesLabel = yesText
			noLabel = noText
		}
	}

	yStyle := unselectedBtn
	nStyle := unselectedBtn
	if yesSelected {
		yStyle = selectedBtn
	} else {
		nStyle = selectedBtn
	}

	totalW := lipgloss.Width(yesLabel) + gapW + lipgloss.Width(noLabel)
	if totalW > width {
		return ds.PrimaryText.Render(padRightTextWithIcons(yesLabel+" "+noLabel, width, t.Icons))
	}

	leftPad := (width - totalW) / 2
	rightPad := width - totalW - leftPad

	var b strings.Builder
	if leftPad > 0 {
		b.WriteString(ds.Surface.Render(strings.Repeat(" ", leftPad)))
	}
	b.WriteString(yStyle.Render(yesLabel))
	if gapW > 0 {
		b.WriteString(ds.Surface.Render(strings.Repeat(" ", gapW)))
	}
	b.WriteString(nStyle.Render(noLabel))
	if rightPad > 0 {
		b.WriteString(ds.Surface.Render(strings.Repeat(" ", rightPad)))
	}
	return b.String()
}

// renderThemeRow renders a Crush-style picker row with 1-cell horizontal
// padding, optional fuzzy-match character highlighting, and a Primary/OnPrimary
// fill on the selected row. Under NO_COLOR, where color fills are disabled, a
// leading "> " marks the selected row so selection never relies on color.
func renderThemeRow(t theme.Theme, item ListItem, matchedIndexes []int, selected bool, width int, hideInfo bool) string {
	if width <= 0 {
		return ""
	}
	ds := t.Dialog
	rowStyle := ds.NormalRow
	infoStyle := ds.NormalRowInfo
	matchStyle := ds.NormalRowMatch
	if selected {
		rowStyle = ds.SelectedRow
		infoStyle = ds.SelectedRowInfo
		matchStyle = ds.SelectedRowMatch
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

	var b strings.Builder
	if leftPad != "" {
		b.WriteString(rowStyle.Render(leftPad))
	}
	b.WriteString(renderThemeLabelWithHighlights(trimmedLabel, matchedIndexes, rowStyle, matchStyle, t.IsNoColor()))
	if gapW > 0 {
		b.WriteString(rowStyle.Render(strings.Repeat(" ", gapW)))
	}
	b.WriteString(infoRendered)
	if rightPad != "" {
		b.WriteString(rowStyle.Render(rightPad))
	}
	return b.String()
}

func renderThemeLabelWithHighlights(label string, matchedRuneIndexes []int, baseStyle, matchStyle lipgloss.Style, noColor bool) string {
	if noColor || len(matchedRuneIndexes) == 0 || label == "" {
		return baseStyle.Render(label)
	}
	matchSet := make(map[int]struct{}, len(matchedRuneIndexes))
	for _, idx := range matchedRuneIndexes {
		matchSet[idx] = struct{}{}
	}

	runes := []rune(label)
	var b strings.Builder
	segStart := 0
	_, inMatch := matchSet[0]
	for i := 1; i <= len(runes); i++ {
		_, curMatch := matchSet[i]
		if i == len(runes) || curMatch != inMatch {
			seg := string(runes[segStart:i])
			if inMatch {
				b.WriteString(matchStyle.Render(seg))
			} else {
				b.WriteString(baseStyle.Render(seg))
			}
			segStart = i
			inMatch = curMatch
		}
	}
	return b.String()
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
	if e.kind != themeEntryNew && strings.EqualFold(e.name, tp.currentName) {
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

func (tp ThemePicker) bodyPlan() []themeBodyRow {
	if len(tp.visible) == 0 {
		return nil
	}
	rows := make([]themeBodyRow, 0, len(tp.visible)+4)
	hasNew := false
	hasSystem := false
	hasUser := false

	for i, v := range tp.visible {
		switch v.entry.kind {
		case themeEntryNew:
			hasNew = true
			rows = append(rows, themeBodyRow{kind: themeBodyRowItem, visIdx: i})
		case themeEntrySystem:
			if !hasSystem {
				if hasNew {
					rows = append(rows, themeBodyRow{kind: themeBodyRowSpacer})
				}
				rows = append(rows, themeBodyRow{kind: themeBodyRowHeader, title: themeSystemSection})
				hasSystem = true
			}
			rows = append(rows, themeBodyRow{kind: themeBodyRowItem, visIdx: i})
		case themeEntryUser:
			if !hasUser {
				if hasNew || hasSystem {
					rows = append(rows, themeBodyRow{kind: themeBodyRowSpacer})
				}
				rows = append(rows, themeBodyRow{kind: themeBodyRowHeader, title: themeUserSection})
				hasUser = true
			}
			rows = append(rows, themeBodyRow{kind: themeBodyRowItem, visIdx: i})
		}
	}
	return rows
}

func (tp ThemePicker) totalBodyLines() int {
	return len(tp.bodyPlan())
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

	plan := tp.bodyPlan()
	totalBody := len(plan)
	if totalBody <= bodyH {
		tp.offset = 0
		return
	}

	rowIdx := 0
	for i, brow := range plan {
		if brow.kind == themeBodyRowItem && brow.visIdx == tp.cursor {
			rowIdx = i
			break
		}
	}

	// Keep the section header immediately above the first item of a section
	// visible when scrolling up onto it.
	if tp.cursor == 0 {
		tp.offset = 0
	} else {
		headerRow := rowIdx
		if rowIdx > 0 && plan[rowIdx-1].kind == themeBodyRowHeader && bodyH >= 2 {
			headerRow = rowIdx - 1
		}
		if headerRow < tp.offset {
			tp.offset = headerRow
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

func (tp *ThemePicker) selectByName(name string) bool {
	if name == "" {
		return false
	}
	for i, row := range tp.visible {
		if row.entry.kind != themeEntryNew && strings.EqualFold(row.entry.name, name) {
			tp.cursor = i
			return true
		}
	}
	return false
}

func (tp *ThemePicker) selectFirstTheme() {
	for i, row := range tp.visible {
		if row.entry.kind != themeEntryNew {
			tp.cursor = i
			return
		}
	}
	tp.cursor = 0
}

func (tp *ThemePicker) rebuildVisible() {
	tp.ensureSystemEntries()
	query := strings.TrimSpace(sanitizeLine(tp.input.Value()))
	all := make([]themeEntry, 0, 1+len(tp.systemEntries)+len(tp.userEntries))
	all = append(all, newThemeActionEntry())
	all = append(all, tp.systemEntries...)
	all = append(all, tp.userEntries...)

	if query == "" {
		tp.visible = make([]themeVisibleRow, len(all))
		for i, e := range all {
			tp.visible[i] = themeVisibleRow{entry: e}
		}
		return
	}

	rows := make([]themeVisibleRow, 0, len(all))
	for _, e := range all {
		if matched, idxs := fuzzyMatchThemeEntry(query, e, tp.theme.IsASCII()); matched {
			rows = append(rows, themeVisibleRow{
				entry:          e,
				matchedIndexes: idxs,
			})
		}
	}
	tp.visible = rows
}

func fuzzyMatchThemeEntry(query string, e themeEntry, ascii bool) (bool, []int) {
	label := e.displayName
	if ascii {
		label = e.asciiDisplayName
	}

	// 1. Try matching the displayed label directly for exact highlight indices.
	if matches := fuzzy.Find(query, []string{label}); len(matches) > 0 {
		return true, byteIndexesToRuneIndexes(label, matches[0].MatchedIndexes)
	}
	// 2. Try matching the ASCII-transliterated display name (so "rose" matches
	//    "Rosé Pine" with matching rune highlights).
	if e.asciiDisplayName != label {
		if matches := fuzzy.Find(query, []string{e.asciiDisplayName}); len(matches) > 0 {
			return true, byteIndexesToRuneIndexes(e.asciiDisplayName, matches[0].MatchedIndexes)
		}
	}
	// 3. Fall back to canonical ID (no highlight offsets on display label).
	if matches := fuzzy.Find(query, []string{e.name}); len(matches) > 0 {
		return true, nil
	}
	return false, nil
}

func byteIndexesToRuneIndexes(s string, byteIdxs []int) []int {
	if len(byteIdxs) == 0 {
		return nil
	}
	out := make([]int, 0, len(byteIdxs))
	for _, bi := range byteIdxs {
		if bi < 0 || bi >= len(s) {
			continue
		}
		out = append(out, utf8.RuneCountInString(s[:bi]))
	}
	return out
}
