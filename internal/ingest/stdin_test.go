package ingest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func readAllFromReader(t *testing.T, lr *LineReader) []Line {
	t.Helper()
	var lines []Line
	for {
		line, err := lr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("unexpected error on line %d: %v", len(lines)+1, err)
		}
		lines = append(lines, line)
	}
	return lines
}

func TestLineReaderBasicAndCleanEOF(t *testing.T) {
	t.Run("empty input returns EOF immediately", func(t *testing.T) {
		lr := NewLineReader(strings.NewReader(""))
		_, err := lr.Next()
		if !errors.Is(err, io.EOF) {
			t.Fatalf("first Next err = %v, want io.EOF", err)
		}
		// Repeated calls after EOF remain io.EOF.
		_, err = lr.Next()
		if !errors.Is(err, io.EOF) {
			t.Fatalf("second Next err = %v, want io.EOF", err)
		}
	})

	t.Run("trailing newline does not emit extra empty line", func(t *testing.T) {
		lr := NewLineReader(strings.NewReader("first\nsecond\n"))
		lines := readAllFromReader(t, lr)
		if len(lines) != 2 {
			t.Fatalf("got %d lines, want 2: %+v", len(lines), lines)
		}
		if lines[0].LineNum != 1 || lines[0].Text != "first" || lines[0].Raw != "first" {
			t.Errorf("line 1 = %+v", lines[0])
		}
		if lines[1].LineNum != 2 || lines[1].Text != "second" || lines[1].Raw != "second" {
			t.Errorf("line 2 = %+v", lines[1])
		}
	})

	t.Run("final line without trailing newline is preserved", func(t *testing.T) {
		lr := NewLineReader(strings.NewReader("alpha\nbeta"))
		lines := readAllFromReader(t, lr)
		if len(lines) != 2 {
			t.Fatalf("got %d lines, want 2", len(lines))
		}
		if lines[1].Text != "beta" || lines[1].Raw != "beta" || lines[1].LineNum != 2 {
			t.Errorf("line 2 = %+v", lines[1])
		}
	})

	t.Run("CRLF and blank lines are returned with 1-based LineNum", func(t *testing.T) {
		lr := NewLineReader(strings.NewReader("one\r\n\r\n\ntwo\r\n"))
		lines := readAllFromReader(t, lr)
		if len(lines) != 4 {
			t.Fatalf("got %d lines, want 4: %+v", len(lines), lines)
		}
		want := []string{"one", "", "", "two"}
		for i, w := range want {
			if lines[i].LineNum != int64(i+1) {
				t.Errorf("line %d LineNum = %d, want %d", i, lines[i].LineNum, i+1)
			}
			if lines[i].Text != w || lines[i].Raw != w {
				t.Errorf("line %d = (Text:%q Raw:%q), want %q", i, lines[i].Text, lines[i].Raw, w)
			}
		}
	})
}

func TestLineReaderRawPreservedAndTextSanitized(t *testing.T) {
	rawLine := "\x1b[36mapi-1 |\x1b[0m {\"msg\":\"\x1b[31merr\x1b[0m \\u001b[32mok\\u001b[0m \\u0022q\\u0022\"}"
	lr := NewLineReader(strings.NewReader(rawLine + "\n"))

	line, err := lr.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if line.Raw != rawLine {
		t.Errorf("Raw = %q, want %q", line.Raw, rawLine)
	}
	wantText := `api-1 | {"msg":"err ok \u0022q\u0022"}`
	if line.Text != wantText {
		t.Errorf("Text = %q, want %q", line.Text, wantText)
	}
	if StripLineControl(line.Raw) != line.Text {
		t.Errorf("StripLineControl(Raw) != Text")
	}
}

func TestLineReaderLongLinesAndTruncation(t *testing.T) {
	t.Run("exact 1 MiB line is not truncated", func(t *testing.T) {
		payload := strings.Repeat("a", DefaultMaxLineBytes)
		lr := NewLineReader(strings.NewReader(payload + "\nnext\n"))
		lines := readAllFromReader(t, lr)
		if len(lines) != 2 {
			t.Fatalf("got %d lines, want 2", len(lines))
		}
		if lines[0].Truncated {
			t.Errorf("exact 1 MiB line marked Truncated = true")
		}
		if len(lines[0].Raw) != DefaultMaxLineBytes || len(lines[0].Text) != DefaultMaxLineBytes {
			t.Errorf("len = (Raw:%d Text:%d), want %d", len(lines[0].Raw), len(lines[0].Text), DefaultMaxLineBytes)
		}
		if lines[1].Text != "next" || lines[1].LineNum != 2 || lines[1].Truncated {
			t.Errorf("second line = %+v", lines[1])
		}
	})

	t.Run("over 1 MiB line is truncated and subsequent line recovers", func(t *testing.T) {
		oversized := strings.Repeat("x", DefaultMaxLineBytes+50000)
		lr := NewLineReader(strings.NewReader(oversized + "\nafter\n"))
		lines := readAllFromReader(t, lr)
		if len(lines) != 2 {
			t.Fatalf("got %d lines, want 2", len(lines))
		}
		if !lines[0].Truncated {
			t.Errorf("oversized line Truncated = false, want true")
		}
		if len(lines[0].Raw) != DefaultMaxLineBytes || len(lines[0].Text) != DefaultMaxLineBytes {
			t.Errorf("truncated len = (Raw:%d Text:%d), want %d", len(lines[0].Raw), len(lines[0].Text), DefaultMaxLineBytes)
		}
		if lines[1].Text != "after" || lines[1].LineNum != 2 || lines[1].Truncated {
			t.Errorf("line after oversized = %+v", lines[1])
		}
	})

	t.Run("oversized line at EOF without newline", func(t *testing.T) {
		lr := NewLineReaderWithLimit(strings.NewReader("0123456789extra"), 10)
		lines := readAllFromReader(t, lr)
		if len(lines) != 1 {
			t.Fatalf("got %d lines, want 1", len(lines))
		}
		if !lines[0].Truncated || lines[0].Text != "0123456789" || lines[0].Raw != "0123456789" {
			t.Errorf("got %+v", lines[0])
		}
	})

	t.Run("CRLF split across internal buffer chunk at exact limit is not truncated", func(t *testing.T) {
		// Buffer size 16 (minimum bufio size) with limit 15 puts '\r' at byte 15
		// and '\n' in the next chunk.
		payload := strings.Repeat("b", 15)
		lr := newLineReader(strings.NewReader(payload+"\r\nsecond\r\n"), 15, 16)
		lines := readAllFromReader(t, lr)
		if len(lines) != 2 {
			t.Fatalf("got %d lines, want 2", len(lines))
		}
		if lines[0].Truncated {
			t.Errorf("exact-limit CRLF line marked Truncated = true")
		}
		if lines[0].Raw != payload || lines[0].Text != payload {
			t.Errorf("line 1 = %+v, want %q", lines[0], payload)
		}
		if lines[1].Text != "second" || lines[1].Truncated {
			t.Errorf("line 2 = %+v", lines[1])
		}
	})

	t.Run("truncation preserves UTF-8 rune boundaries", func(t *testing.T) {
		// 9 ASCII bytes + 4-byte emoji = 13 bytes; limit 10 cuts inside the emoji.
		input := "123456789🚀tail\n"
		lr := NewLineReaderWithLimit(strings.NewReader(input), 10)
		line, err := lr.Next()
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		if !line.Truncated {
			t.Errorf("Truncated = false, want true")
		}
		if !utf8.ValidString(line.Raw) || !utf8.ValidString(line.Text) {
			t.Errorf("truncated output is invalid UTF-8: Raw=%q Text=%q", line.Raw, line.Text)
		}
		if line.Raw != "123456789" || line.Text != "123456789" {
			t.Errorf("got Raw=%q Text=%q, want %q", line.Raw, line.Text, "123456789")
		}
	})

	t.Run("non-positive limit falls back to DefaultMaxLineBytes", func(t *testing.T) {
		payload := strings.Repeat("z", 70*1024)
		lr := NewLineReaderWithLimit(strings.NewReader(payload+"\n"), 0)
		line, err := lr.Next()
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		if line.Truncated || len(line.Text) != len(payload) {
			t.Errorf("got len=%d Truncated=%v", len(line.Text), line.Truncated)
		}
	})
}

func TestLineReaderFixtures(t *testing.T) {
	t.Run("over64k.jsonl reads without truncation", func(t *testing.T) {
		f, err := os.Open(filepath.Join("..", "..", "testdata", "over64k.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if cerr := f.Close(); cerr != nil {
				t.Errorf("close: %v", cerr)
			}
		}()

		lines := readAllFromReader(t, NewLineReader(f))
		if len(lines) != 3 {
			t.Fatalf("got %d lines, want 3", len(lines))
		}
		if lines[1].Truncated {
			t.Errorf("over64k line 2 was truncated")
		}
		if len(lines[1].Text) <= 64*1024 {
			t.Errorf("over64k line 2 len = %d, want > 64 KiB", len(lines[1].Text))
		}
		for i, l := range lines {
			var obj map[string]any
			if err := json.Unmarshal([]byte(l.Text), &obj); err != nil {
				t.Errorf("line %d invalid JSON: %v", i+1, err)
			}
		}
	})

	t.Run("ansi.log strips raw and JSON-escaped sequences while keeping Raw", func(t *testing.T) {
		f, err := os.Open(filepath.Join("..", "..", "testdata", "ansi.log"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if cerr := f.Close(); cerr != nil {
				t.Errorf("close: %v", cerr)
			}
		}()

		lines := readAllFromReader(t, NewLineReader(f))
		wantText := []string{
			`api-1  | {"time":"2026-12-23T10:00:16.000Z","level":"info","msg":"colored ok"}`,
			`{"time":"2026-12-23T10:00:16.100Z","level":"error","service":"edge","msg":"fake red error and osc52"}`,
			`plain line with clear screen and osc title`,
			`hyperlink click here and bell and bs and cr`,
			`{"time":"2026-12-23T10:00:16.500Z","level":"warn","service":"edge","msg":"clean line after ansi"}`,
		}
		if len(lines) != len(wantText) {
			t.Fatalf("got %d lines, want %d", len(lines), len(wantText))
		}
		for i, want := range wantText {
			if lines[i].LineNum != int64(i+1) {
				t.Errorf("line %d LineNum = %d, want %d", i+1, lines[i].LineNum, i+1)
			}
			if lines[i].Text != want {
				t.Errorf("line %d Text:\n got: %q\nwant: %q", i+1, lines[i].Text, want)
			}
			assertNoRawControls(t, lines[i].Text)
		}
		// Raw preserves original untrusted bytes for lines with ANSI sequences.
		if !bytes.Contains([]byte(lines[0].Raw), []byte("\x1b[36m")) {
			t.Errorf("line 1 Raw did not retain original ANSI sequence")
		}
		if !strings.Contains(lines[1].Raw, `\u001b[31m`) {
			t.Errorf("line 2 Raw did not retain original JSON escape")
		}
	})
}

type errReader struct {
	data []byte
	err  error
	done bool
}

func (e *errReader) Read(p []byte) (int, error) {
	if !e.done && len(e.data) > 0 {
		e.done = true
		n := copy(p, e.data)
		return n, nil
	}
	return 0, e.err
}

func TestLineReaderErrors(t *testing.T) {
	t.Run("nil reader returns ErrNilReader without panicking", func(t *testing.T) {
		lr := NewLineReader(nil)
		_, err := lr.Next()
		if !errors.Is(err, ErrNilReader) {
			t.Fatalf("err = %v, want ErrNilReader", err)
		}

		var nilLR *LineReader
		_, err = nilLR.Next()
		if !errors.Is(err, ErrNilReader) {
			t.Fatalf("nil receiver err = %v, want ErrNilReader", err)
		}
	})

	t.Run("read error is propagated", func(t *testing.T) {
		boom := errors.New("broken pipe")
		lr := NewLineReader(&errReader{
			data: []byte("ok line\npartial"),
			err:  boom,
		})

		line, err := lr.Next()
		if err != nil {
			t.Fatalf("line 1 err = %v, want nil", err)
		}
		if line.Text != "ok line" || line.LineNum != 1 {
			t.Errorf("line 1 = %+v", line)
		}

		_, err = lr.Next()
		if !errors.Is(err, boom) {
			t.Fatalf("line 2 err = %v, want %v", err, boom)
		}
	})
}
