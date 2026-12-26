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
	"github.com/multica-ai/multica/server/internal/util"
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

// resolveVisibleReplyActionIssues batch-checks every mark_duplicate target
// referenced by rawPayloads against the current reader's private-project
// access. It fails closed: any deleted target, unparseable UUID, or lookup
// error is treated as not visible so private issue IDs never leak.
func (h *Handler) resolveVisibleReplyActionIssues(r *http.Request, workspaceID string, rawPayloads [][]byte) func(issueID string) bool {
	var ids []pgtype.UUID
	seen := map[string]bool{}
	for _, raw := range rawPayloads {
		for _, idStr := range replyaction.DuplicateIssueIDs(raw) {
			if seen[idStr] {
				continue
			}
			seen[idStr] = true
			if parsed, err := util.ParseUUID(idStr); err == nil {
				ids = append(ids, parsed)
			}
		}
	}
	if len(ids) == 0 {
		return func(string) bool { return true }
	}
	hidden, err := h.hiddenProjects(r, workspaceID)
	if err != nil {
		slog.Warn("reply_actions: resolve project access failed; hiding duplicate actions", append(logger.RequestAttrs(r), "error", err)...)
		return func(string) bool { return false }
	}
	rows, err := h.Queries.ListIssueProjectIDs(r.Context(), ids)
	if err != nil {
		slog.Warn("reply_actions: load duplicate targets failed; hiding duplicate actions", append(logger.RequestAttrs(r), "error", err)...)
		return func(string) bool { return false }
	}
	visible := make(map[string]bool, len(rows))
	for _, row := range rows {
		if hidden.CanSeeProject(row.ProjectID) {
			visible[uuidToString(row.ID)] = true
		}
	}
	return func(issueID string) bool { return visible[issueID] }
}

// decorateCommentReplyActions filters reply_actions by the current reader's
// visibility and appends a readable Markdown fallback summary to Content (while
// preserving the original prose in ReplyActionsText so new clients avoid
// duplicating the summary above interactive buttons).
func (h *Handler) decorateCommentReplyActions(r *http.Request, workspaceID string, responses []CommentResponse) {
	var rawPayloads [][]byte
	for i := range responses {
		if len(responses[i].ReplyActions) > 0 {
			rawPayloads = append(rawPayloads, responses[i].ReplyActions)
		}
	}
	if len(rawPayloads) == 0 {
		return
	}
	keepIssue := h.resolveVisibleReplyActionIssues(r, workspaceID, rawPayloads)
	for i := range responses {
		if len(responses[i].ReplyActions) == 0 {
			continue
		}
		visible, encoded, _ := replyaction.FilterActions(responses[i].ReplyActions, keepIssue)
		if len(visible) == 0 {
			responses[i].ReplyActions = nil
			responses[i].ReplyActionsText = nil
			continue
		}
		responses[i].ReplyActions = encoded
		if len(responses[i].Question) == 0 {
			rawText := responses[i].Content
			responses[i].ReplyActionsText = &rawText
			responses[i].Content = replyaction.RenderFallback(rawText, visible)
		}
	}
}

// decorateCommentReplyAction is the single-response convenience wrapper around
// decorateCommentReplyActions.
func (h *Handler) decorateCommentReplyAction(r *http.Request, workspaceID string, resp *CommentResponse) {
	if len(resp.ReplyActions) == 0 {
		return
	}
	slice := []CommentResponse{*resp}
	h.decorateCommentReplyActions(r, workspaceID, slice)
	*resp = slice[0]
}

// decorateTimelineReplyActions applies the same reader-scoped visibility filter
// and Markdown fallback summary to timeline entries.
func (h *Handler) decorateTimelineReplyActions(r *http.Request, workspaceID string, entries []TimelineEntry) {
	var rawPayloads [][]byte
	for i := range entries {
		if len(entries[i].ReplyActions) > 0 {
			rawPayloads = append(rawPayloads, entries[i].ReplyActions)
		}
	}
	if len(rawPayloads) == 0 {
		return
	}
	keepIssue := h.resolveVisibleReplyActionIssues(r, workspaceID, rawPayloads)
	for i := range entries {
		if len(entries[i].ReplyActions) == 0 {
			continue
		}
		visible, encoded, _ := replyaction.FilterActions(entries[i].ReplyActions, keepIssue)
		if len(visible) == 0 {
			entries[i].ReplyActions = nil
			entries[i].ReplyActionsText = nil
			continue
		}
		entries[i].ReplyActions = encoded
		if len(entries[i].Question) == 0 && entries[i].Content != nil {
			rawText := *entries[i].Content
			entries[i].ReplyActionsText = &rawText
			rendered := replyaction.RenderFallback(rawText, visible)
			entries[i].Content = &rendered
		}
	}
}
