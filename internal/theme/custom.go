package theme

import (
	"bytes"
	"errors"
	"fmt"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
)

const (
	maxCustomThemeBytes   = 1 << 20 // 1 MiB safety cap for reading custom theme TOML
	maxCustomThemeNameLen = 64

	// CustomThemeNameHint explains the allowed slug format for custom theme names.
	CustomThemeNameHint = "use lowercase letters, numbers, hyphens, and underscores"
)

// RoleGroup identifies a visual group of palette roles shown in the theme editor.
type RoleGroup string

const (
	RoleGroupBrand       RoleGroup = "Brand"
	RoleGroupForegrounds RoleGroup = "Foregrounds"
	RoleGroupBackgrounds RoleGroup = "Backgrounds"
	RoleGroupSemantic    RoleGroup = "Semantic"
)

// RoleSpec describes one editable color role on Palette, serving as the single
// source of truth for TOML parsing, TOML formatting, and the theme editor.
type RoleSpec struct {
	Key   string
	Label string
	Group RoleGroup
	Get   func(Palette) color.Color
	Set   func(*Palette, color.Color)
}

var roleSpecs = []RoleSpec{
	// Brand
	{
		Key:   "primary",
		Label: "primary",
		Group: RoleGroupBrand,
		Get:   func(p Palette) color.Color { return p.Primary },
		Set:   func(p *Palette, c color.Color) { p.Primary = c },
	},
	{
		Key:   "secondary",
		Label: "secondary",
		Group: RoleGroupBrand,
		Get:   func(p Palette) color.Color { return p.Secondary },
		Set:   func(p *Palette, c color.Color) { p.Secondary = c },
	},
	{
		Key:   "accent",
		Label: "accent",
		Group: RoleGroupBrand,
		Get:   func(p Palette) color.Color { return p.Accent },
		Set:   func(p *Palette, c color.Color) { p.Accent = c },
	},
	{
		Key:   "keyword",
		Label: "keyword",
		Group: RoleGroupBrand,
		Get:   func(p Palette) color.Color { return p.Keyword },
		Set:   func(p *Palette, c color.Color) { p.Keyword = c },
	},

	// Foregrounds
	{
		Key:   "fg_base",
		Label: "fg_base",
		Group: RoleGroupForegrounds,
		Get:   func(p Palette) color.Color { return p.FgBase },
		Set:   func(p *Palette, c color.Color) { p.FgBase = c },
	},
	{
		Key:   "fg_subtle",
		Label: "fg_subtle",
		Group: RoleGroupForegrounds,
		Get:   func(p Palette) color.Color { return p.FgSubtle },
		Set:   func(p *Palette, c color.Color) { p.FgSubtle = c },
	},
	{
		Key:   "fg_more_subtle",
		Label: "fg_more_subtle",
		Group: RoleGroupForegrounds,
		Get:   func(p Palette) color.Color { return p.FgMoreSubtle },
		Set:   func(p *Palette, c color.Color) { p.FgMoreSubtle = c },
	},
	{
		Key:   "fg_most_subtle",
		Label: "fg_most_subtle",
		Group: RoleGroupForegrounds,
		Get:   func(p Palette) color.Color { return p.FgMostSubtle },
		Set:   func(p *Palette, c color.Color) { p.FgMostSubtle = c },
	},
	{
		Key:   "on_primary",
		Label: "on_primary",
		Group: RoleGroupForegrounds,
		Get:   func(p Palette) color.Color { return p.OnPrimary },
		Set:   func(p *Palette, c color.Color) { p.OnPrimary = c },
	},

	// Backgrounds
	{
		Key:   "bg_base",
		Label: "bg_base",
		Group: RoleGroupBackgrounds,
		Get:   func(p Palette) color.Color { return p.BgBase },
		Set:   func(p *Palette, c color.Color) { p.BgBase = c },
	},
	{
		Key:   "bg_least_visible",
		Label: "bg_least_visible",
		Group: RoleGroupBackgrounds,
		Get:   func(p Palette) color.Color { return p.BgLeastVisible },
		Set:   func(p *Palette, c color.Color) { p.BgLeastVisible = c },
	},
	{
		Key:   "bg_less_visible",
		Label: "bg_less_visible",
		Group: RoleGroupBackgrounds,
		Get:   func(p Palette) color.Color { return p.BgLessVisible },
		Set:   func(p *Palette, c color.Color) { p.BgLessVisible = c },
	},
	{
		Key:   "bg_most_visible",
		Label: "bg_most_visible",
		Group: RoleGroupBackgrounds,
		Get:   func(p Palette) color.Color { return p.BgMostVisible },
		Set:   func(p *Palette, c color.Color) { p.BgMostVisible = c },
	},
	{
		Key:   "separator",
		Label: "separator",
		Group: RoleGroupBackgrounds,
		Get:   func(p Palette) color.Color { return p.Separator },
		Set:   func(p *Palette, c color.Color) { p.Separator = c },
	},

	// Semantic
	{
		Key:   "destructive",
		Label: "destructive",
		Group: RoleGroupSemantic,
		Get:   func(p Palette) color.Color { return p.Destructive },
		Set:   func(p *Palette, c color.Color) { p.Destructive = c },
	},
	{
		Key:   "error",
		Label: "error",
		Group: RoleGroupSemantic,
		Get:   func(p Palette) color.Color { return p.Error },
		Set:   func(p *Palette, c color.Color) { p.Error = c },
	},
	{
		Key:   "warning",
		Label: "warning",
		Group: RoleGroupSemantic,
		Get:   func(p Palette) color.Color { return p.Warning },
		Set:   func(p *Palette, c color.Color) { p.Warning = c },
	},
	{
		Key:   "warning_subtle",
		Label: "warning_subtle",
		Group: RoleGroupSemantic,
		Get:   func(p Palette) color.Color { return p.WarningSubtle },
		Set:   func(p *Palette, c color.Color) { p.WarningSubtle = c },
	},
	{
		Key:   "info",
		Label: "info",
		Group: RoleGroupSemantic,
		Get:   func(p Palette) color.Color { return p.Info },
		Set:   func(p *Palette, c color.Color) { p.Info = c },
	},
	{
		Key:   "success",
		Label: "success",
		Group: RoleGroupSemantic,
		Get:   func(p Palette) color.Color { return p.Success },
		Set:   func(p *Palette, c color.Color) { p.Success = c },
	},
}

var roleSpecByKey = func() map[string]RoleSpec {
	m := make(map[string]RoleSpec, len(roleSpecs))
	for _, spec := range roleSpecs {
		m[spec.Key] = spec
	}
	return m
}()

// RoleSpecs returns a copy of all 20 editable Palette role definitions grouped
// into Brand, Foregrounds, Backgrounds, and Semantic.
func RoleSpecs() []RoleSpec {
	out := make([]RoleSpec, len(roleSpecs))
	copy(out, roleSpecs)
	return out
}

// renameThemeFile replaces dst with src during atomic custom theme writes.
// Declared as a package variable so tests can exercise rename failures.
var renameThemeFile = os.Rename

var (
	customRegistryMu sync.RWMutex
	customRegistry   map[string]Palette
)

func lookupRegisteredCustom(key string) (Palette, bool) {
	customRegistryMu.RLock()
	defer customRegistryMu.RUnlock()
	if customRegistry == nil {
		return Palette{}, false
	}
	pal, ok := customRegistry[key]
	return pal, ok
}

// SetCustomThemes replaces the global custom theme registry used by ByName.
// Non-custom themes, invalid names, and entries colliding with any of the 8
// built-in themes are ignored cleanly.
func SetCustomThemes(themes []Theme) {
	next := make(map[string]Palette, len(themes))
	for _, th := range themes {
		pal := th.Palette
		canon := normalizeName(pal.Name)
		if !pal.Custom || pal.NoColor {
			continue
		}
		if ValidateCustomName(canon) != nil {
			continue
		}
		pal.Name = canon
		if pal.DisplayName == "" {
			pal.DisplayName = canon
		}
		pal = fillMissingRoles(pal)
		next[canon] = pal
	}
	customRegistryMu.Lock()
	customRegistry = next
	customRegistryMu.Unlock()
}

// CustomThemes returns a sorted slice of currently registered custom themes.
func CustomThemes() []Theme {
	customRegistryMu.RLock()
	pals := make([]Palette, 0, len(customRegistry))
	for _, pal := range customRegistry {
		pals = append(pals, pal)
	}
	customRegistryMu.RUnlock()

	sort.Slice(pals, func(i, j int) bool {
		return pals[i].Name < pals[j].Name
	})
	out := make([]Theme, len(pals))
	for i, pal := range pals {
		out[i] = Build(pal)
	}
	return out
}

// LoadAndRegisterCustom loads valid custom themes from dir and updates the
// global registry used by ByName.
func LoadAndRegisterCustom(dir string) []Theme {
	loaded := LoadCustom(dir)
	SetCustomThemes(loaded)
	return loaded
}

// ByNameWithCustom resolves a theme by name against the 8 built-ins first and
// then against custom (case-insensitive), without touching the global registry.
func ByNameWithCustom(name string, custom []Theme) (Theme, error) {
	key := normalizeName(name)
	if key == "" {
		return Build(tracepipeConduitPalette()), nil
	}
	if key == "no-color" || key == "nocolor" {
		return NoColor(), nil
	}
	if fn, ok := builtinPalettes[key]; ok {
		return Build(fn()), nil
	}
	for _, th := range custom {
		if th.IsCustom() && !th.IsNoColor() && normalizeName(th.Name()) == key {
			return Build(fillMissingRoles(th.Palette)), nil
		}
	}
	avail := append([]string(nil), BuiltinNames()...)
	for _, th := range custom {
		if th.IsCustom() && !th.IsNoColor() {
			n := normalizeName(th.Name())
			if ValidateCustomName(n) == nil {
				avail = append(avail, n)
			}
		}
	}
	sort.Strings(avail)
	return Theme{}, fmt.Errorf("unknown theme %q; available themes: %s", name, strings.Join(avail, ", "))
}

// ValidateCustomName validates a custom theme identifier: lowercase letters,
// digits, single hyphens or underscores between segments, up to 64 characters,
// and not colliding with any of the 8 built-in theme names.
func ValidateCustomName(name string) error {
	if name == "" {
		return errors.New("theme name cannot be empty")
	}
	if len(name) > maxCustomThemeNameLen {
		return fmt.Errorf("theme name must be %d characters or fewer", maxCustomThemeNameLen)
	}
	if !isValidCustomSlug(name) {
		return errors.New(CustomThemeNameHint)
	}
	if IsBuiltin(name) {
		return fmt.Errorf("%q is a built-in theme name", name)
	}
	return nil
}

func isValidCustomSlug(s string) bool {
	if s == "" {
		return false
	}
	prevSep := true // disallow leading separator
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		isSep := c == '-' || c == '_'
		if !isAlnum && !isSep {
			return false
		}
		if isSep {
			if prevSep {
				return false
			}
			prevSep = true
		} else {
			prevSep = false
		}
	}
	return !prevSep // disallow trailing separator
}

// ParseHexColor parses a #RGB or #RRGGBB hex string (case-insensitive) and
// returns its color.Color and normalized uppercase #RRGGBB representation.
func ParseHexColor(raw string) (color.Color, string, error) {
	s := strings.TrimSpace(raw)
	if len(s) != 4 && len(s) != 7 {
		return nil, "", fmt.Errorf("invalid hex color %q: use #rgb or #rrggbb", raw)
	}
	if s[0] != '#' {
		return nil, "", fmt.Errorf("invalid hex color %q: must start with #", raw)
	}
	digits := s[1:]
	for i := 0; i < len(digits); i++ {
		if !isHexDigit(digits[i]) {
			return nil, "", fmt.Errorf("invalid hex color %q: non-hex digit", raw)
		}
	}
	var norm string
	if len(digits) == 3 {
		norm = strings.ToUpper(fmt.Sprintf("#%c%c%c%c%c%c",
			digits[0], digits[0],
			digits[1], digits[1],
			digits[2], digits[2]))
	} else {
		norm = "#" + strings.ToUpper(digits)
	}
	return lipgloss.Color(norm), norm, nil
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// FormatHexColor formats c as an uppercase #RRGGBB hex string, or "" when c is nil.
func FormatHexColor(c color.Color) string {
	if c == nil {
		return ""
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("#%02X%02X%02X", uint8(r>>8), uint8(g>>8), uint8(b>>8))
}

// InferIsDark reports whether bgBase is a dark background using WCAG relative
// luminance (< 0.5). Returns true when bgBase is nil.
func InferIsDark(bgBase color.Color) bool {
	if bgBase == nil {
		return true
	}
	return relativeLuminance(bgBase) < 0.5
}

// ClonePalette creates a new custom Palette named name copied from src. If src
// is a NoColor palette, tracepipe-conduit is used as the starting color set.
// Missing roles are filled from tracepipe-conduit defaults.
func ClonePalette(src Palette, name string) Palette {
	canon := normalizeName(name)
	if src.NoColor {
		src = tracepipeConduitPalette()
	}
	out := fillMissingRoles(src)
	out.Name = canon
	out.DisplayName = canon
	out.NoColor = false
	out.Custom = true
	out.IsDark = InferIsDark(out.BgBase)
	return out
}

func fillMissingRoles(pal Palette) Palette {
	base := tracepipeConduitPalette()
	for _, spec := range roleSpecs {
		if spec.Get(pal) == nil {
			spec.Set(&pal, spec.Get(base))
		}
	}
	return pal
}

// ParseCustomTOML parses a flat TOML custom theme file for theme name.
// Missing roles fall back to tracepipe-conduit defaults; there is no theme
// inheritance or merge logic. Invalid theme names, built-in collisions,
// malformed TOML lines, and invalid hex color values return an error.
func ParseCustomTOML(name string, data []byte) (Palette, error) {
	canon := normalizeName(name)
	if err := ValidateCustomName(canon); err != nil {
		return Palette{}, err
	}

	pal := tracepipeConduitPalette()
	pal.Name = canon
	pal.DisplayName = canon
	pal.NoColor = false
	pal.Custom = true

	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	explicitIsDark := false

	for lineNum, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			return Palette{}, fmt.Errorf("line %d: TOML sections are not supported in flat theme files", lineNum+1)
		}

		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return Palette{}, fmt.Errorf("line %d: expected key = value", lineNum+1)
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(stripThemeTOMLComment(line[eq+1:]))
		if key == "" || val == "" {
			return Palette{}, fmt.Errorf("line %d: empty key or value", lineNum+1)
		}

		if spec, ok := roleSpecByKey[key]; ok {
			s, ok := parseThemeTOMLString(val)
			if !ok {
				return Palette{}, fmt.Errorf("line %d: role %q must be a quoted hex string", lineNum+1, key)
			}
			c, _, err := ParseHexColor(s)
			if err != nil {
				return Palette{}, fmt.Errorf("line %d: role %q: %w", lineNum+1, key, err)
			}
			spec.Set(&pal, c)
			continue
		}

		switch key {
		case "display_name":
			s, ok := parseThemeTOMLString(val)
			if !ok {
				return Palette{}, fmt.Errorf("line %d: display_name must be a quoted string", lineNum+1)
			}
			if clean := sanitizeThemeText(s); clean != "" {
				pal.DisplayName = clean
			}
		case "is_dark":
			switch val {
			case "true":
				pal.IsDark = true
				explicitIsDark = true
			case "false":
				pal.IsDark = false
				explicitIsDark = true
			default:
				return Palette{}, fmt.Errorf("line %d: is_dark must be true or false", lineNum+1)
			}
		}
	}

	if !explicitIsDark {
		pal.IsDark = InferIsDark(pal.BgBase)
	}
	return pal, nil
}

// FormatCustomTOML serializes pal into deterministic flat TOML with all 20
// palette roles formatted as uppercase #RRGGBB strings.
func FormatCustomTOML(pal Palette) []byte {
	pal = fillMissingRoles(pal)
	var b strings.Builder
	if clean := sanitizeThemeText(pal.DisplayName); clean != "" && clean != pal.Name {
		fmt.Fprintf(&b, "display_name = %s\n", strconv.Quote(clean))
	}
	fmt.Fprintf(&b, "is_dark = %t\n", InferIsDark(pal.BgBase))

	var lastGroup RoleGroup
	for _, spec := range roleSpecs {
		if spec.Group != lastGroup {
			b.WriteByte('\n')
			fmt.Fprintf(&b, "# %s\n", spec.Group)
			lastGroup = spec.Group
		}
		fmt.Fprintf(&b, "%s = %s\n", spec.Key, strconv.Quote(FormatHexColor(spec.Get(pal))))
	}
	return []byte(b.String())
}

// LoadCustom reads all valid custom *.toml theme files from dir and returns
// them sorted by canonical name. Missing or unreadable directories, invalid
// files, bad hex values, invalid names, and files colliding with any of the 8
// built-in themes are ignored cleanly.
func LoadCustom(dir string) []Theme {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	seen := make(map[string]struct{})
	var loaded []Theme

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		fname := entry.Name()
		if len(fname) <= len(".toml") || !strings.EqualFold(fname[len(fname)-len(".toml"):], ".toml") {
			continue
		}
		stem := fname[:len(fname)-len(".toml")]
		canon := normalizeName(stem)
		if ValidateCustomName(canon) != nil {
			continue
		}
		if _, dup := seen[canon]; dup {
			continue
		}

		path := filepath.Join(dir, fname)
		pal, err := loadCustomFile(canon, path)
		if err != nil {
			continue
		}
		seen[canon] = struct{}{}
		loaded = append(loaded, Build(pal))
	}

	sort.Slice(loaded, func(i, j int) bool {
		return loaded[i].Name() < loaded[j].Name()
	})
	return loaded
}

func loadCustomFile(canonName, path string) (Palette, error) {
	f, err := os.Open(path)
	if err != nil {
		return Palette{}, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return Palette{}, errors.New("theme path is not a regular file")
	}

	data, err := io.ReadAll(io.LimitReader(f, maxCustomThemeBytes+1))
	if err != nil || len(data) > maxCustomThemeBytes {
		return Palette{}, errors.New("theme file unreadable or too large")
	}
	return ParseCustomTOML(canonName, data)
}

// SaveCustom writes pal atomically to <dir>/<name>.toml using a temporary file
// in dir followed by sync, close, and rename. Parent directories are created
// automatically. Rejects invalid names and built-in collisions.
func SaveCustom(dir string, pal Palette) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("themes directory cannot be empty")
	}
	canon := normalizeName(pal.Name)
	if err := ValidateCustomName(canon); err != nil {
		return "", err
	}

	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		return "", fmt.Errorf("themes path is not a directory: %s", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create themes directory: %w", err)
	}

	pal = fillMissingRoles(pal)
	pal.Name = canon
	if clean := sanitizeThemeText(pal.DisplayName); clean != "" {
		pal.DisplayName = clean
	} else {
		pal.DisplayName = canon
	}
	pal.NoColor = false
	pal.Custom = true
	pal.IsDark = InferIsDark(pal.BgBase)

	target := filepath.Join(dir, canon+".toml")
	if info, err := os.Stat(target); err == nil && info.IsDir() {
		return "", fmt.Errorf("theme path is a directory: %s", target)
	}

	tmp, err := os.CreateTemp(dir, ".theme-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp theme file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		if tmp != nil {
			_ = tmp.Close()
			tmp = nil
		}
		_ = os.Remove(tmpPath)
	}

	if _, err := tmp.Write(FormatCustomTOML(pal)); err != nil {
		cleanup()
		return "", fmt.Errorf("write temp theme file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", fmt.Errorf("sync temp theme file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		tmp = nil
		cleanup()
		return "", fmt.Errorf("close temp theme file: %w", err)
	}
	tmp = nil

	if err := renameThemeFile(tmpPath, target); err != nil {
		cleanup()
		return "", fmt.Errorf("replace theme file: %w", err)
	}
	return target, nil
}

// DeleteCustom deletes the custom theme file for name inside dir. Rejects
// invalid names and built-in theme names.
func DeleteCustom(dir, name string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return errors.New("themes directory cannot be empty")
	}
	canon := normalizeName(name)
	if err := ValidateCustomName(canon); err != nil {
		return err
	}

	exact := filepath.Join(dir, canon+".toml")
	if info, err := os.Stat(exact); err == nil && !info.IsDir() {
		if err := os.Remove(exact); err != nil {
			return fmt.Errorf("delete theme file: %w", err)
		}
		return nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read themes directory: %w", err)
	}
	wantFile := canon + ".toml"
	for _, entry := range entries {
		if !entry.IsDir() && strings.EqualFold(entry.Name(), wantFile) {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				return fmt.Errorf("delete theme file: %w", err)
			}
			return nil
		}
	}
	return fmt.Errorf("custom theme %q not found", canon)
}

func stripThemeTOMLComment(s string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return s[:i]
		}
	}
	return s
}

func parseThemeTOMLString(val string) (string, bool) {
	if len(val) < 2 {
		return "", false
	}
	if val[0] == '\'' && val[len(val)-1] == '\'' {
		inner := val[1 : len(val)-1]
		if strings.ContainsRune(inner, '\'') {
			return "", false
		}
		return inner, true
	}
	if val[0] == '"' && val[len(val)-1] == '"' {
		s, err := strconv.Unquote(val)
		if err != nil {
			return "", false
		}
		return s, true
	}
	return "", false
}

func sanitizeThemeText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) {
			next := s[i+1]
			if next == '[' {
				// Skip ANSI CSI sequence ESC [ ... final byte 0x40..0x7E.
				i += 2
				for i < len(s) && !(s[i] >= 0x40 && s[i] <= 0x7e) {
					i++
				}
				if i < len(s) {
					i++
				}
				continue
			}
			if next == ']' {
				// Skip ANSI OSC sequence ESC ] ... BEL or ST (ESC \).
				i += 2
				for i < len(s) {
					if s[i] == 0x07 {
						i++
						break
					}
					if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
				continue
			}
		}
		r := rune(s[i])
		if r < 0x80 {
			i++
			if r < 0x20 || r == 0x7f {
				continue
			}
			b.WriteByte(byte(r))
			continue
		}
		// Decode multi-byte UTF-8 rune cleanly.
		r, w := utf8.DecodeRuneInString(s[i:])
		i += w
		if r == utf8.RuneError && w == 1 {
			continue
		}
		if r >= 0x80 && r <= 0x9f {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}
