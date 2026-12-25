package overlays

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func sampleFieldOptions() []FieldOption {
	return []FieldOption{
		{Key: "http.status", Sample: "502", Count: 12, OnSelected: true},
		{Key: "userId", Sample: "usr_42", Count: 8, OnSelected: true},
		{Key: "db.table", Sample: "orders", Count: 20, OnSelected: false},
		{Key: "region", Sample: "us-east-1", Count: 5, OnSelected: false},
	}
}

func typeTextIntoFieldPicker(fp *FieldPicker, s string) {
	for _, r := range s {
		fp.UpdateInput(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func TestSanitizeFieldPath(t *testing.T) {
	if got := SanitizeFieldPath(""); got != "" {
		t.Fatalf("empty = %q, want empty", got)
	}
	if got := SanitizeFieldPath("   \t\r\n  "); got != "" {
		t.Fatalf("whitespace = %q, want empty", got)
	}
	if got := SanitizeFieldPath("\x1b[31m\x1b[0m"); got != "" {
		t.Fatalf("ansi-only = %q, want empty", got)
	}
	if got := SanitizeFieldPath(" \x1b[31mhttp.status\x1b[0m\n "); got != "http.status" {
		t.Fatalf("sanitized = %q, want http.status", got)
	}

	// Length cap enforced in runes (both ASCII and multi-byte UTF-8).
	longASCII := strings.Repeat("a", MaxPinnedFieldLength+40)
	if got := SanitizeFieldPath(longASCII); len(got) != MaxPinnedFieldLength {
		t.Fatalf("long ASCII len = %d, want %d", len(got), MaxPinnedFieldLength)
	}
	longUTF8 := strings.Repeat("日", MaxPinnedFieldLength+15)
	if got := SanitizeFieldPath(longUTF8); utf8.RuneCountInString(got) != MaxPinnedFieldLength {
		t.Fatalf("long UTF-8 runes = %d, want %d", utf8.RuneCountInString(got), MaxPinnedFieldLength)
	}
}

func TestFieldPickerConfirmSemantics(t *testing.T) {
	opts := sampleFieldOptions()

	t.Run("single_toggle_pins_and_unpins_preserving_other_pins", func(t *testing.T) {
		fp := NewFieldPicker(true)
		fp.SetSize(80, 24)
		fp.Open(opts, nil, "")

		// Cursor starts on first option (selected entry fields sorted alphabetically: http.status).
		key, isClear, isCustom, ok := fp.SelectedKey()
		if !ok || isClear || isCustom || key != "http.status" {
			t.Fatalf("initial selected = (%q, clear=%v, custom=%v, ok=%v), want http.status", key, isClear, isCustom, ok)
		}
		got, apply := fp.Confirm()
		if !apply || !slices.Equal(got, []string{"http.status"}) {
			t.Fatalf("first Confirm() = (%v, %v), want ([http.status], true)", got, apply)
		}

		// Re-open with http.status already pinned. Row 0 is Clear pinned fields;
		// cursor starts on row 1 (http.status). Moving to userId and pressing enter
		// adds userId while keeping http.status.
		fp.Open(opts, []string{"http.status"}, "")
		if k, isClear, _, ok := fp.SelectedKey(); !ok || isClear || k != "http.status" {
			t.Fatalf("reopen selected = (%q, clear=%v, ok=%v), want http.status", k, isClear, ok)
		}
		fp.MoveDown(1) // userId
		got, apply = fp.Confirm()
		if !apply || !slices.Equal(got, []string{"http.status", "userId"}) {
			t.Fatalf("second Confirm() = (%v, %v), want ([http.status userId], true)", got, apply)
		}

		// Re-open with both pinned; confirming highlighted http.status without tab unpins it.
		fp.Open(opts, []string{"http.status", "userId"}, "")
		got, apply = fp.Confirm()
		if !apply || !slices.Equal(got, []string{"userId"}) {
			t.Fatalf("unpin Confirm() = (%v, %v), want ([userId], true)", got, apply)
		}
	})

	t.Run("multi_select_via_tab_preserves_order", func(t *testing.T) {
		fp := NewFieldPicker(true)
		fp.SetSize(80, 24)
		fp.Open(opts, nil, "")

		// Order: 0=http.status, 1=userId, 2=db.table, 3=region.
		fp.MoveDown(2) // db.table
		fp.ToggleSelected()
		fp.GotoTop() // http.status
		fp.ToggleSelected()

		if !fp.Dirty() {
			t.Fatal("expected dirty == true after tab toggles")
		}
		got, apply := fp.Confirm()
		if !apply || !slices.Equal(got, []string{"db.table", "http.status"}) {
			t.Fatalf("multi Confirm() = (%v, %v), want ([db.table http.status], true)", got, apply)
		}
	})

	t.Run("clear_pinned_fields_always_clears", func(t *testing.T) {
		fp := NewFieldPicker(true)
		fp.SetSize(80, 24)
		fp.Open(opts, []string{"http.status", "region"}, "")

		fp.MoveDown(1)
		fp.ToggleSelected() // dirty
		fp.GotoTop()        // Clear pinned fields
		if _, isClear, _, ok := fp.SelectedKey(); !ok || !isClear {
			t.Fatal("expected row 0 to be Clear pinned fields")
		}
		got, apply := fp.Confirm()
		if !apply || got != nil {
			t.Fatalf("Clear Confirm() = (%v, %v), want (nil, true)", got, apply)
		}
	})

	t.Run("custom_dotted_path_pin_and_empty_rejection", func(t *testing.T) {
		fp := NewFieldPicker(true)
		fp.SetSize(80, 24)
		fp.Open(nil, nil, "")

		// Empty query with no options must be rejected.
		if got, apply := fp.Confirm(); apply || got != nil {
			t.Fatalf("empty Confirm() = (%v, %v), want (nil, false)", got, apply)
		}

		// Whitespace-only query must also be rejected.
		typeTextIntoFieldPicker(&fp, "   ")
		if fp.VisibleCount() != 0 {
			t.Fatalf("whitespace query visible = %d, want 0", fp.VisibleCount())
		}
		if got, apply := fp.Confirm(); apply || got != nil {
			t.Fatalf("whitespace Confirm() = (%v, %v), want (nil, false)", got, apply)
		}

		// Valid custom dotted path shows synthetic custom row and confirms.
		fp.Open(opts, []string{"http.status"}, "")
		typeTextIntoFieldPicker(&fp, "meta.env.region")
		if fp.VisibleCount() != 1 {
			t.Fatalf("custom query visible = %d, want 1", fp.VisibleCount())
		}
		k, _, isCustom, ok := fp.SelectedKey()
		if !ok || !isCustom || k != "meta.env.region" {
			t.Fatalf("selected = (%q, custom=%v, ok=%v), want meta.env.region custom", k, isCustom, ok)
		}
		got, apply := fp.Confirm()
		if !apply || !slices.Equal(got, []string{"http.status", "meta.env.region"}) {
			t.Fatalf("custom Confirm() = (%v, %v), want ([http.status meta.env.region], true)", got, apply)
		}

		// Tab on custom row checks it into pinnedOrder cleanly.
		fp.Open(nil, nil, "")
		typeTextIntoFieldPicker(&fp, "custom.key")
		if !fp.ToggleSelected() {
			t.Fatal("expected ToggleSelected on custom row to succeed")
		}
		if !slices.Equal(fp.Checked(), []string{"custom.key"}) {
			t.Fatalf("Checked() after tab on custom = %v, want [custom.key]", fp.Checked())
		}
	})

	t.Run("evicted_pinned_field_remains_visible_to_unpin", func(t *testing.T) {
		fp := NewFieldPicker(true)
		fp.SetSize(80, 24)
		fp.Open(opts, []string{"evicted.field"}, "")

		if !slices.Equal(fp.Checked(), []string{"evicted.field"}) {
			t.Fatalf("Checked() = %v, want [evicted.field]", fp.Checked())
		}
		k, _, _, ok := fp.SelectedKey()
		if !ok || k != "evicted.field" {
			t.Fatalf("selected = %q, want evicted.field", k)
		}
		got, apply := fp.Confirm()
		if !apply || len(got) != 0 {
			t.Fatalf("unpin evicted Confirm() = (%v, %v), want ([], true)", got, apply)
		}
	})
}

func TestFieldPickerRenderNavigationASCIIAndNoColor(t *testing.T) {
	opts := make([]FieldOption, 0, 25)
	for i := range 25 {
		opts = append(opts, FieldOption{
			Key:    fmt.Sprintf("field_%02d", i),
			Sample: fmt.Sprintf("val_%02d", i),
			Count:  i + 1,
		})
	}

	fp := NewFieldPicker(true)
	fp.SetSize(80, 24)
	fp.Open(opts, []string{"field_00"}, "")

	// Navigation and scrolling.
	if !fp.PageDown() {
		t.Fatal("expected PageDown to move")
	}
	if !fp.GotoBottom() {
		t.Fatal("expected GotoBottom to move")
	}
	if !fp.PageUp() {
		t.Fatal("expected PageUp to move")
	}
	if !fp.GotoTop() {
		t.Fatal("expected GotoTop to move")
	}

	// Render across normal, tiny, NO_COLOR, and ASCII modes.
	cases := []struct {
		name string
		th   theme.Theme
		w, h int
	}{
		{"80x24-dark", theme.Default(true), 80, 24},
		{"180x50-light", theme.Default(false), 180, 50},
		{"tiny-20x8", theme.Default(true), 20, 8},
		{"tiny-8x4", theme.Default(true), 8, 4},
		{"no-color", theme.NoColor(), 80, 24},
		{"ascii-dark", theme.Default(true).WithASCII(true), 80, 24},
		{"ascii-no-color", theme.NoColor().WithASCII(true), 80, 24},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewFieldPickerWithTheme(tc.th)
			p.SetSize(tc.w, tc.h)
			p.Open(opts, []string{"field_00"}, "")

			box, x, y, cur := p.Render()
			if box == "" {
				t.Fatal("expected non-empty dialog render")
			}
			lines := strings.Split(box, "\n")
			expectedW := lipgloss.Width(lines[0])
			if x < 0 || y < 0 || x+expectedW > tc.w || y+len(lines) > tc.h {
				t.Errorf("dialog out of bounds: x=%d y=%d w=%d h=%d in %dx%d", x, y, expectedW, len(lines), tc.w, tc.h)
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w != expectedW {
					t.Errorf("line %d width = %d, want %d", i, w, expectedW)
				}
			}
			if cur != nil && (cur.X < 0 || cur.X >= tc.w || cur.Y < 0 || cur.Y >= tc.h) {
				t.Errorf("cursor out of bounds: (%d,%d) in %dx%d", cur.X, cur.Y, tc.w, tc.h)
			}
			if tc.th.IsNoColor() && strings.Contains(box, "\x1b") {
				t.Fatalf("no-color mode emitted ANSI escapes: %q", box)
			}
			if tc.th.IsASCII() {
				plain := ingest.StripControl(box)
				for _, r := range plain {
					if r > 0x7f {
						t.Fatalf("ASCII mode emitted non-ASCII rune %q in %q", r, plain)
					}
				}
			}
		})
	}

	// Zero-size fallback renders PlainText without panicking.
	zero := NewFieldPicker(true)
	zero.Open(opts[:2], []string{"field_00"}, "")
	if box, _, _, _ := zero.Render(); box != "" {
		t.Fatalf("expected empty Render() at 0x0, got %q", box)
	}
	plain := zero.PlainText()
	if !strings.Contains(plain, "Pin Field") || !strings.Contains(plain, "field_00") {
		t.Errorf("unexpected PlainText: %q", plain)
	}
}
