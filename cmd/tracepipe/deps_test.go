package main

// Pin Charm v2 UI dependencies during M1 before UI packages exist.
// Remove each blank import once real code imports that library.
import (
	_ "charm.land/bubbles/v2"
	_ "charm.land/bubbletea/v2"
	_ "charm.land/lipgloss/v2"
)
