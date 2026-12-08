package sharecrm

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

const (
	// sharecrmImagePlaceholder is the durable body marker the engine replaces
	// with a stored attachment link. Same token DingTalk uses, so mixed
	// caption+image messages keep a stable inline position even if one fetch fails.
	sharecrmImagePlaceholder = "[Image]"
	// sharecrmQuotedImagePlaceholder is the marker a quoted image renders as.
	// It matches engine.inlineAttachmentIDMarker so resolved attachments turn
	// into "[Image: <uuid>]" without implying the current sender attached them.
	sharecrmQuotedImagePlaceholder = "[Image: unavailable]"
	sharecrmQuotedUnavailableText  = "[quoted content unavailable]"

	maxShareCRMQuotedImages     = 4
	maxShareCRMQuotedRunes      = 500
	maxShareCRMRecentContext    = 10
	maxShareCRMRecentItemRunes  = 500
)

// botMessageData is the Gateway v1.2+ message event payload (data field).
type botMessageData struct {
	MessageID       string            `json:"message_id"`
	ChatID          string            `json:"chat_id"`
	ChatType        string            `json:"chat_type"`
	From            botSender         `json:"from"`
	Text            string            `json:"text"`
	Date            int64             `json:"date"`
	Message         *botTextMessage   `json:"message"`
	Timestamp       int64             `json:"timestamp"`
	Env             int               `json:"env"`
	EA              string            `json:"ea"`
	SessionID       string            `json:"session_id"`
	ParentSessionID *string           `json:"parent_session_id"`
	BotFullID       string            `json:"bot_full_id"`
	MessageType     string            `json:"message_type"`
	ReplyMessageID  *int64            `json:"reply_message_id"`
	Quoted          *botQuotedMessage `json:"quoted"`
	HistoryMessages []historyMsg      `json:"history_messages"`
}

type botSender struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type botTextMessage struct {
	Type    string        `json:"type"`
	Content string        `json:"content"`
	Images  []botImageRef `json:"images"`
}

type botImageRef struct {
	URL      string `json:"url"`
	Filename string `json:"filename"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Size     int64  `json:"size"`
}

// botQuotedMessage represents Gateway v1.5.0+ data.quoted (bot-api.md §6.3.1).
type botQuotedMessage struct {
	MessageID         string        `json:"message_id"`
	SenderID          string        `json:"sender_id"`
	FullSenderID      string        `json:"full_sender_id"`
	TimestampMS       *int64        `json:"timestamp_ms"`
	MessageType       string        `json:"message_type"`
	Text              string        `json:"text"`
	Images            []botImageRef `json:"images"`
	ImagesTotal       int           `json:"images_total"`
	ImagesUnavailable bool          `json:"images_unavailable"`
	Missing           bool          `json:"missing"`
}

type historyMsg struct {
	MessageID        string `json:"message_id"`
	MessageType      string `json:"message_type"`
	SenderID         string `json:"sender_id"`
	FullSenderID     string `json:"full_sender_id"`
	Content          string `json:"content"`
	MessageTimestamp int64  `json:"message_timestamp"`
}

// sharecrmInboundImage records a downloadable inbound image (own or quoted)
// together with its exact inline marker metadata in the normalized message body.
type sharecrmInboundImage struct {
	botImageRef
	InlinePlaceholder string `json:"inline_placeholder,omitempty"`
	InlineIndex       int    `json:"inline_index,omitempty"`
	InlineIDOnly      bool   `json:"inline_id_only,omitempty"`
	// segOffset is the byte offset of this image's placeholder inside its own
	// segment (quotedBlock or ownBody), used to compute InlineIndex accurately.
	segOffset int
}

// sharecrmRawEvent carries platform-only fields in InboundMessage.Raw.
type sharecrmRawEvent struct {
	AppID          string                 `json:"app_id"`
	BotFullID      string                 `json:"bot_full_id,omitempty"`
	SessionID      string                 `json:"session_id,omitempty"`
	ReplyMessageID *int64                 `json:"reply_message_id,omitempty"`
	History        []historyMsg           `json:"history_messages,omitempty"`
	EA             string                 `json:"ea,omitempty"`
	Images         []sharecrmInboundImage `json:"images,omitempty"`
}

// inboundFromEvent normalizes a Gateway message into channel.InboundMessage.
// appID is stamped by the receiving connection (routing key). ok=false for
// events that must not reach the engine (no sender / no chat).
//
// Group messages that reach the bot have already been @-filtered by the
// ShareCRM / 企信 side, so AddressedToBot is true for both direct and group.
func inboundFromEvent(data *botMessageData, appID, botFullID string) (channel.InboundMessage, bool) {
	if data == nil {
		return channel.InboundMessage{}, false
	}
	senderID := normalizeSenderID(data.From.ID, data.EA)
	if senderID == "" || strings.TrimSpace(data.ChatID) == "" {
		return channel.InboundMessage{}, false
	}

	chatType := channel.ChatTypeP2P
	if strings.EqualFold(strings.TrimSpace(data.ChatType), "group") {
		chatType = channel.ChatTypeGroup
	}
	resolvedBotFullID := firstNonEmpty(data.BotFullID, botFullID)

	caption := extractOwnCaption(data)
	// Strip leading @bot mentions in group text before placeholders or control
	// parsing, so /issue, /new, /clear, and /help keep the user's words.
	if chatType == channel.ChatTypeGroup {
		caption = stripLeadingMention(caption, resolvedBotFullID)
	}

	ownImages := collectOwnImages(data)
	ownBody := joinNonEmpty("\n", caption, inboundImagePlaceholders(len(ownImages)))
	if ownBody == "" {
		ownBody = unavailableOwnBody(data)
	}

	quotedBlock, quotedImages := renderQuotedContext(data.Quoted)
	hasSelectedContext := data.Quoted != nil && quotedBlock != ""

	commandText := caption
	forceFresh := false
	isControlOrSpecial := false
	hasExtraContent := len(ownImages) > 0 || hasSelectedContext

	if control, ok := engine.ParseControlCommand(commandText); ok {
		isControlOrSpecial = true
		switch control.Kind {
		case engine.ControlCommandNewChat:
			if hasExtraContent {
				ownBody = joinNonEmpty("\n", control.Body, inboundImagePlaceholders(len(ownImages)))
			}
		case engine.ControlCommandFreshSession:
			if control.Body != "" || hasExtraContent {
				forceFresh = true
				ownBody = joinNonEmpty("\n", control.Body, inboundImagePlaceholders(len(ownImages)))
				if control.Body == "" {
					// Media- or quote-bearing `/clear` is a real turn. ForceFresh
					// carries the already-consumed directive so Router does not
					// take the bare pending-fresh path.
					commandText = firstNonEmpty(ownBody, quotedBlock)
				}
			}
		}
	} else if engine.IsHelpCommand(commandText) {
		isControlOrSpecial = true
	} else if _, ok := engine.ParseIssueCommand(commandText); ok {
		isControlOrSpecial = true
	}

	assignOwnImageOffsets(ownBody, ownImages)

	var recentBlock string
	if chatType == channel.ChatTypeGroup && !isControlOrSpecial {
		quotedMsgID := ""
		if data.Quoted != nil {
			quotedMsgID = strings.TrimSpace(data.Quoted.MessageID)
		}
		recentBlock = renderRecentContextBlock(data.HistoryMessages, data.MessageID, quotedMsgID, data.EA, resolvedBotFullID)
	}

	// Title-protection invariant (engine/router.go:216-227): an enriching adapter
	// that leaves CommandText empty gets the fallback Text, which would turn
	// quoted or recent history into the Chat title. Keep CommandText == "" only
	// for an un-enriched pure image.
	if commandText == "" && (quotedBlock != "" || recentBlock != "") {
		commandText = ownBody
	}

	finalText, indexedImages := composeInboundTextAndImages(recentBlock, quotedBlock, ownBody, quotedImages, ownImages)

	msgID := strings.TrimSpace(data.MessageID)
	raw := sharecrmRawEvent{
		AppID:          appID,
		BotFullID:      resolvedBotFullID,
		SessionID:      data.SessionID,
		ReplyMessageID: data.ReplyMessageID,
		History:        data.HistoryMessages,
		EA:             data.EA,
		Images:         indexedImages,
	}
	rawJSON, _ := json.Marshal(raw)

	msgType := channel.MsgTypeText
	if caption == "" && len(indexedImages) > 0 {
		msgType = channel.MsgTypeImage
	}

	msg := channel.InboundMessage{
		EventID:            msgID,
		MessageID:          msgID,
		AddressedToBot:     true,
		Type:               msgType,
		Text:               finalText,
		CommandText:        commandText,
		HasSelectedContext: hasSelectedContext,
		ForceFresh:         forceFresh,
		Source: channel.Source{
			ChannelType: TypeShareCRM,
			ChatID:      data.ChatID,
			ChatType:    chatType,
			SenderID:    senderID,
		},
		Raw: rawJSON,
	}
	if replyTo := inboundReplyCtx(data); replyTo != nil {
		msg.ReplyTo = replyTo
	}
	return msg, true
}

func inboundReplyCtx(data *botMessageData) *channel.ReplyCtx {
	if data.ReplyMessageID != nil && *data.ReplyMessageID > 0 {
		return &channel.ReplyCtx{MessageID: strconv.FormatInt(*data.ReplyMessageID, 10)}
	}
	if data.Quoted != nil && strings.TrimSpace(data.Quoted.MessageID) != "" {
		return &channel.ReplyCtx{MessageID: strings.TrimSpace(data.Quoted.MessageID)}
	}
	return nil
}

// extractOwnCaption returns the sender's own text caption. When Gateway v1.2+
// provides data.Message, message.content is authoritative so pure-image
// messages (where data.Text carries "[image] https://.../Sign?...") never leak
// signed bearer URLs into chat transcripts or CommandText.
func extractOwnCaption(data *botMessageData) string {
	if data == nil {
		return ""
	}
	if data.Message != nil && (strings.TrimSpace(data.Message.Type) != "" || len(data.Message.Images) > 0 || strings.TrimSpace(data.Message.Content) != "") {
		return strings.TrimSpace(data.Message.Content)
	}
	return strings.TrimSpace(data.Text)
}

func unavailableOwnBody(data *botMessageData) string {
	if data == nil {
		return ""
	}
	if data.Message != nil && strings.EqualFold(strings.TrimSpace(data.Message.Type), "image") {
		return "[Image unavailable]"
	}
	switch strings.ToUpper(strings.TrimSpace(data.MessageType)) {
	case "I":
		return "[Image unavailable]"
	case "D":
		return "[File unavailable]"
	default:
		return ""
	}
}

func collectOwnImages(data *botMessageData) []sharecrmInboundImage {
	if data == nil || data.Message == nil {
		return nil
	}
	var out []sharecrmInboundImage
	for _, image := range data.Message.Images {
		u := strings.TrimSpace(image.URL)
		if u == "" {
			continue
		}
		name := strings.TrimSpace(image.Filename)
		if name == "" {
			name = "image"
		}
		out = append(out, sharecrmInboundImage{
			botImageRef: botImageRef{
				URL:      u,
				Filename: name,
				Width:    image.Width,
				Height:   image.Height,
				Size:     image.Size,
			},
			InlinePlaceholder: sharecrmImagePlaceholder,
		})
	}
	return out
}

func renderQuotedContext(q *botQuotedMessage) (string, []sharecrmInboundImage) {
	if q == nil {
		return "", nil
	}
	var bodyBuf strings.Builder
	appendLine := func(line string) int {
		var offset int
		if bodyBuf.Len() == 0 {
			offset = len("> ")
		} else {
			offset = len(channel.FormatQuotedMessage("", bodyBuf.String())) + len("\n> ")
			bodyBuf.WriteByte('\n')
		}
		bodyBuf.WriteString(line)
		return offset
	}

	quotedText := strings.TrimSpace(strings.ReplaceAll(q.Text, "\r\n", "\n"))
	if quotedText != "" {
		appendLine(truncateRunes(quotedText, maxShareCRMQuotedRunes))
	} else if strings.EqualFold(strings.TrimSpace(q.MessageType), "D") && len(q.Images) == 0 && !q.ImagesUnavailable && !q.Missing {
		appendLine("[File unavailable]")
	}

	var images []sharecrmInboundImage
	limit := len(q.Images)
	if limit > maxShareCRMQuotedImages {
		limit = maxShareCRMQuotedImages
	}
	for _, img := range q.Images[:limit] {
		offset := appendLine(sharecrmQuotedImagePlaceholder)
		u := strings.TrimSpace(img.URL)
		if u == "" {
			continue
		}
		name := strings.TrimSpace(img.Filename)
		if name == "" {
			name = "image"
		}
		images = append(images, sharecrmInboundImage{
			botImageRef: botImageRef{
				URL:      u,
				Filename: name,
				Width:    img.Width,
				Height:   img.Height,
				Size:     img.Size,
			},
			InlinePlaceholder: sharecrmQuotedImagePlaceholder,
			InlineIDOnly:      true,
			segOffset:         offset,
		})
	}

	omitted := q.ImagesTotal - limit
	if omitted < 0 {
		omitted = 0
	}
	if omitted > 0 {
		if limit > 0 {
			appendLine(fmt.Sprintf("[%d more image(s) unavailable]", omitted))
		} else {
			appendLine(fmt.Sprintf("[%d image(s) unavailable]", omitted))
		}
	} else if q.ImagesUnavailable && limit == 0 {
		appendLine(sharecrmQuotedImagePlaceholder)
	}

	body := bodyBuf.String()
	if strings.TrimSpace(body) == "" {
		body = sharecrmQuotedUnavailableText
	}
	// Do not pass opaque sender IDs (E.fs.7001) as display names — DingTalk
	// follows the same rule so unknown authors aren't fabricated.
	return channel.FormatQuotedMessage("", body), images
}

func assignOwnImageOffsets(ownBody string, ownImages []sharecrmInboundImage) {
	if len(ownImages) == 0 {
		return
	}
	// Own placeholders are always appended as a trailing block of N lines.
	tail := inboundImagePlaceholders(len(ownImages))
	start := len(ownBody) - len(tail)
	if start < 0 {
		start = 0
	}
	step := len(sharecrmImagePlaceholder) + 1 // placeholder + '\n'
	for i := range ownImages {
		ownImages[i].segOffset = start + i*step
	}
}

func renderRecentContextBlock(history []historyMsg, currentMsgID, quotedMsgID, ea, botFullID string) string {
	if len(history) == 0 {
		return ""
	}
	currentMsgID = strings.TrimSpace(currentMsgID)
	quotedMsgID = strings.TrimSpace(quotedMsgID)

	type item struct {
		msg   historyMsg
		order int
	}
	filtered := make([]item, 0, len(history))
	for i, h := range history {
		id := strings.TrimSpace(h.MessageID)
		if id != "" && (id == currentMsgID || id == quotedMsgID) {
			continue
		}
		text := historyItemText(h)
		if text == "" {
			continue
		}
		h.Content = text
		filtered = append(filtered, item{msg: h, order: i})
	}
	if len(filtered) == 0 {
		return ""
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		ti, tj := filtered[i].msg.MessageTimestamp, filtered[j].msg.MessageTimestamp
		if ti != tj {
			return ti < tj
		}
		return filtered[i].order < filtered[j].order
	})
	if len(filtered) > maxShareCRMRecentContext {
		filtered = filtered[len(filtered)-maxShareCRMRecentContext:]
	}

	userLabels := make(map[string]string)
	nextUser := 0
	lines := make([]string, 0, len(filtered))
	for _, entry := range filtered {
		speaker := historySpeakerLabel(entry.msg, ea, botFullID, userLabels, &nextUser)
		lines = append(lines, fmt.Sprintf("[%s]: %s", speaker, entry.msg.Content))
	}
	return fmt.Sprintf("<recent_context count=\"%d\">\n%s\n</recent_context>", len(lines), strings.Join(lines, "\n"))
}

func historyItemText(h historyMsg) string {
	content := strings.TrimSpace(h.Content)
	if content != "" {
		return truncateRunes(content, maxShareCRMRecentItemRunes)
	}
	switch strings.ToUpper(strings.TrimSpace(h.MessageType)) {
	case "I":
		return "[Image]"
	case "D":
		return "[File]"
	default:
		return ""
	}
}

func historySpeakerLabel(h historyMsg, ea, botFullID string, labels map[string]string, nextUser *int) string {
	id := strings.TrimSpace(h.FullSenderID)
	if id == "" {
		id = normalizeSenderID(h.SenderID, ea)
	}
	if id != "" && botFullID != "" && strings.EqualFold(id, botFullID) {
		return "Bot"
	}
	if id == "" {
		*nextUser++
		return fmt.Sprintf("User %d", *nextUser)
	}
	if label, ok := labels[id]; ok {
		return label
	}
	*nextUser++
	label := fmt.Sprintf("User %d", *nextUser)
	labels[id] = label
	return label
}

// composeInboundTextAndImages joins <recent_context>, quotedBlock, and ownBody,
// then computes each downloadable image's InlineIndex against its exact byte
// position in the final composed text so literal markers in history or prose
// never shift attachments out of alignment.
func composeInboundTextAndImages(recentBlock, quotedBlock, ownBody string, quotedImages, ownImages []sharecrmInboundImage) (string, []sharecrmInboundImage) {
	type segment struct {
		text   string
		images []sharecrmInboundImage
	}
	var segments []segment
	if recentBlock != "" {
		segments = append(segments, segment{text: recentBlock})
	}
	if quotedBlock != "" {
		segments = append(segments, segment{text: quotedBlock, images: quotedImages})
	}
	if ownBody != "" {
		segments = append(segments, segment{text: ownBody, images: ownImages})
	}
	if len(segments) == 0 {
		return "", nil
	}

	var b strings.Builder
	totalImgs := len(quotedImages) + len(ownImages)
	indexed := make([]sharecrmInboundImage, 0, totalImgs)

	for i, seg := range segments {
		if i > 0 {
			b.WriteString("\n\n")
		}
		segStart := b.Len()
		b.WriteString(seg.text)

		if len(seg.images) > 0 {
			for _, img := range seg.images {
				marker := img.InlinePlaceholder
				if marker == "" {
					marker = sharecrmImagePlaceholder
				}
				absPos := segStart + img.segOffset
				if absPos > b.Len() {
					absPos = b.Len()
				}
				img.InlineIndex = strings.Count(b.String()[:absPos], marker)
				indexed = append(indexed, img)
			}
		}
	}
	return b.String(), indexed
}

// normalizeSenderID prefers the full E.{ea}.{id} form used as the binding key.
func normalizeSenderID(rawID, ea string) string {
	id := strings.TrimSpace(rawID)
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, "E.") {
		return id
	}
	ea = strings.TrimSpace(ea)
	if ea != "" {
		return "E." + ea + "." + id
	}
	return id
}

// stripLeadingMention strips one or more leading @bot mentions (full ID or
// suffix) when followed by whitespace, punctuation, or end-of-string.
func stripLeadingMention(text, botFullID string) string {
	normalized := strings.TrimSpace(text)
	if normalized == "" || botFullID == "" {
		return normalized
	}
	candidates := []string{botFullID}
	if i := strings.LastIndex(botFullID, "."); i >= 0 && i+1 < len(botFullID) {
		candidates = append(candidates, botFullID[i+1:])
	}

	for {
		matched := false
		for _, c := range candidates {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			mention := "@" + c
			if len(normalized) < len(mention) {
				continue
			}
			if !strings.EqualFold(normalized[:len(mention)], mention) {
				continue
			}
			rest := normalized[len(mention):]
			if rest != "" {
				r, _ := utf8.DecodeRuneInString(rest)
				if !isMentionBoundaryRune(r) {
					continue
				}
			}
			rest = strings.TrimLeftFunc(rest, isMentionSeparatorRune)
			normalized = strings.TrimSpace(rest)
			matched = true
			break
		}
		if !matched || normalized == "" {
			break
		}
	}
	return normalized
}

func isMentionBoundaryRune(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(",:：，-", r)
}

func isMentionSeparatorRune(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(",:：，-", r)
}

func inboundImagePlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	parts := make([]string, n)
	for i := range parts {
		parts[i] = sharecrmImagePlaceholder
	}
	return strings.Join(parts, "\n")
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return strings.Join(out, sep)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
