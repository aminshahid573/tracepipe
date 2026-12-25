package sparkline

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

var zeroStyles Styles

func (m *Model) rebuild() {
	m.cacheValid = true
	if m.barWidth <= 0 {
		m.bins = nil
		m.rendered = ""
		m.renderedWidth = 0
		m.plain = ""
		return
	}

	st := m.styles
	if st == nil {
		st = &zeroStyles
	}

	ic := m.theme.Icons
	if ic.SparkEmpty == "" {
		ic = theme.UnicodeIcons()
	}

	m.bins = m.snapshot.Bin(m.barWidth)

	var styled strings.Builder
	var plain strings.Builder

	if m.showLabel {
		const lbl = "60s "
		styled.WriteString(st.Label.Render(lbl))
		plain.WriteString(lbl)
	}

	// Group contiguous runs sharing the same style so ANSI escape overhead
	// stays minimal while every cell still carries explicit BgBase.
	type runKind uint8
	const (
		runNone runKind = iota
		runEmpty
		runVolume
		runError
	)

	var curKind runKind
	var runBuf strings.Builder
	flushRun := func() {
		if runBuf.Len() == 0 {
			return
		}
		text := runBuf.String()
		switch curKind {
		case runEmpty:
			styled.WriteString(st.Empty.Render(text))
		case runVolume:
			styled.WriteString(st.Volume.Render(text))
		case runError:
			styled.WriteString(st.Error.Render(text))
		}
		runBuf.Reset()
	}

	for _, b := range m.bins {
		var glyph string
		var kind runKind
		if b.Level == 0 {
			glyph = ic.SparkEmpty
			kind = runEmpty
		} else {
			idx := int(b.Level) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(ic.SparkLevels) {
				idx = len(ic.SparkLevels) - 1
			}
			glyph = ic.SparkLevels[idx]
			if b.HasErrors {
				kind = runError
			} else {
				kind = runVolume
			}
		}
		if kind != curKind {
			flushRun()
			curKind = kind
		}
		runBuf.WriteString(glyph)
		plain.WriteString(glyph)
	}
	flushRun()

	if m.snapshot.WindowError > 0 {
		badge := formatErrorBadge(m.snapshot.WindowError)
		styled.WriteString(st.Space.Render(" "))
		styled.WriteString(st.ErrorBadge.Render(badge))
		plain.WriteByte(' ')
		plain.WriteString(badge)
	}

	m.rendered = styled.String()
	m.plain = plain.String()
	m.renderedWidth = lipgloss.Width(m.plain)
}

// formatErrorBadge formats a non-zero 60-second error count into a compact
// non-color badge ("!3", "!999", "!1.2k", "!12k", "!1.5m") so error activity
// never relies on color alone and cannot blow up header layout.
func formatErrorBadge(n uint64) string {
	switch {
	case n < 1_000:
		return fmt.Sprintf("!%d", n)
	case n < 10_000:
		return fmt.Sprintf("!%.1fk", float64(n)/1_000.0)
	case n < 1_000_000:
		return fmt.Sprintf("!%dk", n/1_000)
	case n < 10_000_000:
		return fmt.Sprintf("!%.1fm", float64(n)/1_000_000.0)
	default:
		return fmt.Sprintf("!%dm", n/1_000_000)
	}
}
