package util

import "strings"

// markdownBreakReplacer collapses the line breaks in a caller-supplied name to
// single spaces. Escaping alone leaves a break intact, and a name containing
// one would end the sentence it was interpolated into: whatever follows starts
// a new block, so `# heading`, a list or a fence can be opened from a name.
var markdownBreakReplacer = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ")

// markdownInlineEscaper neutralizes the inline markdown metacharacters in
// member-authored names before they are interpolated into rendered copy.
//
// Backslash goes first so it never double-escapes an escape this adds. Only
// inline constructs are covered: these strings are interpolated mid-sentence,
// never at the start of a line, so block markers like `#` and `-` are inert
// once the line breaks are gone (see EscapeMarkdownInline).
var markdownInlineEscaper = strings.NewReplacer(
	`\`, `\\`,
	"`", "\\`",
	`*`, `\*`,
	`_`, `\_`,
	`~`, `\~`,
	`[`, `\[`,
	`]`, `\]`,
	`<`, `\<`,
)

// EscapeMarkdownInline renders s as literal inline text inside a sentence some
// other product surface will render as markdown.
//
// Names are user input and are not restricted to plain text: an agent or
// workspace name is only checked non-empty (agent.go CreateAgent/UpdateAgent),
// so `**Ops**` would otherwise bold part of the sentence, a backtick would open
// a code span that swallows the rest of it, and a full `[@x](mention://agent/…)`
// would render as an actionable-looking mention inside copy the reader takes
// for the product's own words — a system notice that appears to address
// somebody. Callers interpolating a name into copy must run it through here
// rather than compose the sentence around the raw value.
func EscapeMarkdownInline(s string) string {
	if strings.ContainsAny(s, "\r\n") {
		s = markdownBreakReplacer.Replace(s)
	}
	return markdownInlineEscaper.Replace(s)
}
