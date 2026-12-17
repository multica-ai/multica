package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The [Topic] block is paid for on every topic turn, so it stays compact.
const (
	chatTopicContextRecentMessages    = 5
	chatTopicContextRecentChars       = 1500
	chatTopicContextOtherTopics       = 40
	chatTopicContextOtherTopicsWindow = 24 * time.Hour
)

// ChatTopicContextInput is everything the [Topic] block renders. Topic is nil
// for a general turn in a chat that has topics.
type ChatTopicContextInput struct {
	Topic *db.ChatTopic
	Note  ChatTopicNoteBody
	// Recent is set only when the turn starts a fresh session: the topic's
	// latest messages, oldest first.
	Recent    []db.ChatMessage
	Restarted bool
	Others    []ChatTopicView
	Now       time.Time
}

// LoadChatTopicContext reads what a topic turn's [Topic] block needs. topic is
// nil for a general turn. fresh adds the topic's recent messages, excluding the
// turn's own input, which the prompt already carries.
func (s *TaskService) LoadChatTopicContext(ctx context.Context, session db.ChatSession, topic *db.ChatTopic, task db.AgentTaskQueue, fresh, restarted bool, now time.Time) (ChatTopicContextInput, error) {
	in := ChatTopicContextInput{Topic: topic, Restarted: restarted, Now: now}
	topics := &ChatTopicService{Tasks: s}
	views, err := topics.List(ctx, session.ID, []string{ChatTopicStatusOpen, ChatTopicStatusClosed})
	if err != nil {
		return in, err
	}
	for _, v := range views {
		if topic != nil && v.Topic.ID == topic.ID {
			continue
		}
		if now.Sub(v.Topic.LastActivityAt.Time) > chatTopicContextOtherTopicsWindow {
			continue
		}
		in.Others = append(in.Others, v)
		if len(in.Others) == chatTopicContextOtherTopics {
			break
		}
	}
	if topic == nil {
		return in, nil
	}
	note, err := loadChatTopicNote(ctx, s.Queries, topic.ID)
	if err != nil {
		return in, err
	}
	in.Note = note.Body
	if fresh {
		rows, err := s.Queries.ListRecentChatTopicMessages(ctx, db.ListRecentChatTopicMessagesParams{
			ChatSessionID: session.ID,
			TopicID:       topic.ID,
			ExcludeTaskID: chatInputOwnerID(task),
			RowLimit:      chatTopicContextRecentMessages,
		})
		if err != nil {
			return in, fmt.Errorf("load recent chat topic messages: %w", err)
		}
		for i := len(rows) - 1; i >= 0; i-- {
			in.Recent = append(in.Recent, rows[i])
		}
	}
	return in, nil
}

// RenderChatTopicContext renders the [Topic] block a topic turn's prompt
// carries before the user message. Empty sections are omitted.
func RenderChatTopicContext(in ChatTopicContextInput) string {
	var b strings.Builder
	if in.Topic == nil {
		if len(in.Others) == 0 {
			return ""
		}
		b.WriteString("[Topic] This turn is in the chat's general stream, not in a topic; `multica chat topic --help` shows how to work with topics.\n")
		writeChatTopicIndex(&b, in.Others, in.Now)
		return b.String()
	}

	fmt.Fprintf(&b, "[Topic] This turn belongs to topic %s %q in this chat. Your session memory holds only this topic's turns; other topics are listed below.\n",
		ChatTopicRef(in.Topic.Number), in.Topic.Title)
	if in.Topic.Status == ChatTopicStatusClosed {
		b.WriteString("The topic is closed; reopen it with `multica chat topic reopen` if the work continues.\n")
	}
	if in.Note.Status != "" {
		fmt.Fprintf(&b, "Status: %s\n", in.Note.Status)
	}
	if in.Note.Summary != "" {
		fmt.Fprintf(&b, "Summary: %s\n", in.Note.Summary)
	}
	if len(in.Note.Decisions) > 0 {
		b.WriteString("Decisions:\n")
		for _, d := range in.Note.Decisions {
			fmt.Fprintf(&b, "- %s%s\n", d.Text, chatTopicDateSuffix("", d.At))
		}
	}
	if questions := in.Note.UnansweredQuestions(); len(questions) > 0 {
		b.WriteString("Open questions:\n")
		for _, q := range questions {
			fmt.Fprintf(&b, "- %s: %s%s\n", q.ID, q.Text, chatTopicDateSuffix("asked ", q.AskedAt))
		}
	}
	if len(in.Note.Links) > 0 {
		b.WriteString("Links:\n")
		for _, l := range in.Note.Links {
			if l.Title != "" {
				fmt.Fprintf(&b, "- %s: %s (%s)\n", l.Kind, l.Ref, l.Title)
			} else {
				fmt.Fprintf(&b, "- %s: %s\n", l.Kind, l.Ref)
			}
		}
	}
	if len(in.Recent) > 0 {
		if in.Restarted {
			b.WriteString("Recent messages in this topic (your session was restarted to keep its context small; the note and these messages carry the topic forward):\n")
		} else {
			b.WriteString("Recent messages in this topic (your session starts fresh):\n")
		}
		for _, m := range in.Recent {
			who := "person"
			if m.Role == "assistant" {
				who = "you"
			}
			text := strings.Join(strings.Fields(truncateRunes(m.Content, chatTopicContextRecentChars)), " ")
			fmt.Fprintf(&b, "- %s (%s): %s\n", who, m.CreatedAt.Time.UTC().Format("Jan 2 15:04"), text)
		}
	}
	writeChatTopicIndex(&b, in.Others, in.Now)
	b.WriteString("Use `multica chat topic --help` to read another topic, update this topic's note (do it at the end of a turn, only when something changed), or move a message to the right topic.\n")
	return b.String()
}

func writeChatTopicIndex(b *strings.Builder, others []ChatTopicView, now time.Time) {
	if len(others) == 0 {
		return
	}
	b.WriteString("[Other topics] active in the last 24 h, open questions first (at most 40):\n")
	for _, v := range others {
		fmt.Fprintf(b, "- %s %q (%s)\n", ChatTopicRef(v.Topic.Number), v.Topic.Title, chatTopicIndexDetail(v, now))
	}
}

func chatTopicIndexDetail(v ChatTopicView, now time.Time) string {
	if v.Topic.Status == ChatTopicStatusClosed {
		return "closed"
	}
	parts := make([]string, 0, 2)
	switch v.OpenQuestionCount {
	case 0:
	case 1:
		parts = append(parts, "1 open question")
	default:
		parts = append(parts, fmt.Sprintf("%d open questions", v.OpenQuestionCount))
	}
	parts = append(parts, chatTopicAgo(now.Sub(v.Topic.LastActivityAt.Time)))
	return strings.Join(parts, ", ")
}

func chatTopicAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d/time.Minute))
	default:
		return fmt.Sprintf("%d h ago", int(d/time.Hour))
	}
}

// chatTopicDateSuffix renders " (Dec 16)" for an RFC3339 time, or nothing.
func chatTopicDateSuffix(label, at string) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return ""
	}
	return " (" + label + t.UTC().Format("Jan 2") + ")"
}

// ChatTopicResume is how a topic turn resumes: the topic's own session pointer
// when its runtime matches, or a fresh session once the topic session's
// measured history passed the chat's budget.
type ChatTopicResume struct {
	PriorSessionID string
	PriorWorkDir   string
	Restart        bool
	// NotBefore bounds the last-session fallback after a restart.
	NotBefore pgtype.Timestamptz
}

// chatTopicHistoryTokens is the measured size of the topic session's history:
// the context of its latest call minus that of the session's first call (the
// agent's fixed setup and what the session started with). It is zero until
// both have been measured, so a topic whose turns report no call contexts
// never restarts on a guess.
func chatTopicHistoryTokens(topic db.ChatTopic) int64 {
	if !topic.LastContextTokens.Valid || !topic.BaseContextTokens.Valid {
		return 0
	}
	return max(int64(topic.LastContextTokens.Int32)-int64(topic.BaseContextTokens.Int32), 0)
}

// ChatTopicResumeFor decides a topic turn's resume pointer. The chat's work
// directory stands in when the topic has none yet, so a new topic keeps the
// chat's files.
func ChatTopicResumeFor(session db.ChatSession, topic db.ChatTopic, task db.AgentTaskQueue, now time.Time) ChatTopicResume {
	var r ChatTopicResume
	budget := ChatTopicContextBudget(session)
	r.Restart = budget > 0 && chatTopicHistoryTokens(topic) > budget
	if topic.WorkDir.Valid {
		r.PriorWorkDir = topic.WorkDir.String
	} else if session.WorkDir.Valid {
		r.PriorWorkDir = session.WorkDir.String
	}
	switch {
	case r.Restart:
		r.NotBefore = pgtype.Timestamptz{Time: now, Valid: true}
	case topic.RestartedAt.Valid:
		r.NotBefore = topic.RestartedAt
	}
	if !r.Restart && topic.SessionID.Valid && topic.RuntimeID.Valid && topic.RuntimeID == task.RuntimeID {
		r.PriorSessionID = topic.SessionID.String
	}
	return r
}

// MarkChatTopicFreshSession records that a topic turn starts a fresh session:
// its measured sizes start over, and a restart also drops the old pointer.
func (s *TaskService) MarkChatTopicFreshSession(ctx context.Context, topicID pgtype.UUID, restarted bool) error {
	return s.Queries.MarkChatTopicFreshSession(ctx, db.MarkChatTopicFreshSessionParams{ID: topicID, Restarted: restarted})
}
