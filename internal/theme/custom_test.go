package theme

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

func TestParseHexColorAndFormatHexColor(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"#abc", "#AABBCC"},
		{"  #0f9  ", "#00FF99"},
		{"#123456", "#123456"},
		{"#ff00aa", "#FF00AA"},
		{"#000", "#000000"},
		{"#FFF", "#FFFFFF"},
	}
	for _, tc := range valid {
		c, norm, err := ParseHexColor(tc.in)
		if err != nil {
			t.Fatalf("ParseHexColor(%q) err = %v", tc.in, err)
		}
		if norm != tc.want {
			t.Errorf("ParseHexColor(%q) norm = %q, want %q", tc.in, norm, tc.want)
		}
		if got := FormatHexColor(c); got != tc.want {
			t.Errorf("FormatHexColor(ParseHexColor(%q)) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"123456",
		"#",
		"#12",
		"#1234",
		"#12345",
		"#1234567",
		"#12345678",
		"#gggggg",
		"#zzz",
		"red",
		"rgb(1,2,3)",
	}
	for _, raw := range invalid {
		if _, _, err := ParseHexColor(raw); err == nil {
			t.Errorf("ParseHexColor(%q) succeeded, want error", raw)
		}
	}

	if got := FormatHexColor(nil); got != "" {
		t.Errorf("FormatHexColor(nil) = %q, want empty", got)
	}
}

func TestValidateCustomNameAndBuiltinCollisions(t *testing.T) {
	for _, good := range []string{"a", "my-theme", "ocean_2026", "solar-dark_1", "0123"} {
		if err := ValidateCustomName(good); err != nil {
			t.Errorf("ValidateCustomName(%q) = %v, want nil", good, err)
		}
	}

	for _, builtin := range append(BuiltinNames(), "no-color", "nocolor") {
		if !IsBuiltin(builtin) {
			t.Errorf("IsBuiltin(%q) = false, want true", builtin)
		}
		if err := ValidateCustomName(builtin); err == nil {
			t.Errorf("ValidateCustomName(%q) succeeded, want built-in collision error", builtin)
		}
	}

	for _, bad := range []string{
		"",
		"MyTheme",
		"-leading",
		"trailing-",
		"_leading",
		"trailing_",
		"double--dash",
		"mixed-_sep",
		"has space",
		"../escape",
		"dir/name",
		strings.Repeat("a", maxCustomThemeNameLen+1),
	} {
		if err := ValidateCustomName(bad); err == nil {
			t.Errorf("ValidateCustomName(%q) succeeded, want error", bad)
		}
	}
}

func TestParseCustomTOMLFallbackValidationAndRoundTrip(t *testing.T) {
	t.Run("partial TOML fills missing roles from tracepipe-conduit without base inheritance", func(t *testing.T) {
		toml := strings.Join([]string{
			`# Partial theme; base key is ignored (no inheritance/merge logic)`,
			`base = "gruvbox-dark"`,
			`display_name = "Ocean\x1b[31m Night"`,
			`primary = "#0af" # shorthand hex`,
			`bg_base = "#101820"`,
			`unknown_field = "ignored"`,
		}, "\n")
		pal, err := ParseCustomTOML("ocean-night", []byte(toml))
		if err != nil {
			t.Fatalf("ParseCustomTOML err = %v", err)
		}
		if pal.Name != "ocean-night" || !pal.Custom || pal.NoColor {
			t.Fatalf("unexpected palette metadata: %+v", pal)
		}
		if pal.DisplayName != "Ocean Night" {
			t.Errorf("DisplayName = %q, want %q (ANSI stripped)", pal.DisplayName, "Ocean Night")
		}
		if !pal.IsDark {
			t.Error("expected IsDark=true inferred from dark bg_base #101820")
		}
		if FormatHexColor(pal.Primary) != "#00AAFF" {
			t.Errorf("Primary = %s, want #00AAFF", FormatHexColor(pal.Primary))
		}
		if FormatHexColor(pal.BgBase) != "#101820" {
			t.Errorf("BgBase = %s, want #101820", FormatHexColor(pal.BgBase))
		}

		// Unspecified roles fall back to tracepipe-conduit defaults (NOT gruvbox-dark).
		base := tracepipeConduitPalette()
		if FormatHexColor(pal.Secondary) != FormatHexColor(base.Secondary) {
			t.Errorf("Secondary = %s, want tracepipe-conduit default %s", FormatHexColor(pal.Secondary), FormatHexColor(base.Secondary))
		}
		if FormatHexColor(pal.Success) != FormatHexColor(base.Success) {
			t.Errorf("Success = %s, want tracepipe-conduit default %s", FormatHexColor(pal.Success), FormatHexColor(base.Success))
		}

		// Round-trip through FormatCustomTOML -> ParseCustomTOML preserves all 20 roles.
		formatted := FormatCustomTOML(pal)
		roundTripped, err := ParseCustomTOML("ocean-night", formatted)
		if err != nil {
			t.Fatalf("round-trip ParseCustomTOML err = %v\n%s", err, formatted)
		}
		for _, spec := range RoleSpecs() {
			if got, want := FormatHexColor(spec.Get(roundTripped)), FormatHexColor(spec.Get(pal)); got != want {
				t.Errorf("round-trip role %s = %s, want %s", spec.Key, got, want)
			}
		}
	})

	t.Run("light bg_base infers IsDark=false and single-quoted TOML strings work", func(t *testing.T) {
		toml := "\xef\xbb\xbfbg_base = '#FAF4ED'\nprimary = '#123456'\n"
		pal, err := ParseCustomTOML("paper", []byte(toml))
		if err != nil {
			t.Fatalf("ParseCustomTOML err = %v", err)
		}
		if pal.IsDark {
			t.Error("expected IsDark=false for light bg_base #FAF4ED")
		}
	})

	t.Run("invalid hex, bad syntax, sections, and builtin collisions fail cleanly", func(t *testing.T) {
		badCases := []struct {
			name string
			slug string
			body string
		}{
			{"bad hex", "bad-hex", `primary = "not-a-color"`},
			{"short hex", "short-hex", `primary = "#12"`},
			{"unquoted hex", "unquoted", `primary = #123456`},
			{"malformed line", "garbage", `{{{not toml}}}`},
			{"toml section", "sectioned", "[colors]\nprimary = \"#112233\"\n"},
			{"bad is_dark", "bad-bool", `is_dark = "yes"`},
			{"builtin collision", "deckard", `primary = "#112233"`},
			{"no-color collision", "no-color", `primary = "#112233"`},
			{"invalid slug", "Bad Name", `primary = "#112233"`},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := ParseCustomTOML(tc.slug, []byte(tc.body)); err == nil {
					t.Fatalf("ParseCustomTOML(%q) succeeded, want error", tc.slug)
				}
			})
		}
	})
}

func TestLoadCustomSaveCustomDeleteCustomAndAtomicWrite(t *testing.T) {
	if got := LoadCustom(""); len(got) != 0 {
		t.Fatalf("LoadCustom(empty) = %d, want 0", len(got))
	}
	if got := LoadCustom(filepath.Join(t.TempDir(), "does-not-exist")); len(got) != 0 {
		t.Fatalf("LoadCustom(missing) = %d, want 0", len(got))
	}

	dir := t.TempDir()

	// Valid custom themes (one full, one partial).
	if err := os.WriteFile(filepath.Join(dir, "zeta.toml"), []byte("primary = \"#112233\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "alpha.toml"), []byte("primary = \"#abc\"\naccent = \"#445566\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Files that MUST be ignored cleanly:
	// 1. Bad hex value
	if err := os.WriteFile(filepath.Join(dir, "bad-hex.toml"), []byte("primary = \"nope\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 2. Malformed syntax
	if err := os.WriteFile(filepath.Join(dir, "corrupt.toml"), []byte("not valid toml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 3. Built-in name collisions
	if err := os.WriteFile(filepath.Join(dir, "gruvbox-dark.toml"), []byte("primary = \"#112233\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "no-color.toml"), []byte("primary = \"#112233\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 4. Invalid slug filename
	if err := os.WriteFile(filepath.Join(dir, "bad name!.toml"), []byte("primary = \"#112233\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 5. Non-toml file and subdirectory
	if err := os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("primary = \"#112233\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "nested.toml"), 0o700); err != nil {
		t.Fatal(err)
	}

	loaded := LoadCustom(dir)
	if len(loaded) != 2 {
		t.Fatalf("LoadCustom returned %d themes, want 2: %v", len(loaded), loaded)
	}
	if loaded[0].Name() != "alpha" || loaded[1].Name() != "zeta" {
		t.Fatalf("LoadCustom names = [%q, %q], want [alpha, zeta]", loaded[0].Name(), loaded[1].Name())
	}
	if !loaded[0].IsCustom() || FormatHexColor(loaded[0].Palette.Primary) != "#AABBCC" {
		t.Errorf("alpha theme = (custom=%v, primary=%s)", loaded[0].IsCustom(), FormatHexColor(loaded[0].Palette.Primary))
	}

	// SaveCustom writes atomically with no leftover temp files.
	saveDir := filepath.Join(t.TempDir(), "nested", "themes")
	pal := ClonePalette(gruvboxDarkPalette(), "sunset")
	pal.Primary = lipgloss.Color("#FF5500")
	savedPath, err := SaveCustom(saveDir, pal)
	if err != nil {
		t.Fatalf("SaveCustom err = %v", err)
	}
	if filepath.Base(savedPath) != "sunset.toml" {
		t.Fatalf("savedPath = %q, want sunset.toml", savedPath)
	}
	entries, err := os.ReadDir(saveDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "sunset.toml" {
		t.Fatalf("unexpected files in saveDir: %v", entries)
	}
	reloaded := LoadCustom(saveDir)
	if len(reloaded) != 1 || reloaded[0].Name() != "sunset" || FormatHexColor(reloaded[0].Palette.Primary) != "#FF5500" {
		t.Fatalf("reloaded custom theme mismatch: %+v", reloaded)
	}

	// SaveCustom rejects built-in collision.
	if _, err := SaveCustom(saveDir, Palette{Name: "deckard"}); err == nil {
		t.Fatal("SaveCustom(deckard) succeeded, want error")
	}

	// Atomic rename failure preserves existing file and cleans up temp file.
	prevRename := renameThemeFile
	renameThemeFile = func(_, _ string) error { return errors.New("simulated rename failure") }
	t.Cleanup(func() { renameThemeFile = prevRename })

	pal2 := pal
	pal2.Primary = lipgloss.Color("#00FF00")
	if _, err := SaveCustom(saveDir, pal2); err == nil {
		t.Fatal("expected SaveCustom rename failure")
	}
	renameThemeFile = prevRename

	entriesAfterFail, err := os.ReadDir(saveDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entriesAfterFail) != 1 || entriesAfterFail[0].Name() != "sunset.toml" {
		t.Fatalf("temp file leaked after failed rename: %v", entriesAfterFail)
	}
	stillOrig := LoadCustom(saveDir)
	if len(stillOrig) != 1 || FormatHexColor(stillOrig[0].Palette.Primary) != "#FF5500" {
		t.Fatalf("original file corrupted after failed rename")
	}

	// DeleteCustom rejects built-ins and deletes valid custom files cleanly.
	if err := DeleteCustom(saveDir, "tracepipe-conduit"); err == nil {
		t.Fatal("DeleteCustom(tracepipe-conduit) succeeded, want error")
	}
	if err := DeleteCustom(saveDir, "does-not-exist"); err == nil {
		t.Fatal("DeleteCustom(missing) succeeded, want error")
	}
	if err := DeleteCustom(saveDir, "sunset"); err != nil {
		t.Fatalf("DeleteCustom(sunset) err = %v", err)
	}
	if got := LoadCustom(saveDir); len(got) != 0 {
		t.Fatalf("LoadCustom after delete = %d, want 0", len(got))
	}
}

func TestCustomThemeRegistryByNameAndModes(t *testing.T) {
	t.Cleanup(func() { SetCustomThemes(nil) })

	pal := ClonePalette(rosePinePalette(), "midnight")
	pal.Primary = lipgloss.Color("#FF77AA")
	customTheme := Build(pal)

	// Built-in collision passed to SetCustomThemes is ignored.
	fakeBuiltin := Build(Palette{
		Name:    "deckard",
		Custom:  true,
		Primary: lipgloss.Color("#123456"),
	})
	SetCustomThemes([]Theme{customTheme, fakeBuiltin})

	gotList := CustomThemes()
	if len(gotList) != 1 || gotList[0].Name() != "midnight" {
		t.Fatalf("CustomThemes() = %v, want [midnight]", gotList)
	}

	// ByName resolves registered custom theme (case-insensitive).
	got, err := ByName("MIDNIGHT")
	if err != nil || !got.IsCustom() || got.Name() != "midnight" {
		t.Fatalf("ByName(MIDNIGHT) = (%q, custom=%v, err=%v)", got.Name(), got.IsCustom(), err)
	}

	// Built-ins remain completely untouched.
	dec, err := ByName("deckard")
	if err != nil || dec.IsCustom() || FormatHexColor(dec.Palette.Primary) != "#00FF41" {
		t.Fatalf("built-in deckard altered: custom=%v primary=%s err=%v", dec.IsCustom(), FormatHexColor(dec.Palette.Primary), err)
	}

	// ByNameWithCustom works without relying on global registry.
	SetCustomThemes(nil)
	if _, err := ByName("midnight"); err == nil {
		t.Fatal("expected ByName(midnight) to fail after clearing registry")
	}
	got2, err := ByNameWithCustom("midnight", []Theme{customTheme})
	if err != nil || !got2.IsCustom() {
		t.Fatalf("ByNameWithCustom(midnight) = (custom=%v, err=%v)", got2.IsCustom(), err)
	}

	// Transparent and ASCII modes compose cleanly on custom themes.
	tr := got2.WithTransparent(true).WithASCII(true)
	if !tr.IsTransparent() || !tr.IsASCII() || !tr.IsCustom() {
		t.Fatalf("custom theme modes = (tr=%v, ascii=%v, custom=%v)", tr.IsTransparent(), tr.IsASCII(), tr.IsCustom())
	}
	if hasBackgroundSGR(tr.Chrome.BaseBG.Render(" ")) {
		t.Error("transparent custom theme Chrome.BaseBG leaked background SGR")
	}
	if box := tr.Dialog.Frame.Render("ok"); !strings.Contains(box, "+") || strings.Contains(box, "╭") {
		t.Errorf("ASCII custom theme frame should use ASCII border: %q", box)
	}

	// ClonePalette from NoColor starts from tracepipe-conduit defaults (all 20 roles populated).
	fromNC := ClonePalette(NoColor().Palette, "from-nc")
	if fromNC.NoColor || !fromNC.Custom {
		t.Fatalf("ClonePalette(NoColor) flags = (noColor=%v, custom=%v)", fromNC.NoColor, fromNC.Custom)
	}
	for _, spec := range RoleSpecs() {
		if spec.Get(fromNC) == nil {
			t.Errorf("ClonePalette(NoColor) left role %s nil", spec.Key)
		}
	}
}
