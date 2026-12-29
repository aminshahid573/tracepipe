package ai

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/fantasy"
)

const (
	// DefaultToolOutputBudgetBytes caps the framed text returned by any single
	// read-only analysis tool so tool outputs stay compact within the 32 KB
	// prompt context budget.
	DefaultToolOutputBudgetBytes = 8 * 1024

	// DefaultGrepLimit is the default maximum number of matches returned by grep.
	DefaultGrepLimit = 25
	// MaxGrepLimit is the hard upper bound on grep matches per tool call.
	MaxGrepLimit = 100

	// DefaultErrorsLimit is the default maximum number of error rows or groups.
	DefaultErrorsLimit = 20
	// MaxErrorsLimit is the hard upper bound on error rows or groups per call.
	MaxErrorsLimit = 100

	// DefaultStatsTopSlowest is the default number of slowest traces returned by stats.
	DefaultStatsTopSlowest = 5
	// MaxStatsTopSlowest is the hard upper bound on slowest traces returned by stats.
	MaxStatsTopSlowest = 20

	// DefaultBurstLimit is the default maximum number of representative entries
	// returned by the read-only burst tool.
	DefaultBurstLimit = 25
	// MaxBurstLimit is the hard upper bound on entries returned by burst.
	MaxBurstLimit = 100
)

// Whitelisted read-only analysis tool names.
const (
	ToolWaterfall = "waterfall"
	ToolTrace     = "trace"
	ToolGrep      = "grep"
	ToolErrors    = "errors"
	ToolStats     = "stats"
	ToolDiff      = "diff"
	ToolBurst     = "burst"
)

// Whitelisted non-destructive UI action tool names.
const (
	ToolOpenWaterfall = "open_waterfall"
	ToolOpenTrace     = "open_trace"
	ToolDiffTraces    = "diff_traces"
	ToolApplyFilter   = "apply_filter"
	ToolClearFilters  = "clear_filters"
	ToolJumpToSpan    = "jump_to_span"
	ToolJumpToTime    = "jump_to_time"
	ToolOpenHeatmap   = "open_heatmap"
	ToolReturnToMain  = "return_to_main"
)

var allowedReadOnlyToolOrder = []string{
	ToolWaterfall,
	ToolTrace,
	ToolGrep,
	ToolErrors,
	ToolStats,
	ToolDiff,
	ToolBurst,
}

var allowedUIActionToolOrder = []string{
	ToolOpenWaterfall,
	ToolOpenTrace,
	ToolDiffTraces,
	ToolApplyFilter,
	ToolClearFilters,
	ToolJumpToSpan,
	ToolJumpToTime,
	ToolOpenHeatmap,
	ToolReturnToMain,
}

var allowedReadOnlyToolSet = map[string]struct{}{
	ToolWaterfall: {},
	ToolTrace:     {},
	ToolGrep:      {},
	ToolErrors:    {},
	ToolStats:     {},
	ToolDiff:      {},
	ToolBurst:     {},
}

var allowedUIActionToolSet = map[string]struct{}{
	ToolOpenWaterfall: {},
	ToolOpenTrace:     {},
	ToolDiffTraces:    {},
	ToolApplyFilter:   {},
	ToolClearFilters:  {},
	ToolJumpToSpan:    {},
	ToolJumpToTime:    {},
	ToolOpenHeatmap:   {},
	ToolReturnToMain:  {},
}

// AllowedReadOnlyTools returns the strict list of permitted read-only analysis
// tool names in deterministic order.
func AllowedReadOnlyTools() []string {
	out := make([]string, len(allowedReadOnlyToolOrder))
	copy(out, allowedReadOnlyToolOrder)
	return out
}

// AllowedUIActionTools returns the strict list of permitted non-destructive UI
// action tool names in deterministic order.
func AllowedUIActionTools() []string {
	out := make([]string, len(allowedUIActionToolOrder))
	copy(out, allowedUIActionToolOrder)
	return out
}

// AllowedTools returns the full strict whitelist of permitted AI tool names
// (read-only analysis + non-destructive UI actions). Mutating tools such as
// export, copy, config write, or shell execution are never permitted.
func AllowedTools() []string {
	out := make([]string, 0, len(allowedReadOnlyToolOrder)+len(allowedUIActionToolOrder))
	out = append(out, allowedReadOnlyToolOrder...)
	out = append(out, allowedUIActionToolOrder...)
	return out
}

// IsReadOnlyTool reports whether name is in the read-only analysis whitelist.
func IsReadOnlyTool(name string) bool {
	_, ok := allowedReadOnlyToolSet[strings.TrimSpace(name)]
	return ok
}

// IsUIActionTool reports whether name is in the non-destructive UI action whitelist.
func IsUIActionTool(name string) bool {
	_, ok := allowedUIActionToolSet[strings.TrimSpace(name)]
	return ok
}

// IsAllowedTool reports whether name is in TracePipe's strict non-destructive
// AI tool whitelist.
func IsAllowedTool(name string) bool {
	return IsReadOnlyTool(name) || IsUIActionTool(name)
}

// ValidateToolWhitelist verifies that every tool in tools is non-nil, has a
// unique name, and belongs to IsAllowedTool. Any non-whitelisted or mutating
// tool (export, copy, config write, shell, etc.) is rejected.
func ValidateToolWhitelist(tools []fantasy.AgentTool) error {
	if len(tools) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tools))
	for _, t := range tools {
		if t == nil {
			return &Error{
				Kind:    ErrorKindInvalidConfig,
				Message: "cannot use nil AI tool",
			}
		}
		name := strings.TrimSpace(t.Info().Name)
		if name == "" {
			return &Error{
				Kind:    ErrorKindInvalidConfig,
				Message: "cannot use AI tool with empty name",
			}
		}
		if !IsAllowedTool(name) {
			return &Error{
				Kind:    ErrorKindInvalidConfig,
				Message: fmt.Sprintf("AI tool %q is not in the non-destructive tool whitelist", name),
			}
		}
		if _, dup := seen[name]; dup {
			return &Error{
				Kind:    ErrorKindInvalidConfig,
				Message: fmt.Sprintf("duplicate AI tool %q", name),
			}
		}
		seen[name] = struct{}{}
	}
	return nil
}

// ToolOutput is the compact text result returned by a ToolContext read-only
// analysis method alongside an optional short pill metadata summary.
type ToolOutput struct {
	Text string
	Meta string
}

// ToolContext abstracts read-only TracePipe log/trace queries so package ai
// stays completely decoupled from store, trace, filter, and UI packages.
type ToolContext interface {
	Waterfall(ctx context.Context, traceID string) (ToolOutput, error)
	Trace(ctx context.Context, traceID string) (ToolOutput, error)
	Grep(ctx context.Context, pattern string, regex bool, limit int) (ToolOutput, error)
	Errors(ctx context.Context, service string, since string, group bool, limit int) (ToolOutput, error)
	Stats(ctx context.Context, topSlowest int) (ToolOutput, error)
	Diff(ctx context.Context, baseID, targetID string) (ToolOutput, error)
	Burst(ctx context.Context, start, end string, limit int) (ToolOutput, error)
}

// ActionKind identifies a whitelisted, non-destructive UI navigation or filter
// action requested by an AI tool.
type ActionKind string

const (
	ActionOpenWaterfall ActionKind = ToolOpenWaterfall
	ActionOpenTrace     ActionKind = ToolOpenTrace
	ActionDiffTraces    ActionKind = ToolDiffTraces
	ActionApplyFilter   ActionKind = ToolApplyFilter
	ActionClearFilters  ActionKind = ToolClearFilters
	ActionJumpToSpan    ActionKind = ToolJumpToSpan
	ActionJumpToTime    ActionKind = ToolJumpToTime
	ActionOpenHeatmap   ActionKind = ToolOpenHeatmap
	ActionReturnToMain  ActionKind = ToolReturnToMain
)

// Action describes a single validated non-destructive UI action emitted by an
// AI tool and consumed by internal/ui.
type Action struct {
	Kind        ActionKind
	TraceID     string
	BaseID      string
	TargetID    string
	Expression  string
	SpanID      string
	Timestamp   string
	HeatmapMode string
}

// ActionResult is returned by ActionHandler after validating and emitting a UI
// action.
type ActionResult struct {
	Message string // confirmation text returned to the language model
	Summary string // compact human summary (e.g. "opened waterfall #76f3cc…b0")
	Meta    string // optional short pill metadata
}

// ActionHandler validates and dispatches non-destructive UI actions from
// internal/ai without importing Bubble Tea or internal/ui.
type ActionHandler interface {
	HandleAction(ctx context.Context, action Action) (ActionResult, error)
}

// ValidateAction verifies that action uses a whitelisted non-destructive
// ActionKind and carries valid, sanitized arguments.
func ValidateAction(action Action) error {
	if !IsUIActionTool(string(action.Kind)) {
		return fmt.Errorf("unsupported UI action %q", strings.TrimSpace(string(action.Kind)))
	}
	switch action.Kind {
	case ActionOpenWaterfall, ActionOpenTrace:
		if sanitizeToolArg(action.TraceID) == "" {
			return fmt.Errorf("%s requires a non-empty trace_id", action.Kind)
		}
	case ActionDiffTraces:
		if sanitizeToolArg(action.BaseID) == "" || sanitizeToolArg(action.TargetID) == "" {
			return fmt.Errorf("%s requires non-empty base_id and target_id", action.Kind)
		}
	case ActionApplyFilter:
		if sanitizeToolArg(action.Expression) == "" {
			return fmt.Errorf("%s requires a non-empty expression", action.Kind)
		}
	case ActionClearFilters, ActionReturnToMain:
		// No arguments required.
	case ActionJumpToSpan:
		if sanitizeToolArg(action.SpanID) == "" {
			return fmt.Errorf("%s requires a non-empty span_id", action.Kind)
		}
	case ActionJumpToTime:
		if sanitizeToolArg(action.Timestamp) == "" {
			return fmt.Errorf("%s requires a non-empty timestamp", action.Kind)
		}
	case ActionOpenHeatmap:
		mode := strings.ToLower(sanitizeToolArg(action.HeatmapMode))
		if mode != "" && mode != "severity" && mode != "service" {
			return fmt.Errorf("%s mode must be \"severity\" or \"service\", got %q", action.Kind, mode)
		}
	}
	return nil
}

// ToolOption configures tool registration behavior such as output byte budget
// and dynamic cloud redaction.
type ToolOption func(*toolConfig)

type toolConfig struct {
	outputBudget int
	shouldRedact func() bool
}

// WithToolOutputBudget sets the maximum framed byte budget for each read-only
// tool response. Values <= 0 fall back to DefaultToolOutputBudgetBytes.
func WithToolOutputBudget(maxBytes int) ToolOption {
	return func(c *toolConfig) {
		if maxBytes > 0 {
			c.outputBudget = maxBytes
		}
	}
}

// WithToolRedactFunc configures a callback queried at tool execution time to
// decide whether read-only tool outputs must be redacted (true for cloud
// providers, false for local providers).
func WithToolRedactFunc(fn func() bool) ToolOption {
	return func(c *toolConfig) {
		c.shouldRedact = fn
	}
}

func resolveToolConfig(opts []ToolOption) toolConfig {
	cfg := toolConfig{
		outputBudget: DefaultToolOutputBudgetBytes,
		shouldRedact: func() bool { return true },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.outputBudget <= 0 {
		cfg.outputBudget = DefaultToolOutputBudgetBytes
	}
	if cfg.shouldRedact == nil {
		cfg.shouldRedact = func() bool { return true }
	}
	return cfg
}

// Typed input structs for read-only analysis tools.
type (
	WaterfallInput struct {
		TraceID string `json:"trace_id" description:"Trace or correlation ID (exact or unambiguous prefix)"`
	}

	TraceInput struct {
		TraceID string `json:"trace_id" description:"Trace or correlation ID (exact or unambiguous prefix)"`
	}

	GrepInput struct {
		Pattern string `json:"pattern" description:"Substring or RE2 regex pattern to search logs"`
		Regex   bool   `json:"regex,omitempty" description:"Treat pattern as a Go RE2 regular expression"`
		Limit   int    `json:"limit,omitempty" description:"Maximum number of matching entries to return (default 25, max 100)"`
	}

	ErrorsInput struct {
		Service string `json:"service,omitempty" description:"Optional exact service name filter"`
		Since   string `json:"since,omitempty" description:"Optional Go duration window relative to newest log (e.g. 5m, 1h)"`
		Group   bool   `json:"group,omitempty" description:"Group similar error messages into patterns"`
		Limit   int    `json:"limit,omitempty" description:"Maximum number of error entries or groups to return (default 20, max 100)"`
	}

	StatsInput struct {
		TopSlowest int `json:"top_slowest,omitempty" description:"Number of slowest traces to include (default 5, max 20)"`
	}

	DiffInput struct {
		BaseID   string `json:"base_id" description:"Baseline trace ID (Trace A, exact or unambiguous prefix)"`
		TargetID string `json:"target_id" description:"Target trace ID (Trace B, exact or unambiguous prefix)"`
	}

	BurstInput struct {
		Start string `json:"start,omitempty" description:"Optional inclusive window start timestamp (RFC3339, YYYY-MM-DD HH:MM:SS, or HH:MM:SS); omit with end to inspect the active heatmap burst bucket"`
		End   string `json:"end,omitempty" description:"Optional exclusive window end timestamp (RFC3339, YYYY-MM-DD HH:MM:SS, or HH:MM:SS); omit with start to inspect the active heatmap burst bucket"`
		Limit int    `json:"limit,omitempty" description:"Maximum number of representative entries to return (default 25, max 100)"`
	}
)

// Typed input structs for non-destructive UI action tools.
type (
	OpenWaterfallInput struct {
		TraceID string `json:"trace_id" description:"Trace ID (exact or unambiguous prefix) to open in waterfall view"`
	}

	OpenTraceInput struct {
		TraceID string `json:"trace_id" description:"Trace ID (exact or unambiguous prefix) to isolate in trace view"`
	}

	DiffTracesInput struct {
		BaseID   string `json:"base_id" description:"Baseline trace ID (Trace A, exact or unambiguous prefix)"`
		TargetID string `json:"target_id" description:"Comparison trace ID (Trace B, exact or unambiguous prefix)"`
	}

	ApplyFilterInput struct {
		Expression string `json:"expression" description:"TracePipe filter expression (e.g. svc:postgres lvl:error duration>500ms)"`
	}

	ClearFiltersInput struct{}

	JumpToSpanInput struct {
		SpanID string `json:"span_id" description:"Span ID (exact or unambiguous prefix) to jump to"`
	}

	JumpToTimeInput struct {
		Timestamp string `json:"timestamp" description:"Timestamp (RFC3339, YYYY-MM-DD HH:MM:SS, or HH:MM:SS) to jump to"`
	}

	OpenHeatmapInput struct {
		Mode string `json:"mode,omitempty" description:"Heatmap Y-axis mode: severity or service"`
	}

	ReturnToMainInput struct{}
)

// RegisterReadOnlyTools registers TracePipe's 7 whitelisted read-only analysis
// tools (waterfall, trace, grep, errors, stats, diff, burst) onto reg using tc.
func RegisterReadOnlyTools(reg *ToolRegistry, tc ToolContext, opts ...ToolOption) error {
	if reg == nil {
		return &Error{Kind: ErrorKindInvalidConfig, Message: "tool registry cannot be nil"}
	}
	if tc == nil {
		return &Error{Kind: ErrorKindInvalidConfig, Message: "read-only tool context cannot be nil"}
	}
	cfg := resolveToolConfig(opts)

	formatReadOnly := func(toolName string, out ToolOutput, err error) (fantasy.ToolResponse, error) {
		if err != nil {
			msg := sanitizeToolError(err, cfg.shouldRedact())
			return fantasy.NewTextErrorResponse(msg), nil
		}
		pc := PrepareContext(ContextInput{
			Source: "tool:" + toolName,
			Text:   out.Text,
			Budget: cfg.outputBudget,
			Redact: cfg.shouldRedact(),
		})
		resp := fantasy.NewTextResponse(pc.FramedText)
		if meta := sanitizeToolMeta(out.Meta); meta != "" {
			resp.Metadata = meta
		}
		return resp, nil
	}

	if err := RegisterTypedTool(
		reg,
		ToolWaterfall,
		"Inspect a trace's span waterfall (nesting, offsets, durations, errors, critical path) by trace_id or unambiguous prefix.",
		func(ctx context.Context, in WaterfallInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			id := sanitizeToolArg(in.TraceID)
			if id == "" {
				return fantasy.NewTextErrorResponse("waterfall requires a non-empty trace_id"), nil
			}
			out, err := tc.Waterfall(ctx, id)
			return formatReadOnly(ToolWaterfall, out, err)
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolTrace,
		"List chronological log entries with timestamps, deltas, service, span_id, and duration for a trace_id or unambiguous prefix.",
		func(ctx context.Context, in TraceInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			id := sanitizeToolArg(in.TraceID)
			if id == "" {
				return fantasy.NewTextErrorResponse("trace requires a non-empty trace_id"), nil
			}
			out, err := tc.Trace(ctx, id)
			return formatReadOnly(ToolTrace, out, err)
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolGrep,
		"Search buffered logs by plain substring or RE2 regex pattern, returning matching entries with trace_id, span_id, service, and duration.",
		func(ctx context.Context, in GrepInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			pat := sanitizeToolArg(in.Pattern)
			if pat == "" {
				return fantasy.NewTextErrorResponse("grep requires a non-empty pattern"), nil
			}
			limit := clampToolInt(in.Limit, DefaultGrepLimit, MaxGrepLimit)
			out, err := tc.Grep(ctx, pat, in.Regex, limit)
			return formatReadOnly(ToolGrep, out, err)
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolErrors,
		"Summarize ERROR-level logs across the buffer with optional service filter, since duration (e.g. 5m), grouping, and limit.",
		func(ctx context.Context, in ErrorsInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			svc := sanitizeToolArg(in.Service)
			since := sanitizeToolArg(in.Since)
			if since != "" {
				d, err := time.ParseDuration(since)
				if err != nil || d <= 0 {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("invalid since duration %q: expected positive Go duration like 5m or 1h", since)), nil
				}
			}
			limit := clampToolInt(in.Limit, DefaultErrorsLimit, MaxErrorsLimit)
			out, err := tc.Errors(ctx, svc, since, in.Group, limit)
			return formatReadOnly(ToolErrors, out, err)
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolStats,
		"Compute stream summary statistics: entry/trace/error counts, per-service error rates and p50/p95/max latencies, and slowest traces.",
		func(ctx context.Context, in StatsInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			top := clampToolInt(in.TopSlowest, DefaultStatsTopSlowest, MaxStatsTopSlowest)
			out, err := tc.Stats(ctx, top)
			return formatReadOnly(ToolStats, out, err)
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolDiff,
		"Compare two traces (base_id vs target_id) and return aligned span duration deltas and error regressions.",
		func(ctx context.Context, in DiffInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			baseID := sanitizeToolArg(in.BaseID)
			targetID := sanitizeToolArg(in.TargetID)
			if baseID == "" || targetID == "" {
				return fantasy.NewTextErrorResponse("diff requires non-empty base_id and target_id"), nil
			}
			out, err := tc.Diff(ctx, baseID, targetID)
			return formatReadOnly(ToolDiff, out, err)
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolBurst,
		"Inspect concurrent failures, level/service counts, sample traces, and representative entries in a heatmap burst bucket or explicit [start, end) time window.",
		func(ctx context.Context, in BurstInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			start := sanitizeToolArg(in.Start)
			end := sanitizeToolArg(in.End)
			if (start == "") != (end == "") {
				return fantasy.NewTextErrorResponse("burst requires both start and end timestamps, or omit both to inspect the selected heatmap bucket"), nil
			}
			limit := clampToolInt(in.Limit, DefaultBurstLimit, MaxBurstLimit)
			out, err := tc.Burst(ctx, start, end, limit)
			return formatReadOnly(ToolBurst, out, err)
		},
	); err != nil {
		return err
	}

	return nil
}

// RegisterUIActionTools registers TracePipe's 8 whitelisted non-destructive UI
// action tools onto reg using ah. Never registers mutating tools (export, copy,
// config write, shell).
func RegisterUIActionTools(reg *ToolRegistry, ah ActionHandler, opts ...ToolOption) error {
	if reg == nil {
		return &Error{Kind: ErrorKindInvalidConfig, Message: "tool registry cannot be nil"}
	}
	if ah == nil {
		return &Error{Kind: ErrorKindInvalidConfig, Message: "UI action handler cannot be nil"}
	}
	cfg := resolveToolConfig(opts)

	execAction := func(ctx context.Context, action Action) (fantasy.ToolResponse, error) {
		if err := ValidateAction(action); err != nil {
			return fantasy.NewTextErrorResponse(sanitizeToolError(err, cfg.shouldRedact())), nil
		}
		res, err := ah.HandleAction(ctx, action)
		if err != nil {
			return fantasy.NewTextErrorResponse(sanitizeToolError(err, cfg.shouldRedact())), nil
		}
		msg := strings.TrimSpace(stripControl(res.Message))
		if msg == "" {
			if sum := strings.TrimSpace(stripControl(res.Summary)); sum != "" {
				msg = sum
			} else {
				msg = fmt.Sprintf("Executed %s", action.Kind)
			}
		}
		resp := fantasy.NewTextResponse(msg)
		if meta := sanitizeToolMeta(res.Meta); meta != "" {
			resp.Metadata = meta
		}
		return resp, nil
	}

	if err := RegisterTypedTool(
		reg,
		ToolOpenWaterfall,
		"Open the span waterfall view in the main pane for trace_id (exact or unambiguous prefix).",
		func(ctx context.Context, in OpenWaterfallInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return execAction(ctx, Action{
				Kind:    ActionOpenWaterfall,
				TraceID: sanitizeToolArg(in.TraceID),
			})
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolOpenTrace,
		"Isolate and open the chronological trace view in the main pane for trace_id (exact or unambiguous prefix).",
		func(ctx context.Context, in OpenTraceInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return execAction(ctx, Action{
				Kind:    ActionOpenTrace,
				TraceID: sanitizeToolArg(in.TraceID),
			})
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolDiffTraces,
		"Open the two-trace diff view in the main pane comparing base_id (Trace A) against target_id (Trace B).",
		func(ctx context.Context, in DiffTracesInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return execAction(ctx, Action{
				Kind:     ActionDiffTraces,
				BaseID:   sanitizeToolArg(in.BaseID),
				TargetID: sanitizeToolArg(in.TargetID),
			})
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolApplyFilter,
		"Apply a TracePipe filter expression to the main log table (e.g. svc:postgres lvl:error duration>500ms).",
		func(ctx context.Context, in ApplyFilterInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return execAction(ctx, Action{
				Kind:       ActionApplyFilter,
				Expression: sanitizeToolArg(in.Expression),
			})
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolClearFilters,
		"Clear all active filters in the main log table and restore the pre-filter scroll position.",
		func(ctx context.Context, _ ClearFiltersInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return execAction(ctx, Action{Kind: ActionClearFilters})
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolJumpToSpan,
		"Jump the main pane cursor to a specific span_id (exact or unambiguous prefix).",
		func(ctx context.Context, in JumpToSpanInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return execAction(ctx, Action{
				Kind:   ActionJumpToSpan,
				SpanID: sanitizeToolArg(in.SpanID),
			})
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolJumpToTime,
		"Jump the main log table cursor to the first entry at or near the given timestamp.",
		func(ctx context.Context, in JumpToTimeInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return execAction(ctx, Action{
				Kind:      ActionJumpToTime,
				Timestamp: sanitizeToolArg(in.Timestamp),
			})
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolOpenHeatmap,
		"Open the time-series heatmap card above the log table in severity or service mode.",
		func(ctx context.Context, in OpenHeatmapInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return execAction(ctx, Action{
				Kind:        ActionOpenHeatmap,
				HeatmapMode: strings.ToLower(sanitizeToolArg(in.Mode)),
			})
		},
	); err != nil {
		return err
	}

	if err := RegisterTypedTool(
		reg,
		ToolReturnToMain,
		"Return from waterfall, trace, diff, or context view back to the main log table, preserving prior scroll and filter state.",
		func(ctx context.Context, _ ReturnToMainInput, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return execAction(ctx, Action{Kind: ActionReturnToMain})
		},
	); err != nil {
		return err
	}

	return nil
}

func sanitizeToolArg(s string) string {
	s = stripControl(s)
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func sanitizeToolMeta(s string) string {
	s = sanitizeToolArg(s)
	s = strings.ReplaceAll(s, "\t", " ")
	if len(s) > 48 {
		s = truncateUTF8(s, 48)
	}
	return s
}

func sanitizeToolError(err error, redact bool) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(stripControl(err.Error()))
	if redact {
		msg = Redact(msg)
	}
	if msg == "" {
		return "tool call failed"
	}
	return msg
}

func clampToolInt(v, defVal, maxVal int) int {
	if v <= 0 {
		return defVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}
