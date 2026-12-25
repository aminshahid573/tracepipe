package ui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

func exportSendKey(t *testing.T, m Model, k string) (Model, tea.Cmd) {
	t.Helper()
	var msg tea.KeyPressMsg
	switch k {
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		msg = tea.KeyPressMsg{Code: tea.KeyTab}
	case "left":
		msg = tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		msg = tea.KeyPressMsg{Code: tea.KeyRight}
	case "space":
		msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "ctrl+c":
		msg = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case "ctrl+a":
		msg = tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl}
	case "ctrl+u":
		msg = tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}
	case "backspace":
		msg = tea.KeyPressMsg{Code: tea.KeyBackspace}
	default:
		r := []rune(k)
		if len(r) == 1 {
			msg = tea.KeyPressMsg{Code: r[0], Text: k}
		} else {
			t.Fatalf("unsupported key %q", k)
		}
	}
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}

func replaceExportInputPath(t *testing.T, m Model, path string) Model {
	t.Helper()
	// Clear prefilled filename with ctrl+u (bubbles textinput delete-to-line-start),
	// then paste the target path.
	m, _ = exportSendKey(t, m, "ctrl+u")
	if m.Export().Path() != "" {
		// Fallback: backspace any remaining runes.
		for range len([]rune(m.Export().Path())) + 4 {
			m, _ = exportSendKey(t, m, "backspace")
		}
	}
	next, _ := m.Update(tea.PasteMsg{Content: path})
	m = next.(Model)
	if m.Export().Path() != strings.TrimSpace(path) {
		t.Fatalf("export input path = %q, want %q", m.Export().Path(), strings.TrimSpace(path))
	}
	return m
}

func execExportCmd(t *testing.T, cmd tea.Cmd) ExportResultMsg {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected non-nil export tea.Cmd")
	}
	msgs := extractCopyCmdMessages(cmd)
	for _, msg := range msgs {
		if res, ok := msg.(ExportResultMsg); ok {
			return res
		}
	}
	t.Fatalf("expected ExportResultMsg from cmd, got %#v", msgs)
	return ExportResultMsg{}
}

func assertValidJSONLFile(t *testing.T, path string, wantLines int) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read exported file %s: %v", path, err)
	}
	if len(data) == 0 {
		t.Fatalf("exported file %s is empty", path)
	}
	if data[len(data)-1] != '\n' {
		t.Errorf("exported file %s missing trailing newline", path)
	}
	rawLines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(rawLines) != wantLines {
		t.Fatalf("exported file %s has %d lines, want %d:\n%s", path, len(rawLines), wantLines, string(data))
	}
	out := make([]map[string]any, len(rawLines))
	for i, line := range rawLines {
		assertCleanNoControl(t, "jsonl line", line)
		if !json.Valid([]byte(line)) {
			t.Fatalf("line %d is not valid JSON: %q", i+1, line)
		}
		var obj map[string]any
		dec := json.NewDecoder(strings.NewReader(line))
		dec.UseNumber()
		if err := dec.Decode(&obj); err != nil {
			t.Fatalf("line %d decode object failed: %v (%q)", i+1, err, line)
		}
		out[i] = obj
	}
	return out
}

func ingestAndParseStream(t *testing.T, input string) []parser.Entry {
	t.Helper()
	lr := ingest.NewLineReader(strings.NewReader(input))
	gr := ingest.NewGrouper()
	var entries []parser.Entry
	for {
		line, err := lr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("LineReader.Next: %v", err)
		}
		for _, rec := range gr.Push(line) {
			entries = append(entries, parser.ParseRecord(rec))
		}
	}
	for _, rec := range gr.Flush() {
		entries = append(entries, parser.ParseRecord(rec))
	}
	return entries
}

func TestFormatEntryForJSONLSanitizationAndNoMutation(t *testing.T) {
	nested := map[string]any{
		"sub\x1b[31mkey": "val\x1b]52;c;ZXZpbA==\x07ok",
	}
	fields := map[string]any{
		"msg":             "hello <world> & \x1b[31mred\x1b[0m",
		"dirty\x1b[1mkey": "v\x07bell\rcarriage",
		"count":           json.Number("9007199254740993"),
		"nested":          nested,
	}
	fieldsBefore := map[string]any{
		"msg":             "hello <world> & \x1b[31mred\x1b[0m",
		"dirty\x1b[1mkey": "v\x07bell\rcarriage",
		"count":           json.Number("9007199254740993"),
		"nested": map[string]any{
			"sub\x1b[31mkey": "val\x1b]52;c;ZXZpbA==\x07ok",
		},
	}

	e := parser.Entry{
		IsJSON: true,
		Fields: fields,
		Stack:  "panic: \x1b[31mnil\x1b[0m\r\ngoroutine 1 [running]:\nmain.go:10",
	}

	line, err := formatEntryForJSONL(e)
	if err != nil {
		t.Fatalf("formatEntryForJSONL error: %v", err)
	}
	if strings.ContainsRune(line, '\n') {
		t.Fatalf("exported JSONL line contains unescaped newline: %q", line)
	}
	assertCleanNoControl(t, "json entry", line)

	// Deep-copy guarantee: original e.Fields and nested maps must not be mutated,
	// and "stack" must not be injected into e.Fields.
	if !reflect.DeepEqual(e.Fields, fieldsBefore) {
		t.Fatalf("formatEntryForJSONL mutated e.Fields:\n got: %#v\nwant: %#v", e.Fields, fieldsBefore)
	}
	if _, leaked := e.Fields["stack"]; leaked {
		t.Fatalf("stack leaked into original e.Fields")
	}

	var decoded map[string]any
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if decoded["msg"] != "hello <world> & red" {
		t.Errorf("msg = %#v, want %q", decoded["msg"], "hello <world> & red")
	}
	if decoded["count"] != json.Number("9007199254740993") {
		t.Errorf("count = %#v, want exact json.Number", decoded["count"])
	}
	if decoded["stack"] != "panic: nil\ngoroutine 1 [running]:\nmain.go:10" {
		t.Errorf("stack = %#v, want sanitized stack", decoded["stack"])
	}

	// Never overwrite an existing "stack" key (clean or sanitized dirty key).
	for _, tc := range []struct {
		name string
		key  string
		val  string
	}{
		{name: "clean stack key", key: "stack", val: "existing stack trace"},
		{name: "dirty stack key", key: "stack\x1b[31m", val: "existing dirty stack"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := map[string]any{
				"msg":  "boom",
				tc.key: tc.val,
			}
			entry := parser.Entry{
				IsJSON: true,
				Fields: orig,
				Stack:  "grouped stack that must not overwrite",
			}
			out, err := formatEntryForJSONL(entry)
			if err != nil {
				t.Fatalf("formatEntryForJSONL error: %v", err)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if got["stack"] != tc.val {
				t.Errorf("stack = %#v, want existing %q", got["stack"], tc.val)
			}
			if orig[tc.key] != tc.val || len(orig) != 2 {
				t.Errorf("original Fields mutated: %#v", orig)
			}
		})
	}

	// Non-JSON entry serializes as a valid single-line JSON object.
	ts := time.Date(2026, 12, 25, 10, 15, 30, 123456000, time.UTC)
	rawEntry := parser.Entry{
		IsJSON:    false,
		Time:      ts,
		HasTime:   true,
		Level:     parser.LevelError,
		Service:   "worker-1",
		Message:   "plain failure",
		TraceID:   "tr-999",
		Stack:     "Traceback:\n  File \"app.py\"\nValueError: \x1b[31mbad\x1b[0m",
		Raw:       "\x1b[31mworker-1 | plain failure\x1b[0m\r\nTraceback:",
		Source:    "app.log",
		Truncated: true,
	}
	rawLine, err := formatEntryForJSONL(rawEntry)
	if err != nil {
		t.Fatalf("formatEntryForJSONL raw error: %v", err)
	}
	if strings.ContainsRune(rawLine, '\n') {
		t.Fatalf("raw JSONL line contains unescaped newline: %q", rawLine)
	}
	assertCleanNoControl(t, "raw entry", rawLine)
	var rawObj map[string]any
	if err := json.Unmarshal([]byte(rawLine), &rawObj); err != nil {
		t.Fatalf("raw JSONL line invalid JSON: %v", err)
	}
	if rawObj["service"] != "worker-1" || rawObj["level"] != "ERROR" || rawObj["msg"] != "plain failure" || rawObj["trace_id"] != "tr-999" || rawObj["truncated"] != true {
		t.Errorf("unexpected raw JSONL object: %#v", rawObj)
	}
}

func TestExportJSONLRoundTripThroughIngestAndParser(t *testing.T) {
	rawInput := strings.Join([]string{
		`{"time":"2026-12-25T10:00:01.100Z","level":"info","service":"gateway","msg":"request started","trace_id":"trace-abc-1"}`,
		`api-1 | 2026-12-25T10:00:02.250Z {"level":"error","msg":"handler panicked","trace_id":"trace-abc-1"}`,
		`api-1 | panic: runtime error: invalid memory address`,
		`api-1 | goroutine 7 [running]:`,
		`api-1 | main.handleRequest()`,
		`{"time":"2026-12-25T10:00:03.500Z","level":"error","service":"payments","msg":"db timeout","trace_id":"trace-abc-1","stack":"custom json stack"}`,
		`worker-1 | 2026-12-25T10:00:04.750Z E1225 10:00:04.750000 1 worker.go:42] unhandled job failure`,
		`worker-1 | Traceback (most recent call last):`,
		`worker-1 |   File "/app/worker.py", line 12, in run`,
		`worker-1 |     raise RuntimeError("boom")`,
		`worker-1 | RuntimeError: boom`,
	}, "\n") + "\n"

	origEntries := ingestAndParseStream(t, rawInput)
	if len(origEntries) != 4 {
		t.Fatalf("ingested %d entries, want 4", len(origEntries))
	}

	st := store.New(store.Config{MaxEntries: 100})
	st.AppendBatch(origEntries)

	m := NewModel(Config{
		Store: st,
		Now:   func() time.Time { return time.Date(2026, 12, 25, 12, 30, 0, 0, time.UTC) },
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(Model)

	outPath := filepath.Join(t.TempDir(), "roundtrip.jsonl")
	m, _ = exportSendKey(t, m, "x")
	if !m.ExportOpen() {
		t.Fatal("expected export dialog to open")
	}
	m = replaceExportInputPath(t, m, outPath)
	m, cmd := exportSendKey(t, m, "enter")
	res := execExportCmd(t, cmd)
	if res.Err != nil || res.NeedsOverwrite || res.Count != 4 {
		t.Fatalf("unexpected ExportResultMsg: %+v", res)
	}
	next, _ = m.Update(res)
	m = next.(Model)
	if m.ExportOpen() {
		t.Fatal("expected export dialog to close on success")
	}

	assertValidJSONLFile(t, outPath, 4)

	// Feed exported JSONL back through ingest -> parser and verify preservation.
	exportedBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	roundTripped := ingestAndParseStream(t, string(exportedBytes))
	if len(roundTripped) != len(origEntries) {
		t.Fatalf("round-tripped %d entries, want %d", len(roundTripped), len(origEntries))
	}

	for i := range origEntries {
		want := origEntries[i]
		got := roundTripped[i]
		if !got.IsJSON {
			t.Errorf("entry %d: round-tripped IsJSON = false, want true", i)
		}
		if got.HasTime != want.HasTime || (want.HasTime && !got.Time.Equal(want.Time)) {
			t.Errorf("entry %d: Time = (%v, %v), want (%v, %v)", i, got.Time, got.HasTime, want.Time, want.HasTime)
		}
		if got.Level != want.Level {
			t.Errorf("entry %d: Level = %v, want %v", i, got.Level, want.Level)
		}
		if got.Service != want.Service {
			t.Errorf("entry %d: Service = %q, want %q", i, got.Service, want.Service)
		}
		if got.Message != want.Message {
			t.Errorf("entry %d: Message = %q, want %q", i, got.Message, want.Message)
		}
		if got.TraceID != want.TraceID {
			t.Errorf("entry %d: TraceID = %q, want %q", i, got.TraceID, want.TraceID)
		}

		// Stack preservation: grouped multiline stacks and pre-existing JSON
		// "stack" fields both survive round-trip in Fields["stack"].
		wantStack := want.Stack
		if wantStack == "" && want.Fields != nil {
			if s, ok := want.Fields["stack"].(string); ok {
				wantStack = s
			}
		}
		gotStack, _ := got.Fields["stack"].(string)
		if gotStack != wantStack {
			t.Errorf("entry %d: stack = %q, want %q", i, gotStack, wantStack)
		}
	}
}

func TestDefaultExportFilenameSanitization(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 30, 45, 0, time.UTC)

	tests := []struct {
		name    string
		traceID string
		want    string
	}{
		{
			name:    "no trace id",
			traceID: "",
			want:    "tracepipe-export-20261225-123045.jsonl",
		},
		{
			name:    "clean trace id",
			traceID: "a94f_12.c2-01",
			want:    "tracepipe-export-a94f_12.c2-01-20261225-123045.jsonl",
		},
		{
			name:    "path traversal and slashes stripped",
			traceID: "../../etc/passwd",
			want:    "tracepipe-export-etcpasswd-20261225-123045.jsonl",
		},
		{
			name:    "ansi control sequences and symbols stripped",
			traceID: "\x1b[31m../foo:bar?baz*\x1b[0m",
			want:    "tracepipe-export-foobarbaz-20261225-123045.jsonl",
		},
		{
			name:    "only unsafe characters falls back to timestamp",
			traceID: "///..///\x1b[31m\x07",
			want:    "tracepipe-export-20261225-123045.jsonl",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := defaultExportFilename(now, tc.traceID)
			if got != tc.want {
				t.Errorf("defaultExportFilename(%q) = %q, want %q", tc.traceID, got, tc.want)
			}
			if !strings.HasPrefix(got, exportFilenamePrefix) || !strings.HasSuffix(got, ".jsonl") {
				t.Errorf("filename %q missing fixed prefix/suffix", got)
			}
			if strings.ContainsAny(got, `/\`) || strings.Contains(got, "..") {
				t.Errorf("filename %q contains unsafe path chars", got)
			}
			for i := 0; i < len(got); i++ {
				c := got[i]
				ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
				if !ok {
					t.Errorf("filename %q contains disallowed byte %q", got, c)
				}
			}
		})
	}
}

func TestExportNeverOverwritesSilently(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	st.Append(parser.ParseRecord(ingest.Record{
		Text: `{"time":"2026-12-25T10:00:00Z","level":"info","service":"api","msg":"fresh export"}`,
		Raw:  `{"time":"2026-12-25T10:00:00Z","level":"info","service":"api","msg":"fresh export"}`,
	}))

	dir := t.TempDir()
	existingPath := filepath.Join(dir, "existing.jsonl")
	sentinel := "sentinel-original-content\n"
	if err := os.WriteFile(existingPath, []byte(sentinel), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	m := NewModel(Config{Store: st})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(Model)

	// Open export dialog and point at the existing absolute path.
	m, _ = exportSendKey(t, m, "x")
	m = replaceExportInputPath(t, m, existingPath)

	// First Enter must NEVER overwrite silently; it must return NeedsOverwrite.
	m, cmd := exportSendKey(t, m, "enter")
	res := execExportCmd(t, cmd)
	if !res.NeedsOverwrite || res.Err != nil {
		t.Fatalf("expected NeedsOverwrite=true Err=nil, got %+v", res)
	}
	next, _ = m.Update(res)
	m = next.(Model)
	if m.Export().Stage() != overlays.ExportStageConfirmOverwrite {
		t.Fatalf("Stage = %d, want ExportStageConfirmOverwrite", m.Export().Stage())
	}
	if m.Export().SelectedOverwrite() {
		t.Fatal("overwrite confirmation must default to Cancel")
	}

	// Verify original file is byte-for-byte untouched.
	gotData, err := os.ReadFile(existingPath)
	if err != nil || string(gotData) != sentinel {
		t.Fatalf("existing file modified before confirmation: got %q err=%v", string(gotData), err)
	}

	// Pressing Enter with default Cancel returns to input stage without touching file.
	m, cmd = exportSendKey(t, m, "enter")
	if m.Export().Stage() != overlays.ExportStageInput {
		t.Fatalf("Stage after default Cancel Enter = %d, want ExportStageInput", m.Export().Stage())
	}
	if m.Export().Path() != existingPath {
		t.Fatalf("path lost after Cancel: %q", m.Export().Path())
	}
	if gotData, _ := os.ReadFile(existingPath); string(gotData) != sentinel {
		t.Fatalf("existing file modified on Cancel: %q", string(gotData))
	}
	_ = cmd

	// Re-submit and cancel with 'n' and 'esc' — file stays untouched each time.
	for _, cancelKey := range []string{"n", "esc"} {
		m, cmd = exportSendKey(t, m, "enter")
		res = execExportCmd(t, cmd)
		next, _ = m.Update(res)
		m = next.(Model)
		if m.Export().Stage() != overlays.ExportStageConfirmOverwrite {
			t.Fatalf("cancelKey=%s: expected confirm stage", cancelKey)
		}
		m, _ = exportSendKey(t, m, cancelKey)
		if m.Export().Stage() != overlays.ExportStageInput {
			t.Fatalf("cancelKey=%s: expected return to input stage", cancelKey)
		}
		if gotData, _ := os.ReadFile(existingPath); string(gotData) != sentinel {
			t.Fatalf("cancelKey=%s: existing file was modified", cancelKey)
		}
	}

	// Re-submit, switch to Overwrite via Tab, confirm via Enter.
	m, cmd = exportSendKey(t, m, "enter")
	res = execExportCmd(t, cmd)
	next, _ = m.Update(res)
	m = next.(Model)
	m, _ = exportSendKey(t, m, "tab")
	if !m.Export().SelectedOverwrite() {
		t.Fatal("expected Tab to select Overwrite")
	}
	m, cmd = exportSendKey(t, m, "enter")
	res = execExportCmd(t, cmd)
	if res.Err != nil || res.NeedsOverwrite || res.Count != 1 {
		t.Fatalf("unexpected overwrite ExportResultMsg: %+v", res)
	}
	next, noticeCmd := m.Update(res)
	m = next.(Model)
	if m.ExportOpen() {
		t.Fatal("expected export dialog to close after overwrite")
	}
	if !strings.Contains(m.Notice(), "Exported 1 line to "+existingPath) {
		t.Errorf("unexpected notice: %q", m.Notice())
	}
	if noticeCmd == nil {
		t.Error("expected timed notice clear cmd")
	}

	objs := assertValidJSONLFile(t, existingPath, 1)
	if objs[0]["msg"] != "fresh export" {
		t.Errorf("overwritten msg = %#v, want %q", objs[0]["msg"], "fresh export")
	}

	// Also verify 'y' shortcut confirms overwrite directly.
	m, _ = exportSendKey(t, m, "x")
	m = replaceExportInputPath(t, m, existingPath)
	m, cmd = exportSendKey(t, m, "enter")
	res = execExportCmd(t, cmd)
	next, _ = m.Update(res)
	m = next.(Model)
	m, cmd = exportSendKey(t, m, "y")
	res = execExportCmd(t, cmd)
	if res.Err != nil || res.Count != 1 {
		t.Fatalf("expected 'y' overwrite to succeed, got %+v", res)
	}
}

func TestExportErrorsCleanupAndAtomicRenameFailure(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	st.Append(parser.ParseRecord(ingest.Record{
		Text: `{"time":"2026-12-25T10:00:00Z","level":"error","service":"api","msg":"err1"}`,
		Raw:  `{"time":"2026-12-25T10:00:00Z","level":"error","service":"api","msg":"err1"}`,
	}))

	m := NewModel(Config{Store: st})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(Model)

	// 1. Empty path validation: stays open with inline error, no tea.Cmd I/O.
	m, _ = exportSendKey(t, m, "x")
	m = replaceExportInputPath(t, m, "   ")
	m, cmd := exportSendKey(t, m, "enter")
	if m.Export().ErrText() != "Enter a file path" {
		t.Fatalf("empty path ErrText = %q, want %q", m.Export().ErrText(), "Enter a file path")
	}
	if cmd != nil {
		for _, msg := range extractCopyCmdMessages(cmd) {
			if _, ok := msg.(ExportResultMsg); ok {
				t.Fatalf("empty path should not execute export cmd")
			}
		}
	}

	// 2. Directory target: inline error, never overwrite prompt, directory intact.
	dirTarget := t.TempDir()
	m = replaceExportInputPath(t, m, dirTarget)
	m, cmd = exportSendKey(t, m, "enter")
	res := execExportCmd(t, cmd)
	if res.NeedsOverwrite || res.Err == nil || !strings.Contains(res.Err.Error(), "directory") {
		t.Fatalf("expected directory error without NeedsOverwrite, got %+v", res)
	}
	next, _ = m.Update(res)
	m = next.(Model)
	if !m.ExportOpen() || m.Export().Stage() != overlays.ExportStageInput || !strings.Contains(m.Export().ErrText(), "directory") {
		t.Fatalf("expected inline directory error in input stage, open=%v stage=%d err=%q",
			m.ExportOpen(), m.Export().Stage(), m.Export().ErrText())
	}
	if info, err := os.Stat(dirTarget); err != nil || !info.IsDir() {
		t.Fatalf("directory target was damaged: err=%v", err)
	}

	// 3. Nonexistent parent directory: inline error, dialog stays open.
	missingParent := filepath.Join(t.TempDir(), "does-not-exist", "out.jsonl")
	m = replaceExportInputPath(t, m, missingParent)
	m, cmd = exportSendKey(t, m, "enter")
	res = execExportCmd(t, cmd)
	if res.Err == nil || res.NeedsOverwrite {
		t.Fatalf("expected error for missing parent dir, got %+v", res)
	}
	next, _ = m.Update(res)
	m = next.(Model)
	if !m.ExportOpen() || m.Export().ErrText() == "" {
		t.Fatalf("expected dialog to remain open with inline error, got open=%v err=%q", m.ExportOpen(), m.Export().ErrText())
	}

	// 4. Atomic-rename failure (e.g., Windows file lock/rename limitation):
	// original file untouched, temp file removed, error surfaced cleanly in ExportResultMsg and dialog.
	renameDir := t.TempDir()
	existingFile := filepath.Join(renameDir, "locked.jsonl")
	sentinel := "keep-me-intact\n"
	if err := os.WriteFile(existingFile, []byte(sentinel), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	origRename := renameExportFile
	renameExportFile = func(oldpath, newpath string) error {
		return errors.New("Access is denied.")
	}
	t.Cleanup(func() { renameExportFile = origRename })

	m = replaceExportInputPath(t, m, existingFile)
	m, cmd = exportSendKey(t, m, "enter")
	res = execExportCmd(t, cmd)
	if !res.NeedsOverwrite {
		t.Fatalf("expected NeedsOverwrite=true, got %+v", res)
	}
	next, _ = m.Update(res)
	m = next.(Model)

	m, cmd = exportSendKey(t, m, "y")
	res = execExportCmd(t, cmd)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "Access is denied.") {
		t.Fatalf("expected rename error in ExportResultMsg, got %+v", res)
	}
	next, _ = m.Update(res)
	m = next.(Model)
	if !m.ExportOpen() || m.Export().Stage() != overlays.ExportStageInput {
		t.Fatalf("expected dialog back in input stage after rename error, open=%v stage=%d", m.ExportOpen(), m.Export().Stage())
	}
	if !strings.Contains(m.Export().ErrText(), "Access is denied.") {
		t.Errorf("expected rename error inline in dialog, got %q", m.Export().ErrText())
	}

	// Original file must remain intact and zero leftover temp files in directory.
	gotData, err := os.ReadFile(existingFile)
	if err != nil || string(gotData) != sentinel {
		t.Fatalf("original file damaged after rename error: %q err=%v", string(gotData), err)
	}
	dirEntries, err := os.ReadDir(renameDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(dirEntries) != 1 || dirEntries[0].Name() != "locked.jsonl" {
		t.Errorf("expected temp file to be cleaned up, remaining entries: %v", dirEntries)
	}
}

func TestExportPartialWriteCleanupOnlyRemovesCreatedFiles(t *testing.T) {
	// Pre-existing file with cancelled context on non-overwrite: must NOT delete pre-existing file.
	dir := t.TempDir()
	existing := filepath.Join(dir, "preexisting.jsonl")
	sentinel := "do-not-delete\n"
	if err := os.WriteFile(existing, []byte(sentinel), 0o600); err != nil {
		t.Fatalf("write preexisting: %v", err)
	}

	entries := []store.StoredEntry{
		{Seq: 1, Entry: parser.Entry{IsJSON: true, Fields: map[string]any{"msg": "one"}}},
		{Seq: 2, Entry: parser.Entry{IsJSON: true, Fields: map[string]any{"msg": "two"}}},
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	_, _, _, err := writeExportJSONL(cancelledCtx, exportSource{entries: entries, useSnapshot: true}, existing, false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if got, readErr := os.ReadFile(existing); readErr != nil || string(got) != sentinel {
		t.Fatalf("preexisting file was removed or altered: %q err=%v", string(got), readErr)
	}

	// Non-overwrite path where write fails mid-stream due to cancellation:
	// the newly created file IS cleaned up so no partial file remains.
	ctx2, cancel2 := context.WithCancel(context.Background())
	st := store.New(store.Config{MaxEntries: 100})
	st.Append(parser.Entry{IsJSON: true, Fields: map[string]any{"msg": "a"}})
	newFile := filepath.Join(dir, "partial.jsonl")
	cancel2()
	_, _, _, err = writeExportJSONL(ctx2, exportSource{store: st}, newFile, false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if _, statErr := os.Stat(newFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial newly-created file should not exist, stat err=%v", statErr)
	}
}

func TestExportViewModesFilteredPausedTraceWaterfallContextAndCancel(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	// Empty store: pressing 'x' shows notice without opening modal.
	emptyM := NewModel(Config{Store: st})
	next, _ := emptyM.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	emptyM = next.(Model)
	emptyM, noticeCmd := exportSendKey(t, emptyM, "x")
	if emptyM.ExportOpen() {
		t.Fatal("export dialog should not open on empty store")
	}
	if emptyM.Notice() != "No entries to export" || noticeCmd == nil {
		t.Fatalf("expected timed 'No entries to export' notice, got %q cmd=%v", emptyM.Notice(), noticeCmd != nil)
	}

	// Populate mixed services, levels, and traces (with spans for waterfall).
	rawLines := []string{
		`{"time":"2026-12-25T10:00:00Z","level":"info","service":"gateway","msg":"req 1","trace_id":"t-1","span_id":"s1","duration_ms":50}`,
		`{"time":"2026-12-25T10:00:02Z","level":"error","service":"auth","msg":"auth failed","trace_id":"t-1","span_id":"s2","parent_span_id":"s1","duration_ms":20}`,
		`{"time":"2026-12-25T10:00:01Z","level":"warn","service":"orders","msg":"slow db","trace_id":"t-1","span_id":"s3","parent_span_id":"s1","duration_ms":30}`,
		`{"time":"2026-12-25T10:00:03Z","level":"info","service":"gateway","msg":"req 2","trace_id":"t-2"}`,
		`{"time":"2026-12-25T10:00:04Z","level":"error","service":"payments","msg":"card declined","trace_id":"t-2"}`,
	}
	for _, raw := range rawLines {
		st.Append(parser.ParseRecord(ingest.Record{Text: raw, Raw: raw}))
	}

	m := NewModel(Config{
		Store: st,
		Now:   func() time.Time { return base },
	})
	next, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 32})
	m = next.(Model)

	dir := t.TempDir()

	// 1. Filtered view (errors only via 'e'): exports only the 2 ERROR lines.
	m, filterCmd := exportSendKey(t, m, "e")
	if filterCmd != nil {
		for _, msg := range extractCopyCmdMessages(filterCmd) {
			next, _ = m.Update(msg)
			m = next.(Model)
		}
	}
	filteredPath := filepath.Join(dir, "errors-only.jsonl")
	m, _ = exportSendKey(t, m, "x")
	m = replaceExportInputPath(t, m, filteredPath)
	m, cmd := exportSendKey(t, m, "enter")
	res := execExportCmd(t, cmd)
	next, _ = m.Update(res)
	m = next.(Model)
	objs := assertValidJSONLFile(t, filteredPath, 2)
	if objs[0]["msg"] != "auth failed" || objs[1]["msg"] != "card declined" {
		t.Errorf("unexpected filtered export messages: %v, %v", objs[0]["msg"], objs[1]["msg"])
	}

	// Clear filter.
	m, _ = exportSendKey(t, m, "esc")

	// 2. Trace view: select first row (t-1), press 't', export -> 3 chronological entries & trace ID in default filename.
	m, _ = exportSendKey(t, m, "g")
	m, _ = exportSendKey(t, m, "t")
	if !m.TraceActive() {
		t.Fatal("expected trace view active")
	}
	m, _ = exportSendKey(t, m, "x")
	if !strings.Contains(m.Export().Path(), "tracepipe-export-t-1-") {
		t.Errorf("expected trace ID in default filename, got %q", m.Export().Path())
	}
	tracePath := filepath.Join(dir, "trace.jsonl")
	m = replaceExportInputPath(t, m, tracePath)
	m, cmd = exportSendKey(t, m, "enter")
	res = execExportCmd(t, cmd)
	next, _ = m.Update(res)
	m = next.(Model)
	traceObjs := assertValidJSONLFile(t, tracePath, 3)
	// Chronological order: 10:00:00 ("req 1"), 10:00:01 ("slow db"), 10:00:02 ("auth failed").
	if traceObjs[0]["msg"] != "req 1" || traceObjs[1]["msg"] != "slow db" || traceObjs[2]["msg"] != "auth failed" {
		t.Errorf("trace export not chronological: %v, %v, %v", traceObjs[0]["msg"], traceObjs[1]["msg"], traceObjs[2]["msg"])
	}

	// 3. Waterfall view: press 'w', export -> 3 trace entries.
	m, _ = exportSendKey(t, m, "w")
	if !m.WaterfallActive() {
		t.Fatal("expected waterfall active")
	}
	wfPath := filepath.Join(dir, "waterfall.jsonl")
	m, _ = exportSendKey(t, m, "x")
	m = replaceExportInputPath(t, m, wfPath)
	m, cmd = exportSendKey(t, m, "enter")
	res = execExportCmd(t, cmd)
	next, _ = m.Update(res)
	m = next.(Model)
	assertValidJSONLFile(t, wfPath, 3)

	// 4. Context view from waterfall: press 'c', export -> 3 context entries.
	m, _ = exportSendKey(t, m, "c")
	if !m.ContextActive() {
		t.Fatal("expected context active")
	}
	ctxPath := filepath.Join(dir, "context.jsonl")
	m, _ = exportSendKey(t, m, "x")
	m = replaceExportInputPath(t, m, ctxPath)
	m, cmd = exportSendKey(t, m, "enter")
	res = execExportCmd(t, cmd)
	next, _ = m.Update(res)
	m = next.(Model)
	assertValidJSONLFile(t, ctxPath, 3)

	// Exit context -> waterfall -> trace -> main.
	m, _ = exportSendKey(t, m, "esc")
	m, _ = exportSendKey(t, m, "esc")
	m, _ = exportSendKey(t, m, "esc")

	// 5. Paused main view: pause at 5 entries, ingest a 6th, export -> must write only 5!
	m, _ = exportSendKey(t, m, "space")
	if !m.Paused() {
		t.Fatal("expected paused state")
	}
	st.Append(parser.ParseRecord(ingest.Record{
		Text: `{"time":"2026-12-25T10:00:05Z","level":"info","service":"gateway","msg":"after pause"}`,
		Raw:  `{"time":"2026-12-25T10:00:05Z","level":"info","service":"gateway","msg":"after pause"}`,
	}))
	pausedPath := filepath.Join(dir, "paused.jsonl")
	m, _ = exportSendKey(t, m, "x")
	m = replaceExportInputPath(t, m, pausedPath)
	m, cmd = exportSendKey(t, m, "enter")
	res = execExportCmd(t, cmd)
	next, _ = m.Update(res)
	m = next.(Model)
	pausedObjs := assertValidJSONLFile(t, pausedPath, 5)
	for _, obj := range pausedObjs {
		if obj["msg"] == "after pause" {
			t.Errorf("paused export leaked post-pause entry")
		}
	}

	// 6. Cancelling with Esc while in flight ignores stale ExportResultMsg.
	stalePath := filepath.Join(dir, "stale.jsonl")
	m, _ = exportSendKey(t, m, "x")
	m = replaceExportInputPath(t, m, stalePath)
	m, _ = exportSendKey(t, m, "enter")
	staleGen := m.ExportGen()
	m, _ = exportSendKey(t, m, "esc")
	if m.ExportOpen() {
		t.Fatal("expected Esc to close export dialog")
	}
	next, _ = m.Update(ExportResultMsg{Gen: staleGen, Path: stalePath, Count: 5, Bytes: 128})
	m = next.(Model)
	if m.Notice() != "" {
		t.Errorf("stale ExportResultMsg should be ignored, got notice %q", m.Notice())
	}
}

func TestExportViewRendersAtAllSizesWithoutIO(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 10})
	st.Append(parser.ParseRecord(ingest.Record{
		Text: `{"time":"2026-12-25T10:00:00Z","level":"info","service":"api","msg":"ok"}`,
		Raw:  `{"time":"2026-12-25T10:00:00Z","level":"info","service":"api","msg":"ok"}`,
	}))

	// Point to a non-existent path inside a temp dir; View() must never create or touch it.
	untouched := filepath.Join(t.TempDir(), "must-not-be-created-by-view.jsonl")

	th := theme.Default(true)
	m := NewModel(Config{Store: st, Theme: &th})
	m, _ = exportSendKey(t, m, "x")
	m = replaceExportInputPath(t, m, untouched)

	// Zero-size fallback view.
	vZero := m.View()
	if !strings.Contains(vZero.Content, "Export JSONL") {
		t.Errorf("zero-size View missing export dialog:\n%s", vZero.Content)
	}

	for _, sz := range [][2]int{{80, 24}, {180, 50}} {
		next, _ := m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		m = next.(Model)
		v := m.View()
		plain := ingest.StripControl(v.Content)
		if !strings.Contains(plain, "Export JSONL") {
			t.Errorf("%dx%d View missing export dialog:\n%s", sz[0], sz[1], plain)
		}
		if v.Cursor == nil {
			t.Errorf("%dx%d View missing cursor for export input", sz[0], sz[1])
		}
	}

	// Verify View() never created the file.
	if _, err := os.Stat(untouched); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("View() performed unexpected file I/O: stat err=%v", err)
	}

	// Also verify Help overlay includes the x export key binding.
	m, _ = exportSendKey(t, m, "esc")
	m, _ = exportSendKey(t, m, "?")
	helpPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(helpPlain, "export jsonl") {
		// Scroll down help to check Stream & Filters section.
		for range 10 {
			m, _ = exportSendKey(t, m, "j")
			helpPlain += "\n" + ingest.StripControl(m.View().Content)
		}
	}
	if !strings.Contains(helpPlain, "export jsonl") {
		t.Errorf("Help overlay missing 'export jsonl' binding")
	}

	// Verify bufio scanner parses every line of an exported file with large lines.
	bigMsg := strings.Repeat("a", 80*1024)
	bigStore := store.New(store.Config{MaxEntries: 10})
	bigStore.Append(parser.Entry{
		IsJSON:  true,
		Fields:  map[string]any{"msg": bigMsg},
		Message: bigMsg,
	})
	bigPath := filepath.Join(t.TempDir(), "big.jsonl")
	cnt, _, _, err := writeExportJSONL(context.Background(), exportSource{store: bigStore}, bigPath, false)
	if err != nil || cnt != 1 {
		t.Fatalf("large line export failed: cnt=%d err=%v", cnt, err)
	}
	f, err := os.Open(bigPath)
	if err != nil {
		t.Fatalf("open big.jsonl: %v", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 256*1024)
	if !sc.Scan() || !json.Valid(sc.Bytes()) {
		t.Fatalf("large exported line invalid JSON: err=%v", sc.Err())
	}
}
