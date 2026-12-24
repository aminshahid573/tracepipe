// Package theme provides TracePipe's role-based color palettes and pre-built
// Lip Gloss v2 style groups.
package theme

import (
	"fmt"
	"hash/fnv"
	"image/color"
	"math"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
)

// Icons holds the UI glyphs and dialog border used across chrome, tables,
// waterfalls, inspectors, and overlays. UnicodeIcons is the default;
// ASCIIIcons provides pure 7-bit printable ASCII fallbacks.
type Icons struct {
	Border       lipgloss.Border
	HeaderDiag   string
	HeaderRule   string
	TitleRule    string
	SectionRule  string
	ScrollThumb  string
	ScrollTrack  string
	Sep          string
	Ellipsis     string
	CompactEllip string
	SingleEllip  string
	BarNormal    string
	BarCrit      string
	BarErr       string
	Point        string
	TrackTick    string
	TreeBranch   string
	TreeLast     string
	TreeVert     string
	EmDash       string
	PlusMinus    string
	Half         string
	ArrowUp      string
	ArrowDown    string
	ArrowLeft    string
	ArrowRight   string
}

// UnicodeIcons returns the default Unicode glyph set and rounded dialog border.
func UnicodeIcons() Icons {
	return Icons{
		Border:       lipgloss.RoundedBorder(),
		HeaderDiag:   "╱",
		HeaderRule:   "─",
		TitleRule:    "╱",
		SectionRule:  "─",
		ScrollThumb:  "┃",
		ScrollTrack:  "│",
		Sep:          " • ",
		Ellipsis:     "…",
		CompactEllip: "…",
		SingleEllip:  "…",
		BarNormal:    "━",
		BarCrit:      "█",
		BarErr:       "▓",
		Point:        "◆",
		TrackTick:    "·",
		TreeBranch:   "├─ ",
		TreeLast:     "└─ ",
		TreeVert:     "│  ",
		EmDash:       "—",
		PlusMinus:    "±",
		Half:         "½",
		ArrowUp:      "↑",
		ArrowDown:    "↓",
		ArrowLeft:    "←",
		ArrowRight:   "→",
	}
}

// ASCIIIcons returns the pure 7-bit ASCII glyph set and ASCII dialog border.
func ASCIIIcons() Icons {
	return Icons{
		Border:       lipgloss.ASCIIBorder(),
		HeaderDiag:   "/",
		HeaderRule:   "-",
		TitleRule:    "/",
		SectionRule:  "-",
		ScrollThumb:  "#",
		ScrollTrack:  "|",
		Sep:          " | ",
		Ellipsis:     "...",
		CompactEllip: "..",
		SingleEllip:  ".",
		BarNormal:    "=",
		BarCrit:      "#",
		BarErr:       "!",
		Point:        "*",
		TrackTick:    ".",
		TreeBranch:   "|- ",
		TreeLast:     "`- ",
		TreeVert:     "|  ",
		EmDash:       "-",
		PlusMinus:    "+/-",
		Half:         "1/2",
		ArrowUp:      "up",
		ArrowDown:    "dn",
		ArrowLeft:    "left",
		ArrowRight:   "right",
	}
}

// Truncate truncates sanitized single-line text s to at most maxW terminal
// cells at grapheme-cluster boundaries, appending the active ellipsis when
// truncated.
func (ic Icons) Truncate(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxW {
		return s
	}
	ellip := ic.Ellipsis
	ew := lipgloss.Width(ellip)
	if ew <= 0 {
		ellip = "."
		ew = 1
	}
	if maxW <= ew {
		if maxW == 1 {
			if ic.SingleEllip != "" {
				return ic.SingleEllip
			}
			return "."
		}
		if maxW == 2 && ic.CompactEllip != "" && lipgloss.Width(ic.CompactEllip) <= 2 {
			return ic.CompactEllip
		}
		return lipgloss.NewStyle().MaxWidth(maxW).TabWidth(1).Render(ellip)
	}
	prefix := lipgloss.NewStyle().MaxWidth(maxW - ew).TabWidth(1).Render(s)
	return prefix + ellip
}

// Theme bundles a resolved Palette with pre-built, cached style groups and
// icon definitions. Models hold a Theme value and rebuild it only when the
// active theme, ASCII mode, or terminal background changes—never inside View().
type Theme struct {
	Palette Palette
	ASCII   bool
	Icons   Icons

	Chrome ChromeStyles
	Status StatusStyles
	Trace  TraceStyles
	Search SearchStyles
	Footer FooterStyles
	Dialog DialogStyles
}

// Default returns TracePipe's default theme for dark (tracepipe-conduit) or
// light (rose-pine-dawn) terminal backgrounds.
func Default(isDark bool) Theme {
	if isDark {
		return Build(tracepipeConduitPalette())
	}
	return Build(rosePineDawnPalette())
}

// NoColor returns a Theme that emits no ANSI color or attribute sequences.
func NoColor() Theme {
	return Build(noColorPalette())
}

// EnvNoColor reports whether the standard NO_COLOR environment variable is set
// to a non-empty value.
func EnvNoColor() bool {
	return os.Getenv("NO_COLOR") != ""
}

// EnvASCII reports whether ASCII icon fallback should be enabled based on the
// process environment. Precedence:
//  1. TRACEPIPE_ASCII (1/true/yes/on enables; 0/false/no/off disables)
//  2. Basic TERM values (dumb, vt100, vt102, vt220, ansi, cons25)
//  3. Non-UTF-8 locale in LC_ALL, LC_CTYPE, or LANG (first non-empty wins)
func EnvASCII() bool {
	return ResolveASCIIEnv(os.Getenv)
}

// ResolveASCIIEnv evaluates ASCII icon fallback using getenv so callers and
// tests can inspect environment precedence deterministically.
func ResolveASCIIEnv(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	if raw := strings.TrimSpace(getenv("TRACEPIPE_ASCII")); raw != "" {
		switch strings.ToLower(raw) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}

	switch strings.ToLower(strings.TrimSpace(getenv("TERM"))) {
	case "dumb", "vt100", "vt102", "vt220", "ansi", "cons25":
		return true
	}

	locale := ""
	for _, key := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			locale = v
			break
		}
	}
	if locale != "" {
		lower := strings.ToLower(locale)
		if !strings.Contains(lower, "utf-8") && !strings.Contains(lower, "utf8") {
			return true
		}
	}
	return false
}

// ByName resolves a built-in theme by name (case-insensitive). It also accepts
// "no-color" / "nocolor". An empty name returns tracepipe-conduit.
func ByName(name string) (Theme, error) {
	key := normalizeName(name)
	if key == "" {
		return Build(tracepipeConduitPalette()), nil
	}
	if key == "no-color" || key == "nocolor" {
		return NoColor(), nil
	}
	fn, ok := builtinPalettes[key]
	if !ok {
		return Theme{}, fmt.Errorf("unknown theme %q; available themes: %s", name, strings.Join(BuiltinNames(), ", "))
	}
	return Build(fn()), nil
}

// Name returns the theme's canonical identifier.
func (t Theme) Name() string {
	return t.Palette.Name
}

// DisplayName returns the theme's human-readable label. In ASCII mode,
// non-ASCII accents are transliterated while canonical Name() remains unchanged.
func (t Theme) DisplayName() string {
	name := t.Palette.DisplayName
	if name == "" {
		name = t.Palette.Name
	}
	if t.ASCII {
		return toASCIIDisplayName(name)
	}
	return name
}

func toASCIIDisplayName(s string) string {
	return strings.NewReplacer(
		"é", "e",
		"É", "E",
	).Replace(s)
}

// IsDark reports whether the theme targets a dark terminal background.
func (t Theme) IsDark() bool {
	return t.Palette.IsDark
}

// IsNoColor reports whether ANSI color and attribute emission is disabled.
func (t Theme) IsNoColor() bool {
	return t.Palette.NoColor
}

// IsASCII reports whether pure-ASCII icon and border fallback is active.
func (t Theme) IsASCII() bool {
	return t.ASCII
}

// WithASCII returns a copy of t configured for Unicode (ascii == false) or
// pure-ASCII (ascii == true) icons and dialog borders. ASCII mode is
// orthogonal to color/NoColor mode.
func (t Theme) WithASCII(ascii bool) Theme {
	t.ASCII = ascii
	if ascii {
		t.Icons = ASCIIIcons()
	} else {
		t.Icons = UnicodeIcons()
	}
	t.Dialog.Frame = t.Dialog.Frame.Border(t.Icons.Border)
	return t
}

// ServicePalette returns the theme's deterministic, deduplicated slice of
// role colors used to distinguish services across table, waterfall, and
// inspector views. Returns nil when NoColor is active.
func (t Theme) ServicePalette() []color.Color {
	if t.Palette.NoColor {
		return nil
	}
	p := t.Palette
	candidates := []color.Color{
		p.Primary,
		p.Accent,
		p.Secondary,
		p.Keyword,
		p.Info,
		p.Success,
		p.Warning,
	}
	out := make([]color.Color, 0, len(candidates))
	for _, c := range candidates {
		if c == nil || containsColor(out, c) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// ServiceColor returns a deterministic role color for service name using
// FNV-1a over ServicePalette(). Returns nil for empty names or NoColor.
func (t Theme) ServiceColor(name string) color.Color {
	if name == "" || t.Palette.NoColor {
		return nil
	}
	pal := t.ServicePalette()
	if len(pal) == 0 {
		return nil
	}
	return pal[ServiceColorIndex(name, len(pal))]
}

// ServiceColorIndex maps a service name deterministically onto [0, count)
// using FNV-1a. Returns -1 when name is empty or count <= 0.
func ServiceColorIndex(name string, count int) int {
	if name == "" || count <= 0 {
		return -1
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return int(h.Sum32()) % count
}

func containsColor(list []color.Color, target color.Color) bool {
	tr, tg, tb, ta := target.RGBA()
	for _, c := range list {
		r, g, b, a := c.RGBA()
		if r == tr && g == tg && b == tb && a == ta {
			return true
		}
	}
	return false
}

// RenderGradientRule renders count copies of glyph across a smooth horizontal
// foreground blend from from to to, sitting on bg. When NoColor is active, it
// returns plain repeated glyphs with zero ANSI sequences.
func (t Theme) RenderGradientRule(count int, glyph string, from, to, bg color.Color) string {
	if count <= 0 || glyph == "" {
		return ""
	}
	if t.Palette.NoColor {
		return strings.Repeat(glyph, count)
	}
	if count == 1 {
		st := lipgloss.NewStyle()
		if from != nil {
			st = st.Foreground(from)
		}
		if bg != nil {
			st = st.Background(bg)
		}
		return st.Render(glyph)
	}
	stops := lipgloss.Blend1D(count, from, to)
	base := lipgloss.NewStyle()
	if bg != nil {
		base = base.Background(bg)
	}
	var b strings.Builder
	b.Grow(count * (len(glyph) + 24))
	for _, c := range stops {
		b.WriteString(base.Foreground(c).Render(glyph))
	}
	return b.String()
}

// RenderBoldGradientText renders text in bold with a smooth horizontal
// foreground blend from from to to on bg. When NoColor is active, it returns
// plain text with zero ANSI sequences.
func (t Theme) RenderBoldGradientText(text string, from, to, bg color.Color) string {
	if text == "" || t.Palette.NoColor {
		return text
	}
	runes := []rune(text)
	if len(runes) == 1 {
		st := lipgloss.NewStyle().Bold(true)
		if from != nil {
			st = st.Foreground(from)
		}
		if bg != nil {
			st = st.Background(bg)
		}
		return st.Render(text)
	}
	stops := lipgloss.Blend1D(len(runes), from, to)
	base := lipgloss.NewStyle().Bold(true)
	if bg != nil {
		base = base.Background(bg)
	}
	var b strings.Builder
	b.Grow(len(runes) * 28)
	for i, r := range runes {
		b.WriteString(base.Foreground(stops[i]).Render(string(r)))
	}
	return b.String()
}

// ContrastInk picks whichever of inkA or inkB achieves higher WCAG 2 contrast
// against fill. Returns nil when fill is nil.
func ContrastInk(fill, inkA, inkB color.Color) color.Color {
	if fill == nil {
		return nil
	}
	if inkA == nil {
		return inkB
	}
	if inkB == nil {
		return inkA
	}
	if contrastRatio(inkA, fill) >= contrastRatio(inkB, fill) {
		return inkA
	}
	return inkB
}

func contrastRatio(a, b color.Color) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	hi, lo := la, lb
	if lo > hi {
		hi, lo = lo, hi
	}
	return (hi + 0.05) / (lo + 0.05)
}

func relativeLuminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	lin := func(v uint32) float64 {
		s := float64(v) / 0xffff
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}
