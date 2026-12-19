package sharecrm

import (
	"fmt"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

var plainTextMD = goldmark.New(goldmark.WithExtensions(extension.GFM))

// stripMarkdown renders Markdown AST into clean plain text for ShareCRM, which
// delivers outbound messages as plain text. Using Goldmark preserves underscores
// in identifiers/URLs and verbatim code blocks while formatting links, lists,
// blockquotes, and tables readably.
func stripMarkdown(src string) string {
	if strings.TrimSpace(src) == "" {
		return strings.TrimSpace(src)
	}
	source := []byte(strings.ReplaceAll(src, "\r\n", "\n"))
	doc := plainTextMD.Parser().Parse(text.NewReader(source))
	r := &plainTextRenderer{source: source}
	r.renderChildren(doc)
	return strings.TrimSpace(r.buf.String())
}

type plainTextRenderer struct {
	source    []byte
	buf       strings.Builder
	quoteNest int
	listStack []listState
}

type listState struct {
	ordered bool
	next    int
}

func (r *plainTextRenderer) renderChildren(n ast.Node) {
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		r.renderNode(child)
	}
}

func (r *plainTextRenderer) renderNode(n ast.Node) {
	switch node := n.(type) {
	case *ast.Document:
		r.renderChildren(node)

	case *ast.Heading, *ast.Paragraph:
		r.ensureBlockBreak()
		r.renderInlineChildren(node)
		r.ensureNewline()

	case *ast.TextBlock:
		r.ensureLineStart()
		r.renderInlineChildren(node)
		r.ensureNewline()

	case *ast.Blockquote:
		r.ensureBlockBreak()
		r.quoteNest++
		r.renderChildren(node)
		r.quoteNest--
		r.ensureNewline()

	case *ast.List:
		if len(r.listStack) == 0 {
			r.ensureBlockBreak()
		} else {
			r.ensureNewline()
		}
		start := node.Start
		if start == 0 {
			start = 1
		}
		r.listStack = append(r.listStack, listState{ordered: node.IsOrdered(), next: start})
		r.renderChildren(node)
		r.listStack = r.listStack[:len(r.listStack)-1]
		r.ensureNewline()

	case *ast.ListItem:
		r.ensureNewline()
		r.writeLinePrefix()
		indent := strings.Repeat("  ", max(0, len(r.listStack)-1))
		r.buf.WriteString(indent)
		if len(r.listStack) > 0 {
			top := &r.listStack[len(r.listStack)-1]
			if top.ordered {
				fmt.Fprintf(&r.buf, "%d. ", top.next)
				top.next++
			} else {
				r.buf.WriteString("- ")
			}
		}
		for child := node.FirstChild(); child != nil; child = child.NextSibling() {
			switch c := child.(type) {
			case *ast.Paragraph:
				if c != node.FirstChild() {
					r.ensureBlockBreak()
					r.writeLinePrefix()
					r.buf.WriteString(indent + "  ")
				}
				r.renderInlineChildren(c)
			case *ast.TextBlock:
				if c != node.FirstChild() {
					r.ensureNewline()
					r.writeLinePrefix()
					r.buf.WriteString(indent + "  ")
				}
				r.renderInlineChildren(c)
			default:
				r.renderNode(child)
			}
		}
		r.ensureNewline()

	case *ast.CodeBlock:
		r.ensureBlockBreak()
		r.writeCodeLines(node.Lines())
		r.ensureNewline()

	case *ast.FencedCodeBlock:
		r.ensureBlockBreak()
		r.writeCodeLines(node.Lines())
		r.ensureNewline()

	case *ast.ThematicBreak:
		r.ensureBlockBreak()
		r.writeLinePrefix()
		r.buf.WriteString("---")
		r.ensureNewline()

	case *ast.HTMLBlock:
		r.ensureBlockBreak()
		r.writeCodeLines(node.Lines())
		r.ensureNewline()

	case *extast.Table:
		r.ensureBlockBreak()
		for row := node.FirstChild(); row != nil; row = row.NextSibling() {
			r.ensureNewline()
			r.writeLinePrefix()
			first := true
			for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
				if !first {
					r.buf.WriteString(" | ")
				}
				first = false
				r.renderInlineChildren(cell)
			}
			r.ensureNewline()
		}

	default:
		r.renderInline(node)
	}
}

func (r *plainTextRenderer) renderInlineChildren(n ast.Node) {
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		r.renderInline(child)
	}
}

func (r *plainTextRenderer) renderInline(n ast.Node) {
	switch node := n.(type) {
	case *ast.Text:
		r.writeInlineText(string(node.Segment.Value(r.source)))
		if node.HardLineBreak() || node.SoftLineBreak() {
			r.buf.WriteByte('\n')
			r.writeLinePrefix()
		}

	case *ast.String:
		r.writeInlineText(string(node.Value))

	case *ast.CodeSpan:
		r.ensureInlinePrefix()
		for child := node.FirstChild(); child != nil; child = child.NextSibling() {
			if t, ok := child.(*ast.Text); ok {
				r.buf.Write(t.Segment.Value(r.source))
			} else if s, ok := child.(*ast.String); ok {
				r.buf.Write(s.Value)
			}
		}

	case *ast.Emphasis:
		r.renderInlineChildren(node)

	case *extast.Strikethrough:
		r.renderInlineChildren(node)

	case *extast.TaskCheckBox:
		r.ensureInlinePrefix()
		if node.IsChecked {
			r.buf.WriteString("[x] ")
		} else {
			r.buf.WriteString("[ ] ")
		}

	case *ast.AutoLink:
		r.ensureInlinePrefix()
		r.buf.Write(node.Label(r.source))

	case *ast.Link:
		label := strings.TrimSpace(r.collectInlineText(node))
		dest := string(node.Destination)
		r.ensureInlinePrefix()
		if strings.HasPrefix(dest, "mention://") || dest == "" || label == dest {
			if label != "" {
				r.buf.WriteString(label)
			} else {
				r.buf.WriteString(dest)
			}
			return
		}
		if label == "" {
			r.buf.WriteString(dest)
			return
		}
		r.buf.WriteString(label)
		r.buf.WriteString(" (")
		r.buf.WriteString(dest)
		r.buf.WriteByte(')')

	case *ast.Image:
		alt := strings.TrimSpace(r.collectInlineText(node))
		dest := string(node.Destination)
		r.ensureInlinePrefix()
		switch {
		case alt != "" && dest != "" && alt != dest:
			r.buf.WriteString(alt)
			r.buf.WriteString(" (")
			r.buf.WriteString(dest)
			r.buf.WriteByte(')')
		case dest != "":
			r.buf.WriteString(dest)
		default:
			r.buf.WriteString(alt)
		}

	case *ast.RawHTML:
		r.ensureInlinePrefix()
		for i := 0; i < node.Segments.Len(); i++ {
			seg := node.Segments.At(i)
			r.buf.Write(seg.Value(r.source))
		}

	default:
		r.renderInlineChildren(node)
	}
}

func (r *plainTextRenderer) collectInlineText(n ast.Node) string {
	sub := &plainTextRenderer{source: r.source}
	sub.renderInlineChildren(n)
	return sub.buf.String()
}

func (r *plainTextRenderer) writeCodeLines(lines *text.Segments) {
	if lines == nil {
		return
	}
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		line := strings.TrimRight(string(seg.Value(r.source)), "\r\n")
		r.writeLinePrefix()
		r.buf.WriteString(line)
		r.buf.WriteByte('\n')
	}
}

func (r *plainTextRenderer) writeInlineText(s string) {
	if s == "" {
		return
	}
	parts := strings.Split(s, "\n")
	for i, part := range parts {
		if i > 0 {
			r.buf.WriteByte('\n')
		}
		r.ensureInlinePrefix()
		r.buf.WriteString(part)
	}
}

func (r *plainTextRenderer) ensureInlinePrefix() {
	if r.buf.Len() == 0 || strings.HasSuffix(r.buf.String(), "\n") {
		r.writeLinePrefix()
	}
}

func (r *plainTextRenderer) ensureLineStart() {
	if r.buf.Len() > 0 && !strings.HasSuffix(r.buf.String(), "\n") {
		r.buf.WriteByte('\n')
	}
	r.writeLinePrefix()
}

func (r *plainTextRenderer) writeLinePrefix() {
	if r.quoteNest <= 0 {
		return
	}
	for i := 0; i < r.quoteNest; i++ {
		r.buf.WriteString("> ")
	}
}

func (r *plainTextRenderer) ensureNewline() {
	if r.buf.Len() > 0 && !strings.HasSuffix(r.buf.String(), "\n") {
		r.buf.WriteByte('\n')
	}
}

func (r *plainTextRenderer) ensureBlockBreak() {
	if r.buf.Len() == 0 {
		return
	}
	s := r.buf.String()
	if strings.HasSuffix(s, "\n\n") {
		return
	}
	if strings.HasSuffix(s, "\n") {
		r.buf.WriteByte('\n')
		return
	}
	r.buf.WriteString("\n\n")
}
