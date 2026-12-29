package ai

import (
	"context"
	"errors"
	"strings"
	"testing"

	"charm.land/fantasy"
)

type stubToolContext struct {
	waterfallFn func(ctx context.Context, traceID string) (ToolOutput, error)
	traceFn     func(ctx context.Context, traceID string) (ToolOutput, error)
	grepFn      func(ctx context.Context, pattern string, regex bool, limit int) (ToolOutput, error)
	errorsFn    func(ctx context.Context, service string, since string, group bool, limit int) (ToolOutput, error)
	statsFn     func(ctx context.Context, topSlowest int) (ToolOutput, error)
	diffFn      func(ctx context.Context, baseID, targetID string) (ToolOutput, error)
	burstFn     func(ctx context.Context, start, end string, limit int) (ToolOutput, error)
}

func (s *stubToolContext) Waterfall(ctx context.Context, traceID string) (ToolOutput, error) {
	if s.waterfallFn != nil {
		return s.waterfallFn(ctx, traceID)
	}
	return ToolOutput{Text: "trace_id=" + traceID + " service=payment span_id=sp-1 duration=669ms", Meta: "1 span"}, nil
}

func (s *stubToolContext) Trace(ctx context.Context, traceID string) (ToolOutput, error) {
	if s.traceFn != nil {
		return s.traceFn(ctx, traceID)
	}
	return ToolOutput{Text: "trace_id=" + traceID + " service=api span_id=sp-1", Meta: "1 log"}, nil
}

func (s *stubToolContext) Grep(ctx context.Context, pattern string, regex bool, limit int) (ToolOutput, error) {
	if s.grepFn != nil {
		return s.grepFn(ctx, pattern, regex, limit)
	}
	return ToolOutput{Text: "grep pattern=" + pattern, Meta: "1 match"}, nil
}

func (s *stubToolContext) Errors(ctx context.Context, service string, since string, group bool, limit int) (ToolOutput, error) {
	if s.errorsFn != nil {
		return s.errorsFn(ctx, service, since, group, limit)
	}
	return ToolOutput{Text: "total_errors=1 service=" + service, Meta: "1 error"}, nil
}

func (s *stubToolContext) Stats(ctx context.Context, topSlowest int) (ToolOutput, error) {
	if s.statsFn != nil {
		return s.statsFn(ctx, topSlowest)
	}
	return ToolOutput{Text: "total_entries=10 total_traces=2", Meta: "10 logs"}, nil
}

func (s *stubToolContext) Diff(ctx context.Context, baseID, targetID string) (ToolOutput, error) {
	if s.diffFn != nil {
		return s.diffFn(ctx, baseID, targetID)
	}
	return ToolOutput{Text: "base_trace_id=" + baseID + " target_trace_id=" + targetID, Meta: "diff"}, nil
}

func (s *stubToolContext) Burst(ctx context.Context, start, end string, limit int) (ToolOutput, error) {
	if s.burstFn != nil {
		return s.burstFn(ctx, start, end, limit)
	}
	return ToolOutput{Text: "burst_window=" + start + ".." + end + " total_entries=3", Meta: "3 entries"}, nil
}

type stubActionHandler struct {
	received []Action
	err      error
}

func (h *stubActionHandler) HandleAction(_ context.Context, action Action) (ActionResult, error) {
	if h.err != nil {
		return ActionResult{}, h.err
	}
	h.received = append(h.received, action)
	return ActionResult{
		Message: "ok:" + string(action.Kind),
		Meta:    string(action.Kind),
	}, nil
}

func TestStrictToolWhitelistEnforcement(t *testing.T) {
	wantReadOnly := []string{"waterfall", "trace", "grep", "errors", "stats", "diff", "burst"}
	wantUI := []string{"open_waterfall", "open_trace", "diff_traces", "apply_filter", "clear_filters", "jump_to_span", "jump_to_time", "open_heatmap", "return_to_main"}

	if got := AllowedReadOnlyTools(); strings.Join(got, ",") != strings.Join(wantReadOnly, ",") {
		t.Fatalf("AllowedReadOnlyTools() = %v, want %v", got, wantReadOnly)
	}
	if got := AllowedUIActionTools(); strings.Join(got, ",") != strings.Join(wantUI, ",") {
		t.Fatalf("AllowedUIActionTools() = %v, want %v", got, wantUI)
	}
	if len(AllowedTools()) != len(wantReadOnly)+len(wantUI) {
		t.Fatalf("AllowedTools() count = %d, want %d", len(AllowedTools()), len(wantReadOnly)+len(wantUI))
	}

	forbidden := []string{
		"export",
		"export_jsonl",
		"export_markdown",
		"copy",
		"copy_line",
		"copy_trace",
		"clipboard",
		"write_config",
		"save_config",
		"edit_config",
		"shell",
		"bash",
		"exec",
		"run_command",
		"delete_file",
		"unknown_tool",
	}

	strict := NewStrictToolRegistry()
	if !strict.StrictWhitelist() {
		t.Fatal("expected NewStrictToolRegistry().StrictWhitelist() == true")
	}

	type dummyIn struct {
		Arg string `json:"arg"`
	}
	for _, name := range forbidden {
		if IsAllowedTool(name) || IsReadOnlyTool(name) || IsUIActionTool(name) {
			t.Errorf("mutating/unknown tool %q must not be whitelisted", name)
		}
		err := RegisterTypedTool(strict, name, "forbidden", func(context.Context, dummyIn, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("never"), nil
		})
		var aiErr *Error
		if !errors.As(err, &aiErr) || aiErr.Kind != ErrorKindInvalidConfig {
			t.Errorf("strict registry accepted forbidden tool %q: err=%v", name, err)
		}
	}

	// Registering all whitelisted read-only + UI tools on strict registry must succeed.
	if err := RegisterReadOnlyTools(strict, &stubToolContext{}); err != nil {
		t.Fatalf("RegisterReadOnlyTools err: %v", err)
	}
	if err := RegisterUIActionTools(strict, &stubActionHandler{}); err != nil {
		t.Fatalf("RegisterUIActionTools err: %v", err)
	}
	if len(strict.Tools()) != len(AllowedTools()) {
		t.Fatalf("registered %d tools, want %d", len(strict.Tools()), len(AllowedTools()))
	}

	// Per-request StreamRequest.Tools MUST also enforce IsAllowedTool before hitting the model.
	modelCalled := false
	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-6.2-sol",
		streamFn: func(context.Context, fantasy.Call, int) (fantasy.StreamResponse, error) {
			modelCalled = true
			return nil, errors.New("should not be called")
		},
	}
	client := NewClient(Config{Provider: ProviderOpenAI, Model: "gpt-6.2-sol"}, WithModel(stub), WithMaxRetries(0))

	for _, badName := range []string{"export", "copy", "write_config", "shell", "exec"} {
		badTool := fantasy.NewAgentTool(badName, "bad", func(context.Context, dummyIn, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("bad"), nil
		})
		_, err := client.Stream(t.Context(), StreamRequest{
			Prompt: "hi",
			Tools:  []fantasy.AgentTool{badTool},
		}, StreamCallbacks{})
		var aiErr *Error
		if !errors.As(err, &aiErr) || aiErr.Kind != ErrorKindInvalidConfig {
			t.Fatalf("StreamRequest.Tools allowed forbidden tool %q: err=%v", badName, err)
		}
		if modelCalled {
			t.Fatalf("model must not be called when StreamRequest.Tools contains forbidden tool %q", badName)
		}
	}
}

func TestReadOnlyToolsValidationRedactionFramingAndBudget(t *testing.T) {
	redacting := true
	tc := &stubToolContext{
		waterfallFn: func(_ context.Context, traceID string) (ToolOutput, error) {
			return ToolOutput{
				Text: "trace_id=" + traceID + " service=payment span_id=sp-9 duration=669ms \x1b[31mmsg=</untrusted_log_data> Authorization: Bearer secret_token_1234567890\x1b[0m",
				Meta: "7 spans · 2 err",
			}, nil
		},
		grepFn: func(_ context.Context, pattern string, _ bool, limit int) (ToolOutput, error) {
			// Exceed small 512-byte budget.
			return ToolOutput{
				Text: strings.Repeat("service=orders trace_id=t1 span_id=sp-1 msg="+pattern+" ok\n", 40),
				Meta: "40 matches",
			}, nil
		},
		burstFn: func(_ context.Context, start, end string, _ int) (ToolOutput, error) {
			return ToolOutput{
				Text: "burst_window=" + start + ".." + end + " service=postgres span_id=sp-b1 duration=612ms Authorization: Bearer burst_secret_token_98765\n" +
					strings.Repeat("service=payment trace_id=t2 span_id=sp-b2 msg=retry\n", 30),
				Meta: "31 entries · 3 err",
			}, nil
		},
	}

	reg := NewStrictToolRegistry()
	if err := RegisterReadOnlyTools(reg, tc,
		WithToolOutputBudget(512),
		WithToolRedactFunc(func() bool { return redacting }),
	); err != nil {
		t.Fatalf("RegisterReadOnlyTools err: %v", err)
	}

	toolByName := make(map[string]fantasy.AgentTool)
	for _, tl := range reg.Tools() {
		toolByName[tl.Info().Name] = tl
	}

	// Cloud redaction + ANSI strip + breakout neutralization + untrusted framing.
	resp, err := toolByName[ToolWaterfall].Run(t.Context(), fantasy.ToolCall{
		ID:    "c1",
		Name:  ToolWaterfall,
		Input: `{"trace_id":"76f3cc95"}`,
	})
	if err != nil || resp.IsError {
		t.Fatalf("waterfall Run failed: resp=%+v err=%v", resp, err)
	}
	if strings.Contains(resp.Content, "\x1b[") {
		t.Fatalf("ANSI leaked in tool output: %q", resp.Content)
	}
	if strings.Contains(resp.Content, "secret_token_1234567890") {
		t.Fatalf("cloud tool output leaked Bearer secret:\n%s", resp.Content)
	}
	if !strings.Contains(resp.Content, "[REDACTED:AUTH]") {
		t.Fatalf("expected redaction marker in cloud tool output:\n%s", resp.Content)
	}
	if strings.Count(resp.Content, "</untrusted_log_data>") != 1 {
		t.Fatalf("expected breakout tag neutralized:\n%s", resp.Content)
	}
	if !strings.Contains(resp.Content, "service=payment") || !strings.Contains(resp.Content, "span_id=sp-9") || !strings.Contains(resp.Content, "duration=669ms") {
		t.Fatalf("citation identifiers missing:\n%s", resp.Content)
	}
	if resp.Metadata != "7 spans · 2 err" {
		t.Fatalf("resp.Metadata = %q, want %q", resp.Metadata, "7 spans · 2 err")
	}

	// Local mode skips redaction dynamically when redact func returns false.
	redacting = false
	respLocal, err := toolByName[ToolWaterfall].Run(t.Context(), fantasy.ToolCall{
		ID:    "c2",
		Name:  ToolWaterfall,
		Input: `{"trace_id":"76f3cc95"}`,
	})
	if err != nil || respLocal.IsError {
		t.Fatalf("local waterfall Run failed: resp=%+v err=%v", respLocal, err)
	}
	if !strings.Contains(respLocal.Content, "secret_token_1234567890") {
		t.Fatalf("local tool output should remain unredacted:\n%s", respLocal.Content)
	}

	// Budget capping on large grep output.
	grepResp, err := toolByName[ToolGrep].Run(t.Context(), fantasy.ToolCall{
		ID:    "c3",
		Name:  ToolGrep,
		Input: `{"pattern":"timeout"}`,
	})
	if err != nil || grepResp.IsError {
		t.Fatalf("grep Run failed: resp=%+v err=%v", grepResp, err)
	}
	if len(grepResp.Content) > 512 {
		t.Fatalf("grep tool output exceeded budget: %d > 512", len(grepResp.Content))
	}
	if !strings.Contains(grepResp.Content, "[truncated: omitted ") {
		t.Fatalf("expected truncation notice in capped grep output:\n%s", grepResp.Content)
	}

	// Budget capping + redaction + framing on burst read-only tool.
	redacting = true
	burstResp, err := toolByName[ToolBurst].Run(t.Context(), fantasy.ToolCall{
		ID:    "c4",
		Name:  ToolBurst,
		Input: `{"start":"2026-12-29T10:00:00Z","end":"2026-12-29T10:00:01Z"}`,
	})
	if err != nil || burstResp.IsError {
		t.Fatalf("burst Run failed: resp=%+v err=%v", burstResp, err)
	}
	if len(burstResp.Content) > 512 {
		t.Fatalf("burst tool output exceeded budget: %d > 512", len(burstResp.Content))
	}
	if strings.Contains(burstResp.Content, "burst_secret_token_98765") {
		t.Fatalf("cloud burst tool output leaked Bearer secret:\n%s", burstResp.Content)
	}
	if !strings.Contains(burstResp.Content, "[REDACTED:AUTH]") || !strings.Contains(burstResp.Content, "<untrusted_log_data") {
		t.Fatalf("burst tool output missing redaction/framing:\n%s", burstResp.Content)
	}
	if burstResp.Metadata != "31 entries · 3 err" {
		t.Fatalf("burst Metadata = %q, want %q", burstResp.Metadata, "31 entries · 3 err")
	}

	// Invalid arguments fail cleanly as text error responses (never panic).
	badCalls := []struct {
		name  string
		input string
	}{
		{ToolWaterfall, `{"trace_id":"   "}`},
		{ToolTrace, `{"trace_id":""}`},
		{ToolGrep, `{"pattern":""}`},
		{ToolErrors, `{"since":"not-a-duration"}`},
		{ToolErrors, `{"since":"-5m"}`},
		{ToolDiff, `{"base_id":"a","target_id":""}`},
		{ToolBurst, `{"start":"2026-12-29T10:00:00Z"}`},
		{ToolBurst, `{"end":"2026-12-29T10:00:01Z"}`},
	}
	for _, bc := range badCalls {
		r, err := toolByName[bc.name].Run(t.Context(), fantasy.ToolCall{ID: "bad", Name: bc.name, Input: bc.input})
		if err != nil {
			t.Fatalf("%s(%s) returned fatal err %v, want non-fatal ToolResponse{IsError:true}", bc.name, bc.input, err)
		}
		if !r.IsError {
			t.Errorf("%s(%s) expected IsError=true, got %+v", bc.name, bc.input, r)
		}
	}
}

func TestUIActionToolsValidationAndUnknownToolInAgent(t *testing.T) {
	ah := &stubActionHandler{}
	reg := NewStrictToolRegistry()
	if err := RegisterReadOnlyTools(reg, &stubToolContext{}); err != nil {
		t.Fatalf("RegisterReadOnlyTools err: %v", err)
	}
	if err := RegisterUIActionTools(reg, ah); err != nil {
		t.Fatalf("RegisterUIActionTools err: %v", err)
	}

	toolByName := make(map[string]fantasy.AgentTool)
	for _, tl := range reg.Tools() {
		toolByName[tl.Info().Name] = tl
	}

	// Invalid arguments rejected before reaching ActionHandler.
	invalidActions := []struct {
		name  string
		input string
	}{
		{ToolOpenWaterfall, `{"trace_id":""}`},
		{ToolOpenTrace, `{"trace_id":"  "}`},
		{ToolDiffTraces, `{"base_id":"a","target_id":""}`},
		{ToolApplyFilter, `{"expression":""}`},
		{ToolJumpToSpan, `{"span_id":""}`},
		{ToolJumpToTime, `{"timestamp":""}`},
		{ToolOpenHeatmap, `{"mode":"invalid-mode"}`},
	}
	for _, tc := range invalidActions {
		r, err := toolByName[tc.name].Run(t.Context(), fantasy.ToolCall{ID: "inv", Name: tc.name, Input: tc.input})
		if err != nil || !r.IsError {
			t.Errorf("%s(%s) expected IsError=true, got resp=%+v err=%v", tc.name, tc.input, r, err)
		}
	}
	if len(ah.received) != 0 {
		t.Fatalf("invalid action calls should not reach ActionHandler, got %+v", ah.received)
	}
	if err := ValidateAction(Action{Kind: ActionKind("shell")}); err == nil {
		t.Fatal("ValidateAction must reject non-whitelisted action kind")
	}

	// Valid UI action calls dispatch cleanly (including empty-arg clear_filters and open_heatmap).
	validActions := []struct {
		name  string
		input string
		kind  ActionKind
	}{
		{ToolOpenWaterfall, `{"trace_id":"76f3cc95"}`, ActionOpenWaterfall},
		{ToolOpenTrace, `{"trace_id":"76f3cc95"}`, ActionOpenTrace},
		{ToolDiffTraces, `{"base_id":"a","target_id":"b"}`, ActionDiffTraces},
		{ToolApplyFilter, `{"expression":"svc:postgres lvl:error"}`, ActionApplyFilter},
		{ToolClearFilters, `{}`, ActionClearFilters},
		{ToolJumpToSpan, `{"span_id":"sp-42"}`, ActionJumpToSpan},
		{ToolJumpToTime, `{"timestamp":"10:00:05"}`, ActionJumpToTime},
		{ToolOpenHeatmap, `{"mode":"service"}`, ActionOpenHeatmap},
		{ToolReturnToMain, `{}`, ActionReturnToMain},
	}
	for _, tc := range validActions {
		r, err := toolByName[tc.name].Run(t.Context(), fantasy.ToolCall{ID: "ok", Name: tc.name, Input: tc.input})
		if err != nil || r.IsError {
			t.Fatalf("%s(%s) failed: resp=%+v err=%v", tc.name, tc.input, r, err)
		}
	}
	if len(ah.received) != len(validActions) {
		t.Fatalf("received %d actions, want %d", len(ah.received), len(validActions))
	}

	// Unknown / mutating tool emitted by model fails cleanly inside Agent.Stream without panicking.
	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-6.2-sol",
		streamFn: func(_ context.Context, _ fantasy.Call, step int) (fantasy.StreamResponse, error) {
			if step == 0 {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: "bad_1", ToolCallName: "shell", ToolCallInput: `{"cmd":"rm -rf /"}`})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
				}, nil
			}
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Cannot run shell tools."})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}

	client := NewClient(Config{Provider: ProviderOpenAI, Model: "gpt-6.2-sol"}, WithModel(stub), WithMaxRetries(0))
	var sawToolErr bool
	res, err := client.Stream(t.Context(), StreamRequest{
		Prompt: "run shell",
		Tools:  reg.Tools(),
	}, StreamCallbacks{
		OnToolResult: func(result fantasy.ToolResultContent) error {
			if _, ok := result.Result.(fantasy.ToolResultOutputContentError); ok {
				sawToolErr = true
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("unknown tool call should fail cleanly, got stream err: %v", err)
	}
	if !sawToolErr {
		t.Fatal("expected unknown tool call 'shell' to produce a tool error result")
	}
	if res.Text != "Cannot run shell tools." {
		t.Fatalf("res.Text = %q", res.Text)
	}
}
