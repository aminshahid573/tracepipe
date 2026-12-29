package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"charm.land/fantasy"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/render"
)

type stubAskModel struct {
	provider string
	model    string
	mu       sync.Mutex
	calls    []fantasy.Call
	streamFn func(ctx context.Context, call fantasy.Call, step int) (fantasy.StreamResponse, error)
}

func (s *stubAskModel) Provider() string { return s.provider }
func (s *stubAskModel) Model() string    { return s.model }

func (s *stubAskModel) Generate(context.Context, fantasy.Call) (*fantasy.Response, error) {
	return nil, errors.New("not implemented")
}

func (s *stubAskModel) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return nil, errors.New("not implemented")
}

func (s *stubAskModel) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, errors.New("not implemented")
}

func (s *stubAskModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	s.mu.Lock()
	step := len(s.calls)
	s.calls = append(s.calls, call)
	s.mu.Unlock()
	return s.streamFn(ctx, call, step)
}

func (s *stubAskModel) recordedCalls() []fantasy.Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]fantasy.Call, len(s.calls))
	copy(out, s.calls)
	return out
}

func streamTextResponse(text string) fantasy.StreamResponse {
	return func(yield func(fantasy.StreamPart) bool) {
		parts := []fantasy.StreamPart{
			{Type: fantasy.StreamPartTypeTextStart, ID: "txt_1"},
			{Type: fantasy.StreamPartTypeTextDelta, ID: "txt_1", Delta: text},
			{Type: fantasy.StreamPartTypeTextEnd, ID: "txt_1"},
			{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
		}
		for _, p := range parts {
			if !yield(p) {
				return
			}
		}
	}
}

func writeAskConfig(t *testing.T, dir, content string) string {
	t.Helper()
	p := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return p
}

func TestAskSubcommandStdinJSONMarkdownAndStrictWhitelist(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TRACEPIPE_ASCII", "")

	var seenToolNames []string
	stub := &stubAskModel{
		provider: "ollama",
		model:    "devstral-small-2",
		streamFn: func(_ context.Context, call fantasy.Call, step int) (fantasy.StreamResponse, error) {
			if step == 0 {
				for _, tl := range call.Tools {
					seenToolNames = append(seenToolNames, tl.GetName())
				}
				return func(yield func(fantasy.StreamPart) bool) {
					parts := []fantasy.StreamPart{
						{Type: fantasy.StreamPartTypeToolCall, ID: "c1", ToolCallName: "waterfall", ToolCallInput: `{"trace_id":"76f3cc95"}`},
						{Type: fantasy.StreamPartTypeToolCall, ID: "c2", ToolCallName: "grep", ToolCallInput: `{"pattern":"charge"}`},
						{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls},
					}
					for _, p := range parts {
						if !yield(p) {
							return
						}
					}
				}, nil
			}
			return streamTextResponse("## Root Cause\nService `payment` span `t-pay` took 669ms in trace `76f3cc95746c1855ec16566f5ebff4b0`.\x1b[31m"), nil
		},
	}

	makeDeps := func(stdin string, ttyOut bool, out, errOut *bytes.Buffer) runtimeDeps {
		return runtimeDeps{
			stdin:            strings.NewReader(stdin),
			stdinIsTerminal:  func() bool { return false },
			stdout:           out,
			stderr:           errOut,
			stdoutIsTerminal: func() bool { return ttyOut },
			stderrIsTerminal: func() bool { return false },
			stdoutWidth:      func() int { return 100 },
			stderrWidth:      func() int { return 100 },
			aiClientFactory: func(_ ai.Config, getenv func(string) string) *ai.Client {
				return ai.NewClient(
					ai.Config{Provider: ai.ProviderOllama, Model: "devstral-small-2"},
					ai.WithGetenv(getenv),
					ai.WithModel(stub),
					ai.WithMaxRetries(0),
				)
			},
		}
	}

	t.Run("--json emits exact schema, tools_used, cited_traces, and strict read-only tools", func(t *testing.T) {
		seenToolNames = nil
		var out, errOut bytes.Buffer
		code := run([]string{"ask", "why did checkout fail?", "--json"}, makeDeps(sampleHeadlessLogs, true, &out, &errOut))
		if code != exitOK || errOut.Len() != 0 {
			t.Fatalf("code=%d stderr=%q stdout=%q", code, errOut.String(), out.String())
		}
		if strings.Contains(out.String(), "\x1b") {
			t.Fatalf("--json leaked ANSI: %q", out.String())
		}

		// Verify strict read-only tool whitelist (6 read-only tools only; no UI actions or mutating tools).
		wantTools := ai.AllowedReadOnlyTools()
		if !slices.Equal(seenToolNames, wantTools) {
			t.Fatalf("exposed tools = %v, want strict read-only %v", seenToolNames, wantTools)
		}

		// Verify untrusted-data framing in the prompt sent to the model.
		calls := stub.recordedCalls()
		if len(calls) < 2 {
			t.Fatalf("expected 2 model steps (tool call + final), got %d", len(calls))
		}
		var sawFraming bool
		for _, m := range calls[0].Prompt {
			for _, part := range m.Content {
				if tp, ok := part.(fantasy.TextPart); ok && strings.Contains(tp.Text, "<untrusted_log_data") {
					sawFraming = true
				}
			}
		}
		if !sawFraming {
			t.Fatal("model call missing <untrusted_log_data> prompt-injection framing")
		}

		// Verify exact JSON keys and types from docs/spec.md.
		var raw map[string]any
		if err := json.Unmarshal(out.Bytes(), &raw); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, out.String())
		}
		keys := make([]string, 0, len(raw))
		for k := range raw {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		wantKeys := []string{"answer_markdown", "cited_traces", "model", "provider", "question", "tools_used"}
		if !slices.Equal(keys, wantKeys) {
			t.Fatalf("JSON keys = %v, want %v", keys, wantKeys)
		}
		for _, strKey := range []string{"question", "provider", "model", "answer_markdown"} {
			if _, ok := raw[strKey].(string); !ok {
				t.Errorf("key %q type = %T, want string", strKey, raw[strKey])
			}
		}
		for _, arrKey := range []string{"tools_used", "cited_traces"} {
			if _, ok := raw[arrKey].([]any); !ok {
				t.Errorf("key %q type = %T, want array", arrKey, raw[arrKey])
			}
		}

		var payload render.AskJSON
		if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
			t.Fatalf("decode AskJSON: %v", err)
		}
		if payload.Question != "why did checkout fail?" {
			t.Errorf("Question = %q", payload.Question)
		}
		if payload.Provider != "ollama" || payload.Model != "devstral-small-2" {
			t.Errorf("Provider/Model = %q/%q", payload.Provider, payload.Model)
		}
		if !slices.Equal(payload.ToolsUsed, []string{"waterfall(76f3cc95)", "grep(charge)"}) {
			t.Errorf("ToolsUsed = %v", payload.ToolsUsed)
		}
		if !slices.Equal(payload.CitedTraces, []string{"76f3cc95746c1855ec16566f5ebff4b0"}) {
			t.Errorf("CitedTraces = %v", payload.CitedTraces)
		}
		if strings.Contains(payload.AnswerMarkdown, "\x1b") || !strings.Contains(payload.AnswerMarkdown, "## Root Cause") {
			t.Errorf("unexpected AnswerMarkdown: %q", payload.AnswerMarkdown)
		}
	})

	t.Run("--md emits plain sanitized Markdown with zero ANSI even on TTY", func(t *testing.T) {
		mdStub := &stubAskModel{
			provider: "openai",
			model:    "gpt-6.2-sol",
			streamFn: func(_ context.Context, _ fantasy.Call, _ int) (fantasy.StreamResponse, error) {
				return streamTextResponse("## Summary\n\x1b[31mCheckout failed\x1b[0m in payment."), nil
			},
		}
		var out, errOut bytes.Buffer
		deps := makeDeps(sampleHeadlessLogs, true, &out, &errOut)
		deps.aiClientFactory = func(_ ai.Config, getenv func(string) string) *ai.Client {
			return ai.NewClient(ai.Config{Provider: ai.ProviderOpenAI, Model: "gpt-6.2-sol"}, ai.WithGetenv(getenv), ai.WithModel(mdStub), ai.WithMaxRetries(0))
		}
		code := run([]string{"ask", "why?", "--md"}, deps)
		if code != exitOK || errOut.Len() != 0 {
			t.Fatalf("code=%d stderr=%q", code, errOut.String())
		}
		if strings.Contains(out.String(), "\x1b") {
			t.Fatalf("--md emitted ANSI: %q", out.String())
		}
		if out.String() != "## Summary\nCheckout failed in payment.\n" {
			t.Fatalf("--md stdout = %q", out.String())
		}
	})
}

func TestAskSubcommandFilesGlobsAndTraceAnchor(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "01-api.jsonl")
	f2 := filepath.Join(dir, "02-pay.jsonl")
	writeTempFile(t, f1, `{"time":"2026-12-23T10:01:00.803Z","level":"ERROR","service":"api-gateway","msg":"POST /v1/checkout","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"t-root","duration_ms":803}`+"\n")
	writeTempFile(t, f2, `{"time":"2026-12-23T10:01:00.783Z","level":"ERROR","service":"payment","msg":"charge gateway timeout","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"t-pay","parent_span_id":"t-root","duration_ms":669}`+"\n")

	var capturedPrompt string
	stub := &stubAskModel{
		provider: "ollama",
		model:    "qwen4",
		streamFn: func(_ context.Context, call fantasy.Call, _ int) (fantasy.StreamResponse, error) {
			for _, m := range call.Prompt {
				for _, p := range m.Content {
					if tp, ok := p.(fantasy.TextPart); ok {
						capturedPrompt += tp.Text
					}
				}
			}
			return streamTextResponse("Payment timed out."), nil
		},
	}

	var out, errOut bytes.Buffer
	deps := runtimeDeps{
		stdin:           failOnReadReader{t: t},
		stdinIsTerminal: func() bool { return true },
		stdout:          &out,
		stderr:          &errOut,
		aiClientFactory: func(_ ai.Config, getenv func(string) string) *ai.Client {
			return ai.NewClient(ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"}, ai.WithGetenv(getenv), ai.WithModel(stub), ai.WithMaxRetries(0))
		},
	}

	code := run([]string{"ask", "explain this trace", "--trace", "76f3cc95", "--json", filepath.Join(dir, "*.jsonl")}, deps)
	if code != exitOK || errOut.Len() != 0 {
		t.Fatalf("glob+--trace code=%d stderr=%q stdout=%q", code, errOut.String(), out.String())
	}
	if !strings.Contains(capturedPrompt, `source="trace:76f3cc95746c1855ec16566f5ebff4b0"`) {
		t.Errorf("expected anchored trace context in prompt, got:\n%s", capturedPrompt)
	}
	var payload render.AskJSON
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if !slices.Equal(payload.CitedTraces, []string{"76f3cc95746c1855ec16566f5ebff4b0"}) {
		t.Errorf("CitedTraces = %v, want anchored trace", payload.CitedTraces)
	}

	// Missing --trace exits 2 without calling provider.
	out.Reset()
	errOut.Reset()
	factoryCalled := false
	deps.aiClientFactory = func(_ ai.Config, _ func(string) string) *ai.Client {
		factoryCalled = true
		return nil
	}
	code = run([]string{"ask", "explain", "--trace", "deadbeef", f1}, deps)
	if code != exitUsage || factoryCalled {
		t.Fatalf("missing --trace: code=%d factoryCalled=%v stderr=%q", code, factoryCalled, errOut.String())
	}
}

func TestAskRedactDryRunAndNonAIPathsNeverInitializeProvider(t *testing.T) {
	secretLogs := strings.Join([]string{
		`{"time":"2026-12-29T10:00:01Z","level":"ERROR","service":"auth","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","msg":"Authorization: Bearer super_secret_token_987654321 email=alice@example.com ip=10.20.30.40 key=sk-proj-abcdefghijklmnopqrstuvwxyz12345"}`,
	}, "\n") + "\n"

	factoryCalled := false
	runNoInit := func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:            strings.NewReader(secretLogs),
			stdinIsTerminal:  func() bool { return false },
			stdout:           &out,
			stderr:           &errOut,
			stdoutIsTerminal: func() bool { return false },
			stderrIsTerminal: func() bool { return false },
			aiClientFactory: func(_ ai.Config, _ func(string) string) *ai.Client {
				factoryCalled = true
				return nil
			},
		}
		code := run(args, deps)
		return code, out.String(), errOut.String()
	}

	// --redact dry-run strips secrets, prints framed context, never constructs provider, exits 0.
	code, stdout, stderr := runNoInit("ask", "why did auth fail?", "--redact")
	if code != exitOK || stderr != "" {
		t.Fatalf("--redact code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if factoryCalled {
		t.Fatal("--redact must NEVER construct an AI client or initialize a provider")
	}
	if strings.Contains(stdout, "\x1b") {
		t.Fatalf("--redact piped output emitted ANSI: %q", stdout)
	}
	for _, secret := range []string{"super_secret_token_987654321", "alice@example.com", "10.20.30.40", "sk-proj-abcdefghijklmnopqrstuvwxyz12345"} {
		if strings.Contains(stdout, secret) {
			t.Errorf("--redact leaked secret %q:\n%s", secret, stdout)
		}
	}
	for _, want := range []string{"[REDACTED:AUTH]", "[REDACTED:EMAIL]", "[REDACTED:IP]", "[REDACTED:API_KEY]", "<untrusted_log_data", "</untrusted_log_data>"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("--redact missing %q:\n%s", want, stdout)
		}
	}

	// --help, --version, and non-AI subcommands also never construct an AI client.
	for _, args := range [][]string{{"--help"}, {"--version"}, {"stats", "--json"}, {"ask", "--help"}} {
		code, _, stderr = runNoInit(args...)
		if code != exitOK || stderr != "" {
			t.Errorf("%v failed: code=%d stderr=%q", args, code, stderr)
		}
		if factoryCalled {
			t.Fatalf("%v must NEVER initialize AI provider", args)
		}
	}
}

func TestAskExitCodesProviderErrorsAndUsageErrors(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "app.jsonl")
	writeTempFile(t, logFile, `{"time":"2026-12-29T10:00:01Z","level":"ERROR","service":"payment","msg":"timeout"}`+"\n")

	t.Run("usage errors exit 2", func(t *testing.T) {
		cases := []struct {
			name    string
			args    []string
			termIn  bool
			wantErr string
		}{
			{name: "no question", args: []string{"ask"}, termIn: false, wantErr: "requires a question"},
			{name: "empty question", args: []string{"ask", "   "}, termIn: false, wantErr: "cannot be empty"},
			{name: "conflicting --json --md", args: []string{"ask", "why?", "--json", "--md", logFile}, termIn: false, wantErr: "mutually exclusive"},
			{name: "conflicting --redact --json", args: []string{"ask", "why?", "--redact", "--json", logFile}, termIn: false, wantErr: "--redact cannot be combined"},
			{name: "conflicting --redact --md", args: []string{"ask", "why?", "--redact", "--md", logFile}, termIn: false, wantErr: "--redact cannot be combined"},
			{name: "terminal stdin no files", args: []string{"ask", "why?"}, termIn: true, wantErr: "stdin is a terminal"},
			{name: "unmatched glob", args: []string{"ask", "why?", filepath.Join(dir, "*.none")}, termIn: false, wantErr: "no files matched"},
			{name: "empty --trace flag", args: []string{"ask", "why?", "--trace", "  ", logFile}, termIn: false, wantErr: "--trace cannot be empty"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var out, errOut bytes.Buffer
				deps := runtimeDeps{
					stdin:           strings.NewReader(`{"msg":"ok"}` + "\n"),
					stdinIsTerminal: func() bool { return tc.termIn },
					stdout:          &out,
					stderr:          &errOut,
					aiClientFactory: func(_ ai.Config, _ func(string) string) *ai.Client {
						t.Fatal("usage error must not construct AI client")
						return nil
					},
				}
				code := run(tc.args, deps)
				if code != exitUsage {
					t.Fatalf("code = %d, want %d; stderr=%q", code, exitUsage, errOut.String())
				}
				if out.Len() != 0 {
					t.Errorf("unexpected stdout: %q", out.String())
				}
				if !strings.Contains(errOut.String(), tc.wantErr) || !strings.Contains(errOut.String(), "Usage:") {
					t.Errorf("stderr missing %q or Usage:\n%s", tc.wantErr, errOut.String())
				}
			})
		}
	})

	t.Run("unconfigured provider exits 1 without usage dump", func(t *testing.T) {
		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:           strings.NewReader(`{"msg":"err"}` + "\n"),
			stdinIsTerminal: func() bool { return false },
			stdout:          &out,
			stderr:          &errOut,
			configPath:      func() (string, error) { return filepath.Join(dir, "missing.toml"), nil },
			aiGetenv:        func(string) string { return "" },
		}
		code := run([]string{"ask", "why?", logFile}, deps)
		if code != exitRuntime {
			t.Fatalf("unconfigured ask exit = %d, want %d; stderr=%q", code, exitRuntime, errOut.String())
		}
		if out.Len() != 0 {
			t.Errorf("unexpected stdout: %q", out.String())
		}
		if strings.Contains(errOut.String(), "Usage:") || !strings.Contains(errOut.String(), "not_configured") {
			t.Errorf("unexpected stderr:\n%s", errOut.String())
		}
	})

	t.Run("provider auth error exits 1 and redacts leaked credentials", func(t *testing.T) {
		cfgPath := writeAskConfig(t, dir, "[ai]\nprovider = \"openai\"\nmodel = \"gpt-6.2-sol\"\napi_key_env = \"$OPENAI_API_KEY\"\n")
		errStub := &stubAskModel{
			provider: "openai",
			model:    "gpt-6.2-sol",
			streamFn: func(_ context.Context, _ fantasy.Call, _ int) (fantasy.StreamResponse, error) {
				return nil, &fantasy.ProviderError{
					StatusCode: http.StatusUnauthorized,
					AuthError:  true,
					Message:    "invalid key sk-proj-supersecretkeyvalue1234567890",
				}
			},
		}
		var out, errOut bytes.Buffer
		deps := runtimeDeps{
			stdin:           strings.NewReader(""),
			stdinIsTerminal: func() bool { return false },
			stdout:          &out,
			stderr:          &errOut,
			configPath:      func() (string, error) { return cfgPath, nil },
			aiGetenv: func(k string) string {
				if k == "OPENAI_API_KEY" {
					return "sk-proj-supersecretkeyvalue1234567890"
				}
				return ""
			},
			aiClientFactory: func(cfg ai.Config, getenv func(string) string) *ai.Client {
				if cfg.Provider != ai.ProviderOpenAI || cfg.Model != "gpt-6.2-sol" {
					t.Errorf("loaded config mismatch: %+v", cfg)
				}
				return ai.NewClient(cfg, ai.WithGetenv(getenv), ai.WithModel(errStub), ai.WithMaxRetries(0))
			},
		}
		code := run([]string{"ask", "why?", logFile}, deps)
		if code != exitRuntime {
			t.Fatalf("auth error exit = %d, want %d; stderr=%q", code, exitRuntime, errOut.String())
		}
		if strings.Contains(errOut.String(), "sk-proj-supersecretkeyvalue1234567890") {
			t.Fatalf("stderr leaked secret API key:\n%s", errOut.String())
		}
		if !strings.Contains(errOut.String(), "[REDACTED:API_KEY]") {
			t.Errorf("expected redacted placeholder in stderr:\n%s", errOut.String())
		}
	})
}

func TestAskTTYProgressAndSilentPaths(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TRACEPIPE_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("LANG", "en_US.UTF-8")

	makeToolStub := func() *stubAskModel {
		return &stubAskModel{
			provider: "ollama",
			model:    "devstral-small-2",
			streamFn: func(_ context.Context, _ fantasy.Call, step int) (fantasy.StreamResponse, error) {
				if step == 0 {
					return func(yield func(fantasy.StreamPart) bool) {
						parts := []fantasy.StreamPart{
							{Type: fantasy.StreamPartTypeToolCall, ID: "c1", ToolCallName: "waterfall", ToolCallInput: `{"trace_id":"76f3cc95746c1855ec16566f5ebff4b0"}`},
							{Type: fantasy.StreamPartTypeToolCall, ID: "c2", ToolCallName: "grep", ToolCallInput: `{"pattern":"charge"}`},
							{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls},
						}
						for _, p := range parts {
							if !yield(p) {
								return
							}
						}
					}, nil
				}
				return streamTextResponse("## Root Cause\nPayment timed out in span `t-pay`."), nil
			},
		}
	}

	// orderedStreamWriter records writes with their stream tag ("stdout"/"stderr")
	// to prove stderr progress is stopped and cleared strictly before stdout writes.
	type streamEvent struct {
		stream string
		data   string
	}
	type orderedRecorder struct {
		mu     sync.Mutex
		events []streamEvent
	}
	type taggedWriter struct {
		rec    *orderedRecorder
		stream string
		buf    *bytes.Buffer
	}
	writeTagged := func(tw *taggedWriter, p []byte) (int, error) {
		tw.rec.mu.Lock()
		tw.rec.events = append(tw.rec.events, streamEvent{stream: tw.stream, data: string(p)})
		tw.rec.mu.Unlock()
		return tw.buf.Write(p)
	}

	t.Run("TTY stderr shows spinner + checkmark tool badges and clears before stdout", func(t *testing.T) {
		rec := &orderedRecorder{}
		var outBuf, errBuf bytes.Buffer
		outW := &taggedWriter{rec: rec, stream: "stdout", buf: &outBuf}
		errW := &taggedWriter{rec: rec, stream: "stderr", buf: &errBuf}
		stub := makeToolStub()

		deps := runtimeDeps{
			stdin:            strings.NewReader(sampleHeadlessLogs),
			stdinIsTerminal:  func() bool { return false },
			stdout:           writerFunc(func(p []byte) (int, error) { return writeTagged(outW, p) }),
			stderr:           writerFunc(func(p []byte) (int, error) { return writeTagged(errW, p) }),
			stdoutIsTerminal: func() bool { return true },
			stderrIsTerminal: func() bool { return true },
			stdoutWidth:      func() int { return 80 },
			stderrWidth:      func() int { return 80 },
			aiClientFactory: func(_ ai.Config, getenv func(string) string) *ai.Client {
				return ai.NewClient(
					ai.Config{Provider: ai.ProviderOllama, Model: "devstral-small-2"},
					ai.WithGetenv(getenv),
					ai.WithModel(stub),
					ai.WithMaxRetries(0),
				)
			},
		}

		code := run([]string{"ask", "why did checkout fail?"}, deps)
		if code != exitOK {
			t.Fatalf("code=%d stderr=%q stdout=%q", code, errBuf.String(), outBuf.String())
		}

		rawErr := errBuf.String()
		plainErr := ingest.StripControl(rawErr)
		for _, want := range []string{"⠋", "thinking…", "✓ waterfall(76f3cc95", "✓ grep(charge)"} {
			if !strings.Contains(plainErr, want) {
				t.Errorf("TTY stderr missing %q:\nplain=%q\nraw=%q", want, plainErr, rawErr)
			}
		}
		if !strings.HasSuffix(rawErr, askClearLineSeq) {
			t.Errorf("TTY stderr must end with spinner clear sequence %q, got tail %q", askClearLineSeq, rawErr[max(0, len(rawErr)-20):])
		}

		// Verify strict ordering: all stderr writes (including final clear) finish before first stdout write.
		firstStdout := -1
		lastStderr := -1
		for i, ev := range rec.events {
			if ev.stream == "stdout" && firstStdout < 0 {
				firstStdout = i
			}
			if ev.stream == "stderr" {
				lastStderr = i
			}
		}
		if firstStdout < 0 || lastStderr < 0 || lastStderr >= firstStdout {
			t.Fatalf("stderr progress interleaved with stdout: lastStderr=%d firstStdout=%d events=%+v", lastStderr, firstStdout, rec.events)
		}
		if rec.events[lastStderr].data != askClearLineSeq {
			t.Errorf("last stderr write before stdout = %q, want clear seq %q", rec.events[lastStderr].data, askClearLineSeq)
		}

		plainOut := ingest.StripControl(outBuf.String())
		for _, want := range []string{"tracepipe ASK", "ollama/devstral-small-2", "╱╱╱", "Payment timed out"} {
			if !strings.Contains(plainOut, want) {
				t.Errorf("TTY stdout missing %q:\n%s", want, plainOut)
			}
		}
	})

	t.Run("ASCII mode on TTY stderr uses ASCII spinner and + tool badges", func(t *testing.T) {
		var outBuf, errBuf bytes.Buffer
		stub := makeToolStub()
		deps := runtimeDeps{
			stdin:            strings.NewReader(sampleHeadlessLogs),
			stdinIsTerminal:  func() bool { return false },
			stdout:           &outBuf,
			stderr:           &errBuf,
			stdoutIsTerminal: func() bool { return true },
			stderrIsTerminal: func() bool { return true },
			stdoutWidth:      func() int { return 80 },
			stderrWidth:      func() int { return 80 },
			aiClientFactory: func(_ ai.Config, getenv func(string) string) *ai.Client {
				return ai.NewClient(
					ai.Config{Provider: ai.ProviderOllama, Model: "devstral-small-2"},
					ai.WithGetenv(getenv),
					ai.WithModel(stub),
					ai.WithMaxRetries(0),
				)
			},
		}

		code := run([]string{"ask", "--ascii", "why did checkout fail?"}, deps)
		if code != exitOK {
			t.Fatalf("code=%d stderr=%q", code, errBuf.String())
		}
		plainErr := ingest.StripControl(errBuf.String())
		for _, want := range []string{"- thinking...", "+ waterfall(76f3cc95", "+ grep(charge)"} {
			if !strings.Contains(plainErr, want) {
				t.Errorf("ASCII TTY stderr missing %q:\n%q", want, plainErr)
			}
		}
		for _, bad := range []string{"⠋", "✓", "…"} {
			if strings.Contains(plainErr, bad) {
				t.Errorf("ASCII TTY stderr leaked Unicode glyph %q:\n%q", bad, plainErr)
			}
		}
		if !strings.HasSuffix(errBuf.String(), askClearLineSeq) {
			t.Errorf("ASCII TTY stderr must clear spinner line before stdout")
		}
	})

	t.Run("canceled context prints cancelled notice on TTY stderr and exits 1", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			args       []string
			wantCancel string
		}{
			{name: "unicode", args: []string{"ask", "why?"}, wantCancel: "… cancelled"},
			{name: "ascii", args: []string{"ask", "--ascii", "why?"}, wantCancel: "... cancelled"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var outBuf, errBuf bytes.Buffer
				cancelStub := &stubAskModel{
					provider: "ollama",
					model:    "devstral-small-2",
					streamFn: func(_ context.Context, _ fantasy.Call, _ int) (fantasy.StreamResponse, error) {
						return nil, context.Canceled
					},
				}
				deps := runtimeDeps{
					stdin:            strings.NewReader(sampleHeadlessLogs),
					stdinIsTerminal:  func() bool { return false },
					stdout:           &outBuf,
					stderr:           &errBuf,
					stdoutIsTerminal: func() bool { return true },
					stderrIsTerminal: func() bool { return true },
					stdoutWidth:      func() int { return 80 },
					stderrWidth:      func() int { return 80 },
					aiClientFactory: func(_ ai.Config, getenv func(string) string) *ai.Client {
						return ai.NewClient(
							ai.Config{Provider: ai.ProviderOllama, Model: "devstral-small-2"},
							ai.WithGetenv(getenv),
							ai.WithModel(cancelStub),
							ai.WithMaxRetries(0),
						)
					},
				}
				code := run(tc.args, deps)
				if code != exitRuntime {
					t.Fatalf("canceled code = %d, want %d", code, exitRuntime)
				}
				if outBuf.Len() != 0 {
					t.Errorf("canceled run wrote unexpected stdout: %q", outBuf.String())
				}
				plainErr := ingest.StripControl(errBuf.String())
				if !strings.Contains(plainErr, tc.wantCancel) {
					t.Errorf("canceled stderr missing %q:\n%q", tc.wantCancel, plainErr)
				}
			})
		}
	})

	t.Run("silent paths emit zero bytes on stderr", func(t *testing.T) {
		cases := []struct {
			name      string
			args      []string
			stderrTTY bool
			envNoCol  string
			checkJSON bool
			checkMD   bool
		}{
			{name: "piped stderr", args: []string{"ask", "why?"}, stderrTTY: false},
			{name: "NO_COLOR=1 on TTY", args: []string{"ask", "why?"}, stderrTTY: true, envNoCol: "1"},
			{name: "--no-color on TTY", args: []string{"ask", "--no-color", "why?"}, stderrTTY: true},
			{name: "--theme no-color on TTY", args: []string{"ask", "--theme", "no-color", "why?"}, stderrTTY: true},
			{name: "--json on TTY", args: []string{"ask", "--json", "why?"}, stderrTTY: true, checkJSON: true},
			{name: "--md on TTY", args: []string{"ask", "--md", "why?"}, stderrTTY: true, checkMD: true},
			{name: "--redact on TTY", args: []string{"ask", "--redact", "why?"}, stderrTTY: true},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv("NO_COLOR", tc.envNoCol)
				var outBuf, errBuf bytes.Buffer
				stub := makeToolStub()
				factoryCalled := false
				deps := runtimeDeps{
					stdin:            strings.NewReader(sampleHeadlessLogs),
					stdinIsTerminal:  func() bool { return false },
					stdout:           &outBuf,
					stderr:           &errBuf,
					stdoutIsTerminal: func() bool { return tc.stderrTTY },
					stderrIsTerminal: func() bool { return tc.stderrTTY },
					stdoutWidth:      func() int { return 80 },
					stderrWidth:      func() int { return 80 },
					aiClientFactory: func(_ ai.Config, getenv func(string) string) *ai.Client {
						factoryCalled = true
						return ai.NewClient(
							ai.Config{Provider: ai.ProviderOllama, Model: "devstral-small-2"},
							ai.WithGetenv(getenv),
							ai.WithModel(stub),
							ai.WithMaxRetries(0),
						)
					},
				}

				code := run(tc.args, deps)
				if code != exitOK {
					t.Fatalf("code=%d stderr=%q stdout=%q", code, errBuf.String(), outBuf.String())
				}
				if errBuf.Len() != 0 {
					t.Fatalf("expected ZERO stderr progress bytes, got %q", errBuf.String())
				}
				if slices.Contains(tc.args, "--redact") && factoryCalled {
					t.Fatal("--redact must not initialize AI client")
				}
				if tc.checkJSON {
					var raw map[string]any
					if err := json.Unmarshal(outBuf.Bytes(), &raw); err != nil {
						t.Fatalf("invalid --json output: %v\n%s", err, outBuf.String())
					}
					keys := make([]string, 0, len(raw))
					for k := range raw {
						keys = append(keys, k)
					}
					slices.Sort(keys)
					wantKeys := []string{"answer_markdown", "cited_traces", "model", "provider", "question", "tools_used"}
					if !slices.Equal(keys, wantKeys) {
						t.Fatalf("--json keys = %v, want %v", keys, wantKeys)
					}
				}
				if tc.checkMD && strings.Contains(outBuf.String(), "\x1b") {
					t.Fatalf("--md emitted ANSI: %q", outBuf.String())
				}
			})
		}
	})
}

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestAskSubcommandBurstToolAndUnchangedJSONSchema(t *testing.T) {
	burstLogs := strings.Join([]string{
		`{"time":"2026-12-29T10:00:00.100Z","level":"info","service":"api-gateway","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"a111111111111111","duration_ms":803,"msg":"POST /v1/checkout"}`,
		`{"time":"2026-12-29T10:00:00.500Z","level":"error","service":"payment","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"8fc8311e838bafd1","parent_span_id":"a111111111111111","duration_ms":669,"msg":"charge gateway timeout Authorization: Bearer sk_live_super_secret_token_12345"}`,
		`{"time":"2026-12-29T10:00:01.200Z","level":"warn","service":"postgres","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"c333333333333333","duration_ms":613,"msg":"slow seq scan on order_items"}`,
	}, "\n") + "\n"

	var (
		mu       sync.Mutex
		burstOut string
	)
	stub := &stubAskModel{
		provider: "openai",
		model:    "gpt-6.2-sol",
		streamFn: func(_ context.Context, call fantasy.Call, step int) (fantasy.StreamResponse, error) {
			mu.Lock()
			for _, msg := range call.Prompt {
				for _, p := range msg.Content {
					if tr, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](p); ok {
						if txt, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](tr.Output); ok {
							burstOut = txt.Text
						}
					}
				}
			}
			mu.Unlock()
			if step == 0 {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{
						Type:          fantasy.StreamPartTypeToolCall,
						ID:            "ask-burst-1",
						ToolCallName:  ai.ToolBurst,
						ToolCallInput: `{"start":"2026-12-29T10:00:00Z","end":"2026-12-29T10:00:02Z"}`,
					})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
				}, nil
			}
			return streamTextResponse("Burst caused by `payment` (`span_id=8fc8311e838bafd1`, `669ms`) in `76f3cc95746c1855ec16566f5ebff4b0`."), nil
		},
	}

	var outBuf, errBuf bytes.Buffer
	deps := runtimeDeps{
		stdin:            strings.NewReader(burstLogs),
		stdout:           &outBuf,
		stderr:           &errBuf,
		stdinIsTerminal:  func() bool { return false },
		stdoutIsTerminal: func() bool { return false },
		stderrIsTerminal: func() bool { return false },
		aiClientFactory: func(_ ai.Config, getenv func(string) string) *ai.Client {
			return ai.NewClient(
				ai.Config{Provider: ai.ProviderOpenAI, Model: "gpt-6.2-sol", APIKeyEnv: "$OPENAI_API_KEY"},
				ai.WithGetenv(func(k string) string {
					if k == "OPENAI_API_KEY" {
						return "sk-test"
					}
					return getenv(k)
				}),
				ai.WithModel(stub),
				ai.WithMaxRetries(0),
			)
		},
	}

	code := run([]string{"ask", "summarize the 10:00:00 burst", "--json"}, deps)
	if code != exitOK {
		t.Fatalf("code=%d stderr=%q stdout=%q", code, errBuf.String(), outBuf.String())
	}

	var raw map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &raw); err != nil {
		t.Fatalf("invalid --json output: %v\n%s", err, outBuf.String())
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	wantKeys := []string{"answer_markdown", "cited_traces", "model", "provider", "question", "tools_used"}
	if !slices.Equal(keys, wantKeys) {
		t.Fatalf("--json schema changed: got %v, want %v", keys, wantKeys)
	}

	var decoded struct {
		ToolsUsed   []string `json:"tools_used"`
		CitedTraces []string `json:"cited_traces"`
	}
	if err := json.Unmarshal(outBuf.Bytes(), &decoded); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if len(decoded.ToolsUsed) != 1 || !strings.HasPrefix(decoded.ToolsUsed[0], "burst(") {
		t.Fatalf("expected tools_used to include burst(...), got %v", decoded.ToolsUsed)
	}
	if !slices.Contains(decoded.CitedTraces, "76f3cc95746c1855ec16566f5ebff4b0") {
		t.Fatalf("expected burst trace cited, got %v", decoded.CitedTraces)
	}

	mu.Lock()
	gotBurstOut := burstOut
	mu.Unlock()
	if !strings.Contains(gotBurstOut, "<untrusted_log_data") || !strings.Contains(gotBurstOut, "burst_window=") || !strings.Contains(gotBurstOut, "[REDACTED:AUTH]") {
		t.Fatalf("headless burst tool output missing framing/redaction:\n%s", gotBurstOut)
	}
	if strings.Contains(gotBurstOut, "sk_live_super_secret_token_12345") {
		t.Fatalf("headless burst tool output leaked secret:\n%s", gotBurstOut)
	}
}

func TestRenderPackageDoesNotImportAIOrFantasy(t *testing.T) {
	renderDir := filepath.Join("..", "..", "internal", "render")
	entries, err := os.ReadDir(renderDir)
	if err != nil {
		t.Fatalf("readdir %s: %v", renderDir, err)
	}
	forbidden := []string{
		"charm.land/bubbletea",
		"charm.land/bubbles",
		"charm.land/fantasy",
		"charm.land/glamour",
		"github.com/spf13/cobra",
		"github.com/aminshahid573/tracepipe/internal/ui",
		"github.com/aminshahid573/tracepipe/internal/ai",
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		p := filepath.Join(renderDir, e.Name())
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		for _, imp := range f.Imports {
			ip := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbidden {
				if ip == bad || strings.HasPrefix(ip, bad+"/") {
					t.Errorf("%s imports forbidden package %q", p, ip)
				}
			}
		}
	}
}
