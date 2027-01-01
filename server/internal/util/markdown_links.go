package util

import (
	"bytes"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// linkSpanParser is goldmark's link parser that also notes where in the source
// each destination is, which the AST does not keep.
type linkSpanParser struct {
	parser.InlineParser
	destSpans map[ast.Node]text.Segment
}

func (p *linkSpanParser) Parse(parent ast.Node, reader text.Reader, pc parser.Context) ast.Node {
	line, _ := reader.PeekLine()
	if len(line) == 0 || line[0] != ']' {
		return p.InlineParser.Parse(parent, reader, pc)
	}
	openLine, openSeg := reader.Position()
	n := p.InlineParser.Parse(parent, reader, pc)
	var dest []byte
	var ref *ast.ReferenceLink
	switch node := n.(type) {
	case *ast.Link:
		dest, ref = node.Destination, node.Reference
	case *ast.Image:
		dest, ref = node.Destination, node.Reference
	default:
		return n
	}
	if ref != nil || len(dest) == 0 {
		return n
	}
	endLine, endSeg := reader.Position()
	reader.SetPosition(openLine, openSeg)
	reader.Advance(1)
	if reader.Peek() == '(' {
		reader.Advance(1)
		reader.SkipSpaces()
		if reader.Peek() == '<' {
			reader.Advance(1)
		}
		_, destSeg := reader.Position()
		p.destSpans[n] = text.NewSegment(destSeg.Start, destSeg.Start+len(dest))
	}
	reader.SetPosition(endLine, endSeg)
	return n
}

func (p *linkSpanParser) CloseBlock(parent ast.Node, reader text.Reader, pc parser.Context) {
	p.InlineParser.(parser.CloseBlocker).CloseBlock(parent, reader, pc)
}

// ParseMarkdownLinks parses source and returns the document together with the
// source span of every inline link and image destination in it. A link quoted
// in a code span or block is text, not a link, and has no span. Neither does a
// reference-style link.
func ParseMarkdownLinks(source []byte) (ast.Node, map[ast.Node]text.Segment) {
	links := &linkSpanParser{
		InlineParser: parser.NewLinkParser(),
		destSpans:    map[ast.Node]text.Segment{},
	}
	inlineParsers := parser.DefaultInlineParsers()
	for i := range inlineParsers {
		if inlineParsers[i].Value == links.InlineParser {
			inlineParsers[i].Value = links
		}
	}
	doc := parser.NewParser(
		parser.WithBlockParsers(parser.DefaultBlockParsers()...),
		parser.WithInlineParsers(inlineParsers...),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
	).Parse(text.NewReader(source))

	spans := map[ast.Node]text.Segment{}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		var dest []byte
		switch node := n.(type) {
		case *ast.Link:
			dest = node.Destination
		case *ast.Image:
			dest = node.Destination
		}
		span, ok := links.destSpans[n]
		if ok && span.Start >= 0 && span.Stop <= len(source) && bytes.Equal(source[span.Start:span.Stop], dest) {
			spans[n] = span
		}
		return ast.WalkContinue, nil
	})
	return doc, spans
}
