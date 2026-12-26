package engine

import (
	"regexp"
	"strings"

	"github.com/multica-ai/multica/server/internal/chattitle"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// DeriveChatTitle is the deterministic fallback shared by channel-created
// Chats. It measures Unicode code points, including the trailing ellipsis.
func DeriveChatTitle(body string) string {
	return chattitle.Derive(body)
}

// chatTitleSource prefers the user's own typed text over the contextual body.
// CommandText excludes quoted/recent context but deliberately retains /clear
// for command classification. Only an already-consumed fresh directive is
// removed here; a /new body beginning with /clear remains ordinary text.
func chatTitleSource(body, commandText string, consumedFresh bool) string {
	if strings.TrimSpace(commandText) != "" {
		if consumedFresh {
			if current, ok := ParseFreshSessionCommand(commandText); ok {
				return current
			}
		}
		return commandText
	}
	if body == bareMentionText {
		return ""
	}
	return selectedContextTitleSource(body)
}

var (
	recentContextBlock = regexp.MustCompile(`(?s)<recent_context[^>]*>.*?</recent_context>`)
	selectedBlocks     = []*regexp.Regexp{
		regexp.MustCompile(`(?s)<quoted_part>\n?(.*?)\n?</quoted_part>`),
		// Attribute values are Go-quoted by every renderer, so a sender
		// named "Dev > Ops" does not end the tag early.
		regexp.MustCompile(`(?s)<quoted_message(?:\s+[a-z_]+="(?:[^"\\]|\\.)*")*>\n?(.*?)\n?</quoted_message>`),
	}
)

// selectedContextTitleSource names a Chat whose first turn carries no typed
// text — a bare /new or /clear sent as a reply — after what the sender
// selected rather than the markup around it: the passage they picked out,
// else the message they replied to. Recent history is never theirs to name
// the Chat after.
func selectedContextTitleSource(body string) string {
	rest := recentContextBlock.ReplaceAllString(body, "")
	for _, block := range selectedBlocks {
		if m := block.FindStringSubmatch(rest); m != nil {
			return m[1]
		}
	}
	return body
}

func deriveFirstMessageTitle(body string, hasMedia bool) string {
	if hasMedia {
		body = withoutMediaPlaceholderLines(body)
	}
	return DeriveChatTitle(body)
}

func withoutMediaPlaceholderLines(body string) string {
	lines := make([]string, 0, strings.Count(body, "\n")+1)
	for _, line := range strings.Split(body, "\n") {
		switch strings.TrimSpace(line) {
		case "[Image]", "[File]", "[Audio]", "[Video]":
			continue
		default:
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func mediaTypeTitle(kind channel.MsgType) string {
	switch kind {
	case channel.MsgTypeImage:
		return "Image chat"
	case channel.MsgTypeAudio:
		return "Audio chat"
	case channel.MsgTypeVideo:
		return "Video chat"
	default:
		return "File chat"
	}
}
