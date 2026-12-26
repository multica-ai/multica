package agentsapiruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const attachmentDownloadInstructions = "For original bytes, run the indicated Multica CLI command in the Worker and use the path it returns. Use only the current task credential in MULTICA_TOKEN and MULTICA_SERVER_URL. If the CLI, task credential, or server URL is missing, report which is missing. If a download fails, report the filename and the permission or connectivity error without printing credentials."

type attachmentPreviews struct {
	blocks        []steerContentBlock
	images, docs  int
	imageBytes    int64
	documentBytes int64
}

func (p *attachmentPreviews) add(ctx context.Context, taskID string, a SteerAttachment, prompt *strings.Builder) error {
	if a.Open == nil {
		fmt.Fprintf(prompt, "- %q: original unavailable from this workspace's storage.\n", a.Filename)
		return ctx.Err()
	}
	// Only server-issued UUIDs enter shell arguments. Filenames are labels.
	if uuid.Validate(taskID) != nil || uuid.Validate(a.ID) != nil || len(taskID) != 36 || len(a.ID) != 36 {
		return fmt.Errorf("invalid task or attachment ID for %q", a.Filename)
	}
	fmt.Fprintf(prompt, "- %q: multica attachment download %s -o \"${TMPDIR:-/tmp}/multica-attachments/%s/%s\"\n", a.Filename, a.ID, taskID, a.ID)
	mime := a.mediaType()
	isImage := imageMediaTypes[mime]
	var reason string
	switch {
	case mime == "":
		reason = "unsupported media type"
	case a.SizeBytes <= 0:
		reason = "no readable preview content"
	case isImage && (p.images >= maxAttachmentImages || a.SizeBytes > maxAttachmentImageBytes-p.imageBytes):
		reason = "image count or byte limit"
	case !isImage && (p.docs >= maxSteerDocuments || a.SizeBytes > maxSteerDocumentBytes || a.SizeBytes > maxSteerDocumentBatch-p.documentBytes):
		reason = "document count or byte limit"
	case !isImage && mime != "application/pdf" && a.SizeBytes > maxSteerTextDocument+3:
		reason = "text exceeds 256 KiB"
	default:
		block, err := a.readBlock(ctx, mime)
		if err != nil {
			reason = err.Error()
		} else {
			block.filename = a.Filename
			p.blocks = append(p.blocks, block)
			if isImage {
				p.images++
				p.imageBytes += a.SizeBytes
			} else {
				p.docs++
				p.documentBytes += a.SizeBytes
			}
		}
	}
	if reason != "" {
		fmt.Fprintf(prompt, "  Preview omitted (%s).\n", reason)
	}
	return ctx.Err()
}

// Keep all original-file references when mixed previews exceed the event limit.
// The fixed allowance covers the event envelope; steering also checks its final wire size.
func fitAttachmentPreviews(text string, blocks []steerContentBlock) (string, []steerContentBlock) {
	if len(blocks) == 0 {
		return text, nil
	}
	encoded, _ := json.Marshal(text)
	size := len(encoded) + 1024
	sizes := make([]int, len(blocks))
	for i, block := range blocks {
		encoded, _ := json.Marshal(block)
		sizes[i] = len(encoded) + 1
		size += sizes[i]
	}
	for size > maxSteerRequestBytes && len(blocks) > 0 {
		last := len(blocks) - 1
		note := fmt.Sprintf("\nPreview omitted for %q (message size limit).", blocks[last].filename)
		encoded, _ := json.Marshal(note)
		size += len(encoded) - 2 - sizes[last]
		text += note
		blocks[last] = steerContentBlock{}
		blocks = blocks[:last]
	}
	return text, blocks
}
