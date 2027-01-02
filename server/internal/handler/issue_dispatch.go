package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Auth supplies both the credential and, for a task, the people behind it.
// A task token's user ID belongs to the runtime owner, not necessarily the
// member who may invoke the next agent.
func issueDispatchActor(r *http.Request) (service.IssueDispatchActor, bool) {
	var actor service.IssueDispatchActor
	p, ok := middleware.PrincipalFromContext(r.Context())
	if !ok || p.UserID != requestUserID(r) {
		return actor, false
	}
	switch p.CredentialType {
	case middleware.CredentialSessionBearer, middleware.CredentialSessionCookie, middleware.CredentialPAT:
		actor.UserID = parseUUIDOrInvalid(p.UserID)
		return actor, actor.UserID.Valid && r.Header.Get("X-Actor-Source") == ""
	case middleware.CredentialTaskToken:
		run, ok := middleware.TaskRunFromContext(r.Context())
		if !ok || !isTaskTokenRequest(r) || p.AgentID != r.Header.Get("X-Agent-ID") || p.TaskID != r.Header.Get("X-Task-ID") {
			return actor, false
		}
		actor.AgentID = parseUUIDOrInvalid(p.AgentID)
		actor.TaskID = parseUUIDOrInvalid(p.TaskID)
		actor.UserID = run.OriginatorID
		return actor, actor.AgentID.Valid && actor.TaskID.Valid && actor.UserID.Valid
	default:
		return actor, false
	}
}

func (h *Handler) DispatchIssue(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	actor, ok := issueDispatchActor(r)
	if !ok {
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	var fields map[string]string
	if err != nil || rejectDuplicateJSONKeys(body) != nil || json.Unmarshal(body, &fields) != nil {
		writeError(w, http.StatusBadRequest, "invalid dispatch request")
		return
	}
	for key := range fields {
		if key != "agent_id" && key != "comment" {
			writeError(w, http.StatusBadRequest, "expected agent_id and optional comment")
			return
		}
	}
	agentID, ok := parseUUIDOrBadRequest(w, fields["agent_id"], "agent_id")
	if !ok {
		return
	}
	var note string
	var saved func(context.Context, db.Comment)
	if content, present := fields["comment"]; present {
		content = sanitizeNullBytes(content)
		if strings.TrimSpace(content) == "" {
			writeError(w, http.StatusBadRequest, "comment cannot be empty")
			return
		}
		// A linked note is delivered through trigger_comment_id only. Even
		// completion reconciliation must never re-route mentions in its text.
		if !isNoteComment(content) {
			content = noteCommentPrefix + " " + content
		}
		if writeIfFieldTooLong(w, fieldlimit.CheckCommentContent(content, "")) {
			return
		}
		write, afterSave := h.scanCommentWrite(r.Context(), issue.WorkspaceID, CommentWrite{
			Content: content, MaxRunes: fieldlimit.CommentContentMaxChars, AgentWritten: actor.TaskID.Valid,
		}, false)
		note, saved = write.Content, afterSave
		if !isNoteComment(note) {
			writeError(w, http.StatusBadRequest, "invalid dispatch note")
			return
		}
	}
	actedAt := h.agentTriggerTime(r.Context())
	task, created, err := h.TaskService.DispatchIssue(r.Context(), issue, agentID, actor, note)
	if err != nil {
		var blocked *service.IssueDispatchBlocked
		switch {
		case errors.As(err, &blocked):
			status := http.StatusConflict
			if blocked.Reason == ReasonInvocationNotAllowed {
				status = http.StatusForbidden
			}
			h.writeDispatchBlocked(w, status, blocked.Reason)
		case errors.Is(err, service.ErrProjectAccessDenied):
			h.writeDispatchBlocked(w, http.StatusForbidden, ReasonProjectAccessBlocked)
		case errors.Is(err, service.ErrIssueInTriage):
			h.writeDispatchBlocked(w, http.StatusForbidden, ReasonIssueInTriage)
		case errors.Is(err, service.ErrDuplicatePendingTask):
			h.writeDispatchBlocked(w, http.StatusConflict, ReasonAlreadyActive)
		case errors.Is(err, service.ErrIssueHasBlockers), errors.Is(err, service.ErrDispatchIssue), errors.Is(err, service.ErrDispatchAssignee):
			writeError(w, http.StatusConflict, err.Error())
		default:
			slog.Warn("issue dispatch failed", "issue_id", uuidToString(issue.ID), "error", err)
			h.writeDispatchBlocked(w, http.StatusInternalServerError, ReasonInternalError)
		}
		return
	}
	workspaceID := uuidToString(issue.WorkspaceID)
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	if created.ID.Valid {
		comment := created.Comment()
		if saved != nil {
			saved(r.Context(), comment)
		}
		resp := commentToResponse(comment, nil, nil)
		resp.IssueRevision = created.IssueRevision
		payload := map[string]any{
			"comment": resp, "issue_title": issue.Title, "issue_status": issue.Status,
			"issue_assignee_type": textToPtr(issue.AssigneeType), "issue_assignee_id": uuidToPtr(issue.AssigneeID),
			"issue_revision": created.IssueRevision,
		}
		service.AddCommentIssueTouch(payload, created.IssueUpdatedAt, created.IssueLastActivityAt)
		h.publish(protocol.EventCommentCreated, workspaceID, actorType, actorID, payload)
	}
	h.archiveActorInboxOnAgentTrigger(r.Context(), workspaceID, uuidToString(issue.ID), actorType, actorID, actedAt)
	writeJSON(w, http.StatusAccepted, DispatchOutcome{Status: DispatchStatus(task.Status), ReasonCode: ReasonQueued, TaskID: uuidToPtr(task.ID)})
}
