package lark

import (
	"strings"
	"time"
)

const screenshotDirective = "\n[attach-screenshot]"

func takeScreenshotRequest(msg *InboundMessage) bool {
	if msg.ChatType != ChatTypeGroup || !msg.AddressedToBot || msg.ParentID == "" ||
		(msg.MessageType != "text" && msg.MessageType != "post") || msg.Body != msg.CommandBody {
		return false
	}
	body, ok := strings.CutSuffix(strings.TrimSpace(msg.CommandBody), screenshotDirective)
	if !ok || strings.TrimSpace(body) == "" {
		return false
	}
	if msg.MessageType == "post" {
		// Flattening turns code examples into plain text too. Only a text
		// span authored at the end of the post can request an attachment.
		post, err := decodePostContent(msg.Content)
		if err != nil || len(post.Content) == 0 {
			return false
		}
		last := post.Content[len(post.Content)-1]
		if len(last) == 0 {
			return false
		}
		span := last[len(last)-1]
		if span.Tag != "text" || !strings.HasSuffix("\n"+strings.TrimSpace(span.Text), screenshotDirective) {
			return false
		}
	}
	msg.Body = strings.TrimSpace(body)
	msg.CommandBody = msg.Body
	return true
}

// Check adjacency before removing the quoted report and app cards from the
// transcript. A gap at the edge of the fetched window must never imply a match.
func screenshotAfterReport(msg InboundMessage, quoted, recent []LarkMessage) string {
	if len(quoted) != 1 {
		return ""
	}
	report := quoted[0]
	if report.MessageID != msg.ParentID || report.MessageType != "text" || report.Deleted ||
		report.SenderType != "user" || report.SenderID == "" || report.ThreadID != msg.ThreadID {
		return ""
	}
	at := parseLarkMillis(report.CreateTime)
	if at <= 0 {
		return ""
	}
	i := -1
	seen := make(map[string]bool, len(recent))
	for j, item := range recent {
		if item.MessageID == "" || seen[item.MessageID] || parseLarkMillis(item.CreateTime) <= 0 {
			return ""
		}
		seen[item.MessageID] = true
		if item.MessageID == msg.ParentID {
			i = j
		}
	}
	if i < 0 || i+1 >= len(recent) {
		return ""
	}
	m := recent[i]
	if m.Deleted || m.MessageType != report.MessageType || m.SenderType != "user" ||
		m.SenderID != report.SenderID || m.ThreadID != msg.ThreadID || m.CreateTime != report.CreateTime {
		return ""
	}
	image := recent[i+1]
	if image.Deleted || image.MessageID == "" || image.MessageType != "image" || image.SenderType != "user" ||
		image.SenderID != report.SenderID || image.ThreadID != msg.ThreadID ||
		(image.ParentID != "" && image.ParentID != msg.ParentID) {
		return ""
	}
	sent := parseLarkMillis(image.CreateTime)
	if sent <= at || sent-at > (2*time.Minute).Milliseconds() || sent >= parseLarkMillis(msg.CreateTime) ||
		(i > 0 && parseLarkMillis(recent[i-1].CreateTime) == at) ||
		(i+2 < len(recent) && parseLarkMillis(recent[i+2].CreateTime) == sent) {
		return ""
	}
	if len(currentMediaResources(InboundMessage{MessageType: image.MessageType, Content: image.Content})) == 0 {
		return ""
	}
	return image.MessageID
}
