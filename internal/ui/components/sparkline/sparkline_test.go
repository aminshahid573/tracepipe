package sparkline

import (
	"fmt"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func TestSparklineEmptyAndScalingUnicodeAndASCII(t *testing.T) {
	// Hidden when barWidth == 0.
	m := NewWithTheme(theme.Default(true))
	if m.View() != "" || m.Width() != 0 || m.PlainText() != "" {
		t.Fatalf("default zero-width sparkline = (%q, w=%d, plain=%q), want empty",
			m.View(), m.Width(), m.PlainText())
	}

	// Empty 10-bar Unicode sparkline shows 10 idle dots.
	m.SetLayout(10, false)
	if got, want := m.PlainText(), "··········"; got != want {
		t.Fatalf("empty Unicode sparkline = %q, want %q", got, want)
	}
	if m.Width() != 10 || lipgloss.Width(m.View()) != 10 {
		t.Fatalf("empty width = (%d, lipgloss=%d), want 10", m.Width(), lipgloss.Width(m.View()))
	}

	// Build snapshot with ascending volume levels and errors in bin 5.
	var snap store.SparklineSnapshot
	snap.Buckets[0] = store.SparklineBucket{Total: 1}             // bin 0 -> level 1 (▁ / _)
	snap.Buckets[6] = store.SparklineBucket{Total: 4}             // bin 1 -> level 4 (▄ / =)
	snap.Buckets[30] = store.SparklineBucket{Total: 6, Errors: 3} // bin 5 -> level 6 (▆ / *), error
	snap.Buckets[59] = store.SparklineBucket{Total: 8}            // bin 9 -> level 8 (█ / @)
	snap.WindowTotal = 19
	snap.WindowError = 3
	snap.MaxTotal = 8
	snap.MaxError = 3

	m.SetSnapshot(snap)
	if !m.HasActivity() || m.WindowTotal() != 19 || m.WindowError() != 3 {
		t.Fatalf("activity/counts = (%v, %d, %d), want (true, 19, 3)",
			m.HasActivity(), m.WindowTotal(), m.WindowError())
	}
	wantUni := "▁▄···▆···█ !3"
	if got := m.PlainText(); got != wantUni {
		t.Fatalf("Unicode sparkline plain = %q, want %q", got, wantUni)
	}
	if got := ingest.StripControl(m.View()); got != wantUni {
		t.Fatalf("Unicode sparkline stripped View() = %q, want %q", got, wantUni)
	}
	if m.Width() != len([]rune(wantUni)) || lipgloss.Width(m.View()) != m.Width() {
		t.Fatalf("Unicode sparkline width = (%d, lipgloss=%d), want %d",
			m.Width(), lipgloss.Width(m.View()), len([]rune(wantUni)))
	}

	// Label mode prefixes "60s ".
	m.SetShowLabel(true)
	wantLabeled := "60s " + wantUni
	if got := m.PlainText(); got != wantLabeled {
		t.Fatalf("labeled Unicode plain = %q, want %q", got, wantLabeled)
	}
	if m.Width() != lipgloss.Width(wantLabeled) {
		t.Fatalf("labeled width = %d, want %d", m.Width(), lipgloss.Width(wantLabeled))
	}

	// ASCII fallback replaces every glyph with pure 7-bit printable ASCII.
	m.SetTheme(theme.Default(true).WithASCII(true))
	wantASCII := "60s _=...*...@ !3"
	if got := m.PlainText(); got != wantASCII {
		t.Fatalf("ASCII sparkline plain = %q, want %q", got, wantASCII)
	}
	for i := 0; i < len(wantASCII); i++ {
		if wantASCII[i] < 0x20 || wantASCII[i] > 0x7e {
			t.Fatalf("non-ASCII byte in %q", wantASCII)
		}
	}
	if got := ingest.StripControl(m.View()); got != wantASCII {
		t.Fatalf("ASCII sparkline stripped View() = %q, want %q", got, wantASCII)
	}
}

func TestSparklineThemesColorsAndNoColor(t *testing.T) {
	var snap store.SparklineSnapshot
	snap.Buckets[0] = store.SparklineBucket{Total: 2}
	snap.Buckets[30] = store.SparklineBucket{Total: 4, Errors: 2}
	snap.WindowTotal = 6
	snap.WindowError = 2
	snap.MaxTotal = 4
	snap.MaxError = 2

	// NoColor emits zero ANSI escape sequences while still rendering the !2 error badge.
	nc := NewWithTheme(theme.NoColor())
	nc.SetLayout(10, true)
	nc.SetSnapshot(snap)
	if strings.Contains(nc.View(), "\x1b") {
		t.Fatalf("NoColor sparkline emitted ANSI escape codes: %q", nc.View())
	}
	if !strings.HasSuffix(nc.View(), " !2") {
		t.Fatalf("NoColor sparkline missing non-color error indicator: %q", nc.View())
	}

	// Every built-in color theme emits explicit BgBase background and uses
	// Destructive for error buckets + Info for volume buckets.
	for _, name := range theme.BuiltinNames() {
		th, err := theme.ByName(name)
		if err != nil {
			t.Fatalf("ByName(%q): %v", name, err)
		}
		m := NewWithTheme(th)
		m.SetLayout(10, true)
		m.SetSnapshot(snap)
		out := m.View()
		if !strings.Contains(out, "\x1b[") {
			t.Errorf("theme %q sparkline missing ANSI styling: %q", name, out)
		}
		if got := ingest.StripControl(out); got != m.PlainText() {
			t.Errorf("theme %q stripped View() = %q, want %q", name, got, m.PlainText())
		}
		if gotW := lipgloss.Width(out); gotW != m.Width() {
			t.Errorf("theme %q lipgloss.Width = %d, want %d", name, gotW, m.Width())
		}

		// Check tracepipe-conduit explicit role colors: BgBase (#201F26 -> 32;31;38),
		// Info (#00A4FF -> 0;164;255), Destructive (#FF577D -> 255;87;125).
		if name == "tracepipe-conduit" {
			if !strings.Contains(out, "48;2;32;31;38") {
				t.Errorf("tracepipe-conduit missing BgBase fill: %q", out)
			}
			if !strings.Contains(out, "38;2;0;164;255") {
				t.Errorf("tracepipe-conduit missing Info volume color: %q", out)
			}
			if !strings.Contains(out, "38;2;255;87;125") {
				t.Errorf("tracepipe-conduit missing Destructive error color: %q", out)
			}
		}
	}
}

func TestSparklineErrorBadgeFormattingAndClamping(t *testing.T) {
	cases := []struct {
		n    uint64
		want string
	}{
		{1, "!1"},
		{42, "!42"},
		{999, "!999"},
		{1_000, "!1.0k"},
		{1_250, "!1.2k"},
		{12_345, "!12k"},
		{1_500_000, "!1.5m"},
		{12_000_000, "!12m"},
	}
	for _, tc := range cases {
		if got := formatErrorBadge(tc.n); got != tc.want {
			t.Errorf("formatErrorBadge(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}

	m := New(true)
	m.SetBarWidth(-10)
	if m.BarWidth() != 0 || m.View() != "" {
		t.Fatalf("negative barWidth = (%d, %q), want (0, empty)", m.BarWidth(), m.View())
	}
	m.SetBarWidth(500)
	if m.BarWidth() != store.SparklineWindow || m.Width() != store.SparklineWindow {
		t.Fatalf("clamped barWidth = (%d, w=%d), want %d", m.BarWidth(), m.Width(), store.SparklineWindow)
	}
	// Defensive Bins() copy does not mutate internal state.
	bins := m.Bins()
	if len(bins) != store.SparklineWindow {
		t.Fatalf("len(Bins()) = %d, want %d", len(bins), store.SparklineWindow)
	}
	bins[0].Total = 999
	if m.Bins()[0].Total != 0 {
		t.Fatal("mutating Bins() slice mutated component cache")
	}

	// Zero-value Model is safe to inspect without panicking.
	var zero Model
	if zero.View() != "" || zero.Width() != 0 || zero.HasActivity() {
		t.Fatalf("zero Model = (%q, %d, %v)", zero.View(), zero.Width(), zero.HasActivity())
	}
	zero.SetBarWidth(10)
	if len(zero.Bins()) != 10 {
		t.Fatalf("zero Model after SetBarWidth(10): len(Bins) = %d, want 10", len(zero.Bins()))
	}
	_ = fmt.Sprint(zero.PlainText())
}
