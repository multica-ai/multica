package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// chatTopicCurrentRef names the calling turn's own topic in agent routes,
// where a path segment cannot be left empty.
const chatTopicCurrentRef = "current"

type ChatTopicResponse struct {
	ID                string  `json:"id"`
	ChatSessionID     string  `json:"chat_session_id"`
	Number            int32   `json:"number"`
	Ref               string  `json:"ref"`
	Title             string  `json:"title"`
	Status            string  `json:"status"`
	MergedIntoID      *string `json:"merged_into_id"`
	OpenQuestionCount int     `json:"open_question_count"`
	StatusLine        string  `json:"status_line"`
	LastActivityAt    string  `json:"last_activity_at"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
	CreatedByType     string  `json:"created_by_type"`
	CreatedByID       *string `json:"created_by_id"`
	// RestartedAt is when a turn last started the topic's agent session
	// fresh from its note because its history passed the chat's budget.
	RestartedAt *string `json:"restarted_at"`
}

type ChatTopicNoteResponse struct {
	TopicID       string                      `json:"topic_id"`
	Revision      int32                       `json:"revision"`
	Summary       string                      `json:"summary"`
	Status        string                      `json:"status"`
	Decisions     []service.ChatTopicDecision `json:"decisions"`
	OpenQuestions []service.ChatTopicQuestion `json:"open_questions"`
	Links         []service.ChatTopicLink     `json:"links"`
	UpdatedAt     *string                     `json:"updated_at"`
	UpdatedByType *string                     `json:"updated_by_type"`
	UpdatedByID   *string                     `json:"updated_by_id"`
}

// chatTopicNoteConflictResponse is a 409 on a stale note write: the current
// note, plus the error fields every error response carries.
type chatTopicNoteConflictResponse struct {
	ChatTopicNoteResponse
	Error string `json:"error"`
	Code  string `json:"code"`
}

type ChatTopicNoteRevisionResponse struct {
	Revision      int32                     `json:"revision"`
	Body          service.ChatTopicNoteBody `json:"body"`
	UpdatedByType string                    `json:"updated_by_type"`
	UpdatedByID   *string                   `json:"updated_by_id"`
	CreatedAt     string                    `json:"created_at"`
}

func chatTopicToResponse(v service.ChatTopicView) ChatTopicResponse {
	t := v.Topic
	return ChatTopicResponse{
		ID:                uuidToString(t.ID),
		ChatSessionID:     uuidToString(t.ChatSessionID),
		Number:            t.Number,
		Ref:               service.ChatTopicRef(t.Number),
		Title:             t.Title,
		Status:            t.Status,
		MergedIntoID:      uuidToPtr(t.MergedIntoID),
		OpenQuestionCount: v.OpenQuestionCount,
		StatusLine:        v.StatusLine,
		LastActivityAt:    timestampToString(t.LastActivityAt),
		CreatedAt:         timestampToString(t.CreatedAt),
		UpdatedAt:         timestampToString(t.UpdatedAt),
		CreatedByType:     t.CreatedByType,
		CreatedByID:       uuidToPtr(t.CreatedByID),
		RestartedAt:       timestampToPtr(t.RestartedAt),
	}
}

func chatTopicNoteToResponse(n service.ChatTopicNoteView) ChatTopicNoteResponse {
	resp := ChatTopicNoteResponse{
		TopicID:       uuidToString(n.TopicID),
		Revision:      n.Revision,
		Summary:       n.Body.Summary,
		Status:        n.Body.Status,
		Decisions:     n.Body.Decisions,
		OpenQuestions: n.Body.OpenQuestions,
		Links:         n.Body.Links,
		UpdatedByID:   uuidToPtr(n.UpdatedByID),
	}
	if n.Revision > 0 {
		updatedAt := timestampToString(n.UpdatedAt)
		resp.UpdatedAt = &updatedAt
		updatedBy := n.UpdatedByType
		resp.UpdatedByType = &updatedBy
	}
	return resp
}

func (h *Handler) chatTopics() *service.ChatTopicService {
	topics := &service.ChatTopicService{Tasks: h.TaskService}
	if h.LLM != nil {
		topics.LLM = h.LLM
	}
	if h.Metrics != nil {
		topics.Metrics = h.Metrics
	}
	return topics
}

func (h *Handler) chatTopicsEnabled(r *http.Request) bool {
	return featureflags.ChatTopicsEnabled(r.Context(), h.FeatureFlags)
}

// requireChatTopics answers 404 while the feature is off, as if the routes
// did not exist.
func (h *Handler) requireChatTopics(w http.ResponseWriter, r *http.Request) bool {
	if !h.chatTopicsEnabled(r) {
		writeError(w, http.StatusNotFound, "not found")
		return false
	}
	return true
}

func chatTopicError(w http.ResponseWriter, r *http.Request, err error) {
	var conflict *service.ChatTopicNoteConflictError
	switch {
	case errors.As(err, &conflict):
		writeJSON(w, http.StatusConflict, chatTopicNoteConflictResponse{
			ChatTopicNoteResponse: chatTopicNoteToResponse(conflict.Current),
			Error:                 "the note changed since it was read; apply the edit to the current note and retry",
			Code:                  "chat_topic_note_conflict",
		})
	case errors.Is(err, service.ErrChatTopicChannelSession):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrChatTopicInput):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrChatTopicNoteLimit):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, service.ErrChatTopicNotFound):
		writeError(w, http.StatusNotFound, "chat topic not found")
	case errors.Is(err, service.ErrChatMessageNotFound):
		writeError(w, http.StatusNotFound, "chat message not found")
	case errors.Is(err, service.ErrChatSessionNotFound):
		writeError(w, http.StatusNotFound, "chat session not found")
	case errors.Is(err, service.ErrChatTopicMerged):
		writeError(w, http.StatusConflict, "this topic has been merged into another topic")
	default:
		slog.Warn("chat topic request failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "chat topic request failed")
	}
}

// publishChatTopicEvent sends a topic event to the chat's creator, whoever
// caused it (the person, the chat's agent, or the router).
func (h *Handler) publishChatTopicEvent(session db.ChatSession, eventType, actorType, actorID string, payload any) {
	h.Bus.Publish(events.Event{
		Type:               eventType,
		WorkspaceID:        uuidToString(session.WorkspaceID),
		ActorType:          actorType,
		ActorID:            actorID,
		ChatSessionID:      uuidToString(session.ID),
		ChatSessionOwnerID: uuidToString(session.CreatorID),
		Payload:            payload,
	})
}

func (h *Handler) publishChatTopicChanged(r *http.Request, session db.ChatSession, actorType, actorID string, topicIDs ...pgtype.UUID) {
	for _, id := range topicIDs {
		view, err := h.chatTopics().View(r.Context(), id)
		if err != nil {
			slog.Warn("chat topic event: load topic failed", append(logger.RequestAttrs(r), "topic_id", uuidToString(id), "error", err)...)
			continue
		}
		h.publishChatTopicEvent(session, protocol.EventChatTopicChanged, actorType, actorID, protocol.ChatTopicChangedPayload{
			ChatSessionID: uuidToString(session.ID),
			Topic:         chatTopicToResponse(view),
		})
	}
}

func (h *Handler) publishChatTopicNoteChanged(session db.ChatSession, actorType, actorID string, note service.ChatTopicNoteView) {
	h.publishChatTopicEvent(session, protocol.EventChatTopicNoteChanged, actorType, actorID, protocol.ChatTopicNoteChangedPayload{
		ChatSessionID: uuidToString(session.ID),
		TopicID:       uuidToString(note.TopicID),
		Revision:      note.Revision,
	})
}

func (h *Handler) publishChatMessageTopicChanged(session db.ChatSession, actorType, actorID string, msg db.ChatMessage) {
	h.publishChatTopicEvent(session, protocol.EventChatMessageTopicChanged, actorType, actorID, protocol.ChatMessageTopicChangedPayload{
		ChatSessionID: uuidToString(session.ID),
		MessageID:     uuidToString(msg.ID),
		TopicID:       uuidToPtr(msg.TopicID),
		TopicFiledBy:  textToPtr(msg.TopicFiledBy),
	})
}

// fileChatMessage decides where a person's new message goes. With topics off
// or in a chat bound to a messaging channel nothing is filed. Filing never
// blocks a send: only a bad explicit topic is refused; anything else that
// goes wrong leaves the message in the general stream.
func (h *Handler) fileChatMessage(w http.ResponseWriter, r *http.Request, session db.ChatSession, requested, content string) (service.ChatTopicFiling, bool) {
	if !h.chatTopicsEnabled(r) {
		return service.ChatTopicFiling{}, true
	}
	topics := h.chatTopics()
	if err := topics.RequireTopicSession(r.Context(), session.ID); err != nil {
		if !errors.Is(err, service.ErrChatTopicChannelSession) {
			slog.Warn("chat topic filing skipped", append(logger.RequestAttrs(r), "error", err)...)
		}
		return service.ChatTopicFiling{}, true
	}
	filing, err := topics.File(r.Context(), session, requested, content)
	if err != nil {
		if errors.Is(err, service.ErrChatTopicInput) || errors.Is(err, service.ErrChatTopicNotFound) {
			chatTopicError(w, r, err)
			return service.ChatTopicFiling{}, false
		}
		slog.Warn("chat topic filing failed; sending to the general stream", append(logger.RequestAttrs(r), "error", err)...)
		return service.ChatTopicFiling{}, true
	}
	if filing.Created != nil {
		h.publishChatTopicChanged(r, session, "system", "", filing.Created.ID)
	}
	return filing, true
}

// ---- Person endpoints, under /api/chat/sessions/{sessionId} ----

// chatTopicSession gates a person-facing topic route: the feature, the
// session's usual access rules, and no messaging-channel binding.
func (h *Handler) chatTopicSession(w http.ResponseWriter, r *http.Request) (db.ChatSession, string, string, bool) {
	if !h.requireChatTopics(w, r) {
		return db.ChatSession{}, "", "", false
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return db.ChatSession{}, "", "", false
	}
	workspaceID := ctxWorkspaceID(r.Context())
	session, ok := h.gatePublicChatSessionForUser(w, r, userID, workspaceID, chi.URLParam(r, "sessionId"))
	if !ok {
		return db.ChatSession{}, "", "", false
	}
	if err := h.chatTopics().RequireTopicSession(r.Context(), session.ID); err != nil {
		chatTopicError(w, r, err)
		return db.ChatSession{}, "", "", false
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	return session, actorType, actorID, true
}

func (h *Handler) chatSessionTopic(w http.ResponseWriter, r *http.Request) (db.ChatSession, db.ChatTopic, string, string, bool) {
	session, actorType, actorID, ok := h.chatTopicSession(w, r)
	if !ok {
		return db.ChatSession{}, db.ChatTopic{}, "", "", false
	}
	topicID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "topicId"), "topic id")
	if !ok {
		return db.ChatSession{}, db.ChatTopic{}, "", "", false
	}
	topics := h.chatTopics()
	topic, err := topics.Get(r.Context(), session.ID, topicID)
	if err == nil {
		topic, err = topics.Live(r.Context(), topic)
	}
	if err != nil {
		chatTopicError(w, r, err)
		return db.ChatSession{}, db.ChatTopic{}, "", "", false
	}
	return session, topic, actorType, actorID, true
}

func (h *Handler) writeChatTopicList(w http.ResponseWriter, r *http.Request, sessionID pgtype.UUID) {
	statuses, err := service.ChatTopicStatusFilter(r.URL.Query().Get("status"))
	if err != nil {
		chatTopicError(w, r, err)
		return
	}
	views, err := h.chatTopics().List(r.Context(), sessionID, statuses)
	if err != nil {
		chatTopicError(w, r, err)
		return
	}
	resp := make([]ChatTopicResponse, 0, len(views))
	for _, v := range views {
		resp = append(resp, chatTopicToResponse(v))
	}
	writeJSON(w, http.StatusOK, map[string]any{"topics": resp})
}

func (h *Handler) writeChatTopic(w http.ResponseWriter, r *http.Request, status int, topicID pgtype.UUID) {
	view, err := h.chatTopics().View(r.Context(), topicID)
	if err != nil {
		chatTopicError(w, r, err)
		return
	}
	writeJSON(w, status, chatTopicToResponse(view))
}

func (h *Handler) ListChatSessionTopics(w http.ResponseWriter, r *http.Request) {
	session, _, _, ok := h.chatTopicSession(w, r)
	if !ok {
		return
	}
	h.writeChatTopicList(w, r, session.ID)
}

type CreateChatTopicRequest struct {
	Title string `json:"title"`
}

func (h *Handler) CreateChatSessionTopic(w http.ResponseWriter, r *http.Request) {
	session, actorType, actorID, ok := h.chatTopicSession(w, r)
	if !ok {
		return
	}
	var req CreateChatTopicRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	h.createChatTopic(w, r, session, req.Title, actorType, actorID)
}

func (h *Handler) createChatTopic(w http.ResponseWriter, r *http.Request, session db.ChatSession, title, actorType, actorID string) {
	created, err := h.chatTopics().Create(r.Context(), session, title, actorType, parseOptionalUUID(actorID))
	if err != nil {
		chatTopicError(w, r, err)
		return
	}
	h.publishChatTopicChanged(r, session, actorType, actorID, created.ID)
	h.writeChatTopic(w, r, http.StatusCreated, created.ID)
}

type UpdateChatTopicRequest struct {
	Title  *string `json:"title"`
	Status *string `json:"status"`
}

func (h *Handler) UpdateChatSessionTopic(w http.ResponseWriter, r *http.Request) {
	session, topic, actorType, actorID, ok := h.chatSessionTopic(w, r)
	if !ok {
		return
	}
	h.updateChatTopic(w, r, session, topic, actorType, actorID)
}

func (h *Handler) updateChatTopic(w http.ResponseWriter, r *http.Request, session db.ChatSession, topic db.ChatTopic, actorType, actorID string) {
	var req UpdateChatTopicRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	updated, err := h.chatTopics().Update(r.Context(), topic, req.Title, req.Status)
	if err != nil {
		chatTopicError(w, r, err)
		return
	}
	h.publishChatTopicChanged(r, session, actorType, actorID, updated.ID)
	h.writeChatTopic(w, r, http.StatusOK, updated.ID)
}

type MergeChatTopicRequest struct {
	IntoTopicID string `json:"into_topic_id"`
}

func (h *Handler) MergeChatSessionTopic(w http.ResponseWriter, r *http.Request) {
	session, source, actorType, actorID, ok := h.chatSessionTopic(w, r)
	if !ok {
		return
	}
	var req MergeChatTopicRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	targetID, ok := parseUUIDOrBadRequest(w, req.IntoTopicID, "into_topic_id")
	if !ok {
		return
	}
	topics := h.chatTopics()
	target, err := topics.Get(r.Context(), session.ID, targetID)
	if err == nil {
		target, err = topics.Live(r.Context(), target)
	}
	if err != nil {
		chatTopicError(w, r, err)
		return
	}
	h.mergeChatTopic(w, r, session, source, target, actorType, actorID, "")
}

func (h *Handler) mergeChatTopic(w http.ResponseWriter, r *http.Request, session db.ChatSession, source, target db.ChatTopic, actorType, actorID, taskID string) {
	result, err := h.chatTopics().Merge(r.Context(), session.ID, source.ID, target.ID, service.ChatTopicNoteActor{Type: actorType, ID: actorID, TaskID: taskID})
	if err != nil {
		chatTopicError(w, r, err)
		return
	}
	h.publishChatTopicChanged(r, session, actorType, actorID, result.Source.ID, result.Target.ID)
	if result.TargetNote != nil {
		h.publishChatTopicNoteChanged(session, actorType, actorID, *result.TargetNote)
	}
	h.writeChatTopic(w, r, http.StatusOK, result.Target.ID)
}

func (h *Handler) GetChatSessionTopicNote(w http.ResponseWriter, r *http.Request) {
	_, topic, _, _, ok := h.chatSessionTopic(w, r)
	if !ok {
		return
	}
	note, err := h.chatTopics().GetNote(r.Context(), topic.ID)
	if err != nil {
		chatTopicError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, chatTopicNoteToResponse(note))
}

type PutChatTopicNoteRequest struct {
	BaseRevision  *int32                      `json:"base_revision"`
	Summary       string                      `json:"summary"`
	Status        string                      `json:"status"`
	Decisions     []service.ChatTopicDecision `json:"decisions"`
	OpenQuestions []service.ChatTopicQuestion `json:"open_questions"`
	Links         []service.ChatTopicLink     `json:"links"`
}

func (h *Handler) PutChatSessionTopicNote(w http.ResponseWriter, r *http.Request) {
	session, topic, actorType, actorID, ok := h.chatSessionTopic(w, r)
	if !ok {
		return
	}
	h.putChatTopicNote(w, r, session, topic, service.ChatTopicNoteActor{Type: actorType, ID: actorID})
}

func (h *Handler) putChatTopicNote(w http.ResponseWriter, r *http.Request, session db.ChatSession, topic db.ChatTopic, actor service.ChatTopicNoteActor) {
	var req PutChatTopicNoteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.BaseRevision == nil {
		writeError(w, http.StatusBadRequest, "base_revision is required")
		return
	}
	note, err := h.chatTopics().WriteNote(r.Context(), topic.ID, *req.BaseRevision, service.ChatTopicNoteBody{
		Summary:       req.Summary,
		Status:        req.Status,
		Decisions:     req.Decisions,
		OpenQuestions: req.OpenQuestions,
		Links:         req.Links,
	}, actor)
	if err != nil {
		chatTopicError(w, r, err)
		return
	}
	h.publishChatTopicNoteChanged(session, actor.Type, actor.ID, note)
	writeJSON(w, http.StatusOK, chatTopicNoteToResponse(note))
}

func (h *Handler) ListChatSessionTopicNoteRevisions(w http.ResponseWriter, r *http.Request) {
	_, topic, _, _, ok := h.chatSessionTopic(w, r)
	if !ok {
		return
	}
	var limit int64
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive number")
			return
		}
		limit = parsed
	}
	rows, err := h.chatTopics().ListNoteRevisions(r.Context(), topic.ID, int32(min(limit, service.ChatTopicNoteRevisionsKept)))
	if err != nil {
		chatTopicError(w, r, err)
		return
	}
	resp := make([]ChatTopicNoteRevisionResponse, 0, len(rows))
	for _, row := range rows {
		resp = append(resp, ChatTopicNoteRevisionResponse{
			Revision:      row.Revision,
			Body:          service.DecodeChatTopicNoteBody(row.Body),
			UpdatedByType: row.UpdatedByType,
			UpdatedByID:   uuidToPtr(row.UpdatedByID),
			CreatedAt:     timestampToString(row.CreatedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"revisions": resp})
}

type MoveChatMessageTopicRequest struct {
	// TopicID is a topic id, or null (or "general") for the general stream.
	TopicID json.RawMessage `json:"topic_id"`
}

func (h *Handler) MoveChatSessionMessageTopic(w http.ResponseWriter, r *http.Request) {
	session, actorType, actorID, ok := h.chatTopicSession(w, r)
	if !ok {
		return
	}
	messageID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "messageId"), "message id")
	if !ok {
		return
	}
	var req MoveChatMessageTopicRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.TopicID == nil {
		writeError(w, http.StatusBadRequest, "topic_id is required: a topic id, or null for the general stream")
		return
	}
	var topicID pgtype.UUID
	if string(req.TopicID) != "null" {
		var raw string
		if err := json.Unmarshal(req.TopicID, &raw); err != nil {
			writeError(w, http.StatusBadRequest, "topic_id must be a topic id or null")
			return
		}
		if raw = strings.TrimSpace(raw); raw != service.ChatTopicGeneral && raw != "" {
			topicID, ok = parseUUIDOrBadRequest(w, raw, "topic_id")
			if !ok {
				return
			}
		}
	}
	h.moveChatMessageTopic(w, r, session, messageID, topicID, service.ChatTopicFiledByMove, actorType, actorID)
}

func (h *Handler) moveChatMessageTopic(w http.ResponseWriter, r *http.Request, session db.ChatSession, messageID, topicID pgtype.UUID, filedBy, actorType, actorID string) {
	moved, err := h.chatTopics().MoveMessage(r.Context(), session.ID, messageID, topicID, filedBy)
	if err != nil {
		chatTopicError(w, r, err)
		return
	}
	if moved.TaskMoved {
		slog.Info("chat message moved with its queued turn",
			"chat_session_id", uuidToString(session.ID),
			"message_id", uuidToString(messageID),
			"task_id", uuidToString(moved.Message.TaskID),
		)
	}
	h.publishChatMessageTopicChanged(session, actorType, actorID, moved.Message)
	writeJSON(w, http.StatusOK, chatMessageToResponse(moved.Message, nil))
}

// ---- Lookup for topic mentions, and the agent's GET ----

type ChatTopicLookupResponse struct {
	Topic         ChatTopicResponse `json:"topic"`
	ChatSessionID string            `json:"chat_session_id"`
	ChatTitle     string            `json:"chat_title"`
}

type ChatTopicDetailResponse struct {
	Topic ChatTopicResponse     `json:"topic"`
	Note  ChatTopicNoteResponse `json:"note"`
}

// GetChatTopic serves GET /api/chat/topics/{ref}. From a chat turn it reads a
// topic of the turn's own chat with its note; from a person it is the lookup
// behind topic mention chips, answering 404 to anyone who cannot see the chat.
func (h *Handler) GetChatTopic(w http.ResponseWriter, r *http.Request) {
	if !h.requireChatTopics(w, r) {
		return
	}
	if r.Header.Get("X-Actor-Source") == "task_token" {
		task, session, ok := h.chatTopicTurn(w, r)
		if !ok {
			return
		}
		topic, ok := h.chatTurnTopicRef(w, r, task, session, chi.URLParam(r, "ref"))
		if !ok {
			return
		}
		topics := h.chatTopics()
		view, err := topics.View(r.Context(), topic.ID)
		if err != nil {
			chatTopicError(w, r, err)
			return
		}
		note, err := topics.GetNote(r.Context(), topic.ID)
		if err != nil {
			chatTopicError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, ChatTopicDetailResponse{Topic: chatTopicToResponse(view), Note: chatTopicNoteToResponse(note)})
		return
	}

	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	topicID, err := parseChatTopicID(chi.URLParam(r, "ref"))
	if err != nil {
		writeError(w, http.StatusNotFound, "chat topic not found")
		return
	}
	view, err := h.chatTopics().View(r.Context(), topicID)
	if err != nil {
		writeError(w, http.StatusNotFound, "chat topic not found")
		return
	}
	// The session gates write their own refusals (403 for someone else's
	// chat); a mention lookup answers 404 to every caller who cannot see it.
	session, ok := h.gatePublicChatSessionForUser(discardResponseWriter{}, r, userID, ctxWorkspaceID(r.Context()), uuidToString(view.Topic.ChatSessionID))
	if !ok {
		writeError(w, http.StatusNotFound, "chat topic not found")
		return
	}
	writeJSON(w, http.StatusOK, ChatTopicLookupResponse{
		Topic:         chatTopicToResponse(view),
		ChatSessionID: uuidToString(session.ID),
		ChatTitle:     session.Title,
	})
}

func parseChatTopicID(raw string) (pgtype.UUID, error) {
	var id pgtype.UUID
	if err := id.Scan(strings.TrimSpace(raw)); err != nil {
		return pgtype.UUID{}, err
	}
	return id, nil
}

// discardResponseWriter swallows a response the caller replaces with its own.
type discardResponseWriter struct{}

func (discardResponseWriter) Header() http.Header         { return http.Header{} }
func (discardResponseWriter) Write(b []byte) (int, error) { return len(b), nil }
func (discardResponseWriter) WriteHeader(int)             {}

// ---- Agent endpoints: the calling chat turn's own conversation ----

// chatTopicTurn resolves the chat turn behind an agent's task-scoped token
// and its session. Like the chat wakeup routes, the agent never names a
// session: it works on the topics of the conversation it is running in.
func (h *Handler) chatTopicTurn(w http.ResponseWriter, r *http.Request) (db.AgentTaskQueue, db.ChatSession, bool) {
	if r.Header.Get("X-Actor-Source") != "task_token" {
		writeError(w, http.StatusForbidden, "chat topics are only managed from within a chat turn here")
		return db.AgentTaskQueue{}, db.ChatSession{}, false
	}
	taskID, ok := parseUUIDOrBadRequest(w, r.Header.Get("X-Task-ID"), "task id")
	if !ok {
		return db.AgentTaskQueue{}, db.ChatSession{}, false
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskID)
	if err != nil {
		writeError(w, http.StatusNotFound, "task not found")
		return db.AgentTaskQueue{}, db.ChatSession{}, false
	}
	if !task.ChatSessionID.Valid {
		writeError(w, http.StatusBadRequest, "this task is not a chat turn; topics belong to chats")
		return db.AgentTaskQueue{}, db.ChatSession{}, false
	}
	session, err := h.Queries.GetChatSession(r.Context(), task.ChatSessionID)
	if err != nil {
		writeError(w, http.StatusNotFound, "chat session not found")
		return db.AgentTaskQueue{}, db.ChatSession{}, false
	}
	if ws := ctxWorkspaceID(r.Context()); ws != "" && uuidToString(session.WorkspaceID) != ws {
		writeError(w, http.StatusForbidden, "chat session does not belong to this workspace")
		return db.AgentTaskQueue{}, db.ChatSession{}, false
	}
	if err := h.chatTopics().RequireTopicSession(r.Context(), session.ID); err != nil {
		chatTopicError(w, r, err)
		return db.AgentTaskQueue{}, db.ChatSession{}, false
	}
	return task, session, true
}

// chatTurnTopicRef resolves a topic reference from an agent: T7, 7 or a topic
// id in the turn's chat, or "current" (or nothing) for the turn's own topic.
func (h *Handler) chatTurnTopicRef(w http.ResponseWriter, r *http.Request, task db.AgentTaskQueue, session db.ChatSession, ref string) (db.ChatTopic, bool) {
	topics := h.chatTopics()
	ref = strings.TrimSpace(ref)
	var (
		topic db.ChatTopic
		err   error
	)
	if ref == "" || strings.EqualFold(ref, chatTopicCurrentRef) {
		if !task.ChatTopicID.Valid {
			writeError(w, http.StatusBadRequest, "this turn is in the chat's general stream, not in a topic; name a topic (T<number>)")
			return db.ChatTopic{}, false
		}
		topic, err = topics.Get(r.Context(), session.ID, task.ChatTopicID)
		if err == nil {
			topic, err = topics.Live(r.Context(), topic)
		}
	} else {
		topic, err = topics.Resolve(r.Context(), session.ID, ref)
	}
	if err != nil {
		chatTopicError(w, r, err)
		return db.ChatTopic{}, false
	}
	return topic, true
}

func chatTurnActor(task db.AgentTaskQueue) service.ChatTopicNoteActor {
	return service.ChatTopicNoteActor{Type: "agent", ID: uuidToString(task.AgentID), TaskID: uuidToString(task.ID)}
}

func (h *Handler) agentChatTopic(w http.ResponseWriter, r *http.Request) (db.AgentTaskQueue, db.ChatSession, db.ChatTopic, bool) {
	if !h.requireChatTopics(w, r) {
		return db.AgentTaskQueue{}, db.ChatSession{}, db.ChatTopic{}, false
	}
	task, session, ok := h.chatTopicTurn(w, r)
	if !ok {
		return db.AgentTaskQueue{}, db.ChatSession{}, db.ChatTopic{}, false
	}
	topic, ok := h.chatTurnTopicRef(w, r, task, session, chi.URLParam(r, "ref"))
	if !ok {
		return db.AgentTaskQueue{}, db.ChatSession{}, db.ChatTopic{}, false
	}
	return task, session, topic, true
}

func (h *Handler) ListChatTurnTopics(w http.ResponseWriter, r *http.Request) {
	if !h.requireChatTopics(w, r) {
		return
	}
	_, session, ok := h.chatTopicTurn(w, r)
	if !ok {
		return
	}
	h.writeChatTopicList(w, r, session.ID)
}

func (h *Handler) CreateChatTurnTopic(w http.ResponseWriter, r *http.Request) {
	if !h.requireChatTopics(w, r) {
		return
	}
	task, session, ok := h.chatTopicTurn(w, r)
	if !ok {
		return
	}
	var req CreateChatTopicRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	h.createChatTopic(w, r, session, req.Title, "agent", uuidToString(task.AgentID))
}

func (h *Handler) UpdateChatTurnTopic(w http.ResponseWriter, r *http.Request) {
	task, session, topic, ok := h.agentChatTopic(w, r)
	if !ok {
		return
	}
	h.updateChatTopic(w, r, session, topic, "agent", uuidToString(task.AgentID))
}

type MergeChatTurnTopicRequest struct {
	Into string `json:"into"`
}

func (h *Handler) MergeChatTurnTopic(w http.ResponseWriter, r *http.Request) {
	task, session, source, ok := h.agentChatTopic(w, r)
	if !ok {
		return
	}
	var req MergeChatTurnTopicRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.Into) == "" {
		writeError(w, http.StatusBadRequest, "into is required: the topic to merge into (T<number>)")
		return
	}
	target, ok := h.chatTurnTopicRef(w, r, task, session, req.Into)
	if !ok {
		return
	}
	actor := chatTurnActor(task)
	h.mergeChatTopic(w, r, session, source, target, actor.Type, actor.ID, actor.TaskID)
}

func (h *Handler) PutChatTurnTopicNote(w http.ResponseWriter, r *http.Request) {
	task, session, topic, ok := h.agentChatTopic(w, r)
	if !ok {
		return
	}
	h.putChatTopicNote(w, r, session, topic, chatTurnActor(task))
}

type MoveChatTurnMessageTopicRequest struct {
	// Topic is a topic reference (T7, 7, a topic id) or "general".
	Topic string `json:"topic"`
}

func (h *Handler) MoveChatTurnMessageTopic(w http.ResponseWriter, r *http.Request) {
	if !h.requireChatTopics(w, r) {
		return
	}
	task, session, ok := h.chatTopicTurn(w, r)
	if !ok {
		return
	}
	messageID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "messageId"), "message id")
	if !ok {
		return
	}
	var req MoveChatTurnMessageTopicRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ref := strings.TrimSpace(req.Topic)
	if ref == "" {
		writeError(w, http.StatusBadRequest, `topic is required: a topic (T<number>) or "general"`)
		return
	}
	var topicID pgtype.UUID
	if !strings.EqualFold(ref, service.ChatTopicGeneral) {
		topic, ok := h.chatTurnTopicRef(w, r, task, session, ref)
		if !ok {
			return
		}
		topicID = topic.ID
	}
	h.moveChatMessageTopic(w, r, session, messageID, topicID, service.ChatTopicFiledByAgent, "agent", uuidToString(task.AgentID))
}

func parseOptionalUUID(raw string) pgtype.UUID {
	id, err := parseChatTopicID(raw)
	if err != nil {
		return pgtype.UUID{}
	}
	return id
}
