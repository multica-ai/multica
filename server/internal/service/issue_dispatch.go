package service

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentinvoke"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/dispatch"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// IssueDispatchActor comes from authentication, never the request body.
// UserID is the initiating member, including for a delegated request.
type IssueDispatchActor struct {
	UserID, AgentID, TaskID pgtype.UUID
}

type IssueDispatchBlocked struct{ Reason dispatch.ReasonCode }

func (e *IssueDispatchBlocked) Error() string { return string(e.Reason) }

var (
	ErrDispatchAssignee = errors.New("the agent must be the issue's current direct assignee")
	ErrDispatchIssue    = errors.New("the issue is parked, blocked, closed or changed during dispatch")
)

// DispatchIssue admits one ordinary assignment run. The explicit agent is
// a precondition, never an instruction to reassign or select a squad member.
func (s *TaskService) DispatchIssue(ctx context.Context, issue db.Issue, agentID pgtype.UUID, actor IssueDispatchActor, note string) (db.AgentTaskQueue, db.CreateCommentRow, error) {
	var empty db.AgentTaskQueue
	var comment db.CreateCommentRow
	if s.TxStarter == nil {
		return empty, comment, errors.New("issue dispatch requires a transaction")
	}
	if !agentID.Valid || issue.AssigneeType.String != "agent" || issue.AssigneeID != agentID {
		return empty, comment, ErrDispatchAssignee
	}
	denied := &IssueDispatchBlocked{dispatch.ReasonInvocationNotAllowed}
	if !actor.UserID.Valid || actor.AgentID.Valid != actor.TaskID.Valid {
		return empty, comment, denied
	}
	authorType, authorID := "member", actor.UserID
	if actor.TaskID.Valid {
		// Task-token authentication also admits queued and dispatched rows.
		// Reject them before resolving any connected apps, then recheck
		// the exact caller under lock at admission.
		parent, err := s.Queries.GetAgentTaskStatus(ctx, actor.TaskID)
		if err != nil || parent.Status != "running" || parent.WorkspaceID != issue.WorkspaceID {
			return empty, comment, denied
		}
		authorType, authorID = "agent", actor.AgentID
	}
	allowed := func(q *db.Queries, agent db.Agent) bool {
		return agentinvoke.Allowed(ctx, q, agent, authorType, util.UUIDToString(authorID), util.UUIDToString(actor.UserID), util.UUIDToString(issue.WorkspaceID))
	}
	// Prepare connected apps outside row locks, only for an authorized caller.
	agent, err := s.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: agentID, WorkspaceID: issue.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !allowed(s.Queries, agent)) {
		return empty, comment, denied
	}
	if err != nil {
		return empty, comment, err
	}
	if err := s.guardRunProjectAccess(ctx, issue, agent, actor.UserID, actor.UserID); err != nil {
		return empty, comment, err
	}
	overlay, err := s.buildRuntimeMCPOverlay(ctx, actor.UserID, agent)
	if err != nil {
		return empty, comment, err
	}

	attr := attribution.ClassifyDirect(attribution.DirectFacts{IssueID: issue.ID, ActorUserID: actor.UserID})
	task, err := s.createIssueTaskWithBlockerRelease(ctx, OriginDerived, func(q *db.Queries) (db.AgentTaskQueue, error) {
		// Stabilize the binding first, then serialize competing admissions on
		// the issue before reading its current step and all pending slots.
		current, err := q.LockAgentForAutopilotAssignment(ctx, db.LockAgentForAutopilotAssignmentParams{ID: agentID, WorkspaceID: issue.WorkspaceID})
		if err != nil {
			return empty, err
		}
		if _, err := q.LockIssueForWrite(ctx, db.LockIssueForWriteParams{ID: issue.ID, WorkspaceID: issue.WorkspaceID}); err != nil {
			return empty, err
		}
		if actor.TaskID.Valid {
			parent, err := q.LockIssueDispatchCaller(ctx, db.LockIssueDispatchCallerParams{
				TaskID: actor.TaskID, AgentID: actor.AgentID, WorkspaceID: issue.WorkspaceID,
			})
			if err != nil || parent.OriginatorUserID != actor.UserID {
				return empty, denied
			}
			attr = attribution.ClassifyActingRun(attribution.ActingRunFacts{
				IssueID:     issue.ID,
				TaskID:      actor.TaskID,
				Originator:  parent.OriginatorUserID,
				Accountable: parent.AccountableUserID,
			})
			attr.ActingTaskID = actor.TaskID
		}
		if !allowed(q, current) {
			return empty, denied
		}
		if current.OwnerID != agent.OwnerID || current.RuntimeID != agent.RuntimeID || !current.UpdatedAt.Time.Equal(agent.UpdatedAt.Time) {
			return empty, &IssueDispatchBlocked{dispatch.ReasonTargetUnavailable}
		}
		if current.RuntimeID.Valid {
			_, err = q.LockIssueDispatchRuntime(ctx, db.LockIssueDispatchRuntimeParams{
				RuntimeID: current.RuntimeID, WorkspaceID: issue.WorkspaceID,
			})
			if errors.Is(err, pgx.ErrNoRows) || IsLockNotAvailable(err) {
				return empty, &IssueDispatchBlocked{dispatch.ReasonTargetUnavailable}
			}
			if err != nil {
				return empty, err
			}
		}
		lookup := s.runtimeLookup()
		lookup.Queries = q
		verdict, err := AgentReadiness(ctx, lookup, current)
		if err != nil {
			return empty, err
		}
		if !verdict.Ready() {
			return empty, &IssueDispatchBlocked{verdict.Reason}
		}
		locked, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: issue.ID, WorkspaceID: issue.WorkspaceID})
		if err != nil {
			return empty, err
		}
		if locked.AssigneeType != issue.AssigneeType || locked.AssigneeID != agentID {
			return empty, ErrDispatchAssignee
		}
		if locked.ProjectID != issue.ProjectID || locked.Status != issue.Status || locked.Stage != issue.Stage || locked.ParentIssueID != issue.ParentIssueID {
			return empty, ErrDispatchIssue
		}
		if err := guardRunProjectsAccess(ctx, q, locked.WorkspaceID, current, attr.UserID, attr.AccountableUserID, locked.ProjectID); err != nil {
			return empty, err
		}
		if err := guardIssueNotInTriage(ctx, q, issue.ID, OriginDerived); err != nil {
			return empty, err
		}
		status, err := issuestatus.Resolve(ctx, q, locked.WorkspaceID, locked.Status)
		if err != nil {
			return empty, err
		}
		if status.Category == issuestatus.CategoryDone || status.Category == issuestatus.CategoryClosed || issuestatus.ParksAgent(status) || locked.Status == issuestatus.Blocked {
			return empty, ErrDispatchIssue
		}
		busy, err := q.IssueDispatchBusy(ctx, db.IssueDispatchBusyParams{IssueID: issue.ID, AgentID: agentID})
		if err != nil {
			return empty, err
		}
		if busy {
			return empty, ErrDuplicatePendingTask
		}
		head, err := commentDeliveryReviewHead(ctx, q, issue.ID)
		if err != nil {
			return empty, err
		}
		if note != "" {
			comment, err = q.CreateComment(ctx, db.CreateCommentParams{
				ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, IssueID: issue.ID,
				AuthorType: authorType, AuthorID: authorID, SourceTaskID: actor.TaskID,
				Type: "comment", Content: note,
			})
			if err != nil {
				return empty, err
			}
			attr.EvidenceKind, attr.EvidenceRefID = attribution.EvidenceComment, comment.ID
		}
		// Read the trigger summary on the same connection as the new note.
		txService := TaskService{Queries: q}
		params := txService.assigneeTaskParams(ctx, locked, current, attr, overlay, comment.ID, head)
		created, err := q.CreateAgentTask(ctx, params)
		if err != nil {
			return empty, err
		}
		if created.ID != params.ID || created.Status != "queued" || created.AgentID != agentID || created.IssueID != issue.ID {
			return empty, ErrDispatchIssue
		}
		return created, nil
	})
	if err != nil {
		if isDuplicatePendingTaskErr(err) {
			err = ErrDuplicatePendingTask
		}
		return empty, db.CreateCommentRow{}, err
	}
	s.RecordHumanDelegation(ctx, attr)
	s.releaseOwnRun(ctx, attr, task)
	s.publishQueuedIssueTask(ctx, task)
	return task, comment, nil
}
