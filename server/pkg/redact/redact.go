// Package redact provides functions for detecting and masking secrets
// in agent output before it reaches the database or WebSocket broadcast.
package redact

import (
	"encoding/base64"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// secretPattern pairs a compiled regex with its replacement text.
//
// A pattern with a rule is precise enough to report to people (Find), not just
// to mask in agent output. Its secret is the subexpression named "secret", or
// the whole match when there is none, and placeholder (replacement when empty)
// replaces that span. literals (case-sensitive) and foldLiteral (ASCII
// case-insensitive) skip the regex when no required substring is present.
// proseRe, when set, replaces re in Prose, and Comment skips the pattern.
type secretPattern struct {
	re          *regexp.Regexp
	proseRe     *regexp.Regexp
	replacement string
	rule        string
	placeholder string
	literals    []string
	foldLiteral string
}

// Patterns are checked in order; first match wins per position.
var patterns = []secretPattern{
	// AWS access key IDs (always start with AKIA)
	{
		re:          regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		replacement: "[REDACTED AWS KEY]",
		rule:        RuleAWSAccessKey,
		literals:    []string{"AKIA"},
	},

	// AWS secret access keys (40+ char base64-ish, preceded by a common separator).
	// Quotes, JSON-escaped or not, may sit on either side of the separator.
	{
		re:          regexp.MustCompile(`(?i)((?:aws_secret_access_key|secret_?access_?key)(?:\\*["'])?[ \t\n\r\f]*[=:][ \t\n\r\f]*(?:\\*["'])?)(?P<secret>[A-Za-z0-9/+=]{40,})`),
		replacement: "${1}[REDACTED AWS SECRET]",
		placeholder: "[REDACTED AWS SECRET]",
		rule:        RuleAWSSecretKey,
		foldLiteral: "access",
	},

	// PEM private keys (multi-line)
	{
		re:          regexp.MustCompile(`(?s)-----BEGIN[A-Z\s]*PRIVATE KEY-----.*?-----END[A-Z\s]*PRIVATE KEY-----`),
		replacement: "[REDACTED PRIVATE KEY]",
		rule:        RulePrivateKey,
		literals:    []string{"PRIVATE KEY-----"},
	},

	// GitHub tokens (classic PAT, OAuth, user-to-server, server-to-server, refresh)
	{
		re:          regexp.MustCompile(`\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9_]{36,255}\b`),
		replacement: "[REDACTED GITHUB TOKEN]",
		rule:        RuleGitHubToken,
		literals:    []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_"},
	},

	// GitHub fine-grained personal access tokens use the github_pat_ prefix,
	// which the classic ghp_/gho_/... pattern above does not cover. Without
	// this line a fine-grained PAT emitted in agent output leaks unredacted
	// to the database and WebSocket broadcast.
	{
		re:          regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,255}\b`),
		replacement: "[REDACTED GITHUB TOKEN]",
		rule:        RuleGitHubToken,
		literals:    []string{"github_pat_"},
	},

	// Anthropic API keys. They also match the sk- rule below, which masks
	// them the same way; this line only tells the two apart for Find.
	{
		re:          regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`),
		replacement: "[REDACTED API KEY]",
		rule:        RuleAnthropicKey,
		literals:    []string{"sk-ant-"},
	},

	// OpenAI / Anthropic API keys
	{
		re:          regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`),
		replacement: "[REDACTED API KEY]",
		rule:        RuleOpenAIKey,
		literals:    []string{"sk-"},
	},

	// Slack bot/user/legacy tokens. The char class includes 'e' so the
	// newer xoxe- config/refresh tokens are covered alongside xoxb/p/o/r/a/s.
	{
		re:          regexp.MustCompile(`\bxox[bporase]-[A-Za-z0-9\-]{10,}\b`),
		replacement: "[REDACTED SLACK TOKEN]",
		rule:        RuleSlackToken,
		literals:    []string{"xox"},
	},

	// Slack app-level tokens use the xapp- prefix, which the xox*- rule above
	// does not match. Without this an app-level token echoed in agent output
	// leaks unredacted to the DB / WebSocket broadcast.
	{
		re:          regexp.MustCompile(`\bxapp-[A-Za-z0-9-]{10,}\b`),
		replacement: "[REDACTED SLACK TOKEN]",
		rule:        RuleSlackToken,
		literals:    []string{"xapp-"},
	},

	// GitLab personal access tokens
	{
		re:          regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`),
		replacement: "[REDACTED GITLAB TOKEN]",
		rule:        RuleGitLabToken,
		literals:    []string{"glpat-"},
	},

	// Multica user PATs, daemon tokens, task tokens, and cloud-node PATs.
	// Preserve short JSON control escapes that act as token separators.
	{
		re:          regexp.MustCompile(`(?:\b|(\\[bfnrt]))(?P<secret>(?:mat|mul|mdt|mcn)_[0-9a-fA-F]{40})\b`),
		replacement: "${1}[REDACTED_MULTICA_TOKEN]",
		rule:        RuleMulticaToken,
		placeholder: "[REDACTED_MULTICA_TOKEN]",
		literals:    []string{"mat_", "mul_", "mdt_", "mcn_"},
	},

	// Google API keys always start with the AIza prefix and are 39 chars total
	// (AIza + 35). Capture and restore the trailing delimiter so keys ending in
	// a non-word character such as '-' are still redacted.
	{
		re:          regexp.MustCompile(`\b(?P<secret>AIza[0-9A-Za-z_-]{35})([^0-9A-Za-z_-]|$)`),
		replacement: "[REDACTED GOOGLE API KEY]$2",
		rule:        RuleGoogleAPIKey,
		placeholder: "[REDACTED GOOGLE API KEY]",
		literals:    []string{"AIza"},
	},

	// Stripe secret / restricted live keys (sk_live_ / rk_live_). The sk-
	// rule above only matches the hyphen form used by OpenAI/Anthropic; Stripe
	// uses an underscore, so live keys are not covered without this. Publishable
	// keys (pk_live_) are intentionally excluded — they are not secret.
	{
		re:          regexp.MustCompile(`\b(?:sk|rk)_live_[0-9A-Za-z]{16,}\b`),
		replacement: "[REDACTED STRIPE KEY]",
		rule:        RuleStripeKey,
		literals:    []string{"sk_live_", "rk_live_"},
	},

	// JWT tokens (three base64url segments)
	{
		re:          regexp.MustCompile(`\bey[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
		replacement: "[REDACTED JWT]",
	},

	// Generic "Bearer <token>" in output. It runs before the rules below so a
	// known token inside an opaque one does not split it. Prose wants 20
	// characters on the same line, so "a Bearer token" stays readable.
	{
		re:          regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9\-._~+/]+=*\b`),
		proseRe:     regexp.MustCompile(`(?i)\bBearer[ \t]+[A-Za-z0-9\-._~+/]{20,}=*`),
		replacement: "Bearer [REDACTED]",
	},

	// Connection strings with embedded passwords, with or without a user name
	// (rediss://:password@host). A password may contain "/", but not "?" or "#"
	// after it: postgres://localhost:5432/app?email=a@example.com has none.
	{
		re:          regexp.MustCompile(`(?i)(?:postgres(?:ql)?|mysql|mariadb|mongodb(?:\+srv)?|rediss?|amqps?)://[^:/\s]*:(?P<secret>[^@/\s]+(?:/[^@?#\s]*)?|/[^@?#\s]*)@`),
		replacement: "[REDACTED CONNECTION STRING]@",
		rule:        RuleConnectionPassword,
		placeholder: "[REDACTED PASSWORD]",
		literals:    []string{"://"},
	},

	// npm access tokens: `npm_` followed by exactly 36 letters and digits.
	// npm_* environment variable names (npm_config_registry, ...) do not match
	// because the body must be exactly 36 alphanumerics with no underscore.
	// It runs after the connection-string rule so a token inside a password
	// does not split that password and leave the rest of it in the clear, and
	// like the Multica token rule it keeps a short JSON control escape that
	// acts as the separator before the token. The placeholder has no spaces so
	// a token glued inside an assigned value (PASSWORD=pre-npm_...-tail) is
	// still covered as one value by the credential-assignment rule.
	{
		re:          regexp.MustCompile(`(?:\b|(\\[bfnrt]))(?P<secret>npm_[0-9A-Za-z]{36})\b`),
		replacement: "${1}[REDACTED_NPM_TOKEN]",
		rule:        RuleNPMToken,
		placeholder: "[REDACTED_NPM_TOKEN]",
		literals:    []string{"npm_"},
	},

	// Hugging Face user access tokens: hf_ followed by 34 letters (40 for some
	// token types). Runs after the connection-string rule so a token inside a
	// database password does not split it, and keeps short JSON control escapes
	// that act as token separators, like the Multica token rule.
	{
		re:          regexp.MustCompile(`(?:\b|(\\[bfnrt]))(?P<secret>hf_(?:[A-Za-z0-9]{34}|[A-Za-z0-9]{40}))\b`),
		replacement: "${1}[REDACTED_HUGGING_FACE_TOKEN]",
		rule:        RuleHuggingFaceToken,
		placeholder: "[REDACTED_HUGGING_FACE_TOKEN]",
		literals:    []string{"hf_"},
	},

	// xAI API keys: xai- followed by exactly 80 letters, digits and
	// underscores. Its position, the kept JSON control escape and the
	// placeholder without spaces follow the npm token rule above.
	{
		re:          regexp.MustCompile(`(?:\b|(\\[bfnrt]))(?P<secret>xai-[0-9A-Za-z_]{80})\b`),
		replacement: "${1}[REDACTED_XAI_API_KEY]",
		rule:        RuleXAIKey,
		placeholder: "[REDACTED_XAI_API_KEY]",
		literals:    []string{"xai-"},
	},

	// DigitalOcean tokens: a personal access token (dop_v1_), an OAuth access
	// token (doo_v1_) or an OAuth refresh token (dor_v1_), each followed by 64
	// lowercase hex characters. Its position, the kept JSON control escape and
	// the placeholder without spaces follow the npm token rule above.
	{
		re:          regexp.MustCompile(`(?:\b|(\\[bfnrt]))(?P<secret>do[por]_v1_[0-9a-f]{64})\b`),
		replacement: "${1}[REDACTED_DIGITALOCEAN_TOKEN]",
		rule:        RuleDigitalOceanToken,
		placeholder: "[REDACTED_DIGITALOCEAN_TOKEN]",
		literals:    []string{"dop_v1_", "doo_v1_", "dor_v1_"},
	},

	// Shopify tokens: an access token (shpat_, shpca_, shppa_, shpua_), a
	// refresh token (shprt_) or a shared secret (shpss_), each followed by
	// exactly 32 hex characters. Shopify documents these values as opaque, so
	// the body shape is a detection assumption, not a guarantee. Its position,
	// the kept JSON control escape and the placeholder without spaces follow
	// the npm token rule above.
	{
		re:          regexp.MustCompile(`(?:\b|(\\[bfnrt]))(?P<secret>shp(?:at|ca|pa|ua|rt|ss)_[0-9a-fA-F]{32})\b`),
		replacement: "${1}[REDACTED_SHOPIFY_TOKEN]",
		rule:        RuleShopifyToken,
		placeholder: "[REDACTED_SHOPIFY_TOKEN]",
		literals:    []string{"shpat_", "shpca_", "shppa_", "shpua_", "shprt_", "shpss_"},
	},

	// Google OAuth 2.0 access tokens: ya29. followed by at least 20 URL-safe
	// characters (including internal dots such as ya29.c. for service
	// accounts), starting and ending with a non-dot token character so trailing
	// sentence punctuation stays untouched. Markdown-escaped underscores (\_)
	// count as a body character so Text/Prose and Find see the same token;
	// Find normalizes \_ back to _ in Match.Value for fingerprinting. Its
	// position, the kept JSON control escape and the placeholder without spaces
	// follow the npm token rule above.
	{
		re:          regexp.MustCompile(`(?:\b|(\\[bfnrt]))(?P<secret>ya29\.(?:[0-9A-Za-z_-]|\\[_-])(?:[0-9A-Za-z._-]|\\[_-]){18,}(?:[0-9A-Za-z_-]|\\[_-]))`),
		replacement: "${1}[REDACTED_GOOGLE_OAUTH_TOKEN]",
		rule:        RuleGoogleOAuthToken,
		placeholder: "[REDACTED_GOOGLE_OAUTH_TOKEN]",
		literals:    []string{"ya29."},
	},
}

// Rules Find reports. JWTs, Bearer headers and KEY=value pairs are masked in
// agent output but never reported: they match too much that is not a secret.
const (
	RuleAWSAccessKey       = "aws_access_key"
	RuleAWSSecretKey       = "aws_secret_key"
	RulePrivateKey         = "private_key"
	RuleGitHubToken        = "github_token"
	RuleAnthropicKey       = "anthropic_api_key"
	RuleOpenAIKey          = "openai_api_key"
	RuleSlackToken         = "slack_token"
	RuleGitLabToken        = "gitlab_token"
	RuleMulticaToken       = "multica_token"
	RuleGoogleAPIKey       = "google_api_key"
	RuleStripeKey          = "stripe_key"
	RuleNPMToken           = "npm_token"
	RuleConnectionPassword = "connection_string_password"
	RuleHuggingFaceToken   = "huggingface_token"
	RuleXAIKey             = "xai_api_key"
	RuleDigitalOceanToken  = "digitalocean_token"
	RuleShopifyToken       = "shopify_token"
	RuleGoogleOAuthToken   = "google_oauth_token"
)

// Match is one secret Find located. Start and End are byte offsets of the
// secret itself, which for some rules is only part of what the pattern
// matched (the password inside a connection string).
type Match struct {
	Rule        string
	Start, End  int
	Value       string
	Placeholder string
}

// Find returns the secrets in s that a reportable rule recognises, ordered by
// position and never overlapping. Where two rules claim the same text, the
// earlier pattern wins, as it does in Text.
func Find(s string) []Match {
	var out []Match
	for _, p := range patterns {
		if p.rule == "" || !p.mayMatch(s) {
			continue
		}
		group := p.re.SubexpIndex("secret")
		for _, loc := range p.re.FindAllStringSubmatchIndex(s, -1) {
			start, end := loc[0], loc[1]
			if group > 0 {
				start, end = loc[2*group], loc[2*group+1]
			}
			if start < 0 || overlaps(out, start, end) {
				continue
			}
			val := s[start:end]
			if p.rule == RuleGoogleOAuthToken {
				// Accept \_ in the pattern so Markdown-escaped tokens match on
				// the raw pass; fingerprint the unescaped form so FindBounded and
				// FindBoundedMarkdownEscaped agree.
				val = markdownEscapes.Replace(val)
			}
			if p.rule == RuleConnectionPassword && isRedactedPlaceholder(val) {
				continue
			}
			placeholder := p.placeholder
			if placeholder == "" {
				placeholder = p.replacement
			}
			out = append(out, Match{Rule: p.rule, Start: start, End: end, Value: val, Placeholder: placeholder})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// FindBounded scans at most maxBytes of s, trimming on a valid UTF-8 rune
// boundary so synchronous request paths stay bounded even on grandfathered
// oversized text. Returned byte offsets remain valid in s for Replace.
func FindBounded(s string, maxBytes int) []Match {
	if maxBytes > 0 && len(s) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return Find(s)
}

// FindBoundedMarkdownEscaped finds secrets in s as FindBounded does, and when s
// contains Markdown backslash escapes (such as ghp\_... produced by inline
// Markdown escaping), also matches the unescaped view and maps spans back to
// byte offsets in s so Replace/ReplaceFitting scrub the escaped original.
func FindBoundedMarkdownEscaped(s string, maxBytes int) []Match {
	out := FindBounded(s, maxBytes)
	if !strings.ContainsRune(s, '\\') {
		return out
	}
	scan := s
	if maxBytes > 0 && len(scan) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(scan[cut]) {
			cut--
		}
		scan = scan[:cut]
	}
	unescaped, origStart, origEnd := unescapeMarkdownInline(scan)
	if unescaped == scan {
		return out
	}
	for _, m := range Find(unescaped) {
		if m.Start < 0 || m.End <= m.Start || m.End > len(origEnd) {
			continue
		}
		start, end := origStart[m.Start], origEnd[m.End-1]
		if overlaps(out, start, end) {
			continue
		}
		m.Start = start
		m.End = end
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

func isMarkdownEscapable(b byte) bool {
	switch b {
	case '\\', '`', '*', '_', '[', ']', '<', '>', '#', '|', '~':
		return true
	}
	return false
}

// unescapeMarkdownInline removes Markdown inline backslashes and records the
// exact original byte span [origStart[i], origEnd[i]) for each byte i in the
// returned unescaped string.
func unescapeMarkdownInline(s string) (string, []int, []int) {
	var b strings.Builder
	b.Grow(len(s))
	origStart := make([]int, 0, len(s))
	origEnd := make([]int, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && isMarkdownEscapable(s[i+1]) {
			b.WriteByte(s[i+1])
			origStart = append(origStart, i)
			origEnd = append(origEnd, i+2)
			i++
			continue
		}
		b.WriteByte(s[i])
		origStart = append(origStart, i)
		origEnd = append(origEnd, i+1)
	}
	return b.String(), origStart, origEnd
}

func (p secretPattern) mayMatch(s string) bool {
	if len(p.literals) > 0 {
		for _, lit := range p.literals {
			if strings.Contains(s, lit) {
				return true
			}
		}
		return false
	}
	if p.foldLiteral != "" {
		return containsFoldASCII(s, p.foldLiteral)
	}
	return true
}

// containsFoldASCII reports whether s contains needle (lowercase ASCII)
// ignoring ASCII case, without allocating a lowercased copy of s.
func containsFoldASCII(s, needle string) bool {
	n := len(needle)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}
	first := needle[0]
	limit := len(s) - n
	for i := 0; i <= limit; i++ {
		if asciiLower(s[i]) != first {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			if asciiLower(s[i+j]) != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func asciiLower(b byte) byte {
	if 'A' <= b && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func overlaps(ms []Match, start, end int) bool {
	for _, m := range ms {
		if start < m.End && m.Start < end {
			return true
		}
	}
	return false
}

// isRedactedPlaceholder reports values that Replace or ReplaceFitting already
// wrote for a connection-string password, so rescanning a redacted comment is
// idempotent.
func isRedactedPlaceholder(v string) bool {
	if v == "" {
		return true
	}
	if strings.ContainsRune(v, '\\') {
		v, _, _ = unescapeMarkdownInline(v)
	}
	if v == "[REDACTED]" || v == "[***]" || (strings.HasPrefix(v, "[REDACTED") && strings.HasSuffix(v, "]")) {
		return true
	}
	return strings.Trim(v, "•") == ""
}

// Replace returns s with each match's secret swapped for its placeholder. The
// matches must come from Find(s) or FindBounded(s, ...).
func Replace(s string, ms []Match) string {
	var b strings.Builder
	prev := 0
	for _, m := range ms {
		b.WriteString(s[prev:m.Start])
		b.WriteString(m.Placeholder)
		prev = m.End
	}
	b.WriteString(s[prev:])
	return b.String()
}

// ReplaceFitting replaces every match in ms while keeping the result within
// max(maxRunes, runeCount(s)) without truncating unrelated text. When a short
// secret (such as a short connection-string password) would grow past the
// budget with its descriptive placeholder, it falls back to shorter
// placeholders down to same-length bullets ("••") so growth is at most zero.
func ReplaceFitting(s string, ms []Match, maxRunes int) string {
	if len(ms) == 0 {
		return s
	}
	if maxRunes <= 0 {
		return Replace(s, ms)
	}
	origRunes := utf8.RuneCountInString(s)
	budget := maxRunes
	if origRunes > budget {
		budget = origRunes
	}
	placeholders := make([]string, len(ms))
	totalRunes := origRunes
	for i, m := range ms {
		placeholders[i] = m.Placeholder
		totalRunes += utf8.RuneCountInString(m.Placeholder) - utf8.RuneCountInString(m.Value)
	}
	if totalRunes <= budget {
		return Replace(s, ms)
	}
	for _, candidate := range []string{"[REDACTED]", "[***]", ""} {
		if totalRunes <= budget {
			break
		}
		for i, m := range ms {
			if totalRunes <= budget {
				break
			}
			curRunes := utf8.RuneCountInString(placeholders[i])
			valRunes := utf8.RuneCountInString(m.Value)
			if curRunes <= valRunes {
				continue
			}
			next := candidate
			if next == "" {
				next = strings.Repeat("•", valRunes)
			}
			nextRunes := utf8.RuneCountInString(next)
			if nextRunes < curRunes {
				placeholders[i] = next
				totalRunes -= curRunes - nextRunes
			}
		}
	}
	var b strings.Builder
	prev := 0
	for i, m := range ms {
		b.WriteString(s[prev:m.Start])
		b.WriteString(placeholders[i])
		prev = m.End
	}
	b.WriteString(s[prev:])
	return b.String()
}

var maskPrefix = regexp.MustCompile(`^(?:[a-z]+[-_]){1,3}`)

// Mask is a preview of a secret that is safe to store and show: the prefix
// that names its kind (ghp_, sk-proj-) and, for long tokens, the last four
// characters. Passwords and short values are hidden completely.
func Mask(m Match) string {
	switch m.Rule {
	case RulePrivateKey:
		return "-----BEGIN PRIVATE KEY----- ••••"
	case RuleConnectionPassword, RuleAWSSecretKey:
		return "••••"
	}
	v := m.Value
	prefix := ""
	switch {
	case strings.HasPrefix(v, "AKIA") || strings.HasPrefix(v, "AIza"):
		prefix = v[:4]
	case m.Rule == RuleXAIKey:
		// The key body may hold underscores, which maskPrefix would read as
		// more prefix and show.
		prefix = "xai-"
	case m.Rule == RuleGoogleOAuthToken:
		prefix = "ya29."
	default:
		prefix = maskPrefix.FindString(v)
	}
	rest := []rune(v[len(prefix):])
	if len(rest) <= 8 {
		return prefix + "••••"
	}
	return prefix + "••••••••" + string(rest[len(rest)-4:])
}

// credentialNames are the variable names, or endings of names, whose value is
// masked whatever it looks like.
const credentialNames = `API_KEY|API_SECRET|SECRET_KEY|SECRET_ACCESS_KEY|SECRET|ACCESS_TOKEN|AUTH_TOKEN|PRIVATE_KEY|DATABASE_URL|DB_PASSWORD|DB_URL|REDIS_URL|PASSWORD|TOKEN`

// The generic rule runs last so specific rules can label credentials first.
// Keep this in sync with packages/core/security/redact-secrets.ts: transcripts
// may pass through both implementations.
//
// A value is kept only when it is exactly one of the markers Multica emits, in
// its exact case: a looser match such as `\[REDACTED[^\]]*\]` would pass
// `PASSWORD=[REDACTED hunter2]` through untouched.
//
// A marker inside a longer value may hold a space. It is still part of that
// value, so the rest of the value after it is masked too.
var (
	// Whitespace is spelled out to match isASCIIWhitespace (and JS) exactly.
	credentialAssignment = regexp.MustCompile(`(?i)\b[A-Z0-9_]*(?:` + credentialNames + `)[ \t\n\r\f]*[=:][ \t\n\r\f]*`)
	markerPrefix         = regexp.MustCompile(`^(?:` + Marker + `)`)
)

// Marker is a case-sensitive regular expression matching exactly the markers
// Text writes in place of a secret. Code that renders redacted text again uses
// it to leave those markers whole; add a new label here, not there.
const Marker = `\[REDACTED(?: (?:API KEY|AWS KEY|AWS SECRET|BASE64 SECRET|CONNECTION STRING|CREDENTIAL|DEPTH LIMIT|GITHUB TOKEN|GITLAB TOKEN|GOOGLE API KEY|JWT|PRIVATE KEY|SLACK TOKEN|STRIPE KEY|URL CREDENTIALS)|_MULTICA_TOKEN|_HUGGING_FACE_TOKEN|_NPM_TOKEN|_XAI_API_KEY|_DIGITALOCEAN_TOKEN|_SHOPIFY_TOKEN|_GOOGLE_OAUTH_TOKEN)?\]`

var exactMarker = regexp.MustCompile(`^(?:` + Marker + `)$`)

// IsMarker reports whether v is exactly one of the markers Text writes.
func IsMarker(v string) bool { return exactMarker.MatchString(v) }

// maxRedactDepth bounds the walk in redactValue. Tool inputs are decoded from
// daemon-supplied JSON, so nesting depth is attacker-influenced; without a
// bound a pathologically nested payload would recurse until the stack blows and
// take the process down. Real tool inputs nest a handful of levels at most, so
// this only ever trips on abuse.
const maxRedactDepth = 32

// depthLimitPlaceholder replaces anything below maxRedactDepth. Returning the
// raw value there would hand back an unscrubbed string, which is exactly what
// this package exists to prevent, so the fail-safe direction is to drop it.
const depthLimitPlaceholder = "[REDACTED DEPTH LIMIT]"

// InputMap returns a copy of m with every string value passed through Text,
// including strings nested inside maps and slices.
//
// The nested walk is load-bearing, not defensive tidying: providers record
// structured tool inputs, and Codex records a file edit as
// changes[]{path, diff, content}. A top-level-only pass leaves a credential
// inside a patch body — or the full contents of a deleted .env — untouched on
// its way to the database and the WebSocket broadcast.
func InputMap(m map[string]any) map[string]any {
	return redactMap(m, 0)
}

func redactMap(m map[string]any, depth int) map[string]any {
	if m == nil {
		return nil
	}
	if depth >= maxRedactDepth {
		return map[string]any{"_": depthLimitPlaceholder}
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if k == "value" {
			if value, ok := v.(string); ok {
				name, _ := m["name"].(string)
				v = maskEnvValue(name, value)
			}
		}
		out[k] = redactValue(v, depth+1)
	}
	return out
}

// redactValue scrubs a single decoded JSON value, recursing through the
// composite shapes json.Unmarshal produces plus []string, which providers use
// for argv-style inputs.
//
// Composites are copied rather than scrubbed in place: the caller still holds
// the original map and keeps using it after redaction (the daemon handler logs
// and re-reads it), so mutating through the shared reference would be a
// surprise at a distance.
func redactValue(v any, depth int) any {
	if depth >= maxRedactDepth {
		return depthLimitPlaceholder
	}
	switch t := v.(type) {
	case string:
		return Text(t)
	case map[string]any:
		return redactMap(t, depth)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = redactValue(e, depth+1)
		}
		return out
	case []string:
		out := make([]string, len(t))
		for i, e := range t {
			out[i] = Text(e)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(t))
		for k, e := range t {
			if k == "value" {
				e = maskEnvValue(t["name"], e)
			}
			out[k] = Text(e)
		}
		return out
	default:
		return v
	}
}

// ruleSet is the group of rules redactText applies. Every set masks a
// credential recognised by its own format; they differ in what they do with a
// value known only by the name or the "Bearer" in front of it.
type ruleSet int

const (
	textRules    ruleSet = iota // masks all of them: command output and errors
	proseRules                  // masks an uppercase NAME=value and long Bearer values
	commentRules                // masks none of them
)

// Text scans the input string for known secret patterns and replaces
// matches with safe placeholders.
//
// It deliberately does NOT mask the local home directory. That masking used to
// live here, but it was never a boundary: anyone who can read a transcript
// already sees repository paths, file contents, commands and diffs, so hiding
// one path segment protected nothing while making paths unusable for copy-paste
// and debugging. It was also incoherent about whose home directory it hid —
// Content/Output are redacted in the server's ingest handler, so a hosted
// deployment matched them against the *server's* home, never the machine
// running the agent. Transcript visibility is an authorization concern and is
// handled at that layer, not by string replacement here.
func Text(s string) string {
	return redactText(s, 0, textRules)
}

// Comment filters a comment an agent posts itself. The comment is stored only
// in its filtered form and often holds commands and code to run again, where
// `token := r.Header.Get("X-Token")` or `TOKEN=$(gh auth token)` is not a
// secret, so only values with a recognizable credential format are masked.
func Comment(s string) string {
	return redactText(s, 0, commentRules)
}

func redactText(s string, depth int, rules ruleSet) string {
	s = redactEscapedRuns(s, depth, rules)
	if rules == textRules {
		s = labelledPassword.ReplaceAllString(s, "${1}${2}${3}[REDACTED]")
	}
	if strings.Contains(s, escapedMarker) {
		s = escapedConnection.ReplaceAllString(s, "[REDACTED CONNECTION STRING]@")
		s = strings.ReplaceAll(s, escapedMarker, "[REDACTED CREDENTIAL]")
	}
	for _, p := range patterns {
		if p.proseRe != nil && rules == commentRules {
			continue
		}
		re := p.re
		if p.proseRe != nil && rules == proseRules {
			re = p.proseRe
		}
		s = re.ReplaceAllString(s, p.replacement)
	}
	switch rules {
	case textRules:
		s = maskAssignments(EnvPairs(s))
	case proseRules:
		s = maskProseAssignments(EnvPairs(s))
	}
	if depth >= maxBase64Depth {
		return s
	}
	return base64Run.ReplaceAllStringFunc(s, func(run string) string {
		if base64HidesSecret(run, depth, rules) {
			return base64Placeholder
		}
		return run
	})
}

// labelledPassword covers the password labels credentialAssignment does not:
// passwd, a quoted key ("password": "..."), a full-width colon, and the Chinese
// labels 密码 / 口令. A quoted value is masked up to its closing quote. A bare one
// ends at a quote, a space or a non-ASCII character, and leaves out the "," or
// "}" of the JSON around it. The rule runs first, so it never cuts into a marker
// another rule wrote. PWD is left out on purpose: shells export the working
// directory under that name.
var labelledPassword = regexp.MustCompile(
	`(?i)((?:(?:\bpasswd|密码|口令)["']?[ \t]*[:=：]|\bpassword(?:["'][ \t]*[:=：]|[ \t]*：))[ \t]*)` +
		`(?:(")(?:[^"\\\r\n]|\\.)+|(')(?:[^'\\\r\n]|\\.)+|[!#-&(-_a-~]*[!#-&(-+\--_a-|~])`,
)

// Markdown escapes "_" and "-" inside words, so agent-written text can carry
// mul\_<hex>, which no pattern matches, or a JWT with an escaped "_", which the
// JWT rule masks only up to the backslash. A run holding such escapes is
// scanned unescaped, and replaced whole when it hides a secret. A run does not
// start with "/", so it leaves the "//" of a URL for the connection-string rule.
var (
	markdownEscapes = strings.NewReplacer(`\_`, "_", `\-`, "-")
	escapedRun      = regexp.MustCompile(`(?i)(?:\bBearer[ \t]+/*)?(?:[a-z0-9._~+=-]|\\[_-])(?:[a-z0-9._~+/=-]|\\[_-])*`)
)

// escapedMarker stands in for "[REDACTED CREDENTIAL]" while the password labels
// and escapedConnection run. It has no space, so a password that only contains
// the run is still seen, and masked, as one value.
const escapedMarker = "[REDACTED_CREDENTIAL]"

// escapedConnection is the connection-string rule for text that holds an
// escapedMarker. Digits followed by a delimiter are the port of a URL without a
// password, as in "redis://cache:6379","TOKEN=...", so the match cannot run on
// to the "@" of a value in a later field and leave the rest of it in the clear.
var escapedConnection = regexp.MustCompile("(?i)(?:postgres(?:ql)?|mysql|mariadb|mongodb(?:\\+srv)?|rediss?|amqps?)://[^:/\\s\"'`,]*:" +
	"(?:[0-9]*[^0-9@/\\s\"'`,;&\\\\)\\]}<>][^@/\\s]*(?:/[^@?#\\s]*)?|[0-9]+(?:/[^@?#\\s\"'`,]*)?|/[^@?#\\s\"'`,]*)@")

func redactEscapedRuns(s string, depth int, rules ruleSet) string {
	if !strings.Contains(s, `\_`) && !strings.Contains(s, `\-`) {
		return s
	}
	return escapedRun.ReplaceAllStringFunc(s, func(run string) string {
		plain := markdownEscapes.Replace(run)
		if plain != run && redactText(plain, depth, rules) != plain {
			return escapedMarker
		}
		return run
	})
}

// isASCIIWhitespace matches the same characters as [ \t\n\r\f] in
// credentialAssignment, so a value never starts with a character that ends it.
func isASCIIWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

// quoteEscapeBS returns the backslash count belonging to a quote at its own
// JSON escaping depth: 0 for `"`, 1 for `\"`, 3 for `\\\"`, 5 (0b0101) -> 1 for `\\\\\"`.
func quoteEscapeBS(bs int) int {
	d := 0
	for d < 4 && (bs>>d)&1 == 1 {
		d++
	}
	return (1 << d) - 1
}

// quoteEndsValue reports whether a closing quote ending just before s[i] (with
// bs escaping backslashes) ends the assigned value. It ends at EOF, whitespace,
// or clear JSON array/object continuation punctuation such as `","` or `"]`; a
// bare comma or bracket followed by ordinary text (e.g. `"abc",def`) keeps
// masking.
func quoteEndsValue(s string, i int, quote byte, bs int) bool {
	for i < len(s) && (s[i] == ']' || s[i] == '}') {
		i++
	}
	comma := i < len(s) && s[i] == ','
	if comma {
		i++
	}
	if i == len(s) || isASCIIWhitespace(s[i]) {
		return true
	}
	j := i
	for j < len(s) && s[j] == '\\' {
		j++
	}
	if j == len(s) || s[j] != quote {
		return false
	}
	if comma {
		return j-i == bs // opens the next item at the same escaping depth
	}
	// An enclosing JSON string quote must sit at a valid shallower escaping
	// depth (0, 1, 3, 7) and end cleanly itself.
	return j-i < bs && j-i == quoteEscapeBS(j-i) && quoteEndsValue(s, j+1, quote, j-i)
}

// assignmentValueEnd returns the end offset of the value starting at start.
// When a quote opened right before the name, a matching closing quote (at
// openBS or an enclosing JSON depth) ends the value only when quoteEndsValue
// accepts what follows; once a closing quote is rejected, scanning stops
// trusting further quotes at that depth.
func assignmentValueEnd(s string, start int, quote byte, openBS int) int {
	for i := start; i < len(s); {
		c := s[i]
		if isASCIIWhitespace(c) {
			return i
		}
		if c == '[' {
			if m := markerPrefix.FindStringIndex(s[i:]); m != nil {
				i += m[1]
				continue
			}
		}
		if quote != 0 && (c == quote || c == '\\') {
			j := i
			for j < len(s) && s[j] == '\\' {
				j++
			}
			if j < len(s) && s[j] == quote {
				unit := 2 * (openBS + 1)
				if rem := (j - i) % unit; rem != unit-1 {
					closeBS := quoteEscapeBS(rem)
					if quoteEndsValue(s, j+1, quote, closeBS) {
						return j - closeBS
					}
					// Value continued past its closing quote, so it is not a
					// JSON string at this depth; only a strictly enclosing
					// quote can still end it.
					if closeBS == 0 {
						quote = 0
					}
					openBS = closeBS / 2
				}
				i = j + 1
				continue
			}
			if j > i {
				i = j
				continue
			}
		}
		i++
	}
	return len(s)
}

func maskAssignments(s string) string {
	var b strings.Builder
	pos := 0
	for pos < len(s) {
		loc := credentialAssignment.FindStringIndex(s[pos:])
		if loc == nil {
			break
		}
		nameStart, valStart := pos+loc[0], pos+loc[1]
		var quote byte
		var openBS int
		if nameStart > 0 && (s[nameStart-1] == '"' || s[nameStart-1] == '\'') {
			quote = s[nameStart-1]
			bs := 0
			for j := nameStart - 2; j >= 0 && s[j] == '\\'; j-- {
				bs++
			}
			openBS = quoteEscapeBS(bs)
		}
		valEnd := assignmentValueEnd(s, valStart, quote, openBS)
		b.WriteString(s[pos:valStart])
		if val := s[valStart:valEnd]; val == "" || IsMarker(val) {
			b.WriteString(val)
		} else {
			b.WriteString("[REDACTED CREDENTIAL]")
		}
		pos = valEnd
	}
	if pos == 0 {
		return s
	}
	b.WriteString(s[pos:])
	return b.String()
}

// Piping a secret through base64 (`cat .env | base64`) hides it from every
// pattern above, so a long base64-looking run is decoded and scanned too. The
// whole run is replaced when its decoded text contains a secret; runs that
// decode to binary (images, archives) or to nothing secret stay as they are.
//
// A run may be wrapped across lines, as GNU base64 prints it at 76 columns,
// and may be cut mid-quantum by output truncation. Both alphabets are
// accepted. Padding only ever ends an encoding, so a run stops there; without
// padding the run can still swallow a neighbouring word or line, which
// textHidesSecret tolerates.
var base64Run = regexp.MustCompile(`[A-Za-z0-9+/_-]{20,}(?:\r?\n[A-Za-z0-9+/_-]{4,})*={0,2}`)

const (
	base64Placeholder = "[REDACTED BASE64 SECRET]"
	// Decoded text is scanned with the same rules, so a secret encoded twice
	// is found too; deeper nesting is not worth the decode cost.
	maxBase64Depth = 2
	// The shortest run worth decoding: 24 characters carry 18 bytes, about the
	// shortest `KEY=value` line a secret pattern matches.
	minBase64Run = 24
	// Runs past this are file or image payloads, not a pasted secret, and
	// decoding them on every transcript message is not free.
	maxBase64Run = 1 << 20
)

var (
	base64LineBreaks  = strings.NewReplacer("\r", "", "\n", "")
	base64URLAlphabet = strings.NewReplacer("-", "+", "_", "/")
)

func base64HidesSecret(run string, depth int, rules ruleSet) bool {
	compact := strings.TrimRight(base64LineBreaks.Replace(run), "=")
	if len(compact) < minBase64Run || len(compact) > maxBase64Run || !mixedCase(compact) {
		return false
	}
	compact = base64URLAlphabet.Replace(compact)
	// A run glued to a preceding word (`payload_<base64>`) decodes that word
	// to junk bytes, and starts off the 4-character grid unless the word's
	// length is a multiple of 4. Each alignment is tried.
	for shift := 0; shift < 4; shift++ {
		body := compact[shift:]
		body = body[:len(body)-len(body)%4]
		decoded, err := base64.RawStdEncoding.DecodeString(body)
		if err != nil {
			continue
		}
		if textHidesSecret(decoded, depth, rules) {
			return true
		}
	}
	return false
}

// mixedCase is a cheap first filter: base64 of anything 24 characters long
// all but certainly has both cases, while the paths and snake_case names that
// also match base64Run usually do not.
func mixedCase(s string) bool {
	var upper, lower bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		upper = upper || ('A' <= c && c <= 'Z')
		lower = lower || ('a' <= c && c <= 'z')
		if upper && lower {
			return true
		}
	}
	return false
}

// Shorter than this, decoded text is too short to hold a secret.
const minBase64Text = 12

// textHidesSecret scans each stretch of text in b, UTF-8 with no control
// characters other than whitespace, for a secret. Words glued to the run or
// lines swallowed with it decode to junk bytes around the real text, so the
// junk splits the stretches rather than disqualifying the run; binary rarely
// holds a stretch long enough to scan, and never one that matches a secret.
func textHidesSecret(b []byte, depth int, rules ruleSet) bool {
	start := 0
	for i := 0; i <= len(b); {
		size := 1
		if i < len(b) {
			var r rune
			r, size = utf8.DecodeRune(b[i:])
			if (r != utf8.RuneError || size > 1) && (r >= 0x20 || r == '\n' || r == '\r' || r == '\t') && r != 0x7f {
				i += size
				continue
			}
		}
		if i-start >= minBase64Text {
			text := string(b[start:i])
			if redactText(text, depth+1, rules) != text {
				return true
			}
		}
		i += size
		start = i
	}
	return false
}
