package overlays

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func samplePaletteCommands() []PaletteCommand {
	return []PaletteCommand{
		{ID: "search", Name: "Search Logs", Shortcut: "/"},
		{ID: "filter_expr", Name: "Filter Expression", Shortcut: "f"},
		{ID: "toggle_debug", Name: "Toggle DEBUG Level", Shortcut: "1"},
		{ID: "toggle_info", Name: "Toggle INFO Level", Shortcut: "2"},
		{ID: "toggle_warn", Name: "Toggle WARN Level", Shortcut: "3"},
		{ID: "toggle_error", Name: "Toggle ERROR Level", Shortcut: "4"},
		{ID: "errors_only", Name: "Errors Only", Shortcut: "e"},
		{ID: "services", Name: "Filter by Service", Shortcut: "s"},
		{ID: "trace_pivot", Name: "Isolate Trace", Shortcut: "t"},
		{ID: "waterfall", Name: "Span Waterfall", Shortcut: "w"},
		{ID: "inspect", Name: "Inspect Entry", Shortcut: "enter"},
		{ID: "pause", Name: "Pause / Resume", Shortcut: "space"},
		{ID: "copy_line", Name: "Copy Line", Shortcut: "y"},
		{ID: "copy_trace", Name: "Copy Trace", Shortcut: "Y"},
		{ID: "export", Name: "Export JSONL", Shortcut: "x"},
		{ID: "pin_field", Name: "Pin Field Column", Shortcut: "p"},
		{ID: "next_error", Name: "Next Error", Shortcut: "n"},
		{ID: "prev_error", Name: "Previous Error", Shortcut: "N"},
		{ID: "context", Name: "Surrounding Context", Shortcut: "c"},
		{ID: "mark_trace", Name: "Mark Trace for Diff", Shortcut: "m"},
		{ID: "diff_traces", Name: "Diff Marked Traces", Shortcut: "d"},
		{ID: "themes", Name: "Themes"},
		{ID: "help", Name: "Help", Shortcut: "?"},
		{ID: "quit", Name: "Quit", Shortcut: "q"},
	}
}

func typePaletteText(cp CommandPalette, s string) CommandPalette {
	for _, r := range s {
		var msg tea.KeyPressMsg
		if r == ' ' {
			msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
		} else {
			msg = tea.KeyPressMsg{Code: r, Text: string(r)}
		}
		cp, _ = cp.Update(msg)
	}
	return cp
}

func TestCommandPaletteFuzzyFilteringOrderAndNoMatches(t *testing.T) {
	cmds := samplePaletteCommands()
	cp := NewCommandPalette(true)
	cp.SetSize(80, 24)
	cp.Open(cmds)

	// Empty query keeps commands in exact original order.
	if cp.VisibleCount() != len(cmds) {
		t.Fatalf("VisibleCount() = %d, want %d", cp.VisibleCount(), len(cmds))
	}
	for i, want := range cmds {
		got, ok := cp.VisibleCommand(i)
		if !ok || got.ID != want.ID {
			t.Fatalf("empty query row %d = (%q, %v), want (%q, true)", i, got.ID, ok, want.ID)
		}
		if idxs := cp.MatchedIndexes(i); len(idxs) != 0 {
			t.Fatalf("empty query row %d has unexpected match indexes %v", i, idxs)
		}
	}

	// Move down and scroll before typing so we can verify query change resets cursor & scroll.
	cp.GotoBottom()
	if cp.Cursor() == 0 || cp.Offset() == 0 {
		t.Fatalf("expected non-zero cursor/offset before query, got cursor=%d offset=%d", cp.Cursor(), cp.Offset())
	}

	// Fuzzy query ranks best matches first, resets cursor=0 & offset=0, and records matched indexes.
	cp = typePaletteText(cp, "swf")
	if cp.Cursor() != 0 || cp.Offset() != 0 {
		t.Fatalf("query change did not reset selection/scroll: cursor=%d offset=%d", cp.Cursor(), cp.Offset())
	}
	top, ok := cp.SelectedCommand()
	if !ok || top.ID != "waterfall" {
		t.Fatalf("fuzzy query 'swf' top match = (%q, %v), want waterfall", top.ID, ok)
	}
	idxs := cp.MatchedIndexes(0)
	if len(idxs) != 3 {
		t.Fatalf("fuzzy query 'swf' matched indexes = %v, want 3 indexes", idxs)
	}

	// Clearing query restores original order.
	for range 3 {
		cp, _ = cp.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	if cp.Query() != "" || cp.VisibleCount() != len(cmds) {
		t.Fatalf("after clearing query: query=%q visible=%d, want empty/%d", cp.Query(), cp.VisibleCount(), len(cmds))
	}
	first, _ := cp.VisibleCommand(0)
	if first.ID != cmds[0].ID {
		t.Fatalf("restored first command = %q, want %q", first.ID, cmds[0].ID)
	}

	// Non-matching query displays "No matches." and enter emits nil cmd.
	cp = typePaletteText(cp, "zzzznotfound")
	if cp.VisibleCount() != 0 {
		t.Fatalf("no-match VisibleCount() = %d, want 0", cp.VisibleCount())
	}
	if _, ok := cp.SelectedCommand(); ok {
		t.Fatal("SelectedCommand() should be false when no matches")
	}
	cp, enterCmd := cp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if enterCmd != nil {
		t.Fatalf("enter on empty matches emitted unexpected cmd %T", enterCmd())
	}
	plain := ingest.StripControl(cp.View())
	if !strings.Contains(plain, DefaultEmptyListMessage) {
		t.Errorf("no-match view missing %q:\n%s", DefaultEmptyListMessage, plain)
	}
}

func TestCommandPaletteMatchedLetterHighlighting(t *testing.T) {
	th := theme.Default(true)
	cp := NewCommandPaletteWithTheme(th)
	cp.SetSize(80, 24)
	cp.Open([]PaletteCommand{
		{ID: "themes", Name: "Themes"},
		{ID: "trace_pivot", Name: "Isolate Trace", Shortcut: "t"},
		{ID: "unicode", Name: "Café Résumé Filter"},
	})

	cp = typePaletteText(cp, "thm")
	if cp.VisibleCount() == 0 {
		t.Fatal("expected match for 'thm'")
	}
	out := cp.View()
	// Selected row uses SelectedRowMatch (bold+underline SGR "1;4" or "4;1" or both ;1 and ;4)
	// on matched letters while preserving the label text.
	plain := ingest.StripControl(out)
	if !strings.Contains(plain, "Themes") {
		t.Fatalf("rendered palette missing 'Themes':\n%s", plain)
	}
	if !strings.Contains(out, th.Dialog.SelectedRowMatch.Render("Th")) {
		t.Errorf("selected row missing SelectedRowMatch highlight on matched letters:\n%q", out)
	}

	// Also verify unselected row highlight (NormalRowMatch) by matching both rows with "t".
	cp.Open([]PaletteCommand{
		{ID: "themes", Name: "Themes"},
		{ID: "trace_pivot", Name: "Isolate Trace", Shortcut: "t"},
	})
	cp = typePaletteText(cp, "t")
	if cp.VisibleCount() != 2 {
		t.Fatalf("expected 2 matches for 't', got %d", cp.VisibleCount())
	}
	out2 := cp.View()
	if !strings.Contains(out2, th.Dialog.NormalRowMatch.Render("T")) {
		t.Errorf("unselected row missing NormalRowMatch highlight on matched letter:\n%q", out2)
	}

	// Multi-byte UTF-8 label with matched letters + truncation must never corrupt UTF-8 or overflow width.
	rendered, w := renderHighlightedLabel(
		"Café Résumé Filter Long Name",
		[]int{0, 6, 14}, // 'C', 'R', 'F' byte offsets
		14,
		th.Dialog.NormalRow,
		th.Dialog.NormalRowMatch,
		th.Icons,
	)
	if w > 14 || lipgloss.Width(rendered) > 14 {
		t.Fatalf("truncated highlighted label width = %d / %d, want <= 14", w, lipgloss.Width(rendered))
	}
	if !strings.HasSuffix(ingest.StripControl(rendered), "…") {
		t.Errorf("truncated highlighted label missing ellipsis: %q", ingest.StripControl(rendered))
	}
	if !strings.Contains(rendered, th.Dialog.NormalRowMatch.Render("C")) {
		t.Errorf("truncated highlighted label lost match highlight on 'C': %q", rendered)
	}
}

func TestCommandPaletteNavigationWrapAroundAndEnterEsc(t *testing.T) {
	cmds := samplePaletteCommands()
	cp := NewCommandPalette(true)
	cp.SetSize(80, 24)
	cp.Open(cmds)

	if cp.Cursor() != 0 {
		t.Fatalf("initial cursor = %d, want 0", cp.Cursor())
	}

	// Up from 0 wraps to last item.
	cp, _ = cp.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if cp.Cursor() != len(cmds)-1 {
		t.Fatalf("Up from 0 cursor = %d, want %d", cp.Cursor(), len(cmds)-1)
	}
	// Selection must remain visible after wrap to bottom.
	lay := cp.Layout()
	if cp.Cursor() < cp.Offset() || cp.Cursor() >= cp.Offset()+lay.BodyH {
		t.Fatalf("cursor %d outside visible window [%d, %d)", cp.Cursor(), cp.Offset(), cp.Offset()+lay.BodyH)
	}

	// Down from last item wraps to 0 and scrolls back to top.
	cp, _ = cp.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if cp.Cursor() != 0 || cp.Offset() != 0 {
		t.Fatalf("Down wrap cursor=%d offset=%d, want 0/0", cp.Cursor(), cp.Offset())
	}

	// ctrl+p moves up (and wraps from 0 to last, then to second-to-last).
	cp, _ = cp.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if cp.Cursor() != len(cmds)-1 {
		t.Fatalf("ctrl+p wrap cursor = %d, want %d", cp.Cursor(), len(cmds)-1)
	}
	cp, _ = cp.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if cp.Cursor() != len(cmds)-2 {
		t.Fatalf("second ctrl+p cursor = %d, want %d", cp.Cursor(), len(cmds)-2)
	}

	// Enter returns PaletteActionMsg for the selected command.
	wantID := cmds[len(cmds)-2].ID
	cp, enterCmd := cp.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if enterCmd == nil {
		t.Fatal("enter returned nil cmd")
	}
	msg := enterCmd()
	act, ok := msg.(PaletteActionMsg)
	if !ok || act.ID != wantID {
		t.Fatalf("enter msg = %#v, want PaletteActionMsg{ID: %q}", msg, wantID)
	}

	// Esc returns PaletteCloseMsg.
	cp, escCmd := cp.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if escCmd == nil {
		t.Fatal("esc returned nil cmd")
	}
	if _, ok := escCmd().(PaletteCloseMsg); !ok {
		t.Fatalf("esc msg = %#v, want PaletteCloseMsg", escCmd())
	}
}

func TestCommandPaletteShortcutRule(t *testing.T) {
	cmds := append(samplePaletteCommands(),
		PaletteCommand{ID: "custom_chord", Name: "Custom Chord", Shortcut: "ctrl+t"},
		PaletteCommand{ID: "custom_alt", Name: "Custom Alt", Shortcut: "alt+x"},
		PaletteCommand{ID: "custom_fn", Name: "Custom F2", Shortcut: "f2"},
	)

	// 1. With empty query, 1-4, /, ? run their commands directly.
	for _, tc := range []struct {
		key    tea.KeyPressMsg
		wantID string
	}{
		{tea.KeyPressMsg{Code: '/', Text: "/"}, "search"},
		{tea.KeyPressMsg{Code: '?', Text: "?"}, "help"},
		{tea.KeyPressMsg{Code: '1', Text: "1"}, "toggle_debug"},
		{tea.KeyPressMsg{Code: '2', Text: "2"}, "toggle_info"},
		{tea.KeyPressMsg{Code: '3', Text: "3"}, "toggle_warn"},
		{tea.KeyPressMsg{Code: '4', Text: "4"}, "toggle_error"},
	} {
		cp := NewCommandPalette(true)
		cp.SetSize(80, 24)
		cp.Open(cmds)
		_, cmd := cp.Update(tc.key)
		if cmd == nil {
			t.Fatalf("shortcut %q with empty query returned nil cmd", tc.key.String())
		}
		act, ok := cmd().(PaletteActionMsg)
		if !ok || act.ID != tc.wantID {
			t.Fatalf("shortcut %q emitted %#v, want %q", tc.key.String(), cmd(), tc.wantID)
		}
	}

	// 2. Plain letters (including 'q') and space always type into the filter input,
	//    never firing single-letter shortcuts.
	cp := NewCommandPalette(true)
	cp.SetSize(80, 24)
	cp.Open(cmds)
	for _, r := range "quit themes " {
		var msg tea.KeyPressMsg
		if r == ' ' {
			msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
		} else {
			msg = tea.KeyPressMsg{Code: r, Text: string(r)}
		}
		var cmd tea.Cmd
		cp, cmd = cp.Update(msg)
		if _, ok := cp.ConsumeAction(); ok {
			t.Fatalf("typing %q unexpectedly triggered a shortcut", string(r))
		}
		_ = cmd
	}
	if cp.Query() != "quit themes " {
		t.Fatalf("Query() = %q, want %q", cp.Query(), "quit themes ")
	}

	// 3. With non-empty query, 1-4, /, ? type into filter instead of running shortcuts.
	cp.Open(cmds)
	cp = typePaletteText(cp, "err")
	cp, _ = cp.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if _, ok := cp.ConsumeAction(); ok {
		t.Fatal("'/' with non-empty query must not trigger shortcut")
	}
	cp, _ = cp.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	if _, ok := cp.ConsumeAction(); ok {
		t.Fatal("'1' with non-empty query must not trigger shortcut")
	}
	cp, _ = cp.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	if _, ok := cp.ConsumeAction(); ok {
		t.Fatal("'?' with non-empty query must not trigger shortcut")
	}
	if cp.Query() != "err/1?" {
		t.Fatalf("Query() = %q, want %q", cp.Query(), "err/1?")
	}

	// 4. Non-text / modifier chord shortcuts run directly even with a non-empty query.
	for _, tc := range []struct {
		key    tea.KeyPressMsg
		wantID string
	}{
		{tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl}, "custom_chord"},
		{tea.KeyPressMsg{Code: 'x', Mod: tea.ModAlt}, "custom_alt"},
		{tea.KeyPressMsg{Code: tea.KeyF2}, "custom_fn"},
	} {
		cp2 := NewCommandPalette(true)
		cp2.SetSize(80, 24)
		cp2.Open(cmds)
		cp2 = typePaletteText(cp2, "abc")
		_, cmd := cp2.Update(tc.key)
		if cmd == nil {
			t.Fatalf("chord %q returned nil cmd", tc.key.String())
		}
		act, ok := cmd().(PaletteActionMsg)
		if !ok || act.ID != tc.wantID {
			t.Fatalf("chord %q emitted %#v, want %q", tc.key.String(), cmd(), tc.wantID)
		}
	}
}

func TestCommandPaletteSizingScrollbarResizeAndTinyZeroSizes(t *testing.T) {
	cmds := samplePaletteCommands()
	cp := NewCommandPalette(true)
	cp.Open(cmds)

	// Exact sizing formula: width = min(70, termW-2), height = min(22, termH).
	for _, tc := range []struct {
		termW, termH int
		wantW, wantH int
	}{
		{180, 50, 70, 22},
		{80, 24, 70, 22},
		{72, 22, 70, 22},
		{50, 16, 48, 16},
		{24, 10, 22, 10},
		{12, 6, 10, 6},
		{6, 4, 4, 4},
		{3, 2, 1, 2},
		{2, 2, 0, 0},
		{1, 1, 0, 0},
		{0, 0, 0, 0},
		{-5, -3, 0, 0},
	} {
		cp, _ = cp.Update(tea.WindowSizeMsg{Width: tc.termW, Height: tc.termH})
		lay := cp.Layout()
		if lay.BoxW != tc.wantW || lay.BoxH != tc.wantH {
			t.Errorf("size %dx%d: layout = %dx%d, want %dx%d",
				tc.termW, tc.termH, lay.BoxW, lay.BoxH, tc.wantW, tc.wantH)
		}
		if lay.BoxW < 0 || lay.BoxH < 0 || lay.BodyW < 0 || lay.BodyH < 0 || lay.X < 0 || lay.Y < 0 {
			t.Errorf("size %dx%d produced negative layout field: %+v", tc.termW, tc.termH, lay)
		}

		content, x, y, cur := cp.Render()
		if tc.wantW == 0 || tc.wantH == 0 {
			if content != "" || cur != nil {
				t.Errorf("size %dx%d expected empty render, got len=%d cur=%v", tc.termW, tc.termH, len(content), cur)
			}
			continue
		}

		lines := strings.Split(content, "\n")
		if len(lines) != tc.wantH {
			t.Errorf("size %dx%d rendered %d lines, want %d", tc.termW, tc.termH, len(lines), tc.wantH)
		}
		for i, line := range lines {
			if w := lipgloss.Width(line); w != tc.wantW {
				t.Errorf("size %dx%d line %d width = %d, want %d (never wrap)", tc.termW, tc.termH, i, w, tc.wantW)
			}
			assertAllCellsHaveExplicitBG(t, fmt.Sprintf("palette-%dx%d[%d]", tc.termW, tc.termH, i), line, tc.wantW)
		}

		// Centered and within terminal bounds.
		wantX := (tc.termW - tc.wantW) / 2
		wantY := (tc.termH - tc.wantH) / 2
		if x != wantX || y != wantY {
			t.Errorf("size %dx%d position = (%d,%d), want centered (%d,%d)", tc.termW, tc.termH, x, y, wantX, wantY)
		}
		if x+tc.wantW > tc.termW || y+tc.wantH > tc.termH {
			t.Errorf("size %dx%d box (%d,%d,%d,%d) overflows terminal", tc.termW, tc.termH, x, y, tc.wantW, tc.wantH)
		}
		if cur != nil && (cur.X < x || cur.X >= x+tc.wantW || cur.Y < y || cur.Y >= y+tc.wantH) {
			t.Errorf("size %dx%d cursor (%d,%d) outside box (%d,%d,%d,%d)", tc.termW, tc.termH, cur.X, cur.Y, x, y, tc.wantW, tc.wantH)
		}
	}

	// Scrollbar appears ONLY on overflow.
	cp.SetSize(80, 24)
	cp.Open(cmds) // 24 items > 12 bodyH -> scrollbar shown
	if !cp.Layout().ShowScrollbar {
		t.Fatalf("expected scrollbar when %d items exceed bodyH %d", len(cmds), cp.Layout().BodyH)
	}
	if !strings.Contains(ingest.StripControl(cp.View()), "┃") {
		t.Errorf("overflowing palette missing scrollbar thumb:\n%s", ingest.StripControl(cp.View()))
	}

	cp.Open(cmds[:3]) // 3 items <= 12 bodyH -> no scrollbar
	if cp.Layout().ShowScrollbar {
		t.Fatalf("unexpected scrollbar when 3 items fit in bodyH %d", cp.Layout().BodyH)
	}
	if strings.Contains(ingest.StripControl(cp.View()), "┃") {
		t.Errorf("non-overflowing palette rendered scrollbar thumb:\n%s", ingest.StripControl(cp.View()))
	}

	// Selection remains visible after shrinking via WindowSizeMsg.
	cp.Open(cmds)
	cp.SetSize(80, 24)
	for range 10 {
		cp, _ = cp.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if cp.Cursor() != 10 {
		t.Fatalf("cursor = %d, want 10", cp.Cursor())
	}
	cp, _ = cp.Update(tea.WindowSizeMsg{Width: 60, Height: 12})
	shrunk := cp.Layout()
	if cp.Cursor() < cp.Offset() || cp.Cursor() >= cp.Offset()+shrunk.BodyH {
		t.Fatalf("after resize to 60x12, cursor %d not visible in [%d, %d)",
			cp.Cursor(), cp.Offset(), cp.Offset()+shrunk.BodyH)
	}
}

func TestCommandPaletteTruncationNarrowShortcutHidingAndASCII(t *testing.T) {
	longCmds := []PaletteCommand{
		{ID: "long", Name: "Very Long Command Name That Must Truncate Cleanly With Ellipsis", Shortcut: "ctrl+shift+alt+p"},
		{ID: "cjk", Name: "日本語コマンド検索テスト", Shortcut: "x"},
	}

	// Narrow terminal hides shortcuts and truncates names with ellipsis without wrapping.
	cp := NewCommandPalette(true)
	cp.SetSize(22, 12)
	cp.Open(longCmds)
	out := cp.View()
	plain := ingest.StripControl(out)
	if strings.Contains(plain, "ctrl+shift+alt+p") {
		t.Errorf("narrow palette should hide wide shortcut:\n%s", plain)
	}
	if !strings.Contains(plain, "…") {
		t.Errorf("narrow palette missing truncation ellipsis:\n%s", plain)
	}
	for i, line := range strings.Split(out, "\n") {
		if w := lipgloss.Width(line); w != cp.Layout().BoxW {
			t.Errorf("narrow line %d width = %d, want %d", i, w, cp.Layout().BoxW)
		}
	}

	// Verify Crush chrome, NO_COLOR zero-ANSI, and ASCII pure-7-bit across themes.
	for _, tc := range []struct {
		name         string
		th           theme.Theme
		expectNoANSI bool
		expectASCII  bool
	}{
		{"dark_unicode", theme.Default(true), false, false},
		{"light_unicode", theme.Default(false), false, false},
		{"deckard", mustThemeByName(t, "deckard"), false, false},
		{"nocolor_unicode", theme.NoColor(), true, false},
		{"dark_ascii", theme.Default(true).WithASCII(true), false, true},
		{"nocolor_ascii", theme.NoColor().WithASCII(true), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewCommandPaletteWithTheme(tc.th)
			p.SetSize(80, 24)
			p.Open(samplePaletteCommands())

			content, _, _, cur := p.Render()
			if cur == nil {
				t.Fatal("expected non-nil cursor")
			}
			if tc.expectNoANSI {
				if strings.Contains(content, "\x1b") {
					t.Fatalf("NO_COLOR emitted ANSI: %q", content)
				}
				if !strings.Contains(content, "> Search Logs") {
					t.Errorf("NO_COLOR palette missing '> ' selection marker:\n%s", content)
				}
			} else {
				for i, line := range strings.Split(content, "\n") {
					assertAllCellsHaveExplicitBG(t, fmt.Sprintf("%s[%d]", tc.name, i), line, p.Layout().BoxW)
				}
			}

			plain := ingest.StripControl(content)
			if tc.expectASCII {
				for i := 0; i < len(plain); i++ {
					if plain[i] > 0x7e {
						t.Fatalf("ASCII palette emitted non-ASCII byte 0x%02x in:\n%s", plain[i], plain)
					}
				}
				for _, want := range []string{"+---", "Commands /", "> Type to filter", "enter confirm | esc exit | up/dn choose"} {
					if !strings.Contains(plain, want) {
						t.Errorf("ASCII palette missing %q:\n%s", want, plain)
					}
				}
			} else {
				for _, want := range []string{"╭", "Commands ╱", "> Type to filter", "enter confirm • esc exit • ↑/↓ choose"} {
					if !strings.Contains(plain, want) {
						t.Errorf("Unicode palette missing %q:\n%s", want, plain)
					}
				}
			}

			// PlainText fallback never panics and lists commands.
			pt := p.PlainText()
			if !strings.Contains(pt, "Commands") || !strings.Contains(pt, "Search Logs") {
				t.Errorf("PlainText missing expected content:\n%s", pt)
			}
		})
	}
}
