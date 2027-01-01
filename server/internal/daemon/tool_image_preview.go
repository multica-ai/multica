package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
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

	// maxToolImageAttempts bounds how many over-budget images of one result are
	// reduced until one can be shown, because each may be a large picture.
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
// budget, its text blocks first and without binary data. When no image can be
// shown the image block is marked omitted, so the text survives without a run of
// cut base64. ok is false when raw holds no inline image, or none that decodes
// while raw fits the text budget as it is. At most attempts over-budget images
// are reduced; with 0 they are omitted undecoded.
//
// truncated has toolOutputPreview's meaning. It is also set when an image was
// reduced or anything was left out.
func toolImagePreview(raw string, attempts int) (preview string, truncated, ok bool) {
	blocks, rest := toolContentBlocks(raw)
	picture := toolContentBlock{Type: "image", Omitted: true}
	images, oversized := 0, false
	var texts, others []string
	for _, rawBlock := range blocks {
		var block toolContentBlock
		if json.Unmarshal(rawBlock, &block) != nil {
			block = toolContentBlock{}
		}
		data := block.imageData()
		switch {
		case data != "":
			images++
			if !picture.Omitted {
				truncated = true
				continue
			}
			if len(data) > toolImagePreviewBudget {
				if attempts <= 0 {
					truncated = true
					continue
				}
				attempts--
			}
			source, reduced, err := fitToolImage(data)
			if err == nil {
				picture = toolContentBlock{Type: "image", Source: source}
			}
			oversized = oversized || errors.Is(err, errToolImagePixels)
			truncated = truncated || reduced || err != nil
		case block.Type == "text":
			texts = append(texts, block.Text)
		default:
			others = append(others, string(rawBlock))
		}
	}
	// An oversized image never passes through: the reader's browser would decode
	// it, however few bytes it has.
	if images == 0 || (picture.Omitted && !oversized && len(raw) <= toolOutputPreviewBudget) {
		return "", false, false
	}
	if rest != "" {
		others = append(others, rest)
	}
	for _, other := range others {
		text, dropped := dropBinaryFields(other)
		texts = append(texts, text)
		truncated = truncated || dropped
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
	if json.Unmarshal(fields["content"], &blocks) != nil || blocks == nil {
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

// dropBinaryFields removes base64 payloads from a JSON value and keeps the
// fields that describe them: the blob of an MCP resource, and the data of an
// object that names its media type, such as MCP audio or an Anthropic document.
func dropBinaryFields(raw string) (text string, dropped bool) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber() // keep large ids exact
	var value any
	if decoder.Decode(&value) != nil {
		return raw, false
	}
	var walk func(any)
	walk = func(value any) {
		switch value := value.(type) {
		case []any:
			for _, item := range value {
				walk(item)
			}
		case map[string]any:
			if _, ok := value["blob"].(string); ok {
				delete(value, "blob")
				dropped = true
			}
			_, mime := value["mimeType"].(string)
			_, media := value["media_type"].(string)
			if _, ok := value["data"].(string); ok && (mime || media) {
				delete(value, "data")
				dropped = true
			}
			for _, item := range value {
				walk(item)
			}
		}
	}
	walk(value)
	if !dropped {
		return raw, false
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return raw, false
	}
	return string(encoded), true
}

// errToolImagePixels reports an image within the byte budget with more pixels
// than a reader should have to decode.
var errToolImagePixels = errors.New("tool image: too many pixels")

// fitToolImage returns the image within toolImagePreviewBudget, reduced when it
// has to be. It fails when the image cannot be shown: it does not decode, it has
// too many pixels, or it is over the budget in a format that cannot be reduced.
// The media type is the one the bytes have, not the one the tool declared.
func fitToolImage(data string) (source *toolImageSource, reduced bool, err error) {
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, false, err
	}
	if len(data) <= toolImagePreviewBudget {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(decoded))
		if err != nil {
			return nil, false, err
		}
		if int64(cfg.Width)*int64(cfg.Height) > thumbnail.MaxSourcePixels {
			return nil, false, errToolImagePixels
		}
		return &toolImageSource{Type: "base64", MediaType: "image/" + format, Data: data}, false, nil
	}
	thumb, err := thumbnail.GenerateWithin(decoded, base64.StdEncoding.DecodedLen(toolImagePreviewBudget))
	if err != nil {
		return nil, false, err
	}
	return &toolImageSource{
		Type: "base64", MediaType: thumb.ContentType, Data: base64.StdEncoding.EncodeToString(thumb.Data),
	}, true, nil
}
