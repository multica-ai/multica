package service

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var ErrAgentsAPIStopMismatch = errors.New("stop report does not match the requested Agents API run")

func TaskAgentsAPIStop(task db.AgentTaskQueue) protocol.AgentsAPIStop {
	var result protocol.AgentsAPIStopReport
	_ = json.Unmarshal(task.Result, &result)
	return result.AgentsAPIStop
}

func (s *TaskService) RequestIssueTaskStop(ctx context.Context, taskID pgtype.UUID, actor TaskCancellationActor) (*db.AgentTaskQueue, error) {
	result, err := s.CancelTaskWithResult(ctx, taskID, CancelTaskOptions{
		ClientSupportsDraftRestore: true,
		CancelledBy:                actor,
		UserInitiated:              true,
		requestAgentsAPIStop:       true,
	})
	if err != nil {
		return nil, err
	}
	return &result.Task, nil
}

func (s *TaskService) ReportAgentsAPIStop(ctx context.Context, taskID pgtype.UUID, report protocol.AgentsAPIStopReport) (*db.AgentTaskQueue, error) {
	result, err := s.CancelTaskWithResult(ctx, taskID, CancelTaskOptions{agentsAPIStopReport: &report})
	if err != nil || !result.Transitioned {
		return nil, err
	}
	return &result.Task, nil
}

// prepareAgentsAPIStop runs under the task lock. A request records its actor
// once and keeps the run active. Only a matching confirmation continues into
// the regular user-cancellation transaction and its terminal side effects.
func prepareAgentsAPIStop(ctx context.Context, q *db.Queries, taskID pgtype.UUID, opts *CancelTaskOptions) (
	task db.AgentTaskQueue, handled, changed bool, err error,
) {
	report := opts.agentsAPIStopReport
	task, err = q.LockAgentsAPIIssueTaskForStop(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		if report != nil {
			return task, false, false, ErrAgentsAPIStopMismatch
		}
		return task, false, false, nil
	}
	if err != nil {
		return task, false, false, err
	}
	current := TaskAgentsAPIStop(task)
	if report == nil {
		if task.Status != "running" {
			return task, false, false, nil
		}
		if current.Pending() {
			return task, true, false, nil
		}
		actor := opts.CancelledBy
		task, err = q.RequestAgentsAPIIssueTaskStop(ctx, db.RequestAgentsAPIIssueTaskStopParams{
			ID: taskID, CancelledByID: actor.ID,
			CancelledByType: pgtype.Text{String: actor.Type, Valid: true},
			CancelledByName: pgtype.Text{String: actor.Name, Valid: actor.Name != ""},
		})
		return task, true, true, err
	}

	if (report.AgentsAPIStop != protocol.AgentsAPIStopUnconfirmed && report.AgentsAPIStop != protocol.AgentsAPIStopConfirmed) ||
		(task.SessionID.Valid && task.SessionID.String != report.SessionID) {
		return task, false, false, ErrAgentsAPIStopMismatch
	}
	if task.Status == "cancelled" && current == protocol.AgentsAPIStopConfirmed {
		return task, true, false, nil
	}
	if task.Status != "running" || !current.Pending() {
		return task, false, false, ErrAgentsAPIStopMismatch
	}
	if current == report.AgentsAPIStop {
		return task, true, false, nil
	}
	task, err = q.RecordAgentsAPIIssueTaskStop(ctx, db.RecordAgentsAPIIssueTaskStopParams{
		ID: taskID, StopState: string(report.AgentsAPIStop),
		SessionID: pgtype.Text{String: report.SessionID, Valid: report.SessionID != ""},
	})
	if err != nil {
		return task, false, false, err
	}
	if report.AgentsAPIStop == protocol.AgentsAPIStopUnconfirmed {
		return task, true, true, nil
	}
	opts.UserInitiated = true
	opts.CancelledBy = TaskCancellationActor{
		Type: task.CancelledByType.String,
		ID:   task.CancelledByID,
		Name: task.CancelledByName.String,
	}
	return task, false, false, nil
}
