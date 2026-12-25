package overlays

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func typeIntoNameEditor(te *ThemeEditor, s string) {
	for _, r := range s {
		te.UpdateNameInput(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func replaceHexInput(te *ThemeEditor, s string) bool {
	for i := 0; i < 20; i++ {
		te.UpdateHexInput(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	changed := false
	for _, r := range s {
		if c, _ := te.UpdateHexInput(tea.KeyPressMsg{Code: r, Text: string(r)}); c {
			changed = true
		}
	}
	return changed
}

func TestThemeEditorNewNameValidationAndCollisions(t *testing.T) {
	existing := theme.Build(theme.ClonePalette(theme.Default(true).Palette, "aurora"))
	te := NewThemeEditor(true)
	te.SetSize(80, 24)
	te.OpenNew(theme.Default(true).Palette, []theme.Theme{existing})

	if te.Stage() != ThemeEditorStageName || !te.IsNew() {
		t.Fatalf("initial stage = %v, isNew = %v", te.Stage(), te.IsNew())
	}

	// Empty name rejected with inline error.
	if ok, _ := te.ConfirmName(); ok || te.ErrText() == "" {
		t.Fatalf("empty name ConfirmName = (%v, err=%q), want false with error", ok, te.ErrText())
	}

	// Built-in collision rejected.
	typeIntoNameEditor(&te, "gruvbox-dark")
	if ok, _ := te.ConfirmName(); ok || !strings.Contains(te.ErrText(), "built-in") {
		t.Fatalf("builtin collision = (%v, err=%q)", ok, te.ErrText())
	}

	// Existing custom theme collision rejected.
	te.OpenNew(theme.Default(true).Palette, []theme.Theme{existing})
	typeIntoNameEditor(&te, "aurora")
	if ok, _ := te.ConfirmName(); ok || !strings.Contains(te.ErrText(), "already exists") {
		t.Fatalf("existing collision = (%v, err=%q)", ok, te.ErrText())
	}

	// Invalid characters rejected.
	te.OpenNew(theme.Default(true).Palette, []theme.Theme{existing})
	typeIntoNameEditor(&te, "bad name!")
	if ok, _ := te.ConfirmName(); ok || te.ErrText() == "" {
		t.Fatalf("invalid slug = (%v, err=%q)", ok, te.ErrText())
	}

	// Valid new name transitions into Edit stage.
	te.OpenNew(theme.Default(true).Palette, []theme.Theme{existing})
	typeIntoNameEditor(&te, "cobalt-dark")
	ok, _ := te.ConfirmName()
	if !ok || te.Stage() != ThemeEditorStageEdit || te.ThemeName() != "cobalt-dark" {
		t.Fatalf("valid ConfirmName = (%v, stage=%v, name=%q)", ok, te.Stage(), te.ThemeName())
	}
	if te.EnterDeleteConfirm() {
		t.Fatal("unsaved new theme must not enter delete confirmation")
	}
}

func TestThemeEditorGroupedRolesHexValidationLivePreviewAndNavigation(t *testing.T) {
	pal := theme.ClonePalette(theme.Default(true).Palette, "my-custom")
	origPrimary := theme.FormatHexColor(pal.Primary)

	te := NewThemeEditorWithTheme(theme.Build(pal))
	te.SetSize(100, 30)
	te.OpenEdit(pal)

	if te.Stage() != ThemeEditorStageEdit || te.IsNew() {
		t.Fatalf("OpenEdit stage=%v isNew=%v", te.Stage(), te.IsNew())
	}

	// Verify all 4 group headers appear as we scroll through all 20 roles.
	seenGroups := map[string]bool{}
	for step := 0; step < len(theme.RoleSpecs()); step++ {
		content, _, _, cur := te.Render()
		if cur == nil {
			t.Fatalf("step %d: expected non-nil cursor in edit stage", step)
		}
		plain := ingest.StripControl(content)
		for _, grp := range []string{"Brand", "Foregrounds", "Backgrounds", "Semantic"} {
			if strings.Contains(plain, grp+" ─") {
				seenGroups[grp] = true
			}
		}
		te.MoveDown(1)
	}
	for _, grp := range []string{"Brand", "Foregrounds", "Backgrounds", "Semantic"} {
		if !seenGroups[grp] {
			t.Errorf("edit view never rendered group header %q", grp)
		}
	}
	// Wrapped back to role 0 (primary).
	if te.Cursor() != 0 {
		t.Fatalf("after full cycle cursor = %d, want 0", te.Cursor())
	}

	// Invalid hex sets inline error, keeps last valid value, and blocks ValidateBeforeSave.
	te.UpdateHexInput(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if !te.HasInvalidHex() || te.ErrText() == "" {
		t.Fatalf("invalid hex did not set inline error: invalid=%v err=%q", te.HasInvalidHex(), te.ErrText())
	}
	if got := theme.FormatHexColor(te.Palette().Primary); got != origPrimary {
		t.Fatalf("invalid hex mutated Primary to %s, want preserved %s", got, origPrimary)
	}
	if te.ValidateBeforeSave() {
		t.Fatal("ValidateBeforeSave() must return false when current hex is invalid")
	}
	content, _, _, _ := te.Render()
	if !strings.Contains(ingest.StripControl(content), "Invalid hex color") {
		t.Errorf("invalid hex banner missing from Render():\n%s", ingest.StripControl(content))
	}

	// Valid #rgb shorthand expands and updates palette + preview immediately.
	if !replaceHexInput(&te, "#0af") {
		t.Fatal("expected #0af to update Primary")
	}
	if te.HasInvalidHex() || te.ErrText() != "" {
		t.Fatalf("valid hex did not clear error: invalid=%v err=%q", te.HasInvalidHex(), te.ErrText())
	}
	if got := theme.FormatHexColor(te.Palette().Primary); got != "#00AAFF" {
		t.Fatalf("Primary after #0af = %s, want #00AAFF", got)
	}
	if got := theme.FormatHexColor(te.PreviewTheme().Palette.Primary); got != "#00AAFF" {
		t.Fatalf("PreviewTheme().Palette.Primary = %s, want #00AAFF", got)
	}
	if !te.ValidateBeforeSave() {
		t.Fatal("ValidateBeforeSave() returned false for valid #0af")
	}

	// Moving away from invalid input reverts input to last valid color.
	replaceHexInput(&te, "bad")
	te.MoveDown(1)
	if te.HasInvalidHex() || te.ErrText() != "" {
		t.Fatalf("moving away should clear invalid state: invalid=%v err=%q", te.HasInvalidHex(), te.ErrText())
	}
	te.MoveUp(1)
	if got := theme.FormatHexColor(te.Palette().Primary); got != "#00AAFF" {
		t.Fatalf("Primary lost after invalid-then-move: got %s, want #00AAFF", got)
	}

	// Existing custom theme supports delete confirmation (Cancel by default).
	if !te.EnterDeleteConfirm() || te.Stage() != ThemeEditorStageConfirmDelete || te.SelectedDelete() {
		t.Fatalf("EnterDeleteConfirm failed: stage=%v selDel=%v", te.Stage(), te.SelectedDelete())
	}
	te.ToggleDeleteConfirm()
	if !te.SelectedDelete() {
		t.Fatal("ToggleDeleteConfirm did not select Delete")
	}
	te.CancelDelete()
	if te.Stage() != ThemeEditorStageEdit {
		t.Fatalf("CancelDelete stage = %v, want Edit", te.Stage())
	}
}

func TestThemeEditorRenderModesSolidTransparentASCIINoColorAndSizes(t *testing.T) {
	pal := theme.ClonePalette(theme.Default(true).Palette, "solar")

	// 1. Solid color mode: every cell carries explicit BG across all 3 stages.
	te := NewThemeEditorWithTheme(theme.Build(pal))
	te.SetSize(80, 24)
	for _, stage := range []string{"name", "edit", "delete"} {
		switch stage {
		case "name":
			te.OpenNew(pal, nil)
		case "edit":
			te.OpenEdit(pal)
		case "delete":
			te.OpenEdit(pal)
			te.EnterDeleteConfirm()
		}
		content, x, y, _ := te.Render()
		lines := strings.Split(content, "\n")
		if x < 0 || y < 0 || len(lines) == 0 {
			t.Fatalf("solid %s invalid render: (%d,%d) lines=%d", stage, x, y, len(lines))
		}
		boxW := len([]rune(ingest.StripControl(lines[0])))
		for i, line := range lines {
			assertAllCellsHaveExplicitBG(t, fmt.Sprintf("editor-solid-%s[%d]", stage, i), line, boxW)
		}
		if stage == "name" {
			// Crush-style compact New Theme box: no extra helper copy, only Title + input + hints.
			if len(lines) != 9 {
				t.Errorf("New Theme dialog height = %d lines, want compact 9 lines:\n%s", len(lines), ingest.StripControl(content))
			}
			plain := ingest.StripControl(content)
			if strings.Contains(plain, "Starts from") {
				t.Errorf("New Theme dialog should stay minimal without helper copy:\n%s", plain)
			}
		}
		if stage == "edit" {
			// Crush-style Edit Theme has no Primary highlight selector fill on role rows
			// (Primary is #6B50FF = 48;2;107;80;255).
			if strings.Contains(content, "48;2;107;80;255") {
				t.Errorf("Edit Theme row must not render a Primary highlight selector bar")
			}
			plain := ingest.StripControl(content)
			if !strings.Contains(plain, "■") || strings.Contains(plain, "■■") {
				t.Errorf("Edit Theme should render single-cell ■ swatch:\n%s", plain)
			}
		}
	}

	// 2. NO_COLOR + ASCII mode: zero ANSI sequences and pure 7-bit ASCII across all 3 stages.
	ncASCII := theme.NoColor().WithASCII(true)
	teNC := NewThemeEditorWithTheme(ncASCII)
	teNC.SetSize(80, 24)
	for _, stage := range []string{"name", "edit", "delete"} {
		switch stage {
		case "name":
			teNC.OpenNew(pal, nil)
		case "edit":
			teNC.OpenEdit(pal)
		case "delete":
			teNC.OpenEdit(pal)
			teNC.EnterDeleteConfirm()
		}
		content, _, _, _ := teNC.Render()
		if strings.Contains(content, "\x1b") {
			t.Fatalf("NO_COLOR %s emitted ANSI: %q", stage, content)
		}
		for i := 0; i < len(content); i++ {
			if content[i] > 0x7e {
				t.Fatalf("ASCII %s emitted non-ASCII byte 0x%02x in %q", stage, content[i], content)
			}
		}
	}

	// 3. Transparent mode: keeps foreground/border styling without background fill on surface/border lines.
	tr := theme.Build(pal).WithTransparent(true)
	teTR := NewThemeEditorWithTheme(tr)
	teTR.SetSize(80, 24)
	teTR.OpenEdit(pal)
	trOut, _, _, _ := teTR.Render()
	trLines := strings.Split(trOut, "\n")
	if len(trLines) < 3 {
		t.Fatalf("transparent render too short: %d lines", len(trLines))
	}
	// Top border and title line must not emit background SGRs (48;2;...) in transparent mode.
	if strings.Contains(trLines[0], "48;2;") {
		t.Errorf("transparent editor top border leaked background SGR: %q", trLines[0])
	}

	// 4. Zero, tiny, and wide terminals never panic and PlainText stays readable.
	for _, sz := range [][2]int{{0, 0}, {8, 4}, {20, 8}, {40, 14}, {80, 24}, {180, 50}} {
		te.SetSize(sz[0], sz[1])
		c, rx, ry, _ := te.Render()
		if sz[0] == 0 || sz[1] == 0 {
			if c != "" {
				t.Errorf("size %dx%d rendered non-empty content", sz[0], sz[1])
			}
			if pt := te.PlainText(); pt == "" {
				t.Error("PlainText returned empty string")
			}
			continue
		}
		if rx < 0 || ry < 0 {
			t.Errorf("size %dx%d negative coords (%d,%d)", sz[0], sz[1], rx, ry)
		}
	}
}
