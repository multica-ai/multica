package util

import "strings"

// ChatCommandKind identifies a leading slash control command in a direct Chat
// message. Syntax matches the external channel engine (first non-empty line,
// case-sensitive, whole-token bounded by whitespace or EOL) so Web, Desktop,
// Mobile, API, and IM channels share one grammar.
type ChatCommandKind string

const (
	ChatCommandHelp    ChatCommandKind = "help"
	ChatCommandNew     ChatCommandKind = "new"
	ChatCommandClear   ChatCommandKind = "clear"
	ChatCommandCompact ChatCommandKind = "compact"
	ChatCommandPlan    ChatCommandKind = "plan"
	ChatCommandIssue   ChatCommandKind = "issue"
)

// ParsedChatCommand is a normalized leading slash control command.
type ParsedChatCommand struct {
	Kind ChatCommandKind
	// Args holds everything after the command token (first-line remainder +
	// subsequent lines), trimmed on the right. Empty for bare commands.
	Args string
	// Title and Description are populated for ChatCommandIssue: first-line
	// remainder is Title; subsequent lines form Description.
	Title       string
	Description string
}

var chatCommandPrefixes = []struct {
	prefix string
	kind   ChatCommandKind
}{
	{"/help", ChatCommandHelp},
	{"/new", ChatCommandNew},
	{"/clear", ChatCommandClear},
	{"/compact", ChatCommandCompact},
	{"/plan", ChatCommandPlan},
	{"/issue", ChatCommandIssue},
}

// ParseChatControlCommand extracts a leading chat control command from a
// user-authored message body. Returns (cmd, true) when the first non-empty line
// begins with a known command token, or (zero, false) for ordinary chat prose.
func ParseChatControlCommand(body string) (ParsedChatCommand, bool) {
	lines := strings.Split(body, "\n")

	firstIdx := -1
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			firstIdx = i
			break
		}
	}
	if firstIdx == -1 {
		return ParsedChatCommand{}, false
	}

	trimmed := strings.TrimLeft(lines[firstIdx], " \t")
	for _, spec := range chatCommandPrefixes {
		if !strings.HasPrefix(trimmed, spec.prefix) {
			continue
		}
		rest := trimmed[len(spec.prefix):]
		if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
			return ParsedChatCommand{}, false
		}

		firstLineArgs := strings.TrimSpace(rest)
		following := ""
		if firstIdx+1 < len(lines) {
			following = strings.TrimRight(strings.Join(lines[firstIdx+1:], "\n"), " \t\n")
		}

		parts := make([]string, 0, 2)
		if firstLineArgs != "" {
			parts = append(parts, firstLineArgs)
		}
		if following != "" {
			parts = append(parts, following)
		}
		args := strings.TrimRight(strings.Join(parts, "\n"), " \t\n")

		cmd := ParsedChatCommand{
			Kind: spec.kind,
			Args: args,
		}
		if spec.kind == ChatCommandIssue {
			cmd.Title = strings.TrimSpace(SanitizeTextForPostgres(firstLineArgs))
			cmd.Description = strings.TrimSpace(SanitizeTextForPostgres(following))
		}
		return cmd, true
	}

	return ParsedChatCommand{}, false
}
