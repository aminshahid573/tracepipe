package overlays

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func TestPreferencesControlsAndBounds(t *testing.T) {
	p := NewPreferences(true)
	p.SetSize(80, 24)
	p.Open(config.DefaultContextRadius, config.TimeZoneLocal, false)

	if p.Cursor() != PrefRowContextRadius {
		t.Fatalf("initial cursor = %d, want %d", p.Cursor(), PrefRowContextRadius)
	}
	if p.ContextRadius() != 5 || p.TimeZone() != config.TimeZoneLocal || p.Transparent() || !p.IsAtDefaults() {
		t.Fatalf("unexpected defaults: radius=%d tz=%q transparent=%v atDefaults=%v",
			p.ContextRadius(), p.TimeZone(), p.Transparent(), p.IsAtDefaults())
	}

	// Lower bound clamped at 1.
	for i := 0; i < 10; i++ {
		p.AdjustLeft()
	}
	if p.ContextRadius() != config.MinContextRadius {
		t.Fatalf("min radius = %d, want %d", p.ContextRadius(), config.MinContextRadius)
	}
	if p.AdjustLeft() {
		t.Fatal("AdjustLeft at min radius should report unchanged")
	}

	// Upper bound clamped at 25.
	for i := 0; i < 40; i++ {
		p.AdjustRight()
	}
	if p.ContextRadius() != config.MaxContextRadius {
		t.Fatalf("max radius = %d, want %d", p.ContextRadius(), config.MaxContextRadius)
	}
	if p.AdjustRight() {
		t.Fatal("AdjustRight at max radius should report unchanged")
	}

	// Navigate to Time display and toggle Local <-> UTC.
	p.MoveDown()
	if p.Cursor() != PrefRowTimeZone {
		t.Fatalf("cursor = %d, want %d", p.Cursor(), PrefRowTimeZone)
	}
	if !p.AdjustRight() || p.TimeZone() != config.TimeZoneUTC {
		t.Fatalf("after toggle right: tz = %q, want utc", p.TimeZone())
	}
	if !p.Activate() || p.TimeZone() != config.TimeZoneLocal {
		t.Fatalf("after Activate toggle: tz = %q, want local", p.TimeZone())
	}
	if !p.AdjustLeft() || p.TimeZone() != config.TimeZoneUTC {
		t.Fatalf("after toggle left: tz = %q, want utc", p.TimeZone())
	}

	// Navigate to Background (3rd row) and toggle Solid <-> Transparent.
	p.MoveDown()
	if p.Cursor() != PrefRowBackground {
		t.Fatalf("cursor = %d, want %d", p.Cursor(), PrefRowBackground)
	}
	if !p.AdjustRight() || !p.Transparent() {
		t.Fatalf("after Background toggle right: transparent = %v, want true", p.Transparent())
	}
	if !p.Activate() || p.Transparent() {
		t.Fatalf("after Background Activate toggle: transparent = %v, want false", p.Transparent())
	}
	if !p.AdjustLeft() || !p.Transparent() {
		t.Fatalf("after Background toggle left: transparent = %v, want true", p.Transparent())
	}

	// Navigate to Reset to defaults (4th row) and wrap around.
	p.MoveDown()
	if p.Cursor() != PrefRowReset {
		t.Fatalf("cursor = %d, want %d", p.Cursor(), PrefRowReset)
	}
	if !p.Activate() {
		t.Fatal("Activate on Reset row should report changed")
	}
	if !p.IsAtDefaults() || p.ContextRadius() != 5 || p.TimeZone() != config.TimeZoneLocal || p.Transparent() {
		t.Fatalf("after reset: radius=%d tz=%q transparent=%v", p.ContextRadius(), p.TimeZone(), p.Transparent())
	}
	if p.Activate() {
		t.Fatal("second Activate when already at defaults should report unchanged")
	}

	// Wrap-around navigation.
	p.MoveDown()
	if p.Cursor() != PrefRowContextRadius {
		t.Fatalf("wrap down cursor = %d, want %d", p.Cursor(), PrefRowContextRadius)
	}
	p.MoveUp()
	if p.Cursor() != PrefRowReset {
		t.Fatalf("wrap up cursor = %d, want %d", p.Cursor(), PrefRowReset)
	}
}

func TestPreferencesLayoutNoThemeRowAndSizes(t *testing.T) {
	sizes := []struct {
		name string
		w, h int
	}{
		{"80x24", 80, 24},
		{"180x50", 180, 50},
		{"compact-24x10", 24, 10},
		{"tiny-12x6", 12, 6},
		{"tiny-8x4", 8, 4},
	}

	for _, sz := range sizes {
		t.Run(sz.name, func(t *testing.T) {
			p := NewPreferencesWithTheme(theme.Default(true))
			p.SetSize(sz.w, sz.h)
			p.Open(7, config.TimeZoneUTC, true)

			content, x, y := p.Render()
			if content == "" {
				t.Fatalf("empty render at %dx%d", sz.w, sz.h)
			}
			lines := strings.Split(content, "\n")
			if x < 0 || y < 0 || y+len(lines) > sz.h {
				t.Fatalf("out-of-bounds placement at %dx%d: x=%d y=%d lines=%d", sz.w, sz.h, x, y, len(lines))
			}
			firstW := lipgloss.Width(lines[0])
			if x+firstW > sz.w {
				t.Fatalf("box overflows width at %dx%d: x=%d boxW=%d", sz.w, sz.h, x, firstW)
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w != firstW {
					t.Errorf("line %d width = %d, want uniform %d", i, w, firstW)
				}
			}

			plain := ingest.StripControl(content)
			if strings.Contains(strings.ToLower(plain), "theme") {
				t.Errorf("Preferences must not contain a Theme row:\n%s", plain)
			}
			if sz.w >= 40 && sz.h >= 15 {
				for _, want := range []string{"Preferences", "Context radius", "±7 lines", "Time display", "UTC", "Background", "Transparent", "Reset to defaults", "enter apply"} {
					if !strings.Contains(plain, want) {
						t.Errorf("render missing %q:\n%s", want, plain)
					}
				}
			}
		})
	}

	// Zero-size fallback returns empty Render and non-empty PlainText.
	pZero := NewPreferences(true)
	pZero.Open(9, config.TimeZoneUTC, true)
	if content, _, _ := pZero.Render(); content != "" {
		t.Fatalf("zero-size Render = %q, want empty", content)
	}
	plain := pZero.PlainText()
	for _, want := range []string{"Preferences", "Context radius", "±9 lines", "Time display", "UTC", "Background", "Transparent", "Reset to defaults", "enter apply"} {
		if !strings.Contains(plain, want) {
			t.Errorf("PlainText missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(strings.ToLower(plain), "theme") {
		t.Errorf("PlainText must not mention Theme:\n%s", plain)
	}
}

func TestPreferencesASCIIAndNoColor(t *testing.T) {
	t.Run("ASCII mode emits pure 7-bit ASCII", func(t *testing.T) {
		th := theme.Default(true).WithASCII(true)
		p := NewPreferencesWithTheme(th)
		p.SetSize(80, 24)
		p.Open(5, config.TimeZoneLocal, false)

		content, _, _ := p.Render()
		plain := ingest.StripControl(content)
		for _, r := range plain {
			if r > 0x7f {
				t.Fatalf("non-ASCII rune %U (%q) in ASCII preferences render:\n%s", r, r, plain)
			}
		}
		if !strings.Contains(plain, "+/-5 lines") {
			t.Errorf("ASCII render missing +/-5 lines:\n%s", plain)
		}
	})

	t.Run("NO_COLOR emits zero ANSI codes and marks selection with >", func(t *testing.T) {
		th := theme.NoColor()
		p := NewPreferencesWithTheme(th)
		p.SetSize(80, 24)
		p.Open(5, config.TimeZoneLocal, false)

		content, _, _ := p.Render()
		if strings.Contains(content, "\x1b") {
			t.Fatalf("NO_COLOR preferences output contains ANSI escapes:\n%q", content)
		}
		if !strings.Contains(content, "> Context radius") {
			t.Errorf("NO_COLOR preferences missing '> ' marker on selected row:\n%s", content)
		}
	})

	t.Run("Transparent mode omits surface background while keeping exact selector highlight", func(t *testing.T) {
		th := theme.Default(true).WithTransparent(true)
		p := NewPreferencesWithTheme(th)
		p.SetSize(80, 24)
		p.Open(7, config.TimeZoneUTC, true)

		content, _, _ := p.Render()
		if !strings.Contains(content, "\x1b[") {
			t.Fatal("transparent preferences should keep foreground/border/selector ANSI styling")
		}
		// Surface BgBase (#18181b = 24;24;27) must not appear as a background SGR.
		if strings.Contains(content, "48;2;24;24;27") {
			t.Fatalf("transparent preferences leaked BgBase background SGR:\n%q", content)
		}
		plain := ingest.StripControl(content)
		if strings.Contains(plain, "> Context radius") {
			t.Errorf("transparent preferences must not replace selector bar with '>' prefix:\n%s", plain)
		}
		if strings.Contains(plain, "±5, Local") || strings.Contains(plain, "at defaults") {
			t.Errorf("Reset to defaults row must not show default values summary:\n%s", plain)
		}
		if !strings.Contains(plain, "Reset to defaults") || !strings.Contains(plain, "Transparent") {
			t.Errorf("transparent preferences missing expected rows:\n%s", plain)
		}
	})
}
