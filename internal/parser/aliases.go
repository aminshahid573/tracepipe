package parser

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Level is the normalized severity of a log entry.
type Level uint8

const (
	// LevelUnknown indicates that no recognized level was present (for example
	// on raw non-JSON lines or JSON records without a level field).
	LevelUnknown Level = iota
	LevelDebug
	LevelInfo
	LevelWarn
	LevelError
)

// String returns the canonical uppercase name of l, or "" for LevelUnknown.
func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelInfo:
		return "INFO"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	default:
		return ""
	}
}

// Short returns a fixed-width 3-character label for table display.
func (l Level) Short() string {
	switch l {
	case LevelDebug:
		return "DBG"
	case LevelInfo:
		return "INF"
	case LevelWarn:
		return "WRN"
	case LevelError:
		return "ERR"
	default:
		return "---"
	}
}

// Ordered alias lists matching docs/spec.md (first valid match wins, left to right).
var (
	timeKeys = []string{
		"time",
		"ts",
		"timestamp",
		"@timestamp",
		"datetime",
		"__REALTIME_TIMESTAMP",
	}

	levelKeys = []string{
		"level",
		"lvl",
		"severity",
		"log.level",
		"PRIORITY",
	}

	messageKeys = []string{
		"msg",
		"message",
		"event",
		"log.msg",
		"MESSAGE",
	}

	serviceKeys = []string{
		"service",
		"service.name",
		"app",
		"logger",
		"_SYSTEMD_UNIT",
		"SYSLOG_IDENTIFIER",
		"_COMM",
	}

	correlationKeys = []string{
		"trace_id",
		"traceId",
		"request_id",
		"req_id",
		"reqId",
		"correlation_id",
		"x-request-id",
	}

	spanKeys = []string{
		"span_id",
		"spanId",
	}

	parentSpanKeys = []string{
		"parent_span_id",
		"parentSpanId",
	}

	durationMsKeys = []string{
		"duration_ms",
		"latency_ms",
		"elapsed_ms",
	}

	durationKeys = []string{
		"duration",
		"elapsed",
		"latency",
	}

	startTimeKeys = []string{
		"start_time",
		"start",
	}

	builtinAliasKeys = func() map[string]struct{} {
		groups := [][]string{
			timeKeys,
			levelKeys,
			messageKeys,
			serviceKeys,
			correlationKeys,
			spanKeys,
			parentSpanKeys,
			durationMsKeys,
			durationKeys,
		}
		m := make(map[string]struct{}, 48)
		for _, g := range groups {
			for _, k := range g {
				m[k] = struct{}{}
			}
		}
		return m
	}()
)

// IsBuiltinAliasKey reports whether key matches one of TracePipe's canonical
// normalized field aliases already represented by standard table/trace columns
// (time, level, message, service, correlation, span, parent span, or duration).
func IsBuiltinAliasKey(key string) bool {
	if key == "" {
		return false
	}
	_, ok := builtinAliasKeys[key]
	return ok
}

// LookupField returns the value for key in fields. It checks the literal
// top-level key first (supporting flat dotted keys like "service.name" or
// "log.level"), then falls back to traversing nested JSON objects along '.'
// segments (e.g. {"service": {"name": "payments"}}).
func LookupField(fields map[string]any, key string) (any, bool) {
	if len(fields) == 0 || key == "" {
		return nil, false
	}
	if v, ok := fields[key]; ok {
		return v, true
	}
	if !strings.ContainsRune(key, '.') {
		return nil, false
	}

	cur := any(fields)
	rest := key
	for {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if v, exists := m[rest]; exists {
			return v, true
		}
		dot := strings.IndexByte(rest, '.')
		if dot <= 0 || dot == len(rest)-1 {
			return nil, false
		}
		next, exists := m[rest[:dot]]
		if !exists {
			return nil, false
		}
		cur = next
		rest = rest[dot+1:]
	}
}

// isBunyanShaped reports whether fields matches Bunyan's record schema:
// an integer "v" version field, a Bunyan numeric "level" (10..60), and either
// a string "hostname" or an integer "pid".
//
// Used solely to allow Bunyan's "name" field as a service fallback after
// "logger" and before the Compose prefix without misclassifying a generic
// "name" field (such as a user or resource name) as a service.
func isBunyanShaped(fields map[string]any) bool {
	if len(fields) == 0 {
		return false
	}
	vVal, ok := fields["v"]
	if !ok {
		return false
	}
	vInt, ok := jsonNumberInt(vVal)
	if !ok || vInt < 0 {
		return false
	}
	lvlVal, ok := fields["level"]
	if !ok {
		return false
	}
	if _, ok := parseNumericLevel(lvlVal); !ok {
		return false
	}
	if host, ok := fields["hostname"].(string); ok && strings.TrimSpace(host) != "" {
		return true
	}
	if pidVal, ok := fields["pid"]; ok {
		if pid, ok := jsonNumberInt(pidVal); ok && pid >= 0 {
			return true
		}
	}
	return false
}

type loggerKind uint8

const (
	loggerUnknown loggerKind = iota
	loggerZap
	loggerZerolog
	loggerSlog
)

// detectDurationLogger identifies the originating logger when a record uses a
// known schema whose numeric duration/elapsed/latency unit is well-defined:
//
//   - zap: "ts" numeric epoch + lowercase "level" + "msg" + ("caller" or "logger")
//     -> zap.NewProductionConfig encodes zap.Duration as float64 seconds.
//   - zerolog: lowercase "level" (zerolog set, excluding "warning") + "time" +
//     "message" (and no "msg") -> zerolog.DurationFieldUnit defaults to ms.
//   - slog: RFC 3339 "time" string + uppercase "level" + "msg" (and no "ts",
//     "message", or "v") -> slog.JSONHandler encodes time.Duration as int64 ns.
//
// Ambiguous records (including generic JSON, logrus, pino, and Bunyan) return
// loggerUnknown so numeric duration/elapsed/latency values are ignored rather
// than guessed.
func detectDurationLogger(fields map[string]any) loggerKind {
	if len(fields) == 0 {
		return loggerUnknown
	}

	// Zap: numeric ts + lowercase level + msg + (caller or logger).
	if tsVal, ok := fields["ts"]; ok {
		if _, isNum := tsVal.(json.Number); isNum {
			if lvl, ok := fields["level"].(string); ok && isZapLevel(lvl) {
				if _, hasMsg := fields["msg"].(string); hasMsg {
					_, hasCaller := fields["caller"].(string)
					_, hasLogger := fields["logger"].(string)
					if hasCaller || hasLogger {
						return loggerZap
					}
				}
			}
		}
	}

	// Zerolog: lowercase level + time + message (without msg).
	if _, hasMsg := fields["msg"]; !hasMsg {
		if _, hasMessage := fields["message"].(string); hasMessage {
			if _, hasTime := fields["time"]; hasTime {
				if lvl, ok := fields["level"].(string); ok && isZerologLevel(lvl) {
					return loggerZerolog
				}
			}
		}
	}

	// Slog: RFC 3339 time string + uppercase level + msg (no ts/message/v).
	if _, hasTS := fields["ts"]; !hasTS {
		if _, hasMessage := fields["message"]; !hasMessage {
			if _, hasV := fields["v"]; !hasV {
				if timeStr, ok := fields["time"].(string); ok {
					if _, ok := parseRFC3339String(timeStr); ok {
						if lvl, ok := fields["level"].(string); ok && isSlogLevel(lvl) {
							if _, hasMsg := fields["msg"].(string); hasMsg {
								return loggerSlog
							}
						}
					}
				}
			}
		}
	}

	return loggerUnknown
}

func isZapLevel(s string) bool {
	switch s {
	case "debug", "info", "warn", "error", "dpanic", "panic", "fatal":
		return true
	default:
		return false
	}
}

func isZerologLevel(s string) bool {
	switch s {
	case "trace", "debug", "info", "warn", "error", "fatal", "panic":
		return true
	default:
		return false
	}
}

func isSlogLevel(s string) bool {
	switch s {
	case "DEBUG", "INFO", "WARN", "ERROR":
		return true
	default:
		return false
	}
}

// jsonNumberInt parses v as an exact base-10 integer json.Number (no decimal
// point or exponent).
func jsonNumberInt(v any) (int64, bool) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	s := num.String()
	if strings.ContainsAny(s, ".eE") {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}
