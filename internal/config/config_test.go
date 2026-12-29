package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolvePath(t *testing.T) {
	t.Run("prefers XDG_CONFIG_HOME when set", func(t *testing.T) {
		got, err := ResolvePath(
			func(k string) string {
				if k == "XDG_CONFIG_HOME" {
					return "/custom/xdg"
				}
				return ""
			},
			func() (string, error) {
				t.Fatal("userHome should not be called when XDG_CONFIG_HOME is set")
				return "", nil
			},
		)
		if err != nil {
			t.Fatalf("ResolvePath err = %v", err)
		}
		want := filepath.Join("/custom/xdg", "tracepipe", "config.toml")
		if got != want {
			t.Fatalf("ResolvePath = %q, want %q", got, want)
		}
	})

	t.Run("falls back to ~/.config/tracepipe/config.toml", func(t *testing.T) {
		got, err := ResolvePath(
			func(string) string { return "   " },
			func() (string, error) { return "/home/tester", nil },
		)
		if err != nil {
			t.Fatalf("ResolvePath err = %v", err)
		}
		want := filepath.Join("/home/tester", ".config", "tracepipe", "config.toml")
		if got != want {
			t.Fatalf("ResolvePath = %q, want %q", got, want)
		}
	})

	t.Run("returns error when home lookup fails", func(t *testing.T) {
		if _, err := ResolvePath(func(string) string { return "" }, func() (string, error) {
			return "", errors.New("no home")
		}); err == nil {
			t.Fatal("expected error when home lookup fails")
		}
	})
}

func TestSaveLoadRoundTripAndAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "tracepipe", "config.toml")

	want := Config{
		Theme:         "gruvbox-dark",
		ContextRadius: 12,
		TimeZone:      TimeZoneUTC,
		Transparent:   true,
	}
	if err := Save(path, want); err != nil {
		t.Fatalf("Save err = %v", err)
	}

	got := Load(path)
	if got != want {
		t.Fatalf("Load() = %+v, want %+v", got, want)
	}

	// Verify no leftover temp files remain in destination directory.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("ReadDir err = %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.toml" {
		t.Fatalf("unexpected files in config dir: %v", entries)
	}

	// Overwrite existing file atomically with updated values and empty theme.
	want2 := Config{
		Theme:         "",
		ContextRadius: 1,
		TimeZone:      TimeZoneLocal,
	}
	if err := Save(path, want2); err != nil {
		t.Fatalf("second Save err = %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile err = %v", err)
	}
	if strings.Contains(string(raw), "theme =") {
		t.Errorf("empty theme should be omitted from TOML:\n%s", raw)
	}
	if got2 := Load(path); got2 != want2 {
		t.Fatalf("second Load() = %+v, want %+v", got2, want2)
	}

	// Deleting the file restores defaults.
	if err := os.Remove(path); err != nil {
		t.Fatalf("Remove err = %v", err)
	}
	if got3 := Load(path); got3 != Default() {
		t.Fatalf("Load after delete = %+v, want Default %+v", got3, Default())
	}
}

func TestSaveAtomicRenameFailurePreservesOriginalAndCleansTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	orig := Config{
		Theme:         "deckard",
		ContextRadius: 8,
		TimeZone:      TimeZoneUTC,
	}
	if err := Save(path, orig); err != nil {
		t.Fatalf("initial Save err = %v", err)
	}

	prevRename := renameConfigFile
	renameConfigFile = func(oldpath, newpath string) error {
		return errors.New("simulated rename failure")
	}
	t.Cleanup(func() { renameConfigFile = prevRename })

	err := Save(path, Config{
		Theme:         "nostromo",
		ContextRadius: 20,
		TimeZone:      TimeZoneLocal,
	})
	if err == nil || !strings.Contains(err.Error(), "simulated rename failure") {
		t.Fatalf("Save err = %v, want simulated rename failure", err)
	}

	// Original file must remain intact.
	if got := Load(path); got != orig {
		t.Fatalf("original file corrupted after failed rename: got %+v, want %+v", got, orig)
	}

	// Temp file must have been removed.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir err = %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.toml" {
		t.Fatalf("temp file leaked after rename failure: %v", entries)
	}
}

func TestSaveErrors(t *testing.T) {
	if err := Save("", Default()); err == nil {
		t.Fatal("Save empty path should fail")
	}
	dir := t.TempDir()
	if err := Save(dir, Default()); err == nil {
		t.Fatal("Save to directory path should fail")
	}
}

func TestLoadMissingUnreadableAndCorruptFallback(t *testing.T) {
	dir := t.TempDir()

	// Missing file.
	if got := Load(filepath.Join(dir, "missing.toml")); got != Default() {
		t.Fatalf("missing file: got %+v, want default", got)
	}

	// Empty path.
	if got := Load(""); got != Default() {
		t.Fatalf("empty path: got %+v, want default", got)
	}

	// Directory path.
	if got := Load(dir); got != Default() {
		t.Fatalf("dir path: got %+v, want default", got)
	}

	// Corrupt/garbage bytes.
	corruptPath := filepath.Join(dir, "corrupt.toml")
	if err := os.WriteFile(corruptPath, []byte("\x00\xff===not toml\ncontext_radius = banana\ntime_zone = 123\ntheme = \"unclosed\n"), 0o600); err != nil {
		t.Fatalf("WriteFile err = %v", err)
	}
	if got := Load(corruptPath); got != Default() {
		t.Fatalf("corrupt file: got %+v, want default", got)
	}

	// Out-of-range context_radius, invalid time_zone, and invalid transparent fall back individually while valid theme loads.
	partialPath := filepath.Join(dir, "partial.toml")
	partial := strings.Join([]string{
		"# user config",
		`theme = 'rose-pine-moon' # inline comment`,
		`context_radius = 999`,
		`time_zone = "mars"`,
		`transparent = "yes"`,
		`unknown_key = "ignored"`,
		`[nested]`,
		`theme = "should-not-override"`,
		`context_radius = 3`,
		`transparent = true`,
	}, "\n")
	if err := os.WriteFile(partialPath, []byte(partial), 0o600); err != nil {
		t.Fatalf("WriteFile err = %v", err)
	}
	got := Load(partialPath)
	want := Config{
		Theme:         "rose-pine-moon",
		ContextRadius: DefaultContextRadius,
		TimeZone:      TimeZoneLocal,
		Transparent:   false,
	}
	if got != want {
		t.Fatalf("partial file: got %+v, want %+v", got, want)
	}

	// Boundary values 1 and 25 + UTF-8 BOM + uppercase UTC + transparent = true.
	boundsPath := filepath.Join(dir, "bounds.toml")
	bom := "\xef\xbb\xbf"
	if err := os.WriteFile(boundsPath, []byte(bom+"context_radius = 25\ntime_zone = \"UTC\"\ntransparent = true # comment\n"), 0o600); err != nil {
		t.Fatalf("WriteFile err = %v", err)
	}
	gotBounds := Load(boundsPath)
	if gotBounds.ContextRadius != 25 || gotBounds.TimeZone != TimeZoneUTC || !gotBounds.Transparent {
		t.Fatalf("bounds file: got %+v, want radius=25 tz=utc transparent=true", gotBounds)
	}

	// Negative / zero context radius falls back to default 5.
	zeroPath := filepath.Join(dir, "zero.toml")
	if err := os.WriteFile(zeroPath, []byte("context_radius = 0\n"), 0o600); err != nil {
		t.Fatalf("WriteFile err = %v", err)
	}
	if gotZero := Load(zeroPath); gotZero.ContextRadius != DefaultContextRadius {
		t.Fatalf("zero radius = %d, want %d", gotZero.ContextRadius, DefaultContextRadius)
	}
}

func TestTimeZoneLocationAndClamp(t *testing.T) {
	if TimeZoneUTC.Location() != time.UTC {
		t.Errorf("TimeZoneUTC.Location() = %v, want UTC", TimeZoneUTC.Location())
	}
	if TimeZoneLocal.Location() != time.Local {
		t.Errorf("TimeZoneLocal.Location() = %v, want Local", TimeZoneLocal.Location())
	}
	if TimeZoneUTC.DisplayName() != "UTC" || TimeZoneLocal.DisplayName() != "Local" {
		t.Errorf("unexpected display names: %q / %q", TimeZoneUTC.DisplayName(), TimeZoneLocal.DisplayName())
	}
	if ClampContextRadius(0) != MinContextRadius || ClampContextRadius(100) != MaxContextRadius || ClampContextRadius(7) != 7 {
		t.Errorf("ClampContextRadius failed")
	}
}

func TestResolveThemesDir(t *testing.T) {
	t.Run("prefers XDG_CONFIG_HOME when set", func(t *testing.T) {
		got, err := ResolveThemesDir(
			func(k string) string {
				if k == "XDG_CONFIG_HOME" {
					return "/custom/xdg"
				}
				return ""
			},
			func() (string, error) {
				t.Fatal("userHome should not be called when XDG_CONFIG_HOME is set")
				return "", nil
			},
		)
		if err != nil {
			t.Fatalf("ResolveThemesDir err = %v", err)
		}
		want := filepath.Join("/custom/xdg", "tracepipe", "themes")
		if got != want {
			t.Fatalf("ResolveThemesDir = %q, want %q", got, want)
		}
	})

	t.Run("falls back to ~/.config/tracepipe/themes", func(t *testing.T) {
		got, err := ResolveThemesDir(
			func(string) string { return "  " },
			func() (string, error) { return "/home/tester", nil },
		)
		if err != nil {
			t.Fatalf("ResolveThemesDir err = %v", err)
		}
		want := filepath.Join("/home/tester", ".config", "tracepipe", "themes")
		if got != want {
			t.Fatalf("ResolveThemesDir = %q, want %q", got, want)
		}
	})

	t.Run("returns error when home lookup fails or is empty", func(t *testing.T) {
		if _, err := ResolveThemesDir(func(string) string { return "" }, func() (string, error) {
			return "", errors.New("no home")
		}); err == nil {
			t.Fatal("expected error when home lookup fails")
		}
		if _, err := ResolveThemesDir(func(string) string { return "" }, func() (string, error) {
			return "   ", nil
		}); err == nil {
			t.Fatal("expected error when home is empty")
		}
	})

	t.Run("DefaultThemesDir honors XDG_CONFIG_HOME env", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		got, err := DefaultThemesDir()
		if err != nil {
			t.Fatalf("DefaultThemesDir err = %v", err)
		}
		want := filepath.Join(dir, "tracepipe", "themes")
		if got != want {
			t.Fatalf("DefaultThemesDir = %q, want %q", got, want)
		}
	})
}

func TestAIConfigPersistenceAndValidation(t *testing.T) {
	t.Run("omits [ai] section when empty", func(t *testing.T) {
		raw := string(Format(Default()))
		if strings.Contains(raw, "[ai]") {
			t.Fatalf("empty AI config should omit [ai] section:\n%s", raw)
		}
	})

	t.Run("round-trips valid [ai] config atomically", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.toml")
		want := Config{
			Theme:         "deckard",
			ContextRadius: 7,
			TimeZone:      TimeZoneUTC,
			Transparent:   true,
			AI: AIConfig{
				Provider:  "openai",
				Model:     "gpt-4.1-mini",
				APIKeyEnv: "$OPENAI_API_KEY",
				BaseURL:   "https://api.openai.com/v1",
				RedactSet: true,
				Redact:    true,
			},
		}
		if err := Save(path, want); err != nil {
			t.Fatalf("Save err = %v", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile err = %v", err)
		}
		if !strings.Contains(string(data), "[ai]") {
			t.Fatalf("expected [ai] section in formatted TOML:\n%s", data)
		}
		got := Load(path)
		if got != want {
			t.Fatalf("Load() = %+v, want %+v", got, want)
		}
	})

	t.Run("rejects plaintext api keys and ignores unknown sections", func(t *testing.T) {
		raw := strings.Join([]string{
			`theme = "nostromo"`,
			`[unknown]`,
			`provider = "openai"`,
			`theme = "ignored"`,
			`[ai]`,
			`provider = "gemini"`,
			`model = "gemini-2.5-flash"`,
			`api_key_env = "sk-plaintext-secret-1234"`,
			`base_url = "ftp://bad.example.com"`,
			`redact = false`,
			`[other]`,
			`provider = "anthropic"`,
			`model = "should-be-ignored"`,
		}, "\n")
		got := Parse([]byte(raw))
		if got.Theme != "nostromo" {
			t.Fatalf("Theme = %q, want nostromo", got.Theme)
		}
		if got.AI.Provider != "google" || got.AI.Model != "gemini-2.5-flash" {
			t.Fatalf("AI provider/model = %q/%q, want google/gemini-2.5-flash", got.AI.Provider, got.AI.Model)
		}
		if got.AI.APIKeyEnv != "" {
			t.Fatalf("plaintext api_key_env should be rejected, got %q", got.AI.APIKeyEnv)
		}
		if got.AI.BaseURL != "" {
			t.Fatalf("non-http base_url should be rejected, got %q", got.AI.BaseURL)
		}
		if !got.AI.RedactSet || got.AI.Redact {
			t.Fatalf("RedactSet/Redact = %v/%v, want true/false", got.AI.RedactSet, got.AI.Redact)
		}

		// Formatting must also strip plaintext keys if set programmatically.
		formatted := string(Format(Config{
			ContextRadius: DefaultContextRadius,
			TimeZone:      TimeZoneLocal,
			AI: AIConfig{
				Provider:  "openai",
				APIKeyEnv: "sk-live-never-persist",
			},
		}))
		if strings.Contains(formatted, "sk-live") || strings.Contains(formatted, "api_key_env") {
			t.Fatalf("Format persisted plaintext api key:\n%s", formatted)
		}
	})
}
