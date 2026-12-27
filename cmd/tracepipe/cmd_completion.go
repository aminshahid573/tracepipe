package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/aminshahid573/tracepipe/internal/render"
)

func newCompletionCommand(rootCmd *cobra.Command, deps runtimeDeps, state *rootState) *cobra.Command {
	return &cobra.Command{
		Use:           "completion bash|zsh|fish",
		Short:         "Generate shell completion script for bash, zsh, or fish",
		ValidArgs:     []string{"bash", "zsh", "fish"},
		Args:          cobra.ArbitraryArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(_ *cobra.Command, posArgs []string) error {
			if state.cfg.ShowHelp {
				writeUsageWithOpts(deps.stdout, deps.stdoutOpts(state.cfg))
				return nil
			}
			if state.cfg.JSON || state.cfg.Markdown {
				return usageError(errors.New("--json and --md are not supported by completion"))
			}
			if len(posArgs) == 0 {
				return usageError(errors.New("completion requires a shell argument: bash, zsh, or fish"))
			}
			if len(posArgs) > 1 {
				return usageError(fmt.Errorf("completion accepts a single shell argument, got %d", len(posArgs)))
			}
			if deps.stdout == nil {
				return runtimeError(errors.New("stdout writer is unavailable"))
			}

			var err error
			switch posArgs[0] {
			case "bash":
				err = rootCmd.GenBashCompletion(deps.stdout)
			case "zsh":
				err = rootCmd.GenZshCompletion(deps.stdout)
			case "fish":
				err = rootCmd.GenFishCompletion(deps.stdout, true)
			default:
				return usageError(fmt.Errorf("unsupported shell %q (supported: bash, zsh, fish)", render.SanitizeInline(posArgs[0])))
			}
			if err != nil {
				return runtimeError(err)
			}
			return nil
		},
	}
}
