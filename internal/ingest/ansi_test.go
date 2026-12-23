package ingest

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStripControl(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain ascii unchanged",
			in:   "hello world 123",
			want: "hello world 123",
		},
		{
			name: "preserves tab and newline",
			in:   "\t/app/client.go:84\n\t/app/main.go:12",
			want: "\t/app/client.go:84\n\t/app/main.go:12",
		},
		{
			name: "preserves utf8",
			in:   "café 日本語 🚀",
			want: "café 日本語 🚀",
		},
		{
			name: "CSI colors and cursor movement",
			in:   "\x1b[36mapi-1  |\x1b[0m \x1b[2J\x1b[Hhello \x1b[38;2;255;0;0mred\x1b[0m",
			want: "api-1  | hello red",
		},
		{
			name: "OSC title with BEL",
			in:   "\x1b]0;malicious-title\x07plain text",
			want: "plain text",
		},
		{
			name: "OSC 8 hyperlinks with ST",
			in:   "hyperlink \x1b]8;;https://example.com\x1b\\click here\x1b]8;;\x1b\\ done",
			want: "hyperlink click here done",
		},
		{
			name: "OSC 52 clipboard injection",
			in:   "before \x1b]52;c;cHduZWQ=\x07after",
			want: "before after",
		},
		{
			name: "DCS SOS PM APC sequences",
			in:   "a\x1bPdcs payload\x1b\\b\x1bXsos\x1b\\c\x1b^pm\x1b\\d\x1b_apc\x1b\\e",
			want: "abcde",
		},
		{
			name: "nF and two-byte ESC sequences",
			in:   "a\x1b(Bb\x1bcc\x1b7d\x1b8e",
			want: "abcde",
		},
		{
			name: "C0 controls and DEL stripped",
			in:   "a\x00b\x07c\x08d\x0be\x0cf\rg\x1fh\x7fi",
			want: "abcdefghi",
		},
		{
			name: "C1 8-bit CSI OSC and standalone controls",
			in:   "a\u009b31mred\u009b0m b\u009d0;title\u009cc\u0085d\u0080e",
			want: "ared bcde",
		},
		{
			name: "C1 OSC and CSI containing quote",
			in:   "a\u009d0;title\"payload\u009cb c\u009b\"d",
			want: "ab c",
		},
		{
			name: "unterminated CSI and OSC do not panic or cross newline",
			in:   "a\x1b[38;2;255\nb\x1b]0;unterminated\nc\x1b",
			want: "a\nb\nc",
		},
		{
			name: "does not touch literal json escapes",
			in:   `literal \u001b[31m stays in StripControl`,
			want: `literal \u001b[31m stays in StripControl`,
		},
		{
			name: "smuggled C1 sequence split by C0 control byte is stripped",
			in:   "a\xc2\x12\x82b\xc2\x00\x9b31mred\x1b[0mc",
			want: "abredc",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := StripControl(tc.in)
			if got != tc.want {
				t.Errorf("StripControl(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestStripLineControl(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "JSON-escaped CSI strips full sequence",
			in:   `{"msg":"\u001b[31mfake red error\u001b[0m"}`,
			want: `{"msg":"fake red error"}`,
		},
		{
			name: "JSON-escaped uppercase hex CSI",
			in:   `{"msg":"\u001B[1;33mwarn\u001B[0m"}`,
			want: `{"msg":"warn"}`,
		},
		{
			name: "JSON-escaped OSC 52 with BEL escape",
			in:   `{"msg":"\u001b[31mfake red error\u001b[0m and \u001b]52;c;cHduZWQ=\u0007osc52"}`,
			want: `{"msg":"fake red error and osc52"}`,
		},
		{
			name: "JSON-escaped OSC 8 hyperlink with escaped ST",
			in:   `{"msg":"\u001b]8;;https://example.com\u001b\\click here\u001b]8;;\u001b\\"}`,
			want: `{"msg":"click here"}`,
		},
		{
			name: "JSON-escaped OSC with unicode-escaped ST u005c",
			in:   `{"msg":"\u001b]8;;https://example.com\u001b\u005cclick here\u001b]8;;\u001b\u005C"}`,
			want: `{"msg":"click here"}`,
		},
		{
			name: "JSON-escaped OSC containing u001b followed by escaped quote stays valid JSON",
			in:   `{"msg":"\u001b]0;title\u001b\"rest"}`,
			want: `{"msg":"\"rest"}`,
		},
		{
			name: "JSON-escaped OSC containing u001b followed by newline escape stays valid JSON",
			in:   `{"msg":"\u001b]0;title\u001b\nrest"}`,
			want: `{"msg":"\nrest"}`,
		},
		{
			name: "JSON-escaped OSC with ST followed by escaped quote",
			in:   `{"msg":"\u001b]0;title\u001b\\\"rest"}`,
			want: `{"msg":"\"rest"}`,
		},
		{
			name: "standalone JSON-escaped ESC with u005c ST",
			in:   `{"msg":"a\u001b\u005cb"}`,
			want: `{"msg":"ab"}`,
		},
		{
			name: "raw UTF-8 C1 OSC and CSI inside JSON string stay valid JSON",
			in:   "{\"a\":\"\u009d\",\"b\":\"\u009b31\",\"c\":\"\u009d0;title\u009cok\"}",
			want: `{"a":"","b":"","c":"ok"}`,
		},
		{
			name: "plain-text raw C1 OSC containing quote strips full sequence",
			in:   "a\u009d0;title\"payload\u009cb",
			want: "ab",
		},
		{
			name: "plain-text raw C1 CSI containing quote strips full sequence",
			in:   "a\u009b\"b",
			want: "a",
		},
		{
			name: "plain-text quoted line with raw C1 OSC containing quote strips full sequence",
			in:   "\"hello \u009d0;title\"payload\u009cb\"",
			want: "\"hello b\"",
		},
		{
			name: "plain-text colon-quoted line with raw C1 OSC containing quote strips full sequence",
			in:   "err: \"hello \u009d0;title\"payload\u009cb\"",
			want: "err: \"hello b\"",
		},
		{
			name: "prefixed JSON line with raw C1 OSC inside JSON string stays valid JSON",
			in:   "api-1 | {\"msg\":\"\u009d\"}",
			want: `api-1 | {"msg":""}`,
		},
		{
			name: "JSON-escaped C1 CSI and OSC sequences",
			in:   `{"msg":"\u009b31mred\u009b0m \u009d0;title\u009cok"}`,
			want: `{"msg":"red ok"}`,
		},
		{
			name: "JSON-escaped control code points C0 DEL C1 stripped",
			in:   `{"msg":"a\u0000b\u0007c\u0008d\u000de\u001ff\u007fg\u0080h\u0085i"}`,
			want: `{"msg":"abcdefghi"}`,
		},
		{
			name: "printable u00XX escapes untouched",
			in:   `{"msg":"\u0020\u0022quoted\u0022 \u0026 \u003cdiv\u003e \u0041 \u007e \u00a0 \u00e9"}`,
			want: `{"msg":"\u0020\u0022quoted\u0022 \u0026 \u003cdiv\u003e \u0041 \u007e \u00a0 \u00e9"}`,
		},
		{
			name: "escaped backslash before u001b preserved",
			in:   `{"msg":"literal \\u001b[31m ok"}`,
			want: `{"msg":"literal \\u001b[31m ok"}`,
		},
		{
			name: "triple backslash before u001b still strips escape",
			in:   `{"msg":"slash \\\u001b[31mred"}`,
			want: `{"msg":"slash \\red"}`,
		},
		{
			name: "unterminated JSON-escaped OSC preserves closing quote",
			in:   `{"msg":"\u001b]0;unterminated"}`,
			want: `{"msg":""}`,
		},
		{
			name: "unterminated JSON-escaped CSI preserves closing quote",
			in:   `{"msg":"\u001b[31"}`,
			want: `{"msg":""}`,
		},
		{
			name: "lone JSON-escaped ESC before quote or escape preserves valid JSON",
			in:   `{"a":"\u001b","b":"\u001b\"","c":"\u001b\n"}`,
			want: `{"a":"","b":"\"","c":"\n"}`,
		},
		{
			name: "mixed raw and JSON-escaped sequences",
			in:   "\x1b[36mapi-1 |\x1b[0m " + `{"msg":"\u001b[32mok\u001b[0m \u003c1\u003e"}`,
			want: `api-1 | {"msg":"ok \u003c1\u003e"}`,
		},
		{
			name: "smuggled JSON escape split by C0 byte is stripped",
			in:   "{\"msg\":\"\\\x00u001b[31mred\"}",
			want: `{"msg":"red"}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := StripLineControl(tc.in)
			if got != tc.want {
				t.Errorf("StripLineControl(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
			// Any input starting with '{' must remain valid JSON after stripping.
			if strings.HasPrefix(tc.in, "{") {
				var obj map[string]any
				if err := json.Unmarshal([]byte(got), &obj); err != nil {
					t.Errorf("StripLineControl broke valid JSON: %v (output=%q)", err, got)
				}
			}
		})
	}
}

func assertNoRawControls(t *testing.T, s string) {
	t.Helper()
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 0x20 && c != '\t' && c != '\n') || c == 0x7F {
			t.Fatalf("raw control byte 0x%02x remained at index %d in %q", c, i, s)
		}
		if c == 0xC2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9F {
			t.Fatalf("raw C1 control 0xC2 0x%02x remained at index %d in %q", s[i+1], i, s)
		}
	}
}

func FuzzStripControl(f *testing.F) {
	seeds := []string{
		"",
		"plain log line",
		"\x1b[31mred\x1b[0m",
		"\x1b]0;title\x07text",
		"\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\",
		"\x1bPpayload\x1b\\",
		"\x1b[",
		"\x1b]",
		"\x1b",
		"\u009b31m\u009d0;x\u009c\x00\x07\x08\r\x7f\t\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		got := StripControl(s)
		assertNoRawControls(t, got)
		if StripControl(got) != got {
			t.Fatalf("StripControl not idempotent: first=%q second=%q", got, StripControl(got))
		}
	})
}

func FuzzStripLineControl(f *testing.F) {
	seeds := []string{
		"",
		`{"msg":"\u001b[31mred\u001b[0m and \u001b]52;c;abc=\u0007ok"}`,
		`{"msg":"\u0022keep\u0022 \u003c\u003e \\u001b[31m"}`,
		`{"msg":"\u001b]0;unterminated"}`,
		"\x1b[36mraw\x1b[0m \\u0000 \\u007f \\u009b31m",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		got := StripLineControl(s)
		assertNoRawControls(t, got)
		if StripLineControl(got) != got {
			t.Fatalf("StripLineControl not idempotent: first=%q second=%q", got, StripLineControl(got))
		}

		// Valid JSON containing arbitrary untrusted text must remain valid JSON.
		encoded, err := json.Marshal(map[string]string{"msg": s})
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		cleaned := StripLineControl(string(encoded))
		assertNoRawControls(t, cleaned)
		var decoded map[string]string
		if err := json.Unmarshal([]byte(cleaned), &decoded); err != nil {
			t.Fatalf("StripLineControl broke valid JSON: err=%v input=%q cleaned=%q", err, string(encoded), cleaned)
		}
	})
}
