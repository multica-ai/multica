package squadpack

import (
	"regexp"
	"strings"
)

// SanitizeContext maps source-workspace IDs of included squad participants to
// portable @handles so exported instructions carry zero workspace UUIDs or PII.
type SanitizeContext struct {
	SquadID      string
	SquadName    string
	AgentHandles map[string]string // agent UUID -> portable handle
	HumanHandles map[string]string // user UUID -> portable human slot handle
}

var (
	mentionLinkRe = regexp.MustCompile(`\[((?:\\.|[^\]\\])*)\]\(mention://(member|agent|squad|issue|project|doc|all)/([^\s)]+)\)`)
	slashSkillRe  = regexp.MustCompile(`\[((?:\\.|[^\]\\])*)\]\(slash://skill/([^\s)]+)\)`)
)

// SanitizeInstructions strips workspace-bound mention:// and slash://skill/
// UUID links from Markdown instructions, rewriting references to included
// squad members into portable @handle tokens.
func SanitizeInstructions(text string, ctx SanitizeContext) string {
	if text == "" {
		return ""
	}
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

	return out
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
