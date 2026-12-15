package contentscreen

import (
	"context"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/pkg/redact"
)

// maxScanBytes bounds the built-in screen on one text, as comment secret
// scanning bounds its own scan: the most storage a description or comment
// within its limit can take.
const maxScanBytes = fieldlimit.IssueDescriptionMaxBytes

// Builtin replaces the credentials pkg/redact's reportable rules recognise
// (redact.Find): the detector comment secret scanning uses, so the shapes
// it catches and the placeholders it writes are the same on every field.
// Markdown-escaped tokens (ghp\_…), as the editor writes them, are found
// too. It needs no configuration and never fails.
//
// A replacement never makes a text longer than it was: where a descriptive
// placeholder would, a shorter one is used (redact.ReplaceFitting), so
// screening never pushes a text past a length limit it was within.
type Builtin struct{}

func (Builtin) Screen(_ context.Context, req Request) (Result, error) {
	return Builtin{}.screen(req.Texts), nil
}

func (Builtin) screen(texts []string) Result {
	out := Result{Texts: make([]string, len(texts))}
	for i, t := range texts {
		ms := redact.FindBoundedMarkdownEscaped(t, maxScanBytes)
		if len(ms) == 0 {
			out.Texts[i] = t
			continue
		}
		out.Texts[i] = redact.ReplaceFitting(t, ms, utf8.RuneCountInString(t))
		out.Redactions += len(ms)
	}
	return out
}
