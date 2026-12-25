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
	themeEditorMaxWidth      = 74
	themeEditorMaxHeight     = 24
	themeEditorNameMaxWidth  = 60
	themeEditorNameCharLimit = 64
	themeEditorHexCharLimit  = 16

	themeEditorNewTitle    = "New Theme"
	themeEditorDeleteTitle = "Delete Theme"
	themeEditorNamePrompt  = "> "
	themeEditorNameSuggest = "my-theme"
	themeEditorInvalidHex  = "Invalid hex color: use #rgb or #rrggbb"
)

// ThemeEditorStage identifies the active screen inside ThemeEditor.
type ThemeEditorStage uint8

const (
	// ThemeEditorStageName prompts for a new custom theme slug.
	ThemeEditorStageName ThemeEditorStage = iota
	// ThemeEditorStageEdit edits the 20 grouped Palette color roles with live preview.
	ThemeEditorStageEdit
	// ThemeEditorStageConfirmDelete confirms deleting an existing custom theme.
	ThemeEditorStageConfirmDelete
)

type editorBodyRowKind uint8

const (
	editorBodyRowSpacer editorBodyRowKind = iota
	editorBodyRowHeader
	editorBodyRowRole
)

type editorBodyRow struct {
	kind    editorBodyRowKind
	title   string
	roleIdx int
}

// ThemeEditor is a standalone Crush-style modal dialog for creating, editing,
// and deleting user custom themes. It never performs filesystem I/O directly;
// callers execute atomic saves/deletes in tea.Cmd and feed results back.
type ThemeEditor struct {
	termW            int
	termH            int
	theme            theme.Theme
	stage            ThemeEditorStage
	isNew            bool
	existingNames    map[string]struct{}
	nameInput        textinput.Model
	hexInput         textinput.Model
	errText          string
	invalidHex       bool
	saving           bool
	deleting         bool
	confirmDeleteYes bool

	palette theme.Palette
	specs   []theme.RoleSpec
	cursor  int
	offset  int

	selectedBtn   lipgloss.Style
	unselectedBtn lipgloss.Style
	errStyle      lipgloss.Style
	warnStyle     lipgloss.Style
	hexInputStyle textinput.Styles
}

// NewThemeEditor creates a ThemeEditor styled for light or dark mode.
func NewThemeEditor(isDark bool) ThemeEditor {
	return NewThemeEditorWithTheme(theme.Default(isDark))
}

// NewThemeEditorWithTheme creates a ThemeEditor styled with t.
func NewThemeEditorWithTheme(t theme.Theme) ThemeEditor {
	ni := textinput.New()
	ni.Prompt = themeEditorNamePrompt
	ni.Placeholder = themeEditorNameSuggest
	ni.CharLimit = themeEditorNameCharLimit
	ni.SetVirtualCursor(false)

	hi := textinput.New()
	hi.Prompt = ""
	hi.Placeholder = "#RRGGBB"
	hi.CharLimit = themeEditorHexCharLimit
	hi.SetVirtualCursor(false)

	te := ThemeEditor{
		nameInput: ni,
		hexInput:  hi,
		specs:     theme.RoleSpecs(),
		palette:   theme.ClonePalette(t.Palette, "custom"),
	}
	te.SetTheme(t)
	return te
}

// SetDark updates the editor's default light/dark theme.
func (te *ThemeEditor) SetDark(isDark bool) {
	te.SetTheme(theme.Default(isDark).WithASCII(te.theme.IsASCII()).WithTransparent(te.theme.IsTransparent()))
}

// SetTheme updates the editor's cached theme and styles without disturbing
// in-progress edits or input values.
func (te *ThemeEditor) SetTheme(t theme.Theme) {
	te.theme = t
	te.nameInput.SetStyles(t.Dialog.Input)

	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		te.selectedBtn = plain
		te.unselectedBtn = plain
		te.errStyle = plain
		te.warnStyle = plain
		te.hexInputStyle = t.Dialog.Input
		te.hexInput.SetStyles(te.hexInputStyle)
		return
	}

	p := t.Palette
	te.selectedBtn = lipgloss.NewStyle().
		Foreground(p.OnPrimary).
		Background(p.Primary).
		Bold(true)
	te.unselectedBtn = t.On(p.FgBase, p.BgLessVisible)
	te.errStyle = t.Chrome.Error
	te.warnStyle = t.On(p.Warning, p.BgBase).Bold(true)

	hexStyle := t.Dialog.Input
	hexStyle.Focused.Text = t.On(p.FgBase, p.BgBase)
	if te.invalidHex {
		hexStyle.Focused.Text = t.On(p.Destructive, p.BgBase).Bold(true)
	}
	te.hexInputStyle = hexStyle
	te.hexInput.SetStyles(te.hexInputStyle)
}

// SetSize updates the host terminal dimensions and clamps the scroll window.
func (te *ThemeEditor) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	te.termW = termW
	te.termH = termH
	te.ensureVisible()
}

// OpenNew starts the "New Theme" flow seeded from base (falling back to
// tracepipe-conduit when base is NoColor). existingCustom prevents duplicate
// custom theme names.
func (te *ThemeEditor) OpenNew(base theme.Palette, existingCustom []theme.Theme) tea.Cmd {
	te.stage = ThemeEditorStageName
	te.isNew = true
	te.saving = false
	te.deleting = false
	te.confirmDeleteYes = false
	te.errText = ""
	te.invalidHex = false
	te.cursor = 0
	te.offset = 0
	te.palette = theme.ClonePalette(base, "")

	te.existingNames = make(map[string]struct{}, len(existingCustom))
	for _, ct := range existingCustom {
		if n := strings.ToLower(strings.TrimSpace(ct.Name())); n != "" {
			te.existingNames[n] = struct{}{}
		}
	}

	te.hexInput.Blur()
	te.nameInput.SetValue("")
	te.nameInput.CursorEnd()
	return te.nameInput.Focus()
}

// OpenEdit starts editing an existing custom theme palette directly in the
// grouped role editor.
func (te *ThemeEditor) OpenEdit(pal theme.Palette) tea.Cmd {
	te.stage = ThemeEditorStageEdit
	te.isNew = false
	te.saving = false
	te.deleting = false
	te.confirmDeleteYes = false
	te.errText = ""
	te.invalidHex = false
	te.cursor = 0
	te.offset = 0
	cloned := theme.ClonePalette(pal, pal.Name)
	if clean := sanitizeLine(pal.DisplayName); clean != "" {
		cloned.DisplayName = clean
	}
	te.palette = cloned
	te.nameInput.Blur()
	te.syncHexInput()
	te.ensureVisible()
	return te.hexInput.Focus()
}

// Close blurs all inputs and clears transient in-flight flags.
func (te *ThemeEditor) Close() {
	te.nameInput.Blur()
	te.hexInput.Blur()
	te.saving = false
	te.deleting = false
}

// Focus focuses the active stage's text input.
func (te *ThemeEditor) Focus() tea.Cmd {
	switch te.stage {
	case ThemeEditorStageName:
		return te.nameInput.Focus()
	case ThemeEditorStageEdit:
		if te.saving || te.deleting {
			return nil
		}
		return te.hexInput.Focus()
	default:
		return nil
	}
}

// Stage returns the current dialog stage.
func (te ThemeEditor) Stage() ThemeEditorStage { return te.stage }

// IsNew reports whether the editor is creating a brand new custom theme.
func (te ThemeEditor) IsNew() bool { return te.isNew }

// ThemeName returns the canonical slug of the custom theme being edited.
func (te ThemeEditor) ThemeName() string { return te.palette.Name }

// Palette returns a copy of the working Palette (single source of truth).
func (te ThemeEditor) Palette() theme.Palette { return te.palette }

// PreviewTheme builds a Theme from the working Palette preserving ASCII and
// transparent modes (and NO_COLOR when the host is in NO_COLOR? No: custom
// palette previews always reflect the edited palette, keeping ASCII and
// transparent flags intact).
func (te ThemeEditor) PreviewTheme() theme.Theme {
	return theme.Build(te.palette).WithASCII(te.theme.IsASCII()).WithTransparent(te.theme.IsTransparent())
}

// Cursor returns the currently selected role index in [0, len(specs)).
func (te ThemeEditor) Cursor() int { return te.cursor }

// Offset returns the top visible body row index in StageEdit.
func (te ThemeEditor) Offset() int { return te.offset }

// ErrText returns the current sanitized inline error message, if any.
func (te ThemeEditor) ErrText() string { return te.errText }

// HasInvalidHex reports whether the current role's hex input is invalid.
func (te ThemeEditor) HasInvalidHex() bool { return te.invalidHex }

// Saving reports whether an async save tea.Cmd is in flight.
func (te ThemeEditor) Saving() bool { return te.saving }

// Deleting reports whether an async delete tea.Cmd is in flight.
func (te ThemeEditor) Deleting() bool { return te.deleting }

// SelectedDelete reports whether "Delete" is selected in ConfirmDelete stage.
func (te ThemeEditor) SelectedDelete() bool { return te.confirmDeleteYes }

// SetSaving toggles the in-flight save state.
func (te *ThemeEditor) SetSaving(v bool) {
	te.saving = v
	if v {
		te.errText = ""
		te.hexInput.Blur()
	}
}

// SetDeleting toggles the in-flight delete state.
func (te *ThemeEditor) SetDeleting(v bool) {
	te.deleting = v
	if v {
		te.errText = ""
		te.hexInput.Blur()
	}
}

// SetError exits in-flight state, records a sanitized inline error, and
// refocuses the appropriate input so the user can retry or cancel.
func (te *ThemeEditor) SetError(msg string) tea.Cmd {
	te.saving = false
	te.deleting = false
	if te.stage == ThemeEditorStageConfirmDelete {
		te.stage = ThemeEditorStageEdit
	}
	te.errText = sanitizeLine(msg)
	return te.Focus()
}

// UpdateNameInput forwards a message to the theme name text input.
func (te *ThemeEditor) UpdateNameInput(msg tea.Msg) tea.Cmd {
	if te.stage != ThemeEditorStageName {
		return nil
	}
	prev := te.nameInput.Value()
	var cmd tea.Cmd
	te.nameInput, cmd = te.nameInput.Update(msg)
	if te.nameInput.Value() != prev {
		te.errText = ""
	}
	return cmd
}

// ConfirmName validates the entered custom theme name and transitions into
// ThemeEditorStageEdit when valid. Returns (false, nil) with an inline error
// when the name is invalid or collides with a built-in or existing custom theme.
func (te *ThemeEditor) ConfirmName() (bool, tea.Cmd) {
	if te.stage != ThemeEditorStageName {
		return false, nil
	}
	raw := strings.ToLower(strings.TrimSpace(sanitizeLine(te.nameInput.Value())))
	if err := theme.ValidateCustomName(raw); err != nil {
		te.errText = err.Error()
		return false, nil
	}
	if _, exists := te.existingNames[raw]; exists {
		te.errText = fmt.Sprintf("theme %q already exists", raw)
		return false, nil
	}

	te.palette = theme.ClonePalette(te.palette, raw)
	te.stage = ThemeEditorStageEdit
	te.errText = ""
	te.invalidHex = false
	te.cursor = 0
	te.offset = 0
	te.nameInput.Blur()
	te.syncHexInput()
	te.ensureVisible()
	return true, te.hexInput.Focus()
}

// UpdateHexInput forwards a message to the selected role's hex input, validates
// it live (#rgb / #rrggbb), and updates te.palette when valid. When invalid,
// te.errText is set and the last valid role color is preserved.
func (te *ThemeEditor) UpdateHexInput(msg tea.Msg) (changed bool, cmd tea.Cmd) {
	if te.stage != ThemeEditorStageEdit || te.saving || te.deleting {
		return false, nil
	}
	prev := te.hexInput.Value()
	te.hexInput, cmd = te.hexInput.Update(msg)
	if te.hexInput.Value() == prev {
		return false, cmd
	}
	return te.applyHexInput(), cmd
}

func (te *ThemeEditor) applyHexInput() bool {
	if te.cursor < 0 || te.cursor >= len(te.specs) {
		return false
	}
	raw := strings.TrimSpace(te.hexInput.Value())
	c, _, err := theme.ParseHexColor(raw)
	if err != nil {
		te.invalidHex = true
		te.errText = themeEditorInvalidHex
		te.refreshHexInputStyle()
		return false
	}
	te.invalidHex = false
	te.errText = ""
	te.refreshHexInputStyle()

	spec := te.specs[te.cursor]
	prev := spec.Get(te.palette)
	spec.Set(&te.palette, c)
	te.palette.IsDark = theme.InferIsDark(te.palette.BgBase)
	return theme.FormatHexColor(prev) != theme.FormatHexColor(c)
}

func (te *ThemeEditor) refreshHexInputStyle() {
	if te.theme.IsNoColor() {
		return
	}
	p := te.theme.Palette
	st := te.hexInputStyle
	if te.invalidHex {
		st.Focused.Text = te.theme.On(p.Destructive, p.BgBase).Bold(true)
	} else {
		st.Focused.Text = te.theme.On(p.FgBase, p.BgBase)
	}
	te.hexInputStyle = st
	te.hexInput.SetStyles(st)
}

// ValidateBeforeSave validates the active role's hex input before persisting.
// Returns false with an inline error when the current input is invalid.
func (te *ThemeEditor) ValidateBeforeSave() bool {
	if te.stage != ThemeEditorStageEdit || te.saving || te.deleting {
		return false
	}
	raw := strings.TrimSpace(te.hexInput.Value())
	c, _, err := theme.ParseHexColor(raw)
	if err != nil {
		te.invalidHex = true
		te.errText = themeEditorInvalidHex
		te.refreshHexInputStyle()
		return false
	}
	te.invalidHex = false
	te.errText = ""
	te.refreshHexInputStyle()
	te.specs[te.cursor].Set(&te.palette, c)
	te.palette.IsDark = theme.InferIsDark(te.palette.BgBase)
	return true
}

// MoveUp moves selection up by n role rows (wrapping on single-step from row 0).
func (te *ThemeEditor) MoveUp(n int) bool {
	if te.stage != ThemeEditorStageEdit || te.saving || te.deleting || n <= 0 || len(te.specs) <= 1 {
		return false
	}
	prev := te.cursor
	if n == 1 && te.cursor <= 0 {
		te.cursor = len(te.specs) - 1
	} else {
		te.cursor -= n
		if te.cursor < 0 {
			te.cursor = 0
		}
	}
	if te.cursor != prev {
		te.syncHexInput()
		te.ensureVisible()
		return true
	}
	return false
}

// MoveDown moves selection down by n role rows (wrapping on single-step from last).
func (te *ThemeEditor) MoveDown(n int) bool {
	if te.stage != ThemeEditorStageEdit || te.saving || te.deleting || n <= 0 || len(te.specs) <= 1 {
		return false
	}
	prev := te.cursor
	if n == 1 && te.cursor >= len(te.specs)-1 {
		te.cursor = 0
	} else {
		te.cursor += n
		if te.cursor >= len(te.specs) {
			te.cursor = len(te.specs) - 1
		}
	}
	if te.cursor != prev {
		te.syncHexInput()
		te.ensureVisible()
		return true
	}
	return false
}

// PageUp moves up by one visible page without wrapping.
func (te *ThemeEditor) PageUp() bool {
	if te.stage != ThemeEditorStageEdit || te.saving || te.deleting || te.cursor <= 0 {
		return false
	}
	step := max(te.editListHeight()-2, 1)
	return te.MoveUp(step)
}

// PageDown moves down by one visible page without wrapping.
func (te *ThemeEditor) PageDown() bool {
	if te.stage != ThemeEditorStageEdit || te.saving || te.deleting || te.cursor >= len(te.specs)-1 {
		return false
	}
	step := max(te.editListHeight()-2, 1)
	return te.MoveDown(step)
}

// GotoTop jumps to the first role row.
func (te *ThemeEditor) GotoTop() bool {
	if te.stage != ThemeEditorStageEdit || te.saving || te.deleting || te.cursor == 0 {
		return false
	}
	te.cursor = 0
	te.syncHexInput()
	te.ensureVisible()
	return true
}

// GotoBottom jumps to the last role row.
func (te *ThemeEditor) GotoBottom() bool {
	if te.stage != ThemeEditorStageEdit || te.saving || te.deleting || te.cursor == len(te.specs)-1 {
		return false
	}
	te.cursor = len(te.specs) - 1
	te.syncHexInput()
	te.ensureVisible()
	return true
}

// EnterDeleteConfirm switches an existing custom theme editor into delete
// confirmation (Cancel selected by default). Returns false for unsaved new themes.
func (te *ThemeEditor) EnterDeleteConfirm() bool {
	if te.isNew || te.stage != ThemeEditorStageEdit || te.saving || te.deleting {
		return false
	}
	te.stage = ThemeEditorStageConfirmDelete
	te.confirmDeleteYes = false
	te.errText = ""
	te.hexInput.Blur()
	return true
}

// CancelDelete returns from delete confirmation back to role editing.
func (te *ThemeEditor) CancelDelete() tea.Cmd {
	if te.stage != ThemeEditorStageConfirmDelete {
		return nil
	}
	te.stage = ThemeEditorStageEdit
	te.confirmDeleteYes = false
	te.syncHexInput()
	return te.hexInput.Focus()
}

// ToggleDeleteConfirm toggles between Delete and Cancel.
func (te *ThemeEditor) ToggleDeleteConfirm() { te.confirmDeleteYes = !te.confirmDeleteYes }

// SelectDeleteConfirm selects Delete.
func (te *ThemeEditor) SelectDeleteConfirm() { te.confirmDeleteYes = true }

// SelectCancelConfirm selects Cancel.
func (te *ThemeEditor) SelectCancelConfirm() { te.confirmDeleteYes = false }

func (te *ThemeEditor) syncHexInput() {
	te.invalidHex = false
	te.errText = ""
	te.refreshHexInputStyle()
	if te.cursor < 0 || te.cursor >= len(te.specs) {
		te.hexInput.SetValue("")
		return
	}
	val := theme.FormatHexColor(te.specs[te.cursor].Get(te.palette))
	te.hexInput.SetValue(val)
	te.hexInput.CursorEnd()
}

// PlainText renders an unstyled summary for zero-size fallback views.
func (te ThemeEditor) PlainText() string {
	ic := te.theme.Icons
	var b strings.Builder
	switch te.stage {
	case ThemeEditorStageName:
		b.WriteString(themeEditorNewTitle + "\n")
		fmt.Fprintf(&b, "%s%s\n", themeEditorNamePrompt, sanitizeLine(te.nameInput.Value()))
		if te.errText != "" {
			b.WriteString("Error: " + te.errText + "\n")
		}
		b.WriteString("\nenter create" + ic.Sep + "esc cancel")
		return b.String()

	case ThemeEditorStageConfirmDelete:
		b.WriteString(themeEditorDeleteTitle + "\n")
		fmt.Fprintf(&b, "Delete custom theme %q?\n\n", sanitizeLine(te.palette.Name))
		delBtn := "  Delete  "
		canBtn := "[ Cancel ]"
		if te.confirmDeleteYes {
			delBtn = "[ Delete ]"
			canBtn = "  Cancel  "
		}
		b.WriteString(delBtn + "    " + canBtn + "\n")
		return b.String()

	default:
		fmt.Fprintf(&b, "Edit Theme: %s\n\n", sanitizeLine(te.palette.Name))
		var lastGroup theme.RoleGroup
		for i, spec := range te.specs {
			if spec.Group != lastGroup {
				if lastGroup != "" {
					b.WriteByte('\n')
				}
				fmt.Fprintf(&b, "%s\n", spec.Group)
				lastGroup = spec.Group
			}
			prefix := "  "
			val := theme.FormatHexColor(spec.Get(te.palette))
			if i == te.cursor {
				prefix = "> "
				val = sanitizeLine(te.hexInput.Value())
			}
			fmt.Fprintf(&b, "%s%-18s %s\n", prefix, spec.Label, val)
		}
		if te.errText != "" {
			fmt.Fprintf(&b, "\nError: %s\n", te.errText)
		}
		b.WriteString("\nctrl+s save" + ic.Sep + "esc cancel" + ic.Sep + ic.ArrowUp + "/" + ic.ArrowDown + " move")
		if !te.isNew {
			b.WriteString(ic.Sep + "ctrl+x delete")
		}
		return b.String()
	}
}

// Render draws the centered ThemeEditor dialog and returns its styled content,
// top-left (x, y) placement, and translated terminal cursor.
func (te ThemeEditor) Render() (content string, x, y int, cursor *tea.Cursor) {
	if te.termW <= 0 || te.termH <= 0 {
		return "", 0, 0, nil
	}
	switch te.stage {
	case ThemeEditorStageName:
		return te.renderNameStage()
	case ThemeEditorStageConfirmDelete:
		return te.renderDeleteConfirmStage()
	default:
		return te.renderEditStage()
	}
}

func (te ThemeEditor) renderNameStage() (string, int, int, *tea.Cursor) {
	if te.termW <= 0 || te.termH <= 0 {
		return "", 0, 0, nil
	}
	ds := te.theme.Dialog
	hints := []Hint{
		{Key: "enter", Desc: "create"},
		{Key: "esc", Desc: "cancel"},
	}

	// Unbordered tiny-terminal fallback.
	if te.termW < minBorderedDialogW || te.termH < minBorderedDialogH {
		w := te.termW
		h := te.termH
		lines := make([]string, 0, h)
		lines = append(lines, renderDialogTitleLine(te.theme, themeEditorNewTitle, "", w))
		var cursor *tea.Cursor
		if h >= 2 {
			inLine, inCur := te.renderNameInputLine(w)
			lines = append(lines, inLine)
			if inCur != nil {
				c := *inCur
				c.Y = 1
				if c.X >= 0 && c.X < w {
					cursor = &c
				}
			}
		}
		if te.errText != "" && len(lines) < h {
			lines = append(lines, te.errStyle.Render(padRightTextWithIcons(te.errText, w, te.theme.Icons)))
		}
		for len(lines) < h {
			lines = append(lines, ds.Surface.Render(strings.Repeat(" ", w)))
		}
		return strings.Join(lines[:h], "\n"), 0, 0, cursor
	}

	boxW := te.termW - 4
	if te.termW < 24 {
		boxW = te.termW
	} else if te.termW < 40 {
		boxW = te.termW - 2
	}
	if boxW > themeEditorNameMaxWidth {
		boxW = themeEditorNameMaxWidth
	}
	if boxW < minBorderedDialogW {
		boxW = minBorderedDialogW
	}
	if boxW > te.termW {
		boxW = te.termW
	}

	innerW := boxW - 2
	padX := 0
	if innerW >= 14 {
		padX = 1
	}
	contentW := innerW - 2*padX

	hasErr := te.errText != ""
	availInner := te.termH - 2
	if te.termH >= 10 {
		availInner = min(availInner, te.termH-4-2)
	}
	if availInner < 3 {
		availInner = max(te.termH-2, 1)
	}

	// Compact Crush-style New Theme dialog: Title, blank gap, input, optional
	// error line, blank gap, hints — no extraneous body text.
	required := 2 // title + input
	if hasErr {
		required++
	}
	showHints := availInner >= required+1
	if showHints {
		required++
	}
	padY := 0
	if availInner >= required+2 {
		padY = 1
		required += 2
	}
	showTitleGap := false
	if availInner >= required+1 {
		showTitleGap = true
		required++
	}
	showHintsGap := false
	if showHints && availInner >= required+1 {
		showHintsGap = true
		required++
	}

	blank := ds.Surface.Render(strings.Repeat(" ", contentW))
	rows := make([]string, 0, 6)
	rows = append(rows, renderDialogTitleLine(te.theme, themeEditorNewTitle, "", contentW))
	if showTitleGap {
		rows = append(rows, blank)
	}
	inputRowIdx := len(rows)
	inputLine, inCur := te.renderNameInputLine(contentW)
	rows = append(rows, inputLine)
	if hasErr {
		rows = append(rows, te.errStyle.Render(padRightTextWithIcons(te.errText, contentW, te.theme.Icons)))
	}
	if showHintsGap {
		rows = append(rows, blank)
	}
	if showHints {
		rows = append(rows, RenderHintLine(te.theme, hints, contentW))
	}

	boxH := 2 + 2*padY + len(rows)
	x := (te.termW - boxW) / 2
	y := (te.termH - boxH) / 2
	if y < 0 {
		y = 0
	}
	if x < 0 {
		x = 0
	}

	var cursor *tea.Cursor
	if inCur != nil {
		c := *inCur
		minX := x + 1 + padX
		c.X += minX
		c.Y = y + 1 + padY + inputRowIdx
		if c.X >= minX && c.X < minX+contentW && c.Y >= y+1+padY && c.Y < y+boxH-1-padY {
			cursor = &c
		}
	}

	rendered := ds.Frame.Padding(padY, padX).Render(strings.Join(rows, "\n"))
	return rendered, x, y, cursor
}

func (te ThemeEditor) renderNameInputLine(width int) (string, *tea.Cursor) {
	if width <= 0 {
		return "", nil
	}
	ds := te.theme.Dialog
	ti := te.nameInput
	promptW := lipgloss.Width(ti.Prompt)
	if width <= promptW+1 {
		return ds.PrimaryText.Render(padRightTextWithIcons(sanitizeLine(ti.Prompt+ti.Value()), width, te.theme.Icons)), nil
	}
	ti.SetWidth(width - promptW - 1)
	line := fitLineToSurface(ti.View(), width, ds.Surface)
	return line, ti.Cursor()
}

func (te ThemeEditor) renderEditStage() (string, int, int, *tea.Cursor) {
	plan := te.editorBodyPlan()
	lay := te.resolveEditLayout(len(plan))
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}

	hasBanner := te.errText != "" || te.saving || te.deleting
	listH := lay.BodyH
	if hasBanner && lay.BodyH >= 2 {
		listH = lay.BodyH - 1
	}

	// Recompute scrollbar visibility against listH when a status/error banner
	// occupies the final body line.
	totalList := len(plan)
	if totalList > listH && lay.ContentW >= 6 {
		lay.ShowScrollbar = true
		lay.BodyW = lay.ContentW - 1
	}

	offset := te.offset
	maxOff := max(totalList-listH, 0)
	if offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}

	blank := te.theme.Dialog.Surface.Render(strings.Repeat(" ", lay.BodyW))
	body := make([]string, lay.BodyH)
	var relCur *tea.Cursor
	selVisRow := -1
	selInputX := 0

	for i := 0; i < listH; i++ {
		idx := offset + i
		if idx >= len(plan) {
			body[i] = blank
			continue
		}
		row := plan[idx]
		switch row.kind {
		case editorBodyRowSpacer:
			body[i] = blank
		case editorBodyRowHeader:
			body[i] = renderIndentedSectionRule(te.theme, row.title, lay.BodyW)
		case editorBodyRowRole:
			selected := row.roleIdx == te.cursor
			rendered, inX, inCur := te.renderRoleRow(row.roleIdx, selected, lay.BodyW)
			body[i] = rendered
			if selected && inCur != nil && !te.saving && !te.deleting {
				selVisRow = i
				selInputX = inX
				relCur = inCur
			}
		}
	}

	if hasBanner && lay.BodyH >= 2 {
		var banner string
		switch {
		case te.saving:
			banner = te.warnStyle.Render(padRightTextWithIcons("Saving theme"+te.theme.Icons.Ellipsis, lay.BodyW, te.theme.Icons))
		case te.deleting:
			banner = te.warnStyle.Render(padRightTextWithIcons("Deleting theme"+te.theme.Icons.Ellipsis, lay.BodyW, te.theme.Icons))
		default:
			banner = te.errStyle.Render(padRightTextWithIcons("Error: "+te.errText, lay.BodyW, te.theme.Icons))
		}
		body[lay.BodyH-1] = banner
	}

	ic := te.theme.Icons
	hints := []Hint{
		{Key: ic.ArrowUp + "/" + ic.ArrowDown, Desc: "move"},
		{Key: "enter", Desc: "save"},
		{Key: "esc", Desc: "cancel"},
	}
	if !te.isNew {
		hints = append(hints, Hint{Key: "ctrl+x", Desc: "del"})
	}

	title := "Edit Theme: " + sanitizeLine(te.palette.Name)

	content, x, y, _ := RenderDialog(te.theme, lay, DialogSpec{
		Title:        title,
		BodyLines:    body,
		ScrollTotal:  totalList,
		ScrollOffset: offset,
		Hints:        hints,
		MaxWidth:     themeEditorMaxWidth,
		MaxHeight:    themeEditorMaxHeight,
	})

	var absCur *tea.Cursor
	if relCur != nil && selVisRow >= 0 {
		bodyStartX := lay.X
		bodyStartY := lay.Y
		if lay.Bordered {
			bodyStartX += 1 + lay.FramePadX
			bodyStartY += 1 + lay.FramePadY + 1 // border + padY + title
			if lay.ShowTitleGap {
				bodyStartY++
			}
		} else {
			bodyStartY++
		}
		c := *relCur
		c.X += bodyStartX + selInputX
		c.Y = bodyStartY + selVisRow
		maxX := bodyStartX + lay.BodyW - 1
		if c.X > maxX {
			c.X = maxX
		}
		if c.X >= bodyStartX && c.Y >= lay.Y && c.Y < lay.Y+lay.BoxH {
			absCur = &c
		}
	}

	return content, x, y, absCur
}

func (te ThemeEditor) renderRoleRow(roleIdx int, selected bool, width int) (line string, inputOffsetX int, cur *tea.Cursor) {
	if width <= 0 || roleIdx < 0 || roleIdx >= len(te.specs) {
		return "", 0, nil
	}
	spec := te.specs[roleIdx]
	ds := te.theme.Dialog
	t := te.theme

	// Crush-style Edit Theme rows use plain NormalRow styling on every row
	// (no highlight selector bar); the live text cursor marks the active row.
	// Under NO_COLOR, a leading "> " keeps the active row identifiable.
	leftPad := " "
	rightPad := " "
	if t.IsNoColor() {
		if selected {
			leftPad = "> "
		} else {
			leftPad = "  "
		}
	}
	if width < 6 {
		leftPad = ""
		rightPad = ""
	}

	swatchGlyph := "■"
	if t.IsASCII() {
		swatchGlyph = "#"
	}
	if selected && te.invalidHex {
		swatchGlyph = "!"
	}
	swatchW := lipgloss.Width(swatchGlyph)

	leftW := lipgloss.Width(leftPad)
	rightW := lipgloss.Width(rightPad)
	innerW := width - leftW - rightW
	if innerW <= 0 {
		return ds.NormalRow.Render(padRightTextWithIcons(leftPad, width, t.Icons)), 0, nil
	}

	// Layout: [leftPad][label padded to labelW] [swatch] [value/input][rightPad]
	const minValW = 9 // "#RRGGBB" + cursor slot + breathing room
	maxLabelW := 22
	fixedOverhead := 1 + swatchW + 1 // space + swatch + space
	labelW := min(maxLabelW, max(4, innerW-fixedOverhead-minValW))
	if innerW < fixedOverhead+minValW+4 {
		labelW = max(1, innerW-fixedOverhead-7)
	}
	valW := innerW - labelW - fixedOverhead
	if valW < 1 {
		txt := fmt.Sprintf("%s %s", spec.Label, theme.FormatHexColor(spec.Get(te.palette)))
		return ds.NormalRow.Render(padRightTextWithIcons(leftPad+txt, width, t.Icons)), 0, nil
	}

	labelText := padRightTextWithIcons(spec.Label, labelW, t.Icons)

	roleColor := spec.Get(te.palette)
	swatchStyle := ds.Surface
	if !t.IsNoColor() {
		sc := roleColor
		if selected && te.invalidHex {
			sc = t.Palette.Destructive
		}
		swatchStyle = t.On(sc, t.Palette.BgBase)
	}

	var valRendered string
	if selected {
		ti := te.hexInput
		if valW > 1 {
			ti.SetWidth(valW - 1)
		} else {
			ti.SetWidth(1)
		}
		valRendered = fitLineToSurface(ti.View(), valW, ds.Surface)
		cur = ti.Cursor()
		inputOffsetX = leftW + labelW + fixedOverhead
	} else {
		hexStr := theme.FormatHexColor(roleColor)
		valRendered = ds.NormalRow.Render(padRightTextWithIcons(hexStr, valW, t.Icons))
	}

	var b strings.Builder
	if leftPad != "" {
		b.WriteString(ds.NormalRow.Render(leftPad))
	}
	b.WriteString(ds.NormalRow.Render(labelText))
	b.WriteString(ds.Surface.Render(" "))
	b.WriteString(swatchStyle.Render(swatchGlyph))
	b.WriteString(ds.Surface.Render(" "))
	b.WriteString(valRendered)
	if rightPad != "" {
		b.WriteString(ds.Surface.Render(rightPad))
	}
	return fitLineToSurface(b.String(), width, ds.Surface), inputOffsetX, cur
}

func (te ThemeEditor) renderDeleteConfirmStage() (string, int, int, *tea.Cursor) {
	lay := ComputeDialogLayout(
		te.termW,
		te.termH,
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

	ds := te.theme.Dialog
	prompt := fmt.Sprintf("Delete custom theme %q?", sanitizeLine(te.palette.Name))
	body := make([]string, 0, lay.BodyH)
	switch {
	case lay.BodyH >= 3:
		body = append(body,
			te.errStyle.Render(padRightTextWithIcons(prompt, lay.BodyW, te.theme.Icons)),
			ds.Surface.Render(strings.Repeat(" ", lay.BodyW)),
			renderConfirmButtons(te.theme, te.selectedBtn, te.unselectedBtn, "Delete", "Cancel", te.confirmDeleteYes, lay.BodyW),
		)
	case lay.BodyH == 2:
		body = append(body,
			te.errStyle.Render(padRightTextWithIcons(prompt, lay.BodyW, te.theme.Icons)),
			renderConfirmButtons(te.theme, te.selectedBtn, te.unselectedBtn, "Delete", "Cancel", te.confirmDeleteYes, lay.BodyW),
		)
	default:
		body = append(body, renderConfirmButtons(te.theme, te.selectedBtn, te.unselectedBtn, "Delete", "Cancel", te.confirmDeleteYes, lay.BodyW))
	}

	ic := te.theme.Icons
	hints := []Hint{
		{Key: ic.ArrowLeft + "/" + ic.ArrowRight + "/tab", Desc: "switch"},
		{Key: "enter", Desc: "select"},
		{Key: "y/n", Desc: "confirm"},
		{Key: "esc", Desc: "back"},
	}

	content, x, y, _ := RenderDialog(te.theme, lay, DialogSpec{
		Title:     themeEditorDeleteTitle,
		BodyLines: body,
		Hints:     hints,
		MaxWidth:  54,
		MaxHeight: 12,
	})
	return content, x, y, nil
}

func (te ThemeEditor) editorBodyPlan() []editorBodyRow {
	rows := make([]editorBodyRow, 0, len(te.specs)+7)
	var lastGroup theme.RoleGroup
	for i, spec := range te.specs {
		if spec.Group != lastGroup {
			if lastGroup != "" {
				rows = append(rows, editorBodyRow{kind: editorBodyRowSpacer})
			}
			rows = append(rows, editorBodyRow{kind: editorBodyRowHeader, title: string(spec.Group)})
			lastGroup = spec.Group
		}
		rows = append(rows, editorBodyRow{kind: editorBodyRowRole, roleIdx: i})
	}
	return rows
}

func (te ThemeEditor) resolveEditLayout(totalBody int) DialogLayout {
	return ComputeFixedDialogLayout(
		te.termW,
		te.termH,
		themeEditorMaxWidth,
		themeEditorMaxHeight,
		totalBody,
		false,
		true,
	)
}

func (te ThemeEditor) editListHeight() int {
	plan := te.editorBodyPlan()
	lay := te.resolveEditLayout(len(plan))
	h := lay.BodyH
	if (te.errText != "" || te.saving || te.deleting) && h >= 2 {
		h--
	}
	return h
}

func (te *ThemeEditor) ensureVisible() {
	if len(te.specs) == 0 {
		te.cursor = 0
		te.offset = 0
		return
	}
	if te.cursor < 0 {
		te.cursor = 0
	}
	if te.cursor >= len(te.specs) {
		te.cursor = len(te.specs) - 1
	}

	plan := te.editorBodyPlan()
	listH := te.editListHeight()
	if listH <= 0 || len(plan) <= listH {
		te.offset = 0
		return
	}

	rowIdx := 0
	for i, row := range plan {
		if row.kind == editorBodyRowRole && row.roleIdx == te.cursor {
			rowIdx = i
			break
		}
	}

	headerIdx := rowIdx
	if rowIdx > 0 && plan[rowIdx-1].kind == editorBodyRowHeader && listH >= 2 {
		headerIdx = rowIdx - 1
	}

	if te.cursor == 0 {
		te.offset = 0
	} else {
		if headerIdx < te.offset {
			te.offset = headerIdx
		}
		if rowIdx >= te.offset+listH {
			te.offset = rowIdx - listH + 1
		}
	}

	maxOff := max(len(plan)-listH, 0)
	if te.offset > maxOff {
		te.offset = maxOff
	}
	if te.offset < 0 {
		te.offset = 0
	}
}
