package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	defaultIssueTreeMaxDepth int32 = 20
	defaultIssueTreeMaxNodes       = 1000
)

// IssueTreeNodeResponse is the compact issue projection returned by
// GET /api/issues/{id}/tree for rendering the full parent-child tree.
type IssueTreeNodeResponse struct {
	ID             string  `json:"id"`
	WorkspaceID    string  `json:"workspace_id"`
	Number         int32   `json:"number"`
	Identifier     string  `json:"identifier"`
	Title          string  `json:"title"`
	Status         string  `json:"status"`
	StatusCategory string  `json:"status_category,omitempty"`
	StatusName     string  `json:"status_name"`
	Priority       string  `json:"priority"`
	AssigneeType   *string `json:"assignee_type"`
	AssigneeID     *string `json:"assignee_id"`
	ParentIssueID  *string `json:"parent_issue_id"`
	ProjectID      *string `json:"project_id"`
	Stage          *int32  `json:"stage"`
}

// IssueTreeResponse is the JSON payload for GET /api/issues/{id}/tree.
type IssueTreeResponse struct {
	RootID          string                  `json:"root_id"`
	CurrentID       string                  `json:"current_id"`
	Nodes           []IssueTreeNodeResponse `json:"nodes"`
	Truncated       bool                    `json:"truncated"`
	TruncatedReason string                  `json:"truncated_reason,omitempty"`
	MaxDepth        int32                   `json:"max_depth"`
}

var errIssueTreeNotFound = errors.New("issue tree target not found")

// GetIssueTree returns the entire visible parent-child tree containing the
// requested issue (from its highest visible ancestor down to leaves) in one
// round trip.
func (h *Handler) GetIssueTree(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	issue, ok := h.loadIssueForUser(w, r, id)
	if !ok {
		return
	}
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(issue.WorkspaceID))
	if !ok {
		return
	}

	resp, err := h.buildIssueTree(r.Context(), issue, hidden, defaultIssueTreeMaxDepth, defaultIssueTreeMaxNodes)
	if err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		if errors.Is(err, errIssueTreeNotFound) {
			writeError(w, http.StatusNotFound, "issue not found")
			return
		}
		slog.Warn("load issue tree failed", append(logger.RequestAttrs(r), "issue_id", uuidToString(issue.ID), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load issue tree")
		return
	}

	if writeQueryCancellation(w, r, r.Context().Err()) {
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) buildIssueTree(
	ctx context.Context,
	issue db.Issue,
	hidden projectaccess.Hidden,
	maxDepth int32,
	maxNodes int,
) (IssueTreeResponse, error) {
	ancestors, err := h.Queries.ListIssueAncestors(ctx, db.ListIssueAncestorsParams{
		IssueID:          issue.ID,
		WorkspaceID:      issue.WorkspaceID,
		MaxDepth:         maxDepth + 1,
		HiddenProjectIds: hidden.Param(),
	})
	if err != nil {
		return IssueTreeResponse{}, err
	}
	if len(ancestors) == 0 {
		return IssueTreeResponse{}, errIssueTreeNotFound
	}

	upwardTruncated := false
	if ancestors[0].Depth > maxDepth {
		upwardTruncated = true
		ancestors = ancestors[1:]
	}
	if len(ancestors) == 0 {
		return IssueTreeResponse{}, errIssueTreeNotFound
	}
	visibleRoot := ancestors[0]

	subtreeRows, err := h.Queries.ListIssueSubtree(ctx, db.ListIssueSubtreeParams{
		RootID:           visibleRoot.ID,
		WorkspaceID:      issue.WorkspaceID,
		MaxDepth:         maxDepth + 1,
		RowLimit:         int32(maxNodes + 1),
		HiddenProjectIds: hidden.Param(),
	})
	if err != nil {
		return IssueTreeResponse{}, err
	}

	nodeCapTruncated := false
	if len(subtreeRows) > maxNodes {
		nodeCapTruncated = true
		subtreeRows = subtreeRows[:maxNodes]
	}

	depthTruncated := false
	filtered := make([]db.ListIssueSubtreeRow, 0, len(subtreeRows))
	for _, row := range subtreeRows {
		if row.Depth > maxDepth {
			depthTruncated = true
			continue
		}
		filtered = append(filtered, row)
	}
	subtreeRows = filtered

	// Ensure the current issue and its ancestor chain are always included
	// even when a wide sibling layer hits maxNodes before reaching current.
	if nodeCapTruncated {
		subtreeRows = ensureAncestorPathIncluded(subtreeRows, ancestors, maxNodes)
	}

	rootIDStr := uuidToString(visibleRoot.ID)
	currentIDStr := uuidToString(issue.ID)
	prefix := h.getIssuePrefix(ctx, issue.WorkspaceID)
	statusResolver := issuestatus.NewResolver(issue.WorkspaceID)

	keptIDs := make(map[string]struct{}, len(subtreeRows))
	nodes := make([]IssueTreeNodeResponse, 0, len(subtreeRows))
	for _, row := range subtreeRows {
		rowID := uuidToString(row.ID)
		var parentID *string
		if rowID != rootIDStr {
			if !row.ParentIssueID.Valid {
				continue
			}
			pid := uuidToString(row.ParentIssueID)
			if _, ok := keptIDs[pid]; !ok {
				continue
			}
			parentID = &pid
		}
		keptIDs[rowID] = struct{}{}

		nodes = append(nodes, IssueTreeNodeResponse{
			ID:             rowID,
			WorkspaceID:    uuidToString(row.WorkspaceID),
			Number:         row.Number,
			Identifier:     prefix + "-" + strconv.Itoa(int(row.Number)),
			Title:          row.Title,
			Status:         row.Status,
			StatusCategory: issuestatus.WireCategory(row.Status, statusResolver.Category(ctx, h.Queries, row.Status)),
			StatusName:     statusResolver.Name(ctx, h.Queries, row.Status),
			Priority:       row.Priority,
			AssigneeType:   textToPtr(row.AssigneeType),
			AssigneeID:     uuidToPtr(row.AssigneeID),
			ParentIssueID:  parentID,
			ProjectID:      uuidToPtr(row.ProjectID),
			Stage:          int4ToPtr(row.Stage),
		})
	}

	truncated := upwardTruncated || depthTruncated || nodeCapTruncated
	truncatedReason := ""
	if nodeCapTruncated {
		truncatedReason = "nodes"
	} else if upwardTruncated || depthTruncated {
		truncatedReason = "depth"
	}

	return IssueTreeResponse{
		RootID:          rootIDStr,
		CurrentID:       currentIDStr,
		Nodes:           nodes,
		Truncated:       truncated,
		TruncatedReason: truncatedReason,
		MaxDepth:        maxDepth,
	}, nil
}

func ensureAncestorPathIncluded(
	rows []db.ListIssueSubtreeRow,
	ancestors []db.ListIssueAncestorsRow,
	maxNodes int,
) []db.ListIssueSubtreeRow {
	ancestorIDs := make(map[pgtype.UUID]struct{}, len(ancestors))
	for _, a := range ancestors {
		ancestorIDs[a.ID] = struct{}{}
	}
	present := make(map[pgtype.UUID]struct{}, len(rows))
	for _, r := range rows {
		present[r.ID] = struct{}{}
	}
	rootDepth := ancestors[0].Depth
	var missing []db.ListIssueSubtreeRow
	for _, a := range ancestors {
		if _, ok := present[a.ID]; ok {
			continue
		}
		missing = append(missing, db.ListIssueSubtreeRow{
			ID:            a.ID,
			WorkspaceID:   a.WorkspaceID,
			Number:        a.Number,
			Title:         a.Title,
			Status:        a.Status,
			Priority:      a.Priority,
			AssigneeType:  a.AssigneeType,
			AssigneeID:    a.AssigneeID,
			ParentIssueID: a.ParentIssueID,
			ProjectID:     a.ProjectID,
			Stage:         a.Stage,
			Depth:         rootDepth - a.Depth,
		})
	}
	if len(missing) == 0 {
		return rows
	}

	// Trim non-ancestor tail rows (deepest BFS leaves) to stay within maxNodes.
	toDrop := max(0, len(rows)+len(missing)-maxNodes)
	if toDrop > 0 {
		trimmed := make([]db.ListIssueSubtreeRow, 0, len(rows))
		dropped := 0
		keepFlags := make([]bool, len(rows))
		for i := len(rows) - 1; i >= 0; i-- {
			if _, isAnc := ancestorIDs[rows[i].ID]; !isAnc && dropped < toDrop {
				dropped++
				continue
			}
			keepFlags[i] = true
		}
		for i, keep := range keepFlags {
			if keep {
				trimmed = append(trimmed, rows[i])
			}
		}
		rows = trimmed
	}
	return append(rows, missing...)
}
