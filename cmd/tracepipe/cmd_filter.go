package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/render"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

type filterSpec struct {
	matcher     filter.Matcher
	hasMinDelta bool
	minDelta    time.Duration
}

type filterFlags struct {
	services   []string
	levels     []string
	trace      string
	minDeltaMS int64
	grep       string
	expr       string
}

func newFilterCommand(deps runtimeDeps, state *rootState, customThemes []theme.Theme) *cobra.Command {
	var fl filterFlags

	cmd := &cobra.Command{
		Use:           "filter [file...]",
		Short:         "Stream filtered log entries without opening the TUI",
		Args:          cobra.ArbitraryArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, posArgs []string) error {
			if state.cfg.ShowHelp {
				writeUsageWithOpts(deps.stdout, deps.stdoutOpts(state.cfg))
				return nil
			}

			spec, err := buildFilterSpec(cmd, fl)
			if err != nil {
				return usageError(err)
			}

			files, err := resolveInputFiles(state.flagFiles, posArgs)
			if err != nil {
				return usageError(err)
			}
			return runFilterStream(cmd.Context(), state.cfg, spec, files, deps, customThemes)
		},
	}

	lf := cmd.Flags()
	lf.StringArrayVar(&fl.services, "svc", nil, "filter by service name (repeatable or comma-separated)")
	lf.StringArrayVar(&fl.levels, "lvl", nil, "filter by level name: debug, info, warn, error (repeatable or comma-separated)")
	lf.StringVar(&fl.trace, "trace", "", "filter by correlation/trace ID or prefix")
	lf.Int64Var(&fl.minDeltaMS, "min-delta", 0, "minimum inter-entry delta in integer milliseconds")
	lf.StringVar(&fl.grep, "grep", "", "filter entries matching a Go RE2 regular expression or substring")
	lf.StringVar(&fl.expr, "expr", "", "structured v1 filter expression (e.g. 'level:error status>=500 duration>500ms')")

	return cmd
}

func buildFilterSpec(cmd *cobra.Command, fl filterFlags) (filterSpec, error) {
	var matchers []filter.Matcher
	var spec filterSpec

	if flagChanged(cmd, "lvl") {
		tokens, err := splitCommaValues(fl.levels, "--lvl")
		if err != nil {
			return filterSpec{}, err
		}
		parsed := make([]parser.Level, 0, len(tokens))
		for _, tok := range tokens {
			lvl, ok := filter.ParseLevel(tok)
			if !ok {
				return filterSpec{}, fmt.Errorf("invalid value %q for --lvl (use debug, info, warn, error)", render.SanitizeInline(tok))
			}
			parsed = append(parsed, lvl)
		}
		matchers = append(matchers, filter.OnlyLevels(parsed...))
	}

	if flagChanged(cmd, "svc") {
		services, err := splitCommaValues(fl.services, "--svc")
		if err != nil {
			return filterSpec{}, err
		}
		matchers = append(matchers, filter.NewServiceFilter(services...))
	}

	if flagChanged(cmd, "trace") {
		if strings.TrimSpace(fl.trace) == "" {
			return filterSpec{}, errors.New("--trace cannot be empty")
		}
		matchers = append(matchers, filter.NewTracePrefixFilter(fl.trace))
	}

	if flagChanged(cmd, "expr") {
		if strings.TrimSpace(fl.expr) == "" {
			return filterSpec{}, errors.New("--expr cannot be empty")
		}
		expr, err := filter.ParseExpression(fl.expr)
		if err != nil {
			return filterSpec{}, fmt.Errorf("invalid --expr: %w", err)
		}
		matchers = append(matchers, expr)
	}

	if flagChanged(cmd, "grep") {
		if fl.grep == "" {
			return filterSpec{}, errors.New("--grep cannot be empty")
		}
		srch, err := filter.CompileSearch(fl.grep, true)
		if err != nil {
			return filterSpec{}, fmt.Errorf("invalid --grep regex: %w", err)
		}
		matchers = append(matchers, srch)
	}

	if flagChanged(cmd, "min-delta") {
		if fl.minDeltaMS < 0 {
			return filterSpec{}, fmt.Errorf("invalid value %d for --min-delta: must be >= 0", fl.minDeltaMS)
		}
		spec.hasMinDelta = true
		spec.minDelta = time.Duration(fl.minDeltaMS) * time.Millisecond
	}

	spec.matcher = filter.And(matchers...)
	return spec, nil
}

func flagChanged(cmd *cobra.Command, name string) bool {
	if cmd == nil {
		return false
	}
	f := cmd.Flags().Lookup(name)
	return f != nil && f.Changed
}

func splitCommaValues(raw []string, flagName string) ([]string, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%s cannot be empty", flagName)
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		parts := strings.Split(item, ",")
		for _, part := range parts {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				return nil, fmt.Errorf("%s cannot contain empty values", flagName)
			}
			out = append(out, trimmed)
		}
	}
	return out, nil
}

// runFilterStream streams entries from files (merged chronologically, ignoring
// stdin) or from stdin, evaluates spec.matcher + inter-entry --min-delta in
// O(1) memory, and writes matching rows immediately via render.FilterWriter.
func runFilterStream(
	ctx context.Context,
	cfg cliConfig,
	spec filterSpec,
	files []string,
	deps runtimeDeps,
	customThemes []theme.Theme,
) error {
	opts := deps.renderOpts(cfg, customThemes)
	fw, err := render.NewFilterWriter(deps.stdout, opts)
	if err != nil {
		return runtimeError(err)
	}

	matcher := spec.matcher
	if matcher == nil {
		matcher = filter.And()
	}

	var prevTime time.Time
	hasPrevTime := false

	return streamHeadlessEntries(ctx, files, deps, func(entry parser.Entry) error {
		if !matcher.MatchEntry(entry) {
			return nil
		}

		var delta time.Duration
		hasDelta := false
		if hasPrevTime && entry.HasTime {
			delta = entry.Time.Sub(prevTime)
			hasDelta = true
		}
		prevTime = entry.Time
		hasPrevTime = entry.HasTime

		if spec.hasMinDelta && (!hasDelta || delta < spec.minDelta) {
			return nil
		}

		if err := fw.WriteEntryWithDelta(entry, delta, hasDelta); err != nil {
			return runtimeError(err)
		}
		return nil
	})
}
