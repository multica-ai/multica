package util

import (
	"bytes"
	"html"
	"regexp"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	goldmarkhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	goldmarkutil "github.com/yuin/goldmark/util"
	nethtml "golang.org/x/net/html"
)

// Mention represents a parsed @mention from markdown content.
type Mention struct {
	Type string // "member", "agent", "squad", "issue", or "all"
	ID   string // user_id, agent_id, issue_id, or "all"; a UUID is in its canonical lowercase form
}

// MentionOccurrence records one canonical mention link in markdown content
// along with its exact byte range [Start, End) and raw markdown slice.
type MentionOccurrence struct {
	Mention
	Start int
	End   int
	Raw   string
}

// MentionRe matches [@Label](mention://type/id) or [Label](mention://issue/id) in markdown.
// The @ prefix is optional to support issue mentions which use [MUL-123](mention://issue/...).
// Uses .+? (non-greedy) instead of [^\]]* so labels containing square brackets
// (e.g. "David[TF]") are matched correctly — the ](mention:// anchor is specific
// enough to prevent over-matching.
var MentionRe = regexp.MustCompile(`\[@?(.+?)\]\(mention://(member|agent|squad|issue|all)/([0-9a-fA-F-]+|all)\)`)

var canonicalMentionRe = regexp.MustCompile("^" + MentionRe.String() + "$")

// IsMentionAll returns true if the mention is an @all mention.
func (m Mention) IsMentionAll() bool {
	return m.Type == "all"
}

// ParseMentions extracts deduplicated mentions from markdown content.
// Mentions inside fenced code blocks or inline code spans are ignored — they
// document the mention syntax rather than trigger an agent run. Mentions in
// blockquotes are still returned on purpose.
//
// The walk uses goldmark's CommonMark AST and only considers Link nodes, so
// code spans, fenced blocks (including nested-in-blockquote and CommonMark
// fence-length rules), and multiline code spans are excluded without a
// hand-rolled scanner.
// Each link must also use MentionRe's canonical inline source form and have
// visible label text. Reference links and other Markdown link forms are inert.
func ParseMentions(content string) []Mention {
	return uniqueMentions(ParseMentionOccurrences(content))
}

func uniqueMentions(occurrences []MentionOccurrence) []Mention {
	if len(occurrences) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(occurrences))
	result := make([]Mention, 0, len(occurrences))
	for _, occ := range occurrences {
		key := occ.Type + ":" + occ.ID
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, occ.Mention)
	}
	return result
}

// ParseMentionOccurrences extracts every canonical mention link in markdown
// content in source order with its exact byte range [Start, End). Unlike a
// line-level regex scan, CommonMark AST parsing isolates each link span so
// earlier brackets or Markdown links on the same line (e.g. `[Web]` or
// `[PR #1](https://...)`) never shift a mention's Start offset.
func ParseMentionOccurrences(content string) []MentionOccurrence {
	occurrences, _ := parseMentionOccurrences(content, false)
	return occurrences
}

// ParseCommentTriggerMentions ignores crossed-out agent and squad requests.
// Report their presence so a member's edit cannot wake an implicit assignee.
// Other consumers (including guest validation) still use ParseMentions.
func ParseCommentTriggerMentions(content string) ([]Mention, bool) {
	occurrences, struck := parseMentionOccurrences(content, strings.Contains(content, "~~"))
	return uniqueMentions(occurrences), struck
}

// The clients use remark-gfm with singleTilde disabled. Goldmark's default
// parser also accepts single tildes, so only pass it double delimiters.
type doubleTildeParser struct{ parser.InlineParser }

func (p doubleTildeParser) Parse(parent ast.Node, r text.Reader, ctx parser.Context) ast.Node {
	line, _ := r.PeekLine()
	if len(line) < 2 || line[1] != '~' {
		return nil
	}
	return p.InlineParser.Parse(parent, r, ctx)
}

func struckMention(link *ast.Link) bool {
	for node := link.Parent(); node != nil; node = node.Parent() {
		if _, ok := node.(*extast.Strikethrough); ok {
			return true
		}
	}
	_, ok := link.FirstChild().(*extast.Strikethrough)
	return ok && link.ChildCount() == 1
}

func parseMentionOccurrences(content string, filterStrikes bool) ([]MentionOccurrence, bool) {
	source := []byte(content)
	links := &mentionLinkParser{InlineParser: parser.NewLinkParser(), spans: make(map[*ast.Link]text.Segment)}
	inlineParsers := parser.DefaultInlineParsers()
	for i := range inlineParsers {
		if inlineParsers[i].Value == links.InlineParser {
			inlineParsers[i].Value = links
		}
	}
	if filterStrikes {
		inlineParsers = append(inlineParsers, goldmarkutil.Prioritized(doubleTildeParser{extension.NewStrikethroughParser()}, 500))
	}
	struck := false
	markdown := parser.NewParser(
		parser.WithBlockParsers(parser.DefaultBlockParsers()...),
		parser.WithInlineParsers(inlineParsers...),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
	)
	doc := markdown.Parse(text.NewReader(source))
	var result []MentionOccurrence
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if _, ok := n.(*ast.Image); ok {
			return ast.WalkSkipChildren, nil
		}
		link, ok := n.(*ast.Link)
		if !ok {
			return ast.WalkContinue, nil
		}
		span := links.spans[link]
		mention, ok := parseMentionLink(link, span, source)
		if !ok {
			return ast.WalkContinue, nil
		}
		if filterStrikes && (mention.Type == "agent" || mention.Type == "squad") && struckMention(link) {
			struck = true
			return ast.WalkContinue, nil
		}
		result = append(result, MentionOccurrence{
			Mention: mention,
			Start:   span.Start,
			End:     span.Stop,
			Raw:     string(span.Value(source)),
		})
		return ast.WalkContinue, nil
	})
	return result, struck
}

// PlainMentions replaces every mention that would notify or start someone
// (member, agent, squad, all) with its bare @label. Issue links stay links.
func PlainMentions(content string) string {
	if !strings.Contains(content, "](mention://") {
		return content
	}
	var b strings.Builder
	last := 0
	for _, occ := range ParseMentionOccurrences(content) {
		if occ.Type == "issue" || occ.Start < last {
			continue
		}
		label := strings.TrimPrefix(occ.Raw, "[")
		label = label[:strings.LastIndex(label, "](mention://")]
		b.WriteString(content[last:occ.Start])
		b.WriteString("@" + strings.TrimPrefix(label, "@"))
		last = occ.End
	}
	b.WriteString(content[last:])
	return b.String()
}

// Goldmark links expose their start, but not their end. Record the span while
// its link parser owns the reader, before inline nodes lose that boundary.
type mentionLinkParser struct {
	parser.InlineParser
	spans map[*ast.Link]text.Segment
}

func (p *mentionLinkParser) Parse(parent ast.Node, reader text.Reader, context parser.Context) ast.Node {
	n := p.InlineParser.Parse(parent, reader, context)
	if link, ok := n.(*ast.Link); ok {
		_, end := reader.Position()
		p.spans[link] = text.NewSegment(link.Pos(), end.Start)
	}
	return n
}

func (p *mentionLinkParser) CloseBlock(parent ast.Node, reader text.Reader, context parser.Context) {
	// Preserve the link parser's cleanup of unmatched openers between blocks.
	p.InlineParser.(parser.CloseBlocker).CloseBlock(parent, reader, context)
}

func parseMentionLink(link *ast.Link, span text.Segment, source []byte) (Mention, bool) {
	if link.Reference != nil || len(link.Title) != 0 {
		return Mention{}, false
	}
	raw := span.Value(source)
	m := canonicalMentionRe.FindSubmatchIndex(raw)
	if m == nil {
		return Mention{}, false
	}
	mention := Mention{Type: string(raw[m[4]:m[5]]), ID: string(raw[m[6]:m[7]])}
	if string(link.Destination) != "mention://"+mention.Type+"/"+mention.ID {
		return Mention{}, false
	}
	// Callers compare and deduplicate IDs as strings, against IDs read from the
	// database too, so every spelling of one UUID has to come out the same.
	if id, err := ParseUUID(mention.ID); err == nil {
		mention.ID = UUIDToString(id)
	}

	var label strings.Builder
	hasRawHTML := false
	_ = ast.Walk(link, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			if _, ok := n.(*ast.Image); ok {
				return ast.WalkSkipChildren, nil
			}
			if _, ok := n.(*ast.RawHTML); ok {
				hasRawHTML = true
			}
			if node, ok := n.(*ast.Text); ok {
				value := node.Segment.Value(source)
				if !node.IsRaw() {
					value = goldmarkutil.UnescapePunctuations(value)
					label.WriteString(html.UnescapeString(string(value)))
				} else {
					label.Write(value)
				}
			}
		}
		return ast.WalkContinue, nil
	})
	labelText := label.String()
	if hasRawHTML {
		labelText = renderedMentionLabelText(link, source)
	}
	firstVisible := true
	for _, r := range labelText {
		if unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || r == '\u2800' {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			if firstVisible && r == '@' {
				firstVisible = false
				continue
			}
			return mention, true
		}
	}
	return Mention{}, false
}

// Raw HTML changes which text survives the frontend's rehype-raw/sanitize
// pipeline. Parse the rendered fragment so script raw-text rules (including
// case, attributes, and self-closing syntax) match HTML rather than Markdown.
// This HTML is only inspected in memory; it is never served or executed.
func renderedMentionLabelText(link *ast.Link, source []byte) string {
	var rendered bytes.Buffer
	markdown := goldmark.New(goldmark.WithExtensions(extension.Strikethrough), goldmark.WithRendererOptions(goldmarkhtml.WithUnsafe()))
	if err := markdown.Renderer().Render(&rendered, source, link); err != nil {
		return ""
	}
	doc, err := nethtml.Parse(&rendered)
	if err != nil {
		return ""
	}
	var label strings.Builder
	var collect func(*nethtml.Node)
	collect = func(n *nethtml.Node) {
		// markdownSanitizeSchema strips scripts. parse5 stores template
		// contents in a separate fragment, so sanitization also drops them
		// when unwrapping the template. x/net/html keeps them as children.
		// Other disallowed tags, such as style, are unwrapped, keeping text.
		if n.Type == nethtml.ElementNode && (n.Data == "script" || n.Data == "template") {
			return
		}
		if n.Type == nethtml.TextNode {
			label.WriteString(n.Data)
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			collect(child)
		}
	}
	// Only the generated anchor is the mention label. Raw closing tags can
	// move text outside it; that text must not validate an empty mention.
	for node := range doc.Descendants() {
		if node.Type == nethtml.ElementNode && node.Data == "a" {
			collect(node)
			break
		}
	}
	return label.String()
}

// HasMentionAll returns true if any mention in the slice is an @all mention.
func HasMentionAll(mentions []Mention) bool {
	for _, m := range mentions {
		if m.IsMentionAll() {
			return true
		}
	}
	return false
}
