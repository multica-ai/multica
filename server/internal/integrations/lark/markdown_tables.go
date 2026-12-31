package lark

import (
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// larkCardMaxTables is how many tables one schema-2.0 `markdown` element may
// hold. Past it Feishu refuses the whole card (11310 "card table number over
// limit", reported by the send API as 230099), so the reply never arrives.
const larkCardMaxTables = 4

var gfmTableParser parser.Parser = goldmark.New(goldmark.WithExtensions(extension.Table)).Parser()

// downgradeExcessMarkdownTables keeps native tables while a reply fits the
// card limit. Over it, every table becomes a fenced text block, so one report
// reads the same throughout instead of switching style at the fifth table.
// Tables are found with the GFM parser, so pipes inside code blocks are left
// alone and tables nested in lists or quotes are counted too.
func downgradeExcessMarkdownTables(markdown string) string {
	source := []byte(markdown)
	var tables []*east.Table
	_ = ast.Walk(gfmTableParser.Parse(text.NewReader(source)), func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if table, ok := node.(*east.Table); ok && entering {
			tables = append(tables, table)
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	if len(tables) <= larkCardMaxTables {
		return markdown
	}
	var out strings.Builder
	last := 0
	for _, table := range tables {
		// The header row starts at its line's content, after any quote or
		// list marker; the delimiter row is not a node, so the table ends on
		// the last body row's line, or the line after the header without one.
		start := table.FirstChild().Pos()
		end := lineEnd(source, start)
		if body, ok := table.LastChild().(*east.TableRow); ok {
			end = lineEnd(source, body.Pos())
		} else if end < len(source) {
			end = lineEnd(source, end+1)
		}
		if end > start && source[end-1] == '\r' {
			end--
		}
		// The fences must stay in the table's container: keep its quote
		// markers and turn a list marker into the matching indentation.
		lineStart := strings.LastIndexByte(markdown[:start], '\n') + 1
		prefix := []byte(markdown[lineStart:start])
		for i, c := range prefix {
			if c != '>' && c != '\t' {
				prefix[i] = ' '
			}
		}
		out.WriteString(markdown[last:start])
		out.WriteString("```text\n")
		out.Write(prefix)
		out.WriteString(markdown[start:end])
		out.WriteString("\n")
		out.Write(prefix)
		out.WriteString("```")
		last = end
	}
	out.WriteString(markdown[last:])
	return out.String()
}

// lineEnd returns the index of the newline ending the line at pos, or the end
// of source.
func lineEnd(source []byte, pos int) int {
	for i := pos; i < len(source); i++ {
		if source[i] == '\n' {
			return i
		}
	}
	return len(source)
}
