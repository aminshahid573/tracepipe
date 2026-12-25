package theme

import (
	"image/color"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
)

// Palette defines the role-based color tokens for a TracePipe theme.
// When NoColor is true, all color fields are nil and rendered output contains
// no ANSI SGR sequences.
//
// Crush roles specific to chat/agent modes and modal buttons (plan, yolo,
// button*, diff*, ansi16) are intentionally omitted: TracePipe is a log and
// trace viewer with no agent modes, button forms, or embedded terminal output.
type Palette struct {
	Name        string
	DisplayName string
	IsDark      bool
	NoColor     bool
	Custom      bool

	// Brand and accent roles.
	Primary   color.Color
	Secondary color.Color
	Accent    color.Color
	Keyword   color.Color

	// Foreground hierarchy from primary text to quietest chrome.
	FgBase       color.Color
	FgSubtle     color.Color
	FgMoreSubtle color.Color
	FgMostSubtle color.Color

	// Background elevation ladder from canvas to most prominent surface.
	BgBase         color.Color
	BgLeastVisible color.Color
	BgLessVisible  color.Color
	BgMostVisible  color.Color

	// Contrast ink on Primary surfaces and low-contrast rule dividers.
	OnPrimary color.Color
	Separator color.Color

	// Semantic status roles. Error and WarningSubtle are derived extensions
	// alongside Destructive and Warning for softer or alternate severity ink.
	Destructive   color.Color
	Error         color.Color
	Warning       color.Color
	WarningSubtle color.Color
	Info          color.Color
	Success       color.Color
}

var builtinPalettes = map[string]func() Palette{
	"tracepipe-conduit": tracepipeConduitPalette,
	"rose-pine-dawn":    rosePineDawnPalette,
	"gruvbox-dark":      gruvboxDarkPalette,
	"deckard":           deckardPalette,
	"rose-pine":         rosePinePalette,
	"rose-pine-moon":    rosePineMoonPalette,
	"nostromo":          nostromoPalette,
}

// BuiltinNames returns the sorted names of all built-in color themes.
func BuiltinNames() []string {
	names := make([]string, 0, len(builtinPalettes))
	for name := range builtinPalettes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// IsBuiltin reports whether name matches one of TracePipe's 8 built-in themes
// (case-insensitive, including "no-color" / "nocolor").
func IsBuiltin(name string) bool {
	key := normalizeName(name)
	if key == "no-color" || key == "nocolor" {
		return true
	}
	_, ok := builtinPalettes[key]
	return ok
}

func normalizeName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func noColorPalette() Palette {
	return Palette{
		Name:        "no-color",
		DisplayName: "No Color",
		NoColor:     true,
	}
}

func tracepipeConduitPalette() Palette {
	return Palette{
		Name:        "tracepipe-conduit",
		DisplayName: "Tracepipe Conduit",
		IsDark:      true,

		Primary:   lipgloss.Color("#6B50FF"),
		Secondary: lipgloss.Color("#FF60FF"),
		Accent:    lipgloss.Color("#68FFD6"),
		Keyword:   lipgloss.Color("#FF84FF"),

		FgBase:       lipgloss.Color("#ECEBF0"),
		FgSubtle:     lipgloss.Color("#BFBCC8"),
		FgMoreSubtle: lipgloss.Color("#858392"),
		FgMostSubtle: lipgloss.Color("#605F6B"),

		BgBase:         lipgloss.Color("#201F26"),
		BgLeastVisible: lipgloss.Color("#2D2C36"),
		BgLessVisible:  lipgloss.Color("#3A3943"),
		BgMostVisible:  lipgloss.Color("#4D4C57"),

		OnPrimary: lipgloss.Color("#FFFAF1"),
		Separator: lipgloss.Color("#3A3943"),

		Destructive:   lipgloss.Color("#FF577D"),
		Error:         lipgloss.Color("#EB4268"),
		Warning:       lipgloss.Color("#F5EF34"),
		WarningSubtle: lipgloss.Color("#E8FE96"),
		Info:          lipgloss.Color("#00A4FF"),
		Success:       lipgloss.Color("#00FFB2"),
	}
}

func rosePineDawnPalette() Palette {
	return Palette{
		Name:        "rose-pine-dawn",
		DisplayName: "Rosé Pine Dawn",
		IsDark:      false,

		Primary:   lipgloss.Color("#907AA9"),
		Secondary: lipgloss.Color("#D7827E"),
		Accent:    lipgloss.Color("#56949F"),
		Keyword:   lipgloss.Color("#B4637A"),

		FgBase:       lipgloss.Color("#464261"),
		FgSubtle:     lipgloss.Color("#575279"),
		FgMoreSubtle: lipgloss.Color("#797593"),
		FgMostSubtle: lipgloss.Color("#9893A5"),

		BgBase:         lipgloss.Color("#FAF4ED"),
		BgLeastVisible: lipgloss.Color("#F2E9E1"),
		BgLessVisible:  lipgloss.Color("#DFDAD9"),
		BgMostVisible:  lipgloss.Color("#CECACD"),

		OnPrimary: lipgloss.Color("#161219"),
		Separator: lipgloss.Color("#CECACD"),

		Destructive:   lipgloss.Color("#B4637A"),
		Error:         lipgloss.Color("#B4637A"),
		Warning:       lipgloss.Color("#EA9D34"),
		WarningSubtle: lipgloss.Color("#9C6A2B"),
		Info:          lipgloss.Color("#286983"),
		Success:       lipgloss.Color("#286983"),
	}
}

func gruvboxDarkPalette() Palette {
	return Palette{
		Name:        "gruvbox-dark",
		DisplayName: "Gruvbox Dark",
		IsDark:      true,

		Primary:   lipgloss.Color("#FABD2F"),
		Secondary: lipgloss.Color("#D3869B"),
		Accent:    lipgloss.Color("#B8BB26"),
		Keyword:   lipgloss.Color("#FE8019"),

		FgBase:       lipgloss.Color("#EBDBB2"),
		FgSubtle:     lipgloss.Color("#BDAE93"),
		FgMoreSubtle: lipgloss.Color("#A89984"),
		FgMostSubtle: lipgloss.Color("#928374"),

		BgBase:         lipgloss.Color("#282828"),
		BgLeastVisible: lipgloss.Color("#3C3836"),
		BgLessVisible:  lipgloss.Color("#504945"),
		BgMostVisible:  lipgloss.Color("#665C54"),

		OnPrimary: lipgloss.Color("#282828"),
		Separator: lipgloss.Color("#504945"),

		Destructive:   lipgloss.Color("#FB4934"),
		Error:         lipgloss.Color("#CC241D"),
		Warning:       lipgloss.Color("#D79921"),
		WarningSubtle: lipgloss.Color("#FABD2F"),
		Info:          lipgloss.Color("#83A598"),
		Success:       lipgloss.Color("#B8BB26"),
	}
}

func rosePinePalette() Palette {
	return Palette{
		Name:        "rose-pine",
		DisplayName: "Rosé Pine",
		IsDark:      true,

		Primary:   lipgloss.Color("#C4A7E7"),
		Secondary: lipgloss.Color("#EBBCBA"),
		Accent:    lipgloss.Color("#9CCFD8"),
		Keyword:   lipgloss.Color("#EB6F92"),

		FgBase:       lipgloss.Color("#E0DEF4"),
		FgSubtle:     lipgloss.Color("#908CAA"),
		FgMoreSubtle: lipgloss.Color("#6E6A86"),
		FgMostSubtle: lipgloss.Color("#524F67"),

		BgBase:         lipgloss.Color("#191724"),
		BgLeastVisible: lipgloss.Color("#23212E"),
		BgLessVisible:  lipgloss.Color("#2F2D3B"),
		BgMostVisible:  lipgloss.Color("#3F3D4C"),

		OnPrimary: lipgloss.Color("#1D1923"),
		Separator: lipgloss.Color("#2F2D3B"),

		Destructive:   lipgloss.Color("#EB6F92"),
		Error:         lipgloss.Color("#EB6F92"),
		Warning:       lipgloss.Color("#F6C177"),
		WarningSubtle: lipgloss.Color("#BF9662"),
		Info:          lipgloss.Color("#31748F"),
		Success:       lipgloss.Color("#31748F"),
	}
}

func rosePineMoonPalette() Palette {
	return Palette{
		Name:        "rose-pine-moon",
		DisplayName: "Rosé Pine Moon",
		IsDark:      true,

		Primary:   lipgloss.Color("#C4A7E7"),
		Secondary: lipgloss.Color("#EA9A97"),
		Accent:    lipgloss.Color("#9CCFD8"),
		Keyword:   lipgloss.Color("#EB6F92"),

		FgBase:       lipgloss.Color("#E0DEF4"),
		FgSubtle:     lipgloss.Color("#908CAA"),
		FgMoreSubtle: lipgloss.Color("#6E6A86"),
		FgMostSubtle: lipgloss.Color("#56526E"),

		BgBase:         lipgloss.Color("#232136"),
		BgLeastVisible: lipgloss.Color("#2C2A40"),
		BgLessVisible:  lipgloss.Color("#38364B"),
		BgMostVisible:  lipgloss.Color("#47455A"),

		OnPrimary: lipgloss.Color("#1D1923"),
		Separator: lipgloss.Color("#38364B"),

		Destructive:   lipgloss.Color("#EB6F92"),
		Error:         lipgloss.Color("#EB6F92"),
		Warning:       lipgloss.Color("#F6C177"),
		WarningSubtle: lipgloss.Color("#C19967"),
		Info:          lipgloss.Color("#3E8FB0"),
		Success:       lipgloss.Color("#3E8FB0"),
	}
}

func deckardPalette() Palette {
	return Palette{
		Name:        "deckard",
		DisplayName: "Deckard",
		IsDark:      true,

		Primary:   lipgloss.Color("#00FF41"),
		Secondary: lipgloss.Color("#7DFFA6"),
		Accent:    lipgloss.Color("#00D78F"),
		Keyword:   lipgloss.Color("#C8FF4D"),

		FgBase:       lipgloss.Color("#00FF41"),
		FgSubtle:     lipgloss.Color("#00D447"),
		FgMoreSubtle: lipgloss.Color("#00A838"),
		FgMostSubtle: lipgloss.Color("#008A30"),

		BgBase:         lipgloss.Color("#000000"),
		BgLeastVisible: lipgloss.Color("#0E2415"),
		BgLessVisible:  lipgloss.Color("#183C22"),
		BgMostVisible:  lipgloss.Color("#24572F"),

		OnPrimary: lipgloss.Color("#001507"),
		Separator: lipgloss.Color("#183C22"),

		Destructive:   lipgloss.Color("#FF5252"),
		Error:         lipgloss.Color("#D43D3D"),
		Warning:       lipgloss.Color("#B8D43D"),
		WarningSubtle: lipgloss.Color("#D7F75B"),
		Info:          lipgloss.Color("#00D9C3"),
		Success:       lipgloss.Color("#00FF41"),
	}
}

func nostromoPalette() Palette {
	return Palette{
		Name:        "nostromo",
		DisplayName: "Nostromo",
		IsDark:      true,

		Primary:   lipgloss.Color("#FF3535"),
		Secondary: lipgloss.Color("#FFBF47"),
		Accent:    lipgloss.Color("#FF8A38"),
		Keyword:   lipgloss.Color("#FF6969"),

		FgBase:       lipgloss.Color("#F7F4F2"),
		FgSubtle:     lipgloss.Color("#D0C2C2"),
		FgMoreSubtle: lipgloss.Color("#A18989"),
		FgMostSubtle: lipgloss.Color("#806565"),

		BgBase:         lipgloss.Color("#080609"),
		BgLeastVisible: lipgloss.Color("#1E1015"),
		BgLessVisible:  lipgloss.Color("#35151C"),
		BgMostVisible:  lipgloss.Color("#592028"),

		OnPrimary: lipgloss.Color("#160000"),
		Separator: lipgloss.Color("#7A2933"),

		Destructive:   lipgloss.Color("#FF4545"),
		Error:         lipgloss.Color("#FF6565"),
		Warning:       lipgloss.Color("#FFC247"),
		WarningSubtle: lipgloss.Color("#DF932B"),
		Info:          lipgloss.Color("#FFBF47"),
		Success:       lipgloss.Color("#6EE5A4"),
	}
}
