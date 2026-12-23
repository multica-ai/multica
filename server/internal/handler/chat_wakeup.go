package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ChatWakeupResponse is one chat wakeup as clients and the CLI see it.
type ChatWakeupResponse struct {
	ID               string  `json:"id"`
	ChatSessionID    string  `json:"chat_session_id"`
	ChatSessionTitle string  `json:"chat_session_title,omitempty"`
	ProjectID        *string `json:"project_id,omitempty"`
	ProjectTitle     string  `json:"project_title,omitempty"`
	IsProjectMain    bool    `json:"is_project_main,omitempty"`
	AgentID          string  `json:"agent_id"`
	// Only on a project's main channel, where several people ask.
	RequesterID     string                      `json:"requester_id,omitempty"`
	RequesterName   string                      `json:"requester_name,omitempty"`
	Title           string                      `json:"title"`
	Instruction     string                      `json:"instruction"`
	Kind            string                      `json:"kind"`
	Condition       json.RawMessage             `json:"condition,omitempty"`
	Progress        *service.ChatWakeupProgress `json:"progress,omitempty"`
	IntervalSeconds *int64                      `json:"interval_seconds"`
	FireAt          *string                     `json:"fire_at"`
	NextEvalAt      string                      `json:"next_eval_at"`
	ExpiresAt       string                      `json:"expires_at"`
	Status          string                      `json:"status"`
	EndReason       *string                     `json:"end_reason"`
	EndedAt         *string                     `json:"ended_at"`
	CheckCount      int32                       `json:"check_count"`
	LastCheckNote   *string                     `json:"last_check_note"`
	LastCheckedAt   *string                     `json:"last_checked_at"`
	LastTaskID      *string                     `json:"last_task_id"`
	LastTaskStatus  string                      `json:"last_task_status,omitempty"`
	LastFiredAt     *string                     `json:"last_fired_at"`
	LastError       *string                     `json:"last_error"`
	SourceMessageID *string                     `json:"source_message_id"`
	SourceTaskID    *string                     `json:"source_task_id"`
	CreatedAt       string                      `json:"created_at"`
	UpdatedAt       string                      `json:"updated_at"`
}

func chatWakeupToResponse(w db.ChatWakeup) ChatWakeupResponse {
	resp := ChatWakeupResponse{
		ID:              uuidToString(w.ID),
		ChatSessionID:   uuidToString(w.ChatSessionID),
		AgentID:         uuidToString(w.AgentID),
		Title:           w.Title,
		Instruction:     w.Instruction,
		Kind:            w.Kind,
		IntervalSeconds: int8ToPtr(w.IntervalSeconds),
		FireAt:          timestampToPtr(w.FireAt),
		NextEvalAt:      timestampToString(w.NextEvalAt),
		ExpiresAt:       timestampToString(w.ExpiresAt),
		Status:          w.Status,
		EndReason:       textToPtr(w.EndReason),
		EndedAt:         timestampToPtr(w.EndedAt),
		CheckCount:      w.CheckCount,
		LastCheckNote:   textToPtr(w.LastCheckNote),
		LastCheckedAt:   timestampToPtr(w.LastCheckedAt),
		LastTaskID:      uuidToPtr(w.LastTaskID),
		LastFiredAt:     timestampToPtr(w.LastFiredAt),
		LastError:       textToPtr(w.LastError),
		SourceMessageID: uuidToPtr(w.SourceMessageID),
		SourceTaskID:    uuidToPtr(w.SourceTaskID),
		CreatedAt:       timestampToString(w.CreatedAt),
		UpdatedAt:       timestampToString(w.UpdatedAt),
	}
	if len(w.Condition) > 0 {
		resp.Condition = w.Condition
	}
	return resp
}

func chatWakeupError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrChatWakeupFeatureDisabled):
		writeErrorCode(w, http.StatusForbidden, "feature_disabled", err.Error())
	case errors.Is(err, service.ErrChatWakeupInput):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, service.ErrChatWakeupLimit):
		writeErrorCode(w, http.StatusBadRequest, "chat_wakeup_limit", err.Error())
	case errors.Is(err, service.ErrChatWakeupNotFound):
		writeError(w, http.StatusNotFound, "chat wakeup not found")
	case errors.Is(err, service.ErrChatWakeupEnded):
		writeError(w, http.StatusConflict, "this wakeup has already ended")
	default:
		writeError(w, http.StatusInternalServerError, "could not save chat wakeup")
	}
}

func (h *Handler) chatWakeups() *service.ChatWakeupService {
	return &service.ChatWakeupService{Tasks: h.TaskService}
}

// chatTurnTask resolves the chat turn behind an agent's task-scoped token. Like
// `multica chat history`, the agent never names a session: it can only manage
// the wakeups of the conversation it is running in.
func (h *Handler) chatTurnTask(w http.ResponseWriter, r *http.Request) (db.AgentTaskQueue, bool) {
	if r.Header.Get("X-Actor-Source") != "task_token" {
		writeError(w, http.StatusForbidden, "chat wakeups are only managed from within a chat turn")
		return db.AgentTaskQueue{}, false
	}
	taskID, ok := parseUUIDOrBadRequest(w, r.Header.Get("X-Task-ID"), "task id")
	if !ok {
		return db.AgentTaskQueue{}, false
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskID)
	if err != nil {
		writeError(w, http.StatusNotFound, "task not found")
		return db.AgentTaskQueue{}, false
	}
	if !task.ChatSessionID.Valid {
		writeError(w, http.StatusBadRequest, "this task is not a chat turn; use `multica issue wakeup` for issue work")
		return db.AgentTaskQueue{}, false
	}
	session, err := h.Queries.GetChatSession(r.Context(), task.ChatSessionID)
	if err != nil {
		writeError(w, http.StatusNotFound, "chat session not found")
		return db.AgentTaskQueue{}, false
	}
	if ws := ctxWorkspaceID(r.Context()); ws != "" && uuidToString(session.WorkspaceID) != ws {
		writeError(w, http.StatusForbidden, "chat session does not belong to this workspace")
		return db.AgentTaskQueue{}, false
	}
	return task, true
}

func (h *Handler) listChatWakeups(w http.ResponseWriter, r *http.Request, sessionID pgtype.UUID) {
	rows, err := h.Queries.ListChatWakeupsForSession(r.Context(), sessionID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list chat wakeups")
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	viewerHidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}
	progress := h.wakeupProgressReader(r, viewerHidden)
	resp := make([]ChatWakeupResponse, 0, len(rows))
	for _, row := range rows {
		wakeup := db.ChatWakeup{
			ID: row.ID, WorkspaceID: row.WorkspaceID, ChatSessionID: row.ChatSessionID, AgentID: row.AgentID,
			RequesterID: row.RequesterID, SourceTaskID: row.SourceTaskID, SourceMessageID: row.SourceMessageID,
			Title: row.Title, Instruction: row.Instruction, Kind: row.Kind, Condition: row.Condition,
			ConditionState: row.ConditionState, IntervalSeconds: row.IntervalSeconds, FireAt: row.FireAt,
			NextEvalAt: row.NextEvalAt, ExpiresAt: row.ExpiresAt, Status: row.Status, EndReason: row.EndReason,
			EndedAt: row.EndedAt, CheckCount: row.CheckCount, LastCheckNote: row.LastCheckNote,
			LastCheckedAt: row.LastCheckedAt, LastCheckinTaskID: row.LastCheckinTaskID, LastTaskID: row.LastTaskID,
			LastFiredAt: row.LastFiredAt, LastError: row.LastError, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		}
		item := chatWakeupToResponse(wakeup)
		item.LastTaskStatus = row.LastTaskStatus
		item.Progress = progress(wakeup)
		resp = append(resp, item)
	}
	writeJSON(w, http.StatusOK, resp)
}

// wakeupProgressReader reads the live progress of active conditions. It stays
// nil unless the requester, the agent's owner and the viewer may all see every
// watched issue.
func (h *Handler) wakeupProgressReader(r *http.Request, viewerHidden projectaccess.Hidden) func(db.ChatWakeup) *service.ChatWakeupProgress {
	viewerUUID, _ := h.parseUserUUIDOrZero(requestUserID(r))
	agentOwners := make(map[pgtype.UUID]pgtype.UUID)
	return func(w db.ChatWakeup) *service.ChatWakeupProgress {
		if w.Status != "active" || w.Kind != "condition" || len(w.Condition) == 0 {
			return nil
		}
		ownerID, cached := agentOwners[w.AgentID]
		if !cached {
			if ag, err := h.Queries.GetAgent(r.Context(), w.AgentID); err == nil {
				ownerID = ag.OwnerID
			}
			agentOwners[w.AgentID] = ownerID
		}
		principals := []pgtype.UUID{w.RequesterID, ownerID}
		if viewerUUID.Valid && r.Header.Get("X-Actor-Source") != "task_token" {
			principals = append(principals, viewerUUID)
		}
		progress, err := h.chatWakeups().ComputeChatWakeupProgress(r.Context(), w.WorkspaceID, w.Condition, principals...)
		if err != nil || progress == nil {
			return nil
		}
		// Also respect caller-resolved hidden projects (covers agent runs via task tokens).
		if !viewerHidden.Empty() && !h.wakeupProgressVisibleTo(r.Context(), w.WorkspaceID, w.Condition, viewerHidden) {
			return nil
		}
		return progress
	}
}

func (h *Handler) wakeupProgressVisibleTo(ctx context.Context, workspaceID pgtype.UUID, rawCondition []byte, hidden projectaccess.Hidden) bool {
	if hidden.Empty() {
		return true
	}
	var c service.ChatWakeupCondition
	if json.Unmarshal(rawCondition, &c) != nil {
		return false
	}
	ids := c.IssueIDs
	if c.Type == "issue" && c.IssueID != "" {
		ids = []string{c.IssueID}
	}
	for _, rawID := range ids {
		id, err := util.ParseUUID(rawID)
		if err != nil {
			continue
		}
		issue, err := h.Queries.GetIssue(ctx, id)
		if err != nil || issue.WorkspaceID != workspaceID {
			continue
		}
		if issue.ProjectID.Valid && !hidden.CanSeeProject(issue.ProjectID) {
			return false
		}
	}
	return true
}

// ---- Agent endpoints: the calling chat turn's own conversation ----

func (h *Handler) ListChatTurnWakeups(w http.ResponseWriter, r *http.Request) {
	task, ok := h.chatTurnTask(w, r)
	if !ok {
		return
	}
	h.listChatWakeups(w, r, task.ChatSessionID)
}

func decodeChatWakeupInput(w http.ResponseWriter, r *http.Request) (service.ChatWakeupInput, bool) {
	var in service.ChatWakeupInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return in, false
	}
	return in, true
}

func (h *Handler) CreateChatTurnWakeup(w http.ResponseWriter, r *http.Request) {
	task, ok := h.chatTurnTask(w, r)
	if !ok {
		return
	}
	in, ok := decodeChatWakeupInput(w, r)
	if !ok {
		return
	}
	created, err := h.chatWakeups().Create(r.Context(), task, in)
	if err != nil {
		chatWakeupError(w, err)
		return
	}
	h.maybeRefreshPRForChatWakeup(r.Context(), created.WorkspaceID, created.Condition)
	writeJSON(w, http.StatusCreated, chatWakeupToResponse(created))
}

func (h *Handler) chatTurnWakeupID(w http.ResponseWriter, r *http.Request) (db.AgentTaskQueue, pgtype.UUID, bool) {
	task, ok := h.chatTurnTask(w, r)
	if !ok {
		return task, pgtype.UUID{}, false
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "wakeupId"), "wakeup id")
	return task, id, ok
}

func (h *Handler) UpdateChatTurnWakeup(w http.ResponseWriter, r *http.Request) {
	task, id, ok := h.chatTurnWakeupID(w, r)
	if !ok {
		return
	}
	in, ok := decodeChatWakeupInput(w, r)
	if !ok {
		return
	}
	updated, err := h.chatWakeups().Update(r.Context(), task, id, in)
	if err != nil {
		chatWakeupError(w, err)
		return
	}
	h.maybeRefreshPRForChatWakeup(r.Context(), updated.WorkspaceID, updated.Condition)
	writeJSON(w, http.StatusOK, chatWakeupToResponse(updated))
}

// maybeRefreshPRForChatWakeup kicks off a non-blocking snapshot refresh for an
// open/draft GitHub PR when a chat wakeup watching its checks is saved and the
// PR's snapshot is missing or stale.
func (h *Handler) maybeRefreshPRForChatWakeup(ctx context.Context, workspaceID pgtype.UUID, rawCondition []byte) {
	if !h.PRRefresh.Enabled() || len(rawCondition) == 0 {
		return
	}
	var cond service.ChatWakeupCondition
	if json.Unmarshal(rawCondition, &cond) != nil || cond.Type != "pull_request" || cond.Event != "checks_finished" {
		return
	}
	owner, repo, ok := strings.Cut(cond.Repo, "/")
	if !ok || owner == "" || repo == "" || cond.Number <= 0 {
		return
	}
	row, err := h.Queries.GetGitHubPRForRefresh(ctx, db.GetGitHubPRForRefreshParams{
		WorkspaceID: workspaceID,
		RepoOwner:   owner,
		RepoName:    repo,
		PrNumber:    cond.Number,
	})
	if err != nil || (row.State != "open" && row.State != "draft") {
		return
	}
	h.PRRefresh.MaybeEnqueueOnView(
		row.InstallationID, row.RepoOwner, row.RepoName, row.PrNumber,
		row.SnapshotFetchedAt.Time,
		row.SnapshotFetchedAt.Valid &&
			row.SnapshotHeadSha != "" &&
			row.SnapshotHeadSha == row.HeadSha,
	)
}

func (h *Handler) CancelChatTurnWakeup(w http.ResponseWriter, r *http.Request) {
	task, id, ok := h.chatTurnWakeupID(w, r)
	if !ok {
		return
	}
	ended, err := h.chatWakeups().Cancel(r.Context(), task.ChatSessionID, id, "agent")
	if err != nil {
		chatWakeupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chatWakeupToResponse(ended))
}

func (h *Handler) FinishChatTurnWakeup(w http.ResponseWriter, r *http.Request) {
	task, id, ok := h.chatTurnWakeupID(w, r)
	if !ok {
		return
	}
	var body struct {
		Silent bool   `json:"silent"`
		Note   string `json:"note"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	var (
		ended db.ChatWakeup
		err   error
	)
	if body.Silent {
		ended, err = h.chatWakeups().FinishSilent(r.Context(), task, id, body.Note)
	} else {
		ended, err = h.chatWakeups().Finish(r.Context(), task, id)
	}
	if err != nil {
		chatWakeupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chatWakeupToResponse(ended))
}

func (h *Handler) CheckInChatTurnWakeup(w http.ResponseWriter, r *http.Request) {
	task, id, ok := h.chatTurnWakeupID(w, r)
	if !ok {
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	updated, err := h.chatWakeups().CheckIn(r.Context(), task, id, body.Note)
	if err != nil {
		chatWakeupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chatWakeupToResponse(updated))
}

// ---- Member endpoints: the session creator's own conversations ----

func (h *Handler) ListChatSessionWakeups(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	session, ok := h.gatePublicChatSessionForUser(w, r, userID, ctxWorkspaceID(r.Context()), chi.URLParam(r, "sessionId"))
	if !ok {
		return
	}
	h.listChatWakeups(w, r, session.ID)
}

// chatSessionWakeupForUser resolves a member-facing wakeup action. The
// conversation's owner may act on any of its wakeups, and the person who asked
// for one (in a group chat, not necessarily the owner) may act on theirs.
func (h *Handler) chatSessionWakeupForUser(w http.ResponseWriter, r *http.Request) (pgtype.UUID, pgtype.UUID, bool) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return pgtype.UUID{}, pgtype.UUID{}, false
	}
	sessionID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "sessionId"), "session id")
	if !ok {
		return pgtype.UUID{}, pgtype.UUID{}, false
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "wakeupId"), "wakeup id")
	if !ok {
		return pgtype.UUID{}, pgtype.UUID{}, false
	}
	workspaceID := ctxWorkspaceID(r.Context())
	wakeup, err := h.Queries.GetChatWakeupInSession(r.Context(), db.GetChatWakeupInSessionParams{ID: id, ChatSessionID: sessionID})
	if err == nil && uuidToString(wakeup.WorkspaceID) == workspaceID && uuidToString(wakeup.RequesterID) == userID {
		return sessionID, id, true
	}
	session, ok := h.gatePublicChatSessionForUser(w, r, userID, workspaceID, chi.URLParam(r, "sessionId"))
	if !ok {
		return pgtype.UUID{}, pgtype.UUID{}, false
	}
	return session.ID, id, true
}

func (h *Handler) CancelChatSessionWakeup(w http.ResponseWriter, r *http.Request) {
	sessionID, id, ok := h.chatSessionWakeupForUser(w, r)
	if !ok {
		return
	}
	ended, err := h.chatWakeups().Cancel(r.Context(), sessionID, id, "user")
	if err != nil {
		chatWakeupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chatWakeupToResponse(ended))
}

// RestoreChatSessionWakeup undoes a cancel the caller could have made.
func (h *Handler) RestoreChatSessionWakeup(w http.ResponseWriter, r *http.Request) {
	sessionID, id, ok := h.chatSessionWakeupForUser(w, r)
	if !ok {
		return
	}
	restored, err := h.chatWakeups().Restore(r.Context(), sessionID, id)
	if err != nil {
		chatWakeupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chatWakeupToResponse(restored))
}

// RescheduleChatSessionWakeup changes when an active wakeup runs: a reminder's
// time, a check's interval or deadline, or a condition's deadline.
func (h *Handler) RescheduleChatSessionWakeup(w http.ResponseWriter, r *http.Request) {
	sessionID, id, ok := h.chatSessionWakeupForUser(w, r)
	if !ok {
		return
	}
	var timing service.ChatWakeupTiming
	if err := json.NewDecoder(r.Body).Decode(&timing); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	updated, err := h.chatWakeups().Reschedule(r.Context(), sessionID, id, timing)
	if err != nil {
		chatWakeupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chatWakeupToResponse(updated))
}

// RetryChatSessionWakeup re-runs a wakeup whose report turn failed.
func (h *Handler) RetryChatSessionWakeup(w http.ResponseWriter, r *http.Request) {
	sessionID, id, ok := h.chatSessionWakeupForUser(w, r)
	if !ok {
		return
	}
	retried, err := h.chatWakeups().Retry(r.Context(), sessionID, id)
	if err != nil {
		chatWakeupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chatWakeupToResponse(retried))
}

// FireChatSessionWakeup wakes the agent immediately for an active wakeup ("Wake now").
func (h *Handler) FireChatSessionWakeup(w http.ResponseWriter, r *http.Request) {
	sessionID, id, ok := h.chatSessionWakeupForUser(w, r)
	if !ok {
		return
	}
	callerUUID, _ := h.parseUserUUIDOrZero(requestUserID(r))
	fired, err := h.chatWakeups().WakeNow(r.Context(), sessionID, id, callerUUID)
	if err != nil {
		chatWakeupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chatWakeupToResponse(fired))
}

// ListMyChatWakeups lists the wakeups across the caller's conversations in
// this workspace.
func (h *Handler) ListMyChatWakeups(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	if !h.requireChatOwnerAccess(w, r, userID, workspaceID) {
		return
	}
	workspaceUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	owner, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	viewerHidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}
	rows, err := h.Queries.ListChatWakeupsForSessionOwner(r.Context(), db.ListChatWakeupsForSessionOwnerParams{WorkspaceID: workspaceUUID, OwnerID: owner})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list chat wakeups")
		return
	}
	resp := make([]ChatWakeupResponse, 0, len(rows))
	for _, row := range rows {
		if row.SessionProjectID.Valid && !viewerHidden.CanSeeProject(row.SessionProjectID) {
			continue
		}
		item := chatWakeupToResponse(db.ChatWakeup{
			ID: row.ID, WorkspaceID: row.WorkspaceID, ChatSessionID: row.ChatSessionID, AgentID: row.AgentID,
			RequesterID: row.RequesterID, SourceTaskID: row.SourceTaskID, SourceMessageID: row.SourceMessageID,
			Title: row.Title, Instruction: row.Instruction, Kind: row.Kind, Condition: row.Condition,
			ConditionState: row.ConditionState, IntervalSeconds: row.IntervalSeconds, FireAt: row.FireAt,
			NextEvalAt: row.NextEvalAt, ExpiresAt: row.ExpiresAt, Status: row.Status, EndReason: row.EndReason,
			EndedAt: row.EndedAt, CheckCount: row.CheckCount, LastCheckNote: row.LastCheckNote,
			LastCheckedAt: row.LastCheckedAt, LastCheckinTaskID: row.LastCheckinTaskID, LastTaskID: row.LastTaskID,
			LastFiredAt: row.LastFiredAt, LastError: row.LastError, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		})
		item.LastTaskStatus = row.LastTaskStatus
		item.ChatSessionTitle = row.ChatSessionTitle
		item.ProjectID = uuidToPtr(row.SessionProjectID)
		item.ProjectTitle = row.ProjectTitle
		item.IsProjectMain = row.SessionIsProjectMain
		resp = append(resp, item)
	}
	writeJSON(w, http.StatusOK, resp)
}
