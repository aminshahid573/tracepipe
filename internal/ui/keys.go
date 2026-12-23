package ui

import "charm.land/bubbles/v2/key"

// KeyMap holds root-level key bindings for the TracePipe TUI.
type KeyMap struct {
	Quit key.Binding
}

// DefaultKeyMap returns the default root key bindings.
func DefaultKeyMap() KeyMap {
	return KeyMap{
		Quit: key.NewBinding(
			key.WithKeys("q", "ctrl+c"),
			key.WithHelp("q/ctrl+c", "quit"),
		),
	}
}
