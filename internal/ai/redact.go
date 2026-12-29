package ai

import (
	"net/netip"
	"regexp"
	"strings"
)

// RedactionCategory identifies the kind of secret or PII stripped by Redact.
type RedactionCategory string

const (
	// CategoryPrivateKey covers PEM-encoded private key blocks.
	CategoryPrivateKey RedactionCategory = "private_key"
	// CategoryAuthHeader covers Authorization / Proxy-Authorization headers and Bearer tokens.
	CategoryAuthHeader RedactionCategory = "auth_header"
	// CategoryJWT covers JSON Web Tokens (header.payload.signature).
	CategoryJWT RedactionCategory = "jwt"
	// CategoryAPIKey covers known provider API keys and generic api_key/token assignments.
	CategoryAPIKey RedactionCategory = "api_key"
	// CategoryPassword covers password/secret assignments and URL userinfo passwords.
	CategoryPassword RedactionCategory = "password"
	// CategoryEmail covers email addresses.
	CategoryEmail RedactionCategory = "email"
	// CategoryIP covers IPv4 and IPv6 addresses.
	CategoryIP RedactionCategory = "ip"
)

// RedactionReport summarizes how many sensitive items were stripped by RedactWithReport.
type RedactionReport struct {
	Total      int
	ByCategory map[RedactionCategory]int
}

func (r *RedactionReport) add(cat RedactionCategory, n int) {
	if n <= 0 {
		return
	}
	if r.ByCategory == nil {
		r.ByCategory = make(map[RedactionCategory]int)
	}
	r.ByCategory[cat] += n
	r.Total += n
}

const (
	placeholderPrivateKey = "[REDACTED:PRIVATE_KEY]"
	placeholderAuth       = "[REDACTED:AUTH]"
	placeholderJWT        = "[REDACTED:JWT]"
	placeholderAPIKey     = "[REDACTED:API_KEY]"
	placeholderPassword   = "[REDACTED:PASSWORD]"
	placeholderEmail      = "[REDACTED:EMAIL]"
	placeholderIP         = "[REDACTED:IP]"
)

var (
	// PEM private key blocks.
	rePrivateKey = regexp.MustCompile(`(?s)-----BEGIN[A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?-----END[A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)

	// Authorization / Proxy-Authorization headers (plain text, logfmt, or JSON).
	// Captures prefix (header + scheme) in group 1 and credential value in group 2.
	reAuthHeader = regexp.MustCompile(`(?i)(\b(?:proxy-)?authorization\s*["']?\s*[:=]\s*["']?\s*(?:bearer|basic|token|apikey|digest|aws4-hmac-sha256)\s+)([^\s"',;}\]]+)`)

	// Standalone "Bearer <token>" outside an explicit Authorization header.
	reBearerToken = regexp.MustCompile(`(?i)(\bbearer\s+)([A-Za-z0-9._~+/-]{12,}=*)`)

	// Explicit API-key HTTP headers (X-API-Key, X-Auth-Token, Api-Key).
	reAPIKeyHeader = regexp.MustCompile(`(?i)(\b(?:x-api-key|x-auth-token|x-access-token)\s*["']?\s*[:=]\s*["']?)([^\s"',;}\]]{6,})`)

	// JSON Web Tokens (three base64url segments beginning with eyJ).
	reJWT = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{6,}\b`)

	// Well-known provider API key and token formats.
	reKnownAPIKey = regexp.MustCompile(strings.Join([]string{
		`\bsk-ant-[A-Za-z0-9_-]{20,}\b`,
		`\bsk-or-v1-[A-Za-z0-9]{20,}\b`,
		`\bsk-(?:proj-|svcacct-|live-|test-)?[A-Za-z0-9_-]{20,}\b`,
		`\bAIza[0-9A-Za-z_-]{35}\b`,
		`\bGOCSPX-[A-Za-z0-9_-]{20,}\b`,
		`\b(?:AKIA|ASIA|ABIA|ACCA)[0-9A-Z]{16}\b`,
		`\b(?:gh[pousr]_[A-Za-z0-9]{30,255}|github_pat_[A-Za-z0-9_]{22,255})\b`,
		`\bgl(?:pat|dt|ptt|rt)-[A-Za-z0-9_-]{20,}\b`,
		`\bxox[abposr]-[A-Za-z0-9-]{10,}\b`,
		`\b(?:sk|pk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b`,
		`\bSG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}\b`,
		`\bhf_[A-Za-z0-9]{30,}\b`,
		`\bnpm_[A-Za-z0-9]{36}\b`,
		`\bgsk_[A-Za-z0-9]{32,}\b`,
		`\bxai-[A-Za-z0-9]{32,}\b`,
	}, "|"))

	// URL userinfo passwords: scheme://user:password@host (greedy to the last @
	// before host/path so unencoded '@' characters in passwords are captured).
	reURLPassword = regexp.MustCompile(`\b([a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@"'<>]+:)([^\s/?#"'<>` + "`" + `]+)(@)`)

	// Generic password assignments in JSON, logfmt, query strings, or headers.
	// Group 1: key + delimiter + optional quote; Group 2: quoted value; Group 3: single-quoted value; Group 4: bare value.
	rePasswordKV = regexp.MustCompile(`(?i)(\b[A-Za-z0-9_.-]*(?:passw(?:or)?d|passphrase|db_pass|pgpassword|mysql_pwd|pwd)\b["']?\s*[:=]\s*)(?:"([^"\\\r\n]+)"|'([^'\\\r\n]+)'|([^\s"',;&}\]]+))`)

	// Generic API key / secret / token assignments in JSON, logfmt, or query strings.
	// Deliberately excludes plural "tokens" (e.g. token counts) and trace/span/request IDs.
	reGenericKeyKV = regexp.MustCompile(`(?i)(\b[A-Za-z0-9_.-]*(?:api[_.-]?key|access[_.-]?key|secret[_.-]?key|client[_.-]?secret|app[_.-]?secret|signing[_.-]?secret|private[_.-]?key|access[_.-]?token|refresh[_.-]?token|auth[_.-]?token|session[_.-]?token|id[_.-]?token|secret)\b["']?\s*[:=]\s*)(?:"([^"\\\r\n]{6,})"|'([^'\\\r\n]{6,})'|([^\s"',;&}\]]{6,}))`)

	// Email addresses.
	reEmail = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)

	// Candidate IPv4 addresses (validated with netip.ParseAddr and boundary checks).
	reIPv4Candidate = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)

	// Candidate IPv6 addresses (validated with netip.ParseAddr).
	// Matches full, compressed (::), and IPv4-mapped IPv6 literals.
	reIPv6Candidate = regexp.MustCompile(`(?:[0-9A-Fa-f]{0,4}:){2,7}[0-9A-Fa-f]{0,4}(?:\.\d{1,3}){0,3}(?:%[A-Za-z0-9._-]+)?`)
)

// Redact strips sensitive credentials and PII (private keys, Authorization
// headers, JWTs, API keys, passwords, emails, and IPv4/IPv6 addresses) from
// text while preserving clean log fields such as timestamps, trace/span IDs,
// durations, service names, and semver strings.
//
// Exported for direct use by cloud requests and future `--redact` dry-run output.
func Redact(text string) string {
	out, _ := RedactWithReport(text)
	return out
}

// RedactWithReport behaves like Redact and also returns counts per redacted
// category for diagnostics and `--redact` dry-run output.
func RedactWithReport(text string) (string, RedactionReport) {
	var report RedactionReport
	if text == "" {
		return "", report
	}

	s := text

	// 1. PEM private keys.
	if strings.Contains(s, "PRIVATE KEY") {
		s = replaceAllCount(s, rePrivateKey, placeholderPrivateKey, CategoryPrivateKey, &report)
	}

	// 2. Authorization headers and Bearer tokens.
	lower := strings.ToLower(s)
	if strings.Contains(lower, "authorization") {
		s = replaceGroupValue(s, reAuthHeader, 1, 2, placeholderAuth, CategoryAuthHeader, &report)
		lower = strings.ToLower(s)
	}
	if strings.Contains(lower, "bearer") {
		s = replaceGroupValue(s, reBearerToken, 1, 2, placeholderAuth, CategoryAuthHeader, &report)
		lower = strings.ToLower(s)
	}

	// 3. Explicit API-key headers.
	if strings.Contains(lower, "x-api-key") || strings.Contains(lower, "x-auth-token") || strings.Contains(lower, "x-access-token") {
		s = replaceGroupValue(s, reAPIKeyHeader, 1, 2, placeholderAPIKey, CategoryAPIKey, &report)
		lower = strings.ToLower(s)
	}

	// 4. JWTs.
	if strings.Contains(s, "eyJ") {
		s = replaceAllCount(s, reJWT, placeholderJWT, CategoryJWT, &report)
		lower = strings.ToLower(s)
	}

	// 5. Known API key formats.
	if hasKnownAPIKeyNeedle(s) {
		s = replaceAllCount(s, reKnownAPIKey, placeholderAPIKey, CategoryAPIKey, &report)
		lower = strings.ToLower(s)
	}

	// 6. URL userinfo passwords (before email redaction so user:pass@host is classified as password).
	if strings.Contains(s, "://") {
		s = replaceURLPasswords(s, &report)
		lower = strings.ToLower(s)
	}

	// 7. Key-value / JSON passwords and generic API key/secret/token assignments.
	if hasPasswordNeedle(lower) {
		s = replaceKVSecrets(s, rePasswordKV, placeholderPassword, CategoryPassword, &report)
		lower = strings.ToLower(s)
	}
	if hasGenericKeyNeedle(lower) {
		s = replaceKVSecrets(s, reGenericKeyKV, placeholderAPIKey, CategoryAPIKey, &report)
	}

	// 8. Email addresses.
	if strings.Contains(s, "@") {
		s = replaceEmails(s, &report)
	}

	// 9. IPv6 before IPv4 so IPv4-mapped IPv6 literals (::ffff:192.0.2.128)
	// are replaced as a single [REDACTED:IP].
	if strings.Contains(s, ":") {
		s = replaceIPv6(s, &report)
	}
	if strings.Contains(s, ".") {
		s = replaceIPv4(s, &report)
	}

	return s, report
}

func replaceAllCount(s string, re *regexp.Regexp, placeholder string, cat RedactionCategory, report *RedactionReport) string {
	count := 0
	out := re.ReplaceAllStringFunc(s, func(match string) string {
		if isAlreadyRedacted(match) {
			return match
		}
		count++
		return placeholder
	})
	report.add(cat, count)
	return out
}

func replaceGroupValue(s string, re *regexp.Regexp, prefixGroup, valGroup int, placeholder string, cat RedactionCategory, report *RedactionReport) string {
	locs := re.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	count := 0
	for _, loc := range locs {
		pStart, pEnd := loc[prefixGroup*2], loc[prefixGroup*2+1]
		vStart, vEnd := loc[valGroup*2], loc[valGroup*2+1]
		if vStart < 0 || vEnd < 0 {
			continue
		}
		val := s[vStart:vEnd]
		if isAlreadyRedacted(val) || isBenignPlaceholderValue(val) {
			continue
		}
		b.WriteString(s[last:pStart])
		b.WriteString(s[pStart:pEnd])
		b.WriteString(placeholder)
		last = vEnd
		count++
	}
	if count == 0 {
		return s
	}
	b.WriteString(s[last:])
	report.add(cat, count)
	return b.String()
}

func replaceURLPasswords(s string, report *RedactionReport) string {
	locs := reURLPassword.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	count := 0
	for _, loc := range locs {
		vStart, vEnd := loc[4], loc[5]
		val := s[vStart:vEnd]
		if isAlreadyRedacted(val) || isEnvTemplateValue(val) {
			continue
		}
		b.WriteString(s[last:vStart])
		b.WriteString(placeholderPassword)
		last = vEnd
		count++
	}
	if count == 0 {
		return s
	}
	b.WriteString(s[last:])
	report.add(CategoryPassword, count)
	return b.String()
}

func replaceKVSecrets(s string, re *regexp.Regexp, placeholder string, cat RedactionCategory, report *RedactionReport) string {
	locs := re.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	count := 0
	for _, loc := range locs {
		// Groups 2, 3, 4 correspond to double-quoted, single-quoted, and bare values.
		vStart, vEnd := -1, -1
		for g := 2; g <= 4; g++ {
			if loc[g*2] >= 0 {
				vStart, vEnd = loc[g*2], loc[g*2+1]
				break
			}
		}
		if vStart < 0 {
			continue
		}
		val := s[vStart:vEnd]
		if isAlreadyRedacted(val) || isBenignPlaceholderValue(val) || isEnvTemplateValue(val) {
			continue
		}
		// Skip pure numbers (e.g. token_count=42 or secret_version=3).
		if isAllDigits(val) {
			continue
		}
		b.WriteString(s[last:vStart])
		b.WriteString(placeholder)
		last = vEnd
		count++
	}
	if count == 0 {
		return s
	}
	b.WriteString(s[last:])
	report.add(cat, count)
	return b.String()
}

func replaceEmails(s string, report *RedactionReport) string {
	locs := reEmail.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	count := 0
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		match := s[start:end]
		if isAlreadyRedacted(match) {
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(placeholderEmail)
		last = end
		count++
	}
	if count == 0 {
		return s
	}
	b.WriteString(s[last:])
	report.add(CategoryEmail, count)
	return b.String()
}

func replaceIPv4(s string, report *RedactionReport) string {
	locs := reIPv4Candidate.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	count := 0
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		// Reject version strings (v1.2.3.4), longer dotted numbers (1.2.3.4.5),
		// and embedded alphanumeric identifiers.
		if start > 0 && isIPv4InvalidNeighborBefore(s[start-1]) {
			continue
		}
		if end < len(s) && isIPv4InvalidNeighborAfter(s[end]) {
			continue
		}
		addr, err := netip.ParseAddr(s[start:end])
		if err != nil || !addr.Is4() {
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(placeholderIP)
		last = end
		count++
	}
	if count == 0 {
		return s
	}
	b.WriteString(s[last:])
	report.add(CategoryIP, count)
	return b.String()
}

func replaceIPv6(s string, report *RedactionReport) string {
	locs := reIPv6Candidate.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	count := 0
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		cand := s[start:end]
		// Avoid partial matches embedded in hex/word tokens (such as trace IDs
		// or timestamps adjacent to letters/digits) and require real IPv6 syntax.
		if start > 0 && isIPv6WordChar(s[start-1]) {
			continue
		}
		if end < len(s) && isIPv6WordChar(s[end]) {
			continue
		}
		// Reject bare "::" without hex digits or standalone colons inside prose/symbols.
		if cand == "::" {
			continue
		}
		// Strip optional zone ID for netip.ParseAddr validation, though netip handles %zone too.
		addr, err := netip.ParseAddr(cand)
		if err != nil || !addr.Is6() {
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(placeholderIP)
		last = end
		count++
	}
	if count == 0 {
		return s
	}
	b.WriteString(s[last:])
	report.add(CategoryIP, count)
	return b.String()
}

func isAlreadyRedacted(s string) bool {
	return strings.HasPrefix(s, "[REDACTED:")
}

var knownAPIKeyNeedles = []string{
	"sk-", "AIza", "GOCSPX-", "AKIA", "ASIA", "ABIA", "ACCA",
	"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_",
	"glpat-", "gldt-", "glptt-", "glrt-", "xox",
	"_live_", "_test_", "SG.", "hf_", "npm_", "gsk_", "xai-",
}

func hasKnownAPIKeyNeedle(s string) bool {
	for _, needle := range knownAPIKeyNeedles {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

func hasPasswordNeedle(lower string) bool {
	return strings.Contains(lower, "pass") || strings.Contains(lower, "pwd")
}

func hasGenericKeyNeedle(lower string) bool {
	return strings.Contains(lower, "key") || strings.Contains(lower, "secret") || strings.Contains(lower, "token")
}

func isEnvTemplateValue(s string) bool {
	_, err := ParseAPIKeyEnvTemplate(s)
	return strings.HasPrefix(strings.TrimSpace(s), "$") && err == nil
}

func isBenignPlaceholderValue(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "true", "false", "null", "nil", "none", "redacted", "***", "****":
		return true
	default:
		return false
	}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isIPv4InvalidNeighborBefore(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '.' || c == '_'
}

func isIPv4InvalidNeighborAfter(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '.' || c == '_'
}

func isIPv6WordChar(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '-'
}
