package ui

import (
	"errors"
	"fmt"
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

func newPreferencesTestModel(t *testing.T, cfgPath string, overrides ...func(*Config)) Model {
	t.Helper()
	t.Setenv("NO_COLOR", "")

	st := store.New(store.Config{MaxEntries: 200})
	// Use a fixed non-UTC offset so Local/UTC formatting and inspector original
	// timestamp preservation are clearly distinguishable.
	origZone := time.FixedZone("IST", 5*3600+30*60)
	base := time.Date(2026, 12, 25, 14, 30, 0, 0, origZone) // 09:00:00 UTC

	entries := make([]parser.Entry, 0, 30)
	for i := 0; i < 30; i++ {
		ts := base.Add(time.Duration(i) * time.Second)
		raw := fmt.Sprintf(`{"time":%q,"level":"INFO","service":"api","trace_id":"tr-pref","msg":"line-%02d"}`,
			ts.Format(time.RFC3339), i+1)
		e := parser.ParseLine(ingest.Line{Text: raw, Raw: raw, LineNum: int64(i + 1)})
		entries = append(entries, e)
	}
	st.AppendBatch(entries)

	cfg := Config{
		Store:      st,
		Mode:       ModeStdin,
		ConfigPath: cfgPath,
	}
	for _, fn := range overrides {
		fn(&cfg)
	}

	m := NewModel(cfg)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	return next.(Model)
}

func runSaveCmd(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected non-nil save tea.Cmd")
	}
	msg := cmd()
	next, _ := m.Update(msg)
	return next.(Model)
}

func TestModelPreferencesPaletteOpenControlsRollbackCommitAndNoIOInView(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "tracepipe", "config.toml")
	m := newPreferencesTestModel(t, cfgPath)

	// No global shortcut should open Preferences directly.
	for _, k := range []tea.KeyPressMsg{
		{Code: ',', Text: ","},
		{Code: 'P', Text: "P"},
		{Code: ',', Mod: tea.ModCtrl},
	} {
		m, _ = pressKey(m, k)
		if m.PreferencesOpen() {
			t.Fatalf("key %v must not open Preferences directly", k)
		}
	}

	// Open via ctrl+p -> "Preferences"; verify "Themes" remains a separate command.
	m = openPalette(m)
	hasThemes, hasPrefs := false, false
	for i := 0; i < m.CommandPalette().VisibleCount(); i++ {
		cmd, _ := m.CommandPalette().VisibleCommand(i)
		if cmd.ID == paletteCmdThemes && cmd.Name == "Themes" {
			hasThemes = true
		}
		if cmd.ID == paletteCmdPreferences && cmd.Name == "Preferences" && cmd.Shortcut == "" {
			hasPrefs = true
		}
	}
	if !hasThemes || !hasPrefs {
		t.Fatalf("palette missing separate Themes/Preferences commands: themes=%v prefs=%v", hasThemes, hasPrefs)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

	m, _ = runPaletteQuery(m, "Preferences")
	if !m.PreferencesOpen() {
		t.Fatal("expected PreferencesOpen() == true after selecting Preferences in palette")
	}
	if m.CommandPaletteOpen() {
		t.Fatal("command palette should close when Preferences opens")
	}

	// View() must be pure: never creates config.toml and renders explicit backgrounds on every cell.
	v1 := m.View()
	v2 := m.View()
	if v1.Content != v2.Content {
		t.Fatal("View() is not deterministic")
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("View() must not create config.toml (stat err=%v)", err)
	}
	if v1.Cursor != nil {
		t.Error("expected nil cursor while Preferences modal is open")
	}
	lines := strings.Split(v1.Content, "\n")
	if len(lines) != 24 {
		t.Fatalf("rendered %d lines, want 24", len(lines))
	}
	for i, line := range lines {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("prefs-100x24[%d]", i), line, 100)
	}
	plain := ingest.StripControl(v1.Content)
	for _, want := range []string{"Preferences", "Context radius", "Time display", "Reset to defaults"} {
		if !strings.Contains(plain, want) {
			t.Errorf("Preferences view missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(strings.ToLower(plain), "theme") {
		t.Errorf("Preferences modal must not contain a Theme row:\n%s", plain)
	}

	// Live preview edits: increase radius from 5 -> 8, toggle Time display -> UTC.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if m.ContextRadius() != 8 {
		t.Fatalf("live preview ContextRadius = %d, want 8", m.ContextRadius())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if m.TimeZone() != config.TimeZoneUTC {
		t.Fatalf("live preview TimeZone = %q, want utc", m.TimeZone())
	}

	// Esc rolls back pre-open values WITHOUT writing config.toml.
	var cmd tea.Cmd
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd != nil {
		t.Fatalf("esc rollback returned unexpected cmd: %v", cmd)
	}
	if m.PreferencesOpen() {
		t.Fatal("expected Preferences to close on esc")
	}
	if m.ContextRadius() != 5 || m.TimeZone() != config.TimeZoneLocal {
		t.Fatalf("esc did not roll back: radius=%d tz=%q", m.ContextRadius(), m.TimeZone())
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("esc rollback must not write config.toml (stat err=%v)", err)
	}

	// Re-open, edit radius -> 11 and time display -> UTC, commit with enter.
	m.OpenPreferences()
	for i := 0; i < 6; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyRight})
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.PreferencesOpen() {
		t.Fatal("expected Preferences to close on enter")
	}
	// File must NOT be written synchronously inside Update().
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("Update() must not write config synchronously; write must happen in tea.Cmd")
	}
	// Execute the returned tea.Cmd to persist atomically.
	m = runSaveCmd(t, m, cmd)
	gotCfg := config.Load(cfgPath)
	if gotCfg.ContextRadius != 11 || gotCfg.TimeZone != config.TimeZoneUTC || gotCfg.Theme != "" {
		t.Fatalf("persisted config = %+v, want radius=11 tz=utc theme=''", gotCfg)
	}
	if m.Notice() != "" {
		t.Errorf("unexpected error notice after clean save: %q", m.Notice())
	}
}

func TestModelPreferencesResetToDefaults(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	m := newPreferencesTestModel(t, cfgPath, func(c *Config) {
		c.ContextRadius = 15
		c.TimeZone = config.TimeZoneUTC
	})

	// 1. In-place reset via space + esc rolls back without writing (including Transparent -> Solid).
	m = newPreferencesTestModel(t, cfgPath, func(c *Config) {
		c.ContextRadius = 15
		c.TimeZone = config.TimeZoneUTC
		c.Transparent = true
	})
	m.OpenPreferences()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.Preferences().Cursor() != overlays.PrefRowReset {
		t.Fatalf("cursor = %d, want %d", m.Preferences().Cursor(), overlays.PrefRowReset)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if !m.PreferencesOpen() || m.ContextRadius() != 5 || m.TimeZone() != config.TimeZoneLocal || m.Transparent() {
		t.Fatalf("space on Reset should live-preview defaults (Solid): open=%v radius=%d tz=%q transparent=%v",
			m.PreferencesOpen(), m.ContextRadius(), m.TimeZone(), m.Transparent())
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatal("space on Reset must NOT write config.toml before enter")
	}
	m, cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd != nil || m.ContextRadius() != 15 || m.TimeZone() != config.TimeZoneUTC || !m.Transparent() {
		t.Fatalf("esc after preview reset should restore 15/utc/transparent without write: cmd=%v radius=%d tz=%q transparent=%v",
			cmd != nil, m.ContextRadius(), m.TimeZone(), m.Transparent())
	}

	// 2. Enter on Reset row resets to defaults (including Solid) AND commits + saves via tea.Cmd.
	m.OpenPreferences()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.PreferencesOpen() || m.ContextRadius() != 5 || m.TimeZone() != config.TimeZoneLocal || m.Transparent() {
		t.Fatalf("enter on Reset row: open=%v radius=%d tz=%q transparent=%v",
			m.PreferencesOpen(), m.ContextRadius(), m.TimeZone(), m.Transparent())
	}
	m = runSaveCmd(t, m, cmd)
	got := config.Load(cfgPath)
	if got.ContextRadius != 5 || got.TimeZone != config.TimeZoneLocal || got.Transparent {
		t.Fatalf("saved config after reset = %+v, want radius=5 tz=local transparent=false", got)
	}
}

func TestModelPreferencesContextRadiusAffectsContextWindowLive(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	m := newPreferencesTestModel(t, cfgPath)

	// Move to middle entry (seq 15 of 30) and open context view.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"})
	for i := 0; i < 14; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	}
	if m.Table().SelectedSeq() != 15 {
		t.Fatalf("selected seq = %d, want 15", m.Table().SelectedSeq())
	}
	m, _ = pressKey(m, keyContext())
	if !m.ContextActive() {
		t.Fatal("expected context view active")
	}
	// Default radius 5 -> 11 lines (seq 10..20).
	if got := len(m.ContextEntries()); got != 11 {
		t.Fatalf("default ±5 context entries = %d, want 11", got)
	}
	if !strings.Contains(ingest.StripControl(m.View().Content), "±5") {
		t.Error("context bar missing ±5")
	}

	// Open Preferences while in context view and reduce radius to 2 -> live preview immediately updates to 5 lines!
	m.OpenPreferences()
	for i := 0; i < 3; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	}
	if m.ContextRadius() != 2 || len(m.ContextEntries()) != 5 {
		t.Fatalf("live preview ±2 context: radius=%d entries=%d, want 2/5", m.ContextRadius(), len(m.ContextEntries()))
	}
	if !strings.Contains(ingest.StripControl(m.View().Content), "±2") {
		t.Error("context bar did not live-update to ±2")
	}

	// Increase radius to 8 -> live preview updates to 17 lines (seq 7..23).
	for i := 0; i < 6; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyRight})
	}
	if m.ContextRadius() != 8 || len(m.ContextEntries()) != 17 {
		t.Fatalf("live preview ±8 context: radius=%d entries=%d, want 8/17", m.ContextRadius(), len(m.ContextEntries()))
	}

	// Esc restores radius 5 and 11 lines.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.ContextRadius() != 5 || len(m.ContextEntries()) != 11 {
		t.Fatalf("esc restore: radius=%d entries=%d, want 5/11", m.ContextRadius(), len(m.ContextEntries()))
	}
}

func TestModelPreferencesTimeZoneAffectsTableButNotInspector(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	// Entry 1 has timestamp 2026-12-25T14:30:00+05:30 (= 09:00:00 UTC).
	origZone := time.FixedZone("IST", 5*3600+30*60)
	firstTS := time.Date(2026, 12, 25, 14, 30, 0, 0, origZone)
	wantUTC := firstTS.In(time.UTC).Format("15:04:05.000")     // "09:00:00.000"
	wantLocal := firstTS.In(time.Local).Format("15:04:05.000") // host local time

	m := newPreferencesTestModel(t, cfgPath)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"}) // row 1

	// Initially Local.
	tablePlainLocal := ingest.StripControl(m.Table().View())
	if !strings.Contains(tablePlainLocal, wantLocal) {
		t.Errorf("local table missing %q:\n%s", wantLocal, tablePlainLocal)
	}

	// Switch to UTC via Preferences and verify live table update.
	m.OpenPreferences()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runSaveCmd(t, m, cmd)

	tablePlainUTC := ingest.StripControl(m.Table().View())
	if !strings.Contains(tablePlainUTC, wantUTC) {
		t.Errorf("UTC table missing %q:\n%s", wantUTC, tablePlainUTC)
	}

	// Open Inspector: must still show original timestamp & zone (+05:30), NOT UTC.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.InspectorOpen() {
		t.Fatal("expected inspector to open")
	}
	inspPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(inspPlain, "2026-12-25T14:30:00+05:30") {
		t.Errorf("inspector must keep original timestamp and zone (+05:30):\n%s", inspPlain)
	}
}

func TestModelThemePickerPersistenceAndCLIOverridePreservation(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	m := newPreferencesTestModel(t, cfgPath, func(c *Config) {
		c.ContextRadius = 9
		c.TimeZone = config.TimeZoneUTC
	})

	// 1. Esc rollback in ThemePicker must NOT write config.toml.
	_ = m.OpenThemePicker()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd != nil {
		t.Fatalf("ThemePicker esc returned unexpected cmd: %v", cmd)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("ThemePicker esc must not create config.toml")
	}

	// 2. Enter in ThemePicker commits and writes theme via tea.Cmd while keeping radius & timezone.
	_ = m.OpenThemePicker()
	m = typePickerChars(m, "gruv")
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.Theme().Name() != "gruvbox-dark" || m.SavedTheme() != "gruvbox-dark" {
		t.Fatalf("committed theme = %q savedTheme = %q, want gruvbox-dark", m.Theme().Name(), m.SavedTheme())
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatal("ThemePicker enter must write via tea.Cmd, not synchronously in Update()")
	}
	m = runSaveCmd(t, m, cmd)
	got := config.Load(cfgPath)
	want := config.Config{Theme: "gruvbox-dark", ContextRadius: 9, TimeZone: config.TimeZoneUTC}
	if got != want {
		t.Fatalf("saved config = %+v, want %+v", got, want)
	}

	// 3. Simulating --theme deckard override while saved theme is gruvbox-dark:
	//    committing Preferences writes context_radius/time_zone while preserving gruvbox-dark.
	deckard, err := theme.ByName("deckard")
	if err != nil {
		t.Fatal(err)
	}
	m2 := newPreferencesTestModel(t, cfgPath, func(c *Config) {
		c.Theme = &deckard
		c.SavedTheme = "gruvbox-dark"
		c.ContextRadius = 9
		c.TimeZone = config.TimeZoneUTC
	})
	if m2.Theme().Name() != "deckard" {
		t.Fatalf("active theme = %q, want deckard", m2.Theme().Name())
	}
	m2.OpenPreferences()
	m2, _ = pressKey(m2, tea.KeyPressMsg{Code: tea.KeyRight}) // 9 -> 10
	m2, cmd = pressKey(m2, tea.KeyPressMsg{Code: tea.KeyEnter})
	m2 = runSaveCmd(t, m2, cmd)

	got2 := config.Load(cfgPath)
	if got2.Theme != "gruvbox-dark" || got2.ContextRadius != 10 {
		t.Fatalf("config after Preferences commit under --theme override = %+v, want theme=gruvbox-dark radius=10", got2)
	}
}

func TestModelConfigWriteErrorShowsTimedNotice(t *testing.T) {
	// Point ConfigPath at an existing directory so Save fails deterministically.
	badPath := t.TempDir()
	m := newPreferencesTestModel(t, badPath)

	m.OpenPreferences()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected save tea.Cmd")
	}
	msg := cmd()
	savedMsg, ok := msg.(ConfigSavedMsg)
	if !ok || savedMsg.Err == nil {
		t.Fatalf("save cmd returned %#v, want ConfigSavedMsg with Err", msg)
	}

	next, noticeCmd := m.Update(savedMsg)
	m = next.(Model)
	if !strings.Contains(m.Notice(), "Could not save preferences:") {
		t.Fatalf("expected error notice, got %q", m.Notice())
	}
	if noticeCmd == nil {
		t.Fatal("expected timed notice clear cmd")
	}
	// Verify footer renders the notice.
	if !strings.Contains(ingest.StripControl(m.View().Content), "Could not save preferences:") {
		t.Error("footer did not render config save error notice")
	}

	// Stale generation error is ignored.
	m.clearNotice()
	next, staleCmd := m.Update(ConfigSavedMsg{Gen: savedMsg.Gen - 1, Err: errors.New("stale")})
	m = next.(Model)
	if m.Notice() != "" || staleCmd != nil {
		t.Fatalf("stale ConfigSavedMsg should be ignored: notice=%q cmd=%v", m.Notice(), staleCmd != nil)
	}
}

func TestModelPreferencesLayeringHelpQuitASCIIAndSizes(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	m := newPreferencesTestModel(t, cfgPath)
	m.OpenPreferences()

	// '?' opens Help above Preferences; esc returns to Preferences.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '?', Text: "?"})
	if !m.HelpOpen() || !m.PreferencesOpen() {
		t.Fatalf("? over Preferences: helpOpen=%v prefOpen=%v, want true/true", m.HelpOpen(), m.PreferencesOpen())
	}
	if !strings.Contains(ingest.StripControl(m.View().Content), "Navigation") {
		t.Error("Help overlay not layered above Preferences")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.HelpOpen() || !m.PreferencesOpen() {
		t.Fatalf("esc from Help over Preferences: helpOpen=%v prefOpen=%v, want false/true", m.HelpOpen(), m.PreferencesOpen())
	}

	// 'q' opens Quit dialog above Preferences; esc returns to Preferences.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'q', Text: "q"})
	if !m.QuitOpen() || !m.PreferencesOpen() || m.Quitting() {
		t.Fatalf("q over Preferences: quitOpen=%v prefOpen=%v quitting=%v, want true/true/false",
			m.QuitOpen(), m.PreferencesOpen(), m.Quitting())
	}
	if !strings.Contains(ingest.StripControl(m.View().Content), "Are you sure you want to quit?") {
		t.Error("Quit dialog not layered above Preferences")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.QuitOpen() || !m.PreferencesOpen() {
		t.Fatalf("esc from Quit over Preferences: quitOpen=%v prefOpen=%v, want false/true", m.QuitOpen(), m.PreferencesOpen())
	}

	// First ctrl+c over Preferences opens Quit dialog above Preferences;
	// esc returns to Preferences; second ctrl+c force-quits.
	clone := m
	clone, firstCmd := pressKey(clone, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !clone.QuitOpen() || !clone.PreferencesOpen() || clone.Quitting() || firstCmd != nil {
		t.Fatalf("first ctrl+c over Preferences must open Quit dialog: quitOpen=%v prefOpen=%v quitting=%v cmd=%v",
			clone.QuitOpen(), clone.PreferencesOpen(), clone.Quitting(), firstCmd != nil)
	}
	clone, qCmd := pressKey(clone, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !clone.Quitting() || clone.QuitOpen() || qCmd == nil {
		t.Fatalf("second ctrl+c over Preferences must force-quit: quitting=%v quitOpen=%v cmd=%v",
			clone.Quitting(), clone.QuitOpen(), qCmd != nil)
	}

	// Sizes: 80x24, 180x50, tiny 12x6 with explicit backgrounds at 80x24 and 180x50.
	for _, sz := range [][2]int{{80, 24}, {180, 50}, {12, 6}} {
		next, _ := m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		sized := next.(Model)
		v := sized.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) != sz[1] {
			t.Fatalf("%dx%d: rendered %d lines, want %d", sz[0], sz[1], len(lines), sz[1])
		}
		if sz[0] >= 80 {
			for i, line := range lines {
				assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("prefs-%dx%d[%d]", sz[0], sz[1], i), line, sz[0])
			}
		}
	}

	// ASCII + NO_COLOR through root Model.
	noColor := theme.NoColor()
	mASCII := newPreferencesTestModel(t, cfgPath, func(c *Config) {
		c.Theme = &noColor
		c.ASCII = true
	})
	mASCII.OpenPreferences()
	v := mASCII.View()
	if strings.Contains(v.Content, "\x1b") {
		t.Fatalf("NO_COLOR + ASCII preferences view contains ANSI sequences")
	}
	for _, r := range v.Content {
		if r > 0x7f {
			t.Fatalf("ASCII preferences view contains non-ASCII rune %U (%q)", r, r)
		}
	}
}

// bgRGBParam returns the truecolor SGR background sequence ("48;2;R;G;B") for c.
func bgRGBParam(c interface{ RGBA() (r, g, b, a uint32) }) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
}

// assertTransparentSurfaceSGR verifies that in transparent mode:
//   - canvas/surface/zebra/modal backgrounds (BgBase, BgLeastVisible, and
//     unselected BgLessVisible except EOFPill when EOF) are NOT emitted
//   - foreground/border/selector ANSI styling IS preserved (not zero-ANSI)
func assertTransparentSurfaceSGR(t *testing.T, label string, th theme.Theme, s string) {
	t.Helper()
	if !strings.Contains(s, "\x1b[") {
		t.Fatalf("%s lost foreground/border/selector ANSI styling in transparent mode", label)
	}
	for _, forbidden := range []struct {
		name string
		seq  string
	}{
		{"BgBase", bgRGBParam(th.Palette.BgBase)},
		{"BgLeastVisible", bgRGBParam(th.Palette.BgLeastVisible)},
		{"BgLessVisible", bgRGBParam(th.Palette.BgLessVisible)},
	} {
		if strings.Contains(s, forbidden.seq) {
			t.Fatalf("%s leaked surface background %s (%s) in transparent mode", label, forbidden.name, forbidden.seq)
		}
	}
}

func newRichTransparentTestModel(t *testing.T, cfgPath string, overrides ...func(*Config)) Model {
	t.Helper()
	t.Setenv("NO_COLOR", "")

	st := store.New(store.Config{MaxEntries: 500})
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	// Seed 22 fast completed traces so rolling p95 is active, plus one slow
	// trace with an error span and a second trace for diffing.
	var batch []parser.Entry
	lineNum := int64(1)
	for i := 0; i < 22; i++ {
		tid := fmt.Sprintf("tr-fast-%02d", i)
		raw := fmt.Sprintf(`{"time":%q,"level":"INFO","service":"api","trace_id":%q,"span_id":"sp-%d","duration_ms":20,"status":200,"msg":"fast ok"}`,
			base.Add(time.Duration(i)*100*time.Millisecond).Format(time.RFC3339Nano), tid, i)
		batch = append(batch, parser.ParseLine(ingest.Line{Text: raw, Raw: raw, LineNum: lineNum}))
		lineNum++
	}
	richLines := []string{
		`{"time":"2026-12-25T10:00:10.000Z","level":"INFO","service":"gateway","trace_id":"tr-slow","span_id":"sp-root","duration_ms":900,"status":502,"msg":"checkout start"}`,
		`{"time":"2026-12-25T10:00:10.200Z","level":"WARN","service":"auth","trace_id":"tr-slow","span_id":"sp-auth","parent_span_id":"sp-root","duration_ms":150,"msg":"token slow"}`,
		`{"time":"2026-12-25T10:00:10.850Z","level":"ERROR","service":"payment","trace_id":"tr-slow","span_id":"sp-pay","parent_span_id":"sp-root","duration_ms":600,"status":502,"msg":"payment failed"}`,
		`{"time":"2026-12-25T10:00:12.000Z","level":"INFO","service":"gateway","trace_id":"tr-cmp","span_id":"sp-c1","duration_ms":50,"status":200,"msg":"checkout start"}`,
		`{"time":"2026-12-25T10:00:12.040Z","level":"INFO","service":"payment","trace_id":"tr-cmp","span_id":"sp-c2","parent_span_id":"sp-c1","duration_ms":30,"status":200,"msg":"payment ok"}`,
	}
	for _, raw := range richLines {
		batch = append(batch, parser.ParseLine(ingest.Line{Text: raw, Raw: raw, LineNum: lineNum}))
		lineNum++
	}
	st.AppendBatch(batch)

	cfg := Config{
		Store:       st,
		Mode:        ModeStdin,
		ConfigPath:  cfgPath,
		Transparent: true,
	}
	for _, fn := range overrides {
		fn(&cfg)
	}
	m := NewModel(cfg)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return next.(Model)
}

func TestModelTransparentModeAllViewsAndOverlaysAt80x24And180x50(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")

	for _, sz := range [][2]int{{80, 24}, {180, 50}} {
		t.Run(fmt.Sprintf("%dx%d", sz[0], sz[1]), func(t *testing.T) {
			m := newRichTransparentTestModel(t, cfgPath)
			next, _ := m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			m = next.(Model)

			check := func(name string, mod Model) string {
				t.Helper()
				v := mod.View()
				assertTransparentSurfaceSGR(t, fmt.Sprintf("%s-%dx%d", name, sz[0], sz[1]), mod.Theme(), v.Content)
				lines := strings.Split(v.Content, "\n")
				if len(lines) != sz[1] {
					t.Fatalf("%s-%dx%d line count = %d, want %d", name, sz[0], sz[1], len(lines), sz[1])
				}
				return v.Content
			}

			primaryBG := bgRGBParam(m.Theme().Palette.Primary)

			// 1. Main table view (LIVE pill, no zebra/canvas fill, exact Primary selector bar).
			mainOut := check("main-table", m)
			if !strings.Contains(ingest.StripControl(mainOut), " LIVE ") {
				t.Errorf("transparent main view missing LIVE pill:\n%s", ingest.StripControl(mainOut))
			}
			if !strings.Contains(mainOut, primaryBG) {
				t.Errorf("transparent main table lost Primary selector highlight (%s)", primaryBG)
			}

			// 2. Paused + +N new + ERR ONLY badges.
			paused := m
			paused, _ = pressKey(paused, spaceKeyMsg())
			paused.store.Append(parser.Entry{
				Time:    time.Date(2026, 12, 25, 10, 0, 15, 0, time.UTC),
				HasTime: true,
				Level:   parser.LevelError,
				Service: "api",
				Message: "post-pause",
			})
			nextP, _ := paused.Update(StoreUpdatedMsg{})
			paused = nextP.(Model)
			paused, _ = pressKey(paused, tea.KeyPressMsg{Code: 'e', Text: "e"})
			pausedOut := check("paused-errors-only", paused)
			pausedPlain := ingest.StripControl(pausedOut)
			for _, badge := range []string{"PAUSED", "+1 new", "ERR ONLY"} {
				if !strings.Contains(pausedPlain, badge) {
					t.Errorf("transparent paused/errors view missing %q:\n%s", badge, pausedPlain)
				}
			}

			// 3. Search bar + Filter expr bar.
			srch := m
			srch, _ = pressKey(srch, tea.KeyPressMsg{Code: '/', Text: "/"})
			srch, _ = pressKey(srch, tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
			check("search-regex", srch)
			expr := m
			expr, _ = pressKey(expr, tea.KeyPressMsg{Code: 'f', Text: "f"})
			check("filter-expr", expr)

			// 4. Trace view on slow trace (TRACE and SLOW pills) + Waterfall view.
			trModel := m
			trModel, _ = pressKey(trModel, tea.KeyPressMsg{Code: 'k', Text: "k"})
			trModel, _ = pressKey(trModel, tea.KeyPressMsg{Code: 'k', Text: "k"}) // tr-slow error span
			trModel, _ = pressKey(trModel, tea.KeyPressMsg{Code: 't', Text: "t"})
			trOut := check("trace-slow", trModel)
			trPlain := ingest.StripControl(trOut)
			for _, badge := range []string{"TRACE", "SLOW"} {
				if !strings.Contains(trPlain, badge) {
					t.Errorf("transparent trace view missing %q:\n%s", badge, trPlain)
				}
			}
			wfModel := trModel
			wfModel, _ = pressKey(wfModel, tea.KeyPressMsg{Code: 'w', Text: "w"})
			wfOut := check("waterfall", wfModel)
			if !strings.Contains(ingest.StripControl(wfOut), "WATERFALL") {
				t.Errorf("transparent waterfall missing WATERFALL:\n%s", ingest.StripControl(wfOut))
			}

			// 5. Context view (CONTEXT pill).
			ctxModel := m
			ctxModel, _ = pressKey(ctxModel, keyContext())
			ctxOut := check("context", ctxModel)
			if !strings.Contains(ingest.StripControl(ctxOut), "CONTEXT") {
				t.Errorf("transparent context view missing CONTEXT:\n%s", ingest.StripControl(ctxOut))
			}

			// 6. Diff view (DIFF pill).
			diffModel := m
			diffModel, _ = pressKey(diffModel, tea.KeyPressMsg{Code: 'm', Text: "m"}) // mark tr-cmp
			diffModel, _ = pressKey(diffModel, tea.KeyPressMsg{Code: 'k', Text: "k"})
			diffModel, _ = pressKey(diffModel, tea.KeyPressMsg{Code: 'k', Text: "k"}) // tr-slow
			diffModel, _ = pressKey(diffModel, tea.KeyPressMsg{Code: 'm', Text: "m"})
			diffModel, _ = pressKey(diffModel, tea.KeyPressMsg{Code: 'd', Text: "d"})
			diffOut := check("diff", diffModel)
			if !strings.Contains(ingest.StripControl(diffOut), "DIFF") {
				t.Errorf("transparent diff view missing DIFF:\n%s", ingest.StripControl(diffOut))
			}

			// 7. All overlays: Inspector, ServicePicker, FieldPicker, Export (input + overwrite confirm),
			//    ThemePicker, CommandPalette, Preferences, Help, Quit.
			insp := m
			insp, _ = pressKey(insp, tea.KeyPressMsg{Code: tea.KeyEnter})
			check("inspector", insp)

			svc := m
			svc, _ = pressKey(svc, tea.KeyPressMsg{Code: 's', Text: "s"})
			check("service-picker", svc)

			fp := m
			fp, _ = pressKey(fp, tea.KeyPressMsg{Code: 'p', Text: "p"})
			check("field-picker", fp)

			exp := m
			exp, _ = pressKey(exp, tea.KeyPressMsg{Code: 'x', Text: "x"})
			check("export-input", exp)
			exp.export.EnterOverwriteConfirm("existing.jsonl")
			expConfirmOut := check("export-confirm", exp)
			if !strings.Contains(expConfirmOut, primaryBG) || strings.Contains(ingest.StripControl(expConfirmOut), "[ Cancel ]") {
				t.Errorf("transparent export confirm must keep exact Primary button highlight (no brackets):\n%s", ingest.StripControl(expConfirmOut))
			}

			tp := m
			_ = tp.OpenThemePicker()
			tpOut := check("theme-picker", tp)
			if !strings.Contains(tpOut, primaryBG) || strings.Contains(ingest.StripControl(tpOut), "> Tracepipe Conduit") {
				t.Errorf("transparent theme picker must keep exact Primary selector bar (no '>'):\n%s", ingest.StripControl(tpOut))
			}

			cp := openPalette(m)
			cpOut := check("command-palette", cp)
			if !strings.Contains(cpOut, primaryBG) || strings.Contains(ingest.StripControl(cpOut), "> Search Logs") {
				t.Errorf("transparent command palette must keep exact Primary selector bar (no '>'):\n%s", ingest.StripControl(cpOut))
			}

			prefs := m
			prefs.OpenPreferences()
			prefsOut := check("preferences", prefs)
			if !strings.Contains(prefsOut, primaryBG) || strings.Contains(ingest.StripControl(prefsOut), "> Context radius") {
				t.Errorf("transparent preferences must keep exact Primary selector bar (no '>'):\n%s", ingest.StripControl(prefsOut))
			}

			hlp := m
			hlp, _ = pressKey(hlp, tea.KeyPressMsg{Code: '?', Text: "?"})
			check("help", hlp)

			qt := m
			qt, _ = pressKey(qt, tea.KeyPressMsg{Code: 'q', Text: "q"})
			qtOut := check("quit", qt)
			if !strings.Contains(qtOut, primaryBG) || strings.Contains(ingest.StripControl(qtOut), "[ Nope ]") {
				t.Errorf("transparent quit dialog must keep exact Primary button highlight (no brackets):\n%s", ingest.StripControl(qtOut))
			}
		})
	}
}

func TestModelTransparentSolidRegressionAndNoColorASCIICombo(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")

	// Solid mode regression: every cell at 80x24 carries an explicit background.
	solid := newRichTransparentTestModel(t, cfgPath, func(c *Config) {
		c.Transparent = false
	})
	solidOut := solid.View().Content
	for i, line := range strings.Split(solidOut, "\n") {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("solid-80x24[%d]", i), line, 80)
	}

	// NO_COLOR + Transparent + ASCII together: zero ANSI, pure ASCII, and legible badges.
	nc := theme.NoColor()
	combo := newRichTransparentTestModel(t, cfgPath, func(c *Config) {
		c.Theme = &nc
		c.ASCII = true
		c.Transparent = true
	})
	comboOut := combo.View().Content
	if strings.Contains(comboOut, "\x1b") {
		t.Fatalf("NO_COLOR + transparent + ASCII emitted ANSI: %q", comboOut)
	}
	for _, r := range comboOut {
		if r > 0x7f {
			t.Fatalf("NO_COLOR + transparent + ASCII emitted non-ASCII rune %U (%q)", r, r)
		}
	}
	if !strings.Contains(comboOut, "LIVE") || !strings.Contains(comboOut, "> ") {
		t.Errorf("NO_COLOR + transparent missing LIVE or '>' marker:\n%s", comboOut)
	}

	// Pause + errors only under NO_COLOR + transparent keep text labels legible.
	combo, _ = pressKey(combo, spaceKeyMsg())
	combo.store.Append(parser.Entry{Level: parser.LevelError, Service: "api", Message: "late err"})
	nextC, _ := combo.Update(StoreUpdatedMsg{})
	combo = nextC.(Model)
	combo, _ = pressKey(combo, tea.KeyPressMsg{Code: 'e', Text: "e"})
	comboPaused := combo.View().Content
	if strings.Contains(comboPaused, "\x1b") {
		t.Fatal("NO_COLOR + transparent paused/errors emitted ANSI")
	}
	for _, badge := range []string{"PAUSED", "+1 new", "ERR ONLY"} {
		if !strings.Contains(comboPaused, badge) {
			t.Errorf("NO_COLOR + transparent missing %q:\n%s", badge, comboPaused)
		}
	}
}

func TestModelPreferencesBackgroundRowAndPaletteTogglePersistence(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	m := newPreferencesTestModel(t, cfgPath, func(c *Config) {
		c.SavedTheme = "gruvbox-dark"
		c.ContextRadius = 9
		c.TimeZone = config.TimeZoneUTC
		c.Transparent = false
	})

	// 1. Preferences Background row: live preview + esc rollback without writing.
	m.OpenPreferences()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.Preferences().Cursor() != overlays.PrefRowBackground {
		t.Fatalf("cursor = %d, want %d", m.Preferences().Cursor(), overlays.PrefRowBackground)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if !m.Transparent() || !m.Theme().IsTransparent() {
		t.Fatal("expected live preview Transparent == true")
	}
	assertTransparentSurfaceSGR(t, "prefs-live-preview", m.Theme(), m.View().Content)

	m, cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd != nil || m.Transparent() || m.Theme().IsTransparent() {
		t.Fatalf("esc must roll back Transparent without writing: cmd=%v transparent=%v", cmd != nil, m.Transparent())
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatal("esc rollback must not create config.toml")
	}

	// 2. Preferences Background row: commit with enter persists transparent = true via tea.Cmd.
	m.OpenPreferences()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.Transparent() {
		t.Fatal("expected Transparent == true after enter")
	}
	m = runSaveCmd(t, m, cmd)
	got := config.Load(cfgPath)
	if !got.Transparent || got.Theme != "gruvbox-dark" || got.ContextRadius != 9 || got.TimeZone != config.TimeZoneUTC {
		t.Fatalf("config after Preferences Background commit = %+v", got)
	}

	// 3. Command palette shows "Enable Background Color" when transparent, toggles to solid,
	//    and persists via tea.Cmd while preserving all other saved preferences.
	m = openPalette(m)
	foundEnable := false
	for i := 0; i < m.CommandPalette().VisibleCount(); i++ {
		c, _ := m.CommandPalette().VisibleCommand(i)
		if c.ID == paletteCmdToggleBackground && c.Name == "Enable Background Color" {
			foundEnable = true
		}
	}
	if !foundEnable {
		t.Fatal("palette missing 'Enable Background Color' when transparent is true")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

	m, cmd = runPaletteQuery(m, "Enable Background Color")
	if m.Transparent() || m.Theme().IsTransparent() {
		t.Fatal("palette Enable Background Color did not restore solid background")
	}
	m = runSaveCmd(t, m, cmd)
	got2 := config.Load(cfgPath)
	if got2.Transparent || got2.Theme != "gruvbox-dark" || got2.ContextRadius != 9 || got2.TimeZone != config.TimeZoneUTC {
		t.Fatalf("config after palette Enable Background Color = %+v", got2)
	}

	// 4. Now palette shows "Disable Background Color" and toggles back to transparent via tea.Cmd.
	m, cmd = runPaletteQuery(m, "Disable Background Color")
	if !m.Transparent() || !m.Theme().IsTransparent() {
		t.Fatal("palette Disable Background Color did not enable transparent mode")
	}
	m = runSaveCmd(t, m, cmd)
	got3 := config.Load(cfgPath)
	if !got3.Transparent || got3.Theme != "gruvbox-dark" || got3.ContextRadius != 9 || got3.TimeZone != config.TimeZoneUTC {
		t.Fatalf("config after palette Disable Background Color = %+v", got3)
	}
}
