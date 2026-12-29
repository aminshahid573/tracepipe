package aichat

import (
	"strings"
	"sync"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	// MaxMarkdownWidth caps glamour word-wrap width so rendered prose stays
	// readable even in wide full-screen overlay layouts.
	MaxMarkdownWidth = 100

	// MinMarkdownWidth is the smallest glamour wrap width passed to glamour.
	MinMarkdownWidth = 12

	// relaxBoundaryThreshold bounds the unstable trailing block when a long
	// streaming turn has no blank lines at all, preventing O(n^2) re-renders.
	relaxBoundaryThreshold = 2048

	// maxRelaxedCandidates bounds backward newline probes for relaxed cuts.
	maxRelaxedCandidates = 8

	// blockSentinel is an empty HTML comment placed before non-leading pieces
	// so glamour preserves mid-document block spacing without mutating output.
	blockSentinel = "<!---->\n\n"
)

// MarkdownEngine lazily creates and caches a single glamour.TermRenderer for
// the active (width, themeKey) pair. Zero glamour work happens at startup; the
// renderer is constructed only on the first Markdown render call.
type MarkdownEngine struct {
	mu          sync.Mutex
	renderer    *glamour.TermRenderer
	width       int
	themeKey    string
	buildCount  int
	renderCalls int
}

// NewMarkdownEngine returns an empty lazy MarkdownEngine. No glamour renderer
// is constructed until RenderPiece is called.
func NewMarkdownEngine() *MarkdownEngine {
	return &MarkdownEngine{}
}

// Initialized reports whether a glamour.TermRenderer has been constructed yet.
func (e *MarkdownEngine) Initialized() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.renderer != nil
}

// BuildCount returns how many times the underlying glamour renderer was built.
func (e *MarkdownEngine) BuildCount() int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.buildCount
}

// RenderCalls returns total glamour.Render invocations performed through e.
func (e *MarkdownEngine) RenderCalls() int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.renderCalls
}

// RenderPiece renders a sanitized Markdown fragment at capped wrap width using
// a lazily initialized glamour.TermRenderer.
func (e *MarkdownEngine) RenderPiece(raw string, width int, th theme.Theme) (string, error) {
	if raw == "" {
		return "", nil
	}
	w := clampMarkdownWidth(width)
	clean := ingest.StripControl(raw)

	e.mu.Lock()
	defer e.mu.Unlock()

	key := themeCacheKey(th)
	if e.renderer == nil || e.width != w || e.themeKey != key {
		r, err := buildGlamourRenderer(w, th)
		if err != nil {
			return "", err
		}
		e.renderer = r
		e.width = w
		e.themeKey = key
		e.buildCount++
	}

	out, err := e.renderer.Render(clean)
	e.renderCalls++
	if err != nil {
		return "", err
	}
	if th.IsNoColor() {
		out = ingest.StripControl(out)
	}
	if th.IsASCII() {
		out = sanitizeNonASCII(out)
	}
	return out, nil
}

func clampMarkdownWidth(w int) int {
	if w > MaxMarkdownWidth {
		return MaxMarkdownWidth
	}
	if w < MinMarkdownWidth {
		return MinMarkdownWidth
	}
	return w
}

func buildGlamourRenderer(width int, th theme.Theme) (*glamour.TermRenderer, error) {
	cfg := glamourStyleForTheme(th)
	return glamour.NewTermRenderer(
		glamour.WithStyles(cfg),
		glamour.WithWordWrap(width),
		glamour.WithPreservedNewLines(),
	)
}

func glamourStyleForTheme(th theme.Theme) ansi.StyleConfig {
	zero := uint(0)
	indentOne := uint(1)

	if th.IsNoColor() {
		cfg := styles.ASCIIStyleConfig
		cfg.Document.Margin = &zero
		cfg.Document.BlockPrefix = ""
		cfg.Document.BlockSuffix = ""
		cfg.H1.Prefix = ""
		cfg.H2.Prefix = ""
		cfg.H3.Prefix = ""
		cfg.Code.BlockPrefix = ""
		cfg.Code.BlockSuffix = ""
		cfg.CodeBlock.Margin = &zero
		if !th.IsASCII() {
			tok := "│ "
			cfg.Item.BlockPrefix = "• "
			cfg.BlockQuote.IndentToken = &tok
		} else {
			tok := "| "
			cfg.Item.BlockPrefix = "- "
			cfg.BlockQuote.IndentToken = &tok
			cfg.HorizontalRule.Format = "\n---\n"
		}
		return cfg
	}

	p := th.Palette
	strPtr := func(s string) *string {
		if s == "" {
			return nil
		}
		cp := s
		return &cp
	}
	boolPtr := func(b bool) *bool {
		cp := b
		return &cp
	}

	fgBase := strPtr(colorHex(p.FgBase))
	fgSubtle := strPtr(colorHex(p.FgSubtle))
	fgMuted := strPtr(colorHex(p.FgMoreSubtle))
	primary := strPtr(colorHex(p.Primary))
	secondary := strPtr(colorHex(p.Secondary))
	accent := strPtr(colorHex(p.Accent))
	info := strPtr(colorHex(p.Info))
	success := strPtr(colorHex(p.Success))
	warning := strPtr(colorHex(p.Warning))
	destructive := strPtr(colorHex(p.Destructive))
	keyword := strPtr(colorHex(p.Keyword))

	var panelBG, codeBG *string
	if !th.IsTransparent() {
		if p.BgBase != nil {
			panelBG = strPtr(colorHex(p.BgBase))
		}
		if p.BgLeastVisible != nil {
			codeBG = strPtr(colorHex(p.BgLeastVisible))
		} else {
			codeBG = panelBG
		}
	}

	bullet := "• "
	quoteTok := "│ "
	hrFmt := "\n──────\n"
	taskTicked := "[✓] "
	taskUnticked := "[ ] "
	if th.IsASCII() {
		bullet = "- "
		quoteTok = "| "
		hrFmt = "\n---\n"
		taskTicked = "[x] "
		taskUnticked = "[ ] "
	}

	cfg := ansi.StyleConfig{
		Document: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Color:           fgBase,
				BackgroundColor: panelBG,
			},
			Margin: &zero,
		},
		Paragraph: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Color:           fgBase,
				BackgroundColor: panelBG,
			},
		},
		BlockQuote: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Color:           fgSubtle,
				BackgroundColor: panelBG,
				Italic:          boolPtr(true),
			},
			Indent:      &indentOne,
			IndentToken: strPtr(quoteTok),
		},
		List: ansi.StyleList{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Color:           fgBase,
					BackgroundColor: panelBG,
				},
			},
			LevelIndent: 2,
		},
		Heading: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				BlockSuffix:     "\n",
				Color:           secondary,
				BackgroundColor: panelBG,
				Bold:            boolPtr(true),
			},
		},
		H1: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          "",
				Color:           primary,
				BackgroundColor: panelBG,
				Bold:            boolPtr(true),
			},
		},
		H2: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          "",
				Color:           secondary,
				BackgroundColor: panelBG,
				Bold:            boolPtr(true),
			},
		},
		H3: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          "",
				Color:           accent,
				BackgroundColor: panelBG,
				Bold:            boolPtr(true),
			},
		},
		H4: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          "",
				Color:           accent,
				BackgroundColor: panelBG,
				Bold:            boolPtr(true),
			},
		},
		H5: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          "",
				Color:           fgSubtle,
				BackgroundColor: panelBG,
				Bold:            boolPtr(true),
			},
		},
		H6: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          "",
				Color:           fgMuted,
				BackgroundColor: panelBG,
			},
		},
		Text: ansi.StylePrimitive{
			Color:           fgBase,
			BackgroundColor: panelBG,
		},
		Strikethrough: ansi.StylePrimitive{
			CrossedOut:      boolPtr(true),
			Color:           fgMuted,
			BackgroundColor: panelBG,
		},
		Emph: ansi.StylePrimitive{
			Italic:          boolPtr(true),
			BackgroundColor: panelBG,
		},
		Strong: ansi.StylePrimitive{
			Bold:            boolPtr(true),
			Color:           fgBase,
			BackgroundColor: panelBG,
		},
		HorizontalRule: ansi.StylePrimitive{
			Color:           fgMuted,
			BackgroundColor: panelBG,
			Format:          hrFmt,
		},
		Item: ansi.StylePrimitive{
			BlockPrefix:     bullet,
			Color:           fgBase,
			BackgroundColor: panelBG,
		},
		Enumeration: ansi.StylePrimitive{
			BlockPrefix:     ". ",
			Color:           fgBase,
			BackgroundColor: panelBG,
		},
		Task: ansi.StyleTask{
			StylePrimitive: ansi.StylePrimitive{
				Color:           fgBase,
				BackgroundColor: panelBG,
			},
			Ticked:   taskTicked,
			Unticked: taskUnticked,
		},
		Link: ansi.StylePrimitive{
			Color:           info,
			BackgroundColor: panelBG,
			Underline:       boolPtr(true),
		},
		LinkText: ansi.StylePrimitive{
			Color:           info,
			BackgroundColor: panelBG,
			Bold:            boolPtr(true),
		},
		Image: ansi.StylePrimitive{
			Color:           info,
			BackgroundColor: panelBG,
			Underline:       boolPtr(true),
		},
		ImageText: ansi.StylePrimitive{
			Format:          "Image: {{.text}}",
			BackgroundColor: panelBG,
		},
		Code: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Color:           accent,
				BackgroundColor: codeBG,
				Prefix:          " ",
				Suffix:          " ",
			},
		},
		CodeBlock: ansi.StyleCodeBlock{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Color:           fgBase,
					BackgroundColor: codeBG,
				},
				Margin: &zero,
			},
			Chroma: &ansi.Chroma{
				Text:            ansi.StylePrimitive{Color: fgBase},
				Error:           ansi.StylePrimitive{Color: destructive},
				Comment:         ansi.StylePrimitive{Color: fgMuted},
				Keyword:         ansi.StylePrimitive{Color: keyword},
				KeywordReserved: ansi.StylePrimitive{Color: primary},
				KeywordType:     ansi.StylePrimitive{Color: secondary},
				Operator:        ansi.StylePrimitive{Color: secondary},
				Punctuation:     ansi.StylePrimitive{Color: fgSubtle},
				NameBuiltin:     ansi.StylePrimitive{Color: info},
				NameFunction:    ansi.StylePrimitive{Color: accent},
				LiteralNumber:   ansi.StylePrimitive{Color: warning},
				LiteralString:   ansi.StylePrimitive{Color: success},
				GenericDeleted:  ansi.StylePrimitive{Color: destructive},
				GenericInserted: ansi.StylePrimitive{Color: success},
				GenericEmph:     ansi.StylePrimitive{Italic: boolPtr(true)},
				GenericStrong:   ansi.StylePrimitive{Bold: boolPtr(true)},
				Background:      ansi.StylePrimitive{BackgroundColor: codeBG},
			},
		},
		Table: ansi.StyleTable{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Color:           fgBase,
					BackgroundColor: panelBG,
				},
			},
		},
		DefinitionList: ansi.StyleBlock{},
		DefinitionTerm: ansi.StylePrimitive{
			Bold:            boolPtr(true),
			Color:           primary,
			BackgroundColor: panelBG,
		},
		DefinitionDescription: ansi.StylePrimitive{
			BlockPrefix:     "  ",
			BackgroundColor: panelBG,
		},
		HTMLBlock: ansi.StyleBlock{},
		HTMLSpan:  ansi.StyleBlock{},
	}

	return cfg
}

// StreamingMarkdown implements Crush's stable-prefix glamour streaming cache:
// rendered output for proven-safe prefix blocks is memoized and only the
// trailing unstable block after the latest safe blank-line boundary is
// re-rendered as streaming tokens arrive. Fenced code / action blocks are
// rendered as rounded bordered cards sitting cleanly on the panel surface.
type StreamingMarkdown struct {
	width         int
	themeKey      string
	stablePrefix  string
	stableLines   []string
	stableFences  int
	stableHasList bool

	lastContent string
	lastLines   []string

	prefixRenders int
	tailRenders   int
	fullRenders   int
}

// Reset clears all cached prefix and output state.
func (s *StreamingMarkdown) Reset() {
	*s = StreamingMarkdown{}
}

// StablePrefixLen returns the number of raw bytes currently locked into the
// stable prefix cache.
func (s *StreamingMarkdown) StablePrefixLen() int {
	return len(s.stablePrefix)
}

// Stats returns counts of (prefixRenders, tailRenders, fullRenders) for
// verifying O(tail) incremental behavior in tests.
func (s *StreamingMarkdown) Stats() (prefixRenders, tailRenders, fullRenders int) {
	return s.prefixRenders, s.tailRenders, s.fullRenders
}

// RenderLines renders raw Markdown into display lines capped to width (up to
// MaxMarkdownWidth), reusing the cached stable prefix whenever safe.
func (s *StreamingMarkdown) RenderLines(raw string, width int, th theme.Theme, engine *MarkdownEngine) []string {
	w := clampMarkdownWidth(width)
	key := themeCacheKey(th)
	if raw == s.lastContent && w == s.width && key == s.themeKey && s.lastLines != nil {
		return s.lastLines
	}
	if strings.TrimSpace(raw) == "" {
		s.width = w
		s.themeKey = key
		s.lastContent = raw
		s.lastLines = nil
		return nil
	}

	if engine == nil {
		engine = NewMarkdownEngine()
	}

	// Reset cache on width change, theme change, or non-append edit.
	if w != s.width || key != s.themeKey || !strings.HasPrefix(raw, s.stablePrefix) {
		s.Reset()
		s.width = w
		s.themeKey = key
	}

	st := StylesFromTheme(th)

	// Probe for a new safe boundary strictly after stablePrefix.
	boundary := s.findNextBoundary(raw)
	if boundary > len(s.stablePrefix) {
		chunk := raw[len(s.stablePrefix):boundary]
		chunkLines, err := renderMarkdownSegmentLines(chunk, len(s.stablePrefix) > 0, w, th, st, engine)
		if err != nil {
			lines := s.fallbackFull(raw, w, th, st, engine)
			s.lastContent = raw
			s.lastLines = lines
			return lines
		}
		if len(s.stableLines) > 0 && len(chunkLines) > 0 {
			s.stableLines = append(s.stableLines, "")
		}
		s.stableLines = append(s.stableLines, chunkLines...)
		s.stablePrefix = raw[:boundary]
		s.stableFences += countFenceDelimiters(chunk)
		s.stableHasList = s.stableHasList || hasListMarkerOutsideFence(chunk)
		s.prefixRenders++
	}

	trailRaw := raw[len(s.stablePrefix):]
	var trailLines []string
	if strings.TrimSpace(trailRaw) != "" {
		rendered, err := renderMarkdownSegmentLines(trailRaw, len(s.stablePrefix) > 0, w, th, st, engine)
		if err != nil {
			lines := s.fallbackFull(raw, w, th, st, engine)
			s.lastContent = raw
			s.lastLines = lines
			return lines
		}
		trailLines = rendered
		s.tailRenders++
	}

	lines := make([]string, 0, len(s.stableLines)+len(trailLines)+1)
	lines = append(lines, s.stableLines...)
	if len(lines) > 0 && len(trailLines) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, trailLines...)
	s.lastContent = raw
	s.lastLines = lines
	return lines
}

type mdPart struct {
	isCode bool
	text   string
}

// splitFencedParts separates top-level fenced code blocks from Markdown prose
// so code/action blocks render in crisp rounded bordered cards while prose
// uses glamour.
func splitFencedParts(raw string) []mdPart {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	var parts []mdPart
	var buf []string
	inFence := false
	var fenceChar byte
	fenceLen := 0

	flush := func(isCode bool) {
		if len(buf) == 0 {
			return
		}
		text := strings.Join(buf, "\n")
		if isCode || strings.TrimSpace(text) != "" {
			parts = append(parts, mdPart{isCode: isCode, text: text})
		}
		buf = buf[:0]
	}

	for _, line := range lines {
		if !inFence {
			if ch, run, ok := parseFenceOpener(line); ok {
				flush(false)
				inFence = true
				fenceChar = ch
				fenceLen = run
				continue
			}
			buf = append(buf, line)
			continue
		}
		if isMatchingFenceCloser(line, fenceChar, fenceLen) {
			flush(true)
			inFence = false
			fenceChar = 0
			fenceLen = 0
			continue
		}
		buf = append(buf, line)
	}
	flush(inFence)
	return parts
}

func parseFenceOpener(line string) (byte, int, bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) {
		return 0, 0, false
	}
	ch := line[i]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	run := 0
	for i < len(line) && line[i] == ch {
		i++
		run++
	}
	if run < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.Contains(line[i:], "`") {
		return 0, 0, false
	}
	return ch, run, true
}

func isMatchingFenceCloser(line string, fenceChar byte, minRun int) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	run := 0
	for i < len(line) && line[i] == fenceChar {
		i++
		run++
	}
	if run < minRun {
		return false
	}
	return strings.TrimSpace(line[i:]) == ""
}

func renderMarkdownSegmentLines(text string, hasPrefix bool, width int, th theme.Theme, st Styles, engine *MarkdownEngine) ([]string, error) {
	parts := splitFencedParts(text)
	if len(parts) == 0 {
		return nil, nil
	}
	var out []string
	for idx, part := range parts {
		var segLines []string
		if part.isCode {
			segLines = renderRoundedCodeBox(part.text, width, th, st)
		} else {
			input := part.text
			if hasPrefix && idx == 0 {
				input = blockSentinel + input
			}
			rendered, err := engine.RenderPiece(input, width, th)
			if err != nil {
				return nil, err
			}
			segLines = splitTrimmedRenderedLines(strings.Trim(rendered, "\n"))
		}
		if len(segLines) == 0 {
			continue
		}
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, segLines...)
	}
	return out, nil
}

// renderRoundedCodeBox renders a fenced code / action block inside a clean
// rounded bordered card on BgLessVisible (zero bg SGR in transparent mode,
// zero ANSI in NO_COLOR, pure ASCII +---+ in ASCII mode).
func renderRoundedCodeBox(code string, width int, th theme.Theme, st Styles) []string {
	clean := ingest.StripControl(code)
	if th.IsASCII() {
		clean = sanitizeNonASCII(clean)
	}
	if width < 6 {
		wrapped := wrapPlainLines(clean, max(width, 1))
		out := make([]string, len(wrapped))
		for i, l := range wrapped {
			out[i] = padLine(st.CodeBoxText.Render(l), width, st.CodeBoxSurface)
		}
		return out
	}

	bdr := th.Icons.Border
	innerW := width - 2
	padX := 1
	if innerW < 8 {
		padX = 0
	}
	contentW := innerW - 2*padX
	if contentW < 1 {
		contentW = 1
	}

	top := st.CodeBoxBorder.Render(bdr.TopLeft + strings.Repeat(bdr.Top, innerW) + bdr.TopRight)
	bot := st.CodeBoxBorder.Render(bdr.BottomLeft + strings.Repeat(bdr.Bottom, innerW) + bdr.BottomRight)
	leftEdge := st.CodeBoxBorder.Render(bdr.Left)
	rightEdge := st.CodeBoxBorder.Render(bdr.Right)
	padStr := ""
	if padX > 0 {
		padStr = st.CodeBoxSurface.Render(" ")
	}

	rawLines := strings.Split(clean, "\n")
	// Trim trailing blank lines inside fenced blocks.
	for len(rawLines) > 1 && strings.TrimSpace(rawLines[len(rawLines)-1]) == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}

	out := make([]string, 0, len(rawLines)+2)
	out = append(out, top)
	for _, rl := range rawLines {
		wrapped := wrapCodeLine(rl, contentW)
		for _, wl := range wrapped {
			styled := styleCodeActionLine(wl, st)
			if w := lipgloss.Width(styled); w < contentW {
				styled += st.CodeBoxSurface.Render(strings.Repeat(" ", contentW-w))
			} else if w > contentW {
				styled = lipgloss.NewStyle().MaxWidth(contentW).TabWidth(1).Render(styled)
			}
			out = append(out, leftEdge+padStr+styled+padStr+rightEdge)
		}
	}
	out = append(out, bot)
	return out
}

func wrapCodeLine(line string, width int) []string {
	if width <= 0 {
		return []string{""}
	}
	if line == "" || lipgloss.Width(line) <= width {
		return []string{line}
	}
	return hardBreakWord(line, width)
}

func styleCodeActionLine(line string, st Styles) string {
	// Highlight inline shell/action comments (e.g. "t #1f61.69  # inspect db lock")
	// in subtle muted ink while keeping commands in Accent.
	if idx := strings.Index(line, "  #"); idx > 0 {
		return st.CodeBoxText.Render(line[:idx]) + st.CodeBoxComment.Render(line[idx:])
	}
	if idx := strings.Index(line, " //"); idx > 0 {
		return st.CodeBoxText.Render(line[:idx]) + st.CodeBoxComment.Render(line[idx:])
	}
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "# ") || strings.HasPrefix(trimmed, "//") {
		return st.CodeBoxComment.Render(line)
	}
	return st.CodeBoxText.Render(line)
}

func (s *StreamingMarkdown) fallbackFull(raw string, width int, th theme.Theme, st Styles, engine *MarkdownEngine) []string {
	s.Reset()
	s.width = width
	s.themeKey = themeCacheKey(th)
	s.fullRenders++

	lines, err := renderMarkdownSegmentLines(raw, false, width, th, st, engine)
	if err != nil {
		return wrapPlainLines(ingest.StripControl(raw), width)
	}
	return lines
}

func (s *StreamingMarkdown) findNextBoundary(content string) int {
	minPos := len(s.stablePrefix)
	for pos := prevBlankLineBoundary(content, len(content)); pos > minPos; pos = prevBlankLineBoundary(content, pos-1) {
		if s.isSafeIncrementalBoundary(content, pos) {
			return pos
		}
	}
	if len(content)-minPos > relaxBoundaryThreshold {
		checked := 0
		for pos := prevNewlineBoundary(content, len(content)); pos > minPos; pos = prevNewlineBoundary(content, pos-1) {
			if s.isSafeIncrementalBoundary(content, pos) {
				return pos
			}
			checked++
			if checked >= maxRelaxedCandidates {
				break
			}
		}
	}
	return minPos
}

// isSafeIncrementalBoundary verifies that cutting content at pos cannot alter
// how glamour renders content[:pos] or content[pos:].
func (s *StreamingMarkdown) isSafeIncrementalBoundary(content string, pos int) bool {
	if pos <= len(s.stablePrefix) || pos > len(content) {
		return false
	}
	delta := content[len(s.stablePrefix):pos]

	if deltaHasHTMLOrLinkRef(delta) {
		return false
	}

	if (s.stableFences+countFenceDelimiters(delta))%2 != 0 {
		return false
	}

	lastLine := trailingNonBlankLine(content[:pos])
	if lastLine == "" {
		return false
	}

	if s.stableHasList || hasListMarkerOutsideFence(delta) {
		trimmed := strings.TrimLeft(lastLine, " \t")
		if !looksLikeListMarker(trimmed) && (lastLine[0] == ' ' || lastLine[0] == '\t') {
			return false
		}
	}

	if lineMayContinueConstruct(lastLine) {
		return false
	}

	if rest := content[pos:]; rest != "" {
		if first := leadingNonBlankLine(rest); looksLikeSetextUnderline(first) {
			return false
		}
	}

	return true
}

func prevBlankLineBoundary(s string, until int) int {
	if until <= 0 {
		return -1
	}
	end := until
	for end > 0 {
		nl := strings.LastIndexByte(s[:end], '\n')
		if nl <= 0 {
			return -1
		}
		prev := strings.LastIndexByte(s[:nl], '\n')
		if prev >= 0 && isOnlySpacesOrTabs(s[prev+1:nl]) {
			return nl + 1
		}
		end = nl
	}
	return -1
}

func prevNewlineBoundary(s string, until int) int {
	if until <= 0 {
		return -1
	}
	nl := strings.LastIndexByte(s[:until], '\n')
	if nl < 0 {
		return -1
	}
	return nl + 1
}

func isOnlySpacesOrTabs(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' && s[i] != '\t' {
			return false
		}
	}
	return true
}

func countFenceDelimiters(s string) int {
	n := 0
	for _, line := range strings.Split(s, "\n") {
		if isFenceDelimiterLine(line) {
			n++
		}
	}
	return n
}

func isFenceDelimiterLine(line string) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) {
		return false
	}
	ch := line[i]
	if ch != '`' && ch != '~' {
		return false
	}
	run := 0
	for i < len(line) && line[i] == ch {
		i++
		run++
	}
	return run >= 3 && (ch == '~' || !strings.Contains(line[i:], "`"))
}

func deltaHasHTMLOrLinkRef(delta string) bool {
	inFence := false
	for _, line := range strings.Split(delta, "\n") {
		if isFenceDelimiterLine(line) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "<") && len(trimmed) > 1 {
			next := trimmed[1]
			if next == '!' || next == '?' || next == '/' || (next >= 'A' && next <= 'Z') || (next >= 'a' && next <= 'z') {
				return true
			}
		}
		if strings.HasPrefix(trimmed, "[") {
			if closeIdx := strings.Index(trimmed, "]:"); closeIdx > 1 {
				return true
			}
		}
	}
	return false
}

func hasListMarkerOutsideFence(s string) bool {
	inFence := false
	for _, line := range strings.Split(s, "\n") {
		if isFenceDelimiterLine(line) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if looksLikeListMarker(strings.TrimLeft(line, " \t")) {
			return true
		}
	}
	return false
}

func looksLikeListMarker(trimmed string) bool {
	if len(trimmed) < 2 {
		return false
	}
	switch trimmed[0] {
	case '-', '*', '+':
		return trimmed[1] == ' ' || trimmed[1] == '\t'
	}
	i := 0
	for i < len(trimmed) && i < 9 && trimmed[i] >= '0' && trimmed[i] <= '9' {
		i++
	}
	if i > 0 && i+1 < len(trimmed) && (trimmed[i] == '.' || trimmed[i] == ')') {
		return trimmed[i+1] == ' ' || trimmed[i+1] == '\t'
	}
	return false
}

func lineMayContinueConstruct(line string) bool {
	if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
		return true
	}
	trimmed := strings.TrimLeft(line, " \t")
	if trimmed == "" {
		return false
	}
	if looksLikeListMarker(trimmed) {
		return true
	}
	if strings.HasPrefix(trimmed, ">") {
		return true
	}
	if strings.Contains(trimmed, "|") {
		return true
	}
	if looksLikeSetextUnderline(trimmed) {
		return true
	}
	return false
}

func looksLikeSetextUnderline(line string) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) == 0 {
		return false
	}
	ch := trimmed[0]
	if ch != '=' && ch != '-' {
		return false
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return false
		}
	}
	return true
}

func trailingNonBlankLine(s string) string {
	end := len(s)
	for end > 0 {
		start := strings.LastIndexByte(s[:end], '\n') + 1
		if line := s[start:end]; strings.TrimSpace(line) != "" {
			return line
		}
		if start == 0 {
			return ""
		}
		end = start - 1
	}
	return ""
}

func leadingNonBlankLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			return line
		}
	}
	return ""
}

func splitTrimmedRenderedLines(s string) []string {
	if s == "" {
		return nil
	}
	raw := strings.Split(s, "\n")
	start := 0
	for start < len(raw) && strings.TrimSpace(ingest.StripControl(raw[start])) == "" {
		start++
	}
	end := len(raw)
	for end > start && strings.TrimSpace(ingest.StripControl(raw[end-1])) == "" {
		end--
	}
	if start >= end {
		return nil
	}
	out := make([]string, end-start)
	for i := start; i < end; i++ {
		out[i-start] = strings.TrimRight(raw[i], " \r")
	}
	return out
}

func sanitizeNonASCII(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 128 {
			b.WriteRune(r)
			continue
		}
		switch r {
		case '•', '·', '▪', '▫':
			b.WriteByte('-')
		case '─', '━', '—', '–':
			b.WriteByte('-')
		case '│', '┃', '┆', '┊', '▌':
			b.WriteByte('|')
		case '╭', '╮', '╰', '╯':
			b.WriteByte('+')
		case '…':
			b.WriteString("...")
		case '→':
			b.WriteString("->")
		case '←':
			b.WriteString("<-")
		case '✓', '✔':
			b.WriteByte('x')
		case '✗', '✘':
			b.WriteByte('!')
		case '\u00a0':
			b.WriteByte(' ')
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}
