package util

import "testing"

func TestAttachmentIDFromDownloadURL(t *testing.T) {
	const id = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	tests := []struct {
		name string
		url  string
		want string
		ok   bool
	}{
		{name: "relative", url: AttachmentDownloadPath(id), want: id, ok: true},
		{name: "absolute", url: "https://api.example.test" + AttachmentDownloadPath(id), want: id, ok: true},
		{name: "uppercase HTTP scheme", url: "HTTPS://api.example.test" + AttachmentDownloadPath(id), want: id, ok: true},
		{name: "query and fragment", url: AttachmentDownloadPath(id) + "?preview=1#page=2", want: id, ok: true},
		{name: "uppercase UUID", url: "/api/attachments/AAAAAAAA-BBBB-4CCC-8DDD-EEEEEEEEEEEE/download", want: id, ok: true},
		{name: "wrong route", url: "/api/attachments/" + id + "/signed-download", ok: false},
		{name: "nested path", url: "/proxy/api/attachments/" + id + "/download", ok: false},
		{name: "path traversal", url: AttachmentDownloadPath(id) + "/../other", ok: false},
		{name: "non UUID", url: AttachmentDownloadPath("attachment-1"), ok: false},
		{name: "unsupported scheme", url: "attachment:" + AttachmentDownloadPath(id), ok: false},
		{name: "protocol relative", url: "//api.example.test" + AttachmentDownloadPath(id), ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := AttachmentIDFromDownloadURL(tt.url)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("AttachmentIDFromDownloadURL(%q) = %q, %v; want %q, %v", tt.url, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestContentReferencesAttachment(t *testing.T) {
	const (
		id    = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
		other = "11111111-2222-4333-8444-555555555555"
		ws    = "99999999-8888-4777-8666-555555555555"
	)
	object := "/workspaces/" + ws + "/" + id + ".png"
	tests := []struct {
		name    string
		content string
		urls    []string
		want    bool
	}{
		{name: "relative download path", content: "![a](" + AttachmentDownloadPath(id) + ")", want: true},
		{name: "absolute download path", content: "!file[a](https://api.example.test" + AttachmentDownloadPath(id) + ")", want: true},
		{name: "storage address", content: "![a](https://cdn.example.test" + object + ")", want: true},
		{name: "signed storage address", content: "![a](https://cdn.example.test" + object + "?Signature=old)", want: true},
		{name: "local upload path", content: "![a](/uploads" + object + ")", want: true},
		{name: "address not named after the id", content: "![a](https://cdn.example.test/legacy/a.png)", urls: []string{"", "https://cdn.example.test/legacy/a.png"}, want: true},
		{name: "older signature of a known address", content: "![a](https://cdn.example.test/a.png?Signature=old)", urls: []string{"https://cdn.example.test/a.png?Signature=new"}, want: true},
		{name: "another attachment", content: "![a](" + AttachmentDownloadPath(other) + ") ![b](/uploads/workspaces/" + ws + "/" + other + ".png)", urls: []string{"https://cdn.example.test" + object}},
		{name: "id only mentioned", content: "see " + id},
		{name: "unknown addresses", content: "plain text", urls: []string{"", "?Signature=x"}},
		{name: "empty body", urls: []string{"https://cdn.example.test/a.png"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ContentReferencesAttachment(tt.content, id, tt.urls...); got != tt.want {
				t.Fatalf("ContentReferencesAttachment(%q, %v) = %v, want %v", tt.content, tt.urls, got, tt.want)
			}
		})
	}
}
