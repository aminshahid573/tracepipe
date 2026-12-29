// Package config loads and persists TracePipe's optional user preferences.
//
// TracePipe remains zero-config by default: when no config file exists, or when
// the file is unreadable or contains invalid values, all fields silently fall
// back to their defaults. The file is created only when the user explicitly
// commits a preference change.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultContextRadius is the default number of lines shown on each side of
	// the anchor entry in context view.
	DefaultContextRadius = 5

	// MinContextRadius is the smallest allowed context radius.
	MinContextRadius = 1

	// MaxContextRadius is the largest allowed context radius.
	MaxContextRadius = 25

	configDirName  = "tracepipe"
	configFileName = "config.toml"
	themesDirName  = "themes"
	maxConfigBytes = 1 << 20 // 1 MiB safety cap for reading config.toml
)

// renameConfigFile replaces dst with src during atomic config writes.
// Declared as a package variable so tests can exercise rename failures.
var renameConfigFile = os.Rename

// TimeZone controls how log timestamps are displayed in the main log table.
type TimeZone string

const (
	// TimeZoneLocal renders table timestamps in the host's local time zone.
	TimeZoneLocal TimeZone = "local"

	// TimeZoneUTC renders table timestamps in UTC.
	TimeZoneUTC TimeZone = "utc"
)

// Location returns the *time.Location corresponding to tz.
func (tz TimeZone) Location() *time.Location {
	if tz == TimeZoneUTC {
		return time.UTC
	}
	return time.Local
}

// DisplayName returns the human-readable label shown in the Preferences UI.
func (tz TimeZone) DisplayName() string {
	if tz == TimeZoneUTC {
		return "UTC"
	}
	return "Local"
}

// ParseTimeZone parses a case-insensitive time_zone string ("local" or "utc").
func ParseTimeZone(raw string) (TimeZone, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(TimeZoneLocal):
		return TimeZoneLocal, true
	case string(TimeZoneUTC):
		return TimeZoneUTC, true
	default:
		return TimeZoneLocal, false
	}
}

// AIConfig holds optional persisted AI provider settings stored under the [ai]
// section of config.toml. Plaintext API keys are never accepted or persisted;
// APIKeyEnv must be an "$ENV_VAR" or "${ENV_VAR}" template.
type AIConfig struct {
	Provider  string
	Model     string
	APIKeyEnv string
	BaseURL   string
	RedactSet bool
	Redact    bool
}

// IsEmpty reports whether a has no configured AI settings.
func (a AIConfig) IsEmpty() bool {
	return a.Provider == "" && a.Model == "" && a.APIKeyEnv == "" && a.BaseURL == "" && !a.RedactSet
}

// Normalize returns a sanitized copy of a with invalid provider names,
// plaintext/malformed API key templates, and invalid base URLs cleared.
func (a AIConfig) Normalize() AIConfig {
	var out AIConfig
	if p := NormalizeAIProvider(a.Provider); p != "" {
		out.Provider = p
	}
	if m := sanitizeValue(a.Model); m != "" {
		out.Model = m
	}
	if env := sanitizeValue(a.APIKeyEnv); env != "" && IsValidAPIKeyEnvTemplate(env) {
		out.APIKeyEnv = env
	}
	if u := sanitizeValue(a.BaseURL); u != "" && isValidHTTPURL(u) {
		out.BaseURL = u
	}
	if a.RedactSet {
		out.RedactSet = true
		out.Redact = a.Redact
	}
	return out
}

// NormalizeAIProvider normalizes a supported AI provider identifier, returning
// "" for unsupported values.
func NormalizeAIProvider(raw string) string {
	switch strings.ToLower(sanitizeValue(raw)) {
	case "openai":
		return "openai"
	case "google", "gemini":
		return "google"
	case "anthropic", "claude":
		return "anthropic"
	case "openrouter":
		return "openrouter"
	case "ollama":
		return "ollama"
	case "lmstudio", "lm-studio", "lm_studio":
		return "lmstudio"
	default:
		return ""
	}
}

// IsValidAPIKeyEnvTemplate reports whether raw is a valid "$ENV_VAR" or
// "${ENV_VAR}" environment variable template (rejecting plaintext secrets).
func IsValidAPIKeyEnvTemplate(raw string) bool {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "$") {
		return false
	}
	var name string
	if strings.HasPrefix(s, "${") {
		if !strings.HasSuffix(s, "}") {
			return false
		}
		name = s[2 : len(s)-1]
	} else {
		name = s[1:]
	}
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		letter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		digit := c >= '0' && c <= '9'
		if i == 0 {
			if !letter {
				return false
			}
		} else if !letter && !digit {
			return false
		}
	}
	return true
}

func isValidHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// Config holds persisted user preferences stored in config.toml.
type Config struct {
	Theme         string
	ContextRadius int
	TimeZone      TimeZone
	Transparent   bool
	AI            AIConfig
}

// Default returns TracePipe's zero-config defaults.
func Default() Config {
	return Config{
		Theme:         "",
		ContextRadius: DefaultContextRadius,
		TimeZone:      TimeZoneLocal,
		Transparent:   false,
	}
}

// ClampContextRadius bounds n to [MinContextRadius, MaxContextRadius].
func ClampContextRadius(n int) int {
	if n < MinContextRadius {
		return MinContextRadius
	}
	if n > MaxContextRadius {
		return MaxContextRadius
	}
	return n
}

// Normalize returns a copy of c with invalid or out-of-range fields replaced
// by defaults and control characters stripped from Theme.
func (c Config) Normalize() Config {
	out := Default()
	if clean := sanitizeValue(c.Theme); clean != "" {
		out.Theme = clean
	}
	if c.ContextRadius >= MinContextRadius && c.ContextRadius <= MaxContextRadius {
		out.ContextRadius = c.ContextRadius
	}
	if tz, ok := ParseTimeZone(string(c.TimeZone)); ok {
		out.TimeZone = tz
	}
	out.Transparent = c.Transparent
	out.AI = c.AI.Normalize()
	return out
}

// DefaultPath returns $XDG_CONFIG_HOME/tracepipe/config.toml when
// XDG_CONFIG_HOME is set and non-empty, falling back to
// ~/.config/tracepipe/config.toml.
func DefaultPath() (string, error) {
	return ResolvePath(os.Getenv, os.UserHomeDir)
}

// ResolvePath resolves the config file path using the provided environment and
// home-directory lookups.
func ResolvePath(getenv func(string) string, userHome func() (string, error)) (string, error) {
	dir, err := resolveConfigDir(getenv, userHome)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, configFileName), nil
}

// DefaultThemesDir returns $XDG_CONFIG_HOME/tracepipe/themes when
// XDG_CONFIG_HOME is set and non-empty, falling back to
// ~/.config/tracepipe/themes.
func DefaultThemesDir() (string, error) {
	return ResolveThemesDir(os.Getenv, os.UserHomeDir)
}

// ResolveThemesDir resolves the custom themes directory using the provided
// environment and home-directory lookups.
func ResolveThemesDir(getenv func(string) string, userHome func() (string, error)) (string, error) {
	dir, err := resolveConfigDir(getenv, userHome)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, themesDirName), nil
}

func resolveConfigDir(getenv func(string) string, userHome func() (string, error)) (string, error) {
	if getenv != nil {
		if xdg := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); xdg != "" {
			return filepath.Join(xdg, configDirName), nil
		}
	}
	if userHome == nil {
		return "", errors.New("cannot determine user home directory")
	}
	home, err := userHome()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	home = strings.TrimSpace(home)
	if home == "" {
		return "", errors.New("user home directory is empty")
	}
	return filepath.Join(home, ".config", configDirName), nil
}

// Load reads and parses config.toml from path. Missing, unreadable, corrupt, or
// invalid values fall back silently to Default().
func Load(path string) Config {
	if strings.TrimSpace(path) == "" {
		return Default()
	}
	f, err := os.Open(path)
	if err != nil {
		return Default()
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return Default()
	}

	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil || len(data) > maxConfigBytes {
		return Default()
	}
	return Parse(data)
}

// Parse parses TracePipe's TOML config format (flat top-level keys plus the
// optional [ai] section). Invalid or out-of-range values fall back silently to
// defaults; unknown keys and unknown section headers are ignored.
func Parse(data []byte) Config {
	cfg := Default()
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})

	section := ""
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			header := strings.TrimSpace(stripInlineComment(line))
			if strings.HasPrefix(header, "[") && strings.HasSuffix(header, "]") && !strings.HasPrefix(header, "[[") {
				section = strings.ToLower(strings.TrimSpace(header[1 : len(header)-1]))
			} else {
				section = "__unknown__"
			}
			continue
		}
		if section != "" && section != "ai" {
			continue
		}

		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(stripInlineComment(line[eq+1:]))
		if key == "" || val == "" {
			continue
		}

		if section == "ai" {
			switch key {
			case "provider":
				if s, ok := parseTOMLString(val); ok {
					if p := NormalizeAIProvider(s); p != "" {
						cfg.AI.Provider = p
					}
				}
			case "model":
				if s, ok := parseTOMLString(val); ok {
					if clean := sanitizeValue(s); clean != "" {
						cfg.AI.Model = clean
					}
				}
			case "api_key_env":
				if s, ok := parseTOMLString(val); ok {
					if clean := sanitizeValue(s); clean != "" && IsValidAPIKeyEnvTemplate(clean) {
						cfg.AI.APIKeyEnv = clean
					}
				}
			case "base_url":
				if s, ok := parseTOMLString(val); ok {
					if clean := sanitizeValue(s); clean != "" && isValidHTTPURL(clean) {
						cfg.AI.BaseURL = clean
					}
				}
			case "redact":
				if b, ok := parseTOMLBool(val); ok {
					cfg.AI.RedactSet = true
					cfg.AI.Redact = b
				}
			}
			continue
		}

		switch key {
		case "theme":
			if s, ok := parseTOMLString(val); ok {
				if clean := sanitizeValue(s); clean != "" {
					cfg.Theme = clean
				}
			}
		case "context_radius":
			if n, ok := parseTOMLInt(val); ok {
				if n >= MinContextRadius && n <= MaxContextRadius {
					cfg.ContextRadius = n
				} else {
					cfg.ContextRadius = DefaultContextRadius
				}
			}
		case "time_zone":
			if s, ok := parseTOMLString(val); ok {
				if tz, valid := ParseTimeZone(s); valid {
					cfg.TimeZone = tz
				} else {
					cfg.TimeZone = TimeZoneLocal
				}
			}
		case "transparent":
			if b, ok := parseTOMLBool(val); ok {
				cfg.Transparent = b
			} else {
				cfg.Transparent = false
			}
		}
	}
	return cfg
}

// Format serializes cfg into deterministic TOML. The [ai] section is omitted
// completely when no AI settings are configured.
func Format(cfg Config) []byte {
	n := cfg.Normalize()
	var b strings.Builder
	if n.Theme != "" {
		fmt.Fprintf(&b, "theme = %s\n", strconv.Quote(n.Theme))
	}
	fmt.Fprintf(&b, "context_radius = %d\n", n.ContextRadius)
	fmt.Fprintf(&b, "time_zone = %s\n", strconv.Quote(string(n.TimeZone)))
	fmt.Fprintf(&b, "transparent = %t\n", n.Transparent)
	if !n.AI.IsEmpty() {
		b.WriteString("\n[ai]\n")
		if n.AI.Provider != "" {
			fmt.Fprintf(&b, "provider = %s\n", strconv.Quote(n.AI.Provider))
		}
		if n.AI.Model != "" {
			fmt.Fprintf(&b, "model = %s\n", strconv.Quote(n.AI.Model))
		}
		if n.AI.APIKeyEnv != "" {
			fmt.Fprintf(&b, "api_key_env = %s\n", strconv.Quote(n.AI.APIKeyEnv))
		}
		if n.AI.BaseURL != "" {
			fmt.Fprintf(&b, "base_url = %s\n", strconv.Quote(n.AI.BaseURL))
		}
		if n.AI.RedactSet {
			fmt.Fprintf(&b, "redact = %t\n", n.AI.Redact)
		}
	}
	return []byte(b.String())
}

// Save writes cfg atomically to path using a temp file in the destination
// directory followed by sync, close, and rename. Parent directories are created
// automatically.
func Save(path string, cfg Config) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("config path cannot be empty")
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return fmt.Errorf("config path is a directory: %s", path)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		if tmp != nil {
			_ = tmp.Close()
			tmp = nil
		}
		_ = os.Remove(tmpPath)
	}

	if _, err := tmp.Write(Format(cfg)); err != nil {
		cleanup()
		return fmt.Errorf("write temp config file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync temp config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		tmp = nil
		cleanup()
		return fmt.Errorf("close temp config file: %w", err)
	}
	tmp = nil

	if err := renameConfigFile(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("replace config file: %w", err)
	}
	return nil
}

func stripInlineComment(s string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return s[:i]
		}
	}
	return s
}

func parseTOMLString(val string) (string, bool) {
	if len(val) < 2 {
		return "", false
	}
	if val[0] == '\'' && val[len(val)-1] == '\'' {
		inner := val[1 : len(val)-1]
		if strings.ContainsRune(inner, '\'') {
			return "", false
		}
		return inner, true
	}
	if val[0] == '"' && val[len(val)-1] == '"' {
		s, err := strconv.Unquote(val)
		if err != nil {
			return "", false
		}
		return s, true
	}
	return "", false
}

func parseTOMLInt(val string) (int, bool) {
	if val == "" {
		return 0, false
	}
	// Reject underscores at start/end or doubled, matching TOML integer rules.
	s := val
	sign := ""
	if s[0] == '+' || s[0] == '-' {
		sign = s[:1]
		s = s[1:]
	}
	if s == "" || s[0] == '_' || s[len(s)-1] == '_' || strings.Contains(s, "__") {
		return 0, false
	}
	cleaned := sign + strings.ReplaceAll(s, "_", "")
	n, err := strconv.Atoi(cleaned)
	if err != nil {
		return 0, false
	}
	return n, true
}

func parseTOMLBool(val string) (bool, bool) {
	switch val {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

func sanitizeValue(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}
