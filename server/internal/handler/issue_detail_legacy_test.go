package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// legacyGetIssue is GetIssue as it was before MUL-11329, which read every
// part of the detail on its own. TestGetIssueMatchesLegacyReads serves each
// request through both and compares the responses.
func (h *Handler) legacyGetIssue(w http.ResponseWriter, r *http.Request) {
	r = h.withBlockerViewer(r)
	id := chi.URLParam(r, "id")
	issue, ok := h.loadIssueForUser(w, r, id)
	if !ok {
		return
	}
	// Agents quote the description back in edits; give them what people
	// have typed, not the last autosave.
	issue = h.flushIssueDescriptionCollab(r, issue)
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(issue.WorkspaceID))
	if !ok {
		return
	}
	prefix := h.getIssuePrefix(r.Context(), issue.WorkspaceID)
	resp := issueToResponse(issue, prefix)
	h.fillStatusCategory(r.Context(), issue.WorkspaceID, hidden, &resp)
	detailLabels := h.labelsByIssue(r.Context(), issue.WorkspaceID, []pgtype.UUID{issue.ID})[uuidToString(issue.ID)]
	if detailLabels == nil {
		detailLabels = []LabelResponse{}
	}
	resp.Labels = &detailLabels

	blocking, err := h.issueDependents(r.Context(), issue, prefix, hidden)
	if writeQueryCancellation(w, r, err) {
		return
	}
	if err != nil {
		// Leave the key out rather than claim nothing waits on this issue.
		slog.Warn("list issue dependents failed", append(logger.RequestAttrs(r), "issue_id", uuidToString(issue.ID), "error", err)...)
	} else {
		resp.Blocking = &blocking
	}

	// Fetch issue reactions.
	reactions, err := h.Queries.ListIssueReactions(r.Context(), issue.ID)
	if writeQueryCancellation(w, r, err) {
		return
	}
	if err == nil && len(reactions) > 0 {
		resp.Reactions = make([]IssueReactionResponse, len(reactions))
		for i, rx := range reactions {
			resp.Reactions[i] = issueReactionToResponse(rx)
		}
	}

	// Fetch issue-level attachments.
	attachments, err := h.Queries.ListAttachmentsByIssue(r.Context(), db.ListAttachmentsByIssueParams{
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
	})
	if writeQueryCancellation(w, r, err) {
		return
	}
	if err == nil && len(attachments) > 0 {
		mode := attachmentURLModeFromRequest(r)
		resp.Attachments = make([]AttachmentResponse, len(attachments))
		for i, a := range attachments {
			resp.Attachments[i] = h.attachmentToResponse(a, mode)
		}
	}

	if sourceContext, err := h.issueSourceContextDetail(r.Context(), issue, hidden); err == nil {
		resp.SourceContext = sourceContext
	} else if !errors.Is(err, pgx.ErrNoRows) {
		if writeQueryCancellation(w, r, err) {
			return
		}
		slog.Warn("load issue source context failed", append(logger.RequestAttrs(r), "issue_id", uuidToString(issue.ID), "error", err)...)
		// The frozen context is part of the issue's execution contract, not an
		// optional decoration. Returning a successful detail response without it
		// would let agents run with silently incomplete instructions.
		writeError(w, http.StatusInternalServerError, "failed to load issue source context")
		return
	}

	resp.AutopilotOrigin = h.issueAutopilotOriginDetail(r.Context(), issue, hidden)

	if slices.Contains(strings.Split(r.URL.Query().Get("include"), ","), "pinned_comments") {
		pinned, err := h.pinnedCommentResponses(r, issue)
		if writeQueryCancellation(w, r, err) {
			return
		}
		if err != nil {
			// Leave the key out; the CLI then asks the pinned-comments endpoint.
			slog.Warn("list pinned comments failed", append(logger.RequestAttrs(r), "issue_id", uuidToString(issue.ID), "error", err)...)
		} else {
			resp.PinnedComments = &pinned
		}
	}

	if writeQueryCancellation(w, r, r.Context().Err()) {
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
