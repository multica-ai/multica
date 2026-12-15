package dingtalk

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// maxChatRecordEntries bounds how many entries of one merged chat history
// reach the agent. The Lark adapter uses the same number for merged forwards.
const maxChatRecordEntries = 100

// chatRecordContent is the content of msgtype=chatRecord (a merged forward).
// Both fields normally arrive as JSON strings that contain a JSON array.
type chatRecordContent struct {
	ChatRecord json.RawMessage `json:"chatRecord"`
	Summary    json.RawMessage `json:"summary"`
}

// chatRecordEntry is one message of a merged history. Entries carry no sender
// name. DingTalk erases standalone pictures, voice messages, videos and files
// to {"msgType":"unknownMsgType"}.
type chatRecordEntry struct {
	SenderId string            `json:"senderId"`
	MsgType  string            `json:"msgType"`
	Content  json.RawMessage   `json:"content"`
	RichText []json.RawMessage `json:"richText"`
}

// renderDingTalkChatRecord renders a merged history as a transcript in the
// order DingTalk lists its entries. The text is historical: no mention is
// removed and nothing in it is parsed as a command.
func renderDingTalkChatRecord(content json.RawMessage) (string, []dingtalkMediaResource) {
	var wire chatRecordContent
	var raws []json.RawMessage
	if json.Unmarshal(content, &wire) != nil || !decodeDingTalkEmbeddedJSON(wire.ChatRecord, &raws) || len(raws) == 0 {
		return dingtalkRecordUnavailable, nil
	}
	var summary []string
	if !decodeDingTalkEmbeddedJSON(wire.Summary, &summary) {
		summary = nil
	}

	hidden := 0
	if len(raws) > maxChatRecordEntries {
		hidden = len(raws) - maxChatRecordEntries
		raws = raws[:maxChatRecordEntries]
	}
	entries := make([]chatRecordEntry, len(raws))
	for i, raw := range raws {
		if json.Unmarshal(raw, &entries[i]) != nil {
			// One unreadable entry does not hide its neighbours.
			entries[i] = chatRecordEntry{}
		}
	}
	names := matchChatRecordSenders(entries, summary)

	var (
		text  string
		media []dingtalkMediaResource
	)
	for i, entry := range entries {
		body, entryMedia := renderChatRecordEntry(entry)
		prefix := text
		if i > 0 {
			prefix += "\n\n"
		}
		if names[i] != "" {
			prefix += names[i] + ": "
		}
		shiftDingTalkMedia(entryMedia, prefix)
		media = append(media, entryMedia...)
		text = prefix + body
	}
	if hidden > 0 {
		text += fmt.Sprintf("\n\n[%d more messages not shown]", hidden)
	}
	return text, media
}

func renderChatRecordEntry(entry chatRecordEntry) (string, []dingtalkMediaResource) {
	switch entry.MsgType {
	case "text":
		var text string
		if json.Unmarshal(entry.Content, &text) != nil || strings.TrimSpace(text) == "" {
			return dingtalkNotProvided, nil
		}
		return strings.TrimSpace(text), nil
	case "richText":
		var body dingtalkBody
		for _, node := range entry.RichText {
			var item richTextItem
			_ = item.unmarshalJSON(node, true)
			body.writeText(item.Text)
			if item.Type != "picture" && item.DownloadCode == "" {
				continue
			}
			if item.DownloadCode == "" {
				body.writeUnavailable("[Image unavailable]")
				continue
			}
			body.writeMarker(channel.MsgTypeImage, item.DownloadCode, "")
		}
		text, media := body.result()
		if text == "" {
			return dingtalkNotProvided, nil
		}
		return text, media
	default:
		return dingtalkNotProvided, nil
	}
}

// matchChatRecordSenders returns one display name per entry, "" when unknown.
// summary lists only the text entries, in order, as "name:text". A line that
// does not end with the entry's text leaves that entry unnamed and is not
// consumed, so one mismatch cannot shift every later name. A name found for a
// sender is then given to that sender's other entries.
func matchChatRecordSenders(entries []chatRecordEntry, summary []string) []string {
	names := make([]string, len(entries))
	bySender := map[string]string{}
	next := 0
	for i, entry := range entries {
		if next >= len(summary) || entry.MsgType != "text" {
			continue
		}
		var text string
		if json.Unmarshal(entry.Content, &text) != nil {
			continue
		}
		suffix := ":" + text
		line := summary[next]
		name := strings.TrimSpace(strings.TrimSuffix(line, suffix))
		if !strings.HasSuffix(line, suffix) || name == "" {
			continue
		}
		next++
		names[i] = dingTalkPlainLabel(name)
		if entry.SenderId != "" {
			if _, seen := bySender[entry.SenderId]; !seen {
				bySender[entry.SenderId] = names[i]
			}
		}
	}
	for i, entry := range entries {
		if names[i] == "" && entry.SenderId != "" {
			names[i] = bySender[entry.SenderId]
		}
	}
	return names
}

// renderDingTalkQuotedChatRecord renders a quoted merged history. A quote
// carries only the history's title and a text summary, never its entries.
func renderDingTalkQuotedChatRecord(content botCallbackRepliedContent) string {
	lines := []string{"[Chat history]"}
	if title := strings.TrimSpace(content.Title); title != "" {
		lines[0] = "[Chat history: " + dingTalkPlainLabel(dingTalkReadableQuotedText(title)) + "]"
	}
	for _, line := range dingTalkSummaryLines(content.Summary) {
		lines = append(lines, dingTalkReadableQuotedText(line))
	}
	return strings.Join(lines, "\n")
}
