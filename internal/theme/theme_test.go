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
		{"Trace.SlowBadge", nc.Trace.SlowBadge},
		{"Trace.ID", nc.Trace.ID},
		{"Trace.Metric", nc.Trace.Metric},
		{"Trace.Muted", nc.Trace.Muted},
		{"Trace.Error", nc.Trace.Error},
		{"Trace.Slow", nc.Trace.Slow},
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
		{"Dialog.NormalRowMatch", nc.Dialog.NormalRowMatch},
		{"Dialog.SelectedRow", nc.Dialog.SelectedRow},
		{"Dialog.SelectedRowMatch", nc.Dialog.SelectedRowMatch},
		{"Dialog.ScrollThumb", nc.Dialog.ScrollThumb},
		{"Dialog.PaletteInput.Focused.Prompt", nc.Dialog.PaletteInput.Focused.Prompt},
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

func TestServicePaletteDeduplicatedDeterministicAndNonEmpty(t *testing.T) {
	for _, name := range BuiltinNames() {
		th, err := ByName(name)
		if err != nil {
			t.Fatalf("ByName(%q): %v", name, err)
		}
		pal := th.ServicePalette()
		if len(pal) < 2 {
			t.Fatalf("theme %q ServicePalette() len = %d, want >= 2", name, len(pal))
		}
		seen := make(map[[4]uint32]int, len(pal))
		for i, c := range pal {
			r, g, b, a := c.RGBA()
			key := [4]uint32{r, g, b, a}
			if prev, dup := seen[key]; dup {
				t.Errorf("theme %q ServicePalette() duplicate color at indices %d and %d", name, prev, i)
			}
			seen[key] = i
		}
		c1 := th.ServiceColor("payments")
		c2 := th.ServiceColor("payments")
		if c1 == nil || c1 != c2 {
			t.Errorf("theme %q ServiceColor(payments) not deterministic: %v vs %v", name, c1, c2)
		}
		if empty := th.ServiceColor(""); empty != nil {
			t.Errorf("theme %q ServiceColor(empty) = %v, want nil", name, empty)
		}
	}

	nc := NoColor()
	if pal := nc.ServicePalette(); pal != nil {
		t.Errorf("NoColor().ServicePalette() = %v, want nil", pal)
	}
	if c := nc.ServiceColor("payments"); c != nil {
		t.Errorf("NoColor().ServiceColor(payments) = %v, want nil", c)
	}
	if idx := ServiceColorIndex("", 5); idx != -1 {
		t.Errorf("ServiceColorIndex(empty, 5) = %d, want -1", idx)
	}
	if idx := ServiceColorIndex("api", 0); idx != -1 {
		t.Errorf("ServiceColorIndex(api, 0) = %d, want -1", idx)
	}
}

func TestASCIIIconsBordersDisplayNameAndOrthogonalToNoColor(t *testing.T) {
	assertPureASCII := func(label, s string) {
		t.Helper()
		for i := 0; i < len(s); i++ {
			if s[i] < 0x20 || s[i] > 0x7e {
				t.Errorf("%s contains non-ASCII byte 0x%02x in %q", label, s[i], s)
				return
			}
		}
	}

	ic := ASCIIIcons()
	for _, field := range []struct {
		name string
		val  string
	}{
		{"Border.Top", ic.Border.Top},
		{"Border.Bottom", ic.Border.Bottom},
		{"Border.Left", ic.Border.Left},
		{"Border.Right", ic.Border.Right},
		{"Border.TopLeft", ic.Border.TopLeft},
		{"Border.TopRight", ic.Border.TopRight},
		{"Border.BottomLeft", ic.Border.BottomLeft},
		{"Border.BottomRight", ic.Border.BottomRight},
		{"HeaderDiag", ic.HeaderDiag},
		{"HeaderRule", ic.HeaderRule},
		{"TitleRule", ic.TitleRule},
		{"SectionRule", ic.SectionRule},
		{"ScrollThumb", ic.ScrollThumb},
		{"ScrollTrack", ic.ScrollTrack},
		{"Sep", ic.Sep},
		{"Ellipsis", ic.Ellipsis},
		{"CompactEllip", ic.CompactEllip},
		{"SingleEllip", ic.SingleEllip},
		{"BarNormal", ic.BarNormal},
		{"BarCrit", ic.BarCrit},
		{"BarErr", ic.BarErr},
		{"Point", ic.Point},
		{"TrackTick", ic.TrackTick},
		{"TreeBranch", ic.TreeBranch},
		{"TreeLast", ic.TreeLast},
		{"TreeVert", ic.TreeVert},
		{"EmDash", ic.EmDash},
		{"PlusMinus", ic.PlusMinus},
		{"Half", ic.Half},
		{"ArrowUp", ic.ArrowUp},
		{"ArrowDown", ic.ArrowDown},
		{"ArrowLeft", ic.ArrowLeft},
		{"ArrowRight", ic.ArrowRight},
		{"Arrow", ic.Arrow},
		{"SparkEmpty", ic.SparkEmpty},
	} {
		if field.val == "" {
			t.Errorf("ASCIIIcons().%s is empty", field.name)
		}
		assertPureASCII("ASCIIIcons()."+field.name, field.val)
	}
	for i, lvl := range ic.SparkLevels {
		if lvl == "" || lipgloss.Width(lvl) != 1 {
			t.Errorf("ASCIIIcons().SparkLevels[%d] = %q, want 1-cell ASCII glyph", i, lvl)
		}
		assertPureASCII("ASCIIIcons().SparkLevels", lvl)
	}
	uni := UnicodeIcons()
	if uni.SparkEmpty == "" || lipgloss.Width(uni.SparkEmpty) != 1 {
		t.Errorf("UnicodeIcons().SparkEmpty = %q, want 1-cell glyph", uni.SparkEmpty)
	}
	for i, lvl := range uni.SparkLevels {
		if lvl == "" || lipgloss.Width(lvl) != 1 {
			t.Errorf("UnicodeIcons().SparkLevels[%d] = %q, want 1-cell glyph", i, lvl)
		}
	}

	// DisplayName becomes ASCII while canonical Name() and ByName() lookup stay unchanged.
	for _, tc := range []struct {
		id        string
		wantUni   string
		wantASCII string
	}{
		{"rose-pine", "Rosé Pine", "Rose Pine"},
		{"rose-pine-moon", "Rosé Pine Moon", "Rose Pine Moon"},
		{"rose-pine-dawn", "Rosé Pine Dawn", "Rose Pine Dawn"},
		{"tracepipe-conduit", "Tracepipe Conduit", "Tracepipe Conduit"},
	} {
		th, err := ByName(tc.id)
		if err != nil {
			t.Fatalf("ByName(%q): %v", tc.id, err)
		}
		if th.DisplayName() != tc.wantUni {
			t.Errorf("%s Unicode DisplayName = %q, want %q", tc.id, th.DisplayName(), tc.wantUni)
		}
		asc := th.WithASCII(true)
		if !asc.IsASCII() || asc.Name() != tc.id || asc.DisplayName() != tc.wantASCII {
			t.Errorf("%s ASCII = (isASCII=%v, name=%q, display=%q), want (true, %q, %q)",
				tc.id, asc.IsASCII(), asc.Name(), asc.DisplayName(), tc.id, tc.wantASCII)
		}
		assertPureASCII(tc.id+".DisplayName", asc.DisplayName())
	}

	// ASCII + color: emits ANSI colors and pure-ASCII '+'/'-'/'|' border.
	colASCII := Default(true).WithASCII(true)
	if colASCII.IsNoColor() || !colASCII.IsASCII() {
		t.Fatalf("colored ASCII theme flags = (noColor=%v, ascii=%v)", colASCII.IsNoColor(), colASCII.IsASCII())
	}
	colBox := colASCII.Dialog.Frame.Render("hi")
	if !strings.Contains(colBox, "\x1b") {
		t.Errorf("colored ASCII frame should emit ANSI colors: %q", colBox)
	}
	if !strings.Contains(colBox, "+") || !strings.Contains(colBox, "|") || strings.Contains(colBox, "╭") {
		t.Errorf("colored ASCII frame should use ASCII border: %q", colBox)
	}

	// ASCII + NO_COLOR: emits zero ANSI and pure-ASCII border.
	ncASCII := NoColor().WithASCII(true)
	if !ncASCII.IsNoColor() || !ncASCII.IsASCII() {
		t.Fatalf("NoColor ASCII theme flags = (noColor=%v, ascii=%v)", ncASCII.IsNoColor(), ncASCII.IsASCII())
	}
	ncBox := ncASCII.Dialog.Frame.Render("hi")
	if strings.Contains(ncBox, "\x1b") {
		t.Errorf("NoColor ASCII frame emitted ANSI: %q", ncBox)
	}
	if !strings.Contains(ncBox, "+") || !strings.Contains(ncBox, "|") || strings.Contains(ncBox, "╭") {
		t.Errorf("NoColor ASCII frame should use ASCII border: %q", ncBox)
	}

	// Icons.Truncate in ASCII mode respects width bounds and wide characters.
	if got := ic.Truncate("hello world", 8); got != "hello..." {
		t.Errorf("ASCII Truncate(hello world, 8) = %q, want %q", got, "hello...")
	}
	if got := ic.Truncate("hello", 3); got != "..." {
		t.Errorf("ASCII Truncate(hello, 3) = %q, want %q", got, "...")
	}
	if got := ic.Truncate("hello", 2); got != ".." {
		t.Errorf("ASCII Truncate(hello, 2) = %q, want %q", got, "..")
	}
	if got := ic.Truncate("hello", 1); got != "." {
		t.Errorf("ASCII Truncate(hello, 1) = %q, want %q", got, ".")
	}
	if got := ic.Truncate("日本語", 5); got != "日..." || lipgloss.Width(got) != 5 {
		t.Errorf("ASCII Truncate(CJK, 5) = %q (w=%d), want %q", got, lipgloss.Width(got), "日...")
	}
}

func TestResolveASCIIEnvPrecedence(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{
			name: "modern utf8 xterm defaults to unicode",
			env:  map[string]string{"TERM": "xterm-256color", "LANG": "en_US.UTF-8"},
			want: false,
		},
		{
			name: "empty env defaults to unicode",
			env:  map[string]string{},
			want: false,
		},
		{
			name: "TRACEPIPE_ASCII=1 overrides utf8 and xterm",
			env:  map[string]string{"TRACEPIPE_ASCII": "1", "TERM": "xterm-256color", "LANG": "en_US.UTF-8"},
			want: true,
		},
		{
			name: "TRACEPIPE_ASCII=0 overrides dumb TERM and C locale",
			env:  map[string]string{"TRACEPIPE_ASCII": "0", "TERM": "dumb", "LC_ALL": "C"},
			want: false,
		},
		{
			name: "TRACEPIPE_ASCII=false overrides vt100 and POSIX locale",
			env:  map[string]string{"TRACEPIPE_ASCII": "false", "TERM": "vt100", "LANG": "POSIX"},
			want: false,
		},
		{
			name: "TERM=dumb auto-detects ASCII",
			env:  map[string]string{"TERM": "dumb", "LANG": "en_US.UTF-8"},
			want: true,
		},
		{
			name: "TERM=vt100 auto-detects ASCII",
			env:  map[string]string{"TERM": "vt100", "LANG": "en_US.UTF-8"},
			want: true,
		},
		{
			name: "TERM=vt220 auto-detects ASCII",
			env:  map[string]string{"TERM": "vt220", "LANG": "en_US.UTF-8"},
			want: true,
		},
		{
			name: "TERM=ansi auto-detects ASCII",
			env:  map[string]string{"TERM": "ansi", "LANG": "en_US.UTF-8"},
			want: true,
		},
		{
			name: "LC_ALL=C overrides LANG=en_US.UTF-8",
			env:  map[string]string{"TERM": "xterm-256color", "LC_ALL": "C", "LANG": "en_US.UTF-8"},
			want: true,
		},
		{
			name: "LC_ALL=en_US.UTF-8 overrides LANG=C",
			env:  map[string]string{"TERM": "xterm-256color", "LC_ALL": "en_US.UTF-8", "LANG": "C"},
			want: false,
		},
		{
			name: "LC_CTYPE=POSIX overrides LANG=en_US.UTF-8",
			env:  map[string]string{"TERM": "xterm-256color", "LC_CTYPE": "POSIX", "LANG": "en_US.UTF-8"},
			want: true,
		},
		{
			name: "LANG=C.utf8 stays unicode",
			env:  map[string]string{"TERM": "xterm-256color", "LANG": "C.utf8"},
			want: false,
		},
		{
			name: "LANG=en_US.ISO-8859-1 auto-detects ASCII",
			env:  map[string]string{"TERM": "xterm-256color", "LANG": "en_US.ISO-8859-1"},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveASCIIEnv(func(k string) string { return tc.env[k] })
			if got != tc.want {
				t.Fatalf("ResolveASCIIEnv(%v) = %v, want %v", tc.env, got, tc.want)
			}
		})
	}
}

func TestTracePaletteContrastDeduplicatedAndDeterministic(t *testing.T) {
	sampleIDs := []string{
		"a94f1234567890abcdef1234567890c2",
		"b102deadbeef0001",
		"c309cafe441299ab",
		"d418feed552388cd",
		"tr-1",
		"tr-2",
		"tr-3",
		"req-alpha-99",
	}

	for _, name := range BuiltinNames() {
		th, err := ByName(name)
		if err != nil {
			t.Fatalf("ByName(%q): %v", name, err)
		}
		pal := th.TracePalette()
		if len(pal) < 2 {
			t.Fatalf("theme %q TracePalette() len = %d, want >= 2", name, len(pal))
		}
		seen := make(map[[4]uint32]int, len(pal))
		for i, c := range pal {
			r, g, b, a := c.RGBA()
			key := [4]uint32{r, g, b, a}
			if prev, dup := seen[key]; dup {
				t.Errorf("theme %q TracePalette() duplicate color at indices %d and %d", name, prev, i)
			}
			seen[key] = i
			ratio := contrastRatio(c, th.Palette.BgLessVisible)
			if ratio < traceBadgeMinContrast {
				t.Errorf("theme %q TracePalette()[%d] WCAG contrast on BgLessVisible = %.2f, want >= %.1f",
					name, i, ratio, traceBadgeMinContrast)
			}
		}

		// Deterministic color and cached Trace.BadgeStyle consistency.
		id := sampleIDs[0]
		c1 := th.TraceColor(id)
		c2 := th.TraceColor(id)
		if c1 == nil || c1 != c2 {
			t.Fatalf("theme %q TraceColor(%q) not deterministic: %v vs %v", name, id, c1, c2)
		}
		if empty := th.TraceColor(""); empty != nil {
			t.Errorf("theme %q TraceColor(empty) = %v, want nil", name, empty)
		}
		st := th.Trace.BadgeStyle(id)
		if st.GetForeground() != c1 {
			t.Errorf("theme %q Trace.BadgeStyle(%q) FG = %v, want %v", name, id, st.GetForeground(), c1)
		}
		if st.GetBackground() != th.Palette.BgLessVisible {
			t.Errorf("theme %q Trace.BadgeStyle(%q) BG = %v, want BgLessVisible %v",
				name, id, st.GetBackground(), th.Palette.BgLessVisible)
		}
		idSt := th.Trace.IDStyle(id)
		if idSt.GetForeground() != c1 {
			t.Errorf("theme %q Trace.IDStyle(%q) FG = %v, want %v", name, id, idSt.GetForeground(), c1)
		}
		if idSt.GetBackground() != th.Palette.BgLeastVisible {
			t.Errorf("theme %q Trace.IDStyle(%q) BG = %v, want BgLeastVisible %v",
				name, id, idSt.GetBackground(), th.Palette.BgLeastVisible)
		}

		// Sample IDs map to at least 2 distinct trace badge colors.
		distinct := make(map[[4]uint32]struct{})
		for _, sid := range sampleIDs {
			r, g, b, a := th.TraceColor(sid).RGBA()
			distinct[[4]uint32{r, g, b, a}] = struct{}{}
		}
		if len(distinct) < 2 {
			t.Errorf("theme %q sample IDs collapsed to %d color, want >= 2", name, len(distinct))
		}
	}

	nc := NoColor()
	if pal := nc.TracePalette(); pal != nil {
		t.Errorf("NoColor().TracePalette() = %v, want nil", pal)
	}
	if c := nc.TraceColor("a94f1234567890abcdef1234567890c2"); c != nil {
		t.Errorf("NoColor().TraceColor = %v, want nil", c)
	}
	if idx := TraceColorIndex("", 5); idx != -1 {
		t.Errorf("TraceColorIndex(empty, 5) = %d, want -1", idx)
	}
	if idx := TraceColorIndex("abc", 0); idx != -1 {
		t.Errorf("TraceColorIndex(abc, 0) = %d, want -1", idx)
	}
	if out := nc.Trace.BadgeStyle("abc").Render("#a94f…c2"); strings.Contains(out, "\x1b") || out != "#a94f…c2" {
		t.Errorf("NoColor Trace.BadgeStyle emitted %q, want plain #a94f…c2", out)
	}
	if out := nc.Trace.IDStyle("abc").Render("#abc"); strings.Contains(out, "\x1b") || out != "#abc" {
		t.Errorf("NoColor Trace.IDStyle emitted %q, want plain #abc", out)
	}
	if got := UnicodeIcons().Arrow; got != "→" {
		t.Errorf("UnicodeIcons().Arrow = %q, want →", got)
	}
	if got := ASCIIIcons().Arrow; got != "->" {
		t.Errorf("ASCIIIcons().Arrow = %q, want ->", got)
	}
}

func TestFormatTraceBadgeUnicodeASCIINarrowAndWide(t *testing.T) {
	uni := UnicodeIcons()
	asc := ASCIIIcons()
	const longID = "a94f1234567890abcdef1234567890c2"

	// Canonical short badges at 8 and 10 cells (consistent across views).
	for _, w := range []int{8, 10} {
		if got, ok := uni.FormatTraceBadge(longID, w); !ok || got != "#a94f…c2" {
			t.Errorf("Unicode FormatTraceBadge(long, %d) = (%q, %v), want (#a94f…c2, true)", w, got, ok)
		}
		if got, ok := asc.FormatTraceBadge(longID, w); !ok || got != "#a94..c2" {
			t.Errorf("ASCII FormatTraceBadge(long, %d) = (%q, %v), want (#a94..c2, true)", w, got, ok)
		}
	}

	// Short IDs fit intact without truncation.
	if got, ok := uni.FormatTraceBadge("tr-7", 8); !ok || got != "#tr-7" {
		t.Errorf("Unicode FormatTraceBadge(tr-7, 8) = (%q, %v), want (#tr-7, true)", got, ok)
	}
	if got, ok := uni.FormatTraceBadge("tr-7", 5); !ok || got != "#tr-7" {
		t.Errorf("Unicode FormatTraceBadge(tr-7, 5) = (%q, %v), want (#tr-7, true)", got, ok)
	}
	if got, ok := asc.FormatTraceBadge("tr-ctx-1", 10); !ok || got != "#tr-ctx-1" {
		t.Errorf("ASCII FormatTraceBadge(tr-ctx-1, 10) = (%q, %v), want (#tr-ctx-1, true)", got, ok)
	}

	// Narrow budgets (< ShortTraceBadgeWidth) degrade to plain grapheme-safe
	// truncation with isBadge == false (never a clipped badge).
	for _, w := range []int{7, 6, 5, 4, 2, 1} {
		gotU, okU := uni.FormatTraceBadge(longID, w)
		if okU {
			t.Errorf("Unicode FormatTraceBadge(long, %d) returned isBadge=true (%q), want false", w, gotU)
		}
		if lipgloss.Width(gotU) > w || gotU == "" {
			t.Errorf("Unicode FormatTraceBadge(long, %d) = %q (w=%d)", w, gotU, lipgloss.Width(gotU))
		}
		gotA, okA := asc.FormatTraceBadge(longID, w)
		if okA {
			t.Errorf("ASCII FormatTraceBadge(long, %d) returned isBadge=true (%q), want false", w, gotA)
		}
		if lipgloss.Width(gotA) > w || gotA == "" {
			t.Errorf("ASCII FormatTraceBadge(long, %d) = %q (w=%d)", w, gotA, lipgloss.Width(gotA))
		}
		for i := 0; i < len(gotA); i++ {
			if gotA[i] > 0x7e {
				t.Errorf("ASCII FormatTraceBadge(long, %d) non-ASCII byte 0x%02x in %q", w, gotA[i], gotA)
			}
		}
	}
	if got, ok := uni.FormatTraceBadge("tr-7", 4); ok || got != "#tr…" {
		t.Errorf("Unicode FormatTraceBadge(tr-7, 4) = (%q, %v), want (#tr…, false)", got, ok)
	}

	// Wide / multi-rune grapheme trace IDs degrade cleanly when truncated and fit when wide enough.
	wide := "👨‍👩‍👧‍👦🇺🇸👍🏽日本語"
	for w := 1; w <= 10; w++ {
		got, ok := uni.FormatTraceBadge(wide, w)
		if ok {
			t.Errorf("Unicode FormatTraceBadge(wide, %d) returned isBadge=true (%q), want false", w, got)
		}
		if lipgloss.Width(got) > w {
			t.Errorf("Unicode FormatTraceBadge(wide, %d) width %d > %d (%q)", w, lipgloss.Width(got), w, got)
		}
	}
	if got, ok := uni.FormatTraceBadge("日", 8); !ok || got != "#日" {
		t.Errorf("Unicode FormatTraceBadge(日, 8) = (%q, %v), want (#日, true)", got, ok)
	}

	// Empty or non-positive width.
	if got, ok := uni.FormatTraceBadge("", 8); ok || got != "" {
		t.Errorf("FormatTraceBadge(empty, 8) = (%q, %v), want ('', false)", got, ok)
	}
	if got, ok := uni.FormatTraceBadge(longID, 0); ok || got != "" {
		t.Errorf("FormatTraceBadge(long, 0) = (%q, %v), want ('', false)", got, ok)
	}
}

func hasBackgroundSGR(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '\x1b' || i+1 >= len(s) || s[i+1] != '[' {
			continue
		}
		j := i + 2
		for j < len(s) && s[j] != 'm' && !(s[j] >= 0x40 && s[j] <= 0x7e) {
			j++
		}
		if j >= len(s) || s[j] != 'm' {
			i = j
			continue
		}
		params := strings.Split(s[i+2:j], ";")
		for k := 0; k < len(params); k++ {
			p := params[k]
			switch p {
			case "40", "41", "42", "43", "44", "45", "46", "47", "48", "49",
				"100", "101", "102", "103", "104", "105", "106", "107":
				return true
			case "38":
				// Skip extended foreground parameters (38;5;N or 38;2;R;G;B) so
				// color channel values (e.g. 40, 48, 49) are not mistaken for SGR codes.
				if k+1 < len(params) {
					if params[k+1] == "5" {
						k += 2
					} else if params[k+1] == "2" {
						k += 4
					}
				}
			}
		}
		i = j
	}
	return false
}

func TestTransparentModeOmitsBackgroundSGRKeepsForegroundAndOrthogonalModes(t *testing.T) {
	solid := Default(true)
	if solid.IsTransparent() {
		t.Fatal("Default theme should not be transparent")
	}
	if !hasBackgroundSGR(solid.Chrome.BaseBG.Render(" ")) {
		t.Fatal("solid Chrome.BaseBG must emit a background SGR")
	}

	tr := solid.WithTransparent(true)
	if !tr.IsTransparent() || tr.IsNoColor() {
		t.Fatalf("flags = (transparent=%v, noColor=%v), want (true, false)", tr.IsTransparent(), tr.IsNoColor())
	}

	// Bg() returns empty style; On() preserves foreground without background.
	if out := tr.Bg(tr.Palette.BgBase).Render("x"); strings.Contains(out, "\x1b") {
		t.Errorf("transparent Bg() emitted ANSI: %q", out)
	}
	onOut := tr.On(tr.Palette.Primary, tr.Palette.BgBase).Bold(true).Render("hi")
	if !strings.Contains(onOut, "\x1b[") {
		t.Errorf("transparent On() must keep foreground/bold ANSI, got %q", onOut)
	}
	if hasBackgroundSGR(onOut) {
		t.Errorf("transparent On() leaked background SGR: %q", onOut)
	}

	// Surface/canvas/chrome/modal/border styles omit background SGRs while retaining foreground/border styling.
	surfaceChecks := []struct {
		name      string
		rendered  string
		wantColor bool
	}{
		{"Chrome.BaseBG", tr.Chrome.BaseBG.Render(" "), false},
		{"Chrome.Error", tr.Chrome.Error.Render("err"), true},
		{"Status.BarFill", tr.Status.BarFill.Render(" "), false},
		{"Status.Wordmark", tr.Status.Wordmark, true},
		{"Status.LevelChipError", tr.Status.LevelChipError.Render("ERR ONLY"), true},
		{"Trace.Bar", tr.Trace.Bar.Render("bar"), true},
		{"Trace.BadgeStyle", tr.Trace.BadgeStyle("tr-1").Render("#tr-1"), true},
		{"Trace.IDStyle", tr.Trace.IDStyle("tr-1").Render("#tr-1"), true},
		{"Search.Bar", tr.Search.Bar.Render("q"), true},
		{"Footer.Base", tr.Footer.Base.Render(" "), false},
		{"Dialog.Frame", tr.Dialog.Frame.Render("body"), true},
		{"Dialog.Surface", tr.Dialog.Surface.Render(" "), false},
		{"Dialog.NormalRow", tr.Dialog.NormalRow.Render("item"), true},
		{"RenderGradientRule", tr.RenderGradientRule(8, "╱", tr.Palette.Primary, tr.Palette.Secondary, tr.Palette.BgBase), true},
	}
	for _, tc := range surfaceChecks {
		if hasBackgroundSGR(tc.rendered) {
			t.Errorf("transparent %s leaked background SGR: %q", tc.name, tc.rendered)
		}
		if tc.wantColor && !strings.Contains(tc.rendered, "\x1b[") {
			t.Errorf("transparent %s lost foreground/bold styling: %q", tc.name, tc.rendered)
		}
	}

	// Selectors and status pills keep their exact solid highlight fill in transparent mode.
	for _, tc := range []struct {
		name     string
		rendered string
	}{
		{"Dialog.SelectedRow", tr.Dialog.SelectedRow.Render(" item ")},
		{"Dialog.SelectedRowMatch", tr.Dialog.SelectedRowMatch.Render("it")},
		{"Status.LivePill", tr.Status.LivePill.Render(" LIVE ")},
		{"Status.PausedPill", tr.Status.PausedPill.Render(" PAUSED ")},
		{"Status.PausedBadge", tr.Status.PausedBadge.Render(" +3 new ")},
		{"Trace.Badge", tr.Trace.Badge.Render(" TRACE ")},
		{"Trace.SlowBadge", tr.Trace.SlowBadge.Render(" SLOW ")},
		{"Search.ModeRegex", tr.Search.ModeRegex.Render("[REGEX]")},
	} {
		if !hasBackgroundSGR(tc.rendered) {
			t.Errorf("transparent %s must keep its highlight/pill fill: %q", tc.name, tc.rendered)
		}
	}

	// ASCII + Transparent preserves both flags.
	ascTr := tr.WithASCII(true)
	if !ascTr.IsASCII() || !ascTr.IsTransparent() {
		t.Fatalf("WithASCII dropped Transparent: ascii=%v transparent=%v", ascTr.IsASCII(), ascTr.IsTransparent())
	}
	if box := ascTr.Dialog.Frame.Render("ok"); hasBackgroundSGR(box) || !strings.Contains(box, "+--") {
		t.Errorf("ASCII+transparent frame invalid: %q", box)
	}

	// NO_COLOR + Transparent emits zero ANSI and preserves Transparent flag.
	ncTr := NoColor().WithTransparent(true)
	if !ncTr.IsNoColor() || !ncTr.IsTransparent() {
		t.Fatalf("NoColor.WithTransparent flags = (%v, %v)", ncTr.IsNoColor(), ncTr.IsTransparent())
	}
	if out := ncTr.Dialog.Frame.Render(ncTr.Status.LivePill.Render("[LIVE]")); strings.Contains(out, "\x1b") {
		t.Errorf("NoColor+transparent emitted ANSI: %q", out)
	}
}
