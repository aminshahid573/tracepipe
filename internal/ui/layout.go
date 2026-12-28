package ui

import "github.com/aminshahid573/tracepipe/internal/ui/components/heatmap"

// minFooterWidth is the minimum terminal width at which the context footer is
// displayed. Narrower terminals hide the footer so the row returns to the table
// instead of showing a truncated hint line.
const (
	minFooterWidth      = 20
	heatmapMinWidth     = 120
	heatmapMinHeight    = 32
	heatmapCardHeight   = heatmap.CardHeight
	heatmapMinTableRows = 12
)

type screenLayout struct {
	width              int
	height             int
	marginX            int
	marginY            int
	contentW           int
	contentH           int
	showHeaderRule     bool
	showHeatmap        bool
	hideHeatmapSummary bool
	aiSidebarOpen      bool
	heatmapY           int
	heatmapHeight      int
	showTrace          bool
	showSearch         bool
	searchY            int
	showExpr           bool
	exprY              int
	showSources        bool
	showError          bool
	showFooter         bool
	tableY             int
	tableHeight        int
}

// computeLayout insets the app by a 1-cell outer margin on all four sides
// (when width >= 4 / height >= 4) and divides the inner area into the top
// header line, a 1-line separator rule below it (when contentH >= 3), an
// optional single-line search bar directly below the rule, optional error and
// source lines, the virtualized table viewport, and an optional context footer.
func computeLayout(width, height int, hasSearch, hasSources, hasError bool) screenLayout {
	return computeScreenLayout(width, height, false, hasSearch, false, hasSources, hasError)
}

func computeScreenLayout(width, height int, hasTrace, hasSearch, hasExpr, hasSources, hasError bool) screenLayout {
	return computeScreenLayoutWithHeatmap(width, height, false, hasTrace, hasSearch, hasExpr, hasSources, hasError)
}

func computeScreenLayoutWithHeatmap(width, height int, hasHeatmap, hasTrace, hasSearch, hasExpr, hasSources, hasError bool) screenLayout {
	return computeScreenLayoutWithOptions(width, height, hasHeatmap, false, hasTrace, hasSearch, hasExpr, hasSources, hasError)
}

func computeScreenLayoutWithOptions(width, height int, hasHeatmap, aiSidebarOpen, hasTrace, hasSearch, hasExpr, hasSources, hasError bool) screenLayout {
	if width <= 0 || height <= 0 {
		return screenLayout{
			width:              width,
			height:             height,
			showHeatmap:        hasHeatmap,
			hideHeatmapSummary: aiSidebarOpen,
			aiSidebarOpen:      aiSidebarOpen,
			showTrace:          hasTrace,
			showSearch:         hasSearch,
			showExpr:           hasExpr,
			showSources:        hasSources,
			showError:          hasError,
			showFooter:         true,
		}
	}

	marginX := 0
	if width >= 4 {
		marginX = 1
	}
	marginY := 0
	if height >= 4 {
		marginY = 1
	}

	contentW := width - 2*marginX
	contentH := height - 2*marginY

	l := screenLayout{
		width:         width,
		height:        height,
		marginX:       marginX,
		marginY:       marginY,
		contentW:      contentW,
		contentH:      contentH,
		aiSidebarOpen: aiSidebarOpen,
	}

	used := 1 // primary header line (always 1 line)
	if contentH >= 3 {
		l.showHeaderRule = true
		used++
	}
	if hasHeatmap && width >= heatmapMinWidth && height >= heatmapMinHeight {
		// Reserve space for optional chrome rows + footer so showing the
		// heatmap always leaves at least heatmapMinTableRows visible log rows
		// plus the 1-line table header.
		extraChrome := 0
		if hasTrace {
			extraChrome++
		}
		if hasSearch {
			extraChrome++
		}
		if hasExpr {
			extraChrome++
		}
		if hasError {
			extraChrome++
		}
		if hasSources {
			extraChrome++
		}
		if width >= minFooterWidth {
			extraChrome++
		}
		if contentH-used-extraChrome-heatmapCardHeight >= heatmapMinTableRows+1 {
			l.showHeatmap = true
			l.hideHeatmapSummary = aiSidebarOpen
			l.heatmapY = marginY + used
			l.heatmapHeight = heatmapCardHeight
			used += heatmapCardHeight
		}
	}
	if hasTrace && used < contentH {
		l.showTrace = true
		used++
	}
	if hasSearch && used < contentH {
		l.showSearch = true
		l.searchY = marginY + used
		used++
	}
	if hasExpr && used < contentH {
		l.showExpr = true
		l.exprY = marginY + used
		used++
	}
	if hasError && used < contentH {
		l.showError = true
		used++
	}
	// Reserve sources line only when enough vertical space remains for table + footer.
	if hasSources && contentH-used >= 4 {
		l.showSources = true
		used++
	}
	l.tableY = marginY + used
	if width >= minFooterWidth && contentH-used >= 2 {
		l.showFooter = true
		used++
	}

	l.tableHeight = contentH - used
	if l.tableHeight < 0 {
		l.tableHeight = 0
	}
	return l
}
