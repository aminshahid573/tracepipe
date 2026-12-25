package overlays

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func typeTextIntoThemePicker(tp *ThemePicker, s string) {
	for _, r := range s {
		tp.UpdateInput(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func TestThemePickerEntriesFilteringNavigationAndWrapAround(t *testing.T) {
	wantThemes := []string{
		"tracepipe-conduit",
		"rose-pine-dawn",
		"gruvbox-dark",
		"deckard",
		"nostromo",
		"rose-pine",
		"rose-pine-moon",
		"no-color",
	}

	tp := NewThemePicker(true)
	tp.SetSize(80, 24)
	tp.Open(theme.Default(true))

	// 1 ("New Theme…") + 8 built-ins = 9 selectable rows; cursor opens on tracepipe-conduit (index 1).
	if tp.VisibleCount() != len(wantThemes)+1 {
		t.Fatalf("VisibleCount() = %d, want %d", tp.VisibleCount(), len(wantThemes)+1)
	}
	if tp.CurrentName() != "tracepipe-conduit" {
		t.Fatalf("CurrentName() = %q, want tracepipe-conduit", tp.CurrentName())
	}
	if tp.Cursor() != 1 {
		t.Fatalf("initial Cursor() = %d, want 1 (tracepipe-conduit below New Theme)", tp.Cursor())
	}

	// Verify all 8 built-in themes appear in exact order and resolve cleanly.
	for i, want := range wantThemes {
		if i > 0 {
			if !tp.MoveDown(1) {
				t.Fatalf("MoveDown at index %d returned false", i-1)
			}
		}
		gotName, ok := tp.SelectedName()
		if !ok || gotName != want {
			t.Fatalf("row %d: SelectedName() = (%q, %v), want (%q, true)", i, gotName, ok, want)
		}
		gotTheme, ok := tp.SelectedTheme()
		if !ok || gotTheme.Name() != want {
			t.Fatalf("row %d: SelectedTheme().Name() = (%q, %v), want (%q, true)", i, gotTheme.Name(), ok, want)
		}
	}

	// Single-step MoveDown from last item wraps around to index 0 ("New Theme…").
	if !tp.MoveDown(1) || tp.Cursor() != 0 || !tp.SelectedIsNewTheme() {
		t.Fatalf("MoveDown wrap-around failed: cursor = %d, isNew = %v, want 0/true", tp.Cursor(), tp.SelectedIsNewTheme())
	}
	if _, ok := tp.SelectedTheme(); ok {
		t.Fatal("SelectedTheme() on New Theme row must return false")
	}
	// Single-step MoveUp from index 0 wraps around to last item (no-color).
	if !tp.MoveUp(1) || tp.Cursor() != len(wantThemes) {
		t.Fatalf("MoveUp wrap-around failed: cursor = %d, want %d", tp.Cursor(), len(wantThemes))
	}

	// GotoTop / GotoBottom / PageUp / PageDown clamp without wrapping.
	if !tp.GotoTop() || tp.Cursor() != 0 || !tp.SelectedIsNewTheme() {
		t.Fatalf("GotoTop cursor = %d (isNew=%v), want 0 (true)", tp.Cursor(), tp.SelectedIsNewTheme())
	}
	if tp.GotoTop() {
		t.Fatal("GotoTop at top should return false")
	}
	if !tp.GotoBottom() || tp.Cursor() != len(wantThemes) {
		t.Fatalf("GotoBottom cursor = %d, want %d", tp.Cursor(), len(wantThemes))
	}
	if tp.GotoBottom() {
		t.Fatal("GotoBottom at bottom should return false")
	}
	if !tp.PageUp() || tp.Cursor() != 0 {
		t.Fatalf("PageUp cursor = %d, want 0", tp.Cursor())
	}
	if !tp.PageDown() || tp.Cursor() != len(wantThemes) {
		t.Fatalf("PageDown cursor = %d, want %d", tp.Cursor(), len(wantThemes))
	}

	// Opening with another active theme positions cursor on it.
	nostromo, err := theme.ByName("nostromo")
	if err != nil {
		t.Fatal(err)
	}
	tp.Open(nostromo)
	if name, ok := tp.SelectedName(); !ok || name != "nostromo" {
		t.Fatalf("after Open(nostromo): SelectedName() = (%q, %v), want nostromo", name, ok)
	}
	if tp.CurrentName() != "nostromo" {
		t.Fatalf("CurrentName() = %q, want nostromo", tp.CurrentName())
	}

	// Case-insensitive filtering matches both ID ("ROSE") and display name ("Conduit").
	typeTextIntoThemePicker(&tp, "ROSE")
	if tp.VisibleCount() != 3 {
		t.Fatalf("filter 'ROSE' visible = %d, want 3 (rose-pine-dawn, rose-pine, rose-pine-moon)", tp.VisibleCount())
	}
	if name, ok := tp.SelectedName(); !ok || name != "rose-pine-dawn" {
		t.Fatalf("first match for 'ROSE' = (%q, %v), want rose-pine-dawn", name, ok)
	}
	confirmed, ok := tp.Confirm()
	if !ok || confirmed.Name() != "rose-pine-dawn" {
		t.Fatalf("Confirm() = (%q, %v), want rose-pine-dawn", confirmed.Name(), ok)
	}

	// No-match filter yields Confirm() == (_, false) and shows "No matches.".
	typeTextIntoThemePicker(&tp, "-nonexistent")
	if tp.VisibleCount() != 0 {
		t.Fatalf("no-match visible = %d, want 0", tp.VisibleCount())
	}
	if _, ok := tp.Confirm(); ok {
		t.Fatal("Confirm() on no-match must return false")
	}
	content, _, _, _ := tp.Render()
	plain := ingest.StripControl(content)
	if !strings.Contains(plain, DefaultEmptyListMessage) {
		t.Errorf("no-match render missing %q:\n%s", DefaultEmptyListMessage, plain)
	}
	if strings.Contains(plain, "System ─") {
		t.Errorf("no-match render should hide System section header:\n%s", plain)
	}
}

func TestThemePickerFixedHeightAcrossFiltering(t *testing.T) {
	tp := NewThemePicker(true)
	tp.SetSize(80, 24)
	tp.Open(theme.Default(true))

	unfilteredLay := tp.resolveLayout()
	unfilteredContent, ux, uy, _ := tp.Render()
	unfilteredLines := strings.Split(unfilteredContent, "\n")

	// Filter down to 1 match ("deckard"): box height and position must stay identical.
	typeTextIntoThemePicker(&tp, "deck")
	if tp.VisibleCount() != 1 {
		t.Fatalf("visible = %d, want 1", tp.VisibleCount())
	}
	filteredLay := tp.resolveLayout()
	filteredContent, fx, fy, _ := tp.Render()
	filteredLines := strings.Split(filteredContent, "\n")

	if filteredLay.BoxH != unfilteredLay.BoxH || len(filteredLines) != len(unfilteredLines) || fx != ux || fy != uy {
		t.Fatalf("filtering changed dialog geometry: before=(%d,%d %dx%d/%d lines) after=(%d,%d %dx%d/%d lines)",
			ux, uy, unfilteredLay.BoxW, unfilteredLay.BoxH, len(unfilteredLines),
			fx, fy, filteredLay.BoxW, filteredLay.BoxH, len(filteredLines))
	}

	// Filter down to 0 matches ("zzz"): box height and position still stay identical.
	typeTextIntoThemePicker(&tp, "zzz")
	if tp.VisibleCount() != 0 {
		t.Fatalf("visible = %d, want 0", tp.VisibleCount())
	}
	emptyLay := tp.resolveLayout()
	emptyContent, ex, ey, _ := tp.Render()
	if emptyLay.BoxH != unfilteredLay.BoxH || len(strings.Split(emptyContent, "\n")) != len(unfilteredLines) || ex != ux || ey != uy {
		t.Fatalf("empty filter changed dialog geometry: before=(%d,%d %dx%d) after=(%d,%d %dx%d)",
			ux, uy, unfilteredLay.BoxW, unfilteredLay.BoxH, ex, ey, emptyLay.BoxW, emptyLay.BoxH)
	}
}

func TestThemePickerRenderCrushChromeExplicitBGAndNoColor(t *testing.T) {
	for _, tc := range []struct {
		name string
		th   theme.Theme
	}{
		{"dark-default", theme.Default(true)},
		{"light-default", theme.Default(false)},
		{"gruvbox-dark", mustThemeByName(t, "gruvbox-dark")},
		{"deckard", mustThemeByName(t, "deckard")},
		{"nostromo", mustThemeByName(t, "nostromo")},
		{"rose-pine", mustThemeByName(t, "rose-pine")},
		{"rose-pine-moon", mustThemeByName(t, "rose-pine-moon")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tp := NewThemePickerWithTheme(tc.th)
			tp.SetSize(80, 24)
			tp.Open(tc.th)

			content, x, y, cur := tp.Render()
			if content == "" {
				t.Fatal("Render() returned empty content")
			}
			lay := tp.resolveLayout()
			if lay.BoxW > DefaultDialogMaxWidth {
				t.Fatalf("BoxW = %d exceeds 70-cell cap", lay.BoxW)
			}
			lines := strings.Split(content, "\n")
			if len(lines) != lay.BoxH {
				t.Fatalf("rendered %d lines, want %d", len(lines), lay.BoxH)
			}
			if x < 0 || y < 0 || x+lay.BoxW > 80 || y+lay.BoxH > 24 {
				t.Fatalf("placement (%d,%d) %dx%d overflows 80x24", x, y, lay.BoxW, lay.BoxH)
			}
			for i, line := range lines {
				assertAllCellsHaveExplicitBG(t, fmt.Sprintf("%s[%d]", tc.name, i), line, lay.BoxW)
			}
			if cur == nil {
				t.Fatal("expected non-nil translated cursor")
			}
			if cur.X < x || cur.X >= x+lay.BoxW || cur.Y < y || cur.Y >= y+lay.BoxH {
				t.Fatalf("cursor (%d,%d) outside box (%d,%d,%d,%d)", cur.X, cur.Y, x, y, lay.BoxW, lay.BoxH)
			}

			plain := ingest.StripControl(content)
			for _, want := range []string{
				"Themes ╱",
				"> Type to filter",
				"System ─",
				" " + tc.th.DisplayName(),
				"current",
				"enter confirm • esc exit • ↑/↓ choose",
			} {
				if !strings.Contains(plain, want) {
					t.Errorf("theme %s render missing %q:\n%s", tc.name, want, plain)
				}
			}
			// Color mode rows must not draw '>' or '●' prefixes (just selector bar on current row).
			if strings.Contains(plain, "●") || strings.Contains(plain, "> "+tc.th.DisplayName()) {
				t.Errorf("theme %s render must not show '>' or '●' row markers:\n%s", tc.name, plain)
			}
		})
	}

	// NO_COLOR must emit zero ANSI sequences while keeping selection and "current" legible.
	nc := theme.NoColor()
	tpNC := NewThemePickerWithTheme(nc)
	tpNC.SetSize(80, 24)
	tpNC.Open(nc)
	content, _, _, _ := tpNC.Render()
	if strings.Contains(content, "\x1b") {
		t.Fatalf("NO_COLOR theme picker emitted ANSI sequences: %q", content)
	}
	for _, want := range []string{
		"Themes ╱",
		"> Type to filter",
		"System ─",
		"> No Color",
		"current",
		"enter confirm • esc exit • ↑/↓ choose",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("NO_COLOR theme picker missing %q:\n%s", want, content)
		}
	}
	if strings.Contains(content, "●") {
		t.Errorf("NO_COLOR theme picker must not show '●':\n%s", content)
	}
}

func TestThemePickerResponsiveSizingScrollbarAndPlainText(t *testing.T) {
	tp := NewThemePicker(true)
	tp.Open(theme.Default(true))

	// Short terminal triggers vertical scrollbar when 9 body rows overflow.
	tp.SetSize(80, 13)
	lay := tp.resolveLayout()
	if !lay.ShowScrollbar {
		t.Fatalf("expected scrollbar on 80x13 terminal (bodyH=%d, total=%d)", lay.BodyH, tp.totalBodyLines())
	}
	tp.GotoBottom()
	content, x, y, _ := tp.Render()
	lines := strings.Split(content, "\n")
	if len(lines) != lay.BoxH {
		t.Fatalf("80x13 rendered %d lines, want %d", len(lines), lay.BoxH)
	}
	for i, line := range lines {
		assertAllCellsHaveExplicitBG(t, fmt.Sprintf("80x13[%d]", i), line, lay.BoxW)
	}
	plain := ingest.StripControl(content)
	if !strings.Contains(plain, "┃") || !strings.Contains(plain, "No Color") {
		t.Errorf("scrolled 80x13 view missing scrollbar thumb or bottom item:\n%s", plain)
	}
	if x < 0 || y < 0 {
		t.Fatalf("80x13 negative coords (%d,%d)", x, y)
	}

	// Wide terminal enforces 70-cell cap and fixed 20-row height.
	tp.SetSize(180, 50)
	wideLay := tp.resolveLayout()
	if wideLay.BoxW != DefaultDialogMaxWidth {
		t.Fatalf("180x50 BoxW = %d, want %d", wideLay.BoxW, DefaultDialogMaxWidth)
	}
	if wideLay.BoxH != themePickerMaxHeight {
		t.Fatalf("180x50 BoxH = %d, want %d", wideLay.BoxH, themePickerMaxHeight)
	}

	// Zero, tiny, and narrow terminals never panic.
	for _, sz := range [][2]int{{0, 0}, {8, 4}, {18, 8}, {28, 12}, {80, 24}, {180, 50}} {
		tp.SetSize(sz[0], sz[1])
		c, rx, ry, _ := tp.Render()
		if sz[0] == 0 || sz[1] == 0 {
			if c != "" {
				t.Errorf("size %dx%d rendered non-empty content", sz[0], sz[1])
			}
			pt := tp.PlainText()
			if !strings.Contains(pt, "Themes") || !strings.Contains(pt, "System") {
				t.Errorf("PlainText missing Themes/System:\n%s", pt)
			}
			continue
		}
		if rx < 0 || ry < 0 {
			t.Errorf("size %dx%d produced negative coords (%d,%d)", sz[0], sz[1], rx, ry)
		}
	}
}

func mustThemeByName(t *testing.T, name string) theme.Theme {
	t.Helper()
	th, err := theme.ByName(name)
	if err != nil {
		t.Fatalf("theme.ByName(%q): %v", name, err)
	}
	return th
}

func TestThemePickerUserSectionFuzzyFilterAndDeleteConfirm(t *testing.T) {
	aurora := theme.Build(theme.ClonePalette(theme.Default(true).Palette, "aurora"))
	sunset := theme.Build(theme.ClonePalette(theme.Default(false).Palette, "sunset"))

	tp := NewThemePickerWithTheme(aurora)
	tp.SetSize(80, 24)
	tp.OpenWithCustom(aurora, []theme.Theme{sunset, aurora})

	if tp.CustomCount() != 2 {
		t.Fatalf("CustomCount() = %d, want 2", tp.CustomCount())
	}
	if tp.VisibleCount() != 1+8+2 {
		t.Fatalf("VisibleCount() = %d, want 11", tp.VisibleCount())
	}
	if name, ok := tp.SelectedName(); !ok || name != "aurora" || !tp.SelectedIsCustom() {
		t.Fatalf("opened on custom theme: got (%q, ok=%v, custom=%v)", name, ok, tp.SelectedIsCustom())
	}

	content, _, _, _ := tp.Render()
	plain := ingest.StripControl(content)
	for _, want := range []string{"User ─", "aurora", "current", "ctrl+e edit", "ctrl+x del"} {
		if !strings.Contains(plain, want) {
			t.Errorf("custom theme picker render missing %q:\n%s", want, plain)
		}
	}

	// Fuzzy filter matches non-contiguous characters ("rpm" -> rose-pine-moon, "gvd" -> gruvbox-dark).
	typeTextIntoThemePicker(&tp, "rpm")
	if name, ok := tp.SelectedName(); !ok || name != "rose-pine-moon" {
		t.Fatalf("fuzzy 'rpm' matched (%q, %v), want rose-pine-moon", name, ok)
	}

	// Clear filter, navigate to built-in, verify delete confirm is refused on built-ins.
	tp.OpenWithCustom(theme.Default(true), []theme.Theme{aurora, sunset})
	if tp.EnterDeleteConfirm() {
		t.Fatal("EnterDeleteConfirm must return false on built-in theme")
	}

	// Move to "aurora" and test inline delete confirmation in solid, transparent, ASCII, and NO_COLOR.
	typeTextIntoThemePicker(&tp, "aur")
	if !tp.SelectedIsCustom() {
		t.Fatal("expected aurora custom theme selected")
	}
	if !tp.EnterDeleteConfirm() || !tp.ConfirmingDelete() || tp.DeletingName() != "aurora" || tp.SelectedDelete() {
		t.Fatalf("EnterDeleteConfirm unexpected state: confirming=%v name=%q yes=%v",
			tp.ConfirmingDelete(), tp.DeletingName(), tp.SelectedDelete())
	}
	confirmOut, _, _, cur := tp.Render()
	if cur != nil {
		t.Error("expected nil cursor during delete confirm")
	}
	confirmPlain := ingest.StripControl(confirmOut)
	if !strings.Contains(confirmPlain, `Delete custom theme "aurora"?`) || !strings.Contains(confirmPlain, "Delete") || !strings.Contains(confirmPlain, "Cancel") {
		t.Errorf("delete confirm render missing expected text:\n%s", confirmPlain)
	}
	tp.ToggleDeleteConfirm()
	if !tp.SelectedDelete() {
		t.Error("expected SelectedDelete() == true after toggle")
	}

	// ASCII + NO_COLOR renders pure ASCII with zero ANSI sequences.
	tp.SetTheme(theme.NoColor().WithASCII(true))
	ncConfirm, _, _, _ := tp.Render()
	if strings.Contains(ncConfirm, "\x1b") {
		t.Fatalf("NO_COLOR delete confirm emitted ANSI: %q", ncConfirm)
	}
	for i := 0; i < len(ncConfirm); i++ {
		if ncConfirm[i] > 0x7e {
			t.Fatalf("ASCII delete confirm contained non-ASCII byte 0x%02x", ncConfirm[i])
		}
	}
	tp.CancelDelete()
	if tp.ConfirmingDelete() {
		t.Fatal("expected ConfirmingDelete() == false after CancelDelete()")
	}
}
