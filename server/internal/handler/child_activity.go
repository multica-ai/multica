package handler

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const childActivityLimit = 100

type childActivity struct {
	ID        string          `json:"id"`
	IssueID   string          `json:"issue_id"`
	ActorType string          `json:"actor_type"`
	ActorID   string          `json:"actor_id"`
	Action    string          `json:"action"`
	Details   json.RawMessage `json:"details"`
	CreatedAt string          `json:"created_at"`
}

// ListChildActivity is a separate, member-only read. Child events never take
// a parent's comment slot or participate in thread and handoff classification.
func (h *Handler) ListChildActivity(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUserWithDescription(w, r, chi.URLParam(r, "id"), false)
	if !ok {
		return
	}
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(issue.WorkspaceID))
	if !ok {
		return
	}
	rows, err := h.Queries.ListChildActivity(r.Context(), db.ListChildActivityParams{
		WorkspaceID:      issue.WorkspaceID,
		ParentIssueID:    issue.ID,
		HiddenProjectIds: hidden.Param(),
		ChildLimit:       childActivityLimit,
		EventLimit:       childActivityLimit,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list sub-issue activity")
		return
	}
	events := make([]childActivity, 0, len(rows))
	for _, row := range rows {
		// One run can have two events, even at exactly the same timestamp.
		phase := "1"
		if row.Action == "task_started" {
			phase = "0"
		}
		events = append(events, childActivity{
			ID:        "child:" + uuidToString(row.SourceID) + ":" + phase,
			IssueID:   uuidToString(row.IssueID),
			ActorType: row.ActorType,
			ActorID:   uuidToString(row.ActorID),
			Action:    row.Action,
			Details:   row.Details,
			CreatedAt: row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
		})
	}
	writeJSON(w, http.StatusOK, events)
}
