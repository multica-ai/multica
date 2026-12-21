package squadpack

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/multica-ai/multica/server/pkg/redact"
)

// SanitizeContext maps source-workspace IDs and PII of workspace participants
// to portable @handles or redaction placeholders so exported packages carry
// zero workspace/runtime UUIDs, emails, secrets, or credential-bearing URLs.
type SanitizeContext struct {
	WorkspaceID  string
	SquadID      string
	SquadName    string
	AgentHandles map[string]string   // agent UUID -> portable handle
	HumanHandles map[string]string   // user UUID -> portable human slot handle
	MemberEmails map[string]string   // lowercase member email -> portable human handle (empty if not included)
	RuntimeIDs   map[string]struct{} // lowercase runtime UUIDs (workspace + bound agent runtimes) to scrub
	KnownIDs     map[string]struct{} // lowercase internal UUIDs (workspace/squad/agents/members/skills/runtimes) to scrub
}

var (
	mentionLinkRe = regexp.MustCompile(`\[((?:\\.|[^\]\\])*)\]\(mention://(member|agent|squad|issue|project|doc|all)/([^\s)]+)\)`)
	slashSkillRe  = regexp.MustCompile(`\[((?:\\.|[^\]\\])*)\]\(slash://skill/([^\s)]+)\)`)
	httpURLRe     = regexp.MustCompile(`https?://[^\s<>()\[\]"'` + "`" + `]+`)
	emailRe       = regexp.MustCompile(`(?i)\b[a-z0-9](?:[a-z0-9._%+\-]|\\_)*@[a-z0-9.\-]+\.[a-z]{2,}\b`)
	uuidRe        = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	jwtRe         = regexp.MustCompile(`\bey(?:[A-Za-z0-9_-]|\\_){10,}\.(?:[A-Za-z0-9_-]|\\_){10,}\.(?:[A-Za-z0-9_-]|\\_){10,}\b`)
	bearerRe      = regexp.MustCompile(`(?i)\bBearer\s+((?:[A-Za-z0-9\-._~+/]|\\_){16,}=*)\b`)
)

// IsProseFilePath reports whether a bundled skill supporting file is prose or
// Markdown documentation that can safely be rewritten with SanitizeText.
// Non-prose files (scripts, source code, JSON/YAML/TOML configs, etc.) are
// never silently rewritten; they are inspected verbatim and rejected if unsafe.
func IsProseFilePath(relPath string) bool {
	ext := strings.ToLower(path.Ext(strings.TrimSpace(relPath)))
	switch ext {
	case ".md", ".markdown", ".mdx", ".txt":
		return true
	default:
		return false
	}
}

// isSensitiveQueryKey reports whether a URL query parameter name is likely to
// carry an auth token, API key, password, or signature.
func isSensitiveQueryKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(key, `\`, "")))
	if k == "" {
		return false
	}
	for _, needle := range []string{
		"token",
		"secret",
		"password",
		"passwd",
		"pwd",
		"key",
		"auth",
		"sig",
		"signature",
		"credential",
		"cred",
		"jwt",
		"session",
		"cookie",
		"pat",
		"bearer",
	} {
		if strings.Contains(k, needle) {
			return true
		}
	}
	return false
}

// isPlaceholderBearerValue reports obvious documentation placeholders such as
// "YOUR_API_TOKEN_HERE" or "REPLACE_WITH_TOKEN" (all uppercase/underscore with
// no digits) so prose docs are not falsely flagged while real tokens are.
func isPlaceholderBearerValue(val string) bool {
	unescaped := strings.ReplaceAll(val, `\_`, "_")
	hasUpper := false
	hasLower := false
	hasDigit := false
	for _, r := range unescaped {
		switch {
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r >= 'a' && r <= 'z':
			hasLower = true
		case r >= '0' && r <= '9':
			hasDigit = true
		case r == '_' || r == '-':
			// allowed in placeholder names
		default:
			return false
		}
	}
	return hasUpper && !hasLower && !hasDigit && strings.Contains(unescaped, "_")
}

func scrubHighPrecisionSecrets(text string) string {
	out := text
	if matches := redact.FindBoundedMarkdownEscaped(out, 0); len(matches) > 0 {
		out = redact.Replace(out, matches)
	}
	out = jwtRe.ReplaceAllString(out, "[REDACTED JWT]")
	out = bearerRe.ReplaceAllStringFunc(out, func(match string) string {
		parts := bearerRe.FindStringSubmatch(match)
		if len(parts) == 2 && isPlaceholderBearerValue(parts[1]) {
			return match
		}
		return "Bearer [REDACTED]"
	})
	return out
}

func findHighPrecisionSecretRule(text string) (string, bool) {
	if matches := redact.FindBoundedMarkdownEscaped(text, 0); len(matches) > 0 {
		return matches[0].Rule, true
	}
	if jwtRe.MatchString(text) {
		return "jwt", true
	}
	for _, parts := range bearerRe.FindAllStringSubmatch(text, -1) {
		if len(parts) == 2 && !isPlaceholderBearerValue(parts[1]) {
			return "bearer_token", true
		}
	}
	return "", false
}

// ValidateExternalSkillURL validates an external skill source_url (GitHub,
// Skills.sh, ClawHub) before it can be surfaced in export preview or written
// into an exported squad package. URLs carrying embedded credentials, query
// parameters, fragments, or recognized secret tokens are rejected fail-closed.
func ValidateExternalSkillURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("external skill source URL is empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid external skill source URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", fmt.Errorf("external skill source URL must use http or https")
	}
	if u.Hostname() == "" {
		return "", errors.New("external skill source URL is missing a host")
	}
	if u.User != nil {
		return "", errors.New("external skill source URL contains embedded credentials")
	}
	if u.RawQuery != "" {
		return "", errors.New("external skill source URL contains query parameters")
	}
	if u.Fragment != "" {
		return "", errors.New("external skill source URL contains a URL fragment")
	}
	if rule, found := findHighPrecisionSecretRule(trimmed); found {
		return "", fmt.Errorf("external skill source URL contains a sensitive token (%s)", rule)
	}
	return u.String(), nil
}

// InspectUnsafeFileContent checks a non-prose bundled skill file (such as a
// Python/shell script or config file) without mutating it. Safe files return
// ("", false) and are exported verbatim; files containing secrets, URL
// credentials, emails, workspace/runtime UUIDs, or internal mention links
// return a human-readable reason and true so export refuses to corrupt or leak
// them.
func InspectUnsafeFileContent(content string, ctx SanitizeContext) (string, bool) {
	if content == "" {
		return "", false
	}
	if rule, found := findHighPrecisionSecretRule(content); found {
		return fmt.Sprintf("embedded secret (%s)", rule), true
	}
	if hasUnsafeInlineURL(content) {
		return "URL with credentials or token parameters", true
	}
	if mentionLinkRe.MatchString(content) || slashSkillRe.MatchString(content) {
		return "workspace-specific mention or skill link", true
	}
	if hasKnownMemberEmail(content, ctx.MemberEmails) {
		return "workspace member email address", true
	}
	for _, match := range emailRe.FindAllString(content, -1) {
		lower := strings.ToLower(strings.ReplaceAll(match, `\_`, "_"))
		if strings.HasPrefix(lower, "git@github.com") || strings.HasPrefix(lower, "git@gitlab.com") {
			continue
		}
		return "email address", true
	}
	if reason, found := findKnownInternalUUID(content, ctx); found {
		return reason, true
	}
	return "", false
}

// SanitizeInstructions is an alias for SanitizeText kept for callers that
// sanitize Markdown instruction bodies.
func SanitizeInstructions(text string, ctx SanitizeContext) string {
	return SanitizeText(text, ctx)
}

// SanitizeText scrubs workspace-bound mention:// and slash://skill/ links,
// high-precision secrets (including Markdown-escaped tokens via
// redact.FindBoundedMarkdownEscaped), URL credentials/token parameters, email
// addresses, and known internal workspace/runtime/entity UUIDs from Markdown
// and prose text without mutating safe code expressions such as
// `token = os.environ["API_TOKEN"]`.
func SanitizeText(text string, ctx SanitizeContext) string {
	if text == "" {
		return ""
	}

	// 1. Rewrite internal mention:// links into portable @handles / labels.
	out := mentionLinkRe.ReplaceAllStringFunc(text, func(match string) string {
		parts := mentionLinkRe.FindStringSubmatch(match)
		if len(parts) != 4 {
			return match
		}
		label := unescapeMarkdownLabel(parts[1])
		kind := parts[2]
		targetID := parts[3]

		switch kind {
		case "agent":
			if handle, ok := ctx.AgentHandles[targetID]; ok && handle != "" {
				return "@" + handle
			}
			return ensureAtPrefix(label, "agent")
		case "member":
			if handle, ok := ctx.HumanHandles[targetID]; ok && handle != "" {
				return "@" + handle
			}
			// Never leak private names or user IDs for non-included human members.
			return "@member"
		case "squad":
			if targetID == ctx.SquadID && ctx.SquadName != "" {
				return ctx.SquadName
			}
			return strings.TrimPrefix(label, "@")
		case "all":
			return "@all"
		case "issue", "project", "doc":
			if label != "" {
				return label
			}
			return kind
		default:
			return label
		}
	})

	// 2. Rewrite internal slash://skill/<uuid> links into portable $skill labels.
	out = slashSkillRe.ReplaceAllStringFunc(out, func(match string) string {
		parts := slashSkillRe.FindStringSubmatch(match)
		if len(parts) != 3 {
			return match
		}
		label := unescapeMarkdownLabel(parts[1])
		clean := strings.TrimLeft(strings.TrimSpace(label), "$/")
		if clean == "" {
			return "$skill"
		}
		return "$" + clean
	})

	// 3. Scrub inline URLs carrying userinfo credentials or token query/fragment params.
	out = scrubInlineURLs(out)

	// 4. Redact high-precision secrets (including Markdown-escaped tokens)
	//    without corrupting benign code assignments like `token = os.environ[...]`.
	out = scrubHighPrecisionSecrets(out)

	// 5. Scrub known workspace member emails (including local domains like dev@localhost).
	if len(ctx.MemberEmails) > 0 {
		out = scrubKnownMemberEmails(out, ctx.MemberEmails)
	}

	// 6. Scrub any remaining email addresses in prose/files (excluding git@github.com SSH refs).
	out = emailRe.ReplaceAllStringFunc(out, func(match string) string {
		lower := strings.ToLower(strings.ReplaceAll(match, `\_`, "_"))
		if strings.HasPrefix(lower, "git@github.com") || strings.HasPrefix(lower, "git@gitlab.com") {
			return match
		}
		if handle, ok := ctx.MemberEmails[lower]; ok && handle != "" {
			return "@" + handle
		}
		return "[REDACTED_EMAIL]"
	})

	// 7. Scrub raw occurrences of known workspace / squad / runtime / agent / member / skill UUIDs.
	out = scrubKnownUUIDs(out, ctx)

	return out
}

func isUnsafeURL(raw string) bool {
	trimmed := strings.TrimRight(raw, ".,;:!?")
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	if u.User != nil {
		return true
	}
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			if isSensitiveQueryKey(k) {
				return true
			}
		}
	}
	if u.Fragment != "" {
		lowerFrag := strings.ToLower(strings.ReplaceAll(u.Fragment, `\`, ""))
		if strings.Contains(lowerFrag, "token") ||
			strings.Contains(lowerFrag, "secret") ||
			strings.Contains(lowerFrag, "key=") ||
			strings.Contains(lowerFrag, "auth=") {
			return true
		}
	}
	return false
}

func hasUnsafeInlineURL(text string) bool {
	for _, raw := range httpURLRe.FindAllString(text, -1) {
		if isUnsafeURL(raw) {
			return true
		}
	}
	return false
}

func scrubInlineURLs(text string) string {
	return httpURLRe.ReplaceAllStringFunc(text, func(raw string) string {
		trimmed := strings.TrimRight(raw, ".,;:!?")
		suffix := raw[len(trimmed):]
		u, err := url.Parse(trimmed)
		if err != nil {
			return raw
		}
		changed := false
		if u.User != nil {
			u.User = url.User("[REDACTED]")
			changed = true
		}
		if u.RawQuery != "" {
			q := u.Query()
			for k := range q {
				if isSensitiveQueryKey(k) {
					q.Set(k, "[REDACTED]")
					changed = true
				}
			}
			if changed {
				u.RawQuery = q.Encode()
			}
		}
		if u.Fragment != "" {
			lowerFrag := strings.ToLower(strings.ReplaceAll(u.Fragment, `\`, ""))
			if strings.Contains(lowerFrag, "token") ||
				strings.Contains(lowerFrag, "secret") ||
				strings.Contains(lowerFrag, "key=") ||
				strings.Contains(lowerFrag, "auth=") {
				u.Fragment = "[REDACTED]"
				changed = true
			}
		}
		if !changed {
			return raw
		}
		return u.String() + suffix
	})
}

func memberEmailPattern(email string) *regexp.Regexp {
	// Match both literal email and Markdown-escaped underscores (e.g. a\_b@corp.com).
	parts := strings.Split(email, "_")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return regexp.MustCompile(`(?i)` + strings.Join(parts, `\\?_`))
}

func hasKnownMemberEmail(text string, memberEmails map[string]string) bool {
	for email := range memberEmails {
		if email == "" {
			continue
		}
		if memberEmailPattern(email).MatchString(text) {
			return true
		}
	}
	return false
}

func scrubKnownMemberEmails(text string, memberEmails map[string]string) string {
	out := text
	for email, handle := range memberEmails {
		if email == "" {
			continue
		}
		replacement := "[REDACTED_EMAIL]"
		if handle != "" {
			replacement = "@" + handle
		}
		out = memberEmailPattern(email).ReplaceAllString(out, replacement)
	}
	return out
}

func findKnownInternalUUID(text string, ctx SanitizeContext) (string, bool) {
	wsLower := strings.ToLower(strings.TrimSpace(ctx.WorkspaceID))
	sqLower := strings.ToLower(strings.TrimSpace(ctx.SquadID))

	agentLower := make(map[string]struct{}, len(ctx.AgentHandles))
	for id := range ctx.AgentHandles {
		agentLower[strings.ToLower(id)] = struct{}{}
	}
	humanLower := make(map[string]struct{}, len(ctx.HumanHandles))
	for id := range ctx.HumanHandles {
		humanLower[strings.ToLower(id)] = struct{}{}
	}

	for _, match := range uuidRe.FindAllString(text, -1) {
		lower := strings.ToLower(match)
		if wsLower != "" && lower == wsLower {
			return "workspace UUID", true
		}
		if sqLower != "" && lower == sqLower {
			return "squad UUID", true
		}
		if _, ok := ctx.RuntimeIDs[lower]; ok {
			return "runtime UUID", true
		}
		if _, ok := agentLower[lower]; ok {
			return "agent UUID", true
		}
		if _, ok := humanLower[lower]; ok {
			return "member UUID", true
		}
		if _, ok := ctx.KnownIDs[lower]; ok {
			return "internal workspace identifier", true
		}
	}
	return "", false
}

func scrubKnownUUIDs(text string, ctx SanitizeContext) string {
	wsLower := strings.ToLower(strings.TrimSpace(ctx.WorkspaceID))
	sqLower := strings.ToLower(strings.TrimSpace(ctx.SquadID))

	agentLower := make(map[string]string, len(ctx.AgentHandles))
	for id, h := range ctx.AgentHandles {
		agentLower[strings.ToLower(id)] = h
	}
	humanLower := make(map[string]string, len(ctx.HumanHandles))
	for id, h := range ctx.HumanHandles {
		humanLower[strings.ToLower(id)] = h
	}

	return uuidRe.ReplaceAllStringFunc(text, func(match string) string {
		lower := strings.ToLower(match)
		if h, ok := agentLower[lower]; ok && h != "" {
			return "@" + h
		}
		if h, ok := humanLower[lower]; ok && h != "" {
			return "@" + h
		}
		if wsLower != "" && lower == wsLower {
			return "<workspace-id>"
		}
		if sqLower != "" && lower == sqLower {
			return "<squad-id>"
		}
		if _, ok := ctx.RuntimeIDs[lower]; ok {
			return "<runtime-id>"
		}
		if _, ok := ctx.KnownIDs[lower]; ok {
			return "<redacted-id>"
		}
		return match
	})
}

func ensureAtPrefix(label, fallback string) string {
	clean := strings.TrimSpace(label)
	clean = strings.TrimPrefix(clean, "@")
	if clean == "" {
		clean = fallback
	}
	return "@" + clean
}

func unescapeMarkdownLabel(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case '[', ']', '(', ')', '\\':
				b.WriteByte(s[i+1])
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
