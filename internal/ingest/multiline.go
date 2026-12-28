package ingest

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

const (
	// DefaultMaxGroupLines is the default maximum number of lines retained in a
	// single multiline record before truncation.
	DefaultMaxGroupLines = 512

	// DefaultMaxGroupBytes is the default maximum byte size retained for the
	// combined Text+Stack (and separately Raw) of a single multiline record.
	DefaultMaxGroupBytes = DefaultMaxLineBytes

	maxComposeServiceLen = 128
	maxPendingBlanks     = 2
)

// Prefix holds fallback metadata stripped from a log line prefix.
type Prefix struct {
	// Body is the line text after stripping recognized prefixes.
	Body string
	// Service is the container/service token from a Docker Compose prefix
	// (e.g. "api-1", kept verbatim rather than stripping replica suffixes).
	Service string
	// Time is the timestamp parsed from a leading Kubernetes RFC 3339 prefix.
	Time time.Time
	// HasTime reports whether a Kubernetes timestamp prefix was found.
	HasTime bool
	// Level is the canonical uppercase severity ("INFO", "WARN", or "ERROR")
	// derived from a recognized klog severity header (I/W/E/F). Because it is
	// mapped to a fixed set of known strings, it is trusted.
	Level string
}

// StripPrefix strips a leading Docker Compose prefix ("api-1 | "), a leading
// Kubernetes RFC 3339 / RFC 3339 Nano timestamp, and/or a klog severity header
// ("I1223 10:00:07.290000       1 leaderelection.go:258] ") from text.
//
// For Docker Compose prefixes, Service keeps the container name verbatim (e.g.
// "api-1"), not a stripped service base name. Only a single separator space
// after "|", after the timestamp, or after "]" is removed so payload
// indentation (such as Python tracebacks) is preserved.
func StripPrefix(text string) Prefix {
	var p Prefix
	body := text

	if svc, rest, ok := stripComposePrefix(body); ok {
		p.Service = svc
		body = rest
	}
	if ts, rest, ok := stripK8sTimestamp(body); ok {
		p.Time = ts
		p.HasTime = true
		body = rest
	}
	if lvl, rest, ok := stripKlogPrefix(body); ok {
		p.Level = lvl
		body = rest
	}

	p.Body = body
	return p
}

func stripComposePrefix(s string) (service, rest string, ok bool) {
	if len(s) == 0 || !isASCIIAlphaNum(s[0]) {
		return "", "", false
	}

	i := 1
	for i < len(s) && i < maxComposeServiceLen && isComposeNameChar(s[i]) {
		i++
	}
	nameEnd := i
	if nameEnd == len(s) || s[i] != ' ' {
		return "", "", false
	}

	for i < len(s) && s[i] == ' ' {
		i++
	}
	if i >= len(s) || s[i] != '|' {
		return "", "", false
	}

	afterPipe := i + 1
	if afterPipe == len(s) {
		return s[:nameEnd], "", true
	}
	if s[afterPipe] != ' ' {
		return "", "", false
	}
	return s[:nameEnd], s[afterPipe+1:], true
}

func stripK8sTimestamp(s string) (ts time.Time, rest string, ok bool) {
	// Shortest RFC 3339 timestamp is 20 bytes: "2006-01-02T15:04:05Z".
	if len(s) < 20 {
		return time.Time{}, "", false
	}
	if !isDigit(s[0]) || !isDigit(s[1]) || !isDigit(s[2]) || !isDigit(s[3]) ||
		s[4] != '-' ||
		!isDigit(s[5]) || !isDigit(s[6]) ||
		s[7] != '-' ||
		!isDigit(s[8]) || !isDigit(s[9]) ||
		s[10] != 'T' ||
		!isDigit(s[11]) || !isDigit(s[12]) ||
		s[13] != ':' ||
		!isDigit(s[14]) || !isDigit(s[15]) ||
		s[16] != ':' ||
		!isDigit(s[17]) || !isDigit(s[18]) {
		return time.Time{}, "", false
	}

	end := strings.IndexByte(s, ' ')
	var token string
	if end < 0 {
		token = s
	} else {
		token = s[:end]
	}
	if len(token) < 20 || len(token) > 35 {
		return time.Time{}, "", false
	}

	parsed, err := time.Parse(time.RFC3339Nano, token)
	if err != nil {
		return time.Time{}, "", false
	}
	if end < 0 {
		return parsed, "", true
	}
	return parsed, s[end+1:], true
}

// stripKlogPrefix parses a standard klog/glog header:
//
//	Lmmdd hh:mm:ss.uuuuuu <spaces><pid> <file>:<line>] <msg>
//
// It maps I->INFO, W->WARN, E->ERROR, F->ERROR and returns everything after
// "] " (or "" for a header-only line ending at "]").
func stripKlogPrefix(s string) (level, rest string, ok bool) {
	// Shortest valid klog header: "I0101 00:00:00.0 1 a:1]" (23 bytes).
	if len(s) < 23 {
		return "", "", false
	}

	switch s[0] {
	case 'I':
		level = "INFO"
	case 'W':
		level = "WARN"
	case 'E', 'F':
		level = "ERROR"
	default:
		return "", "", false
	}

	// mmdd hh:mm:ss.
	if !isDigit(s[1]) || !isDigit(s[2]) || !isDigit(s[3]) || !isDigit(s[4]) ||
		s[5] != ' ' ||
		!isDigit(s[6]) || !isDigit(s[7]) ||
		s[8] != ':' ||
		!isDigit(s[9]) || !isDigit(s[10]) ||
		s[11] != ':' ||
		!isDigit(s[12]) || !isDigit(s[13]) ||
		s[14] != '.' {
		return "", "", false
	}

	month := int(s[1]-'0')*10 + int(s[2]-'0')
	day := int(s[3]-'0')*10 + int(s[4]-'0')
	hour := int(s[6]-'0')*10 + int(s[7]-'0')
	minute := int(s[9]-'0')*10 + int(s[10]-'0')
	second := int(s[12]-'0')*10 + int(s[13]-'0')
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 23 || minute > 59 || second > 59 {
		return "", "", false
	}

	// Fractional seconds: 1..9 digits (standard klog uses 6 digits).
	i := 15
	fracStart := i
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	if fracLen := i - fracStart; fracLen < 1 || fracLen > 9 {
		return "", "", false
	}

	// One or more spaces before thread/PID.
	spaceStart := i
	for i < len(s) && s[i] == ' ' {
		i++
	}
	if i == spaceStart {
		return "", "", false
	}

	// Thread/PID: 1+ digits.
	pidStart := i
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	if i == pidStart {
		return "", "", false
	}

	// One or more spaces before file:line].
	spaceStart = i
	for i < len(s) && s[i] == ' ' {
		i++
	}
	if i == spaceStart {
		return "", "", false
	}

	// Source file:line] with no internal whitespace.
	fileStart := i
	closeIdx := -1
	colonIdx := -1
	for i < len(s) {
		c := s[i]
		if c == ']' {
			closeIdx = i
			break
		}
		if c == ' ' || c == '\t' {
			return "", "", false
		}
		if c == ':' {
			colonIdx = i
		}
		i++
	}
	if closeIdx < 0 || colonIdx <= fileStart || colonIdx == closeIdx-1 {
		return "", "", false
	}
	for j := colonIdx + 1; j < closeIdx; j++ {
		if !isDigit(s[j]) {
			return "", "", false
		}
	}

	after := closeIdx + 1
	if after == len(s) {
		return level, "", true
	}
	if s[after] != ' ' {
		return "", "", false
	}
	return level, s[after+1:], true
}

func isASCIIAlphaNum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isComposeNameChar(c byte) bool {
	return isASCIIAlphaNum(c) || c == '-' || c == '_' || c == '.'
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

// Record is a logical log record produced after prefix stripping and multiline
// grouping.
//
// Text and Stack are derived from Line.Text and are already sanitized of
// control sequences for safe rendering. Raw and Source retain untrusted input
// and must be sanitized before rendering or copying to a terminal.
type Record struct {
	// Text is the control-stripped, prefix-stripped first line of the record.
	Text string
	// Stack holds grouped Go panic, Python traceback, or indented klog
	// continuation lines (control- and prefix-stripped, joined by '\n'). It
	// never duplicates the first line already stored in Text, and leading blank
	// lines before the first non-blank continuation line are omitted from Stack
	// (while still kept in Raw and counted in LineCount). Empty for single-line
	// records.
	Stack string
	// Raw holds the original untrusted raw lines joined by '\n'.
	// Callers must sanitize Raw before rendering or copying to a terminal.
	Raw string
	// Source is the untrusted source identifier (for example, the file path
	// set by FileMerger, or empty for stdin). Callers must sanitize Source
	// before rendering or copying to a terminal.
	Source string
	// ServiceFallback is the container name from a Docker Compose prefix (e.g. "api-1").
	ServiceFallback string
	// TimeFallback is the timestamp from a Kubernetes timestamp prefix.
	TimeFallback time.Time
	// HasTimeFallback reports whether TimeFallback was extracted from a prefix.
	HasTimeFallback bool
	// LevelFallback is the canonical uppercase severity ("INFO", "WARN", or
	// "ERROR") derived from a recognized klog header prefix (I/W/E/F). Because
	// it is mapped to a fixed enum string rather than copied from untrusted
	// input, it is trusted and free of control sequences.
	LevelFallback string
	// LineNum is the 1-based line number of the first line in this record.
	LineNum int64
	// LineCount is the total number of input lines grouped into this record.
	LineCount int
	// Truncated reports whether any input line or the multiline group itself
	// exceeded its line or byte limit.
	Truncated bool
}

type groupState uint8

const (
	groupNone groupState = iota
	groupNormal
	groupKlogContinuation
	groupGoHeader
	groupGoStack
	groupPyTraceback
	groupPyAfterExc
	groupPyChain
)

type bufferedLine struct {
	body      string
	raw       string
	truncated bool
}

type pendingRecord struct {
	text            string
	stack           strings.Builder
	raw             strings.Builder
	serviceFallback string
	timeFallback    time.Time
	hasTimeFallback bool
	levelFallback   string
	lineNum         int64
	lineCount       int
	storedLines     int
	truncated       bool
	hasStack        bool
}

func (p *pendingRecord) toRecord() Record {
	return Record{
		Text:            p.text,
		Stack:           p.stack.String(),
		Raw:             p.raw.String(),
		ServiceFallback: p.serviceFallback,
		TimeFallback:    p.timeFallback,
		HasTimeFallback: p.hasTimeFallback,
		LevelFallback:   p.levelFallback,
		LineNum:         p.lineNum,
		LineCount:       p.lineCount,
		Truncated:       p.truncated,
	}
}

// Grouper strips recognized prefixes and groups Go panics, Python tracebacks,
// and indented klog continuation lines onto their parent log entry (or into
// standalone records when stack traces are orphaned).
//
// Grouper is a synchronous state machine: call Push for each Line and Flush on
// EOF or when a live stream goes idle.
type Grouper struct {
	maxLines      int
	maxBytes      int
	state         groupState
	pending       *pendingRecord
	pendingBlanks []bufferedLine
}

// NewGrouper returns a Grouper with DefaultMaxGroupLines and DefaultMaxGroupBytes.
func NewGrouper() *Grouper {
	return NewGrouperWithLimits(DefaultMaxGroupLines, DefaultMaxGroupBytes)
}

// NewGrouperWithLimits returns a Grouper capping retained lines per record to
// maxLines and retained bytes to maxBytes. Non-positive values use defaults.
func NewGrouperWithLimits(maxLines, maxBytes int) *Grouper {
	if maxLines <= 0 {
		maxLines = DefaultMaxGroupLines
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxGroupBytes
	}
	return &Grouper{
		maxLines: maxLines,
		maxBytes: maxBytes,
	}
}

// Push feeds one Line into the grouper and returns any records completed by
// this line. Blank or whitespace-only lines outside a multiline block flush any
// pending parent record and are skipped.
func (g *Grouper) Push(line Line) []Record {
	pref := StripPrefix(StripLineControl(line.Text))
	body := pref.Body
	// Header-only klog lines ("... file.go:10]") carry a derived Level and
	// must be kept as records rather than skipped as blank lines.
	blank := isBlank(body) && pref.Level == ""

	var out []Record

	// If a pending record exists from a different Compose container (or one side
	// has a Compose prefix and the other does not), do not cross-attach lines.
	if g.pending != nil && g.pending.serviceFallback != pref.Service {
		out = append(out, g.flushPending())
	}

	// A recognized klog header always begins a new log entry and never attaches
	// as a continuation of a previous stack trace or klog block.
	if g.pending != nil && pref.Level != "" {
		out = append(out, g.flushPending())
	}

	switch g.state {
	case groupKlogContinuation:
		if blank {
			out = append(out, g.flushPending())
			return out
		}
		if g.canAttachKlogContinuation(pref, body) {
			g.appendContinuation(body, line.Raw, line.Truncated)
			return out
		}
		out = append(out, g.flushPending())

	case groupGoHeader:
		if blank {
			if len(g.pendingBlanks) < maxPendingBlanks {
				g.pendingBlanks = append(g.pendingBlanks, bufferedLine{
					body:      body,
					raw:       line.Raw,
					truncated: line.Truncated,
				})
				return out
			}
			out = append(out, g.flushPending())
			return out
		}
		if isGoGoroutineHeader(body) || isGoRuntimeStackHeader(body) {
			g.commitPendingBlanks()
			g.appendContinuation(body, line.Raw, line.Truncated)
			g.state = groupGoStack
			return out
		}
		if len(g.pendingBlanks) == 0 && isGoPanicHeaderContinuation(body) {
			g.appendContinuation(body, line.Raw, line.Truncated)
			return out
		}
		if isGoSignalLine(body) {
			g.commitPendingBlanks()
			g.appendContinuation(body, line.Raw, line.Truncated)
			return out
		}
		out = append(out, g.flushPending())

	case groupGoStack:
		if blank {
			if len(g.pendingBlanks) < maxPendingBlanks {
				g.pendingBlanks = append(g.pendingBlanks, bufferedLine{
					body:      body,
					raw:       line.Raw,
					truncated: line.Truncated,
				})
				return out
			}
			out = append(out, g.flushPending())
			return out
		}
		if isGoGoroutineHeader(body) || isGoRuntimeStackHeader(body) {
			g.commitPendingBlanks()
			g.appendContinuation(body, line.Raw, line.Truncated)
			return out
		}
		if len(g.pendingBlanks) == 0 && isGoStackContinuation(body) {
			g.appendContinuation(body, line.Raw, line.Truncated)
			return out
		}
		out = append(out, g.flushPending())

	case groupPyTraceback:
		if blank {
			out = append(out, g.flushPending())
			return out
		}
		if isPythonIndentedLine(body) {
			g.appendContinuation(body, line.Raw, line.Truncated)
			return out
		}
		if isPythonExceptionLine(body) {
			g.appendContinuation(body, line.Raw, line.Truncated)
			g.state = groupPyAfterExc
			return out
		}
		out = append(out, g.flushPending())

	case groupPyAfterExc:
		if blank {
			if len(g.pendingBlanks) < maxPendingBlanks {
				g.pendingBlanks = append(g.pendingBlanks, bufferedLine{
					body:      body,
					raw:       line.Raw,
					truncated: line.Truncated,
				})
				return out
			}
			out = append(out, g.flushPending())
			return out
		}
		if isPythonChainLine(body) {
			g.commitPendingBlanks()
			g.appendContinuation(body, line.Raw, line.Truncated)
			g.state = groupPyChain
			return out
		}
		if len(g.pendingBlanks) == 0 && isPythonIndentedLine(body) {
			g.appendContinuation(body, line.Raw, line.Truncated)
			return out
		}
		out = append(out, g.flushPending())

	case groupPyChain:
		if blank {
			if len(g.pendingBlanks) < maxPendingBlanks {
				g.pendingBlanks = append(g.pendingBlanks, bufferedLine{
					body:      body,
					raw:       line.Raw,
					truncated: line.Truncated,
				})
				return out
			}
			out = append(out, g.flushPending())
			return out
		}
		if isPythonTracebackStart(body) {
			g.commitPendingBlanks()
			g.appendContinuation(body, line.Raw, line.Truncated)
			g.state = groupPyTraceback
			return out
		}
		out = append(out, g.flushPending())
	}

	// At this point g.state is either groupNone or groupNormal.
	if blank {
		if g.pending != nil {
			out = append(out, g.flushPending())
		}
		return out
	}

	// Check whether this line starts a Go panic, Go goroutine stack, or Python
	// traceback that should attach to the pending parent or start an orphan stack.
	if nextState, isStack := stackStartState(body); isStack {
		if g.pending != nil {
			g.appendContinuation(body, line.Raw, line.Truncated)
			g.state = nextState
			return out
		}
		g.startOrphanStack(pref, line, nextState)
		return out
	}

	// Attach generic indented continuation lines only onto a preceding klog
	// entry with non-empty text, avoiding false grouping in mixed streams.
	if g.canAttachKlogContinuation(pref, body) {
		g.appendContinuation(body, line.Raw, line.Truncated)
		g.state = groupKlogContinuation
		return out
	}

	// Regular entry: flush any previous pending entry and start a new one.
	if g.pending != nil {
		out = append(out, g.flushPending())
	}
	g.startNormal(pref, line)
	return out
}

// HasPending reports whether the grouper currently holds an unflushed record.
func (g *Grouper) HasPending() bool {
	return g != nil && g.pending != nil
}

// Flush emits any buffered pending record and resets the grouper state.
// Trailing buffered blank lines that did not lead into a continuation block are
// discarded.
func (g *Grouper) Flush() []Record {
	if g.pending == nil {
		g.pendingBlanks = g.pendingBlanks[:0]
		g.state = groupNone
		return nil
	}
	return []Record{g.flushPending()}
}

func (g *Grouper) flushPending() Record {
	rec := g.pending.toRecord()
	g.pending = nil
	g.pendingBlanks = g.pendingBlanks[:0]
	g.state = groupNone
	return rec
}

func (g *Grouper) startNormal(pref Prefix, line Line) {
	p := &pendingRecord{
		text:            pref.Body,
		serviceFallback: pref.Service,
		timeFallback:    pref.Time,
		hasTimeFallback: pref.HasTime,
		levelFallback:   pref.Level,
		lineNum:         line.LineNum,
		lineCount:       1,
		storedLines:     1,
		truncated:       line.Truncated,
	}
	p.raw.WriteString(line.Raw)
	g.pending = p
	g.state = groupNormal
}

func (g *Grouper) startOrphanStack(pref Prefix, line Line, state groupState) {
	p := &pendingRecord{
		text:            pref.Body,
		serviceFallback: pref.Service,
		timeFallback:    pref.Time,
		hasTimeFallback: pref.HasTime,
		levelFallback:   pref.Level,
		lineNum:         line.LineNum,
		lineCount:       1,
		storedLines:     1,
		truncated:       line.Truncated,
	}
	p.raw.WriteString(line.Raw)
	g.pending = p
	g.state = state
}

func (g *Grouper) commitPendingBlanks() {
	for _, b := range g.pendingBlanks {
		g.appendContinuation(b.body, b.raw, b.truncated)
	}
	g.pendingBlanks = g.pendingBlanks[:0]
}

func (g *Grouper) appendContinuation(body, raw string, truncated bool) {
	p := g.pending
	p.lineCount++
	if truncated {
		p.truncated = true
	}

	if p.storedLines >= g.maxLines {
		p.truncated = true
		return
	}

	// Omit leading blank lines from Stack (e.g. the blank line between an
	// orphan "panic: ..." Text line and "goroutine N [running]:"), while still
	// keeping them in Raw and LineCount.
	skipStack := !p.hasStack && isBlank(body)

	stackAdd := 0
	if !skipStack {
		stackAdd = len(body)
		if p.hasStack {
			stackAdd++ // '\n'
		}
	}
	rawAdd := len(raw) + 1 // '\n'

	if len(p.text)+p.stack.Len()+stackAdd > g.maxBytes || p.raw.Len()+rawAdd > g.maxBytes {
		p.truncated = true
		return
	}

	if !skipStack {
		if p.hasStack {
			p.stack.WriteByte('\n')
		}
		p.stack.WriteString(body)
		p.hasStack = true
	}

	p.raw.WriteByte('\n')
	p.raw.WriteString(raw)
	p.storedLines++
}

func stackStartState(body string) (groupState, bool) {
	if isGoPanicStart(body) {
		return groupGoHeader, true
	}
	if isGoGoroutineHeader(body) {
		return groupGoStack, true
	}
	if isPythonTracebackStart(body) {
		return groupPyTraceback, true
	}
	return groupNone, false
}

func isBlank(s string) bool {
	return strings.TrimSpace(s) == ""
}

func isGoPanicStart(body string) bool {
	return body == "panic:" ||
		strings.HasPrefix(body, "panic: ") ||
		strings.HasPrefix(body, "fatal error: ")
}

func isGoRuntimeStackHeader(body string) bool {
	return strings.TrimRight(body, " \t") == "runtime stack:"
}

func isGoSignalLine(body string) bool {
	trimmed := strings.TrimRight(body, " \t")
	return strings.HasPrefix(trimmed, "[signal ") && strings.HasSuffix(trimmed, "]")
}

func isGoGoroutineHeader(body string) bool {
	const prefix = "goroutine "
	trimmed := strings.TrimRight(body, " \t")
	if !strings.HasPrefix(trimmed, prefix) || !strings.HasSuffix(trimmed, "]:") {
		return false
	}
	i := len(prefix)
	digitStart := i
	for i < len(trimmed) && isDigit(trimmed[i]) {
		i++
	}
	if i == digitStart || i+2 >= len(trimmed) {
		return false
	}
	if trimmed[i] != ' ' || trimmed[i+1] != '[' {
		return false
	}
	// Require non-empty goroutine state between '[' and "]:".
	return i+2 < len(trimmed)-2
}

func isGoPanicHeaderContinuation(body string) bool {
	if isGoPanicStart(body) || isGoSignalLine(body) {
		return true
	}
	if strings.HasPrefix(body, "recovered: ") {
		return true
	}
	if len(body) > 0 && (body[0] == '\t' || strings.HasPrefix(body, "  ")) && !isBlank(body) {
		return true
	}
	return false
}

func isGoStackContinuation(body string) bool {
	if len(body) == 0 {
		return false
	}
	// Tab-indented file:line location (e.g. "\t/app/client.go:84 +0x3c").
	if body[0] == '\t' && !isBlank(body) {
		return true
	}
	if strings.HasPrefix(body, "created by ") {
		return true
	}
	trimmed := strings.TrimRight(body, " \t")
	if strings.HasPrefix(trimmed, "...") && strings.HasSuffix(trimmed, "frames elided...") {
		return true
	}
	return isGoFrameFuncLine(trimmed)
}

func isGoFrameFuncLine(trimmed string) bool {
	if len(trimmed) == 0 || !strings.HasSuffix(trimmed, ")") {
		return false
	}
	first := trimmed[0]
	if first == ' ' || first == '\t' || first == '{' || first == '[' || first == '"' {
		return false
	}
	openIdx := strings.IndexByte(trimmed, '(')
	if openIdx <= 0 {
		return false
	}

	// Symbol prefix before '(' (ignoring generic [...] type arguments) must not
	// contain whitespace and must contain '.' or be "panic".
	bracketDepth := 0
	hasDot := false
	for i := 0; i < openIdx; i++ {
		c := trimmed[i]
		switch c {
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '.':
			hasDot = true
		case ' ', '\t':
			if bracketDepth == 0 {
				return false
			}
		}
	}
	if hasDot {
		return true
	}
	return trimmed[:openIdx] == "panic"
}

func isPythonTracebackStart(body string) bool {
	return strings.TrimRight(body, " \t") == "Traceback (most recent call last):"
}

func isPythonChainLine(body string) bool {
	trimmed := strings.TrimRight(body, " \t")
	return trimmed == "During handling of the above exception, another exception occurred:" ||
		trimmed == "The above exception was the direct cause of the following exception:"
}

func (g *Grouper) canAttachKlogContinuation(pref Prefix, body string) bool {
	if g.pending == nil || g.pending.levelFallback == "" || isBlank(g.pending.text) {
		return false
	}
	if pref.Service != "" || pref.HasTime || pref.Level != "" {
		return false
	}
	if !isIndentedLine(body) {
		return false
	}
	if isJSONObjectLine(body) {
		return false
	}
	if _, isStack := stackStartState(strings.TrimLeft(body, " \t")); isStack {
		return false
	}
	return true
}

func isIndentedLine(body string) bool {
	return len(body) > 0 && (body[0] == ' ' || body[0] == '\t') && !isBlank(body)
}

func isJSONObjectLine(body string) bool {
	trimmed := strings.TrimSpace(body)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return false
	}
	return json.Valid([]byte(trimmed))
}

func isPythonIndentedLine(body string) bool {
	return isIndentedLine(body)
}

func isPythonExceptionLine(body string) bool {
	if len(body) == 0 {
		return false
	}
	if !isIdentStart(body[0]) {
		return false
	}
	i := 1
	for i < len(body) {
		if isIdentContinue(body[i]) {
			i++
			continue
		}
		if body[i] == '.' {
			if i+1 >= len(body) || !isIdentStart(body[i+1]) {
				return false
			}
			i += 2
			continue
		}
		break
	}
	if i == len(body) {
		return true
	}
	return body[i] == ':'
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentContinue(c byte) bool {
	return isIdentStart(c) || isDigit(c)
}

// RecordReader reads logical Records from a LineReader by applying prefix
// stripping and multiline grouping.
type RecordReader struct {
	lr      *LineReader
	grouper *Grouper
	queue   []Record
	err     error
	eof     bool
}

// NewRecordReader returns a RecordReader reading from r with default line and
// multiline grouping limits.
func NewRecordReader(r io.Reader) *RecordReader {
	if r == nil {
		return NewRecordReaderFromLineReader(nil)
	}
	return NewRecordReaderFromLineReader(NewLineReader(r))
}

// NewRecordReaderFromLineReader returns a RecordReader wrapping lr.
func NewRecordReaderFromLineReader(lr *LineReader) *RecordReader {
	return &RecordReader{
		lr:      lr,
		grouper: NewGrouper(),
	}
}

// Next returns the next grouped Record from the stream.
//
// On clean end-of-stream it flushes any remaining buffered record and returns
// io.EOF on the subsequent call. If the underlying LineReader returns a read
// error while a record is buffered, the buffered record is returned first and
// the error is returned on the next call.
func (rr *RecordReader) Next() (Record, error) {
	if rr == nil || rr.lr == nil {
		return Record{}, ErrNilReader
	}

	for {
		if len(rr.queue) > 0 {
			rec := rr.queue[0]
			rr.queue[0] = Record{}
			rr.queue = rr.queue[1:]
			if len(rr.queue) == 0 {
				rr.queue = rr.queue[:0]
			}
			return rec, nil
		}
		if rr.err != nil {
			err := rr.err
			rr.err = nil
			return Record{}, err
		}
		if rr.eof {
			return Record{}, io.EOF
		}

		line, err := rr.lr.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				rr.eof = true
				rr.queue = append(rr.queue, rr.grouper.Flush()...)
				continue
			}
			rr.err = err
			rr.queue = append(rr.queue, rr.grouper.Flush()...)
			continue
		}

		rr.queue = append(rr.queue, rr.grouper.Push(line)...)
	}
}
