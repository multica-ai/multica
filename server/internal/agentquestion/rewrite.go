package agentquestion

import (
	"encoding/json"
	"unicode/utf8"
)

// VisitPayloadTexts invokes fn for every human-authored text field in a raw
// question JSON payload. Malformed JSON is ignored silently.
func VisitPayloadTexts(raw []byte, fn func(text string)) {
	if len(raw) == 0 {
		return
	}
	var p Payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	if p.Text != "" {
		fn(p.Text)
	}
	for _, q := range p.Questions {
		if q.Title != "" {
			fn(q.Title)
		}
		if q.Description != "" {
			fn(q.Description)
		}
		for _, o := range q.Options {
			if o.Label != "" {
				fn(o.Label)
			}
			if o.Description != "" {
				fn(o.Description)
			}
		}
	}
}

// RewritePayload applies fn(text, maxRunes) to every text field in a raw
// question JSON payload and returns the re-encoded JSON and whether anything
// changed.
func RewritePayload(raw []byte, fn func(text string, maxRunes int) string) ([]byte, bool) {
	if len(raw) == 0 {
		return raw, false
	}
	var p Payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return raw, false
	}
	if !rewritePayloadStruct(&p, fn) {
		return raw, false
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		return raw, false
	}
	return encoded, true
}

func rewritePayloadStruct(p *Payload, fn func(text string, maxRunes int) string) bool {
	changed := false
	apply := func(dst *string, limit int) {
		if *dst == "" {
			return
		}
		if next := fn(*dst, limit); next != *dst {
			*dst = next
			changed = true
		}
	}
	apply(&p.Text, 0)
	for i := range p.Questions {
		apply(&p.Questions[i].Title, MaxTitleRunes)
		apply(&p.Questions[i].Description, MaxDescriptionRunes)
		for j := range p.Questions[i].Options {
			apply(&p.Questions[i].Options[j].Label, MaxLabelRunes)
			apply(&p.Questions[i].Options[j].Description, MaxOptionDescriptionRunes)
		}
	}
	return changed
}

// RewriteQuestionComment cleans all text fields in questionRaw and regenerates
// the comment's rendered Markdown body from the cleaned payload so inline
// Markdown escaping never leaves a plaintext secret behind in content.
// When questionRaw is empty or invalid JSON, ok is false.
func RewriteQuestionComment(existingContent string, questionRaw []byte, fn func(text string, maxRunes int) string, maxRunes int) (content string, nextQuestion []byte, changed bool, ok bool) {
	if len(questionRaw) == 0 {
		return existingContent, questionRaw, false, false
	}
	var p Payload
	if err := json.Unmarshal(questionRaw, &p); err != nil {
		return existingContent, questionRaw, false, false
	}
	payloadChanged := rewritePayloadStruct(&p, fn)
	rendered := RenderQuestion(p)
	if maxRunes > 0 && utf8.RuneCountInString(rendered) > maxRunes {
		// Re-run with non-growing per-field caps so the rendered Markdown stays
		// within maxRunes without truncating surrounding prose.
		var tight Payload
		if err := json.Unmarshal(questionRaw, &tight); err == nil {
			payloadChanged = rewritePayloadStruct(&tight, nonGrowingRewrite(fn))
			p = tight
			rendered = RenderQuestion(p)
		}
	}
	nextQuestion = questionRaw
	if payloadChanged {
		encoded, err := json.Marshal(p)
		if err != nil {
			return existingContent, questionRaw, false, false
		}
		nextQuestion = encoded
	}
	changed = payloadChanged || rendered != existingContent
	if !changed {
		return existingContent, questionRaw, false, true
	}
	return rendered, nextQuestion, true, true
}

// VisitAnswerTexts invokes fn for every free-text answer field in a raw
// question_answer JSON payload.
func VisitAnswerTexts(raw []byte, fn func(text string)) {
	if len(raw) == 0 {
		return
	}
	var a AnswerPayload
	if err := json.Unmarshal(raw, &a); err != nil {
		return
	}
	for _, ans := range a.Answers {
		if ans.Other != "" {
			fn(ans.Other)
		}
	}
	for _, an := range a.Annotations {
		fn(an.Quote)
		fn(an.Note)
	}
	if a.Note != "" {
		fn(a.Note)
	}
}

// VisitAnswerRenderedTexts invokes fn for every unescaped text source that
// RenderAnswer copies into an answer comment's body: each free-text Other
// response, each annotation, the optional card-level supplemental note, plus every quoted
// question title and the selected option labels from the parent question
// payload when available.
func VisitAnswerRenderedTexts(questionRaw, answerRaw []byte, fn func(text string)) {
	if len(answerRaw) == 0 {
		return
	}
	var a AnswerPayload
	if err := json.Unmarshal(answerRaw, &a); err != nil {
		return
	}
	byID := make(map[string]Answer, len(a.Answers))
	for _, ans := range a.Answers {
		byID[ans.QuestionID] = ans
		if ans.Other != "" {
			fn(ans.Other)
		}
	}
	for _, an := range a.Annotations {
		fn(an.Quote)
		fn(an.Note)
	}
	if a.Note != "" {
		fn(a.Note)
	}
	if len(questionRaw) == 0 {
		return
	}
	var p Payload
	if err := json.Unmarshal(questionRaw, &p); err != nil {
		return
	}
	for _, q := range p.Questions {
		// An unanswered question is quoted by its title alone.
		ans := byID[q.ID]
		if q.Title != "" {
			fn(q.Title)
		}
		chosen := make(map[string]bool, len(ans.OptionIDs))
		for _, id := range ans.OptionIDs {
			chosen[id] = true
		}
		for _, o := range q.Options {
			if chosen[o.ID] && o.Label != "" {
				fn(o.Label)
			}
		}
	}
}

// RewriteAnswerPayload applies fn(text, maxRunes) to every free-text answer
// field in a raw question_answer JSON payload.
func RewriteAnswerPayload(raw []byte, fn func(text string, maxRunes int) string) ([]byte, bool) {
	if len(raw) == 0 {
		return raw, false
	}
	var a AnswerPayload
	if err := json.Unmarshal(raw, &a); err != nil {
		return raw, false
	}
	if !rewriteAnswerStruct(&a, fn) {
		return raw, false
	}
	encoded, err := json.Marshal(a)
	if err != nil {
		return raw, false
	}
	return encoded, true
}

func rewriteAnswerStruct(a *AnswerPayload, fn func(text string, maxRunes int) string) bool {
	changed := false
	for i := range a.Answers {
		if a.Answers[i].Other == "" {
			continue
		}
		if next := fn(a.Answers[i].Other, MaxOtherRunes); next != a.Answers[i].Other {
			a.Answers[i].Other = next
			changed = true
		}
	}
	for i := range a.Annotations {
		an := &a.Annotations[i]
		if next := fn(an.Quote, MaxQuoteRunes); next != an.Quote {
			an.Quote = next
			changed = true
		}
		if next := fn(an.Note, 0); next != an.Note {
			an.Note = next
			changed = true
		}
	}
	if a.Note != "" {
		if next := fn(a.Note, MaxNoteRunes); next != a.Note {
			a.Note = next
			changed = true
		}
	}
	return changed
}

func rewriteQuotedQuestionFields(p *Payload, answers []Answer, fn func(text string, maxRunes int) string) bool {
	byID := make(map[string]Answer, len(answers))
	for _, ans := range answers {
		byID[ans.QuestionID] = ans
	}
	changed := false
	for i := range p.Questions {
		ans := byID[p.Questions[i].ID]
		if p.Questions[i].Title != "" {
			if next := fn(p.Questions[i].Title, MaxTitleRunes); next != p.Questions[i].Title {
				p.Questions[i].Title = next
				changed = true
			}
		}
		chosen := make(map[string]bool, len(ans.OptionIDs))
		for _, id := range ans.OptionIDs {
			chosen[id] = true
		}
		for j := range p.Questions[i].Options {
			if !chosen[p.Questions[i].Options[j].ID] || p.Questions[i].Options[j].Label == "" {
				continue
			}
			if next := fn(p.Questions[i].Options[j].Label, MaxLabelRunes); next != p.Questions[i].Options[j].Label {
				p.Questions[i].Options[j].Label = next
				changed = true
			}
		}
	}
	return changed
}

// RewriteAnswerComment cleans free-text fields in answerRaw and (when
// questionRaw is available) cleans a working copy of the quoted question title
// and chosen option labels before regenerating the answer's Markdown body via
// RenderAnswer. If questionRaw is empty or invalid (for example when the parent
// question was already deleted), renderedOK is false and the caller should
// rewrite existingContent directly while keeping the cleaned nextAnswer.
func RewriteAnswerComment(existingContent string, questionRaw, answerRaw []byte, fn func(text string, maxRunes int) string, maxRunes int) (content string, nextAnswer []byte, changed bool, renderedOK bool) {
	if len(answerRaw) == 0 {
		return existingContent, answerRaw, false, false
	}
	var a AnswerPayload
	if err := json.Unmarshal(answerRaw, &a); err != nil {
		return existingContent, answerRaw, false, false
	}
	answerChanged := rewriteAnswerStruct(&a, fn)
	var p Payload
	hasQuestion := len(questionRaw) > 0 && json.Unmarshal(questionRaw, &p) == nil
	if !hasQuestion {
		nextAnswer = answerRaw
		if answerChanged {
			if encoded, err := json.Marshal(a); err == nil {
				nextAnswer = encoded
			}
		}
		return existingContent, nextAnswer, answerChanged, false
	}
	rewriteQuotedQuestionFields(&p, a.Answers, fn)
	rendered := RenderAnswer(p, a)
	if maxRunes > 0 && utf8.RuneCountInString(rendered) > maxRunes {
		var tightA AnswerPayload
		var tightP Payload
		if json.Unmarshal(answerRaw, &tightA) == nil && json.Unmarshal(questionRaw, &tightP) == nil {
			tightFn := nonGrowingRewrite(fn)
			answerChanged = rewriteAnswerStruct(&tightA, tightFn)
			rewriteQuotedQuestionFields(&tightP, tightA.Answers, tightFn)
			a = tightA
			p = tightP
			rendered = RenderAnswer(p, a)
		}
	}
	nextAnswer = answerRaw
	if answerChanged {
		encoded, err := json.Marshal(a)
		if err != nil {
			return existingContent, answerRaw, false, false
		}
		nextAnswer = encoded
	}
	changed = answerChanged || rendered != existingContent
	if !changed {
		return existingContent, answerRaw, false, true
	}
	return rendered, nextAnswer, true, true
}

func nonGrowingRewrite(fn func(text string, maxRunes int) string) func(text string, maxRunes int) string {
	return func(text string, limit int) string {
		orig := utf8.RuneCountInString(text)
		if limit <= 0 || orig < limit {
			limit = orig
		}
		return fn(text, limit)
	}
}
