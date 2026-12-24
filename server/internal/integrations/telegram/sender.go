package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// User-facing copy the bot speaks in Telegram. English, matching the Slack
// and DingTalk adapters word for word wherever they say the same thing.
//
// The language is chosen per channel by who is on the other end, and this is
// the decision record so the next person does not "fix" it back (MUL-6509,
// #7349). WeCom and Lark are Chinese-market products — WeCom is China-only
// and their adapters keep Chinese copy on purpose. Telegram is blocked in
// mainland China and reaches everyone else, so a Chinese-first bot there
// speaks the wrong language to almost every user it has, starting with the
// binding prompt they must act on before anything else works.
//
// English rather than a locale lookup because this bot speaks before it knows
// who it is speaking to: the binding prompt is sent to an unbound sender, and
// user.language is only ever written by the settings language switcher, so it
// is NULL for anyone who never opened it. English is the product default
// (DEFAULT_LOCALE in packages/core/i18n/types.ts).
//
// The binding prompt carries the redeem link.
const (
	msgAgentOffline     = "⚠️ The agent is offline right now. Your message was received and will be handled once it's back online."
	msgAgentArchived    = "⚠️ This agent has been archived and can't respond. Please contact your workspace admin."
	msgUnsupportedType  = "Sorry, I can't handle this kind of message yet. Please send text."
	msgMediaUnavailable = "⚠️ I couldn't fetch that file from Telegram, so the agent won't see it. Bots can only download files up to 20 MB."
	// msgSomeMediaUnavailable is the same notice for a message with several
	// files, an album or a reply quoting a file: how many of how many failed.
	msgSomeMediaUnavailable = "⚠️ I couldn't fetch %d of the %d files from Telegram, so the agent won't see those. Bots can only download files up to 20 MB."
	// msgFileAfterIssue answers an album item that arrived after its album
	// created an issue.
	msgFileAfterIssue   = "⚠️ This file arrived after I created the issue, so it isn't attached to it. Please add it to the issue in Multica."
	msgBindingGroupHint = "Please message me in a direct chat first, then link your Multica account."
)

// maxMessageUnits caps the Markdown of one outbound message, counting astral
// characters (such as emoji) correctly. A rich message has room for more, but
// the plain text fallback is a sendMessage, which Telegram hard-caps at 4096
// UTF-16 code units.
const maxMessageUnits = 3500

// sender posts agent replies back to Telegram as rich messages. Outbound half
// only; the installation identity is resolved per message by the Router.
type sender struct {
	api    *botAPI
	logger *slog.Logger
}

func newSender(api *botAPI, logger *slog.Logger) *sender {
	if logger == nil {
		logger = slog.Default()
	}
	return &sender{api: api, logger: logger}
}

// Send delivers a text reply, converting Markdown to a rich message and
// chunking under the per-message cap. The returned SendResult carries the id
// of the LAST posted chunk. A rejected rich message falls back to plain text
// so a conversion edge case can never eat the reply.
func (s *sender) Send(ctx context.Context, out channel.OutboundMessage) (channel.SendResult, error) {
	if s.api == nil {
		return channel.SendResult{}, errors.New("telegram: api client not configured")
	}
	chatID, err := strconv.ParseInt(out.ChatID, 10, 64)
	if err != nil {
		return channel.SendResult{}, fmt.Errorf("telegram: bad chat id %q: %w", out.ChatID, err)
	}
	var threadID int64
	if out.ThreadID != "" {
		threadID, _ = strconv.ParseInt(out.ThreadID, 10, 64)
	}
	var replyTo int64
	if out.ReplyTo != "" {
		replyTo = parseMessageRef(out.ReplyTo)
	}

	var lastID string
	for _, chunk := range chunkMessage(out.Text, maxMessageUnits) {
		var reply *replyParameters
		if replyTo != 0 {
			reply = &replyParameters{MessageID: replyTo, AllowSendingWithoutReply: true}
		}
		m, err := sendWithRetryAfter(ctx, s.api.SendRichMessage, sendRichMessageParams{
			ChatID:          chatID,
			RichMessage:     inputRichMessage{HTML: formatHTML(chunk)},
			MessageThreadID: threadID,
			ReplyParameters: reply,
		})
		if err != nil {
			// Format rejection fallback: send the raw markdown as plain text. Do
			// not retry transport or unrelated API errors: the first request may
			// already have reached Telegram, and retrying could duplicate it.
			if !isFormatRejected(err) {
				return channel.SendResult{}, fmt.Errorf("telegram: sendRichMessage: %w", err)
			}
			m, err = sendWithRetryAfter(ctx, s.api.SendMessage, sendMessageParams{
				ChatID:          chatID,
				Text:            chunk,
				MessageThreadID: threadID,
				ReplyParameters: reply,
			})
			if err != nil {
				return channel.SendResult{}, fmt.Errorf("telegram: sendMessage: %w", err)
			}
		}
		lastID = messageKey(chatID, m.MessageID)
		replyTo = 0 // only the first chunk quotes
	}
	return channel.SendResult{MessageID: lastID}, nil
}

// parseMessageRef extracts the numeric message id from either a bare id or
// the composite "chat:message" key this adapter stores.
func parseMessageRef(ref string) int64 {
	if _, after, ok := strings.Cut(ref, ":"); ok {
		ref = after
	}
	id, _ := strconv.ParseInt(ref, 10, 64)
	return id
}

// chunkMessage splits text into <=maxUnits UTF-16 code-unit pieces on rune
// boundaries, preferring newline breaks so code blocks and paragraphs split
// cleanly. A table that has to be split repeats its header in the next piece.
func chunkMessage(text string, maxUnits int) []string {
	spans := chunkSpans(text, maxUnits)
	chunks := make([]string, len(spans))
	for i, span := range spans {
		chunks[i] = span.reopen + text[span.start:span.end]
	}
	return chunks
}

// textSpan is a byte range of the text chunkSpans split. reopen is the header
// of a table the split cut, to put in front of the piece.
type textSpan struct {
	start, end int
	reopen     string
}

// chunkSpans is chunkMessage as byte ranges of text, so a caller can map
// offsets computed on the whole text into each piece.
func chunkSpans(text string, maxUnits int) []textSpan {
	if maxUnits <= 0 || utf16Units(text) <= maxUnits {
		return []textSpan{{end: len(text)}}
	}
	tables := tableSpans(text)
	var spans []textSpan
	reopen := ""
	for offset := 0; offset < len(text); {
		rest := text[offset:]
		budget := maxUnits - utf16Units(reopen)
		n, end, lastNewline := 0, 0, -1
		for i, r := range rest {
			units := 1
			if r > 0xFFFF {
				units = 2
			}
			if n+units > budget {
				break
			}
			n += units
			_, size := utf8.DecodeRuneInString(rest[i:])
			end = i + size
			if r == '\n' {
				lastNewline = i
			}
		}
		if end == 0 {
			_, end = utf8.DecodeRuneInString(rest)
		}
		// Prefer the last newline in the window, but only when it leaves a
		// substantial first chunk rather than producing tiny fragments.
		if lastNewline >= 0 && utf16Units(rest[:lastNewline]) > budget/2 {
			end = lastNewline + 1
		}
		next, head := cutTable(text, tables, offset, offset+lastNewline+1, offset+end)
		spans = append(spans, textSpan{offset, offset + len(strings.TrimRight(text[offset:next], "\n")), reopen})
		offset, reopen = next, head
		if utf16Units(reopen) > maxUnits/2 {
			reopen = ""
		}
	}
	return spans
}

func utf16Units(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// isFormatRejected reports that Telegram refused the formatting of a message
// (RICH_MESSAGE_HTML_INVALID, RICH_MESSAGE_BLOCKS_TOO_MANY, "rich message must
// be non-empty", …), so the same text without it can go through.
func isFormatRejected(err error) bool {
	var ae *apiError
	if !errors.As(err, &ae) || ae.Code != http.StatusBadRequest {
		return false
	}
	description := strings.ToLower(ae.Description)
	return strings.Contains(description, "rich_message") ||
		strings.Contains(description, "rich message") ||
		strings.Contains(description, "parse entities") ||
		strings.Contains(description, "unsupported start tag") ||
		strings.Contains(description, "can't find end tag")
}
