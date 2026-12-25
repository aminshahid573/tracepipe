package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/demo"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
)

func TestModelDemoModeWorkflow(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	fixedNow := func() time.Time {
		return time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)
	}

	g := demo.New(demo.Config{Seed: 2026, Now: fixedNow})
	st := store.New(store.Config{MaxEntries: 1000, Now: fixedNow})
	grouper := ingest.NewGrouper()
	var lineNum int64
	for _, batch := range g.InitialBatches() {
		var parsed []parser.Entry
		for _, raw := range batch {
			lineNum++
			line := ingest.Line{
				Text:    ingest.StripLineControl(raw),
				Raw:     raw,
				LineNum: lineNum,
			}
			for _, rec := range grouper.Push(line) {
				parsed = append(parsed, parser.ParseRecord(rec))
			}
		}
		for _, rec := range grouper.Flush() {
			parsed = append(parsed, parser.ParseRecord(rec))
		}
		st.AppendBatch(parsed)
	}

	m := NewModel(Config{Store: st, Mode: ModeDemo})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	m = next.(Model)

	plain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"LIVE", "mode:demo", "api-gateway", "payment", "ERR"} {
		if !strings.Contains(plain, want) {
			t.Errorf("180x50 demo view missing %q:\n%s", want, plain)
		}
	}

	// Follow mode sits on the last entry (most recent trace: slow payment timeout ERROR).
	sel, ok := m.Table().SelectedEntry()
	if !ok {
		t.Fatal("expected selected entry in demo table")
	}
	if sel.Entry.Level != parser.LevelError {
		t.Fatalf("latest demo entry level = %v, want ERROR", sel.Entry.Level)
	}

	// Press 't' for trace view, then 'w' for waterfall.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 't', Text: "t"})
	if !m.TraceActive() {
		t.Fatal("expected 't' to isolate the latest demo error trace")
	}
	tracePlain := ingest.StripControl(m.View().Content)
	for _, svc := range demo.Services {
		if !strings.Contains(tracePlain, svc) {
			t.Errorf("trace view missing service %q", svc)
		}
	}

	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Text: "w"})
	if !m.WaterfallActive() {
		t.Fatal("expected 'w' to open waterfall for the demo error trace")
	}
	wfPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(wfPlain, "charge gateway timeout") {
		t.Errorf("waterfall missing slow critical-path span 'charge gateway timeout':\n%s", wfPlain)
	}
	if strings.Contains(wfPlain, "missing span") {
		t.Errorf("waterfall unexpectedly reported missing span fields:\n%s", wfPlain)
	}

	// Exit waterfall + trace view, jump backward to a panicking error, and verify
	// Inspector renders the attached Go stack trace.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

	foundPanic := false
	for i := 0; i < 12; i++ {
		if cur, ok := m.Table().SelectedEntry(); ok && cur.Entry.Stack != "" {
			foundPanic = true
			break
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'N', Text: "N"})
	}
	if !foundPanic {
		t.Fatal("did not reach a demo error entry with attached Go panic stack via N")
	}

	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.InspectorOpen() {
		t.Fatal("expected Enter to open inspector on panicking demo error")
	}
	inspPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(inspPlain, "panic: sql: transaction has already been rolled back") {
		t.Errorf("inspector missing attached Go panic stack:\n%s", inspPlain)
	}
}
