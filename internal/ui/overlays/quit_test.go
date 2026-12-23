package overlays

import (
	"fmt"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func TestQuitRenderSizesThemesSelectionAndNoColor(t *testing.T) {
	sizes := [][2]int{
		{180, 50},
		{80, 24},
		{60, 18},
		{44, 14},
		{36, 12},
		{24, 10},
		{16, 8},
		{10, 5},
		{8, 4},
		{4, 2},
		{1, 1},
	}

	for _, isDark := range []bool{true, false} {
		for _, selectedYes := range []bool{false, true} {
			for _, sz := range sizes {
				w, h := sz[0], sz[1]
				q := NewQuit(isDark)
				q.SetSize(w, h)
				if selectedYes {
					q.SelectYes()
				} else {
					q.SelectNo()
				}

				content, x, y := q.Render()
				if content == "" {
					t.Fatalf("dark=%v yes=%v %dx%d: Render() returned empty", isDark, selectedYes, w, h)
				}
				lines := strings.Split(content, "\n")
				boxH := len(lines)
				boxW := lipgloss.Width(lines[0])
				if x < 0 || y < 0 || x+boxW > w || y+boxH > h {
					t.Fatalf("dark=%v yes=%v %dx%d: placement (%d,%d) %dx%d overflows",
						isDark, selectedYes, w, h, x, y, boxW, boxH)
				}
				for i, line := range lines {
					assertAllCellsHaveExplicitBG(t, fmt.Sprintf("quit-dark=%v-yes=%v-%dx%d[%d]", isDark, selectedYes, w, h, i), line, boxW)
				}

				if w >= 80 && h >= 24 {
					if boxW != quitDialogMaxW {
						t.Errorf("%dx%d quit boxW = %d, want %d", w, h, boxW, quitDialogMaxW)
					}
					if boxH != 7 {
						t.Errorf("%dx%d quit boxH = %d, want 7 (border + padY + 3 content lines)", w, h, boxH)
					}
					plain := ingest.StripControl(content)
					for _, want := range []string{
						"Are you sure you want to quit?",
						"Yep!",
						"Nope",
					} {
						if !strings.Contains(plain, want) {
							t.Errorf("dark=%v yes=%v %dx%d missing %q:\n%s", isDark, selectedYes, w, h, want, plain)
						}
					}
					// No diagonal logo/title stripe inside the quit confirmation box.
					if strings.Contains(plain, "╱") {
						t.Errorf("quit dialog should not render diagonal logo stripe:\n%s", plain)
					}
				}
			}
		}
	}

	// Default selection is Nope; Toggle and Reset work cleanly.
	q := NewQuit(true)
	if q.SelectedYes() {
		t.Fatal("default SelectedYes() = true, want false (Nope)")
	}
	q.Toggle()
	if !q.SelectedYes() {
		t.Fatal("after Toggle() SelectedYes() = false, want true")
	}
	q.Reset()
	if q.SelectedYes() {
		t.Fatal("after Reset() SelectedYes() = true, want false")
	}

	// Zero-size fallback renders PlainText safely.
	if out, _, _ := q.Render(); out != "" {
		t.Fatalf("zero-size Render() = %q, want empty", out)
	}
	if pt := q.PlainText(); !strings.Contains(pt, "Are you sure you want to quit?") || !strings.Contains(pt, "[ Nope ]") {
		t.Fatalf("unexpected PlainText():\n%s", pt)
	}

	// NO_COLOR emits zero ANSI escape sequences and clearly marks the selected button.
	nc := NewQuitWithTheme(theme.NoColor())
	for _, sz := range [][2]int{{80, 24}, {32, 10}, {8, 4}} {
		nc.SetSize(sz[0], sz[1])
		out, _, _ := nc.Render()
		if out == "" {
			t.Fatalf("NO_COLOR %dx%d returned empty", sz[0], sz[1])
		}
		if strings.Contains(out, "\x1b") {
			t.Fatalf("NO_COLOR %dx%d emitted ANSI: %q", sz[0], sz[1], out)
		}
		if sz[0] == 80 && !strings.Contains(out, "[ Nope ]") {
			t.Errorf("NO_COLOR 80x24 missing non-color selection marker '[ Nope ]':\n%s", out)
		}
	}
}
