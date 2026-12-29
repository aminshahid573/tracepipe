package ai

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"charm.land/fantasy"
)

// stubLanguageModel implements fantasy.LanguageModel for deterministic tests
// without network access.
type stubLanguageModel struct {
	provider string
	model    string
	mu       sync.Mutex
	calls    []fantasy.Call
	streamFn func(ctx context.Context, call fantasy.Call, step int) (fantasy.StreamResponse, error)
}

func (s *stubLanguageModel) Provider() string { return s.provider }
func (s *stubLanguageModel) Model() string    { return s.model }

func (s *stubLanguageModel) Generate(context.Context, fantasy.Call) (*fantasy.Response, error) {
	return nil, errors.New("not implemented in stub")
}

func (s *stubLanguageModel) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return nil, errors.New("not implemented in stub")
}

func (s *stubLanguageModel) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, errors.New("not implemented in stub")
}

func (s *stubLanguageModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	s.mu.Lock()
	step := len(s.calls)
	s.calls = append(s.calls, call)
	s.mu.Unlock()
	return s.streamFn(ctx, call, step)
}

func (s *stubLanguageModel) recordedCalls() []fantasy.Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]fantasy.Call, len(s.calls))
	copy(out, s.calls)
	return out
}

func TestClientStreamCallbacksAndTypedToolHook(t *testing.T) {
	type lookupInput struct {
		TraceID string `json:"trace_id" description:"Trace identifier"`
	}

	reg := NewToolRegistry()
	var toolInvokedWith string
	err := RegisterTypedTool(reg, "lookup_trace", "Inspect trace spans", func(ctx context.Context, in lookupInput, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
		toolInvokedWith = in.TraceID
		return fantasy.NewTextResponse(`{"trace_id":"76f3cc95","service":"payment","duration_ms":669}`), nil
	})
	if err != nil {
		t.Fatalf("RegisterTypedTool err: %v", err)
	}
	// Duplicate registration must fail.
	if dupErr := RegisterTypedTool(reg, "lookup_trace", "dup", func(ctx context.Context, in lookupInput, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.NewTextResponse(""), nil
	}); dupErr == nil {
		t.Fatal("expected error on duplicate tool registration")
	}

	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-4.1-mini",
		streamFn: func(ctx context.Context, call fantasy.Call, step int) (fantasy.StreamResponse, error) {
			if step == 0 {
				return func(yield func(fantasy.StreamPart) bool) {
					parts := []fantasy.StreamPart{
						{Type: fantasy.StreamPartTypeToolCall, ID: "call_1", ToolCallName: "lookup_trace", ToolCallInput: `{"trace_id":"76f3cc95"}`},
						{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls, Usage: fantasy.Usage{InputTokens: 40, OutputTokens: 10, TotalTokens: 50}},
					}
					for _, p := range parts {
						if !yield(p) {
							return
						}
					}
				}, nil
			}
			return func(yield func(fantasy.StreamPart) bool) {
				parts := []fantasy.StreamPart{
					{Type: fantasy.StreamPartTypeTextStart, ID: "txt_1"},
					{Type: fantasy.StreamPartTypeTextDelta, ID: "txt_1", Delta: "Payment "},
					{Type: fantasy.StreamPartTypeTextDelta, ID: "txt_1", Delta: "timed out (669ms)."},
					{Type: fantasy.StreamPartTypeTextEnd, ID: "txt_1"},
					{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop, Usage: fantasy.Usage{InputTokens: 80, OutputTokens: 20, TotalTokens: 100}},
				}
				for _, p := range parts {
					if !yield(p) {
						return
					}
				}
			}, nil
		},
	}

	client := NewClient(
		Config{Provider: ProviderOpenAI, Model: "gpt-4.1-mini"},
		WithModel(stub),
		WithToolRegistry(reg),
		WithMaxRetries(0),
	)

	var (
		deltas      []string
		toolCalls   []string
		toolResults []string
		stepsSeen   int
	)

	res, err := client.Stream(t.Context(), StreamRequest{
		Prompt: "Why did checkout fail?",
		Context: &ContextInput{
			Source: "trace #76f3cc95",
			Text:   `{"trace_id":"76f3cc95","auth":"Bearer secret_abc1234567890","msg":"timeout"}`,
		},
	}, StreamCallbacks{
		OnTextDelta: func(id, delta string) error {
			deltas = append(deltas, delta)
			return nil
		},
		OnToolCall: func(call fantasy.ToolCallContent) error {
			toolCalls = append(toolCalls, call.ToolName)
			return nil
		},
		OnToolResult: func(result fantasy.ToolResultContent) error {
			toolResults = append(toolResults, result.ToolName)
			return nil
		},
		OnStepFinish: func(step fantasy.StepResult) error {
			stepsSeen++
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Stream err: %v", err)
	}

	if toolInvokedWith != "76f3cc95" {
		t.Errorf("tool invoked with %q, want %q", toolInvokedWith, "76f3cc95")
	}
	if strings.Join(deltas, "") != "Payment timed out (669ms)." {
		t.Errorf("deltas = %q, want %q", strings.Join(deltas, ""), "Payment timed out (669ms).")
	}
	if res.Text != "Payment timed out (669ms)." {
		t.Errorf("res.Text = %q", res.Text)
	}
	if len(toolCalls) != 1 || toolCalls[0] != "lookup_trace" {
		t.Errorf("toolCalls = %v, want [lookup_trace]", toolCalls)
	}
	if len(toolResults) != 1 || toolResults[0] != "lookup_trace" {
		t.Errorf("toolResults = %v, want [lookup_trace]", toolResults)
	}
	if stepsSeen != 2 {
		t.Errorf("stepsSeen = %d, want 2", stepsSeen)
	}
	if res.Usage.TotalTokens != 150 {
		t.Errorf("res.Usage.TotalTokens = %d, want 150", res.Usage.TotalTokens)
	}
	if res.Metadata.Provider != ProviderOpenAI || res.Metadata.Model != "gpt-4.1-mini" || !res.Metadata.Redacted || res.Metadata.Local {
		t.Errorf("unexpected metadata: %+v", res.Metadata)
	}

	// Verify cloud redaction + prompt-injection framing reached the model.
	calls := stub.recordedCalls()
	if len(calls) != 2 {
		t.Fatalf("recorded %d model calls, want 2", len(calls))
	}
	if len(calls[0].Tools) != 1 {
		t.Fatalf("model received %d tools, want 1", len(calls[0].Tools))
	}
	var sentText strings.Builder
	for _, msg := range calls[0].Prompt {
		for _, part := range msg.Content {
			if tp, ok := fantasy.AsMessagePart[fantasy.TextPart](part); ok {
				sentText.WriteString(tp.Text)
			}
		}
	}
	if strings.Contains(sentText.String(), "secret_abc1234567890") {
		t.Error("cloud request leaked unredacted Bearer token to model")
	}
	if !strings.Contains(sentText.String(), "<untrusted_log_data") {
		t.Error("model prompt missing untrusted_log_data framing")
	}
}

func TestClientStreamContextCancelPreservesPartialOutput(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	stub := &stubLanguageModel{
		provider: "anthropic",
		model:    "claude-sonnet-4-5",
		streamFn: func(ctx context.Context, call fantasy.Call, step int) (fantasy.StreamResponse, error) {
			return func(yield func(fantasy.StreamPart) bool) {
				if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"}) {
					return
				}
				if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Partial root cause"}) {
					return
				}
				cancel()
				// Next chunk sees canceled context.
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: ctx.Err()})
			}, nil
		},
	}

	client := NewClient(
		Config{Provider: ProviderAnthropic, Model: "claude-sonnet-4-5"},
		WithModel(stub),
		WithMaxRetries(0),
	)

	res, err := client.Stream(ctx, StreamRequest{Prompt: "diagnose"}, StreamCallbacks{})
	if !IsCanceled(err) {
		t.Fatalf("err = %v, want IsCanceled", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err does not unwrap to context.Canceled: %v", err)
	}
	if !res.Cancelled {
		t.Error("res.Cancelled = false, want true")
	}
	if res.Text != "Partial root cause" {
		t.Errorf("partial text = %q, want %q", res.Text, "Partial root cause")
	}
}

func TestClientStreamStructuredProviderErrorsAndNoPanics(t *testing.T) {
	t.Run("auth error sanitized", func(t *testing.T) {
		fakeKey := strings.Join([]string{"sk", "proj", "ABCDEFGHIJKLMNOPQRSTUVWXYZ123456"}, "-")
		stub := &stubLanguageModel{
			provider: "openai",
			model:    "gpt-4.1-mini",
			streamFn: func(ctx context.Context, call fantasy.Call, step int) (fantasy.StreamResponse, error) {
				return nil, &fantasy.ProviderError{
					StatusCode: http.StatusUnauthorized,
					Message:    "invalid key " + fakeKey,
				}
			},
		}
		client := NewClient(Config{Provider: ProviderOpenAI, Model: "gpt-4.1-mini"}, WithModel(stub), WithMaxRetries(0))
		_, err := client.Stream(t.Context(), StreamRequest{Prompt: "hi"}, StreamCallbacks{})
		var aiErr *Error
		if !errors.As(err, &aiErr) {
			t.Fatalf("expected *Error, got %T: %v", err, err)
		}
		if aiErr.Kind != ErrorKindAuth || aiErr.StatusCode != http.StatusUnauthorized {
			t.Errorf("got kind=%q status=%d, want auth/401", aiErr.Kind, aiErr.StatusCode)
		}
		if strings.Contains(aiErr.Error(), fakeKey) {
			t.Errorf("error message leaked API key: %s", aiErr.Error())
		}
	})

	t.Run("rate limit error", func(t *testing.T) {
		stub := &stubLanguageModel{
			provider: "google",
			model:    "gemini-2.5-flash",
			streamFn: func(ctx context.Context, call fantasy.Call, step int) (fantasy.StreamResponse, error) {
				return nil, &fantasy.ProviderError{
					StatusCode: http.StatusTooManyRequests,
					ErrorType:  "RESOURCE_EXHAUSTED",
					Message:    "quota exceeded",
				}
			},
		}
		client := NewClient(Config{Provider: ProviderGoogle, Model: "gemini-2.5-flash"}, WithModel(stub), WithMaxRetries(0))
		_, err := client.Stream(t.Context(), StreamRequest{Prompt: "hi"}, StreamCallbacks{})
		var aiErr *Error
		if !errors.As(err, &aiErr) || aiErr.Kind != ErrorKindRateLimit || !aiErr.Retryable {
			t.Fatalf("got %+v, want retryable rate_limit error", err)
		}
	})

	t.Run("provider panic recovered cleanly", func(t *testing.T) {
		stub := &stubLanguageModel{
			provider: "openai",
			model:    "gpt-4.1-mini",
			streamFn: func(ctx context.Context, call fantasy.Call, step int) (fantasy.StreamResponse, error) {
				panic("malformed chunk from upstream")
			},
		}
		client := NewClient(Config{Provider: ProviderOpenAI, Model: "gpt-4.1-mini"}, WithModel(stub), WithMaxRetries(0))
		_, err := client.Stream(t.Context(), StreamRequest{Prompt: "hi"}, StreamCallbacks{})
		var aiErr *Error
		if !errors.As(err, &aiErr) || aiErr.Kind != ErrorKindProvider {
			t.Fatalf("got %v, want recovered ErrorKindProvider", err)
		}
		if !strings.Contains(aiErr.Message, "malformed chunk") {
			t.Errorf("unexpected recovered message: %q", aiErr.Message)
		}
	})
}

func TestClientDryRunRedactWithoutProvider(t *testing.T) {
	// Zero-config client must still support DryRunRedact without any provider or network.
	client := NewClient(Config{})
	pc := client.DryRunRedact(ContextInput{
		Source: "selected log",
		Text:   "user=bob@example.com ip=10.1.2.3 password=mysecret",
	})
	if !pc.Redacted || pc.Redaction.Total != 3 {
		t.Fatalf("DryRunRedact unexpected report: %+v", pc)
	}
	if strings.Contains(pc.FramedText, "bob@example.com") || strings.Contains(pc.FramedText, "10.1.2.3") || strings.Contains(pc.FramedText, "mysecret") {
		t.Fatalf("DryRunRedact leaked sensitive values:\n%s", pc.FramedText)
	}
}

func TestClientLocalExemptFromCloudRedactionAndUpdateConfig(t *testing.T) {
	stub := &stubLanguageModel{
		provider: "ollama",
		model:    "devstral-small-2",
		streamFn: func(ctx context.Context, call fantasy.Call, step int) (fantasy.StreamResponse, error) {
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "ok"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}

	client := NewClient(
		Config{Provider: ProviderOllama, Model: "devstral-small-2"},
		WithModel(stub),
		WithMaxRetries(0),
	)

	res, err := client.Stream(t.Context(), StreamRequest{
		Prompt: "inspect",
		Context: &ContextInput{
			Source: "log",
			Text:   "client_ip=10.1.2.3 user=dev@example.com",
		},
	}, StreamCallbacks{})
	if err != nil {
		t.Fatalf("local Stream err: %v", err)
	}
	if !res.Metadata.Local || res.Metadata.Redacted {
		t.Fatalf("local metadata mismatch: %+v", res.Metadata)
	}
	if res.Context == nil || !strings.Contains(res.Context.FramedText, "10.1.2.3") {
		t.Fatalf("local provider should not apply cloud redaction by default: %+v", res.Context)
	}

	// Switching to a cloud config flips locality and redaction metadata immediately.
	client.UpdateConfig(Config{Provider: ProviderOpenAI, Model: "gpt-4.1-mini"})
	meta := client.Metadata()
	if meta.Local || !meta.Redacted || meta.Provider != ProviderOpenAI || meta.Model != "gpt-4.1-mini" {
		t.Fatalf("metadata after UpdateConfig = %+v", meta)
	}
}

func TestClientStreamNativeReasoningAndThinkTagSplitting(t *testing.T) {
	t.Run("native fantasy reasoning callbacks", func(t *testing.T) {
		stub := &stubLanguageModel{
			provider: "anthropic",
			model:    "claude-sonnet-5-6",
			streamFn: func(_ context.Context, _ fantasy.Call, _ int) (fantasy.StreamResponse, error) {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningStart, ID: "r1"})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "Checking DB locks. "})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "Comparing latency."})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "r1"})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Root cause: DB lock."})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
				}, nil
			},
		}
		client := NewClient(Config{Provider: ProviderAnthropic, Model: "claude-sonnet-5-6"}, WithModel(stub), WithMaxRetries(0))

		var started, ended int
		var reasonBuf, textBuf strings.Builder
		res, err := client.Stream(context.Background(), StreamRequest{Prompt: "diagnose"}, StreamCallbacks{
			OnReasoningStart: func(string) error { started++; return nil },
			OnReasoningDelta: func(_ string, d string) error { reasonBuf.WriteString(d); return nil },
			OnReasoningEnd:   func(string) error { ended++; return nil },
			OnTextDelta:      func(_ string, d string) error { textBuf.WriteString(d); return nil },
		})
		if err != nil {
			t.Fatalf("Stream err: %v", err)
		}
		if started != 1 || ended != 1 {
			t.Fatalf("reasoning start/end = %d/%d, want 1/1", started, ended)
		}
		if got := reasonBuf.String(); got != "Checking DB locks. Comparing latency." {
			t.Fatalf("reasoning delta = %q", got)
		}
		if res.Reasoning != "Checking DB locks. Comparing latency." || res.Text != "Root cause: DB lock." {
			t.Fatalf("StreamResult reasoning=%q text=%q", res.Reasoning, res.Text)
		}
	})

	t.Run("inline think tags split across chunk boundaries", func(t *testing.T) {
		stub := &stubLanguageModel{
			provider: "ollama",
			model:    "qwen4",
			streamFn: func(_ context.Context, _ fantasy.Call, _ int) (fantasy.StreamResponse, error) {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
					for _, chunk := range []string{"<thi", "nk>Inspecting ", "span 42</th", "ink>\nFinal answer."} {
						yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: chunk})
					}
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
				}, nil
			},
		}
		client := NewClient(Config{Provider: ProviderOllama, Model: "qwen4"}, WithModel(stub), WithMaxRetries(0))

		var started, ended int
		var reasonBuf, textBuf strings.Builder
		res, err := client.Stream(context.Background(), StreamRequest{Prompt: "diagnose"}, StreamCallbacks{
			OnReasoningStart: func(string) error { started++; return nil },
			OnReasoningDelta: func(_ string, d string) error { reasonBuf.WriteString(d); return nil },
			OnReasoningEnd:   func(string) error { ended++; return nil },
			OnTextDelta:      func(_ string, d string) error { textBuf.WriteString(d); return nil },
		})
		if err != nil {
			t.Fatalf("Stream err: %v", err)
		}
		if started != 1 || ended != 1 {
			t.Fatalf("think-tag start/end = %d/%d, want 1/1", started, ended)
		}
		if reasonBuf.String() != "Inspecting span 42" || textBuf.String() != "Final answer." {
			t.Fatalf("split mismatch: reasoning=%q text=%q", reasonBuf.String(), textBuf.String())
		}
		if res.Reasoning != "Inspecting span 42" || res.Text != "Final answer." {
			t.Fatalf("result mismatch: reasoning=%q text=%q", res.Reasoning, res.Text)
		}
	})
}
