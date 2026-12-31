package telegram

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// richMessage is a rich message's content. Telegram sends one as a tree of
// blocks, and leaves the message's text empty; inbound reads it through
// messageText, classifyMessage and mentionsBot.
type richMessage struct {
	// text is the content as Markdown, with the address of each link after
	// its text. Each mention and bot command is wrapped in mentionOpen and
	// mentionClose, so only those are taken out of it; see String.
	text string
	// mentions are the usernames and bot commands it mentions, such as
	// "@my_bot" and "/status@my_bot". Only these address the bot: an address
	// in text that happens to contain "@my_bot" does not.
	mentions []string
}

// UnmarshalJSON never fails: an error here would fail the whole batch of
// updates, again on every retry. Like the types below, it keeps what it can
// read and skips the rest.
func (r *richMessage) UnmarshalJSON(data []byte) error {
	// This runs while a whole batch of updates is decoded, before any of them
	// is dispatched: a panic would lose the batch, and every retry of it.
	defer channel.RecoverPanic(nil, "telegram: decode rich message")
	var raw struct {
		Blocks []richBlock `json:"blocks"`
	}
	_ = json.Unmarshal(data, &raw)
	var tree any
	_ = json.Unmarshal(data, &tree)
	*r = richMessage{text: joinBlocks(raw.Blocks), mentions: richMentions(tree, nil)}
	return nil
}

// mentionOpen and mentionClose wrap a mention or bot command in
// richMessage.text. They are Unicode noncharacters, which are not meant to
// appear in text that is exchanged.
const mentionOpen, mentionClose = "\uFDD0", "\uFDD1"

var mentionMarks = strings.NewReplacer(mentionOpen, "", mentionClose, "")

// String is the content as the agent reads it.
func (r richMessage) String() string {
	return mentionMarks.Replace(r.text)
}

// withoutBotMentions is the content with the bot's mentions and its command
// suffixes taken out. A link or code that contains the username is kept.
func (r richMessage) withoutBotMentions(botUsername string) string {
	if botUsername == "" {
		return r.String()
	}
	var out strings.Builder
	for rest := r.text; ; {
		open := strings.Index(rest, mentionOpen)
		if open < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:open])
		rest = rest[open+len(mentionOpen):]
		end := strings.Index(rest, mentionClose)
		if end < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(removeBotMentions(rest[:end], botUsername))
		rest = rest[end+len(mentionClose):]
	}
	return mentionMarks.Replace(out.String())
}

// richMentions collects the mention and bot command rich texts in a decoded
// rich message.
func richMentions(node any, out []string) []string {
	switch v := node.(type) {
	case []any:
		for _, child := range v {
			out = richMentions(child, out)
		}
	case map[string]any:
		switch v["type"] {
		case "mention":
			if username, _ := v["username"].(string); username != "" {
				out = append(out, "@"+username)
			}
		case "bot_command":
			if command, _ := v["bot_command"].(string); command != "" {
				out = append(out, command)
			}
		}
		for _, child := range v {
			out = richMentions(child, out)
		}
	}
	return out
}

// richBlock is one block as Markdown.
type richBlock string

func (b *richBlock) UnmarshalJSON(data []byte) error {
	var raw struct {
		Type       string      `json:"type"`
		Text       richText    `json:"text"`
		Size       int         `json:"size"`
		Language   string      `json:"language"`
		Expression string      `json:"expression"`
		Summary    richText    `json:"summary"`
		Blocks     []richBlock `json:"blocks"`
		Credit     richText    `json:"credit"`
		Caption    richText    `json:"caption"`
		Items      []struct {
			Label       string      `json:"label"`
			Blocks      []richBlock `json:"blocks"`
			HasCheckbox bool        `json:"has_checkbox"`
			IsChecked   bool        `json:"is_checked"`
		} `json:"items"`
		Cells [][]struct {
			Text richText `json:"text"`
		} `json:"cells"`
	}
	_ = json.Unmarshal(data, &raw)
	body := joinBlocks([]richBlock{richBlock(raw.Summary), richBlock(raw.Text), richBlock(raw.Expression), richBlock(joinBlocks(raw.Blocks))})
	switch raw.Type {
	case "anchor", "buttons":
		return nil
	case "heading", "pre", "blockquote", "expandable_blockquote", "pullquote":
		if strings.TrimSpace(joinBlocks([]richBlock{richBlock(body), richBlock(raw.Credit)})) == "" {
			// Nothing to show; the type alone says nothing to the agent.
			return nil
		}
	}
	switch raw.Type {
	case "heading":
		body = strings.Repeat("#", min(max(raw.Size, 1), 6)) + " " + body
	case "pre":
		body = "```" + raw.Language + "\n" + body + "\n```"
	case "divider":
		body = "---"
	case "blockquote", "expandable_blockquote", "pullquote":
		body = "> " + strings.ReplaceAll(joinBlocks([]richBlock{richBlock(body), richBlock(raw.Credit)}), "\n", "\n> ")
	case "list":
		var items []string
		for _, item := range raw.Items {
			mark := item.Label
			if mark == "" || mark == "•" {
				mark = "-"
			}
			indent := "\n" + strings.Repeat(" ", utf8.RuneCountInString(mark)+1)
			if item.HasCheckbox && item.IsChecked {
				mark += " [x]"
			} else if item.HasCheckbox {
				mark += " [ ]"
			}
			items = append(items, mark+" "+strings.ReplaceAll(joinBlocks(item.Blocks), "\n", indent))
		}
		body = strings.Join(items, "\n")
	case "table":
		var rows []string
		for i, cells := range raw.Cells {
			row, rule := "|", "|"
			for _, cell := range cells {
				text := strings.NewReplacer("\n", " ", "|", `\|`).Replace(string(cell.Text))
				row += " " + text + " |"
				rule += " --- |"
			}
			rows = append(rows, row)
			if i == 0 {
				rows = append(rows, rule)
			}
		}
		*b = richBlock(joinBlocks([]richBlock{richBlock(raw.Caption), richBlock(strings.Join(rows, "\n"))}))
		return nil
	}
	if body == "" && raw.Type != "" && !textBlocks[raw.Type] {
		// A photo or another file, a map, or a kind this version does not know.
		body = "[" + raw.Type + "]"
	}
	*b = richBlock(joinBlocks([]richBlock{richBlock(body), richBlock(raw.Caption)}))
	return nil
}

// textBlocks are the kinds of block that are only text. One with no text it
// can read is left out, as its kind alone tells the agent nothing.
var textBlocks = map[string]bool{
	"paragraph": true, "heading": true, "pre": true, "footer": true, "divider": true,
	"mathematical_expression": true, "list": true, "blockquote": true,
	"expandable_blockquote": true, "pullquote": true, "table": true, "details": true,
	"thinking": true,
}

func joinBlocks(blocks []richBlock) string {
	var out []string
	for _, block := range blocks {
		if strings.TrimSpace(string(block)) != "" {
			out = append(out, string(block))
		}
	}
	return strings.Join(out, "\n\n")
}

// richText is the text inside a block without its styling, as in a plain
// message: a string, a list of rich texts, or an object wrapping one. The
// address of a link follows its text. A block's caption has the same shape.
type richText string

func (t *richText) UnmarshalJSON(data []byte) error {
	var text string
	if json.Unmarshal(data, &text) == nil {
		*t = richText(mentionMarks.Replace(text))
		return nil
	}
	var parts []richText
	if json.Unmarshal(data, &parts) == nil {
		var out strings.Builder
		for _, part := range parts {
			out.WriteString(string(part))
		}
		*t = richText(out.String())
		return nil
	}
	var raw struct {
		Type       string   `json:"type"`
		Text       richText `json:"text"`
		URL        string   `json:"url"`
		Emoji      string   `json:"alternative_text"`
		Expression string   `json:"expression"`
		Credit     richText `json:"credit"`
	}
	_ = json.Unmarshal(data, &raw)
	out := string(raw.Text) + raw.Emoji + raw.Expression
	switch {
	case raw.URL == "" || raw.URL == out:
	case strings.TrimSpace(out) == "":
		out = raw.URL
	default:
		out += " (" + raw.URL + ")"
	}
	if (raw.Type == "mention" || raw.Type == "bot_command") && out != "" {
		out = mentionOpen + out + mentionClose
	}
	if raw.Credit != "" {
		// Only a caption has a credit; it goes on its own line.
		out = joinBlocks([]richBlock{richBlock(out), richBlock(raw.Credit)})
	}
	*t = richText(out)
	return nil
}
