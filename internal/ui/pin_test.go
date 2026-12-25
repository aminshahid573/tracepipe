package ui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

func newPinTestModel(w, h int, th *theme.Theme, ascii bool) (Model, *store.Store) {
	st := store.New(store.Config{MaxEntries: 200})
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	entries := []parser.Entry{
		{
			Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api-gateway",
			TraceID: "tr-1", SpanID: "sp-1", Duration: 120 * time.Millisecond, HasDuration: true,
			Message: "POST /checkout", IsJSON: true,
			Fields: map[string]any{
				"http":   map[string]any{"status": json.Number("200"), "method": "POST"},
				"userId": "usr_10",
			},
		},
		{
			Time: base.Add(30 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "payment",
			TraceID: "tr-1", SpanID: "sp-2", ParentSpanID: "sp-1", Duration: 80 * time.Millisecond, HasDuration: true,
			Message: "charge declined", IsJSON: true,
			Fields: map[string]any{
				"http":     map[string]any{"status": json.Number("502"), "method": "POST"},
				"userId":   "usr_10",
				"provider": "stripe",
			},
		},
		{
			Time: base.Add(60 * time.Millisecond), HasTime: true, Level: parser.LevelWarn, Service: "worker",
			TraceID: "tr-2",
			Message: "plain non-json line", IsJSON: false,
		},
	}
	st.AppendBatch(entries)

	m := NewModel(Config{
		Store: st,
		Mode:  ModeStdin,
		Theme: th,
		ASCII: ascii,
	})
	m.table.SetLocation(time.UTC)
	if w > 0 && h > 0 {
		next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
		m = next.(Model)
	}
	return m, st
}

func TestModelFieldPinningEndToEndAndPersistence(t *testing.T) {
	m, _ := newPinTestModel(80, 24, nil, false)
	// Select row 1 (payment error JSON entry).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'k', Text: "k"})

	// Press 'p' to open field picker.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	if !m.FieldPickerOpen() {
		t.Fatal("expected field picker to open on 'p'")
	}
	if v := m.View(); v.Cursor == nil {
		t.Fatal("expected non-nil terminal cursor while field picker is open")
	}

	// Verify ctrl+p stays unbound (reserved for M5.6 command palette).
	curBefore := m.FieldPicker().Cursor()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if m.FieldPicker().Cursor() != curBefore || m.FieldPicker().Query() != "" {
		t.Fatalf("ctrl+p must be ignored in field picker: cursor=%d query=%q",
			m.FieldPicker().Cursor(), m.FieldPicker().Query())
	}

	// Filter to http.status and press enter to pin it.
	m = typePickerChars(m, "http.status")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.FieldPickerOpen() {
		t.Fatal("expected field picker to close on enter")
	}
	if got := m.PinnedFields(); !slices.Equal(got, []string{"http.status"}) {
		t.Fatalf("PinnedFields() = %v, want [http.status]", got)
	}
	if m.Notice() != "Pinned http.status" {
		t.Fatalf("Notice() = %q, want %q", m.Notice(), "Pinned http.status")
	}

	// Verify 80x24 screen renders pinned column header and values at exact width.
	plain80 := ingest.StripControl(m.View().Content)
	lines80 := strings.Split(m.View().Content, "\n")
	if len(lines80) != 24 {
		t.Fatalf("80x24 rendered %d lines, want 24", len(lines80))
	}
	for i, line := range lines80 {
		if w := lipgloss.Width(line); w != 80 {
			t.Errorf("80x24 line %d width = %d, want 80", i, w)
		}
	}
	if !strings.Contains(plain80, "http.stat…") || !strings.Contains(plain80, "502") || !strings.Contains(plain80, "200") {
		t.Errorf("80x24 view missing pinned header/values:\n%s", plain80)
	}

	// Pin a second custom dotted field via 'p' -> type custom path -> enter.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	m = typePickerChars(m, "meta.region")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.PinnedFields(); !slices.Equal(got, []string{"http.status", "meta.region"}) {
		t.Fatalf("PinnedFields() = %v, want [http.status meta.region]", got)
	}

	// Resize to 180x50 and verify full exact-case headers render cleanly.
	next, _ := m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	m = next.(Model)
	lines180 := strings.Split(m.View().Content, "\n")
	if len(lines180) != 50 {
		t.Fatalf("180x50 rendered %d lines, want 50", len(lines180))
	}
	for i, line := range lines180 {
		if w := lipgloss.Width(line); w != 180 {
			t.Errorf("180x50 line %d width = %d, want 180", i, w)
		}
	}
	plain180 := ingest.StripControl(m.View().Content)
	if !strings.Contains(plain180, "http.status") || !strings.Contains(plain180, "meta.region") {
		t.Errorf("180x50 view missing full exact-case pinned headers:\n%s", plain180)
	}

	// Pinned columns persist across search filter + esc clear.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	m = typePickerChars(m, "charge")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if got := m.PinnedFields(); !slices.Equal(got, []string{"http.status", "meta.region"}) {
		t.Fatalf("PinnedFields() after esc = %v, want preserved", got)
	}

	// Clear all pinned fields via the top clear row.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyHome})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.PinnedFields(); len(got) != 0 {
		t.Fatalf("PinnedFields() after clear = %v, want nil", got)
	}
	if m.Notice() != "Cleared pinned fields" {
		t.Fatalf("Notice() = %q, want %q", m.Notice(), "Cleared pinned fields")
	}
}

func TestModelFieldPinningBoundedDiscovery(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 200})
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	// 30 old entries with "old_only" (> 50 entries back from tail).
	for i := range 30 {
		st.Append(parser.Entry{
			Time: base.Add(time.Duration(i) * time.Millisecond), HasTime: true,
			Level: parser.LevelInfo, Service: "svc", Message: "old", IsJSON: true,
			Fields: map[string]any{"old_only": "v"},
		})
	}
	// 50 recent entries with "recent_field".
	for i := range 49 {
		st.Append(parser.Entry{
			Time: base.Add(time.Duration(30+i) * time.Millisecond), HasTime: true,
			Level: parser.LevelInfo, Service: "svc", Message: "recent", IsJSON: true,
			Fields: map[string]any{"recent_field": fmt.Sprintf("%d", i)},
		})
	}
	// Selected final entry has deep 6-level nesting plus 120 keys to verify
	// depth <= 4 and total key cap <= 100.
	many := make(map[string]any, 125)
	many["deep"] = map[string]any{
		"l2": map[string]any{
			"l3": map[string]any{
				"l4": map[string]any{
					"l5": map[string]any{
						"l6": "too_deep",
					},
				},
			},
		},
	}
	for i := range 120 {
		many[fmt.Sprintf("k_%03d", i)] = i
	}
	st.Append(parser.Entry{
		Time: base.Add(100 * time.Millisecond), HasTime: true,
		Level: parser.LevelInfo, Service: "svc", Message: "selected", IsJSON: true,
		Fields: many,
	})

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)

	opts, _ := m.fieldPickerOptions()
	if len(opts) > pinDiscoverMaxKeys {
		t.Fatalf("discovered %d keys, want <= %d", len(opts), pinDiscoverMaxKeys)
	}
	keySet := make(map[string]bool, len(opts))
	for _, opt := range opts {
		keySet[opt.Key] = true
		if strings.Count(opt.Key, ".") >= pinDiscoverMaxDepth {
			t.Errorf("discovered key %q exceeds depth %d", opt.Key, pinDiscoverMaxDepth)
		}
	}
	if keySet["old_only"] {
		t.Error("expected old_only (>50 entries old) to be excluded by bounded discovery")
	}
	if !keySet["deep.l2.l3.l4"] {
		t.Errorf("expected depth-4 key deep.l2.l3.l4 to be discovered; got keys=%v", opts[:min(10, len(opts))])
	}
	if keySet["deep.l2.l3.l4.l5"] || keySet["deep.l2.l3.l4.l5.l6"] {
		t.Error("expected depth > 4 keys not to be discovered")
	}
}

func TestModelFieldPinningTraceContextInspectorAndLayering(t *testing.T) {
	m, _ := newPinTestModel(100, 24, nil, false)
	// Select payment row (has TraceID "tr-1").
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'k', Text: "k"})

	// 1. Open inspector -> press 'p' -> field picker layers cleanly over inspector.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.InspectorOpen() {
		t.Fatal("expected inspector to open on enter")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	if !m.FieldPickerOpen() || !m.InspectorOpen() {
		t.Fatalf("expected fieldPicker=%v and inspector=%v both open", m.FieldPickerOpen(), m.InspectorOpen())
	}

	// '?' opens help above field picker; esc closes help only.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '?', Text: "?"})
	if !m.HelpOpen() || !m.FieldPickerOpen() {
		t.Fatalf("expected help above field picker: help=%v picker=%v", m.HelpOpen(), m.FieldPickerOpen())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.HelpOpen() || !m.FieldPickerOpen() {
		t.Fatalf("expected esc to close only help: help=%v picker=%v", m.HelpOpen(), m.FieldPickerOpen())
	}

	// ctrl+c opens quit dialog above field picker; esc closes quit dialog only.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !m.QuitOpen() || !m.FieldPickerOpen() {
		t.Fatalf("expected quit above field picker: quit=%v picker=%v", m.QuitOpen(), m.FieldPickerOpen())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.QuitOpen() || !m.FieldPickerOpen() {
		t.Fatalf("expected esc to close only quit: quit=%v picker=%v", m.QuitOpen(), m.FieldPickerOpen())
	}

	// Pin "provider" from inside inspector, then esc closes inspector and table shows pinned column.
	m = typePickerChars(m, "provider")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.FieldPickerOpen() || !m.InspectorOpen() {
		t.Fatalf("expected field picker closed and inspector still open: picker=%v insp=%v", m.FieldPickerOpen(), m.InspectorOpen())
	}
	if !slices.Equal(m.PinnedFields(), []string{"provider"}) {
		t.Fatalf("PinnedFields() = %v, want [provider]", m.PinnedFields())
	}

	// Esc closes inspector; inspector keys (like 'r') did not conflict.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.InspectorOpen() {
		t.Fatal("expected inspector closed on esc")
	}
	if !strings.Contains(ingest.StripControl(m.View().Content), "stripe") {
		t.Error("expected table to display newly pinned provider value 'stripe'")
	}

	// 2. Trace view: 'p' works and pins persist on esc back to main.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 't', Text: "t"})
	if !m.TraceActive() {
		t.Fatal("expected trace view active")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	if !m.FieldPickerOpen() {
		t.Fatal("expected field picker open in trace view")
	}
	m = typePickerChars(m, "userId")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !slices.Equal(m.PinnedFields(), []string{"provider", "userId"}) {
		t.Fatalf("PinnedFields() in trace = %v, want [provider userId]", m.PinnedFields())
	}
	// Waterfall ignores 'p'.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Text: "w"})
	if !m.WaterfallActive() {
		t.Fatal("expected waterfall active")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	if m.FieldPickerOpen() {
		t.Fatal("expected 'p' ignored in waterfall view")
	}
	// Exit waterfall -> trace -> main; pins persist.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.TraceActive() || !slices.Equal(m.PinnedFields(), []string{"provider", "userId"}) {
		t.Fatalf("expected pins preserved after trace exit: trace=%v pins=%v", m.TraceActive(), m.PinnedFields())
	}

	// 3. Context view: 'p' opens picker and pins persist after exit.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'c', Text: "c"})
	if !m.ContextActive() {
		t.Fatal("expected context view active")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	if !m.FieldPickerOpen() {
		t.Fatal("expected field picker open in context view")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.ContextActive() || !slices.Equal(m.PinnedFields(), []string{"provider", "userId"}) {
		t.Fatalf("expected pins preserved after context exit: ctx=%v pins=%v", m.ContextActive(), m.PinnedFields())
	}
}

func TestModelFieldPinningInvalidInputASCIIAndNoColor(t *testing.T) {
	// Empty / raw-only store: empty or whitespace query rejected cleanly.
	st := store.New(store.Config{MaxEntries: 10})
	st.Append(parser.Entry{Message: "raw only line", IsJSON: false})
	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.FieldPickerOpen() || len(m.PinnedFields()) != 0 {
		t.Fatalf("empty enter on raw-only store should stay open: open=%v pins=%v", m.FieldPickerOpen(), m.PinnedFields())
	}
	m = typePickerChars(m, "   ")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.FieldPickerOpen() || len(m.PinnedFields()) != 0 {
		t.Fatalf("whitespace enter should stay open: open=%v pins=%v", m.FieldPickerOpen(), m.PinnedFields())
	}

	// Pasting ANSI + newlines + overlong custom path sanitizes and length-caps cleanly.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	overlong := "\x1b[31m" + strings.Repeat("x", overlays.MaxPinnedFieldLength+50) + "\r\n\x1b[0m"
	next, _ = m.Update(tea.PasteMsg{Content: overlong})
	m = next.(Model)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.FieldPickerOpen() {
		t.Fatal("expected sanitized custom paste to confirm")
	}
	got := m.PinnedFields()
	if len(got) != 1 || len(got[0]) > overlays.MaxPinnedFieldLength || strings.ContainsAny(got[0], "\x1b\r\n") {
		t.Fatalf("unexpected sanitized pasted pin: %q", got)
	}

	// Zero-size fallback renders field picker PlainText without panicking.
	zero, _ := newPinTestModel(0, 0, nil, false)
	zero, _ = pressKey(zero, tea.KeyPressMsg{Code: 'p', Text: "p"})
	if !strings.Contains(zero.View().Content, "Pin Field") {
		t.Errorf("zero-size fallback missing Pin Field: %q", zero.View().Content)
	}

	// NO_COLOR and ASCII modes render modal + pinned table safely.
	noColor := theme.NoColor()
	nc, _ := newPinTestModel(80, 24, &noColor, true)
	nc, _ = pressKey(nc, tea.KeyPressMsg{Code: 'p', Text: "p"})
	modalOut := nc.View().Content
	if strings.Contains(modalOut, "\x1b") {
		t.Fatalf("NO_COLOR modal emitted ANSI escapes: %q", modalOut)
	}
	for _, r := range modalOut {
		if r > 0x7f {
			t.Fatalf("ASCII modal emitted non-ASCII rune %q", r)
		}
	}
	nc, _ = pressKey(nc, tea.KeyPressMsg{Code: tea.KeyEnter})
	tableOut := nc.View().Content
	if strings.Contains(tableOut, "\x1b") {
		t.Fatalf("NO_COLOR pinned table emitted ANSI escapes: %q", tableOut)
	}
	for _, r := range tableOut {
		if r > 0x7f {
			t.Fatalf("ASCII pinned table emitted non-ASCII rune %q", r)
		}
	}

	// Help overlay documents 'p' / "pin field".
	sections := DefaultKeyMap().HelpSections()
	foundPin := false
	for _, sec := range sections {
		for _, it := range sec.Items {
			if it.Key == "p" && it.Desc == "pin field" {
				foundPin = true
			}
		}
	}
	if !foundPin {
		t.Error("expected HelpSections() to include 'p' -> 'pin field'")
	}
}

func TestModelFieldPinningExcludesBuiltinAliases(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 50})
	lines := []string{
		`{"time":"2026-12-25T10:00:00Z","ts":1798192800,"timestamp":"2026-12-25T10:00:00Z","@timestamp":"2026-12-25T10:00:00Z","datetime":"2026-12-25T10:00:00Z","level":"info","lvl":"info","severity":"INFO","log":{"level":"info","msg":"nested","extra":"keep"},"msg":"request handled","message":"alt","event":"req","service":{"name":"gateway","version":"v1.2"},"app":"gw","logger":"http","trace_id":"t1","traceId":"t1","request_id":"r1","req_id":"r1","reqId":"r1","correlation_id":"c1","x-request-id":"x1","span_id":"s1","spanId":"s1","parent_span_id":"p1","parentSpanId":"p1","duration_ms":42,"latency_ms":42,"elapsed_ms":42,"duration":"42ms","elapsed":"42ms","latency":"42ms","status":200,"http":{"method":"POST"}}`,
		`{"time":"2026-12-25T10:00:01Z","level":"error","service":"payment","service.name":"payment","log.level":"error","log.msg":"failed","trace_id":"t1","msg":"charge failed","duration_ms":610,"status":502,"http":{"method":"GET"}}`,
	}
	for i, line := range lines {
		st.Append(parser.ParseLine(ingest.Line{Text: line, Raw: line, LineNum: int64(i + 1)}))
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	m = next.(Model)

	// Discovery excludes every canonical built-in alias while preserving custom fields
	// (including non-alias siblings under nested service.* / log.* objects).
	opts, _ := m.fieldPickerOptions()
	discovered := make(map[string]bool, len(opts))
	for _, opt := range opts {
		discovered[opt.Key] = true
		if parser.IsBuiltinAliasKey(opt.Key) {
			t.Errorf("builtin alias %q should not be suggested by discovery", opt.Key)
		}
	}
	for _, want := range []string{"status", "http.method", "service.version", "log.extra"} {
		if !discovered[want] {
			t.Errorf("expected custom field %q to be suggested; got %v", want, opts)
		}
	}

	// Opening FieldPicker suggests custom fields (status, http.method) and allows pinning them.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	m = typePickerChars(m, "status")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !slices.Equal(m.PinnedFields(), []string{"status"}) {
		t.Fatalf("PinnedFields() = %v, want [status]", m.PinnedFields())
	}

	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	m = typePickerChars(m, "http.method")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !slices.Equal(m.PinnedFields(), []string{"status", "http.method"}) {
		t.Fatalf("PinnedFields() = %v, want [status http.method]", m.PinnedFields())
	}
	plain := ingest.StripControl(m.View().Content)
	if !strings.Contains(plain, "502") || !strings.Contains(plain, "POST") || !strings.Contains(plain, "GET") {
		t.Errorf("expected pinned status and http.method values in table:\n%s", plain)
	}

	// Custom typed paths still work even for an alias key (e.g., duration_ms),
	// and once pinned, reopening 'p' still lists it as checked so it can be unpinned.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	m = typePickerChars(m, "duration_ms")
	k, _, isCustom, ok := m.FieldPicker().SelectedKey()
	if !ok || !isCustom || k != "duration_ms" {
		t.Fatalf("typed alias should appear as custom row: key=%q custom=%v ok=%v", k, isCustom, ok)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !slices.Equal(m.PinnedFields(), []string{"status", "http.method", "duration_ms"}) {
		t.Fatalf("PinnedFields() after custom alias pin = %v", m.PinnedFields())
	}

	// Reopening 'p' includes already-pinned duration_ms in Checked() and visible list so it can be unpinned.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Text: "p"})
	if !slices.Contains(m.FieldPicker().Checked(), "duration_ms") {
		t.Fatalf("expected duration_ms in Checked() on reopen, got %v", m.FieldPicker().Checked())
	}
	m = typePickerChars(m, "duration_ms")
	k, _, isCustom, ok = m.FieldPicker().SelectedKey()
	if !ok || isCustom || k != "duration_ms" {
		t.Fatalf("already-pinned duration_ms should appear as normal checked option: key=%q custom=%v ok=%v", k, isCustom, ok)
	}
	// Confirming highlighted already-pinned row toggles it off.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !slices.Equal(m.PinnedFields(), []string{"status", "http.method"}) {
		t.Fatalf("PinnedFields() after unpinning duration_ms = %v, want [status http.method]", m.PinnedFields())
	}
}
