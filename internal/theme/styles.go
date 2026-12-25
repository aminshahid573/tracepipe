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

// StatusStyles holds cached styles for the top header bar, state pills,
// separator rule, and filter chips.
type StatusStyles struct {
	Bar        lipgloss.Style
	BarFill    lipgloss.Style
	BarMetric  lipgloss.Style
	BarMuted   lipgloss.Style
	HeaderRule lipgloss.Style
	Wordmark   string
	Evicted    lipgloss.Style
	Dropped    lipgloss.Style

	LivePill    lipgloss.Style
	PausedPill  lipgloss.Style
	EOFPill     lipgloss.Style
	PausedBadge lipgloss.Style

	LevelChipPad   lipgloss.Style
	LevelChipDebug lipgloss.Style
	LevelChipInfo  lipgloss.Style
	LevelChipWarn  lipgloss.Style
	LevelChipError lipgloss.Style

	ServiceChipPad lipgloss.Style
	ServiceChip    lipgloss.Style
}

// TraceStyles holds cached styles for the trace pivot context bar and inline
// trace ID badges.
type TraceStyles struct {
	Bar       lipgloss.Style
	Badge     lipgloss.Style
	SlowBadge lipgloss.Style
	ID        lipgloss.Style
	Metric    lipgloss.Style
	Muted     lipgloss.Style
	Error     lipgloss.Style
	Slow      lipgloss.Style
	Sep       lipgloss.Style
	Badges    []lipgloss.Style
	IDs       []lipgloss.Style
}

// BadgeStyle returns the deterministic cached badge style for correlation ID
// id, falling back to ID when id is empty or no badge styles are configured.
func (ts TraceStyles) BadgeStyle(id string) lipgloss.Style {
	idx := TraceColorIndex(id, len(ts.Badges))
	if idx < 0 {
		return ts.ID
	}
	return ts.Badges[idx]
}

// IDStyle returns the deterministic cached foreground style for a full inline
// trace ID sitting on the trace/context bar background (no wide badge fill),
// falling back to ID when id is empty or no ID styles are configured.
func (ts TraceStyles) IDStyle(id string) lipgloss.Style {
	idx := TraceColorIndex(id, len(ts.IDs))
	if idx < 0 {
		return ts.ID
	}
	return ts.IDs[idx]
}

// SearchStyles holds cached styles for the incremental search bar and its
// textinput states (both editable and locked/applied read-only display).
type SearchStyles struct {
	Bar          lipgloss.Style
	Muted        lipgloss.Style
	Error        lipgloss.Style
	ModeText     lipgloss.Style
	ModeRegex    lipgloss.Style
	ModeExpr     lipgloss.Style
	LockedBar    lipgloss.Style
	LockedPrompt lipgloss.Style
	LockedMuted  lipgloss.Style
	LockedMode   lipgloss.Style

	InputNormal textinput.Styles
	InputRegex  textinput.Styles
	InputExpr   textinput.Styles
	InputError  textinput.Styles
}

// FooterStyles holds cached styles for the bottom context hint line.
type FooterStyles struct {
	Base     lipgloss.Style
	Key      lipgloss.Style
	Desc     lipgloss.Style
	Sep      lipgloss.Style
	Ellipsis lipgloss.Style
	Notice   lipgloss.Style
}

// DialogStyles holds cached styles for floating modal dialogs and overlays.
type DialogStyles struct {
	Frame         lipgloss.Style
	Surface       lipgloss.Style
	Border        lipgloss.Style
	Title         lipgloss.Style
	TitleInfo     lipgloss.Style
	SectionTitle  lipgloss.Style
	SectionRule   lipgloss.Style
	PrimaryText   lipgloss.Style
	SecondaryText lipgloss.Style
	MutedText     lipgloss.Style

	NormalRow        lipgloss.Style
	NormalRowInfo    lipgloss.Style
	NormalRowMatch   lipgloss.Style
	SelectedRow      lipgloss.Style
	SelectedRowInfo  lipgloss.Style
	SelectedRowMatch lipgloss.Style

	ScrollThumb lipgloss.Style
	ScrollTrack lipgloss.Style

	HintKey      lipgloss.Style
	HintDesc     lipgloss.Style
	HintSep      lipgloss.Style
	HintEllipsis lipgloss.Style

	Input        textinput.Styles
	PaletteInput textinput.Styles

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

	paletteInput := dialogInput
	paletteInput.Focused.Prompt = styleOn(pal.Success, pal.BgBase)

	liveInk := ContrastInk(pal.Success, pal.BgBase, pal.FgBase)
	pausedInk := ContrastInk(pal.Warning, pal.BgBase, pal.FgBase)
	eofInk := ContrastInk(pal.BgLessVisible, pal.FgSubtle, pal.BgBase)
	traceInk := ContrastInk(pal.Accent, pal.BgBase, pal.FgBase)
	slowInk := ContrastInk(pal.Warning, pal.BgBase, pal.FgBase)
	exprInk := ContrastInk(pal.Secondary, pal.BgBase, pal.FgBase)

	icons := UnicodeIcons()
	th := Theme{
		Palette: pal,
		Icons:   icons,
		Chrome: ChromeStyles{
			BaseBG: lipgloss.NewStyle().Background(pal.BgBase),
			Muted:  styleOn(pal.FgMoreSubtle, pal.BgBase),
			Error:  styleOn(pal.Destructive, pal.BgBase).Bold(true),
		},
		Status: StatusStyles{
			Bar:        styleOn(pal.FgBase, pal.BgBase).Bold(true),
			BarFill:    lipgloss.NewStyle().Background(pal.BgBase),
			BarMetric:  styleOn(pal.FgSubtle, pal.BgBase),
			BarMuted:   styleOn(pal.FgMoreSubtle, pal.BgBase),
			HeaderRule: styleOn(pal.Separator, pal.BgBase),
			Evicted:    styleOn(pal.Warning, pal.BgBase).Bold(true),
			Dropped:    styleOn(pal.Destructive, pal.BgBase).Bold(true),

			LivePill:    styleOn(liveInk, pal.Success).Bold(true),
			PausedPill:  styleOn(pausedInk, pal.Warning).Bold(true),
			EOFPill:     styleOn(eofInk, pal.BgLessVisible).Bold(true),
			PausedBadge: styleOn(pal.OnPrimary, pal.Primary).Bold(true),

			LevelChipPad:   styleOn(pal.FgMoreSubtle, pal.BgBase),
			LevelChipDebug: styleOn(pal.FgMoreSubtle, pal.BgBase),
			LevelChipInfo:  styleOn(pal.Info, pal.BgBase),
			LevelChipWarn:  styleOn(pal.Warning, pal.BgBase).Bold(true),
			LevelChipError: styleOn(pal.Destructive, pal.BgBase).Bold(true),

			ServiceChipPad: styleOn(pal.FgMoreSubtle, pal.BgBase),
			ServiceChip:    styleOn(pal.Accent, pal.BgBase).Bold(true),
		},
		Trace: TraceStyles{
			Bar:       styleOn(pal.FgBase, pal.BgLeastVisible),
			Badge:     styleOn(traceInk, pal.Accent).Bold(true),
			SlowBadge: styleOn(slowInk, pal.Warning).Bold(true),
			ID:        styleOn(pal.FgBase, pal.BgLeastVisible).Bold(true),
			Metric:    styleOn(pal.FgSubtle, pal.BgLeastVisible),
			Muted:     styleOn(pal.FgMoreSubtle, pal.BgLeastVisible),
			Error:     styleOn(pal.Destructive, pal.BgLeastVisible).Bold(true),
			Slow:      styleOn(pal.Warning, pal.BgLeastVisible).Bold(true),
			Sep:       styleOn(pal.Separator, pal.BgLeastVisible),
		},
		Search: SearchStyles{
			Bar:          styleOn(pal.FgBase, pal.BgLeastVisible),
			Muted:        styleOn(pal.FgMoreSubtle, pal.BgLeastVisible),
			Error:        styleOn(pal.Destructive, pal.BgLeastVisible).Bold(true),
			ModeText:     styleOn(pal.FgMoreSubtle, pal.BgLeastVisible),
			ModeRegex:    styleOn(pal.OnPrimary, pal.Primary).Bold(true),
			ModeExpr:     styleOn(exprInk, pal.Secondary).Bold(true),
			LockedBar:    styleOn(pal.FgSubtle, pal.BgBase),
			LockedPrompt: styleOn(pal.FgMoreSubtle, pal.BgBase),
			LockedMuted:  styleOn(pal.FgMoreSubtle, pal.BgBase),
			LockedMode:   styleOn(pal.FgMostSubtle, pal.BgBase),

			InputNormal: makeSearchInput(pal.Primary),
			InputRegex:  makeSearchInput(pal.Accent),
			InputExpr:   makeSearchInput(pal.Secondary),
			InputError:  makeSearchInput(pal.Destructive),
		},
		Footer: FooterStyles{
			Base:     lipgloss.NewStyle().Background(pal.BgBase),
			Key:      styleOn(pal.FgMoreSubtle, pal.BgBase),
			Desc:     styleOn(pal.FgMostSubtle, pal.BgBase),
			Sep:      styleOn(pal.Separator, pal.BgBase),
			Ellipsis: styleOn(pal.Separator, pal.BgBase),
			Notice:   styleOn(pal.Warning, pal.BgBase),
		},
		Dialog: DialogStyles{
			Frame: lipgloss.NewStyle().
				Border(icons.Border).
				BorderForeground(pal.Primary).
				BorderBackground(pal.BgBase).
				Background(pal.BgBase),
			Surface:       lipgloss.NewStyle().Background(pal.BgBase),
			Border:        styleOn(pal.Primary, pal.BgBase),
			Title:         styleOn(pal.Primary, pal.BgBase),
			TitleInfo:     styleOn(pal.FgMoreSubtle, pal.BgBase),
			SectionTitle:  styleOn(pal.FgSubtle, pal.BgBase),
			SectionRule:   styleOn(pal.Separator, pal.BgBase),
			PrimaryText:   styleOn(pal.FgBase, pal.BgBase),
			SecondaryText: styleOn(pal.FgMoreSubtle, pal.BgBase),
			MutedText:     styleOn(pal.FgMostSubtle, pal.BgBase),

			NormalRow:        styleOn(pal.FgBase, pal.BgBase),
			NormalRowInfo:    styleOn(pal.FgMostSubtle, pal.BgBase),
			NormalRowMatch:   styleOn(pal.Primary, pal.BgBase).Bold(true).Underline(true),
			SelectedRow:      styleOn(pal.OnPrimary, pal.Primary),
			SelectedRowInfo:  styleOn(pal.OnPrimary, pal.Primary),
			SelectedRowMatch: styleOn(pal.OnPrimary, pal.Primary).Bold(true).Underline(true),

			ScrollThumb: styleOn(pal.Secondary, pal.BgBase),
			ScrollTrack: styleOn(pal.Separator, pal.BgBase),

			HintKey:      styleOn(pal.FgMoreSubtle, pal.BgBase),
			HintDesc:     styleOn(pal.FgMostSubtle, pal.BgBase),
			HintSep:      styleOn(pal.Separator, pal.BgBase),
			HintEllipsis: styleOn(pal.Separator, pal.BgBase),

			Input:         dialogInput,
			PaletteInput:  paletteInput,
			TitleGradFrom: pal.Primary,
			TitleGradTo:   pal.Secondary,
			SurfaceBG:     pal.BgBase,
		},
	}
	th.Status.Wordmark = th.RenderBoldGradientText("tracepipe", pal.Primary, pal.Secondary, pal.BgBase)
	tracePal := th.TracePalette()
	traceBadges := make([]lipgloss.Style, len(tracePal))
	traceIDs := make([]lipgloss.Style, len(tracePal))
	for i, c := range tracePal {
		traceBadges[i] = styleOn(c, pal.BgLessVisible)
		traceIDs[i] = styleOn(c, pal.BgLeastVisible).Bold(true)
	}
	th.Trace.Badges = traceBadges
	th.Trace.IDs = traceIDs
	return th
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

	icons := UnicodeIcons()
	return Theme{
		Palette: pal,
		Icons:   icons,
		Chrome: ChromeStyles{
			BaseBG: plain,
			Muted:  plain,
			Error:  plain,
		},
		Status: StatusStyles{
			Bar:            plain,
			BarFill:        plain,
			BarMetric:      plain,
			BarMuted:       plain,
			HeaderRule:     plain,
			Wordmark:       "tracepipe",
			Evicted:        plain,
			Dropped:        plain,
			LivePill:       plain,
			PausedPill:     plain,
			EOFPill:        plain,
			PausedBadge:    plain,
			LevelChipPad:   plain,
			LevelChipDebug: plain,
			LevelChipInfo:  plain,
			LevelChipWarn:  plain,
			LevelChipError: plain,
			ServiceChipPad: plain,
			ServiceChip:    plain,
		},
		Trace: TraceStyles{
			Bar:       plain,
			Badge:     plain,
			SlowBadge: plain,
			ID:        plain,
			Metric:    plain,
			Muted:     plain,
			Error:     plain,
			Slow:      plain,
			Sep:       plain,
			Badges:    []lipgloss.Style{plain},
			IDs:       []lipgloss.Style{plain},
		},
		Search: SearchStyles{
			Bar:          plain,
			Muted:        plain,
			Error:        plain,
			ModeText:     plain,
			ModeRegex:    plain,
			ModeExpr:     plain,
			LockedBar:    plain,
			LockedPrompt: plain,
			LockedMuted:  plain,
			LockedMode:   plain,
			InputNormal:  plainInput,
			InputRegex:   plainInput,
			InputExpr:    plainInput,
			InputError:   plainInput,
		},
		Footer: FooterStyles{
			Base:     plain,
			Key:      plain,
			Desc:     plain,
			Sep:      plain,
			Ellipsis: plain,
			Notice:   plain,
		},
		Dialog: DialogStyles{
			Frame:            lipgloss.NewStyle().Border(icons.Border),
			Surface:          plain,
			Border:           plain,
			Title:            plain,
			TitleInfo:        plain,
			SectionTitle:     plain,
			SectionRule:      plain,
			PrimaryText:      plain,
			SecondaryText:    plain,
			MutedText:        plain,
			NormalRow:        plain,
			NormalRowInfo:    plain,
			NormalRowMatch:   plain,
			SelectedRow:      plain,
			SelectedRowInfo:  plain,
			SelectedRowMatch: plain,
			ScrollThumb:      plain,
			ScrollTrack:      plain,
			HintKey:          plain,
			HintDesc:         plain,
			HintSep:          plain,
			HintEllipsis:     plain,
			Input:            plainInput,
			PaletteInput:     plainInput,
		},
	}
}
