package main

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

var bareCommentMention = regexp.MustCompile(`@[\p{L}\p{N}_][\p{L}\p{N}\p{M}_.-]*`)

// This is a prose diagnostic, not name resolution or admission to the server's
// mention pipeline. Code, links (including bare URLs, which the comment renderer
// autolinks), emails and package/path tokens stay quiet.
func warnBareCommentMentions(w io.Writer, content string) {
	source := []byte(content)
	doc := goldmark.New(goldmark.WithExtensions(extension.Linkify)).Parser().Parse(text.NewReader(source))
	seen := make(map[string]bool)
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n.(type) {
		case *ast.CodeSpan, *ast.Link, *ast.Image, *ast.AutoLink:
			return ast.WalkSkipChildren, nil
		}
		node, ok := n.(*ast.Text)
		if !ok {
			return ast.WalkContinue, nil
		}
		for _, match := range bareCommentMention.FindAllIndex(node.Segment.Value(source), -1) {
			start, end := node.Segment.Start+match[0], node.Segment.Start+match[1]
			if start > 0 {
				previous, _ := utf8.DecodeLastRune(source[:start])
				if unicode.IsLetter(previous) || unicode.IsNumber(previous) || unicode.IsMark(previous) || strings.ContainsRune("_./\\@-", previous) {
					continue
				}
			}
			if end < len(source) && source[end] == '/' {
				continue
			}
			name := strings.TrimRight(string(source[start:end]), ".")
			if !seen[name] {
				seen[name] = true
				fmt.Fprintf(w, "Warning: %q is plain text and did not mention anyone. Only if you meant to notify a member or trigger an agent, use its canonical link, such as [@Name](mention://member/<id>) or [@Name](mention://agent/<id>).\n", name)
			}
		}
		return ast.WalkContinue, nil
	})
}
