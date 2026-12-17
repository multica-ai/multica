package handler

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// chatTopicClaim is the topic half of a chat claim. With chat topics on, a
// turn filed into a topic resumes that topic's own agent session, and a
// general turn resumes only general turns' sessions.
type chatTopicClaim struct {
	// enabled scopes the claim by topic: chat topics are on and the turn is
	// not a channel or project conversation's.
	enabled bool
	// topicID is the turn's topic, followed through a merge; invalid for a
	// general turn.
	topicID pgtype.UUID
	// topic is the loaded topic; nil for a general turn, or when it could not
	// be read (the claim then still stays inside topicID's turns).
	topic  *db.ChatTopic
	resume service.ChatTopicResume
}

func (h *Handler) loadChatTopicClaim(ctx context.Context, cs db.ChatSession, task db.AgentTaskQueue, now time.Time) chatTopicClaim {
	if task.ChannelContextRevision.Valid || cs.IsProjectMain || cs.IsProjectChannel || !featureflags.ChatTopicsEnabled(ctx, h.FeatureFlags) {
		return chatTopicClaim{}
	}
	claim := chatTopicClaim{enabled: true}
	if !task.ChatTopicID.Valid {
		return claim
	}
	claim.topicID = task.ChatTopicID
	topics := h.chatTopics()
	topic, err := topics.Get(ctx, cs.ID, task.ChatTopicID)
	if err == nil {
		topic, err = topics.Live(ctx, topic)
	}
	if err != nil {
		slog.Warn("chat claim: load chat topic failed; starting the topic's session fresh",
			"task_id", uuidToString(task.ID),
			"chat_session_id", uuidToString(cs.ID),
			"chat_topic_id", uuidToString(task.ChatTopicID),
			"error", err)
		return claim
	}
	claim.topicID = topic.ID
	claim.topic = &topic
	claim.resume = service.ChatTopicResumeFor(cs, topic, task, now)
	return claim
}

// lastSessionScope narrows the last-session fallback and the rollout-missing
// check to this turn's topic, or to general turns.
func (c chatTopicClaim) lastSessionScope() (scoped bool, topicID pgtype.UUID, notBefore pgtype.Timestamptz) {
	if !c.enabled {
		return false, pgtype.UUID{}, pgtype.Timestamptz{}
	}
	return true, c.topicID, c.resume.NotBefore
}

// finish records a fresh topic session and renders the [Topic] block. It
// never fails the claim: the block is context, and the resume decision was
// already made.
func (h *Handler) finishChatTopicClaim(ctx context.Context, c chatTopicClaim, cs db.ChatSession, task db.AgentTaskQueue, priorSessionID string, now time.Time) string {
	if !c.enabled {
		return ""
	}
	fresh := priorSessionID == ""
	if c.topic == nil {
		if c.topicID.Valid {
			return ""
		}
		hasTopics, err := h.Queries.ChatSessionHasTopics(ctx, cs.ID)
		if err != nil || !hasTopics {
			return ""
		}
	} else if fresh {
		if err := h.TaskService.MarkChatTopicFreshSession(ctx, c.topic.ID, c.resume.Restart); err != nil {
			slog.Warn("chat claim: record fresh topic session failed",
				"task_id", uuidToString(task.ID),
				"chat_topic_id", uuidToString(c.topic.ID),
				"error", err)
		} else if c.resume.Restart {
			h.publishChatTopicRestarted(ctx, cs, c.topic.ID)
		}
	}
	in, err := h.TaskService.LoadChatTopicContext(ctx, cs, c.topic, task, fresh, c.resume.Restart, now)
	if err != nil {
		slog.Warn("chat claim: load chat topic context failed; claiming without it",
			"task_id", uuidToString(task.ID),
			"chat_session_id", uuidToString(cs.ID),
			"error", err)
		return ""
	}
	return service.RenderChatTopicContext(in)
}

// publishChatTopicRestarted tells the chat's open views that a topic started
// fresh from its note, so the topic's restarted_at shows without a refetch.
func (h *Handler) publishChatTopicRestarted(ctx context.Context, cs db.ChatSession, topicID pgtype.UUID) {
	view, err := h.chatTopics().View(ctx, topicID)
	if err != nil {
		slog.Warn("chat claim: load restarted topic failed",
			"chat_topic_id", uuidToString(topicID),
			"error", err)
		return
	}
	h.publishChatTopicEvent(cs, protocol.EventChatTopicChanged, "system", "", protocol.ChatTopicChangedPayload{
		ChatSessionID: uuidToString(cs.ID),
		Topic:         chatTopicToResponse(view),
	})
}
