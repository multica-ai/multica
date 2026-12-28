package dingtalk

import (
	"encoding/json"
	"net/url"
	"strings"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// dingtalkBody accumulates agent-visible text together with the media whose
// markers it contains. A marker's InlineIndex is the number of occurrences of
// the same marker already in the text, user-typed ones included.
type dingtalkBody struct {
	text  strings.Builder
	media []dingtalkMediaResource
	// endLine is set after an unavailable marker: text that follows starts on
	// a new line.
	endLine bool
}

func (b *dingtalkBody) writeText(s string) {
	if s == "" {
		return
	}
	if b.endLine && !strings.HasPrefix(s, "\n") {
		b.text.WriteByte('\n')
	}
	b.endLine = false
	b.text.WriteString(s)
}

// writeMarker writes the kind's marker on its own line and records the
// resource it stands for.
func (b *dingtalkBody) writeMarker(kind channel.MsgType, ref, name string) {
	res := dingtalkMediaResource{Ref: ref, Name: name}
	if kind != channel.MsgTypeImage {
		res.Kind = kind
	}
	if b.text.Len() > 0 {
		b.text.WriteByte('\n')
	}
	res.InlineIndex = strings.Count(b.text.String(), res.placeholder())
	b.text.WriteString(res.placeholder() + "\n")
	b.media = append(b.media, res)
	b.endLine = false
}

// writeUnavailable writes a marker for media that has no download reference.
// It starts on its own line and carries no resource.
func (b *dingtalkBody) writeUnavailable(marker string) {
	if b.text.Len() > 0 && !strings.HasSuffix(b.text.String(), "\n") {
		b.text.WriteByte('\n')
	}
	b.text.WriteString(marker)
	b.endLine = true
}

// result returns the trimmed text. Trimming removes only whitespace, so no
// marker occurrence moves.
func (b *dingtalkBody) result() (string, []dingtalkMediaResource) {
	return strings.TrimSpace(b.text.String()), b.media
}

// renderDingTalkRichText lays out the sender's own rich-text items in send
// order. A picture without a downloadCode gets an unavailable marker and no
// resource.
func renderDingTalkRichText(items []richTextItem) (string, []dingtalkMediaResource) {
	var body dingtalkBody
	for _, item := range items {
		// One item may carry both a text run and a picture: text first.
		body.writeText(item.Text)
		switch {
		case item.DownloadCode != "":
			body.writeMarker(channel.MsgTypeImage, item.DownloadCode, "")
		case item.Type == "picture":
			body.writeUnavailable("[Image unavailable]")
		}
	}
	return body.result()
}

// shiftDingTalkMedia re-indexes media for a body that now has prefix in front
// of it: each resource moves by the occurrences of its own marker in prefix.
func shiftDingTalkMedia(media []dingtalkMediaResource, prefix string) {
	for i := range media {
		media[i].InlineIndex += strings.Count(prefix, media[i].placeholder())
	}
}

// formatDingTalkQuote renders body as a blockquote with an optional bold
// heading and re-indexes media for whatever the heading put in front.
func formatDingTalkQuote(heading, body string, media []dingtalkMediaResource) string {
	block := channel.FormatQuotedMessage(heading, body)
	shiftDingTalkMedia(media, strings.TrimSuffix(block, channel.FormatQuotedMessage("", body)))
	return block
}

// dingTalkContextBlock renders sender-selected content (a forward, a merged
// chat history, a card) as a labelled blockquote and returns media re-indexed
// for the block.
func dingTalkContextBlock(label, body string, media []dingtalkMediaResource) (string, []dingtalkMediaResource) {
	return formatDingTalkQuote(label, body, media), media
}

// dingTalkSelectedLabel names the kind of selected context a callback is, or
// returns "" when the message is the sender's own input.
func dingTalkSelectedLabel(data *botCallbackData) string {
	switch data.Msgtype {
	case "chatRecord":
		return labelForwardedHistory
	case "interactiveCard":
		if data.IsForwardMsg {
			return labelForwardedCard
		}
		return labelSharedCard
	}
	if data.IsForwardMsg {
		return labelForwardedMessage
	}
	return ""
}

// applyDingTalkSelectedContext turns the message's own body into labelled
// context. CommandText starts with the label, so nothing inside forwarded
// content can be read as a command, and the chat title still describes it.
func applyDingTalkSelectedContext(msg *channel.InboundMessage, raw *dingtalkRawEvent, label string) {
	own := strings.TrimSpace(msg.Text)
	if own == "" {
		own = "[quoted content unavailable]"
	}
	msg.Text, raw.Media = dingTalkContextBlock(label, own, raw.Media)
	msg.CommandText = label + ": " + own
	msg.HasSelectedContext = true
	msg.ForceFresh = false
}

// dingTalkContentStrings reads the string-valued keys of a content object.
// A missing object, a missing key or a value of another type reads as "".
func dingTalkContentStrings(content json.RawMessage, keys ...string) []string {
	values := make([]string, len(keys))
	var fields map[string]json.RawMessage
	if json.Unmarshal(content, &fields) != nil {
		return values
	}
	for i, key := range keys {
		_ = json.Unmarshal(fields[key], &values[i])
	}
	return values
}

func renderDingTalkFile(downloadCode, fileName string) (string, []dingtalkMediaResource) {
	name := cleanDingTalkFilename(fileName)
	if strings.TrimSpace(downloadCode) == "" {
		if name == "" {
			return "[File unavailable]", nil
		}
		return "[File unavailable: " + dingTalkDisplayName(name) + "]", nil
	}
	var body dingtalkBody
	body.writeMarker(channel.MsgTypeFile, downloadCode, name)
	return body.result()
}

// renderDingTalkAudio puts the marker on the first line, so a transcript can
// never be read as a command.
func renderDingTalkAudio(downloadCode, recognition string) (string, []dingtalkMediaResource) {
	var body dingtalkBody
	if strings.TrimSpace(downloadCode) == "" {
		body.writeText("[Audio unavailable]\n")
	} else {
		body.writeMarker(channel.MsgTypeAudio, downloadCode, "")
	}
	if recognition = strings.TrimSpace(recognition); recognition != "" {
		body.writeText(dingtalkTranscriptPrefix + recognition)
	}
	return body.result()
}

func renderDingTalkVideo(downloadCode string) (string, []dingtalkMediaResource) {
	if strings.TrimSpace(downloadCode) == "" {
		return "[Video unavailable]", nil
	}
	var body dingtalkBody
	body.writeMarker(channel.MsgTypeVideo, downloadCode, "")
	return body.result()
}

// renderDingTalkCard returns a shared card's link. DingTalk delivers nothing
// else of a live card to a bot.
func renderDingTalkCard(content json.RawMessage) string {
	link := strings.TrimSpace(dingTalkContentStrings(content, "biz_custom_action_url")[0])
	if link == "" || strings.ContainsAny(link, " \t\r\n") {
		return dingtalkCardNotProvided
	}
	parsed, err := url.Parse(link)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return dingtalkCardNotProvided
	}
	return link
}

// dingTalkPlainLabel makes provider text safe to write inside a bracketed
// marker or next to one: it can never add a marker occurrence.
func dingTalkPlainLabel(value string) string {
	return strings.NewReplacer("[", "(", "]", ")").Replace(value)
}

// dingTalkDisplayName is a file name as written into the body as plain text.
func dingTalkDisplayName(name string) string {
	return dingTalkPlainLabel(cleanDingTalkFilename(name))
}

// dingTalkSummaryLines splits a chat-history summary, which is either a JSON
// array of lines or one newline-separated string.
func dingTalkSummaryLines(summary string) []string {
	var lines []string
	if json.Unmarshal([]byte(summary), &lines) != nil {
		lines = strings.Split(summary, "\n")
	}
	out := lines[:0]
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// decodeDingTalkEmbeddedJSON decodes a value DingTalk may deliver either as
// JSON or as a JSON string that contains JSON.
func decodeDingTalkEmbeddedJSON(raw json.RawMessage, out any) bool {
	var embedded string
	if json.Unmarshal(raw, &embedded) == nil {
		return json.Unmarshal([]byte(embedded), out) == nil
	}
	return json.Unmarshal(raw, out) == nil
}
