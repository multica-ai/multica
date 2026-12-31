package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ErrProjectAccessDenied refuses a run that would read content its human
// (originator, else accountable user) or its agent's owner cannot see: a
// private project (MUL-8472) without them, or for a guest (MUL-9420) anything
// outside its projects. An agent has no project access of its own.
var ErrProjectAccessDenied = errors.New("the run's member or the agent's owner cannot access this project")

// guardRunProjectAccess is the enqueue-time check behind ErrProjectAccessDenied
// for a run on an existing issue.
func (s *TaskService) guardRunProjectAccess(ctx context.Context, issue db.Issue, agent db.Agent, originatorUserID, accountableUserID pgtype.UUID) error {
	return guardRunProjectsAccess(ctx, s.Queries, issue.WorkspaceID, agent, originatorUserID, accountableUserID, issue.ProjectID)
}

// guardQuickCreateProjectAccess covers a quick-create run, which has no issue
// yet but is handed the target project's context and, for a sub-issue, its
// parent. Both the chosen project and the parent's project are checked.
func (s *TaskService) guardQuickCreateProjectAccess(ctx context.Context, workspaceID pgtype.UUID, agent db.Agent, requesterID, accountableUserID, projectID, parentIssueID pgtype.UUID) error {
	var reads projectaccess.RunReads
	if projectID.Valid {
		reads.ProjectIDs = []pgtype.UUID{projectID}
	}
	if parentIssueID.Valid {
		reads.IssueIDs = []pgtype.UUID{parentIssueID}
	}
	return guardRunReads(ctx, s.Queries, workspaceID, agent, requesterID, accountableUserID, reads)
}

// guardRunProjectsAccess refuses the run when its human or the agent's owner
// may not see one of projectIDs. An invalid id is an issue outside any project.
func guardRunProjectsAccess(ctx context.Context, q *db.Queries, workspaceID pgtype.UUID, agent db.Agent, originatorUserID, accountableUserID pgtype.UUID, projectIDs ...pgtype.UUID) error {
	return guardRunReads(ctx, q, workspaceID, agent, originatorUserID, accountableUserID, projectaccess.RunReads{ProjectIDs: projectIDs})
}

// guardRunReads asks the same question delivery asks again
// (projectaccess.TaskMayBeDelivered).
func guardRunReads(ctx context.Context, q *db.Queries, workspaceID pgtype.UUID, agent db.Agent, originatorUserID, accountableUserID pgtype.UUID, reads projectaccess.RunReads) error {
	human := originatorUserID
	if !human.Valid {
		human = accountableUserID
	}
	allowed, err := projectaccess.RunMayRead(ctx, q, workspaceID, reads, human, agent.OwnerID)
	if err != nil {
		return fmt.Errorf("resolve project access: %w", err)
	}
	if !allowed {
		slog.Info("task enqueue refused: project access", "agent_id", util.UUIDToString(agent.ID))
		return ErrProjectAccessDenied
	}
	return nil
}
