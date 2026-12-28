package slack

import (
	"bytes"
	"sort"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	gmtext "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	// Priorities sit between goldmark's RawHTML (400) and Emphasis/Strikethrough
	// (500) so raw HTML tags and CommonMark autolinks are parsed first, while
	// Slack entities and bare URLs containing '_', '*', or '~' are consumed
	// before emphasis or strikethrough can split them.
	slackEntityParserPriority = 410
	bareURLParserPriority     = 450
)

var (
	kindSlackEntity = ast.NewNodeKind("SlackEntity")
	kindBareURL     = ast.NewNodeKind("SlackBareURL")

	slackMarkdownLinkParser = newSlackMarkdownLinkParser()
)

func newSlackMarkdownLinkParser() parser.Parser {
	inlines := append(
		parser.DefaultInlineParsers(),
		util.Prioritized(&slackEntityParser{}, slackEntityParserPriority),
		util.Prioritized(&bareURLParser{}, bareURLParserPriority),
	)
	p := parser.NewParser(
		parser.WithBlockParsers(parser.DefaultBlockParsers()...),
		parser.WithInlineParsers(inlines...),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
	)
	md := goldmark.New(
		goldmark.WithParser(p),
		goldmark.WithExtensions(extension.Strikethrough),
	)
	return md.Parser()
}

type slackEntityNode struct {
	ast.BaseInline
}

func (*slackEntityNode) Kind() ast.NodeKind { return kindSlackEntity }
func (n *slackEntityNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

type bareURLNode struct {
	ast.BaseInline
	Segment gmtext.Segment
}

func (*bareURLNode) Kind() ast.NodeKind { return kindBareURL }
func (n *bareURLNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

// slackEntityParser consumes Slack mrkdwn angle-bracket entities such as
// <@U123>, <#C123>, <!subteam^S123>, and <https://example.com|label> so inner
// URLs or formatting characters are never rewritten as bare prose URLs.
type slackEntityParser struct{}

func (*slackEntityParser) Trigger() []byte {
	return []byte{'<'}
}

func (*slackEntityParser) Parse(_ ast.Node, block gmtext.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if len(line) < 3 || line[0] != '<' {
		return nil
	}
	rest := line[1:]
	hasProtectedPrefix := rest[0] == '@' || rest[0] == '#' || rest[0] == '!' ||
		bytes.HasPrefix(rest, []byte("https://")) ||
		bytes.HasPrefix(rest, []byte("http://")) ||
		bytes.HasPrefix(rest, []byte("mailto:")) ||
		bytes.HasPrefix(rest, []byte("tel:"))
	if !hasProtectedPrefix {
		return nil
	}
	for i := 1; i < len(line); i++ {
		switch line[i] {
		case '>':
			if i == 1 {
				return nil
			}
			block.Advance(i + 1)
			return &slackEntityNode{}
		case '\n', '\r', '<':
			return nil
		}
	}
	return nil
}

// bareURLParser matches bare http:// and https:// URLs in prose by triggering
// on ':' (which goldmark dispatches even immediately after CJK characters or
// full-width punctuation) and validating the preceding scheme in the contiguous
// trailing *ast.Text node.
type bareURLParser struct{}

func (*bareURLParser) Trigger() []byte {
	return []byte{':'}
}

func (*bareURLParser) Parse(parent ast.Node, block gmtext.Reader, _ parser.Context) ast.Node {
	line, seg := block.PeekLine()
	if !bytes.HasPrefix(line, []byte("://")) {
		return nil
	}
	lastText, ok := parent.LastChild().(*ast.Text)
	if !ok || lastText.SoftLineBreak() || lastText.HardLineBreak() || lastText.Segment.Stop != seg.Start {
		return nil
	}
	source := block.Source()
	prevBytes := lastText.Segment.Value(source)
	var schemeNameLen int
	switch {
	case bytes.HasSuffix(prevBytes, []byte("https")):
		schemeNameLen = len("https")
	case bytes.HasSuffix(prevBytes, []byte("http")):
		schemeNameLen = len("http")
	default:
		return nil
	}

	urlStart := seg.Start - schemeNameLen
	if !isBareURLPrefixAllowed(source, urlStart) {
		return nil
	}

	afterScheme := seg.Start + len("://")
	urlEnd, ok := scanBareURL(source, urlStart, afterScheme, seg.Stop)
	if !ok {
		return nil
	}

	if lastText.Segment.Start == urlStart {
		parent.RemoveChild(parent, lastText)
	} else {
		lastText.Segment = lastText.Segment.WithStop(urlStart)
	}
	block.Advance(urlEnd - seg.Start)

	node := &bareURLNode{Segment: gmtext.NewSegment(urlStart, urlEnd)}
	node.SetPos(urlStart)
	return node
}

// normalizeSlackMarkdownLinks wraps bare http/https URLs outside code, raw
// HTML, Slack entities, and existing link constructs in CommonMark
// angle-bracket autolinks (<url>).
//
// Slack's Block Kit markdown parser fails to recognize bare URLs that touch
// adjacent CJK characters or full-width punctuation (for example "：https://...")
// as clickable link elements. Wrapping bare URLs in <...> satisfies CommonMark
// autolink syntax for markdown blocks while also matching formatMrkdwn's
// reSlackEntity rule so the plain-text notification fallback preserves them as
// clickable Slack mrkdwn links without escaping angle brackets.
func normalizeSlackMarkdownLinks(input string) string {
	if input == "" || (!strings.Contains(input, "http://") && !strings.Contains(input, "https://")) {
		return input
	}

	source := []byte(input)
	doc := slackMarkdownLinkParser.Parse(gmtext.NewReader(source))

	var spans []gmtext.Segment
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.Link, *ast.Image, *ast.AutoLink, *ast.CodeSpan,
			*ast.CodeBlock, *ast.FencedCodeBlock, *ast.RawHTML, *ast.HTMLBlock,
			*slackEntityNode:
			return ast.WalkSkipChildren, nil
		case *bareURLNode:
			spans = append(spans, n.Segment)
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	if len(spans) == 0 {
		return input
	}

	sort.Slice(spans, func(i, j int) bool { return spans[i].Start < spans[j].Start })

	var out strings.Builder
	out.Grow(len(input) + len(spans)*2)
	last := 0
	for _, span := range spans {
		if span.Start < last || span.Start >= span.Stop || span.Stop > len(input) {
			continue
		}
		out.WriteString(input[last:span.Start])
		out.WriteByte('<')
		out.WriteString(input[span.Start:span.Stop])
		out.WriteByte('>')
		last = span.Stop
	}
	if last == 0 {
		return input
	}
	out.WriteString(input[last:])
	return out.String()
}

func isBareURLPrefixAllowed(source []byte, start int) bool {
	if start == 0 {
		return true
	}
	// An odd run of immediately preceding backslashes would turn "<url>" into
	// an escaped "\<" in Markdown, breaking the autolink.
	backslashes := 0
	for j := start - 1; j >= 0 && source[j] == '\\'; j-- {
		backslashes++
	}
	if backslashes%2 == 1 {
		return false
	}
	prev := source[start-1]
	if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') {
		return false
	}
	return prev != '_' && prev != '+' && prev != '<'
}

func scanBareURL(source []byte, start, afterScheme, limit int) (int, bool) {
	j := afterScheme
	parenDepth, squareDepth, braceDepth := 0, 0, 0
	authorityChecked := false
	for j < limit {
		b := source[j]
		if !isBareURLScanByte(b) {
			break
		}
		if !authorityChecked && (b == '/' || b == '?' || b == '#') {
			// Validate the authority before scanning the rest of the line so
			// repeated invalid-authority inputs like "https:///https:///..."
			// fail at the first delimiter instead of rescanning in O(n^2).
			if !hasValidURLAuthority(source[afterScheme:j]) {
				return 0, false
			}
			authorityChecked = true
		}
		switch b {
		case '(':
			parenDepth++
		case ')':
			if parenDepth == 0 {
				goto done
			}
			parenDepth--
		case '[':
			squareDepth++
		case ']':
			if squareDepth == 0 {
				goto done
			}
			squareDepth--
		case '{':
			braceDepth++
		case '}':
			if braceDepth == 0 {
				goto done
			}
			braceDepth--
		}
		j++
	}
done:
	end := trimTrailingBareURLPunct(source, start, j)
	if end <= afterScheme {
		return 0, false
	}
	if !hasValidURLAuthority(source[afterScheme:end]) {
		return 0, false
	}
	return end, true
}

func isBareURLScanByte(b byte) bool {
	if b <= 0x20 || b >= 0x7F {
		return false
	}
	switch b {
	case '<', '>', '"', '\\', '`', '|':
		return false
	default:
		return true
	}
}

func trimTrailingBareURLPunct(source []byte, start, end int) int {
	for end > start {
		last := source[end-1]
		switch last {
		case '?', '!', '.', ',', ':', '*', '_', '~', '\'', '"':
			end--
			continue
		case ';':
			if endsWithHTMLEntity(source[start:end]) {
				return end
			}
			end--
			continue
		}
		break
	}
	return end
}

// endsWithHTMLEntity reports whether u ends with an entity such as "&amp;" or
// "&#38;". It scans left from the final ';' only, so trimming a long run of
// ';' stays linear.
func endsWithHTMLEntity(u []byte) bool {
	i := len(u) - 2
	alnum := 0
	for i >= 0 && isASCIIAlnum(u[i]) {
		alnum++
		i--
	}
	if i >= 0 && u[i] == '#' {
		i--
	}
	return alnum > 0 && i >= 0 && u[i] == '&'
}

func isASCIIAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func hasValidURLAuthority(afterScheme []byte) bool {
	authority := afterScheme
	if cut := bytes.IndexAny(authority, "/?#"); cut >= 0 {
		authority = authority[:cut]
	}
	if at := bytes.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
	}
	if len(authority) == 0 {
		return false
	}
	host := authority
	if host[0] == '[' {
		if closeBracket := bytes.IndexByte(host, ']'); closeBracket > 1 {
			host = host[1:closeBracket]
		} else {
			return false
		}
	} else if colon := bytes.IndexByte(host, ':'); colon >= 0 {
		host = host[:colon]
	}
	if len(host) == 0 {
		return false
	}
	for _, c := range host {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			return true
		}
	}
	return false
}
