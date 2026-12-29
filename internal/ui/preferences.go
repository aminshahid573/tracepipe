package ui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

// ConfigSavedMsg delivers the result of an asynchronous config.toml write
// executed via tea.Cmd for generation Gen.
type ConfigSavedMsg struct {
	Gen  uint64
	Path string
	Err  error
}

// PreferencesOpen reports whether the floating Preferences modal is visible.
func (m Model) PreferencesOpen() bool { return m.preferencesOpen }

// Preferences returns a value copy of the Preferences overlay model.
func (m Model) Preferences() overlays.Preferences { return m.preferences }

// ContextRadius returns the active ±N line radius used by context view.
func (m Model) ContextRadius() int {
	if m.contextRadius < config.MinContextRadius || m.contextRadius > config.MaxContextRadius {
		return config.DefaultContextRadius
	}
	return m.contextRadius
}

// TimeZone returns the active table time display preference (Local or UTC).
func (m Model) TimeZone() config.TimeZone {
	if m.timeZone == config.TimeZoneUTC {
		return config.TimeZoneUTC
	}
	return config.TimeZoneLocal
}

// SavedTheme returns the canonical theme ID persisted in config.toml (or ""
// when auto light/dark detection is used).
func (m Model) SavedTheme() string { return m.savedTheme }

// Transparent reports whether background color SGR emission is disabled.
func (m Model) Transparent() bool { return m.transparent }

// OpenPreferences opens the session Preferences modal and snapshots the
// current values so pressing esc restores them without writing config.toml.
func (m *Model) OpenPreferences() {
	if m.preferencesOpen {
		return
	}
	m.prefPrevRadius = m.ContextRadius()
	m.prefPrevTimeZone = m.TimeZone()
	m.prefPrevTransparent = m.transparent
	m.preferencesOpen = true
	m.preferences.SetSize(m.width, m.height)
	m.preferences.Open(m.prefPrevRadius, m.prefPrevTimeZone, m.prefPrevTransparent)
}

func (m *Model) cancelPreferences() {
	m.preferencesOpen = false
	m.setContextRadius(m.prefPrevRadius)
	m.setTimeZone(m.prefPrevTimeZone)
	m.setTransparent(m.prefPrevTransparent)
}

func (m *Model) commitPreferences() tea.Cmd {
	m.preferencesOpen = false
	m.setContextRadius(m.preferences.ContextRadius())
	m.setTimeZone(m.preferences.TimeZone())
	m.setTransparent(m.preferences.Transparent())
	return m.saveConfig()
}

func (m *Model) previewPreferences() {
	m.setContextRadius(m.preferences.ContextRadius())
	m.setTimeZone(m.preferences.TimeZone())
	m.setTransparent(m.preferences.Transparent())
}

func (m *Model) setTransparent(transparent bool) {
	if m.transparent == transparent {
		return
	}
	m.transparent = transparent
	m.setTheme(m.theme.WithTransparent(transparent))
}

func (m *Model) toggleTransparent() tea.Cmd {
	m.setTransparent(!m.transparent)
	return m.saveConfig()
}

func (m *Model) setContextRadius(radius int) {
	clamped := config.ClampContextRadius(radius)
	if clamped == m.contextRadius {
		return
	}
	m.contextRadius = clamped
	m.refreshContextHelpBinding()
	if m.contextActive() {
		m.syncFromStore()
	}
}

func (m *Model) setTimeZone(tz config.TimeZone) {
	parsed, ok := config.ParseTimeZone(string(tz))
	if !ok {
		parsed = config.TimeZoneLocal
	}
	m.timeZone = parsed
	loc := parsed.Location()
	m.table.SetLocation(loc)
	m.heatmap.comp.SetLocation(loc)
}

func (m *Model) refreshContextHelpBinding() {
	m.keys.Context.SetHelp("c", fmt.Sprintf("context (±%d)", m.ContextRadius()))
	m.help.SetSections(m.keys.HelpSectionsForIcons(m.theme.Icons))
}

func (m Model) updatePreferencesKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Quit):
		return m.openQuitDialog()

	case key.Matches(msg, m.keys.Help):
		m.helpOpen = true
		m.help.SetSize(m.width, m.height)
		m.help.ResetScroll()
		return m, nil

	case key.Matches(msg, m.keys.Back):
		m.cancelPreferences()
		return m, nil

	case key.Matches(msg, m.keys.Confirm):
		if m.preferences.Cursor() == overlays.PrefRowReset {
			m.preferences.ResetToDefaults()
			m.previewPreferences()
		}
		return m, m.commitPreferences()
	}

	switch msg.String() {
	case "up", "k", "ctrl+k":
		m.preferences.MoveUp()
		return m, nil
	case "down", "j", "ctrl+j", "ctrl+n":
		m.preferences.MoveDown()
		return m, nil
	case "left", "h", "-":
		if m.preferences.AdjustLeft() {
			m.previewPreferences()
		}
		return m, nil
	case "right", "l", "+", "=":
		if m.preferences.AdjustRight() {
			m.previewPreferences()
		}
		return m, nil
	case "space":
		if m.preferences.Activate() {
			m.previewPreferences()
		}
		return m, nil
	case "r":
		if m.preferences.ResetToDefaults() {
			m.previewPreferences()
		}
		return m, nil
	case "ctrl+p":
		return m, nil
	}

	return m, nil
}

func (m Model) currentPersistedConfig() config.Config {
	return config.Config{
		Theme:         m.savedTheme,
		ContextRadius: m.ContextRadius(),
		TimeZone:      m.TimeZone(),
		Transparent:   m.transparent,
		AI:            m.persistedAIConfig(),
	}
}

func (m *Model) saveConfig() tea.Cmd {
	m.configSaveGen++
	gen := m.configSaveGen
	cfg := m.currentPersistedConfig()
	return saveConfigCmd(m.ctx, m.configPath, cfg, gen)
}

func saveConfigCmd(ctx context.Context, path string, cfg config.Config, gen uint64) tea.Cmd {
	return func() tea.Msg {
		if ctx != nil && ctx.Err() != nil {
			return nil
		}
		target := strings.TrimSpace(path)
		if target == "" {
			resolved, err := config.DefaultPath()
			if err != nil {
				return ConfigSavedMsg{Gen: gen, Err: err}
			}
			target = resolved
		}
		err := config.Save(target, cfg)
		if ctx != nil && ctx.Err() != nil {
			return nil
		}
		return ConfigSavedMsg{
			Gen:  gen,
			Path: target,
			Err:  err,
		}
	}
}

func (m Model) handleConfigSaved(msg ConfigSavedMsg) (tea.Model, tea.Cmd) {
	if m.quitting || msg.Gen != m.configSaveGen {
		return m, nil
	}
	if msg.Err != nil {
		return m, m.setTimedNotice(fmt.Sprintf("Could not save preferences: %s", sanitizeInline(msg.Err.Error())))
	}
	return m, nil
}
