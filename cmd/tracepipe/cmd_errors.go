package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/render"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

type errorsFlags struct {
	services    []string
	since       string
	group       bool
	limit       int
	failOnError bool
}

func newErrorsCommand(deps runtimeDeps, state *rootState, customThemes []theme.Theme) *cobra.Command {
	var fl errorsFlags

	cmd := &cobra.Command{
		Use:           "errors [file...]",
		Short:         "Extract and summarize ERROR-level log entries",
		Args:          cobra.ArbitraryArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, posArgs []string) error {
			if state.cfg.ShowHelp {
				writeUsageWithOpts(deps.stdout, deps.stdoutOpts(state.cfg))
				return nil
			}

			query, err := buildErrorQuery(cmd, fl)
			if err != nil {
				return usageError(err)
			}

			files, err := resolveInputFiles(state.flagFiles, posArgs)
			if err != nil {
				return usageError(err)
			}
			st, err := loadHeadlessStore(cmd.Context(), state.cfg, files, deps)
			if err != nil {
				return err
			}

			report := trace.AnalyzeErrors(st, query)
			opts := deps.renderOpts(state.cfg, customThemes)
			if err := render.RenderErrors(deps.stdout, report, opts); err != nil {
				return runtimeError(err)
			}
			if fl.failOnError && report.TotalErrors > 0 {
				return failOnErrorExit()
			}
			return nil
		},
	}

	lf := cmd.Flags()
	lf.StringArrayVar(&fl.services, "svc", nil, "filter errors by service name (repeatable or comma-separated)")
	lf.StringVar(&fl.since, "since", "", "include errors within this Go duration of the newest entry (e.g. 15m, 1h)")
	lf.BoolVar(&fl.group, "group", false, "deduplicate errors by service and message pattern")
	lf.IntVar(&fl.limit, "limit", 0, "maximum number of error rows or groups to display")
	lf.BoolVar(&fl.failOnError, "fail-on-error", false, "exit 1 when total_errors > 0")

	return cmd
}

func buildErrorQuery(cmd *cobra.Command, fl errorsFlags) (trace.ErrorQuery, error) {
	q := trace.ErrorQuery{
		Group: fl.group,
	}

	if flagChanged(cmd, "svc") {
		services, err := splitCommaValues(fl.services, "--svc")
		if err != nil {
			return trace.ErrorQuery{}, err
		}
		q.Services = filter.NewServiceFilter(services...)
	}

	if flagChanged(cmd, "since") {
		raw := strings.TrimSpace(fl.since)
		if raw == "" {
			return trace.ErrorQuery{}, errors.New("--since cannot be empty")
		}
		d, err := time.ParseDuration(raw)
		if err != nil {
			return trace.ErrorQuery{}, fmt.Errorf("invalid duration %q for --since: %w", render.SanitizeInline(fl.since), err)
		}
		if d <= 0 {
			return trace.ErrorQuery{}, fmt.Errorf("invalid value %q for --since: must be > 0", render.SanitizeInline(fl.since))
		}
		q.Since = d
	}

	if flagChanged(cmd, "limit") {
		if fl.limit <= 0 {
			return trace.ErrorQuery{}, fmt.Errorf("invalid value %d for --limit: must be > 0", fl.limit)
		}
		q.Limit = fl.limit
	}

	return q, nil
}
