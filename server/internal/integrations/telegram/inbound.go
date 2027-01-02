package telegram

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

// This file holds the translation from a Telegram Update to the engine's
// normalized channel.InboundMessage. Free functions parameterized by the bot
// identity, mirroring slack/inbound.go, so the per-installation polling loop
// threads in its own bot's id and username.

// telegramRawEvent carries the Telegram-specific fields the cross-platform
// envelope does not — read back only inside the Telegram resolvers.
type telegramRawEvent struct {
	// BotID routes the message to its installation (config->>'app_id').
	BotID string `json:"bot_id"`
	// EventType is a coarse label for drop audits ("message").
	EventType string `json:"event_type"`
	// SenderName is the sender's Telegram display name, carried for
	// group-context attribution and the account-link confirmation page.
	SenderName string `json:"sender_name,omitempty"`
	// Media lists the files this message carries for the media resolver to
	// fetch off the ACK path, in the order their placeholders appear in the
	// body: the file of a quoted message first, then the sender's own. Empty
	// for text-only messages.
	Media []inboundMedia `json:"media,omitempty"`
}

// inboundMedia is what the media resolver needs to fetch a message's file:
// the getFile handle plus the display metadata Telegram already told us.
type inboundMedia struct {
	Kind         channel.MsgType `json:"kind"`
	FileID       string          `json:"file_id"`
	FileUniqueID string          `json:"file_unique_id,omitempty"`
	FileName     string          `json:"file_name,omitempty"`
	MimeType     string          `json:"mime_type,omitempty"`
	FileSize     int64           `json:"file_size,omitempty"`
	// Placeholder is the exact marker in the message body the bound
	// attachment replaces with its Markdown link. It stays as plain text when
	// the fetch fails, so the agent still knows a file was there.
	Placeholder string `json:"placeholder"`
	// PlaceholderIndex is which occurrence of Placeholder in the body is this
	// file's: context goes in front of the sender's own marker, and a member
	// who typed the same marker there must not receive the file.
	PlaceholderIndex int `json:"placeholder_index,omitempty"`
}

// mediaFromMessage picks the message's downloadable file, or nil. Photos come
// in several renditions; the largest is the one worth keeping.
func mediaFromMessage(m *Message) *inboundMedia {
	switch {
	case len(m.Photo) > 0:
		best := m.Photo[0]
		for _, p := range m.Photo[1:] {
			if p.Width*p.Height >= best.Width*best.Height {
				best = p
			}
		}
		if best.FileID == "" {
			return nil
		}
		return &inboundMedia{Kind: channel.MsgTypeImage, FileID: best.FileID, FileUniqueID: best.FileUniqueID,
			MimeType: "image/jpeg", FileSize: best.FileSize, Placeholder: "[Image]"}
	case m.Video != nil:
		return fileRefMedia(channel.MsgTypeVideo, m.Video, "[Video]")
	case m.VideoNote != nil:
		return fileRefMedia(channel.MsgTypeVideo, m.VideoNote, "[Video note]")
	case m.Animation != nil:
		return fileRefMedia(channel.MsgTypeVideo, m.Animation, "[Animation]")
	case m.Audio != nil:
		return fileRefMedia(channel.MsgTypeAudio, m.Audio, "[Audio]")
	case m.Voice != nil:
		return fileRefMedia(channel.MsgTypeAudio, m.Voice, "[Voice message]")
	case m.Document != nil:
		return fileRefMedia(channel.MsgTypeFile, m.Document, "[File: "+firstNonEmpty(m.Document.FileName, "attachment")+"]")
	}
	return nil
}

func fileRefMedia(kind channel.MsgType, f *FileRef, placeholder string) *inboundMedia {
	if f.FileID == "" {
		return nil
	}
	return &inboundMedia{Kind: kind, FileID: f.FileID, FileUniqueID: f.FileUniqueID,
		FileName: f.FileName, MimeType: f.MimeType, FileSize: f.FileSize, Placeholder: placeholder}
}

// leadWithPlaceholder puts a file's marker above its caption, so the caption
// reads as the caption of the file once the resolver swaps the marker for the
// attachment link. A file without a caption is the marker alone.
func leadWithPlaceholder(placeholder, caption string) string {
	if strings.TrimSpace(caption) == "" {
		return placeholder
	}
	return placeholder + "\n" + caption
}

// inboundFromUpdate normalizes one Telegram update without any recent group
// context. See inboundFromUpdateWithContext.
func inboundFromUpdate(u Update, botID int64, botUsername string) (channel.InboundMessage, bool) {
	return inboundFromUpdateWithContext(u, botID, botUsername, nil)
}

// inboundFromUpdateWithContext normalizes one Telegram update. See
// inboundFromUpdates.
func inboundFromUpdateWithContext(u Update, botID int64, botUsername string, recent recentContextSource) (channel.InboundMessage, bool) {
	return inboundFromUpdates([]Update{u}, botID, botUsername, recent, false)
}

// inboundFromUpdates normalizes one Telegram message, or the items of one
// album (see album.go), into one InboundMessage. ok=false means it must not
// reach the core: bot/self messages, channel posts, edits (excluded via
// allowed_updates already), or unsupported media (the caller decides whether
// to send an "unsupported" notice for p2p).
//
// An album is read from the item that speaks for it (albumLead): its text is
// the instruction and the command. A reply on another item of the album is
// read as the album's reply (albumReply). Every
// item's file is the sender's own, each marker on its own line above that
// instruction, with the caption of any other item under its marker.
// followUp marks the late items of an album that already addressed the bot:
// they address it too, without another <recent_context> block.
//
// Group addressing policy mirrors Slack v1: a group message is addressed to
// the bot only when it carries an explicit @bot mention or directly replies to
// one of the bot's messages. Telegram only withholds unaddressed group
// chatter while the bot's privacy mode is ON and the bot is not a group admin;
// the recent-context feature actively invites operators to turn privacy off,
// so this check — not Telegram — is what keeps unaddressed chatter from
// starting a turn.
//
// recent, when non-nil, supplies the preceding messages of the same
// chat/topic. They are inlined as a <recent_context> block ahead of an
// addressed group message (never p2p, never an unaddressed one, never for
// /new — a new Chat must not inherit the previous Chat's ambient context —
// and never for a bare /clear), matching Lark's enricher composition:
// recent → quoted → own.
// Ambient context is not "selected" context: HasSelectedContext stays tied
// to the explicitly quoted reply.
func inboundFromUpdates(items []Update, botID int64, botUsername string, recent recentContextSource, followUp bool) (channel.InboundMessage, bool) {
	if len(items) == 0 {
		return channel.InboundMessage{}, false
	}
	u := items[albumLead(items, botUsername)]
	m := u.Message
	// A message sent as the group or a channel (an anonymous admin, a channel
	// post forwarded into its discussion group) names no member to run
	// anything for; its From is a placeholder, a bot or the Telegram service
	// account. The polling loop still records it for the recent window.
	if m == nil || m.From == nil || m.SenderChat != nil || m.From.IsBot || m.From.ID == botID {
		return channel.InboundMessage{}, false
	}
	if r := albumReply(items); r != nil && r != m && albumReply([]Update{u}) == nil {
		// The caption and the reply sit on different items of the album.
		withReply := *m
		withReply.ReplyToMessage, withReply.ExternalReply, withReply.Quote = r.ReplyToMessage, r.ExternalReply, r.Quote
		u.Message = &withReply
		m = u.Message
	}
	chatType, ok := telegramChatType(m.Chat.Type)
	if !ok {
		return channel.InboundMessage{}, false
	}
	m = withoutTopicOpener(m)

	text := messageText(m)
	msgType := classifyMessage(m)

	mentioned := mentionsBot(m, botUsername)
	repliedToBot := repliesToBot(m, botID)
	addressed := chatType == channel.ChatTypeP2P || mentioned || repliedToBot || followUp

	cleaned := normalizeText(text, botUsername)
	if m.Text == "" && m.Caption == "" && m.RichMessage.text != "" {
		// Only its mentions: a link or code may contain the username too.
		cleaned = strings.TrimSpace(m.RichMessage.withoutBotMentions(botUsername))
	}
	if chatType == channel.ChatTypeP2P {
		cleaned = normalizePrivateText(text, botUsername)
	}
	commandText := cleaned
	forceFresh := false
	startChat := false
	bareControl := false
	if control, ok := engine.ParseControlCommand(cleaned); ok {
		cleaned = control.Body
		bareControl = cleaned == ""
		forceFresh = control.Kind == engine.ControlCommandFreshSession
		startChat = control.Kind == engine.ControlCommandNewChat
	}
	// The files' markers lead the sender's own text, so a caption reads as the
	// caption of the files above it once the resolver swaps each marker for
	// its attachment link. Quoted and recent context still go in front.
	itemText := func(item *Message) string {
		if chatType == channel.ChatTypeP2P {
			return messageText(item)
		}
		return normalizeText(messageText(item), botUsername)
	}
	own, media, mediaAt := filesAbove(items, m, cleaned, itemText)
	agentText := own
	if len(media) > 0 {
		bareControl = false
		// A file without a caption is still the sender's own message. Left
		// empty, Router would fall back to the enriched text and name the Chat
		// after the quote ahead of the file instead of the file itself.
		if commandText == "" {
			commandText = own
		}
	}
	// Forwarded text is content the sender selected, not typed. CommandText
	// leads with a label so a command inside it is never run as theirs.
	forwarded := m.ForwardOrigin != nil
	if forwarded {
		body, _, bodyMediaAt := filesAbove(items, m, text, messageText)
		commandText = "Forwarded message: " + body
		forceFresh, startChat, bareControl = false, false, false
		const open = "<forwarded_message>\n"
		own = open + body + "\n</forwarded_message>"
		agentText = own
		for i := range bodyMediaAt {
			mediaAt[i] = len(open) + bodyMediaAt[i]
		}
	}
	// The message a reply answers is selected context in every chat and whoever
	// sent it, as long as the reply addresses the bot at all. The bot's own
	// answers and earlier private messages are no exception: the agent cannot
	// tell which of them "this" means, and after /new or /clear it no longer
	// has them. Only a bare /new or /clear in reply to the bot's text in a
	// group leaves it out: there replying to the bot is how a member addresses
	// it, and the command alone must not start a run; a passage picked out of
	// that text is still the sender's selection and starts one. A private chat
	// needs no reply to address the bot, so a reply there always selects the
	// message.
	quoted, quotedChatID := m.ReplyToMessage, m.Chat.ID
	external := m.ExternalReply != nil && addressed
	if external {
		quoted = externalMessage(m.ExternalReply, m.Quote)
		quotedChatID = quoted.Chat.ID
	}
	var quotedMedia *inboundMedia
	if quoted != nil && addressed {
		quotedMedia = mediaFromMessage(quoted)
	}
	quotesMessage := quoted != nil && addressed && (external || quotedMedia != nil || !(bareControl && chatType == channel.ChatTypeGroup && repliedToBot))
	quotesPart := !external && addressed && m.Quote != nil && m.Quote.IsManual && strings.TrimSpace(m.Quote.Text) != ""
	hasSelectedContext := quotesMessage || quotesPart
	if quotesPart {
		agentText = prependBlock("<quoted_part>\n"+m.Quote.Text+"\n</quoted_part>", agentText)
	}
	fromQuote := ""
	if quotesMessage {
		agentText = enrichWithQuotedMessage(agentText, quotedChatID, quoted, quotedMedia)
		fromQuote = agentText
	}
	bareFresh := forceFresh && cleaned == "" && len(media) == 0 && !hasSelectedContext
	if recent != nil && chatType == channel.ChatTypeGroup && addressed && !followUp && !startChat && !bareFresh {
		// The original message, so the window still leaves out the topic's
		// opening message.
		agentText = enrichWithRecentContext(agentText, u.Message, recent)
	}
	// The engine replaces a placeholder by occurrence, and the context
	// enrichers only ever prepend, so each segment is a suffix of the final
	// text: the sender's own segment last, the quoted block ahead of it. Count
	// every occurrence before a marker — user-typed literals included — so a
	// member who wrote "[Image]" in the window or a caption does not receive
	// the file. Same rule as DingTalk's quoted block.
	ownStart := len(agentText) - len(own)
	for i := range media {
		media[i].PlaceholderIndex = strings.Count(agentText[:ownStart+mediaAt[i]], media[i].Placeholder)
	}
	if quotedMedia != nil {
		// The quoted file's marker opens the block body, right after the
		// one-line header.
		start := len(agentText) - len(fromQuote)
		body := start + strings.IndexByte(agentText[start:], '\n') + 1
		quotedMedia.PlaceholderIndex = strings.Count(agentText[:body], quotedMedia.Placeholder)
	}

	senderID := strconv.FormatInt(m.From.ID, 10)
	chatID := strconv.FormatInt(m.Chat.ID, 10)
	threadID := ""
	if m.IsTopicMessage && m.MessageThreadID != 0 {
		threadID = strconv.FormatInt(m.MessageThreadID, 10)
	}

	var files []inboundMedia
	if quotedMedia != nil {
		files = append(files, *quotedMedia)
	}
	files = append(files, media...)
	raw, _ := json.Marshal(telegramRawEvent{
		BotID:      strconv.FormatInt(botID, 10),
		EventType:  "message",
		SenderName: senderDisplayName(m.From),
		Media:      files,
	})

	var reply *channel.ReplyCtx
	if m.ReplyToMessage != nil {
		reply = &channel.ReplyCtx{
			MessageID: messageKey(m.Chat.ID, m.ReplyToMessage.MessageID),
			RootID:    threadID,
		}
	}

	return channel.InboundMessage{
		EventID: strconv.FormatInt(u.UpdateID, 10),
		// Telegram message ids are only unique per chat, so the dedup key
		// (installation, message_id) uses the composite chat:message form.
		MessageID:          messageKey(m.Chat.ID, m.MessageID),
		Type:               msgType,
		Text:               agentText,
		CommandText:        commandText,
		HasSelectedContext: hasSelectedContext || forwarded,
		ReplyTo:            reply,
		AddressedToBot:     addressed,
		ForceFresh:         forceFresh,
		Source: channel.Source{
			ChannelType: TypeTelegram,
			ChatID:      chatID,
			ChatType:    chatType,
			SenderID:    senderID,
			// Telegram user ids are global, so the per-installation id doubles as
			// the cross-installation stable id.
			SenderStableID: senderID,
			ThreadID:       threadID,
		},
		Raw: raw,
	}, true
}

// filesAbove lays out the files of a message, or of every item of an album,
// above lead's text: each file's marker on its own line in item order, an
// item other than lead followed by its own caption (itemText). It returns the
// body, the files, and where each file's marker starts in the body.
func filesAbove(items []Update, lead *Message, leadText string, itemText func(*Message) string) (string, []inboundMedia, []int) {
	var (
		body  strings.Builder
		media []inboundMedia
		at    []int
	)
	for _, item := range items {
		m := item.Message
		if m == nil {
			continue
		}
		if m.MessageID == lead.MessageID {
			m = lead
		}
		file := mediaFromMessage(m)
		if file == nil {
			continue
		}
		if body.Len() > 0 {
			body.WriteByte('\n')
		}
		at = append(at, body.Len())
		media = append(media, *file)
		if m == lead {
			body.WriteString(file.Placeholder)
		} else {
			body.WriteString(leadWithPlaceholder(file.Placeholder, itemText(m)))
		}
	}
	if body.Len() == 0 {
		return leadText, nil, nil
	}
	if strings.TrimSpace(leadText) != "" {
		body.WriteString("\n" + leadText)
	}
	return body.String(), media, at
}

// withoutTopicOpener drops the reply Telegram sets on every message in a
// forum topic, to the message that opened the topic, whether or not the
// sender replied to anything. That is not a reply: it neither addresses the
// bot nor quotes anything.
func withoutTopicOpener(m *Message) *Message {
	if r := m.ReplyToMessage; r != nil && m.IsTopicMessage && r.MessageID == m.MessageThreadID {
		plain := *m
		plain.ReplyToMessage = nil
		return &plain
	}
	return m
}

// repliesToBot reports whether m replies to one of the bot's messages.
func repliesToBot(m *Message, botID int64) bool {
	r := withoutTopicOpener(m).ReplyToMessage
	return r != nil && r.From != nil && r.From.ID == botID
}

// messageKey builds the per-installation-unique message id "chat:message".
func messageKey(chatID, messageID int64) string {
	return strconv.FormatInt(chatID, 10) + ":" + strconv.FormatInt(messageID, 10)
}

// telegramChatType maps Telegram's chat.type. Channel posts (broadcast
// channels, no interactive sender context) are not ingested.
func telegramChatType(t string) (channel.ChatType, bool) {
	switch t {
	case "private":
		return channel.ChatTypeP2P, true
	case "group", "supergroup":
		return channel.ChatTypeGroup, true
	default:
		return "", false
	}
}

// classifyMessage maps the message payload to the normalized MsgType. Text and
// the downloadable media kinds are ingested; MsgTypeUnknown (stickers,
// locations, polls, …) is what the caller answers with the unsupported notice.
func classifyMessage(m *Message) channel.MsgType {
	switch {
	case m.Text != "", m.RichMessage.text != "":
		return channel.MsgTypeText
	case len(m.Photo) > 0:
		return channel.MsgTypeImage
	case m.Voice != nil, m.Audio != nil:
		return channel.MsgTypeAudio
	case m.Video != nil, m.VideoNote != nil, m.Animation != nil:
		return channel.MsgTypeVideo
	case m.Document != nil:
		return channel.MsgTypeFile
	default:
		return channel.MsgTypeUnknown
	}
}

// mentionsBot reports whether the message text contains "@botusername".
// Telegram marks mentions with entities, but matching the literal token is
// equivalent for bot usernames (they are globally unique and always start
// with "@" in text) and keeps the check entity-order independent.
func mentionsBot(m *Message, botUsername string) bool {
	if botUsername == "" {
		return false
	}
	wantMention := "@" + botUsername
	for _, source := range []struct {
		text     string
		entities []MessageEntity
	}{
		{text: m.Text, entities: m.Entities},
		{text: m.Caption, entities: m.CaptionEntities},
	} {
		for _, entity := range source.entities {
			if entity.Type != "mention" && entity.Type != "bot_command" {
				continue
			}
			value, ok := messageEntityText(source.text, entity)
			if !ok {
				continue
			}
			if strings.EqualFold(value, wantMention) || commandTargetsBot(value, botUsername) {
				return true
			}
		}
	}
	// A rich message marks its mentions itself. Its text is not searched: it
	// carries the address of every link.
	for _, mention := range m.RichMessage.mentions {
		if strings.EqualFold(mention, wantMention) || commandTargetsBot(mention, botUsername) {
			return true
		}
	}
	// Telegram normally supplies entities. Keep a boundary-aware fallback for
	// old fixtures and defensive compatibility with incomplete gateways.
	return containsBotMention(m.Text, botUsername) || containsBotMention(m.Caption, botUsername)
}

// normalizeText strips the bot mention token while retaining shared commands
// such as /clear and /issue for the engine's command parser.
func normalizeText(text, botUsername string) string {
	cleaned := text
	if botUsername != "" {
		cleaned = removeBotMentions(cleaned, botUsername)
	}
	return strings.TrimSpace(cleaned)
}

// Private messages already address the bot. Only a leading slash command's
// routing suffix is transport syntax; mentions in the body are user content.
func normalizePrivateText(text, botUsername string) string {
	trimmed := strings.TrimLeft(text, " \t\r\n")
	if !strings.HasPrefix(trimmed, "/") || botUsername == "" {
		return text
	}
	end := strings.IndexAny(trimmed, " \t\r\n")
	if end < 0 {
		end = len(trimmed)
	}
	command := trimmed[:end]
	if at := strings.LastIndexByte(command, '@'); at >= 0 && strings.EqualFold(command[at+1:], botUsername) {
		start := len(text) - len(trimmed)
		return text[:start+at] + trimmed[end:]
	}
	return text
}

// enrichWithQuotedMessage prepends the one message the sender explicitly
// selected by replying; ambient group history never enters the agent context
// this way. A quoted file leads its caption as the placeholder the resolver
// swaps for the attachment link, the same way the sender's own file leads
// their text. CommandText remains the sender's own cleaned instruction so
// commands inside the quoted message stay historical.
func enrichWithQuotedMessage(instruction string, chatID int64, quoted *Message, media *inboundMedia) string {
	quotedText := messageText(quoted)
	if media != nil {
		quotedText = leadWithPlaceholder(media.Placeholder, quotedText)
	} else if strings.TrimSpace(quotedText) == "" {
		quotedText = "[empty or non-text message]"
	}
	// Telegram names no message id for one quoted from a private chat or a
	// basic group.
	id := ""
	if quoted.MessageID != 0 {
		id = fmt.Sprintf(" message_id=%q", messageKey(chatID, quoted.MessageID))
	}
	block := fmt.Sprintf("<quoted_message%s sender=%q type=%q>\n%s\n</quoted_message>",
		id, messageSender(quoted), classifyMessage(quoted), quotedText)
	return prependBlock(block, instruction)
}

func prependBlock(block, instruction string) string {
	if instruction == "" {
		return block
	}
	return block + "\n\n" + instruction
}

// externalMessage gives a message quoted from another chat or topic the shape
// of a same-chat one: the quote is its text, the origin its sender.
func externalMessage(r *ExternalReply, quote *TextQuote) *Message {
	out := r.Message
	if quote != nil && mediaFromMessage(&out) != nil {
		out.Caption = quote.Text
	} else if quote != nil {
		out.Text = quote.Text
	}
	origin := r.Origin
	switch {
	case origin.SenderUser != nil:
		out.From = origin.SenderUser
	case origin.SenderChat != nil:
		out.From = &User{FirstName: origin.SenderChat.Title}
	case origin.Chat != nil:
		out.From = &User{FirstName: origin.Chat.Title}
	default:
		out.From = &User{FirstName: origin.SenderUserName}
	}
	return &out
}

// enrichWithRecentContext prepends the chat/topic's preceding messages to the
// instruction. The trigger itself and an explicitly quoted parent are excluded
// from the window: the first is the instruction, the second is already
// rendered as <quoted_message>. An empty window leaves the text untouched.
func enrichWithRecentContext(instruction string, m *Message, recent recentContextSource) string {
	exclude := []int64{m.MessageID}
	if m.ReplyToMessage != nil {
		exclude = append(exclude, m.ReplyToMessage.MessageID)
	}
	var threadID int64
	if m.IsTopicMessage {
		threadID = m.MessageThreadID
	}
	entries := recent.Snapshot(m.Chat.ID, threadID, exclude...)
	if len(entries) == 0 {
		return instruction
	}
	block := renderRecentContextBlock(entries)
	if instruction == "" {
		return block
	}
	return block + "\n\n" + instruction
}

func commandTargetsBot(command, botUsername string) bool {
	at := strings.LastIndexByte(command, '@')
	return at >= 0 && strings.EqualFold(command[at+1:], botUsername)
}

// messageText returns the message's text, caption or rich message content
// with the address of every hidden link written after its text, as
// "text (url)" like Lark. Telegram carries the address only in the entity.
func messageText(m *Message) string {
	text, entities := m.Text, m.Entities
	if text == "" {
		text, entities = m.Caption, m.CaptionEntities
	}
	if text == "" {
		// A rich message has neither; its links are already written out.
		return m.RichMessage.String()
	}
	after := map[int]string{}
	for _, entity := range entities {
		if entity.Type != "text_link" || entity.URL == "" {
			continue
		}
		label, ok := messageEntityText(text, entity)
		label = strings.TrimRight(label, " \t\r\n")
		if !ok || label == entity.URL {
			continue
		}
		after[entity.Offset+len(utf16.Encode([]rune(label)))] = " (" + entity.URL + ")"
	}
	if len(after) == 0 {
		return text
	}
	var out []uint16
	for i, unit := range utf16.Encode([]rune(text)) {
		out = append(out, unit)
		out = append(out, utf16.Encode([]rune(after[i+1]))...)
	}
	return string(utf16.Decode(out))
}

func messageEntityText(text string, entity MessageEntity) (string, bool) {
	if entity.Offset < 0 || entity.Length <= 0 {
		return "", false
	}
	units := utf16.Encode([]rune(text))
	end := entity.Offset + entity.Length
	if entity.Offset > len(units) || end < entity.Offset || end > len(units) {
		return "", false
	}
	return string(utf16.Decode(units[entity.Offset:end])), true
}

func containsBotMention(text, botUsername string) bool {
	token := "@" + lowerUsernameASCII(botUsername)
	lower := lowerUsernameASCII(text)
	for start := 0; ; {
		i := strings.Index(lower[start:], token)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(token)
		if end == len(lower) || !isTelegramUsernameByte(lower[end]) {
			return true
		}
		start = end
	}
}

func removeBotMentions(text, botUsername string) string {
	token := "@" + lowerUsernameASCII(botUsername)
	lower := lowerUsernameASCII(text)
	var out strings.Builder
	for start := 0; start < len(text); {
		i := strings.Index(lower[start:], token)
		if i < 0 {
			out.WriteString(text[start:])
			break
		}
		i += start
		end := i + len(token)
		if end < len(lower) && isTelegramUsernameByte(lower[end]) {
			out.WriteString(text[start:end])
			start = end
			continue
		}
		out.WriteString(text[start:i])
		start = end
	}
	return out.String()
}

// Telegram usernames use ASCII. Folding only ASCII keeps offsets into the
// original message valid when surrounding Unicode letters change UTF-8 width
// under Unicode case conversion.
func lowerUsernameASCII(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, text)
}

func isTelegramUsernameByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9'
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// messageSender names who a message is from as members see it: the group or
// channel it was sent as, else the user.
func messageSender(m *Message) string {
	if m.SenderChat != nil {
		if title := strings.TrimSpace(m.SenderChat.Title); title != "" {
			return title
		}
	}
	if m.From != nil {
		if name := senderDisplayName(m.From); name != "" {
			return name
		}
	}
	return "Unknown user"
}

// senderDisplayName renders "First Last" or the username as fallback.
func senderDisplayName(u *User) string {
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if name != "" {
		return name
	}
	return u.Username
}

// containsFold is a case-insensitive strings.Contains (bot usernames are
// case-insensitive on Telegram).
