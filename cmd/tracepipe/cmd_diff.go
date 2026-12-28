package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aminshahid573/tracepipe/internal/render"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

func newDiffCommand(deps runtimeDeps, state *rootState, customThemes []theme.Theme) *cobra.Command {
	return &cobra.Command{
		Use:           "diff <base-id> <target-id> [file...]",
		Short:         "Compare latency and errors between two traces",
		Args:          cobra.ArbitraryArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, posArgs []string) error {
			if state.cfg.ShowHelp {
				writeUsageWithOpts(deps.stdout, deps.stdoutOpts(state.cfg))
				return nil
			}
			if len(posArgs) < 2 {
				return usageError(errors.New("diff requires base and target trace ID arguments"))
			}
			baseQuery, targetQuery := posArgs[0], posArgs[1]
			if strings.TrimSpace(baseQuery) == "" || strings.TrimSpace(targetQuery) == "" {
				return usageError(errors.New("trace ID cannot be empty"))
			}

			files, err := resolveInputFiles(state.flagFiles, posArgs[2:])
			if err != nil {
				return usageError(err)
			}
			st, err := loadHeadlessStore(cmd.Context(), state.cfg, files, deps)
			if err != nil {
				return err
			}

			baseID, err := resolveTraceFromStore(st, baseQuery)
			if err != nil {
				return err
			}
			targetID, err := resolveTraceFromStore(st, targetQuery)
			if err != nil {
				return err
			}

			baseEntries := st.TraceEntries(baseID)
			if len(baseEntries) == 0 {
				return notFoundError(fmt.Sprintf("trace %q not found", render.SanitizeInline(baseQuery)))
			}
			targetEntries := st.TraceEntries(targetID)
			if len(targetEntries) == 0 {
				return notFoundError(fmt.Sprintf("trace %q not found", render.SanitizeInline(targetQuery)))
			}

			slowStats := st.SlowStats()
			baseTrace := trace.Build(baseID, baseEntries)
			baseTrace.ApplySlow(slowStats)
			targetTrace := trace.Build(targetID, targetEntries)
			targetTrace.ApplySlow(slowStats)

			d := trace.Diff(baseTrace, targetTrace)
			opts := deps.renderOpts(state.cfg, customThemes)
			if err := render.RenderDiff(deps.stdout, d, opts); err != nil {
				return runtimeError(err)
			}
			return nil
		},
	}
}
