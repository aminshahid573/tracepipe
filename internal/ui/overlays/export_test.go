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

func TestExportRenderInputAndOverwriteAcrossSizesAndThemes(t *testing.T) {
	sizes := [][2]int{
		{180, 50},
		{80, 24},
		{60, 18},
		{44, 14},
		{32, 10},
		{16, 8},
		{10, 5},
		{8, 4},
		{4, 2},
		{1, 1},
	}

	for _, isDark := range []bool{true, false} {
		for _, stage := range []ExportStage{ExportStageInput, ExportStageConfirmOverwrite} {
			for _, sz := range sizes {
				w, h := sz[0], sz[1]
				exp := NewExport(isDark)
				exp.SetSize(w, h)
				exp.Open("tracepipe-export-20261225-123000.jsonl", "42 lines", "Exporting 42 filtered entries")
				if stage == ExportStageConfirmOverwrite {
					exp.EnterOverwriteConfirm("/tmp/existing.jsonl")
				}

				content, x, y, cur := exp.Render()
				if content == "" {
					t.Fatalf("dark=%v stage=%d %dx%d: Render() returned empty", isDark, stage, w, h)
				}
				lines := strings.Split(content, "\n")
				boxH := len(lines)
				boxW := lipgloss.Width(lines[0])
				if x < 0 || y < 0 || x+boxW > w || y+boxH > h {
					t.Fatalf("dark=%v stage=%d %dx%d: placement (%d,%d) %dx%d overflows",
						isDark, stage, w, h, x, y, boxW, boxH)
				}
				for i, line := range lines {
					assertAllCellsHaveExplicitBG(t, fmt.Sprintf("export-dark=%v-stage=%d-%dx%d[%d]", isDark, stage, w, h, i), line, boxW)
				}

				if stage == ExportStageConfirmOverwrite && cur != nil {
					t.Errorf("dark=%v %dx%d: overwrite confirmation should not expose text cursor, got %+v", isDark, w, h, cur)
				}
				if stage == ExportStageInput && w >= 44 && h >= 14 {
					if cur == nil {
						t.Errorf("dark=%v %dx%d: expected non-nil input cursor", isDark, w, h)
					} else if cur.X < x || cur.X >= x+boxW || cur.Y < y || cur.Y >= y+boxH {
						t.Errorf("dark=%v %dx%d: cursor (%d,%d) outside box (%d,%d %dx%d)",
							isDark, w, h, cur.X, cur.Y, x, y, boxW, boxH)
					}
				}

				if w >= 80 && h >= 24 {
					plain := ingest.StripControl(content)
					if !strings.Contains(plain, "Export JSONL") {
						t.Errorf("dark=%v stage=%d %dx%d missing title:\n%s", isDark, stage, w, h, plain)
					}
					if stage == ExportStageInput {
						for _, want := range []string{"tracepipe-export-20261225-123000.jsonl", "Exporting 42 filtered entries", "42 lines"} {
							if !strings.Contains(plain, want) {
								t.Errorf("dark=%v input %dx%d missing %q:\n%s", isDark, w, h, want, plain)
							}
						}
					} else {
						for _, want := range []string{"File already exists:", "/tmp/existing.jsonl", "Overwrite existing file?", "Overwrite", "Cancel"} {
							if !strings.Contains(plain, want) {
								t.Errorf("dark=%v confirm %dx%d missing %q:\n%s", isDark, w, h, want, plain)
							}
						}
					}
				}
			}
		}
	}
}

func TestExportStateTransitionsAndInputEditing(t *testing.T) {
	exp := NewExport(true)
	exp.SetSize(80, 24)
	exp.Open("default.jsonl", "10 lines", "Exporting 10 entries")

	if exp.Stage() != ExportStageInput {
		t.Fatalf("Stage = %d, want ExportStageInput", exp.Stage())
	}
	if exp.Path() != "default.jsonl" {
		t.Fatalf("Path = %q, want %q", exp.Path(), "default.jsonl")
	}

	// SetError shows inline error and clears when user edits input.
	exp.SetError("permission denied")
	if exp.ErrText() != "permission denied" {
		t.Fatalf("ErrText = %q, want %q", exp.ErrText(), "permission denied")
	}
	content, _, _, _ := exp.Render()
	if !strings.Contains(ingest.StripControl(content), "Error: permission denied") {
		t.Fatalf("rendered dialog missing inline error:\n%s", ingest.StripControl(content))
	}

	exp.UpdateInput(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if exp.ErrText() != "" {
		t.Fatalf("expected error to clear after input edit, got %q", exp.ErrText())
	}
	if exp.Path() != "default.jsonlx" {
		t.Fatalf("Path = %q, want %q", exp.Path(), "default.jsonlx")
	}

	// Exporting state suppresses cursor and ignores edits.
	exp.SetExporting(true)
	if !exp.Exporting() {
		t.Fatal("expected Exporting() = true")
	}
	exp.UpdateInput(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if exp.Path() != "default.jsonlx" {
		t.Fatalf("input mutated while exporting: %q", exp.Path())
	}
	content, _, _, cur := exp.Render()
	if cur != nil {
		t.Fatalf("expected nil cursor while exporting, got %+v", cur)
	}
	if !strings.Contains(ingest.StripControl(content), "Exporting") {
		t.Fatalf("expected Exporting status in dialog:\n%s", ingest.StripControl(content))
	}

	// Overwrite confirmation defaults to Cancel (SelectedOverwrite == false).
	exp.EnterOverwriteConfirm("/tmp/out.jsonl")
	if exp.Stage() != ExportStageConfirmOverwrite {
		t.Fatalf("Stage = %d, want ExportStageConfirmOverwrite", exp.Stage())
	}
	if exp.SelectedOverwrite() {
		t.Fatal("default SelectedOverwrite() = true, want false (Cancel)")
	}
	if exp.ConfirmPath() != "/tmp/out.jsonl" {
		t.Fatalf("ConfirmPath = %q, want %q", exp.ConfirmPath(), "/tmp/out.jsonl")
	}

	exp.ToggleConfirm()
	if !exp.SelectedOverwrite() {
		t.Fatal("after ToggleConfirm() SelectedOverwrite() = false, want true")
	}
	exp.SelectCancel()
	if exp.SelectedOverwrite() {
		t.Fatal("after SelectCancel() SelectedOverwrite() = true, want false")
	}
	exp.SelectOverwrite()
	if !exp.SelectedOverwrite() {
		t.Fatal("after SelectOverwrite() SelectedOverwrite() = false, want true")
	}

	// CancelOverwrite returns to input stage preserving typed path.
	exp.CancelOverwrite()
	if exp.Stage() != ExportStageInput {
		t.Fatalf("Stage = %d, want ExportStageInput", exp.Stage())
	}
	if exp.Path() != "default.jsonlx" {
		t.Fatalf("Path lost after CancelOverwrite: %q", exp.Path())
	}
}

func TestExportNoColorASCIIAndSanitization(t *testing.T) {
	// NO_COLOR emits zero ANSI escape sequences and marks selected button with brackets.
	nc := NewExportWithTheme(theme.NoColor())
	nc.SetSize(80, 24)
	nc.Open("out.jsonl", "5 lines", "Exporting 5 entries")
	out, _, _, _ := nc.Render()
	if strings.Contains(out, "\x1b") {
		t.Fatalf("NO_COLOR input stage emitted ANSI: %q", out)
	}

	nc.EnterOverwriteConfirm("/tmp/a\x1b[31mred\x1b[0m.jsonl")
	out, _, _, _ = nc.Render()
	if strings.Contains(out, "\x1b") {
		t.Fatalf("NO_COLOR confirm stage emitted ANSI: %q", out)
	}
	if !strings.Contains(out, "[ Cancel ]") {
		t.Errorf("NO_COLOR confirm stage missing '[ Cancel ]' marker:\n%s", out)
	}
	if !strings.Contains(out, "/tmp/ared.jsonl") {
		t.Errorf("confirm stage did not sanitize path control sequences:\n%s", out)
	}

	nc.SelectOverwrite()
	out, _, _, _ = nc.Render()
	if !strings.Contains(out, "[ Overwrite ]") {
		t.Errorf("NO_COLOR confirm stage missing '[ Overwrite ]' marker:\n%s", out)
	}

	// ASCII fallback uses ASCII border/ellipsis/separators.
	asc := NewExportWithTheme(theme.Default(true).WithASCII(true))
	asc.SetSize(80, 24)
	asc.Open("out.jsonl", "5 lines", "Exporting 5 entries")
	asc.SetExporting(true)
	ascOut, _, _, _ := asc.Render()
	ascPlain := ingest.StripControl(ascOut)
	if !strings.Contains(ascPlain, "Exporting...") {
		t.Errorf("ASCII mode expected 'Exporting...', got:\n%s", ascPlain)
	}
	if strings.ContainsAny(ascPlain, "╭╮╰╯╱•…←→") {
		t.Errorf("ASCII mode leaked Unicode chrome:\n%s", ascPlain)
	}

	// Zero-size fallback renders PlainText safely for both stages.
	zero := NewExport(true)
	zero.Open("file.jsonl", "2 lines", "Exporting 2 entries")
	if out, _, _, _ := zero.Render(); out != "" {
		t.Fatalf("zero-size Render() = %q, want empty", out)
	}
	if pt := zero.PlainText(); !strings.Contains(pt, "Export JSONL") || !strings.Contains(pt, "file.jsonl") {
		t.Fatalf("unexpected input PlainText:\n%s", pt)
	}
	zero.EnterOverwriteConfirm("/tmp/exists.jsonl")
	if pt := zero.PlainText(); !strings.Contains(pt, "[ Cancel ]") || !strings.Contains(pt, "/tmp/exists.jsonl") {
		t.Fatalf("unexpected confirm PlainText:\n%s", pt)
	}
}
