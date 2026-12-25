package ui

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

func newThemePickerTestModel(t *testing.T, cfgTheme *theme.Theme) Model {
	t.Helper()
	t.Setenv("NO_COLOR", "")
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	st.AppendBatch([]parser.Entry{
		{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "tr-1", SpanID: "sp-1", Duration: 120 * time.Millisecond, HasDuration: true, Message: "request received"},
		{Time: base.Add(40 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "db", TraceID: "tr-1", SpanID: "sp-2", ParentSpanID: "sp-1", Duration: 80 * time.Millisecond, HasDuration: true, Message: "connection timeout"},
	})

	m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: cfgTheme})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	return next.(Model)
}

func TestModelNoDedicatedThemePickerShortcut(t *testing.T) {
	m := newThemePickerTestModel(t, nil)

	// Neither ctrl+t nor T should open the theme picker directly.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	if m.ThemePickerOpen() {
		t.Fatal("ctrl+t must not open the theme picker directly")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'T', Text: "T"})
	if m.ThemePickerOpen() {
		t.Fatal("T must not open the theme picker directly")
	}
}

func TestModelOpenThemePickerLivePreviewCommitAndPinning(t *testing.T) {
	m := newThemePickerTestModel(t, nil)
	if m.Theme().Name() != "tracepipe-conduit" {
		t.Fatalf("initial theme = %q, want tracepipe-conduit", m.Theme().Name())
	}

	// Open via exported OpenThemePicker() method (the seam M5.6 will call).
	_ = m.OpenThemePicker()
	if !m.ThemePickerOpen() {
		t.Fatal("expected ThemePickerOpen() == true")
	}
	v := m.View()
	if v.Cursor == nil {
		t.Fatal("expected non-nil terminal cursor while theme picker is open")
	}
	plain := ingest.StripControl(v.Content)
	for _, want := range []string{"Themes ╱", "> Type to filter", "System ─", "Tracepipe Conduit", "current", "enter confirm • esc exit • ↑/↓ choose"} {
		if !strings.Contains(plain, want) {
			t.Errorf("view missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "●") || strings.Contains(plain, "> Tracepipe Conduit") {
		t.Errorf("theme picker view must not render '>' or '●' row markers:\n%s", plain)
	}

	// Verify every rendered line at 100x24 carries explicit backgrounds.
	lines := strings.Split(v.Content, "\n")
	if len(lines) != 24 {
		t.Fatalf("rendered %d lines, want 24", len(lines))
	}
	for i, line := range lines {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("theme-picker-100x24[%d]", i), line, 100)
	}

	// Re-calling OpenThemePicker while already open must not clobber rollback state.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown}) // rose-pine-dawn
	if m.Theme().Name() != "rose-pine-dawn" {
		t.Fatalf("live preview after Down = %q, want rose-pine-dawn", m.Theme().Name())
	}
	_ = m.OpenThemePicker()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.Theme().Name() != "tracepipe-conduit" {
		t.Fatalf("esc after duplicate OpenThemePicker restored %q, want tracepipe-conduit", m.Theme().Name())
	}

	// Re-open, filter to "gruv", verify live preview updates immediately, then commit with enter.
	_ = m.OpenThemePicker()
	m = typePickerChars(m, "gruv")
	if m.Theme().Name() != "gruvbox-dark" {
		t.Fatalf("live preview after typing 'gruv' = %q, want gruvbox-dark", m.Theme().Name())
	}
	// Check that SetTheme propagated into rendered header & table (gruvbox BgBase #282828 = 40;40;40).
	previewContent := m.View().Content
	if !strings.Contains(previewContent, "48;2;40;40;40") {
		t.Errorf("live preview did not propagate gruvbox-dark BgBase (#282828) to screen")
	}

	// ctrl+p must be ignored (reserved for M5.6 command palette).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if m.ThemePicker().Query() != "gruv" || m.Theme().Name() != "gruvbox-dark" {
		t.Fatalf("ctrl+p mutated theme picker state: query=%q theme=%q", m.ThemePicker().Query(), m.Theme().Name())
	}

	// Enter commits gruvbox-dark and pins explicitTheme = true.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ThemePickerOpen() {
		t.Fatal("expected theme picker to close on enter")
	}
	if m.Theme().Name() != "gruvbox-dark" {
		t.Fatalf("committed theme = %q, want gruvbox-dark", m.Theme().Name())
	}

	// Subsequent BackgroundColorMsg must not overwrite the user-picked theme.
	next, _ := m.Update(tea.BackgroundColorMsg{Color: color.White})
	m = next.(Model)
	if m.Theme().Name() != "gruvbox-dark" {
		t.Fatalf("BackgroundColorMsg overwrote committed theme to %q", m.Theme().Name())
	}

	// Confirm SetTheme propagated to child components (inspector, waterfall, help, quit)
	// by opening inspector and checking gruvbox BgBase is rendered.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.InspectorOpen() {
		t.Fatal("expected inspector to open")
	}
	if !strings.Contains(m.View().Content, "48;2;40;40;40") {
		t.Error("inspector view missing committed gruvbox-dark BgBase")
	}
}

func TestModelOpenThemePickerEscRollbackAndBackgroundColorMsg(t *testing.T) {
	t.Run("auto mode preserved on esc including BackgroundColorMsg while open", func(t *testing.T) {
		m := newThemePickerTestModel(t, nil)
		_ = m.OpenThemePicker()

		// Move down to preview deckard (tracepipe-conduit -> rose-pine-dawn -> gruvbox-dark -> deckard).
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
		if m.Theme().Name() != "deckard" {
			t.Fatalf("preview theme = %q, want deckard", m.Theme().Name())
		}

		// Terminal reports light background while picker is open: live preview stays on deckard.
		next, _ := m.Update(tea.BackgroundColorMsg{Color: color.White})
		m = next.(Model)
		if m.Theme().Name() != "deckard" {
			t.Fatalf("BackgroundColorMsg clobbered live preview: got %q, want deckard", m.Theme().Name())
		}

		// Pressing esc rolls back to updated auto theme (rose-pine-dawn) and keeps auto tracking.
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		if m.ThemePickerOpen() {
			t.Fatal("expected picker to close on esc")
		}
		if m.Theme().Name() != "rose-pine-dawn" {
			t.Fatalf("esc restored %q, want rose-pine-dawn", m.Theme().Name())
		}

		// Auto tracking still active after rollback: dark BackgroundColorMsg switches back to tracepipe-conduit.
		next, _ = m.Update(tea.BackgroundColorMsg{Color: color.Black})
		m = next.(Model)
		if m.Theme().Name() != "tracepipe-conduit" {
			t.Fatalf("auto mode lost after esc rollback: got %q, want tracepipe-conduit", m.Theme().Name())
		}
	})

	t.Run("explicit theme preserved on esc", func(t *testing.T) {
		nostromo, err := theme.ByName("nostromo")
		if err != nil {
			t.Fatal(err)
		}
		m := newThemePickerTestModel(t, &nostromo)
		_ = m.OpenThemePicker()

		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
		if m.Theme().Name() == "nostromo" {
			t.Fatal("expected live preview to switch away from nostromo")
		}
		// Light BackgroundColorMsg must not alter pinned rollback target.
		next, _ := m.Update(tea.BackgroundColorMsg{Color: color.White})
		m = next.(Model)

		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		if m.Theme().Name() != "nostromo" {
			t.Fatalf("esc restored %q, want pinned nostromo", m.Theme().Name())
		}
	})
}

func TestModelThemePickerNoColorZeroANSIWheelPasteAndStacking(t *testing.T) {
	m := newThemePickerTestModel(t, nil)
	_ = m.OpenThemePicker()

	// Mouse wheel moves selection and live-previews: wheel up once lands on
	// "New Theme…" (keeping preview steady), wheel up again wraps to no-color.
	next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(Model)
	if !m.ThemePicker().SelectedIsNewTheme() || m.Theme().Name() != "tracepipe-conduit" {
		t.Fatalf("first wheel up = (isNew=%v, theme=%q), want (true, tracepipe-conduit)",
			m.ThemePicker().SelectedIsNewTheme(), m.Theme().Name())
	}
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(Model)
	if !m.Theme().IsNoColor() || m.Theme().Name() != "no-color" {
		t.Fatalf("second wheel up wrap = %q, want no-color", m.Theme().Name())
	}

	// Live preview of no-color must emit zero ANSI sequences across the entire screen.
	if v := m.View(); strings.Contains(v.Content, "\x1b") {
		t.Fatalf("no-color live preview emitted ANSI sequences: %q", v.Content)
	}

	// PasteMsg filters and updates live preview.
	next, _ = m.Update(tea.PasteMsg{Content: "moon"})
	m = next.(Model)
	if m.Theme().Name() != "rose-pine-moon" {
		t.Fatalf("after paste 'moon': theme = %q, want rose-pine-moon", m.Theme().Name())
	}

	// Pressing '?' opens Help on top of theme picker; esc closes Help first.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '?', Text: "?"})
	if !m.HelpOpen() || !m.ThemePickerOpen() {
		t.Fatalf("expected Help stacked over ThemePicker: help=%v picker=%v", m.HelpOpen(), m.ThemePickerOpen())
	}
	if m.View().Cursor != nil {
		t.Error("expected nil cursor when Help overlays ThemePicker")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.HelpOpen() || !m.ThemePickerOpen() {
		t.Fatalf("after esc from Help: help=%v picker=%v", m.HelpOpen(), m.ThemePickerOpen())
	}

	// Zero-size fallback renders PlainText.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 0, Height: 0})
	m = next.(Model)
	if !strings.Contains(m.View().Content, "Themes") {
		t.Errorf("zero-size fallback missing Themes:\n%s", m.View().Content)
	}
}

func TestModelThemePickerWorksOverInspectorWaterfallAndContext(t *testing.T) {
	m := newThemePickerTestModel(t, nil)

	// Open inspector, then open theme picker on top of it.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.InspectorOpen() {
		t.Fatal("expected inspector open")
	}
	_ = m.OpenThemePicker()
	m = typePickerChars(m, "deckard")
	if m.Theme().Name() != "deckard" {
		t.Fatalf("theme over inspector = %q, want deckard", m.Theme().Name())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ThemePickerOpen() || !m.InspectorOpen() {
		t.Fatalf("after committing theme over inspector: picker=%v inspector=%v", m.ThemePickerOpen(), m.InspectorOpen())
	}
	// Close inspector, open waterfall, open theme picker and switch to rose-pine-moon.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Text: "w"})
	if !m.WaterfallActive() {
		t.Fatal("expected waterfall active")
	}
	_ = m.OpenThemePicker()
	m = typePickerChars(m, "rose-pine-moon")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.Theme().Name() != "rose-pine-moon" {
		t.Fatalf("theme over waterfall = %q, want rose-pine-moon", m.Theme().Name())
	}
}

func runBatchCmds(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	msg := cmd()
	if msg == nil {
		return m
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, sub := range batch {
			m = runBatchCmds(m, sub)
		}
		return m
	}
	next, _ := m.Update(msg)
	return next.(Model)
}

func TestModelCustomThemeCreateEditSaveDeleteRollbackAndPersistence(t *testing.T) {
	t.Cleanup(func() { theme.SetCustomThemes(nil) })
	t.Setenv("NO_COLOR", "")

	baseDir := t.TempDir()
	cfgPath := filepath.Join(baseDir, "config.toml")
	themesDir := filepath.Join(baseDir, "themes")

	st := store.New(store.Config{MaxEntries: 100})
	st.AppendBatch([]parser.Entry{
		{Time: time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC), HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "tr-1", Message: "hello"},
	})

	m := NewModel(Config{
		Store:          st,
		Mode:           ModeStdin,
		ConfigPath:     cfgPath,
		ThemesDir:      themesDir,
		NoticeDuration: time.Millisecond,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 26})
	m = next.(Model)

	// 1. Open ThemePicker -> select "New Theme…" -> name "my-ocean" -> edit Primary -> live preview without writing.
	_ = m.OpenThemePicker()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyUp}) // moves from tracepipe-conduit to "New Theme…"
	if !m.ThemePicker().SelectedIsNewTheme() {
		t.Fatal("expected New Theme row selected")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.ThemeEditorOpen() || m.ThemeEditor().Stage() != overlays.ThemeEditorStageName {
		t.Fatalf("expected ThemeEditor Name stage: open=%v stage=%v", m.ThemeEditorOpen(), m.ThemeEditor().Stage())
	}

	// Colliding built-in name rejected with inline error.
	m = typePickerChars(m, "deckard")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ThemeEditor().Stage() != overlays.ThemeEditorStageName || m.ThemeEditor().ErrText() == "" {
		t.Fatalf("built-in collision should stay in Name stage with error: stage=%v err=%q", m.ThemeEditor().Stage(), m.ThemeEditor().ErrText())
	}

	// Clear and type valid slug "my-ocean".
	for i := 0; i < 10; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	m = typePickerChars(m, "my-ocean")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ThemeEditor().Stage() != overlays.ThemeEditorStageEdit {
		t.Fatalf("expected Edit stage after valid name, got %v", m.ThemeEditor().Stage())
	}

	// Live preview edit on role 0 (primary): change to #123456.
	for i := 0; i < 10; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	m = typePickerChars(m, "#123456")
	if got := theme.FormatHexColor(m.Theme().Palette.Primary); got != "#123456" {
		t.Fatalf("live preview Primary = %s, want #123456", got)
	}
	// No disk writes during live preview!
	if _, err := os.Stat(themesDir); !os.IsNotExist(err) {
		t.Fatalf("live preview wrote to themesDir prematurely (stat err=%v)", err)
	}

	// Press esc: rolls back live preview without writing anything to disk.
	var cmd tea.Cmd
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.ThemeEditorOpen() || !m.ThemePickerOpen() {
		t.Fatalf("esc from editor should return to ThemePicker: editor=%v picker=%v", m.ThemeEditorOpen(), m.ThemePickerOpen())
	}
	if m.Theme().Name() != "tracepipe-conduit" {
		t.Fatalf("esc did not roll back theme: got %q, want tracepipe-conduit", m.Theme().Name())
	}
	if _, err := os.Stat(themesDir); !os.IsNotExist(err) {
		t.Fatalf("esc rollback created themesDir (stat err=%v)", err)
	}
	_ = cmd

	// 2. Create again, test invalid hex refusal, then save atomically via tea.Cmd.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter}) // still on "New Theme…"
	m = typePickerChars(m, "my-ocean")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})

	// Type invalid hex and try ctrl+s: must refuse save and keep last valid Primary.
	for i := 0; i < 10; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	m = typePickerChars(m, "#nope")
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if cmd != nil || !m.ThemeEditorOpen() || !m.ThemeEditor().HasInvalidHex() {
		t.Fatalf("ctrl+s with invalid hex should refuse save: cmd=%v open=%v invalid=%v",
			cmd != nil, m.ThemeEditorOpen(), m.ThemeEditor().HasInvalidHex())
	}

	// Fix hex to #0af -> #00AAFF and save via ctrl+s.
	for i := 0; i < 10; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	m = typePickerChars(m, "#0af")
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("expected non-nil async save tea.Cmd on ctrl+s")
	}
	// File must NOT exist before tea.Cmd executes!
	themeFile := filepath.Join(themesDir, "my-ocean.toml")
	if _, err := os.Stat(themeFile); !os.IsNotExist(err) {
		t.Fatalf("save happened synchronously in Update() instead of tea.Cmd")
	}

	// Execute save tea.Cmd and chained config.toml save.
	savedMsg := cmd()
	nextModel, postSaveCmd := m.Update(savedMsg)
	m = runBatchCmds(nextModel.(Model), postSaveCmd)

	if m.ThemeEditorOpen() || m.ThemePickerOpen() {
		t.Fatalf("expected editor and picker closed after save: editor=%v picker=%v", m.ThemeEditorOpen(), m.ThemePickerOpen())
	}
	if m.Theme().Name() != "my-ocean" || !m.Theme().IsCustom() || theme.FormatHexColor(m.Theme().Palette.Primary) != "#00AAFF" {
		t.Fatalf("active theme after save = (%q, custom=%v, primary=%s)",
			m.Theme().Name(), m.Theme().IsCustom(), theme.FormatHexColor(m.Theme().Palette.Primary))
	}
	if _, err := os.Stat(themeFile); err != nil {
		t.Fatalf("expected saved custom theme file at %s: %v", themeFile, err)
	}
	if loadedCfg := config.Load(cfgPath); loadedCfg.Theme != "my-ocean" {
		t.Fatalf("config.toml theme = %q, want my-ocean", loadedCfg.Theme)
	}

	// 3. Re-open ThemePicker: "my-ocean" appears in User section with "current" marker; ctrl+e edits it.
	_ = m.OpenThemePicker()
	plain := ingest.StripControl(m.View().Content)
	if !strings.Contains(plain, "User ─") || !strings.Contains(plain, "my-ocean") || !strings.Contains(plain, "current") {
		t.Errorf("ThemePicker missing User section / my-ocean / current:\n%s", plain)
	}

	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	if !m.ThemeEditorOpen() || m.ThemeEditor().IsNew() || m.ThemeEditor().ThemeName() != "my-ocean" {
		t.Fatalf("ctrl+e did not open editor for my-ocean: open=%v isNew=%v name=%q",
			m.ThemeEditorOpen(), m.ThemeEditor().IsNew(), m.ThemeEditor().ThemeName())
	}

	// Verify explicit backgrounds on every cell while ThemeEditor is open in solid mode.
	edLines := strings.Split(m.View().Content, "\n")
	if len(edLines) != 26 {
		t.Fatalf("rendered %d lines, want 26", len(edLines))
	}
	for i, line := range edLines {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("theme-editor-100x26[%d]", i), line, 100)
	}

	// 4. Delete with confirmation from ThemeEditor (ctrl+x -> y) removes file, falls back to default, updates config.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	if m.ThemeEditor().Stage() != overlays.ThemeEditorStageConfirmDelete {
		t.Fatalf("ctrl+x stage = %v, want ConfirmDelete", m.ThemeEditor().Stage())
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'y', Text: "y"})
	if cmd == nil {
		t.Fatal("expected async delete tea.Cmd on y")
	}
	delMsg := cmd()
	nm, postDelCmd := m.Update(delMsg)
	m = runBatchCmds(nm.(Model), postDelCmd)

	if _, err := os.Stat(themeFile); !os.IsNotExist(err) {
		t.Fatalf("deleted theme file still exists (stat err=%v)", err)
	}
	if m.Theme().Name() != "tracepipe-conduit" {
		t.Fatalf("after deleting active custom theme, theme = %q, want tracepipe-conduit", m.Theme().Name())
	}
	if len(m.CustomThemes()) != 0 {
		t.Fatalf("CustomThemes() len = %d, want 0", len(m.CustomThemes()))
	}
	if loadedCfg := config.Load(cfgPath); loadedCfg.Theme != "" {
		t.Fatalf("config.toml theme after deleting active custom theme = %q, want empty", loadedCfg.Theme)
	}

	// 5. Delete via ThemePicker inline confirmation (ctrl+x -> y) and check ASCII/transparent/NO_COLOR safety.
	savedPal := theme.ClonePalette(theme.Default(true).Palette, "solar")
	if _, err := theme.SaveCustom(themesDir, savedPal); err != nil {
		t.Fatal(err)
	}
	m2 := NewModel(Config{
		Store:          st,
		Mode:           ModeStdin,
		ConfigPath:     cfgPath,
		ThemesDir:      themesDir,
		CustomThemes:   theme.LoadCustom(themesDir),
		ASCII:          true,
		Transparent:    true,
		NoticeDuration: time.Millisecond,
	})
	nm2, _ := m2.Update(tea.WindowSizeMsg{Width: 100, Height: 26})
	m2 = nm2.(Model)

	_ = m2.OpenThemePicker()
	m2 = typePickerChars(m2, "solar")
	if !m2.ThemePicker().SelectedIsCustom() {
		t.Fatal("expected solar custom theme selected in picker")
	}
	// Verify ASCII rendering in picker User section.
	asciiPlain := ingest.StripControl(m2.View().Content)
	if !strings.Contains(asciiPlain, "User -") {
		t.Errorf("ASCII ThemePicker missing 'User -':\n%s", asciiPlain)
	}
	// Inline delete confirmation via ctrl+x -> y.
	m2, _ = pressKey(m2, tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	if !m2.ThemePicker().ConfirmingDelete() {
		t.Fatal("expected ThemePicker confirming delete")
	}
	m2, cmd = pressKey(m2, tea.KeyPressMsg{Code: 'y', Text: "y"})
	if cmd == nil {
		t.Fatal("expected delete tea.Cmd from ThemePicker")
	}
	delMsg2 := cmd()
	nm2, postDelCmd2 := m2.Update(delMsg2)
	m2 = runBatchCmds(nm2.(Model), postDelCmd2)
	if len(m2.CustomThemes()) != 0 {
		t.Fatalf("expected 0 custom themes after picker delete, got %d", len(m2.CustomThemes()))
	}
	if _, err := os.Stat(filepath.Join(themesDir, "solar.toml")); !os.IsNotExist(err) {
		t.Fatal("solar.toml should be deleted")
	}
}
