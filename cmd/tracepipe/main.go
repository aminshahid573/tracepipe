package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/demo"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/render"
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
	aiGetenv         func(string) string
	aiClientFactory  func(cfg ai.Config, getenv func(string) string) *ai.Client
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
		NoColor: cfg.NoColor || theme.EnvNoColor(),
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
		NoColor: cfg.NoColor || theme.EnvNoColor(),
		Theme:   cfg.Theme,
	}
}

func (d runtimeDeps) renderOpts(cfg cliConfig, customThemes []theme.Theme) render.Options {
	isTTY := d.stdoutIsTerminal != nil && d.stdoutIsTerminal()
	width := 0
	if d.stdoutWidth != nil {
		width = d.stdoutWidth()
	}
	noColor := cfg.NoColor || theme.EnvNoColor()
	th := cfg.Theme
	if !noColor && isTTY && th == nil && cfg.Format == render.FormatAuto && d.configPath != nil {
		if p, err := d.configPath(); err == nil {
			userCfg := config.Load(p)
			if userCfg.Theme != "" {
				if resolved, err := theme.ByNameWithCustom(userCfg.Theme, customThemes); err == nil {
					th = &resolved
				}
			}
		}
	}
	return render.Options{
		Format:  cfg.Format,
		IsTTY:   isTTY,
		Width:   width,
		ASCII:   cfg.ASCII,
		NoColor: noColor,
		Theme:   th,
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

func runTUI(cfg cliConfig, deps runtimeDeps, customThemes []theme.Theme, themesDir string) error {
	fileMode := len(cfg.Files) > 0
	if !cfg.Demo && !fileMode && deps.stdinIsTerminal() {
		return usageError(errors.New("no input files and stdin is a terminal"))
	}

	var merger *ingest.FileMerger[parser.Entry]
	var follower *ingest.FileFollower[parser.Entry]
	mergerOwned := false
	followerOwned := false
	if fileMode {
		var err error
		if cfg.Follow {
			follower, err = ingest.OpenFilesFollow(cfg.Files, parser.ParseRecordWithTime, ingest.FollowOptions{})
			if err != nil {
				return runtimeError(err)
			}
			followerOwned = true
			defer func() {
				if followerOwned {
					_ = follower.Close()
				}
			}()
		} else {
			merger, err = ingest.OpenFiles(cfg.Files, parser.ParseRecordWithTime)
			if err != nil {
				return runtimeError(err)
			}
			mergerOwned = true
			defer func() {
				if mergerOwned {
					_ = merger.Close()
				}
			}()
		}
	}

	// runTUI() is the sole owner of the *os.File handles returned by OpenTTY.
	// Bubble Tea v2 does not close caller-supplied WithInput/WithOutput files,
	// so defer closeTTY guarantees both handles are closed once on every exit
	// path (normal quit, ctrl+c, SIGTERM, SIGINT, setup errors, or panics).
	ttyIn, ttyOut, err := deps.openTTY()
	if err != nil {
		return runtimeError(fmt.Errorf("no TTY available for interactive UI: %v", err))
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
		return runtimeError(err)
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
		if cfg.Follow {
			followerOwned = false // ingestFilesFollow owns follower.Close() from here on.
			go ingestFilesFollow(ctx, follower, q, doneCh, ingestExited)
		} else {
			mergerOwned = false // ingestFiles owns merger.Close() from here on.
			go ingestFiles(ctx, merger, q, doneCh, ingestExited)
		}
	default:
		go ingestStdin(ctx, deps.stdin, q, doneCh, ingestExited)
	}

	// Clean up ingestion and queue after the UI exits.
	//
	// Cancellation contract:
	//   - Demo / File mode: cancel() + q.Close() stops submission and we always
	//     wait for ingestExited so cleanup finishes before runTUI() returns with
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
	if cfg.NoColor {
		// --no-color disables ANSI colors even when a saved theme or --theme is set.
		nc := theme.NoColor()
		activeTheme = &nc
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
		AI:            userCfg.AI,
		ThemesDir:     themesDir,
		CustomThemes:  customThemes,
	})

	if err := deps.runProgram(model, ttyIn, ttyOut); err != nil {
		if errors.Is(err, tea.ErrInterrupted) {
			return nil
		}
		return runtimeError(err)
	}
	return nil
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

// ingestFilesFollow drains follower chronologically to initial EOF, then keeps
// tailing all supplied files until ctx is canceled (leaving EOF false while
// following). It closes the queue and follower before closing exited.
func ingestFilesFollow(
	ctx context.Context,
	follower *ingest.FileFollower[parser.Entry],
	q *store.IngestQueue,
	doneCh chan<- error,
	exited chan<- struct{},
) {
	defer close(exited)
	defer func() {
		_ = follower.Close()
	}()

	err := follower.Run(ctx, func(entry parser.Entry) error {
		_, err := q.Submit(ctx, entry)
		return err
	})

	_ = q.Close()
	if ctx.Err() == nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, store.ErrClosed) || errors.Is(err, ingest.ErrClosed) {
			err = nil
		}
		if err != nil {
			doneCh <- err
		}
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
