package theme

import (
	"image/color"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// ChromeStyles holds root screen canvas and banner styles.
type ChromeStyles struct {
	BaseBG lipgloss.Style
	Muted  lipgloss.Style
	Error  lipgloss.Style
}

// StatusStyles holds cached styles for the top status bar, state indicators,
// and filter chips.
type StatusStyles struct {
	Bar      lipgloss.Style
	BarMuted lipgloss.Style
	Evicted  lipgloss.Style
	Dropped  lipgloss.Style

	LiveState   lipgloss.Style
	PausedState lipgloss.Style
	EOFState    lipgloss.Style

	LivePill    lipgloss.Style
	PausedPill  lipgloss.Style
	EOFPill     lipgloss.Style
	PausedBadge lipgloss.Style

	SearchChip     lipgloss.Style
	LevelChipPad   lipgloss.Style
	LevelChipDebug lipgloss.Style
	LevelChipInfo  lipgloss.Style
	LevelChipWarn  lipgloss.Style
	LevelChipError lipgloss.Style
}

// SearchStyles holds cached styles for the incremental search bar and its
// textinput states.
type SearchStyles struct {
	Bar       lipgloss.Style
	Muted     lipgloss.Style
	Error     lipgloss.Style
	ModeText  lipgloss.Style
	ModeRegex lipgloss.Style

	InputNormal textinput.Styles
	InputRegex  textinput.Styles
	InputError  textinput.Styles
}

// FooterStyles holds cached styles for the bottom context hint line.
type FooterStyles struct {
	Base     lipgloss.Style
	Key      lipgloss.Style
	Desc     lipgloss.Style
	Sep      lipgloss.Style
	Ellipsis lipgloss.Style
}

// DialogStyles holds cached styles for floating modal dialogs and overlays.
type DialogStyles struct {
	Surface       lipgloss.Style
	Border        lipgloss.Style
	Title         lipgloss.Style
	TitleInfo     lipgloss.Style
	SectionTitle  lipgloss.Style
	SectionRule   lipgloss.Style
	PrimaryText   lipgloss.Style
	SecondaryText lipgloss.Style
	MutedText     lipgloss.Style

	NormalRow       lipgloss.Style
	NormalRowInfo   lipgloss.Style
	SelectedRow     lipgloss.Style
	SelectedRowInfo lipgloss.Style

	ScrollThumb lipgloss.Style
	ScrollTrack lipgloss.Style

	HintKey      lipgloss.Style
	HintDesc     lipgloss.Style
	HintSep      lipgloss.Style
	HintEllipsis lipgloss.Style

	Input textinput.Styles

	TitleGradFrom color.Color
	TitleGradTo   color.Color
	SurfaceBG     color.Color
}

// Build constructs a fully cached Theme from pal.
func Build(pal Palette) Theme {
	if pal.NoColor {
		return buildNoColor(pal)
	}

	styleOn := func(fg, bg color.Color) lipgloss.Style {
		st := lipgloss.NewStyle()
		if fg != nil {
			st = st.Foreground(fg)
		}
		if bg != nil {
			st = st.Background(bg)
		}
		return st
	}

	makeSearchInput := func(promptFG color.Color) textinput.Styles {
		textSt := styleOn(pal.FgBase, pal.BgLeastVisible)
		mutedSt := styleOn(pal.FgMoreSubtle, pal.BgLeastVisible)
		promptSt := styleOn(promptFG, pal.BgLeastVisible).Bold(true)
		state := textinput.StyleState{
			Text:        textSt,
			Placeholder: mutedSt,
			Suggestion:  mutedSt,
			Prompt:      promptSt,
		}
		return textinput.Styles{
			Focused: state,
			Blurred: state,
			Cursor: textinput.CursorStyle{
				Color: pal.Primary,
				Shape: tea.CursorBar,
				Blink: false,
			},
		}
	}

	dialogInput := textinput.Styles{
		Focused: textinput.StyleState{
			Text:        styleOn(pal.FgBase, pal.BgBase),
			Placeholder: styleOn(pal.FgMostSubtle, pal.BgBase),
			Suggestion:  styleOn(pal.FgMostSubtle, pal.BgBase),
			Prompt:      styleOn(pal.Accent, pal.BgBase),
		},
		Blurred: textinput.StyleState{
			Text:        styleOn(pal.FgMoreSubtle, pal.BgBase),
			Placeholder: styleOn(pal.FgMostSubtle, pal.BgBase),
			Suggestion:  styleOn(pal.FgMostSubtle, pal.BgBase),
			Prompt:      styleOn(pal.FgMoreSubtle, pal.BgBase),
		},
		Cursor: textinput.CursorStyle{
			Color: pal.Secondary,
			Shape: tea.CursorBar,
			Blink: false,
		},
	}

	liveInk := ContrastInk(pal.Success, pal.BgBase, pal.FgBase)
	pausedInk := ContrastInk(pal.Warning, pal.BgBase, pal.FgBase)
	eofInk := ContrastInk(pal.BgLessVisible, pal.FgSubtle, pal.BgBase)

	return Theme{
		Palette: pal,
		Chrome: ChromeStyles{
			BaseBG: lipgloss.NewStyle().Background(pal.BgBase),
			Muted:  styleOn(pal.FgMoreSubtle, pal.BgBase),
			Error:  styleOn(pal.Destructive, pal.BgBase).Bold(true),
		},
		Status: StatusStyles{
			Bar:      styleOn(pal.FgBase, pal.BgLeastVisible).Bold(true),
			BarMuted: styleOn(pal.FgMoreSubtle, pal.BgLeastVisible),
			Evicted:  styleOn(pal.Warning, pal.BgLeastVisible).Bold(true),
			Dropped:  styleOn(pal.Destructive, pal.BgLeastVisible).Bold(true),

			LiveState:   styleOn(pal.Success, pal.BgLeastVisible).Bold(true),
			PausedState: styleOn(pal.Warning, pal.BgLeastVisible).Bold(true),
			EOFState:    styleOn(pal.FgMoreSubtle, pal.BgLeastVisible).Bold(true),

			LivePill:    styleOn(liveInk, pal.Success).Bold(true),
			PausedPill:  styleOn(pausedInk, pal.Warning).Bold(true),
			EOFPill:     styleOn(eofInk, pal.BgLessVisible).Bold(true),
			PausedBadge: styleOn(pal.OnPrimary, pal.Primary).Bold(true),

			SearchChip:     styleOn(pal.Accent, pal.BgBase).Bold(true),
			LevelChipPad:   styleOn(pal.FgMoreSubtle, pal.BgBase),
			LevelChipDebug: styleOn(pal.FgMoreSubtle, pal.BgBase),
			LevelChipInfo:  styleOn(pal.Info, pal.BgBase),
			LevelChipWarn:  styleOn(pal.Warning, pal.BgBase).Bold(true),
			LevelChipError: styleOn(pal.Destructive, pal.BgBase).Bold(true),
		},
		Search: SearchStyles{
			Bar:       styleOn(pal.FgBase, pal.BgLeastVisible),
			Muted:     styleOn(pal.FgMoreSubtle, pal.BgLeastVisible),
			Error:     styleOn(pal.Destructive, pal.BgLeastVisible).Bold(true),
			ModeText:  styleOn(pal.FgMoreSubtle, pal.BgLeastVisible),
			ModeRegex: styleOn(pal.OnPrimary, pal.Primary).Bold(true),

			InputNormal: makeSearchInput(pal.Primary),
			InputRegex:  makeSearchInput(pal.Accent),
			InputError:  makeSearchInput(pal.Destructive),
		},
		Footer: FooterStyles{
			Base:     lipgloss.NewStyle().Background(pal.BgBase),
			Key:      styleOn(pal.FgSubtle, pal.BgBase).Bold(true),
			Desc:     styleOn(pal.FgMoreSubtle, pal.BgBase),
			Sep:      styleOn(pal.Separator, pal.BgBase),
			Ellipsis: styleOn(pal.Separator, pal.BgBase),
		},
		Dialog: DialogStyles{
			Surface:       lipgloss.NewStyle().Background(pal.BgBase),
			Border:        styleOn(pal.Primary, pal.BgBase),
			Title:         styleOn(pal.Primary, pal.BgBase),
			TitleInfo:     styleOn(pal.FgMoreSubtle, pal.BgBase),
			SectionTitle:  styleOn(pal.FgSubtle, pal.BgBase),
			SectionRule:   styleOn(pal.Separator, pal.BgBase),
			PrimaryText:   styleOn(pal.FgBase, pal.BgBase),
			SecondaryText: styleOn(pal.FgMoreSubtle, pal.BgBase),
			MutedText:     styleOn(pal.FgMostSubtle, pal.BgBase),

			NormalRow:       styleOn(pal.FgBase, pal.BgBase),
			NormalRowInfo:   styleOn(pal.FgMostSubtle, pal.BgBase),
			SelectedRow:     styleOn(pal.OnPrimary, pal.Primary),
			SelectedRowInfo: styleOn(pal.OnPrimary, pal.Primary),

			ScrollThumb: styleOn(pal.Secondary, pal.BgBase),
			ScrollTrack: styleOn(pal.Separator, pal.BgBase),

			HintKey:      styleOn(pal.FgMoreSubtle, pal.BgBase),
			HintDesc:     styleOn(pal.FgMostSubtle, pal.BgBase),
			HintSep:      styleOn(pal.Separator, pal.BgBase),
			HintEllipsis: styleOn(pal.Separator, pal.BgBase),

			Input:         dialogInput,
			TitleGradFrom: pal.Primary,
			TitleGradTo:   pal.Secondary,
			SurfaceBG:     pal.BgBase,
		},
	}
}

func buildNoColor(pal Palette) Theme {
	plain := lipgloss.NewStyle()
	plainInput := textinput.Styles{
		Focused: textinput.StyleState{
			Text:        plain,
			Placeholder: plain,
			Suggestion:  plain,
			Prompt:      plain,
		},
		Blurred: textinput.StyleState{
			Text:        plain,
			Placeholder: plain,
			Suggestion:  plain,
			Prompt:      plain,
		},
		Cursor: textinput.CursorStyle{
			Shape: tea.CursorBar,
			Blink: false,
		},
	}

	return Theme{
		Palette: pal,
		Chrome: ChromeStyles{
			BaseBG: plain,
			Muted:  plain,
			Error:  plain,
		},
		Status: StatusStyles{
			Bar:            plain,
			BarMuted:       plain,
			Evicted:        plain,
			Dropped:        plain,
			LiveState:      plain,
			PausedState:    plain,
			EOFState:       plain,
			LivePill:       plain,
			PausedPill:     plain,
			EOFPill:        plain,
			PausedBadge:    plain,
			SearchChip:     plain,
			LevelChipPad:   plain,
			LevelChipDebug: plain,
			LevelChipInfo:  plain,
			LevelChipWarn:  plain,
			LevelChipError: plain,
		},
		Search: SearchStyles{
			Bar:         plain,
			Muted:       plain,
			Error:       plain,
			ModeText:    plain,
			ModeRegex:   plain,
			InputNormal: plainInput,
			InputRegex:  plainInput,
			InputError:  plainInput,
		},
		Footer: FooterStyles{
			Base:     plain,
			Key:      plain,
			Desc:     plain,
			Sep:      plain,
			Ellipsis: plain,
		},
		Dialog: DialogStyles{
			Surface:         plain,
			Border:          plain,
			Title:           plain,
			TitleInfo:       plain,
			SectionTitle:    plain,
			SectionRule:     plain,
			PrimaryText:     plain,
			SecondaryText:   plain,
			MutedText:       plain,
			NormalRow:       plain,
			NormalRowInfo:   plain,
			SelectedRow:     plain,
			SelectedRowInfo: plain,
			ScrollThumb:     plain,
			ScrollTrack:     plain,
			HintKey:         plain,
			HintDesc:        plain,
			HintSep:         plain,
			HintEllipsis:    plain,
			Input:           plainInput,
		},
	}
}
