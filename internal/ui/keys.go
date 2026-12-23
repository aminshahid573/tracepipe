package ui

import "charm.land/bubbles/v2/key"

// KeyMap holds root-level key bindings for the TracePipe TUI.
type KeyMap struct {
	Up           key.Binding
	Down         key.Binding
	HalfPageUp   key.Binding
	HalfPageDown key.Binding
	PageUp       key.Binding
	PageDown     key.Binding
	GotoTop      key.Binding
	GotoBottom   key.Binding
	Pause        key.Binding
	Search       key.Binding
	ToggleRegex  key.Binding
	ToggleDebug  key.Binding
	ToggleInfo   key.Binding
	ToggleWarn   key.Binding
	ToggleError  key.Binding
	ErrorsOnly   key.Binding
	Confirm      key.Binding
	Back         key.Binding
	ForceQuit    key.Binding
	Quit         key.Binding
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
		Pause: key.NewBinding(
			key.WithKeys("space"),
			key.WithHelp("space", "pause/resume"),
		),
		Search: key.NewBinding(
			key.WithKeys("/"),
			key.WithHelp("/", "search"),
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
		Confirm: key.NewBinding(
			key.WithKeys("enter"),
			key.WithHelp("enter", "apply"),
		),
		Back: key.NewBinding(
			key.WithKeys("esc"),
			key.WithHelp("esc", "back/clear"),
		),
		ForceQuit: key.NewBinding(
			key.WithKeys("ctrl+c"),
			key.WithHelp("ctrl+c", "quit"),
		),
		Quit: key.NewBinding(
			key.WithKeys("q", "ctrl+c"),
			key.WithHelp("q/ctrl+c", "quit"),
		),
	}
}
