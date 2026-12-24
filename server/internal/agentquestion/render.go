package agentquestion

import (
	"strings"
)

// RenderQuestion returns the comment body for a question: the agent's own
// text, then each question as plain Markdown. This is what any client that
// does not draw the card shows, and what an agent reading the issue later
// sees.
func RenderQuestion(p Payload) string {
	var b strings.Builder
	if t := strings.TrimSpace(p.Text); t != "" {
		b.WriteString(t)
		b.WriteString("\n\n")
	}
	for i, q := range p.Questions {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("**")
		b.WriteString(escapeInline(q.Title))
		b.WriteString("**")
		if q.Type == TypeMultiple {
			b.WriteString(" (choose one or more)")
		}
		if q.Description != "" {
			b.WriteString("\n")
			b.WriteString(escapeInline(q.Description))
		}
		for _, o := range q.Options {
			b.WriteString("\n- ")
			b.WriteString(escapeInline(o.Label))
			if o.Recommended {
				b.WriteString(" (recommended)")
			}
			if o.Description != "" {
				b.WriteString(": ")
				b.WriteString(escapeInline(o.Description))
			}
		}
		if q.OtherAllowed() {
			b.WriteString("\n- Other (write your own answer)")
		}
	}
	return b.String()
}

// unansweredGuidance tells the agent what an unanswered question means. It
// travels with the answer, so an agent whose brief predates it still reads it.
const unansweredGuidance = "For each question marked \"Not answered\", go with your recommended option or your own judgment and say what you chose. " +
	"Leaving a question unanswered is not approval: ask again before anything that needs a person's go-ahead."

// RenderAnswer returns the body of a member's answer comment. It is the text
// the asking agent receives as its trigger comment on the next run, so it
// names every question and both the label and the id of each chosen option,
// says which questions were left unanswered, and ends with any annotations and
// the optional card-level supplemental note.
//
// No value may turn into a mention link: the answer is routed to the asking
// agent only, and a mention in it would start someone else. Every value is
// escaped, except an annotation's note, which is Markdown that
// NormalizeAnnotations already cleared of mention links.
func RenderAnswer(p Payload, answer AnswerPayload) string {
	byID := make(map[string]Answer, len(answer.Answers))
	for _, a := range answer.Answers {
		byID[a.QuestionID] = a
	}
	var b strings.Builder
	b.WriteString("Answered the question:")
	unanswered := false
	for _, q := range p.Questions {
		// The title stays plain text: this body is also the run's one-line
		// trigger summary, where Markdown markers would show as-is.
		b.WriteString("\n\n")
		b.WriteString(escapeInline(q.Title))
		a, ok := byID[q.ID]
		if !ok {
			unanswered = true
			b.WriteString("\n- Not answered")
			continue
		}
		labels := make(map[string]string, len(q.Options))
		for _, o := range q.Options {
			labels[o.ID] = o.Label
		}
		for _, id := range a.OptionIDs {
			b.WriteString("\n- ")
			b.WriteString(escapeInline(labels[id]))
			b.WriteString(" (`")
			b.WriteString(id)
			b.WriteString("`)")
		}
		if a.Other != "" {
			b.WriteString("\n- Other: ")
			b.WriteString(escapeInline(a.Other))
		}
	}
	if unanswered {
		b.WriteString("\n\n")
		b.WriteString(unansweredGuidance)
	}
	if len(answer.Annotations) > 0 {
		b.WriteString("\n\nAnnotations:")
		for _, a := range answer.Annotations {
			b.WriteString("\n\n")
			writeQuote(&b, a.Quote)
			b.WriteString("\n\n")
			b.WriteString(a.Note)
		}
	}
	if note := strings.TrimSpace(answer.Note); note != "" {
		b.WriteString("\n\nAdditional note:\n")
		b.WriteString(escapeMultiline(note))
	}
	return b.String()
}

// escapeInline makes s render as the literal text it is. It backslash-escapes
// the Markdown characters that start links, emphasis, code, HTML and headings,
// and folds line breaks into spaces so a value stays on its own list line.
func escapeInline(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	var b strings.Builder
	b.Grow(len(s))
	escapeMarkdownRunes(&b, s)
	return b.String()
}

// escapeMultiline preserves line breaks for multi-line supplemental notes while
// backslash-escaping Markdown syntax so mentions and formatting stay inert.
func escapeMultiline(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(strings.TrimSpace(s), "\n")
	var b strings.Builder
	b.Grow(len(s))
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		escapeMarkdownRunes(&b, strings.TrimRight(line, " \t"))
	}
	return b.String()
}

// writeQuote writes s as a block quote of its literal text. Indentation becomes
// non-breaking spaces so quoted code does not turn into a code block, where the
// escapes would show.
func writeQuote(b *strings.Builder, s string) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	for i, line := range strings.Split(strings.Trim(s, "\n"), "\n") {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("> ")
		line = strings.TrimRight(line, " \t\r")
		text := strings.TrimLeft(line, " \t")
		for _, r := range line[:len(line)-len(text)] {
			if r == '\t' {
				b.WriteString("&nbsp;&nbsp;&nbsp;&nbsp;")
			} else {
				b.WriteString("&nbsp;")
			}
		}
		escapeMarkdownRunes(b, text)
	}
}

func escapeMarkdownRunes(b *strings.Builder, s string) {
	for _, r := range s {
		switch r {
		case '\\', '`', '*', '_', '[', ']', '<', '>', '#', '|', '~':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
}
