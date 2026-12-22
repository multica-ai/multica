package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/replyaction"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// normalizeAndValidateReplyActions validates an agent comment's built-in reply
// actions against workspace catalogs, project workflow rules, tenant
// visibility, and assignee permissions, hydrating canonical values (resolved
// status key, duplicate issue identifier) before storage.
func (h *Handler) normalizeAndValidateReplyActions(
	w http.ResponseWriter,
	r *http.Request,
	issue db.Issue,
	raw []replyaction.Action,
) ([]byte, bool) {
	actions, err := replyaction.Normalize(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid reply_actions: "+err.Error())
		return nil, false
	}

	workspaceID := uuidToString(issue.WorkspaceID)
	var issuePrefix string
	for i := range actions {
		a := &actions[i]
		switch a.Type {
		case replyaction.TypeSetStatus:
			statusKey, ok := h.resolveIssueStatusKey(w, r, issue.WorkspaceID, a.Status)
			if !ok {
				return nil, false
			}
			if !h.checkReplyActionWorkflowStatus(w, r, issue, statusKey) {
				return nil, false
			}
			a.Status = statusKey

		case replyaction.TypeMarkDuplicate:
			targetID, ok := parseUUIDOrBadRequest(w, a.DuplicateOfIssueID, "reply_actions.duplicate_of_issue_id")
			if !ok {
				return nil, false
			}
			if targetID == issue.ID {
				writeError(w, http.StatusBadRequest, "an issue cannot be a duplicate of itself")
				return nil, false
			}
			if !h.requireDuplicateTarget(w, r, issue.WorkspaceID, targetID) {
				return nil, false
			}
			target, err := h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{
				ID:          targetID,
				WorkspaceID: issue.WorkspaceID,
			})
			if err != nil {
				writeError(w, http.StatusBadRequest, errDuplicateTargetNotFound.Error())
				return nil, false
			}
			if target.Status == issuestatus.Cancelled && target.DuplicateOfIssueID.Valid {
				writeError(w, http.StatusBadRequest, errDuplicateTargetIsDuplicate.Error())
				return nil, false
			}
			if issuePrefix == "" {
				issuePrefix = h.getIssuePrefix(r.Context(), issue.WorkspaceID)
			}
			a.DuplicateOfIssueID = uuidToString(target.ID)
			a.DuplicateOfIdentifier = issuePrefix + "-" + strconv.Itoa(int(target.Number))

		case replyaction.TypeAssign:
			if a.AssigneeType == "" {
				continue
			}
			assigneeUUID, ok := parseUUIDOrBadRequest(w, a.AssigneeID, "reply_actions.assignee_id")
			if !ok {
				return nil, false
			}
			if status, msg := h.validateAssigneePair(
				r.Context(),
				r,
				workspaceID,
				pgtype.Text{String: a.AssigneeType, Valid: true},
				assigneeUUID,
			); status != 0 {
				writeError(w, status, msg)
				return nil, false
			}
			a.AssigneeID = uuidToString(assigneeUUID)
		}
	}

	// Re-check uniqueness after status key normalization (e.g. if two status
	// inputs resolved to the same canonical key).
	deduped := make([]replyaction.Action, 0, len(actions))
	seen := make(map[string]bool, len(actions))
	for _, a := range actions {
		key := a.Type + "|" + a.Status + "|" + a.DuplicateOfIssueID + "|" + a.AssigneeType + "|" + a.AssigneeID + "|" + a.Priority
		if seen[key] {
			writeError(w, http.StatusBadRequest, "invalid reply_actions: duplicate action "+a.Type)
			return nil, false
		}
		seen[key] = true
		deduped = append(deduped, a)
	}

	encoded, err := json.Marshal(deduped)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode reply_actions")
		return nil, false
	}
	return encoded, true
}

func (h *Handler) checkReplyActionWorkflowStatus(w http.ResponseWriter, r *http.Request, issue db.Issue, statusKey string) bool {
	def, _, err := issueworkflow.ForProject(r.Context(), h.Queries, issue.WorkspaceID, issue.ProjectID)
	if err != nil {
		slog.Error("create comment: resolve project workflow for reply action", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to validate reply action status")
		return false
	}
	if def == nil {
		outside, err := issueworkflow.OutsideProject(r.Context(), h.Queries, issue.WorkspaceID)
		if err != nil {
			slog.Error("create comment: resolve outside-project workflow for reply action", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to validate reply action status")
			return false
		}
		if err := issueworkflow.CheckStatusOutsideProject(outside, statusKey); err != nil {
			if writeIssueWorkflowError(w, err) {
				return false
			}
			writeError(w, http.StatusBadRequest, err.Error())
			return false
		}
		return true
	}
	if err := issueworkflow.CheckStatus(def, statusKey); err != nil {
		if writeIssueWorkflowError(w, err) {
			return false
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}
