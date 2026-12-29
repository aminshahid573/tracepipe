package aichat

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	// maxCollapsedThinkingHeight caps the visible lines of a collapsed
	// Crush-style thinking block so long reasoning chains never flood chat.
	maxCollapsedThinkingHeight = 6
)

// ItemKind identifies the visual role of a chat timeline item.
type ItemKind uint8

const (
	// KindUser renders a user prompt bubble/bar.
	KindUser ItemKind = iota
	// KindAssistant renders an AI response with stable-prefix Markdown caching.
	KindAssistant
	// KindTool renders a compact collapsible tool-call pill.
	KindTool
	// KindAction renders a compact UI action pill (e.g. "→ opened waterfall #...").
	KindAction
)

// Animatable is implemented by timeline items that animate on the shared
// single animation clock while running or streaming.
type Animatable interface {
	Spinning() bool
}

// Expandable is implemented by timeline items (such as compact tool badges and
// error cards) whose detail body can be expanded or collapsed.
type Expandable interface {
	ToggleExpanded() bool
}

var (
	unicodeSpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧"}
	asciiSpinnerFrames   = []string{"|", "/", "-", `\`}

	reErrorURL      = regexp.MustCompile(`https?://[^\s"'<>]+`)
	reErrorHostPort = regexp.MustCompile(`\b(?:localhost|127\.0\.0\.1|\[::1\]|[a-zA-Z0-9.-]+\.[a-zA-Z]{2,})(?::\d{1,5})?\b`)
)

func spinnerGlyph(frame int, ascii bool) string {
	frames := unicodeSpinnerFrames
	if ascii {
		frames = asciiSpinnerFrames
	}
	if frame < 0 {
		frame = 0
	}
	return frames[frame%len(frames)]
}

// MessageItem represents one cached, virtualizable item in the AI chat list.
type MessageItem struct {
	ID      string
	Kind    ItemKind
	Content string

	// Assistant stream state.
	Streaming   bool
	Cancelled   bool
	ErrText     string // compact one-line summary (redacted & sanitized)
	ErrDetail   string // redacted & control-stripped full provider detail (hidden until expanded)
	ErrExpanded bool

	// Reasoning / Thinking stream state (Crush-style ThinkingBox).
	Thinking          string
	ThinkingActive    bool
	ThinkingStartedAt time.Time
	ThinkingDuration  time.Duration
	ThinkingExpanded  bool

	// Assistant response metadata (rendered as Crush-style footer rule).
	ModelName      string
	ProviderName   string
	StartedAt      time.Time
	CompletedAt    time.Time
	Duration       time.Duration
	SuppressFooter bool // true for intermediate commentary segments split before a tool/action pill
	isContinuation bool // true for assistant items created after a mid-turn tool/action pill

	// Tool badge state (compact pill for read-only & UI action tools).
	ToolName string
	ToolArgs string
	ToolMeta string
	Running  bool
	Failed   bool
	Expanded bool

	// Action pill state rendered when an AI UI action fires.
	ActionKind   string
	ActionText   string
	ActionUndone bool

	// Incremental rendering cache state.
	version          uint64
	md               StreamingMarkdown
	cachedLines      []string
	cachedWidth      int
	cachedTheme      string
	cachedVersion    uint64
	cachedSpin       int
	cachedFullFooter bool
}

// Spinning implements Animatable.
func (it *MessageItem) Spinning() bool {
	if it == nil {
		return false
	}
	return (it.Kind == KindAssistant && (it.Streaming || it.ThinkingActive)) || (it.Kind == KindTool && it.Running)
}

// ToggleExpanded implements Expandable for tool pills, assistant error cards,
// and assistant thinking blocks.
func (it *MessageItem) ToggleExpanded() bool {
	if it == nil {
		return false
	}
	if it.Kind == KindTool {
		it.Expanded = !it.Expanded
		it.version++
		return it.Expanded
	}
	if it.Kind == KindAssistant && it.ErrDetail != "" {
		it.ErrExpanded = !it.ErrExpanded
		it.version++
		return it.ErrExpanded
	}
	if it.Kind == KindAssistant && strings.TrimSpace(it.Thinking) != "" {
		it.ThinkingExpanded = !it.ThinkingExpanded
		it.version++
		return it.ThinkingExpanded
	}
	return false
}

// HasExpandableError reports whether it holds a compact error card with hidden
// redacted details that can be expanded on demand.
func (it *MessageItem) HasExpandableError() bool {
	return it != nil && it.Kind == KindAssistant && it.ErrText != "" && it.ErrDetail != ""
}

// HasExpandableThinking reports whether it holds a reasoning/thinking block.
func (it *MessageItem) HasExpandableThinking() bool {
	return it != nil && it.Kind == KindAssistant && strings.TrimSpace(it.Thinking) != ""
}

// MarkdownStats exposes the underlying StreamingMarkdown render counters for tests.
func (it *MessageItem) MarkdownStats() (prefixRenders, tailRenders, fullRenders int) {
	if it == nil {
		return 0, 0, 0
	}
	return it.md.Stats()
}

// SummarizeError redacts secrets, strips control sequences, and builds both a
// compact one-line summary (never exposing raw URLs or verbose transport dumps)
// and a sanitized, redacted detail string kept hidden until expanded.
func SummarizeError(raw string, ascii bool) (summary, detail string) {
	clean := strings.TrimSpace(ai.Redact(ingest.StripControl(raw)))
	if clean == "" {
		return "", ""
	}
	sep := " · "
	if ascii {
		sep = " - "
	}

	// Extract host(:port) if a URL or endpoint appears in the raw error without
	// keeping the URL scheme or path in the compact one-line summary.
	host := extractErrorHost(clean)
	lower := strings.ToLower(clean)

	switch {
	case strings.Contains(lower, "connection refused"):
		summary = "connection refused"
		if host != "" {
			summary += sep + host
		}
	case strings.Contains(lower, "deadline exceeded") || strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout"):
		summary = "request timed out"
		if host != "" {
			summary += sep + host
		}
	case strings.Contains(lower, "no such host") || strings.Contains(lower, "dial tcp"):
		summary = "host unreachable"
		if host != "" {
			summary += sep + host
		}
	case strings.Contains(lower, "401") || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "invalid api key") || strings.Contains(lower, "[auth"):
		summary = "authentication failed"
		if strings.Contains(lower, "401") {
			summary += " (401)"
		}
	case strings.Contains(lower, "403") || strings.Contains(lower, "forbidden"):
		summary = "access denied (403)"
	case strings.Contains(lower, "429") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "rate_limit") || strings.Contains(lower, "quota"):
		summary = "rate limited (429)"
	case strings.Contains(lower, "not_configured") || strings.Contains(lower, "not configured"):
		summary = "provider not configured"
	default:
		stripped := reErrorURL.ReplaceAllString(clean, "")
		stripped = sanitizeOneLine(stripped)
		if idx := strings.Index(stripped, "]: "); idx >= 0 && idx < 48 {
			stripped = strings.TrimSpace(stripped[idx+3:])
		}
		stripped = strings.Trim(stripped, `: "'`)
		if stripped == "" {
			stripped = "request failed"
		}
		summary = stripped
	}

	if ascii {
		summary = sanitizeNonASCII(summary)
		clean = sanitizeNonASCII(clean)
	}
	return summary, clean
}

func extractErrorHost(s string) string {
	if rawURL := reErrorURL.FindString(s); rawURL != "" {
		rawURL = strings.TrimRight(rawURL, `"'.,:;)]`)
		if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
			return u.Host
		}
	}
	if h := reErrorHostPort.FindString(s); h != "" {
		return h
	}
	return ""
}

// SyncRender refreshes the item's cached rendered lines only if its version,
// target width, footer mode, theme key, or active spinner frame changed.
func (it *MessageItem) SyncRender(width int, fullFooter bool, loc *time.Location, th theme.Theme, st Styles, engine *MarkdownEngine, spinFrame int) {
	if width <= 0 {
		it.cachedLines = nil
		it.cachedWidth = 0
		return
	}
	tkey := themeCacheKey(th)
	spinKey := -1
	if it.Spinning() {
		spinKey = spinFrame
	}
	if it.cachedWidth == width && it.cachedTheme == tkey && it.cachedVersion == it.version && it.cachedSpin == spinKey && it.cachedFullFooter == fullFooter {
		return
	}

	switch it.Kind {
	case KindUser:
		it.cachedLines = renderUserItem(it.Content, width, th, st)
	case KindAssistant:
		it.cachedLines = renderAssistantItem(it, width, fullFooter, loc, th, st, engine, spinFrame)
	case KindTool:
		it.cachedLines = renderToolItem(it, width, th, st, spinFrame)
	case KindAction:
		it.cachedLines = renderActionItem(it, width, th, st)
	}

	it.cachedWidth = width
	it.cachedTheme = tkey
	it.cachedVersion = it.version
	it.cachedSpin = spinKey
	it.cachedFullFooter = fullFooter
}

// renderUserItem renders a distinct compact user prompt bubble/bar on the
// elevated BgLessVisible surface with a thick Primary left accent bar.
func renderUserItem(content string, width int, th theme.Theme, st Styles) []string {
	clean := ingest.StripControl(content)
	if th.IsASCII() {
		clean = sanitizeNonASCII(clean)
	}
	prefix := "▌ "
	if th.IsASCII() {
		prefix = "| "
	}
	prefixW := lipgloss.Width(prefix)
	rightPad := 1
	if width < 8 {
		rightPad = 0
	}
	bodyW := width - prefixW - rightPad
	if bodyW < 1 {
		bodyW = 1
	}
	wrapped := wrapPlainLines(clean, bodyW)
	if len(wrapped) == 0 {
		wrapped = []string{""}
	}
	bar := st.UserBar.Render(prefix)
	lines := make([]string, len(wrapped))
	for i, l := range wrapped {
		lines[i] = padLine(bar+st.UserText.Render(l), width, st.UserSurface)
	}
	return lines
}

// renderAssistantItem renders an optional Crush-style ThinkingBox, clean
// Markdown prose directly on the panel surface (no surrounding box), an
// optional spinner / cancelled marker / compact expandable error card, and a
// Crush-style response footer rule with model name (plus provider, response
// time, and timestamp in fullscreen).
func renderAssistantItem(it *MessageItem, width int, fullFooter bool, loc *time.Location, th theme.Theme, st Styles, engine *MarkdownEngine, spinFrame int) []string {
	ellip := th.Icons.Ellipsis
	if ellip == "" {
		ellip = "..."
	}

	var lines []string
	if strings.TrimSpace(it.Thinking) != "" {
		lines = append(lines, renderThinkingBlock(it, width, th, st)...)
		if strings.TrimSpace(it.Content) != "" {
			lines = append(lines, padLine("", width, st.PanelBG))
		}
	}

	if strings.TrimSpace(it.Content) != "" {
		mdLines := it.md.RenderLines(it.Content, width, th, engine)
		for _, l := range mdLines {
			lines = append(lines, padRenderedLine(l, width, st.PanelBG))
		}
	}

	if it.Streaming {
		glyph := spinnerGlyph(spinFrame, th.IsASCII())
		label := fmt.Sprintf("%s Thinking%s", glyph, ellip)
		if !it.ThinkingActive && strings.TrimSpace(it.Content) != "" {
			label = fmt.Sprintf("%s streaming%s", glyph, ellip)
		}
		lines = append(lines, padLine(st.Spinner.Render(th.Icons.Truncate(label, width)), width, st.PanelBG))
	} else if it.Cancelled {
		marker := ellip + " cancelled"
		lines = append(lines, padLine(st.Cancelled.Render(th.Icons.Truncate(marker, width)), width, st.PanelBG))
	}

	if it.ErrText != "" {
		lines = append(lines, renderErrorCard(it, width, th, st)...)
	}

	if !it.Streaming && !it.SuppressFooter && it.ModelName != "" && (strings.TrimSpace(it.Content) != "" || strings.TrimSpace(it.Thinking) != "") {
		lines = append(lines, renderAssistantFooter(it, width, fullFooter, loc, th, st))
	}

	if len(lines) == 0 {
		lines = []string{padLine("", width, st.PanelBG)}
	}
	return lines
}

// renderThinkingBlock draws Crush's subdued ThinkingBox with a tail window
// when collapsed and a "Thought for <duration>" footer once reasoning finishes.
func renderThinkingBlock(it *MessageItem, width int, th theme.Theme, st Styles) []string {
	clean := strings.TrimSpace(ingest.StripControl(it.Thinking))
	if th.IsASCII() {
		clean = sanitizeNonASCII(clean)
	}
	if clean == "" {
		return nil
	}

	barGlyph := "│ "
	ellip := th.Icons.Ellipsis
	if ellip == "" {
		ellip = "..."
	}
	if th.IsASCII() {
		barGlyph = "| "
		ellip = "..."
	}
	barW := lipgloss.Width(barGlyph)
	bodyW := width - barW - 1
	if bodyW < 1 {
		bodyW = 1
	}

	wrapped := wrapPlainLines(clean, bodyW)
	var shown []string
	var hidden int
	if !it.ThinkingExpanded && len(wrapped) > maxCollapsedThinkingHeight+1 {
		hidden = len(wrapped) - maxCollapsedThinkingHeight
		shown = wrapped[len(wrapped)-maxCollapsedThinkingHeight:]
	} else {
		shown = wrapped
	}

	bar := st.ThinkingBar.Render(barGlyph)
	lines := make([]string, 0, len(shown)+2)
	if hidden > 0 {
		hintText := fmt.Sprintf("%s (%d lines hidden)", ellip, hidden)
		lines = append(lines, padLine(bar+st.ThinkingHint.Render(th.Icons.Truncate(hintText, bodyW)), width, st.ThinkingSurface))
	}
	for _, l := range shown {
		lines = append(lines, padLine(bar+st.ThinkingText.Render(l), width, st.ThinkingSurface))
	}

	if !it.ThinkingActive {
		footerLabel := "Thought"
		if it.ThinkingDuration >= 50*time.Millisecond {
			footerLabel = "Thought for " + formatResponseDuration(it.ThinkingDuration)
		}
		lines = append(lines, padLine(st.ThinkingFooter.Render(th.Icons.Truncate(footerLabel, width)), width, st.PanelBG))
	}
	return lines
}

// renderAssistantFooter renders Crush's assistant completion section line:
//   - Split view (compact): ◇ gpt-6.2-sol ───────────────────────
//   - Fullscreen:           ◇ gpt-6.2-sol via OpenAI in 1.4s • 11:42 AM ───────
func renderAssistantFooter(it *MessageItem, width int, fullFooter bool, loc *time.Location, th theme.Theme, st Styles) string {
	icon := "◇"
	ruleGlyph := "─"
	bullet := "•"
	if th.IsASCII() {
		icon = "*"
		ruleGlyph = "-"
		bullet = "-"
	}

	modelName := sanitizeOneLine(it.ModelName)
	provName := sanitizeOneLine(it.ProviderName)
	if th.IsASCII() {
		modelName = sanitizeNonASCII(modelName)
		provName = sanitizeNonASCII(provName)
	}

	var b strings.Builder
	b.WriteString(st.FooterIcon.Render(icon + " "))
	b.WriteString(st.FooterModel.Render(modelName))

	if fullFooter {
		if provName != "" {
			b.WriteString(st.FooterMeta.Render(" via " + provName))
		}
		if it.Duration > 0 {
			b.WriteString(st.FooterMeta.Render(" in " + formatResponseDuration(it.Duration)))
		}
		if !it.CompletedAt.IsZero() {
			if loc == nil {
				loc = time.Local
			}
			stamp := it.CompletedAt.In(loc).Format("3:04 PM")
			b.WriteString(st.FooterMeta.Render(" " + bullet + " " + stamp))
		}
	}

	prefix := b.String()
	pw := lipgloss.Width(prefix)
	if pw >= width {
		return padLine(prefix, width, st.PanelBG)
	}
	rem := width - pw
	if rem >= 3 {
		return prefix + st.PanelBG.Render(" ") + st.FooterRule.Render(strings.Repeat(ruleGlyph, rem-1))
	}
	return padLine(prefix, width, st.PanelBG)
}

func formatResponseDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		ms := d.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		return fmt.Sprintf("%dms", ms)
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	mins := int(d / time.Minute)
	secs := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dm %ds", mins, secs)
}

func renderErrorCard(it *MessageItem, width int, th theme.Theme, st Styles) []string {
	icon := "✗"
	if th.IsASCII() {
		icon = "!"
	}
	summary := sanitizeOneLine(it.ErrText)
	if th.IsASCII() {
		summary = sanitizeNonASCII(summary)
	}

	// Render compact 1-line elevated pill/card; never dumps raw URLs by default.
	pillL, pillR := " ", " "
	if th.IsNoColor() || th.IsTransparent() {
		pillL, pillR = "[", "]"
	}
	summaryW := lipgloss.Width(icon) + 1 + lipgloss.Width(summary)
	if width < 8 || (summaryW <= width && summaryW+lipgloss.Width(pillL)+lipgloss.Width(pillR) > width) {
		pillL, pillR = "", ""
	}
	hintText := ""
	if it.ErrDetail != "" {
		candidate := " [enter]"
		if it.ErrExpanded {
			candidate = " [enter hide]"
		}
		// Keep the full error summary legible first; only append the inline
		// expand cue when both fit without truncating the host/summary.
		if lipgloss.Width(pillL)+summaryW+lipgloss.Width(candidate)+lipgloss.Width(pillR) <= width {
			hintText = candidate
		}
	}

	overhead := lipgloss.Width(pillL) + lipgloss.Width(icon) + 1 + lipgloss.Width(pillR) + lipgloss.Width(hintText)
	avail := width - overhead
	if avail < 1 {
		avail = 1
	}

	shown := th.Icons.Truncate(summary, avail)
	card := st.ErrorSurface.Render(pillL) +
		st.ErrorIcon.Render(icon+" ") +
		st.ErrorSummary.Render(shown)
	if hintText != "" {
		card += st.ErrorHint.Render(hintText)
	}
	card += st.ErrorSurface.Render(pillR)

	lines := []string{padLine(card, width, st.PanelBG)}
	if it.ErrExpanded && it.ErrDetail != "" {
		indent := "  "
		detailW := width - len(indent)
		if detailW < 4 {
			indent = ""
			detailW = width
		}
		detailText := ai.Redact(ingest.StripControl(it.ErrDetail))
		if th.IsASCII() {
			detailText = sanitizeNonASCII(detailText)
		}
		for _, dl := range wrapPlainLines(detailText, detailW) {
			lines = append(lines, padLine(st.ErrorDetail.Render(indent+dl), width, st.PanelBG))
		}
	}
	return lines
}

// renderToolItem renders a compact tool-call pill with a green ✓ (or spinner / ✗),
// e.g. ` ✓ window(22:01:50..52) · 11 logs `.
func renderToolItem(it *MessageItem, width int, th theme.Theme, st Styles, spinFrame int) []string {
	var badge string
	var iconStyle lipgloss.Style
	switch {
	case it.Running:
		badge = spinnerGlyph(spinFrame, th.IsASCII())
		iconStyle = st.ToolIconRunning
	case it.Failed:
		if th.IsASCII() {
			badge = "!"
		} else {
			badge = "✗"
		}
		iconStyle = st.ToolIconFailed
	default:
		if th.IsASCII() {
			badge = "ok"
		} else {
			badge = "✓"
		}
		iconStyle = st.ToolIconDone
	}

	dot := " · "
	if th.IsASCII() {
		dot = " - "
	}

	name := sanitizeOneLine(it.ToolName)
	args := sanitizeOneLine(it.ToolArgs)
	meta := sanitizeOneLine(it.ToolMeta)
	if th.IsASCII() {
		name = sanitizeNonASCII(name)
		args = sanitizeNonASCII(args)
		meta = sanitizeNonASCII(meta)
	}

	callText := name
	if args != "" {
		callText = fmt.Sprintf("%s(%s)", name, args)
	}

	pillL, pillR := " ", " "
	if th.IsNoColor() || th.IsTransparent() {
		pillL, pillR = "(", ")"
	}
	if width < 8 {
		pillL, pillR = "", ""
	}
	innerBudget := width - lipgloss.Width(pillL) - lipgloss.Width(pillR)
	if innerBudget < 4 {
		innerBudget = width
	}

	iconPrefix := badge + " "
	iconW := lipgloss.Width(iconPrefix)
	textBudget := innerBudget - iconW
	if textBudget < 1 {
		textBudget = 1
	}

	var body string
	if meta != "" {
		full := callText + dot + meta
		if lipgloss.Width(full) <= textBudget {
			body = st.ToolName.Render(callText) + st.ToolMeta.Render(dot+meta)
		} else {
			metaPart := dot + meta
			metaW := lipgloss.Width(metaPart)
			if textBudget-metaW >= 6 {
				body = st.ToolName.Render(th.Icons.Truncate(callText, textBudget-metaW)) + st.ToolMeta.Render(metaPart)
			} else {
				body = st.ToolName.Render(th.Icons.Truncate(full, textBudget))
			}
		}
	} else {
		body = st.ToolName.Render(th.Icons.Truncate(callText, textBudget))
	}

	pill := st.ToolSurface.Render(pillL) +
		iconStyle.Render(iconPrefix) +
		body +
		st.ToolSurface.Render(pillR)

	lines := []string{padLine(pill, width, st.PanelBG)}

	if it.Expanded && strings.TrimSpace(it.Content) != "" {
		indent := "  "
		detailW := width - len(indent)
		if detailW < 1 {
			detailW = 1
		}
		detail := ingest.StripControl(it.Content)
		if th.IsASCII() {
			detail = sanitizeNonASCII(detail)
		}
		for _, dl := range wrapPlainLines(detail, detailW) {
			lines = append(lines, padLine(st.ToolDetail.Render(indent+dl), width, st.PanelBG))
		}
	}
	return lines
}

func renderActionItem(it *MessageItem, width int, th theme.Theme, st Styles) []string {
	arrow := th.Icons.Arrow
	if arrow == "" {
		arrow = "->"
	}
	clean := sanitizeOneLine(it.ActionText)
	if th.IsASCII() {
		clean = sanitizeNonASCII(clean)
	}
	pillL, pillR := " ", " "
	if th.IsNoColor() || th.IsTransparent() {
		pillL, pillR = "(", ")"
	}
	if width < 8 {
		pillL, pillR = "", ""
	}
	budget := width - lipgloss.Width(pillL) - lipgloss.Width(pillR)
	if budget < 1 {
		budget = width
	}
	dot := " · "
	if th.IsASCII() {
		dot = " - "
	}
	mainText := fmt.Sprintf("%s %s", arrow, clean)
	var body string
	if it.ActionUndone {
		suffix := dot + "undone"
		sw := lipgloss.Width(suffix)
		if lipgloss.Width(mainText)+sw <= budget {
			body = st.ToolMeta.Render(mainText) + st.ToolMeta.Render(suffix)
		} else if budget-sw >= 6 {
			body = st.ToolMeta.Render(th.Icons.Truncate(mainText, budget-sw)) + st.ToolMeta.Render(suffix)
		} else {
			body = st.ToolMeta.Render(th.Icons.Truncate(mainText+suffix, budget))
		}
	} else {
		body = st.ActionPill.Render(th.Icons.Truncate(mainText, budget))
	}
	pill := st.ToolSurface.Render(pillL) +
		body +
		st.ToolSurface.Render(pillR)
	return []string{padLine(pill, width, st.PanelBG)}
}

func sanitizeOneLine(s string) string {
	clean := ingest.StripControl(s)
	if !strings.ContainsAny(clean, "\r\n\t") {
		return clean
	}
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(clean)
}

func wrapPlainLines(text string, width int) []string {
	if width <= 0 {
		return nil
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	rawLines := strings.Split(text, "\n")
	out := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		if raw == "" {
			out = append(out, "")
			continue
		}
		out = append(out, wrapSingleLine(raw, width)...)
	}
	return out
}

func wrapSingleLine(line string, width int) []string {
	if width <= 0 {
		return []string{""}
	}
	if lipgloss.Width(line) <= width {
		return []string{line}
	}
	words := strings.Fields(line)
	if len(words) == 0 {
		return []string{""}
	}
	var out []string
	var cur strings.Builder
	curW := 0
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
			curW = 0
		}
	}
	for _, w := range words {
		ww := lipgloss.Width(w)
		if ww > width {
			flush()
			out = append(out, hardBreakWord(w, width)...)
			continue
		}
		if curW == 0 {
			cur.WriteString(w)
			curW = ww
			continue
		}
		if curW+1+ww <= width {
			cur.WriteByte(' ')
			cur.WriteString(w)
			curW += 1 + ww
		} else {
			flush()
			cur.WriteString(w)
			curW = ww
		}
	}
	flush()
	return out
}

func hardBreakWord(word string, width int) []string {
	if width <= 0 {
		return []string{""}
	}
	var out []string
	var cur strings.Builder
	curW := 0
	for _, r := range word {
		rs := string(r)
		rw := lipgloss.Width(rs)
		if rw <= 0 {
			rw = 1
		}
		if curW > 0 && curW+rw > width {
			out = append(out, cur.String())
			cur.Reset()
			curW = 0
		}
		cur.WriteRune(r)
		curW += rw
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func padLine(rendered string, width int, surface lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	w := lipgloss.Width(rendered)
	if w > width {
		rendered = lipgloss.NewStyle().MaxWidth(width).TabWidth(1).Render(rendered)
		w = lipgloss.Width(rendered)
	}
	if w < width {
		rendered += surface.Render(strings.Repeat(" ", width-w))
	}
	return rendered
}

func padRenderedLine(rendered string, width int, surface lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	w := lipgloss.Width(rendered)
	if w > width {
		rendered = lipgloss.NewStyle().MaxWidth(width).TabWidth(1).Render(rendered)
		w = lipgloss.Width(rendered)
	}
	if w < width {
		rendered += surface.Render(strings.Repeat(" ", width-w))
	}
	return rendered
}
