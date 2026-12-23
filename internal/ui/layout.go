package ui

// minFooterWidth is the minimum terminal width at which the context footer is
// displayed. Narrower terminals hide the footer so the row returns to the table
// instead of showing a truncated hint line.
const minFooterWidth = 20

type screenLayout struct {
	width       int
	height      int
	showSearch  bool
	searchY     int
	showSources bool
	showError   bool
	showFooter  bool
	tableY      int
	tableHeight int
}

// computeLayout divides the terminal area into top status line, optional
// single-line search bar, optional error and source lines, the main virtualized
// table viewport, and an optional context footer line.
func computeLayout(width, height int, hasSearch, hasSources, hasError bool) screenLayout {
	if width <= 0 || height <= 0 {
		return screenLayout{
			width:       width,
			height:      height,
			showSearch:  hasSearch,
			showSources: hasSources,
			showError:   hasError,
			showFooter:  true,
		}
	}

	l := screenLayout{
		width:  width,
		height: height,
	}

	used := 1 // primary status line (always 1 line)
	if hasSearch && used < height {
		l.showSearch = true
		l.searchY = used
		used++
	}
	if hasError && used < height {
		l.showError = true
		used++
	}
	// Reserve sources line only when enough vertical space remains for table + footer.
	if hasSources && height-used >= 4 {
		l.showSources = true
		used++
	}
	l.tableY = used
	if width >= minFooterWidth && height-used >= 2 {
		l.showFooter = true
		used++
	}

	l.tableHeight = height - used
	if l.tableHeight < 0 {
		l.tableHeight = 0
	}
	return l
}
