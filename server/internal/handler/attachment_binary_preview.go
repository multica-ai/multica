package handler

import (
	"path"
	"strings"
)

// binaryPreviewExtensions is the allowlist of client-parsed binary formats
// served by GET /api/attachments/{id}/preview-binary.
var binaryPreviewExtensions = map[string]struct{}{
	"xlsx": {},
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

// binaryPreviewContentTypes allows well-typed Office/archive attachments even
// when their filename carries no extension.
var binaryPreviewContentTypes = map[string]struct{}{
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":       {},
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": {},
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
	if _, ok := binaryPreviewContentTypes[ct]; ok {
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
		if _, ok := binaryPreviewExtensions[ext]; ok {
			return true
		}
	}
	return false
}
