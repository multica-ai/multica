package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Telepathy (see migration 904).
//
// A running agent messages the person its run works for without ending its
// turn. The message is carried by an ordinary record of the run's surface: an
// agent comment on the issue, or an assistant chat message with message_kind
// "telepathy". It returns at once, so the agent keeps working.
//
// The person answers with an ordinary reply that names the message
// (telepathy_reply on POST /comments or POST /chat/.../messages). Where the
// reply goes is decided by the server when it arrives:
//
//   - the run is live and a --wait caller holds GET /telepathy/{id}/reply:
//     the reply is handed to that caller and is not also injected;
//   - the run is live: the reply steers into that turn through the task
//     supplement path, read at the agent's next step;
//   - the run has ended: today's routing, so the reply starts a follow-up.
//
// A sensitive reply is stored as a placeholder; its value is kept on the
// telepathy row only until the run reads it.

const (
	// telepathyMaxWait bounds one held wait request. The CLI holds again
	// until its own timeout; proxies in front of the API commonly close idle
	// requests after a minute.
	telepathyMaxWait = 50 * time.Second

	telepathyDeliveryWait     = "wait"
	telepathyDeliveryRun      = "run"
	telepathyDeliveryFollowUp = "follow_up"

	telepathySourceTool   = "tool"
	telepathySourceMarker = "marker"

	// An ask wants something from the person; a share tells them something
	// now, and a reply is optional.
	telepathyKindAsk   = "ask"
	telepathyKindShare = "share"
)

var errTelepathyNotLive = errors.New("run is not running")

// TelepathyReplyInfo describes the accepted reply on a Telepathy message.
type TelepathyReplyInfo struct {
	AuthorID      string  `json:"author_id"`
	CommentID     *string `json:"comment_id,omitempty"`
	ChatMessageID *string `json:"chat_message_id,omitempty"`
	Sensitive     bool    `json:"sensitive"`
	Delivery      string  `json:"delivery"`
	RepliedAt     string  `json:"replied_at"`
}

// TelepathyResponse is the Telepathy card on its carrier comment or chat
// message, and the agent-side send response.
type TelepathyResponse struct {
	ID             string              `json:"id"`
	TaskID         string              `json:"task_id"`
	AgentID        string              `json:"agent_id"`
	Source         string              `json:"source"`
	Kind           string              `json:"kind"`
	SensitiveReply bool                `json:"sensitive_reply"`
	RunLive        bool                `json:"run_live"`
	Waiting        bool                `json:"waiting"`
	Status         string              `json:"status"`
	Reply          *TelepathyReplyInfo `json:"reply,omitempty"`
	IssueID        *string             `json:"issue_id,omitempty"`
	CommentID      *string             `json:"comment_id,omitempty"`
	ChatSessionID  *string             `json:"chat_session_id,omitempty"`
	ChatMessageID  *string             `json:"chat_message_id,omitempty"`
	CreatedAt      string              `json:"created_at"`
}

// TelepathyReplyRef marks a person's comment or chat message as the reply to
// a Telepathy message.
type TelepathyReplyRef struct {
	TelepathyID string `json:"telepathy_id"`
	Sensitive   bool   `json:"sensitive"`
	Delivery    string `json:"delivery"`
}

// TelepathyReplyRequest is the telepathy_reply field of a comment or chat
// message create request.
type TelepathyReplyRequest struct {
	TelepathyID string `json:"telepathy_id"`
	Sensitive   bool   `json:"sensitive"`
}

func telepathyToResponse(m db.TelepathyMessage, taskStatus string, now time.Time) TelepathyResponse {
	resp := TelepathyResponse{
		ID:             uuidToString(m.ID),
		TaskID:         uuidToString(m.TaskID),
		AgentID:        uuidToString(m.AgentID),
		Source:         m.Source,
		Kind:           m.Kind,
		SensitiveReply: m.SensitiveReply,
		RunLive:        taskStatus == "running",
		Status:         "open",
		IssueID:        uuidToPtr(m.IssueID),
		CommentID:      uuidToPtr(m.CommentID),
		ChatSessionID:  uuidToPtr(m.ChatSessionID),
		ChatMessageID:  uuidToPtr(m.ChatMessageID),
		CreatedAt:      timestampToString(m.CreatedAt),
	}
	resp.Waiting = resp.RunLive && !m.RepliedAt.Valid && m.WaitUntil.Valid && m.WaitUntil.Time.After(now)
	if m.RepliedAt.Valid {
		resp.Status = "answered"
		resp.Reply = &TelepathyReplyInfo{
			AuthorID:      uuidToString(m.ReplyAuthorID),
			CommentID:     uuidToPtr(m.ReplyCommentID),
			ChatMessageID: uuidToPtr(m.ReplyChatMessageID),
			Sensitive:     m.ReplySensitive,
			Delivery:      m.ReplyDelivery.String,
			RepliedAt:     timestampToString(m.RepliedAt),
		}
	}
	return resp
}

func telepathyReplyRef(m db.TelepathyMessage) TelepathyReplyRef {
	return TelepathyReplyRef{TelepathyID: uuidToString(m.ID), Sensitive: m.ReplySensitive, Delivery: m.ReplyDelivery.String}
}

// telepathyLookup is what a list hydrates: cards keyed by carrier id and
// reply markers keyed by reply id.
type telepathyLookup struct {
	cards   map[string]TelepathyResponse
	replies map[string]TelepathyReplyRef
}

func (l telepathyLookup) applyComment(resp *CommentResponse) {
	if card, ok := l.cards[resp.ID]; ok {
		c := card
		resp.Telepathy = &c
	}
	if ref, ok := l.replies[resp.ID]; ok {
		rr := ref
		resp.TelepathyReply = &rr
	}
}

func (l telepathyLookup) applyTimeline(entry *TimelineEntry) {
	if card, ok := l.cards[entry.ID]; ok {
		c := card
		entry.Telepathy = &c
	}
	if ref, ok := l.replies[entry.ID]; ok {
		rr := ref
		entry.TelepathyReply = &rr
	}
}

func (l telepathyLookup) applyChat(resp *ChatMessageResponse) {
	if card, ok := l.cards[resp.ID]; ok {
		c := card
		resp.Telepathy = &c
	}
	if ref, ok := l.replies[resp.ID]; ok {
		rr := ref
		resp.TelepathyReply = &rr
	}
}

// listCommentTelepathy reads the Telepathy cards and reply markers for a page
// of comments. The data is optional: a failed read leaves the comments plain.
func (h *Handler) listCommentTelepathy(ctx context.Context, workspaceID pgtype.UUID, ids []pgtype.UUID) telepathyLookup {
	out := telepathyLookup{cards: map[string]TelepathyResponse{}, replies: map[string]TelepathyReplyRef{}}
	if len(ids) == 0 || h.Queries == nil {
		return out
	}
	rows, err := h.Queries.ListTelepathyForComments(ctx, db.ListTelepathyForCommentsParams{WorkspaceID: workspaceID, CommentIds: ids})
	if err != nil {
		return out
	}
	now := time.Now()
	for _, row := range rows {
		m := telepathyFromCommentRow(row)
		if m.CommentID.Valid {
			out.cards[uuidToString(m.CommentID)] = telepathyToResponse(m, row.TaskStatus.String, now)
		}
		if m.ReplyCommentID.Valid {
			out.replies[uuidToString(m.ReplyCommentID)] = telepathyReplyRef(m)
		}
	}
	return out
}

func (h *Handler) listChatTelepathy(ctx context.Context, workspaceID pgtype.UUID, ids []pgtype.UUID) telepathyLookup {
	out := telepathyLookup{cards: map[string]TelepathyResponse{}, replies: map[string]TelepathyReplyRef{}}
	if len(ids) == 0 || h.Queries == nil {
		return out
	}
	rows, err := h.Queries.ListTelepathyForChatMessages(ctx, db.ListTelepathyForChatMessagesParams{WorkspaceID: workspaceID, MessageIds: ids})
	if err != nil {
		return out
	}
	now := time.Now()
	for _, row := range rows {
		m := telepathyFromChatRow(row)
		if m.ChatMessageID.Valid {
			out.cards[uuidToString(m.ChatMessageID)] = telepathyToResponse(m, row.TaskStatus.String, now)
		}
		if m.ReplyChatMessageID.Valid {
			out.replies[uuidToString(m.ReplyChatMessageID)] = telepathyReplyRef(m)
		}
	}
	return out
}

func telepathyFromCommentRow(r db.ListTelepathyForCommentsRow) db.TelepathyMessage {
	return db.TelepathyMessage{
		ID: r.ID, WorkspaceID: r.WorkspaceID, TaskID: r.TaskID, AgentID: r.AgentID, IssueID: r.IssueID,
		CommentID: r.CommentID, ChatSessionID: r.ChatSessionID, ChatMessageID: r.ChatMessageID,
		RecipientID: r.RecipientID, Source: r.Source, Kind: r.Kind, SensitiveReply: r.SensitiveReply, WaitUntil: r.WaitUntil,
		ReplyAuthorID: r.ReplyAuthorID, ReplyCommentID: r.ReplyCommentID, ReplyChatMessageID: r.ReplyChatMessageID,
		ReplySensitive: r.ReplySensitive, ReplyDelivery: r.ReplyDelivery, RepliedAt: r.RepliedAt, CreatedAt: r.CreatedAt,
	}
}

func telepathyFromChatRow(r db.ListTelepathyForChatMessagesRow) db.TelepathyMessage {
	return db.TelepathyMessage{
		ID: r.ID, WorkspaceID: r.WorkspaceID, TaskID: r.TaskID, AgentID: r.AgentID, IssueID: r.IssueID,
		CommentID: r.CommentID, ChatSessionID: r.ChatSessionID, ChatMessageID: r.ChatMessageID,
		RecipientID: r.RecipientID, Source: r.Source, Kind: r.Kind, SensitiveReply: r.SensitiveReply, WaitUntil: r.WaitUntil,
		ReplyAuthorID: r.ReplyAuthorID, ReplyCommentID: r.ReplyCommentID, ReplyChatMessageID: r.ReplyChatMessageID,
		ReplySensitive: r.ReplySensitive, ReplyDelivery: r.ReplyDelivery, RepliedAt: r.RepliedAt, CreatedAt: r.CreatedAt,
	}
}

// ---------------------------------------------------------------------------
// Agent side: send
// ---------------------------------------------------------------------------

// SendTelepathyRequest is the body of POST /api/telepathy and of the daemon's
// POST /api/daemon/tasks/{taskId}/telepathy.
type SendTelepathyRequest struct {
	Content string `json:"content"`
	// SensitiveReply asks for an answer that should not stay in the visible
	// history (a sign-in code). The card preselects "sensitive".
	SensitiveReply bool `json:"sensitive_reply"`
	// Kind is "ask" (the default) or "share": an ask wants something from
	// the person, a share tells them something now and a reply is optional.
	Kind string `json:"kind,omitempty"`
	// Source is set by the daemon only: "tool" for its MCP tool, "marker"
	// (the default) for a marker line it read in the run's output.
	Source string `json:"source,omitempty"`
}

// SendTelepathy posts a Telepathy message from the calling agent's own live
// run. Only a task token can call it; the run is the one the token belongs to.
func (h *Handler) SendTelepathy(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Actor-Source") != "task_token" {
		writeError(w, http.StatusForbidden, "only an agent run can send a Telepathy message")
		return
	}
	task, ok := h.taskFromRequestHeader(r)
	if !ok || uuidToString(task.AgentID) != r.Header.Get("X-Agent-ID") {
		writeError(w, http.StatusForbidden, "only an agent run can send a Telepathy message")
		return
	}
	var req SendTelepathyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	h.writeSendTelepathy(w, r, task, req, telepathySourceTool)
}

// DaemonSendTelepathy is the daemon's form: it read a Telepathy marker line in
// the run's own output and sends it on the run's behalf.
func (h *Handler) DaemonSendTelepathy(w http.ResponseWriter, r *http.Request) {
	task, ok := h.requireDaemonTaskAccess(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	var req SendTelepathyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	source := telepathySourceMarker
	if req.Source == telepathySourceTool {
		source = telepathySourceTool
	}
	h.writeSendTelepathy(w, r, task, req, source)
}

// DaemonWaitTelepathyReply is the daemon's wait, for its MCP tool: the same
// held request as WaitTelepathyReply, for a message the task itself sent.
func (h *Handler) DaemonWaitTelepathyReply(w http.ResponseWriter, r *http.Request) {
	task, ok := h.requireDaemonTaskAccess(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "telepathy id")
	if !ok {
		return
	}
	msg, err := h.Queries.GetTelepathyMessage(r.Context(), id)
	if err != nil || msg.TaskID != task.ID {
		writeError(w, http.StatusNotFound, "Telepathy message not found")
		return
	}
	wait, ok := telepathyWaitParam(w, r)
	if !ok {
		return
	}
	h.writeHeldTelepathyReply(w, r, msg, task, wait)
}

func telepathyWaitParam(w http.ResponseWriter, r *http.Request) (time.Duration, bool) {
	wait := telepathyMaxWait
	if raw := r.URL.Query().Get("wait"); raw != "" {
		secs, err := strconv.Atoi(raw)
		if err != nil || secs < 0 {
			writeError(w, http.StatusBadRequest, "wait must be a number of seconds")
			return 0, false
		}
		wait = min(time.Duration(secs)*time.Second, telepathyMaxWait)
	}
	return wait, true
}

func (h *Handler) writeSendTelepathy(w http.ResponseWriter, r *http.Request, task db.AgentTaskQueue, req SendTelepathyRequest, source string) {
	content := strings.TrimSpace(sanitizeNullBytes(req.Content))
	if content == "" {
		writeError(w, http.StatusBadRequest, "content is required")
		return
	}
	if writeIfFieldTooLong(w, fieldlimit.CheckCommentContent(content, "")) {
		return
	}
	kind := req.Kind
	switch kind {
	case "", telepathyKindAsk:
		kind = telepathyKindAsk
	case telepathyKindShare:
		if req.SensitiveReply {
			writeError(w, http.StatusBadRequest, "a share asks for nothing, so it cannot ask for a sensitive reply")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, `kind must be "ask" or "share"`)
		return
	}
	if task.Status != "running" {
		writeError(w, http.StatusConflict, "the run is not running; post an ordinary comment or message instead")
		return
	}
	resp, status, err := h.sendTelepathy(r.Context(), task, content, kind, req.SensitiveReply, source)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

// sendTelepathy creates the carrier and the telepathy row. The status is the
// HTTP status to answer with when err is set.
func (h *Handler) sendTelepathy(ctx context.Context, task db.AgentTaskQueue, content, kind string, sensitive bool, source string) (TelepathyResponse, int, error) {
	switch {
	case task.IssueID.Valid:
		return h.sendIssueTelepathy(ctx, task, content, kind, sensitive, source)
	case task.ChatSessionID.Valid:
		return h.sendChatTelepathy(ctx, task, content, kind, sensitive, source)
	default:
		return TelepathyResponse{}, http.StatusConflict, errors.New("Telepathy needs an issue or chat run")
	}
}

func (h *Handler) sendIssueTelepathy(ctx context.Context, task db.AgentTaskQueue, content, kind string, sensitive bool, source string) (TelepathyResponse, int, error) {
	issue, err := h.Queries.GetIssue(ctx, task.IssueID)
	if err != nil {
		return TelepathyResponse{}, http.StatusNotFound, errors.New("issue not found")
	}
	// A comment-triggered run talks in the thread that started it, like its
	// own replies; any other run posts at the top level.
	var parentID pgtype.UUID
	if task.TriggerCommentID.Valid {
		parentID = task.TriggerCommentID
	}
	recipient := h.telepathyIssueRecipient(ctx, issue, task)

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return TelepathyResponse{}, http.StatusInternalServerError, errors.New("failed to send")
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	created, err := qtx.CreateComment(ctx, db.CreateCommentParams{
		ID:           dbid.NewV7(),
		IssueID:      issue.ID,
		WorkspaceID:  issue.WorkspaceID,
		AuthorType:   "agent",
		AuthorID:     task.AgentID,
		Content:      content,
		Type:         "comment",
		ParentID:     parentID,
		SourceTaskID: task.ID,
	})
	if err != nil {
		return TelepathyResponse{}, http.StatusInternalServerError, errors.New("failed to send")
	}
	comment := created.Comment()
	msg, err := qtx.CreateTelepathyMessage(ctx, db.CreateTelepathyMessageParams{
		ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, TaskID: task.ID, AgentID: task.AgentID,
		IssueID: issue.ID, CommentID: comment.ID, RecipientID: recipient, Source: source, Kind: kind, SensitiveReply: sensitive,
	})
	if err != nil {
		return TelepathyResponse{}, http.StatusInternalServerError, errors.New("failed to send")
	}
	if err := tx.Commit(ctx); err != nil {
		return TelepathyResponse{}, http.StatusInternalServerError, errors.New("failed to send")
	}

	card := telepathyToResponse(msg, "running", time.Now())
	resp := commentToResponse(comment, nil, nil)
	resp.Telepathy = &card
	payload := map[string]any{
		"comment":             resp,
		"issue_title":         issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType),
		"issue_assignee_id":   uuidToPtr(issue.AssigneeID),
		"issue_status":        issue.Status,
		"issue_revision":      created.IssueRevision,
	}
	service.AddCommentIssueTouch(payload, created.IssueUpdatedAt, created.IssueLastActivityAt)
	h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), "agent", uuidToString(task.AgentID), payload)
	slog.Info("telepathy sent", "telepathy_id", card.ID, "task_id", uuidToString(task.ID), "carrier", "comment", "source", source)
	return card, 0, nil
}

// telepathyIssueRecipient is the member the run works for: the author of the
// comment that started it, then its originator, then the issue's member
// assignee, then its member creator (the order agent questions use).
func (h *Handler) telepathyIssueRecipient(ctx context.Context, issue db.Issue, task db.AgentTaskQueue) pgtype.UUID {
	if task.TriggerCommentID.Valid {
		if c, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{ID: task.TriggerCommentID, WorkspaceID: issue.WorkspaceID}); err == nil && c.AuthorType == "member" && !c.DeletedAt.Valid {
			return c.AuthorID
		}
	}
	if task.OriginatorUserID.Valid {
		return task.OriginatorUserID
	}
	if issue.AssigneeType.String == "member" && issue.AssigneeID.Valid {
		return issue.AssigneeID
	}
	if issue.CreatorType == "member" && issue.CreatorID.Valid {
		return issue.CreatorID
	}
	return pgtype.UUID{}
}

func (h *Handler) sendChatTelepathy(ctx context.Context, task db.AgentTaskQueue, content, kind string, sensitive bool, source string) (TelepathyResponse, int, error) {
	session, err := h.Queries.GetChatSession(ctx, task.ChatSessionID)
	if err != nil {
		return TelepathyResponse{}, http.StatusNotFound, errors.New("chat not found")
	}
	// A chat bound to an outside channel (Slack, Lark …) cannot take a reply
	// into a running turn, so Telepathy is not offered there.
	if _, err := h.Queries.GetChannelChatSessionBindingBySessionAny(ctx, session.ID); err == nil {
		return TelepathyResponse{}, http.StatusConflict, errors.New("Telepathy is not available in a chat connected to an outside channel")
	}

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return TelepathyResponse{}, http.StatusInternalServerError, errors.New("failed to send")
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	// task_id stays NULL: the message is not the turn's reply, so it must
	// never count as the turn's outcome.
	chatMsg, err := qtx.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ID:            dbid.NewV7(),
		ChatSessionID: session.ID,
		Role:          "assistant",
		Content:       content,
		MessageKind:   pgtype.Text{String: protocol.ChatMessageKindTelepathy, Valid: true},
	})
	if err != nil {
		return TelepathyResponse{}, http.StatusInternalServerError, errors.New("failed to send")
	}
	msg, err := qtx.CreateTelepathyMessage(ctx, db.CreateTelepathyMessageParams{
		ID: dbid.NewV7(), WorkspaceID: session.WorkspaceID, TaskID: task.ID, AgentID: task.AgentID,
		ChatSessionID: session.ID, ChatMessageID: chatMsg.ID, RecipientID: session.CreatorID,
		Source: source, Kind: kind, SensitiveReply: sensitive,
	})
	if err != nil {
		return TelepathyResponse{}, http.StatusInternalServerError, errors.New("failed to send")
	}
	if err := tx.Commit(ctx); err != nil {
		return TelepathyResponse{}, http.StatusInternalServerError, errors.New("failed to send")
	}

	card := telepathyToResponse(msg, "running", time.Now())
	workspaceID := uuidToString(session.WorkspaceID)
	sessionID := uuidToString(session.ID)
	h.Bus.Publish(events.Event{
		Type:               protocol.EventChatMessage,
		WorkspaceID:        workspaceID,
		ActorType:          "agent",
		ActorID:            uuidToString(task.AgentID),
		ChatSessionID:      sessionID,
		ChatSessionOwnerID: uuidToString(session.CreatorID),
		Payload: protocol.ChatMessagePayload{
			ChatSessionID: sessionID,
			MessageID:     uuidToString(chatMsg.ID),
			Role:          "assistant",
			Content:       content,
			CreatedAt:     timestampToString(chatMsg.CreatedAt),
			MessageKind:   protocol.ChatMessageKindTelepathy,
			Notification:  telepathyChatNotification(session, workspaceID),
		},
	})
	slog.Info("telepathy sent", "telepathy_id", card.ID, "task_id", uuidToString(task.ID), "carrier", "chat", "source", source)
	return card, 0, nil
}

// ---------------------------------------------------------------------------
// Agent side: wait and read
// ---------------------------------------------------------------------------

// TelepathyWaitResponse is what a waiting caller gets back.
type TelepathyWaitResponse struct {
	ID     string                  `json:"id"`
	Status string                  `json:"status"` // open | answered
	Reply  *TelepathyWaitReplyBody `json:"reply,omitempty"`
	// RunLive is false once the sending run has ended: waiting again is
	// pointless, and a later reply starts the agent's next run.
	RunLive bool `json:"run_live"`
}

// TelepathyWaitReplyBody is the reply handed to a waiting caller. A
// sensitive value appears here once.
type TelepathyWaitReplyBody struct {
	Content    string `json:"content"`
	AuthorName string `json:"author_name"`
	Sensitive  bool   `json:"sensitive"`
	Delivery   string `json:"delivery"`
}

// loadOwnTelepathy loads a Telepathy message the calling agent sent. Another
// agent, or a member, gets 404.
func (h *Handler) loadOwnTelepathy(w http.ResponseWriter, r *http.Request) (db.TelepathyMessage, db.AgentTaskQueue, bool) {
	if r.Header.Get("X-Actor-Source") != "task_token" {
		writeError(w, http.StatusNotFound, "Telepathy message not found")
		return db.TelepathyMessage{}, db.AgentTaskQueue{}, false
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "telepathy id")
	if !ok {
		return db.TelepathyMessage{}, db.AgentTaskQueue{}, false
	}
	wsID, ok := parseUUIDOrBadRequest(w, h.resolveWorkspaceID(r), "workspace id")
	if !ok {
		return db.TelepathyMessage{}, db.AgentTaskQueue{}, false
	}
	msg, err := h.Queries.GetTelepathyMessageInWorkspace(r.Context(), db.GetTelepathyMessageInWorkspaceParams{ID: id, WorkspaceID: wsID})
	if err != nil || uuidToString(msg.AgentID) != r.Header.Get("X-Agent-ID") {
		writeError(w, http.StatusNotFound, "Telepathy message not found")
		return db.TelepathyMessage{}, db.AgentTaskQueue{}, false
	}
	task, err := h.Queries.GetAgentTask(r.Context(), msg.TaskID)
	if err != nil {
		writeError(w, http.StatusNotFound, "Telepathy message not found")
		return db.TelepathyMessage{}, db.AgentTaskQueue{}, false
	}
	return msg, task, true
}

// WaitTelepathyReply holds the request until the person replies or the wait
// ends (at most telepathyMaxWait). It is event driven: a reply signals the
// waiter (in process, and across replicas through Redis when configured), and
// the row is re-read after subscribing, so a reply that lands in between is
// never missed. Only the run that sent the message can wait on it.
func (h *Handler) WaitTelepathyReply(w http.ResponseWriter, r *http.Request) {
	msg, task, ok := h.loadOwnTelepathy(w, r)
	if !ok {
		return
	}
	if caller, ok := h.taskFromRequestHeader(r); !ok || caller.ID != msg.TaskID {
		writeError(w, http.StatusForbidden, "only the run that sent this message can wait for its reply")
		return
	}
	wait, ok := telepathyWaitParam(w, r)
	if !ok {
		return
	}
	h.writeHeldTelepathyReply(w, r, msg, task, wait)
}

func (h *Handler) writeHeldTelepathyReply(w http.ResponseWriter, r *http.Request, msg db.TelepathyMessage, task db.AgentTaskQueue, wait time.Duration) {
	ctx := r.Context()
	id := uuidToString(msg.ID)

	signal, unsubscribe := h.telepathySignals().Subscribe(id)
	defer unsubscribe()

	if !msg.RepliedAt.Valid && task.Status == "running" && wait > 0 {
		deadline := time.Now().Add(wait)
		_ = h.Queries.SetTelepathyWait(ctx, db.SetTelepathyWaitParams{
			ID: msg.ID, WorkspaceID: msg.WorkspaceID, WaitUntil: pgtype.Timestamptz{Time: deadline, Valid: true},
		})
		// Open issue pages show "waiting" while the agent waits, and drop it
		// when the wait ends.
		if msg.CommentID.Valid && !msg.WaitUntil.Valid {
			h.publishTelepathyCarrierComment(r, msg)
		}
		defer func() {
			// Leave the mark only while another wait may still hold it.
			clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			if cur, err := h.Queries.GetTelepathyMessageInWorkspace(clearCtx, db.GetTelepathyMessageInWorkspaceParams{ID: msg.ID, WorkspaceID: msg.WorkspaceID}); err == nil &&
				cur.WaitUntil.Valid && !cur.WaitUntil.Time.After(deadline) {
				_ = h.Queries.SetTelepathyWait(clearCtx, db.SetTelepathyWaitParams{ID: msg.ID, WorkspaceID: msg.WorkspaceID})
				if cur.CommentID.Valid && !cur.RepliedAt.Valid {
					h.publishTelepathyCarrierComment(r, cur)
				}
			}
		}()
		timer := time.NewTimer(wait)
		defer timer.Stop()
		for {
			cur, err := h.Queries.GetTelepathyMessageInWorkspace(ctx, db.GetTelepathyMessageInWorkspaceParams{ID: msg.ID, WorkspaceID: msg.WorkspaceID})
			if err == nil && cur.RepliedAt.Valid {
				msg = cur
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			case <-signal:
				continue
			}
			break
		}
	}
	if !msg.RepliedAt.Valid {
		if cur, err := h.Queries.GetTelepathyMessageInWorkspace(ctx, db.GetTelepathyMessageInWorkspaceParams{ID: msg.ID, WorkspaceID: msg.WorkspaceID}); err == nil {
			msg = cur
		}
	}
	resp := h.telepathyWaitResponse(ctx, msg)
	if cur, err := h.Queries.GetAgentTask(ctx, task.ID); err == nil {
		task = cur
	}
	resp.RunLive = task.Status == "running"
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) telepathyWaitResponse(ctx context.Context, msg db.TelepathyMessage) TelepathyWaitResponse {
	resp := TelepathyWaitResponse{ID: uuidToString(msg.ID), Status: "open"}
	if !msg.RepliedAt.Valid {
		return resp
	}
	resp.Status = "answered"
	body := &TelepathyWaitReplyBody{Sensitive: msg.ReplySensitive, Delivery: msg.ReplyDelivery.String}
	if u, err := h.Queries.GetUser(ctx, msg.ReplyAuthorID); err == nil {
		body.AuthorName = strings.TrimSpace(u.Name)
	}
	switch {
	case msg.ReplySensitive:
		value, err := h.Queries.TakeTelepathyReplyValue(ctx, db.TakeTelepathyReplyValueParams{ID: msg.ID, WorkspaceID: msg.WorkspaceID})
		if err == nil && value != "" {
			body.Content = value
		} else {
			body.Content = ""
		}
	case msg.ReplyCommentID.Valid:
		if c, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{ID: msg.ReplyCommentID, WorkspaceID: msg.WorkspaceID}); err == nil {
			body.Content = c.Content
		}
	case msg.ReplyChatMessageID.Valid:
		if m, err := h.Queries.GetChatMessage(ctx, msg.ReplyChatMessageID); err == nil {
			body.Content = m.Content
		}
	}
	resp.Reply = body
	return resp
}

// ReadTelepathyReply hands a sensitive reply's value to the agent once. The
// run that sent the message, or a later run of the same agent (a reply after
// the run ended starts one), may read it.
func (h *Handler) ReadTelepathyReply(w http.ResponseWriter, r *http.Request) {
	msg, _, ok := h.loadOwnTelepathy(w, r)
	if !ok {
		return
	}
	if !msg.RepliedAt.Valid {
		writeError(w, http.StatusConflict, "no reply yet")
		return
	}
	if !msg.ReplySensitive {
		writeJSON(w, http.StatusOK, h.telepathyWaitResponse(r.Context(), msg))
		return
	}
	value, err := h.Queries.TakeTelepathyReplyValue(r.Context(), db.TakeTelepathyReplyValueParams{ID: msg.ID, WorkspaceID: msg.WorkspaceID})
	if err != nil || value == "" {
		writeError(w, http.StatusGone, "the sensitive reply was already read")
		return
	}
	resp := h.telepathyWaitResponse(r.Context(), db.TelepathyMessage{
		ID: msg.ID, WorkspaceID: msg.WorkspaceID, RepliedAt: msg.RepliedAt, ReplyAuthorID: msg.ReplyAuthorID,
		ReplyDelivery: msg.ReplyDelivery,
	})
	resp.Reply.Sensitive = true
	resp.Reply.Content = value
	writeJSON(w, http.StatusOK, resp)
}

// ---------------------------------------------------------------------------
// Person side: a reply
// ---------------------------------------------------------------------------

// telepathySensitivePlaceholder is what the visible record of a sensitive
// reply holds. The agent reads the value with the CLI; a live turn gets the
// value itself at claim time.
func telepathySensitivePlaceholder(id string) string {
	return fmt.Sprintf("Sensitive reply to Telepathy message %s. It is not kept in the history: read it once with `multica telepathy read %s`.", id, id)
}

// telepathyReplyPlan is the routing decided for one reply before the
// carrier record is written.
type telepathyReplyPlan struct {
	msg       db.TelepathyMessage
	task      db.AgentTaskQueue
	delivery  string
	sensitive bool
	value     string // the sensitive value, when sensitive
	record    bool   // the first reply: recorded on the row
}

// planTelepathyReply checks a person's reply and decides where it goes. It
// writes nothing. On failure it has already written the HTTP error.
func (h *Handler) planTelepathyReply(w http.ResponseWriter, r *http.Request, req *TelepathyReplyRequest, workspaceID pgtype.UUID, actorType, actorID string, content string) (*telepathyReplyPlan, bool) {
	if req == nil {
		return nil, true
	}
	if actorType != "member" {
		writeError(w, http.StatusForbidden, "only a person can reply to a Telepathy message")
		return nil, false
	}
	id, ok := parseUUIDOrBadRequest(w, req.TelepathyID, "telepathy_reply.telepathy_id")
	if !ok {
		return nil, false
	}
	msg, err := h.Queries.GetTelepathyMessageInWorkspace(r.Context(), db.GetTelepathyMessageInWorkspaceParams{ID: id, WorkspaceID: workspaceID})
	if err != nil {
		writeError(w, http.StatusNotFound, "Telepathy message not found")
		return nil, false
	}
	agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{ID: msg.AgentID, WorkspaceID: workspaceID})
	if err != nil {
		writeError(w, http.StatusNotFound, "Telepathy message not found")
		return nil, false
	}
	// The same rule as steering or starting the agent: a reply that reaches
	// the run is input the run will act on.
	if !h.canInvokeAgent(r.Context(), agent, "member", actorID, actorID, uuidToString(workspaceID)) {
		writeError(w, http.StatusForbidden, "you cannot reply to this agent's run")
		return nil, false
	}
	task, err := h.Queries.GetAgentTask(r.Context(), msg.TaskID)
	if err != nil {
		writeError(w, http.StatusNotFound, "Telepathy message not found")
		return nil, false
	}
	plan := &telepathyReplyPlan{msg: msg, task: task, sensitive: req.Sensitive, record: !msg.RepliedAt.Valid}
	if req.Sensitive {
		if !plan.record {
			writeError(w, http.StatusConflict, "this message already has an answer; send a new sensitive reply to a new message")
			return nil, false
		}
		plan.value = content
	}
	switch {
	case task.Status != "running":
		plan.delivery = telepathyDeliveryFollowUp
	case plan.record && msg.WaitUntil.Valid && msg.WaitUntil.Time.After(time.Now()):
		plan.delivery = telepathyDeliveryWait
	case h.taskTakesSupplements(r.Context(), workspaceID, task.ID):
		plan.delivery = telepathyDeliveryRun
	default:
		// A runtime that cannot take input mid-turn gets the reply the way
		// it gets any other: as the input of its next run.
		plan.delivery = telepathyDeliveryFollowUp
	}
	return plan, true
}

// taskTakesSupplements reports whether the run negotiated mid-turn input.
func (h *Handler) taskTakesSupplements(ctx context.Context, workspaceID, taskID pgtype.UUID) bool {
	rows, err := h.Queries.ListTaskSupplementMetadata(ctx, db.ListTaskSupplementMetadataParams{WorkspaceID: workspaceID, TaskIds: []pgtype.UUID{taskID}})
	if err != nil {
		return false
	}
	for _, row := range rows {
		if row.TaskID == taskID && row.Capability == protocol.DaemonCapabilityTaskSupplementV1 {
			return true
		}
	}
	return false
}

// recordTelepathyReply stores the accepted reply on the row and wakes a
// waiter. Called after the reply's own record is committed.
func (h *Handler) recordTelepathyReply(ctx context.Context, plan *telepathyReplyPlan, authorID pgtype.UUID, replyCommentID, replyChatMessageID pgtype.UUID) *TelepathyReplyRef {
	if plan == nil {
		return nil
	}
	ref := &TelepathyReplyRef{TelepathyID: uuidToString(plan.msg.ID), Sensitive: plan.sensitive, Delivery: plan.delivery}
	if !plan.record {
		return ref
	}
	params := db.RecordTelepathyReplyParams{
		ID: plan.msg.ID, WorkspaceID: plan.msg.WorkspaceID, ReplyAuthorID: authorID,
		ReplyCommentID: replyCommentID, ReplyChatMessageID: replyChatMessageID,
		ReplySensitive: plan.sensitive, ReplyDelivery: pgtype.Text{String: plan.delivery, Valid: true},
	}
	if plan.sensitive {
		params.ReplyValue = pgtype.Text{String: plan.value, Valid: true}
	}
	if _, err := h.Queries.RecordTelepathyReply(ctx, params); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("record telepathy reply failed", "telepathy_id", ref.TelepathyID, "error", err)
		}
		// Someone else answered first; this reply is routed but not recorded.
		ref.Delivery = plan.delivery
		return ref
	}
	h.telepathySignals().Notify(ref.TelepathyID)
	return ref
}

// telepathyClaimContent rewrites a steered reply's content for the run: it
// names the message it answers and, for a sensitive reply, carries the value.
// The value is forgotten once the daemon acknowledges delivery, so a failed
// injection that moves the reply to a follow-up run still has it. Any other
// content passes through unchanged.
func (h *Handler) telepathyClaimContent(ctx context.Context, workspaceID, replyID pgtype.UUID, content string) string {
	msg, err := h.Queries.GetTelepathyByReply(ctx, db.GetTelepathyByReplyParams{WorkspaceID: workspaceID, ReplyID: replyID})
	if err != nil {
		return content
	}
	id := uuidToString(msg.ID)
	if msg.ReplySensitive {
		if !msg.ReplyValue.Valid || msg.ReplyValue.String == "" {
			return content
		}
		return fmt.Sprintf("Telepathy reply to your message %s. It is sensitive: use it, and do not repeat it in comments, messages or files.\n\n%s", id, msg.ReplyValue.String)
	}
	return fmt.Sprintf("Telepathy reply to your message %s:\n\n%s", id, content)
}

// forgetDeliveredTelepathyValue drops a sensitive reply's value once the run
// has it.
func (h *Handler) forgetDeliveredTelepathyValue(ctx context.Context, workspaceID, replyID pgtype.UUID) {
	msg, err := h.Queries.GetTelepathyByReply(ctx, db.GetTelepathyByReplyParams{WorkspaceID: workspaceID, ReplyID: replyID})
	if err != nil || !msg.ReplySensitive {
		return
	}
	_, _ = h.Queries.TakeTelepathyReplyValue(ctx, db.TakeTelepathyReplyValueParams{ID: msg.ID, WorkspaceID: workspaceID})
}

// publishTelepathyCarrierComment re-sends the carrier comment with its card
// state, so open pages show the answer and where it went.
func (h *Handler) publishTelepathyCarrierComment(r *http.Request, msg db.TelepathyMessage) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	carrier, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{ID: msg.CommentID, WorkspaceID: msg.WorkspaceID})
	if err != nil {
		return
	}
	// The caller may be the daemon, whose request names no workspace: load
	// the carrier's reactions and attachments in the message's own workspace.
	scoped := r.Clone(ctx)
	scoped.Header.Del("X-Actor-Source")
	scoped.Header.Del("X-Workspace-Slug")
	scoped.URL.RawQuery = ""
	scoped.Header.Set("X-Workspace-ID", uuidToString(msg.WorkspaceID))
	resp := h.questionCommentResponse(scoped, carrier)
	h.listCommentTelepathy(ctx, msg.WorkspaceID, []pgtype.UUID{carrier.ID}).applyComment(&resp)
	h.publish(protocol.EventCommentUpdated, uuidToString(msg.WorkspaceID), "agent", uuidToString(msg.AgentID), map[string]any{"comment": resp})
}

func telepathyChatNotification(session db.ChatSession, workspaceID string) *protocol.ChatReplyNotification {
	if session.Status != "active" || session.IsAgentIntro {
		return nil
	}
	title := strings.TrimSpace(session.Title)
	if title == "" {
		title = "Chat reply"
	}
	return &protocol.ChatReplyNotification{WorkspaceID: workspaceID, Title: title}
}
