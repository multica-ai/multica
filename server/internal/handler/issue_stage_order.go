package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// MoveStageSibling only changes presentation. In particular it must not run
// the issue update pipeline (position, activity, blockers and agent wakeups).
func (h *Handler) MoveStageSibling(w http.ResponseWriter, r *http.Request) {
	child, ok := h.loadIssueForUserWithDescription(w, r, chi.URLParam(r, "id"), false)
	if !ok {
		return
	}
	var fields map[string]string
	dec := json.NewDecoder(r.Body)
	if dec.Decode(&fields) != nil || dec.Decode(new(any)) != io.EOF || len(fields) != 1 || (fields["before_id"] == "" && fields["after_id"] == "") {
		writeError(w, http.StatusBadRequest, "provide exactly one of before_id or after_id")
		return
	}
	side := "before_id"
	if fields["after_id"] != "" {
		side = "after_id"
	}
	anchor, ok := parseUUIDOrBadRequest(w, fields[side], side)
	if !ok {
		return
	}
	if anchor == child.ID || !child.ParentIssueID.Valid || !child.Stage.Valid {
		writeError(w, http.StatusBadRequest, "a staged child and a distinct sibling are required")
		return
	}
	ws := uuidToString(child.WorkspaceID)
	hidden, ok := h.requestHiddenProjects(w, r, ws)
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to begin stage move")
		return
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	project, err := q.LockStageOrderParent(ctx, db.LockStageOrderParentParams{WorkspaceID: child.WorkspaceID, ID: child.ParentIssueID})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !hidden.CanSeeProject(project)) {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to lock parent")
		return
	}
	rows, err := q.LockStageSiblings(ctx, db.LockStageSiblingsParams{WorkspaceID: child.WorkspaceID, ParentIssueID: child.ParentIssueID, Stage: child.Stage})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read stage order")
		return
	}
	ids := make([]pgtype.UUID, len(rows))
	from, to := -1, -1
	for i, row := range rows {
		ids[i] = row.ID
		if !hidden.CanSeeProject(row.ProjectID) {
			continue
		}
		switch row.ID {
		case child.ID:
			from = i
		case anchor:
			to = i
		}
	}
	// Missing, hidden and out-of-scope references give the same answer.
	if from < 0 || to < 0 {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	if from < to {
		to--
	}
	if side == "after_id" {
		to++
	}
	if from != to {
		ids = slices.Delete(ids, from, from+1)
		ids = slices.Insert(ids, to, child.ID)
		slots := make([]int32, len(rows))
		for i, row := range rows {
			slots[i] = row.Number
		}
		slices.Sort(slots)
		if err := q.SaveStageOrder(ctx, db.SaveStageOrderParams{Ids: ids, Slots: slots}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save stage order")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit stage order")
		return
	}
	if from != to {
		// Invalidate through the parent's project audience. Never send a
		// sibling ID or its ordinal to readers of a different private project.
		actorType, actorID := h.resolveActor(r, requestUserID(r), ws)
		h.publish(protocol.EventIssueStageOrderChanged, ws, actorType, actorID, map[string]any{"issue_id": uuidToString(child.ParentIssueID)})
	}
	w.WriteHeader(http.StatusNoContent)
}
