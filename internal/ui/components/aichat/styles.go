// Package aichat implements TracePipe's Crush-style AI sidebar and overlay
// chat component, including a lazy glamour/v2 stable-prefix streaming Markdown
// renderer, virtualized cached message list, elevated panel surfaces, context
// pill, tool pills, compact error cards, rounded send box, and single
// animation clock.
package aichat

import (
	"fmt"
	"image/color"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

// Styles holds precomputed, cached Lip Gloss v2 styles for the AI sidebar.
// In solid mode the sidebar uses a subtle raised BgLeastVisible panel surface
// with BgLessVisible pills/bubbles/cards; in transparent mode background SGR
// is omitted completely; in NoColor mode zero ANSI is emitted.
type Styles struct {
	// Panel canvas & muted framing.
	PanelBG       lipgloss.Style
	ElevatedBG    lipgloss.Style
	LeftDivider   lipgloss.Style
	OverlayBorder lipgloss.Style
	Rule          lipgloss.Style

	// Header chrome.
	HeaderBrand     lipgloss.Style
	HeaderTitle     lipgloss.Style
	HeaderStatus    lipgloss.Style
	HeaderModel     lipgloss.Style
	HeaderRedacted  lipgloss.Style
	HeaderLocal     lipgloss.Style
	HeaderWarn      lipgloss.Style
	HeaderStreaming lipgloss.Style
	HeaderTokens    lipgloss.Style

	// Context pill (header line 2).
	PillSurface lipgloss.Style
	PillBorder  lipgloss.Style
	PillAccent  lipgloss.Style
	PillText    lipgloss.Style
	PillMuted   lipgloss.Style
	PillErr     lipgloss.Style
	PillWarn    lipgloss.Style
	PillPinned  lipgloss.Style

	// Message items.
	UserBar     lipgloss.Style
	UserText    lipgloss.Style
	UserSurface lipgloss.Style

	AssistText lipgloss.Style
	Cancelled  lipgloss.Style
	Spinner    lipgloss.Style

	// Crush-style Thinking / Reasoning block & response footer.
	ThinkingSurface lipgloss.Style
	ThinkingBar     lipgloss.Style
	ThinkingText    lipgloss.Style
	ThinkingHint    lipgloss.Style
	ThinkingFooter  lipgloss.Style
	FooterIcon      lipgloss.Style
	FooterModel     lipgloss.Style
	FooterMeta      lipgloss.Style
	FooterRule      lipgloss.Style

	// Rounded code / action box inside Markdown answers.
	CodeBoxBorder  lipgloss.Style
	CodeBoxSurface lipgloss.Style
	CodeBoxText    lipgloss.Style
	CodeBoxComment lipgloss.Style

	// Tool call pills & action pills.
	ToolSurface     lipgloss.Style
	ToolIconRunning lipgloss.Style
	ToolIconDone    lipgloss.Style
	ToolIconFailed  lipgloss.Style
	ToolName        lipgloss.Style
	ToolMeta        lipgloss.Style
	ToolDetail      lipgloss.Style
	ActionPill      lipgloss.Style

	// Compact error card.
	ErrorSurface lipgloss.Style
	ErrorIcon    lipgloss.Style
	ErrorSummary lipgloss.Style
	ErrorHint    lipgloss.Style
	ErrorDetail  lipgloss.Style

	// Empty state & scrollbar.
	EmptyTitle  lipgloss.Style
	EmptyMuted  lipgloss.Style
	ScrollThumb lipgloss.Style
	ScrollTrack lipgloss.Style

	// Borderless Crush-style multiline editor prompt & hints.
	SendBorderFocused lipgloss.Style
	SendBorderBlurred lipgloss.Style
	SendSurface       lipgloss.Style
	PromptIconFocused lipgloss.Style
	PromptIconBlurred lipgloss.Style
	PromptContFocused lipgloss.Style
	PromptContBlurred lipgloss.Style
	HintKey           lipgloss.Style
	HintDesc          lipgloss.Style
	HintSep           lipgloss.Style

	// Crush-style fullscreen right sidebar sections.
	SidebarSection   lipgloss.Style
	SidebarModelIcon lipgloss.Style
	SidebarModelName lipgloss.Style
	SidebarProvider  lipgloss.Style
	SidebarValue     lipgloss.Style
	SidebarMuted     lipgloss.Style
	SidebarKey       lipgloss.Style
	SidebarDesc      lipgloss.Style
	SidebarErr       lipgloss.Style

	Input textarea.Styles
}

// StylesFromTheme derives all AI sidebar styles strictly from theme roles.
func StylesFromTheme(t theme.Theme) Styles {
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		plainState := textarea.StyleState{
			Base:             plain,
			Text:             plain,
			LineNumber:       plain,
			CursorLineNumber: plain,
			CursorLine:       plain,
			EndOfBuffer:      plain,
			Placeholder:      plain,
			Prompt:           plain,
			Selection:        plain,
		}
		plainInput := textarea.Styles{
			Focused: plainState,
			Blurred: plainState,
			Cursor: textarea.CursorStyle{
				Shape: tea.CursorBar,
				Blink: false,
			},
		}
		return Styles{
			PanelBG:           plain,
			ElevatedBG:        plain,
			LeftDivider:       plain,
			OverlayBorder:     plain,
			Rule:              plain,
			HeaderBrand:       plain,
			HeaderTitle:       plain,
			HeaderStatus:      plain,
			HeaderModel:       plain,
			HeaderRedacted:    plain,
			HeaderLocal:       plain,
			HeaderWarn:        plain,
			HeaderStreaming:   plain,
			HeaderTokens:      plain,
			PillSurface:       plain,
			PillBorder:        plain,
			PillAccent:        plain,
			PillText:          plain,
			PillMuted:         plain,
			PillErr:           plain,
			PillWarn:          plain,
			PillPinned:        plain,
			UserBar:           plain,
			UserText:          plain,
			UserSurface:       plain,
			AssistText:        plain,
			Cancelled:         plain,
			Spinner:           plain,
			ThinkingSurface:   plain,
			ThinkingBar:       plain,
			ThinkingText:      plain,
			ThinkingHint:      plain,
			ThinkingFooter:    plain,
			FooterIcon:        plain,
			FooterModel:       plain,
			FooterMeta:        plain,
			FooterRule:        plain,
			CodeBoxBorder:     plain,
			CodeBoxSurface:    plain,
			CodeBoxText:       plain,
			CodeBoxComment:    plain,
			ToolSurface:       plain,
			ToolIconRunning:   plain,
			ToolIconDone:      plain,
			ToolIconFailed:    plain,
			ToolName:          plain,
			ToolMeta:          plain,
			ToolDetail:        plain,
			ActionPill:        plain,
			ErrorSurface:      plain,
			ErrorIcon:         plain,
			ErrorSummary:      plain,
			ErrorHint:         plain,
			ErrorDetail:       plain,
			EmptyTitle:        plain,
			EmptyMuted:        plain,
			ScrollThumb:       plain,
			ScrollTrack:       plain,
			SendBorderFocused: plain,
			SendBorderBlurred: plain,
			SendSurface:       plain,
			PromptIconFocused: plain,
			PromptIconBlurred: plain,
			PromptContFocused: plain,
			PromptContBlurred: plain,
			HintKey:           plain,
			HintDesc:          plain,
			HintSep:           plain,
			SidebarSection:    plain,
			SidebarModelIcon:  plain,
			SidebarModelName:  plain,
			SidebarProvider:   plain,
			SidebarValue:      plain,
			SidebarMuted:      plain,
			SidebarKey:        plain,
			SidebarDesc:       plain,
			SidebarErr:        plain,
			Input:             plainInput,
		}
	}

	p := t.Palette
	// Match TracePipe's main canvas background (BgBase) so the AI sidebar
	// integrates seamlessly beside the log pane without a mismatched block.
	panelBG := p.BgBase
	elevBG := p.BgLeastVisible
	if elevBG == nil {
		elevBG = panelBG
	}

	onPanel := func(fg color.Color) lipgloss.Style {
		return t.On(fg, panelBG)
	}
	onElev := func(fg color.Color) lipgloss.Style {
		return t.On(fg, elevBG)
	}

	// Crush-style borderless multiline textarea: green focused prompt "  > "
	// with subtle "::: " continuation markers on the matching BgBase canvas
	// (no box border around the message editor, zero bg SGR in transparent).
	inputStyles := textarea.Styles{
		Focused: textarea.StyleState{
			Base:             t.Bg(panelBG),
			Text:             onPanel(p.FgBase),
			LineNumber:       onPanel(p.FgMostSubtle),
			CursorLineNumber: onPanel(p.FgSubtle),
			CursorLine:       onPanel(p.FgBase),
			EndOfBuffer:      t.Bg(panelBG),
			Placeholder:      onPanel(p.FgMostSubtle),
			Prompt:           onPanel(p.Success).Bold(true),
			Selection:        t.On(p.FgBase, p.Primary),
		},
		Blurred: textarea.StyleState{
			Base:             t.Bg(panelBG),
			Text:             onPanel(p.FgSubtle),
			LineNumber:       onPanel(p.FgMostSubtle),
			CursorLineNumber: onPanel(p.FgMostSubtle),
			CursorLine:       onPanel(p.FgSubtle),
			EndOfBuffer:      t.Bg(panelBG),
			Placeholder:      onPanel(p.FgMostSubtle),
			Prompt:           onPanel(p.FgMoreSubtle),
			Selection:        t.On(p.FgBase, p.Primary),
		},
		Cursor: textarea.CursorStyle{
			Color: p.Secondary,
			Shape: tea.CursorBar,
			Blink: false,
		},
	}

	return Styles{
		PanelBG:           t.Bg(panelBG),
		ElevatedBG:        t.Bg(elevBG),
		LeftDivider:       onPanel(p.Separator),
		OverlayBorder:     onPanel(p.Separator),
		Rule:              onPanel(p.Separator),
		HeaderBrand:       onPanel(p.Primary).Bold(true),
		HeaderTitle:       onPanel(p.Secondary).Bold(true),
		HeaderStatus:      onPanel(p.FgMoreSubtle),
		HeaderModel:       onPanel(p.FgSubtle),
		HeaderRedacted:    onPanel(p.Success).Bold(true),
		HeaderLocal:       onPanel(p.Info).Bold(true),
		HeaderWarn:        onPanel(p.Warning).Bold(true),
		HeaderStreaming:   onPanel(p.Secondary).Bold(true),
		HeaderTokens:      onPanel(p.FgMostSubtle),
		PillSurface:       t.Bg(elevBG),
		PillBorder:        onPanel(p.Separator),
		PillAccent:        onElev(p.Accent).Bold(true),
		PillText:          onElev(p.FgBase),
		PillMuted:         onElev(p.FgMoreSubtle),
		PillErr:           onElev(p.Destructive).Bold(true),
		PillWarn:          onElev(p.Warning).Bold(true),
		PillPinned:        onElev(p.Warning).Bold(true),
		UserBar:           onPanel(p.Primary).Bold(true),
		UserText:          onPanel(p.FgBase),
		UserSurface:       t.Bg(panelBG),
		AssistText:        onPanel(p.FgBase),
		Cancelled:         onPanel(p.Warning).Italic(true),
		Spinner:           onPanel(p.Secondary).Bold(true),
		ThinkingSurface:   t.Bg(elevBG),
		ThinkingBar:       onElev(p.Separator),
		ThinkingText:      onElev(p.FgMoreSubtle).Italic(true),
		ThinkingHint:      onElev(p.FgMostSubtle),
		ThinkingFooter:    onPanel(p.FgMostSubtle),
		FooterIcon:        onPanel(p.FgMoreSubtle),
		FooterModel:       onPanel(p.FgSubtle),
		FooterMeta:        onPanel(p.FgMostSubtle),
		FooterRule:        onPanel(p.Separator),
		CodeBoxBorder:     onPanel(p.Separator),
		CodeBoxSurface:    t.Bg(elevBG),
		CodeBoxText:       onElev(p.Accent),
		CodeBoxComment:    onElev(p.FgMoreSubtle),
		ToolSurface:       t.Bg(elevBG),
		ToolIconRunning:   onElev(p.Secondary).Bold(true),
		ToolIconDone:      onElev(p.Success).Bold(true),
		ToolIconFailed:    onElev(p.Destructive).Bold(true),
		ToolName:          onElev(p.FgBase),
		ToolMeta:          onElev(p.FgMoreSubtle),
		ToolDetail:        onPanel(p.FgMoreSubtle),
		ActionPill:        onElev(p.Info),
		ErrorSurface:      t.Bg(elevBG),
		ErrorIcon:         onElev(p.Destructive).Bold(true),
		ErrorSummary:      onElev(p.Destructive).Bold(true),
		ErrorHint:         onElev(p.FgMoreSubtle),
		ErrorDetail:       onPanel(p.FgMoreSubtle),
		EmptyTitle:        onPanel(p.FgSubtle).Bold(true),
		EmptyMuted:        onPanel(p.FgMostSubtle),
		ScrollThumb:       onPanel(p.Secondary),
		ScrollTrack:       onPanel(p.Separator),
		SendBorderFocused: onPanel(p.Primary),
		SendBorderBlurred: onPanel(p.Separator),
		SendSurface:       t.Bg(panelBG),
		PromptIconFocused: onPanel(p.Success).Bold(true),
		PromptIconBlurred: onPanel(p.FgMoreSubtle),
		PromptContFocused: onPanel(p.FgMostSubtle),
		PromptContBlurred: onPanel(p.FgMostSubtle),
		HintKey:           onPanel(p.FgSubtle),
		HintDesc:          onPanel(p.FgMostSubtle),
		HintSep:           onPanel(p.Separator),
		SidebarSection:    onPanel(p.FgSubtle).Bold(true),
		SidebarModelIcon:  onPanel(p.Secondary).Bold(true),
		SidebarModelName:  onPanel(p.FgBase).Bold(true),
		SidebarProvider:   onPanel(p.FgMoreSubtle),
		SidebarValue:      onPanel(p.FgBase),
		SidebarMuted:      onPanel(p.FgMoreSubtle),
		SidebarKey:        onPanel(p.FgSubtle),
		SidebarDesc:       onPanel(p.FgMostSubtle),
		SidebarErr:        onPanel(p.Destructive).Bold(true),
		Input:             inputStyles,
	}
}

func themeCacheKey(t theme.Theme) string {
	return fmt.Sprintf("%s|%t|%t|%t|%t", t.Name(), t.IsDark(), t.IsASCII(), t.IsTransparent(), t.IsNoColor())
}

func colorHex(c color.Color) string {
	if c == nil {
		return ""
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("#%02x%02x%02x", uint8(r>>8), uint8(g>>8), uint8(b>>8))
}
