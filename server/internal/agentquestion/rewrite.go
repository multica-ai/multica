package agentquestion

import "encoding/json"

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
	if !changed {
		return raw, false
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		return raw, false
	}
	return encoded, true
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
	if !changed {
		return raw, false
	}
	encoded, err := json.Marshal(a)
	if err != nil {
		return raw, false
	}
	return encoded, true
}
