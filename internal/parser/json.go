package parser

import (
	"encoding/json"
	"io"
	"strings"

	"github.com/aminshahid573/tracepipe/internal/ingest"
)

// parseJSONObject strictly decodes text as a single JSON object.
//
// Non-object JSON values (null, arrays, strings, numbers, booleans), malformed
// JSON, and objects followed by trailing non-whitespace bytes are rejected and
// return (nil, false) so the caller falls back to a raw entry.
//
// Numbers are preserved as json.Number, and all decoded keys and string values
// are recursively sanitized with ingest.StripControl so escapes such as \b,
// \f, \r, or \u001b cannot leave control sequences in parsed fields.
func parseJSONObject(text string) (map[string]any, bool) {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return nil, false
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()

	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, false
	}

	// Reject any trailing tokens or trailing malformed bytes after the object.
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}

	return sanitizeMap(obj), true
}

func sanitizeMap(m map[string]any) map[string]any {
	if len(m) == 0 {
		return m
	}

	// Fast path: sanitize values in place and detect whether any key needs
	// control stripping.
	dirtyKey := false
	for k, v := range m {
		cleanKey := ingest.StripControl(k)
		if cleanKey != k {
			dirtyKey = true
		}
		m[k] = sanitizeValue(v)
	}
	if !dirtyKey {
		return m
	}

	cleaned := make(map[string]any, len(m))
	// Preserve already-clean keys first so a dirty key colliding after
	// stripping cannot clobber a clean key with the same name.
	for k, v := range m {
		if ingest.StripControl(k) == k {
			cleaned[k] = v
		}
	}
	for k, v := range m {
		cleanKey := ingest.StripControl(k)
		if cleanKey != k {
			if _, exists := cleaned[cleanKey]; !exists {
				cleaned[cleanKey] = v
			}
		}
	}
	return cleaned
}

func sanitizeValue(v any) any {
	switch val := v.(type) {
	case string:
		return ingest.StripControl(val)
	case map[string]any:
		return sanitizeMap(val)
	case []any:
		for i, elem := range val {
			val[i] = sanitizeValue(elem)
		}
		return val
	default:
		return v
	}
}
