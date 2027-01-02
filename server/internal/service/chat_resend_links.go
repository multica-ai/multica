package service

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"

	"github.com/multica-ai/multica/server/internal/util"
)

// builderInputPrefix starts an Agent Builder message, which is JSON holding
// what the user wrote next to the current configuration. It must match
// BUILDER_INPUT_PREFIX in packages/core/agents/builder-protocol.ts.
const builderInputPrefix = "MULTICA_AGENT_BUILDER_INPUT\n"

// htmlImageSource finds the src of an image, which the editor writes as HTML
// once the image was resized.
var htmlImageSource = regexp.MustCompile(`<img\s(?:[^<>]*\s)?src="([^"]+)"`)

// pointToChatCopies makes the links in a resent message open the copies instead
// of the files they were made from. Only what the user wrote is touched, and
// in it only real links, file cards and images: code and text that mention the
// same address stay as they are.
func pointToChatCopies(content string, copies []ChatAttachmentCopy) string {
	if len(copies) == 0 {
		return content
	}
	start, end, request := 0, len(content), content
	builder := false
	if from, to, text, ok := builderRequest(content); ok {
		start, end, request, builder = from, to, text, true
	}
	rewritten := pointMarkdownToCopies(request, copies)
	if rewritten == request {
		return content
	}
	if builder {
		var encoded bytes.Buffer
		enc := json.NewEncoder(&encoded)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(rewritten); err != nil {
			return content
		}
		rewritten = strings.TrimSuffix(encoded.String(), "\n")
	}
	return content[:start] + rewritten + content[end:]
}

// builderRequest returns the user's own text in an Agent Builder message and
// the span of its JSON string in content.
func builderRequest(content string) (start, end int, request string, ok bool) {
	body, ok := strings.CutPrefix(content, builderInputPrefix)
	if !ok {
		return 0, 0, "", false
	}
	dec := json.NewDecoder(strings.NewReader(body))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return 0, 0, "", false
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return 0, 0, "", false
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return 0, 0, "", false
		}
		if key != "user_request" {
			continue
		}
		if err := json.Unmarshal(value, &request); err != nil {
			return 0, 0, "", false
		}
		end = len(builderInputPrefix) + int(dec.InputOffset())
		return end - len(value), end, request, true
	}
	return 0, 0, "", false
}

func pointMarkdownToCopies(markdown string, copies []ChatAttachmentCopy) string {
	// A link holds either the attachment ID or, for publicly readable storage,
	// the object URL.
	pairs := make([]string, 0, len(copies)*4)
	for _, c := range copies {
		pairs = append(pairs, c.Source.Url, c.URL,
			"/api/attachments/"+util.UUIDToString(c.Source.ID)+"/", "/api/attachments/"+util.UUIDToString(c.ID)+"/")
	}
	replacer := strings.NewReplacer(pairs...)

	source := []byte(markdown)
	doc, links := util.ParseMarkdownLinks(source)
	targets := make([]text.Segment, 0, len(links))
	for _, span := range links {
		targets = append(targets, span)
	}
	addImages := func(html text.Segment) {
		for _, m := range htmlImageSource.FindAllSubmatchIndex(source[html.Start:html.Stop], -1) {
			targets = append(targets, text.NewSegment(html.Start+m[2], html.Start+m[3]))
		}
	}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node := n.(type) {
		case *ast.RawHTML:
			for _, segment := range node.Segments.Sliced(0, node.Segments.Len()) {
				addImages(segment)
			}
		case *ast.HTMLBlock:
			for _, line := range node.Lines().Sliced(0, node.Lines().Len()) {
				addImages(line)
			}
		}
		return ast.WalkContinue, nil
	})
	slices.SortFunc(targets, func(a, b text.Segment) int { return a.Start - b.Start })

	var out strings.Builder
	last := 0
	for _, target := range targets {
		out.Write(source[last:target.Start])
		out.WriteString(replacer.Replace(string(source[target.Start:target.Stop])))
		last = target.Stop
	}
	out.Write(source[last:])
	return out.String()
}
