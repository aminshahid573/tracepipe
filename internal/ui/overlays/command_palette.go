package overlays

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/sahilm/fuzzy"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	commandPaletteMaxWidth  = DefaultDialogMaxWidth
	commandPaletteMaxHeight = 22
	commandPaletteCharLimit = 128

	commandPaletteTitle       = "Commands"
	commandPaletteInputPrompt = "> "
	commandPalettePlaceholder = "Type to filter"

	commandPaletteMinBorderedW = 6
	commandPaletteMinBorderedH = 4
	commandPaletteMinShortcutW = 10
)

// PaletteCommand describes one executable entry in CommandPalette.
type PaletteCommand struct {
	// ID uniquely identifies the command returned to the parent in PaletteActionMsg.
	ID string

	// Name is the user-facing command label searched by fuzzy matching.
	Name string

	// Shortcut is the optional right-aligned shortcut hint (for example "/", "e", "ctrl+t").
	Shortcut string

	// ShortcutKeys optionally overrides the key strings matched for direct
	// shortcut execution while the palette is open. When empty, Shortcut is used.
	ShortcutKeys []string
}

// PaletteActionMsg is emitted via tea.Cmd when the user executes a command
// from CommandPalette (via enter or a direct shortcut).
type PaletteActionMsg struct {
	ID string
}

// PaletteCloseMsg is emitted via tea.Cmd when the user dismisses
// CommandPalette with esc.
type PaletteCloseMsg struct{}

type paletteEntry struct {
	cmd           PaletteCommand
	cleanName     string
	cleanShortcut string
	directKeys    []string
}

type paletteVisibleRow struct {
	entryIdx       int
	matchedIndexes []int
}

type paletteCommandSource []paletteEntry

func (s paletteCommandSource) String(i int) string { return s[i].cleanName }
func (s paletteCommandSource) Len() int            { return len(s) }

// CommandPalette is a standalone Crush-style fuzzy command palette modal.
//
// It owns its filter input, fuzzy match state, selection, and scroll offset;
// receives WindowSizeMsg, KeyPressMsg, and PasteMsg via Update; and emits
// PaletteActionMsg or PaletteCloseMsg to its parent.
type CommandPalette struct {
	termW         int
	termH         int
	theme         theme.Theme
	input         textinput.Model
	entries       []paletteEntry
	visible       []paletteVisibleRow
	cursor        int
	offset        int
	pendingAction string
	pendingClose  bool
}

// NewCommandPalette creates a CommandPalette styled for light or dark mode.
func NewCommandPalette(isDark bool) CommandPalette {
	return NewCommandPaletteWithTheme(theme.Default(isDark))
}

// NewCommandPaletteWithTheme creates a CommandPalette styled with t.
func NewCommandPaletteWithTheme(t theme.Theme) CommandPalette {
	ti := textinput.New()
	ti.Prompt = commandPaletteInputPrompt
	ti.Placeholder = commandPalettePlaceholder
	ti.CharLimit = commandPaletteCharLimit
	ti.SetVirtualCursor(false)

	cp := CommandPalette{
		input: ti,
	}
	cp.SetTheme(t)
	return cp
}

// SetDark updates the palette's light/dark theme.
func (cp *CommandPalette) SetDark(isDark bool) {
	cp.SetTheme(theme.Default(isDark).WithASCII(cp.theme.IsASCII()))
}

// SetTheme updates the palette's cached theme and filter input styles.
func (cp *CommandPalette) SetTheme(t theme.Theme) {
	cp.theme = t
	cp.input.SetStyles(t.Dialog.PaletteInput)
}

// SetSize updates the host terminal dimensions and keeps the selection visible.
func (cp *CommandPalette) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	cp.termW = termW
	cp.termH = termH
	cp.ensureVisible()
}

// Open initializes the palette with commands, clears the filter query, selects
// the first command, scrolls to top, and focuses the input.
func (cp *CommandPalette) Open(commands []PaletteCommand) tea.Cmd {
	entries := make([]paletteEntry, 0, len(commands))
	for _, cmd := range commands {
		cleanName := sanitizeLine(cmd.Name)
		cleanShortcut := sanitizeLine(cmd.Shortcut)
		if cmd.ID == "" && cleanName == "" {
			continue
		}
		var keys []string
		if len(cmd.ShortcutKeys) > 0 {
			keys = make([]string, 0, len(cmd.ShortcutKeys))
			for _, k := range cmd.ShortcutKeys {
				if trimmed := strings.TrimSpace(k); trimmed != "" {
					keys = append(keys, trimmed)
				}
			}
		} else if cleanShortcut != "" {
			keys = []string{cleanShortcut}
		}
		entries = append(entries, paletteEntry{
			cmd:           cmd,
			cleanName:     cleanName,
			cleanShortcut: cleanShortcut,
			directKeys:    keys,
		})
	}

	cp.entries = entries
	cp.pendingAction = ""
	cp.pendingClose = false
	cp.input.SetValue("")
	cp.input.CursorEnd()
	cmd := cp.input.Focus()

	cp.rebuildVisible()
	cp.cursor = 0
	cp.offset = 0
	cp.ensureVisible()
	return cmd
}

// Close blurs the filter text input.
func (cp *CommandPalette) Close() {
	cp.pendingAction = ""
	cp.pendingClose = false
	cp.input.Blur()
}

// ConsumeAction returns and clears the action ID triggered by the most recent
// Update call, allowing parent models to execute commands synchronously when
// desired while Update also emits PaletteActionMsg via tea.Cmd.
func (cp *CommandPalette) ConsumeAction() (string, bool) {
	if cp.pendingAction == "" {
		return "", false
	}
	id := cp.pendingAction
	cp.pendingAction = ""
	return id, true
}

// ConsumeClose returns and clears whether the most recent Update call
// dismissed the palette via esc.
func (cp *CommandPalette) ConsumeClose() bool {
	if !cp.pendingClose {
		return false
	}
	cp.pendingClose = false
	return true
}

// Focus focuses the filter text input.
func (cp *CommandPalette) Focus() tea.Cmd {
	return cp.input.Focus()
}

// Update handles Bubble Tea messages for the command palette component.
func (cp CommandPalette) Update(msg tea.Msg) (CommandPalette, tea.Cmd) {
	cp.pendingAction = ""
	cp.pendingClose = false

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		cp.SetSize(msg.Width, msg.Height)
		return cp, nil

	case tea.PasteMsg:
		return cp.updateInput(msg)

	case tea.KeyPressMsg:
		ks := msg.String()
		switch ks {
		case "esc":
			cp.pendingClose = true
			return cp, func() tea.Msg { return PaletteCloseMsg{} }

		case "enter":
			cmd, ok := cp.SelectedCommand()
			if !ok {
				return cp, nil
			}
			id := cmd.ID
			cp.pendingAction = id
			return cp, func() tea.Msg { return PaletteActionMsg{ID: id} }

		case "up", "ctrl+p", "ctrl+k":
			cp.MoveUp(1)
			return cp, nil

		case "down", "ctrl+n", "ctrl+j":
			cp.MoveDown(1)
			return cp, nil

		case "pgup":
			cp.PageUp()
			return cp, nil

		case "pgdown":
			cp.PageDown()
			return cp, nil

		case "home":
			cp.GotoTop()
			return cp, nil

		case "end":
			cp.GotoBottom()
			return cp, nil
		}

		if id, ok := cp.matchDirectShortcut(ks); ok {
			cp.pendingAction = id
			return cp, func() tea.Msg { return PaletteActionMsg{ID: id} }
		}

		return cp.updateInput(msg)
	}

	return cp, nil
}

func (cp CommandPalette) updateInput(msg tea.Msg) (CommandPalette, tea.Cmd) {
	prev := cp.input.Value()
	var cmd tea.Cmd
	cp.input, cmd = cp.input.Update(msg)
	if cp.input.Value() != prev {
		cp.rebuildVisible()
		cp.cursor = 0
		cp.offset = 0
		cp.ensureVisible()
	}
	return cp, cmd
}

// matchDirectShortcut implements the documented shortcut rule while the
// palette is open:
//   - Plain letters (including "q") and "space" always type into the filter.
//   - Non-text / modifier chord shortcuts (ctrl+..., alt+..., f1-f20, etc.)
//     execute directly regardless of query.
//   - Non-letter single-key shortcuts "1"-"4", "/", and "?" execute directly
//     when the filter query is empty.
func (cp CommandPalette) matchDirectShortcut(keyStr string) (string, bool) {
	if !isEligibleDirectShortcut(keyStr, cp.input.Value() == "") {
		return "", false
	}
	for _, entry := range cp.entries {
		for _, k := range entry.directKeys {
			if k == keyStr {
				return entry.cmd.ID, true
			}
		}
	}
	return "", false
}

func isEligibleDirectShortcut(keyStr string, queryEmpty bool) bool {
	if keyStr == "" || keyStr == "q" || keyStr == "Q" || keyStr == "space" || keyStr == "enter" || keyStr == "esc" {
		return false
	}
	if queryEmpty {
		switch keyStr {
		case "1", "2", "3", "4", "/", "?":
			return true
		}
	}
	if isFunctionKey(keyStr) {
		return true
	}
	// Modifier chords (ctrl+..., alt+..., super+..., etc.), excluding shift+<single rune>
	// which is ordinary uppercase text input.
	if strings.Contains(keyStr, "+") {
		if strings.HasPrefix(keyStr, "shift+") {
			rest := strings.TrimPrefix(keyStr, "shift+")
			if utf8.RuneCountInString(rest) == 1 {
				return false
			}
		}
		return true
	}
	return false
}

func isFunctionKey(keyStr string) bool {
	if len(keyStr) < 2 || len(keyStr) > 3 || (keyStr[0] != 'f' && keyStr[0] != 'F') {
		return false
	}
	for i := 1; i < len(keyStr); i++ {
		if keyStr[i] < '0' || keyStr[i] > '9' {
			return false
		}
	}
	return true
}

// MoveUp moves the selection up by n rows and reports whether it moved.
// A single-step move from row 0 wraps around to the last row.
func (cp *CommandPalette) MoveUp(n int) bool {
	if n <= 0 || len(cp.visible) <= 1 {
		return false
	}
	prev := cp.cursor
	if n == 1 && cp.cursor <= 0 {
		cp.cursor = len(cp.visible) - 1
	} else {
		cp.cursor -= n
		if cp.cursor < 0 {
			cp.cursor = 0
		}
	}
	cp.ensureVisible()
	return cp.cursor != prev
}

// MoveDown moves the selection down by n rows and reports whether it moved.
// A single-step move from the last row wraps around to row 0.
func (cp *CommandPalette) MoveDown(n int) bool {
	if n <= 0 || len(cp.visible) <= 1 {
		return false
	}
	prev := cp.cursor
	if n == 1 && cp.cursor >= len(cp.visible)-1 {
		cp.cursor = 0
	} else {
		cp.cursor += n
		if cp.cursor >= len(cp.visible) {
			cp.cursor = len(cp.visible) - 1
		}
	}
	cp.ensureVisible()
	return cp.cursor != prev
}

// PageUp moves up by one visible body page (at least 1 row) without wrapping.
func (cp *CommandPalette) PageUp() bool {
	if len(cp.visible) == 0 || cp.cursor <= 0 {
		return false
	}
	step := cp.bodyHeight()
	if step < 1 {
		step = 1
	}
	prev := cp.cursor
	cp.cursor -= step
	if cp.cursor < 0 {
		cp.cursor = 0
	}
	cp.ensureVisible()
	return cp.cursor != prev
}

// PageDown moves down by one visible body page (at least 1 row) without wrapping.
func (cp *CommandPalette) PageDown() bool {
	if len(cp.visible) == 0 || cp.cursor >= len(cp.visible)-1 {
		return false
	}
	step := cp.bodyHeight()
	if step < 1 {
		step = 1
	}
	prev := cp.cursor
	cp.cursor += step
	if cp.cursor >= len(cp.visible) {
		cp.cursor = len(cp.visible) - 1
	}
	cp.ensureVisible()
	return cp.cursor != prev
}

// GotoTop jumps to the first visible command row.
func (cp *CommandPalette) GotoTop() bool {
	if len(cp.visible) == 0 || cp.cursor == 0 {
		return false
	}
	cp.cursor = 0
	cp.ensureVisible()
	return true
}

// GotoBottom jumps to the last visible command row.
func (cp *CommandPalette) GotoBottom() bool {
	if len(cp.visible) == 0 || cp.cursor == len(cp.visible)-1 {
		return false
	}
	cp.cursor = len(cp.visible) - 1
	cp.ensureVisible()
	return true
}

// Query returns the current filter input text.
func (cp CommandPalette) Query() string {
	return cp.input.Value()
}

// Cursor returns the currently highlighted visible row index.
func (cp CommandPalette) Cursor() int {
	return cp.cursor
}

// Offset returns the current top visible row index.
func (cp CommandPalette) Offset() int {
	return cp.offset
}

// VisibleCount returns the number of currently matching commands.
func (cp CommandPalette) VisibleCount() int {
	return len(cp.visible)
}

// SelectedCommand returns the currently highlighted command, or false when no
// commands match.
func (cp CommandPalette) SelectedCommand() (PaletteCommand, bool) {
	if len(cp.visible) == 0 || cp.cursor < 0 || cp.cursor >= len(cp.visible) {
		return PaletteCommand{}, false
	}
	idx := cp.visible[cp.cursor].entryIdx
	if idx < 0 || idx >= len(cp.entries) {
		return PaletteCommand{}, false
	}
	return cp.entries[idx].cmd, true
}

// VisibleCommand returns the command at visible index i, or false if out of range.
func (cp CommandPalette) VisibleCommand(i int) (PaletteCommand, bool) {
	if i < 0 || i >= len(cp.visible) {
		return PaletteCommand{}, false
	}
	idx := cp.visible[i].entryIdx
	if idx < 0 || idx >= len(cp.entries) {
		return PaletteCommand{}, false
	}
	return cp.entries[idx].cmd, true
}

// MatchedIndexes returns a copy of the matched byte offsets into Name for
// visible row i, or nil when empty or out of range.
func (cp CommandPalette) MatchedIndexes(i int) []int {
	if i < 0 || i >= len(cp.visible) || len(cp.visible[i].matchedIndexes) == 0 {
		return nil
	}
	out := make([]int, len(cp.visible[i].matchedIndexes))
	copy(out, cp.visible[i].matchedIndexes)
	return out
}

// Layout returns the computed cell geometry for the current terminal size.
func (cp CommandPalette) Layout() DialogLayout {
	return cp.resolveLayout()
}

// View renders the command palette modal string for standalone usage.
func (cp CommandPalette) View() string {
	content, _, _, _ := cp.Render()
	return content
}

// PlainText renders an unstyled summary for zero-size fallback views.
func (cp CommandPalette) PlainText() string {
	var b strings.Builder
	b.WriteString(commandPaletteTitle + "\n")
	fmt.Fprintf(&b, "> %s\n\n", sanitizeLine(cp.input.Value()))
	if len(cp.visible) == 0 {
		b.WriteString("  " + DefaultEmptyListMessage + "\n")
	} else {
		for i, row := range cp.visible {
			entry := cp.entries[row.entryIdx]
			prefix := "  "
			if i == cp.cursor {
				prefix = "> "
			}
			if entry.cleanShortcut != "" {
				fmt.Fprintf(&b, "%s%s  (%s)\n", prefix, entry.cleanName, entry.cleanShortcut)
			} else {
				fmt.Fprintf(&b, "%s%s\n", prefix, entry.cleanName)
			}
		}
	}
	ic := cp.theme.Icons
	b.WriteString("\nenter confirm" + ic.Sep + "esc exit" + ic.Sep + ic.ArrowUp + "/" + ic.ArrowDown + " choose")
	return b.String()
}

// Render draws the centered command palette modal and returns its styled
// content, top-left (x, y) placement, and translated terminal cursor. Every
// cell carries an explicit theme background (unless NO_COLOR is active).
func (cp CommandPalette) Render() (content string, x, y int, cursor *tea.Cursor) {
	if cp.termW <= 0 || cp.termH <= 0 {
		return "", 0, 0, nil
	}

	lay := cp.resolveLayout()
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}

	offset := cp.offset
	maxOff := max(len(cp.visible)-lay.BodyH, 0)
	if offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}

	var body []string
	if lay.BodyH > 0 {
		if len(cp.visible) == 0 {
			body = RenderList(cp.theme, nil, 0, 0, lay.BodyW, lay.BodyH, DefaultEmptyListMessage)
		} else {
			items := make([]ListItem, len(cp.visible))
			for i, row := range cp.visible {
				e := cp.entries[row.entryIdx]
				items[i] = ListItem{Label: e.cleanName, Info: e.cleanShortcut}
			}
			hideShortcuts := lay.BodyW < commandPaletteMinShortcutW ||
				ShouldHideInfoColumn(items, lay.BodyW, DefaultInfoMaxPercent)

			blank := cp.theme.Dialog.Surface.Render(strings.Repeat(" ", lay.BodyW))
			body = make([]string, lay.BodyH)
			for i := 0; i < lay.BodyH; i++ {
				idx := offset + i
				if idx < len(cp.visible) {
					row := cp.visible[idx]
					e := cp.entries[row.entryIdx]
					body[i] = renderPaletteRow(
						cp.theme,
						e.cleanName,
						e.cleanShortcut,
						row.matchedIndexes,
						idx == cp.cursor,
						lay.BodyW,
						hideShortcuts,
					)
				} else {
					body[i] = blank
				}
			}
		}
	}

	ic := cp.theme.Icons
	inputLine, inCur := cp.renderInputLine(lay.InputW)
	hints := []Hint{
		{Key: "enter", Desc: "confirm"},
		{Key: "esc", Desc: "exit"},
		{Key: ic.ArrowUp + "/" + ic.ArrowDown, Desc: "choose"},
	}

	return RenderDialog(cp.theme, lay, DialogSpec{
		Title:        commandPaletteTitle,
		InputLine:    inputLine,
		InputCursor:  inCur,
		BodyLines:    body,
		ScrollTotal:  len(cp.visible),
		ScrollOffset: offset,
		Hints:        hints,
		MaxWidth:     commandPaletteMaxWidth,
		MaxHeight:    commandPaletteMaxHeight,
	})
}

// renderPaletteRow renders a single command row to exactly width cells.
// Selected rows fill with Primary/OnPrimary (plus a "> " marker under NO_COLOR
// so selection never relies on color alone). Matched fuzzy characters are
// highlighted with NormalRowMatch/SelectedRowMatch. Shortcuts are right-aligned
// in FgMostSubtle, capped at half the inner row, and hidden when hideShortcut
// is true.
func renderPaletteRow(
	t theme.Theme,
	name, shortcut string,
	matchedBytes []int,
	selected bool,
	width int,
	hideShortcut bool,
) string {
	if width <= 0 {
		return ""
	}
	ds := t.Dialog
	rowStyle := ds.NormalRow
	matchStyle := ds.NormalRowMatch
	infoStyle := ds.NormalRowInfo
	if selected {
		rowStyle = ds.SelectedRow
		matchStyle = ds.SelectedRowMatch
		infoStyle = ds.SelectedRowInfo
	}

	info := ""
	if !hideShortcut {
		info = shortcut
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
	labelRendered, labelW := renderHighlightedLabel(name, matchedBytes, labelAvail, rowStyle, matchStyle, t.Icons)
	gapW := innerW - labelW - infoW
	if gapW < 0 {
		gapW = 0
	}

	var b strings.Builder
	if leftPad != "" {
		b.WriteString(rowStyle.Render(leftPad))
	}
	b.WriteString(labelRendered)
	if gapW > 0 {
		b.WriteString(rowStyle.Render(strings.Repeat(" ", gapW)))
	}
	b.WriteString(infoRendered)
	if rightPad != "" {
		b.WriteString(rowStyle.Render(rightPad))
	}
	return b.String()
}

// renderHighlightedLabel truncates label to at most maxW terminal cells using
// ic's ellipsis (never wrapping) and highlights runes whose byte offsets appear
// in matchedBytes.
func renderHighlightedLabel(
	label string,
	matchedBytes []int,
	maxW int,
	baseStyle, matchStyle lipgloss.Style,
	ic theme.Icons,
) (string, int) {
	if maxW <= 0 || label == "" {
		return "", 0
	}

	fullW := lipgloss.Width(label)
	truncated := fullW > maxW
	visible := label
	suffix := ""

	if truncated {
		ellip := ic.Ellipsis
		ew := lipgloss.Width(ellip)
		if ew <= 0 {
			ellip = "."
			ew = 1
		}
		if maxW <= ew {
			trimmed := ic.Truncate(label, maxW)
			return baseStyle.Render(trimmed), lipgloss.Width(trimmed)
		}
		visible = lipgloss.NewStyle().MaxWidth(maxW - ew).TabWidth(1).Render(label)
		suffix = ellip
	}

	visW := lipgloss.Width(visible) + lipgloss.Width(suffix)
	if len(matchedBytes) == 0 {
		return baseStyle.Render(visible + suffix), visW
	}

	// Highlight runes in visible whose byte offsets are present in matchedBytes.
	// sahilm/fuzzy produces matchedBytes sorted strictly ascending.
	var b strings.Builder
	var seg strings.Builder
	inMatch := false
	mi := 0

	flush := func() {
		if seg.Len() == 0 {
			return
		}
		if inMatch {
			b.WriteString(matchStyle.Render(seg.String()))
		} else {
			b.WriteString(baseStyle.Render(seg.String()))
		}
		seg.Reset()
	}

	for byteIdx, r := range visible {
		for mi < len(matchedBytes) && matchedBytes[mi] < byteIdx {
			mi++
		}
		matched := mi < len(matchedBytes) && matchedBytes[mi] == byteIdx && !unicode.IsControl(r)
		if seg.Len() > 0 && matched != inMatch {
			flush()
		}
		inMatch = matched
		seg.WriteRune(r)
	}
	flush()

	if suffix != "" {
		b.WriteString(baseStyle.Render(suffix))
	}
	return b.String(), visW
}

func (cp CommandPalette) renderInputLine(width int) (string, *tea.Cursor) {
	if width <= 0 {
		return "", nil
	}
	ds := cp.theme.Dialog
	ti := cp.input
	promptW := lipgloss.Width(ti.Prompt)
	if width <= promptW+1 {
		return ds.PrimaryText.Render(padRightTextWithIcons(sanitizeLine(ti.Prompt+ti.Value()), width, cp.theme.Icons)), nil
	}

	// textinput renders Prompt + (Width + 1) cells; reserve 1 cell for the cursor slot.
	ti.SetWidth(width - promptW - 1)
	line := ti.View()
	line = fitLineToSurface(line, width, ds.Surface)
	return line, ti.Cursor()
}

// resolveLayout computes the M5.6 command palette geometry:
//   - width  = min(70, termW - 2), clamped >= 0
//   - height = min(22, termH), clamped >= 0
//   - list height = height minus border, padding, header, input, blank lines, and footer
//   - scrollbar takes 1 column only when visible items exceed list height
//   - centered within termW x termH
func (cp CommandPalette) resolveLayout() DialogLayout {
	return computeCommandPaletteLayout(cp.termW, cp.termH, len(cp.visible))
}

func computeCommandPaletteLayout(termW, termH, totalItems int) DialogLayout {
	if termW <= 0 || termH <= 0 {
		return DialogLayout{}
	}
	if totalItems < 0 {
		totalItems = 0
	}

	boxW := min(commandPaletteMaxWidth, termW-2)
	boxH := min(commandPaletteMaxHeight, termH)
	if boxW <= 0 || boxH <= 0 {
		return DialogLayout{}
	}

	x := (termW - boxW) / 2
	y := (termH - boxH) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}

	// Ultra-tiny fallback: drop border so cramped dimensions never go negative.
	if boxW < commandPaletteMinBorderedW || boxH < commandPaletteMinBorderedH {
		bodyH := boxH - 1 // header line
		showInput := false
		if bodyH >= 2 {
			showInput = true
			bodyH--
		}
		if bodyH < 0 {
			bodyH = 0
		}
		showScroll := totalItems > bodyH && boxW >= 4 && bodyH > 0
		bodyW := boxW
		if showScroll {
			bodyW--
		}
		return DialogLayout{
			Bordered:      false,
			BoxW:          boxW,
			BoxH:          boxH,
			InnerW:        boxW,
			ContentW:      boxW,
			InputW:        boxW,
			BodyW:         bodyW,
			BodyH:         bodyH,
			ShowInput:     showInput,
			ShowScrollbar: showScroll,
			X:             x,
			Y:             y,
			InputRowY:     1,
		}
	}

	innerW := boxW - 2
	framePadX := 0
	if innerW >= 14 {
		framePadX = 1
	}
	contentW := innerW - 2*framePadX

	availInner := boxH - 2 // exclude top & bottom border
	showInput := availInner >= 3
	showHints := availInner >= 4

	fixed := 1 // header ("Commands")
	if showInput {
		fixed++
	}
	if showHints {
		fixed++
	}

	// Keep blank lines and Padding(1, 1) whenever height allows, shedding
	// vertical frame padding first and internal blank lines next on short
	// terminals while preserving at least 1 list row.
	const minBody = 1
	showTitleGap := false
	showInputGap := false
	showHintsGap := false
	framePadY := 0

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
	if availInner-fixed >= minBody+2 {
		framePadY = 1
		fixed += 2
	}

	bodyH := availInner - fixed
	if bodyH < 0 {
		bodyH = 0
	}

	showScroll := totalItems > bodyH && contentW >= 6 && bodyH > 0
	bodyW := contentW
	if showScroll {
		bodyW--
	}

	inputRowY := 1 + framePadY + 1 // top border + top padding + header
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

func (cp CommandPalette) bodyHeight() int {
	return cp.resolveLayout().BodyH
}

func (cp *CommandPalette) ensureVisible() {
	if len(cp.visible) == 0 {
		cp.cursor = 0
		cp.offset = 0
		return
	}
	if cp.cursor < 0 {
		cp.cursor = 0
	}
	if cp.cursor >= len(cp.visible) {
		cp.cursor = len(cp.visible) - 1
	}
	bodyH := cp.bodyHeight()
	if bodyH <= 0 {
		cp.offset = 0
		return
	}
	if cp.cursor < cp.offset {
		cp.offset = cp.cursor
	}
	if cp.cursor >= cp.offset+bodyH {
		cp.offset = cp.cursor - bodyH + 1
	}
	maxOff := max(len(cp.visible)-bodyH, 0)
	if cp.offset > maxOff {
		cp.offset = maxOff
	}
	if cp.offset < 0 {
		cp.offset = 0
	}
}

func (cp *CommandPalette) rebuildVisible() {
	if len(cp.entries) == 0 {
		cp.visible = nil
		return
	}
	query := sanitizeLine(cp.input.Value())
	if query == "" {
		rows := make([]paletteVisibleRow, len(cp.entries))
		for i := range cp.entries {
			rows[i] = paletteVisibleRow{entryIdx: i}
		}
		cp.visible = rows
		return
	}

	matches := fuzzy.FindFrom(query, paletteCommandSource(cp.entries))
	rows := make([]paletteVisibleRow, len(matches))
	for i, m := range matches {
		idxCopy := make([]int, len(m.MatchedIndexes))
		copy(idxCopy, m.MatchedIndexes)
		rows[i] = paletteVisibleRow{
			entryIdx:       m.Index,
			matchedIndexes: idxCopy,
		}
	}
	cp.visible = rows
}
