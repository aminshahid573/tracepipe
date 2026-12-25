package inspector

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func assertAllCellsHaveExplicitBG(t *testing.T, label, line string, wantWidth int) {
	t.Helper()
	if gotW := lipgloss.Width(line); gotW != wantWidth {
		t.Errorf("%s: width = %d, want %d (plain=%q)", label, gotW, wantWidth, ingest.StripControl(line))
	}
	if !strings.Contains(line, "48;2;") {
		t.Errorf("%s: missing explicit 24-bit background SGR: %q", label, line)
	}

	bgActive := false
	i := 0
	for i < len(line) {
		if line[i] == 0x1b && i+1 < len(line) && line[i+1] == '[' {
			j := i + 2
			for j < len(line) && (line[j] < 0x40 || line[j] > 0x7e) {
				j++
			}
			if j >= len(line) {
				break
			}
			if line[j] == 'm' {
				params := line[i+2 : j]
				if params == "" {
					bgActive = false
				} else {
					parts := strings.Split(params, ";")
					for k := 0; k < len(parts); k++ {
						switch parts[k] {
						case "", "0", "49":
							bgActive = false
						case "48":
							if k+1 < len(parts) && parts[k+1] == "2" && k+4 < len(parts) {
								bgActive = true
								k += 4
							} else if k+1 < len(parts) && parts[k+1] == "5" && k+2 < len(parts) {
								bgActive = true
								k += 2
							}
						case "38":
							if k+1 < len(parts) && parts[k+1] == "2" && k+4 < len(parts) {
								k += 4
							} else if k+1 < len(parts) && parts[k+1] == "5" && k+2 < len(parts) {
								k += 2
							}
						}
					}
				}
			}
			i = j + 1
			continue
		}
		if !bgActive {
			t.Errorf("%s: unstyled cell at byte %d in %q", label, i, line)
			return
		}
		i++
	}
}

func makeStoredFromLine(seq uint64, line, source string) store.StoredEntry {
	e := parser.ParseLine(ingest.Line{Text: line, Raw: line, LineNum: int64(seq)})
	e.Source = source
	return store.StoredEntry{Seq: seq, Entry: e}
}

func TestInspectorFormattedJSONHighlightingAndOriginalTimestamps(t *testing.T) {
	tests := []struct {
		name      string
		line      string
		wantParts []string
	}{
		{
			name: "rfc3339 with non-utc offset",
			line: `{"time":"2026-12-23T15:45:00.123+05:45","level":"ERROR","service":"payments","msg":"charge <failed> & retry","trace_id":"trace-abc-123456","span_id":"span-1","parent_span_id":"span-0","duration_ms":245,"ok":false,"retry":null,"amount":99.5}`,
			wantParts: []string{
				"2026-12-23T15:45:00.123+05:45 (+05:45)",
				"ERROR",
				"payments",
				"trace-abc-123456",
				"span-1",
				"span-0",
				"245ms",
				`"msg": "charge <failed> & retry"`,
				`"ok": false`,
				`"retry": null`,
				`"amount": 99.5`,
			},
		},
		{
			name: "zap numeric unix seconds shows raw numeric and interpreted UTC",
			line: `{"level":"info","ts":1798020001.105,"logger":"auth.jwt","caller":"auth/verify.go:67","msg":"token verified","traceId":"t-zap-001"}`,
			wantParts: []string{
				"1798020001.105 → 2026-12-23T10:00:01.105Z (UTC, ts)",
				"auth.jwt",
				"t-zap-001",
				`"ts": 1798020001.105`,
			},
		},
		{
			name: "pino numeric unix millis shows raw numeric and interpreted UTC",
			line: `{"level":30,"time":1798020003010,"service":"checkout-bff","msg":"completed"}`,
			wantParts: []string{
				"1798020003010 → 2026-12-23T10:00:03.01Z (UTC, time)",
				"checkout-bff",
			},
		},
		{
			name: "k8s prefix fallback labels k8s prefix",
			line: `2026-12-23T10:00:07.015432100Z {"level":"info","service":"payments","msg":"charge started","trace_id":"k8s-trace-01"}`,
			wantParts: []string{
				"2026-12-23T10:00:07.0154321Z (UTC, k8s prefix)",
				"payments",
				"k8s-trace-01",
			},
		},
		{
			name: "missing timestamp shows none",
			line: `{"level":"warn","msg":"no time"}`,
			wantParts: []string{
				"Time:     (none)",
				"WARN",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := New(true)
			m.SetSize(100, 30)
			se := makeStoredFromLine(7, tc.line, "app.log")
			m.SetEntry(se)

			content, _, _ := m.Render()
			if content == "" {
				t.Fatal("Render() returned empty")
			}
			plain := ingest.StripControl(content)
			for _, want := range tc.wantParts {
				if !strings.Contains(plain, want) {
					t.Errorf("inspector missing %q:\n%s", want, plain)
				}
			}
			// Verify syntax highlighting emits ANSI foreground color sequences.
			if !strings.Contains(content, "38;2;") {
				t.Errorf("expected 24-bit syntax foreground colors in dark theme")
			}
		})
	}

	// Verify truncated marker and start time with zone.
	startTS := time.Date(2026, 12, 23, 10, 0, 0, 0, time.FixedZone("EST", -5*3600))
	e := parser.Entry{
		Time:         startTS.Add(50 * time.Millisecond),
		HasTime:      true,
		StartTime:    startTS,
		HasStartTime: true,
		Duration:     50 * time.Millisecond,
		HasDuration:  true,
		Level:        parser.LevelWarn,
		Service:      "worker",
		IsJSON:       true,
		Fields:       map[string]any{"msg": "trimmed"},
		Raw:          `{"msg":"trimmed"}`,
		Truncated:    true,
		LineNum:      42,
		LineCount:    3,
	}
	m := New(true)
	m.SetSize(100, 30)
	m.SetEntry(store.StoredEntry{Seq: 42, Entry: e})
	content, _, _ := m.Render()
	plain := ingest.StripControl(content)
	for _, want := range []string{"[truncated]", "EST -05:00", "line 42 (3 lines)"} {
		if !strings.Contains(plain, want) {
			t.Errorf("metadata missing %q:\n%s", want, plain)
		}
	}
}

func TestInspectorWrappedHighlightedJSONPreservesPlainText(t *testing.T) {
	fields := map[string]any{
		"alpha":  "https://api.example.com/v1/orders?customer=42&mode=fast&tag=<urgent>",
		"nested": map[string]any{"flag": true, "missing": nil, "count": json.Number("1234567890123456789")},
		"tags":   []any{"one", "日本語タグ", "emoji-🚀-end"},
	}

	tokenLines, trunc := formatJSONTokenLines(fields, maxJSONLogicalLines)
	if trunc {
		t.Fatal("unexpected truncation on small JSON fixture")
	}

	for _, isDark := range []bool{true, false} {
		for _, wrapW := range []int{24, 32, 48} {
			m := New(isDark)
			for idx, tl := range tokenLines {
				var expectedPlain strings.Builder
				for _, tok := range tl {
					expectedPlain.WriteString(tok.text)
				}

				var wrapped []string
				if m.wrapTokenLine(tl, wrapW, maxFormattedLines, &wrapped) {
					t.Fatalf("unexpected truncation wrapping line %d at width %d", idx, wrapW)
				}
				if len(wrapped) == 0 {
					t.Fatalf("line %d wrapped to 0 rows", idx)
				}

				// Verify every wrapped row has exact width and explicit 24-bit BG on every cell,
				// and re-joining stripped wrapped segments reproduces the exact plain JSON line.
				var rejoined strings.Builder
				for rIdx, row := range wrapped {
					assertAllCellsHaveExplicitBG(t, fmt.Sprintf("dark=%v w=%d line=%d row=%d", isDark, wrapW, idx, rIdx), row, wrapW)
					plainRow := ingest.StripControl(row)
					if rIdx == len(wrapped)-1 {
						// Last row of a logical line only has right-side Surface padding spaces.
						// Trim only the added padding (difference between total written width and wrapW).
						rejoined.WriteString(strings.TrimRight(plainRow, " "))
					} else {
						// Interior wrapped rows may have at most 1 trailing pad space if a 2-cell wide
						// grapheme bumped to the next line at col == wrapW-1.
						if strings.HasSuffix(plainRow, " ") && !strings.HasPrefix(expectedPlain.String()[rejoined.Len():], plainRow) {
							plainRow = strings.TrimSuffix(plainRow, " ")
						}
						rejoined.WriteString(plainRow)
					}
				}
				want := strings.TrimRight(expectedPlain.String(), " ")
				if rejoined.String() != want {
					t.Errorf("dark=%v w=%d line %d plain text mismatch:\n got: %q\nwant: %q",
						isDark, wrapW, idx, rejoined.String(), want)
				}
			}
		}
	}
}

func TestInspectorNonJSONAndStackTrace(t *testing.T) {
	rec := ingest.Record{
		Text:      "panic: runtime error: index out of range [3] with length 3",
		Stack:     "goroutine 1 [running]:\nmain.processOrder(0xc000123450)\n\t/app/orders/handler.go:88 +0x1a4\nmain.main()\n\t/app/cmd/main.go:22 +0x40",
		Raw:       "panic: runtime error: index out of range [3] with length 3\ngoroutine 1 [running]:\nmain.processOrder(0xc000123450)\n\t/app/orders/handler.go:88 +0x1a4",
		LineNum:   10,
		LineCount: 4,
	}
	entry := parser.ParseRecord(rec)

	m := New(true)
	m.SetSize(72, 24)
	m.SetEntry(store.StoredEntry{Seq: 10, Entry: entry})

	content, _, _ := m.Render()
	plain := ingest.StripControl(content)
	for _, want := range []string{
		"Inspector",
		"[DETAILS]",
		"Message (non-JSON)",
		"panic: runtime error",
		"Stack Trace",
		"goroutine 1 [running]:",
		"/app/orders/handler.go:88",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("non-JSON inspector missing %q:\n%s", want, plain)
		}
	}

	// Toggle to RAW mode and verify raw multiline content is displayed without wrapping.
	m.ToggleMode()
	if m.Mode() != ModeRaw {
		t.Fatalf("Mode() = %v, want ModeRaw", m.Mode())
	}
	rawContent, _, _ := m.Render()
	rawPlain := ingest.StripControl(rawContent)
	for _, want := range []string{"[RAW]", "panic: runtime error", "goroutine 1 [running]:", "r details"} {
		if !strings.Contains(rawPlain, want) {
			t.Errorf("raw mode missing %q:\n%s", want, rawPlain)
		}
	}
}

func TestInspectorRawHorizontalScrollAndWideGraphemes(t *testing.T) {
	rawLine := "START-" + "日本語🚀👨‍👩‍👧‍👦Cafe\u0301-" + strings.Repeat("abcdefghij", 12) + "-END"
	e := parser.Entry{
		IsJSON:  false,
		Message: "wide raw",
		Raw:     rawLine + "\n\tsecond-line",
		LineNum: 1,
	}

	m := New(true)
	m.SetSize(50, 14)
	m.SetEntry(store.StoredEntry{Seq: 1, Entry: e})
	m.ToggleMode()

	if m.TotalLines() != 2 {
		t.Fatalf("raw TotalLines = %d, want 2 (unwrapped)", m.TotalLines())
	}
	if m.MaxRawWidth() <= m.BodyWidth() {
		t.Fatalf("expected horizontal overflow: maxRawW=%d bodyW=%d", m.MaxRawWidth(), m.BodyWidth())
	}

	// Step right across wide CJK/emoji boundaries (including odd offsets straddling 2-cell chars).
	for step := 0; step < 25; step++ {
		content, x, y := m.Render()
		lines := strings.Split(content, "\n")
		boxW := lipgloss.Width(lines[0])
		if x < 0 || y < 0 || x+boxW > 50 || y+len(lines) > 14 {
			t.Fatalf("step %d: modal overflow (%d,%d) %dx%d", step, x, y, boxW, len(lines))
		}
		for i, line := range lines {
			assertAllCellsHaveExplicitBG(t, fmt.Sprintf("raw-step=%d[%d]", step, i), line, boxW)
		}
		if step == 0 {
			plain := ingest.StripControl(content)
			if !strings.Contains(plain, "START-") || !strings.Contains(plain, "col 1-") {
				t.Errorf("initial raw view missing START- or col indicator:\n%s", plain)
			}
		}
		m.ScrollRight(1)
	}

	// Jump to end -> must show "-END".
	if !m.ScrollLineEnd() {
		t.Fatal("ScrollLineEnd() returned false")
	}
	endPlain := ingest.StripControl(func() string { c, _, _ := m.Render(); return c }())
	if !strings.Contains(endPlain, "-END") {
		t.Errorf("raw view at ScrollLineEnd missing -END:\n%s", endPlain)
	}
	if m.ScrollRight(4) {
		t.Fatal("ScrollRight at end should return false")
	}

	// Scroll left and jump back to start.
	if !m.ScrollLeft(4) {
		t.Fatal("ScrollLeft should move left from end")
	}
	if !m.ScrollLineStart() || m.HorizOffset() != 0 {
		t.Fatalf("ScrollLineStart: hOffset=%d, want 0", m.HorizOffset())
	}
	if m.ScrollLeft(1) {
		t.Fatal("ScrollLeft at col 0 should return false")
	}

	// Resizing wider clamps hOffset down to the new maxHorizOffset (MaxRawWidth - BodyWidth).
	m.ScrollLineEnd()
	prevHOff := m.HorizOffset()
	m.SetSize(220, 30)
	wantClamped := m.MaxRawWidth() - m.BodyWidth()
	if m.HorizOffset() != wantClamped || m.HorizOffset() >= prevHOff {
		t.Fatalf("after wide resize hOffset = %d (prev %d), want %d", m.HorizOffset(), prevHOff, wantClamped)
	}

	// A line that fits within maxModalWidth clamps hOffset all the way to 0 on wide resize.
	med := parser.Entry{Raw: strings.Repeat("x", 70), LineNum: 2}
	m.SetSize(40, 14)
	m.SetEntry(store.StoredEntry{Seq: 2, Entry: med})
	m.ToggleMode()
	m.ScrollLineEnd()
	if m.HorizOffset() <= 0 {
		t.Fatalf("expected positive hOffset at 40x14, got %d", m.HorizOffset())
	}
	m.SetSize(120, 24)
	if m.HorizOffset() != 0 {
		t.Fatalf("expected hOffset clamped to 0 when raw line fits, got %d", m.HorizOffset())
	}
}

func TestInspectorSanitizesUntrustedControlSequences(t *testing.T) {
	evil := "\x1b[31mRED\x1b[0m\x1b]0;EVIL_TITLE\x07\u009b2Jhello\rworld"
	e := parser.Entry{
		IsJSON:  true,
		Service: evil,
		Message: evil,
		TraceID: evil,
		Stack:   evil + "\nframe2 " + evil,
		Raw:     evil,
		Source:  evil,
		Fields: map[string]any{
			"k\x1b[31m": evil,
		},
	}

	m := New(true)
	m.SetSize(80, 24)
	m.SetEntry(store.StoredEntry{Seq: 1, Entry: e})

	checkClean := func(label, s string) {
		t.Helper()
		if strings.Contains(s, "\x07") || strings.Contains(s, "\x1b]0;") || strings.Contains(s, "EVIL_TITLE") || strings.Contains(s, "\u009b") || strings.Contains(s, "\r") {
			t.Fatalf("%s leaked control sequence: %q", label, s)
		}
	}

	fmtOut, _, _ := m.Render()
	checkClean("formatted", fmtOut)
	checkClean("plain-formatted", m.PlainText())

	m.ToggleMode()
	rawOut, _, _ := m.Render()
	checkClean("raw", rawOut)
	checkClean("plain-raw", m.PlainText())
}

func TestInspectorResponsiveSizesThemesAndNoColor(t *testing.T) {
	se := makeStoredFromLine(
		1,
		`{"time":"2026-12-23T10:00:00.250110Z","level":"INFO","msg":"request received","service":"api-gateway","trace_id":"t-slog-001","span_id":"s-100","http":{"method":"POST","path":"/v1/orders"}}`,
		"slog.jsonl",
	)

	sizes := [][2]int{
		{180, 50},
		{80, 24},
		{60, 18},
		{40, 14},
		{24, 10},
		{14, 7},
		{10, 5},
		{8, 4},
		{4, 2},
		{1, 1},
	}

	for _, themeName := range theme.BuiltinNames() {
		th, err := theme.ByName(themeName)
		if err != nil {
			t.Fatalf("ByName(%q): %v", themeName, err)
		}
		for _, sz := range sizes {
			w, h := sz[0], sz[1]
			m := NewWithTheme(th)
			m.SetSize(w, h)
			m.SetEntry(se)

			for _, mode := range []Mode{ModeFormatted, ModeRaw} {
				m.SetMode(mode)
				content, x, y := m.Render()
				if content == "" {
					t.Fatalf("theme=%s mode=%s %dx%d: empty Render()", themeName, mode, w, h)
				}
				lines := strings.Split(content, "\n")
				boxH := len(lines)
				boxW := lipgloss.Width(lines[0])
				if x < 0 || y < 0 || x+boxW > w || y+boxH > h {
					t.Fatalf("theme=%s mode=%s %dx%d: modal (%d,%d) %dx%d overflows",
						themeName, mode, w, h, x, y, boxW, boxH)
				}
				for i, line := range lines {
					assertAllCellsHaveExplicitBG(t, fmt.Sprintf("%s/%s/%dx%d[%d]", themeName, mode, w, h, i), line, boxW)
				}
			}
		}
	}

	// NO_COLOR emits zero ANSI escape sequences in both modes and across sizes.
	nc := NewWithTheme(theme.NoColor())
	nc.SetEntry(se)
	for _, sz := range [][2]int{{80, 24}, {40, 10}, {8, 4}} {
		nc.SetSize(sz[0], sz[1])
		for _, mode := range []Mode{ModeFormatted, ModeRaw} {
			nc.SetMode(mode)
			out, _, _ := nc.Render()
			if out == "" {
				t.Fatalf("NO_COLOR %s %dx%d returned empty", mode, sz[0], sz[1])
			}
			if strings.Contains(out, "\x1b") {
				t.Fatalf("NO_COLOR %s %dx%d emitted ANSI: %q", mode, sz[0], sz[1], out)
			}
		}
	}

	// Zero size renders empty box and PlainText returns readable output.
	zero := New(true)
	zero.SetEntry(se)
	if out, _, _ := zero.Render(); out != "" {
		t.Fatalf("zero-size Render() = %q, want empty", out)
	}
	if pt := zero.PlainText(); !strings.Contains(pt, "Inspector [JSON]") || !strings.Contains(pt, "api-gateway") {
		t.Fatalf("unexpected PlainText():\n%s", pt)
	}
}

func TestInspectorHuge80KBEntryBoundedAndFastRender(t *testing.T) {
	// Load the real 80 KB fixture from testdata/over64k.jsonl.
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "over64k.jsonl"))
	if err != nil {
		t.Fatalf("read over64k.jsonl: %v", err)
	}
	rawLines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(rawLines) < 2 || len(rawLines[1]) < 65536 {
		t.Fatalf("expected >64KB second line in over64k.jsonl, got %d lines (line 2 len=%d)",
			len(rawLines), len(rawLines[1]))
	}
	se := makeStoredFromLine(2, rawLines[1], "over64k.jsonl")

	m := New(true)
	m.SetSize(80, 24)
	m.SetEntry(se)

	if m.TotalLines() == 0 || m.TotalLines() > maxFormattedLines {
		t.Fatalf("80KB formatted TotalLines = %d, want in (0, %d]", m.TotalLines(), maxFormattedLines)
	}

	// Verify Render() is fast and deterministic across repeated calls / scrolling.
	content, _, _ := m.Render()
	lines := strings.Split(content, "\n")
	boxW := lipgloss.Width(lines[0])
	for i, line := range lines {
		assertAllCellsHaveExplicitBG(t, fmt.Sprintf("80kb-fmt[%d]", i), line, boxW)
	}

	// Raw mode handles 80 KB line cleanly and scrolls all the way to the end.
	m.ToggleMode()
	m.ScrollLineEnd()
	rawEnd, _, _ := m.Render()
	rawEndLines := strings.Split(rawEnd, "\n")
	rawBoxW := lipgloss.Width(rawEndLines[0])
	for i, line := range rawEndLines {
		assertAllCellsHaveExplicitBG(t, fmt.Sprintf("80kb-raw-end[%d]", i), line, rawBoxW)
	}

	// Synthetic huge payload (5000 keys + 200KB string) strictly hits the line cap and shows truncation notice.
	hugeFields := make(map[string]any, 2500)
	for i := 0; i < 2500; i++ {
		hugeFields[fmt.Sprintf("k%04d", i)] = strings.Repeat("x", 100)
	}
	hugeEntry := store.StoredEntry{
		Seq: 99,
		Entry: parser.Entry{
			IsJSON: true,
			Fields: hugeFields,
			Raw:    `{"huge":"` + strings.Repeat("y", 200_000) + `"}`,
		},
	}
	m.SetEntry(hugeEntry)
	if !m.FormattedTruncated() {
		t.Fatal("expected huge 2500-key JSON entry to hit formatting line cap")
	}
	if m.TotalLines() > maxFormattedLines {
		t.Fatalf("huge formatted TotalLines = %d, exceeds cap %d", m.TotalLines(), maxFormattedLines)
	}
	m.GotoBottom()
	bottomPlain := ingest.StripControl(func() string { c, _, _ := m.Render(); return c }())
	if !strings.Contains(bottomPlain, "truncated") {
		t.Errorf("capped formatted view missing truncation notice at bottom:\n%s", bottomPlain)
	}
}

func TestInspectorScrollingAndResizeClamp(t *testing.T) {
	fields := make(map[string]any, 40)
	for i := 0; i < 40; i++ {
		fields[fmt.Sprintf("field_%02d", i)] = fmt.Sprintf("value-%02d", i)
	}
	se := store.StoredEntry{
		Seq: 1,
		Entry: parser.Entry{
			IsJSON: true,
			Fields: fields,
			Raw:    `{"raw":"line"}`,
		},
	}

	m := New(true)
	m.SetSize(60, 14)
	m.SetEntry(se)

	if m.TotalLines() <= m.BodyHeight() {
		t.Fatalf("expected scrollable inspector at 60x14: total=%d bodyH=%d", m.TotalLines(), m.BodyHeight())
	}
	if m.ScrollUp(1) {
		t.Fatal("ScrollUp at top should return false")
	}
	if !m.ScrollDown(3) || m.Offset() != 3 {
		t.Fatalf("ScrollDown(3): offset=%d, want 3", m.Offset())
	}
	if !m.HalfPageDown() || m.Offset() <= 3 {
		t.Fatalf("HalfPageDown did not advance: offset=%d", m.Offset())
	}
	if !m.PageDown() {
		t.Fatal("PageDown should advance")
	}
	if !m.GotoBottom() {
		t.Fatal("GotoBottom should move to bottom")
	}
	maxOff := m.Offset()
	if m.ScrollDown(1) {
		t.Fatal("ScrollDown at bottom should return false")
	}
	if !m.HalfPageUp() || m.Offset() >= maxOff {
		t.Fatalf("HalfPageUp did not move up from %d (got %d)", maxOff, m.Offset())
	}
	if !m.PageUp() {
		t.Fatal("PageUp should move up")
	}
	if !m.GotoTop() || m.Offset() != 0 {
		t.Fatalf("GotoTop: offset=%d, want 0", m.Offset())
	}

	// Scroll to bottom, then resize tall enough to fit everything -> offset clamps to 0.
	m.GotoBottom()
	if m.Offset() == 0 {
		t.Fatal("expected non-zero offset before tall resize")
	}
	m.SetSize(120, 80)
	if m.Offset() != 0 {
		t.Fatalf("resize to 120x80 did not clamp offset to 0: got %d", m.Offset())
	}
}

func TestInspectorServiceColorAndASCIIFallback(t *testing.T) {
	se := makeStoredFromLine(
		1,
		`{"time":"2026-12-24T10:00:00.250Z","level":"INFO","msg":"charge completed","service":"payments","trace_id":"t-1","extra":{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7}}`,
		"app.jsonl",
	)

	// Service metadata uses theme.ServiceColor (consistent with table and waterfall).
	for _, name := range theme.BuiltinNames() {
		th, err := theme.ByName(name)
		if err != nil {
			t.Fatalf("ByName(%q): %v", name, err)
		}
		st := StylesFromTheme(th)
		if got, want := st.ServiceStyle("payments").GetForeground(), th.ServiceColor("payments"); got != want {
			t.Errorf("theme %q inspector ServiceStyle(payments) = %v, want %v", name, got, want)
		}
	}

	for _, tc := range []struct {
		name string
		th   theme.Theme
	}{
		{"color_ascii", theme.Default(true).WithASCII(true)},
		{"nocolor_ascii", theme.NoColor().WithASCII(true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewWithTheme(tc.th)
			m.SetSize(60, 18) // shows JSON section rule while still requiring scrollbar
			m.SetEntry(se)

			content, _, _ := m.Render()
			if tc.th.IsNoColor() && strings.Contains(content, "\x1b") {
				t.Fatalf("%s emitted ANSI: %q", tc.name, content)
			}
			if !tc.th.IsNoColor() && !strings.Contains(content, "\x1b") {
				t.Fatalf("%s expected ANSI colors", tc.name)
			}
			plain := ingest.StripControl(content)
			for i := 0; i < len(plain); i++ {
				if plain[i] > 0x7e {
					t.Fatalf("%s rendered non-ASCII byte 0x%02x in:\n%s", tc.name, plain[i], plain)
				}
			}
			for _, want := range []string{"+---", "|", "Inspector /", "JSON ---", "#", " | "} {
				if !strings.Contains(plain, want) {
					t.Errorf("%s missing ASCII chrome %q:\n%s", tc.name, want, plain)
				}
			}

			pt := m.PlainText()
			for i := 0; i < len(pt); i++ {
				if pt[i] > 0x7e {
					t.Fatalf("%s PlainText emitted non-ASCII byte 0x%02x:\n%s", tc.name, pt[i], pt)
				}
			}
		})
	}
}

func TestInspectorTraceBadgesConsistencyASCIIAndNoColor(t *testing.T) {
	const longTrace = "a94f1234567890abcdef1234567890c2"
	seLong := makeStoredFromLine(
		1,
		`{"time":"2026-12-24T10:00:00.250Z","level":"INFO","msg":"charge completed","service":"payments","trace_id":"`+longTrace+`"}`,
		"app.jsonl",
	)
	seShort := makeStoredFromLine(
		2,
		`{"time":"2026-12-24T10:00:00.260Z","level":"INFO","msg":"ok","service":"payments","trace_id":"tr-7"}`,
		"app.jsonl",
	)

	sgrFG := func(c interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}
	sgrBG := func(c interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}

	for _, name := range theme.BuiltinNames() {
		th, err := theme.ByName(name)
		if err != nil {
			t.Fatalf("ByName(%q): %v", name, err)
		}
		st := StylesFromTheme(th)
		if got, want := st.TraceStyle(longTrace).GetForeground(), th.TraceColor(longTrace); got != want {
			t.Errorf("theme %q inspector TraceStyle FG = %v, want %v", name, got, want)
		}
		if got := st.TraceStyle(longTrace).GetBackground(); got != th.Palette.BgLessVisible {
			t.Errorf("theme %q inspector TraceStyle BG = %v, want BgLessVisible", name, got)
		}

		// Long trace ID shows short colored badge (#a94f…c2) + plain full ID (not a wide colored fill).
		m := NewWithTheme(th)
		m.SetSize(100, 24)
		m.SetEntry(seLong)
		content, _, _ := m.Render()
		var traceLine string
		for _, line := range strings.Split(content, "\n") {
			if strings.Contains(ingest.StripControl(line), "Trace:") {
				traceLine = line
				break
			}
		}
		if traceLine == "" {
			t.Fatalf("theme %q inspector missing Trace: line", name)
		}
		plainLine := ingest.StripControl(traceLine)
		wantTraceText := "#a94f…c2 → " + longTrace
		if !strings.Contains(plainLine, wantTraceText) {
			t.Errorf("theme %q inspector Trace line = %q, want %q", name, plainLine, wantTraceText)
		}
		if pt := m.PlainText(); !strings.Contains(pt, "Trace: "+wantTraceText) {
			t.Errorf("theme %q inspector PlainText missing %q:\n%s", name, "Trace: "+wantTraceText, pt)
		}
		badgeBG := sgrBG(th.Palette.BgLessVisible)
		badgeFG := sgrFG(th.TraceColor(longTrace))
		if !strings.Contains(traceLine, badgeBG) || !strings.Contains(traceLine, badgeFG) {
			t.Errorf("theme %q inspector Trace badge missing BgLessVisible/TraceColor: %q", name, traceLine)
		}
		// Full ID portion must sit on plain BgBase, NOT a wide BgLessVisible fill.
		idxFull := strings.Index(traceLine, longTrace)
		idxBadge := strings.Index(traceLine, "#a94f")
		if idxBadge < 0 || idxFull <= idxBadge {
			t.Fatalf("theme %q inspector missing badge/full trace positions in styled line", name)
		}
		between := traceLine[idxBadge:idxFull]
		if !strings.Contains(between, sgrBG(th.Palette.BgBase)) {
			t.Errorf("theme %q inspector full ID should sit on plain BgBase, not wide badge fill: %q", name, between)
		}

		// Short trace ID renders compact #tr-7 badge without redundant repeat.
		m.SetEntry(seShort)
		shortContent, _, _ := m.Render()
		shortPlain := ingest.StripControl(shortContent)
		if !strings.Contains(shortPlain, "#tr-7") || strings.Contains(shortPlain, "#tr-7 tr-7") {
			t.Errorf("theme %q inspector short trace ID = %q", name, shortPlain)
		}
	}

	// Narrow inspector modal where badge cannot fit on Trace: line degrades to plain text (no clipped badge).
	th := theme.Default(true)
	nm := NewWithTheme(th)
	nm.SetSize(22, 20)
	nm.SetEntry(seLong)
	narrowContent, _, _ := nm.Render()
	for _, line := range strings.Split(narrowContent, "\n") {
		if strings.Contains(ingest.StripControl(line), "Trace:") && strings.Contains(line, sgrBG(th.Palette.BgLessVisible)) {
			t.Errorf("narrow inspector should degrade Trace line to plain text, got clipped badge: %q", line)
		}
	}

	// ASCII + NO_COLOR checks on long trace ID.
	for _, tc := range []struct {
		name string
		th   theme.Theme
	}{
		{"color_ascii", theme.Default(true).WithASCII(true)},
		{"nocolor_unicode", theme.NoColor()},
		{"nocolor_ascii", theme.NoColor().WithASCII(true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewWithTheme(tc.th)
			m.SetSize(100, 24)
			m.SetEntry(seLong)

			content, _, _ := m.Render()
			if tc.th.IsNoColor() && strings.Contains(content, "\x1b") {
				t.Fatalf("%s emitted ANSI: %q", tc.name, content)
			}
			plain := ingest.StripControl(content)
			wantBadge := "#a94f…c2"
			wantArrow := "→"
			if tc.th.IsASCII() {
				wantBadge = "#a94..c2"
				wantArrow = "->"
				for i := 0; i < len(plain); i++ {
					if plain[i] > 0x7e {
						t.Fatalf("%s rendered non-ASCII byte 0x%02x:\n%s", tc.name, plain[i], plain)
					}
				}
				pt := m.PlainText()
				for i := 0; i < len(pt); i++ {
					if pt[i] > 0x7e {
						t.Fatalf("%s PlainText non-ASCII byte 0x%02x:\n%s", tc.name, pt[i], pt)
					}
				}
			}
			wantTrace := wantBadge + " " + wantArrow + " " + longTrace
			if !strings.Contains(plain, wantTrace) {
				t.Errorf("%s missing %q in inspector:\n%s", tc.name, wantTrace, plain)
			}
			if pt := m.PlainText(); !strings.Contains(pt, "Trace: "+wantTrace) {
				t.Errorf("%s missing %q in PlainText:\n%s", tc.name, "Trace: "+wantTrace, pt)
			}
		})
	}
}

func TestInspectorNumericTimeArrowUnicodeAndASCII(t *testing.T) {
	se := makeStoredFromLine(
		1,
		`{"__REALTIME_TIMESTAMP":"1798020003010123","PRIORITY":"6","_SYSTEMD_UNIT":"sshd.service","MESSAGE":"Accepted publickey"}`,
		"journal.jsonl",
	)

	for _, tc := range []struct {
		name      string
		th        theme.Theme
		wantArrow string
	}{
		{"color_unicode", theme.Default(true), "→"},
		{"nocolor_unicode", theme.NoColor(), "→"},
		{"color_ascii", theme.Default(true).WithASCII(true), "->"},
		{"nocolor_ascii", theme.NoColor().WithASCII(true), "->"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewWithTheme(tc.th)
			m.SetSize(110, 24)
			m.SetEntry(se)

			content, _, _ := m.Render()
			if tc.th.IsNoColor() && strings.Contains(content, "\x1b") {
				t.Fatalf("%s emitted ANSI: %q", tc.name, content)
			}
			plain := ingest.StripControl(content)
			pt := m.PlainText()

			if tc.th.IsASCII() {
				for i := 0; i < len(plain); i++ {
					if plain[i] > 0x7e {
						t.Fatalf("%s rendered non-ASCII byte 0x%02x:\n%s", tc.name, plain[i], plain)
					}
				}
				for i := 0; i < len(pt); i++ {
					if pt[i] > 0x7e {
						t.Fatalf("%s PlainText non-ASCII byte 0x%02x:\n%s", tc.name, pt[i], pt)
					}
				}
			}

			wantTime := "1798020003010123 " + tc.wantArrow + " 2026-12-23T10:00:03.010123Z (UTC, __REALTIME_TIMESTAMP)"
			if !strings.Contains(plain, wantTime) {
				t.Errorf("%s Render missing %q:\n%s", tc.name, wantTime, plain)
			}
			if !strings.Contains(pt, "Time: "+wantTime) {
				t.Errorf("%s PlainText missing %q:\n%s", tc.name, "Time: "+wantTime, pt)
			}
		})
	}
}
