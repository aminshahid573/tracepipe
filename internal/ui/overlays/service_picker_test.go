package overlays

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func sampleServiceOptions() []ServiceOption {
	return []ServiceOption{
		{Name: "api-gateway", Count: 42, ErrorCount: 3},
		{Name: "auth", Count: 18, ErrorCount: 0},
		{Name: "orders", Count: 25, ErrorCount: 2},
		{Name: "payment", Count: 12, ErrorCount: 1},
		{Name: "postgres", Count: 30, ErrorCount: 0},
	}
}

func typeTextIntoPicker(sp *ServicePicker, s string) {
	for _, r := range s {
		sp.UpdateInput(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func TestServicePickerConfirmSemantics(t *testing.T) {
	opts := sampleServiceOptions()

	t.Run("all_services_unfiltered_clears", func(t *testing.T) {
		sp := NewServicePicker(true)
		sp.SetSize(80, 24)
		sp.Open(opts, nil, "")

		// Cursor starts on "All services".
		if name, isAll, ok := sp.SelectedName(); !ok || !isAll || name != "" {
			t.Fatalf("initial selection = (%q, isAll=%v, ok=%v), want All services", name, isAll, ok)
		}
		sel, apply := sp.Confirm()
		if !apply || sel != nil {
			t.Fatalf("Confirm() on All services = (%v, %v), want (nil, true)", sel, apply)
		}
	})

	t.Run("all_services_with_active_or_dirty_toggles_always_clears", func(t *testing.T) {
		sp := NewServicePicker(true)
		sp.SetSize(80, 24)
		sp.Open(opts, []string{"payment"}, "")

		// Cursor starts on the sole active service ("payment"); toggle orders too,
		// then move back to "All services" and confirm -> must clear all.
		sp.MoveUp(1) // orders
		sp.ToggleSelected()
		if !sp.Dirty() {
			t.Fatal("expected dirty == true after ToggleSelected")
		}
		sp.GotoTop() // "All services"
		sel, apply := sp.Confirm()
		if !apply || sel != nil {
			t.Fatalf("Confirm() on All services while dirty = (%v, %v), want (nil, true)", sel, apply)
		}
	})

	t.Run("single_select_fast_path_without_toggling", func(t *testing.T) {
		sp := NewServicePicker(true)
		sp.SetSize(80, 24)
		sp.Open(opts, nil, "")

		typeTextIntoPicker(&sp, "pay")
		if sp.VisibleCount() != 1 {
			t.Fatalf("visible count for 'pay' = %d, want 1", sp.VisibleCount())
		}
		sel, apply := sp.Confirm()
		if !apply || !slices.Equal(sel, []string{"payment"}) {
			t.Fatalf("single-select Confirm() = (%v, %v), want ([payment], true)", sel, apply)
		}

		// Re-open with payment active; filter to auth without toggling -> switches to [auth].
		sp.Open(opts, []string{"payment"}, "")
		typeTextIntoPicker(&sp, "auth")
		sel, apply = sp.Confirm()
		if !apply || !slices.Equal(sel, []string{"auth"}) {
			t.Fatalf("single-select switch Confirm() = (%v, %v), want ([auth], true)", sel, apply)
		}
	})

	t.Run("multi_select_via_tab_toggles", func(t *testing.T) {
		sp := NewServicePicker(true)
		sp.SetSize(80, 24)
		sp.Open(opts, nil, "")

		// Rows: 0=All, 1=api-gateway, 2=auth, 3=orders, 4=payment, 5=postgres.
		sp.MoveDown(2) // auth
		sp.ToggleSelected()
		sp.MoveDown(2) // payment
		sp.ToggleSelected()

		sel, apply := sp.Confirm()
		if !apply || !slices.Equal(sel, []string{"auth", "payment"}) {
			t.Fatalf("multi-select Confirm() = (%v, %v), want ([auth payment], true)", sel, apply)
		}
	})

	t.Run("clearing_last_checked_service_clears_filter", func(t *testing.T) {
		sp := NewServicePicker(true)
		sp.SetSize(80, 24)
		sp.Open(opts, []string{"payment"}, "")

		// Cursor starts on sole active service ("payment"). Uncheck it via tab.
		if name, _, _ := sp.SelectedName(); name != "payment" {
			t.Fatalf("initial selected = %q, want payment", name)
		}
		sp.ToggleSelected()
		if len(sp.Checked()) != 0 || !sp.Dirty() {
			t.Fatalf("after unchecking last: checked=%v dirty=%v, want []/true", sp.Checked(), sp.Dirty())
		}
		sel, apply := sp.Confirm()
		if !apply || sel != nil {
			t.Fatalf("Confirm() after clearing last checked = (%v, %v), want (nil, true)", sel, apply)
		}
	})

	t.Run("no_matches_without_dirty_does_not_apply_but_dirty_does", func(t *testing.T) {
		sp := NewServicePicker(true)
		sp.SetSize(80, 24)
		sp.Open(opts, nil, "")

		typeTextIntoPicker(&sp, "zzz-missing")
		if sp.VisibleCount() != 0 {
			t.Fatalf("visible count = %d, want 0", sp.VisibleCount())
		}
		if sel, apply := sp.Confirm(); apply || sel != nil {
			t.Fatalf("Confirm() on no-matches !dirty = (%v, %v), want (nil, false)", sel, apply)
		}

		// With dirty toggle first, then narrowing filter to no matches, enter still applies checked set.
		sp.Open(opts, nil, "")
		sp.MoveDown(1) // api-gateway
		sp.ToggleSelected()
		typeTextIntoPicker(&sp, "zzz-missing")
		if sel, apply := sp.Confirm(); !apply || !slices.Equal(sel, []string{"api-gateway"}) {
			t.Fatalf("Confirm() on no-matches dirty = (%v, %v), want ([api-gateway], true)", sel, apply)
		}
	})

	t.Run("tab_on_all_services_clears_checked", func(t *testing.T) {
		sp := NewServicePicker(true)
		sp.SetSize(80, 24)
		sp.Open(opts, []string{"auth", "payment"}, "")

		sp.GotoTop() // All services
		sp.ToggleSelected()
		if len(sp.Checked()) != 0 || !sp.Dirty() {
			t.Fatalf("tab on All services: checked=%v dirty=%v, want []/true", sp.Checked(), sp.Dirty())
		}
	})
}

func TestServicePickerRenderExplicitBGNoColorAndCursor(t *testing.T) {
	opts := sampleServiceOptions()

	for _, isDark := range []bool{true, false} {
		sp := NewServicePicker(isDark)
		sp.SetSize(80, 24)
		sp.Open(opts, []string{"auth"}, "")
		unfilteredLay := sp.resolveLayout()
		typeTextIntoPicker(&sp, "a")

		content, x, y, cur := sp.Render()
		if content == "" {
			t.Fatalf("dark=%v Render() returned empty content", isDark)
		}
		lines := strings.Split(content, "\n")
		lay := sp.resolveLayout()
		if lay.BoxH != unfilteredLay.BoxH || lay.Y != unfilteredLay.Y {
			t.Fatalf("dark=%v filtering shrunk service picker: before=(Y=%d,H=%d) after=(Y=%d,H=%d)",
				isDark, unfilteredLay.Y, unfilteredLay.BoxH, lay.Y, lay.BoxH)
		}
		if len(lines) != lay.BoxH {
			t.Fatalf("dark=%v rendered %d lines, want %d", isDark, len(lines), lay.BoxH)
		}
		if x < 0 || y < 0 || x+lay.BoxW > 80 || y+lay.BoxH > 24 {
			t.Fatalf("dark=%v placement (%d,%d) %dx%d overflows 80x24", isDark, x, y, lay.BoxW, lay.BoxH)
		}
		for i, line := range lines {
			assertAllCellsHaveExplicitBG(t, fmt.Sprintf("svc-picker-dark=%v[%d]", isDark, i), line, lay.BoxW)
		}
		if cur == nil {
			t.Fatalf("dark=%v expected non-nil translated cursor", isDark)
		}
		if cur.X < x || cur.X >= x+lay.BoxW || cur.Y < y || cur.Y >= y+lay.BoxH {
			t.Fatalf("dark=%v cursor (%d,%d) outside box (%d,%d,%d,%d)", isDark, cur.X, cur.Y, x, y, lay.BoxW, lay.BoxH)
		}

		plain := ingest.StripControl(content)
		for _, want := range []string{"Services", "1 selected", "[x] auth", "api-gateway", "42 (3 err)", "enter apply", "tab toggle", "esc cancel"} {
			if !strings.Contains(plain, want) {
				t.Errorf("dark=%v picker missing %q:\n%s", isDark, want, plain)
			}
		}
		if strings.Contains(plain, "ctrl+p") {
			t.Errorf("dark=%v picker hints must not mention reserved ctrl+p:\n%s", isDark, plain)
		}
	}

	// NO_COLOR must emit zero ANSI sequences and keep non-color markers.
	spNC := NewServicePickerWithTheme(theme.NoColor())
	spNC.SetSize(80, 24)
	spNC.Open(opts, []string{"payment"}, "")
	content, _, _, _ := spNC.Render()
	if strings.Contains(content, "\x1b") {
		t.Fatalf("NO_COLOR picker emitted ANSI sequences: %q", content)
	}
	if !strings.Contains(content, "> [x] payment") || !strings.Contains(content, "Services ╱") {
		t.Errorf("NO_COLOR picker missing expected markers:\n%s", content)
	}
}

func TestServicePickerUntrustedNamesEvictedActiveAndTinySizes(t *testing.T) {
	evil := "edge\x1b[31m-evil\x1b]52;c;cHdu\x07\nnext"
	sp := NewServicePicker(true)
	sp.SetSize(80, 24)
	// Include an active service that was evicted from live options.
	sp.Open([]ServiceOption{{Name: evil, Count: 5, ErrorCount: 2}}, []string{"evicted-svc"}, "")

	content, _, _, _ := sp.Render()
	plain := ingest.StripControl(content)
	if strings.Contains(plain, "\x1b") || strings.Contains(plain, "\x07") {
		t.Fatalf("sanitized picker output still contains control sequences: %q", plain)
	}
	if !strings.Contains(plain, "edge-evil next") {
		t.Errorf("expected sanitized service name in picker:\n%s", plain)
	}
	if !strings.Contains(plain, "[x] evicted-svc") {
		t.Errorf("expected evicted active service to remain visible and checked:\n%s", plain)
	}

	// Refresh preserves query, checks, and highlighted row.
	sp.Refresh([]ServiceOption{
		{Name: evil, Count: 9, ErrorCount: 4},
		{Name: "new-svc", Count: 3, ErrorCount: 0},
	}, []string{"evicted-svc"})
	if !slices.Equal(sp.Checked(), []string{"evicted-svc"}) {
		t.Fatalf("Refresh lost checked state: %v", sp.Checked())
	}

	// Empty store shows clear empty message.
	spEmpty := NewServicePicker(true)
	spEmpty.SetSize(80, 24)
	spEmpty.Open(nil, nil, "No services in this trace.")
	emptyPlain := ingest.StripControl(func() string {
		c, _, _, _ := spEmpty.Render()
		return c
	}())
	if !strings.Contains(emptyPlain, "No services in this trace.") {
		t.Errorf("empty picker missing message:\n%s", emptyPlain)
	}

	// Responsive sizing including narrow, tiny, and zero sizes must never panic.
	for _, sz := range [][2]int{{0, 0}, {8, 4}, {18, 8}, {40, 14}, {80, 24}, {180, 50}} {
		sp.SetSize(sz[0], sz[1])
		c, x, y, _ := sp.Render()
		if sz[0] == 0 || sz[1] == 0 {
			if c != "" {
				t.Errorf("size %dx%d rendered non-empty content", sz[0], sz[1])
			}
			if !strings.Contains(sp.PlainText(), "Services") {
				t.Error("PlainText missing title")
			}
			continue
		}
		if x < 0 || y < 0 {
			t.Errorf("size %dx%d produced negative coords (%d,%d)", sz[0], sz[1], x, y)
		}
	}
}
