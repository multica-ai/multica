package lark

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// larkFetchTypeBotImage marks a context image whose key came from an
// interactive card this app sent. Feishu's message-resource endpoint rejects
// card messages (234043), so these keys download through
// GET /open-apis/im/v1/images/{image_key} instead, which only serves images
// the same app uploaded with image_type=message.
const larkFetchTypeBotImage = "bot_image"

// cardMarkdownImage matches the `![label](img_…)` spans mixedMediaMarkdown
// writes into a reply card once an image upload lands. Only Feishu image keys
// match; URL images were already degraded to links before the card was sent.
var cardMarkdownImage = regexp.MustCompile(`!\[((?:\\.|[^\\\]])*)\]\((img_[A-Za-z0-9_-]+)\)`)

var cardMarkdownLabelEscape = regexp.MustCompile(`\\(.)`)

// flattenCardContent renders an interactive card's body.content as plain text,
// one line per text element, in card order. GetMessage asks for
// card_msg_content_type=user_card_content, so a card normally arrives as the
// JSON its sender posted (schema 1.0 or 2.0); the receive-event shape — a
// title plus post-like span paragraphs — is handled too. image renders each
// embedded image key with its label (possibly empty). Returns "" when the card
// holds nothing readable, so the caller can keep its placeholder.
func flattenCardContent(raw string, image func(key, label string) string) string {
	if raw == "" {
		return ""
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	root, err := decodeOrderedJSON(dec)
	if err != nil {
		return ""
	}
	obj, ok := root.(cardObject)
	if !ok {
		return ""
	}
	f := &cardFlattener{image: image}
	if title, ok := obj.get("title").(string); ok {
		f.add(title)
	}
	f.walk(obj)
	return strings.Join(f.lines, "\n")
}

type cardField struct {
	key string
	val any
}

// cardObject keeps a JSON object's fields in source order: Go maps would
// shuffle the card's elements and with them the rendered reading order.
type cardObject []cardField

func (o cardObject) get(key string) any {
	for _, f := range o {
		if f.key == key {
			return f.val
		}
	}
	return nil
}

func (o cardObject) str(key string) string {
	s, _ := o.get(key).(string)
	return s
}

func decodeOrderedJSON(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	switch delim {
	case '{':
		var obj cardObject
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, _ := keyTok.(string)
			val, err := decodeOrderedJSON(dec)
			if err != nil {
				return nil, err
			}
			obj = append(obj, cardField{key: key, val: val})
		}
		_, err = dec.Token()
		return obj, err
	case '[':
		var arr []any
		for dec.More() {
			val, err := decodeOrderedJSON(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, val)
		}
		_, err = dec.Token()
		return arr, err
	}
	return nil, nil
}

type cardFlattener struct {
	lines []string
	image func(key, label string) string
}

func (f *cardFlattener) add(line string) {
	if line = strings.TrimSpace(line); line != "" {
		f.lines = append(f.lines, line)
	}
}

func (f *cardFlattener) walk(v any) {
	switch n := v.(type) {
	case cardObject:
		f.walkObject(n)
	case []any:
		for _, item := range n {
			if para, ok := item.([]any); ok {
				// A nested array is a receive-shape paragraph: its spans read
				// as one space-joined line, like a post paragraph.
				sub := &cardFlattener{image: f.image}
				sub.walk(para)
				f.add(strings.Join(sub.lines, " "))
				continue
			}
			f.walk(item)
		}
	}
}

func (f *cardFlattener) walkObject(o cardObject) {
	switch o.str("tag") {
	case "markdown", "lark_md":
		f.add(f.markdown(o.str("content")))
		return
	case "plain_text":
		f.add(o.str("content"))
		return
	case "text":
		f.add(o.str("text"))
		return
	case "a":
		text, href := o.str("text"), o.str("href")
		if text != "" && href != "" {
			f.add(text + " (" + href + ")")
		} else {
			f.add(text + href)
		}
		return
	case "at":
		if name := o.str("user_name"); name != "" {
			f.add("@" + name)
		}
		return
	case "img", "image":
		if key := firstNonEmpty(o.str("img_key"), o.str("image_key")); key != "" {
			f.add(f.image(key, ""))
		}
		return
	case "hr":
		f.add("---")
		return
	case "button", "overflow", "select_static", "multi_select_static", "select_person",
		"multi_select_person", "date_picker", "picker_time", "picker_datetime", "input", "checker":
		// Controls are affordances, not content the sender wrote.
		return
	}
	for _, field := range o {
		// config carries layout and the push summary; i18n_* and fallback
		// repeat the body for other clients and would duplicate every line.
		if field.key == "config" || field.key == "fallback" || strings.HasPrefix(field.key, "i18n_") {
			continue
		}
		f.walk(field.val)
	}
}

func (f *cardFlattener) markdown(content string) string {
	if !strings.Contains(content, "](img_") {
		return content
	}
	var out bytes.Buffer
	last := 0
	for _, m := range cardMarkdownImage.FindAllStringSubmatchIndex(content, -1) {
		out.WriteString(content[last:m[0]])
		label := cardMarkdownLabelEscape.ReplaceAllString(content[m[2]:m[3]], "$1")
		out.WriteString(f.image(content[m[4]:m[5]], label))
		last = m[1]
	}
	out.WriteString(content[last:])
	return out.String()
}
