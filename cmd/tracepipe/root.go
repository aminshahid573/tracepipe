package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/render"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	exitOK      = 0
	exitRuntime = 1
	exitUsage   = 2
)

// cliError carries a structured CLI exit code and whether usage should be
// printed to stderr alongside the error message.
type cliError struct {
	code      int
	msg       string
	err       error
	showUsage bool
}

func (e *cliError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	if e.err != nil {
		return e.err.Error()
	}
	return ""
}

func (e *cliError) Unwrap() error {
	return e.err
}

func usageError(err error) error {
	if err == nil {
		return nil
	}
	return &cliError{
		code:      exitUsage,
		err:       err,
		showUsage: true,
	}
}

func notFoundError(msg string) error {
	return &cliError{
		code:      exitUsage,
		msg:       msg,
		showUsage: false,
	}
}

func runtimeError(err error) error {
	if err == nil {
		return nil
	}
	return &cliError{
		code:      exitRuntime,
		err:       err,
		showUsage: false,
	}
}

// failOnErrorExit signals a silent exit 1 when --fail-on-error triggers after
// primary output has already been written to stdout.
func failOnErrorExit() error {
	return &cliError{
		code:      exitRuntime,
		showUsage: false,
	}
}

func exitCode(err error) int {
	if err == nil {
		return exitOK
	}
	if errors.Is(err, flag.ErrHelp) || errors.Is(err, pflag.ErrHelp) {
		return exitOK
	}
	var ce *cliError
	if errors.As(err, &ce) {
		return ce.code
	}
	return exitRuntime
}

type cliConfig struct {
	Files       []string
	Demo        bool
	NoTUI       bool
	Follow      bool
	Buffer      int
	MaxBytes    int64
	Theme       *theme.Theme
	ASCII       bool
	NoColor     bool
	JSON        bool
	Markdown    bool
	Format      render.Format
	ShowHelp    bool
	ShowVersion bool
}

type rootState struct {
	cfg       cliConfig
	flagFiles stringSliceFlag
	maxBytes  byteSizeFlag
	themeFlag themeFlag
	asciiFlag bool
}

func newRootState(customThemes []theme.Theme) *rootState {
	return &rootState{
		cfg: cliConfig{
			Buffer:   store.DefaultMaxEntries,
			MaxBytes: store.DefaultMaxBytes,
			Format:   render.FormatAuto,
		},
		maxBytes:  byteSizeFlag(store.DefaultMaxBytes),
		themeFlag: themeFlag{custom: customThemes},
	}
}

func (s *rootState) finalizeFlags(cmd *cobra.Command) {
	asciiSet := false
	if cmd != nil {
		if f := cmd.Flags().Lookup("ascii"); f != nil && f.Changed {
			asciiSet = true
		} else if f := cmd.PersistentFlags().Lookup("ascii"); f != nil && f.Changed {
			asciiSet = true
		}
	}
	if asciiSet {
		s.cfg.ASCII = s.asciiFlag
	} else {
		s.cfg.ASCII = theme.EnvASCII()
	}
	if s.themeFlag.set {
		th := s.themeFlag.theme
		s.cfg.Theme = &th
	}
	s.cfg.MaxBytes = int64(s.maxBytes)
	switch {
	case s.cfg.JSON && !s.cfg.Markdown:
		s.cfg.Format = render.FormatJSON
	case s.cfg.Markdown && !s.cfg.JSON:
		s.cfg.Format = render.FormatMarkdown
	default:
		s.cfg.Format = render.FormatAuto
	}
}

func (s *rootState) validateGlobal() error {
	if s.cfg.JSON && s.cfg.Markdown {
		return errors.New("--json and --md are mutually exclusive")
	}
	if s.cfg.Buffer <= 0 {
		return fmt.Errorf("invalid value %d for --buffer: must be > 0", s.cfg.Buffer)
	}
	if s.cfg.MaxBytes <= 0 {
		return fmt.Errorf("invalid value %d for --max-bytes: must be > 0", s.cfg.MaxBytes)
	}
	return nil
}

func newRootCommand(deps runtimeDeps, customThemes []theme.Theme, themesDir string) (*cobra.Command, *rootState) {
	state := newRootState(customThemes)

	var rootCmd *cobra.Command
	rootCmd = &cobra.Command{
		Use:           "tracepipe [flags] [file...]",
		Short:         "Trace-first terminal explorer for piped JSON logs",
		Args:          cobra.ArbitraryArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			state.finalizeFlags(cmd)
			if state.cfg.ShowHelp {
				return nil
			}
			if cmd == rootCmd && state.cfg.ShowVersion {
				return nil
			}
			if err := state.validateGlobal(); err != nil {
				return usageError(err)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, posArgs []string) error {
			if state.cfg.ShowHelp {
				writeUsageWithOpts(deps.stdout, deps.stdoutOpts(state.cfg))
				return nil
			}
			if state.cfg.ShowVersion {
				writeVersionWithOpts(deps.stdout, currentVersion(), deps.stdoutOpts(state.cfg))
				return nil
			}
			if state.cfg.NoTUI {
				if state.cfg.Demo {
					return usageError(errors.New("--demo cannot be combined with --no-tui"))
				}
				if state.cfg.Follow {
					return usageError(errors.New("--follow cannot be combined with --no-tui"))
				}
				files, err := resolveInputFiles(state.flagFiles, posArgs)
				if err != nil {
					return usageError(err)
				}
				return runFilterStream(cmd.Context(), state.cfg, filterSpec{}, files, deps, customThemes)
			}
			if state.cfg.JSON || state.cfg.Markdown {
				return usageError(errors.New("--json and --md require a headless subcommand or --no-tui"))
			}

			if state.cfg.Demo {
				if state.cfg.Follow {
					return usageError(errors.New("--demo cannot be combined with --follow"))
				}
				if len(state.flagFiles) > 0 || len(posArgs) > 0 {
					return usageError(errors.New("--demo cannot be combined with input files"))
				}
			}

			files, err := resolveInputFiles(state.flagFiles, posArgs)
			if err != nil {
				return usageError(err)
			}
			state.cfg.Files = files
			if state.cfg.Follow && len(state.cfg.Files) == 0 {
				return usageError(errors.New("--follow requires at least one input file"))
			}

			return runTUI(state.cfg, deps, customThemes, themesDir)
		},
	}

	rootCmd.CompletionOptions.DisableDefaultCmd = true

	pf := rootCmd.PersistentFlags()
	pf.Var(&state.flagFiles, "file", "input log file or glob pattern (repeatable)")
	pf.IntVar(&state.cfg.Buffer, "buffer", store.DefaultMaxEntries, "maximum buffered log entries")
	pf.Var(&state.maxBytes, "max-bytes", "maximum ring buffer memory (e.g. 128MiB, 67108864)")
	pf.Var(&state.themeFlag, "theme", "color theme name")
	pf.BoolVar(&state.asciiFlag, "ascii", false, "use ASCII icons and borders instead of Unicode")
	pf.BoolVar(&state.cfg.NoColor, "no-color", false, "disable ANSI colors and styling")
	pf.BoolVar(&state.cfg.JSON, "json", false, "output strict JSON (mutually exclusive with --md)")
	pf.BoolVar(&state.cfg.Markdown, "md", false, "output GitHub-flavored Markdown (mutually exclusive with --json)")
	// Register --help without -h shorthand so pflag returns pflag.ErrHelp on
	// -h (translated to flag.ErrHelp), matching v1 CLI contract and tests.
	pf.BoolVar(&state.cfg.ShowHelp, "help", false, "show usage and exit")

	lf := rootCmd.Flags()
	lf.BoolVar(&state.cfg.Demo, "demo", false, "stream realistic built-in demo logs")
	lf.BoolVar(&state.cfg.NoTUI, "no-tui", false, "stream filtered logs to stdout without launching the TUI")
	lf.BoolVar(&state.cfg.Follow, "follow", false, "keep tailing input files for appended lines after EOF")
	lf.BoolVar(&state.cfg.ShowVersion, "version", false, "print version and exit")

	rootCmd.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		state.finalizeFlags(cmd)
		writeUsageWithOpts(deps.stdout, deps.stdoutOpts(state.cfg))
	})

	rootCmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		state.finalizeFlags(cmd)
		if errors.Is(err, pflag.ErrHelp) {
			return flag.ErrHelp
		}
		return usageError(err)
	})

	if deps.stdin != nil {
		rootCmd.SetIn(deps.stdin)
	}
	if deps.stdout != nil {
		rootCmd.SetOut(deps.stdout)
	}
	if deps.stderr != nil {
		rootCmd.SetErr(deps.stderr)
	}

	rootCmd.AddCommand(
		newTraceCommand(deps, state, customThemes),
		newErrorsCommand(deps, state, customThemes),
		newStatsCommand(deps, state, customThemes),
		newDiffCommand(deps, state, customThemes),
		newFilterCommand(deps, state, customThemes),
		newAskCommand(deps, state, customThemes),
		newCompletionCommand(rootCmd, deps, state),
	)

	return rootCmd, state
}

func run(args []string, deps runtimeDeps) int {
	var themesDir string
	var customThemes []theme.Theme
	if deps.themesDir != nil {
		if d, dirErr := deps.themesDir(); dirErr == nil {
			themesDir = d
			customThemes = theme.LoadCustom(d)
		}
	}

	rootCmd, state := newRootCommand(deps, customThemes, themesDir)
	if args == nil {
		args = []string{}
	}
	rootCmd.SetArgs(args)

	targetCmd, err := rootCmd.ExecuteC()
	if targetCmd == nil {
		targetCmd = rootCmd
	}
	state.finalizeFlags(targetCmd)

	if err == nil {
		return exitOK
	}
	if errors.Is(err, flag.ErrHelp) || errors.Is(err, pflag.ErrHelp) {
		writeUsageWithOpts(deps.stdout, deps.stdoutOpts(state.cfg))
		return exitOK
	}

	errOpts := deps.stderrOpts(state.cfg)
	var ce *cliError
	if errors.As(err, &ce) {
		if msg := ce.Error(); msg != "" {
			writeCLIError(deps.stderr, msg, errOpts)
		}
		if ce.showUsage {
			fmt.Fprintln(deps.stderr)
			writeUsageWithOpts(deps.stderr, errOpts)
		}
		return ce.code
	}

	// Unwrapped Cobra errors (e.g. unknown subcommand or argument count mismatch)
	// are CLI usage errors and exit 2 with usage on stderr.
	writeCLIError(deps.stderr, err.Error(), errOpts)
	fmt.Fprintln(deps.stderr)
	writeUsageWithOpts(deps.stderr, errOpts)
	return exitUsage
}

// parseFlags parses CLI flags and positional file arguments.
//
// When both --file flags and positional file arguments are provided, the
// resulting file list orders --file paths first (in CLI flag order) followed
// by positional paths (in CLI argument order). All files are merged
// chronologically, with ties broken by that file order.
func parseFlags(args []string) (cliConfig, error) {
	return parseFlagsWithCustom(args, nil)
}

func parseFlagsWithCustom(args []string, customThemes []theme.Theme) (cliConfig, error) {
	rootCmd, state := newRootCommand(runtimeDeps{}, customThemes, "")
	rootCmd.Flags().SetOutput(io.Discard)
	rootCmd.PersistentFlags().SetOutput(io.Discard)

	parseErr := rootCmd.ParseFlags(args)
	state.finalizeFlags(rootCmd)

	if parseErr != nil {
		if errors.Is(parseErr, pflag.ErrHelp) {
			return state.cfg, flag.ErrHelp
		}
		return state.cfg, parseErr
	}

	if state.cfg.ShowHelp || state.cfg.ShowVersion {
		return state.cfg, nil
	}

	if err := state.validateGlobal(); err != nil {
		return state.cfg, err
	}

	if state.cfg.Demo && state.cfg.NoTUI {
		return state.cfg, errors.New("--demo cannot be combined with --no-tui")
	}
	if state.cfg.NoTUI && state.cfg.Follow {
		return state.cfg, errors.New("--follow cannot be combined with --no-tui")
	}
	if state.cfg.Demo && state.cfg.Follow {
		return state.cfg, errors.New("--demo cannot be combined with --follow")
	}
	posArgs := rootCmd.Flags().Args()
	if state.cfg.Demo && (len(state.flagFiles) > 0 || len(posArgs) > 0) {
		return state.cfg, errors.New("--demo cannot be combined with input files")
	}

	files, err := resolveInputFiles(state.flagFiles, posArgs)
	if err != nil {
		return state.cfg, err
	}
	state.cfg.Files = files
	if state.cfg.Follow && len(state.cfg.Files) == 0 {
		return state.cfg, errors.New("--follow requires at least one input file")
	}

	return state.cfg, nil
}

func hasGlobMeta(path string) bool {
	return strings.ContainsAny(path, "*?[")
}

func dedupFileKey(path string) string {
	cleaned := filepath.Clean(path)
	if abs, err := filepath.Abs(cleaned); err == nil {
		return abs
	}
	return cleaned
}

// resolveInputFiles expands glob patterns in repeatable --file paths (in flag
// order) followed by positional file arguments (in argument order), sorts
// matches deterministically, and deduplicates while preserving first-seen
// --file-before-positional order.
//
// Non-glob paths are kept verbatim so missing literal files preserve the
// existing open error. Invalid or unmatched glob patterns return an error.
func resolveInputFiles(flagFiles, posFiles []string) ([]string, error) {
	if len(flagFiles) == 0 && len(posFiles) == 0 {
		return nil, nil
	}

	raw := make([]string, 0, len(flagFiles)+len(posFiles))
	raw = append(raw, flagFiles...)
	raw = append(raw, posFiles...)

	files := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))

	add := func(p string) {
		key := dedupFileKey(p)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		files = append(files, p)
	}

	for _, arg := range raw {
		if !hasGlobMeta(arg) {
			add(arg)
			continue
		}
		matches, err := filepath.Glob(arg)
		if err != nil {
			return nil, fmt.Errorf("invalid file pattern %q: %w", render.SanitizeInline(arg), err)
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("no files matched pattern %q", render.SanitizeInline(arg))
		}
		sort.Strings(matches)
		for _, m := range matches {
			add(m)
		}
	}

	return files, nil
}

// streamHeadlessEntries reads entries from files (merging chronologically via
// ingest.OpenFiles and ignoring stdin) or from deps.stdin (via
// ingest.NewRecordReader -> parser.ParseRecord) and invokes fn for each
// control-sequence-stripped entry.
//
// Returns a usageError (exit 2) when no files are provided and stdin is a
// terminal, or a runtimeError (exit 1) on open/read I/O failures.
func streamHeadlessEntries(
	ctx context.Context,
	files []string,
	deps runtimeDeps,
	fn func(parser.Entry) error,
) error {
	if ctx == nil {
		ctx = context.Background()
	}

	if len(files) > 0 {
		merger, err := ingest.OpenFiles(files, parser.ParseRecordWithTime)
		if err != nil {
			return runtimeError(err)
		}
		defer func() {
			_ = merger.Close()
		}()

		for {
			if err := ctx.Err(); err != nil {
				return runtimeError(err)
			}
			entry, err := merger.Next()
			if err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, ingest.ErrClosed) {
					return nil
				}
				return runtimeError(err)
			}
			if fn != nil {
				if err := fn(entry); err != nil {
					return err
				}
			}
		}
	}

	if deps.stdinIsTerminal != nil && deps.stdinIsTerminal() {
		return usageError(errors.New("no input files and stdin is a terminal"))
	}
	if deps.stdin == nil {
		return runtimeError(errors.New("stdin reader is unavailable"))
	}

	rr := ingest.NewRecordReader(deps.stdin)
	for {
		if err := ctx.Err(); err != nil {
			return runtimeError(err)
		}
		rec, err := rr.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return runtimeError(err)
		}
		entry := parser.ParseRecord(rec)
		if fn != nil {
			if err := fn(entry); err != nil {
				return err
			}
		}
	}
}

// loadHeadlessStore ingests all entries from files (or stdin) through the
// existing ingest/parser pipeline into a bounded Store configured with
// cfg.Buffer and cfg.MaxBytes.
func loadHeadlessStore(
	ctx context.Context,
	cfg cliConfig,
	files []string,
	deps runtimeDeps,
) (*store.Store, error) {
	st := store.New(store.Config{
		MaxEntries: cfg.Buffer,
		MaxBytes:   cfg.MaxBytes,
	})
	batch := make([]parser.Entry, 0, store.DefaultBatchSize)
	flush := func() {
		if len(batch) > 0 {
			st.AppendBatch(batch)
			batch = batch[:0]
		}
	}

	err := streamHeadlessEntries(ctx, files, deps, func(e parser.Entry) error {
		batch = append(batch, e)
		if len(batch) >= store.DefaultBatchSize {
			flush()
		}
		return nil
	})
	flush()
	if err != nil {
		return nil, err
	}
	return st, nil
}

type themeFlag struct {
	set    bool
	raw    string
	theme  theme.Theme
	custom []theme.Theme
}

func (f *themeFlag) String() string {
	return f.raw
}

func (f *themeFlag) Type() string {
	return "name"
}

func (f *themeFlag) Set(val string) error {
	if strings.TrimSpace(val) == "" {
		return fmt.Errorf("theme name cannot be empty; available themes: %s, no-color",
			strings.Join(theme.BuiltinNames(), ", "))
	}
	th, err := theme.ByNameWithCustom(val, f.custom)
	if err != nil {
		return fmt.Errorf("%w, no-color", err)
	}
	f.set = true
	f.raw = val
	f.theme = th
	return nil
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Type() string {
	return "path"
}

func (s *stringSliceFlag) Set(val string) error {
	if strings.TrimSpace(val) == "" {
		return errors.New("file path cannot be empty")
	}
	*s = append(*s, val)
	return nil
}

type byteSizeFlag int64

func (b *byteSizeFlag) String() string {
	return strconv.FormatInt(int64(*b), 10)
}

func (b *byteSizeFlag) Type() string {
	return "size"
}

func (b *byteSizeFlag) Set(raw string) error {
	n, err := parseByteSize(raw)
	if err != nil {
		return err
	}
	*b = byteSizeFlag(n)
	return nil
}

// parseByteSize parses a positive byte size expressed either as a plain integer
// (e.g. "65536") or with an optional IEC/SI unit suffix ("B", "K"/"KiB", "KB",
// "M"/"MiB", "MB", "G"/"GiB", "GB", "T"/"TiB", "TB", case-insensitive).
func parseByteSize(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("byte size cannot be empty")
	}

	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("invalid byte size %q", raw)
	}

	numPart := s[:i]
	unitPart := strings.ToUpper(strings.TrimSpace(s[i:]))

	val, err := strconv.ParseInt(numPart, 10, 64)
	if err != nil || val <= 0 {
		return 0, fmt.Errorf("invalid byte size %q: must be > 0", raw)
	}

	var mult int64
	switch unitPart {
	case "", "B":
		mult = 1
	case "K", "KIB":
		mult = 1 << 10
	case "KB":
		mult = 1_000
	case "M", "MIB":
		mult = 1 << 20
	case "MB":
		mult = 1_000_000
	case "G", "GIB":
		mult = 1 << 30
	case "GB":
		mult = 1_000_000_000
	case "T", "TIB":
		mult = 1 << 40
	case "TB":
		mult = 1_000_000_000_000
	default:
		return 0, fmt.Errorf("unknown byte size unit %q in %q", unitPart, raw)
	}

	if val > math.MaxInt64/mult {
		return 0, fmt.Errorf("byte size %q overflows int64", raw)
	}
	return val * mult, nil
}
