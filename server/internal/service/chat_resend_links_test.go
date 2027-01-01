package service

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestPointToChatCopiesRewritesOnlyLinks(t *testing.T) {
	const source, copied = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	copies := []ChatAttachmentCopy{{
		Source: db.Attachment{ID: util.MustParseUUID(source), Url: "https://files.example.com/a.png"},
		ID:     util.MustParseUUID(copied), URL: "https://files.example.com/b.png",
	}}
	for name, tc := range map[string]struct{ content, want string }{
		"image":            {"![a](/api/attachments/" + source + "/download)", "![a](/api/attachments/" + copied + "/download)"},
		"absolute link":    {"[a](https://app.example.com/api/attachments/" + source + "/download)", "[a](https://app.example.com/api/attachments/" + copied + "/download)"},
		"image with title": {`![a](/api/attachments/` + source + `/download "A")`, `![a](/api/attachments/` + copied + `/download "A")`},
		"file card":        {"!file[a.md](/api/attachments/" + source + "/download)", "!file[a.md](/api/attachments/" + copied + "/download)"},
		"stored object":    {"![a](https://files.example.com/a.png)", "![a](https://files.example.com/b.png)"},
		"resized image":    {`<img src="/api/attachments/` + source + `/download" alt="a" width="480" />`, `<img src="/api/attachments/` + copied + `/download" alt="a" width="480" />`},
		"resized, in JSON": {`{"user_request":"<img src=\"/api/attachments/` + source + `/download\" />"}`, `{"user_request":"<img src=\"/api/attachments/` + copied + `/download\" />"}`},
		"ID next to link":  {"![a](/api/attachments/" + source + "/download) is " + source, "![a](/api/attachments/" + copied + "/download) is " + source},
		"ID in code":       {"`multica attachment download " + source + "`", "`multica attachment download " + source + "`"},
		"path as text":     {"GET /api/attachments/" + source + "/download", "GET /api/attachments/" + source + "/download"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := pointToChatCopies(tc.content, copies); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}
