package render

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	filterTimeColW  = 12 // "15:04:05.000"
	filterLevelColW = 3  // "DBG", "INF", "WRN", "ERR", "---"
	filterDeltaColW = 7  // "999.9ms" / "12m05s"

	filterDeltaFastThreshold = 50 * time.Millisecond
	filterDeltaSlowThreshold = 500 * time.Millisecond

	maxSanitizeFieldDepth = 32
)

// FilterEntryJSON is a single sanitized JSONL object emitted by
// `tracepipe filter --json` and `tracepipe --no-tui --json`.
type FilterEntryJSON struct {
	Time         string         `json:"time,omitempty"`
	Level        string         `json:"level,omitempty"`
	Service      string         `json:"service,omitempty"`
	TraceID      string         `json:"trace_id,omitempty"`
	SpanID       string         `json:"span_id,omitempty"`
	ParentSpanID string         `json:"parent_span_id,omitempty"`
	DurationMS   *int64         `json:"duration_ms,omitempty"`
	DeltaMS      *int64         `json:"delta_ms,omitempty"`
	Message      string         `json:"message,omitempty"`
	Stack        string         `json:"stack,omitempty"`
	Source       string         `json:"source,omitempty"`
	LineNum      int64          `json:"line_num,omitempty"`
	Truncated    bool           `json:"truncated,omitempty"`
	Fields       map[string]any `json:"fields,omitempty"`
	Raw          string         `json:"raw"`
}

// BuildFilterEntryJSON builds a sanitized FilterEntryJSON from e and its
// inter-entry delta (when hasDelta is true).
func BuildFilterEntryJSON(e parser.Entry, delta time.Duration, hasDelta bool) FilterEntryJSON {
	out := FilterEntryJSON{
		Level:        e.Level.String(),
		Service:      SanitizeInline(e.Service),
		TraceID:      SanitizeInline(e.TraceID),
		SpanID:       SanitizeInline(e.SpanID),
		ParentSpanID: SanitizeInline(e.ParentSpanID),
		Message:      SanitizeInline(e.Message),
		Stack:        SanitizeText(e.Stack),
		Source:       SanitizeInline(e.Source),
		LineNum:      e.LineNum,
		Truncated:    e.Truncated,
		Raw:          ingest.StripLineControl(e.Raw),
	}
	if e.HasTime {
		out.Time = e.Time.Format(time.RFC3339Nano)
	}
	if e.HasDuration {
		ms := durationToMS(e.Duration)
		out.DurationMS = &ms
	}
	if hasDelta {
		ms := durationToMS(delta)
		out.DeltaMS = &ms
	}
	if len(e.Fields) > 0 {
		out.Fields = sanitizeJSONMap(e.Fields, 0)
	}
	return out
}

func sanitizeJSONMap(m map[string]any, depth int) map[string]any {
	if len(m) == 0 || depth >= maxSanitizeFieldDepth {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[SanitizeText(k)] = sanitizeJSONValue(v, depth+1)
	}
	return out
}

func sanitizeJSONValue(v any, depth int) any {
	if depth >= maxSanitizeFieldDepth {
		return nil
	}
	switch val := v.(type) {
	case nil:
		return nil
	case string:
		return SanitizeText(val)
	case json.Number:
		return SanitizeText(val.String())
	case map[string]any:
		return sanitizeJSONMap(val, depth)
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = sanitizeJSONValue(elem, depth+1)
		}
		return out
	default:
		return val
	}
}

type filterColLayout struct {
	timeW      int
	svcW       int
	lvlW       int
	traceW     int
	deltaW     int
	msgW       int
	clipMsg    bool
	totalWidth int
}

func computeFilterColumns(opts Options) filterColLayout {
	// Piped / non-TTY plain output keeps all standard columns and emits full
	// untruncated messages so downstream tools never lose text.
	if !opts.IsTTY {
		return filterColLayout{
			timeW:   filterTimeColW,
			svcW:    12,
			lvlW:    filterLevelColW,
			traceW:  10,
			deltaW:  filterDeltaColW,
			msgW:    0,
			clipMsg: false,
		}
	}

	width := opts.Width
	if width <= 0 {
		width = defaultRenderWidth
	}
	if width < 4 {
		return filterColLayout{msgW: width, clipMsg: true, totalWidth: width}
	}

	c := filterColLayout{
		timeW:      filterTimeColW,
		svcW:       10,
		lvlW:       filterLevelColW,
		traceW:     8,
		deltaW:     filterDeltaColW,
		clipMsg:    true,
		totalWidth: width,
	}

	if width >= 100 {
		extraSvc := (width - 80) / 10
		if extraSvc > 6 {
			extraSvc = 6
		}
		c.svcW += extraSvc
	}
	if width >= 140 {
		c.traceW = 10
	}

	// Progressively drop optional columns on narrow terminals so MESSAGE stays usable.
	if width < 56 {
		c.traceW = 0
	}
	if width < 46 {
		c.deltaW = 0
	}
	if width < 36 {
		c.svcW = 0
	}
	if width < 24 {
		c.timeW = 0
	}
	if width < 10 {
		c.lvlW = 0
	}

	used := 0
	for _, w := range []int{c.timeW, c.svcW, c.lvlW, c.traceW, c.deltaW} {
		if w > 0 {
			used += w + 1
		}
	}
	c.msgW = width - used
	if c.msgW < 0 {
		c.msgW = 0
	}
	return c
}

type filterTermStyles struct {
	plain       bool
	theme       theme.Theme
	header      lipgloss.Style
	time        lipgloss.Style
	lvlDebug    lipgloss.Style
	lvlInfo     lipgloss.Style
	lvlWarn     lipgloss.Style
	lvlError    lipgloss.Style
	lvlUnknown  lipgloss.Style
	trace       lipgloss.Style
	deltaFast   lipgloss.Style
	deltaMedium lipgloss.Style
	deltaSlow   lipgloss.Style
	deltaNeg    lipgloss.Style
	message     lipgloss.Style
}

func makeFilterTermStyles(th theme.Theme) filterTermStyles {
	plain := lipgloss.NewStyle()
	if th.IsNoColor() {
		return filterTermStyles{
			plain:       true,
			theme:       th,
			header:      plain,
			time:        plain,
			lvlDebug:    plain,
			lvlInfo:     plain,
			lvlWarn:     plain,
			lvlError:    plain,
			lvlUnknown:  plain,
			trace:       plain,
			deltaFast:   plain,
			deltaMedium: plain,
			deltaSlow:   plain,
			deltaNeg:    plain,
			message:     plain,
		}
	}
	p := th.Palette
	return filterTermStyles{
		plain:       false,
		theme:       th,
		header:      lipgloss.NewStyle().Bold(true).Foreground(p.FgMoreSubtle),
		time:        lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		lvlDebug:    lipgloss.NewStyle().Foreground(p.FgSubtle),
		lvlInfo:     lipgloss.NewStyle().Foreground(p.Info),
		lvlWarn:     lipgloss.NewStyle().Foreground(p.Warning),
		lvlError:    lipgloss.NewStyle().Bold(true).Foreground(p.Error),
		lvlUnknown:  lipgloss.NewStyle().Foreground(p.FgMostSubtle),
		trace:       lipgloss.NewStyle().Foreground(p.Accent),
		deltaFast:   lipgloss.NewStyle().Foreground(p.Success),
		deltaMedium: lipgloss.NewStyle().Foreground(p.Warning),
		deltaSlow:   lipgloss.NewStyle().Foreground(p.Error),
		deltaNeg:    lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		message:     lipgloss.NewStyle().Foreground(p.FgBase),
	}
}

func (s filterTermStyles) serviceStyle(svc string) lipgloss.Style {
	if s.plain || svc == "" {
		return lipgloss.NewStyle()
	}
	if c := s.theme.ServiceColor(svc); c != nil {
		return lipgloss.NewStyle().Foreground(c)
	}
	return s.message
}

func (s filterTermStyles) traceStyle(id string) lipgloss.Style {
	if s.plain || id == "" {
		return s.trace
	}
	if c := s.theme.TraceColor(id); c != nil {
		return lipgloss.NewStyle().Foreground(c)
	}
	return s.trace
}

func (s filterTermStyles) levelStyle(lvl parser.Level) lipgloss.Style {
	switch lvl {
	case parser.LevelDebug:
		return s.lvlDebug
	case parser.LevelInfo:
		return s.lvlInfo
	case parser.LevelWarn:
		return s.lvlWarn
	case parser.LevelError:
		return s.lvlError
	default:
		return s.lvlUnknown
	}
}

func (s filterTermStyles) deltaStyle(d time.Duration) lipgloss.Style {
	switch {
	case d < 0:
		return s.deltaNeg
	case d < filterDeltaFastThreshold:
		return s.deltaFast
	case d <= filterDeltaSlowThreshold:
		return s.deltaMedium
	default:
		return s.deltaSlow
	}
}

// FilterWriter streams matched log entries to an io.Writer in O(1) memory per
// entry without buffering the stream. Headers for table and Markdown output
// are emitted lazily on the first written entry so zero matches produce empty
// output.
type FilterWriter struct {
	w           io.Writer
	opts        Options
	format      Format
	theme       theme.Theme
	styles      filterTermStyles
	cols        filterColLayout
	loc         *time.Location
	wroteHeader bool
	count       int

	hasPrevTime bool
	prevTime    time.Time
}

// NewFilterWriter creates a streaming FilterWriter configured with opts.
func NewFilterWriter(w io.Writer, opts Options) (*FilterWriter, error) {
	if w == nil {
		return nil, ErrNilWriter
	}
	th := opts.ResolvedTheme()
	loc := opts.Location
	if loc == nil {
		loc = time.Local
	}
	return &FilterWriter{
		w:      w,
		opts:   opts,
		format: opts.EffectiveFormat(),
		theme:  th,
		styles: makeFilterTermStyles(th),
		cols:   computeFilterColumns(opts),
		loc:    loc,
	}, nil
}

// Count returns the number of entries written so far.
func (fw *FilterWriter) Count() int {
	if fw == nil {
		return 0
	}
	return fw.count
}

// WriteEntry computes the inter-entry delta relative to the previously written
// entry (blank on the first row or when either timestamp is missing) and
// writes e immediately.
func (fw *FilterWriter) WriteEntry(e parser.Entry) error {
	var delta time.Duration
	hasDelta := false
	if fw.hasPrevTime && e.HasTime {
		delta = e.Time.Sub(fw.prevTime)
		hasDelta = true
	}
	fw.prevTime = e.Time
	fw.hasPrevTime = e.HasTime
	return fw.WriteEntryWithDelta(e, delta, hasDelta)
}

// WriteEntryWithDelta writes e immediately using the caller-supplied
// inter-entry delta (so `--min-delta` filtering and the rendered DELTA column /
// JSON delta_ms always agree).
func (fw *FilterWriter) WriteEntryWithDelta(e parser.Entry, delta time.Duration, hasDelta bool) error {
	if fw == nil || fw.w == nil {
		return ErrNilWriter
	}

	switch fw.format {
	case FormatJSON:
		if err := WriteJSONLine(fw.w, BuildFilterEntryJSON(e, delta, hasDelta)); err != nil {
			return err
		}
		fw.count++
		return nil

	case FormatMarkdown:
		if !fw.wroteHeader {
			hdr := "| Time | Service | Level | Trace | Delta | Message |\n| --- | --- | --- | --- | --- | --- |\n"
			if _, err := io.WriteString(fw.w, hdr); err != nil {
				return err
			}
			fw.wroteHeader = true
		}
		line := fw.formatMarkdownRow(e, delta, hasDelta)
		if _, err := io.WriteString(fw.w, line); err != nil {
			return err
		}
		fw.count++
		return nil

	default:
		if !fw.wroteHeader {
			hdr := fw.formatTerminalHeader()
			if _, err := io.WriteString(fw.w, hdr); err != nil {
				return err
			}
			fw.wroteHeader = true
		}
		line := fw.formatTerminalRow(e, delta, hasDelta)
		if _, err := io.WriteString(fw.w, line); err != nil {
			return err
		}
		fw.count++
		return nil
	}
}

func (fw *FilterWriter) formatMarkdownRow(e parser.Entry, delta time.Duration, hasDelta bool) string {
	ic := fw.theme.Icons

	timeCell := ""
	if e.HasTime {
		timeCell = e.Time.In(fw.loc).Format("15:04:05.000")
	}
	svcCell := SanitizeMarkdownCell(e.Service)
	lvlCell := e.Level.Short()

	traceCell := ""
	if cleanTrace := SanitizeInline(e.TraceID); cleanTrace != "" {
		traceCell = SanitizeMarkdownCell(ic.FormatTraceID(cleanTrace, 10))
	}

	deltaCell := ""
	if hasDelta {
		deltaCell = formatDuration(delta)
	}

	msgCell := SanitizeMarkdownCell(filterEntryMessage(e))
	return fmt.Sprintf("| %s | %s | %s | %s | %s | %s |\n",
		timeCell, svcCell, lvlCell, traceCell, deltaCell, msgCell)
}

func (fw *FilterWriter) formatTerminalHeader() string {
	ic := fw.theme.Icons
	c := fw.cols

	var b strings.Builder
	needGap := false
	writeCol := func(label string, w int, rightAlign bool) {
		if w <= 0 {
			return
		}
		if needGap {
			b.WriteByte(' ')
		}
		if rightAlign {
			b.WriteString(padLeftIcons(label, w, ic))
		} else {
			b.WriteString(padRightIcons(label, w, ic))
		}
		needGap = true
	}

	writeCol("TIME", c.timeW, false)
	writeCol("SVC", c.svcW, false)
	writeCol("LVL", c.lvlW, false)
	writeCol("TRACE", c.traceW, false)
	writeCol("DELTA", c.deltaW, true)
	if c.clipMsg {
		writeCol("MESSAGE", c.msgW, false)
	} else {
		if needGap {
			b.WriteByte(' ')
		}
		b.WriteString("MESSAGE")
	}

	line := strings.TrimRight(b.String(), " ")
	if fw.styles.plain {
		return SanitizeText(line) + "\n"
	}
	return fw.styles.header.Render(line) + "\n"
}

func (fw *FilterWriter) formatTerminalRow(e parser.Entry, delta time.Duration, hasDelta bool) string {
	ic := fw.theme.Icons
	c := fw.cols
	st := fw.styles

	var b strings.Builder
	needGap := false
	writeCell := func(text string, w int, rightAlign bool, cellStyle lipgloss.Style) {
		if w <= 0 {
			return
		}
		if needGap {
			b.WriteByte(' ')
		}
		var fitted string
		if rightAlign {
			fitted = padLeftIcons(text, w, ic)
		} else {
			fitted = padRightIcons(text, w, ic)
		}
		if st.plain {
			b.WriteString(fitted)
		} else {
			b.WriteString(cellStyle.Render(fitted))
		}
		needGap = true
	}

	if c.timeW > 0 {
		timeStr := ""
		if e.HasTime {
			timeStr = e.Time.In(fw.loc).Format("15:04:05.000")
		}
		writeCell(timeStr, c.timeW, false, st.time)
	}

	if c.svcW > 0 {
		svc := SanitizeInline(e.Service)
		writeCell(svc, c.svcW, false, st.serviceStyle(svc))
	}

	if c.lvlW > 0 {
		writeCell(e.Level.Short(), c.lvlW, false, st.levelStyle(e.Level))
	}

	if c.traceW > 0 {
		if needGap {
			b.WriteByte(' ')
		}
		cleanTrace := SanitizeInline(e.TraceID)
		traceStr, isBadge := ic.FormatTraceBadge(cleanTrace, c.traceW)
		if traceStr == "" {
			b.WriteString(strings.Repeat(" ", c.traceW))
		} else {
			if st.plain {
				b.WriteString(traceStr)
			} else {
				trStyle := st.trace
				if isBadge {
					trStyle = st.traceStyle(cleanTrace)
				}
				b.WriteString(trStyle.Render(traceStr))
			}
			if pad := c.traceW - lipgloss.Width(traceStr); pad > 0 {
				b.WriteString(strings.Repeat(" ", pad))
			}
		}
		needGap = true
	}

	if c.deltaW > 0 {
		deltaStr := ""
		deltaSt := st.deltaNeg
		if hasDelta {
			deltaStr = formatDuration(delta)
			deltaSt = st.deltaStyle(delta)
		}
		writeCell(deltaStr, c.deltaW, true, deltaSt)
	}

	msg := filterEntryMessage(e)
	if c.clipMsg {
		if c.msgW > 0 {
			if needGap {
				b.WriteByte(' ')
			}
			fitted := ic.Truncate(msg, c.msgW)
			if st.plain {
				b.WriteString(fitted)
			} else {
				b.WriteString(st.message.Render(fitted))
			}
		}
	} else {
		if needGap {
			b.WriteByte(' ')
		}
		if st.plain {
			b.WriteString(msg)
		} else {
			b.WriteString(st.message.Render(msg))
		}
	}

	row := b.String()
	if st.plain {
		row = strings.TrimRight(SanitizeText(row), " ")
	}
	return row + "\n"
}

func filterEntryMessage(e parser.Entry) string {
	var msg string
	if e.Message != "" {
		msg = SanitizeInline(e.Message)
	} else if e.Raw != "" {
		firstLine := ingest.StripLineControl(e.Raw)
		if idx := strings.IndexByte(firstLine, '\n'); idx >= 0 {
			firstLine = firstLine[:idx]
		}
		firstLine = strings.TrimSuffix(firstLine, "\r")
		msg = SanitizeInline(firstLine)
	}
	if e.Truncated {
		if msg == "" {
			return "[trunc]"
		}
		return msg + " [trunc]"
	}
	return msg
}
