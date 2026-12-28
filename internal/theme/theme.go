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
	"sync"

	"charm.land/lipgloss/v2"
)

const (
	// ShortTraceBadgeWidth is the canonical cell width of a middle-truncated
	// short trace ID badge such as "#a94f…c2" (Unicode) or "#a94..c2" (ASCII).
	ShortTraceBadgeWidth = 8

	// MaxCompactTraceBadgeWidth is the maximum cell width for an unshortened
	// inline trace badge (matching the wide table TRACE column) before views
	// switch to the short badge + plain full ID format.
	MaxCompactTraceBadgeWidth = 10

	// traceBadgeMinContrast is the minimum WCAG 2 contrast ratio required for
	// trace badge foreground roles against Palette.BgLessVisible.
	traceBadgeMinContrast = 3.0
)

// Icons holds the UI glyphs and dialog border used across chrome, tables,
// waterfalls, inspectors, and overlays. UnicodeIcons is the default;
// ASCIIIcons provides pure 7-bit printable ASCII fallbacks.
type Icons struct {
	Border        lipgloss.Border
	HeaderDiag    string
	HeaderRule    string
	TitleRule     string
	SectionRule   string
	ScrollThumb   string
	ScrollTrack   string
	Sep           string
	Ellipsis      string
	CompactEllip  string
	SingleEllip   string
	BarNormal     string
	BarCrit       string
	BarErr        string
	Point         string
	TrackTick     string
	TreeBranch    string
	TreeLast      string
	TreeVert      string
	EmDash        string
	PlusMinus     string
	Half          string
	ArrowUp       string
	ArrowDown     string
	ArrowLeft     string
	ArrowRight    string
	Arrow         string
	SparkEmpty    string
	SparkLevels   [8]string
	HeatmapEmpty  string
	HeatmapLevels [4]string
	HeatmapCursor string
}

// UnicodeIcons returns the default Unicode glyph set and rounded dialog border.
func UnicodeIcons() Icons {
	return Icons{
		Border:        lipgloss.RoundedBorder(),
		HeaderDiag:    "╱",
		HeaderRule:    "─",
		TitleRule:     "╱",
		SectionRule:   "─",
		ScrollThumb:   "┃",
		ScrollTrack:   "│",
		Sep:           " • ",
		Ellipsis:      "…",
		CompactEllip:  "…",
		SingleEllip:   "…",
		BarNormal:     "━",
		BarCrit:       "█",
		BarErr:        "▓",
		Point:         "◆",
		TrackTick:     "·",
		TreeBranch:    "├─ ",
		TreeLast:      "└─ ",
		TreeVert:      "│  ",
		EmDash:        "—",
		PlusMinus:     "±",
		Half:          "½",
		ArrowUp:       "↑",
		ArrowDown:     "↓",
		ArrowLeft:     "←",
		ArrowRight:    "→",
		Arrow:         "→",
		SparkEmpty:    "·",
		SparkLevels:   [8]string{"▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"},
		HeatmapEmpty:  "·",
		HeatmapLevels: [4]string{"░", "▒", "▓", "█"},
		HeatmapCursor: "▼",
	}
}

// ASCIIIcons returns the pure 7-bit ASCII glyph set and ASCII dialog border.
func ASCIIIcons() Icons {
	return Icons{
		Border:        lipgloss.ASCIIBorder(),
		HeaderDiag:    "/",
		HeaderRule:    "-",
		TitleRule:     "/",
		SectionRule:   "-",
		ScrollThumb:   "#",
		ScrollTrack:   "|",
		Sep:           " | ",
		Ellipsis:      "...",
		CompactEllip:  "..",
		SingleEllip:   ".",
		BarNormal:     "=",
		BarCrit:       "#",
		BarErr:        "!",
		Point:         "*",
		TrackTick:     ".",
		TreeBranch:    "|- ",
		TreeLast:      "`- ",
		TreeVert:      "|  ",
		EmDash:        "-",
		PlusMinus:     "+/-",
		Half:          "1/2",
		ArrowUp:       "up",
		ArrowDown:     "dn",
		ArrowLeft:     "left",
		ArrowRight:    "right",
		Arrow:         "->",
		SparkEmpty:    ".",
		SparkLevels:   [8]string{"_", "-", "~", "=", "+", "*", "#", "@"},
		HeatmapEmpty:  "-",
		HeatmapLevels: [4]string{".", ":", "+", "#"},
		HeatmapCursor: "v",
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

// FormatTraceBadge formats a sanitized single-line correlation ID into a
// trace badge fitting within maxW terminal cells, reporting whether the result
// is a complete badge (isBadge == true) or degraded plain grapheme-safe
// truncation (isBadge == false).
//
// Complete badges are either:
//   - the full "#<id>" when it fits within maxW, or
//   - a middle-truncated short badge of ShortTraceBadgeWidth cells such as
//     "#a94f…c2" (Unicode) or "#a94..c2" (ASCII) when maxW >= ShortTraceBadgeWidth
//     and cleanID is ASCII with length >= 6.
//
// When maxW is too small for a complete badge (or a non-ASCII ID must be
// truncated), FormatTraceBadge degrades to plain grapheme-safe truncation
// with isBadge == false so callers never paint a clipped badge.
func (ic Icons) FormatTraceBadge(cleanID string, maxW int) (text string, isBadge bool) {
	if cleanID == "" || maxW <= 0 {
		return "", false
	}
	prefixed := "#" + cleanID
	if lipgloss.Width(prefixed) <= maxW {
		return prefixed, true
	}
	if maxW >= ShortTraceBadgeWidth && isASCIIString(cleanID) && len(cleanID) >= 6 {
		ellip := ic.CompactEllip
		ew := lipgloss.Width(ellip)
		if ew <= 0 {
			ellip = "."
			ew = 1
		}
		budget := ShortTraceBadgeWidth - 3 - ew // '#' (1) + ellip (ew) + tail (2)
		if budget >= 1 && budget < len(cleanID)-2 {
			tail := cleanID[len(cleanID)-2:]
			return "#" + cleanID[:budget] + ellip + tail, true
		}
	}
	return ic.Truncate(prefixed, maxW), false
}

// FormatTraceID formats a sanitized single-line correlation ID to fit within
// maxW terminal cells using FormatTraceBadge.
func (ic Icons) FormatTraceID(cleanID string, maxW int) string {
	text, _ := ic.FormatTraceBadge(cleanID, maxW)
	return text
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// Theme bundles a resolved Palette with pre-built, cached style groups and
// icon definitions. Models hold a Theme value and rebuild it only when the
// active theme, ASCII mode, transparent mode, or terminal background
// changes—never inside View().
type Theme struct {
	Palette     Palette
	ASCII       bool
	Transparent bool
	Icons       Icons

	Chrome *ChromeStyles
	Status *StatusStyles
	Trace  *TraceStyles
	Search *SearchStyles
	Footer *FooterStyles
	Dialog *DialogStyles
}

var builtinThemeCache sync.Map // map[string]Theme

func cachedBuiltinTheme(name string) (Theme, bool) {
	if name == "no-color" || name == "nocolor" {
		if v, ok := builtinThemeCache.Load("no-color"); ok {
			return v.(Theme), true
		}
		th := Build(noColorPalette())
		actual, _ := builtinThemeCache.LoadOrStore("no-color", th)
		return actual.(Theme), true
	}
	fn, ok := builtinPalettes[name]
	if !ok {
		return Theme{}, false
	}
	if v, ok := builtinThemeCache.Load(name); ok {
		return v.(Theme), true
	}
	th := Build(fn())
	actual, _ := builtinThemeCache.LoadOrStore(name, th)
	return actual.(Theme), true
}

// Default returns TracePipe's default theme for dark (tracepipe-conduit) or
// light (rose-pine-dawn) terminal backgrounds.
func Default(isDark bool) Theme {
	if isDark {
		th, _ := cachedBuiltinTheme("tracepipe-conduit")
		return th
	}
	th, _ := cachedBuiltinTheme("rose-pine-dawn")
	return th
}

// NoColor returns a Theme that emits no ANSI color or attribute sequences.
func NoColor() Theme {
	th, _ := cachedBuiltinTheme("no-color")
	return th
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

// ByName resolves a built-in or registered custom theme by name
// (case-insensitive). Built-in themes always take precedence over custom
// themes. It also accepts "no-color" / "nocolor". An empty name returns
// tracepipe-conduit.
func ByName(name string) (Theme, error) {
	key := normalizeName(name)
	if key == "" {
		return Default(true), nil
	}
	if th, ok := cachedBuiltinTheme(key); ok {
		return th, nil
	}
	if pal, ok := lookupRegisteredCustom(key); ok {
		return Build(pal), nil
	}
	return Theme{}, fmt.Errorf("unknown theme %q; available themes: %s", name, strings.Join(BuiltinNames(), ", "))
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

// IsCustom reports whether the theme was loaded from or created as a user
// custom theme rather than one of TracePipe's 8 built-in palettes.
func (t Theme) IsCustom() bool {
	return t.Palette.Custom
}

// IsASCII reports whether pure-ASCII icon and border fallback is active.
func (t Theme) IsASCII() bool {
	return t.ASCII
}

// IsTransparent reports whether background color SGR emission is disabled so
// the host terminal's background shows through.
func (t Theme) IsTransparent() bool {
	return t.Transparent
}

// Bg returns a Lip Gloss style with background c when color and solid
// background mode are active, or an empty style when NoColor, Transparent, or
// c == nil.
func (t Theme) Bg(c color.Color) lipgloss.Style {
	if t.Palette.NoColor || t.Transparent || c == nil {
		return lipgloss.NewStyle()
	}
	return lipgloss.NewStyle().Background(c)
}

// On returns a Lip Gloss style with foreground fg and background bg. When
// NoColor is active it returns an empty style; when Transparent is active it
// keeps fg and omits Background(bg).
func (t Theme) On(fg, bg color.Color) lipgloss.Style {
	if t.Palette.NoColor {
		return lipgloss.NewStyle()
	}
	st := lipgloss.NewStyle()
	if fg != nil {
		st = st.Foreground(fg)
	}
	if !t.Transparent && bg != nil {
		st = st.Background(bg)
	}
	return st
}

// WithASCII returns a copy of t configured for Unicode (ascii == false) or
// pure-ASCII (ascii == true) icons and dialog borders. ASCII mode is
// orthogonal to color/NoColor and Transparent mode.
func (t Theme) WithASCII(ascii bool) Theme {
	if t.ASCII == ascii && t.Dialog != nil {
		return t
	}
	t.ASCII = ascii
	if ascii {
		t.Icons = ASCIIIcons()
	} else {
		t.Icons = UnicodeIcons()
	}
	if t.Dialog != nil {
		d := *t.Dialog
		d.Frame = d.Frame.Border(t.Icons.Border)
		t.Dialog = &d
	}
	return t
}

// WithTransparent returns a copy of t with background color fills disabled
// (transparent == true) or enabled (transparent == false), rebuilding cached
// styles while preserving ASCII and NoColor modes.
func (t Theme) WithTransparent(transparent bool) Theme {
	if t.Transparent == transparent {
		return t
	}
	return buildTheme(t.Palette, t.ASCII, transparent)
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

// TracePalette returns the theme's deterministic, deduplicated slice of
// non-error role colors that meet WCAG >= 3:1 contrast against BgLessVisible
// for trace ID badges. Returns nil when NoColor is active.
func (t Theme) TracePalette() []color.Color {
	if t.Palette.NoColor {
		return nil
	}
	p := t.Palette
	candidates := []color.Color{
		p.Accent,
		p.Info,
		p.Keyword,
		p.Secondary,
		p.Success,
		p.WarningSubtle,
		p.Warning,
		p.Primary,
	}
	dedup := make([]color.Color, 0, len(candidates))
	for _, c := range candidates {
		if c == nil || containsColor(dedup, c) {
			continue
		}
		dedup = append(dedup, c)
	}
	if p.BgLessVisible == nil {
		return dedup
	}
	passing := make([]color.Color, 0, len(dedup))
	for _, c := range dedup {
		if contrastRatio(c, p.BgLessVisible) >= traceBadgeMinContrast {
			passing = append(passing, c)
		}
	}
	if len(passing) >= 2 {
		return passing
	}
	return dedup
}

// TraceColor returns a deterministic role color for trace ID id using FNV-1a
// over TracePalette(). Returns nil for empty IDs or NoColor.
func (t Theme) TraceColor(id string) color.Color {
	if id == "" || t.Palette.NoColor {
		return nil
	}
	pal := t.TracePalette()
	if len(pal) == 0 {
		return nil
	}
	return pal[TraceColorIndex(id, len(pal))]
}

// TraceColorIndex maps a correlation ID deterministically onto [0, count)
// using FNV-1a. Returns -1 when id is empty or count <= 0.
func TraceColorIndex(id string, count int) int {
	if id == "" || count <= 0 {
		return -1
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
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
		if !t.Transparent && bg != nil {
			st = st.Background(bg)
		}
		return st.Render(glyph)
	}
	stops := lipgloss.Blend1D(count, from, to)
	base := t.Bg(bg)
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
		if !t.Transparent && bg != nil {
			st = st.Background(bg)
		}
		return st.Render(text)
	}
	stops := lipgloss.Blend1D(len(runes), from, to)
	base := t.Bg(bg).Bold(true)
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
