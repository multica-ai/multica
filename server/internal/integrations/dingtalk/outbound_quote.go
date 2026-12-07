package dingtalk

import (
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"

	"github.com/multica-ai/multica/server/internal/util"
)

// sealedInputQuote keeps the owned input as the source of attribution, including
// quoted history. Materialized channel attachments use authenticated internal
// URLs that DingTalk can neither render nor open; display a marker instead:
// [Image] for an image, [File: <name>] for a file, voice message or video.
// Only the exact forms emitted by channel ingestion are replaced. Parsing
// preserves literal Markdown in code, escaped syntax and other links.
func sealedInputQuote(body string) string {
	if !strings.Contains(body, "/api/attachments/") {
		return body
	}
	source := []byte(body)
	doc := goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser().Parse(text.NewReader(source))
	var quote strings.Builder
	position := 0
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		var destination string
		switch n := node.(type) {
		case *ast.Image:
			destination = string(n.Destination)
		case *ast.Link:
			destination = string(n.Destination)
		default:
			return ast.WalkContinue, nil
		}
		if !strings.HasPrefix(destination, "/api/attachments/") {
			return ast.WalkContinue, nil
		}
		if _, ok := util.AttachmentIDFromDownloadURL(destination); !ok {
			return ast.WalkContinue, nil
		}
		start := node.Pos()
		if start < position || start >= len(body) {
			return ast.WalkContinue, nil
		}
		replacement, end := "", 0
		if _, isImage := node.(*ast.Image); isImage {
			literal := "![](" + destination + ")"
			if !strings.HasPrefix(body[start:], literal) {
				return ast.WalkContinue, nil
			}
			replacement, end = dingtalkImagePlaceholder, start+len(literal)
		} else {
			// Ingestion writes "[" + escaped file name + "](" + path + ")".
			closing := "](" + destination + ")"
			labelEnd := strings.Index(body[start:], closing)
			if body[start] != '[' || labelEnd < 2 {
				return ast.WalkContinue, nil
			}
			label := body[start+1 : start+labelEnd]
			if strings.Contains(label, "\n") {
				return ast.WalkContinue, nil
			}
			label = strings.NewReplacer(`\\`, `\`, `\[`, "(", `\]`, ")").Replace(label)
			replacement, end = "[File: "+label+"]", start+labelEnd+len(closing)
		}
		quote.WriteString(body[position:start])
		quote.WriteString(replacement)
		position = end
		return ast.WalkSkipChildren, nil
	})
	quote.WriteString(body[position:])
	return quote.String()
}
