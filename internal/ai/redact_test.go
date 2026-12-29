package ai

import (
	"strings"
	"testing"
)

func TestRedactAllCategories(t *testing.T) {
	fakeOpenAI := strings.Join([]string{"sk", "proj", "ABCDEFGHIJKLMNOPQRSTUVWXYZ123456"}, "-")
	fakeAnthropic := strings.Join([]string{"sk", "ant", "api03", "abcdefghijklmnopqrstuvwxyz1234567890"}, "-")
	fakeGoogle := strings.Join([]string{"AIza", "SyFakeTestFixtureKey000000000000000"}, "")
	fakeOpenRouter := strings.Join([]string{"sk", "or", "v1", "1234567890abcdef1234567890abcdef123456"}, "-")
	fakeGitHub := strings.Join([]string{"ghp", "abcdefghijklmnopqrstuvwxyz0123456789"}, "_")
	fakeAWS := strings.Join([]string{"AKIA", "IOSFODNN7EXAMPLE"}, "")

	tests := []struct {
		name     string
		input    string
		wantSub  string
		wantGone []string
		wantCat  RedactionCategory
	}{
		{
			name:     "OpenAI API key",
			input:    "upstream error with key " + fakeOpenAI,
			wantSub:  "[REDACTED:API_KEY]",
			wantGone: []string{fakeOpenAI},
			wantCat:  CategoryAPIKey,
		},
		{
			name:     "Anthropic API key",
			input:    "failed auth " + fakeAnthropic,
			wantSub:  "[REDACTED:API_KEY]",
			wantGone: []string{fakeAnthropic},
			wantCat:  CategoryAPIKey,
		},
		{
			name:     "Google API key",
			input:    "key=" + fakeGoogle,
			wantSub:  "[REDACTED:API_KEY]",
			wantGone: []string{fakeGoogle},
			wantCat:  CategoryAPIKey,
		},
		{
			name:     "OpenRouter API key",
			input:    "token " + fakeOpenRouter,
			wantSub:  "[REDACTED:API_KEY]",
			wantGone: []string{fakeOpenRouter},
			wantCat:  CategoryAPIKey,
		},
		{
			name:     "GitHub and AWS keys",
			input:    fakeGitHub + " and " + fakeAWS,
			wantSub:  "[REDACTED:API_KEY]",
			wantGone: []string{fakeGitHub, fakeAWS},
			wantCat:  CategoryAPIKey,
		},
		{
			name:     "generic api_key JSON field",
			input:    `{"service":"payment","api_key":"live_secret_value_98765","msg":"charge failed"}`,
			wantSub:  `"api_key":"[REDACTED:API_KEY]"`,
			wantGone: []string{"live_secret_value_98765"},
			wantCat:  CategoryAPIKey,
		},
		{
			name:     "X-API-Key header",
			input:    "X-API-Key: supersecretkey12345",
			wantSub:  "X-API-Key: [REDACTED:API_KEY]",
			wantGone: []string{"supersecretkey12345"},
			wantCat:  CategoryAPIKey,
		},
		{
			name:     "JWT",
			input:    "token=eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
			wantSub:  "[REDACTED:JWT]",
			wantGone: []string{"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9", "dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"},
			wantCat:  CategoryJWT,
		},
		{
			name:     "Authorization Bearer header",
			input:    "Authorization: Bearer abcdef1234567890XYZ==",
			wantSub:  "Authorization: Bearer [REDACTED:AUTH]",
			wantGone: []string{"abcdef1234567890XYZ=="},
			wantCat:  CategoryAuthHeader,
		},
		{
			name:     "Authorization Basic header in JSON",
			input:    `{"headers":{"Authorization":"Basic dXNlcjpwYXNzMTIz"}}`,
			wantSub:  `Basic [REDACTED:AUTH]`,
			wantGone: []string{"dXNlcjpwYXNzMTIz"},
			wantCat:  CategoryAuthHeader,
		},
		{
			name:     "password in logfmt",
			input:    "svc=postgres msg=\"connect failed\" db_password=MySuperSecret!42 host=db",
			wantSub:  "db_password=[REDACTED:PASSWORD]",
			wantGone: []string{"MySuperSecret!42"},
			wantCat:  CategoryPassword,
		},
		{
			name:     "password in JSON",
			input:    `{"level":"error","password":"hunter2_secret","msg":"login failed"}`,
			wantSub:  `"password":"[REDACTED:PASSWORD]"`,
			wantGone: []string{"hunter2_secret"},
			wantCat:  CategoryPassword,
		},
		{
			name:     "password in connection URL",
			input:    "dialing postgres://appuser:s3cr3tP@ss@db.internal:5432/orders",
			wantSub:  "postgres://appuser:[REDACTED:PASSWORD]@db.internal:5432/orders",
			wantGone: []string{"s3cr3tP@ss"},
			wantCat:  CategoryPassword,
		},
		{
			name:     "email address",
			input:    `{"service":"auth","msg":"login failed for alice.smith+ops@example.co.uk"}`,
			wantSub:  "[REDACTED:EMAIL]",
			wantGone: []string{"alice.smith+ops@example.co.uk"},
			wantCat:  CategoryEmail,
		},
		{
			name:     "IPv4 address",
			input:    "upstream 10.24.18.92:5432 timed out from client 192.168.1.44",
			wantSub:  "upstream [REDACTED:IP]:5432 timed out from client [REDACTED:IP]",
			wantGone: []string{"10.24.18.92", "192.168.1.44"},
			wantCat:  CategoryIP,
		},
		{
			name:     "IPv6 full and compressed addresses",
			input:    "peer 2001:db8::1 forwarded to [2001:0db8:85a3:0000:0000:8a2e:0370:7334]:443 and ::1",
			wantSub:  "peer [REDACTED:IP] forwarded to [[REDACTED:IP]]:443 and [REDACTED:IP]",
			wantGone: []string{"2001:db8::1", "2001:0db8:85a3:0000:0000:8a2e:0370:7334", "::1"},
			wantCat:  CategoryIP,
		},
		{
			name:     "IPv4-mapped IPv6 address",
			input:    "remote=::ffff:192.0.2.128 status=502",
			wantSub:  "remote=[REDACTED:IP] status=502",
			wantGone: []string{"::ffff:192.0.2.128", "192.0.2.128"},
			wantCat:  CategoryIP,
		},
		{
			name:     "PEM private key",
			input:    "key:\n-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA1234567890\n-----END RSA PRIVATE KEY-----\nend",
			wantSub:  "[REDACTED:PRIVATE_KEY]",
			wantGone: []string{"MIIEowIBAAKCAQEA1234567890"},
			wantCat:  CategoryPrivateKey,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, report := RedactWithReport(tc.input)
			if !strings.Contains(got, tc.wantSub) {
				t.Errorf("Redact(%q) = %q, want substring %q", tc.input, got, tc.wantSub)
			}
			for _, secret := range tc.wantGone {
				if strings.Contains(got, secret) {
					t.Errorf("Redact leaked secret %q in output %q", secret, got)
				}
			}
			if report.Total == 0 || report.ByCategory[tc.wantCat] == 0 {
				t.Errorf("expected category %q count > 0, got report %+v", tc.wantCat, report)
			}
			if Redact(tc.input) != got {
				t.Errorf("Redact() and RedactWithReport() diverged")
			}
		})
	}
}

func TestRedactPreservesCleanLogFields(t *testing.T) {
	cleanLines := []string{
		`{"time":"2026-12-29T10:00:07.290Z","service":"api-gateway","level":"ERROR","trace_id":"76f3cc95746c1855ec16566f5ebff4b0","span_id":"8fc8311e838bafd1","parent_span_id":"f8fc37e351e086f7","duration_ms":669,"status":503,"msg":"POST /v1/checkout failed: charge gateway timeout"}`,
		`2026-12-29 10:00:07.290+00:00 postgres WARN trace_id=0e5d1a2b3c4d5e6f duration=613ms msg="slow seq scan on order_items (missing index)"`,
		`release=v1.2.3.4 build=go1.27.5 tokens_used=4096 duration=42µs api_key=$OPENAI_API_KEY`,
		`service=payment-service.v2 elapsed=1.25s span=1234567890abcdef oid=1.2.3.4.5 invalid_ip=999.1.2.3`,
		`klog I1229 10:00:07.290000 1 leaderelection.go:258] successfully renewed lease`,
		`trace #76f3cc95 completed in 803ms with 3 errors across api-gateway, auth, orders, postgres, payment`,
	}

	for _, line := range cleanLines {
		got, report := RedactWithReport(line)
		if got != line {
			t.Errorf("clean log line was unexpectedly modified:\n got: %s\nwant: %s\nreport: %+v", got, line, report)
		}
		if report.Total != 0 {
			t.Errorf("clean log line reported %d redactions (%+v): %s", report.Total, report, line)
		}
	}
}

func TestRedactIdempotent(t *testing.T) {
	in := "Authorization: Bearer tok_1234567890abcdef user=ops@example.com ip=10.0.0.1"
	once := Redact(in)
	twice, report := RedactWithReport(once)
	if twice != once {
		t.Fatalf("Redact is not idempotent:\n once: %s\ntwice: %s", once, twice)
	}
	if report.Total != 0 {
		t.Fatalf("second Redact pass reported %d changes: %+v", report.Total, report)
	}
}
