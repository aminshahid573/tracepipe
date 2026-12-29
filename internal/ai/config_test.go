package ai

import (
	"errors"
	"strings"
	"testing"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestParseAPIKeyEnvTemplate(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"$OPENAI_API_KEY", "OPENAI_API_KEY"},
		{"${ANTHROPIC_API_KEY}", "ANTHROPIC_API_KEY"},
		{"  $MY_KEY_2  ", "MY_KEY_2"},
		{"$_PRIVATE_KEY", "_PRIVATE_KEY"},
	}
	for _, tc := range valid {
		got, err := ParseAPIKeyEnvTemplate(tc.in)
		if err != nil {
			t.Errorf("ParseAPIKeyEnvTemplate(%q) unexpected err: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("ParseAPIKeyEnvTemplate(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	fakeOpenAI := strings.Join([]string{"sk", "1234567890abcdef1234567890"}, "-")
	fakeGoogle := strings.Join([]string{"AIza", "SyFakeTestFixtureKey000000000000000"}, "")
	invalid := []string{
		fakeOpenAI,
		fakeGoogle,
		"OPENAI_API_KEY",
		"$",
		"${}",
		"${UNCLOSED",
		"$123BAD",
		"$BAD-NAME",
		"${FOO:-default}",
		"prefix$OPENAI_API_KEY",
	}
	for _, in := range invalid {
		if _, err := ParseAPIKeyEnvTemplate(in); err == nil {
			t.Errorf("ParseAPIKeyEnvTemplate(%q) = nil, want error", in)
		} else {
			var aiErr *Error
			if !errors.As(err, &aiErr) || aiErr.Kind != ErrorKindInvalidConfig {
				t.Errorf("ParseAPIKeyEnvTemplate(%q) err = %v, want ErrorKindInvalidConfig", in, err)
			}
		}
	}
}

func TestConfigAPIKeyResolution(t *testing.T) {
	t.Run("explicit $ENV_VAR template", func(t *testing.T) {
		cfg := Config{
			Provider:  ProviderOpenAI,
			Model:     "gpt-4.1-mini",
			APIKeyEnv: "$CUSTOM_OAI_KEY",
		}
		key, envName, err := cfg.ResolveAPIKey(envMap(map[string]string{
			"CUSTOM_OAI_KEY": "secret-val",
		}))
		if err != nil {
			t.Fatalf("ResolveAPIKey err: %v", err)
		}
		if key != "secret-val" || envName != "CUSTOM_OAI_KEY" {
			t.Fatalf("got (%q, %q), want (%q, %q)", key, envName, "secret-val", "CUSTOM_OAI_KEY")
		}
	})

	t.Run("provider default env var and Gemini fallback", func(t *testing.T) {
		cfg := Config{Provider: "gemini"}
		key, envName, err := cfg.ResolveAPIKey(envMap(map[string]string{
			"GOOGLE_API_KEY": "google-secret",
		}))
		if err != nil {
			t.Fatalf("ResolveAPIKey err: %v", err)
		}
		if key != "google-secret" || envName != "GOOGLE_API_KEY" {
			t.Fatalf("got (%q, %q), want (%q, %q)", key, envName, "google-secret", "GOOGLE_API_KEY")
		}
	})

	t.Run("rejects plaintext API key", func(t *testing.T) {
		cfg := Config{
			Provider:  ProviderAnthropic,
			APIKeyEnv: strings.Join([]string{"sk", "ant", "plaintext-key-should-fail"}, "-"),
		}
		_, _, err := cfg.ResolveAPIKey(envMap(nil))
		var aiErr *Error
		if !errors.As(err, &aiErr) || aiErr.Kind != ErrorKindInvalidConfig {
			t.Fatalf("got err %v, want ErrorKindInvalidConfig", err)
		}
		if cfg.IsConfigured(envMap(nil)) {
			t.Fatal("plaintext key config must not report IsConfigured")
		}
	})

	t.Run("missing env var returns ErrorKindNotConfigured", func(t *testing.T) {
		cfg := Config{Provider: ProviderOpenRouter}
		_, _, err := cfg.ResolveAPIKey(envMap(nil))
		if !IsNotConfigured(err) {
			t.Fatalf("got err %v, want IsNotConfigured", err)
		}
		if cfg.IsConfigured(envMap(nil)) {
			t.Fatal("missing env var must not report IsConfigured")
		}
	})

	t.Run("local ollama needs no API key", func(t *testing.T) {
		cfg := Config{Provider: ProviderOllama, Model: "devstral-small-2"}
		key, envName, err := cfg.ResolveAPIKey(envMap(nil))
		if err != nil {
			t.Fatalf("ResolveAPIKey err: %v", err)
		}
		if key != "" || envName != "" {
			t.Fatalf("got (%q, %q), want empty", key, envName)
		}
		if !cfg.IsConfigured(envMap(nil)) {
			t.Fatal("ollama config should report IsConfigured")
		}
	})
}

func TestConfigLocalityAndRedactionDefaults(t *testing.T) {
	boolPtr := func(b bool) *bool { return &b }

	tests := []struct {
		name         string
		cfg          Config
		wantLocal    bool
		wantLocality Locality
		wantRedact   bool
	}{
		{
			name:         "OpenAI is cloud and redacted by default",
			cfg:          Config{Provider: ProviderOpenAI},
			wantLocal:    false,
			wantLocality: LocalityCloud,
			wantRedact:   true,
		},
		{
			name:         "Google Gemini is cloud and redacted by default",
			cfg:          Config{Provider: "gemini"},
			wantLocal:    false,
			wantLocality: LocalityCloud,
			wantRedact:   true,
		},
		{
			name:         "Anthropic is cloud and redacted by default",
			cfg:          Config{Provider: ProviderAnthropic},
			wantLocal:    false,
			wantLocality: LocalityCloud,
			wantRedact:   true,
		},
		{
			name:         "OpenRouter is cloud and redacted by default",
			cfg:          Config{Provider: ProviderOpenRouter},
			wantLocal:    false,
			wantLocality: LocalityCloud,
			wantRedact:   true,
		},
		{
			name:         "Ollama default URL is local and exempt from cloud redaction",
			cfg:          Config{Provider: ProviderOllama},
			wantLocal:    true,
			wantLocality: LocalityLocal,
			wantRedact:   false,
		},
		{
			name:         "LM Studio default URL is local and exempt from cloud redaction",
			cfg:          Config{Provider: ProviderLMStudio},
			wantLocal:    true,
			wantLocality: LocalityLocal,
			wantRedact:   false,
		},
		{
			name:         "Ollama on 127.0.0.1 is local",
			cfg:          Config{Provider: ProviderOllama, BaseURL: "http://127.0.0.1:11434/v1"},
			wantLocal:    true,
			wantLocality: LocalityLocal,
			wantRedact:   false,
		},
		{
			name:         "Ollama on IPv6 ::1 is local",
			cfg:          Config{Provider: ProviderOllama, BaseURL: "http://[::1]:11434/v1"},
			wantLocal:    true,
			wantLocality: LocalityLocal,
			wantRedact:   false,
		},
		{
			name:         "Ollama on remote host is treated as cloud with redaction ON",
			cfg:          Config{Provider: ProviderOllama, BaseURL: "https://ollama.corp.example/v1"},
			wantLocal:    false,
			wantLocality: LocalityCloud,
			wantRedact:   true,
		},
		{
			name:         "explicit Redact=true overrides local exemption",
			cfg:          Config{Provider: ProviderOllama, Redact: boolPtr(true)},
			wantLocal:    true,
			wantLocality: LocalityLocal,
			wantRedact:   true,
		},
		{
			name:         "explicit Redact=false overrides cloud default",
			cfg:          Config{Provider: ProviderOpenAI, Redact: boolPtr(false)},
			wantLocal:    false,
			wantLocality: LocalityCloud,
			wantRedact:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.IsLocal(); got != tc.wantLocal {
				t.Errorf("IsLocal() = %v, want %v", got, tc.wantLocal)
			}
			if got := tc.cfg.Locality(); got != tc.wantLocality {
				t.Errorf("Locality() = %q, want %q", got, tc.wantLocality)
			}
			if got := tc.cfg.ShouldRedact(); got != tc.wantRedact {
				t.Errorf("ShouldRedact() = %v, want %v", got, tc.wantRedact)
			}
			meta := tc.cfg.Metadata()
			if meta.Local != tc.wantLocal || meta.Locality != tc.wantLocality || meta.Redacted != tc.wantRedact {
				t.Errorf("Metadata() = %+v, mismatch", meta)
			}
		})
	}
}

func TestZeroConfigGracefulDegradation(t *testing.T) {
	client := NewClient(Config{}, WithGetenv(envMap(nil)))
	if client.IsConfigured() {
		t.Fatal("zero-config client must report IsConfigured() == false")
	}

	meta := client.Metadata()
	if meta.Provider != "" || meta.Model != "" {
		t.Fatalf("unexpected zero-config metadata: %+v", meta)
	}

	_, err := client.Stream(t.Context(), StreamRequest{Prompt: "why did checkout fail?"}, StreamCallbacks{})
	if !IsNotConfigured(err) {
		t.Fatalf("zero-config Stream err = %v, want IsNotConfigured", err)
	}
}

func TestBuildProviderAllSupportedProviders(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		env  map[string]string
		want string
	}{
		{
			name: "openai",
			cfg:  Config{Provider: ProviderOpenAI, Model: "gpt-4.1-mini"},
			env:  map[string]string{"OPENAI_API_KEY": "test-key"},
			want: "openai",
		},
		{
			name: "google",
			cfg:  Config{Provider: ProviderGoogle, Model: "gemini-2.5-flash"},
			env:  map[string]string{"GEMINI_API_KEY": "test-key"},
			want: "google",
		},
		{
			name: "anthropic",
			cfg:  Config{Provider: ProviderAnthropic, Model: "claude-sonnet-4-5"},
			env:  map[string]string{"ANTHROPIC_API_KEY": "test-key"},
			want: "anthropic",
		},
		{
			name: "openrouter",
			cfg:  Config{Provider: ProviderOpenRouter, Model: "openai/gpt-4.1-mini"},
			env:  map[string]string{"OPENROUTER_API_KEY": "test-key"},
			want: "openrouter",
		},
		{
			name: "ollama",
			cfg:  Config{Provider: ProviderOllama, Model: "devstral-small-2"},
			want: "ollama",
		},
		{
			name: "lmstudio",
			cfg:  Config{Provider: ProviderLMStudio, Model: "local-model"},
			want: "lmstudio",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model, err := buildLanguageModel(t.Context(), tc.cfg, envMap(tc.env), nil)
			if err != nil {
				t.Fatalf("buildLanguageModel(%s) err = %v", tc.name, err)
			}
			if model == nil {
				t.Fatalf("buildLanguageModel(%s) returned nil model", tc.name)
			}
			if !strings.EqualFold(model.Provider(), tc.want) {
				t.Errorf("model.Provider() = %q, want %q", model.Provider(), tc.want)
			}
			if model.Model() != tc.cfg.Model {
				t.Errorf("model.Model() = %q, want %q", model.Model(), tc.cfg.Model)
			}
		})
	}
}

func TestConfigInvalidBaseURL(t *testing.T) {
	cfg := Config{
		Provider: ProviderOllama,
		BaseURL:  "ftp://localhost:11434",
	}
	err := cfg.Validate(envMap(nil))
	var aiErr *Error
	if !errors.As(err, &aiErr) || aiErr.Kind != ErrorKindInvalidConfig {
		t.Fatalf("Validate err = %v, want ErrorKindInvalidConfig", err)
	}
}
