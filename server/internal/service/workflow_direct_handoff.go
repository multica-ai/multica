package service

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (s *TaskService) createDirectWorkflowHandoffTask(ctx context.Context, issue db.Issue, params db.CreateAgentTaskParams, actorUserID pgtype.UUID) (db.AgentTaskQueue, bool, error) {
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
		if _, err := q.LockAgentForTaskEnqueue(ctx, params.AgentID); err != nil {
			return err
		}
		current, err := q.LockIssueForWorkflowHandoff(ctx, issue.ID)
		if err != nil {
			return err
		}
		entryRevision, err := q.GetIssueWorkflowEntryRevision(ctx, issue.ID)
		if err != nil {
			return err
		}
		if entryRevision > issue.Revision || current.Status != issue.Status || current.AssigneeType != issue.AssigneeType ||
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
			id, err = q.RebindQueuedDirectWorkflowHandoffRun(ctx, db.RebindQueuedDirectWorkflowHandoffRunParams{
				ID: id, WorkflowStep: step, IssueRevision: issue.Revision,
				ActorID: actorUserID,
			})
		}
		switch {
		case err == nil:
			task, err = q.GetAgentTask(ctx, id)
			if err != nil {
				return err
			}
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

// RestoreDirectWorkflowHandoff replays the independent workflow assignment
// after its comment-backed run is cancelled. Recompute assignment attribution
// and runtime context through ordinary admission, without the withdrawn input.
func (s *TaskService) RestoreDirectWorkflowHandoff(ctx context.Context, issue db.Issue, cancelled db.AgentTaskQueue) error {
	var handoff struct {
		Revision *int64      `json:"workflow_handoff_revision"`
		ActorID  pgtype.UUID `json:"workflow_handoff_actor_id"`
	}
	if !cancelled.TriggerCommentID.Valid || cancelled.SquadID.Valid ||
		json.Unmarshal(cancelled.Context, &handoff) != nil || handoff.Revision == nil ||
		issue.AssigneeType.String != "agent" || issue.AssigneeID != cancelled.AgentID {
		return nil
	}
	issue.Revision = *handoff.Revision
	issue.Status = cancelled.WorkflowStep.String
	_, err := s.EnqueueTaskForIssueWithHandoff(ctx, issue, cancelled.HandoffNote.String, handoff.ActorID, true)
	if errors.Is(err, ErrDuplicatePendingTask) {
		return nil
	}
	return err
}
