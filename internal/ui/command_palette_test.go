package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

func newCommandPaletteTestModel(t *testing.T) Model {
	t.Helper()
	t.Setenv("NO_COLOR", "")
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	rawLines := []string{
		`{"time":"2026-12-25T10:00:00Z","level":"DEBUG","service":"api","trace_id":"tr-a","span_id":"sp-a1","duration_ms":20,"user":"alice","msg":"req a start"}`,
		`{"time":"2026-12-25T10:00:01Z","level":"INFO","service":"auth","trace_id":"tr-a","span_id":"sp-a2","parent_span_id":"sp-a1","duration_ms":30,"user":"alice","msg":"auth ok"}`,
		`{"time":"2026-12-25T10:00:02Z","level":"WARN","service":"orders","trace_id":"tr-a","span_id":"sp-a3","parent_span_id":"sp-a1","duration_ms":60,"status":429,"msg":"rate warn"}`,
		`{"time":"2026-12-25T10:00:03Z","level":"ERROR","service":"payment","trace_id":"tr-a","span_id":"sp-a4","parent_span_id":"sp-a1","duration_ms":150,"status":502,"msg":"payment failed"}`,
		`{"time":"2026-12-25T10:00:04Z","level":"INFO","service":"api","trace_id":"tr-b","span_id":"sp-b1","duration_ms":40,"user":"bob","msg":"req b start"}`,
		`{"time":"2026-12-25T10:00:05Z","level":"ERROR","service":"db","trace_id":"tr-b","span_id":"sp-b2","parent_span_id":"sp-b1","duration_ms":210,"status":500,"msg":"db timeout"}`,
	}
	entries := make([]parser.Entry, 0, len(rawLines))
	for i, raw := range rawLines {
		e := parser.ParseLine(ingest.Line{Text: raw, Raw: raw, LineNum: int64(i + 1)})
		if !e.HasTime {
			e.Time = base.Add(time.Duration(i) * time.Second)
			e.HasTime = true
		}
		entries = append(entries, e)
	}
	st.AppendBatch(entries)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	return next.(Model)
}

func openPalette(m Model) Model {
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	return m
}

func runPaletteQuery(m Model, query string) (Model, tea.Cmd) {
	m = openPalette(m)
	for _, r := range query {
		var msg tea.KeyPressMsg
		if r == ' ' {
			msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
		} else {
			msg = tea.KeyPressMsg{Code: r, Text: string(r)}
		}
		m, _ = pressKey(m, msg)
	}
	return pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
}

func TestModelCommandPaletteOpenCloseWrapQAndLayering(t *testing.T) {
	m := newCommandPaletteTestModel(t)

	// ctrl+p opens command palette with cursor on row 0.
	m = openPalette(m)
	if !m.CommandPaletteOpen() {
		t.Fatal("expected CommandPaletteOpen() == true after ctrl+p")
	}
	if m.CommandPalette().Cursor() != 0 {
		t.Fatalf("initial cursor = %d, want 0", m.CommandPalette().Cursor())
	}

	// Render check: every cell carries explicit background and terminal cursor is set.
	v := m.View()
	if v.Cursor == nil {
		t.Fatal("expected non-nil cursor when command palette is open")
	}
	lines := strings.Split(v.Content, "\n")
	if len(lines) != 24 {
		t.Fatalf("rendered %d lines, want 24", len(lines))
	}
	for i, line := range lines {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("palette-100x24[%d]", i), line, 100)
	}
	plain := ingest.StripControl(v.Content)
	for _, want := range []string{"Commands ╱", "> Type to filter", "Search Logs", "enter confirm • esc exit • ↑/↓ choose"} {
		if !strings.Contains(plain, want) {
			t.Errorf("view missing %q:\n%s", want, plain)
		}
	}

	// ctrl+p while open moves selection up (wrapping from 0 to last command: Quit).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if !m.CommandPaletteOpen() {
		t.Fatal("ctrl+p while open must not close palette")
	}
	sel, ok := m.CommandPalette().SelectedCommand()
	if !ok || sel.ID != paletteCmdQuit {
		t.Fatalf("ctrl+p wrap selected = (%q, %v), want %q", sel.ID, ok, paletteCmdQuit)
	}

	// Typing 'q' while open does NOT open quit dialog; it types into the filter input.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'q', Text: "q"})
	if m.QuitOpen() || m.Quitting() || !m.CommandPaletteOpen() {
		t.Fatalf("typing 'q' in palette should filter, not quit: quitOpen=%v quitting=%v palOpen=%v",
			m.QuitOpen(), m.Quitting(), m.CommandPaletteOpen())
	}
	if m.CommandPalette().Query() != "q" {
		t.Fatalf("Query() = %q, want %q", m.CommandPalette().Query(), "q")
	}

	// Selecting Quit + enter closes palette and opens quit confirmation dialog.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'u', Text: "u"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'i', Text: "i"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 't', Text: "t"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.CommandPaletteOpen() || !m.QuitOpen() || m.Quitting() {
		t.Fatalf("Quit command from palette: palOpen=%v quitOpen=%v quitting=%v, want false/true/false",
			m.CommandPaletteOpen(), m.QuitOpen(), m.Quitting())
	}

	// Cancel quit dialog, reopen palette, test ctrl+c layering (Quit above CommandPalette).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = openPalette(m)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !m.QuitOpen() || !m.CommandPaletteOpen() || m.Quitting() {
		t.Fatalf("ctrl+c over palette: quitOpen=%v palOpen=%v quitting=%v, want true/true/false",
			m.QuitOpen(), m.CommandPaletteOpen(), m.Quitting())
	}
	// Quit is layered above CommandPalette, suppressing palette cursor and displaying quit prompt.
	qv := m.View()
	if qv.Cursor != nil {
		t.Error("expected nil cursor when Quit overlays CommandPalette")
	}
	if !strings.Contains(ingest.StripControl(qv.Content), "Are you sure you want to quit?") {
		t.Errorf("Quit dialog not visible above CommandPalette:\n%s", ingest.StripControl(qv.Content))
	}
	// Esc dismisses Quit and returns to CommandPalette.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.QuitOpen() || !m.CommandPaletteOpen() {
		t.Fatalf("esc from Quit over palette: quitOpen=%v palOpen=%v, want false/true", m.QuitOpen(), m.CommandPaletteOpen())
	}
	// Second ctrl+c sequence force-quits.
	clone := m
	clone, _ = pressKey(clone, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	clone, qCmd := pressKey(clone, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !clone.Quitting() || qCmd == nil {
		t.Fatal("second ctrl+c over palette must force-quit")
	}

	// Mouse wheel moves selection inside palette; paste filters; esc closes.
	next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	m = next.(Model)
	if m.CommandPalette().Cursor() != 1 {
		t.Fatalf("wheel down cursor = %d, want 1", m.CommandPalette().Cursor())
	}
	next, _ = m.Update(tea.PasteMsg{Content: "them"})
	m = next.(Model)
	if m.CommandPalette().Query() != "them" {
		t.Fatalf("after paste query = %q, want them", m.CommandPalette().Query())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.CommandPaletteOpen() {
		t.Fatal("esc must close command palette")
	}

	// Direct PaletteCloseMsg / PaletteActionMsg handling also works.
	m = openPalette(m)
	next, _ = m.Update(overlays.PaletteCloseMsg{})
	m = next.(Model)
	if m.CommandPaletteOpen() {
		t.Fatal("PaletteCloseMsg must close command palette")
	}
	m = openPalette(m)
	next, _ = m.Update(overlays.PaletteActionMsg{ID: paletteCmdThemes})
	m = next.(Model)
	if m.CommandPaletteOpen() || !m.ThemePickerOpen() {
		t.Fatalf("PaletteActionMsg(themes): palOpen=%v themeOpen=%v, want false/true",
			m.CommandPaletteOpen(), m.ThemePickerOpen())
	}
}

func TestModelCommandPaletteThemesWiring(t *testing.T) {
	m := newCommandPaletteTestModel(t)
	if m.Theme().Name() != "tracepipe-conduit" {
		t.Fatalf("initial theme = %q, want tracepipe-conduit", m.Theme().Name())
	}

	// Open palette, fuzzy filter "themes", press enter -> OpenThemePicker().
	m, _ = runPaletteQuery(m, "themes")
	if m.CommandPaletteOpen() || !m.ThemePickerOpen() {
		t.Fatalf("after Themes command: palOpen=%v themeOpen=%v, want false/true",
			m.CommandPaletteOpen(), m.ThemePickerOpen())
	}

	// Live preview & commit gruvbox-dark through the opened ThemePicker.
	m = typePickerChars(m, "gruv")
	if m.Theme().Name() != "gruvbox-dark" {
		t.Fatalf("live preview theme = %q, want gruvbox-dark", m.Theme().Name())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ThemePickerOpen() || m.Theme().Name() != "gruvbox-dark" {
		t.Fatalf("after commit: themeOpen=%v theme=%q", m.ThemePickerOpen(), m.Theme().Name())
	}
}

func TestModelCommandPaletteDirectShortcutsAndAllActions(t *testing.T) {
	// Direct empty-query shortcuts: '/', '1'-'4', '?'
	t.Run("direct shortcuts with empty query", func(t *testing.T) {
		m := newCommandPaletteTestModel(t)
		m = openPalette(m)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: '/', Text: "/"})
		if m.CommandPaletteOpen() || !m.SearchOpen() {
			t.Fatalf("'/' shortcut: palOpen=%v searchOpen=%v", m.CommandPaletteOpen(), m.SearchOpen())
		}

		m = newCommandPaletteTestModel(t)
		m = openPalette(m)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: '?', Text: "?"})
		if m.CommandPaletteOpen() || !m.HelpOpen() {
			t.Fatalf("'?' shortcut: palOpen=%v helpOpen=%v", m.CommandPaletteOpen(), m.HelpOpen())
		}
		// Help stays above CommandPalette: ctrl+p while Help is open does nothing.
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
		if m.CommandPaletteOpen() || !m.HelpOpen() {
			t.Fatalf("ctrl+p in Help should be ignored: palOpen=%v helpOpen=%v", m.CommandPaletteOpen(), m.HelpOpen())
		}

		m = newCommandPaletteTestModel(t)
		m = openPalette(m)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: '1', Text: "1"})
		if m.CommandPaletteOpen() || m.ActiveLevels().Enabled(parser.LevelDebug) {
			t.Fatalf("'1' shortcut did not toggle DEBUG: palOpen=%v debug=%v",
				m.CommandPaletteOpen(), m.ActiveLevels().Enabled(parser.LevelDebug))
		}
	})

	// Run every main-screen action through the command palette.
	t.Run("main screen actions", func(t *testing.T) {
		m := newCommandPaletteTestModel(t)

		// Filter expression
		m, _ = runPaletteQuery(m, "filter expr")
		if !m.ExprOpen() {
			t.Fatal("Filter Expression did not open expr bar")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

		// Level toggles (2, 3, 4) and Errors Only
		m, _ = runPaletteQuery(m, "toggle info")
		if m.ActiveLevels().Enabled(parser.LevelInfo) {
			t.Fatal("Toggle INFO did not disable INFO")
		}
		m, _ = runPaletteQuery(m, "toggle warn")
		if m.ActiveLevels().Enabled(parser.LevelWarn) {
			t.Fatal("Toggle WARN did not disable WARN")
		}
		m, _ = runPaletteQuery(m, "toggle error")
		if m.ActiveLevels().Enabled(parser.LevelError) {
			t.Fatal("Toggle ERROR did not disable ERROR")
		}
		m, _ = runPaletteQuery(m, "errors only")
		if !m.ErrorsOnly() {
			t.Fatal("Errors Only did not enable errors-only mode")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape}) // clear filters

		// Services
		m, _ = runPaletteQuery(m, "filter by service")
		if !m.ServicePickerOpen() {
			t.Fatal("Filter by Service did not open service picker")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

		// Pause / Resume
		m, _ = runPaletteQuery(m, "pause")
		if !m.Paused() {
			t.Fatal("Pause did not pause stream")
		}
		m, _ = runPaletteQuery(m, "resume")
		if m.Paused() {
			t.Fatal("Resume did not resume stream")
		}

		// Inspector
		m, _ = runPaletteQuery(m, "inspect entry")
		if !m.InspectorOpen() {
			t.Fatal("Inspect Entry did not open inspector")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

		// Copy Line & Copy Trace
		m, copyLineCmd := runPaletteQuery(m, "copy line")
		if copyLineCmd == nil || !strings.Contains(m.Notice(), "Copied") {
			t.Fatalf("Copy Line failed: cmd=%v notice=%q", copyLineCmd != nil, m.Notice())
		}
		m, copyTraceCmd := runPaletteQuery(m, "copy trace")
		if copyTraceCmd == nil || !strings.Contains(m.Notice(), "Copied") {
			t.Fatalf("Copy Trace failed: cmd=%v notice=%q", copyTraceCmd != nil, m.Notice())
		}

		// Export JSONL
		m, _ = runPaletteQuery(m, "export jsonl")
		if !m.ExportOpen() {
			t.Fatal("Export JSONL did not open export dialog")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

		// Pin Field
		m, _ = runPaletteQuery(m, "pin field")
		if !m.FieldPickerOpen() {
			t.Fatal("Pin Field did not open field picker")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

		// Next / Prev Error
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"})
		m, _ = runPaletteQuery(m, "next error")
		e1, ok := m.Table().SelectedEntry()
		if !ok || e1.Entry.Level != parser.LevelError {
			t.Fatalf("Next Error landed on %v (ok=%v), want ERROR", e1.Entry.Level, ok)
		}
		m, _ = runPaletteQuery(m, "previous error")
		e2, ok := m.Table().SelectedEntry()
		if !ok || e2.Entry.Level != parser.LevelError || e2.Seq == e1.Seq {
			t.Fatalf("Previous Error landed on seq=%d level=%v, want other ERROR", e2.Seq, e2.Entry.Level)
		}

		// Context
		m, _ = runPaletteQuery(m, "surrounding context")
		if !m.ContextActive() {
			t.Fatal("Surrounding Context did not activate context view")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

		// Isolate Trace & Waterfall
		m, _ = runPaletteQuery(m, "isolate trace")
		if !m.TraceActive() {
			t.Fatal("Isolate Trace did not enter trace view")
		}
		m, _ = runPaletteQuery(m, "span waterfall")
		if !m.WaterfallActive() {
			t.Fatal("Span Waterfall did not enter waterfall view")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape}) // back to trace
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape}) // back to main

		// Mark Trace (two traces) & Diff Marked Traces
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"}) // tr-a
		m, _ = runPaletteQuery(m, "mark trace")
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'G', Text: "G"}) // tr-b
		m, _ = runPaletteQuery(m, "mark trace")
		a, b := m.MarkedTraces()
		if a != "tr-a" || b != "tr-b" {
			t.Fatalf("MarkedTraces() = (%q, %q), want (tr-a, tr-b)", a, b)
		}
		m, _ = runPaletteQuery(m, "diff marked")
		if !m.DiffActive() {
			t.Fatal("Diff Marked Traces did not enter diff view")
		}
	})
}

func TestModelCommandPaletteAllViewInteractionsAndTimedNotices(t *testing.T) {
	// 1. Waterfall view: filter commands show timed notices without opening hidden bars;
	//    trace pivot switches back to trace; inspect and themes work.
	t.Run("waterfall view", func(t *testing.T) {
		m := newCommandPaletteTestModel(t)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Text: "w"})
		if !m.WaterfallActive() {
			t.Fatal("expected waterfall active")
		}

		for _, query := range []string{"search logs", "filter expr", "errors only", "filter by service", "pin field"} {
			var cmd tea.Cmd
			m, cmd = runPaletteQuery(m, query)
			if m.SearchOpen() || m.ExprOpen() || m.ServicePickerOpen() || m.FieldPickerOpen() {
				t.Fatalf("waterfall %q unexpectedly opened hidden bar/picker", query)
			}
			if cmd == nil || m.Notice() == "" {
				t.Fatalf("waterfall %q expected timed notice, got cmd=%v notice=%q", query, cmd != nil, m.Notice())
			}
		}

		// Inspect entry from waterfall via palette.
		m, _ = runPaletteQuery(m, "inspect entry")
		if !m.InspectorOpen() {
			t.Fatal("inspect from waterfall via palette failed")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

		// Context from waterfall via palette.
		m, _ = runPaletteQuery(m, "surrounding context")
		if !m.ContextActive() {
			t.Fatal("context from waterfall via palette failed")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

		// Isolate trace from waterfall exits waterfall into trace table.
		m, _ = runPaletteQuery(m, "isolate trace")
		if m.WaterfallActive() || !m.TraceActive() {
			t.Fatalf("isolate trace from waterfall: waterfall=%v trace=%v", m.WaterfallActive(), m.TraceActive())
		}
	})

	// 2. Context view: stream-filter commands show timed notices; waterfall pivots from context.
	t.Run("context view", func(t *testing.T) {
		m := newCommandPaletteTestModel(t)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'c', Text: "c"})
		if !m.ContextActive() {
			t.Fatal("expected context active")
		}

		m, cmd := runPaletteQuery(m, "search logs")
		if m.SearchOpen() || cmd == nil || m.Notice() == "" {
			t.Fatalf("search in context: searchOpen=%v cmd=%v notice=%q", m.SearchOpen(), cmd != nil, m.Notice())
		}

		m, _ = runPaletteQuery(m, "span waterfall")
		if m.ContextActive() || !m.WaterfallActive() {
			t.Fatalf("waterfall from context: context=%v waterfall=%v", m.ContextActive(), m.WaterfallActive())
		}
	})

	// 3. Diff view: incompatible commands show timed notices; inspect/copy/pause/themes work.
	t.Run("diff view", func(t *testing.T) {
		m := newCommandPaletteTestModel(t)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"})
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'm', Text: "m"})
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'G', Text: "G"})
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'm', Text: "m"})
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'd', Text: "d"})
		if !m.DiffActive() {
			t.Fatal("expected diff active")
		}

		for _, query := range []string{"search logs", "filter expr", "export jsonl", "surrounding context", "isolate trace", "span waterfall", "mark trace"} {
			var cmd tea.Cmd
			m, cmd = runPaletteQuery(m, query)
			if m.SearchOpen() || m.ExprOpen() || m.ExportOpen() || m.ContextActive() {
				t.Fatalf("diff %q unexpectedly opened incompatible view", query)
			}
			if cmd == nil || m.Notice() == "" {
				t.Fatalf("diff %q expected timed notice, got cmd=%v notice=%q", query, cmd != nil, m.Notice())
			}
		}

		// Inspect & Themes work over diff view.
		m, _ = runPaletteQuery(m, "inspect entry")
		if !m.InspectorOpen() {
			t.Fatal("inspect from diff via palette failed")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

		m, _ = runPaletteQuery(m, "themes")
		if !m.ThemePickerOpen() {
			t.Fatal("themes from diff via palette failed")
		}
	})

	// 4. Inspector view: ctrl+p opens palette over inspector; Themes keeps inspector open;
	//    Search closes inspector and opens search bar.
	t.Run("inspector view", func(t *testing.T) {
		m := newCommandPaletteTestModel(t)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
		if !m.InspectorOpen() {
			t.Fatal("expected inspector open")
		}
		m, _ = runPaletteQuery(m, "themes")
		if !m.ThemePickerOpen() || !m.InspectorOpen() {
			t.Fatalf("themes from inspector: themeOpen=%v inspectorOpen=%v", m.ThemePickerOpen(), m.InspectorOpen())
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

		m, _ = runPaletteQuery(m, "search logs")
		if m.InspectorOpen() || !m.SearchOpen() {
			t.Fatalf("search from inspector: inspectorOpen=%v searchOpen=%v", m.InspectorOpen(), m.SearchOpen())
		}
	})
}

func TestModelCommandPaletteASCIINoColorAndZeroSizeFallback(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 10})
	st.Append(parser.Entry{Level: parser.LevelInfo, Service: "api", Message: "hello"})

	for _, tc := range []struct {
		name         string
		th           theme.Theme
		ascii        bool
		expectNoANSI bool
	}{
		{"nocolor", theme.NoColor(), false, true},
		{"ascii_color", theme.Default(true), true, false},
		{"ascii_nocolor", theme.NoColor(), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &th, ASCII: tc.ascii})
			next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			m = next.(Model)
			m = openPalette(m)

			v := m.View()
			if tc.expectNoANSI && strings.Contains(v.Content, "\x1b") {
				t.Fatalf("%s emitted ANSI sequences:\n%q", tc.name, v.Content)
			}
			if !tc.expectNoANSI {
				for i, line := range strings.Split(v.Content, "\n") {
					assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("%s[%d]", tc.name, i), line, 80)
				}
			}
			if tc.ascii {
				plain := ingest.StripControl(v.Content)
				for i := 0; i < len(plain); i++ {
					if plain[i] > 0x7e {
						t.Fatalf("%s emitted non-ASCII byte 0x%02x:\n%s", tc.name, plain[i], plain)
					}
				}
			}

			// Zero-size fallback uses PlainText.
			next, _ = m.Update(tea.WindowSizeMsg{Width: 0, Height: 0})
			m = next.(Model)
			if !strings.Contains(m.View().Content, "Commands") {
				t.Errorf("%s zero-size fallback missing Commands:\n%s", tc.name, m.View().Content)
			}
		})
	}
}
