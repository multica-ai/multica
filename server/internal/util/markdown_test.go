package util

import (
	"strings"
	"testing"
)

// The escaper must not double-escape its own output: a name containing a
// literal backslash stays one backslash to the reader.
func TestEscapeMarkdownInlineHandlesBackslashesFirst(t *testing.T) {
	if got := EscapeMarkdownInline(`a\*b`); got != `a\\\*b` {
		t.Fatalf("EscapeMarkdownInline(`a\\*b`) = %q, want %q", got, `a\\\*b`)
	}
}

// A name is one line of copy. Escaping the inline markers is not enough on its
// own: an intact line break ends the sentence the name was interpolated into,
// and the next line can open a heading, a list or a fence from user input.
func TestEscapeMarkdownInlineCollapsesLineBreaks(t *testing.T) {
	got := EscapeMarkdownInline("Ops\r\n# not a heading\rOps\n- not a list")

	for _, wrong := range []string{"\r", "\n"} {
		if strings.Contains(got, wrong) {
			t.Fatalf("line break %q survived escaping: %q", wrong, got)
		}
	}
	if want := "Ops # not a heading Ops - not a list"; got != want {
		t.Fatalf("EscapeMarkdownInline collapsed to %q, want %q", got, want)
	}
}

// The reason this escaper exists: a name that is itself a mention link must not
// read as the product addressing somebody. ParseMentions is what every trigger
// resolver and the compose surfaces use, so "escapes to zero mentions" is the
// property to pin rather than the exact backslashes.
func TestEscapeMarkdownInlineNeutralizesMentionLinks(t *testing.T) {
	name := "[@victim](mention://agent/0193b0a0-0000-7000-8000-000000000000)"
	if mentions := ParseMentions(name); len(mentions) != 1 {
		t.Fatalf("the raw name is a mention, so the fixture proves nothing: %+v", mentions)
	}
	if mentions := ParseMentions(EscapeMarkdownInline(name)); len(mentions) != 0 {
		t.Fatalf("escaped name still parses as a mention: %+v", mentions)
	}
}
