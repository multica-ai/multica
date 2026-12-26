package util

import (
	"net/url"
	"regexp"
	"strings"
)

const (
	attachmentDownloadPathPrefix = "/api/attachments/"
	attachmentDownloadPathSuffix = "/download"
)

// AttachmentDownloadPath returns the durable API path that may be persisted in
// Markdown bodies. Keep construction and parsing of this route in one place so
// capture and rendering code do not duplicate its syntax.
func AttachmentDownloadPath(attachmentID string) string {
	return attachmentDownloadPathPrefix + attachmentID + attachmentDownloadPathSuffix
}

// AttachmentIDFromDownloadURL extracts an attachment UUID from the durable
// download route. Site-relative and absolute HTTP(S) URLs are accepted, as are
// query strings and fragments; other paths and schemes are rejected.
func AttachmentIDFromDownloadURL(rawURL string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", false
	}
	if parsed.Scheme != "" && !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return "", false
	}
	if parsed.Host != "" && parsed.Scheme == "" {
		return "", false
	}
	path := parsed.Path
	if !strings.HasPrefix(path, attachmentDownloadPathPrefix) || !strings.HasSuffix(path, attachmentDownloadPathSuffix) {
		return "", false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, attachmentDownloadPathPrefix), attachmentDownloadPathSuffix)
	if strings.Contains(id, "/") {
		return "", false
	}
	parsedID, err := ParseUUID(id)
	if err != nil {
		return "", false
	}
	return UUIDToString(parsedID), true
}

// workspaceObjectRe matches the object path an upload is stored under, whatever
// host or prefix serves it. The object is named after the attachment's id.
var workspaceObjectRe = regexp.MustCompile(`(?i)/workspaces/[0-9a-f-]{36}/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)

// ContentReferencesAttachment reports whether a Markdown body references the
// attachment: through the durable download path new bodies carry, or through
// the storage address older bodies still do. urls are the addresses the caller
// knows for the file; a query string on one is ignored, since a body may hold
// an older signature of the same object.
//
// Web and mobile apply the same rule in contentReferencesAttachment
// (packages/core/types/attachment-url.ts).
func ContentReferencesAttachment(content, attachmentID string, urls ...string) bool {
	if content == "" {
		return false
	}
	if attachmentID != "" {
		if strings.Contains(content, AttachmentDownloadPath(attachmentID)) {
			return true
		}
		for _, match := range workspaceObjectRe.FindAllStringSubmatch(content, -1) {
			if strings.EqualFold(match[1], attachmentID) {
				return true
			}
		}
	}
	for _, u := range urls {
		if i := strings.IndexAny(u, "?#"); i >= 0 {
			u = u[:i]
		}
		if u != "" && strings.Contains(content, u) {
			return true
		}
	}
	return false
}
