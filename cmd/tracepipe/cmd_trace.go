package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aminshahid573/tracepipe/internal/render"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

const maxAmbiguousCandidatesShown = 5

func newTraceCommand(deps runtimeDeps, state *rootState, customThemes []theme.Theme) *cobra.Command {
	return &cobra.Command{
		Use:           "trace <id> [file...]",
		Short:         "Render waterfall and timeline for a single trace ID",
		Args:          cobra.ArbitraryArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, posArgs []string) error {
			if state.cfg.ShowHelp {
				writeUsageWithOpts(deps.stdout, deps.stdoutOpts(state.cfg))
				return nil
			}
			if len(posArgs) < 1 {
				return usageError(errors.New("trace requires a trace ID argument"))
			}
			query := posArgs[0]
			if strings.TrimSpace(query) == "" {
				return usageError(errors.New("trace ID cannot be empty"))
			}

			files, err := resolveInputFiles(state.flagFiles, posArgs[1:])
			if err != nil {
				return usageError(err)
			}
			st, err := loadHeadlessStore(cmd.Context(), state.cfg, files, deps)
			if err != nil {
				return err
			}

			traceID, err := resolveTraceFromStore(st, query)
			if err != nil {
				return err
			}
			entries := st.TraceEntries(traceID)
			if len(entries) == 0 {
				return notFoundError(fmt.Sprintf("trace %q not found", render.SanitizeInline(query)))
			}

			tr := trace.Build(traceID, entries)
			tr.ApplySlow(st.SlowStats())

			opts := deps.renderOpts(state.cfg, customThemes)
			if err := render.RenderTrace(deps.stdout, tr, opts); err != nil {
				return runtimeError(err)
			}
			return nil
		},
	}
}

// resolveTraceFromStore resolves an exact or unambiguous partial prefix match
// against live traces in st, returning notFoundError (exit 2, no usage dump)
// when missing or ambiguous.
func resolveTraceFromStore(st *store.Store, query string) (string, error) {
	cleanQuery := render.SanitizeInline(query)
	matched, ambiguous := st.ResolveTraceID(query)
	if matched != "" {
		return matched, nil
	}
	if len(ambiguous) > 0 {
		shown := ambiguous
		suffix := ""
		if len(ambiguous) > maxAmbiguousCandidatesShown {
			shown = ambiguous[:maxAmbiguousCandidatesShown]
			suffix = fmt.Sprintf(", ... (%d matches)", len(ambiguous))
		}
		sanitized := make([]string, len(shown))
		for i, c := range shown {
			sanitized[i] = render.SanitizeInline(c)
		}
		return "", notFoundError(fmt.Sprintf("ambiguous trace ID %q: matches %s%s",
			cleanQuery, strings.Join(sanitized, ", "), suffix))
	}
	return "", notFoundError(fmt.Sprintf("trace %q not found", cleanQuery))
}
