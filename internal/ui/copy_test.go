package ui

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/render"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

// extractCopyCmdMessages executes a tea.Cmd returned by Update (recursively
// flattening tea.BatchMsg) and collects all emitted tea.Msg values.
func extractCopyCmdMessages(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if msg == nil {
		return nil
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, sub := range batch {
			out = append(out, extractCopyCmdMessages(sub)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

func assertClipboardAndNoticeCmd(t *testing.T, cmd tea.Cmd, wantPayload string, wantGen uint64) {
	t.Helper()
	if cmd == nil {
		t.Fatalf("expected tea.Cmd for clipboard + notice timer, got nil")
	}
	msgs := extractCopyCmdMessages(cmd)
	wantClip := tea.SetClipboard(wantPayload)()

	var gotClip, gotNotice bool
	for _, msg := range msgs {
		if msg == wantClip {
			gotClip = true
			continue
		}
		if nc, ok := msg.(NoticeClearMsg); ok {
			if nc.Gen != wantGen {
				t.Errorf("NoticeClearMsg.Gen = %d, want %d", nc.Gen, wantGen)
			}
			gotNotice = true
		}
	}
	if !gotClip {
		t.Errorf("missing expected tea.SetClipboard(%q) msg; got msgs=%#v", wantPayload, msgs)
	}
	if !gotNotice {
		t.Errorf("missing expected NoticeClearMsg{Gen:%d}; got msgs=%#v", wantGen, msgs)
	}
}

func assertNoClipboardCmd(t *testing.T, cmd tea.Cmd, wantGen uint64) {
	t.Helper()
	if cmd == nil {
		t.Fatalf("expected notice timer cmd, got nil")
	}
	msgs := extractCopyCmdMessages(cmd)
	var gotNotice bool
	for _, msg := range msgs {
		if nc, ok := msg.(NoticeClearMsg); ok {
			if nc.Gen != wantGen {
				t.Errorf("NoticeClearMsg.Gen = %d, want %d", nc.Gen, wantGen)
			}
			gotNotice = true
			continue
		}
		// Any non-NoticeClearMsg here (such as setClipboardMsg) is unexpected.
		t.Errorf("unexpected non-notice cmd message: %T (%#v)", msg, msg)
	}
	if !gotNotice {
		t.Errorf("expected NoticeClearMsg{Gen:%d}, got msgs=%#v", wantGen, msgs)
	}
}

func assertCleanNoControl(t *testing.T, label, s string) {
	t.Helper()
	if strings.ContainsRune(s, 0x1b) || strings.ContainsRune(s, 0x07) || strings.ContainsRune(s, '\r') || strings.Contains(s, "\u009b") {
		t.Errorf("%s contains raw control sequence: %q", label, s)
	}
	if strings.Contains(s, `\u001b`) || strings.Contains(s, `\u0007`) || strings.Contains(s, `\u009b`) {
		t.Errorf("%s contains JSON-escaped control sequence: %q", label, s)
	}
}

func TestFormatEntryForCopySanitizationAndNoMutation(t *testing.T) {
	nestedMap := map[string]any{
		"sub\x1b[31mkey": "val\x1b]52;c;ZXZpbA==\x07ok",
	}
	nestedSlice := []any{"a\x1b[32mb", json.Number("42"), json.Number("bad\x1b[31mnum"), math.NaN(), math.Inf(1)}
	origFields := map[string]any{
		"msg":              "hello <world> & friends \x1b[31mred\x1b[0m",
		"dirty\x1b[1mkey":  "value\x07bell\roverwrite",
		"nested":           nestedMap,
		"items":            nestedSlice,
		"clean":            "keep",
		"clean\x1b[33m":    "do-not-clobber",
		"count":            json.Number("1234567890123456789"),
		"explicit_newline": "line1\nline2\ttab",
	}
	// Snapshot deep copy of original Fields before calling copy helpers.
	origFieldsCopy := map[string]any{
		"msg":              "hello <world> & friends \x1b[31mred\x1b[0m",
		"dirty\x1b[1mkey":  "value\x07bell\roverwrite",
		"nested":           map[string]any{"sub\x1b[31mkey": "val\x1b]52;c;ZXZpbA==\x07ok"},
		"items":            []any{"a\x1b[32mb", json.Number("42"), json.Number("bad\x1b[31mnum"), math.NaN(), math.Inf(1)},
		"clean":            "keep",
		"clean\x1b[33m":    "do-not-clobber",
		"count":            json.Number("1234567890123456789"),
		"explicit_newline": "line1\nline2\ttab",
	}

	rawUntrusted := "api-1 | \x1b[31m{\"msg\":\"\\u001b[31mboom\\u0007\",\"ok\":true}\x1b[0m\r\nstack\x1b]52;c;evil\x07line"

	st := store.New(store.Config{})
	st.Append(parser.Entry{
		IsJSON:  true,
		Fields:  origFields,
		Message: "hello",
		Raw:     rawUntrusted,
	})

	stored, ok := st.Get(1)
	if !ok {
		t.Fatal("failed to read stored entry")
	}

	// JSON copy mode: valid deterministic JSON, no HTML escaping, no controls.
	payload, kind := formatEntryForCopy(stored.Entry, false)
	if kind != "JSON" {
		t.Fatalf("kind = %q, want JSON", kind)
	}
	assertCleanNoControl(t, "json-copy", payload)
	if !json.Valid([]byte(payload)) {
		t.Fatalf("copied JSON is invalid: %s", payload)
	}
	if !strings.Contains(payload, `"msg":"hello <world> & friends red"`) {
		t.Errorf("JSON copy missing unescaped sanitized msg: %s", payload)
	}
	if !strings.Contains(payload, `"clean":"keep"`) {
		t.Errorf("dirty colliding key clobbered clean key: %s", payload)
	}
	if !strings.Contains(payload, `"dirtykey":"valuebelloverwrite"`) {
		t.Errorf("dirty key/value not sanitized: %s", payload)
	}
	if !strings.Contains(payload, `"count":1234567890123456789`) {
		t.Errorf("json.Number precision not preserved: %s", payload)
	}
	if !strings.Contains(payload, `"subkey":"valok"`) {
		t.Errorf("nested map not sanitized: %s", payload)
	}
	if !strings.Contains(payload, `"items":["ab",42,"badnum","NaN","+Inf"]`) {
		t.Errorf("nested slice not sanitized: %s", payload)
	}

	// Verify the original store entry's Fields (including nested map & slice) are completely unchanged!
	storedAfter, ok := st.Get(1)
	if !ok {
		t.Fatal("failed to re-read stored entry")
	}
	if storedAfter.Entry.Fields["msg"] != origFieldsCopy["msg"] {
		t.Fatalf("store entry Fields[msg] mutated: got %q, want %q", storedAfter.Entry.Fields["msg"], origFieldsCopy["msg"])
	}
	if _, exists := storedAfter.Entry.Fields["dirty\x1b[1mkey"]; !exists {
		t.Fatal("store entry dirty key was mutated/removed")
	}
	gotNested := storedAfter.Entry.Fields["nested"].(map[string]any)
	if gotNested["sub\x1b[31mkey"] != "val\x1b]52;c;ZXZpbA==\x07ok" {
		t.Fatalf("store entry nested map mutated: %#v", gotNested)
	}
	gotSlice := storedAfter.Entry.Fields["items"].([]any)
	if gotSlice[0] != "a\x1b[32mb" || gotSlice[2] != json.Number("bad\x1b[31mnum") {
		t.Fatalf("store entry nested slice mutated: %#v", gotSlice)
	}
	if storedAfter.Entry.Raw != rawUntrusted {
		t.Fatal("store entry Raw was mutated")
	}

	// Raw copy mode: never copies Raw unsanitized; strips both raw and JSON-escaped controls.
	rawPayload, rawKind := formatEntryForCopy(stored.Entry, true)
	if rawKind != "raw line" {
		t.Fatalf("rawKind = %q, want 'raw line'", rawKind)
	}
	assertCleanNoControl(t, "raw-copy", rawPayload)
	wantRaw := "api-1 | {\"msg\":\"boom\",\"ok\":true}\nstackline"
	if rawPayload != wantRaw {
		t.Errorf("raw copy = %q, want %q", rawPayload, wantRaw)
	}
}

func TestFormatEntryForCopyNonJSONAndFallbacks(t *testing.T) {
	t.Run("non-JSON uses sanitized Raw", func(t *testing.T) {
		e := parser.Entry{
			IsJSON:  false,
			Message: "fallback",
			Raw:     "\x1b[33mWARN\x1b[0m connection reset\r\n\ttrace\x07frame",
		}
		got, kind := formatEntryForCopy(e, false)
		if kind != "line" {
			t.Fatalf("kind = %q, want line", kind)
		}
		assertCleanNoControl(t, "non-json-raw", got)
		want := "WARN connection reset\n\ttraceframe"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("empty Raw falls back to Message and Stack", func(t *testing.T) {
		e := parser.Entry{
			IsJSON:  false,
			Message: "panic: \x1b[31mnil ptr\x1b[0m",
			Stack:   "goroutine 1:\n\tmain.go:10\x07",
		}
		got, kind := formatEntryForCopy(e, false)
		if kind != "line" {
			t.Fatalf("kind = %q, want line", kind)
		}
		assertCleanNoControl(t, "fallback-msg-stack", got)
		want := "panic: nil ptr\ngoroutine 1:\n\tmain.go:10"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

func TestFormatTraceForCopyOneMiBCap(t *testing.T) {
	t.Run("single large entry exceeding 1 MiB cap", func(t *testing.T) {
		huge := strings.Repeat("x", maxCopyBytes+256)
		entries := []store.StoredEntry{
			{
				Seq: 1,
				Entry: parser.Entry{
					IsJSON:  true,
					TraceID: "tr-huge-first",
					Fields:  map[string]any{"msg": huge},
				},
			},
		}
		payload, copied, truncated := formatTraceForCopy(entries, maxCopyBytes)
		if !truncated || copied != 0 || payload != "" {
			t.Fatalf("single >1MiB entry: copied=%d truncated=%v len(payload)=%d, want 0/true/0", copied, truncated, len(payload))
		}
	})

	t.Run("small first entry followed by single large entry exceeding 1 MiB cap", func(t *testing.T) {
		small := store.StoredEntry{
			Seq: 1,
			Entry: parser.Entry{
				IsJSON:  true,
				TraceID: "tr-cap",
				Fields:  map[string]any{"msg": "first-ok", "trace_id": "tr-cap"},
			},
		}
		large := store.StoredEntry{
			Seq: 2,
			Entry: parser.Entry{
				IsJSON:  true,
				TraceID: "tr-cap",
				Fields:  map[string]any{"msg": strings.Repeat("a", maxCopyBytes), "trace_id": "tr-cap"},
			},
		}
		trailing := store.StoredEntry{
			Seq: 3,
			Entry: parser.Entry{
				IsJSON:  true,
				TraceID: "tr-cap",
				Fields:  map[string]any{"msg": "third-after-large", "trace_id": "tr-cap"},
			},
		}
		payload, copied, truncated := formatTraceForCopy([]store.StoredEntry{small, large, trailing}, maxCopyBytes)
		if !truncated || copied != 1 {
			t.Fatalf("copied=%d truncated=%v, want 1/true", copied, truncated)
		}
		if len(payload) > maxCopyBytes {
			t.Fatalf("len(payload) = %d, exceeds maxCopyBytes %d", len(payload), maxCopyBytes)
		}
		if !json.Valid([]byte(payload)) {
			t.Fatalf("truncated trace payload is not valid JSON: %q", payload)
		}
		if !strings.Contains(payload, `"first-ok"`) || strings.Contains(payload, `"third-after-large"`) {
			t.Errorf("unexpected payload content: %q", payload)
		}
	})

	t.Run("model Y on trace with single >1MiB entry shows limit notice and skips SetClipboard", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		st := store.New(store.Config{MaxBytes: 4 << 20})
		st.Append(parser.Entry{
			IsJSON:  true,
			TraceID: "tr-oversize-123456",
			Fields:  map[string]any{"msg": strings.Repeat("z", maxCopyBytes+512), "trace_id": "tr-oversize-123456"},
		})

		m := NewModel(Config{
			Ctx:            ctx,
			Store:          st,
			NoticeDuration: time.Millisecond,
		})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m = next.(Model)

		next, cmd := m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
		m = next.(Model)
		if !strings.Contains(m.Notice(), "exceeds 1 MiB copy limit") {
			t.Fatalf("notice = %q, want 1 MiB limit notice", m.Notice())
		}
		assertNoClipboardCmd(t, cmd, m.NoticeGen())
	})

	t.Run("model Y truncates at whole-entry boundary when second entry pushes over 1 MiB", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
		st := store.New(store.Config{MaxBytes: 4 << 20})
		st.AppendBatch([]parser.Entry{
			{
				Time:    base,
				HasTime: true,
				IsJSON:  true,
				TraceID: "tr-boundary-99",
				Fields:  map[string]any{"msg": "keep-me", "trace_id": "tr-boundary-99"},
			},
			{
				Time:    base.Add(time.Millisecond),
				HasTime: true,
				IsJSON:  true,
				TraceID: "tr-boundary-99",
				Fields:  map[string]any{"msg": strings.Repeat("b", maxCopyBytes), "trace_id": "tr-boundary-99"},
			},
		})

		m := NewModel(Config{
			Ctx:            ctx,
			Store:          st,
			NoticeDuration: time.Millisecond,
		})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m = next.(Model)

		next, cmd := m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
		m = next.(Model)
		wantLine := `{"msg":"keep-me","trace_id":"tr-boundary-99"}`
		assertClipboardAndNoticeCmd(t, cmd, wantLine, m.NoticeGen())
		if !strings.Contains(m.Notice(), "Copied 1/2 lines") || !strings.Contains(m.Notice(), "1 MiB limit") {
			t.Fatalf("notice = %q, want partial 1 MiB limit notice", m.Notice())
		}
	})
}

func makeCopyTestStore() *store.Store {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	st := store.New(store.Config{})
	// Intentionally insert trace t-alpha entries out of chronological order to
	// verify Y sorts chronologically.
	raw1 := `api-1 | {"time":"2026-12-23T10:00:00.200Z","level":"INFO","service":"auth","msg":"token verified","trace_id":"a94f881234c2","span_id":"sp-2","parent_span_id":"sp-1","duration_ms":25}`
	raw2 := `api-1 | {"time":"2026-12-23T10:00:00.050Z","level":"INFO","service":"gateway","msg":"request <in> & ok","trace_id":"a94f881234c2","span_id":"sp-1","duration_ms":100}`
	raw3 := "\x1b[31mplain text error without trace\x1b[0m"
	raw4 := `api-1 | {"time":"2026-12-23T10:00:00.300Z","level":"ERROR","service":"payments","msg":"charge failed","trace_id":"a94f881234c2","span_id":"sp-3","parent_span_id":"sp-1","duration_ms":40}`

	e1 := parser.ParseLine(ingest.Line{Text: raw1, Raw: raw1, LineNum: 1})
	e2 := parser.ParseLine(ingest.Line{Text: raw2, Raw: raw2, LineNum: 2})
	e3 := parser.ParseLine(ingest.Line{Text: raw3, Raw: raw3, LineNum: 3})
	e4 := parser.ParseLine(ingest.Line{Text: raw4, Raw: raw4, LineNum: 4})
	_ = base
	st.AppendBatch([]parser.Entry{e1, e2, e3, e4})
	return st
}

func TestModelCopyAcrossAllViews(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := makeCopyTestStore()
	m := NewModel(Config{
		Ctx:            ctx,
		Store:          st,
		Mode:           ModeStdin,
		NoticeDuration: time.Millisecond,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)

	// Expected chronological trace lines for a94f881234c2: seq 2 (050ms), seq 1 (200ms), seq 4 (300ms).
	e2, _ := st.Get(2)
	e1, _ := st.Get(1)
	e4, _ := st.Get(4)
	e3, _ := st.Get(3)

	line1, _ := formatEntryForCopy(e1.Entry, false)
	line2, _ := formatEntryForCopy(e2.Entry, false)
	line4, _ := formatEntryForCopy(e4.Entry, false)
	wantTrace := strings.Join([]string{line2, line1, line4}, "\n")

	// 1. Main table: cursor starts at bottom (seq 4, JSON entry).
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, line4, m.NoticeGen())
	if !strings.Contains(m.Notice(), "Copied JSON") {
		t.Fatalf("table y notice = %q, want Copied JSON", m.Notice())
	}

	next, cmd = m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, wantTrace, m.NoticeGen())
	if !strings.Contains(m.Notice(), "Copied #a94f…c2 (3 lines") {
		t.Fatalf("table Y notice = %q, want trace summary", m.Notice())
	}

	// Move up to seq 3 (non-JSON line without trace ID).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	if m.Table().SelectedSeq() != 3 {
		t.Fatalf("selected seq = %d, want 3", m.Table().SelectedSeq())
	}
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, "plain text error without trace", m.NoticeGen())
	if !strings.Contains(m.Notice(), "Copied line") {
		t.Fatalf("non-JSON y notice = %q, want Copied line", m.Notice())
	}

	next, cmd = m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
	m = next.(Model)
	if !strings.Contains(m.Notice(), "No correlation ID") {
		t.Fatalf("non-trace Y notice = %q, want No correlation ID", m.Notice())
	}
	assertNoClipboardCmd(t, cmd, m.NoticeGen())

	// Move back down to seq 4 and enter Trace view (t).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)
	if !m.TraceActive() {
		t.Fatal("expected trace view active")
	}

	// 2. Trace view: y copies selected line (seq 4), Y copies chronological trace.
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, line4, m.NoticeGen())

	next, cmd = m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, wantTrace, m.NoticeGen())

	// 3. Waterfall view (w): y copies selected span's entry, Y copies chronological trace.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m = next.(Model)
	if !m.WaterfallActive() {
		t.Fatal("expected waterfall view active")
	}
	selWF, ok := m.Waterfall().SelectedEntry()
	if !ok {
		t.Fatal("expected selected waterfall span")
	}
	wantWFLine, _ := formatEntryForCopy(selWF.Entry, false)

	next, cmd = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, wantWFLine, m.NoticeGen())

	next, cmd = m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, wantTrace, m.NoticeGen())

	// 4. Context view (c from waterfall): y copies selected line, Y copies trace.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
	m = next.(Model)
	if !m.ContextActive() {
		t.Fatal("expected context view active")
	}
	selCtx, ok := m.Table().SelectedEntry()
	if !ok {
		t.Fatal("expected selected context entry")
	}
	wantCtxLine, _ := formatEntryForCopy(selCtx.Entry, false)

	next, cmd = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, wantCtxLine, m.NoticeGen())

	next, cmd = m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, wantTrace, m.NoticeGen())

	// 5. Inspector overlay (enter from context): formatted JSON mode, Raw mode, and Y trace copy.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.InspectorOpen() {
		t.Fatal("expected inspector open")
	}

	// Formatted JSON mode copies sanitized JSON.
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, wantCtxLine, m.NoticeGen())
	if !strings.Contains(m.Notice(), "Copied JSON") {
		t.Fatalf("inspector formatted y notice = %q, want Copied JSON", m.Notice())
	}
	// Footer notice must be visible while inspector is open!
	inspViewLines := strings.Split(m.View().Content, "\n")
	inspFooter := inspViewLines[len(inspViewLines)-2]
	if !strings.Contains(ingest.StripControl(inspFooter), "Copied JSON") {
		t.Errorf("footer did not display notice while inspector open: %q", ingest.StripControl(inspFooter))
	}

	// Toggle Raw mode (r) -> y copies sanitized raw line (with compose prefix, no controls).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m = next.(Model)
	wantRaw, _ := formatEntryForCopy(m.Inspector().Entry().Entry, true)
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, wantRaw, m.NoticeGen())
	if !strings.Contains(m.Notice(), "Copied raw line") {
		t.Fatalf("inspector raw y notice = %q, want Copied raw line", m.Notice())
	}

	// Y in inspector copies the inspected entry's trace.
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
	m = next.(Model)
	assertClipboardAndNoticeCmd(t, cmd, wantTrace, m.NoticeGen())

	// Confirm original store entry e3 Raw is untouched.
	e3After, _ := st.Get(3)
	if !reflect.DeepEqual(e3After.Entry, e3.Entry) {
		t.Fatal("store entry mutated during copy operations")
	}
}

func TestModelCopyRespectsPauseBound(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	st := store.New(store.Config{})
	st.Append(parser.Entry{
		Time:    base,
		HasTime: true,
		IsJSON:  true,
		TraceID: "tr-pause",
		Fields:  map[string]any{"msg": "before-pause", "trace_id": "tr-pause"},
	})

	m := NewModel(Config{Ctx: ctx, Store: st, NoticeDuration: time.Millisecond})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	// Pause, then ingest a second entry for the same trace.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if !m.Paused() {
		t.Fatal("expected paused")
	}
	st.Append(parser.Entry{
		Time:    base.Add(time.Second),
		HasTime: true,
		IsJSON:  true,
		TraceID: "tr-pause",
		Fields:  map[string]any{"msg": "after-pause", "trace_id": "tr-pause"},
	})

	next, cmd := m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
	m = next.(Model)
	want := `{"msg":"before-pause","trace_id":"tr-pause"}`
	assertClipboardAndNoticeCmd(t, cmd, want, m.NoticeGen())
}

func TestModelCopyNoticeLifecycleAndStaleGenerations(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := makeCopyTestStore()
	m := NewModel(Config{
		Ctx:            ctx,
		Store:          st,
		NoticeDuration: time.Millisecond,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	// First copy creates notice generation gen1.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	gen1 := m.NoticeGen()
	if m.Notice() == "" {
		t.Fatal("expected notice after y")
	}

	// Second copy creates notice generation gen2 (> gen1).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
	m = next.(Model)
	gen2 := m.NoticeGen()
	if gen2 <= gen1 {
		t.Fatalf("expected NoticeGen to advance: gen1=%d gen2=%d", gen1, gen2)
	}
	notice2 := m.Notice()
	if !strings.Contains(notice2, "Copied #a94f…c2") {
		t.Fatalf("second notice = %q, want trace copy notice", notice2)
	}

	// Stale NoticeClearMsg from gen1 (and wrong future gen2+1) MUST be ignored!
	next, _ = m.Update(NoticeClearMsg{Gen: gen1})
	m = next.(Model)
	if m.Notice() != notice2 {
		t.Fatalf("stale NoticeClearMsg(gen1=%d) cleared active notice (gen2=%d): got %q", gen1, gen2, m.Notice())
	}
	next, _ = m.Update(NoticeClearMsg{Gen: gen2 + 1})
	m = next.(Model)
	if m.Notice() != notice2 {
		t.Fatalf("future NoticeClearMsg cleared active notice: got %q", m.Notice())
	}

	// Matching NoticeClearMsg clears notice.
	next, _ = m.Update(NoticeClearMsg{Gen: gen2})
	m = next.(Model)
	if m.Notice() != "" {
		t.Fatalf("matching NoticeClearMsg(gen2=%d) did not clear notice: %q", gen2, m.Notice())
	}

	// Pressing another key clears notice immediately and invalidates its timer.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	gen3 := m.NoticeGen()
	if m.Notice() == "" {
		t.Fatal("expected notice after third copy")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	if m.Notice() != "" {
		t.Fatalf("keypress did not clear notice: %q", m.Notice())
	}
	if m.NoticeGen() <= gen3 {
		t.Fatalf("keypress did not bump NoticeGen: got %d, prev %d", m.NoticeGen(), gen3)
	}

	// Cancelled context causes noticeClearCmd to return nil immediately.
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if msg := noticeClearCmd(cctx, time.Hour, 99)(); msg != nil {
		t.Fatalf("cancelled noticeClearCmd returned %#v, want nil", msg)
	}
}

func TestModelCopyFooterExactWidthNoColorAndASCII(t *testing.T) {
	sizes := [][2]int{
		{80, 24},
		{180, 50},
	}

	for _, sz := range sizes {
		w, h := sz[0], sz[1]

		t.Run("default-color", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			st := makeCopyTestStore()
			m := NewModel(Config{Ctx: ctx, Store: st, NoticeDuration: time.Millisecond})
			next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
			m = next.(Model)

			next, _ = m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
			m = next.(Model)

			lines := strings.Split(m.View().Content, "\n")
			if len(lines) != h {
				t.Fatalf("%dx%d: line count = %d, want %d", w, h, len(lines), h)
			}
			footerLine := lines[len(lines)-2]
			if gotW := lipgloss.Width(footerLine); gotW != w {
				t.Errorf("%dx%d footer width = %d, want %d (plain=%q)", w, h, gotW, w, ingest.StripControl(footerLine))
			}
			assertLineHasExplicitBackgroundEveryCell(t, "copy-notice-footer", footerLine, w)
			if !strings.Contains(ingest.StripControl(footerLine), "Copied #a94f…c2") {
				t.Errorf("%dx%d footer missing copy notice: %q", w, h, ingest.StripControl(footerLine))
			}
		})

		t.Run("no-color", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			noCol := theme.NoColor()
			st := makeCopyTestStore()
			m := NewModel(Config{Ctx: ctx, Store: st, Theme: &noCol, NoticeDuration: time.Millisecond})
			next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
			m = next.(Model)

			next, _ = m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
			m = next.(Model)

			viewStr := m.View().Content
			if strings.ContainsRune(viewStr, 0x1b) {
				t.Fatalf("%dx%d NO_COLOR emitted ANSI escape", w, h)
			}
			lines := strings.Split(viewStr, "\n")
			footerLine := lines[len(lines)-2]
			if gotW := lipgloss.Width(footerLine); gotW != w {
				t.Errorf("%dx%d NO_COLOR footer width = %d, want %d", w, h, gotW, w)
			}
			if !strings.Contains(footerLine, "Copied #a94f…c2") {
				t.Errorf("%dx%d NO_COLOR footer missing notice: %q", w, h, footerLine)
			}
		})

		t.Run("ascii", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			st := makeCopyTestStore()
			m := NewModel(Config{Ctx: ctx, Store: st, ASCII: true, NoticeDuration: time.Millisecond})
			next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
			m = next.(Model)

			next, _ = m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
			m = next.(Model)

			viewStr := m.View().Content
			plain := ingest.StripControl(viewStr)
			for i := 0; i < len(plain); i++ {
				if plain[i] >= 0x80 {
					t.Fatalf("%dx%d ASCII mode emitted non-ASCII byte 0x%02x in:\n%s", w, h, plain[i], plain)
				}
			}
			lines := strings.Split(viewStr, "\n")
			footerLine := lines[len(lines)-2]
			if gotW := lipgloss.Width(footerLine); gotW != w {
				t.Errorf("%dx%d ASCII footer width = %d, want %d", w, h, gotW, w)
			}
			if !strings.Contains(ingest.StripControl(footerLine), "Copied #a94..c2") {
				t.Errorf("%dx%d ASCII footer missing ASCII trace badge notice: %q", w, h, ingest.StripControl(footerLine))
			}
		})
	}
}

func TestModelCopyEmptyStoreAndModalIsolation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Empty store: y and Y show notice and never emit SetClipboard.
	emptyM := NewModel(Config{Ctx: ctx, Store: store.New(store.Config{}), NoticeDuration: time.Millisecond})
	next, _ := emptyM.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	emptyM = next.(Model)

	next, cmd := emptyM.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	emptyM = next.(Model)
	if !strings.Contains(emptyM.Notice(), "No entry selected") {
		t.Fatalf("empty y notice = %q", emptyM.Notice())
	}
	assertNoClipboardCmd(t, cmd, emptyM.NoticeGen())

	next, cmd = emptyM.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
	emptyM = next.(Model)
	if !strings.Contains(emptyM.Notice(), "No entry selected") {
		t.Fatalf("empty Y notice = %q", emptyM.Notice())
	}
	assertNoClipboardCmd(t, cmd, emptyM.NoticeGen())

	// Search input receives y/Y instead of triggering copy.
	st := makeCopyTestStore()
	m := NewModel(Config{Ctx: ctx, Store: st, NoticeDuration: time.Millisecond})
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	if m.SearchQuery() != "y" || m.Notice() != "" {
		t.Fatalf("search input did not capture y: query=%q notice=%q", m.SearchQuery(), m.Notice())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)

	// Help overlay ignores y/Y.
	next, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	m = next.(Model)
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	if cmd != nil || m.Notice() != "" {
		t.Fatalf("help overlay triggered copy: cmd=%v notice=%q", cmd != nil, m.Notice())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)

	// Service picker captures y into its filter input.
	next, _ = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	if m.Notice() != "" {
		t.Fatalf("service picker triggered copy: notice=%q", m.Notice())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)

	// Theme picker captures y into its filter input.
	m.OpenThemePicker()
	next, _ = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	if m.Notice() != "" {
		t.Fatalf("theme picker triggered copy: notice=%q", m.Notice())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)

	// Quit confirmation still treats y as confirm-quit.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = next.(Model)
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	if !m.Quitting() || cmd == nil {
		t.Fatalf("quit confirmation y did not quit: quitting=%v cmd=%v", m.Quitting(), cmd != nil)
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("quit y cmd = %T, want tea.QuitMsg", cmd())
	}
}

func TestModelCopyZeroSizeFallbackShowsNotice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := makeCopyTestStore()
	m := NewModel(Config{Ctx: ctx, Store: st, NoticeDuration: time.Millisecond})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	// Open inspector, collapse to zero size, and press y.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.InspectorOpen() {
		t.Fatal("expected inspector open")
	}
	next, _ = m.Update(tea.WindowSizeMsg{Width: 0, Height: 0})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	if !strings.Contains(m.View().Content, "notice: Copied JSON") {
		t.Errorf("zero-size inspector view missing notice:\n%s", m.View().Content)
	}

	// Close inspector, restore size, open waterfall, collapse to zero size, and press y.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m = next.(Model)
	if !m.WaterfallActive() {
		t.Fatal("expected waterfall active")
	}
	next, _ = m.Update(tea.WindowSizeMsg{Width: 0, Height: 0})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	if !strings.Contains(m.View().Content, "notice: Copied JSON") {
		t.Errorf("zero-size waterfall view missing notice:\n%s", m.View().Content)
	}
}

func TestModelPaletteCopyTraceAsMarkdownAction(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	t.Run("palette action copies sanitized Markdown immediately without writing config and leaves Y/y unchanged", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "tracepipe", "config.toml")
		st := store.New(store.Config{})
		base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
		st.AppendBatch([]parser.Entry{
			{
				Time:        base.Add(100 * time.Millisecond),
				HasTime:     true,
				IsJSON:      true,
				Level:       parser.LevelInfo,
				Service:     "api|gateway\x1b[31m",
				Message:     "POST /checkout | start \x1b]52;c;evil\x07",
				TraceID:     "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:      "sp-1",
				Duration:    100 * time.Millisecond,
				HasDuration: true,
				Fields:      map[string]any{"msg": "POST /checkout", "trace_id": "76f3cc95746c1855ec16566f5ebff4b0"},
			},
			{
				Time:         base.Add(95 * time.Millisecond),
				HasTime:      true,
				IsJSON:       true,
				Level:        parser.LevelError,
				Service:      "payment",
				Message:      "charge | timeout\nretry",
				TraceID:      "76f3cc95746c1855ec16566f5ebff4b0",
				SpanID:       "sp-2",
				ParentSpanID: "sp-1",
				Duration:     80 * time.Millisecond,
				HasDuration:  true,
				Fields:       map[string]any{"msg": "charge | timeout", "trace_id": "76f3cc95746c1855ec16566f5ebff4b0"},
			},
		})

		m := NewModel(Config{
			Ctx:            ctx,
			Store:          st,
			ConfigPath:     cfgPath,
			NoticeDuration: time.Millisecond,
		})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		m = next.(Model)

		// Command palette exposes "Copy Trace as Markdown" with no shortcut.
		m = openPalette(m)
		foundCmd := false
		for i := 0; i < m.CommandPalette().VisibleCount(); i++ {
			c, _ := m.CommandPalette().VisibleCommand(i)
			if c.ID == paletteCmdCopyTraceMarkdown {
				if c.Name != "Copy Trace as Markdown" || c.Shortcut != "" {
					t.Fatalf("unexpected palette command: %+v", c)
				}
				foundCmd = true
			}
		}
		if !foundCmd {
			t.Fatal("command palette missing Copy Trace as Markdown")
		}
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

		// Selecting "Copy Trace as Markdown" immediately copies the sanitized Markdown table.
		entries := m.snapshotTraceForCopy("76f3cc95746c1855ec16566f5ebff4b0")
		tr := trace.Build("76f3cc95746c1855ec16566f5ebff4b0", entries)
		wantMD, _, _ := render.FormatTraceMarkdownBounded(tr, false, maxCopyBytes)
		wantMD = strings.TrimRight(wantMD, "\n")

		m, cmd := runPaletteQuery(m, "Copy Trace as Markdown")
		assertClipboardAndNoticeCmd(t, cmd, wantMD, m.NoticeGen())
		if !strings.Contains(m.Notice(), "as Markdown") || !strings.Contains(m.Notice(), "2 rows") {
			t.Fatalf("markdown copy notice = %q, want 'as Markdown' and '2 rows'", m.Notice())
		}
		assertCleanNoControl(t, "markdown-trace-copy", wantMD)
		if !strings.HasPrefix(wantMD, "### Trace #76f3cc95 (100ms · 1 error)\n\n| Span | Service | Level | Offset | Duration | Critical |") {
			t.Errorf("unexpected Markdown trace payload:\n%s", wantMD)
		}
		if !strings.Contains(wantMD, `api\|gateway`) || !strings.Contains(wantMD, `POST /checkout \| start`) || !strings.Contains(wantMD, `charge \| timeout retry`) {
			t.Errorf("Markdown trace payload missing escaped pipes or sanitized text:\n%s", wantMD)
		}

		// No config file is created or written.
		if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
			t.Fatalf("Copy Trace as Markdown must not write config.toml (stat err=%v)", err)
		}

		// y (single-line copy) stays unchanged JSON copy.
		sel, _ := m.Table().SelectedEntry()
		wantLine, _ := formatEntryForCopy(sel.Entry, false)
		next, cmd = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
		m = next.(Model)
		assertClipboardAndNoticeCmd(t, cmd, wantLine, m.NoticeGen())
		if !strings.Contains(m.Notice(), "Copied JSON") {
			t.Fatalf("y notice = %q, want Copied JSON", m.Notice())
		}

		// Y still copies chronological JSONL byte-identically after running Copy Trace as Markdown.
		wantJSONL, _, _ := formatTraceForCopy(entries, maxCopyBytes)
		next, cmd = m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
		m = next.(Model)
		assertClipboardAndNoticeCmd(t, cmd, wantJSONL, m.NoticeGen())
		if strings.Contains(m.Notice(), "Markdown") || !strings.Contains(m.Notice(), "2 lines") {
			t.Fatalf("Y notice after Markdown action = %q, want JSONL lines notice", m.Notice())
		}

		// Works inside waterfall view as well.
		next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
		m = next.(Model)
		m, cmd = runPaletteQuery(m, "Copy Trace as Markdown")
		assertClipboardAndNoticeCmd(t, cmd, wantMD, m.NoticeGen())
	})

	t.Run("missing correlation ID skips clipboard", func(t *testing.T) {
		st := store.New(store.Config{})
		st.Append(parser.Entry{Message: "no trace here"})
		m := NewModel(Config{Ctx: ctx, Store: st, NoticeDuration: time.Millisecond})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		m = next.(Model)

		m, cmd := runPaletteQuery(m, "Copy Trace as Markdown")
		if !strings.Contains(m.Notice(), "No correlation ID") {
			t.Fatalf("notice = %q, want No correlation ID", m.Notice())
		}
		assertNoClipboardCmd(t, cmd, m.NoticeGen())
	})

	t.Run("markdown 1 MiB cap truncates on row boundary and skips clipboard when first row exceeds cap", func(t *testing.T) {
		base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

		// Single >1MiB row -> no SetClipboard, Markdown 1 MiB limit notice.
		stHuge := store.New(store.Config{MaxBytes: 4 << 20})
		stHuge.Append(parser.Entry{
			Time:    base,
			HasTime: true,
			Service: "api",
			Message: strings.Repeat("x", maxCopyBytes+256),
			TraceID: "tr-md-huge",
		})
		mHuge := NewModel(Config{
			Ctx:            ctx,
			Store:          stHuge,
			NoticeDuration: time.Millisecond,
		})
		next, _ := mHuge.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		mHuge = next.(Model)
		mHuge, cmd := runPaletteQuery(mHuge, "Copy Trace as Markdown")
		if !strings.Contains(mHuge.Notice(), "1 MiB") || !strings.Contains(mHuge.Notice(), "Markdown") {
			t.Fatalf("oversize markdown notice = %q, want 1 MiB Markdown limit notice", mHuge.Notice())
		}
		assertNoClipboardCmd(t, cmd, mHuge.NoticeGen())

		// Small first row + >1MiB second row -> copies 1/2 rows cleanly within 1 MiB.
		stPart := store.New(store.Config{MaxBytes: 4 << 20})
		stPart.AppendBatch([]parser.Entry{
			{
				Time:        base,
				HasTime:     true,
				Service:     "api",
				Message:     "keep-first-row",
				TraceID:     "tr-md-cap",
				SpanID:      "s1",
				Duration:    10 * time.Millisecond,
				HasDuration: true,
			},
			{
				Time:        base.Add(time.Millisecond),
				HasTime:     true,
				Service:     "db",
				Message:     strings.Repeat("y", maxCopyBytes),
				TraceID:     "tr-md-cap",
				SpanID:      "s2",
				Duration:    5 * time.Millisecond,
				HasDuration: true,
			},
		})
		mPart := NewModel(Config{
			Ctx:            ctx,
			Store:          stPart,
			NoticeDuration: time.Millisecond,
		})
		next, _ = mPart.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		mPart = next.(Model)
		mPart, cmd = runPaletteQuery(mPart, "Copy Trace as Markdown")

		trPart := trace.Build("tr-md-cap", mPart.snapshotTraceForCopy("tr-md-cap"))
		wantPart, copied, truncated := formatTraceMarkdownForCopy(trPart, false, maxCopyBytes)
		if !truncated || copied != 1 || len(wantPart) > maxCopyBytes {
			t.Fatalf("formatTraceMarkdownForCopy: copied=%d truncated=%v len=%d", copied, truncated, len(wantPart))
		}
		assertClipboardAndNoticeCmd(t, cmd, wantPart, mPart.NoticeGen())
		if !strings.Contains(mPart.Notice(), "Copied 1/2 rows") || !strings.Contains(mPart.Notice(), "as Markdown") || !strings.Contains(mPart.Notice(), "1 MiB limit") {
			t.Fatalf("partial markdown notice = %q, want partial Markdown 1 MiB notice", mPart.Notice())
		}
	})
}
