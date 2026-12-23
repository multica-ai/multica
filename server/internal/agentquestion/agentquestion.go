// Package agentquestion defines the structured question an agent can post on
// an issue (MUL-7067) and the answer a member submits to it.
//
// A question is an ordinary comment that also carries this payload. Any
// runtime can post one through the CLI, so the format belongs to Multica, not
// to a provider's native question tool. The server and the CLI share this
// package so the CLI rejects a malformed question before it is sent and the
// server applies the exact same rules.
//
// The comment body always holds a Markdown rendering of the question, so a
// client that does not know the payload (mobile, IM channels, an older
// desktop build, an agent reading comments through the CLI) still shows
// something a person can read and answer.
package agentquestion

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Kinds of question.
const (
	TypeSingle   = "single"
	TypeMultiple = "multiple"
)

// Limits on a question. They keep a card small enough to answer at a glance
// and bound what one agent turn can put in front of a person.
const (
	MaxQuestions              = 4
	MinOptions                = 2
	MaxOptions                = 6
	MaxIDLen                  = 64
	MaxTitleRunes             = 300
	MaxDescriptionRunes       = 1000
	MaxLabelRunes             = 120
	MaxOptionDescriptionRunes = 300
	MaxOtherRunes             = 2000
	MaxNoteRunes              = 2000
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// Option is one choice of a question.
type Option struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

// Question is one question on a card.
type Question struct {
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Options     []Option `json:"options"`
	// AllowOther offers a free-text answer next to the options. It defaults
	// to true: a person whose answer is not among the options should still be
	// able to give it. Normalize always sets it, so a stored payload states
	// it explicitly.
	AllowOther *bool `json:"allow_other,omitempty"`
}

// Payload is the structured part of a question comment: 1 to MaxQuestions
// related questions answered together, and the agent's optional text shown
// above them.
type Payload struct {
	Text      string     `json:"text,omitempty"`
	Questions []Question `json:"questions"`
}

// Answer is a member's answer to one question.
type Answer struct {
	QuestionID string   `json:"question_id"`
	OptionIDs  []string `json:"option_ids"`
	Other      string   `json:"other,omitempty"`
}

// AnswerPayload is stored on the member's answer comment.
type AnswerPayload struct {
	QuestionCommentID string   `json:"question_comment_id"`
	Answers           []Answer `json:"answers"`
	Note              string   `json:"note,omitempty"`
}

// OtherAllowed reports whether q offers a free-text answer.
func (q Question) OtherAllowed() bool {
	return q.AllowOther == nil || *q.AllowOther
}

// Normalize trims every text field, applies defaults, and validates p. It
// returns the normalized payload or an error naming the first problem, worded
// for the agent that has to fix its file.
func Normalize(p Payload) (Payload, error) {
	if len(p.Questions) == 0 {
		return Payload{}, errors.New("questions: at least one question is required")
	}
	if len(p.Questions) > MaxQuestions {
		return Payload{}, fmt.Errorf("questions: at most %d questions per card; ask the rest after these are answered", MaxQuestions)
	}
	out := Payload{Text: strings.TrimSpace(p.Text), Questions: make([]Question, 0, len(p.Questions))}
	if !utf8.ValidString(out.Text) {
		return Payload{}, errors.New("text is not valid UTF-8")
	}
	seenQuestion := map[string]bool{}
	for i, q := range p.Questions {
		at := fmt.Sprintf("questions[%d]", i)
		q.ID = strings.TrimSpace(q.ID)
		if err := checkID(at+".id", q.ID); err != nil {
			return Payload{}, err
		}
		if seenQuestion[q.ID] {
			return Payload{}, fmt.Errorf("%s.id: %q is used by another question", at, q.ID)
		}
		seenQuestion[q.ID] = true

		q.Type = strings.TrimSpace(q.Type)
		if q.Type == "" {
			q.Type = TypeSingle
		}
		if q.Type != TypeSingle && q.Type != TypeMultiple {
			return Payload{}, fmt.Errorf("%s.type: must be %q or %q", at, TypeSingle, TypeMultiple)
		}
		q.Title = strings.TrimSpace(q.Title)
		if err := checkText(at+".title", q.Title, 1, MaxTitleRunes); err != nil {
			return Payload{}, err
		}
		q.Description = strings.TrimSpace(q.Description)
		if err := checkText(at+".description", q.Description, 0, MaxDescriptionRunes); err != nil {
			return Payload{}, err
		}
		if len(q.Options) < MinOptions || len(q.Options) > MaxOptions {
			return Payload{}, fmt.Errorf("%s.options: give %d to %d options", at, MinOptions, MaxOptions)
		}
		opts := make([]Option, 0, len(q.Options))
		seenOption := map[string]bool{}
		recommended := 0
		for j, o := range q.Options {
			oat := fmt.Sprintf("%s.options[%d]", at, j)
			o.ID = strings.TrimSpace(o.ID)
			if err := checkID(oat+".id", o.ID); err != nil {
				return Payload{}, err
			}
			if seenOption[o.ID] {
				return Payload{}, fmt.Errorf("%s.id: %q is used by another option of this question", oat, o.ID)
			}
			seenOption[o.ID] = true
			o.Label = strings.TrimSpace(o.Label)
			if err := checkText(oat+".label", o.Label, 1, MaxLabelRunes); err != nil {
				return Payload{}, err
			}
			o.Description = strings.TrimSpace(o.Description)
			if err := checkText(oat+".description", o.Description, 0, MaxOptionDescriptionRunes); err != nil {
				return Payload{}, err
			}
			if o.Recommended {
				recommended++
			}
			opts = append(opts, o)
		}
		if q.Type == TypeSingle && recommended > 1 {
			return Payload{}, fmt.Errorf("%s.options: a single-choice question can recommend at most one option", at)
		}
		q.Options = opts
		allow := q.OtherAllowed()
		q.AllowOther = &allow
		out.Questions = append(out.Questions, q)
	}
	return out, nil
}

// NormalizeAnswers validates answers against p and returns them in question
// order with duplicate option ids removed. Every question must be answered:
// a card is submitted as a whole, so the agent never resumes with half a
// decision.
func NormalizeAnswers(p Payload, answers []Answer) ([]Answer, error) {
	byID := map[string]Answer{}
	for i, a := range answers {
		id := strings.TrimSpace(a.QuestionID)
		if id == "" {
			return nil, fmt.Errorf("answers[%d].question_id is required", i)
		}
		if _, dup := byID[id]; dup {
			return nil, fmt.Errorf("answers[%d]: question %q is answered twice", i, id)
		}
		a.QuestionID = id
		byID[id] = a
	}
	out := make([]Answer, 0, len(p.Questions))
	for _, q := range p.Questions {
		a, ok := byID[q.ID]
		if !ok {
			return nil, fmt.Errorf("question %q is not answered", q.ID)
		}
		delete(byID, q.ID)
		valid := map[string]bool{}
		for _, o := range q.Options {
			valid[o.ID] = true
		}
		seen := map[string]bool{}
		ids := make([]string, 0, len(a.OptionIDs))
		for _, id := range a.OptionIDs {
			id = strings.TrimSpace(id)
			if !valid[id] {
				return nil, fmt.Errorf("question %q has no option %q", q.ID, id)
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
		a.OptionIDs = ids
		a.Other = strings.TrimSpace(a.Other)
		if a.Other != "" && !q.OtherAllowed() {
			return nil, fmt.Errorf("question %q does not take a written answer", q.ID)
		}
		if err := checkText("other answer", a.Other, 0, MaxOtherRunes); err != nil {
			return nil, err
		}
		picked := len(a.OptionIDs)
		if a.Other != "" {
			picked++
		}
		if picked == 0 {
			return nil, fmt.Errorf("question %q is not answered", q.ID)
		}
		if q.Type == TypeSingle && picked > 1 {
			return nil, fmt.Errorf("question %q takes one answer", q.ID)
		}
		out = append(out, a)
	}
	for id := range byID {
		return nil, fmt.Errorf("the question has no %q", id)
	}
	return out, nil
}

// NormalizeNote trims and validates the optional card-level supplemental note
// submitted alongside a card's answers.
func NormalizeNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if err := checkText("note", note, 0, MaxNoteRunes); err != nil {
		return "", err
	}
	return note, nil
}

func checkID(field, id string) error {
	if id == "" {
		return fmt.Errorf("%s is required", field)
	}
	if len(id) > MaxIDLen || !idPattern.MatchString(id) {
		return fmt.Errorf("%s: %q must be 1 to %d ASCII letters, digits, '_', '.' or '-', starting with a letter or digit", field, id, MaxIDLen)
	}
	return nil
}

func checkText(field, s string, minRunes, maxRunes int) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s is not valid UTF-8", field)
	}
	n := utf8.RuneCountInString(s)
	if n < minRunes {
		return fmt.Errorf("%s is required", field)
	}
	if n > maxRunes {
		return fmt.Errorf("%s is %d characters; the limit is %d", field, n, maxRunes)
	}
	return nil
}
