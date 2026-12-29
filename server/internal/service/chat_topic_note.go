package service

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits of a chat topic note. The note rides in every topic turn's prompt, so
// it stays small: a summary, a one-line status and short item lists.
const (
	ChatTopicNoteSummaryMax       = 2000
	ChatTopicNoteStatusMax        = 200
	ChatTopicNoteItemTextMax      = 500
	ChatTopicNoteLinkTitleMax     = 200
	ChatTopicNoteMaxDecisions     = 20
	ChatTopicNoteMaxOpenQuestions = 20
	ChatTopicNoteMaxQuestions     = 20
	ChatTopicNoteMaxLinks         = 30
	ChatTopicNoteMaxBytes         = 8 * 1024
	// ChatTopicNoteRevisionsKept is how many revisions of one note are kept.
	ChatTopicNoteRevisionsKept = 50
)

// ChatTopicNoteLinkKinds are the kinds a note link may have.
var ChatTopicNoteLinkKinds = []string{"issue", "pull_request", "doc", "url"}

// ChatTopicNoteBody is the stored JSON of a topic note.
type ChatTopicNoteBody struct {
	Summary       string              `json:"summary"`
	Status        string              `json:"status"`
	Decisions     []ChatTopicDecision `json:"decisions"`
	OpenQuestions []ChatTopicQuestion `json:"open_questions"`
	Links         []ChatTopicLink     `json:"links"`
}

type ChatTopicDecision struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	At     string `json:"at"`
	ByType string `json:"by_type"`
	ByID   string `json:"by_id"`
}

type ChatTopicQuestion struct {
	ID         string  `json:"id"`
	Text       string  `json:"text"`
	AskedAt    string  `json:"asked_at"`
	AnsweredAt *string `json:"answered_at"`
	Answer     string  `json:"answer"`
	// TaskID is the chat turn that asked the question. A short reply to that
	// turn's answer is filed into the question's topic.
	TaskID *string `json:"task_id"`
}

// Answered reports whether the question has been answered.
func (q ChatTopicQuestion) Answered() bool {
	return q.AnsweredAt != nil && *q.AnsweredAt != ""
}

type ChatTopicLink struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`
	Title string `json:"title"`
}

// ChatTopicNoteActor is who writes a note: it stamps new decisions, and new
// questions get the writing turn's task id.
type ChatTopicNoteActor struct {
	Type   string
	ID     string
	TaskID string
}

// DecodeChatTopicNoteBody reads a stored body. A missing or unreadable body is
// an empty note, never an error: the note is advisory context.
func DecodeChatTopicNoteBody(raw []byte) ChatTopicNoteBody {
	var body ChatTopicNoteBody
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	body.ensureSlices()
	return body
}

func (b *ChatTopicNoteBody) ensureSlices() {
	if b.Decisions == nil {
		b.Decisions = []ChatTopicDecision{}
	}
	if b.OpenQuestions == nil {
		b.OpenQuestions = []ChatTopicQuestion{}
	}
	if b.Links == nil {
		b.Links = []ChatTopicLink{}
	}
}

// UnansweredQuestions returns the questions still waiting for an answer.
func (b ChatTopicNoteBody) UnansweredQuestions() []ChatTopicQuestion {
	out := make([]ChatTopicQuestion, 0, len(b.OpenQuestions))
	for _, q := range b.OpenQuestions {
		if !q.Answered() {
			out = append(out, q)
		}
	}
	return out
}

func chatTopicNoteLimitError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrChatTopicNoteLimit, fmt.Sprintf(format, args...))
}

func chatTopicNoteInputError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrChatTopicInput, fmt.Sprintf(format, args...))
}

// normalizeChatTopicNote validates a note a person or agent wrote and fills in
// what the server owns: missing item ids, timestamps and authors. It prunes
// answered questions past the question limit, oldest first, and refuses
// anything else over a limit with ErrChatTopicNoteLimit.
func normalizeChatTopicNote(in ChatTopicNoteBody, actor ChatTopicNoteActor, now time.Time) (ChatTopicNoteBody, []byte, error) {
	out := ChatTopicNoteBody{
		Summary: strings.TrimSpace(in.Summary),
		Status:  strings.Join(strings.Fields(in.Status), " "),
	}
	if n := utf8.RuneCountInString(out.Summary); n > ChatTopicNoteSummaryMax {
		return out, nil, chatTopicNoteLimitError("summary is %d characters; the limit is %d", n, ChatTopicNoteSummaryMax)
	}
	if n := utf8.RuneCountInString(out.Status); n > ChatTopicNoteStatusMax {
		return out, nil, chatTopicNoteLimitError("status is %d characters; the limit is %d", n, ChatTopicNoteStatusMax)
	}
	stamp := now.UTC().Format(time.RFC3339)

	if len(in.Decisions) > ChatTopicNoteMaxDecisions {
		return out, nil, chatTopicNoteLimitError("a note holds at most %d decisions", ChatTopicNoteMaxDecisions)
	}
	ids := newChatTopicNoteIDs("d")
	for _, d := range in.Decisions {
		d.Text = strings.TrimSpace(d.Text)
		if d.Text == "" {
			return out, nil, chatTopicNoteInputError("a decision needs text")
		}
		if n := utf8.RuneCountInString(d.Text); n > ChatTopicNoteItemTextMax {
			return out, nil, chatTopicNoteLimitError("a decision is %d characters; the limit is %d", n, ChatTopicNoteItemTextMax)
		}
		at, err := normalizeChatTopicTime(d.At, stamp, "decision at")
		if err != nil {
			return out, nil, err
		}
		d.At = at
		if d.ByType == "" {
			d.ByType, d.ByID = actor.Type, actor.ID
		}
		ids.reserve(d.ID)
		out.Decisions = append(out.Decisions, d)
	}
	for i := range out.Decisions {
		out.Decisions[i].ID = ids.assign(out.Decisions[i].ID)
	}

	questions := make([]ChatTopicQuestion, 0, len(in.OpenQuestions))
	for _, q := range in.OpenQuestions {
		q.Text = strings.TrimSpace(q.Text)
		q.Answer = strings.TrimSpace(q.Answer)
		if q.Text == "" {
			return out, nil, chatTopicNoteInputError("a question needs text")
		}
		if n := utf8.RuneCountInString(q.Text); n > ChatTopicNoteItemTextMax {
			return out, nil, chatTopicNoteLimitError("a question is %d characters; the limit is %d", n, ChatTopicNoteItemTextMax)
		}
		if n := utf8.RuneCountInString(q.Answer); n > ChatTopicNoteItemTextMax {
			return out, nil, chatTopicNoteLimitError("an answer is %d characters; the limit is %d", n, ChatTopicNoteItemTextMax)
		}
		asked, err := normalizeChatTopicTime(q.AskedAt, stamp, "question asked_at")
		if err != nil {
			return out, nil, err
		}
		q.AskedAt = asked
		if q.AnsweredAt != nil {
			if *q.AnsweredAt == "" {
				q.AnsweredAt = nil
			} else {
				answered, err := normalizeChatTopicTime(*q.AnsweredAt, stamp, "question answered_at")
				if err != nil {
					return out, nil, err
				}
				q.AnsweredAt = &answered
			}
		}
		if q.AnsweredAt == nil && q.Answer != "" {
			answered := stamp
			q.AnsweredAt = &answered
		}
		if q.TaskID != nil && strings.TrimSpace(*q.TaskID) == "" {
			q.TaskID = nil
		}
		if q.TaskID == nil && actor.TaskID != "" && !q.Answered() {
			taskID := actor.TaskID
			q.TaskID = &taskID
		}
		questions = append(questions, q)
	}
	questions, err := pruneChatTopicQuestions(questions)
	if err != nil {
		return out, nil, err
	}
	ids = newChatTopicNoteIDs("q")
	for _, q := range questions {
		ids.reserve(q.ID)
	}
	for i := range questions {
		questions[i].ID = ids.assign(questions[i].ID)
	}
	out.OpenQuestions = questions

	if len(in.Links) > ChatTopicNoteMaxLinks {
		return out, nil, chatTopicNoteLimitError("a note holds at most %d links", ChatTopicNoteMaxLinks)
	}
	ids = newChatTopicNoteIDs("l")
	for _, l := range in.Links {
		l.Kind = strings.TrimSpace(l.Kind)
		l.Ref = strings.TrimSpace(l.Ref)
		l.Title = strings.Join(strings.Fields(l.Title), " ")
		if !validChatTopicLinkKind(l.Kind) {
			return out, nil, chatTopicNoteInputError("link kind must be one of %s", strings.Join(ChatTopicNoteLinkKinds, ", "))
		}
		if l.Ref == "" {
			return out, nil, chatTopicNoteInputError("a link needs a ref")
		}
		if n := utf8.RuneCountInString(l.Ref); n > ChatTopicNoteItemTextMax {
			return out, nil, chatTopicNoteLimitError("a link ref is %d characters; the limit is %d", n, ChatTopicNoteItemTextMax)
		}
		if n := utf8.RuneCountInString(l.Title); n > ChatTopicNoteLinkTitleMax {
			return out, nil, chatTopicNoteLimitError("a link title is %d characters; the limit is %d", n, ChatTopicNoteLinkTitleMax)
		}
		ids.reserve(l.ID)
		out.Links = append(out.Links, l)
	}
	for i := range out.Links {
		out.Links[i].ID = ids.assign(out.Links[i].ID)
	}

	out.ensureSlices()
	raw, err := json.Marshal(out)
	if err != nil {
		return out, nil, err
	}
	if len(raw) > ChatTopicNoteMaxBytes {
		return out, nil, chatTopicNoteLimitError("the note is %d bytes; the limit is %d", len(raw), ChatTopicNoteMaxBytes)
	}
	return out, raw, nil
}

// pruneChatTopicQuestions enforces the question limits: at most
// ChatTopicNoteMaxOpenQuestions unanswered, and answered questions beyond
// ChatTopicNoteMaxQuestions in total are dropped, oldest first.
func pruneChatTopicQuestions(questions []ChatTopicQuestion) ([]ChatTopicQuestion, error) {
	unanswered := 0
	for _, q := range questions {
		if !q.Answered() {
			unanswered++
		}
	}
	if unanswered > ChatTopicNoteMaxOpenQuestions {
		return nil, chatTopicNoteLimitError("a note holds at most %d unanswered questions", ChatTopicNoteMaxOpenQuestions)
	}
	excess := len(questions) - ChatTopicNoteMaxQuestions
	if excess <= 0 {
		return questions, nil
	}
	answered := make([]int, 0, len(questions))
	for i, q := range questions {
		if q.Answered() {
			answered = append(answered, i)
		}
	}
	sort.SliceStable(answered, func(a, b int) bool {
		return questions[answered[a]].AskedAt < questions[answered[b]].AskedAt
	})
	drop := make(map[int]bool, excess)
	for _, i := range answered[:excess] {
		drop[i] = true
	}
	kept := make([]ChatTopicQuestion, 0, len(questions)-excess)
	for i, q := range questions {
		if !drop[i] {
			kept = append(kept, q)
		}
	}
	return kept, nil
}

func validChatTopicLinkKind(kind string) bool {
	for _, k := range ChatTopicNoteLinkKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// normalizeChatTopicTime returns value as RFC3339 UTC, or fallback when empty.
func normalizeChatTopicTime(value, fallback, field string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback, nil
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return "", chatTopicNoteInputError("%s must be an RFC3339 time", field)
	}
	return t.UTC().Format(time.RFC3339), nil
}

// chatTopicNoteIDs hands out item ids ("d1", "q2", "l3") unique within one
// list. Ids a writer supplied are kept unless they repeat.
type chatTopicNoteIDs struct {
	prefix string
	used   map[string]int
	next   int
}

func newChatTopicNoteIDs(prefix string) *chatTopicNoteIDs {
	return &chatTopicNoteIDs{prefix: prefix, used: map[string]int{}, next: 1}
}

func (ids *chatTopicNoteIDs) reserve(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	ids.used[id]++
	if n, err := strconv.Atoi(strings.TrimPrefix(id, ids.prefix)); err == nil && strings.HasPrefix(id, ids.prefix) && n >= ids.next {
		ids.next = n + 1
	}
}

// assign returns the id to store for an item: the supplied id the first time
// it appears, a fresh one for a missing or repeated id.
func (ids *chatTopicNoteIDs) assign(id string) string {
	id = strings.TrimSpace(id)
	if id != "" && ids.used[id] > 0 {
		// The first holder keeps it; later repeats get fresh ids.
		ids.used[id] = -1
		return id
	}
	fresh := ids.prefix + strconv.Itoa(ids.next)
	ids.next++
	return fresh
}
