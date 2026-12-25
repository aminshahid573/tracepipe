package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/demo"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui"
)

// version is overridden at release build time via -ldflags "-X main.version=...".
var version = "dev"

func resolveVersion(injected string, info *debug.BuildInfo) string {
	if v := strings.TrimSpace(injected); v != "" && v != "dev" {
		return v
	}
	if info != nil && !hasVCSSetting(info.Settings) {
		if v := strings.TrimSpace(info.Main.Version); v != "" && v != "(devel)" && !strings.HasSuffix(v, "+dirty") {
			return v
		}
	}
	return "dev"
}

func hasVCSSetting(settings []debug.BuildSetting) bool {
	for _, s := range settings {
		if s.Key == "vcs" && s.Value != "" {
			return true
		}
	}
	return false
}

func currentVersion() string {
	info, _ := debug.ReadBuildInfo()
	return resolveVersion(version, info)
}

type cliConfig struct {
	Files       []string
	Demo        bool
	Buffer      int
	MaxBytes    int64
	Theme       *theme.Theme
	ASCII       bool
	ShowHelp    bool
	ShowVersion bool
}

type runtimeDeps struct {
	stdin            io.Reader
	stdinIsTerminal  func() bool
	stdout           io.Writer
	stderr           io.Writer
	stdoutIsTerminal func() bool
	stderrIsTerminal func() bool
	stdoutWidth      func() int
	stderrWidth      func() int
	openTTY          func() (*os.File, *os.File, error)
	runProgram       func(model tea.Model, in io.Reader, out io.Writer) error
	configPath       func() (string, error)
	themesDir        func() (string, error)
}

func defaultDeps() runtimeDeps {
	return runtimeDeps{
		stdin: os.Stdin,
		stdinIsTerminal: func() bool {
			return isTerminalFile(os.Stdin)
		},
		stdout: os.Stdout,
		stderr: os.Stderr,
		stdoutIsTerminal: func() bool {
			return isTerminalFile(os.Stdout)
		},
		stderrIsTerminal: func() bool {
			return isTerminalFile(os.Stderr)
		},
		stdoutWidth: func() int {
			return resolveTerminalWidth(os.Stdout)
		},
		stderrWidth: func() int {
			return resolveTerminalWidth(os.Stderr)
		},
		openTTY: tea.OpenTTY,
		runProgram: func(model tea.Model, in io.Reader, out io.Writer) error {
			p := tea.NewProgram(model, programOptions(model, in, out, os.Environ())...)
			_, err := p.Run()
			return err
		},
		configPath: config.DefaultPath,
		themesDir:  config.DefaultThemesDir,
	}
}

func (d runtimeDeps) stdoutOpts(cfg cliConfig) cliOutputOpts {
	isTTY := d.stdoutIsTerminal != nil && d.stdoutIsTerminal()
	width := 0
	if d.stdoutWidth != nil {
		width = d.stdoutWidth()
	}
	return cliOutputOpts{
		IsTTY:   isTTY,
		Width:   width,
		ASCII:   cfg.ASCII,
		NoColor: theme.EnvNoColor(),
		Theme:   cfg.Theme,
	}
}

func (d runtimeDeps) stderrOpts(cfg cliConfig) cliOutputOpts {
	isTTY := d.stderrIsTerminal != nil && d.stderrIsTerminal()
	width := 0
	if d.stderrWidth != nil {
		width = d.stderrWidth()
	}
	return cliOutputOpts{
		IsTTY:   isTTY,
		Width:   width,
		ASCII:   cfg.ASCII,
		NoColor: theme.EnvNoColor(),
		Theme:   cfg.Theme,
	}
}

func programOptions(model tea.Model, in io.Reader, out io.Writer, env []string) []tea.ProgramOption {
	opts := []tea.ProgramOption{tea.WithInput(in), tea.WithOutput(out)}
	// When an explicit color theme is active (for example via --theme), strip
	// NO_COLOR from Bubble Tea's environment so colorprofile.Detect uses the
	// terminal's real color capability instead of downsampling output to ASCII.
	if m, ok := model.(ui.Model); ok && !m.Theme().IsNoColor() {
		opts = append(opts, tea.WithEnvironment(envWithoutNoColor(env)))
	}
	return opts
}

func envWithoutNoColor(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "NO_COLOR=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func main() {
	os.Exit(run(os.Args[1:], defaultDeps()))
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

	cfg, err := parseFlagsWithCustom(args, customThemes)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeUsageWithOpts(deps.stdout, deps.stdoutOpts(cfg))
			return 0
		}
		errOpts := deps.stderrOpts(cfg)
		writeCLIError(deps.stderr, err.Error(), errOpts)
		fmt.Fprintln(deps.stderr)
		writeUsageWithOpts(deps.stderr, errOpts)
		return 2
	}

	if cfg.ShowHelp {
		writeUsageWithOpts(deps.stdout, deps.stdoutOpts(cfg))
		return 0
	}
	if cfg.ShowVersion {
		writeVersionWithOpts(deps.stdout, currentVersion(), deps.stdoutOpts(cfg))
		return 0
	}

	fileMode := len(cfg.Files) > 0
	if !cfg.Demo && !fileMode && deps.stdinIsTerminal() {
		errOpts := deps.stderrOpts(cfg)
		writeCLIError(deps.stderr, "no input files and stdin is a terminal", errOpts)
		fmt.Fprintln(deps.stderr)
		writeUsageWithOpts(deps.stderr, errOpts)
		return 2
	}

	var merger *ingest.FileMerger[parser.Entry]
	mergerOwned := false
	if fileMode {
		merger, err = ingest.OpenFiles(cfg.Files, parser.ParseRecordWithTime)
		if err != nil {
			writeCLIError(deps.stderr, err.Error(), deps.stderrOpts(cfg))
			return 1
		}
		mergerOwned = true
		defer func() {
			if mergerOwned {
				_ = merger.Close()
			}
		}()
	}

	// run() is the sole owner of the *os.File handles returned by OpenTTY.
	// Bubble Tea v2 does not close caller-supplied WithInput/WithOutput files,
	// so defer closeTTY guarantees both handles are closed once on every exit
	// path (normal quit, ctrl+c, SIGTERM, SIGINT, setup errors, or panics).
	ttyIn, ttyOut, err := deps.openTTY()
	if err != nil {
		writeCLIError(deps.stderr, fmt.Sprintf("no TTY available for interactive UI: %v", err), deps.stderrOpts(cfg))
		return 1
	}
	defer closeTTY(ttyIn, ttyOut)

	st := store.New(store.Config{
		MaxEntries: cfg.Buffer,
		MaxBytes:   cfg.MaxBytes,
	})
	q, err := store.NewIngestQueue(st, store.QueueConfig{
		Overflow: store.OverflowBlock,
	})
	if err != nil {
		writeCLIError(deps.stderr, err.Error(), deps.stderrOpts(cfg))
		return 1
	}

	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	ingestExited := make(chan struct{})

	mode := ui.ModeStdin
	switch {
	case cfg.Demo:
		mode = ui.ModeDemo
		gen := demo.New(demo.Config{})
		go ingestDemo(ctx, gen, q, doneCh, ingestExited)
	case fileMode:
		mode = ui.ModeFiles
		mergerOwned = false // ingestFiles owns merger.Close() from here on.
		go ingestFiles(ctx, merger, q, doneCh, ingestExited)
	default:
		go ingestStdin(ctx, deps.stdin, q, doneCh, ingestExited)
	}

	// Clean up ingestion and queue after the UI exits.
	//
	// Cancellation contract:
	//   - Demo / File mode: cancel() + q.Close() stops submission and we always
	//     wait for ingestExited so cleanup finishes before run() returns with
	//     zero leaked goroutines.
	//   - Stdin mode: cancel() + q.Close() immediately unblocks Submit(). If
	//     stdin supports SetReadDeadline (e.g. Go os.Pipe / pollable fds),
	//     setting an expired deadline wakes a blocked Read so the goroutine
	//     exits cleanly and we wait for ingestExited. If stdin is a blocking
	//     fd that returns os.ErrNoDeadline (typical shell-inherited stdin), we
	//     do not block shutdown waiting for an upstream producer; main() exits
	//     immediately while IngestQueue.Close() remains safe against late calls.
	defer func() {
		cancel()
		_ = q.Close()
		if cfg.Demo || fileMode {
			<-ingestExited
			return
		}
		if tryUnblockRead(deps.stdin) {
			<-ingestExited
		}
	}()

	var cfgPath string
	userCfg := config.Default()
	if deps.configPath != nil {
		if p, pathErr := deps.configPath(); pathErr == nil {
			cfgPath = p
			userCfg = config.Load(p)
		}
	}

	var savedThemeName string
	var activeTheme *theme.Theme
	if userCfg.Theme != "" {
		if th, themeErr := theme.ByNameWithCustom(userCfg.Theme, customThemes); themeErr == nil {
			savedThemeName = th.Name()
			if !theme.EnvNoColor() {
				resolved := th
				activeTheme = &resolved
			}
		}
	}
	if cfg.Theme != nil {
		// --theme overrides the saved theme for this run without rewriting config.
		activeTheme = cfg.Theme
	}

	model := ui.NewModel(ui.Config{
		Ctx:           ctx,
		Store:         st,
		Mode:          mode,
		Sources:       cfg.Files,
		IngestDone:    doneCh,
		Theme:         activeTheme,
		ASCII:         cfg.ASCII,
		ConfigPath:    cfgPath,
		SavedTheme:    savedThemeName,
		ContextRadius: userCfg.ContextRadius,
		TimeZone:      userCfg.TimeZone,
		Transparent:   userCfg.Transparent,
		ThemesDir:     themesDir,
		CustomThemes:  customThemes,
	})

	if err := deps.runProgram(model, ttyIn, ttyOut); err != nil {
		if errors.Is(err, tea.ErrInterrupted) {
			return 0
		}
		writeCLIError(deps.stderr, err.Error(), deps.stderrOpts(cfg))
		return 1
	}
	return 0
}

func closeTTY(in, out *os.File) {
	if in != nil {
		_ = in.Close()
	}
	if out != nil && out != in {
		_ = out.Close()
	}
}

type readDeadliner interface {
	SetReadDeadline(time.Time) error
}

func tryUnblockRead(r io.Reader) bool {
	if d, ok := r.(readDeadliner); ok {
		return d.SetReadDeadline(time.Now()) == nil
	}
	return false
}

// ingestDemo feeds synthetic demo log lines through the exact same
// StripLineControl -> Grouper -> ParseRecord -> IngestQueue pipeline as piped
// stdin, flushing the grouper after each trace batch so entries appear without
// idle delay while still attaching multiline Go panic stacks to their parent.
func ingestDemo(
	ctx context.Context,
	gen *demo.Generator,
	q *store.IngestQueue,
	doneCh chan<- error,
	exited chan<- struct{},
) {
	defer close(exited)

	grouper := ingest.NewGrouper()
	var lineNum int64
	batch := make([]parser.Entry, 0, 160)
	appendTraceLines := func(lines []string) {
		for _, raw := range lines {
			lineNum++
			line := ingest.Line{
				Text:    ingest.StripLineControl(raw),
				Raw:     raw,
				LineNum: lineNum,
			}
			for _, rec := range grouper.Push(line) {
				batch = append(batch, parser.ParseRecord(rec))
			}
		}
		for _, rec := range grouper.Flush() {
			batch = append(batch, parser.ParseRecord(rec))
		}
	}
	flushBatch := func() error {
		if len(batch) == 0 {
			return nil
		}
		_, err := q.SubmitBatch(ctx, batch)
		batch = batch[:0]
		return err
	}

	// Submit the full initial backfill in a single batch so the UI opens with
	// all initial traces (errors, slow spans, and panic stacks) atomically.
	var err error
	for _, lines := range gen.InitialBatches() {
		if err = ctx.Err(); err != nil {
			break
		}
		appendTraceLines(lines)
	}
	if err == nil {
		err = flushBatch()
	}
	if err == nil {
		err = gen.RunLive(ctx, func(lines []string) error {
			batch = batch[:0]
			appendTraceLines(lines)
			return flushBatch()
		})
	}
	if ctx.Err() == nil && err == nil {
		for _, rec := range grouper.Flush() {
			batch = append(batch, parser.ParseRecord(rec))
		}
		_ = flushBatch()
	}

	_ = q.Close()
	if ctx.Err() == nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, store.ErrClosed) {
			err = nil
		}
		doneCh <- err
	}
	close(doneCh)
}

// ingestFiles drains merger chronologically to EOF (no follow) and closes both
// the queue and the merger before signaling doneCh so all submitted entries are
// flushed in Store when the UI receives EOF.
func ingestFiles(
	ctx context.Context,
	merger *ingest.FileMerger[parser.Entry],
	q *store.IngestQueue,
	doneCh chan<- error,
	exited chan<- struct{},
) {
	defer close(exited)
	defer func() {
		_ = merger.Close()
	}()

	var errs []error
	for {
		if ctx.Err() != nil {
			break
		}
		entry, err := merger.Next()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, ingest.ErrClosed) {
				break
			}
			errs = append(errs, err)
			continue
		}
		if _, err := q.Submit(ctx, entry); err != nil {
			break
		}
	}

	_ = q.Close()
	if ctx.Err() == nil {
		doneCh <- errors.Join(errs...)
	}
	close(doneCh)
}

// defaultStdinIdleFlush is how long live stdin waits after the most recent line
// before flushing a pending grouped record (in case no panic/traceback follows).
const defaultStdinIdleFlush = 100 * time.Millisecond

type stdinLineResult struct {
	line ingest.Line
	err  error
}

// ingestStdin reads lines from r, groups multiline panics/tracebacks, flushes
// any pending grouped record when the live stream goes idle or reaches EOF,
// and flushes the queue before signaling doneCh.
func ingestStdin(
	ctx context.Context,
	r io.Reader,
	q *store.IngestQueue,
	doneCh chan<- error,
	exited chan<- struct{},
) {
	ingestStdinWithIdleFlush(ctx, r, q, doneCh, exited, defaultStdinIdleFlush)
}

func ingestStdinWithIdleFlush(
	ctx context.Context,
	r io.Reader,
	q *store.IngestQueue,
	doneCh chan<- error,
	exited chan<- struct{},
	idleFlush time.Duration,
) {
	defer close(exited)

	linesCh := make(chan stdinLineResult, 256)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		lr := ingest.NewLineReader(r)
		for {
			line, err := lr.Next()
			select {
			case linesCh <- stdinLineResult{line: line, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	grouper := ingest.NewGrouper()
	submitRecords := func(recs []ingest.Record) bool {
		for _, rec := range recs {
			if _, err := q.Submit(ctx, parser.ParseRecord(rec)); err != nil {
				return false
			}
		}
		return true
	}

	var idleTimer *time.Timer
	var idleCh <-chan time.Time
	stopIdle := func() {
		if idleTimer != nil {
			if !idleTimer.Stop() {
				select {
				case <-idleTimer.C:
				default:
				}
			}
		}
		idleCh = nil
	}
	resetIdle := func() {
		if idleFlush <= 0 {
			return
		}
		if idleTimer == nil {
			idleTimer = time.NewTimer(idleFlush)
		} else {
			if !idleTimer.Stop() {
				select {
				case <-idleTimer.C:
				default:
				}
			}
			idleTimer.Reset(idleFlush)
		}
		idleCh = idleTimer.C
	}
	defer stopIdle()

	var readErr error
	for {
		select {
		case <-ctx.Done():
			goto finish
		case <-idleCh:
			idleCh = nil
			if !submitRecords(grouper.Flush()) {
				goto finish
			}
		case res := <-linesCh:
			if res.err != nil {
				stopIdle()
				if !errors.Is(res.err, io.EOF) && ctx.Err() == nil {
					readErr = res.err
				}
				submitRecords(grouper.Flush())
				goto finish
			}
			if !submitRecords(grouper.Push(res.line)) {
				goto finish
			}
			resetIdle()
		}
	}

finish:
	_ = q.Close()
	if ctx.Err() == nil {
		doneCh <- readErr
	}
	close(doneCh)
	<-readerDone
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
	cfg := cliConfig{
		Buffer:   store.DefaultMaxEntries,
		MaxBytes: store.DefaultMaxBytes,
	}

	fs := flag.NewFlagSet("tracepipe", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var flagFiles stringSliceFlag
	maxBytes := byteSizeFlag(store.DefaultMaxBytes)
	tf := themeFlag{custom: customThemes}
	var asciiFlag bool

	fs.Var(&flagFiles, "file", "input log file (repeatable)")
	fs.BoolVar(&cfg.Demo, "demo", false, "stream realistic built-in demo logs")
	fs.IntVar(&cfg.Buffer, "buffer", store.DefaultMaxEntries, "maximum buffered log entries")
	fs.Var(&maxBytes, "max-bytes", "maximum ring buffer memory (e.g. 128MiB, 67108864)")
	fs.Var(&tf, "theme", "color theme name")
	fs.BoolVar(&asciiFlag, "ascii", false, "use ASCII icons and borders instead of Unicode")
	fs.BoolVar(&cfg.ShowHelp, "help", false, "show usage and exit")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "print version and exit")

	parseErr := fs.Parse(args)

	asciiSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "ascii" {
			asciiSet = true
		}
	})
	if asciiSet {
		cfg.ASCII = asciiFlag
	} else {
		cfg.ASCII = theme.EnvASCII()
	}
	if tf.set {
		th := tf.theme
		cfg.Theme = &th
	}

	if parseErr != nil {
		return cfg, parseErr
	}

	if cfg.ShowHelp || cfg.ShowVersion {
		return cfg, nil
	}

	if cfg.Buffer <= 0 {
		return cfg, fmt.Errorf("invalid value %d for --buffer: must be > 0", cfg.Buffer)
	}
	cfg.MaxBytes = int64(maxBytes)
	if cfg.MaxBytes <= 0 {
		return cfg, fmt.Errorf("invalid value %d for --max-bytes: must be > 0", cfg.MaxBytes)
	}

	posFiles := fs.Args()
	if len(flagFiles) > 0 || len(posFiles) > 0 {
		cfg.Files = make([]string, 0, len(flagFiles)+len(posFiles))
		cfg.Files = append(cfg.Files, flagFiles...)
		cfg.Files = append(cfg.Files, posFiles...)
	}

	if cfg.Demo && len(cfg.Files) > 0 {
		return cfg, errors.New("--demo cannot be combined with input files")
	}

	return cfg, nil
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
