package theme

import (
	"image/color"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

func TestBuiltinPalettesAndLookup(t *testing.T) {
	want := []string{
		"deckard",
		"gruvbox-dark",
		"nostromo",
		"rose-pine",
		"rose-pine-dawn",
		"rose-pine-moon",
		"tracepipe-conduit",
	}
	wantDisplay := map[string]string{
		"tracepipe-conduit": "Tracepipe Conduit",
		"deckard":           "Deckard",
		"nostromo":          "Nostromo",
		"gruvbox-dark":      "Gruvbox Dark",
		"rose-pine":         "Rosé Pine",
		"rose-pine-moon":    "Rosé Pine Moon",
		"rose-pine-dawn":    "Rosé Pine Dawn",
	}

	got := BuiltinNames()
	if len(got) != len(want) {
		t.Fatalf("BuiltinNames() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("BuiltinNames()[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	for _, name := range want {
		th, err := ByName(name)
		if err != nil {
			t.Fatalf("ByName(%q) failed: %v", name, err)
		}
		if th.Name() != name {
			t.Errorf("ByName(%q).Name() = %q", name, th.Name())
		}
		if th.DisplayName() != wantDisplay[name] {
			t.Errorf("ByName(%q).DisplayName() = %q, want %q", name, th.DisplayName(), wantDisplay[name])
		}
		if th.IsNoColor() {
			t.Errorf("ByName(%q).IsNoColor() = true, want false", name)
		}
		p := th.Palette
		roles := []struct {
			label string
			c     color.Color
		}{
			{"Primary", p.Primary},
			{"Secondary", p.Secondary},
			{"Accent", p.Accent},
			{"Keyword", p.Keyword},
			{"FgBase", p.FgBase},
			{"FgSubtle", p.FgSubtle},
			{"FgMoreSubtle", p.FgMoreSubtle},
			{"FgMostSubtle", p.FgMostSubtle},
			{"BgBase", p.BgBase},
			{"BgLeastVisible", p.BgLeastVisible},
			{"BgLessVisible", p.BgLessVisible},
			{"BgMostVisible", p.BgMostVisible},
			{"OnPrimary", p.OnPrimary},
			{"Separator", p.Separator},
			{"Destructive", p.Destructive},
			{"Error", p.Error},
			{"Warning", p.Warning},
			{"WarningSubtle", p.WarningSubtle},
			{"Info", p.Info},
			{"Success", p.Success},
		}
		for _, r := range roles {
			if r.c == nil {
				t.Errorf("theme %q missing role %s", name, r.label)
			}
		}
	}

	// Case-insensitive lookup and empty default.
	if th, err := ByName("  ROSE-PINE-DAWN "); err != nil || th.Name() != "rose-pine-dawn" || th.IsDark() {
		t.Fatalf("ByName(ROSE-PINE-DAWN) = (%q, dark=%v, err=%v)", th.Name(), th.IsDark(), err)
	}
	if th, err := ByName(""); err != nil || th.Name() != "tracepipe-conduit" || !th.IsDark() {
		t.Fatalf("ByName(empty) = (%q, dark=%v, err=%v)", th.Name(), th.IsDark(), err)
	}
	if th, err := ByName("no-color"); err != nil || !th.IsNoColor() || th.DisplayName() != "No Color" {
		t.Fatalf("ByName(no-color) = (noColor=%v, display=%q, err=%v)", th.IsNoColor(), th.DisplayName(), err)
	}
	for _, oldID := range []string{"does-not-exist", "charmtone-panther", "keanu", "kitt"} {
		if _, err := ByName(oldID); err == nil {
			t.Fatalf("ByName(%q) returned nil error, want error", oldID)
		}
	}

	// Default dark/light mapping.
	if d := Default(true); d.Name() != "tracepipe-conduit" || d.DisplayName() != "Tracepipe Conduit" || !d.IsDark() {
		t.Fatalf("Default(true) = %q (%q, dark=%v)", d.Name(), d.DisplayName(), d.IsDark())
	} else {
		if d.Palette.Keyword != lipgloss.Color("#FF84FF") {
			t.Errorf("tracepipe-conduit Keyword = %v, want #FF84FF", d.Palette.Keyword)
		}
		if d.Palette.BgLessVisible != lipgloss.Color("#3A3943") {
			t.Errorf("tracepipe-conduit BgLessVisible = %v, want #3A3943", d.Palette.BgLessVisible)
		}
		if d.Palette.BgMostVisible != lipgloss.Color("#4D4C57") {
			t.Errorf("tracepipe-conduit BgMostVisible = %v, want #4D4C57", d.Palette.BgMostVisible)
		}
		if d.Palette.Separator != lipgloss.Color("#3A3943") {
			t.Errorf("tracepipe-conduit Separator = %v, want #3A3943", d.Palette.Separator)
		}
	}
	if g, err := ByName("gruvbox-dark"); err != nil || g.Palette.Warning != lipgloss.Color("#D79921") || g.Palette.WarningSubtle != lipgloss.Color("#FABD2F") {
		t.Errorf("gruvbox-dark Warning/WarningSubtle = %v/%v (err=%v), want #D79921/#FABD2F", g.Palette.Warning, g.Palette.WarningSubtle, err)
	}
	if l := Default(false); l.Name() != "rose-pine-dawn" || l.IsDark() {
		t.Fatalf("Default(false) = %q (dark=%v)", l.Name(), l.IsDark())
	}
}

func TestNoColorEmitsZeroANSISequences(t *testing.T) {
	nc := NoColor()
	if !nc.IsNoColor() {
		t.Fatal("NoColor().IsNoColor() = false, want true")
	}

	styles := []struct {
		name string
		st   lipgloss.Style
	}{
		{"Chrome.BaseBG", nc.Chrome.BaseBG},
		{"Chrome.Muted", nc.Chrome.Muted},
		{"Chrome.Error", nc.Chrome.Error},
		{"Status.Bar", nc.Status.Bar},
		{"Status.BarFill", nc.Status.BarFill},
		{"Status.BarMetric", nc.Status.BarMetric},
		{"Status.HeaderRule", nc.Status.HeaderRule},
		{"Status.LivePill", nc.Status.LivePill},
		{"Status.PausedPill", nc.Status.PausedPill},
		{"Status.EOFPill", nc.Status.EOFPill},
		{"Status.PausedBadge", nc.Status.PausedBadge},
		{"Status.LevelChipError", nc.Status.LevelChipError},
		{"Trace.Bar", nc.Trace.Bar},
		{"Trace.Badge", nc.Trace.Badge},
		{"Trace.ID", nc.Trace.ID},
		{"Trace.Metric", nc.Trace.Metric},
		{"Trace.Muted", nc.Trace.Muted},
		{"Trace.Error", nc.Trace.Error},
		{"Trace.Sep", nc.Trace.Sep},
		{"Search.Bar", nc.Search.Bar},
		{"Search.ModeRegex", nc.Search.ModeRegex},
		{"Search.LockedBar", nc.Search.LockedBar},
		{"Search.LockedPrompt", nc.Search.LockedPrompt},
		{"Search.LockedMuted", nc.Search.LockedMuted},
		{"Search.LockedMode", nc.Search.LockedMode},
		{"Footer.Key", nc.Footer.Key},
		{"Footer.Desc", nc.Footer.Desc},
		{"Footer.Sep", nc.Footer.Sep},
		{"Footer.Notice", nc.Footer.Notice},
		{"Dialog.Border", nc.Dialog.Border},
		{"Dialog.Title", nc.Dialog.Title},
		{"Dialog.SelectedRow", nc.Dialog.SelectedRow},
		{"Dialog.ScrollThumb", nc.Dialog.ScrollThumb},
	}

	for _, tc := range styles {
		out := tc.st.Render("sample")
		if strings.Contains(out, "\x1b") {
			t.Errorf("NoColor %s emitted ANSI: %q", tc.name, out)
		}
		if out != "sample" {
			t.Errorf("NoColor %s rendered %q, want %q", tc.name, out, "sample")
		}
	}

	rule := nc.RenderGradientRule(10, "╱", nc.Palette.Primary, nc.Palette.Secondary, nc.Palette.BgBase)
	if strings.Contains(rule, "\x1b") || rule != strings.Repeat("╱", 10) {
		t.Errorf("NoColor RenderGradientRule = %q, want 10 plain diagonals", rule)
	}
	if nc.Status.Wordmark != "tracepipe" || strings.Contains(nc.Status.Wordmark, "\x1b") {
		t.Errorf("NoColor Wordmark = %q, want plain %q", nc.Status.Wordmark, "tracepipe")
	}
	if got := nc.RenderBoldGradientText("tracepipe", nc.Palette.Primary, nc.Palette.Secondary, nc.Palette.BgLeastVisible); got != "tracepipe" {
		t.Errorf("NoColor RenderBoldGradientText = %q, want plain %q", got, "tracepipe")
	}
}

func TestGradientRuleAndContrastInk(t *testing.T) {
	th := Default(true)
	rule := th.RenderGradientRule(8, "╱", th.Palette.Primary, th.Palette.Secondary, th.Palette.BgBase)
	if w := lipgloss.Width(rule); w != 8 {
		t.Fatalf("gradient rule width = %d, want 8", w)
	}
	if !strings.Contains(rule, "48;2;32;31;38") {
		t.Errorf("gradient rule missing bgBase background: %q", rule)
	}
	if w := lipgloss.Width(th.Status.Wordmark); w != len("tracepipe") {
		t.Fatalf("Wordmark visual width = %d, want %d", w, len("tracepipe"))
	}
	if !strings.Contains(th.Status.Wordmark, "48;2;32;31;38") || !strings.Contains(th.Status.Wordmark, ";1m") && !strings.Contains(th.Status.Wordmark, "[1;") {
		t.Errorf("Wordmark missing bold gradient on bgBase: %q", th.Status.Wordmark)
	}
	if single := th.RenderGradientRule(1, "╱", th.Palette.Primary, th.Palette.Secondary, th.Palette.BgBase); lipgloss.Width(single) != 1 {
		t.Errorf("single-cell rule width = %d, want 1", lipgloss.Width(single))
	}
	if zero := th.RenderGradientRule(0, "╱", th.Palette.Primary, th.Palette.Secondary, th.Palette.BgBase); zero != "" {
		t.Errorf("zero-width rule = %q, want empty", zero)
	}

	dark := lipgloss.Color("#201F26")
	light := lipgloss.Color("#FAF4ED")
	brightFill := lipgloss.Color("#00FFB2")
	darkFill := lipgloss.Color("#1E1015")

	if got := ContrastInk(brightFill, dark, light); got != dark {
		t.Errorf("ContrastInk on bright fill chose %v, want dark", got)
	}
	if got := ContrastInk(darkFill, dark, light); got != light {
		t.Errorf("ContrastInk on dark fill chose %v, want light", got)
	}
}

func TestEnvNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	if EnvNoColor() {
		t.Fatal("EnvNoColor() = true for empty NO_COLOR, want false")
	}
	t.Setenv("NO_COLOR", "1")
	if !EnvNoColor() {
		t.Fatal("EnvNoColor() = false for NO_COLOR=1, want true")
	}
}
