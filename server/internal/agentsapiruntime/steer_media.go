package agentsapiruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf8"
)

// SteerAttachment describes an immutable Multica attachment. Open must return
// a fresh stream for the same bytes and honor ctx. SizeBytes is the exact size.
type SteerAttachment struct {
	ID                    string
	Filename, ContentType string
	SizeBytes             int64
	Open                  func(context.Context) (io.ReadCloser, error)
}

const (
	maxSteerRequestBytes  = 4 << 20
	maxSteerDocuments     = 64
	maxSteerDocumentBytes = 2 << 20
	maxSteerDocumentBatch = 4 << 20
	maxSteerTextDocument  = 256 << 10 // UTF-8 bytes after removing an optional BOM.
)

var steerFileTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif",
	".txt": "text/plain", ".md": "text/markdown", ".markdown": "text/markdown", ".csv": "text/csv", ".pdf": "application/pdf",
}

func (a SteerAttachment) mediaType() string {
	declared, _, _ := strings.Cut(a.ContentType, ";")
	declared = strings.ToLower(strings.TrimSpace(declared))
	byExtension := steerFileTypes[strings.ToLower(path.Ext(a.Filename))]
	if declared == "" || declared == "application/octet-stream" {
		return byExtension
	}
	// Multica's upload sniffer stores ordinary Markdown and CSV as text/plain.
	if declared == "text/plain" && (byExtension == "text/markdown" || byExtension == "text/csv") {
		return byExtension
	}
	if imageMediaTypes[declared] || declared == "text/plain" || declared == "text/markdown" || declared == "text/csv" || declared == "application/pdf" {
		return declared
	}
	return ""
}

type steerContentBlock struct {
	filename string
	Text     string             `json:"text,omitempty"`
	Type     string             `json:"type"`
	Title    string             `json:"title,omitempty"`
	Source   *steerInlineSource `json:"source,omitempty"`
}

type steerInlineSource struct {
	Type      string `json:"type"`
	URL       string `json:"url,omitempty"`
	MediaType string `json:"media_type,omitempty"`
	Data      []byte `json:"data,omitempty"`
}

func steerBody(ctx context.Context, threadID, turnID, messageID, text string, attachments []SteerAttachment) ([]byte, error) {
	minBytes := len(threadID) + len(turnID) + len(messageID)
	if minBytes > maxSteerRequestBytes || len(text) > maxSteerRequestBytes || !utf8.ValidString(text) {
		return nil, errors.New("invalid or oversized steer text or identifiers")
	}
	if len(attachments) > maxSteerDocuments+maxAttachmentImages {
		return nil, errors.New("too many steer attachments")
	}
	content := make([]steerContentBlock, 0, 1+len(attachments))
	if strings.TrimSpace(text) != "" {
		content = append(content, steerContentBlock{Type: "text", Text: text})
		minBytes += len(text)
	}
	if len(content) == 0 && len(attachments) == 0 {
		return nil, errors.New("empty steer input")
	}
	mediaTypes := make([]string, len(attachments))
	var images, documents int
	var imageBytes, documentBytes int64
	for i, a := range attachments {
		if a.Open == nil || a.SizeBytes <= 0 {
			return nil, fmt.Errorf("steer attachment %d has no readable content", i+1)
		}
		mime := a.mediaType()
		switch {
		case mime == "":
			return nil, fmt.Errorf("unsupported type for steer attachment %d", i+1)
		case imageMediaTypes[mime]:
			images++
			if images > maxAttachmentImages || a.SizeBytes > maxAttachmentImageBytes-imageBytes {
				return nil, errors.New("steer images exceed the 8 image or 2 MiB batch limit")
			}
			imageBytes += a.SizeBytes
		default:
			documents++
			if documents > maxSteerDocuments || a.SizeBytes > maxSteerDocumentBytes || a.SizeBytes > maxSteerDocumentBatch-documentBytes {
				return nil, errors.New("steer documents exceed the document count or byte limit")
			}
			if mime != "application/pdf" && a.SizeBytes > maxSteerTextDocument+3 {
				return nil, errors.New("steer text document exceeds 256 KiB")
			}
			if !utf8.ValidString(a.Filename) || strings.ContainsRune(a.Filename, 0) {
				return nil, errors.New("invalid steer document title")
			}
			documentBytes += a.SizeBytes
			minBytes += len(a.Filename)
		}
		mediaTypes[i] = mime
		minBytes += base64.StdEncoding.EncodedLen(int(a.SizeBytes))
		if minBytes > maxSteerRequestBytes {
			return nil, errors.New("steer request exceeds the 4 MiB JSON limit")
		}
	}
	for i, a := range attachments {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		block, err := a.readBlock(ctx, mediaTypes[i])
		if err != nil {
			return nil, fmt.Errorf("steer attachment %d: %w", i+1, err)
		}
		content = append(content, block)
	}
	return marshalSteerContent(threadID, turnID, messageID, content)
}

func marshalSteerContent(threadID, turnID, messageID string, content []steerContentBlock) ([]byte, error) {
	request := map[string]any{"events": []map[string]any{{
		"type": "user.message", "mode": "steer", "session_thread_id": threadID, "expected_turn_id": turnID,
		"content": content, "metadata": map[string]string{steerMessageLabel: messageID},
	}}}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	// Escaping, base64, titles and the event envelope all count on the wire.
	if len(body) > maxSteerRequestBytes {
		return nil, errors.New("steer request exceeds the 4 MiB JSON limit")
	}
	return body, nil
}

func (a SteerAttachment) readBlock(ctx context.Context, mime string) (steerContentBlock, error) {
	r, err := a.Open(ctx)
	if err != nil || r == nil {
		if r != nil {
			r.Close()
		}
		return steerContentBlock{}, errors.New("could not open attachment")
	}
	data, err := io.ReadAll(io.LimitReader(r, a.SizeBytes+1))
	closeErr := r.Close()
	if err != nil || closeErr != nil || int64(len(data)) != a.SizeBytes {
		return steerContentBlock{}, errors.New("could not read the exact attachment bytes")
	}
	if imageMediaTypes[mime] {
		w, h, ok := imageSize(mime, data)
		if !ok || w <= 0 || h <= 0 {
			return steerContentBlock{}, errors.New("invalid image header or MIME type")
		}
		if w > maxAttachmentImageSide || h > maxAttachmentImageSide {
			return steerContentBlock{}, fmt.Errorf("%d x %d px exceeds the %d px per-side limit", w, h, maxAttachmentImageSide)
		}
		return steerContentBlock{Type: "image", Source: &steerInlineSource{
			Type: "url", URL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data),
		}}, nil
	}
	if mime == "application/pdf" {
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			return steerContentBlock{}, errors.New("invalid PDF header")
		}
	} else {
		text := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
		if len(text) > maxSteerTextDocument || !utf8.Valid(text) || bytes.IndexByte(text, 0) >= 0 {
			return steerContentBlock{}, errors.New("invalid or oversized UTF-8 text document")
		}
	}
	return steerContentBlock{Type: "document", Title: a.Filename, Source: &steerInlineSource{
		Type: "base64", MediaType: mime, Data: data,
	}}, nil
}
