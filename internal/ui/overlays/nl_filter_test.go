package overlays

import (
	"strings"
	"testing"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func TestNLFilterOverlayStagesAndModes(t *testing.T) {
	f := NewNLFilterWithTheme(theme.Default(true))
	f.SetSize(80, 24)
	_ = f.Open("postgres errors > 500ms")
	if f.Stage() != NLFilterStageInput || f.Description() != "postgres errors > 500ms" {
		t.Fatalf("unexpected input stage: stage=%v desc=%q", f.Stage(), f.Description())
	}
	box, _, _, cur := f.Render()
	if box == "" || cur == nil {
		t.Fatalf("expected rendered input dialog and cursor")
	}

	f.SetTranslating("postgres errors > 500ms")
	if f.Stage() != NLFilterStageTranslating {
		t.Fatalf("expected translating stage, got %v", f.Stage())
	}
	box, _, _, cur = f.Render()
	if cur != nil || !strings.Contains(ingest.StripControl(box), "Translating") {
		t.Fatalf("unexpected translating render: cur=%v\n%s", cur, ingest.StripControl(box))
	}

	_ = f.EnterConfirm("svc:postgres lvl:error duration>500ms")
	if f.Stage() != NLFilterStageConfirm || f.Expression() != "svc:postgres lvl:error duration>500ms" {
		t.Fatalf("unexpected confirm stage: stage=%v expr=%q", f.Stage(), f.Expression())
	}
	box, _, _, cur = f.Render()
	if cur == nil || !strings.Contains(ingest.StripControl(box), "Confirm Filter Expression") {
		t.Fatalf("unexpected confirm render:\n%s", ingest.StripControl(box))
	}

	// ASCII + NO_COLOR renders cleanly with zero ANSI.
	f.SetTheme(theme.NoColor().WithASCII(true))
	f.SetSize(180, 50)
	box, _, _, _ = f.Render()
	if strings.Contains(box, "\x1b") {
		t.Fatalf("NO_COLOR emitted ANSI: %q", box)
	}
	if !strings.Contains(f.PlainText(), "svc:postgres lvl:error duration>500ms") {
		t.Errorf("PlainText missing expression:\n%s", f.PlainText())
	}
}
