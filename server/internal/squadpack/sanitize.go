package squadpack

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/multica-ai/multica/server/pkg/redact"
)

// SanitizeContext maps source-workspace IDs and PII of workspace participants
// to portable @handles or redaction placeholders so exported packages carry
// zero workspace UUIDs, emails, secrets, or credential-bearing URLs.
type SanitizeContext struct {
	WorkspaceID  string
	SquadID      string
	SquadName    string
	AgentHandles map[string]string   // agent UUID -> portable handle
	HumanHandles map[string]string   // user UUID -> portable human slot handle
	MemberEmails map[string]string   // lowercase member email -> portable human handle (empty if not included)
	KnownIDs     map[string]struct{} // lowercase internal UUIDs (workspace/squad/agents/members/skills) to scrub
}

var (
	mentionLinkRe = regexp.MustCompile(`\[((?:\\.|[^\]\\])*)\]\(mention://(member|agent|squad|issue|project|doc|all)/([^\s)]+)\)`)
	slashSkillRe  = regexp.MustCompile(`\[((?:\\.|[^\]\\])*)\]\(slash://skill/([^\s)]+)\)`)
	httpURLRe     = regexp.MustCompile(`https?://[^\s<>()\[\]"'` + "`" + `]+`)
	emailRe       = regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}\b`)
	uuidRe        = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
)

// sensitiveQueryKeyMatches reports whether a URL query parameter name is likely
// to carry an auth token, API key, password, or signature.
func isSensitiveQueryKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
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
	if redact.Text(trimmed) != trimmed {
		return "", errors.New("external skill source URL contains a sensitive token")
	}
	return u.String(), nil
}

// SanitizeInstructions is an alias for SanitizeText kept for callers that
// sanitize Markdown instruction bodies.
func SanitizeInstructions(text string, ctx SanitizeContext) string {
	return SanitizeText(text, ctx)
}

// SanitizeText scrubs workspace-bound mention:// and slash://skill/ links,
// embedded secrets/tokens, URL credentials/token parameters, email addresses,
// and known internal workspace/entity UUIDs from any exported text or file.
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

	// 4. Redact well-known secret/token patterns (API keys, PATs, JWTs, PEM keys, etc.).
	out = redact.Text(out)

	// 5. Scrub known workspace member emails (including local domains like dev@localhost).
	if len(ctx.MemberEmails) > 0 {
		out = scrubKnownMemberEmails(out, ctx.MemberEmails)
	}

	// 6. Scrub any remaining email addresses in prose/files (excluding git@github.com SSH refs).
	out = emailRe.ReplaceAllStringFunc(out, func(match string) string {
		lower := strings.ToLower(match)
		if strings.HasPrefix(lower, "git@github.com") || strings.HasPrefix(lower, "git@gitlab.com") {
			return match
		}
		if handle, ok := ctx.MemberEmails[lower]; ok && handle != "" {
			return "@" + handle
		}
		return "[REDACTED_EMAIL]"
	})

	// 7. Scrub raw occurrences of known workspace / squad / agent / member / skill UUIDs.
	out = scrubKnownUUIDs(out, ctx)

	return out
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
			lowerFrag := strings.ToLower(u.Fragment)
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
		re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(email))
		out = re.ReplaceAllString(out, replacement)
	}
	return out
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
