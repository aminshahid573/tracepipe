package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

func buildIncidentTestStore() *store.Store {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	st.AppendBatch([]parser.Entry{
		{
			Time: base.Add(800 * time.Millisecond), HasTime: true, Level: parser.LevelError,
			Service: "api|gateway\x1b[31m", TraceID: "76f3cc95746c1855ec16566f5ebff4b0",
			SpanID: "sp-root", Duration: 800 * time.Millisecond, HasDuration: true,
			Message: "POST /v1/checkout | failed\x1b]52;c;evil\x07",
		},
		{
			Time: base.Add(780 * time.Millisecond), HasTime: true, Level: parser.LevelError,
			Service: "payment", TraceID: "76f3cc95746c1855ec16566f5ebff4b0",
			SpanID: "sp-pay", ParentSpanID: "sp-root", Duration: 669 * time.Millisecond, HasDuration: true,
			Message: "charge gateway timeout",
		},
	})
	return st
}

func TestIncidentCopyReportCombinesSanitizedSummaryAndWaterfall(t *testing.T) {
	st := buildIncidentTestStore()
	m := NewModel(Config{
		Store:          st,
		Mode:           ModeStdin,
		AIConfig:       &ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"},
		NoticeDuration: 10 * time.Millisecond,
		Now:            func() time.Time { return time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC) },
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	// Populate a multi-segment completed AI turn with a tool pill in between.
	m.ai.chat.AppendUser("why did checkout fail?")
	m.ai.chat.BeginAssistantWithMeta("Ollama", "qwen4", time.Now())
	m.ai.chat.AppendAssistantDelta("Inspecting payment trace...")
	m.ai.chat.AppendToolBadgeWithID("t1", "waterfall", "76f3cc95", "2 spans", false)
	m.ai.chat.AppendAssistantDelta("Root cause: \x1b[31mpayment\x1b[0m span `sp-pay` timed out (669ms).\x1b]52;c;bad\x07")
	m.ai.chat.FinishAssistant("", "")

	wantPayload, _, _, _, ok := m.buildIncidentMarkdown(maxCopyBytes)
	if !ok {
		t.Fatal("buildIncidentMarkdown returned ok=false")
	}
	wantPayload = strings.TrimRight(wantPayload, "\n")

	next, cmd := m.executePaletteCommand(paletteCmdCopyIncidentReport)
	m = next.(Model)

	assertClipboardAndNoticeCmd(t, cmd, wantPayload, m.NoticeGen())

	if strings.ContainsAny(wantPayload, "\x1b\x07") {
		t.Fatalf("incident clipboard payload leaked control sequences: %q", wantPayload)
	}
	for _, want := range []string{
		"## Incident Report",
		"### AI Root-Cause Summary",
		"Inspecting payment trace...",
		"Root cause: payment span `sp-pay` timed out (669ms).",
		"### Trace #76f3cc95",
		`api\|gateway`,
		`POST /v1/checkout \| failed`,
		"| Span | Service | Level | Offset | Duration | Critical |",
	} {
		if !strings.Contains(wantPayload, want) {
			t.Errorf("copied incident report missing %q:\n%s", want, wantPayload)
		}
	}

	// Empty store and no AI summary -> shows notice and emits NO clipboard command.
	emptyM := NewModel(Config{
		Store:          store.New(store.Config{MaxEntries: 10}),
		Mode:           ModeStdin,
		NoticeDuration: 10 * time.Millisecond,
	})
	next, _ = emptyM.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	emptyM = next.(Model)
	next, emptyCmd := emptyM.executePaletteCommand(paletteCmdCopyIncidentReport)
	emptyM = next.(Model)
	assertNoClipboardCmd(t, emptyCmd, emptyM.NoticeGen())
}

func TestIncidentExportFileNeverOverwritesSilently(t *testing.T) {
	st := buildIncidentTestStore()
	fixedNow := time.Date(2026, 12, 29, 12, 30, 45, 0, time.UTC)
	m := NewModel(Config{
		Store:    st,
		Mode:     ModeStdin,
		AIConfig: &ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"},
		Now:      func() time.Time { return fixedNow },
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 28})
	m = next.(Model)

	m.ai.chat.AppendUser("root cause?")
	m.ai.chat.BeginAssistantWithMeta("Ollama", "qwen4", fixedNow)
	m.ai.chat.AppendAssistantDelta("Root cause: payment timeout on `sp-pay`.")
	m.ai.chat.FinishAssistant("", "")

	next, _ = m.executePaletteCommand(paletteCmdExportIncidentReport)
	m = next.(Model)
	if !m.ExportOpen() {
		t.Fatal("expected export dialog to open for incident report")
	}
	if !strings.HasPrefix(m.Export().Path(), "tracepipe-incident-") || !strings.HasSuffix(m.Export().Path(), ".md") {
		t.Fatalf("unexpected default incident filename: %q", m.Export().Path())
	}

	// Point at an existing file to verify overwrite protection.
	dir := t.TempDir()
	target := filepath.Join(dir, "incident.md")
	original := "do not clobber silently\n"
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatalf("seed file: %v", err)
	}

	// Replace path and press Enter.
	cmd := m.startExport(target, false)
	msg := cmd()
	next, _ = m.Update(msg)
	m = next.(Model)

	if !m.ExportOpen() || m.Export().Stage() != overlays.ExportStageConfirmOverwrite {
		t.Fatalf("expected ExportStageConfirmOverwrite, open=%v stage=%v", m.ExportOpen(), m.Export().Stage())
	}
	gotBefore, _ := os.ReadFile(target)
	if string(gotBefore) != original {
		t.Fatalf("existing file was modified before overwrite confirmation: %q", string(gotBefore))
	}

	// Confirm overwrite explicitly with 'y'.
	next, ovCmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	next, _ = m.Update(ovCmd())
	m = next.(Model)

	if m.ExportOpen() {
		t.Fatal("export dialog should close after confirmed overwrite")
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read exported incident file: %v", err)
	}
	content := string(data)
	if strings.ContainsAny(content, "\x1b\x07") {
		t.Fatalf("exported incident file leaked control sequences: %q", content)
	}
	for _, want := range []string{"## Incident Report", "Root cause: payment timeout on `sp-pay`.", "### Trace #76f3cc95"} {
		if !strings.Contains(content, want) {
			t.Errorf("exported incident file missing %q:\n%s", want, content)
		}
	}
}

func TestIncidentExportNotExposedAsAIToolAndViewModesSafe(t *testing.T) {
	// Strict AI tool whitelist must never allow export/copy/clipboard/file-write tools.
	for _, forbidden := range []string{
		"export_incident",
		"copy_incident",
		"export_markdown",
		"copy_to_clipboard",
		"write_file",
		"export_jsonl",
		"shell",
	} {
		if ai.IsAllowedTool(forbidden) {
			t.Errorf("forbidden mutating tool %q must not be in AI whitelist", forbidden)
		}
	}

	// Render incident export modal across ASCII, NO_COLOR, transparent, 80x24 and 180x50.
	st := buildIncidentTestStore()
	for _, tc := range []struct {
		name        string
		th          theme.Theme
		ascii       bool
		transparent bool
		w, h        int
	}{
		{name: "80x24 default", th: theme.Default(true), w: 80, h: 24},
		{name: "180x50 ASCII NO_COLOR", th: theme.NoColor(), ascii: true, w: 180, h: 50},
		{name: "110x32 transparent", th: theme.Default(true), transparent: true, w: 110, h: 32},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &th, ASCII: tc.ascii, Transparent: tc.transparent})
			next, _ := m.Update(tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
			m = next.(Model)
			next, _ = m.executePaletteCommand(paletteCmdExportIncidentReport)
			m = next.(Model)

			v1 := m.View().Content
			v2 := m.View().Content
			if v1 != v2 {
				t.Fatal("View() must be deterministic with no I/O")
			}
			if tc.th.IsNoColor() && strings.Contains(v1, "\x1b") {
				t.Fatalf("NO_COLOR emitted ANSI:\n%q", v1)
			}
			if !strings.Contains(ingest.StripControl(v1), "Export Incident Report") {
				t.Errorf("missing Export Incident Report dialog title:\n%s", ingest.StripControl(v1))
			}
		})
	}
}
