package main

import (
	"github.com/spf13/cobra"

	"github.com/aminshahid573/tracepipe/internal/render"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

func newStatsCommand(deps runtimeDeps, state *rootState, customThemes []theme.Theme) *cobra.Command {
	return &cobra.Command{
		Use:           "stats [file...]",
		Short:         "Print stream summary metrics, service latency percentiles, and slowest traces",
		Args:          cobra.ArbitraryArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, posArgs []string) error {
			if state.cfg.ShowHelp {
				writeUsageWithOpts(deps.stdout, deps.stdoutOpts(state.cfg))
				return nil
			}

			files, err := resolveInputFiles(state.flagFiles, posArgs)
			if err != nil {
				return usageError(err)
			}
			st, err := loadHeadlessStore(cmd.Context(), state.cfg, files, deps)
			if err != nil {
				return err
			}

			stats := trace.ComputeStats(st, trace.DefaultSlowestTracesLimit)
			opts := deps.renderOpts(state.cfg, customThemes)
			if err := render.RenderStats(deps.stdout, stats, opts); err != nil {
				return runtimeError(err)
			}
			return nil
		},
	}
}
