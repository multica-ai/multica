package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

var (
	ErrChatTopicNotFound = errors.New("chat topic not found")
	ErrChatTopicInput    = errors.New("invalid chat topic request")
	// ErrChatTopicNoteLimit is a note over one of its size limits (422).
	ErrChatTopicNoteLimit = errors.New("chat topic note limit exceeded")
	// ErrChatTopicNoteConflict is a note write whose base revision is stale
	// (409); the error carries the current note.
	ErrChatTopicNoteConflict = errors.New("chat topic note has changed")
	ErrChatTopicMerged       = errors.New("chat topic has been merged")
	// ErrChatTopicChannelSession refuses topics in a chat bound to an IM
	// channel; topics are a Multica chat feature for now.
	ErrChatTopicChannelSession = errors.New("topics are not available in chats connected to a messaging channel")
	// ErrChatTopicProjectSession refuses topics in a project's own chats. A
	// project's main chat is one conversation that its lead agents hand over
	// with a rolling summary, which separate topic sessions would split.
	ErrChatTopicProjectSession = errors.New("topics are not available in project chats")
)

const (
	ChatTopicTitleMax = 120
	// ChatTopicDefaultContextBudget is the history size, in tokens, past which
	// a topic turn starts a fresh session seeded with the topic note, when the
	// chat sets no budget of its own. History is measured above the session's
	// first call, so the agent's fixed setup does not count against it.
	ChatTopicDefaultContextBudget = 100_000

	chatTopicListLimit = 500
)

// Topic statuses.
const (
	ChatTopicStatusOpen   = "open"
	ChatTopicStatusClosed = "closed"
	ChatTopicStatusMerged = "merged"
)

// How a message was filed into a topic (chat_message.topic_filed_by).
const (
	ChatTopicFiledByPerson   = "person"
	ChatTopicFiledByPrefix   = "prefix"
	ChatTopicFiledByReply    = "reply"
	ChatTopicFiledByRouter   = "router"
	ChatTopicFiledByFallback = "fallback"
	ChatTopicFiledByAgent    = "agent"
	ChatTopicFiledByMove     = "move"
	ChatTopicFiledByWakeup   = "wakeup"
)

// ChatTopicService manages a chat's topics: their lifecycle, notes, merges and
// where a person's message is filed.
type ChatTopicService struct {
	Tasks *TaskService
	// LLM backs the router that files a message no explicit rule placed. Nil
	// or disabled skips straight to the fallback.
	LLM ChatTopicLLM
	// Metrics records router outcomes; nil records nothing.
	Metrics ChatTopicRouterMetrics
	now     func() time.Time
}

func (s *ChatTopicService) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// ChatTopicView is a topic with the note-derived fields lists show.
type ChatTopicView struct {
	Topic             db.ChatTopic
	StatusLine        string
	OpenQuestionCount int
}

// ChatTopicNoteView is a topic's note. A topic that was never written has an
// empty note at revision 0.
type ChatTopicNoteView struct {
	TopicID       pgtype.UUID
	Revision      int32
	Body          ChatTopicNoteBody
	UpdatedAt     pgtype.Timestamptz
	UpdatedByType string
	UpdatedByID   pgtype.UUID
}

// ChatTopicNoteConflictError is a note write whose base revision is stale.
type ChatTopicNoteConflictError struct {
	Current ChatTopicNoteView
}

func (e *ChatTopicNoteConflictError) Error() string {
	return fmt.Sprintf("%s: the note is at revision %d", ErrChatTopicNoteConflict, e.Current.Revision)
}

func (e *ChatTopicNoteConflictError) Is(target error) bool {
	return target == ErrChatTopicNoteConflict
}

func chatTopicInputError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrChatTopicInput, fmt.Sprintf(format, args...))
}

// ChatTopicRef renders a topic's per-chat reference, T7.
func ChatTopicRef(number int32) string {
	return "T" + strconv.Itoa(int(number))
}

// ChatTopicContextBudget is the session's effective topic restart budget: 0
// never restarts.
func ChatTopicContextBudget(session db.ChatSession) int64 {
	if !session.TopicContextBudget.Valid {
		return ChatTopicDefaultContextBudget
	}
	if session.TopicContextBudget.Int32 < 0 {
		return 0
	}
	return int64(session.TopicContextBudget.Int32)
}

// NormalizeChatTopicTitle collapses whitespace and checks the length.
func NormalizeChatTopicTitle(title string) (string, error) {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return "", chatTopicInputError("title is required")
	}
	if n := utf8.RuneCountInString(title); n > ChatTopicTitleMax {
		return "", chatTopicInputError("title is %d characters; the limit is %d", n, ChatTopicTitleMax)
	}
	return title, nil
}

// ChatTopicsUnavailable reports whether err refused topics because of the kind
// of chat.
func ChatTopicsUnavailable(err error) bool {
	return errors.Is(err, ErrChatTopicChannelSession) || errors.Is(err, ErrChatTopicProjectSession)
}

// RequireTopicSession refuses a project's own chat and a chat bound to an IM
// channel.
func (s *ChatTopicService) RequireTopicSession(ctx context.Context, session db.ChatSession) error {
	if session.IsProjectMain || session.IsProjectChannel {
		return ErrChatTopicProjectSession
	}
	_, err := s.Tasks.Queries.GetChannelChatSessionBindingBySessionAny(ctx, session.ID)
	switch {
	case err == nil:
		return ErrChatTopicChannelSession
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	default:
		return fmt.Errorf("read chat channel binding: %w", err)
	}
}

// ChatTopicStatusFilter turns a list filter (open, closed, all) into the
// statuses to read. Merged topics are never listed.
func ChatTopicStatusFilter(filter string) ([]string, error) {
	switch filter {
	case "", "all":
		return []string{ChatTopicStatusOpen, ChatTopicStatusClosed}, nil
	case ChatTopicStatusOpen:
		return []string{ChatTopicStatusOpen}, nil
	case ChatTopicStatusClosed:
		return []string{ChatTopicStatusClosed}, nil
	default:
		return nil, chatTopicInputError("status must be open, closed or all")
	}
}

// List returns a chat's topics: open ones with open questions first, then by
// last activity.
func (s *ChatTopicService) List(ctx context.Context, sessionID pgtype.UUID, statuses []string) ([]ChatTopicView, error) {
	rows, err := s.Tasks.Queries.ListChatTopicsForSession(ctx, db.ListChatTopicsForSessionParams{
		ChatSessionID: sessionID,
		Statuses:      statuses,
		RowLimit:      chatTopicListLimit,
	})
	if err != nil {
		return nil, fmt.Errorf("list chat topics: %w", err)
	}
	out := make([]ChatTopicView, 0, len(rows))
	for _, r := range rows {
		out = append(out, ChatTopicView{
			Topic: db.ChatTopic{
				ID: r.ID, WorkspaceID: r.WorkspaceID, ChatSessionID: r.ChatSessionID, Number: r.Number,
				Title: r.Title, Status: r.Status, MergedIntoID: r.MergedIntoID, SessionID: r.SessionID,
				RuntimeID: r.RuntimeID, WorkDir: r.WorkDir, LastContextTokens: r.LastContextTokens, BaseContextTokens: r.BaseContextTokens,
				RestartedAt: r.RestartedAt, CreatedByType: r.CreatedByType, CreatedByID: r.CreatedByID,
				CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, LastActivityAt: r.LastActivityAt,
			},
			StatusLine:        r.StatusLine,
			OpenQuestionCount: int(r.OpenQuestionCount),
		})
	}
	return out, nil
}

// View loads one topic with its note-derived fields.
func (s *ChatTopicService) View(ctx context.Context, topicID pgtype.UUID) (ChatTopicView, error) {
	r, err := s.Tasks.Queries.GetChatTopicView(ctx, topicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ChatTopicView{}, ErrChatTopicNotFound
	}
	if err != nil {
		return ChatTopicView{}, fmt.Errorf("load chat topic: %w", err)
	}
	return ChatTopicView{
		Topic: db.ChatTopic{
			ID: r.ID, WorkspaceID: r.WorkspaceID, ChatSessionID: r.ChatSessionID, Number: r.Number,
			Title: r.Title, Status: r.Status, MergedIntoID: r.MergedIntoID, SessionID: r.SessionID,
			RuntimeID: r.RuntimeID, WorkDir: r.WorkDir, LastContextTokens: r.LastContextTokens, BaseContextTokens: r.BaseContextTokens,
			RestartedAt: r.RestartedAt, CreatedByType: r.CreatedByType, CreatedByID: r.CreatedByID,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, LastActivityAt: r.LastActivityAt,
		},
		StatusLine:        r.StatusLine,
		OpenQuestionCount: int(r.OpenQuestionCount),
	}, nil
}

// Get loads a topic of this chat by id, without following a merge.
func (s *ChatTopicService) Get(ctx context.Context, sessionID, topicID pgtype.UUID) (db.ChatTopic, error) {
	topic, err := s.Tasks.Queries.GetChatTopicInSession(ctx, db.GetChatTopicInSessionParams{ID: topicID, ChatSessionID: sessionID})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.ChatTopic{}, ErrChatTopicNotFound
	}
	if err != nil {
		return db.ChatTopic{}, fmt.Errorf("load chat topic: %w", err)
	}
	return topic, nil
}

// Live follows a merged topic to the topic it was merged into.
func (s *ChatTopicService) Live(ctx context.Context, topic db.ChatTopic) (db.ChatTopic, error) {
	return liveChatTopic(ctx, s.Tasks.Queries, topic)
}

func liveChatTopic(ctx context.Context, q *db.Queries, topic db.ChatTopic) (db.ChatTopic, error) {
	// Merges repoint earlier merges at the new target, so one step is enough;
	// the bound only guards against a corrupt cycle.
	for i := 0; i < 4 && topic.Status == ChatTopicStatusMerged && topic.MergedIntoID.Valid; i++ {
		next, err := q.GetChatTopic(ctx, topic.MergedIntoID)
		if errors.Is(err, pgx.ErrNoRows) {
			return db.ChatTopic{}, ErrChatTopicNotFound
		}
		if err != nil {
			return db.ChatTopic{}, fmt.Errorf("load merged chat topic target: %w", err)
		}
		topic = next
	}
	if topic.Status == ChatTopicStatusMerged {
		return db.ChatTopic{}, ErrChatTopicNotFound
	}
	return topic, nil
}

var chatTopicRefRe = regexp.MustCompile(`^(?i:t)?([0-9]{1,9})$`)

// Resolve reads a topic reference in this chat: T7, 7 or a topic id. A merged
// topic resolves to the topic it was merged into.
func (s *ChatTopicService) Resolve(ctx context.Context, sessionID pgtype.UUID, ref string) (db.ChatTopic, error) {
	ref = strings.TrimSpace(ref)
	if m := chatTopicRefRe.FindStringSubmatch(ref); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return db.ChatTopic{}, ErrChatTopicNotFound
		}
		topic, err := s.Tasks.Queries.GetChatTopicByNumber(ctx, db.GetChatTopicByNumberParams{ChatSessionID: sessionID, Number: int32(n)})
		if errors.Is(err, pgx.ErrNoRows) {
			return db.ChatTopic{}, ErrChatTopicNotFound
		}
		if err != nil {
			return db.ChatTopic{}, fmt.Errorf("load chat topic: %w", err)
		}
		return s.Live(ctx, topic)
	}
	id, err := util.ParseUUID(ref)
	if err != nil {
		return db.ChatTopic{}, chatTopicInputError("a topic reference is T<number>, a number or a topic id")
	}
	topic, err := s.Get(ctx, sessionID, id)
	if err != nil {
		return db.ChatTopic{}, err
	}
	return s.Live(ctx, topic)
}

// Create opens a new topic in a chat.
func (s *ChatTopicService) Create(ctx context.Context, session db.ChatSession, title, actorType string, actorID pgtype.UUID) (db.ChatTopic, error) {
	title, err := NormalizeChatTopicTitle(title)
	if err != nil {
		return db.ChatTopic{}, err
	}
	var created db.ChatTopic
	err = s.Tasks.runInTx(ctx, func(qtx *db.Queries) error {
		number, err := qtx.AllocateChatTopicNumber(ctx, session.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrChatSessionNotFound
		}
		if err != nil {
			return fmt.Errorf("allocate chat topic number: %w", err)
		}
		created, err = qtx.CreateChatTopic(ctx, db.CreateChatTopicParams{
			ID:            dbid.NewV7(),
			WorkspaceID:   session.WorkspaceID,
			ChatSessionID: session.ID,
			Number:        number,
			Title:         title,
			CreatedByType: actorType,
			CreatedByID:   actorID,
		})
		if err != nil {
			return fmt.Errorf("create chat topic: %w", err)
		}
		return nil
	})
	return created, err
}

// Update renames, closes or reopens a topic.
func (s *ChatTopicService) Update(ctx context.Context, topic db.ChatTopic, title, status *string) (db.ChatTopic, error) {
	params := db.UpdateChatTopicParams{ID: topic.ID}
	if title != nil {
		normalized, err := NormalizeChatTopicTitle(*title)
		if err != nil {
			return db.ChatTopic{}, err
		}
		params.Title = pgtype.Text{String: normalized, Valid: true}
	}
	if status != nil {
		if *status != ChatTopicStatusOpen && *status != ChatTopicStatusClosed {
			return db.ChatTopic{}, chatTopicInputError("status must be open or closed")
		}
		params.Status = pgtype.Text{String: *status, Valid: true}
	}
	if !params.Title.Valid && !params.Status.Valid {
		return db.ChatTopic{}, chatTopicInputError("give a title or a status")
	}
	updated, err := s.Tasks.Queries.UpdateChatTopic(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return db.ChatTopic{}, ErrChatTopicMerged
	}
	if err != nil {
		return db.ChatTopic{}, fmt.Errorf("update chat topic: %w", err)
	}
	return updated, nil
}

// GetNote returns a topic's note; a topic never written has an empty note at
// revision 0.
func (s *ChatTopicService) GetNote(ctx context.Context, topicID pgtype.UUID) (ChatTopicNoteView, error) {
	return loadChatTopicNote(ctx, s.Tasks.Queries, topicID)
}

func loadChatTopicNote(ctx context.Context, q *db.Queries, topicID pgtype.UUID) (ChatTopicNoteView, error) {
	note, err := q.GetChatTopicNote(ctx, topicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ChatTopicNoteView{TopicID: topicID, Body: DecodeChatTopicNoteBody(nil)}, nil
	}
	if err != nil {
		return ChatTopicNoteView{}, fmt.Errorf("load chat topic note: %w", err)
	}
	return chatTopicNoteView(note), nil
}

func chatTopicNoteView(note db.ChatTopicNote) ChatTopicNoteView {
	return ChatTopicNoteView{
		TopicID:       note.TopicID,
		Revision:      note.Revision,
		Body:          DecodeChatTopicNoteBody(note.Body),
		UpdatedAt:     note.UpdatedAt,
		UpdatedByType: note.UpdatedByType,
		UpdatedByID:   note.UpdatedByID,
	}
}

// WriteNote replaces a topic's note, compare-and-swap on baseRevision. A
// stale base returns a *ChatTopicNoteConflictError carrying the current note.
func (s *ChatTopicService) WriteNote(ctx context.Context, topicID pgtype.UUID, baseRevision int32, body ChatTopicNoteBody, actor ChatTopicNoteActor) (ChatTopicNoteView, error) {
	normalized, raw, err := normalizeChatTopicNote(body, actor, s.clock())
	if err != nil {
		return ChatTopicNoteView{}, err
	}
	var written ChatTopicNoteView
	err = s.Tasks.runInTx(ctx, func(qtx *db.Queries) error {
		topic, err := qtx.LockChatTopic(ctx, topicID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrChatTopicNotFound
		}
		if err != nil {
			return fmt.Errorf("lock chat topic: %w", err)
		}
		if topic.Status == ChatTopicStatusMerged {
			return ErrChatTopicMerged
		}
		current, err := loadChatTopicNote(ctx, qtx, topicID)
		if err != nil {
			return err
		}
		if current.Revision != baseRevision {
			return &ChatTopicNoteConflictError{Current: current}
		}
		written, err = storeChatTopicNote(ctx, qtx, topicID, current.Revision+1, raw, actor)
		return err
	})
	if err != nil {
		return ChatTopicNoteView{}, err
	}
	written.Body = normalized
	return written, nil
}

// storeChatTopicNote writes one note revision under the caller's topic lock:
// the note row, its revision row, revision pruning and the topic's activity.
func storeChatTopicNote(ctx context.Context, qtx *db.Queries, topicID pgtype.UUID, revision int32, raw []byte, actor ChatTopicNoteActor) (ChatTopicNoteView, error) {
	actorID := parseOptionalUUID(actor.ID)
	note, err := qtx.UpsertChatTopicNote(ctx, db.UpsertChatTopicNoteParams{
		TopicID:       topicID,
		Revision:      revision,
		Body:          raw,
		UpdatedByType: actor.Type,
		UpdatedByID:   actorID,
	})
	if err != nil {
		return ChatTopicNoteView{}, fmt.Errorf("write chat topic note: %w", err)
	}
	if err := qtx.CreateChatTopicNoteRevision(ctx, db.CreateChatTopicNoteRevisionParams{
		ID:            dbid.NewV7(),
		TopicID:       topicID,
		Revision:      revision,
		Body:          raw,
		UpdatedByType: actor.Type,
		UpdatedByID:   actorID,
	}); err != nil {
		return ChatTopicNoteView{}, fmt.Errorf("record chat topic note revision: %w", err)
	}
	if err := qtx.PruneChatTopicNoteRevisions(ctx, db.PruneChatTopicNoteRevisionsParams{
		TopicID:            topicID,
		OldestKeptRevision: revision - ChatTopicNoteRevisionsKept + 1,
	}); err != nil {
		return ChatTopicNoteView{}, fmt.Errorf("prune chat topic note revisions: %w", err)
	}
	if err := qtx.TouchChatTopicAfterNoteWrite(ctx, topicID); err != nil {
		return ChatTopicNoteView{}, fmt.Errorf("touch chat topic: %w", err)
	}
	return chatTopicNoteView(note), nil
}

// ListNoteRevisions returns a topic's note revisions, newest first.
func (s *ChatTopicService) ListNoteRevisions(ctx context.Context, topicID pgtype.UUID, limit int32) ([]db.ChatTopicNoteRevision, error) {
	if limit <= 0 || limit > ChatTopicNoteRevisionsKept {
		limit = ChatTopicNoteRevisionsKept
	}
	rows, err := s.Tasks.Queries.ListChatTopicNoteRevisions(ctx, db.ListChatTopicNoteRevisionsParams{TopicID: topicID, RowLimit: limit})
	if err != nil {
		return nil, fmt.Errorf("list chat topic note revisions: %w", err)
	}
	return rows, nil
}

// ChatTopicMergeResult is the outcome of a merge.
type ChatTopicMergeResult struct {
	Source db.ChatTopic
	Target db.ChatTopic
	// TargetNote is set when the merge wrote a new revision of the target's
	// note.
	TargetNote *ChatTopicNoteView
}

// Merge folds source into target. The source becomes merged and its number
// resolves to the target from now on; its messages, wakeups and unclaimed
// turns move to the target; its decisions, open questions and links are
// appended to the target's note; its agent session is dropped.
func (s *ChatTopicService) Merge(ctx context.Context, sessionID, sourceID, targetID pgtype.UUID, actor ChatTopicNoteActor) (ChatTopicMergeResult, error) {
	if sourceID == targetID {
		return ChatTopicMergeResult{}, chatTopicInputError("a topic cannot be merged into itself")
	}
	var out ChatTopicMergeResult
	err := s.Tasks.runInTx(ctx, func(qtx *db.Queries) error {
		if _, err := qtx.LockChatSessionForTopicWrite(ctx, sessionID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrChatSessionNotFound
			}
			return fmt.Errorf("lock chat session: %w", err)
		}
		// Lock both topics in id order so two opposite merges cannot deadlock.
		first, second := sourceID, targetID
		if util.UUIDToString(second) < util.UUIDToString(first) {
			first, second = second, first
		}
		locked := map[pgtype.UUID]db.ChatTopic{}
		for _, id := range []pgtype.UUID{first, second} {
			topic, err := qtx.LockChatTopic(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrChatTopicNotFound
			}
			if err != nil {
				return fmt.Errorf("lock chat topic: %w", err)
			}
			if topic.ChatSessionID != sessionID {
				return ErrChatTopicNotFound
			}
			if topic.Status == ChatTopicStatusMerged {
				return ErrChatTopicMerged
			}
			locked[id] = topic
		}
		source, target := locked[sourceID], locked[targetID]

		sourceNote, err := loadChatTopicNote(ctx, qtx, source.ID)
		if err != nil {
			return err
		}
		targetNote, err := loadChatTopicNote(ctx, qtx, target.ID)
		if err != nil {
			return err
		}
		if sourceNote.Body.hasItems() {
			combined := targetNote.Body
			for _, d := range sourceNote.Body.Decisions {
				d.ID = ""
				combined.Decisions = append(combined.Decisions, d)
			}
			for _, q := range sourceNote.Body.OpenQuestions {
				q.ID = ""
				combined.OpenQuestions = append(combined.OpenQuestions, q)
			}
			for _, l := range sourceNote.Body.Links {
				l.ID = ""
				combined.Links = append(combined.Links, l)
			}
			_, raw, err := normalizeChatTopicNote(combined, actor, s.clock())
			if err != nil {
				return err
			}
			written, err := storeChatTopicNote(ctx, qtx, target.ID, targetNote.Revision+1, raw, actor)
			if err != nil {
				return err
			}
			out.TargetNote = &written
		}

		if err := qtx.RepointMergedChatTopics(ctx, db.RepointMergedChatTopicsParams{MergedIntoID: target.ID, SourceID: source.ID}); err != nil {
			return fmt.Errorf("repoint merged chat topics: %w", err)
		}
		if out.Source, err = qtx.MarkChatTopicMerged(ctx, db.MarkChatTopicMergedParams{ID: source.ID, MergedIntoID: target.ID}); err != nil {
			return fmt.Errorf("mark chat topic merged: %w", err)
		}
		if err := qtx.MoveChatTopicMessages(ctx, db.MoveChatTopicMessagesParams{TargetID: target.ID, ChatSessionID: sessionID, SourceID: source.ID}); err != nil {
			return fmt.Errorf("move chat topic messages: %w", err)
		}
		if err := qtx.MoveChatTopicWakeups(ctx, db.MoveChatTopicWakeupsParams{TargetID: target.ID, ChatSessionID: sessionID, SourceID: source.ID}); err != nil {
			return fmt.Errorf("move chat topic wakeups: %w", err)
		}
		if err := qtx.MoveQueuedChatTopicTasks(ctx, db.MoveQueuedChatTopicTasksParams{TargetID: target.ID, SourceID: source.ID}); err != nil {
			return fmt.Errorf("move queued chat topic turns: %w", err)
		}
		if err := qtx.TouchChatTopicActivity(ctx, target.ID); err != nil {
			return fmt.Errorf("touch chat topic: %w", err)
		}
		out.Target, err = qtx.GetChatTopic(ctx, target.ID)
		return err
	})
	if err != nil {
		return ChatTopicMergeResult{}, err
	}
	return out, nil
}

func (b ChatTopicNoteBody) hasItems() bool {
	return len(b.Decisions) > 0 || len(b.OpenQuestions) > 0 || len(b.Links) > 0
}

// ChatMessageTopicMove is the outcome of moving one message.
type ChatMessageTopicMove struct {
	Message db.ChatMessage
	// TaskMoved reports that the message's turn had not been claimed yet and
	// now runs in the new topic.
	TaskMoved bool
}

// MoveMessage files one message into a topic, or into the general stream when
// topicID is invalid. If the message's turn is still unclaimed it moves too; a
// running or finished turn keeps the topic it ran under.
func (s *ChatTopicService) MoveMessage(ctx context.Context, sessionID, messageID, topicID pgtype.UUID, filedBy string) (ChatMessageTopicMove, error) {
	var out ChatMessageTopicMove
	err := s.Tasks.runInTx(ctx, func(qtx *db.Queries) error {
		if _, err := qtx.LockChatSessionForTopicWrite(ctx, sessionID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrChatSessionNotFound
			}
			return fmt.Errorf("lock chat session: %w", err)
		}
		if topicID.Valid {
			topic, err := qtx.GetChatTopicInSession(ctx, db.GetChatTopicInSessionParams{ID: topicID, ChatSessionID: sessionID})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrChatTopicNotFound
			}
			if err != nil {
				return fmt.Errorf("load chat topic: %w", err)
			}
			if topic, err = liveChatTopic(ctx, qtx, topic); err != nil {
				return err
			}
			topicID = topic.ID
			if err := qtx.TouchChatTopicActivity(ctx, topicID); err != nil {
				return fmt.Errorf("touch chat topic: %w", err)
			}
		}
		msg, err := qtx.SetChatMessageTopic(ctx, db.SetChatMessageTopicParams{
			ID:            messageID,
			ChatSessionID: sessionID,
			TopicID:       topicID,
			TopicFiledBy:  pgtype.Text{String: filedBy, Valid: true},
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrChatMessageNotFound
		}
		if err != nil {
			return fmt.Errorf("move chat message: %w", err)
		}
		out.Message = msg
		if msg.Role == "user" && msg.TaskID.Valid {
			n, err := qtx.SetQueuedChatTaskTopic(ctx, db.SetQueuedChatTaskTopicParams{
				ID:            msg.TaskID,
				ChatSessionID: sessionID,
				ChatTopicID:   topicID,
			})
			if err != nil {
				return fmt.Errorf("move queued chat turn: %w", err)
			}
			out.TaskMoved = n > 0
		}
		return nil
	})
	return out, err
}

// ErrChatMessageNotFound is a message id that names no message in this chat.
var ErrChatMessageNotFound = errors.New("chat message not found")

func parseOptionalUUID(s string) pgtype.UUID {
	if s == "" {
		return pgtype.UUID{}
	}
	id, err := util.ParseUUID(s)
	if err != nil {
		return pgtype.UUID{}
	}
	return id
}
