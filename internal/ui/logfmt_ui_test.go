package ui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/components/inspector"
)

func TestLogfmtEntryInspectorCopyExportAndPin(t *testing.T) {
	raw := `time=2026-12-23T10:00:01Z level=error service=payments msg="charge failed" trace_id=tr-lf-1 duration=480ms status=502`
	entry := parser.ParseLine(ingest.Line{
		Text:    ingest.StripLineControl(raw),
		Raw:     raw,
		LineNum: 1,
	})
	if !entry.IsLogfmt || entry.IsJSON {
		t.Fatalf("expected IsLogfmt=true IsJSON=false, got (%v, %v)", entry.IsLogfmt, entry.IsJSON)
	}

	// Inspector renders logfmt Fields as JSON object and keeps Raw verbatim in raw mode.
	insp := inspector.NewWithTheme(theme.NoColor())
	insp.SetSize(100, 30)
	insp.SetEntry(store.StoredEntry{Seq: 1, Entry: entry})
	plainJSON := insp.PlainText()
	if !strings.Contains(plainJSON, "Inspector [JSON]") || !strings.Contains(plainJSON, `"status": "502"`) {
		t.Errorf("inspector formatted view missing JSON fields for logfmt:\n%s", plainJSON)
	}
	insp.ToggleMode()
	plainRaw := insp.PlainText()
	if !strings.Contains(plainRaw, "Inspector [RAW]") || !strings.Contains(plainRaw, raw) {
		t.Errorf("inspector raw view did not preserve raw logfmt verbatim:\n%s", plainRaw)
	}

	// y copy copies Fields as JSON object; preferRaw copies raw logfmt verbatim.
	payload, kind := formatEntryForCopy(entry, false)
	if kind != "JSON" {
		t.Errorf("copy kind = %q, want JSON", kind)
	}
	var copied map[string]any
	if err := json.Unmarshal([]byte(payload), &copied); err != nil {
		t.Fatalf("copied payload not valid JSON: %v\npayload=%s", err, payload)
	}
	if copied["status"] != "502" || copied["msg"] != "charge failed" {
		t.Errorf("copied JSON mismatch: %#v", copied)
	}
	rawPayload, rawKind := formatEntryForCopy(entry, true)
	if rawKind != "raw line" || rawPayload != raw {
		t.Errorf("preferRaw copy = (%q, %q), want (%q, %q)", rawKind, rawPayload, "raw line", raw)
	}

	// Export formats logfmt Fields as valid JSONL object without mutating e.Fields.
	exported, err := formatEntryForJSONL(entry)
	if err != nil {
		t.Fatalf("formatEntryForJSONL err = %v", err)
	}
	var exportedObj map[string]any
	if err := json.Unmarshal([]byte(exported), &exportedObj); err != nil {
		t.Fatalf("exported JSONL invalid: %v\nline=%s", err, exported)
	}
	if exportedObj["status"] != "502" || exportedObj["service"] != "payments" {
		t.Errorf("exported object mismatch: %#v", exportedObj)
	}
	if entry.Raw != raw {
		t.Errorf("entry.Raw modified after export")
	}

	// Pin discovery surfaces custom logfmt fields (like status).
	se := store.StoredEntry{Seq: 1, Entry: entry}
	opts := discoverFieldOptions(se, true, []store.StoredEntry{se})
	foundStatus := false
	for _, opt := range opts {
		if opt.Key == "status" {
			foundStatus = true
			break
		}
	}
	if !foundStatus {
		t.Errorf("discoverFieldOptions did not discover logfmt custom field 'status': %+v", opts)
	}
}
