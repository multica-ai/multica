package handler

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

const unreportedRunsPageSize = 50

type unreportedRun struct {
	TaskID      string    `json:"task_id"`
	CompletedAt time.Time `json:"completed_at"`
	Reason      string    `json:"reason"`
}

type unreportedRunsPage struct {
	Runs       []unreportedRun `json:"runs"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

// Describe what is known about the run. Neither a missing usage row nor
// a generic failure proves anything about model calls or the provider.
func unreportedRunReason(status string, reason taskfailure.Reason) string {
	switch status {
	case "cancelled":
		return "cancelled"
	case "completed":
		return "completed"
	case "failed":
		// Only preparation and claim failures that prevent agent launch.
		switch reason {
		case taskfailure.ReasonEnvironmentPrepareFailed, taskfailure.ReasonLocalDirectoryMissing,
			taskfailure.ReasonSkillBundleUnavailable, taskfailure.ReasonRuntimeCLITimeout,
			taskfailure.ReasonInvalidTaskIdentity, taskfailure.ReasonRuntimeAccessDenied:
			return "failed_before_launch"
		}
		return "failed"
	default:
		return "unknown"
	}
}

// GetDashboardUnreportedRuns applies the agent history gate and the same
// attribution, calendar window and plan limit as the leaderboard. Only
// workload metadata visible even on redacted history rows leaves the server.
func (h *Handler) GetDashboardUnreportedRuns(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.workspaceMember(w, r, workspaceID); !ok {
		return
	}
	agent, ok := h.loadAgentForUser(w, r, r.URL.Query().Get("agent_id"))
	if !ok {
		return
	}
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	if !h.canAccessPrivateAgent(r.Context(), agent, actorType, actorID, workspaceID) {
		writeError(w, http.StatusForbidden, "you do not have access to this agent")
		return
	}
	projectID, ok := parseProjectIDParam(w, r)
	if !ok {
		return
	}
	squadScope, squadID, ok := parseSquadScopeParam(w, r)
	if !ok {
		return
	}
	before := pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true}
	beforeID := agent.ID
	if raw := r.URL.Query().Get("before"); raw != "" {
		before, beforeID = parseTranscriptCursor(raw)
		if !before.Valid || !beforeID.Valid {
			writeError(w, http.StatusBadRequest, "invalid before cursor")
			return
		}
	}
	window := h.dashboardCutoff(w, r, workspaceID, h.resolveViewingTZ(r), 1)
	// A hidden project must have the same response as a nonexistent one,
	// including the history-limit header and the paginated response shape.
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}
	if !hidden.CanSeeProject(projectID) {
		writeJSON(w, http.StatusOK, unreportedRunsPage{Runs: []unreportedRun{}})
		return
	}
	rows, err := h.Queries.ListDashboardUnreportedRuns(r.Context(), db.ListDashboardUnreportedRunsParams{
		WorkspaceID: agent.WorkspaceID, AgentID: agent.ID, Since: window.since,
		ProjectID: projectID, SquadScope: squadScope, SquadID: squadID,
		BeforeCompletedAt: before, BeforeID: beforeID, PageLimit: unreportedRunsPageSize + 1,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list unreported runs")
		return
	}
	var page unreportedRunsPage
	if len(rows) > unreportedRunsPageSize {
		rows = rows[:unreportedRunsPageSize]
		last := rows[len(rows)-1]
		page.NextCursor = transcriptCursor(last.CompletedAt.Time, last.ID)
	}
	page.Runs = make([]unreportedRun, len(rows))
	for i, row := range rows {
		page.Runs[i] = unreportedRun{
			TaskID: uuidToString(row.ID), CompletedAt: row.CompletedAt.Time,
			Reason: unreportedRunReason(row.Status, taskfailure.Reason(row.FailureReason.String)),
		}
	}
	writeJSON(w, http.StatusOK, page)
}
