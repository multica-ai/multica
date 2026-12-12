package telegram

import (
	"encoding/json"
	"strings"
)

// richMessage is a rich message's content as Markdown. Telegram sends one as a
// tree of blocks, and leaves the message's text empty.
type richMessage string

// UnmarshalJSON never fails: an error here would fail the whole batch of
// updates, again on every retry. Like the types below, it keeps what it can
// read and skips the rest.
func (r *richMessage) UnmarshalJSON(data []byte) error {
	var raw struct {
		Blocks []richBlock `json:"blocks"`
	}
	_ = json.Unmarshal(data, &raw)
	*r = richMessage(joinBlocks(raw.Blocks))
	return nil
}

// useRichText gives a rich message, and one it replies to, the text a plain
// message has, so everything that reads a message's text covers it.
func (m *Message) useRichText() {
	for ; m != nil; m = m.ReplyToMessage {
		if m.Text == "" {
			m.Text = string(m.RichMessage)
		}
	}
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
			indent := "\n" + strings.Repeat(" ", len(mark)+1)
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
	if body == "" && raw.Type != "" {
		// A photo or another file, a map, or a kind this version does not know.
		body = "[" + raw.Type + "]"
	}
	*b = richBlock(joinBlocks([]richBlock{richBlock(body), richBlock(raw.Caption)}))
	return nil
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
		*t = richText(text)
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
	if raw.URL != "" && raw.URL != out {
		out += " (" + raw.URL + ")"
	}
	*t = richText(joinBlocks([]richBlock{richBlock(out), richBlock(raw.Credit)}))
	return nil
}
