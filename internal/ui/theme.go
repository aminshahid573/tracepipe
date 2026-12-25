package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

// CustomThemeSavedMsg delivers the result of an asynchronous custom theme
// atomic save executed via tea.Cmd for generation Gen.
type CustomThemeSavedMsg struct {
	Gen   uint64
	Theme theme.Theme
	Path  string
	Err   error
}

// CustomThemeDeletedMsg delivers the result of an asynchronous custom theme
// deletion executed via tea.Cmd for generation Gen.
type CustomThemeDeletedMsg struct {
	Gen  uint64
	Name string
	Err  error
}

// ThemeEditorOpen reports whether the floating ThemeEditor modal is open.
func (m Model) ThemeEditorOpen() bool { return m.themeEditorOpen }

// ThemeEditor returns a value copy of the ThemeEditor overlay model.
func (m Model) ThemeEditor() overlays.ThemeEditor { return m.themeEditor }

// CustomThemes returns a copy of the loaded custom themes.
func (m Model) CustomThemes() []theme.Theme {
	out := make([]theme.Theme, len(m.customThemes))
	copy(out, m.customThemes)
	return out
}

// OpenThemePicker opens the interactive theme picker modal and snapshots the
// active theme so pressing esc rolls back any live preview changes.
func (m *Model) OpenThemePicker() tea.Cmd {
	if m.themePickerOpen {
		return m.themePicker.Focus()
	}
	m.themePrev = m.theme
	m.themePrevExplicit = m.explicitTheme
	m.themePickerOpen = true
	m.themePicker.SetSize(m.width, m.height)
	return m.themePicker.OpenWithCustom(m.theme, m.customThemes)
}

// OpenNewThemeEditor opens the in-TUI theme editor in "New Theme" mode seeded
// from the currently active palette, snapshotting the active theme for esc
// rollback without writing to disk.
func (m *Model) OpenNewThemeEditor() tea.Cmd {
	if m.themeEditorOpen {
		return m.themeEditor.Focus()
	}
	m.themeEditorPrev = m.theme
	m.themeEditorPrevExplicit = m.explicitTheme
	m.themeEditorFromPicker = m.themePickerOpen
	m.themeEditorOpen = true
	m.themeEditor.SetSize(m.width, m.height)
	return m.themeEditor.OpenNew(m.theme.Palette, m.customThemes)
}

// OpenEditThemeEditor opens the in-TUI theme editor for an existing custom
// theme palette, snapshotting the active theme for esc rollback.
func (m *Model) OpenEditThemeEditor(pal theme.Palette) tea.Cmd {
	if m.themeEditorOpen {
		return m.themeEditor.Focus()
	}
	m.themeEditorPrev = m.theme
	m.themeEditorPrevExplicit = m.explicitTheme
	m.themeEditorFromPicker = m.themePickerOpen
	m.themeEditorOpen = true
	m.themeEditor.SetSize(m.width, m.height)
	cmd := m.themeEditor.OpenEdit(pal)
	m.setTheme(m.themeEditor.PreviewTheme())
	return cmd
}

func (m *Model) previewSelectedTheme() {
	if th, ok := m.themePicker.SelectedTheme(); ok && !sameThemeIdentityAndColors(th, m.theme) {
		m.setTheme(th)
	}
}

func sameThemeIdentityAndColors(a, b theme.Theme) bool {
	if a.Name() != b.Name() || a.IsNoColor() != b.IsNoColor() || a.IsCustom() != b.IsCustom() {
		return false
	}
	if !a.IsCustom() {
		return true
	}
	for _, spec := range theme.RoleSpecs() {
		if theme.FormatHexColor(spec.Get(a.Palette)) != theme.FormatHexColor(spec.Get(b.Palette)) {
			return false
		}
	}
	return true
}

func (m *Model) cancelThemePicker() {
	m.themePickerOpen = false
	m.themePicker.Close()
	m.explicitTheme = m.themePrevExplicit
	m.setTheme(m.themePrev)
}

func (m *Model) cancelThemeEditor() tea.Cmd {
	m.themeOpGen++
	m.themeEditorOpen = false
	m.themeEditor.Close()
	m.explicitTheme = m.themeEditorPrevExplicit
	m.setTheme(m.themeEditorPrev)
	if m.themeEditorFromPicker && m.themePickerOpen {
		m.themeEditorFromPicker = false
		return m.themePicker.Focus()
	}
	m.themeEditorFromPicker = false
	return nil
}

func (m Model) updateThemePickerKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.themePicker.ConfirmingDelete() {
		return m.updateThemePickerDeleteConfirmKey(msg)
	}

	switch {
	case key.Matches(msg, m.keys.Back):
		m.cancelThemePicker()
		return m, nil

	case key.Matches(msg, m.keys.Help):
		m.helpOpen = true
		m.help.SetSize(m.width, m.height)
		m.help.ResetScroll()
		return m, nil

	case key.Matches(msg, m.keys.Confirm):
		if m.themePicker.SelectedIsNewTheme() {
			return m, m.OpenNewThemeEditor()
		}
		selected, ok := m.themePicker.Confirm()
		if !ok {
			return m, nil
		}
		m.themePickerOpen = false
		m.themePicker.Close()
		m.explicitTheme = true
		m.savedTheme = selected.Name()
		m.setTheme(selected)
		return m, m.saveConfig()
	}

	// Note: ctrl+p is intentionally NOT bound here; it is reserved for the
	// command palette.
	switch msg.String() {
	case "ctrl+e":
		if m.themePicker.SelectedIsCustom() {
			if sel, ok := m.themePicker.SelectedTheme(); ok {
				return m, m.OpenEditThemeEditor(sel.Palette)
			}
		}
		return m, nil
	case "ctrl+x":
		m.themePicker.EnterDeleteConfirm()
		return m, nil
	case "up", "ctrl+k":
		if m.themePicker.MoveUp(1) {
			m.previewSelectedTheme()
		}
		return m, nil
	case "down", "ctrl+j", "ctrl+n":
		if m.themePicker.MoveDown(1) {
			m.previewSelectedTheme()
		}
		return m, nil
	case "pgup":
		if m.themePicker.PageUp() {
			m.previewSelectedTheme()
		}
		return m, nil
	case "pgdown":
		if m.themePicker.PageDown() {
			m.previewSelectedTheme()
		}
		return m, nil
	case "home":
		if m.themePicker.GotoTop() {
			m.previewSelectedTheme()
		}
		return m, nil
	case "end":
		if m.themePicker.GotoBottom() {
			m.previewSelectedTheme()
		}
		return m, nil
	case "ctrl+p":
		return m, nil
	}

	cmd := m.themePicker.UpdateInput(msg)
	m.previewSelectedTheme()
	return m, cmd
}

func (m Model) updateThemePickerDeleteConfirmKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Back):
		return m, m.themePicker.CancelDelete()
	case key.Matches(msg, m.keys.Confirm):
		if !m.themePicker.SelectedDelete() {
			return m, m.themePicker.CancelDelete()
		}
		name := m.themePicker.DeletingName()
		return m, m.startDeleteCustomTheme(name)
	}

	switch msg.String() {
	case "left", "right", "h", "l", "tab", "shift+tab":
		m.themePicker.ToggleDeleteConfirm()
		return m, nil
	case "y", "Y":
		m.themePicker.SelectDeleteConfirm()
		return m, m.startDeleteCustomTheme(m.themePicker.DeletingName())
	case "n", "N":
		return m, m.themePicker.CancelDelete()
	}
	return m, nil
}

func (m Model) updateThemeEditorKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch m.themeEditor.Stage() {
	case overlays.ThemeEditorStageName:
		return m.updateThemeEditorNameKey(msg)
	case overlays.ThemeEditorStageConfirmDelete:
		return m.updateThemeEditorDeleteConfirmKey(msg)
	default:
		return m.updateThemeEditorEditKey(msg)
	}
}

func (m Model) updateThemeEditorNameKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Back):
		return m, m.cancelThemeEditor()
	case key.Matches(msg, m.keys.Help):
		m.helpOpen = true
		m.help.SetSize(m.width, m.height)
		m.help.ResetScroll()
		return m, nil
	case key.Matches(msg, m.keys.Confirm):
		if ok, cmd := m.themeEditor.ConfirmName(); ok {
			m.setTheme(m.themeEditor.PreviewTheme())
			return m, cmd
		}
		return m, nil
	}
	if msg.String() == "ctrl+p" {
		return m, nil
	}
	cmd := m.themeEditor.UpdateNameInput(msg)
	return m, cmd
}

func (m Model) updateThemeEditorEditKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.themeEditor.Saving() || m.themeEditor.Deleting() {
		if key.Matches(msg, m.keys.Back) {
			return m, m.cancelThemeEditor()
		}
		return m, nil
	}

	switch {
	case key.Matches(msg, m.keys.Back):
		return m, m.cancelThemeEditor()
	case key.Matches(msg, m.keys.Help):
		m.helpOpen = true
		m.help.SetSize(m.width, m.height)
		m.help.ResetScroll()
		return m, nil
	case key.Matches(msg, m.keys.Confirm):
		return m.triggerThemeEditorSave()
	}

	switch msg.String() {
	case "ctrl+s":
		return m.triggerThemeEditorSave()
	case "ctrl+x":
		m.themeEditor.EnterDeleteConfirm()
		return m, nil
	case "up", "shift+tab", "ctrl+k":
		m.themeEditor.MoveUp(1)
		return m, nil
	case "down", "tab", "ctrl+j", "ctrl+n":
		m.themeEditor.MoveDown(1)
		return m, nil
	case "pgup":
		m.themeEditor.PageUp()
		return m, nil
	case "pgdown":
		m.themeEditor.PageDown()
		return m, nil
	case "home":
		m.themeEditor.GotoTop()
		return m, nil
	case "end":
		m.themeEditor.GotoBottom()
		return m, nil
	case "ctrl+p":
		return m, nil
	}

	changed, cmd := m.themeEditor.UpdateHexInput(msg)
	if changed {
		m.setTheme(m.themeEditor.PreviewTheme())
	}
	return m, cmd
}

func (m Model) updateThemeEditorDeleteConfirmKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Back):
		return m, m.themeEditor.CancelDelete()
	case key.Matches(msg, m.keys.Confirm):
		if !m.themeEditor.SelectedDelete() {
			return m, m.themeEditor.CancelDelete()
		}
		m.themeEditor.SetDeleting(true)
		return m, m.startDeleteCustomTheme(m.themeEditor.ThemeName())
	}

	switch msg.String() {
	case "left", "right", "h", "l", "tab", "shift+tab":
		m.themeEditor.ToggleDeleteConfirm()
		return m, nil
	case "y", "Y":
		m.themeEditor.SelectDeleteConfirm()
		m.themeEditor.SetDeleting(true)
		return m, m.startDeleteCustomTheme(m.themeEditor.ThemeName())
	case "n", "N":
		return m, m.themeEditor.CancelDelete()
	}
	return m, nil
}

func (m Model) triggerThemeEditorSave() (tea.Model, tea.Cmd) {
	if !m.themeEditor.ValidateBeforeSave() {
		return m, nil
	}
	pal := m.themeEditor.Palette()
	m.themeEditor.SetSaving(true)
	m.themeOpGen++
	gen := m.themeOpGen
	return m, saveCustomThemeCmd(m.ctx, m.themesDir, pal, gen)
}

func (m *Model) startDeleteCustomTheme(name string) tea.Cmd {
	m.themeOpGen++
	gen := m.themeOpGen
	return deleteCustomThemeCmd(m.ctx, m.themesDir, name, gen)
}

func saveCustomThemeCmd(ctx context.Context, dir string, pal theme.Palette, gen uint64) tea.Cmd {
	return func() tea.Msg {
		if ctx != nil && ctx.Err() != nil {
			return nil
		}
		targetDir := strings.TrimSpace(dir)
		if targetDir == "" {
			resolved, err := config.DefaultThemesDir()
			if err != nil {
				return CustomThemeSavedMsg{Gen: gen, Err: err}
			}
			targetDir = resolved
		}
		path, err := theme.SaveCustom(targetDir, pal)
		if ctx != nil && ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return CustomThemeSavedMsg{Gen: gen, Path: path, Err: err}
		}
		savedPal := theme.ClonePalette(pal, pal.Name)
		if pal.DisplayName != "" {
			savedPal.DisplayName = pal.DisplayName
		}
		return CustomThemeSavedMsg{
			Gen:   gen,
			Theme: theme.Build(savedPal),
			Path:  path,
		}
	}
}

func deleteCustomThemeCmd(ctx context.Context, dir, name string, gen uint64) tea.Cmd {
	return func() tea.Msg {
		if ctx != nil && ctx.Err() != nil {
			return nil
		}
		targetDir := strings.TrimSpace(dir)
		if targetDir == "" {
			resolved, err := config.DefaultThemesDir()
			if err != nil {
				return CustomThemeDeletedMsg{Gen: gen, Name: name, Err: err}
			}
			targetDir = resolved
		}
		err := theme.DeleteCustom(targetDir, name)
		if ctx != nil && ctx.Err() != nil {
			return nil
		}
		return CustomThemeDeletedMsg{
			Gen:  gen,
			Name: name,
			Err:  err,
		}
	}
}

func (m Model) handleCustomThemeSaved(msg CustomThemeSavedMsg) (tea.Model, tea.Cmd) {
	if m.quitting || msg.Gen != m.themeOpGen {
		return m, nil
	}
	if msg.Err != nil {
		if m.themeEditorOpen {
			cmd := m.themeEditor.SetError(msg.Err.Error())
			return m, cmd
		}
		return m, m.setTimedNotice(fmt.Sprintf("Could not save theme: %s", sanitizeInline(msg.Err.Error())))
	}

	m.upsertCustomTheme(msg.Theme)
	m.themeEditorOpen = false
	m.themeEditorFromPicker = false
	m.themeEditor.Close()
	m.themePickerOpen = false
	m.themePicker.Close()

	m.explicitTheme = true
	m.savedTheme = msg.Theme.Name()
	m.setTheme(msg.Theme)
	m.themePicker.SetCustomThemes(m.customThemes)

	saveCmd := m.saveConfig()
	noticeCmd := m.setTimedNotice(fmt.Sprintf("Saved theme %q", sanitizeInline(msg.Theme.Name())))
	return m, tea.Batch(saveCmd, noticeCmd)
}

func (m Model) handleCustomThemeDeleted(msg CustomThemeDeletedMsg) (tea.Model, tea.Cmd) {
	if m.quitting || msg.Gen != m.themeOpGen {
		return m, nil
	}
	if msg.Err != nil {
		if m.themeEditorOpen {
			cmd := m.themeEditor.SetError(msg.Err.Error())
			return m, cmd
		}
		focusCmd := m.themePicker.CancelDelete()
		noticeCmd := m.setTimedNotice(fmt.Sprintf("Could not delete theme: %s", sanitizeInline(msg.Err.Error())))
		return m, tea.Batch(focusCmd, noticeCmd)
	}

	m.removeCustomTheme(msg.Name)
	if m.themeEditorOpen {
		m.themeEditorOpen = false
		m.themeEditorFromPicker = false
		m.themeEditor.Close()
	}

	fallback := theme.Default(m.isDark).WithASCII(m.ascii).WithTransparent(m.transparent)
	if strings.EqualFold(m.theme.Name(), msg.Name) {
		m.explicitTheme = false
		m.setTheme(fallback)
	}
	if strings.EqualFold(m.themePrev.Name(), msg.Name) {
		m.themePrev = fallback
		m.themePrevExplicit = false
	}
	if strings.EqualFold(m.themeEditorPrev.Name(), msg.Name) {
		m.themeEditorPrev = fallback
		m.themeEditorPrevExplicit = false
	}

	var cmds []tea.Cmd
	if strings.EqualFold(m.savedTheme, msg.Name) {
		m.savedTheme = ""
		cmds = append(cmds, m.saveConfig())
	}

	if m.themePickerOpen {
		m.themePicker.Refresh(m.theme, m.customThemes, m.theme.Name())
		if focusCmd := m.themePicker.Focus(); focusCmd != nil {
			cmds = append(cmds, focusCmd)
		}
	} else {
		m.themePicker.SetCustomThemes(m.customThemes)
	}

	cmds = append(cmds, m.setTimedNotice(fmt.Sprintf("Deleted theme %q", sanitizeInline(msg.Name))))
	return m, tea.Batch(cmds...)
}

func (m *Model) upsertCustomTheme(th theme.Theme) {
	canon := strings.ToLower(strings.TrimSpace(th.Name()))
	replaced := false
	for i := range m.customThemes {
		if strings.EqualFold(m.customThemes[i].Name(), canon) {
			m.customThemes[i] = th
			replaced = true
			break
		}
	}
	if !replaced {
		m.customThemes = append(m.customThemes, th)
	}
	sort.Slice(m.customThemes, func(i, j int) bool {
		return m.customThemes[i].Name() < m.customThemes[j].Name()
	})
	theme.SetCustomThemes(m.customThemes)
}

func (m *Model) removeCustomTheme(name string) {
	out := m.customThemes[:0]
	for _, ct := range m.customThemes {
		if !strings.EqualFold(ct.Name(), name) {
			out = append(out, ct)
		}
	}
	m.customThemes = out
	theme.SetCustomThemes(m.customThemes)
}
