package handler

import (
	"path"
	"strings"
)

// binaryPreviewExtensions is the allowlist of client-parsed binary formats
// served by GET /api/attachments/{id}/preview-binary.
var binaryPreviewExtensions = map[string]struct{}{
	"xlsx": {},
	"xls":  {},
	"docx": {},
	"zip":  {},
	"tar":  {},
	"tgz":  {},
}

// binaryPreviewCompoundSuffixes matches multi-segment extensions (such as
// .tar.gz) without admitting arbitrary .gz binary blobs.
var binaryPreviewCompoundSuffixes = []string{
	".tar.gz",
}

// binaryPreviewExactContentTypes are unambiguous Office MIME types that can be
// matched regardless of filename extension.
var binaryPreviewExactContentTypes = map[string]struct{}{
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":       {},
	"application/vnd.ms-excel":                                                {},
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": {},
}

// binaryPreviewContainerContentTypes are generic archive MIME types (ZIP/TAR).
// Because OOXML/ZIP-based formats like `.pptx`, `.odt`, `.epub`, and `.apk`
// are often sniffed as `application/zip`, these MIME types only match when the
// filename carries no extension.
var binaryPreviewContainerContentTypes = map[string]struct{}{
	"application/zip":              {},
	"application/x-zip-compressed": {},
	"application/x-tar":            {},
	"application/tar":              {},
}

func isBinaryPreviewable(contentType, filename string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if idx := strings.Index(ct, ";"); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	if _, ok := binaryPreviewExactContentTypes[ct]; ok {
		return true
	}

	base := strings.ToLower(path.Base(strings.ReplaceAll(filename, `\`, "/")))
	for _, suffix := range binaryPreviewCompoundSuffixes {
		if strings.HasSuffix(base, suffix) && len(base) > len(suffix) {
			return true
		}
	}
	ext := strings.TrimPrefix(path.Ext(base), ".")
	if ext != "" {
		_, ok := binaryPreviewExtensions[ext]
		return ok
	}
	_, ok := binaryPreviewContainerContentTypes[ct]
	return ok
}
