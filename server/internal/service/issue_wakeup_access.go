package service

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentinvoke"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A platform rule's run acts for the person behind the issue (childDoneRunAs),
// not for whoever satisfied the rule. So a rule only starts its agent when the
// people whose change satisfied it may run that agent themselves, under the
// policy every other trigger uses (agentinvoke.Allowed). When they may not,
// the change is recorded as seen and the person the run would have acted for
// is told, so the issue does not wait unnoticed (MUL-12099).

// wakeCause is who made a change a platform rule reacts to, as the database
// triggers record it from the writing transaction.
type wakeCause struct {
	ActorType    string `json:"actor_type"`
	ActorID      string `json:"actor_id"`
	SourceTaskID string `json:"source_task_id"`
	// IssueID is the changed issue. A change nobody made directly, such as a
	// merged pull request, is judged by the people behind that issue.
	IssueID string `json:"issue_id"`
}

// person reports whether a member or an agent run made the change.
func (c wakeCause) person() bool {
	return c.SourceTaskID != "" || c.ActorType == "member" || c.ActorType == "agent"
}

// mayWake reports whether everyone whose change satisfied the rule may run the
// agent. It fails closed when nobody is on record.
//
// A sub-issue rule is judged by the newest change that can close a stage or,
// when it waits for delivery, finish a round. When
// this pass carries none, someone changed the parent instead (moving it out of
// a parked status, say), and they are the ones who count. A dependency rule is
// judged by whoever ended the wait and by anyone who changed the issue since.
func (s *IssueWakeupService) mayWake(ctx context.Context, q *db.Queries, w db.IssueWakeup, agent db.Agent, hints conditionHints) (bool, error) {
	causes := hints.people
	if w.SystemRule.String == SystemRuleBlockersDone {
		var condition struct {
			ReleasedBy *wakeCause `json:"released_by"`
		}
		_ = json.Unmarshal(w.Condition, &condition)
		if condition.ReleasedBy != nil {
			causes = append(causes, *condition.ReleasedBy)
		}
	} else if delivery := readsDelivery(w); hints.closing || delivery && len(hints.events) > 0 || len(causes) == 0 {
		kinds := []string{"closed", "detached", "restaged"}
		if delivery {
			kinds = append(kinds, "changed", "ran")
		}
		last, err := q.GetLastChildEvent(ctx, db.GetLastChildEventParams{ParentID: w.IssueID, Kinds: kinds})
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		causes = []wakeCause{{
			ActorType: last.ActorType.String, ActorID: util.UUIDToString(last.ActorID),
			SourceTaskID: util.UUIDToString(last.SourceTaskID), IssueID: util.UUIDToString(last.ChildID),
		}}
	}
	for _, cause := range causes {
		allowed, err := s.causeMayInvoke(ctx, q, agent, cause)
		if err != nil || !allowed {
			return false, err
		}
	}
	return len(causes) > 0, nil
}

func (s *IssueWakeupService) causeMayInvoke(ctx context.Context, q *db.Queries, agent db.Agent, cause wakeCause) (bool, error) {
	workspaceID := util.UUIDToString(agent.WorkspaceID)
	switch {
	case cause.ActorType == "member":
		return agentinvoke.Allowed(ctx, q, agent, "member", cause.ActorID, "", workspaceID), nil
	case cause.person():
		originator := ""
		if taskID, err := util.ParseUUID(cause.SourceTaskID); err == nil {
			task, err := q.GetAgentTask(ctx, taskID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return false, err
			}
			if err == nil {
				if !task.OriginatorUserID.Valid && task.AgentID == agent.ID {
					// The agent's own run, started without a person: it is
					// already running, so it needs nobody else's permission.
					return true, nil
				}
				originator = util.UUIDToString(task.OriginatorUserID)
			}
		}
		return agentinvoke.Allowed(ctx, q, agent, "agent", cause.ActorID, originator, workspaceID), nil
	}
	// The platform made the change. Judge the people behind the issue: whoever
	// caused it to exist, and whoever linked the pull requests that close it.
	originator := ""
	if issueID, err := util.ParseUUID(cause.IssueID); err == nil {
		issue, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: issueID, WorkspaceID: agent.WorkspaceID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
		if err == nil {
			attr := attributionForIssueTaskWithQueries(ctx, q, issue, pgtype.UUID{}, attribution.SourceDelegation, pgtype.UUID{})
			originator = util.UUIDToString(attr.UserID)
			linkers, err := q.ListIssuePullRequestLinkers(ctx, issue.ID)
			if err != nil {
				return false, err
			}
			for _, linker := range linkers {
				by := wakeCause{ActorType: "member", ActorID: util.UUIDToString(linker.LinkerID)}
				if linker.ByAgent {
					if linker.LinkerID == agent.ID {
						// Whoever started that run could run this agent.
						continue
					}
					by.ActorType = "agent"
				}
				if allowed, err := s.causeMayInvoke(ctx, q, agent, by); err != nil || !allowed {
					return false, err
				}
			}
		}
	}
	return agentinvoke.Allowed(ctx, q, agent, "system", "", originator, workspaceID), nil
}

// wakeResponsible is who to tell when a rule did not start its agent: the
// person the run would have acted for or, when they may not run the agent
// either, the agent's owner. It is empty when the issue's private project is
// closed to them; no run could start there anyway.
func (s *IssueWakeupService) wakeResponsible(ctx context.Context, q *db.Queries, issue db.Issue, agent db.Agent) (pgtype.UUID, error) {
	person := agent.OwnerID
	runAs, err := childDoneRunAs(ctx, q, issue, agent)
	if err != nil && !errors.Is(err, ErrAttributionFailClosed) {
		return pgtype.UUID{}, err
	}
	if err == nil {
		behind := runAs.UserID
		if !behind.Valid {
			behind = runAs.AccountableUserID
		}
		if agentinvoke.Allowed(ctx, q, agent, "member", util.UUIDToString(behind), "", util.UUIDToString(agent.WorkspaceID)) {
			person = behind
		}
	}
	if err = guardRunProjectsAccess(ctx, q, issue.WorkspaceID, agent, person, person, issue.ProjectID); err != nil {
		if errors.Is(err, ErrProjectAccessDenied) {
			return pgtype.UUID{}, nil
		}
		return pgtype.UUID{}, err
	}
	return person, nil
}

// withPermittedInstruction drops an instruction whose author may not run the
// agent that would receive it, so the run gets the default one. The author is
// checked when they save it too, but the issue can change hands afterwards.
// Instructions saved before authors were recorded have none and stay.
func withPermittedInstruction(ctx context.Context, q *db.Queries, w db.IssueWakeup, agent db.Agent) db.IssueWakeup {
	if w.Instruction != "" && w.InstructionUpdatedBy.Valid &&
		!agentinvoke.Allowed(ctx, q, agent, "member", util.UUIDToString(w.InstructionUpdatedBy), "", util.UUIDToString(agent.WorkspaceID)) {
		w.Instruction = ""
	}
	return w
}
