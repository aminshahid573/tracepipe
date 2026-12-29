package ui

import "github.com/aminshahid573/tracepipe/internal/ui/components/heatmap"

// minFooterWidth is the minimum terminal width at which the context footer is
// displayed. Narrower terminals hide the footer so the row returns to the table
// instead of showing a truncated hint line.
const (
	minFooterWidth         = 20
	heatmapMinWidth        = 80
	heatmapCardHeight      = heatmap.CardHeight
	heatmapMinTableRows    = 12
	aiSidebarMinSplitWidth = 110
	aiSidebarWidth         = 40
	aiSidebarGap           = 1
)

type screenLayout struct {
	width              int
	height             int
	marginX            int
	marginY            int
	contentW           int
	contentH           int
	mainW              int
	showHeaderRule     bool
	showHeatmap        bool
	hideHeatmapSummary bool
	aiSidebarOpen      bool
	aiFullscreen       bool
	aiSplit            bool
	aiOverlay          bool
	aiSidebarX         int
	aiSidebarY         int
	aiSidebarW         int
	aiSidebarH         int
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
	return computeScreenLayoutWithAIOptions(width, height, hasHeatmap, aiSidebarOpen, false, hasTrace, hasSearch, hasExpr, hasSources, hasError)
}

func computeScreenLayoutWithAIOptions(width, height int, hasHeatmap, aiSidebarOpen, aiFullscreen, hasTrace, hasSearch, hasExpr, hasSources, hasError bool) screenLayout {
	if width <= 0 || height <= 0 {
		return screenLayout{
			width:              width,
			height:             height,
			showHeatmap:        hasHeatmap,
			hideHeatmapSummary: aiSidebarOpen,
			aiSidebarOpen:      aiSidebarOpen,
			aiFullscreen:       aiSidebarOpen && aiFullscreen,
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
		mainW:         contentW,
		aiSidebarOpen: aiSidebarOpen,
		aiFullscreen:  aiSidebarOpen && aiFullscreen,
	}

	used := 1 // primary header line (always 1 line, spans full contentW)
	if contentH >= 3 {
		l.showHeaderRule = true
		used++
	}

	// Place the AI sidebar/overlay directly below the full-width top header
	// and header rule so the header spans cleanly across the entire screen.
	workspaceH := contentH - used
	if workspaceH < 0 {
		workspaceH = 0
	}
	if aiSidebarOpen {
		if !aiFullscreen && width >= aiSidebarMinSplitWidth && contentW >= aiSidebarWidth+aiSidebarGap+20 {
			l.aiSplit = true
			l.aiSidebarW = aiSidebarWidth
			l.aiSidebarH = workspaceH
			l.mainW = contentW - aiSidebarWidth - aiSidebarGap
			l.aiSidebarX = marginX + l.mainW + aiSidebarGap
			l.aiSidebarY = marginY + used
		} else {
			l.aiOverlay = true
			l.aiSidebarW = contentW
			l.aiSidebarH = workspaceH
			l.aiSidebarX = marginX
			l.aiSidebarY = marginY + used
		}
	}
	if hasHeatmap && width >= heatmapMinWidth {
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
