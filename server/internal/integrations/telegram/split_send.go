package telegram

import (
	"context"
	"encoding/json"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

// Pressing send once in Telegram can produce several messages: the apps cut a
// text over the length limit into parts, and deliver forwards right after the
// comment typed with them. In a group only the one with the @bot mention
// addresses the bot, so the polling loop remembers the last addressed message
// and lets the rest of that send through. The engine's run debounce then
// answers it all in one turn, as it does in a private chat.

const (
	// maxSendGapSeconds is how far apart two messages of one send may be dated.
	maxSendGapSeconds = 2
	// minSplitPartUnits is the length every part except the last exceeds:
	// Telegram Desktop looks for a good place to cut only in the second half of
	// the 4096 allowed, other apps closer to the end.
	minSplitPartUnits = 2048
)

// groupSender is one person in one group chat.
type groupSender struct {
	chatID   int64
	senderID int64
}

// groupSend is the latest message of a send that addressed the bot.
type groupSend struct {
	threadID int64
	date     int64
	// cut says the text is long enough to continue in the next message.
	cut bool
	// issue says the send began with /issue, which reads that message alone.
	issue bool
}

// addressRestOfSend marks a group message that belongs to a send which already
// addressed the bot as addressed too. One send is remembered per sender: the
// parts of two people's sends can arrive in turns. The rest of a send that
// began with /issue is not let through: its first message gets a notice.
func (c *telegramChannel) addressRestOfSend(ctx context.Context, m *Message, msg *channel.InboundMessage) {
	if msg.Source.ChatType != channel.ChatTypeGroup {
		return
	}
	forwarded := m.ForwardOrigin != nil
	sender := groupSender{chatID: m.Chat.ID, senderID: m.From.ID}
	send := groupSend{date: m.Date, cut: !forwarded && utf16Units(m.Text) > minSplitPartUnits}
	if m.IsTopicMessage {
		send.threadID = m.MessageThreadID
	}
	if msg.AddressedToBot {
		// /issue and /help end without an agent run. The rest must not start one.
		cmd, issue := engine.ParseIssueCommand(msg.CommandText)
		if engine.IsHelpCommand(msg.CommandText) || (issue && cmd.Title == "") {
			// Both get the usage reply: there is no issue to miss the rest.
			delete(c.groupSends, sender)
			return
		}
		send.issue = issue
	} else {
		last, ok := c.groupSends[sender]
		if !ok || last.threadID != send.threadID || send.date-last.date > maxSendGapSeconds {
			return
		}
		if !forwarded && (!last.cut || m.Text == "") {
			return
		}
		if last.issue {
			// One notice per send: forgotten, it leaves the messages after this
			// one unanswered.
			delete(c.groupSends, sender)
			c.notifyAfterIssue(ctx, m, msgRestAfterIssue)
			return
		}
		if msg.Type == channel.MsgTypeUnknown || (msg.Type != channel.MsgTypeText && !c.acceptsMedia) {
			return
		}
		raw, err := decodeTelegramRaw(*msg)
		if err != nil {
			return
		}
		raw.RestOfSend = true
		msg.Raw, _ = json.Marshal(raw)
		msg.AddressedToBot = true
		if !forwarded {
			// The cut may leave a command at the start of this part. It is the
			// middle of a text, so the label keeps it from running.
			msg.Text = messageText(m)
			msg.CommandText = "Continued message: " + msg.Text
			msg.ForceFresh = false
		}
	}
	if c.groupSends == nil {
		c.groupSends = map[groupSender]groupSend{}
	}
	// A send is over within seconds, so the finished ones do not pile up.
	for other, last := range c.groupSends {
		if send.date-last.date > maxSendGapSeconds {
			delete(c.groupSends, other)
		}
	}
	c.groupSends[sender] = send
}

// restoreSplitText puts the whole text back on the buffered messages that are
// earlier parts of trigger's own text: the mention is then in a later part, and
// the parts before it are the message itself, not ambient chatter.
func restoreSplitText(entries []recentEntry, trigger *Message) {
	date := trigger.Date
	for i := len(entries) - 1; i >= 0; i-- {
		e := &entries[i]
		if e.SenderID != trigger.From.ID {
			continue
		}
		if e.SplitPart == "" || date-e.Date > maxSendGapSeconds {
			return
		}
		e.Text, date = e.SplitPart, e.Date
	}
}
