package ui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

const (
	paletteCmdSearch               = "search"
	paletteCmdFilterExpr           = "filter_expr"
	paletteCmdNLFilter             = "nl_filter"
	paletteCmdToggleDebug          = "toggle_debug"
	paletteCmdToggleInfo           = "toggle_info"
	paletteCmdToggleWarn           = "toggle_warn"
	paletteCmdToggleError          = "toggle_error"
	paletteCmdErrorsOnly           = "errors_only"
	paletteCmdServices             = "services"
	paletteCmdTracePivot           = "trace_pivot"
	paletteCmdWaterfall            = "waterfall"
	paletteCmdToggleHeatmap        = "toggle_heatmap"
	paletteCmdHeatmapMode          = "heatmap_mode"
	paletteCmdHeatmapResolution    = "heatmap_resolution"
	paletteCmdToggleAI             = "toggle_ai_sidebar"
	paletteCmdToggleAIFullscreen   = "toggle_ai_fullscreen"
	paletteCmdAISetup              = "ai_setup"
	paletteCmdAIModel              = "ai_model"
	paletteCmdInspect              = "inspect"
	paletteCmdPause                = "pause"
	paletteCmdCopyLine             = "copy_line"
	paletteCmdCopyTrace            = "copy_trace"
	paletteCmdCopyTraceMarkdown    = "copy_trace_markdown"
	paletteCmdCopyIncidentReport   = "copy_incident_report"
	paletteCmdExportIncidentReport = "export_incident_report"
	paletteCmdExport               = "export"
	paletteCmdPinField             = "pin_field"
	paletteCmdNextError            = "next_error"
	paletteCmdPrevError            = "prev_error"
	paletteCmdContext              = "context"
	paletteCmdMarkTrace            = "mark_trace"
	paletteCmdDiffTraces           = "diff_traces"
	paletteCmdThemes               = "themes"
	paletteCmdPreferences          = "preferences"
	paletteCmdToggleBackground     = "toggle_background"
	paletteCmdHelp                 = "help"
	paletteCmdQuit                 = "quit"
)

// CommandPaletteOpen reports whether the floating command palette modal is open.
func (m Model) CommandPaletteOpen() bool {
	return m.commandPaletteOpen
}

// CommandPalette returns a value copy of the command palette overlay model.
func (m Model) CommandPalette() overlays.CommandPalette {
	return m.commandPalette
}

func (m Model) paletteCommands() []overlays.PaletteCommand {
	bgName := "Disable Background Color"
	if m.transparent {
		bgName = "Enable Background Color"
	}
	hmModeName := "Heatmap Mode: Switch to Service"
	if m.heatmapMode() == store.HeatmapModeService {
		hmModeName = "Heatmap Mode: Switch to Severity"
	}
	hmResName := "Heatmap Resolution: Switch to 60m (Log Time)"
	if m.heatmapResolution() == store.HeatmapResolution60m {
		hmResName = "Heatmap Resolution: Switch to 60s (Live)"
	}
	return []overlays.PaletteCommand{
		{ID: paletteCmdSearch, Name: "Search Logs", Shortcut: "/"},
		{ID: paletteCmdFilterExpr, Name: "Filter Expression", Shortcut: "f"},
		{ID: paletteCmdNLFilter, Name: "Filter from Description", Shortcut: "/?"},
		{ID: paletteCmdToggleDebug, Name: "Toggle DEBUG Level", Shortcut: "1"},
		{ID: paletteCmdToggleInfo, Name: "Toggle INFO Level", Shortcut: "2"},
		{ID: paletteCmdToggleWarn, Name: "Toggle WARN Level", Shortcut: "3"},
		{ID: paletteCmdToggleError, Name: "Toggle ERROR Level", Shortcut: "4"},
		{ID: paletteCmdErrorsOnly, Name: "Errors Only", Shortcut: "e"},
		{ID: paletteCmdServices, Name: "Filter by Service", Shortcut: "s"},
		{ID: paletteCmdTracePivot, Name: "Isolate Trace", Shortcut: "t"},
		{ID: paletteCmdWaterfall, Name: "Span Waterfall", Shortcut: "w"},
		{ID: paletteCmdToggleHeatmap, Name: "Toggle Heatmap", Shortcut: "h"},
		{ID: paletteCmdHeatmapMode, Name: hmModeName},
		{ID: paletteCmdHeatmapResolution, Name: hmResName},
		{ID: paletteCmdToggleAI, Name: "Toggle AI Sidebar", Shortcut: "a"},
		{ID: paletteCmdToggleAIFullscreen, Name: "Toggle AI Fullscreen", Shortcut: "ctrl+f"},
		{ID: paletteCmdAIModel, Name: "Switch AI Model", Shortcut: "M"},
		{ID: paletteCmdAISetup, Name: "AI Setup / Provider"},
		{ID: paletteCmdInspect, Name: "Inspect Entry", Shortcut: "enter"},
		{ID: paletteCmdPause, Name: "Pause / Resume", Shortcut: "space"},
		{ID: paletteCmdCopyLine, Name: "Copy Line", Shortcut: "y"},
		{ID: paletteCmdCopyTrace, Name: "Copy Trace", Shortcut: "Y"},
		{ID: paletteCmdCopyTraceMarkdown, Name: "Copy Trace as Markdown"},
		{ID: paletteCmdCopyIncidentReport, Name: "Copy Incident Report (Markdown)"},
		{ID: paletteCmdExportIncidentReport, Name: "Export Incident Report (.md)"},
		{ID: paletteCmdExport, Name: "Export JSONL", Shortcut: "x"},
		{ID: paletteCmdPinField, Name: "Pin Field Column", Shortcut: "p"},
		{ID: paletteCmdNextError, Name: "Next Error", Shortcut: "n"},
		{ID: paletteCmdPrevError, Name: "Previous Error", Shortcut: "N"},
		{ID: paletteCmdContext, Name: "Surrounding Context", Shortcut: "c"},
		{ID: paletteCmdMarkTrace, Name: "Mark Trace for Diff", Shortcut: "m"},
		{ID: paletteCmdDiffTraces, Name: "Diff Marked Traces", Shortcut: "d"},
		{ID: paletteCmdThemes, Name: "Themes"},
		{ID: paletteCmdPreferences, Name: "Preferences"},
		{ID: paletteCmdToggleBackground, Name: bgName},
		{ID: paletteCmdHelp, Name: "Help", Shortcut: "?"},
		{ID: paletteCmdQuit, Name: "Quit", Shortcut: "q"},
	}
}

func (m *Model) openCommandPalette() tea.Cmd {
	if m.commandPaletteOpen {
		return m.commandPalette.Focus()
	}
	m.commandPaletteOpen = true
	m.commandPalette.SetSize(m.width, m.height)
	return m.commandPalette.Open(m.paletteCommands())
}

func (m *Model) closeCommandPalette() {
	m.commandPaletteOpen = false
	m.commandPalette.Close()
}

func (m Model) updateCommandPaletteKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	m.commandPalette, cmd = m.commandPalette.Update(msg)
	if m.commandPalette.ConsumeClose() {
		m.closeCommandPalette()
		return m, nil
	}
	if id, ok := m.commandPalette.ConsumeAction(); ok {
		return m.executePaletteCommand(id)
	}
	return m, cmd
}

func (m Model) canUseStreamFilters() bool {
	return !m.diffActive() && !m.waterfallActive() && !m.contextActive()
}

func (m *Model) dismissInlineInputs() {
	changed := false
	if m.searchOpen {
		m.searchOpen = false
		m.searchInput.Blur()
		m.searchErr = ""
		m.editCancel = nil
		changed = true
	}
	if m.exprOpen {
		m.exprOpen = false
		m.exprInput.Blur()
		m.exprErr = ""
		m.exprCancel = nil
		changed = true
	}
	if changed {
		m.resizeTable()
	}
}

func (m Model) executePaletteCommand(id string) (tea.Model, tea.Cmd) {
	m.closeCommandPalette()

	switch id {
	case paletteCmdSearch:
		if !m.canUseStreamFilters() {
			return m, m.setTimedNotice("Search is available in stream and trace views")
		}
		m.inspectorOpen = false
		if m.exprOpen {
			m.exprOpen = false
			m.exprInput.Blur()
			m.exprErr = ""
			m.exprCancel = nil
		}
		return m, m.openSearch()

	case paletteCmdFilterExpr:
		if !m.canUseStreamFilters() {
			return m, m.setTimedNotice("Filter expressions are available in stream and trace views")
		}
		m.inspectorOpen = false
		if m.searchOpen {
			m.searchOpen = false
			m.searchInput.Blur()
			m.searchErr = ""
			m.editCancel = nil
		}
		return m, m.openExpr()

	case paletteCmdNLFilter:
		return m, m.openNLFilter("")

	case paletteCmdToggleDebug:
		if !m.canUseStreamFilters() {
			return m, m.setTimedNotice("Level filters are available in stream and trace views")
		}
		m.inspectorOpen = false
		return m, m.toggleLevel(parser.LevelDebug)

	case paletteCmdToggleInfo:
		if !m.canUseStreamFilters() {
			return m, m.setTimedNotice("Level filters are available in stream and trace views")
		}
		m.inspectorOpen = false
		return m, m.toggleLevel(parser.LevelInfo)

	case paletteCmdToggleWarn:
		if !m.canUseStreamFilters() {
			return m, m.setTimedNotice("Level filters are available in stream and trace views")
		}
		m.inspectorOpen = false
		return m, m.toggleLevel(parser.LevelWarn)

	case paletteCmdToggleError:
		if !m.canUseStreamFilters() {
			return m, m.setTimedNotice("Level filters are available in stream and trace views")
		}
		m.inspectorOpen = false
		return m, m.toggleLevel(parser.LevelError)

	case paletteCmdErrorsOnly:
		if !m.canUseStreamFilters() {
			return m, m.setTimedNotice("Level filters are available in stream and trace views")
		}
		m.inspectorOpen = false
		return m, m.toggleErrorsOnly()

	case paletteCmdServices:
		if !m.canUseStreamFilters() {
			return m, m.setTimedNotice("Service filter is available in stream and trace views")
		}
		m.inspectorOpen = false
		m.dismissInlineInputs()
		return m, m.openServicePicker()

	case paletteCmdTracePivot:
		if m.diffActive() {
			return m, m.setTimedNotice("Exit diff view to isolate a trace")
		}
		m.inspectorOpen = false
		m.dismissInlineInputs()
		if m.contextActive() {
			return m, m.pivotFromContext(false)
		}
		if m.waterfallActive() {
			return m, m.exitWaterfallToTrace()
		}
		return m, m.pivotToSelectedTrace()

	case paletteCmdWaterfall:
		if m.diffActive() {
			return m, m.setTimedNotice("Exit diff view to open waterfall")
		}
		if m.waterfallActive() {
			m.inspectorOpen = false
			return m, m.setTimedNotice("Already in waterfall view")
		}
		m.inspectorOpen = false
		m.dismissInlineInputs()
		if m.contextActive() {
			return m, m.pivotFromContext(true)
		}
		m.openWaterfall()
		return m, nil

	case paletteCmdToggleHeatmap:
		m.inspectorOpen = false
		return m, m.toggleHeatmap()

	case paletteCmdHeatmapMode:
		m.inspectorOpen = false
		return m, m.toggleHeatmapMode()

	case paletteCmdHeatmapResolution:
		m.inspectorOpen = false
		return m, m.toggleHeatmapResolution()

	case paletteCmdToggleAI:
		m.inspectorOpen = false
		return m, m.ToggleAISidebar()

	case paletteCmdToggleAIFullscreen:
		m.inspectorOpen = false
		return m, m.ToggleAIFullscreen()

	case paletteCmdAIModel:
		m.inspectorOpen = false
		return m, m.openAIModelPicker()

	case paletteCmdAISetup:
		m.inspectorOpen = false
		return m, m.openAISetup()

	case paletteCmdInspect:
		if m.inspectorOpen {
			return m, nil
		}
		var (
			entry store.StoredEntry
			ok    bool
		)
		switch {
		case m.diffActive():
			entry, _, ok = m.diffView.SelectedEntry()
		case m.waterfallActive():
			entry, ok = m.waterfall.SelectedEntry()
		default:
			entry, ok = m.table.SelectedEntry()
		}
		if !ok {
			return m, m.setTimedNotice("No entry selected")
		}
		m.dismissInlineInputs()
		m.inspectorOpen = true
		m.inspector.SetSize(m.width, m.height)
		m.inspector.SetEntry(entry)
		return m, nil

	case paletteCmdPause:
		return m, m.togglePause()

	case paletteCmdCopyLine:
		return m, m.copySelectedLine()

	case paletteCmdCopyTrace:
		return m, m.copySelectedTrace()

	case paletteCmdCopyTraceMarkdown:
		return m, m.copySelectedTraceMarkdown()

	case paletteCmdCopyIncidentReport:
		return m, m.copyIncidentReportMarkdown()

	case paletteCmdExportIncidentReport:
		m.inspectorOpen = false
		m.dismissInlineInputs()
		return m, m.openIncidentExportDialog()

	case paletteCmdExport:
		if m.diffActive() {
			return m, m.setTimedNotice("Export is unavailable in diff view")
		}
		m.inspectorOpen = false
		m.dismissInlineInputs()
		return m, m.openExportDialog()

	case paletteCmdPinField:
		if m.diffActive() || m.waterfallActive() {
			return m, m.setTimedNotice("Field pinning is available in table views")
		}
		m.dismissInlineInputs()
		return m, m.openFieldPicker()

	case paletteCmdNextError:
		m.inspectorOpen = false
		m.jumpError(true)
		return m, nil

	case paletteCmdPrevError:
		m.inspectorOpen = false
		m.jumpError(false)
		return m, nil

	case paletteCmdContext:
		if m.diffActive() {
			return m, m.setTimedNotice("Context is unavailable in diff view")
		}
		m.inspectorOpen = false
		m.dismissInlineInputs()
		if m.waterfallActive() {
			return m, m.openContextFromWaterfall()
		}
		if m.contextActive() {
			if entry, ok := m.table.SelectedEntry(); ok && entry.Seq != m.context.anchorSeq {
				return m, m.recenterContext(entry)
			}
			return m, m.exitContextView()
		}
		return m, m.openContext()

	case paletteCmdMarkTrace:
		if m.diffActive() {
			return m, m.setTimedNotice("Exit diff view to mark a trace")
		}
		m.inspectorOpen = false
		return m, m.markSelectedTrace()

	case paletteCmdDiffTraces:
		if m.diffActive() {
			m.inspectorOpen = false
			return m, m.setTimedNotice("Already in diff view")
		}
		m.inspectorOpen = false
		m.dismissInlineInputs()
		return m, m.openDiff()

	case paletteCmdThemes:
		return m, m.OpenThemePicker()

	case paletteCmdPreferences:
		m.OpenPreferences()
		return m, nil

	case paletteCmdToggleBackground:
		return m, m.toggleTransparent()

	case paletteCmdHelp:
		m.helpOpen = true
		m.help.SetSize(m.width, m.height)
		m.help.ResetScroll()
		return m, nil

	case paletteCmdQuit:
		return m.openQuitDialog()
	}

	return m, nil
}
