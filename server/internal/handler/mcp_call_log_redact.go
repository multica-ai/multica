package handler

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/issueguard"
	"github.com/multica-ai/multica/server/internal/publicmcp"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// redactHiddenMCPCallLogTargets clears the target, issue, summary, error text
// and idempotency key of every log whose recorded target the reader cannot be
// shown to have access to now, in the reader's own logs too: a private doc
// owned by someone else, anything in a private project the reader is not in,
// or a target that is not in the log's workspace (deleted, or never there).
// Hidden and missing targets are treated alike so that a log never tells them
// apart.
//
// A call that recorded no target ID to check (it failed or was denied first,
// or its target is a resource URI) holds what its caller typed, so its details
// stay on the reader's own logs only. The call itself (tool, status, client,
// time) always stays, as a restricted run does in an agent's history.
//
// Logs are written once with the metadata the caller could see then, and the
// workspace view reads them by workspace, so visibility is decided here at
// read time.
func (h *Handler) redactHiddenMCPCallLogTargets(w http.ResponseWriter, r *http.Request, workspaceID string, rows []db.ListMCPCallLogsForUserInWorkspaceRow, logs []MCPCallLogResponse) bool {
	if len(rows) == 0 {
		return true
	}
	ctx := r.Context()
	wsUUID := parseUUID(workspaceID)
	viewerID := requestUserID(r)
	docViewer := h.docViewerID(r)

	parse := func(s string) (pgtype.UUID, bool) {
		id, err := uuid.Parse(s)
		if err != nil {
			return pgtype.UUID{}, false
		}
		return pgtype.UUID{Bytes: id, Valid: true}, true
	}

	// Each kind is deduplicated on its own: a failed call can record any
	// UUID the caller typed under any target kind, so one ID may appear as
	// several kinds on a page and must be checked as each of them.
	var docIDs, issueIDs, projectIDs, commentIDs uuidSet
	for _, row := range rows {
		switch row.TargetType {
		case "doc":
			if id, ok := parse(row.TargetID); ok {
				docIDs.add(id)
			}
		case "project":
			if id, ok := parse(row.TargetID); ok {
				projectIDs.add(id)
			}
		case "comment":
			if id, ok := parse(row.TargetID); ok {
				commentIDs.add(id)
			}
		}
		issueIDs.add(row.IssueID)
	}

	// commentIssue maps each comment target that still exists in this
	// workspace to its issue, whose visibility then decides the comment's.
	commentIssue := map[pgtype.UUID]pgtype.UUID{}
	if len(commentIDs.ids) > 0 {
		comments, err := h.Queries.ListCommentIssueIDsInWorkspace(ctx, db.ListCommentIssueIDsInWorkspaceParams{WorkspaceID: wsUUID, Ids: commentIDs.ids})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load MCP logs")
			return false
		}
		for _, c := range comments {
			commentIssue[c.ID] = c.IssueID
			issueIDs.add(c.IssueID)
		}
	}

	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return false
	}

	visibleDocs := map[pgtype.UUID]bool{}
	if len(docIDs.ids) > 0 {
		docs, err := h.Queries.ListDocVisibilityByIDs(ctx, db.ListDocVisibilityByIDsParams{WorkspaceID: wsUUID, Ids: docIDs.ids})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load MCP logs")
			return false
		}
		for _, d := range docs {
			visibleDocs[d.ID] = canAccessDoc(d.Visibility, d.OwnerID, docViewer)
		}
	}
	visibleIssues := map[pgtype.UUID]bool{}
	if len(issueIDs.ids) > 0 {
		issues, err := h.Queries.ListIssueProjectIDsInWorkspace(ctx, db.ListIssueProjectIDsInWorkspaceParams{WorkspaceID: wsUUID, Ids: issueIDs.ids})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load MCP logs")
			return false
		}
		for _, is := range issues {
			visibleIssues[is.ID] = hidden.CanSeeProject(is.ProjectID)
		}
	}
	visibleProjects := map[pgtype.UUID]bool{}
	if len(projectIDs.ids) > 0 {
		projects, err := h.Queries.ListWorkspaceProjectIDs(ctx, db.ListWorkspaceProjectIDsParams{WorkspaceID: wsUUID, ProjectIds: projectIDs.ids})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load MCP logs")
			return false
		}
		for _, id := range projects {
			visibleProjects[id] = hidden.CanSeeProject(id)
		}
	}

	for i, row := range rows {
		own := viewerID != "" && uuidToString(row.UserID) == viewerID
		if mcpErrorNamesOtherObjects(row.ErrorMessage) {
			logs[i].ErrorMessage = ""
		}
		// The visible* maps hold only targets found in this workspace, so a
		// missing one reads as not visible.
		show := true
		switch row.TargetType {
		case "doc":
			if id, ok := parse(row.TargetID); ok {
				show = visibleDocs[id]
			} else {
				show = own
			}
		case "project":
			if id, ok := parse(row.TargetID); ok {
				show = visibleProjects[id]
			} else {
				show = own
			}
		case "issue":
			// A resolved issue is checked through IssueID below.
			show = row.IssueID.Valid || own
		case "comment":
			if id, ok := parse(row.TargetID); ok {
				show = visibleIssues[commentIssue[id]]
			} else {
				// No comment was created: the summary is what the caller
				// wrote, whatever its issue.
				show = own
			}
		case "":
			// No target: the summary describes the request (a search query,
			// list filters, counts). The error text can count or name what
			// only the caller can see, and the idempotency key is free text.
			if !own {
				logs[i].ErrorMessage = ""
				logs[i].IdempotencyKey = ""
			}
		default:
			// Kinds not resolved here (a resource URI) cannot be checked.
			show = own
		}
		if show && row.IssueID.Valid {
			show = visibleIssues[row.IssueID]
		}
		if show && !row.IssueID.Valid && row.IssueIdentifier != "" {
			show = own
		}
		if !show {
			logs[i].TargetID = ""
			logs[i].IssueID = nil
			logs[i].IssueIdentifier = ""
			logs[i].Summary = ""
			// The idempotency key is caller-chosen text and can name the
			// target as well.
			logs[i].IdempotencyKey = ""
			// Error text can name the target (a not-found selector).
			logs[i].ErrorMessage = ""
		}
	}
	return true
}

// mcpErrorNamesOtherObjects reports whether an error names objects that the
// caller did not type and the log has no target for, so that nothing shows
// whether the reader can still access them. Whichever call or resource read
// failed, such an error is not shown.
func mcpErrorNamesOtherObjects(msg string) bool {
	return strings.Contains(msg, publicmcp.AmbiguousProjectError) ||
		strings.Contains(msg, issueguard.DuplicateMessagePrefix)
}

// mcpCallLogCommentVisible reports whether the reader may look up logs by
// comment_id: the comment must still exist (not deleted) in the workspace on
// an issue the reader can see, the same rule the list applies to comment
// targets. Otherwise the filter matches nothing.
func (h *Handler) mcpCallLogCommentVisible(w http.ResponseWriter, r *http.Request, workspaceID, commentID string) (visible, ok bool) {
	commentUUID, err := uuid.Parse(commentID)
	if err != nil {
		return false, true
	}
	comments, err := h.Queries.ListCommentIssueIDsInWorkspace(r.Context(), db.ListCommentIssueIDsInWorkspaceParams{
		WorkspaceID: parseUUID(workspaceID),
		Ids:         []pgtype.UUID{{Bytes: commentUUID, Valid: true}},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load MCP logs")
		return false, false
	}
	if len(comments) == 0 {
		return false, true
	}
	comment := comments[0]
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return false, false
	}
	issues, err := h.Queries.ListIssueProjectIDsInWorkspace(r.Context(), db.ListIssueProjectIDsInWorkspaceParams{
		WorkspaceID: parseUUID(workspaceID),
		Ids:         []pgtype.UUID{comment.IssueID},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load MCP logs")
		return false, false
	}
	if len(issues) == 0 {
		return false, true
	}
	return hidden.CanSeeProject(issues[0].ProjectID), true
}

// uuidSet collects distinct valid UUIDs in insertion order.
type uuidSet struct {
	ids  []pgtype.UUID
	seen map[pgtype.UUID]bool
}

func (s *uuidSet) add(id pgtype.UUID) {
	if !id.Valid || s.seen[id] {
		return
	}
	if s.seen == nil {
		s.seen = map[pgtype.UUID]bool{}
	}
	s.seen[id] = true
	s.ids = append(s.ids, id)
}
