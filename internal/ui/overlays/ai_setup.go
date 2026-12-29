package overlays

import (
	"fmt"
	"os"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	aiSetupMaxWidth  = 64
	aiSetupMaxHeight = 14
)

// AISetup is a clean, single-focus Crush-style credential / endpoint modal
// modeled on Crush's dialog/api_key_input.go:
//   - For cloud providers (OpenAI, Gemini, Anthropic, OpenRouter): prompts for
//     an "$ENV_VAR" template (strictly rejecting plaintext API keys) with live
//     env-var set/unset status.
//   - For local providers (Ollama, LM Studio): prompts for the OpenAI-compatible
//     endpoint URL (pre-filled with http://localhost:11434/v1 or :1234/v1).
type AISetup struct {
	termW int
	termH int
	theme theme.Theme

	provider   ai.ProviderSpec
	model      string
	configPath string
	persist    bool
	redact     *bool

	input   textinput.Model
	errText string
	getenv  func(string) string

	okStyle   lipgloss.Style
	warnStyle lipgloss.Style
	errStyle  lipgloss.Style
}

// NewAISetupWithTheme creates a Crush-style AISetup dialog styled with t.
func NewAISetupWithTheme(t theme.Theme, getenv func(string) string) AISetup {
	if getenv == nil {
		getenv = os.Getenv
	}
	ti := textinput.New()
	ti.Prompt = "> "
	ti.CharLimit = 256
	ti.SetVirtualCursor(false)

	s := AISetup{
		input:   ti,
		persist: true,
		getenv:  getenv,
	}
	s.SetTheme(t)
	return s
}

// SetTheme updates the dialog's cached theme and input styles.
func (s *AISetup) SetTheme(t theme.Theme) {
	s.theme = t
	s.input.SetStyles(t.Dialog.PaletteInput)
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		s.okStyle = plain
		s.warnStyle = plain
		s.errStyle = plain
		return
	}
	p := t.Palette
	s.okStyle = t.On(p.Success, p.BgBase).Bold(true)
	s.warnStyle = t.On(p.Warning, p.BgBase).Bold(true)
	s.errStyle = t.On(p.Destructive, p.BgBase).Bold(true)
}

// SetGetenv overrides environment lookups for testing.
func (s *AISetup) SetGetenv(fn func(string) string) {
	if fn != nil {
		s.getenv = fn
	}
}

// SetSize updates the host terminal dimensions.
func (s *AISetup) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	s.termW = termW
	s.termH = termH
}

// Open initializes the focused credential/endpoint dialog for target provider
// and model.
func (s *AISetup) Open(cfg ai.Config, configPath string) tea.Cmd {
	spec, ok := ai.LookupProvider(string(cfg.Provider))
	if !ok {
		all := ai.SupportedProviders()
		if len(all) > 0 {
			spec = all[0]
		}
	}
	s.provider = spec
	s.model = strings.TrimSpace(cfg.Model)
	if s.model == "" {
		s.model = spec.DefaultModel
	}
	s.configPath = strings.TrimSpace(configPath)
	s.persist = true
	s.redact = cfg.Redact
	s.errText = ""

	if spec.DefaultLocal {
		s.input.Placeholder = spec.DefaultBaseURL
		u := strings.TrimSpace(cfg.BaseURL)
		if u == "" {
			u = spec.DefaultBaseURL
		}
		s.input.SetValue(u)
	} else {
		s.input.Placeholder = spec.DefaultAPIKeyEnv
		env := strings.TrimSpace(cfg.APIKeyEnv)
		if env == "" {
			env = spec.DefaultAPIKeyEnv
		}
		s.input.SetValue(env)
	}
	s.input.CursorEnd()
	return s.input.Focus()
}

// Close blurs the input.
func (s *AISetup) Close() {
	s.input.Blur()
}

// Provider returns the provider being configured.
func (s AISetup) Provider() ai.ProviderSpec { return s.provider }

// Model returns the target model ID.
func (s AISetup) Model() string { return s.model }

// Persist reports whether config.toml [ai] persistence is enabled.
func (s AISetup) Persist() bool { return s.persist }

// ErrorText returns the current inline validation error, if any.
func (s AISetup) ErrorText() string { return s.errText }

// UpdateInput forwards a Bubble Tea message (KeyPressMsg or PasteMsg) to the
// focused input.
func (s *AISetup) UpdateInput(msg tea.Msg) tea.Cmd {
	s.errText = ""
	var cmd tea.Cmd
	s.input, cmd = s.input.Update(msg)
	return cmd
}

// BuildConfig builds an ai.Config from the current single-input value.
func (s AISetup) BuildConfig() ai.Config {
	cfg := ai.Config{
		Provider: s.provider.ID,
		Model:    s.model,
		Redact:   s.redact,
	}
	val := strings.TrimSpace(s.input.Value())
	if s.provider.DefaultLocal {
		cfg.BaseURL = val
	} else {
		cfg.APIKeyEnv = val
	}
	return cfg
}

// Validate validates the input strictly against ai.Config rules (rejecting
// plaintext API keys and invalid URLs).
func (s *AISetup) Validate() (ai.Config, error) {
	cfg := s.BuildConfig()
	if err := cfg.Validate(s.getenv); err != nil {
		s.errText = ingest.StripControl(err.Error())
		return cfg, err
	}
	s.errText = ""
	return cfg, nil
}

// Render builds the centered Crush-style single-focus setup dialog matching
// Crush's dialog/api_key_input.go chrome.
func (s AISetup) Render() (string, int, int, *tea.Cursor) {
	if s.termW <= 0 || s.termH <= 0 {
		return "", 0, 0, nil
	}

	naturalH := 5
	if s.errText != "" {
		naturalH++
	}
	lay := ComputeDialogLayout(s.termW, s.termH, aiSetupMaxWidth, aiSetupMaxHeight, naturalH, true, true)
	if lay.BodyW <= 0 || lay.BodyH <= 0 {
		return "", 0, 0, nil
	}

	ds := s.theme.Dialog
	ic := s.theme.Icons
	blank := ds.Surface.Render(strings.Repeat(" ", lay.BodyW))

	// Title follows Crush's exact api_key_input dialogTitle pattern.
	title := fmt.Sprintf("Enter your %s Key Env", s.provider.DisplayName)
	if s.provider.DefaultLocal {
		title = fmt.Sprintf("Configure %s Endpoint", s.provider.DisplayName)
	}
	if s.errText != "" {
		if s.provider.DefaultLocal {
			title = fmt.Sprintf("Invalid %s Endpoint", s.provider.DisplayName)
		} else {
			title = fmt.Sprintf("Invalid %s Key Env", s.provider.DisplayName)
		}
	}

	// Build single clean input row with live env/local status badge.
	statusBadge := ""
	statusStyle := ds.MutedText
	val := strings.TrimSpace(s.input.Value())
	if s.provider.DefaultLocal {
		if val != "" {
			statusBadge = "local"
			statusStyle = s.okStyle
		}
	} else if val != "" {
		if envName, err := ai.ParseAPIKeyEnvTemplate(val); err != nil {
			statusBadge = "use $ENV"
			statusStyle = s.errStyle
		} else if strings.TrimSpace(s.getenv(envName)) != "" {
			if s.theme.IsASCII() {
				statusBadge = "* set"
			} else {
				statusBadge = "✓ set"
			}
			statusStyle = s.okStyle
		} else {
			statusBadge = "unset"
			statusStyle = s.warnStyle
		}
	}

	ti := s.input
	promptW := lipgloss.Width(ti.Prompt)
	badgeW := 0
	if statusBadge != "" && lay.InputW >= 24 {
		badgeW = lipgloss.Width(statusBadge) + 2
	} else {
		statusBadge = ""
	}

	inAvail := lay.InputW - badgeW
	var inputLine string
	var inputCur *tea.Cursor
	if inAvail > promptW+1 {
		ti.SetWidth(inAvail - promptW - 1)
		inView := ti.View()
		if w := lipgloss.Width(inView); w < inAvail {
			inView += ds.Surface.Render(strings.Repeat(" ", inAvail-w))
		}
		if statusBadge != "" {
			inView += ds.Surface.Render("  ") + statusStyle.Render(statusBadge)
		}
		inputLine = padSetupLine(inView, lay.InputW, ds.Surface)
		inputCur = ti.Cursor()
	} else {
		inputLine = padSetupLine(ds.PrimaryText.Render(ic.Truncate(ti.Prompt+ti.Value(), lay.InputW)), lay.InputW, ds.Surface)
	}

	// Muted Crush-style explanatory notes below the input.
	body := make([]string, 0, naturalH)
	if s.errText != "" {
		icon := "✗ "
		if s.theme.IsASCII() {
			icon = "! "
		}
		body = append(body, padSetupLine(s.errStyle.Render(" "+ic.Truncate(icon+s.errText, lay.BodyW-2)), lay.BodyW, ds.Surface))
	}

	if s.provider.DefaultLocal {
		body = append(body, padSetupLine(ds.SecondaryText.Render(" "+ic.Truncate("OpenAI-compatible local server (no API key needed).", lay.BodyW-2)), lay.BodyW, ds.Surface))
	} else {
		body = append(body, padSetupLine(ds.SecondaryText.Render(" "+ic.Truncate("Environment variable template only (never plaintext keys).", lay.BodyW-2)), lay.BodyW, ds.Surface))
	}
	body = append(body, blank)
	body = append(body, padSetupLine(ds.MutedText.Render(" "+ic.Truncate("This will be written to your TracePipe configuration:", lay.BodyW-2)), lay.BodyW, ds.Surface))
	cfgDisplay := s.configPath
	if cfgDisplay == "" {
		cfgDisplay = "~/.config/tracepipe/config.toml [ai]"
	}
	body = append(body, padSetupLine(ds.MutedText.Render(" "+ic.Truncate(cfgDisplay, lay.BodyW-2)), lay.BodyW, ds.Surface))

	if len(body) > lay.BodyH {
		body = body[:lay.BodyH]
	}
	for len(body) < lay.BodyH {
		body = append(body, blank)
	}

	hints := []Hint{
		{Key: "enter", Desc: "submit"},
		{Key: "esc", Desc: "back"},
	}

	return RenderDialog(s.theme, lay, DialogSpec{
		Title:       title,
		TitleInfo:   s.model,
		InputLine:   inputLine,
		InputCursor: inputCur,
		BodyLines:   body,
		Hints:       hints,
		MaxWidth:    aiSetupMaxWidth,
		MaxHeight:   aiSetupMaxHeight,
	})
}

// PlainText returns a compact fallback representation before WindowSizeMsg.
func (s AISetup) PlainText() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Configure %s (%s)\n", s.provider.DisplayName, s.model)
	fmt.Fprintf(&b, "> %s\n", s.input.Value())
	if s.errText != "" {
		fmt.Fprintf(&b, "error: %s\n", s.errText)
	}
	return b.String()
}

func padSetupLine(rendered string, width int, surface lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	w := lipgloss.Width(rendered)
	if w > width {
		rendered = lipgloss.NewStyle().MaxWidth(width).TabWidth(1).Render(rendered)
		w = lipgloss.Width(rendered)
	}
	if w < width {
		rendered += surface.Render(strings.Repeat(" ", width-w))
	}
	return rendered
}
