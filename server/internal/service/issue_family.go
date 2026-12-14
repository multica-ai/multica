package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/eventcontract"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A child assigned to an agent is always its own execution, even when the
// agent leads a squad or inherits squad usage attribution. On the parent an
// assignment or wakeup of the direct assignee can also be orchestration.
func orchestrationRun(run db.ListIssueFamilyRunsRow) bool {
	if !run.AssigneeID.Valid {
		return false
	}
	switch run.AssigneeType.String {
	case "squad":
		return run.IsLeaderTask && run.SquadID == run.AssigneeID
	case "agent":
		return !run.ParentIssueID.Valid && run.AgentID == run.AssigneeID &&
			!run.IsLeaderTask && (run.Wakeup || !run.TriggerCommentID.Valid)
	}
	return false
}

type familyQueue interface {
	LockIssueRunFamily(context.Context, db.LockIssueRunFamilyParams) error
	ListIssueFamilyRuns(context.Context, db.ListIssueFamilyRunsParams) ([]db.ListIssueFamilyRunsRow, error)
	PromoteFamilyTask(context.Context, pgtype.UUID) (db.AgentTaskQueue, error)
}

type stagePromoterKey struct{}

// WithStagePromoter identifies the run moving a staged child out of backlog.
// Admission checks its current role and status under the family lock.
func WithStagePromoter(ctx context.Context, taskID pgtype.UUID) context.Context {
	return context.WithValue(ctx, stagePromoterKey{}, taskID)
}

func activeOrchestrator(ctx context.Context, q familyQueue, issue db.Issue, agentID, promoterID pgtype.UUID) (db.ListIssueFamilyRunsRow, error) {
	root := issue.ID
	if issue.ParentIssueID.Valid {
		root = issue.ParentIssueID
	}
	if err := q.LockIssueRunFamily(ctx, db.LockIssueRunFamilyParams{RootID: root, AgentID: agentID}); err != nil {
		return db.ListIssueFamilyRunsRow{}, err
	}
	runs, err := q.ListIssueFamilyRuns(ctx, db.ListIssueFamilyRunsParams{WorkspaceID: issue.WorkspaceID, RootID: root, AgentID: agentID})
	if err != nil {
		return db.ListIssueFamilyRunsRow{}, err
	}
	for _, run := range runs {
		// A parent wakeup starts the next stage by promoting its children.
		// Joining that work back into the promoting run would swallow it.
		if run.ID == promoterID && run.IssueID == issue.ParentIssueID && run.Status == "running" &&
			run.Wakeup && run.IsLeaderTask && run.SquadID == issue.AssigneeID {
			continue
		}
		if run.IssueID != issue.ID && orchestrationRun(run) {
			return run, nil
		}
	}
	return db.ListIssueFamilyRunsRow{}, nil
}

type familyWait struct {
	TaskID pgtype.UUID `json:"family_wait_for"`
	Steer  string      `json:"family_steer,omitempty"`
}

// Called after same-issue routing, in the transaction that inserts the task.
// Keep the original task as a durable fallback until the daemon confirms
// delivery. Another person's run or another project's turn can only defer.
func planFamilyWait(ctx context.Context, q familyQueue, issue db.Issue, trigger db.ListIssueFamilyRunsRow, fresh bool) ([]byte, error) {
	trigger.AssigneeType, trigger.AssigneeID, trigger.ParentIssueID = issue.AssigneeType, issue.AssigneeID, issue.ParentIssueID
	if !orchestrationRun(trigger) {
		return nil, nil
	}
	var promoterID pgtype.UUID
	if issue.ParentIssueID.Valid && issue.Stage.Valid && trigger.IsLeaderTask && !trigger.Wakeup && !trigger.TriggerCommentID.Valid {
		promoterID, _ = ctx.Value(stagePromoterKey{}).(pgtype.UUID)
	}
	target, err := activeOrchestrator(ctx, q, issue, trigger.AgentID, promoterID)
	if err != nil || !target.ID.Valid {
		return nil, err
	}
	wait := familyWait{TaskID: target.ID}
	if !fresh && target.Status == "running" && target.CanSteer && target.ProjectID == issue.ProjectID &&
		trigger.OriginatorUserID.Valid && trigger.OriginatorUserID == target.OriginatorUserID {
		wait.Steer = "pending"
	}
	return json.Marshal(wait)
}

func createIssueAgentTask(ctx context.Context, q *db.Queries, issue db.Issue, p db.CreateAgentTaskParams) (db.AgentTaskQueue, error) {
	wait, err := planFamilyWait(ctx, q, issue, db.ListIssueFamilyRunsRow{
		AgentID: p.AgentID, SquadID: p.SquadID, IsLeaderTask: p.IsLeaderTask.Bool,
		OriginatorUserID: p.OriginatorUserID, TriggerCommentID: p.TriggerCommentID,
	}, p.ForceFreshSession.Bool || p.WorkflowHandoffRevision.Valid)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	if wait != nil {
		p.FamilyWait = wait
		p.FireAt = pgtype.Timestamptz{}
	}
	return q.CreateAgentTask(ctx, p)
}

func createIssueWakeupTask(ctx context.Context, q *db.Queries, issue db.Issue, p db.CreateWakeupTaskParams) (db.AgentTaskQueue, error) {
	wait, err := planFamilyWait(ctx, q, issue, db.ListIssueFamilyRunsRow{
		AgentID: p.AgentID, SquadID: p.SquadID, IsLeaderTask: p.IsLeaderTask.Bool,
		OriginatorUserID: p.OriginatorUserID, Wakeup: true,
	}, false)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	p.FamilyWait = wait
	return q.CreateWakeupTask(ctx, p)
}

func (s *TaskService) publishIssueTask(ctx context.Context, issue db.Issue, task db.AgentTaskQueue) {
	if task.Status == "deferred" {
		// The status insert also captures task.deferred for issue wakeup rules.
		s.publishTaskEvent(eventcontract.EventTaskDeferred, util.UUIDToString(issue.WorkspaceID), task)
		var wait familyWait
		if json.Unmarshal(task.Context, &wait) == nil && wait.Steer == "pending" && s.SignalTaskSupplement != nil {
			s.SignalTaskSupplement(ctx, task.RuntimeID, wait.TaskID)
		}
		return
	}
	s.broadcastTaskEvent(ctx, protocol.EventTaskQueued, task)
	s.NotifyTaskEnqueued(ctx, task)
}

// Terminal notifications wake the runtime's claim loop. Recheck under the
// admission lock: another sibling may have taken the family since the original
// blocker finished. The normal pending-slot constraint still applies.
func promoteFamilyTask(ctx context.Context, q familyQueue, row db.ListReadyFamilyTasksRow) (db.AgentTaskQueue, error) {
	issue := db.Issue{ID: row.IssueID, WorkspaceID: row.WorkspaceID, ParentIssueID: row.ParentIssueID}
	active, err := activeOrchestrator(ctx, q, issue, row.AgentID, pgtype.UUID{})
	if err != nil || active.ID.Valid {
		return db.AgentTaskQueue{}, err
	}
	return q.PromoteFamilyTask(ctx, row.ID)
}

func (s *TaskService) promoteFamilyTasks(ctx context.Context, runtimeIDs []pgtype.UUID) error {
	ready, err := s.Queries.ListReadyFamilyTasks(ctx, runtimeIDs)
	if err != nil {
		return fmt.Errorf("list deferred orchestration tasks: %w", err)
	}
	for _, row := range ready {
		var task db.AgentTaskQueue
		err := s.runInTx(ctx, func(q *db.Queries) error {
			var err error
			task, err = promoteFamilyTask(ctx, q, row)
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) || isDuplicatePendingTaskErr(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("promote deferred orchestration task: %w", err)
		}
		if task.ID.Valid {
			s.broadcastTaskEvent(ctx, protocol.EventTaskQueued, task)
			s.NotifyTaskEnqueued(ctx, task)
		}
	}
	return nil
}

// ClaimFamilySteer uses the same wakeup authorization check as a normal
// claim. A withdrawn rule must not reach a live run through its supplement.
func (s *TaskService) ClaimFamilySteer(ctx context.Context, taskID pgtype.UUID) (db.ClaimFamilySteerRow, error) {
	row, err := s.Queries.ClaimFamilySteer(ctx, taskID)
	if err != nil || row.WakeupID == "" {
		return row, err
	}
	source, err := s.Queries.GetAgentTask(ctx, row.ID)
	if err != nil {
		return db.ClaimFamilySteerRow{}, err
	}
	if err := (&IssueWakeupService{Tasks: s}).CheckClaim(ctx, source); err != nil {
		if errors.Is(err, ErrWakeupForbidden) {
			err = pgx.ErrNoRows
		}
		return db.ClaimFamilySteerRow{}, err
	}
	return row, nil
}

// FamilySteerContent keeps the original issue distinct from the running
// task's own issue. A wakeup's handoff note already includes its evidence.
func FamilySteerContent(row db.ClaimFamilySteerRow) string {
	origin := fmt.Sprintf("Orchestration trigger from %s (%s) %q", IssueIdentifier(row.IssuePrefix, row.Number), util.UUIDToString(row.IssueID), row.Title)
	switch {
	case row.WakeupID != "":
		return origin + "\nWakeup " + row.WakeupID + "\n" + row.HandoffNote.String
	case row.CommentID.Valid:
		return origin + "\nComment " + util.UUIDToString(row.CommentID) + "\n" + row.Content
	default:
		return origin + "\nAssignment. Read the originating issue before continuing.\n" + row.HandoffNote.String
	}
}

func familyJoinDetails(host, source db.AgentTaskQueue) map[string]any {
	origin := util.UUIDToString(source.IssueID)
	details := map[string]any{
		"outcome": wakeupOutcomeMerged, "task_id": util.UUIDToString(host.ID),
		"issue_id": origin, "source_task_id": util.UUIDToString(source.ID),
		"target_issue_id": util.UUIDToString(host.IssueID), "agent_id": util.UUIDToString(host.AgentID),
		"note": "Orchestration trigger from issue " + origin + " joined this run.",
	}
	if source.TriggerCommentID.Valid {
		details["comment_id"] = util.UUIDToString(source.TriggerCommentID)
	}
	if source.TriggerEvidenceKind.String == "issue_wakeup" {
		details["wakeup_id"] = util.UUIDToString(source.TriggerEvidenceRefID)
	}
	return details
}

// AckFamilySteer retires only a delivered fallback. A failed or missing ack
// leaves all original inputs on the source issue for the next claim.
func (s *TaskService) AckFamilySteer(ctx context.Context, host db.AgentTaskQueue, id pgtype.UUID, delivered bool) error {
	var source db.AgentTaskQueue
	var details map[string]any
	err := s.runInTx(ctx, func(q *db.Queries) error {
		var err error
		source, err = q.AckFamilySteer(ctx, db.AckFamilySteerParams{ID: id, TaskID: host.ID, Delivered: delivered})
		if err != nil || !delivered {
			return err
		}
		if err := SettleTerminalTaskState(ctx, q, source); err != nil {
			return err
		}
		details = familyJoinDetails(host, source)
		entry, err := json.Marshal(details)
		if err != nil {
			return err
		}
		return q.RecordFamilyJoin(ctx, db.RecordFamilyJoinParams{TaskID: host.ID, Entry: entry})
	})
	if err == nil && delivered {
		s.broadcastTaskEvent(ctx, protocol.EventTaskCoalesced, host, map[string]any{"family_joined": details})
		s.broadcastTaskEvent(ctx, protocol.EventTaskCancelled, source, map[string]any{"joined_task_id": util.UUIDToString(host.ID)})
	}
	return err
}
