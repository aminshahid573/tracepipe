package filter

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
)

type exprOp uint8

const (
	opColon exprOp = iota // :
	opEq                  // =
	opNeq                 // !=
	opGt                  // >
	opGte                 // >=
	opLt                  // <
	opLte                 // <=
)

func (op exprOp) String() string {
	switch op {
	case opColon:
		return ":"
	case opEq:
		return "="
	case opNeq:
		return "!="
	case opGt:
		return ">"
	case opGte:
		return ">="
	case opLt:
		return "<"
	case opLte:
		return "<="
	default:
		return "?"
	}
}

func (op exprOp) isOrdered() bool {
	return op == opGt || op == opGte || op == opLt || op == opLte
}

type termKind uint8

const (
	termText termKind = iota
	termLevel
	termService
	termDuration
	termMessage
	termTrace
	termSpan
	termParentSpan
	termSource
	termJSONField
)

type exprTerm struct {
	kind    termKind
	op      exprOp
	negated bool

	field   string
	strVal  string
	search  Search
	level   parser.Level
	durVal  time.Duration
	hasDur  bool
	numVal  float64
	hasNum  bool
	boolVal bool
	hasBool bool
	isNull  bool
}

// Expression is a compiled structured filter expression with AND semantics
// across all terms (for example:
// `level:error service:auth status>=500 duration>500ms "payment failed"`).
//
// An empty or whitespace-only expression is inactive (Active() == false) and
// matches every entry.
//
// Expression is immutable after construction and safe to copy by value.
type Expression struct {
	raw   string
	terms []exprTerm
}

// ParseExpression compiles input into an immutable Expression.
//
// Supported syntax (terms are separated by whitespace and combined with AND):
//   - Free-text terms: bare words (`timeout`) or quoted phrases (`"payment failed"`,
//     `'payment failed'` with `\"`, `\'`, `\\` escapes), matched case-insensitively
//     against the sanitized log line (using the same semantics as plain Search).
//   - Canonical field predicates (case-insensitive field names):
//   - level / lvl / severity: normalized level with :, =, !=, >, >=, <, <=
//   - service / svc / app: Entry.Service case-insensitive exact match (:, =, !=)
//   - duration / dur / latency / elapsed: Entry.Duration (Go duration literal)
//     with :, =, !=, >, >=, <, <=
//   - msg / message, trace / trace_id / traceid / request_id, span / span_id /
//     spanid, parent_span / parent_span_id / parentspanid, source:
//     case-insensitive substring for :, exact for = and !=
//   - Arbitrary JSON fields (including dotted/nested paths such as `status`,
//     `http.status`, `user_id`, `duration_ms`):
//   - :, =, != match typed scalar values (numeric, bool, null, case-insensitive
//     string, and scalar array elements); != requires the field to be present.
//   - >, >=, <, <= compare finite numbers or non-negative Go durations.
//   - Optional leading `!` negates any term (`!service:health`, `!"ok"`, `!status>=500`).
//   - Optional whitespace is permitted around comparison operators (`status >= 500`),
//     while `:` binds tightly (`level:error`).
//
// Invalid syntax, unknown levels, invalid numbers/durations, or unsupported
// operators return a non-nil error without panicking.
func ParseExpression(input string) (Expression, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return Expression{}, nil
	}

	p := exprParser{src: trimmed}
	var structured []exprTerm
	var textTerms []exprTerm

	for {
		p.skipSpace()
		if p.eof() {
			break
		}
		term, err := p.parseTerm()
		if err != nil {
			return Expression{}, err
		}
		// Order cheap structured predicates before full-line text scans so
		// MatchEntry short-circuits without sanitizing Raw when possible.
		if term.kind == termText {
			textTerms = append(textTerms, term)
		} else {
			structured = append(structured, term)
		}
	}

	terms := make([]exprTerm, 0, len(structured)+len(textTerms))
	terms = append(terms, structured...)
	terms = append(terms, textTerms...)

	return Expression{
		raw:   trimmed,
		terms: terms,
	}, nil
}

// Active reports whether e contains at least one filter term.
func (e Expression) Active() bool {
	return len(e.terms) > 0
}

// Raw returns the trimmed expression text used to compile e.
func (e Expression) Raw() string {
	return e.raw
}

// TermCount returns the number of compiled terms in e (0 when inactive).
func (e Expression) TermCount() int {
	return len(e.terms)
}

// Equal reports whether e and other were compiled from the same trimmed expression.
func (e Expression) Equal(other Expression) bool {
	return e.raw == other.raw
}

// String returns the trimmed expression text, or "" when inactive.
func (e Expression) String() string {
	return e.raw
}

// MatchEntry implements Matcher. Returns true iff every term in e matches entry.
func (e Expression) MatchEntry(entry parser.Entry) bool {
	if !e.Active() {
		return true
	}
	for i := range e.terms {
		if !e.terms[i].match(entry) {
			return false
		}
	}
	return true
}

func (t exprTerm) match(entry parser.Entry) bool {
	var ok bool
	switch t.kind {
	case termText:
		ok = t.search.MatchEntry(entry)
	case termLevel:
		ok = t.matchLevel(entry.Level)
	case termService:
		ok = t.matchService(entry.Service)
	case termDuration:
		ok = t.matchDuration(entry.Duration, entry.HasDuration)
	case termMessage:
		ok = t.matchStringField(entry.Message)
	case termTrace:
		ok = t.matchStringField(entry.TraceID)
	case termSpan:
		ok = t.matchStringField(entry.SpanID)
	case termParentSpan:
		ok = t.matchStringField(entry.ParentSpanID)
	case termSource:
		ok = t.matchStringField(entry.Source)
	case termJSONField:
		ok = t.matchJSONField(entry.Fields)
	}
	if t.negated {
		return !ok
	}
	return ok
}

func (t exprTerm) matchLevel(lvl parser.Level) bool {
	if lvl == parser.LevelUnknown {
		return false
	}
	switch t.op {
	case opColon, opEq:
		return lvl == t.level
	case opNeq:
		return lvl != t.level
	case opGt:
		return lvl > t.level
	case opGte:
		return lvl >= t.level
	case opLt:
		return lvl < t.level
	case opLte:
		return lvl <= t.level
	default:
		return false
	}
}

func (t exprTerm) matchService(svc string) bool {
	switch t.op {
	case opColon, opEq:
		if t.strVal == "" {
			return svc == ""
		}
		return svc != "" && strings.EqualFold(svc, t.strVal)
	case opNeq:
		if svc == "" {
			return false
		}
		return !strings.EqualFold(svc, t.strVal)
	default:
		return false
	}
}

func (t exprTerm) matchDuration(d time.Duration, hasDur bool) bool {
	if !hasDur {
		return false
	}
	return compareDuration(d, t.op, t.durVal)
}

func (t exprTerm) matchStringField(val string) bool {
	switch t.op {
	case opColon:
		if t.strVal == "" {
			return val == ""
		}
		if val == "" {
			return false
		}
		return t.search.MatchLine(val)
	case opEq:
		if t.strVal == "" {
			return val == ""
		}
		return val != "" && strings.EqualFold(val, t.strVal)
	case opNeq:
		if val == "" {
			return false
		}
		return !strings.EqualFold(val, t.strVal)
	default:
		return false
	}
}

func (t exprTerm) matchJSONField(fields map[string]any) bool {
	if len(fields) == 0 {
		return false
	}
	v, exists := parser.LookupField(fields, t.field)
	if !exists {
		return false
	}

	if t.op.isOrdered() {
		if t.hasNum {
			got, ok := extractNumericValue(v)
			if !ok {
				return false
			}
			return compareFloat(got, t.op, t.numVal)
		}
		if t.hasDur {
			got, ok := extractDurationValue(v)
			if !ok {
				return false
			}
			return compareDuration(got, t.op, t.durVal)
		}
		return false
	}

	matched := t.matchJSONScalar(v, 0)
	if t.op == opNeq {
		return !matched
	}
	return matched
}

func (t exprTerm) matchJSONScalar(v any, depth int) bool {
	if depth >= maxFieldMatchDepth {
		return false
	}
	switch val := v.(type) {
	case nil:
		return t.isNull
	case bool:
		return t.hasBool && val == t.boolVal
	case string:
		return strings.EqualFold(val, t.strVal)
	case json.Number:
		if t.hasNum {
			if got, ok := extractNumericValue(val); ok {
				return got == t.numVal
			}
		}
		return strings.EqualFold(val.String(), t.strVal)
	case int:
		if t.hasNum {
			return float64(val) == t.numVal
		}
		return strconv.Itoa(val) == t.strVal
	case int64:
		if t.hasNum {
			return float64(val) == t.numVal
		}
		return strconv.FormatInt(val, 10) == t.strVal
	case uint64:
		if t.hasNum {
			return float64(val) == t.numVal
		}
		return strconv.FormatUint(val, 10) == t.strVal
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return false
		}
		if t.hasNum {
			return val == t.numVal
		}
		return strings.EqualFold(strconv.FormatFloat(val, 'f', -1, 64), t.strVal)
	case []any:
		for _, elem := range val {
			if t.matchJSONScalar(elem, depth+1) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func compareFloat(a float64, op exprOp, b float64) bool {
	switch op {
	case opGt:
		return a > b
	case opGte:
		return a >= b
	case opLt:
		return a < b
	case opLte:
		return a <= b
	case opColon, opEq:
		return a == b
	case opNeq:
		return a != b
	default:
		return false
	}
}

func compareDuration(a time.Duration, op exprOp, b time.Duration) bool {
	switch op {
	case opColon, opEq:
		return a == b
	case opNeq:
		return a != b
	case opGt:
		return a > b
	case opGte:
		return a >= b
	case opLt:
		return a < b
	case opLte:
		return a <= b
	default:
		return false
	}
}

func extractNumericValue(v any) (float64, bool) {
	switch val := v.(type) {
	case json.Number:
		return parseFiniteFloat(val.String())
	case int:
		return float64(val), true
	case int64:
		return float64(val), true
	case uint64:
		return float64(val), true
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return 0, false
		}
		return val, true
	case string:
		return parseFiniteFloat(val)
	default:
		return 0, false
	}
}

func extractDurationValue(v any) (time.Duration, bool) {
	s, ok := v.(string)
	if !ok {
		return 0, false
	}
	return parseExprDuration(s)
}

func parseFiniteFloat(s string) (float64, bool) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func parseExprDuration(s string) (time.Duration, bool) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0, false
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil || d < 0 {
		return 0, false
	}
	return d, true
}

// ParseLevel parses a level name or alias (e.g. "debug", "dbg", "info", "inf",
// "warn", "warning", "wrn", "error", "err", "fatal", "panic", or numeric
// pino/Bunyan levels 10-60) into a normalized parser.Level.
func ParseLevel(s string) (parser.Level, bool) {
	return parseExprLevel(s)
}

func parseExprLevel(s string) (parser.Level, bool) {
	u := strings.ToUpper(strings.TrimSpace(s))
	switch u {
	case "TRACE", "DEBUG", "DBG", "10", "20":
		return parser.LevelDebug, true
	case "INFO", "INF", "INFORMATION", "30":
		return parser.LevelInfo, true
	case "WARN", "WARNING", "WRN", "40":
		return parser.LevelWarn, true
	case "ERROR", "ERR", "FATAL", "FTL", "PANIC", "DPANIC", "CRITICAL", "CRIT", "ALERT", "EMERG", "EMERGENCY", "50", "60":
		return parser.LevelError, true
	default:
		return parser.LevelUnknown, false
	}
}

func isValidFieldName(s string) bool {
	if s == "" {
		return false
	}
	first := s[0]
	if !((first >= 'A' && first <= 'Z') || (first >= 'a' && first <= 'z') || first == '_' || first == '@') {
		return false
	}
	prevDot := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			if i == 0 || i == len(s)-1 || prevDot {
				return false
			}
			prevDot = true
			continue
		}
		prevDot = false
		if !((c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '_' || c == '-' || c == '@') {
			return false
		}
	}
	return true
}

type exprParser struct {
	src string
	pos int
}

func (p *exprParser) eof() bool {
	return p.pos >= len(p.src)
}

func (p *exprParser) peekByte() byte {
	return p.src[p.pos]
}

func (p *exprParser) isSpaceAt(idx int) bool {
	if idx >= len(p.src) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(p.src[idx:])
	return unicode.IsSpace(r)
}

func (p *exprParser) skipSpace() {
	for !p.eof() {
		r, size := utf8.DecodeRuneInString(p.src[p.pos:])
		if !unicode.IsSpace(r) {
			break
		}
		p.pos += size
	}
}

func (p *exprParser) matchOpAt(idx int, allowColon bool) (exprOp, int, bool) {
	if idx >= len(p.src) {
		return 0, 0, false
	}
	rem := p.src[idx:]
	if len(rem) >= 2 {
		switch rem[:2] {
		case ">=":
			return opGte, 2, true
		case "<=":
			return opLte, 2, true
		case "!=":
			return opNeq, 2, true
		}
	}
	switch rem[0] {
	case '>':
		return opGt, 1, true
	case '<':
		return opLt, 1, true
	case '=':
		return opEq, 1, true
	case ':':
		if allowColon {
			return opColon, 1, true
		}
	}
	return 0, 0, false
}

func (p *exprParser) parseTerm() (exprTerm, error) {
	negated := false
	if p.peekByte() == '!' {
		// Distinguish leading `!=` (missing field name) from negation prefix `!`.
		if p.pos+1 < len(p.src) && p.src[p.pos+1] == '=' {
			return exprTerm{}, fmt.Errorf(`missing field name before "!="`)
		}
		p.pos++
		if p.eof() || p.isSpaceAt(p.pos) {
			return exprTerm{}, fmt.Errorf(`expected term after "!"`)
		}
		if p.peekByte() == '!' {
			return exprTerm{}, fmt.Errorf(`unexpected "!!"`)
		}
		negated = true
	}

	if p.peekByte() == '"' || p.peekByte() == '\'' {
		val, err := p.parseQuotedString()
		if err != nil {
			return exprTerm{}, err
		}
		if !p.eof() && !p.isSpaceAt(p.pos) {
			return exprTerm{}, fmt.Errorf("unexpected character %q after quoted string", sanitizeErrToken(string(p.peekByte())))
		}
		if val == "" {
			return exprTerm{}, fmt.Errorf("empty quoted term")
		}
		return compileTextTerm(val, negated)
	}

	// Leading operator without a left-hand field name.
	if op, _, ok := p.matchOpAt(p.pos, true); ok {
		return exprTerm{}, fmt.Errorf("missing field name before %q", op.String())
	}

	// Scan unquoted token until whitespace, operator, or quote.
	start := p.pos
	for !p.eof() {
		if p.isSpaceAt(p.pos) {
			break
		}
		if _, _, ok := p.matchOpAt(p.pos, true); ok {
			break
		}
		c := p.peekByte()
		if c == '"' || c == '\'' {
			return exprTerm{}, fmt.Errorf("unexpected quote in term %q", sanitizeErrToken(p.src[start:p.pos+1]))
		}
		_, size := utf8.DecodeRuneInString(p.src[p.pos:])
		p.pos += size
	}

	lhs := p.src[start:p.pos]

	// Case 1: Inline operator immediately following lhs (e.g. level:error, status>=500).
	if op, n, ok := p.matchOpAt(p.pos, true); ok {
		if !isValidFieldName(lhs) {
			return exprTerm{}, fmt.Errorf("invalid field name %q", sanitizeErrToken(lhs))
		}
		p.pos += n
		if op != opColon {
			p.skipSpace()
		}
		val, quoted, err := p.parseValue(op)
		if err != nil {
			return exprTerm{}, err
		}
		return compileFieldTerm(lhs, op, val, quoted, negated)
	}

	// Case 2: Optional whitespace followed by a binary comparison operator
	// (e.g. `status >= 500`, `duration > 500ms`, `service != auth`).
	// Colon (`:`) does NOT trigger across whitespace so `foo :bar` fails cleanly
	// on `:bar` rather than silently merging tokens.
	savedPos := p.pos
	p.skipSpace()
	if !p.eof() {
		if op, n, ok := p.matchOpAt(p.pos, false); ok {
			if !isValidFieldName(lhs) {
				return exprTerm{}, fmt.Errorf("invalid field name %q", sanitizeErrToken(lhs))
			}
			p.pos += n
			p.skipSpace()
			val, quoted, err := p.parseValue(op)
			if err != nil {
				return exprTerm{}, err
			}
			return compileFieldTerm(lhs, op, val, quoted, negated)
		}
	}
	p.pos = savedPos

	return compileTextTerm(lhs, negated)
}

func (p *exprParser) parseValue(op exprOp) (val string, quoted bool, err error) {
	if p.eof() || p.isSpaceAt(p.pos) {
		return "", false, fmt.Errorf("missing value after %q", op.String())
	}

	if p.peekByte() == '"' || p.peekByte() == '\'' {
		s, err := p.parseQuotedString()
		if err != nil {
			return "", false, err
		}
		if !p.eof() && !p.isSpaceAt(p.pos) {
			return "", false, fmt.Errorf("unexpected character %q after quoted value", sanitizeErrToken(string(p.peekByte())))
		}
		return s, true, nil
	}

	if badOp, _, ok := p.matchOpAt(p.pos, true); ok {
		return "", false, fmt.Errorf("unexpected operator %q after %q", badOp.String(), op.String())
	}

	start := p.pos
	for !p.eof() {
		if p.isSpaceAt(p.pos) {
			break
		}
		c := p.peekByte()
		if c == '"' || c == '\'' {
			return "", false, fmt.Errorf("unexpected quote in value %q", sanitizeErrToken(p.src[start:p.pos+1]))
		}
		_, size := utf8.DecodeRuneInString(p.src[p.pos:])
		p.pos += size
	}
	return p.src[start:p.pos], false, nil
}

func (p *exprParser) parseQuotedString() (string, error) {
	quote := p.peekByte()
	p.pos++

	var b strings.Builder
	for !p.eof() {
		c := p.peekByte()
		if c == '\\' {
			p.pos++
			if p.eof() {
				return "", fmt.Errorf("unterminated escape sequence")
			}
			esc := p.peekByte()
			p.pos++
			switch esc {
			case '\\', '"', '\'':
				b.WriteByte(esc)
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			default:
				b.WriteByte('\\')
				b.WriteByte(esc)
			}
			continue
		}
		if c == quote {
			p.pos++
			return b.String(), nil
		}
		r, size := utf8.DecodeRuneInString(p.src[p.pos:])
		b.WriteRune(r)
		p.pos += size
	}
	return "", fmt.Errorf("unterminated string")
}

func compileTextTerm(val string, negated bool) (exprTerm, error) {
	s, err := CompileSearch(val, false)
	if err != nil {
		return exprTerm{}, err
	}
	return exprTerm{
		kind:    termText,
		negated: negated,
		strVal:  val,
		search:  s,
	}, nil
}

func compileFieldTerm(field string, op exprOp, val string, quoted bool, negated bool) (exprTerm, error) {
	if val == "" && !quoted {
		return exprTerm{}, fmt.Errorf("missing value after %q", op.String())
	}

	lowerField := strings.ToLower(field)
	switch lowerField {
	case "level", "lvl", "severity":
		lvl, ok := parseExprLevel(val)
		if !ok {
			return exprTerm{}, fmt.Errorf("invalid level %q (use debug, info, warn, error)", sanitizeErrToken(val))
		}
		return exprTerm{
			kind:    termLevel,
			op:      op,
			negated: negated,
			field:   lowerField,
			level:   lvl,
		}, nil

	case "service", "svc", "app":
		if op.isOrdered() {
			return exprTerm{}, fmt.Errorf("operator %q is not supported for field %q", op.String(), sanitizeErrToken(field))
		}
		return exprTerm{
			kind:    termService,
			op:      op,
			negated: negated,
			field:   lowerField,
			strVal:  val,
		}, nil

	case "duration", "dur", "latency", "elapsed":
		d, ok := parseExprDuration(val)
		if !ok {
			return exprTerm{}, fmt.Errorf("invalid duration %q (use e.g. 500ms, 1.5s)", sanitizeErrToken(val))
		}
		return exprTerm{
			kind:    termDuration,
			op:      op,
			negated: negated,
			field:   lowerField,
			durVal:  d,
			hasDur:  true,
		}, nil

	case "msg", "message":
		return compileCanonicalStringTerm(termMessage, field, op, val, negated)
	case "trace", "trace_id", "traceid", "request_id":
		return compileCanonicalStringTerm(termTrace, field, op, val, negated)
	case "span", "span_id", "spanid":
		return compileCanonicalStringTerm(termSpan, field, op, val, negated)
	case "parent_span", "parent_span_id", "parentspanid":
		return compileCanonicalStringTerm(termParentSpan, field, op, val, negated)
	case "source":
		return compileCanonicalStringTerm(termSource, field, op, val, negated)
	}

	// Generic JSON field (including nested dotted paths via parser.LookupField).
	term := exprTerm{
		kind:    termJSONField,
		op:      op,
		negated: negated,
		field:   field,
		strVal:  val,
	}

	if op.isOrdered() {
		if num, ok := parseFiniteFloat(val); ok {
			term.numVal = num
			term.hasNum = true
			return term, nil
		}
		if dur, ok := parseExprDuration(val); ok {
			term.durVal = dur
			term.hasDur = true
			return term, nil
		}
		return exprTerm{}, fmt.Errorf("invalid numeric or duration value %q for operator %q", sanitizeErrToken(val), op.String())
	}

	if num, ok := parseFiniteFloat(val); ok {
		term.numVal = num
		term.hasNum = true
	}
	switch strings.ToLower(val) {
	case "true":
		term.boolVal = true
		term.hasBool = true
	case "false":
		term.boolVal = false
		term.hasBool = true
	case "null":
		term.isNull = true
	}
	return term, nil
}

func compileCanonicalStringTerm(kind termKind, field string, op exprOp, val string, negated bool) (exprTerm, error) {
	if op.isOrdered() {
		return exprTerm{}, fmt.Errorf("operator %q is not supported for field %q", op.String(), sanitizeErrToken(field))
	}
	var s Search
	if op == opColon && val != "" {
		var err error
		s, err = CompileSearch(val, false)
		if err != nil {
			return exprTerm{}, err
		}
	}
	return exprTerm{
		kind:    kind,
		op:      op,
		negated: negated,
		field:   field,
		strVal:  val,
		search:  s,
	}, nil
}

func sanitizeErrToken(s string) string {
	const maxErrTokenBytes = 32
	clean := ingest.StripControl(s)
	if len(clean) <= maxErrTokenBytes {
		return clean
	}

	// Walk rune/cluster boundaries so truncation never splits a multi-byte UTF-8
	// rune or joins-based emoji/combining sequence.
	lastClusterEnd := 0
	lastRuneEnd := 0
	inCluster := false
	prevZWJ := false
	prevRI := false

	for i := 0; i < len(clean); {
		r, size := utf8.DecodeRuneInString(clean[i:])
		if size <= 0 {
			break
		}
		isRI := r >= 0x1F1E6 && r <= 0x1F1FF
		extends := inCluster && (prevZWJ || isClusterExtender(r) || (prevRI && isRI))

		if !extends {
			if i <= maxErrTokenBytes {
				lastClusterEnd = i
			}
			inCluster = true
		}

		next := i + size
		if next > maxErrTokenBytes {
			break
		}
		lastRuneEnd = next
		prevZWJ = r == '\u200d'
		prevRI = isRI && !(prevRI && extends)
		i = next
	}

	cut := lastClusterEnd
	if cut == 0 {
		cut = lastRuneEnd
	}
	return clean[:cut] + "..."
}

func isClusterExtender(r rune) bool {
	if r == '\u200d' || r == '\ufe0e' || r == '\ufe0f' {
		return true
	}
	if r >= 0x1F3FB && r <= 0x1F3FF { // Fitzpatrick emoji skin tone modifiers
		return true
	}
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || unicode.Is(unicode.Me, r)
}
