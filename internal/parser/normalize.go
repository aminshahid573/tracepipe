package parser

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ingest"
)

// Unix epoch magnitude boundaries for distinguishing Unix seconds,
// milliseconds, and microseconds (positive values only):
//   - 0 < v < 1e11: Unix seconds (1970-01-01 .. 5138-11-16; e.g. zap 1798020001.105)
//   - 1e11 <= v < 1e14: Unix milliseconds (1973-03-03 .. 5138-11-16; e.g. pino 1798020003010)
//   - 1e14 <= v < 1e17: Unix microseconds (1973-03-03 .. 5138-11-16; e.g. journald 1798020003010123)
//   - v <= 0 or v >= 1e17: rejected as out of range for Unix s/ms/µs timestamps.
const (
	unixMilliThreshold = int64(100_000_000_000)         // 1e11
	unixMicroThreshold = int64(100_000_000_000_000)     // 1e14
	unixMicroMax       = int64(100_000_000_000_000_000) // 1e17
)

// Entry is a normalized log record produced from an ingest.Record.
//
// All rendered string fields (Service, Message, TraceID, SpanID, ParentSpanID,
// Stack, Source, and all keys/string values inside Fields) are sanitized of
// control sequences. Raw retains the original untrusted input and must be
// sanitized before rendering or copying to a terminal.
type Entry struct {
	Time         time.Time
	HasTime      bool
	Level        Level
	Service      string
	Message      string
	TraceID      string
	SpanID       string
	ParentSpanID string
	Duration     time.Duration
	HasDuration  bool
	StartTime    time.Time
	HasStartTime bool
	Fields       map[string]any
	IsJSON       bool
	IsLogfmt     bool
	Stack        string
	Raw          string
	// Source is the sanitized origin name (for example, a file path from
	// ingest.FileMerger, or empty for stdin).
	Source    string
	LineNum   int64
	LineCount int
	Truncated bool
}

// HasStructuredFields reports whether e was parsed as a structured log record
// (JSON or logfmt) with normalized key-value Fields.
func (e Entry) HasStructuredFields() bool {
	return e.IsJSON || e.IsLogfmt
}

// ParseRecord parses rec into a normalized Entry.
//
// If rec.Text is a valid JSON object, or is not JSON (does not start with '{')
// and qualifies as a logfmt key=value line, fields are extracted using the
// alias rules in docs/spec.md, with rec.TimeFallback, rec.ServiceFallback, and
// rec.LevelFallback used when the corresponding aliases are absent or invalid.
// If a structured record has no non-empty message across the message aliases,
// Message remains empty (with all parsed data preserved in Fields).
//
// Otherwise, ParseRecord falls back to a raw entry (IsJSON == false,
// IsLogfmt == false, Fields == nil) with Message set to the sanitized rec.Text
// and fallback metadata preserved.
func ParseRecord(rec ingest.Record) Entry {
	entry := Entry{
		Stack:     ingest.StripLineControl(rec.Stack),
		Raw:       rec.Raw,
		Source:    ingest.StripControl(rec.Source),
		LineNum:   rec.LineNum,
		LineCount: rec.LineCount,
		Truncated: rec.Truncated,
	}

	serviceFallback := ingest.StripControl(rec.ServiceFallback)

	levelFallback, hasLevelFallback := parseStringLevel(rec.LevelFallback)

	var fields map[string]any
	if parsed, ok := parseJSONObject(rec.Text); ok {
		entry.IsJSON = true
		fields = parsed
	} else if parsed, ok := parseLogfmtLine(rec.Text); ok {
		entry.IsLogfmt = true
		fields = parsed
	} else {
		entry.Message = ingest.StripControl(rec.Text)
		entry.Service = serviceFallback
		if hasLevelFallback {
			entry.Level = levelFallback
		}
		if rec.HasTimeFallback {
			entry.Time = rec.TimeFallback
			entry.HasTime = true
		}
		return entry
	}

	entry.Fields = fields

	// Time: JSON aliases first, then Kubernetes timestamp fallback.
	if ts, ok := extractTime(fields, timeKeys); ok {
		entry.Time = ts
		entry.HasTime = true
	} else if rec.HasTimeFallback {
		entry.Time = rec.TimeFallback
		entry.HasTime = true
	}

	// Level: JSON aliases first, then klog prefix fallback.
	entry.Level = extractLevel(fields)
	if entry.Level == LevelUnknown && hasLevelFallback {
		entry.Level = levelFallback
	}

	// Message: first non-empty message alias; remains "" if none match.
	entry.Message = extractString(fields, messageKeys)

	// Service: standard aliases, then Bunyan "name" only when Bunyan-shaped,
	// then Docker Compose prefix fallback.
	entry.Service = extractString(fields, serviceKeys)
	if entry.Service == "" && isBunyanShaped(fields) {
		if name, ok := fields["name"].(string); ok && strings.TrimSpace(name) != "" {
			entry.Service = name
		}
	}
	if entry.Service == "" {
		entry.Service = serviceFallback
	}

	// Correlation and span identifiers.
	entry.TraceID = extractID(fields, correlationKeys)
	entry.SpanID = extractID(fields, spanKeys)
	entry.ParentSpanID = extractID(fields, parentSpanKeys)

	// Duration and explicit span start.
	if d, ok := extractDuration(fields); ok {
		entry.Duration = d
		entry.HasDuration = true
	}
	if st, ok := extractTime(fields, startTimeKeys); ok {
		entry.StartTime = st
		entry.HasStartTime = true
	}

	return entry
}

// ParseRecordWithTime parses rec into a normalized Entry and returns its
// resolved timestamp for use as an ingest.RecordTransform with OpenFiles and
// NewFileMerger.
func ParseRecordWithTime(rec ingest.Record) (Entry, time.Time, bool) {
	entry := ParseRecord(rec)
	return entry, entry.Time, entry.HasTime
}

// ParseLine parses a single ingest.Line by stripping recognized prefixes and
// delegating to ParseRecord.
func ParseLine(line ingest.Line) Entry {
	pref := ingest.StripPrefix(line.Text)
	return ParseRecord(ingest.Record{
		Text:            pref.Body,
		Raw:             line.Raw,
		ServiceFallback: pref.Service,
		TimeFallback:    pref.Time,
		HasTimeFallback: pref.HasTime,
		LevelFallback:   pref.Level,
		LineNum:         line.LineNum,
		LineCount:       1,
		Truncated:       line.Truncated,
	})
}

func extractString(fields map[string]any, keys []string) string {
	for _, k := range keys {
		v, ok := LookupField(fields, k)
		if !ok {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func extractID(fields map[string]any, keys []string) string {
	for _, k := range keys {
		v, ok := LookupField(fields, k)
		if !ok {
			continue
		}
		switch val := v.(type) {
		case string:
			if strings.TrimSpace(val) != "" {
				return val
			}
		case json.Number:
			s := val.String()
			if s != "" {
				return s
			}
		}
	}
	return ""
}

func extractLevel(fields map[string]any) Level {
	for _, k := range levelKeys {
		v, ok := LookupField(fields, k)
		if !ok {
			continue
		}
		if k == "PRIORITY" {
			if lvl, ok := parseSyslogPriority(v); ok {
				return lvl
			}
			continue
		}
		if lvl, ok := parseLevelValue(v); ok {
			return lvl
		}
	}
	return LevelUnknown
}

// parseSyslogPriority maps journald/syslog RFC 5424 PRIORITY values ("0".."7"
// or integer 0..7) explicitly without confusing them with pino/Bunyan 10..60:
//   - 0..3 (emerg, alert, crit, err) -> ERROR
//   - 4 (warning)                    -> WARN
//   - 5..6 (notice, info)            -> INFO
//   - 7 (debug)                      -> DEBUG
func parseSyslogPriority(v any) (Level, bool) {
	var code int64
	switch val := v.(type) {
	case string:
		trimmed := strings.TrimSpace(val)
		if len(trimmed) != 1 || trimmed[0] < '0' || trimmed[0] > '7' {
			return LevelUnknown, false
		}
		code = int64(trimmed[0] - '0')
	case json.Number:
		n, ok := jsonNumberInt(val)
		if !ok || n < 0 || n > 7 {
			return LevelUnknown, false
		}
		code = n
	default:
		return LevelUnknown, false
	}

	switch code {
	case 0, 1, 2, 3:
		return LevelError, true
	case 4:
		return LevelWarn, true
	case 5, 6:
		return LevelInfo, true
	case 7:
		return LevelDebug, true
	default:
		return LevelUnknown, false
	}
}

// parseLevelValue normalizes string, numeric, and numeric-string levels.
//
// Numeric-string levels ("10", "20", "30", "40", "50", "60") are mapped
// identically to numeric pino/Bunyan levels so logs whose values were
// stringified upstream still normalize accurately.
func parseLevelValue(v any) (Level, bool) {
	switch val := v.(type) {
	case string:
		return parseStringLevel(val)
	case json.Number:
		return parseNumericLevel(val)
	default:
		return LevelUnknown, false
	}
}

func parseStringLevel(s string) (Level, bool) {
	u := strings.ToUpper(strings.TrimSpace(s))
	if u == "" {
		return LevelUnknown, false
	}
	switch u {
	case "TRACE", "DEBUG", "DBG":
		return LevelDebug, true
	case "INFO", "INF", "INFORMATION":
		return LevelInfo, true
	case "WARN", "WARNING", "WRN":
		return LevelWarn, true
	case "ERROR", "ERR", "FATAL", "FTL", "PANIC", "DPANIC", "CRITICAL", "CRIT", "ALERT", "EMERG", "EMERGENCY":
		return LevelError, true
	case "10", "20":
		return LevelDebug, true
	case "30":
		return LevelInfo, true
	case "40":
		return LevelWarn, true
	case "50", "60":
		return LevelError, true
	default:
		return LevelUnknown, false
	}
}

func parseNumericLevel(v any) (Level, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return LevelUnknown, false
	}
	var code int64
	if n, ok := jsonNumberInt(num); ok {
		code = n
	} else {
		f, err := num.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
			return LevelUnknown, false
		}
		if f < 10 || f > 60 {
			return LevelUnknown, false
		}
		code = int64(f)
	}
	switch code {
	case 10, 20:
		return LevelDebug, true
	case 30:
		return LevelInfo, true
	case 40:
		return LevelWarn, true
	case 50, 60:
		return LevelError, true
	default:
		return LevelUnknown, false
	}
}

// RawTimeField returns the first valid timestamp field key and raw literal
// value from Entry.Fields (matching the alias precedence used during parsing),
// along with whether the raw value was a Unix numeric timestamp (including
// stringified Unix numbers).
//
// When Entry.HasTime is true and RawTimeField returns ok == false, the
// entry's timestamp came from a prefix fallback (such as a Kubernetes RFC 3339
// prefix) rather than a JSON field.
func (e Entry) RawTimeField() (key, raw string, isNumeric, ok bool) {
	if len(e.Fields) == 0 {
		return "", "", false, false
	}
	for _, k := range timeKeys {
		v, exists := LookupField(e.Fields, k)
		if !exists {
			continue
		}
		switch val := v.(type) {
		case string:
			trimmed := strings.TrimSpace(val)
			if trimmed == "" {
				continue
			}
			if _, valid := parseISOTimeString(trimmed); valid {
				return k, trimmed, false, true
			}
			if _, valid := parseUnixNumber(trimmed); valid {
				return k, trimmed, true, true
			}
		case json.Number:
			s := strings.TrimSpace(val.String())
			if _, valid := parseUnixNumber(s); valid {
				return k, s, true, true
			}
		}
	}
	return "", "", false, false
}

func extractTime(fields map[string]any, keys []string) (time.Time, bool) {
	for _, k := range keys {
		v, ok := LookupField(fields, k)
		if !ok {
			continue
		}
		if ts, ok := parseTimeValue(v); ok {
			return ts, true
		}
	}
	return time.Time{}, false
}

func parseTimeValue(v any) (time.Time, bool) {
	switch val := v.(type) {
	case string:
		return parseTimeString(val)
	case json.Number:
		return parseUnixNumber(val.String())
	default:
		return time.Time{}, false
	}
}

var isoLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999 Z07:00",
	"2006-01-02T15:04:05.999999999-0700",
	"2006-01-02 15:04:05.999999999-0700",
	"2006-01-02 15:04:05.999999999 -0700",
	"2006-01-02 15:04:05.999999999 -0700 MST",
	"2006-01-02 15:04:05.999999999 UTC",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999",
}

func parseRFC3339String(s string) (time.Time, bool) {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) < 20 {
		return time.Time{}, false
	}
	ts, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}, false
	}
	return ts, true
}

func parseISOTimeString(trimmed string) (time.Time, bool) {
	if trimmed == "" {
		return time.Time{}, false
	}

	// Support ISO 8601 fractional comma (e.g. "2026-12-23T10:00:00,123Z").
	candidate := trimmed
	if len(candidate) > 19 && candidate[19] == ',' {
		candidate = candidate[:19] + "." + candidate[20:]
	}

	for _, layout := range isoLayouts {
		if ts, err := time.Parse(layout, candidate); err == nil {
			return ts, true
		}
	}
	return time.Time{}, false
}

func parseTimeString(s string) (time.Time, bool) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return time.Time{}, false
	}
	if ts, ok := parseISOTimeString(trimmed); ok {
		return ts, true
	}

	// Fallback for stringified Unix seconds, milliseconds, or microseconds.
	return parseUnixNumber(trimmed)
}

// parseUnixNumber parses a positive Unix timestamp in seconds, milliseconds, or
// microseconds.
//
// Magnitude rule:
//   - 0 < whole < 1e11     -> Unix seconds (with exact fractional nanoseconds when written in decimal)
//   - 1e11 <= whole < 1e14 -> Unix milliseconds (with exact sub-ms nanoseconds when written in decimal)
//   - 1e14 <= whole < 1e17 -> Unix microseconds (with exact sub-µs nanoseconds when written in decimal)
//   - <= 0 or >= 1e17      -> rejected
func parseUnixNumber(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || s[0] == '-' || s[0] == '+' {
		return time.Time{}, false
	}

	// Fast, exact decimal path without float64 rounding drift (handles e.g.
	// zap's 1798020001.105, pino's 1798020003010, and journald's
	// 1798020003010123).
	if !strings.ContainsAny(s, "eE") {
		intPart := s
		fracPart := ""
		if dot := strings.IndexByte(s, '.'); dot >= 0 {
			intPart = s[:dot]
			fracPart = s[dot+1:]
			if intPart == "" || fracPart == "" || strings.ContainsRune(fracPart, '.') {
				return time.Time{}, false
			}
		}
		if !isAllDigits(intPart) || !isAllDigits(fracPart) {
			return time.Time{}, false
		}
		whole, err := strconv.ParseInt(intPart, 10, 64)
		if err != nil {
			return time.Time{}, false
		}
		if whole >= unixMicroMax {
			return time.Time{}, false
		}
		if whole >= unixMicroThreshold {
			sec := whole / 1_000_000
			remUs := whole % 1_000_000
			subNs := parseFracDigits(fracPart, 3) // fractional µs -> ns (up to 3 digits)
			return time.Unix(sec, remUs*int64(time.Microsecond)+subNs).UTC(), true
		}
		if whole >= unixMilliThreshold {
			sec := whole / 1000
			remMs := whole % 1000
			subNs := parseFracDigits(fracPart, 6) // fractional ms -> ns (up to 6 digits)
			return time.Unix(sec, remMs*int64(time.Millisecond)+subNs).UTC(), true
		}
		// Unix seconds: must be strictly positive (reject 0 and 0.0).
		nsec := parseFracDigits(fracPart, 9)
		if whole == 0 && nsec == 0 {
			return time.Time{}, false
		}
		return time.Unix(whole, nsec).UTC(), true
	}

	// Scientific notation fallback (e.g. 1.79802000301e+12 or 1.798020003010123e+15).
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 || f >= float64(unixMicroMax) {
		return time.Time{}, false
	}
	if f >= float64(unixMicroThreshold) {
		us := math.Floor(f)
		usInt := int64(us)
		subNs := int64(math.Round((f - us) * float64(time.Microsecond)))
		return time.Unix(usInt/1_000_000, (usInt%1_000_000)*int64(time.Microsecond)+subNs).UTC(), true
	}
	if f >= float64(unixMilliThreshold) {
		// All integers up to unixMicroThreshold (1e14) are exact in float64 (< 2^53).
		ms := math.Floor(f)
		msInt := int64(ms)
		subNs := int64(math.Round((f - ms) * float64(time.Millisecond)))
		return time.Unix(msInt/1000, (msInt%1000)*int64(time.Millisecond)+subNs).UTC(), true
	}
	sec := int64(math.Floor(f))
	nsec := int64(math.Round((f - float64(sec)) * 1e9))
	return time.Unix(sec, nsec).UTC(), true
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseFracDigits scales fractional decimal digits to `scale` digits (truncating
// beyond `scale` and rounding half-up on the next digit when present).
func parseFracDigits(frac string, scale int) int64 {
	if frac == "" || scale <= 0 {
		return 0
	}
	var val int64
	limit := len(frac)
	if limit > scale {
		limit = scale
	}
	for i := 0; i < limit; i++ {
		val = val*10 + int64(frac[i]-'0')
	}
	for i := limit; i < scale; i++ {
		val *= 10
	}
	if len(frac) > scale && frac[scale] >= '5' {
		val++
	}
	return val
}

func extractDuration(fields map[string]any) (time.Duration, bool) {
	// Explicit millisecond aliases first (left to right).
	for _, k := range durationMsKeys {
		v, ok := LookupField(fields, k)
		if !ok {
			continue
		}
		if d, ok := parseMillisDuration(v); ok {
			return d, true
		}
	}

	// Unit-carrying Go duration strings, or per-logger numeric units where known.
	var detected loggerKind
	checkedLogger := false
	for _, k := range durationKeys {
		v, ok := LookupField(fields, k)
		if !ok {
			continue
		}
		switch val := v.(type) {
		case string:
			if d, ok := parseGoDurationString(val); ok {
				return d, true
			}
		case json.Number:
			if !checkedLogger {
				detected = detectDurationLogger(fields)
				checkedLogger = true
			}
			if d, ok := parseLoggerNumericDuration(val, detected); ok {
				return d, true
			}
		}
	}

	return 0, false
}

func parseMillisDuration(v any) (time.Duration, bool) {
	switch val := v.(type) {
	case json.Number:
		return parseFloatUnitDuration(val.String(), time.Millisecond)
	case string:
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			return 0, false
		}
		if d, ok := parseFloatUnitDuration(trimmed, time.Millisecond); ok {
			return d, true
		}
		return parseGoDurationString(trimmed)
	default:
		return 0, false
	}
}

func parseGoDurationString(s string) (time.Duration, bool) {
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

func parseLoggerNumericDuration(num json.Number, kind loggerKind) (time.Duration, bool) {
	switch kind {
	case loggerZap:
		// zap.NewProductionConfig uses zapcore.SecondsDurationEncoder.
		return parseFloatUnitDuration(num.String(), time.Second)
	case loggerZerolog:
		// zerolog.DurationFieldUnit defaults to time.Millisecond.
		return parseFloatUnitDuration(num.String(), time.Millisecond)
	case loggerSlog:
		// slog.JSONHandler marshals time.Duration as an integer nanosecond count.
		ns, ok := jsonNumberInt(num)
		if !ok || ns < 0 {
			return 0, false
		}
		return time.Duration(ns), true
	default:
		return 0, false
	}
}

func parseFloatUnitDuration(s string, unit time.Duration) (time.Duration, bool) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0, false
	}
	// Exact integer path avoids float64 rounding for large whole counts.
	if !strings.ContainsAny(trimmed, ".eE") {
		n, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil || n < 0 {
			return 0, false
		}
		if unit > 0 && n > math.MaxInt64/int64(unit) {
			return 0, false
		}
		return time.Duration(n) * unit, true
	}

	f, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, false
	}
	ns := math.Round(f * float64(unit))
	if ns < 0 || ns >= float64(math.MaxInt64) {
		return 0, false
	}
	d := time.Duration(ns)
	if d < 0 {
		return 0, false
	}
	return d, true
}
