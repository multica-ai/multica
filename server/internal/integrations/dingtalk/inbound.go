package dingtalk

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

// This file holds the translation from a DingTalk Stream callback
// (botCallbackData) to the engine's normalized channel.InboundMessage. The
// per-installation connection (dingtalk_channel.go) threads in its OWN
// installation's AppKey so the resolver can route the event back to its
// installation — DingTalk's callback payload does not carry the robot code
// itself.

// botCallbackData is the DingTalk bot-message callback payload — the JSON carried
// in a CALLBACK frame's data field. It holds only the fields the translation
// reads; DingTalk sends more, which we ignore. Replaces the vendor SDK's
// chatbot.BotCallbackDataModel.
type botCallbackData struct {
	ConversationId    string              `json:"conversationId"`
	ConversationTitle string              `json:"conversationTitle"`
	ConversationType  string              `json:"conversationType"`
	AtUsers           []botCallbackAtUser `json:"atUsers"`
	ChatbotUserId     string              `json:"chatbotUserId"`
	SenderStaffId     string              `json:"senderStaffId"`
	MsgId             string              `json:"msgId"`
	OriginalMsgId     string              `json:"originalMsgId"`
	Msgtype           string              `json:"msgtype"`
	IsInAtList        bool                `json:"isInAtList"`
	// IsForwardMsg is set on a message the sender forwarded instead of wrote.
	IsForwardMsg dingTalkFlag    `json:"isForwardMsg"`
	Text         botCallbackText `json:"text"`
	// Content is the msgtype-discriminated payload of non-text messages
	// (picture, richText, file, audio, video, chatRecord, interactiveCard).
	// Decoded lazily per msgtype; absent on over-quota callbacks (errorCode
	// 20001 strips text/content entirely).
	Content json.RawMessage `json:"content"`
}

// dingTalkFlag decodes DingTalk's string flags. "1", "true", 1 and true are
// set; anything else, including a value of another JSON type, is unset.
type dingTalkFlag bool

// UnmarshalJSON never returns an error: an unexpected value in an optional
// flag must not reject the whole callback.
func (f *dingTalkFlag) UnmarshalJSON(data []byte) error {
	switch strings.TrimSpace(string(data)) {
	case `"1"`, `"true"`, `1`, `true`:
		*f = true
	default:
		*f = false
	}
	return nil
}

type botCallbackAtUser struct {
	DingtalkId string `json:"dingtalkId"`
	StaffId    string `json:"staffId"`
}

type botCallbackText struct {
	Content    string                     `json:"content"`
	IsReplyMsg bool                       `json:"isReplyMsg"`
	RepliedMsg *botCallbackRepliedMessage `json:"repliedMsg"`
}

type botCallbackReplyMetadata struct {
	IsReplyMsg bool                       `json:"isReplyMsg"`
	RepliedMsg *botCallbackRepliedMessage `json:"repliedMsg"`
}

// botCallbackRepliedMessage is the snapshot DingTalk embeds under
// text.repliedMsg when a user explicitly quotes another message. DingTalk's
// public receive-message schema does not document these fields, so every field
// remains optional and the decoder must tolerate partial snapshots.
type botCallbackRepliedMessage struct {
	MsgType    string                    `json:"msgType"`
	MsgId      string                    `json:"msgId"`
	SenderId   string                    `json:"senderId"`
	SenderNick string                    `json:"senderNick"`
	Content    botCallbackRepliedContent `json:"content"`
}

func (m *botCallbackRepliedMessage) UnmarshalJSON(data []byte) error {
	type wireMessage struct {
		MsgType    json.RawMessage `json:"msgType"`
		MsgId      json.RawMessage `json:"msgId"`
		SenderId   json.RawMessage `json:"senderId"`
		SenderNick json.RawMessage `json:"senderNick"`
		Content    json.RawMessage `json:"content"`
	}
	*m = botCallbackRepliedMessage{}
	var wire wireMessage
	if json.Unmarshal(data, &wire) != nil {
		// The selected snapshot is optional. An unknown envelope must not
		// reject the sender's otherwise valid current message.
		return nil
	}
	_ = json.Unmarshal(wire.MsgType, &m.MsgType)
	_ = json.Unmarshal(wire.MsgId, &m.MsgId)
	_ = json.Unmarshal(wire.SenderId, &m.SenderId)
	_ = json.Unmarshal(wire.SenderNick, &m.SenderNick)
	// Each optional field degrades independently. Missing display or routing
	// metadata must not hide an independently readable selected body.
	_ = json.Unmarshal(wire.Content, &m.Content)
	return nil
}

type botCallbackRepliedContent struct {
	Text         string          `json:"text"`
	RichText     richTextItems   `json:"richText"`
	CardContent  json.RawMessage `json:"cardContent"`
	DownloadCode string          `json:"downloadCode"`
	FileName     string          `json:"fileName"`
	Recognition  string          `json:"recognition"`
	// Title and Summary describe a quoted merged chat history.
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

func (content *botCallbackRepliedContent) UnmarshalJSON(data []byte) error {
	type wireContent struct {
		Text         json.RawMessage `json:"text"`
		RichText     json.RawMessage `json:"richText"`
		CardContent  json.RawMessage `json:"cardContent"`
		DownloadCode string          `json:"downloadCode"`
		FileName     string          `json:"fileName"`
		Recognition  string          `json:"recognition"`
		Title        json.RawMessage `json:"title"`
		Summary      json.RawMessage `json:"summary"`
	}
	var wire wireContent
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	content.CardContent = append(json.RawMessage(nil), wire.CardContent...)
	content.Text = ""
	_ = json.Unmarshal(wire.Text, &content.Text)
	// Reply snapshots use text/content wrappers and msgType aliases that differ
	// from current-message nodes. Keep that decoding scoped to selected context.
	// The ordered array, never a sibling summary, remains the layout authority.
	content.RichText = nil
	var nodes []json.RawMessage
	if json.Unmarshal(wire.RichText, &nodes) == nil {
		for _, node := range nodes {
			var item richTextItem
			_ = item.unmarshalJSON(node, true)
			content.RichText = append(content.RichText, item)
		}
	}
	content.DownloadCode = wire.DownloadCode
	content.FileName = wire.FileName
	content.Recognition = wire.Recognition
	content.Title, content.Summary = "", ""
	_ = json.Unmarshal(wire.Title, &content.Title)
	_ = json.Unmarshal(wire.Summary, &content.Summary)
	return nil
}

// pictureContent is the content shape of msgtype=picture. Callbacks also carry
// a pictureDownloadCode, which the messageFiles/download API does not accept;
// only downloadCode is read.
type pictureContent struct {
	DownloadCode string `json:"downloadCode"`
}

// richTextContent is the content shape of msgtype=richText: an ORDERED array
// of heterogeneous items — text runs {"text":…} interleaved with picture items
// {"type":"picture","downloadCode":…} in send order. Item kinds beyond
// text/picture are undocumented and receive an unavailable-content marker.
type richTextContent struct {
	RichText richTextItems `json:"richText"`
}

type richTextItems []richTextItem

type richTextItem struct {
	Text         string `json:"text"`
	Type         string `json:"type"`
	DownloadCode string `json:"downloadCode"`
}

// Only the string text and picture fields documented by DingTalk are read.
// Unknown nested values are not recursively interpreted as prose or commands.
// A bad node degrades locally so valid neighboring text and pictures survive.
func (item *richTextItem) UnmarshalJSON(data []byte) error {
	return item.unmarshalJSON(data, false)
}

func (item *richTextItem) unmarshalJSON(data []byte, quoted bool) error {
	type wireItem struct {
		Text                json.RawMessage `json:"text"`
		Content             json.RawMessage `json:"content"`
		MsgType             json.RawMessage `json:"msgType"`
		Type                string          `json:"type"`
		DownloadCode        string          `json:"downloadCode"`
		PictureDownloadCode string          `json:"pictureDownloadCode"`
	}
	*item = richTextItem{}
	var wire wireItem
	if err := json.Unmarshal(data, &wire); err != nil {
		item.Text = "[rich-text content unavailable]"
		return nil
	}
	if quoted && wire.Type == "" && len(wire.MsgType) > 0 {
		if json.Unmarshal(wire.MsgType, &wire.Type) != nil {
			item.Text = "[rich-text content unavailable]"
			return nil
		}
	}
	if wire.Type != "" && wire.Type != "text" && wire.Type != "picture" {
		item.Text = "[rich-text content unavailable]"
		return nil
	}
	item.Type = wire.Type
	item.DownloadCode = wire.DownloadCode
	if item.Type == "" && wire.PictureDownloadCode != "" {
		// pictureDownloadCode cannot be downloaded. It is read only to
		// recognise the node as a picture, which then renders as unavailable.
		item.Type = "picture"
	}
	if quoted && (wire.Type == "" || wire.Type == "text") {
		if (len(wire.Text) == 0 || string(wire.Text) == "null") && wire.Type == "text" {
			wire.Text = wire.Content
		}
		wire.Text = dingTalkQuotedRichTextScalar(wire.Text)
	}
	if len(wire.Text) > 0 && string(wire.Text) != "null" {
		if err := json.Unmarshal(wire.Text, &item.Text); err != nil {
			item.Text = "[rich-text content unavailable]"
		}
	} else if item.Type != "picture" && item.DownloadCode == "" {
		item.Text = "[rich-text content unavailable]"
	}
	return nil
}

// Selected text may have one structural text/content wrapper. Read only its
// scalar value: do not traverse arbitrary data, arrays, or JSON inside prose.
// In particular, these quote-only aliases cannot become current commands.
func dingTalkQuotedRichTextScalar(raw json.RawMessage) json.RawMessage {
	var wrapper map[string]json.RawMessage
	if json.Unmarshal(raw, &wrapper) == nil && wrapper != nil {
		for _, key := range []string{"text", "content"} {
			if value, ok := wrapper[key]; ok {
				return value
			}
		}
	}
	return raw
}

// dingtalkRawEvent carries the DingTalk-specific fields the cross-platform
// envelope does not. AppID is stamped by the receiving connection (it is the
// installation's routing key) and read back only inside the resolvers.
type dingtalkRawEvent struct {
	AppID             string `json:"app_id"`
	ConversationTitle string `json:"conversation_title,omitempty"`
	// CurrentText is the normalized current turn before quoted-message context
	// is prepended. It preserves adapter-generated media placeholders in their
	// original order for platform-visible reply rendering.
	CurrentText string                  `json:"current_text,omitempty"`
	Media       []dingtalkMediaResource `json:"media,omitempty"`
}

type dingtalkMediaResource struct {
	Ref string `json:"ref"`
	// InlineIndex is the occurrence of the resource's marker in the visible
	// body, including identical user-authored text.
	InlineIndex int `json:"inline_index,omitempty"`
	// Kind is empty for images, which is also what events written before
	// this field existed decode to.
	Kind channel.MsgType `json:"kind,omitempty"`
	// Name is the cleaned original file name. Files only.
	Name string `json:"name,omitempty"`
}

func (r dingtalkMediaResource) kind() channel.MsgType {
	switch r.Kind {
	case channel.MsgTypeFile, channel.MsgTypeAudio, channel.MsgTypeVideo:
		return r.Kind
	default:
		return channel.MsgTypeImage
	}
}

func (r dingtalkMediaResource) placeholder() string {
	switch r.kind() {
	case channel.MsgTypeFile:
		return dingtalkFilePlaceholder
	case channel.MsgTypeAudio:
		return dingtalkAudioPlaceholder
	case channel.MsgTypeVideo:
		return dingtalkVideoPlaceholder
	default:
		return dingtalkImagePlaceholder
	}
}

// conversation type discriminators DingTalk sends in conversationType.
const (
	convTypeP2P   = "1"
	convTypeGroup = "2"
)

// Attachable markers. These are the exact lines the engine's chat-title
// derivation skips, so a media-only first message is titled from its file.
const (
	dingtalkImagePlaceholder = "[Image]"
	dingtalkFilePlaceholder  = "[File]"
	dingtalkAudioPlaceholder = "[Audio]"
	dingtalkVideoPlaceholder = "[Video]"
)

const (
	dingtalkNotProvided       = "[Message not provided by DingTalk]"
	dingtalkCardNotProvided   = "[Card content not provided by DingTalk]"
	dingtalkRecordUnavailable = "[Forwarded chat history unavailable]"
	dingtalkTranscriptPrefix  = "Voice transcript: "

	labelForwardedMessage = "Forwarded message"
	labelForwardedHistory = "Forwarded chat history"
	labelForwardedCard    = "Forwarded card"
	labelSharedCard       = "Shared card"
)

// inboundFromCallback normalizes a DingTalk bot callback. It returns ok=false
// only for events that must not reach the core at all: messages with no sender
// staff id (system / bot-authored). Text, picture, richText, file, audio and
// video become ingestable messages whose media the resolver attaches. Forwarded
// messages, merged chat histories and cards become labelled context that is
// never read as a command. A payload without a usable download reference (the
// over-quota 20001 shape strips content) still reaches the core as an explicit
// unavailable marker rather than the adapter dropping it silently; unknown
// kinds pass through as a text placeholder.
// A direct (1:1) message is always addressed to the bot; a group
// message reaches the bot only when it carries an @-mention of it, which
// DingTalk reports via isInAtList.
func inboundFromCallback(data *botCallbackData, appID string) (channel.InboundMessage, bool) {
	return inboundFromCallbackWithBotName(data, appID, "")
}

// inboundFromCallbackWithBotName translates one callback using only a Bot name
// verified for this installation through DingTalk's group Bot list API. An
// empty name is deliberately fail-closed: the adapter preserves every visible
// mention rather than guessing its span from whitespace.
func inboundFromCallbackWithBotName(data *botCallbackData, appID, botName string) (channel.InboundMessage, bool) {
	if data == nil {
		return channel.InboundMessage{}, false
	}
	if data.SenderStaffId == "" {
		return channel.InboundMessage{}, false
	}

	chatType := dingtalkChatType(data.ConversationType)
	rawEvent := dingtalkRawEvent{
		AppID:             appID,
		ConversationTitle: strings.TrimSpace(data.ConversationTitle),
	}
	msg := channel.InboundMessage{
		EventID:        data.MsgId,
		MessageID:      data.MsgId,
		AddressedToBot: chatType == channel.ChatTypeP2P || data.IsInAtList,
		Source: channel.Source{
			ChannelType: TypeDingTalk,
			ChatID:      data.ConversationId,
			ChatType:    chatType,
			SenderID:    data.SenderStaffId,
		},
	}

	selectedLabel := dingTalkSelectedLabel(data)
	richTextLayout := false
	switch data.Msgtype {
	case "text":
		msg.Type = channel.MsgTypeText
		msg.Text = strings.TrimSpace(normalizeDingTalkBotMention(data, data.Text.Content, botName))

	case "picture":
		var pc pictureContent
		if len(data.Content) == 0 || json.Unmarshal(data.Content, &pc) != nil || pc.DownloadCode == "" {
			// Over-quota (errorCode 20001 strips content) or malformed payload:
			// the sender is a real user who sent an image the bot cannot read.
			// Route it into the engine so it gets identity-gated feedback.
			setDingTalkUnreadableMedia(data, &msg)
			break
		}
		msg.Type = channel.MsgTypeImage
		msg.Text = dingtalkImagePlaceholder
		rawEvent.Media = []dingtalkMediaResource{{Ref: pc.DownloadCode}}

	case "richText":
		var rc richTextContent
		if len(data.Content) == 0 || json.Unmarshal(data.Content, &rc) != nil || len(rc.RichText) == 0 {
			// Over-quota / malformed richText: surface it to the engine for
			// identity-gated feedback rather than a silent adapter drop.
			setDingTalkUnreadableMedia(data, &msg)
			break
		}
		normalizeDingTalkRichTextBotMention(data, rc.RichText, botName)
		var (
			text                   strings.Builder
			commandText            strings.Builder
			inlinePlaceholderCount int
		)
		for _, item := range rc.RichText {
			// A single item may in principle carry BOTH a text run and a picture
			// code; handle each independently (not a switch) so neither is
			// silently dropped. Text first, then image, matching send order.
			// Unsupported nodes carry an explicit placeholder from decoding.
			if item.Text != "" {
				text.WriteString(item.Text)
				commandText.WriteString(item.Text)
				inlinePlaceholderCount += strings.Count(item.Text, dingtalkImagePlaceholder)
			}
			if item.DownloadCode == "" {
				continue // text only, or a picture item with no usable code
			}
			appendMediaPlaceholder(&text, dingtalkImagePlaceholder)
			rawEvent.Media = append(rawEvent.Media, dingtalkMediaResource{Ref: item.DownloadCode, InlineIndex: inlinePlaceholderCount})
			inlinePlaceholderCount++
		}
		if len(rawEvent.Media) == 0 {
			msg.Type = channel.MsgTypeText
		} else {
			msg.Type = channel.MsgTypeImage
		}
		msg.Text = strings.TrimSpace(text.String())
		msg.CommandText = strings.TrimSpace(commandText.String())
		// Freeze what the sender actually posted before the adapter consumes a
		// /clear or /new directive for engine routing. Outbound command notices
		// quote this immutable display snapshot, not Router-mutated Text fields.
		rawEvent.CurrentText = msg.Text
		richTextLayout = true
		if selectedLabel == "" {
			normalizeDingTalkRichTextControlLayout(&msg, rc.RichText, len(rawEvent.Media) > 0)
		}

	case "file":
		fields := dingTalkContentStrings(data.Content, "downloadCode", "fileName")
		msg.Type = channel.MsgTypeFile
		msg.Text, rawEvent.Media = renderDingTalkFile(fields[0], fields[1])

	case "audio":
		fields := dingTalkContentStrings(data.Content, "downloadCode", "recognition")
		msg.Type = channel.MsgTypeAudio
		msg.Text, rawEvent.Media = renderDingTalkAudio(fields[0], fields[1])

	case "video":
		fields := dingTalkContentStrings(data.Content, "downloadCode")
		msg.Type = channel.MsgTypeVideo
		msg.Text, rawEvent.Media = renderDingTalkVideo(fields[0])

	case "chatRecord":
		msg.Type = channel.MsgTypeText
		msg.Text, rawEvent.Media = renderDingTalkChatRecord(data.Content)
		if len(rawEvent.Media) > 0 {
			msg.Type = channel.MsgTypeImage
		}

	case "interactiveCard":
		msg.Type = channel.MsgTypeText
		msg.Text = renderDingTalkCard(data.Content)

	default:
		msg.Type = channel.MsgTypeUnknown
		msg.Text = "[Unsupported DingTalk message]"
	}
	if !richTextLayout {
		// Every kind but a readable richText has one body that is both what
		// the sender posted and the command source.
		msg.CommandText = msg.Text
		rawEvent.CurrentText = dingtalkCurrentVisibleText(msg)
	}
	if selectedLabel != "" {
		applyDingTalkSelectedContext(&msg, &rawEvent, selectedLabel)
	}
	applyDingTalkReplyContext(data, &msg, &rawEvent)
	return withDingTalkRaw(msg, rawEvent), true
}

// dingtalkCurrentVisibleText freezes the current user-visible turn without
// quoted history. It runs after the bot-addressing mention is removed but
// before Router consumes control directives, so command confirmations can
// quote exactly what the sender posted.
func dingtalkCurrentVisibleText(msg channel.InboundMessage) string {
	return strings.TrimSpace(msg.Text)
}

func applyDingTalkReplyContext(data *botCallbackData, msg *channel.InboundMessage, rawEvent *dingtalkRawEvent) {
	if data == nil || msg == nil || rawEvent == nil {
		return
	}
	reply := dingTalkReplyMetadata(data)
	replied := reply.RepliedMsg
	if !reply.IsReplyMsg && replied == nil && data.OriginalMsgId == "" {
		return
	}

	parentID := strings.TrimSpace(data.OriginalMsgId)
	if replied != nil && strings.TrimSpace(replied.MsgId) != "" {
		parentID = strings.TrimSpace(replied.MsgId)
	}
	// Undocumented callbacks can omit both message IDs while still carrying a
	// complete selected snapshot. Keep that reply relationship independently of
	// its best-effort platform ID.
	msg.ReplyTo = &channel.ReplyCtx{MessageID: parentID}
	if replied == nil {
		if !reply.IsReplyMsg {
			return
		}
		// An explicit quote with no snapshot is still selected input; a bare
		// thread coordinate above does not imply that a quote was selected.
		replied = &botCallbackRepliedMessage{}
	}

	// Once Text is enriched, the shared Router can no longer strip a leading
	// control directive by comparing Text with CommandText. Strip it from the
	// visible instruction here while leaving CommandText as the source of truth.
	instruction := msg.Text
	visibleInstruction := instruction
	// RichText has already reconstructed its visible layout above. Only an
	// untouched current body may consume a directive here; reparsing the
	// reconstructed remainder would give one turn two control meanings.
	if !msg.HasSelectedContext && instruction == msg.CommandText {
		if control, ok := engine.ParseControlCommand(instruction); ok {
			visibleInstruction = control.Body
			if control.Kind == engine.ControlCommandFreshSession {
				msg.ForceFresh = true
			}
		}
	}

	block, quotedMedia := renderDingTalkQuotedMessage(replied)
	// The quoted block is prepended to the current body, so its media must also
	// lead the resource list. Shift each current resource by every occurrence
	// of its own marker introduced by that block, including user-authored
	// literals, preserving InlineIndex's occurrence-based contract.
	currentMedia := rawEvent.Media
	shiftDingTalkMedia(currentMedia, block)
	rawEvent.Media = make([]dingtalkMediaResource, 0, len(quotedMedia)+len(currentMedia))
	rawEvent.Media = append(rawEvent.Media, quotedMedia...)
	rawEvent.Media = append(rawEvent.Media, currentMedia...)

	msg.Text = block
	msg.HasSelectedContext = msg.HasSelectedContext || block != ""
	if visibleInstruction != "" {
		msg.Text += "\n\n" + visibleInstruction
	}
	if msg.Type == channel.MsgTypeText && len(rawEvent.Media) > 0 {
		msg.Type = rawEvent.Media[0].kind()
	}
}

// dingTalkReplyMetadata reads optional quote metadata under text or content.
// Neither location is guaranteed by the public receive-message schema. This
// bounded best-effort projection prefers text and fills missing fields from
// content; it does not infer the selected body from other callback fields.
func dingTalkReplyMetadata(data *botCallbackData) botCallbackReplyMetadata {
	metadata := botCallbackReplyMetadata{
		IsReplyMsg: data.Text.IsReplyMsg,
		RepliedMsg: data.Text.RepliedMsg,
	}
	if len(data.Content) == 0 || (metadata.IsReplyMsg && metadata.RepliedMsg != nil) {
		return metadata
	}
	var contentMetadata botCallbackReplyMetadata
	if json.Unmarshal(data.Content, &contentMetadata) != nil {
		return metadata
	}
	if !metadata.IsReplyMsg {
		metadata.IsReplyMsg = contentMetadata.IsReplyMsg
	}
	if metadata.RepliedMsg == nil {
		metadata.RepliedMsg = contentMetadata.RepliedMsg
	}
	return metadata
}

func renderDingTalkQuotedMessage(replied *botCallbackRepliedMessage) (string, []dingtalkMediaResource) {
	if replied == nil {
		return "", nil
	}
	// SenderId is an opaque platform identity, not a display name. A partial
	// snapshot without SenderNick keeps its quote without an invented author.
	sender := strings.TrimSpace(replied.SenderNick)
	content := replied.Content
	var (
		quotedBody string
		media      []dingtalkMediaResource
	)
	switch strings.TrimSpace(replied.MsgType) {
	case "text":
		quotedBody = dingTalkReadableQuotedText(content.Text)
	case "interactiveCard":
		quotedBody = renderDingTalkQuotedCard(content.CardContent)
	case "picture", "image":
		var body dingtalkBody
		if content.DownloadCode == "" {
			body.writeText("[Image unavailable]")
		} else {
			body.writeMarker(channel.MsgTypeImage, content.DownloadCode, "")
		}
		// The snapshot's text field has no documented caption meaning.
		// Keep the image while explicitly withholding supplementary text.
		if content.Text != "" {
			body.writeText("\n[quoted content unavailable]")
		}
		quotedBody, media = body.result()
	case "richText":
		quotedBody, media = renderDingTalkQuotedRichText(content)
	case "file":
		quotedBody, media = renderDingTalkFile(content.DownloadCode, content.FileName)
	case "audio":
		recognition := content.Recognition
		if strings.TrimSpace(recognition) != "" {
			recognition = dingTalkReadableQuotedText(recognition)
		}
		quotedBody, media = renderDingTalkAudio(content.DownloadCode, recognition)
	case "video":
		quotedBody, media = renderDingTalkVideo(content.DownloadCode)
	case "chatRecord":
		quotedBody = renderDingTalkQuotedChatRecord(content)
	default:
		quotedBody = "[quoted content unavailable]"
	}

	quotedBody = strings.TrimSpace(quotedBody)
	if quotedBody == "" {
		quotedBody = "[quoted content unavailable]"
	}
	// The final Markdown is the media-position authority. Formatting only adds
	// an author prefix and blockquote markers, so account for any markers that
	// prefix introduces before joining it to the current message.
	return formatDingTalkQuote(sender, quotedBody, media), media
}

// renderDingTalkQuotedRichText reuses only the ordered text/picture schema:
// https://open.dingtalk.com/document/orgapp/receive-message
// The public schema does not define repliedMsg or a relationship between a
// quote's text summary and richText. Never pair summary markers with resources.
func renderDingTalkQuotedRichText(content botCallbackRepliedContent) (string, []dingtalkMediaResource) {
	if len(content.RichText) == 0 {
		return "[quoted content unavailable]", nil
	}
	var body dingtalkBody
	hasText := false
	for _, item := range content.RichText {
		hasText = hasText || strings.TrimSpace(item.Text) != ""
	}
	if !hasText && strings.TrimSpace(content.Text) != "" {
		// A media-only snapshot may have omitted prose. Signal that loss
		// without guessing where the preview belongs among its pictures.
		body.writeText("[quoted content unavailable]\n")
	}
	for _, item := range content.RichText {
		body.writeText(dingTalkReadableQuotedText(item.Text))
		if item.Type != "picture" && item.DownloadCode == "" {
			continue
		}
		if item.DownloadCode == "" {
			body.writeUnavailable("[Image unavailable]")
			continue
		}
		body.writeMarker(channel.MsgTypeImage, item.DownloadCode, "")
	}
	return body.result()
}

// normalizeDingTalkRichTextControlLayout strips either session-control
// directive from the visible rich-text body before the shared Router handles
// it, preserving interleaved image placeholders that Router cannot reconstruct
// from CommandText. The original command source remains available to Router;
// the adapter never applies /new route rotation or reclassifies a remainder.
func normalizeDingTalkRichTextControlLayout(msg *channel.InboundMessage, items []richTextItem, hasMedia bool) {
	control, ok := engine.ParseControlCommand(msg.CommandText)
	if !ok || (control.Body == "" && !hasMedia) {
		return
	}

	firstText := -1
	for i := range items {
		if strings.TrimSpace(items[i].Text) != "" {
			firstText = i
			break
		}
	}
	if firstText < 0 {
		return
	}
	firstControl, ok := engine.ParseControlCommand(items[firstText].Text)
	if !ok || firstControl.Kind != control.Kind {
		return
	}

	if control.Kind == engine.ControlCommandFreshSession {
		msg.ForceFresh = true
	}
	items[firstText].Text = firstControl.Body
	var visible strings.Builder
	for _, item := range items {
		visible.WriteString(item.Text)
		if item.DownloadCode != "" {
			appendMediaPlaceholder(&visible, dingtalkImagePlaceholder)
		}
	}
	msg.Text = strings.TrimSpace(visible.String())
}

// dingTalkReadableQuotedText defines a conservative projection policy, not an
// opaque-envelope decoder. The public sample in
// https://github.com/open-dingtalk/dingtalk-stream-sdk-go/issues/22 contains ||,
// but does not establish lengths, alphabets, versions, or trailer field counts.
// Selected text containing that ambiguous separator is therefore unavailable,
// including legitimate quoted code/prose containing ||. Current input is never
// filtered. Apply this only to provider text values, not rendered quote blocks,
// so a fallback cannot discard generated image markers and their media slots.
// This tradeoff was accepted in the review of PR #8061:
// https://github.com/multica-ai/multica/pull/8061#pullrequestreview-5130718174
func dingTalkReadableQuotedText(value string) string {
	if strings.Contains(value, "||") {
		return "[quoted content unavailable]"
	}
	return value
}

// normalizeDingTalkRichTextBotMention removes the bot-addressing envelope from
// whichever text run contains it. DingTalk can place that run before or after
// media and independently from the run containing a control command.
func normalizeDingTalkRichTextBotMention(data *botCallbackData, items []richTextItem, botName string) {
	runs := make([]string, len(items))
	for i := range items {
		runs[i] = items[i].Text
	}
	removeDingTalkBotMention(data, runs, botName)
	for i := range items {
		items[i].Text = runs[i]
	}
}

// normalizeDingTalkBotMention removes the bot-addressing token wherever it
// appears in a plain-text message.
func normalizeDingTalkBotMention(data *botCallbackData, text, botName string) string {
	runs := []string{text}
	removeDingTalkBotMention(data, runs, botName)
	return runs[0]
}

type dingTalkMentionSpan struct {
	run        int
	start, end int
}

func removeDingTalkBotMention(data *botCallbackData, runs []string, botName string) {
	botName = strings.TrimSpace(botName)
	if data == nil || data.ConversationType != convTypeGroup || !data.IsInAtList || botName == "" {
		return
	}
	mentions := exactDingTalkBotMentionSpans(runs, botName)
	for i := len(mentions) - 1; i >= 0; i-- {
		span := mentions[i]
		prefix := runs[span.run][:span.start]
		suffix := runs[span.run][span.end:]
		switch {
		case strings.TrimSpace(prefix) == "":
			prefix = ""
			suffix = trimLeftHorizontalSpace(suffix)
		case strings.TrimSpace(suffix) == "":
			prefix = trimRightHorizontalSpace(prefix)
			suffix = ""
		default:
			suffix = trimLeftHorizontalSpace(suffix)
		}
		runs[span.run] = prefix + suffix
	}
}

func exactDingTalkBotMentionSpans(runs []string, botName string) []dingTalkMentionSpan {
	literal := "@" + botName
	var spans []dingTalkMentionSpan
	for run, text := range runs {
		for offset := 0; offset < len(text); {
			relative := strings.Index(text[offset:], literal)
			if relative < 0 {
				break
			}
			start := offset + relative
			end := start + len(literal)
			if dingTalkMentionLeftBoundary(text[:start]) && dingTalkMentionRightBoundary(text[end:]) {
				spans = append(spans, dingTalkMentionSpan{run: run, start: start, end: end})
			}
			offset = end
		}
	}
	return spans
}

func dingTalkMentionLeftBoundary(prefix string) bool {
	if prefix == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(prefix)
	return unicode.IsSpace(r)
}

func dingTalkMentionRightBoundary(suffix string) bool {
	if suffix == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(suffix)
	// DingTalk supplies no mention span. Only whitespace/end can prove that the
	// verified full name ended here; punctuation may itself extend another
	// display name (for example "Bot-DEV"), so fail closed on it.
	return unicode.IsSpace(r)
}

func trimLeftHorizontalSpace(value string) string {
	return strings.TrimLeft(value, " \t\u3000")
}

func trimRightHorizontalSpace(value string) string {
	return strings.TrimRight(value, " \t\u3000")
}

func withDingTalkRaw(msg channel.InboundMessage, rawEvent dingtalkRawEvent) channel.InboundMessage {
	msg.Raw, _ = json.Marshal(rawEvent)
	return msg
}

// setDingTalkUnreadableMedia turns a picture or richText payload the adapter
// cannot read into an explicit placeholder. With no downloadable reference,
// the shared media resolver stays out of the path and the normal channel turn
// carries the degradation signal.
func setDingTalkUnreadableMedia(data *botCallbackData, msg *channel.InboundMessage) {
	msg.Type = channel.MsgTypeImage
	msg.Text = "[Image unavailable]"
	if data.Msgtype == "richText" {
		msg.Type = channel.MsgTypeText
		msg.Text = "[rich-text content unavailable]"
	}
	msg.CommandText = msg.Text
}

// dingtalkChatType maps DingTalk's conversationType to the normalized ChatType.
// "1" is a 1:1 direct chat; everything else (group "2") is a group, which routes
// through the engine's "must address the bot" filter.
func dingtalkChatType(conversationType string) channel.ChatType {
	if conversationType == convTypeP2P {
		return channel.ChatTypeP2P
	}
	return channel.ChatTypeGroup
}
