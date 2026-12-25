package overlays

import (
	"fmt"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func sampleSections() []HelpSection {
	return []HelpSection{
		{
			Title: "Navigation",
			Items: []HelpItem{
				{Key: "j/↓", Desc: "down"},
				{Key: "k/↑", Desc: "up"},
				{Key: "ctrl+d", Desc: "½ page down"},
				{Key: "ctrl+u", Desc: "½ page up"},
				{Key: "pgdn", Desc: "page down"},
				{Key: "pgup", Desc: "page up"},
				{Key: "g/home", Desc: "top"},
				{Key: "G/end", Desc: "bottom"},
				{Key: "wheel", Desc: "scroll"},
				{Key: "click", Desc: "select row"},
			},
		},
		{
			Title: "Stream & Filters",
			Items: []HelpItem{
				{Key: "space", Desc: "pause/resume"},
				{Key: "/", Desc: "search"},
				{Key: "enter", Desc: "apply search"},
				{Key: "ctrl+r", Desc: "toggle regex"},
				{Key: "1", Desc: "toggle debug"},
				{Key: "2", Desc: "toggle info"},
				{Key: "3", Desc: "toggle warn"},
				{Key: "4", Desc: "toggle error"},
				{Key: "e", Desc: "errors only"},
				{Key: "esc", Desc: "back/clear"},
			},
		},
		{
			Title: "General",
			Items: []HelpItem{
				{Key: "?", Desc: "help"},
				{Key: "q/ctrl+c", Desc: "quit"},
			},
		},
	}
}

func assertAllCellsHaveExplicitBG(t *testing.T, label, line string, wantWidth int) {
	t.Helper()
	if gotW := lipgloss.Width(line); gotW != wantWidth {
		t.Errorf("%s: width = %d, want %d (plain=%q)", label, gotW, wantWidth, ingest.StripControl(line))
	}
	if !strings.Contains(line, "48;2;") {
		t.Errorf("%s: missing explicit 24-bit background SGR: %q", label, line)
	}

	bgActive := false
	i := 0
	for i < len(line) {
		if line[i] == 0x1b && i+1 < len(line) && line[i+1] == '[' {
			j := i + 2
			for j < len(line) && (line[j] < 0x40 || line[j] > 0x7e) {
				j++
			}
			if j >= len(line) {
				break
			}
			if line[j] == 'm' {
				params := line[i+2 : j]
				if params == "" {
					bgActive = false
				} else {
					parts := strings.Split(params, ";")
					for k := 0; k < len(parts); k++ {
						switch parts[k] {
						case "", "0", "49":
							bgActive = false
						case "48":
							if k+1 < len(parts) && parts[k+1] == "2" && k+4 < len(parts) {
								bgActive = true
								k += 4
							} else if k+1 < len(parts) && parts[k+1] == "5" && k+2 < len(parts) {
								bgActive = true
								k += 2
							}
						case "38":
							if k+1 < len(parts) && parts[k+1] == "2" && k+4 < len(parts) {
								k += 4
							} else if k+1 < len(parts) && parts[k+1] == "5" && k+2 < len(parts) {
								k += 2
							}
						}
					}
				}
			}
			i = j + 1
			continue
		}
		if !bgActive {
			t.Errorf("%s: unstyled cell at byte %d in %q", label, i, line)
			return
		}
		i++
	}
}

func TestHelpRenderSizesThemesAndExplicitBackgrounds(t *testing.T) {
	sizes := [][2]int{
		{180, 50},
		{80, 24},
		{60, 18},
		{40, 14},
		{24, 10},
		{14, 7},
		{10, 5},
		{8, 4},
		{4, 2},
		{1, 1},
	}

	for _, isDark := range []bool{true, false} {
		for _, sz := range sizes {
			w, h := sz[0], sz[1]
			m := NewHelp(isDark, sampleSections())
			m.SetSize(w, h)

			content, x, y := m.Render()
			if content == "" {
				t.Fatalf("isDark=%v %dx%d: Render() returned empty", isDark, w, h)
			}
			lines := strings.Split(content, "\n")
			boxH := len(lines)
			boxW := lipgloss.Width(lines[0])

			if x < 0 || y < 0 || x+boxW > w || y+boxH > h {
				t.Fatalf("isDark=%v %dx%d: placement (%d,%d) size %dx%d overflows terminal",
					isDark, w, h, x, y, boxW, boxH)
			}
			for i, line := range lines {
				assertAllCellsHaveExplicitBG(t, fmt.Sprintf("dark=%v %dx%d[%d]", isDark, w, h, i), line, boxW)
			}

			if w == 80 && h == 24 && boxW != DefaultDialogMaxWidth {
				t.Errorf("80x24 help boxW = %d, want %d", boxW, DefaultDialogMaxWidth)
			}
			if w >= 80 && h >= 24 {
				plain := ingest.StripControl(content)
				for _, want := range []string{"Help ╱", "Navigation ─", "Stream & Filters ─", "╭", "╯", "pause/resume", "errors only", "esc close"} {
					if !strings.Contains(plain, want) {
						t.Errorf("%dx%d: help content missing %q:\n%s", w, h, want, plain)
					}
				}
				if h >= 28 {
					if !strings.Contains(plain, "General ─") {
						t.Errorf("%dx%d: tall help content missing %q:\n%s", w, h, "General ─", plain)
					}
				} else {
					m.GotoBottom()
					botContent, _, _ := m.Render()
					if !strings.Contains(ingest.StripControl(botContent), "General ─") {
						t.Errorf("%dx%d: scrolled-to-bottom help missing %q:\n%s", w, h, "General ─", ingest.StripControl(botContent))
					}
				}
			}
		}
	}

	// Zero size renders empty box safely and PlainText returns full listing.
	zero := NewHelp(true, sampleSections())
	if content, _, _ := zero.Render(); content != "" {
		t.Fatalf("zero-size Render() = %q, want empty", content)
	}
	if pt := zero.PlainText(); !strings.Contains(pt, "Help") || !strings.Contains(pt, "pause/resume") {
		t.Fatalf("unexpected PlainText():\n%s", pt)
	}
}

func TestHelpScrollingAndResizeClamp(t *testing.T) {
	m := NewHelp(true, sampleSections())
	// Short terminal forces scrolling (total body lines > bodyH).
	m.SetSize(40, 10)
	if m.TotalLines() <= m.BodyHeight() {
		t.Fatalf("expected scrollable help at 40x10: total=%d bodyH=%d", m.TotalLines(), m.BodyHeight())
	}
	if m.Offset() != 0 {
		t.Fatalf("initial Offset = %d, want 0", m.Offset())
	}
	if m.ScrollUp(1) {
		t.Fatal("ScrollUp at top should return false")
	}

	if !m.ScrollDown(3) || m.Offset() != 3 {
		t.Fatalf("after ScrollDown(3): offset=%d, want 3", m.Offset())
	}
	if !m.HalfPageDown() || m.Offset() <= 3 {
		t.Fatalf("HalfPageDown did not advance: offset=%d", m.Offset())
	}
	if !m.PageDown() {
		t.Fatal("PageDown should advance")
	}
	if !m.GotoBottom() {
		t.Fatal("GotoBottom should move to bottom")
	}
	maxOff := m.Offset()
	if m.ScrollDown(1) {
		t.Fatal("ScrollDown at bottom should return false")
	}
	if !m.HalfPageUp() || m.Offset() >= maxOff {
		t.Fatalf("HalfPageUp did not move up from %d (got %d)", maxOff, m.Offset())
	}
	if !m.PageUp() {
		t.Fatal("PageUp should move up")
	}
	if !m.GotoTop() || m.Offset() != 0 {
		t.Fatalf("GotoTop: offset=%d, want 0", m.Offset())
	}

	// Scroll to bottom, then resize tall enough to fit everything -> offset clamps to 0.
	m.GotoBottom()
	if m.Offset() == 0 {
		t.Fatal("expected non-zero offset before tall resize")
	}
	m.SetSize(180, 50)
	if m.Offset() != 0 {
		t.Fatalf("resize to 180x50 did not clamp offset to 0: got %d", m.Offset())
	}

	// Render at short height includes scroll range indicator and vertical scrollbar.
	m.SetSize(40, 10)
	m.ScrollDown(2)
	content, _, _ := m.Render()
	plain := ingest.StripControl(content)
	if !strings.Contains(plain, fmt.Sprintf("3-%d/%d", 2+m.BodyHeight(), m.TotalLines())) {
		t.Errorf("scrollable header missing range indicator:\n%s", plain)
	}
	if !strings.Contains(plain, "┃") {
		t.Errorf("scrollable help missing vertical scrollbar thumb:\n%s", plain)
	}
}

func TestHelpSanitizesControlSequencesAndWideCharacters(t *testing.T) {
	sections := []HelpSection{
		{
			Title: "\x1b[31m日本語セクション 👨‍👩‍👧‍👦\x07\x1b[0m",
			Items: []HelpItem{
				{Key: "🇺🇸", Desc: "👍🏽 Cafe\u0301 \x1b]0;evil\x07 description 日本語ログ"},
			},
		},
	}

	m := NewHelp(false, sections)
	for _, sz := range [][2]int{{40, 12}, {22, 9}, {12, 6}} {
		m.SetSize(sz[0], sz[1])
		content, _, _ := m.Render()
		if strings.Contains(content, "\x07") || strings.Contains(content, "\x1b]0;") || strings.Contains(content, "evil") {
			t.Fatalf("%dx%d: leaked injected control sequence in %q", sz[0], sz[1], content)
		}
		lines := strings.Split(content, "\n")
		boxW := lipgloss.Width(lines[0])
		for i, line := range lines {
			assertAllCellsHaveExplicitBG(t, fmt.Sprintf("wide %dx%d[%d]", sz[0], sz[1], i), line, boxW)
		}
	}
}

func TestHelpNoColorEmitsZeroANSI(t *testing.T) {
	m := NewHelpWithTheme(theme.NoColor(), sampleSections())
	for _, sz := range [][2]int{{80, 24}, {40, 10}, {8, 4}} {
		m.SetSize(sz[0], sz[1])
		content, _, _ := m.Render()
		if content == "" {
			t.Fatalf("%dx%d: Render() returned empty", sz[0], sz[1])
		}
		if strings.Contains(content, "\x1b") {
			t.Fatalf("%dx%d: NO_COLOR help Render() emitted ANSI: %q", sz[0], sz[1], content)
		}
	}
}

func TestHelpTwoColumnBalancesInspectorAndGeneralOnLeft(t *testing.T) {
	makeItems := func(prefix string, count int) []HelpItem {
		items := make([]HelpItem, count)
		for i := range items {
			items[i] = HelpItem{
				Key:  fmt.Sprintf("%s%d", prefix, i),
				Desc: fmt.Sprintf("%s desc %d", prefix, i),
			}
		}
		return items
	}

	// Matches DefaultKeyMap().HelpSections() sizes:
	// Navigation (12), Stream & Filters (21), Inspector (5), General (4).
	sections := []HelpSection{
		{Title: "Navigation", Items: makeItems("nav", 12)},
		{Title: "Stream & Filters", Items: makeItems("flt", 21)},
		{Title: "Inspector", Items: makeItems("ins", 5)},
		{Title: "General", Items: makeItems("gen", 4)},
	}

	left, right := splitTwoColumns(sections)

	collectTitles := func(rows []helpRow) []string {
		var titles []string
		for _, r := range rows {
			if r.section {
				titles = append(titles, r.key)
			}
		}
		return titles
	}

	gotLeft := strings.Join(collectTitles(left), ",")
	gotRight := strings.Join(collectTitles(right), ",")
	if gotLeft != "Navigation,Inspector,General" {
		t.Fatalf("left sections = %q, want %q", gotLeft, "Navigation,Inspector,General")
	}
	if gotRight != "Stream & Filters" {
		t.Fatalf("right sections = %q, want %q", gotRight, "Stream & Filters")
	}
	if len(left) != 26 || len(right) != 22 {
		t.Fatalf("column heights = (%d, %d), want (26, 22)", len(left), len(right))
	}

	// Verify rendered two-column modal places Inspector and General in the left
	// half of the dialog and Stream & Filters in the right half.
	m := NewHelp(true, sections)
	m.SetSize(120, 40)
	content, _, _ := m.Render()
	plain := ingest.StripControl(content)

	var navX, streamX, inspX, genX = -1, -1, -1, -1
	for _, line := range strings.Split(plain, "\n") {
		if idx := strings.Index(line, "Navigation "); idx >= 0 {
			navX = idx
		}
		if idx := strings.Index(line, "Stream & Filters "); idx >= 0 {
			streamX = idx
		}
		if idx := strings.Index(line, "Inspector "); idx >= 0 {
			inspX = idx
		}
		if idx := strings.Index(line, "General "); idx >= 0 {
			genX = idx
		}
	}
	if navX < 0 || streamX < 0 || inspX < 0 || genX < 0 {
		t.Fatalf("missing section header in rendered help (nav=%d stream=%d insp=%d gen=%d):\n%s",
			navX, streamX, inspX, genX, plain)
	}
	if inspX != navX || genX != navX {
		t.Errorf("Inspector (x=%d) and General (x=%d) should align with Navigation (x=%d)", inspX, genX, navX)
	}
	if streamX <= navX {
		t.Errorf("Stream & Filters (x=%d) should appear to the right of Navigation (x=%d)", streamX, navX)
	}
}
