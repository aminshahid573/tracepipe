package ui

import (
	"strings"

	"charm.land/bubbles/v2/key"

	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

// KeyMap holds root-level key bindings for the TracePipe TUI.
type KeyMap struct {
	Up              key.Binding
	Down            key.Binding
	HalfPageUp      key.Binding
	HalfPageDown    key.Binding
	PageUp          key.Binding
	PageDown        key.Binding
	GotoTop         key.Binding
	GotoBottom      key.Binding
	NextError       key.Binding
	PrevError       key.Binding
	MouseScroll     key.Binding
	MouseSelect     key.Binding
	Pause           key.Binding
	Search          key.Binding
	FilterExpr      key.Binding
	ToggleRegex     key.Binding
	ToggleDebug     key.Binding
	ToggleInfo      key.Binding
	ToggleWarn      key.Binding
	ToggleError     key.Binding
	ErrorsOnly      key.Binding
	ServicePicker   key.Binding
	TracePivot      key.Binding
	Waterfall       key.Binding
	ToggleHeatmap   key.Binding
	ToggleAI        key.Binding
	ScrubLeft       key.Binding
	ScrubRight      key.Binding
	Context         key.Binding
	CopyLine        key.Binding
	CopyTrace       key.Binding
	Export          key.Binding
	PinField        key.Binding
	MarkTrace       key.Binding
	DiffTraces      key.Binding
	Confirm         key.Binding
	ToggleRaw       key.Binding
	ScrollLeft      key.Binding
	ScrollRight     key.Binding
	ScrollLineStart key.Binding
	ScrollLineEnd   key.Binding
	Back            key.Binding
	CommandPalette  key.Binding
	Help            key.Binding
	ForceQuit       key.Binding
	Quit            key.Binding
}

// DefaultKeyMap returns the default root key bindings.
func DefaultKeyMap() KeyMap {
	return KeyMap{
		Up: key.NewBinding(
			key.WithKeys("k", "up"),
			key.WithHelp("k/↑", "up"),
		),
		Down: key.NewBinding(
			key.WithKeys("j", "down"),
			key.WithHelp("j/↓", "down"),
		),
		HalfPageUp: key.NewBinding(
			key.WithKeys("ctrl+u"),
			key.WithHelp("ctrl+u", "½ page up"),
		),
		HalfPageDown: key.NewBinding(
			key.WithKeys("ctrl+d"),
			key.WithHelp("ctrl+d", "½ page down"),
		),
		PageUp: key.NewBinding(
			key.WithKeys("pgup"),
			key.WithHelp("pgup", "page up"),
		),
		PageDown: key.NewBinding(
			key.WithKeys("pgdown"),
			key.WithHelp("pgdn", "page down"),
		),
		GotoTop: key.NewBinding(
			key.WithKeys("g", "home"),
			key.WithHelp("g/home", "top"),
		),
		GotoBottom: key.NewBinding(
			key.WithKeys("G", "end"),
			key.WithHelp("G/end", "bottom"),
		),
		NextError: key.NewBinding(
			key.WithKeys("n"),
			key.WithHelp("n", "next error"),
		),
		PrevError: key.NewBinding(
			key.WithKeys("N", "shift+n"),
			key.WithHelp("N", "prev error"),
		),
		MouseScroll: key.NewBinding(
			key.WithKeys("wheel"),
			key.WithHelp("wheel", "scroll"),
		),
		MouseSelect: key.NewBinding(
			key.WithKeys("click"),
			key.WithHelp("click", "select row"),
		),
		Pause: key.NewBinding(
			key.WithKeys("space"),
			key.WithHelp("space", "pause/resume"),
		),
		Search: key.NewBinding(
			key.WithKeys("/"),
			key.WithHelp("/", "search"),
		),
		FilterExpr: key.NewBinding(
			key.WithKeys("f"),
			key.WithHelp("f", "filter expr"),
		),
		ToggleRegex: key.NewBinding(
			key.WithKeys("ctrl+r"),
			key.WithHelp("ctrl+r", "toggle regex"),
		),
		ToggleDebug: key.NewBinding(
			key.WithKeys("1"),
			key.WithHelp("1", "toggle debug"),
		),
		ToggleInfo: key.NewBinding(
			key.WithKeys("2"),
			key.WithHelp("2", "toggle info"),
		),
		ToggleWarn: key.NewBinding(
			key.WithKeys("3"),
			key.WithHelp("3", "toggle warn"),
		),
		ToggleError: key.NewBinding(
			key.WithKeys("4"),
			key.WithHelp("4", "toggle error"),
		),
		ErrorsOnly: key.NewBinding(
			key.WithKeys("e"),
			key.WithHelp("e", "errors only"),
		),
		ServicePicker: key.NewBinding(
			key.WithKeys("s"),
			key.WithHelp("s", "services"),
		),
		TracePivot: key.NewBinding(
			key.WithKeys("t"),
			key.WithHelp("t", "isolate trace"),
		),
		Waterfall: key.NewBinding(
			key.WithKeys("w"),
			key.WithHelp("w", "waterfall"),
		),
		ToggleHeatmap: key.NewBinding(
			key.WithKeys("h"),
			key.WithHelp("h", "heatmap"),
		),
		ToggleAI: key.NewBinding(
			key.WithKeys("a"),
			key.WithHelp("a", "AI assistant"),
		),
		ScrubLeft: key.NewBinding(
			key.WithKeys("left"),
			key.WithHelp("←", "scrub left"),
		),
		ScrubRight: key.NewBinding(
			key.WithKeys("right"),
			key.WithHelp("→", "scrub right"),
		),
		Context: key.NewBinding(
			key.WithKeys("c"),
			key.WithHelp("c", "context (±5)"),
		),
		CopyLine: key.NewBinding(
			key.WithKeys("y"),
			key.WithHelp("y", "copy line"),
		),
		CopyTrace: key.NewBinding(
			key.WithKeys("Y", "shift+y"),
			key.WithHelp("Y", "copy trace"),
		),
		Export: key.NewBinding(
			key.WithKeys("x"),
			key.WithHelp("x", "export jsonl"),
		),
		PinField: key.NewBinding(
			key.WithKeys("p"),
			key.WithHelp("p", "pin field"),
		),
		MarkTrace: key.NewBinding(
			key.WithKeys("m"),
			key.WithHelp("m", "mark trace"),
		),
		DiffTraces: key.NewBinding(
			key.WithKeys("d"),
			key.WithHelp("d", "diff traces"),
		),
		Confirm: key.NewBinding(
			key.WithKeys("enter"),
			key.WithHelp("enter", "inspect / apply"),
		),
		ToggleRaw: key.NewBinding(
			key.WithKeys("r", "tab"),
			key.WithHelp("r/tab", "raw / JSON"),
		),
		ScrollLeft: key.NewBinding(
			key.WithKeys("h", "left"),
			key.WithHelp("h/←", "scroll left"),
		),
		ScrollRight: key.NewBinding(
			key.WithKeys("l", "right"),
			key.WithHelp("l/→", "scroll right"),
		),
		ScrollLineStart: key.NewBinding(
			key.WithKeys("0"),
			key.WithHelp("0", "line start"),
		),
		ScrollLineEnd: key.NewBinding(
			key.WithKeys("$"),
			key.WithHelp("$", "line end"),
		),
		Back: key.NewBinding(
			key.WithKeys("esc"),
			key.WithHelp("esc", "back/clear"),
		),
		CommandPalette: key.NewBinding(
			key.WithKeys("ctrl+p"),
			key.WithHelp("ctrl+p", "commands"),
		),
		Help: key.NewBinding(
			key.WithKeys("?"),
			key.WithHelp("?", "help"),
		),
		ForceQuit: key.NewBinding(
			key.WithKeys("ctrl+c"),
			key.WithHelp("ctrl+c", "quit"),
		),
		Quit: key.NewBinding(
			key.WithKeys("q"),
			key.WithHelp("q", "quit"),
		),
	}
}

// HelpSections builds the help overlay sections directly from KeyMap bindings
// using default Unicode icons so help documentation stays in sync with active
// key bindings.
func (k KeyMap) HelpSections() []overlays.HelpSection {
	return k.HelpSectionsForIcons(theme.UnicodeIcons())
}

// HelpSectionsForIcons builds the help overlay sections with symbols adapted
// to ic (Unicode or ASCII fallback).
func (k KeyMap) HelpSectionsForIcons(ic theme.Icons) []overlays.HelpSection {
	repl := strings.NewReplacer(
		"↑", ic.ArrowUp,
		"↓", ic.ArrowDown,
		"←", ic.ArrowLeft,
		"→", ic.ArrowRight,
		"½", ic.Half,
		"±", ic.PlusMinus,
	)
	collect := func(bindings ...key.Binding) []overlays.HelpItem {
		items := make([]overlays.HelpItem, 0, len(bindings))
		for _, b := range bindings {
			if !b.Enabled() {
				continue
			}
			h := b.Help()
			if h.Key == "" && h.Desc == "" {
				continue
			}
			items = append(items, overlays.HelpItem{
				Key:  repl.Replace(h.Key),
				Desc: repl.Replace(h.Desc),
			})
		}
		return items
	}

	return []overlays.HelpSection{
		{
			Title: "Navigation",
			Items: collect(
				k.Down,
				k.Up,
				k.HalfPageDown,
				k.HalfPageUp,
				k.PageDown,
				k.PageUp,
				k.GotoTop,
				k.GotoBottom,
				k.NextError,
				k.PrevError,
				k.MouseScroll,
				k.MouseSelect,
			),
		},
		{
			Title: "Stream & Filters",
			Items: collect(
				k.Pause,
				k.Search,
				k.Confirm,
				k.ToggleRegex,
				k.ToggleDebug,
				k.ToggleInfo,
				k.ToggleWarn,
				k.ToggleError,
				k.ErrorsOnly,
				k.TracePivot,
				k.Waterfall,
				k.ToggleHeatmap,
				k.ToggleAI,
				k.ScrubLeft,
				k.ScrubRight,
				k.FilterExpr,
				k.Context,
				k.ServicePicker,
				k.CopyLine,
				k.CopyTrace,
				k.Export,
				k.PinField,
				k.MarkTrace,
				k.DiffTraces,
				k.Back,
			),
		},
		{
			Title: "Inspector",
			Items: collect(
				k.ToggleRaw,
				k.ScrollLeft,
				k.ScrollRight,
				k.ScrollLineStart,
				k.ScrollLineEnd,
			),
		},
		{
			Title: "General",
			Items: collect(
				k.CommandPalette,
				k.Help,
				k.Quit,
				k.ForceQuit,
			),
		},
	}
}
