package service

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (s *TaskService) createDirectWorkflowHandoffTask(ctx context.Context, issue db.Issue, params db.CreateAgentTaskParams) (db.AgentTaskQueue, bool, error) {
	if s.TxStarter == nil {
		return db.AgentTaskQueue{}, false, errors.New("workflow handoff requires a transaction")
	}
	var task db.AgentTaskQueue
	var reused bool
	err := s.runInTx(ctx, func(q *db.Queries) error {
		now, err := q.LockWorkflowSquadHandoff(ctx, issue.ID)
		if err != nil {
			return err
		}
		current, err := q.GetIssue(ctx, issue.ID)
		if err != nil {
			return err
		}
		if current.Status != issue.Status || current.AssigneeType != issue.AssigneeType ||
			current.AssigneeID != issue.AssigneeID || current.ProjectID != issue.ProjectID {
			return ErrDuplicatePendingTask
		}
		_, err = q.FindDirectWorkflowHandoffRun(ctx, db.FindDirectWorkflowHandoffRunParams{
			IssueID: issue.ID, AgentID: params.AgentID, IssueRevision: issue.Revision,
		})
		if err == nil {
			return ErrDuplicatePendingTask
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		step := pgtype.Text{String: issue.Status, Valid: true}
		id, err := q.FindQueuedDirectWorkflowHandoffRun(ctx, db.FindQueuedDirectWorkflowHandoffRunParams{
			IssueID: issue.ID, AgentID: params.AgentID, HeadSha: params.HeadSha,
		})
		if err == nil {
			task, err = q.RebindQueuedDirectWorkflowHandoffRun(ctx, db.RebindQueuedDirectWorkflowHandoffRunParams{
				ID: id, WorkflowStep: step, IssueRevision: issue.Revision,
			})
		}
		switch {
		case err == nil:
			reused = true
		case errors.Is(err, pgx.ErrNoRows):
			// Keep any dispatched run's binding. A deferred handoff can wait
			// behind an occupied assignment slot until it is claimable.
			params.FireAt = now
			params.WorkflowStep = step
			params.WorkflowHandoffRevision = pgtype.Int8{Int64: issue.Revision, Valid: true}
			task, err = q.CreateAgentTask(ctx, params)
			if err != nil {
				return err
			}
		default:
			return err
		}
		return q.AcknowledgeIssueBlockerRelease(ctx, task.ID)
	})
	return task, reused, err
}
