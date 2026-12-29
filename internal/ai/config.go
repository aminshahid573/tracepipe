// Package ai provides TracePipe's UI-agnostic AI diagnosis core built on
// charm.land/fantasy, including lazy provider construction, secret/PII
// redaction, prompt-injection framing, context budgeting, and agent streaming.
//
// Package ai never imports Bubble Tea, Bubbles, Lip Gloss, Glamour, or
// internal/ui.
package ai

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
)

// ProviderID identifies a supported AI provider backend.
type ProviderID string

const (
	// ProviderOpenAI targets the OpenAI API.
	ProviderOpenAI ProviderID = "openai"
	// ProviderGoogle targets the Google Gemini API.
	ProviderGoogle ProviderID = "google"
	// ProviderAnthropic targets the Anthropic Messages API.
	ProviderAnthropic ProviderID = "anthropic"
	// ProviderOpenRouter targets the OpenRouter API.
	ProviderOpenRouter ProviderID = "openrouter"
	// ProviderOllama targets a local Ollama OpenAI-compatible endpoint.
	ProviderOllama ProviderID = "ollama"
	// ProviderLMStudio targets a local LM Studio OpenAI-compatible endpoint.
	ProviderLMStudio ProviderID = "lmstudio"
)

const (
	// DefaultOllamaBaseURL is the default OpenAI-compatible endpoint for Ollama.
	DefaultOllamaBaseURL = "http://localhost:11434/v1"
	// DefaultLMStudioBaseURL is the default OpenAI-compatible endpoint for LM Studio.
	DefaultLMStudioBaseURL = "http://localhost:1234/v1"
)

// Locality describes whether requests stay local or leave the machine for a
// remote/cloud provider.
type Locality string

const (
	// LocalityLocal indicates a loopback/local inference server (e.g. Ollama or LM Studio).
	LocalityLocal Locality = "local"
	// LocalityCloud indicates a remote/cloud inference provider.
	LocalityCloud Locality = "cloud"
)

// ProviderSpec describes static metadata and defaults for a supported provider.
type ProviderSpec struct {
	ID               ProviderID
	DisplayName      string
	DefaultLocal     bool
	DefaultBaseURL   string
	DefaultAPIKeyEnv string
	FallbackEnvVars  []string
	DefaultModel     string
	SuggestedModels  []string
}

var providerSpecs = []ProviderSpec{
	{
		ID:               ProviderOpenAI,
		DisplayName:      "OpenAI",
		DefaultLocal:     false,
		DefaultAPIKeyEnv: "$OPENAI_API_KEY",
		DefaultModel:     "gpt-6.2-sol",
		SuggestedModels:  []string{"gpt-6.2-sol", "gpt-6.3-astra", "gpt-6.1-terra", "gpt-6-luna"},
	},
	{
		ID:               ProviderGoogle,
		DisplayName:      "Google Gemini",
		DefaultLocal:     false,
		DefaultAPIKeyEnv: "$GEMINI_API_KEY",
		FallbackEnvVars:  []string{"GOOGLE_API_KEY"},
		DefaultModel:     "gemini-4-neon",
		SuggestedModels:  []string{"gemini-4-neon", "gemini-4-carbon", "gemini-4-hydrogen", "gemini-3.8-flash"},
	},
	{
		ID:               ProviderAnthropic,
		DisplayName:      "Anthropic",
		DefaultLocal:     false,
		DefaultAPIKeyEnv: "$ANTHROPIC_API_KEY",
		DefaultModel:     "claude-sonnet-5-6",
		SuggestedModels:  []string{"claude-sonnet-5-6", "claude-opus-5-6", "claude-haiku-5-5"},
	},
	{
		ID:               ProviderOpenRouter,
		DisplayName:      "OpenRouter",
		DefaultLocal:     false,
		DefaultAPIKeyEnv: "$OPENROUTER_API_KEY",
		DefaultModel:     "anthropic/claude-sonnet-5.6",
		SuggestedModels: []string{
			"anthropic/claude-sonnet-5.6",
			"anthropic/claude-opus-5.6",
			"openai/gpt-6.2-sol",
			"openai/gpt-6.3-astra",
			"google/gemini-4-neon",
			"google/gemini-3.8-flash",
			"nvidia/nemotron-3.5-super-vl:free",
			"prime-intellect/intellect-4:free",
			"langchain/raven-1:free",
		},
	},
	{
		ID:              ProviderOllama,
		DisplayName:     "Ollama",
		DefaultLocal:    true,
		DefaultBaseURL:  DefaultOllamaBaseURL,
		DefaultModel:    "qwen4",
		SuggestedModels: []string{"qwen4", "gemma4", "qwen3-coder", "devstral-small-2", "llama3.3"},
	},
	{
		ID:              ProviderLMStudio,
		DisplayName:     "LM Studio",
		DefaultLocal:    true,
		DefaultBaseURL:  DefaultLMStudioBaseURL,
		DefaultModel:    "local-model",
		SuggestedModels: []string{"local-model"},
	},
}

// SupportedProviders returns a copy of all supported provider specifications in
// deterministic display order.
func SupportedProviders() []ProviderSpec {
	out := make([]ProviderSpec, len(providerSpecs))
	for i, s := range providerSpecs {
		spec := s
		spec.FallbackEnvVars = append([]string(nil), s.FallbackEnvVars...)
		spec.SuggestedModels = append([]string(nil), s.SuggestedModels...)
		out[i] = spec
	}
	return out
}

// LookupProvider returns the ProviderSpec for raw (accepting aliases like
// "gemini" -> "google" or "lm-studio" -> "lmstudio").
func LookupProvider(raw string) (ProviderSpec, bool) {
	id, ok := NormalizeProviderID(raw)
	if !ok {
		return ProviderSpec{}, false
	}
	for _, s := range providerSpecs {
		if s.ID == id {
			spec := s
			spec.FallbackEnvVars = append([]string(nil), s.FallbackEnvVars...)
			spec.SuggestedModels = append([]string(nil), s.SuggestedModels...)
			return spec, true
		}
	}
	return ProviderSpec{}, false
}

// NormalizeProviderID normalizes a user-supplied provider identifier.
func NormalizeProviderID(raw string) (ProviderID, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "openai":
		return ProviderOpenAI, true
	case "google", "gemini":
		return ProviderGoogle, true
	case "anthropic", "claude":
		return ProviderAnthropic, true
	case "openrouter":
		return ProviderOpenRouter, true
	case "ollama":
		return ProviderOllama, true
	case "lmstudio", "lm-studio", "lm_studio":
		return ProviderLMStudio, true
	default:
		return "", false
	}
}

// Config configures a lazy AI provider and model.
//
// APIKeyEnv must be an environment-variable template such as "$OPENAI_API_KEY"
// or "${OPENAI_API_KEY}". Plaintext API keys are rejected so secrets are never
// stored in config files.
type Config struct {
	Provider        ProviderID
	Model           string
	APIKeyEnv       string
	BaseURL         string
	Redact          *bool
	MaxContextBytes int
}

// Metadata describes the effective provider, model, locality, and redaction
// state for display in the TUI header or headless CLI output.
type Metadata struct {
	Provider ProviderID
	Model    string
	Locality Locality
	Local    bool
	Redacted bool
	BaseURL  string
}

// EffectiveProvider returns the normalized ProviderID if valid.
func (c Config) EffectiveProvider() (ProviderID, bool) {
	return NormalizeProviderID(string(c.Provider))
}

// EffectiveModel returns the configured model ID, falling back to the
// provider's default model when omitted.
func (c Config) EffectiveModel() string {
	if m := strings.TrimSpace(c.Model); m != "" {
		return m
	}
	if spec, ok := LookupProvider(string(c.Provider)); ok {
		return spec.DefaultModel
	}
	return ""
}

// EffectiveBaseURL returns the configured base URL, falling back to the
// provider's default base URL (for example Ollama or LM Studio).
func (c Config) EffectiveBaseURL() string {
	if u := strings.TrimSpace(c.BaseURL); u != "" {
		return u
	}
	if spec, ok := LookupProvider(string(c.Provider)); ok {
		return spec.DefaultBaseURL
	}
	return ""
}

// EffectiveContextBudget returns the context byte cap, defaulting to
// DefaultContextBudgetBytes (~32 KB).
func (c Config) EffectiveContextBudget() int {
	if c.MaxContextBytes > 0 {
		return c.MaxContextBytes
	}
	return DefaultContextBudgetBytes
}

// IsLocal reports whether requests for c stay on a local loopback server.
//
// Ollama and LM Studio are local when using their default URL or any loopback
// BaseURL (localhost, *.localhost, 127.0.0.0/8, ::1). If pointed at a remote
// host, IsLocal returns false so cloud redaction engages automatically.
func (c Config) IsLocal() bool {
	spec, ok := LookupProvider(string(c.Provider))
	if !ok || !spec.DefaultLocal {
		return false
	}
	baseURL := c.EffectiveBaseURL()
	if baseURL == "" {
		return true
	}
	return isLoopbackURL(baseURL)
}

// Locality returns LocalityLocal or LocalityCloud.
func (c Config) Locality() Locality {
	if c.IsLocal() {
		return LocalityLocal
	}
	return LocalityCloud
}

// ShouldRedact reports whether log/prompt text should be redacted before
// sending a request. Redaction is ON by default for all cloud/remote calls and
// exempt for local providers unless explicitly overridden via Config.Redact.
func (c Config) ShouldRedact() bool {
	if c.Redact != nil {
		return *c.Redact
	}
	return !c.IsLocal()
}

// Metadata returns a snapshot of the effective provider/model/locality metadata.
func (c Config) Metadata() Metadata {
	id, _ := c.EffectiveProvider()
	local := c.IsLocal()
	loc := LocalityCloud
	if local {
		loc = LocalityLocal
	}
	return Metadata{
		Provider: id,
		Model:    c.EffectiveModel(),
		Locality: loc,
		Local:    local,
		Redacted: c.ShouldRedact(),
		BaseURL:  c.EffectiveBaseURL(),
	}
}

// ParseAPIKeyEnvTemplate validates that ref is an "$ENV_VAR" or "${ENV_VAR}"
// template and returns the referenced environment variable name.
//
// Plaintext keys (values not matching "$NAME" or "${NAME}") are rejected so
// raw credentials are never accepted from configuration.
func ParseAPIKeyEnvTemplate(ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", nil
	}
	if !strings.HasPrefix(trimmed, "$") {
		return "", &Error{
			Kind:    ErrorKindInvalidConfig,
			Message: "api key must be an environment variable template like $OPENAI_API_KEY (plaintext keys are not allowed)",
		}
	}

	var name string
	if strings.HasPrefix(trimmed, "${") {
		if !strings.HasSuffix(trimmed, "}") {
			return "", &Error{
				Kind:    ErrorKindInvalidConfig,
				Message: "invalid api key env template: unclosed ${...} reference",
			}
		}
		name = trimmed[2 : len(trimmed)-1]
	} else {
		name = trimmed[1:]
	}

	if !isValidEnvVarName(name) {
		return "", &Error{
			Kind:    ErrorKindInvalidConfig,
			Message: fmt.Sprintf("invalid api key env template %q: expected $ENV_VAR or ${ENV_VAR}", trimmed),
		}
	}
	return name, nil
}

// ResolveAPIKey resolves the API key for c using getenv (defaulting to
// os.Getenv). It returns the resolved secret, the env var name that supplied it
// (if any), and any configuration error.
//
// Cloud providers require a non-empty resolved key from an env template.
// Local providers (Ollama, LM Studio) do not require a key, but if APIKeyEnv is
// set it must still be a valid $ENV_VAR template.
func (c Config) ResolveAPIKey(getenv func(string) string) (key string, envName string, err error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	spec, ok := LookupProvider(string(c.Provider))
	if !ok {
		if strings.TrimSpace(string(c.Provider)) == "" {
			return "", "", &Error{
				Kind:    ErrorKindNotConfigured,
				Message: "no AI provider configured",
			}
		}
		return "", "", &Error{
			Kind:     ErrorKindInvalidConfig,
			Provider: c.Provider,
			Message:  fmt.Sprintf("unsupported AI provider %q", c.Provider),
		}
	}

	if strings.TrimSpace(c.APIKeyEnv) != "" {
		name, parseErr := ParseAPIKeyEnvTemplate(c.APIKeyEnv)
		if parseErr != nil {
			if aiErr, ok := parseErr.(*Error); ok {
				aiErr.Provider = spec.ID
				aiErr.Model = c.EffectiveModel()
			}
			return "", "", parseErr
		}
		val := strings.TrimSpace(getenv(name))
		if val == "" && !spec.DefaultLocal {
			return "", name, &Error{
				Kind:     ErrorKindNotConfigured,
				Provider: spec.ID,
				Model:    c.EffectiveModel(),
				Message:  fmt.Sprintf("environment variable %s is not set for provider %s", name, spec.ID),
			}
		}
		return val, name, nil
	}

	// No explicit template configured.
	if spec.DefaultLocal {
		return "", "", nil
	}

	defaultName, _ := ParseAPIKeyEnvTemplate(spec.DefaultAPIKeyEnv)
	if defaultName != "" {
		if val := strings.TrimSpace(getenv(defaultName)); val != "" {
			return val, defaultName, nil
		}
	}
	for _, fallback := range spec.FallbackEnvVars {
		if val := strings.TrimSpace(getenv(fallback)); val != "" {
			return val, fallback, nil
		}
	}

	return "", defaultName, &Error{
		Kind:     ErrorKindNotConfigured,
		Provider: spec.ID,
		Model:    c.EffectiveModel(),
		Message:  fmt.Sprintf("no API key found in %s for provider %s", spec.DefaultAPIKeyEnv, spec.ID),
	}
}

// Validate checks that c is ready to build a provider and model.
func (c Config) Validate(getenv func(string) string) error {
	spec, ok := LookupProvider(string(c.Provider))
	if !ok {
		if strings.TrimSpace(string(c.Provider)) == "" {
			return &Error{
				Kind:    ErrorKindNotConfigured,
				Message: "no AI provider configured",
			}
		}
		return &Error{
			Kind:     ErrorKindInvalidConfig,
			Provider: c.Provider,
			Message:  fmt.Sprintf("unsupported AI provider %q", c.Provider),
		}
	}

	if c.EffectiveModel() == "" {
		return &Error{
			Kind:     ErrorKindInvalidConfig,
			Provider: spec.ID,
			Message:  "AI model must not be empty",
		}
	}

	if baseURL := strings.TrimSpace(c.BaseURL); baseURL != "" {
		u, err := url.Parse(baseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return &Error{
				Kind:     ErrorKindInvalidConfig,
				Provider: spec.ID,
				Model:    c.EffectiveModel(),
				Message:  fmt.Sprintf("invalid base URL %q: expected http:// or https:// URL", baseURL),
			}
		}
	}

	if _, _, err := c.ResolveAPIKey(getenv); err != nil {
		return err
	}
	return nil
}

// IsConfigured reports whether c has a valid provider, model, and required
// credentials resolved from the environment. It never performs network I/O.
func (c Config) IsConfigured(getenv func(string) string) bool {
	return c.Validate(getenv) == nil
}

func isValidEnvVarName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		isLetter := (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || ch == '_'
		isDigit := ch >= '0' && ch <= '9'
		if i == 0 {
			if !isLetter {
				return false
			}
		} else if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return true
	}
	// Strip IPv6 zone identifier if present.
	if idx := strings.IndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.IsLoopback() || addr.IsUnspecified()
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	return false
}
