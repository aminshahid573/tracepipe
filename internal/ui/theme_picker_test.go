package ui

import (
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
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

	// Mouse wheel moves selection and live-previews (wrap-around up from index 0 -> no-color).
	next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(Model)
	if !m.Theme().IsNoColor() || m.Theme().Name() != "no-color" {
		t.Fatalf("wheel up from top = %q, want no-color", m.Theme().Name())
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
