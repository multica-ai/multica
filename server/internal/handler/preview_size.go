package handler

import "github.com/multica-ai/multica/server/internal/attachmentpreview"

func (h *Handler) maxPreviewSizeBytes() int64 {
	return attachmentpreview.EffectiveMaxSizeBytes(h.cfg.MaxPreviewSizeBytes)
}

func (h *Handler) maxBinaryPreviewSizeBytes() int64 {
	// Binary previews (XLSX, DOCX, ZIP/tar.gz) are often larger than plain
	// text files; allow up to the hard preview ceiling (16 MiB) by default,
	// while still honoring an explicit test override below the default text
	// limit when configured.
	if h.cfg.MaxPreviewSizeBytes > 0 && h.cfg.MaxPreviewSizeBytes < attachmentpreview.DefaultMaxSizeBytes {
		return h.cfg.MaxPreviewSizeBytes
	}
	return attachmentpreview.MaxSizeBytes
}
