package ai

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	"charm.land/fantasy"
)

// ToolRegistry holds typed fantasy.AgentTool implementations registered for an
// AI client. When strictWhitelist is enabled (via NewStrictToolRegistry),
// Register rejects any tool not in TracePipe's non-destructive whitelist.
type ToolRegistry struct {
	mu              sync.RWMutex
	strictWhitelist bool
	tools           []fantasy.AgentTool
	index           map[string]int
}

// NewToolRegistry creates an empty ToolRegistry.
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{
		index: make(map[string]int),
	}
}

// NewStrictToolRegistry creates an empty ToolRegistry that enforces
// IsAllowedTool on every Register call, rejecting any mutating or unknown tool.
func NewStrictToolRegistry() *ToolRegistry {
	return &ToolRegistry{
		strictWhitelist: true,
		index:           make(map[string]int),
	}
}

// StrictWhitelist reports whether r enforces TracePipe's non-destructive tool
// whitelist on Register.
func (r *ToolRegistry) StrictWhitelist() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.strictWhitelist
}

// Register adds a fantasy.AgentTool to the registry. It rejects nil tools,
// empty tool names, duplicate names, and (when strict whitelist is enabled)
// any tool outside IsAllowedTool.
func (r *ToolRegistry) Register(tool fantasy.AgentTool) error {
	if tool == nil {
		return &Error{
			Kind:    ErrorKindInvalidConfig,
			Message: "cannot register nil AI tool",
		}
	}
	name := strings.TrimSpace(tool.Info().Name)
	if name == "" {
		return &Error{
			Kind:    ErrorKindInvalidConfig,
			Message: "cannot register AI tool with empty name",
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.strictWhitelist && !IsAllowedTool(name) {
		return &Error{
			Kind:    ErrorKindInvalidConfig,
			Message: fmt.Sprintf("AI tool %q is not in the non-destructive tool whitelist", name),
		}
	}
	if r.index == nil {
		r.index = make(map[string]int)
	}
	if _, exists := r.index[name]; exists {
		return &Error{
			Kind:    ErrorKindInvalidConfig,
			Message: fmt.Sprintf("duplicate AI tool registration %q", name),
		}
	}
	r.index[name] = len(r.tools)
	r.tools = append(r.tools, tool)
	return nil
}

// RegisterTypedTool creates a typed fantasy.AgentTool with automatic JSON
// schema generation via fantasy.NewAgentTool and registers it on r.
func RegisterTypedTool[TInput any](
	r *ToolRegistry,
	name string,
	description string,
	fn func(ctx context.Context, input TInput, call fantasy.ToolCall) (fantasy.ToolResponse, error),
) error {
	if r == nil {
		return &Error{
			Kind:    ErrorKindInvalidConfig,
			Message: "tool registry cannot be nil",
		}
	}
	if strings.TrimSpace(name) == "" {
		return &Error{
			Kind:    ErrorKindInvalidConfig,
			Message: "cannot register AI tool with empty name",
		}
	}
	if fn == nil {
		return &Error{
			Kind:    ErrorKindInvalidConfig,
			Message: fmt.Sprintf("handler for AI tool %q cannot be nil", name),
		}
	}
	return r.Register(fantasy.NewAgentTool(name, description, fn))
}

// Tools returns a defensive copy of all registered tools in registration order.
func (r *ToolRegistry) Tools() []fantasy.AgentTool {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.tools) == 0 {
		return nil
	}
	out := make([]fantasy.AgentTool, len(r.tools))
	copy(out, r.tools)
	return out
}

// Names returns the registered tool names in registration order.
func (r *ToolRegistry) Names() []string {
	tools := r.Tools()
	if len(tools) == 0 {
		return nil
	}
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Info().Name
	}
	return names
}

// StreamRequest describes a single streaming turn against a fantasy.Agent.
//
// Tools, when non-empty, overrides the client's ToolRegistry for this turn and
// is always validated against IsAllowedTool (rejecting any mutating or
// non-whitelisted tool).
type StreamRequest struct {
	Prompt       string
	Messages     []fantasy.Message
	Context      *ContextInput
	SystemPrompt string
	MaxSteps     int
	Tools        []fantasy.AgentTool
}

// StreamCallbacks receives streaming events from fantasy.Agent.Stream.
type StreamCallbacks struct {
	OnReasoningStart func(id string) error
	OnReasoningDelta func(id, delta string) error
	OnReasoningEnd   func(id string) error
	OnTextDelta      func(id, delta string) error
	OnToolCall       func(call fantasy.ToolCallContent) error
	OnToolResult     func(result fantasy.ToolResultContent) error
	OnStepFinish     func(step fantasy.StepResult) error
}

// StreamResult summarizes the completed (or canceled) streaming turn.
type StreamResult struct {
	Text         string
	Reasoning    string
	Usage        fantasy.Usage
	Metadata     Metadata
	FinishReason fantasy.FinishReason
	Steps        []fantasy.StepResult
	Cancelled    bool
	Context      *PreparedContext
}

// ClientOption configures a Client without triggering any provider or network
// initialization.
type ClientOption func(*Client)

// WithGetenv overrides os.Getenv for API key template resolution.
func WithGetenv(fn func(string) string) ClientOption {
	return func(c *Client) {
		if fn != nil {
			c.getenv = fn
		}
	}
}

// WithHTTPClient sets a custom HTTP client used when building providers lazily.
func WithHTTPClient(hc *http.Client) ClientOption {
	return func(c *Client) {
		c.httpClient = hc
	}
}

// WithSystemPrompt overrides DefaultSystemPrompt for the client.
func WithSystemPrompt(prompt string) ClientOption {
	return func(c *Client) {
		c.systemPrompt = prompt
	}
}

// WithToolRegistry attaches a ToolRegistry to the client.
func WithToolRegistry(reg *ToolRegistry) ClientOption {
	return func(c *Client) {
		if reg != nil {
			c.tools = reg
		}
	}
}

// WithTools registers one or more fantasy.AgentTool instances on the client.
// Any invalid/duplicate registration is recorded and returned lazily on Stream
// or via RegisterTool.
func WithTools(tools ...fantasy.AgentTool) ClientOption {
	return func(c *Client) {
		if c.tools == nil {
			c.tools = NewToolRegistry()
		}
		for _, t := range tools {
			if err := c.tools.Register(t); err != nil && c.initErr == nil {
				c.initErr = err
			}
		}
	}
}

// WithModel injects a pre-built fantasy.LanguageModel (primarily for tests
// using stub models without network calls).
func WithModel(model fantasy.LanguageModel) ClientOption {
	return func(c *Client) {
		c.injectedModel = model
	}
}

// WithMaxRetries overrides fantasy's retry limit for agent calls.
func WithMaxRetries(n int) ClientOption {
	return func(c *Client) {
		v := max(n, 0)
		c.maxRetries = &v
	}
}

// Client manages lazy fantasy provider/model initialization and streaming agent
// execution. Constructing a Client with zero-value Config performs no I/O, no
// provider construction, and no network calls.
type Client struct {
	mu            sync.Mutex
	cfg           Config
	getenv        func(string) string
	httpClient    *http.Client
	systemPrompt  string
	tools         *ToolRegistry
	maxRetries    *int
	injectedModel fantasy.LanguageModel
	cachedModel   fantasy.LanguageModel
	initErr       error
}

// NewClient constructs a lazy AI client. No provider or network work happens
// until Stream or ResolveModel is called.
func NewClient(cfg Config, opts ...ClientOption) *Client {
	c := &Client{
		cfg:          cfg,
		getenv:       os.Getenv,
		systemPrompt: DefaultSystemPrompt(),
		tools:        NewToolRegistry(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// IsConfigured reports whether the client is ready to handle requests without
// performing any network I/O or provider initialization.
func (c *Client) IsConfigured() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.injectedModel != nil {
		return true
	}
	return c.cfg.IsConfigured(c.getenv)
}

// Metadata returns the current provider/model/locality/redaction metadata.
func (c *Client) Metadata() Metadata {
	c.mu.Lock()
	defer c.mu.Unlock()
	meta := c.cfg.Metadata()
	if c.injectedModel != nil {
		if meta.Provider == "" {
			if id, ok := NormalizeProviderID(c.injectedModel.Provider()); ok {
				meta.Provider = id
			} else {
				meta.Provider = ProviderID(c.injectedModel.Provider())
			}
		}
		if meta.Model == "" {
			meta.Model = c.injectedModel.Model()
		}
	}
	return meta
}

// UpdateConfig updates the provider/model configuration at runtime and clears
// any lazily cached LanguageModel so the next request rebuilds cleanly.
func (c *Client) UpdateConfig(cfg Config) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	c.cachedModel = nil
}

// ToolRegistry returns the client's ToolRegistry for registering typed tools.
func (c *Client) ToolRegistry() *ToolRegistry {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tools
}

// RegisterTool registers a fantasy.AgentTool on the client.
func (c *Client) RegisterTool(tool fantasy.AgentTool) error {
	return c.ToolRegistry().Register(tool)
}

// DryRunRedact prepares untrusted log context using the client's budget (and
// forced redaction for `--redact` dry-run inspection) without constructing a
// provider or making any network call.
func (c *Client) DryRunRedact(input ContextInput) PreparedContext {
	c.mu.Lock()
	cfg := c.cfg
	c.mu.Unlock()
	if input.Budget <= 0 {
		input.Budget = cfg.EffectiveContextBudget()
	}
	input.Redact = true
	return PrepareContext(input)
}

// ResolveModel lazily validates config and constructs the fantasy.LanguageModel
// on first use. Subsequent calls reuse the cached model until UpdateConfig.
func (c *Client) ResolveModel(ctx context.Context) (fantasy.LanguageModel, Metadata, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.initErr != nil {
		return nil, c.cfg.Metadata(), c.initErr
	}
	if c.injectedModel != nil {
		meta := c.cfg.Metadata()
		if meta.Provider == "" {
			meta.Provider = ProviderID(c.injectedModel.Provider())
		}
		if meta.Model == "" {
			meta.Model = c.injectedModel.Model()
		}
		return c.injectedModel, meta, nil
	}
	if c.cachedModel != nil {
		return c.cachedModel, c.cfg.Metadata(), nil
	}

	model, err := buildLanguageModel(ctx, c.cfg, c.getenv, c.httpClient)
	if err != nil {
		return nil, c.cfg.Metadata(), err
	}
	c.cachedModel = model
	return model, c.cfg.Metadata(), nil
}

// Stream runs a streaming agent turn via fantasy.NewAgent and agent.Stream,
// applying prompt-injection framing, context budgeting, and cloud redaction.
//
// Provider panics are recovered and converted into structured *Error values.
// On context cancellation, partial streamed text is preserved in StreamResult
// with Cancelled=true alongside a classified *Error (ErrorKindCanceled).
func (c *Client) Stream(ctx context.Context, req StreamRequest, cb StreamCallbacks) (*StreamResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	meta := c.Metadata()
	if err := ctx.Err(); err != nil {
		return &StreamResult{
			Metadata:  meta,
			Cancelled: true,
		}, ClassifyError(err, meta.Provider, meta.Model)
	}

	model, meta, err := c.ResolveModel(ctx)
	if err != nil {
		return &StreamResult{Metadata: meta}, ClassifyError(err, meta.Provider, meta.Model)
	}

	c.mu.Lock()
	cfg := c.cfg
	defaultSys := c.systemPrompt
	tools := c.tools.Tools()
	maxRetries := c.maxRetries
	c.mu.Unlock()

	if len(req.Tools) > 0 {
		if err := ValidateToolWhitelist(req.Tools); err != nil {
			return &StreamResult{Metadata: meta}, ClassifyError(err, meta.Provider, meta.Model)
		}
		tools = make([]fantasy.AgentTool, len(req.Tools))
		copy(tools, req.Tools)
	}

	systemPrompt := strings.TrimSpace(req.SystemPrompt)
	if systemPrompt == "" {
		systemPrompt = defaultSys
	}

	promptText := stripControl(req.Prompt)
	if cfg.ShouldRedact() && promptText != "" {
		promptText = Redact(promptText)
	}

	var preparedCtx *PreparedContext
	if req.Context != nil {
		ctxIn := *req.Context
		if ctxIn.Budget <= 0 {
			ctxIn.Budget = cfg.EffectiveContextBudget()
		}
		if cfg.ShouldRedact() {
			ctxIn.Redact = true
		}
		pc := PrepareContext(ctxIn)
		preparedCtx = &pc
		if promptText != "" {
			promptText = pc.FramedText + "\n\n" + promptText
		} else {
			promptText = pc.FramedText
		}
	}

	if strings.TrimSpace(promptText) == "" && len(req.Messages) == 0 {
		return &StreamResult{
			Metadata: meta,
			Context:  preparedCtx,
		}, &Error{
			Kind:     ErrorKindInvalidConfig,
			Provider: meta.Provider,
			Model:    meta.Model,
			Message:  "prompt must not be empty when no messages are provided",
		}
	}

	agentOpts := []fantasy.AgentOption{
		fantasy.WithSystemPrompt(systemPrompt),
	}
	if len(tools) > 0 {
		agentOpts = append(agentOpts, fantasy.WithTools(tools...))
	}
	if maxRetries != nil {
		agentOpts = append(agentOpts, fantasy.WithMaxRetries(*maxRetries))
	}
	if req.MaxSteps > 0 {
		agentOpts = append(agentOpts, fantasy.WithStopConditions(fantasy.StepCountIs(req.MaxSteps)))
	}

	agent := fantasy.NewAgent(model, agentOpts...)

	var (
		textMu       sync.Mutex
		textBuf      strings.Builder
		reasoningBuf strings.Builder
		tagSplitter  = newThinkTagSplitter()
		emitText     = func(id, delta string) error {
			if delta == "" {
				return nil
			}
			textMu.Lock()
			textBuf.WriteString(delta)
			textMu.Unlock()
			if cb.OnTextDelta != nil {
				return cb.OnTextDelta(id, delta)
			}
			return nil
		}
		emitReasoning = func(id, delta string) error {
			if delta == "" {
				return nil
			}
			textMu.Lock()
			reasoningBuf.WriteString(delta)
			textMu.Unlock()
			if cb.OnReasoningDelta != nil {
				return cb.OnReasoningDelta(id, delta)
			}
			return nil
		}
		streamCb = fantasy.AgentStreamCall{
			Prompt:   promptText,
			Messages: req.Messages,
			OnReasoningStart: func(id string, _ fantasy.ReasoningContent) error {
				if cb.OnReasoningStart != nil {
					return cb.OnReasoningStart(id)
				}
				return nil
			},
			OnReasoningDelta: func(id, delta string) error {
				return emitReasoning(id, delta)
			},
			OnReasoningEnd: func(id string, _ fantasy.ReasoningContent) error {
				if cb.OnReasoningEnd != nil {
					return cb.OnReasoningEnd(id)
				}
				return nil
			},
			OnTextDelta: func(id, delta string) error {
				if delta == "" {
					return nil
				}
				for _, ch := range tagSplitter.Feed(delta) {
					switch ch.kind {
					case thinkChunkStart:
						if cb.OnReasoningStart != nil {
							if err := cb.OnReasoningStart(id); err != nil {
								return err
							}
						}
					case thinkChunkReasoning:
						if err := emitReasoning(id, ch.text); err != nil {
							return err
						}
					case thinkChunkEnd:
						if cb.OnReasoningEnd != nil {
							if err := cb.OnReasoningEnd(id); err != nil {
								return err
							}
						}
					case thinkChunkText:
						if err := emitText(id, ch.text); err != nil {
							return err
						}
					}
				}
				return nil
			},
			OnToolCall:   cb.OnToolCall,
			OnToolResult: cb.OnToolResult,
			OnStepFinish: cb.OnStepFinish,
		}
	)

	agentRes, runErr := runAgentStreamSafe(ctx, agent, streamCb, meta.Provider, meta.Model)

	for _, ch := range tagSplitter.Flush() {
		switch ch.kind {
		case thinkChunkReasoning:
			_ = emitReasoning("think", ch.text)
		case thinkChunkEnd:
			if cb.OnReasoningEnd != nil {
				_ = cb.OnReasoningEnd("think")
			}
		case thinkChunkText:
			_ = emitText("text", ch.text)
		}
	}

	textMu.Lock()
	accumulated := textBuf.String()
	accumulatedReasoning := reasoningBuf.String()
	textMu.Unlock()

	if runErr != nil {
		classified := ClassifyError(runErr, meta.Provider, meta.Model)
		return &StreamResult{
			Text:      accumulated,
			Reasoning: accumulatedReasoning,
			Metadata:  meta,
			Cancelled: IsCanceled(classified),
			Context:   preparedCtx,
		}, classified
	}

	res := &StreamResult{
		Text:      accumulated,
		Reasoning: accumulatedReasoning,
		Metadata:  meta,
		Context:   preparedCtx,
	}
	if agentRes != nil {
		res.Usage = agentRes.TotalUsage
		res.Steps = agentRes.Steps
		res.FinishReason = agentRes.Response.FinishReason
		if res.Text == "" {
			res.Text = agentRes.Response.Content.Text()
		}
		if res.Reasoning == "" {
			res.Reasoning = agentRes.Response.Content.ReasoningText()
		}
	}
	return res, nil
}

type thinkChunkKind uint8

const (
	thinkChunkText thinkChunkKind = iota
	thinkChunkStart
	thinkChunkReasoning
	thinkChunkEnd
)

type thinkChunk struct {
	kind thinkChunkKind
	text string
}

// thinkTagSplitter separates inline <think>...</think> blocks emitted by local
// reasoning models (e.g. Qwen/DeepSeek on Ollama or LM Studio) from visible
// answer text across arbitrary streaming chunk boundaries.
type thinkTagSplitter struct {
	inThink bool
	pending string
}

func newThinkTagSplitter() *thinkTagSplitter {
	return &thinkTagSplitter{}
}

func (s *thinkTagSplitter) Feed(delta string) []thinkChunk {
	if delta == "" {
		return nil
	}
	s.pending += delta
	var out []thinkChunk

	for len(s.pending) > 0 {
		if !s.inThink {
			const openTag = "<think>"
			if idx := strings.Index(s.pending, openTag); idx >= 0 {
				if idx > 0 {
					out = append(out, thinkChunk{kind: thinkChunkText, text: s.pending[:idx]})
				}
				s.pending = s.pending[idx+len(openTag):]
				s.inThink = true
				out = append(out, thinkChunk{kind: thinkChunkStart})
				continue
			}
			keep := partialTagSuffixLen(s.pending, openTag)
			emit := s.pending[:len(s.pending)-keep]
			s.pending = s.pending[len(s.pending)-keep:]
			if emit != "" {
				out = append(out, thinkChunk{kind: thinkChunkText, text: emit})
			}
			break
		}

		const closeTag = "</think>"
		if idx := strings.Index(s.pending, closeTag); idx >= 0 {
			if idx > 0 {
				out = append(out, thinkChunk{kind: thinkChunkReasoning, text: s.pending[:idx]})
			}
			s.pending = s.pending[idx+len(closeTag):]
			// Trim a single leading newline right after </think> so the answer
			// starts cleanly without an extra blank line.
			s.pending = strings.TrimPrefix(s.pending, "\n")
			s.inThink = false
			out = append(out, thinkChunk{kind: thinkChunkEnd})
			continue
		}
		keep := partialTagSuffixLen(s.pending, closeTag)
		emit := s.pending[:len(s.pending)-keep]
		s.pending = s.pending[len(s.pending)-keep:]
		if emit != "" {
			out = append(out, thinkChunk{kind: thinkChunkReasoning, text: emit})
		}
		break
	}
	return out
}

func (s *thinkTagSplitter) Flush() []thinkChunk {
	if s.pending == "" && !s.inThink {
		return nil
	}
	var out []thinkChunk
	if s.pending != "" {
		kind := thinkChunkText
		if s.inThink {
			kind = thinkChunkReasoning
		}
		out = append(out, thinkChunk{kind: kind, text: s.pending})
		s.pending = ""
	}
	if s.inThink {
		s.inThink = false
		out = append(out, thinkChunk{kind: thinkChunkEnd})
	}
	return out
}

// partialTagSuffixLen returns the longest suffix length of s (strictly shorter
// than tag) that is a prefix of tag, so tags split across deltas are never
// leaked as plain text.
func partialTagSuffixLen(s, tag string) int {
	maxK := len(tag) - 1
	if len(s) < maxK {
		maxK = len(s)
	}
	for k := maxK; k > 0; k-- {
		if strings.HasSuffix(s, tag[:k]) {
			return k
		}
	}
	return 0
}

func runAgentStreamSafe(
	ctx context.Context,
	agent fantasy.Agent,
	call fantasy.AgentStreamCall,
	provider ProviderID,
	model string,
) (res *fantasy.AgentResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &Error{
				Kind:     ErrorKindProvider,
				Provider: provider,
				Model:    model,
				Message:  sanitizeErrorMessage(fmt.Sprintf("provider panic recovered: %v", r)),
			}
		}
	}()
	return agent.Stream(ctx, call)
}
