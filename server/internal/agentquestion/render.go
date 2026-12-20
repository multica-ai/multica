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

// RenderAnswer returns the body of a member's answer comment. It is the text
// the asking agent receives as its trigger comment on the next run, so it
// names every question and both the label and the id of each chosen option.
//
// Every value is escaped: an option label is agent-written and an "other"
// answer is free text, and neither may turn into a mention link. The answer
// is routed to the asking agent only; a mention in it would start someone
// else.
func RenderAnswer(p Payload, answers []Answer) string {
	byID := make(map[string]Answer, len(answers))
	for _, a := range answers {
		byID[a.QuestionID] = a
	}
	var b strings.Builder
	b.WriteString("Answered the question:")
	for _, q := range p.Questions {
		a, ok := byID[q.ID]
		if !ok {
			continue
		}
		// The title stays plain text: this body is also the run's one-line
		// trigger summary, where Markdown markers would show as-is.
		b.WriteString("\n\n")
		b.WriteString(escapeInline(q.Title))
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
	return b.String()
}

// escapeInline makes s render as the literal text it is. It backslash-escapes
// the Markdown characters that start links, emphasis, code, HTML and headings,
// and folds line breaks into spaces so a value stays on its own list line.
func escapeInline(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\\', '`', '*', '_', '[', ']', '<', '>', '#', '|', '~':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
