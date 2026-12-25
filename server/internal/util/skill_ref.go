package util

import (
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// SkillRef represents an explicit skill link in markdown content, authored via
// the $ skill picker (or legacy / skill picker). Both `[$label](slash://skill/<id>)`
// and `[/label](slash://skill/<id>)` are accepted so older and newer clients
// interoperate seamlessly.
type SkillRef struct {
	Label string
	ID    string
}

var skillRefRe = regexp.MustCompile(`\[[/\$]((?:[^\]\\]|\\.)+)\]\(slash://skill/([^)]+)\)`)

type skillRefMatch struct {
	start, end int
	ref        SkillRef
}

func findSkillRefMatches(md string) []skillRefMatch {
	indices := skillRefRe.FindAllStringSubmatchIndex(md, -1)
	matches := make([]skillRefMatch, 0, len(indices))
	for _, m := range indices {
		label := strings.ReplaceAll(md[m[2]:m[3]], `\[`, "[")
		label = strings.ReplaceAll(label, `\]`, "]")
		label = strings.ReplaceAll(label, `\\`, `\`)
		matches = append(matches, skillRefMatch{
			start: m[0],
			end:   m[1],
			ref:   SkillRef{Label: label, ID: md[m[4]:m[5]]},
		})
	}
	return matches
}

// ExtractActiveSkillRefs extracts deduplicated explicit skill references from
// markdown using Goldmark's CommonMark AST. Links inside code blocks, inline
// code spans, images, and blockquotes are ignored so quoted excerpts or docs
// explaining the syntax never trigger skill execution or block steering.
func ExtractActiveSkillRefs(md string) []SkillRef {
	if !strings.Contains(md, "](slash://skill/") {
		return nil
	}
	matches := findSkillRefMatches(md)
	if len(matches) == 0 {
		return nil
	}
	source := []byte(md)
	active := make(map[int]bool, len(matches))
	doc := goldmark.DefaultParser().Parse(text.NewReader(source))
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if node.Kind() == ast.KindBlockquote {
			return ast.WalkSkipChildren, nil
		}
		if _, ok := node.(*ast.Image); ok {
			return ast.WalkSkipChildren, nil
		}
		link, ok := node.(*ast.Link)
		if !ok || !strings.HasPrefix(string(link.Destination), "slash://skill/") {
			return ast.WalkContinue, nil
		}
		_ = ast.Walk(link, func(child ast.Node, entering bool) (ast.WalkStatus, error) {
			if value, ok := child.(*ast.Text); ok && entering {
				for _, match := range matches {
					if match.start <= value.Segment.Start && value.Segment.Stop <= match.end {
						active[match.start] = true
					}
				}
			}
			return ast.WalkContinue, nil
		})
		return ast.WalkSkipChildren, nil
	})

	seen := make(map[string]struct{}, len(active))
	refs := make([]SkillRef, 0, len(active))
	for _, m := range matches {
		if !active[m.start] {
			continue
		}
		if _, dup := seen[m.ref.ID]; dup {
			continue
		}
		seen[m.ref.ID] = struct{}{}
		refs = append(refs, m.ref)
	}
	return refs
}

// PlainSkillRefs replaces every skill link with its bare label. Use it for text
// shown to an agent as reference, where a skill named in it must not be invoked.
func PlainSkillRefs(md string) string {
	matches := findSkillRefMatches(md)
	if len(matches) == 0 {
		return md
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		b.WriteString(md[last:m.start])
		b.WriteString(m.ref.Label)
		last = m.end
	}
	b.WriteString(md[last:])
	return b.String()
}

// HasActiveSkillRef reports whether md contains at least one active explicit
// skill selection outside code spans, code blocks, and blockquotes.
func HasActiveSkillRef(md string) bool {
	return len(ExtractActiveSkillRefs(md)) > 0
}
