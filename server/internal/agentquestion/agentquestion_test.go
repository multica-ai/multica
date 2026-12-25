package agentquestion

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/util"
)

func scopeQuestion() Question {
	return Question{
		ID:    "scope",
		Title: "Which orders should the export include?",
		Options: []Option{
			{ID: "filtered", Label: "Current filter", Description: "Download right away", Recommended: true},
			{ID: "all", Label: "All orders", Description: "Built in the background"},
		},
	}
}

func fieldsQuestion() Question {
	return Question{
		ID:    "fields",
		Type:  TypeMultiple,
		Title: "Which extra columns?",
		Options: []Option{
			{ID: "items", Label: "Items"},
			{ID: "refund", Label: "Refund status"},
		},
	}
}

func TestNormalizeDefaultsAndTrims(t *testing.T) {
	q := scopeQuestion()
	q.ID = "  scope "
	q.Title = "  " + q.Title + "\n"
	got, err := Normalize(Payload{Questions: []Question{q}})
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	n := got.Questions[0]
	if n.ID != "scope" || n.Type != TypeSingle || strings.TrimSpace(n.Title) != n.Title {
		t.Fatalf("not normalized: %+v", n)
	}
	if n.AllowOther == nil || !*n.AllowOther {
		t.Fatalf("allow_other should default to true, got %v", n.AllowOther)
	}
}

func TestNormalizeTakesAFullCard(t *testing.T) {
	p := Payload{}
	for i := 0; i < MaxQuestions; i++ {
		q := scopeQuestion()
		q.ID = fmt.Sprintf("scope-%d", i)
		p.Questions = append(p.Questions, q)
	}
	got, err := Normalize(p)
	if err != nil {
		t.Fatalf("a card with %d questions was rejected: %v", MaxQuestions, err)
	}
	if len(got.Questions) != MaxQuestions {
		t.Fatalf("got %d questions, want %d", len(got.Questions), MaxQuestions)
	}
}

func TestNormalizeRejects(t *testing.T) {
	no := false
	cases := map[string]func(p *Payload){
		"no questions": func(p *Payload) { p.Questions = nil },
		"too many questions": func(p *Payload) {
			for i := 0; i < MaxQuestions; i++ {
				q := scopeQuestion()
				q.ID = q.ID + string(rune('a'+i))
				p.Questions = append(p.Questions, q)
			}
		},
		"duplicate question id": func(p *Payload) { p.Questions = append(p.Questions, scopeQuestion()) },
		"bad id":                func(p *Payload) { p.Questions[0].ID = "has space" },
		"bad type":              func(p *Payload) { p.Questions[0].Type = "ranking" },
		"empty title":           func(p *Payload) { p.Questions[0].Title = " " },
		"one option":            func(p *Payload) { p.Questions[0].Options = p.Questions[0].Options[:1] },
		"duplicate option": func(p *Payload) {
			p.Questions[0].Options[1].ID = p.Questions[0].Options[0].ID
		},
		"empty label": func(p *Payload) { p.Questions[0].Options[0].Label = "" },
		"long label": func(p *Payload) {
			p.Questions[0].Options[0].Label = strings.Repeat("x", MaxLabelRunes+1)
		},
		"two recommended single": func(p *Payload) { p.Questions[0].Options[1].Recommended = true },
		"explicit allow_other false keeps validating": func(p *Payload) {
			p.Questions[0].AllowOther = &no
			p.Questions[0].Options = nil
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			p := Payload{Questions: []Question{scopeQuestion()}}
			mutate(&p)
			if _, err := Normalize(p); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func normalized(t *testing.T, qs ...Question) Payload {
	t.Helper()
	p, err := Normalize(Payload{Questions: qs})
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	return p
}

func TestNormalizeAnswers(t *testing.T) {
	p := normalized(t, scopeQuestion(), fieldsQuestion())
	got, err := NormalizeAnswers(p, []Answer{
		{QuestionID: "fields", OptionIDs: []string{"items", "items", "refund"}, Other: " province "},
		{QuestionID: "scope", OptionIDs: []string{"filtered"}},
	})
	if err != nil {
		t.Fatalf("NormalizeAnswers: %v", err)
	}
	if got[0].QuestionID != "scope" || got[1].QuestionID != "fields" {
		t.Fatalf("answers not in question order: %+v", got)
	}
	if len(got[1].OptionIDs) != 2 || got[1].Other != "province" {
		t.Fatalf("answers not normalized: %+v", got[1])
	}
}

// A question that is missing, or that chooses nothing, was left unanswered.
func TestNormalizeAnswersLeavesOutUnanswered(t *testing.T) {
	p := normalized(t, scopeQuestion(), fieldsQuestion())
	for name, answers := range map[string][]Answer{
		"missing": {{QuestionID: "fields", OptionIDs: []string{"items"}}},
		"empty":   {{QuestionID: "scope", Other: "  "}, {QuestionID: "fields", OptionIDs: []string{"items"}}},
	} {
		got, err := NormalizeAnswers(p, answers)
		if err != nil {
			t.Fatalf("%s: NormalizeAnswers: %v", name, err)
		}
		if len(got) != 1 || got[0].QuestionID != "fields" {
			t.Errorf("%s: want only the answered question, got %+v", name, got)
		}
	}
	// Clients parse the stored list, so it must encode as [], not null.
	if got, err := NormalizeAnswers(p, nil); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("no answers: got %#v, %v", got, err)
	}
}

func TestNormalizeAnswersRejects(t *testing.T) {
	no := false
	strict := scopeQuestion()
	strict.AllowOther = &no
	p := normalized(t, scopeQuestion(), fieldsQuestion())
	cases := map[string]struct {
		p       Payload
		answers []Answer
	}{
		"unknown question": {p, []Answer{
			{QuestionID: "scope", OptionIDs: []string{"all"}},
			{QuestionID: "fields", OptionIDs: []string{"items"}},
			{QuestionID: "extra", OptionIDs: []string{"x"}},
		}},
		"unknown option": {p, []Answer{
			{QuestionID: "scope", OptionIDs: []string{"nope"}},
			{QuestionID: "fields", OptionIDs: []string{"items"}},
		}},
		"two answers to single": {p, []Answer{
			{QuestionID: "scope", OptionIDs: []string{"all"}, Other: "both"},
			{QuestionID: "fields", OptionIDs: []string{"items"}},
		}},
		"answered twice": {p, []Answer{
			{QuestionID: "scope", OptionIDs: []string{"all"}},
			{QuestionID: "scope", OptionIDs: []string{"filtered"}},
			{QuestionID: "fields", OptionIDs: []string{"items"}},
		}},
		"other not allowed": {normalized(t, strict), []Answer{{QuestionID: "scope", Other: "mine"}}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := NormalizeAnswers(tc.p, tc.answers); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestRenderQuestion(t *testing.T) {
	p := normalized(t, scopeQuestion(), fieldsQuestion())
	p.Text = "The filter matters for how this is built."
	got := RenderQuestion(p)
	for _, want := range []string{
		"The filter matters for how this is built.\n\n**Which orders should the export include?**",
		"- Current filter (recommended): Download right away",
		"**Which extra columns?** (choose one or more)",
		"- Other (write your own answer)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered question missing %q:\n%s", want, got)
		}
	}
	p.Text = "  "
	if strings.HasPrefix(RenderQuestion(p), "\n") {
		t.Error("blank text must not leave a leading gap")
	}
}

func TestRenderAnswerNamesChoices(t *testing.T) {
	p := normalized(t, scopeQuestion(), fieldsQuestion())
	got := RenderAnswer(p, AnswerPayload{Answers: []Answer{
		{QuestionID: "scope", OptionIDs: []string{"filtered"}},
		{QuestionID: "fields", OptionIDs: []string{"refund"}, Other: "province"},
	}})
	for _, want := range []string{
		"Answered the question:",
		"\n\nWhich orders should the export include?\n- Current filter (`filtered`)",
		"- Refund status (`refund`)\n- Other: province",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered answer missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Additional note:") {
		t.Errorf("empty note must not render an Additional note section:\n%s", got)
	}
	if strings.Contains(got, "Not answered") {
		t.Errorf("a complete answer must not mention unanswered questions:\n%s", got)
	}
}

func TestRenderAnswerNamesUnansweredQuestions(t *testing.T) {
	p := normalized(t, scopeQuestion(), fieldsQuestion())
	got := RenderAnswer(p, AnswerPayload{Answers: []Answer{{QuestionID: "scope", OptionIDs: []string{"filtered"}}}, Note: "Keep it small."})
	want := "Answered the question:" +
		"\n\nWhich orders should the export include?\n- Current filter (`filtered`)" +
		"\n\nWhich extra columns?\n- Not answered" +
		"\n\n" + unansweredGuidance +
		"\n\nAdditional note:\nKeep it small."
	if got != want {
		t.Fatalf("rendered answer:\n%s\nwant:\n%s", got, want)
	}
}

func TestNormalizeAndRenderNote(t *testing.T) {
	note, err := NormalizeNote("  Line one.\r\nLine two.  ")
	if err != nil {
		t.Fatalf("NormalizeNote: %v", err)
	}
	if note != "Line one.\r\nLine two." {
		t.Fatalf("unexpected normalized note: %q", note)
	}
	if _, err := NormalizeNote(strings.Repeat("a", MaxNoteRunes+1)); err == nil {
		t.Fatal("expected error for over-limit note")
	}

	p := normalized(t, scopeQuestion())
	got := RenderAnswer(p, AnswerPayload{Answers: []Answer{{QuestionID: "scope", OptionIDs: []string{"filtered"}}}, Note: note})
	wantSuffix := "\n\nAdditional note:\nLine one.\nLine two."
	if !strings.HasSuffix(got, wantSuffix) {
		t.Fatalf("rendered answer missing note suffix %q:\n%s", wantSuffix, got)
	}
}

// An answer is routed to the asking agent only. Text that looks like a
// mention, typed into "other", a supplemental note, or a label, must stay inert.
func TestRenderAnswerNeutralizesMentions(t *testing.T) {
	agentMention := "[@Other](mention://agent/00000000-0000-0000-0000-000000000001)"
	q := scopeQuestion()
	q.Options[1].Label = "ask " + agentMention
	p := normalized(t, q)
	got := RenderAnswer(p, AnswerPayload{Answers: []Answer{{QuestionID: "scope", Other: "ping " + agentMention + "\nplease"}}, Note: "cc " + agentMention + "\nnext line"})
	if m := util.ParseMentions(got); len(m) != 0 {
		t.Fatalf("answer body parsed mentions %+v:\n%s", m, got)
	}
	got = RenderAnswer(p, AnswerPayload{Answers: []Answer{{QuestionID: "scope", OptionIDs: []string{"all"}}}})
	if m := util.ParseMentions(got); len(m) != 0 {
		t.Fatalf("label parsed as mention %+v:\n%s", m, got)
	}
	if strings.HasPrefix(strings.TrimSpace(got), "/note") {
		t.Fatal("answer body must never read as a /note")
	}
}

// The answer quotes an unanswered question's title, so a secret in it must be
// found and redacted there too.
func TestRewriteAnswerCommentCoversUnansweredTitles(t *testing.T) {
	p := normalized(t, scopeQuestion(), fieldsQuestion())
	p.Questions[1].Title = "Use TOKEN123?"
	answers := []Answer{{QuestionID: "scope", OptionIDs: []string{"filtered"}}}
	qRaw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	aRaw, err := json.Marshal(AnswerPayload{QuestionCommentID: "q1", Answers: answers})
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	VisitAnswerRenderedTexts(qRaw, aRaw, func(s string) { seen = append(seen, s) })
	if !slices.Contains(seen, "Use TOKEN123?") {
		t.Fatalf("unanswered title not visited: %q", seen)
	}
	content, _, changed, ok := RewriteAnswerComment(RenderAnswer(p, AnswerPayload{Answers: answers}), qRaw, aRaw, func(text string, _ int) string {
		return strings.ReplaceAll(text, "TOKEN123", "REDACTED")
	}, 0)
	if !changed || !ok || strings.Contains(content, "TOKEN123") || !strings.Contains(content, "Use REDACTED?") {
		t.Fatalf("unanswered title not redacted (changed=%v ok=%v):\n%s", changed, ok, content)
	}
}

func TestRewriteAnswerCommentScansAndRewritesNote(t *testing.T) {
	p := normalized(t, scopeQuestion())
	qRaw := []byte(`{"questions":[{"id":"scope","type":"single","title":"Which orders should the export include?","options":[{"id":"filtered","label":"Current filter"},{"id":"all","label":"All orders"}],"allow_other":true}]}`)
	aRaw := []byte(`{"question_comment_id":"q1","answers":[{"question_id":"scope","option_ids":["filtered"]}],"note":"secret=TOKEN123"}`)

	var seen []string
	VisitAnswerTexts(aRaw, func(s string) { seen = append(seen, s) })
	if len(seen) != 1 || seen[0] != "secret=TOKEN123" {
		t.Fatalf("VisitAnswerTexts missed note: %+v", seen)
	}

	var renderedSeen []string
	VisitAnswerRenderedTexts(qRaw, aRaw, func(s string) { renderedSeen = append(renderedSeen, s) })
	foundNote := false
	for _, s := range renderedSeen {
		if s == "secret=TOKEN123" {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("VisitAnswerRenderedTexts missed note: %+v", renderedSeen)
	}

	existing := RenderAnswer(p, AnswerPayload{Answers: []Answer{{QuestionID: "scope", OptionIDs: []string{"filtered"}}}, Note: "secret=TOKEN123"})
	content, nextAnswer, changed, ok := RewriteAnswerComment(existing, qRaw, aRaw, func(text string, _ int) string {
		return strings.ReplaceAll(text, "TOKEN123", "[REDACTED]")
	}, 0)
	if !changed || !ok {
		t.Fatalf("expected rewrite to succeed, changed=%v ok=%v", changed, ok)
	}
	if strings.Contains(content, "TOKEN123") || !strings.Contains(content, `\[REDACTED\]`) {
		t.Fatalf("rendered content not redacted:\n%s", content)
	}
	if strings.Contains(string(nextAnswer), "TOKEN123") || !strings.Contains(string(nextAnswer), "[REDACTED]") {
		t.Fatalf("answer JSON not redacted:\n%s", string(nextAnswer))
	}
}

func TestNormalizeAndRenderAnnotations(t *testing.T) {
	const agent = "[@Other](mention://agent/00000000-0000-0000-0000-000000000001)"
	const issue = "[MUL-1](mention://issue/00000000-0000-0000-0000-000000000002)"
	p := normalized(t, scopeQuestion())
	annotations, err := NormalizeAnnotations([]Annotation{
		{Quote: "send *mail* to " + agent + "\n\n    return x", Note: "  **No mail**, ask " + agent + " after " + issue + "  "},
		{Quote: "keep 30 days", Note: "make it 7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "**No mail**, ask @Other after " + issue; annotations[0].Note != want {
		t.Fatalf("note = %q, want %q", annotations[0].Note, want)
	}
	got := RenderAnswer(p, AnswerPayload{
		Answers:     []Answer{{QuestionID: "scope", OptionIDs: []string{"filtered"}}},
		Annotations: annotations,
		Note:        "Ship it.",
	})
	want := "\n\nAnnotations:" +
		"\n\n> send \\*mail\\* to \\[@Other\\](mention://agent/00000000-0000-0000-0000-000000000001)\n> \n> &nbsp;&nbsp;&nbsp;&nbsp;return x" +
		"\n\n**No mail**, ask @Other after " + issue +
		"\n\n> keep 30 days\n\nmake it 7" +
		"\n\nAdditional note:\nShip it."
	if !strings.HasSuffix(got, want) {
		t.Fatalf("rendered answer:\n%s\nwant suffix:\n%s", got, want)
	}
	for _, m := range util.ParseMentions(got) {
		if m.Type != "issue" {
			t.Fatalf("answer body still mentions %+v:\n%s", m, got)
		}
	}
}

func TestNormalizeAnnotationsUnlinksNestedMentions(t *testing.T) {
	const to = "(mention://agent/00000000-0000-0000-0000-000000000001)"
	for _, note := range []string{"[[@A]" + to + "]" + to, "[@[B]" + to + "]" + to, "[[[@C]" + to + "]" + to + "]" + to} {
		got, err := NormalizeAnnotations([]Annotation{{Quote: "q", Note: note}})
		if err != nil {
			t.Fatal(err)
		}
		if left := util.ParseMentions(got[0].Note); len(left) > 0 {
			t.Errorf("%q still mentions %+v: %q", note, left, got[0].Note)
		}
	}
}

func TestNormalizeAnnotationsRejects(t *testing.T) {
	for name, in := range map[string][]Annotation{
		"blank quote": {{Quote: " \n", Note: "n"}},
		"blank note":  {{Quote: "q", Note: "  "}},
		"long quote":  {{Quote: strings.Repeat("a", MaxQuoteRunes+1), Note: "n"}},
		"too many":    slices.Repeat([]Annotation{{Quote: "q", Note: "n"}}, MaxAnnotations+1),
	} {
		if _, err := NormalizeAnnotations(in); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestRewriteAnswerCommentCoversAnnotations(t *testing.T) {
	p := normalized(t, scopeQuestion())
	qRaw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	answer := AnswerPayload{QuestionCommentID: "q1", Annotations: []Annotation{{Quote: "key TOKEN123", Note: "rotate TOKEN123"}}}
	aRaw, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	for name, visit := range map[string]func(func(string)){
		"answer":   func(fn func(string)) { VisitAnswerTexts(aRaw, fn) },
		"rendered": func(fn func(string)) { VisitAnswerRenderedTexts(qRaw, aRaw, fn) },
	} {
		var seen []string
		visit(func(s string) { seen = append(seen, s) })
		if !slices.Contains(seen, "key TOKEN123") || !slices.Contains(seen, "rotate TOKEN123") {
			t.Errorf("%s: annotation texts not visited: %q", name, seen)
		}
	}
	content, next, changed, ok := RewriteAnswerComment(RenderAnswer(p, answer), qRaw, aRaw, func(text string, _ int) string {
		return strings.ReplaceAll(text, "TOKEN123", "REDACTED")
	}, 0)
	if !changed || !ok || strings.Contains(content+string(next), "TOKEN123") || !strings.Contains(content, "> key REDACTED\n\nrotate REDACTED") {
		t.Fatalf("annotations not redacted (changed=%v ok=%v):\n%s\n%s", changed, ok, content, next)
	}
}
