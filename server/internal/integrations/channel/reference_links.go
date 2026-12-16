package channel

import (
	"bufio"
	"bytes"
	"regexp"
	"sort"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	htmlrenderer "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var replyIssueIdentifier = regexp.MustCompile(`[A-Z0-9]{1,10}-[0-9]+`)
var replyIssueProtectedURL = regexp.MustCompile(
	`(?i)(?:[a-z][a-z0-9+.-]*://|www\.|mailto:|[/\\])[^\s\p{Z}\x{0085}\x0b<>]+` +
		"|[a-z0-9.!#$%&'*+/=?^_`{|}~-]+@[a-z0-9.-]+")

type referenceEdit struct {
	start, end int
	// nodeStart and nodeEnd span the whole Markdown construct the edit
	// belongs to, which can extend past the replaced range.
	nodeStart, nodeEnd int
	kind, reference    string
	prefix, suffix     string
}

// LinkReferences rewrites outbound Multica references using a caller-owned
// resolver. Code, existing URLs and unresolved references retain their source.
// Broadcast mentions have no detail route and become inert display text.
func LinkReferences(content string, resolve func(kind, reference string) string) string {
	return ApplyReferenceLinks(content, 0, ReferenceLinks(content, resolve))
}

// ReferenceLink replaces content[Start:End] with Text. URL is the web address
// the replacement links to, empty when it only drops a broadcast mention's
// markup.
type ReferenceLink struct {
	Start, End int
	Text, URL  string
	// NodeStart and NodeEnd span the whole Markdown reference the replacement
	// belongs to: a link label and its destination, or a bare identifier.
	NodeStart, NodeEnd int
}

// Within reports whether the whole reference lies in [start, end).
func (l ReferenceLink) Within(start, end int) bool {
	return l.NodeStart >= start && l.NodeEnd <= end
}

// ReferenceLinks returns, in source order, the replacements LinkReferences
// makes, so a caller that splits the message can apply them per part from a
// single parse of the whole text.
func ReferenceLinks(content string, resolve func(kind, reference string) string) []ReferenceLink {
	if resolve == nil || (!strings.Contains(content, "[") && !replyIssueIdentifier.MatchString(content)) {
		return nil
	}
	var links []ReferenceLink
	for _, edit := range referenceEdits(content) {
		link := ReferenceLink{Start: edit.start, End: edit.end, Text: edit.prefix, NodeStart: edit.nodeStart, NodeEnd: edit.nodeEnd}
		if edit.kind != "all" || edit.reference != "all" {
			link.URL = resolve(edit.kind, edit.reference)
			if link.URL == "" {
				continue
			}
			link.Text = edit.prefix + link.URL + edit.suffix
		}
		links = append(links, link)
	}
	return links
}

// ApplyReferenceLinks applies links to part, a piece of the text the links
// were computed on whose first byte is at offset in that text. A link whose
// Markdown reference crosses the piece's edges is left out: rewriting half of
// it would show a bare address, or insert one in both pieces.
func ApplyReferenceLinks(part string, offset int, links []ReferenceLink) string {
	var out strings.Builder
	last, applied := 0, false
	for _, link := range links {
		start, end := link.Start-offset, link.End-offset
		if !link.Within(offset, offset+len(part)) || start < last {
			continue
		}
		out.WriteString(part[last:start])
		out.WriteString(link.Text)
		last, applied = end, true
	}
	if !applied {
		return part
	}
	out.WriteString(part[last:])
	return out.String()
}

// WebURL is a web address written in Markdown outside code: a link or image
// target, an autolink, or a bare URL in prose. Start and End span its source:
// the whole link for a link or image, the address itself otherwise.
type WebURL struct {
	Start, End int
	URL        string
}

var bareWebURL = regexp.MustCompile(`(?i)(?:https?://|www\.)[^\s\p{Z}<>]+`)

// WebURLs lists the web addresses in content in source order. Code spans and
// code blocks are skipped; schemes match in any case.
func WebURLs(content string) []WebURL {
	if !strings.Contains(strings.ToLower(content), "http") && !strings.Contains(strings.ToLower(content), "www.") {
		return nil
	}
	source := []byte(content)
	doc := referenceParser().Parse(text.NewReader(source))
	var urls []WebURL
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.Link:
			addWebDestination(&urls, n, string(n.Destination))
			return ast.WalkSkipChildren, nil
		case *ast.Image:
			addWebDestination(&urls, n, string(n.Destination))
			return ast.WalkSkipChildren, nil
		case *ast.AutoLink:
			if n.AutoLinkType == ast.AutoLinkURL {
				addWebDestination(&urls, n, string(n.URL(source)))
			}
			return ast.WalkSkipChildren, nil
		case *ast.CodeSpan, *ast.CodeBlock, *ast.FencedCodeBlock, *ast.RawHTML, *ast.HTMLBlock:
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			segment := source[n.Segment.Start:n.Segment.Stop]
			for _, match := range bareWebURL.FindAllIndex(segment, -1) {
				url := trimBareURL(string(segment[match[0]:match[1]]))
				start := n.Segment.Start + match[0]
				urls = append(urls, WebURL{Start: start, End: start + len(url), URL: url})
			}
		}
		return ast.WalkContinue, nil
	})
	sort.SliceStable(urls, func(i, j int) bool { return urls[i].Start < urls[j].Start })
	return urls
}

func addWebDestination(urls *[]WebURL, node ast.Node, destination string) {
	lower := strings.ToLower(destination)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return
	}
	start, _ := node.AttributeString("source_start")
	end, _ := node.AttributeString("source_end")
	if start, ok := start.(int); ok {
		if end, ok := end.(int); ok && start < end {
			*urls = append(*urls, WebURL{Start: start, End: end, URL: destination})
		}
	}
}

// trimBareURL drops the punctuation that ends the sentence around a bare URL.
// A closing bracket stays when the URL opened it, as in a wiki address.
func trimBareURL(url string) string {
	for url != "" {
		last := url[len(url)-1]
		var open byte
		switch last {
		case '.', ',', ';', ':', '!', '?', '\'', '"':
			url = url[:len(url)-1]
			continue
		case ')':
			open = '('
		case ']':
			open = '['
		case '}':
			open = '{'
		default:
			return url
		}
		if strings.Count(url, string(open)) >= strings.Count(url, string(last)) {
			return url
		}
		url = url[:len(url)-1]
	}
	return url
}

func referenceParser() parser.Parser {
	inlines := parser.DefaultInlineParsers()
	for i := range inlines {
		inlines[i].Value = referenceSourceParser{inlines[i].Value.(parser.InlineParser)}
	}
	p := parser.NewParser(parser.WithBlockParsers(parser.DefaultBlockParsers()...), parser.WithInlineParsers(inlines...), parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...))
	return goldmark.New(goldmark.WithParser(p), goldmark.WithExtensions(extension.Table)).Parser()
}

func referenceEdits(content string) []referenceEdit {
	source := []byte(content)
	doc := referenceParser().Parse(text.NewReader(source))
	urls := referenceURLRanges(source, doc)
	var edits []referenceEdit
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.Link:
			if target, ok := strings.CutPrefix(string(util.URLEscape(n.Destination, true)), "mention://"); ok {
				kind, reference, valid := strings.Cut(target, "/")
				if !valid || kind == "" || reference == "" {
					return ast.WalkSkipChildren, nil
				}
				edit := referenceEdit{kind: kind, reference: reference, nodeStart: -1, nodeEnd: -1}
				labelEnd, _ := n.AttributeString("reference_label_end")
				end, _ := n.AttributeString("source_end")
				if end, ok := end.(int); ok && n.Pos() >= 0 && n.Pos() < end {
					edit.nodeStart, edit.nodeEnd = n.Pos(), end
				}
				if labelEnd, ok := labelEnd.(int); ok {
					if kind == "all" && reference == "all" {
						if end, ok := end.(int); ok && n.Pos() >= 0 && n.Pos() < labelEnd {
							edit.start, edit.end, edit.prefix = n.Pos(), end, string(source[n.Pos()+1:labelEnd])
							edits = append(edits, edit)
						}
						return ast.WalkSkipChildren, nil
					}
					if end, ok := end.(int); ok && n.Reference != nil {
						edit.start, edit.end, edit.prefix, edit.suffix = labelEnd+1, end, "(", inlineReferenceTitle(n.Title)+")"
						edits = append(edits, edit)
					} else {
						start, _ := n.AttributeString("reference_destination_start")
						stop, _ := n.AttributeString("reference_destination_end")
						if start, ok := start.(int); ok {
							if stop, ok := stop.(int); ok && start >= 0 && start < stop && stop <= len(source) {
								edit.start, edit.end = start, stop
								edits = append(edits, edit)
							}
						}
					}
				}
			}
			return ast.WalkSkipChildren, nil
		case *ast.CodeSpan, *ast.CodeBlock, *ast.FencedCodeBlock, *ast.Image, *ast.AutoLink, *ast.RawHTML, *ast.HTMLBlock:
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			for _, match := range replyIssueIdentifier.FindAllIndex(source[n.Segment.Start:n.Segment.Stop], -1) {
				start, end := n.Segment.Start+match[0], n.Segment.Start+match[1]
				urlIndex := sort.Search(len(urls), func(i int) bool { return urls[i].Stop > start })
				if urlIndex < len(urls) && urls[urlIndex].Start < end {
					continue
				}
				if bareIssueInProse(source, n, start, end) {
					reference := string(source[start:end])
					edits = append(edits, referenceEdit{start: start, end: end, nodeStart: start, nodeEnd: end, kind: "issue", reference: reference, prefix: "[" + reference + "](", suffix: ")"})
				}
			}
		}
		return ast.WalkContinue, nil
	})
	for i := range edits {
		edit := &edits[i]
		if edit.nodeStart < 0 || edit.nodeStart > edit.start {
			edit.nodeStart = edit.start
		}
		if edit.nodeEnd < edit.end {
			edit.nodeEnd = edit.end
		}
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	return edits
}

// Match raw URLs across text/emphasis nodes, but never through a complete
// Markdown construct. A URL in a link destination must not protect later prose.
func referenceURLRanges(source []byte, doc ast.Node) []text.Segment {
	var markup []text.Segment
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node.(type) {
		case *extast.TableCell:
			// A raw URL may span emphasis nodes, but cannot cross into the
			// next GFM cell. Escaped pipes inside a cell remain URL content.
			for i := 0; i < node.Lines().Len(); i++ {
				line := node.Lines().At(i)
				markup = append(markup, text.NewSegment(line.Start, line.Start), text.NewSegment(line.Stop, line.Stop))
			}
		case *ast.Link, *ast.Image, *ast.CodeSpan, *ast.AutoLink, *ast.RawHTML:
			start, _ := node.AttributeString("source_start")
			end, _ := node.AttributeString("source_end")
			if start, ok := start.(int); ok {
				if end, ok := end.(int); ok && start >= 0 && start < end && end <= len(source) {
					markup = append(markup, text.NewSegment(start, end))
				}
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	sort.Slice(markup, func(i, j int) bool { return markup[i].Start < markup[j].Start })
	var urls []text.Segment
	add := func(start, end int) {
		for _, match := range replyIssueProtectedURL.FindAllIndex(source[start:end], -1) {
			urls = append(urls, text.NewSegment(start+match[0], start+match[1]))
		}
	}
	last := 0
	for _, span := range markup {
		if span.Start > last {
			add(last, span.Start)
		}
		if span.Stop > last {
			last = span.Stop
		}
	}
	add(last, len(source))
	return urls
}

// Capture source boundaries through Goldmark so nested and reference labels
// retain their original Markdown rather than being reconstructed.
type referenceSourceParser struct{ parser.InlineParser }

func (p referenceSourceParser) Parse(parent ast.Node, reader text.Reader, pc parser.Context) ast.Node {
	beforeLine, before := reader.Position()
	n := p.InlineParser.Parse(parent, reader, pc)
	switch n.(type) {
	case *ast.Link, *ast.Image, *ast.CodeSpan, *ast.AutoLink, *ast.RawHTML:
		endLine, end := reader.Position()
		start := before.Start
		switch n.(type) {
		case *ast.Link:
			n.SetAttributeString("reference_label_end", before.Start)
			start = n.Pos()
			link := n.(*ast.Link)
			if link.Reference == nil {
				// Reuse the block reader's container-aware whitespace handling;
				// raw source scanning would stop at a continuation line's '>'.
				reader.SetPosition(beforeLine, before)
				reader.Advance(1) // closing label bracket
				if reader.Peek() == '(' {
					reader.Advance(1)
					reader.SkipSpaces()
					if reader.Peek() == '<' {
						reader.Advance(1)
					}
					_, destination := reader.Position()
					stop := destination.Start + len(link.Destination)
					if destination.Start >= 0 && stop <= end.Start && bytes.HasPrefix(reader.Source()[destination.Start:], link.Destination) {
						n.SetAttributeString("reference_destination_start", destination.Start)
						n.SetAttributeString("reference_destination_end", stop)
					}
				}
				reader.SetPosition(endLine, end)
			}
		case *ast.Image:
			start = n.Pos()
		}
		n.SetAttributeString("source_start", start)
		n.SetAttributeString("source_end", end.Start)
	}
	return n
}

func (p referenceSourceParser) CloseBlock(parent ast.Node, reader text.Reader, pc parser.Context) {
	if closer, ok := p.InlineParser.(parser.CloseBlocker); ok {
		closer.CloseBlock(parent, reader, pc)
	}
}

func inlineReferenceTitle(title []byte) string {
	if title == nil {
		return ""
	}
	// Use Goldmark's own title decoding, then keep the expanded title on one
	// source line so reference links in quotes/lists retain their containers.
	var escaped bytes.Buffer
	w := bufio.NewWriter(&escaped)
	htmlrenderer.DefaultWriter.Write(w, title)
	_ = w.Flush()
	value := strings.NewReplacer("\\", "&#92;", "\r", "&#13;", "\n", "&#10;").Replace(escaped.String())
	return ` "` + value + `"`
}

func bareIssueInProse(source []byte, node *ast.Text, start, end int) bool {
	isToken := func(c byte) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_-./\\@", rune(c))
	}
	// Only parsed emphasis delimiters are exempt from the underscore token
	// guard. Underscores inside words and URL ranges remain protected.
	_, emphasis := node.Parent().(*ast.Emphasis)
	leadingEmphasis := emphasis && start == node.Segment.Start && node.PreviousSibling() == nil && start > 0 && source[start-1] == '_'
	trailingEmphasis := emphasis && end == node.Segment.Stop && node.NextSibling() == nil && end < len(source) && source[end] == '_'
	if start > 0 && isToken(source[start-1]) && !leadingEmphasis || end < len(source) && isToken(source[end]) && source[end] != '.' && !trailingEmphasis {
		return false
	}
	if end+1 < len(source) && source[end] == '.' && isToken(source[end+1]) {
		return false
	}
	if start >= 2 && source[start-1] == '[' && source[start-2] == '\\' {
		return false
	}
	return true
}
