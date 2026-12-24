package projectaccess

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// RunQuerier is the subset of *db.Queries the run checks read.
type RunQuerier interface {
	RunMayReadProjects(ctx context.Context, arg db.RunMayReadProjectsParams) (bool, error)
}

// RunReads is what a run is about to read. An invalid entry in ProjectIDs is
// content outside any project, which a guest may not see.
type RunReads struct {
	ProjectIDs     []pgtype.UUID
	IssueIDs       []pgtype.UUID
	AutopilotRunID pgtype.UUID
}

// RunMayRead reports whether every principal may see everything in reads.
// Starting a run and delivering it both ask here, so a run that may not be
// delivered is not started either.
func RunMayRead(ctx context.Context, q RunQuerier, workspaceID pgtype.UUID, reads RunReads, principals ...pgtype.UUID) (bool, error) {
	users := make([]pgtype.UUID, 0, len(principals))
	for _, id := range principals {
		if id.Valid {
			users = append(users, id)
		}
	}
	return q.RunMayReadProjects(ctx, db.RunMayReadProjectsParams{
		WorkspaceID:    workspaceID,
		ProjectIds:     append([]pgtype.UUID{}, reads.ProjectIDs...),
		IssueIds:       append([]pgtype.UUID{}, reads.IssueIDs...),
		AutopilotRunID: reads.AutopilotRunID,
		UserIds:        users,
	})
}

// TaskMayBeDelivered asks RunMayRead about a queued run as it stands now.
// preparedProjectID is the project whose context the delivery already carries;
// it differs from the run's own when the issue moved in the meantime. A chat
// run always passes: the claim drops a project its people lost and still
// answers the chat.
func TaskMayBeDelivered(ctx context.Context, q RunQuerier, task db.AgentTaskQueue, agent db.Agent, preparedProjectID pgtype.UUID) (bool, error) {
	if task.ChatSessionID.Valid && !task.IssueID.Valid {
		return true, nil
	}
	refs := refsOf(task)
	reads := RunReads{AutopilotRunID: refs.autopilotRunID}
	if refs.issueID.Valid {
		reads.IssueIDs = append(reads.IssueIDs, refs.issueID)
	}
	for _, id := range []pgtype.UUID{refs.projectID, preparedProjectID} {
		if id.Valid {
			reads.ProjectIDs = append(reads.ProjectIDs, id)
		}
	}
	return RunMayRead(ctx, q, agent.WorkspaceID, reads, RunPrincipals(task, agent.OwnerID)...)
}
