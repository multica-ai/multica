package handler

import (
	"fmt"
	"testing"
)

func TestAttachmentBinaryPreviewWhitelist(t *testing.T) {
	allowed := []struct {
		contentType string
		filename    string
	}{
		{"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "report.xlsx"},
		{"application/octet-stream", "report.XLSX"},
		{"application/vnd.ms-excel", "legacy.xls"},
		{"application/octet-stream", "legacy.XLS"},
		{"application/vnd.openxmlformats-officedocument.wordprocessingml.document", "spec.docx"},
		{"application/octet-stream", "nested/spec.docx"},
		{"application/zip", "bundle.zip"},
		{"application/x-zip-compressed", "payload"},
		{"application/x-tar", "payload"},
		{"application/octet-stream", "release.tar"},
		{"application/octet-stream", "release.tgz"},
		{"application/gzip", "release.tar.gz"},
		{"application/octet-stream", `dir\backup.TAR.GZ`},
	}
	for _, tc := range allowed {
		t.Run("allow/"+tc.filename+"/"+tc.contentType, func(t *testing.T) {
			if !isBinaryPreviewable(tc.contentType, tc.filename) {
				t.Fatalf("isBinaryPreviewable(%q, %q) = false, want true", tc.contentType, tc.filename)
			}
		})
	}

	rejected := []struct {
		contentType string
		filename    string
	}{
		{"application/octet-stream", "malware.exe"},
		{"application/octet-stream", "archive.rar"},
		{"application/octet-stream", "archive.7z"},
		{"application/gzip", "dump.sql.gz"},
		{"application/octet-stream", ".tar.gz"},
		{"application/pdf", "doc.pdf"},
		{"text/html", "page.html"},
		{"application/zip", "slides.pptx"},
		{"application/zip", "document.odt"},
		{"application/zip", "book.epub"},
		{"application/msword", "legacy.doc"},
	}
	for _, tc := range rejected {
		t.Run("reject/"+tc.filename+"/"+tc.contentType, func(t *testing.T) {
			if isBinaryPreviewable(tc.contentType, tc.filename) {
				t.Fatalf("isBinaryPreviewable(%q, %q) = true, want false", tc.contentType, tc.filename)
			}
		})
	}
}

func TestAttachmentTextPreviewBasenamePrefixes(t *testing.T) {
	for _, tc := range []struct {
		filename string
		want     bool
	}{
		{".env.local", true},
		{".env.production", true},
		{"nested/.env.staging", true},
		{".env.", false},
		{"app.exe", false},
	} {
		t.Run(fmt.Sprintf("%s=%v", tc.filename, tc.want), func(t *testing.T) {
			if got := isTextPreviewable("application/octet-stream", tc.filename); got != tc.want {
				t.Fatalf("isTextPreviewable(octet-stream, %q) = %v, want %v", tc.filename, got, tc.want)
			}
		})
	}
}
