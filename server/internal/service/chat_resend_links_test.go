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
		"ID next to link":  {"![a](/api/attachments/" + source + "/download) is " + source, "![a](/api/attachments/" + copied + "/download) is " + source},
		"ID in code":       {"`multica attachment download " + source + "`", "`multica attachment download " + source + "`"},
		"link and examples of it": {
			"![a](/api/attachments/" + source + "/download)\n\nUse `[a](/api/attachments/" + source + "/download)`:\n\n```html\n<img src=\"/api/attachments/" + source + "/download\" />\n```\n\n    ![a](/api/attachments/" + source + "/download)",
			"![a](/api/attachments/" + copied + "/download)\n\nUse `[a](/api/attachments/" + source + "/download)`:\n\n```html\n<img src=\"/api/attachments/" + source + "/download\" />\n```\n\n    ![a](/api/attachments/" + source + "/download)",
		},
		"escaped link":      {`\[a\](/api/attachments/` + source + `/download)`, `\[a\](/api/attachments/` + source + `/download)`},
		"attribute as text": {`set src="/api/attachments/` + source + `/download" there`, `set src="/api/attachments/` + source + `/download" there`},
		"path as text":      {"GET /api/attachments/" + source + "/download", "GET /api/attachments/" + source + "/download"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := pointToChatCopies(tc.content, copies); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

// The configuration an Agent Builder message carries can name the same file.
func TestPointToChatCopiesLeavesBuilderConfigurationAlone(t *testing.T) {
	const source, copied = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	message := func(linked, quoted string) string {
		return "MULTICA_AGENT_BUILDER_INPUT\n{\n" +
			`  "user_request": "<img src=\"/api/attachments/` + linked + `/download\" width=\"480\" />\n\n!file[a.md](/api/attachments/` + linked + `/download)\n\nKeep \u2028 & \"` + "`/api/attachments/" + quoted + "/download`" + `\"",` + "\n" +
			`  "current_draft": {"instructions": "See ![a](/api/attachments/` + quoted + `/download) & <b>"}` + "\n}"
	}
	copies := []ChatAttachmentCopy{{
		Source: db.Attachment{ID: util.MustParseUUID(source), Url: "https://files.example.com/a.png"},
		ID:     util.MustParseUUID(copied), URL: "https://files.example.com/b.png",
	}}
	if got, want := pointToChatCopies(message(source, source), copies), message(copied, source); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// Not the Builder's format: an ordinary message that starts the same way.
	plain := "MULTICA_AGENT_BUILDER_INPUT\n![a](/api/attachments/"
	if got, want := pointToChatCopies(plain+source+"/download)", copies), plain+copied+"/download)"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
