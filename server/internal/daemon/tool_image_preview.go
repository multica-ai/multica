package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	_ "image/gif"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/thumbnail"
)

const (
	// toolImagePreviewBudget bounds the base64 image kept from one tool result.
	// An image cut to toolOutputPreviewBudget is unreadable, so it gets a budget
	// of its own and is reduced to fit instead of being clipped.
	toolImagePreviewBudget = 48 << 10

	// maxToolImageAttempts bounds how many images of one result are tried until
	// one can be shown, because each attempt may decode a large picture.
	maxToolImageAttempts = 4

	// maxToolImageBacklogTime bounds the time spent on images while messages
	// queue behind them. Images after that are omitted: the backend drops
	// messages once its buffer is full, and the end of a run waits only 10s for
	// the queue, so the text behind a burst of screenshots matters more.
	maxToolImageBacklogTime = 2 * time.Second
)

// toolContentBlock is a content block of a tool result. Images come in two
// shapes: Anthropic's {source:{type,media_type,data}}, and the {data,mimeType}
// that MCP, Pi and Oh-My-Pi use.
type toolContentBlock struct {
	Type   string           `json:"type"`
	Text   string           `json:"text,omitempty"`
	Data   string           `json:"data,omitempty"`
	Source *toolImageSource `json:"source,omitempty"`
	// Omitted marks the image block of a preview that could not keep any image.
	Omitted bool `json:"omitted,omitempty"`
}

type toolImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// imageData returns the block's inline base64 image, or "".
func (b toolContentBlock) imageData() string {
	switch {
	case b.Type != "image":
		return ""
	case b.Source != nil:
		return b.Source.Data
	default:
		return b.Data
	}
}

// toolImagePreview turns a tool result that carries images into the block list
// the transcript renders: the first image that can be shown, in Anthropic's
// shape, then everything else the result held as text within the usual text
// budget. When no image can be shown the image block is marked omitted, so the
// text survives without a run of cut base64. ok is false when raw holds no
// inline image, or none that decodes while raw fits the text budget as it is.
// At most attempts images are tried; with 0 the images are omitted undecoded.
//
// truncated has toolOutputPreview's meaning. It is also set when an image was
// reduced or left out.
func toolImagePreview(raw string, attempts int) (preview string, truncated, ok bool) {
	blocks, rest := toolContentBlocks(raw)
	picture := toolContentBlock{Type: "image", Omitted: true}
	images := 0
	var texts []string
	for _, rawBlock := range blocks {
		var block toolContentBlock
		if json.Unmarshal(rawBlock, &block) != nil {
			block = toolContentBlock{}
		}
		data := block.imageData()
		switch {
		case data != "":
			images++
			if !picture.Omitted || images > attempts {
				truncated = true
				continue
			}
			source, reduced := fitToolImage(data)
			if source != nil {
				picture = toolContentBlock{Type: "image", Source: source}
			}
			truncated = truncated || reduced || source == nil
		case block.Type == "text":
			texts = append(texts, block.Text)
		default:
			texts = append(texts, string(rawBlock))
		}
	}
	if images == 0 || (picture.Omitted && len(raw) <= toolOutputPreviewBudget) {
		return "", false, false
	}
	if rest != "" {
		texts = append(texts, rest)
	}

	out := []toolContentBlock{picture}
	if len(texts) > 0 {
		text, clipped := toolOutputPreview(strings.Join(texts, "\n"))
		out = append(out, toolContentBlock{Type: "text", Text: text})
		truncated = truncated || clipped
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return "", false, false
	}
	return string(encoded), truncated, true
}

// toolContentBlocks reads the blocks of a result that is a block list, a single
// block, or an object holding the list under "content". rest is what such an
// object held beside the list, as JSON. Output that cannot hold an image block
// is not parsed.
func toolContentBlocks(raw string) (blocks []json.RawMessage, rest string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') || !strings.Contains(trimmed, `"image"`) {
		return nil, ""
	}
	if trimmed[0] == '[' {
		if json.Unmarshal([]byte(trimmed), &blocks) != nil {
			return nil, ""
		}
		return blocks, ""
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(trimmed), &fields) != nil {
		return nil, ""
	}
	if json.Unmarshal(fields["content"], &blocks) != nil {
		return []json.RawMessage{json.RawMessage(trimmed)}, ""
	}
	delete(fields, "content")
	if len(fields) == 0 {
		return blocks, ""
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return nil, ""
	}
	return blocks, string(encoded)
}

// fitToolImage returns the image within toolImagePreviewBudget, reduced when it
// has to be, or nil when it cannot be shown: it does not decode, it has too many
// pixels, or it is over the budget in a format that cannot be reduced. The media
// type is the one the bytes have, not the one the tool declared.
func fitToolImage(data string) (source *toolImageSource, reduced bool) {
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, false
	}
	if len(data) <= toolImagePreviewBudget {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(decoded))
		if err != nil || int64(cfg.Width)*int64(cfg.Height) > thumbnail.MaxSourcePixels {
			return nil, false
		}
		return &toolImageSource{Type: "base64", MediaType: "image/" + format, Data: data}, false
	}
	thumb, err := thumbnail.GenerateWithin(decoded, base64.StdEncoding.DecodedLen(toolImagePreviewBudget))
	if err != nil {
		return nil, false
	}
	return &toolImageSource{
		Type: "base64", MediaType: thumb.ContentType, Data: base64.StdEncoding.EncodeToString(thumb.Data),
	}, true
}
