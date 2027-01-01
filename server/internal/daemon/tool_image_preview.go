package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	_ "image/gif"
	"strings"

	"github.com/multica-ai/multica/server/internal/thumbnail"
)

// toolImagePreviewBudget bounds the base64 image kept from one tool result. An
// image cut to toolOutputPreviewBudget is unreadable, so it gets a budget of
// its own and is reduced to fit instead of being clipped.
const toolImagePreviewBudget = 48 << 10

// toolContentBlock is a content block of a tool result. Images come in two
// shapes: Anthropic's {source:{type,media_type,data}}, and the {data,mimeType}
// that MCP, Pi and Oh-My-Pi use.
type toolContentBlock struct {
	Type   string           `json:"type"`
	Text   string           `json:"text,omitempty"`
	Data   string           `json:"data,omitempty"`
	Source *toolImageSource `json:"source,omitempty"`
}

type toolImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

// toolImagePreview turns a tool result that carries an image into the block
// list the transcript renders: the first image in Anthropic's shape, then the
// result's text within the usual text budget. ok is false when raw holds no
// image this can decode; it is then previewed as text.
//
// truncated has toolOutputPreview's meaning. It is also set when the image was
// scaled down or further images were left out.
func toolImagePreview(raw string) (preview string, truncated, ok bool) {
	blocks := toolContentBlocks(raw)
	var picture *toolImageSource
	var texts []string
	for _, block := range blocks {
		switch block.Type {
		case "text":
			texts = append(texts, block.Text)
		case "image":
			if picture != nil {
				truncated = true
				continue
			}
			data := block.Data
			if block.Source != nil {
				data = block.Source.Data
			}
			var reduced bool
			picture, reduced = fitToolImage(data)
			if picture == nil {
				return "", false, false
			}
			truncated = truncated || reduced
		}
	}
	if picture == nil {
		return "", false, false
	}

	out := []toolContentBlock{{Type: "image", Source: picture}}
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
// block, or an object holding the list under "content". Output that cannot hold
// an image block is not parsed.
func toolContentBlocks(raw string) []toolContentBlock {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') || !strings.Contains(trimmed, `"image"`) {
		return nil
	}
	if trimmed[0] == '[' {
		var blocks []toolContentBlock
		if json.Unmarshal([]byte(trimmed), &blocks) != nil {
			return nil
		}
		return blocks
	}
	var result struct {
		toolContentBlock
		Content []toolContentBlock `json:"content"`
	}
	if json.Unmarshal([]byte(trimmed), &result) != nil {
		return nil
	}
	if result.Type == "image" {
		return []toolContentBlock{result.toolContentBlock}
	}
	return result.Content
}

// fitToolImage returns the image within toolImagePreviewBudget, scaled down
// when it has to be, or nil when it cannot be decoded. The media type is the
// one the bytes have, not the one the tool declared.
func fitToolImage(data string) (source *toolImageSource, reduced bool) {
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, false
	}
	if len(data) <= toolImagePreviewBudget {
		_, format, err := image.DecodeConfig(bytes.NewReader(decoded))
		if err != nil {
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
