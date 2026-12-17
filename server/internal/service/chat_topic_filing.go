package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ChatTopicLLM is the slice of the server's LLM client the topic router uses.
type ChatTopicLLM interface {
	Enabled() bool
	GenerateText(ctx context.Context, model, systemPrompt, userPrompt string) (string, error)
}

// ChatTopicRouterMetrics records one router call: its result (hit, new,
// general or failure) and how long it took.
type ChatTopicRouterMetrics interface {
	RecordChatTopicRouter(result string, seconds float64)
}

// Router results, as recorded in metrics.
const (
	ChatTopicRouterHit     = "hit"
	ChatTopicRouterNew     = "new"
	ChatTopicRouterGeneral = "general"
	ChatTopicRouterFailure = "failure"
)

const (
	chatTopicRouterTimeout      = 4 * time.Second
	chatTopicRouterMaxTopics    = 40
	chatTopicRouterReplyChars   = 600
	chatTopicRouterMessageChars = 2000
	// chatTopicReplyMaxChars bounds what counts as a short answer to the
	// question the latest reply asked.
	chatTopicReplyMaxChars = 280
)

// ChatTopicGeneral is the request value that files a message into the
// general stream.
const ChatTopicGeneral = "general"

// ChatTopicFiling is where a person's message goes. A zero value means no
// filing happened (the chat has no open topic, or topics are off): the
// message is general and records no filing reason.
type ChatTopicFiling struct {
	TopicID pgtype.UUID
	FiledBy string
	// Created is set when the router opened a new topic for the message.
	Created *db.ChatTopic
}

// Filed reports whether a filing decision was made.
func (f ChatTopicFiling) Filed() bool { return f.FiledBy != "" }

// chatTopicRouterSystemPrompt names no language, like the chat title prompt:
// a prompt that spells one out reads as permission to answer in it.
const chatTopicRouterSystemPrompt = `You file one new chat message into the right topic of a conversation.

The conversation is split into topics. You get its open topics (reference, title, status line and open questions), the topic and opening of the assistant's latest reply, and the new message.

Answer with exactly one line and nothing else, in one of these forms:
- T<number>: the open topic the message continues, with its reference exactly as listed.
- new: <title>: the message starts separate work that fits no open topic; the title is a few words in the same language as the message.
- general: small talk, a question about nothing in particular, or a message that belongs to no single topic.

Rules:
- Prefer an open topic when the message plausibly continues it.
- A short answer to the assistant's latest reply belongs to that reply's topic.
- Do NOT explain the choice, repeat the message, or wrap the answer in quotes or punctuation.`

var chatTopicPrefixRe = regexp.MustCompile(`^\s*[Tt]([0-9]{1,9})\s*:`)

// File decides where a person's message goes, in order: an explicit topic in
// the request, a "T<n>:" prefix, a short answer to the question the latest
// reply asked, the router, and finally the topic of the chat's latest message
// if it is still open. Automatic filing only runs while the chat has an open
// topic; otherwise the message is general, as in a chat without topics.
// requested is "", "general" or a topic id.
func (s *ChatTopicService) File(ctx context.Context, session db.ChatSession, requested, content string) (ChatTopicFiling, error) {
	q := s.Tasks.Queries
	requested = strings.TrimSpace(requested)
	if requested != "" {
		if requested == ChatTopicGeneral {
			return ChatTopicFiling{FiledBy: ChatTopicFiledByPerson}, nil
		}
		id, err := util.ParseUUID(requested)
		if err != nil {
			return ChatTopicFiling{}, chatTopicInputError(`topic_id must be a topic id or "general"`)
		}
		topic, err := s.Get(ctx, session.ID, id)
		if err != nil {
			return ChatTopicFiling{}, err
		}
		if topic, err = s.Live(ctx, topic); err != nil {
			return ChatTopicFiling{}, err
		}
		return ChatTopicFiling{TopicID: topic.ID, FiledBy: ChatTopicFiledByPerson}, nil
	}

	open, err := q.CountOpenChatTopicsForSession(ctx, session.ID)
	if err != nil {
		return ChatTopicFiling{}, fmt.Errorf("count open chat topics: %w", err)
	}
	if open == 0 {
		return ChatTopicFiling{}, nil
	}

	if m := chatTopicPrefixRe.FindStringSubmatch(content); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			topic, err := q.GetChatTopicByNumber(ctx, db.GetChatTopicByNumberParams{ChatSessionID: session.ID, Number: int32(n)})
			switch {
			case err == nil:
				if topic, err = s.Live(ctx, topic); err == nil {
					return ChatTopicFiling{TopicID: topic.ID, FiledBy: ChatTopicFiledByPrefix}, nil
				}
				if !errors.Is(err, ErrChatTopicNotFound) {
					return ChatTopicFiling{}, err
				}
			case !errors.Is(err, pgx.ErrNoRows):
				return ChatTopicFiling{}, fmt.Errorf("load chat topic: %w", err)
			}
		}
	}

	latest, err := q.GetLatestAssistantChatMessageForSession(ctx, session.ID)
	hasLatest := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ChatTopicFiling{}, fmt.Errorf("load latest assistant message: %w", err)
	}
	if hasLatest && latest.TopicID.Valid && utf8.RuneCountInString(strings.TrimSpace(content)) <= chatTopicReplyMaxChars {
		if topicID, ok, err := s.answersOpenQuestion(ctx, latest); err != nil {
			return ChatTopicFiling{}, err
		} else if ok {
			return ChatTopicFiling{TopicID: topicID, FiledBy: ChatTopicFiledByReply}, nil
		}
	}

	if s.LLM != nil && s.LLM.Enabled() {
		var latestPtr *db.ChatMessage
		if hasLatest {
			latestPtr = &latest
		}
		filing, ok := s.route(ctx, session, latestPtr, content)
		if ok {
			return filing, nil
		}
	}

	row, err := q.GetLatestChatMessageTopic(ctx, session.ID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ChatTopicFiling{}, fmt.Errorf("load latest chat message topic: %w", err)
	}
	if err == nil && row.TopicID.Valid && row.TopicStatus == ChatTopicStatusOpen {
		return ChatTopicFiling{TopicID: row.TopicID, FiledBy: ChatTopicFiledByFallback}, nil
	}
	return ChatTopicFiling{FiledBy: ChatTopicFiledByFallback}, nil
}

// answersOpenQuestion reports whether the latest reply's topic has an
// unanswered question that reply's turn asked.
func (s *ChatTopicService) answersOpenQuestion(ctx context.Context, latest db.ChatMessage) (pgtype.UUID, bool, error) {
	topic, err := s.Tasks.Queries.GetChatTopic(ctx, latest.TopicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, false, nil
	}
	if err != nil {
		return pgtype.UUID{}, false, fmt.Errorf("load chat topic: %w", err)
	}
	if topic, err = s.Live(ctx, topic); err != nil {
		if errors.Is(err, ErrChatTopicNotFound) {
			return pgtype.UUID{}, false, nil
		}
		return pgtype.UUID{}, false, err
	}
	note, err := s.GetNote(ctx, topic.ID)
	if err != nil {
		return pgtype.UUID{}, false, err
	}
	taskID := util.UUIDToString(latest.TaskID)
	for _, question := range note.Body.UnansweredQuestions() {
		if question.TaskID != nil && *question.TaskID == taskID {
			return topic.ID, true, nil
		}
	}
	return pgtype.UUID{}, false, nil
}

// route asks the LLM where the message goes. ok is false when the call failed,
// timed out or answered outside the contract; the caller then falls back.
func (s *ChatTopicService) route(ctx context.Context, session db.ChatSession, latest *db.ChatMessage, content string) (ChatTopicFiling, bool) {
	started := time.Now()
	record := func(result string) {
		if s.Metrics != nil {
			s.Metrics.RecordChatTopicRouter(result, time.Since(started).Seconds())
		}
	}
	topics, err := s.List(ctx, session.ID, []string{ChatTopicStatusOpen})
	if err != nil {
		slog.Warn("chat topic router: list topics failed", "chat_session_id", util.UUIDToString(session.ID), "error", err)
		record(ChatTopicRouterFailure)
		return ChatTopicFiling{}, false
	}
	if len(topics) > chatTopicRouterMaxTopics {
		topics = topics[:chatTopicRouterMaxTopics]
	}
	byNumber := make(map[int32]db.ChatTopic, len(topics))
	var b strings.Builder
	b.WriteString("Open topics:\n")
	for _, t := range topics {
		byNumber[t.Topic.Number] = t.Topic
		fmt.Fprintf(&b, "- %s %q", ChatTopicRef(t.Topic.Number), t.Topic.Title)
		if t.StatusLine != "" {
			fmt.Fprintf(&b, " | status: %s", t.StatusLine)
		}
		if t.OpenQuestionCount > 0 {
			if note, err := s.GetNote(ctx, t.Topic.ID); err == nil {
				questions := note.Body.UnansweredQuestions()
				texts := make([]string, 0, len(questions))
				for _, q := range questions {
					texts = append(texts, truncateRunes(q.Text, 200))
				}
				fmt.Fprintf(&b, " | open questions: %s", strings.Join(texts, "; "))
			}
		}
		b.WriteString("\n")
	}
	if latest != nil {
		ref := "general"
		if latest.TopicID.Valid {
			if topic, err := s.Tasks.Queries.GetChatTopic(ctx, latest.TopicID); err == nil {
				ref = ChatTopicRef(topic.Number)
			}
		}
		fmt.Fprintf(&b, "\nLatest assistant reply (topic %s):\n%s\n", ref, truncateRunes(latest.Content, chatTopicRouterReplyChars))
	}
	fmt.Fprintf(&b, "\nNew message:\n%s\n", truncateRunes(content, chatTopicRouterMessageChars))

	callCtx, cancel := context.WithTimeout(ctx, chatTopicRouterTimeout)
	defer cancel()
	raw, err := s.LLM.GenerateText(callCtx, "", chatTopicRouterSystemPrompt, b.String())
	if err != nil {
		slog.Info("chat topic router call failed; falling back", "chat_session_id", util.UUIDToString(session.ID), "error", err)
		record(ChatTopicRouterFailure)
		return ChatTopicFiling{}, false
	}
	answer, ok := ParseChatTopicRouterAnswer(raw)
	if !ok {
		logChatTopicRouterUnusable(session, raw)
		record(ChatTopicRouterFailure)
		return ChatTopicFiling{}, false
	}
	switch answer.Kind {
	case ChatTopicRouterGeneral:
		record(ChatTopicRouterGeneral)
		return ChatTopicFiling{FiledBy: ChatTopicFiledByRouter}, true
	case ChatTopicRouterHit:
		topic, ok := byNumber[answer.Number]
		if !ok {
			logChatTopicRouterUnusable(session, raw)
			record(ChatTopicRouterFailure)
			return ChatTopicFiling{}, false
		}
		record(ChatTopicRouterHit)
		return ChatTopicFiling{TopicID: topic.ID, FiledBy: ChatTopicFiledByRouter}, true
	case ChatTopicRouterNew:
		created, err := s.Create(ctx, session, answer.Title, "system", pgtype.UUID{})
		if err != nil {
			slog.Warn("chat topic router: create topic failed", "chat_session_id", util.UUIDToString(session.ID), "error", err)
			record(ChatTopicRouterFailure)
			return ChatTopicFiling{}, false
		}
		record(ChatTopicRouterNew)
		return ChatTopicFiling{TopicID: created.ID, FiledBy: ChatTopicFiledByRouter, Created: &created}, true
	}
	record(ChatTopicRouterFailure)
	return ChatTopicFiling{}, false
}

// logChatTopicRouterUnusable records a router answer that could not be used:
// unparseable, or naming a topic that is not open. Only the answer's shape is
// logged, never its text, which can echo chat content.
func logChatTopicRouterUnusable(session db.ChatSession, raw string) {
	answer := strings.TrimSpace(raw)
	lines := 0
	if answer != "" {
		lines = strings.Count(strings.ReplaceAll(answer, "\r\n", "\n"), "\n") + 1
	}
	slog.Info("chat topic router answer unusable; falling back",
		"chat_session_id", util.UUIDToString(session.ID),
		"answer_runes", utf8.RuneCountInString(answer),
		"answer_lines", lines)
}

func isLineBreak(r rune) bool { return r == '\n' || r == '\r' }

// ChatTopicRouterAnswer is a parsed router reply.
type ChatTopicRouterAnswer struct {
	Kind   string // ChatTopicRouterHit, ChatTopicRouterNew or ChatTopicRouterGeneral
	Number int32
	Title  string
}

var (
	chatTopicRouterHitRe = regexp.MustCompile(`^[Tt]([0-9]{1,9})(?:\s*:.*)?$`)
	chatTopicRouterNewRe = regexp.MustCompile(`^(?i:new)\s*:\s*(.+)$`)
	// chatTopicRouterGeneralRe accepts "general" alone or followed by a
	// colon and a reason.
	chatTopicRouterGeneralRe = regexp.MustCompile(`^(?i:general)(?:\s*:.*)?$`)
)

// ParseChatTopicRouterAnswer reads the first non-empty line of the answer,
// which must be exactly one of "T<n>", "new: <title>" or "general"; any lines
// after it, such as an explanation, are ignored. Surrounding whitespace,
// wrapping quotes or backticks and one trailing period are tolerated, and so
// is a colon followed by an echoed title or a reason after "T<n>" or
// "general" ("T2: Billing export"), which small models often add. Anything
// else is a failure.
func ParseChatTopicRouterAnswer(raw string) (ChatTopicRouterAnswer, bool) {
	var s string
	for _, line := range strings.FieldsFunc(raw, isLineBreak) {
		if s = strings.TrimSpace(line); s != "" {
			break
		}
	}
	if s == "" {
		return ChatTopicRouterAnswer{}, false
	}
	s = strings.TrimSpace(strings.Trim(s, "`\"'"))
	s = strings.TrimSpace(strings.TrimSuffix(s, "."))
	if chatTopicRouterGeneralRe.MatchString(s) {
		return ChatTopicRouterAnswer{Kind: ChatTopicRouterGeneral}, true
	}
	if m := chatTopicRouterHitRe.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 {
			return ChatTopicRouterAnswer{}, false
		}
		return ChatTopicRouterAnswer{Kind: ChatTopicRouterHit, Number: int32(n)}, true
	}
	if m := chatTopicRouterNewRe.FindStringSubmatch(s); m != nil {
		title := strings.TrimSpace(strings.Trim(strings.TrimSpace(m[1]), "`\"'“”"))
		normalized, err := NormalizeChatTopicTitle(title)
		if err != nil {
			return ChatTopicRouterAnswer{}, false
		}
		return ChatTopicRouterAnswer{Kind: ChatTopicRouterNew, Title: normalized}, true
	}
	return ChatTopicRouterAnswer{}, false
}

// liveChatTopicFiling re-reads a filing's topic inside the send transaction
// and follows a merge committed since the filing was decided. A topic that is
// gone leaves the message general.
func liveChatTopicFiling(ctx context.Context, qtx *db.Queries, filing ChatTopicFiling) (ChatTopicFiling, error) {
	if !filing.TopicID.Valid {
		return filing, nil
	}
	topic, err := qtx.GetChatTopic(ctx, filing.TopicID)
	if errors.Is(err, pgx.ErrNoRows) {
		filing.TopicID = pgtype.UUID{}
		return filing, nil
	}
	if err != nil {
		return filing, fmt.Errorf("load chat topic: %w", err)
	}
	live, err := liveChatTopic(ctx, qtx, topic)
	if errors.Is(err, ErrChatTopicNotFound) {
		filing.TopicID = pgtype.UUID{}
		return filing, nil
	}
	if err != nil {
		return filing, err
	}
	filing.TopicID = live.ID
	return filing, nil
}

// steeredChatTopicFiling files a message that joins the running turn. The
// turn already belongs to a topic (or to the general stream), so the message
// follows it; only a message the person explicitly filed elsewhere is not
// steered and becomes its own turn (ok false).
func steeredChatTopicFiling(filing ChatTopicFiling, running db.AgentTaskQueue) (ChatTopicFiling, bool) {
	if filing.TopicID == running.ChatTopicID {
		return filing, true
	}
	if filing.FiledBy == ChatTopicFiledByPerson || filing.FiledBy == ChatTopicFiledByPrefix {
		return filing, false
	}
	if !filing.Filed() && !running.ChatTopicID.Valid {
		return filing, true
	}
	return ChatTopicFiling{TopicID: running.ChatTopicID, FiledBy: ChatTopicFiledByFallback}, true
}
