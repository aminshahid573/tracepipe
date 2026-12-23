package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFixturesPresent(t *testing.T) {
	expected := []string{
		"slog.jsonl",
		"zap.jsonl",
		"zerolog.jsonl",
		"pino.jsonl",
		"logrus.jsonl",
		"bunyan.jsonl",
		"docker-compose.log",
		"k8s-mixed.log",
		"go-panic.log",
		"python-traceback.log",
		"nginx-raw.log",
		"malformed.log",
		"over64k.jsonl",
		"ansi.log",
		"spans.jsonl",
	}

	dir := filepath.Join("..", "..", "testdata")
	for _, name := range expected {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			t.Errorf("fixture %s missing: %v", name, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("fixture %s is empty", name)
		}
	}
}

func TestJSONLFixturesValidObjects(t *testing.T) {
	jsonlFixtures := []string{
		"slog.jsonl",
		"zap.jsonl",
		"zerolog.jsonl",
		"pino.jsonl",
		"logrus.jsonl",
		"bunyan.jsonl",
		"over64k.jsonl",
		"spans.jsonl",
	}

	dir := filepath.Join("..", "..", "testdata")
	for _, name := range jsonlFixtures {
		t.Run(name, func(t *testing.T) {
			lines := readAllLines(t, filepath.Join(dir, name))
			if len(lines) == 0 {
				t.Fatalf("%s has no lines", name)
			}
			for i, line := range lines {
				var obj map[string]any
				if err := json.Unmarshal(line, &obj); err != nil {
					t.Errorf("%s line %d: invalid JSON object: %v", name, i+1, err)
				}
			}
		})
	}
}

func TestFixtureSpecificProperties(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata")

	t.Run("over64k has line over 64 KiB and under 1 MiB", func(t *testing.T) {
		path := filepath.Join(dir, "over64k.jsonl")
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() < 70*1024 || info.Size() > 100*1024 {
			t.Fatalf("over64k.jsonl size = %d, want around 80 KB (70-100 KB)", info.Size())
		}
		lines := readAllLines(t, path)
		foundLarge := false
		for _, line := range lines {
			if len(line) > 64*1024 && len(line) < 1024*1024 {
				foundLarge = true
			}
		}
		if !foundLarge {
			t.Fatal("over64k.jsonl does not contain a line between 64 KiB and 1 MiB")
		}
	})

	t.Run("ansi contains raw and json-escaped control sequences", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(dir, "ansi.log"))
		if err != nil {
			t.Fatal(err)
		}
		checks := []struct {
			desc string
			sub  []byte
		}{
			{"raw CSI ESC[", []byte("\x1b[")},
			{"raw OSC ESC]", []byte("\x1b]")},
			{"raw BEL", []byte("\x07")},
			{"raw BS", []byte("\x08")},
			{"JSON-escaped ESC", []byte(`\u001b`)},
		}
		for _, c := range checks {
			if !bytes.Contains(raw, c.sub) {
				t.Errorf("ansi.log missing %s", c.desc)
			}
		}
	})

	t.Run("malformed contains invalid json lines", func(t *testing.T) {
		lines := readAllLines(t, filepath.Join(dir, "malformed.log"))
		invalidCount := 0
		validCount := 0
		for _, line := range lines {
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			var obj map[string]any
			if err := json.Unmarshal(line, &obj); err != nil {
				invalidCount++
			} else {
				validCount++
			}
		}
		if invalidCount == 0 {
			t.Error("malformed.log should contain non-object or invalid JSON lines")
		}
		if validCount == 0 {
			t.Error("malformed.log should also contain valid JSON lines for recovery tests")
		}
	})

	t.Run("multiline and prefix markers", func(t *testing.T) {
		cases := []struct {
			file   string
			substr string
		}{
			{"docker-compose.log", " | "},
			{"k8s-mixed.log", "2026-12-23T10:00:07."},
			{"go-panic.log", "goroutine 47 [running]:"},
			{"python-traceback.log", "Traceback (most recent call last):"},
			{"nginx-raw.log", "HTTP/1.1"},
			{"spans.jsonl", "parent_span_id"},
		}
		for _, tc := range cases {
			data, err := os.ReadFile(filepath.Join(dir, tc.file))
			if err != nil {
				t.Fatalf("read %s: %v", tc.file, err)
			}
			if !strings.Contains(string(data), tc.substr) {
				t.Errorf("%s missing expected marker %q", tc.file, tc.substr)
			}
		}
	})

	t.Run("zap and pino epoch timestamps are on 2026-12-23 UTC", func(t *testing.T) {
		for i, line := range readAllLines(t, filepath.Join(dir, "zap.jsonl")) {
			var obj struct {
				TS float64 `json:"ts"`
			}
			if err := json.Unmarshal(line, &obj); err != nil {
				t.Fatalf("zap line %d: %v", i+1, err)
			}
			got := time.Unix(int64(obj.TS), 0).UTC().Format("2006-01-02")
			if got != "2026-12-23" {
				t.Errorf("zap line %d ts %v = %s, want 2026-12-23", i+1, obj.TS, got)
			}
		}
		for i, line := range readAllLines(t, filepath.Join(dir, "pino.jsonl")) {
			var obj struct {
				Time int64 `json:"time"`
			}
			if err := json.Unmarshal(line, &obj); err != nil {
				t.Fatalf("pino line %d: %v", i+1, err)
			}
			got := time.UnixMilli(obj.Time).UTC().Format("2006-01-02")
			if got != "2026-12-23" {
				t.Errorf("pino line %d time %d = %s, want 2026-12-23", i+1, obj.Time, got)
			}
		}
	})
}

func readAllLines(t *testing.T, path string) [][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil {
			t.Errorf("close %s: %v", path, cerr)
		}
	}()

	r := bufio.NewReaderSize(f, 128*1024)
	var lines [][]byte
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			lines = append(lines, bytes.TrimRight(line, "\r\n"))
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
	}
	return lines
}
