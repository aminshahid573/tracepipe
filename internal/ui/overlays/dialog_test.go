package overlays

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func TestDialogFramePickerChromeCursorAndScrollbar(t *testing.T) {
	items := []ListItem{
		{Label: "Toggle Errors Only", Info: "e"},
		{Label: "Search Logs", Info: "/"},
		{Label: "Pause Stream", Info: "space"},
		{Label: "Switch Theme", Info: "ctrl+t"},
		{Label: "Help", Info: "?"},
		{Label: "Quit", Info: "q"},
	}

	hints := []Hint{
		{Key: "enter", Desc: "confirm"},
		{Key: "esc", Desc: "exit"},
		{Key: "↑/↓", Desc: "choose"},
	}

	for _, isDark := range []bool{true, false} {
		th := theme.Default(isDark)
		lay := ComputeDialogLayout(80, 14, DefaultDialogMaxWidth, 12, len(items), true, true)
		if !lay.Bordered || !lay.ShowInput || !lay.ShowHints || !lay.ShowScrollbar {
			t.Fatalf("dark=%v 80x14 layout = %+v, want bordered/input/hints/scrollbar", isDark, lay)
		}

		body := RenderList(th, items, 1, 0, lay.BodyW, lay.BodyH, "")
		inputLine := th.Dialog.PrimaryText.Render("> Type to filter")
		inCur := &tea.Cursor{X: 2, Y: 0}

		content, x, y, outCur := RenderDialog(th, lay, DialogSpec{
			Title:        "Commands",
			TitleInfo:    "6 items",
			InputLine:    inputLine,
			InputCursor:  inCur,
			BodyLines:    body,
			ScrollTotal:  len(items),
			ScrollOffset: 0,
			Hints:        hints,
		})

		lines := strings.Split(content, "\n")
		if len(lines) != lay.BoxH {
			t.Fatalf("dark=%v rendered %d lines, want %d", isDark, len(lines), lay.BoxH)
		}
		if x < 0 || y < 0 || x+lay.BoxW > 80 || y+lay.BoxH > 14 {
			t.Fatalf("dark=%v placement (%d,%d) %dx%d overflows 80x14", isDark, x, y, lay.BoxW, lay.BoxH)
		}
		for i, line := range lines {
			assertAllCellsHaveExplicitBG(t, fmt.Sprintf("picker-dark=%v[%d]", isDark, i), line, lay.BoxW)
		}

		if outCur == nil {
			t.Fatal("expected translated InputCursor, got nil")
		}
		wantX := x + 1 + lay.FramePadX + 2
		wantY := y + lay.InputRowY
		if outCur.X != wantX || outCur.Y != wantY {
			t.Fatalf("cursor = (%d,%d), want (%d,%d)", outCur.X, outCur.Y, wantX, wantY)
		}

		// Verify RoundedBorder + Padding(1, 1) frame edges: top and bottom
		// padding rows inside the border, and 1-cell horizontal padding on sides.
		if lay.FramePadY != 1 || lay.FramePadX != 1 {
			t.Fatalf("dark=%v expected Padding(1, 1) at 80x14, got (%d, %d)", isDark, lay.FramePadY, lay.FramePadX)
		}
		if strings.TrimSpace(ingest.StripControl(lines[1])) != "│" && strings.Trim(ingest.StripControl(lines[1]), "│ ") != "" {
			t.Errorf("dark=%v expected blank top padding row inside border: %q", isDark, ingest.StripControl(lines[1]))
		}
		if strings.Trim(ingest.StripControl(lines[len(lines)-2]), "│ ") != "" {
			t.Errorf("dark=%v expected blank bottom padding row inside border: %q", isDark, ingest.StripControl(lines[len(lines)-2]))
		}
		if !strings.HasPrefix(ingest.StripControl(lines[2]), "│ Commands ") {
			t.Errorf("dark=%v title row missing left frame padding: %q", isDark, ingest.StripControl(lines[2]))
		}
		if !strings.HasPrefix(ingest.StripControl(lines[len(lines)-3]), "│ enter confirm") {
			t.Errorf("dark=%v hints row missing left frame padding: %q", isDark, ingest.StripControl(lines[len(lines)-3]))
		}

		plain := ingest.StripControl(content)
		for _, want := range []string{"Commands", "╱", "6 items", "> Type to filter", "> Search Logs", "┃", "enter confirm • esc exit"} {
			if !strings.Contains(plain, want) {
				t.Errorf("dark=%v picker missing %q:\n%s", isDark, want, plain)
			}
		}
	}
}

func TestDialogListEmptyStateAndNarrowInfoHiding(t *testing.T) {
	th := theme.Default(true)
	emptyLines := RenderList(th, nil, 0, 0, 30, 3, "")
	if len(emptyLines) != 3 {
		t.Fatalf("empty RenderList len = %d, want 3", len(emptyLines))
	}
	for i, l := range emptyLines {
		assertAllCellsHaveExplicitBG(t, fmt.Sprintf("empty[%d]", i), l, 30)
	}
	if !strings.Contains(ingest.StripControl(emptyLines[0]), DefaultEmptyListMessage) {
		t.Errorf("empty list row missing %q: %q", DefaultEmptyListMessage, ingest.StripControl(emptyLines[0]))
	}

	items := []ListItem{
		{Label: "Command Alpha", Info: "ctrl+shift+p"},
		{Label: "Command Beta", Info: "e"},
	}
	if !ShouldHideInfoColumn(items, 20, DefaultInfoMaxPercent) {
		t.Error("expected narrow row width 20 to hide wide info column")
	}
	if ShouldHideInfoColumn(items, 60, DefaultInfoMaxPercent) {
		t.Error("expected wide row width 60 to keep info column")
	}
	narrowRow := ingest.StripControl(RenderListRow(th, items[0], false, 20, true))
	if strings.Contains(narrowRow, "ctrl+shift+p") {
		t.Errorf("narrow row with hideInfo=true leaked info text: %q", narrowRow)
	}
}

func TestDialogHintLinePreservesEscOnNarrowWidth(t *testing.T) {
	th := theme.Default(true)
	hints := []Hint{
		{Key: "j/k", Desc: "scroll"},
		{Key: "g/G", Desc: "top/bottom"},
		{Key: "esc", Desc: "close"},
		{Key: "q", Desc: "quit"},
	}

	narrow := RenderHintLine(th, hints, 14)
	assertAllCellsHaveExplicitBG(t, "narrow-hints", narrow, 14)
	plain := ingest.StripControl(narrow)
	if !strings.Contains(plain, "esc close") {
		t.Errorf("narrow hint line dropped esc: %q", plain)
	}
}

func TestDialogNoColorEmitsZeroANSI(t *testing.T) {
	nc := theme.NoColor()
	items := []ListItem{
		{Label: "Toggle Errors Only", Info: "e"},
		{Label: "Search Logs", Info: "/"},
		{Label: "Help", Info: "?"},
	}
	lay := ComputeDialogLayout(60, 12, DefaultDialogMaxWidth, 10, len(items), true, true)
	body := RenderList(nc, items, 0, 0, lay.BodyW, lay.BodyH, "")
	content, _, _, _ := RenderDialog(nc, lay, DialogSpec{
		Title:        "Commands",
		TitleInfo:    "3 items",
		InputLine:    "> Type to filter",
		BodyLines:    body,
		ScrollTotal:  len(items),
		ScrollOffset: 0,
		Hints: []Hint{
			{Key: "enter", Desc: "confirm"},
			{Key: "esc", Desc: "exit"},
		},
	})
	if strings.Contains(content, "\x1b") {
		t.Fatalf("NO_COLOR dialog emitted ANSI sequences: %q", content)
	}
	if !strings.Contains(content, "> Toggle Errors Only") || !strings.Contains(content, "Commands ╱") {
		t.Errorf("NO_COLOR dialog missing expected plain structure:\n%s", content)
	}
}

func TestOverlaysASCIIFallbackAndNoColorCombined(t *testing.T) {
	assertPureASCII := func(t *testing.T, label, s string, expectNoANSI bool) {
		t.Helper()
		if expectNoANSI && strings.Contains(s, "\x1b") {
			t.Fatalf("%s emitted ANSI under NO_COLOR: %q", label, s)
		}
		if !expectNoANSI && !strings.Contains(s, "\x1b") {
			t.Fatalf("%s expected ANSI in colored mode", label)
		}
		plain := ingest.StripControl(s)
		for i := 0; i < len(plain); i++ {
			if plain[i] > 0x7e {
				t.Fatalf("%s emitted non-ASCII byte 0x%02x in:\n%s", label, plain[i], plain)
			}
		}
	}

	for _, tc := range []struct {
		name string
		th   theme.Theme
	}{
		{"color_ascii", theme.Default(true).WithASCII(true)},
		{"nocolor_ascii", theme.NoColor().WithASCII(true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// ThemePicker: ASCII display names ("Rose Pine"), canonical ID preserved, ASCII preserved on SelectedTheme.
			tp := NewThemePickerWithTheme(tc.th)
			tp.SetSize(80, 24)
			tp.Open(tc.th)
			out, _, _, _ := tp.Render()
			assertPureASCII(t, "theme-picker", out, tc.th.IsNoColor())
			plain := ingest.StripControl(out)
			for _, want := range []string{"+---", "Themes /", "System -", "Rose Pine", "up/dn choose", " | "} {
				if !strings.Contains(plain, want) {
					t.Errorf("theme-picker missing %q:\n%s", want, plain)
				}
			}
			// Navigate to rose-pine and verify canonical ID + ASCII preservation.
			typeTextIntoThemePicker(&tp, "rose-pine")
			if id, ok := tp.SelectedName(); !ok || id != "rose-pine-dawn" && id != "rose-pine" {
				t.Fatalf("filtered rose-pine SelectedName = (%q, %v)", id, ok)
			}
			if sel, ok := tp.SelectedTheme(); !ok || !sel.IsASCII() {
				t.Fatalf("SelectedTheme did not preserve ASCII mode: ok=%v ascii=%v", ok, sel.IsASCII())
			}

			// ServicePicker
			sp := NewServicePickerWithTheme(tc.th)
			sp.SetSize(80, 24)
			sp.Open([]ServiceOption{{Name: "api", Count: 5}, {Name: "payments", Count: 3, ErrorCount: 1}}, nil, "")
			spOut, _, _, _ := sp.Render()
			assertPureASCII(t, "service-picker", spOut, tc.th.IsNoColor())
			if !strings.Contains(ingest.StripControl(spOut), "up/dn move") {
				t.Errorf("service-picker missing ASCII arrow hint:\n%s", ingest.StripControl(spOut))
			}

			// Help
			h := NewHelpWithTheme(tc.th, []HelpSection{
				{Title: "Nav", Items: []HelpItem{{Key: "j/dn", Desc: "down"}, {Key: "k/up", Desc: "up"}}},
			})
			h.SetSize(80, 24)
			hOut, _, _ := h.Render()
			assertPureASCII(t, "help", hOut, tc.th.IsNoColor())

			// Quit
			q := NewQuitWithTheme(tc.th)
			q.SetSize(80, 24)
			qOut, _, _ := q.Render()
			assertPureASCII(t, "quit", qOut, tc.th.IsNoColor())
		})
	}
}
