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

// issueTreeRow is one issue of the tree as read from the database.
type issueTreeRow = db.ListIssueTreeLevelRow

// issueTreeAfterAncestorsHook is nil in production; tests set it to change the
// tree between the upward and the downward walk.
var issueTreeAfterAncestorsHook func(ctx context.Context)

func (h *Handler) buildIssueTree(
	ctx context.Context,
	issue db.Issue,
	hidden projectaccess.Hidden,
	maxDepth int32,
	maxNodes int,
) (IssueTreeResponse, error) {
	walk, err := h.walkIssueTree(ctx, issue, hidden, maxDepth, maxNodes)
	if err != nil {
		return IssueTreeResponse{}, err
	}
	rows := walk.rows
	if walk.nodeCapTruncated {
		// The cut level may hold the current issue or one of its ancestors.
		rows = ensureAncestorPathIncluded(rows, walk.ancestors, maxNodes)
	}

	rootIDStr := uuidToString(walk.ancestors[0].ID)
	currentIDStr := uuidToString(issue.ID)
	prefix := h.getIssuePrefix(ctx, issue.WorkspaceID)
	statusResolver := issuestatus.NewResolver(issue.WorkspaceID)

	keptIDs := make(map[string]struct{}, len(rows))
	nodes := make([]IssueTreeNodeResponse, 0, len(rows))
	for _, row := range rows {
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

	truncatedReason := ""
	if walk.nodeCapTruncated {
		truncatedReason = "nodes"
	} else if walk.depthTruncated {
		truncatedReason = "depth"
	}

	return IssueTreeResponse{
		RootID:          rootIDStr,
		CurrentID:       currentIDStr,
		Nodes:           nodes,
		Truncated:       truncatedReason != "",
		TruncatedReason: truncatedReason,
		MaxDepth:        maxDepth,
	}, nil
}

type issueTreeWalk struct {
	// ancestors runs from the visible root (first) down to the current issue.
	ancestors []db.ListIssueAncestorsRow
	// rows lists the root's subtree breadth first, siblings in stage order.
	rows             []issueTreeRow
	depthTruncated   bool
	nodeCapTruncated bool
}

// walkIssueTree reads the current issue's ancestor chain and then the visible
// root's subtree, one level per query with the remaining node budget, so a
// wide level stops the walk instead of the database expanding every level
// below it. Both walks run in one REPEATABLE READ snapshot: a reparent
// committed between them must not let the downward walk start from a parent
// the current issue has just left and return a tree without it.
func (h *Handler) walkIssueTree(
	ctx context.Context,
	issue db.Issue,
	hidden projectaccess.Hidden,
	maxDepth int32,
	maxNodes int,
) (issueTreeWalk, error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return issueTreeWalk{}, err
	}
	// Read-only: rolling back releases the snapshot like a commit would. A
	// fresh context lets the connection go back clean after a cancellation.
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY"); err != nil {
		return issueTreeWalk{}, err
	}
	q := h.Queries.WithTx(tx)

	ancestors, err := q.ListIssueAncestors(ctx, db.ListIssueAncestorsParams{
		IssueID:          issue.ID,
		WorkspaceID:      issue.WorkspaceID,
		MaxDepth:         maxDepth + 1,
		HiddenProjectIds: hidden.Param(),
	})
	if err != nil {
		return issueTreeWalk{}, err
	}
	walk := issueTreeWalk{}
	if len(ancestors) > 0 && ancestors[0].Depth > maxDepth {
		walk.depthTruncated = true
		ancestors = ancestors[1:]
	}
	if len(ancestors) == 0 {
		return issueTreeWalk{}, errIssueTreeNotFound
	}
	walk.ancestors = ancestors
	if hook := issueTreeAfterAncestorsHook; hook != nil {
		hook(ctx)
	}

	root := issueTreeRowFromAncestor(ancestors[0])
	walk.rows = []issueTreeRow{root}
	visited := map[pgtype.UUID]struct{}{root.ID: {}}
	frontier := []pgtype.UUID{root.ID}
	for depth := int32(1); len(frontier) > 0; depth++ {
		// One row past the budget tells a full level from a cut one; past
		// maxDepth one row tells whether the tree goes deeper.
		limit := maxNodes - len(walk.rows) + 1
		if depth > maxDepth {
			limit = 1
		}
		level, err := q.ListIssueTreeLevel(ctx, db.ListIssueTreeLevelParams{
			WorkspaceID:      issue.WorkspaceID,
			ParentIds:        frontier,
			HiddenProjectIds: hidden.Param(),
			RowLimit:         int32(limit),
		})
		if err != nil {
			return issueTreeWalk{}, err
		}
		if depth > maxDepth {
			walk.depthTruncated = walk.depthTruncated || len(level) > 0
			break
		}
		next := make([]pgtype.UUID, 0, len(level))
		for _, row := range level {
			if _, seen := visited[row.ID]; seen {
				continue // parent_issue_id cycle
			}
			if len(walk.rows) >= maxNodes {
				walk.nodeCapTruncated = true
				break
			}
			visited[row.ID] = struct{}{}
			walk.rows = append(walk.rows, row)
			next = append(next, row.ID)
		}
		if walk.nodeCapTruncated {
			break
		}
		frontier = next
	}
	return walk, nil
}

func issueTreeRowFromAncestor(a db.ListIssueAncestorsRow) issueTreeRow {
	return issueTreeRow{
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
	}
}

// ensureAncestorPathIncluded keeps the path from the root to the current issue
// in the tree when the node cap cut the level it sits on, trimming the last
// (deepest) non-path rows to stay within maxNodes.
func ensureAncestorPathIncluded(
	rows []issueTreeRow,
	ancestors []db.ListIssueAncestorsRow,
	maxNodes int,
) []issueTreeRow {
	ancestorIDs := make(map[pgtype.UUID]struct{}, len(ancestors))
	for _, a := range ancestors {
		ancestorIDs[a.ID] = struct{}{}
	}
	present := make(map[pgtype.UUID]struct{}, len(rows))
	for _, r := range rows {
		present[r.ID] = struct{}{}
	}
	var missing []issueTreeRow
	for _, a := range ancestors {
		if _, ok := present[a.ID]; ok {
			continue
		}
		missing = append(missing, issueTreeRowFromAncestor(a))
	}
	if len(missing) == 0 {
		return rows
	}

	// Trim non-ancestor tail rows (deepest BFS leaves) to stay within maxNodes.
	toDrop := max(0, len(rows)+len(missing)-maxNodes)
	if toDrop > 0 {
		trimmed := make([]issueTreeRow, 0, len(rows))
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
