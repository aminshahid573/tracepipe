package heatmap

import (
	"strings"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

var (
	zeroStyles   Styles
	defaultNames = [store.HeatmapSeverityRows]string{"ERR", "WRN", "INF", "DBG"}
)

func (m *Model) rebuild() {
	m.cacheValid = true
	if m.width <= 0 {
		m.rendered = ""
		m.plain = ""
		return
	}

	st := m.styles
	if st == nil {
		st = &zeroStyles
	}

	ic := m.theme.Icons
	if ic.HeatmapEmpty == "" {
		ic = theme.UnicodeIcons()
	}

	lay := overlays.ComputeCardLayout(m.width, CardHeight)
	if lay.BodyW <= 0 || lay.BodyH <= 0 {
		m.rendered = ""
		m.plain = ""
		return
	}

	bodyW := lay.BodyW
	labelGap := "  "
	if bodyW < 16 {
		labelGap = " "
	}
	labelW := 3 + len(labelGap)
	availGridW := bodyW - labelW
	if availGridW < 0 {
		availGridW = 0
	}

	colW := 1
	bucketCols := availGridW
	if availGridW >= store.HeatmapBuckets*2 {
		colW = 2
		bucketCols = store.HeatmapBuckets
	} else if availGridW >= store.HeatmapBuckets {
		colW = 1
		bucketCols = store.HeatmapBuckets
	}
	gridW := bucketCols * colW

	bodyLines := make([]string, 0, lay.BodyH)
	for rowIdx := 0; rowIdx < store.HeatmapSeverityRows && len(bodyLines) < lay.BodyH; rowIdx++ {
		bodyLines = append(bodyLines, renderSeverityRow(
			m.snapshot.Rows[rowIdx],
			defaultNames[rowIdx],
			labelGap,
			bucketCols,
			colW,
			ic,
			st.RowLabels[rowIdx],
			st.RowBuckets[rowIdx],
			st.Empty,
			st.Surface,
		))
	}

	if len(bodyLines) < lay.BodyH {
		bodyLines = append(bodyLines, renderTimeAxisRow(
			labelGap,
			gridW,
			bodyW,
			m.paused,
			st,
		))
	}

	content, _, _, _ := overlays.RenderDialog(m.theme, lay, overlays.DialogSpec{
		OmitTitle: true,
		BodyLines: bodyLines,
	})
	m.rendered = content
	m.plain = ingest.StripControl(content)
}

func renderSeverityRow(
	row store.HeatmapRow,
	fallbackLabel string,
	labelGap string,
	bucketCols int,
	colW int,
	ic theme.Icons,
	labelStyle, bucketStyle, emptyStyle, surfaceStyle interface{ Render(...string) string },
) string {
	lbl := row.Label
	if lbl == "" {
		lbl = fallbackLabel
	}

	var b strings.Builder
	b.WriteString(labelStyle.Render(lbl))
	if labelGap != "" {
		b.WriteString(surfaceStyle.Render(labelGap))
	}
	if bucketCols <= 0 {
		return b.String()
	}

	// Resolve intensities either directly for 60 buckets or via per-row Bin
	// when rendered in a narrow standalone container (< 60 columns).
	var intensities [store.HeatmapBuckets]uint8
	if bucketCols == store.HeatmapBuckets {
		for i := 0; i < store.HeatmapBuckets; i++ {
			intensities[i] = row.Intensity(i)
		}
	} else {
		bins := row.Bin(bucketCols)
		for i := range bins {
			intensities[i] = bins[i].Intensity
		}
	}

	// Group contiguous runs sharing the same style (empty vs non-zero) so ANSI
	// overhead stays minimal while every cell still carries explicit BgBase in
	// solid mode and zero background SGR in transparent mode.
	type runKind uint8
	const (
		runNone runKind = iota
		runEmpty
		runFilled
	)

	var curKind runKind
	var runBuf strings.Builder
	flushRun := func() {
		if runBuf.Len() == 0 {
			return
		}
		if curKind == runEmpty {
			b.WriteString(emptyStyle.Render(runBuf.String()))
		} else {
			b.WriteString(bucketStyle.Render(runBuf.String()))
		}
		runBuf.Reset()
	}

	for i := 0; i < bucketCols; i++ {
		lvl := intensities[i]
		var kind runKind
		var cell string
		if lvl == 0 {
			kind = runEmpty
			if colW == 2 {
				cell = ic.HeatmapEmpty + " "
			} else {
				cell = ic.HeatmapEmpty
			}
		} else {
			kind = runFilled
			idx := int(lvl) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(ic.HeatmapLevels) {
				idx = len(ic.HeatmapLevels) - 1
			}
			g := ic.HeatmapLevels[idx]
			if colW == 2 {
				cell = g + g
			} else {
				cell = g
			}
		}
		if kind != curKind {
			flushRun()
			curKind = kind
		}
		runBuf.WriteString(cell)
	}
	flushRun()

	return b.String()
}

func renderTimeAxisRow(
	labelGap string,
	gridW int,
	bodyW int,
	paused bool,
	st *Styles,
) string {
	var b strings.Builder
	b.WriteString(st.WindowTag.Render("60s"))
	if labelGap != "" {
		b.WriteString(st.Surface.Render(labelGap))
	}
	if gridW > 0 {
		axis := formatTimeAxis(gridW)
		b.WriteString(st.Axis.Render(axis))
	}
	if paused {
		used := 3 + len(labelGap) + gridW
		const pausedText = "PAUSED"
		if rem := bodyW - used; rem >= len(pausedText)+2 {
			b.WriteString(st.Surface.Render(strings.Repeat(" ", rem-len(pausedText))))
			b.WriteString(st.PausedTag.Render(pausedText))
		}
	}
	return b.String()
}

// formatTimeAxis builds a fixed-width ASCII time axis string of length width
// placing muted tick labels (-60s, -45s, -30s, -15s, now) at their exact
// bucket positions without ever overlapping.
func formatTimeAxis(width int) string {
	if width <= 0 {
		return ""
	}
	buf := make([]byte, width)
	for i := range buf {
		buf[i] = ' '
	}

	canPlace := func(pos int, text string) bool {
		if pos < 0 || pos+len(text) > width {
			return false
		}
		// Require 1 blank cell of breathing room on both sides of any existing label.
		start := pos - 1
		if start < 0 {
			start = 0
		}
		end := pos + len(text) + 1
		if end > width {
			end = width
		}
		for i := start; i < end; i++ {
			if buf[i] != ' ' {
				return false
			}
		}
		return true
	}

	place := func(pos int, text string) {
		if !canPlace(pos, text) {
			return
		}
		copy(buf[pos:], text)
	}

	// Highest priority: anchor the left (-60s) and right (now) boundaries first.
	place(0, "-60s")
	place(width-len("now"), "now")

	// Place quarter ticks at exact 15s intervals when space permits.
	place((15*width)/store.HeatmapBuckets, "-45s")
	place((30*width)/store.HeatmapBuckets, "-30s")
	place((45*width)/store.HeatmapBuckets, "-15s")

	return string(buf)
}
