package ai

import (
	"context"
	"fmt"
	"net/http"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"charm.land/fantasy/providers/google"
	"charm.land/fantasy/providers/openai"
	"charm.land/fantasy/providers/openaicompat"
	"charm.land/fantasy/providers/openrouter"
)

// localDummyAPIKey is passed to openaicompat for local Ollama / LM Studio
// endpoints when no key is configured, preventing the underlying OpenAI SDK
// from implicitly reading OPENAI_API_KEY from the process environment and
// forwarding it to a local server.
const localDummyAPIKey = "local"

// buildProvider constructs a fantasy.Provider for cfg using only the resolved
// API key and optional custom HTTP client. It is called lazily when a request
// actually runs.
func buildProvider(cfg Config, apiKey string, httpClient *http.Client) (fantasy.Provider, error) {
	id, ok := cfg.EffectiveProvider()
	if !ok {
		return nil, &Error{
			Kind:     ErrorKindInvalidConfig,
			Provider: cfg.Provider,
			Message:  fmt.Sprintf("unsupported AI provider %q", cfg.Provider),
		}
	}

	baseURL := cfg.EffectiveBaseURL()

	switch id {
	case ProviderOpenAI:
		opts := []openai.Option{
			openai.WithAPIKey(apiKey),
		}
		if baseURL != "" {
			opts = append(opts, openai.WithBaseURL(baseURL))
		}
		if httpClient != nil {
			opts = append(opts, openai.WithHTTPClient(httpClient))
		}
		return openai.New(opts...)

	case ProviderGoogle:
		opts := []google.Option{
			google.WithGeminiAPIKey(apiKey),
		}
		if baseURL != "" {
			opts = append(opts, google.WithBaseURL(baseURL))
		}
		if httpClient != nil {
			opts = append(opts, google.WithHTTPClient(httpClient))
		}
		return google.New(opts...)

	case ProviderAnthropic:
		opts := []anthropic.Option{
			anthropic.WithAPIKey(apiKey),
		}
		if baseURL != "" {
			opts = append(opts, anthropic.WithBaseURL(baseURL))
		}
		if httpClient != nil {
			opts = append(opts, anthropic.WithHTTPClient(httpClient))
		}
		return anthropic.New(opts...)

	case ProviderOpenRouter:
		opts := []openrouter.Option{
			openrouter.WithAPIKey(apiKey),
			openrouter.WithHeaders(map[string]string{
				"X-Title": "TracePipe",
			}),
		}
		if httpClient != nil {
			opts = append(opts, openrouter.WithHTTPClient(httpClient))
		}
		return openrouter.New(opts...)

	case ProviderOllama, ProviderLMStudio:
		key := apiKey
		if key == "" {
			key = localDummyAPIKey
		}
		opts := []openaicompat.Option{
			openaicompat.WithName(string(id)),
			openaicompat.WithBaseURL(baseURL),
			openaicompat.WithAPIKey(key),
		}
		if httpClient != nil {
			opts = append(opts, openaicompat.WithHTTPClient(httpClient))
		}
		return openaicompat.New(opts...)

	default:
		return nil, &Error{
			Kind:     ErrorKindInvalidConfig,
			Provider: id,
			Message:  fmt.Sprintf("unsupported AI provider %q", id),
		}
	}
}

// buildLanguageModel validates cfg, resolves the API key via getenv, constructs
// the fantasy.Provider, and resolves the configured fantasy.LanguageModel.
func buildLanguageModel(ctx context.Context, cfg Config, getenv func(string) string, httpClient *http.Client) (fantasy.LanguageModel, error) {
	if err := cfg.Validate(getenv); err != nil {
		return nil, err
	}
	id, _ := cfg.EffectiveProvider()
	modelID := cfg.EffectiveModel()

	apiKey, _, err := cfg.ResolveAPIKey(getenv)
	if err != nil {
		return nil, err
	}

	prov, err := buildProvider(cfg, apiKey, httpClient)
	if err != nil {
		return nil, ClassifyError(err, id, modelID)
	}

	model, err := prov.LanguageModel(ctx, modelID)
	if err != nil {
		return nil, ClassifyError(err, id, modelID)
	}
	return model, nil
}
