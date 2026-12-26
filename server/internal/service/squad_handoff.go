package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentinvoke"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Squad handoff modes. "leader" is the original behaviour: every member reply
// goes back to the squad leader, who dispatches the next step. "direct" lets
// members hand the issue to each other by @mention; the leader is woken only
// for exceptions.
const (
	SquadHandoffModeLeader = "leader"
	SquadHandoffModeDirect = "direct"
)

// SquadHandoffAction is the activity_log action of one recorded squad handoff.
const SquadHandoffAction = "squad_handoff"

// Guards for direct handoff. Fixed on purpose: they are backstops against
// members passing work around forever, not tuning knobs.
const (
	// SquadHandoffRoundLimit is how many times one member may hand the issue
	// to the same other member in an unbroken back-and-forth.
	SquadHandoffRoundLimit = 3
	// SquadHandoffDailyLimit is how many member-to-member handoffs one issue
	// may take in 24 hours.
	SquadHandoffDailyLimit = 20
)

// IsValidSquadHandoffMode reports whether mode is a handoff mode the API accepts.
func IsValidSquadHandoffMode(mode string) bool {
	return mode == SquadHandoffModeLeader || mode == SquadHandoffModeDirect
}

// ResolveSquadFirstExecutor validates an optional first-executor hint for a
// squad-assigned issue. It returns the eligible member agent only when the
// squad is active in direct handoff mode, the hinted agent is a non-leader
// agent member of that squad in the same workspace, the caller is allowed to
// invoke that agent, the agent owner can access the issue's project (when
// private), and the agent's runtime is ready right now. Any failed check
// degrades silently to (zero, false) so callers fall back to the squad leader
// without disclosing private agent existence or dropping the issue.
func ResolveSquadFirstExecutor(
	ctx context.Context,
	q *db.Queries,
	lookup RuntimeLookup,
	issue db.Issue,
	squad db.Squad,
	firstExecutorID pgtype.UUID,
	canAccess func(db.Agent) bool,
) (db.Agent, bool) {
	if !firstExecutorID.Valid || squad.ArchivedAt.Valid ||
		squad.HandoffMode != SquadHandoffModeDirect ||
		firstExecutorID == squad.LeaderID {
		return db.Agent{}, false
	}
	isMember, err := q.IsSquadMember(ctx, db.IsSquadMemberParams{
		SquadID:    squad.ID,
		MemberType: "agent",
		MemberID:   firstExecutorID,
	})
	if err != nil || !isMember {
		return db.Agent{}, false
	}
	agent, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
		ID:          firstExecutorID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil || agent.ArchivedAt.Valid {
		return db.Agent{}, false
	}
	if canAccess != nil && !canAccess(agent) {
		return db.Agent{}, false
	}
	if issue.ProjectID.Valid && agent.OwnerID.Valid {
		project, projErr := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
			ID:          issue.ProjectID,
			WorkspaceID: issue.WorkspaceID,
		})
		if projErr == nil && project.Visibility == projectaccess.VisibilityPrivate {
			hidden, accessErr := projectaccess.ForPrincipals(ctx, q, issue.WorkspaceID, agent.OwnerID)
			if accessErr != nil || !hidden.CanSeeProject(issue.ProjectID) {
				return db.Agent{}, false
			}
		}
	}
	verdict, err := AgentReadiness(ctx, lookup, agent)
	if err != nil || !verdict.Ready() {
		return db.Agent{}, false
	}
	return agent, true
}

// SquadFirstExecutorSquadID returns the squad ID explicitly stamped into
// task.Context at enqueue time for a direct-mode squad initial-assignment run
// dispatched straight to a non-leader member. Using the explicit context
// marker rather than the billing-only usage_squad_id column guarantees that
// personal agent issues created during a squad task (which inherit
// usage_squad_id for cost attribution) are never misclassified as squad
// first-executor runs.
func SquadFirstExecutorSquadID(task db.AgentTaskQueue) (pgtype.UUID, bool) {
	if task.IsLeaderTask || task.SquadID.Valid || !task.IssueID.Valid || len(task.Context) == 0 {
		return pgtype.UUID{}, false
	}
	var payload struct {
		SquadID string `json:"squad_first_executor_squad_id"`
	}
	if err := json.Unmarshal(task.Context, &payload); err != nil || payload.SquadID == "" {
		return pgtype.UUID{}, false
	}
	squadID, err := util.ParseUUID(payload.SquadID)
	if err != nil || !squadID.Valid {
		return pgtype.UUID{}, false
	}
	return squadID, true
}

// IsSquadFirstExecutorTask reports whether task is a direct-mode squad
// initial-assignment run dispatched straight to a non-leader member.
func IsSquadFirstExecutorTask(task db.AgentTaskQueue) bool {
	_, ok := SquadFirstExecutorSquadID(task)
	return ok
}

// HandOffInvalidatedFirstExecutorToLeader transfers an invalidated pre-launch
// first-executor assignment to the active squad's current leader at most once.
// It re-verifies issue ownership, lifecycle state, squad status, and the
// original principal's invocation permission for the current leader; if the
// issue was reassigned away or the current leader is ineligible/unauthorized,
// it is a clean no-op. When the first executor was promoted to squad leader
// before claim, the current leader (the same agent, now in leader role) takes
// over once as leader subject to the same active and permission checks.
func (s *TaskService) HandOffInvalidatedFirstExecutorToLeader(ctx context.Context, task db.AgentTaskQueue, reason string) (bool, error) {
	firstExecSquadID, ok := SquadFirstExecutorSquadID(task)
	if s == nil || s.Queries == nil || !ok {
		return false, nil
	}
	issue, err := s.Queries.GetIssue(ctx, task.IssueID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("reload issue for first-executor fallback: %w", err)
	}
	if !issue.AssigneeType.Valid || issue.AssigneeType.String != "squad" ||
		!issue.AssigneeID.Valid || issue.AssigneeID != firstExecSquadID {
		return false, nil
	}
	if issue.TriageState.Valid ||
		issuestatus.IsTerminal(ctx, s.Queries, issue.WorkspaceID, issue.Status) ||
		issuestatus.IsParked(ctx, s.Queries, issue.WorkspaceID, issue.Status) {
		return false, nil
	}
	blocked, err := s.Queries.HasOpenIssueBlockers(ctx, db.HasOpenIssueBlockersParams{
		WorkspaceID: issue.WorkspaceID,
		IssueID:     issue.ID,
	})
	if err != nil || blocked {
		return false, err
	}
	squad, err := s.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
		ID:          issue.AssigneeID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("load squad for first-executor fallback: %w", err)
	}
	if squad.ArchivedAt.Valid {
		return false, nil
	}
	leader, err := s.Queries.GetAgent(ctx, squad.LeaderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("load squad leader for first-executor fallback: %w", err)
	}
	if leader.ArchivedAt.Valid || !leader.RuntimeID.Valid || leader.WorkspaceID != issue.WorkspaceID {
		return false, nil
	}
	originator := util.UUIDToString(task.OriginatorUserID)
	if !agentinvoke.Allowed(ctx, s.Queries, leader, "agent", "", originator, util.UUIDToString(issue.WorkspaceID)) {
		slog.Warn("squad first-executor fallback skipped: originator cannot invoke current squad leader",
			"task_id", util.UUIDToString(task.ID),
			"issue_id", util.UUIDToString(issue.ID),
			"squad_id", util.UUIDToString(squad.ID),
			"leader_id", util.UUIDToString(leader.ID),
			"originator_user_id", originator,
			"reason", reason,
		)
		return false, nil
	}
	var actorUserID pgtype.UUID
	if task.OriginatorUserID.Valid {
		actorUserID = task.OriginatorUserID
	}
	if _, err := s.EnqueueTaskForSquadLeaderWithHandoff(ctx, issue, leader.ID, squad.ID, task.HandoffNote.String, actorUserID); err != nil {
		if errors.Is(err, ErrDuplicatePendingTask) ||
			errors.Is(err, ErrIssueInTriage) ||
			errors.Is(err, ErrAgentArchived) ||
			errors.Is(err, ErrAgentNoRuntime) ||
			errors.Is(err, ErrProjectAccessDenied) {
			slog.Debug("squad first-executor fallback skipped at enqueue",
				"task_id", util.UUIDToString(task.ID),
				"issue_id", util.UUIDToString(issue.ID),
				"squad_id", util.UUIDToString(squad.ID),
				"leader_id", util.UUIDToString(leader.ID),
				"reason", reason,
				"error", err,
			)
			return false, nil
		}
		return false, fmt.Errorf("enqueue leader fallback for invalidated first executor: %w", err)
	}
	details, _ := json.Marshal(map[string]string{
		"squad_id": util.UUIDToString(squad.ID),
		"kind":     "leader",
		"to_type":  "agent",
		"to_id":    util.UUIDToString(leader.ID),
		"reason":   reason,
	})
	row, err := s.Queries.CreateActivity(ctx, db.CreateActivityParams{
		ID:          dbid.NewV7(),
		WorkspaceID: issue.WorkspaceID,
		IssueID:     issue.ID,
		ActorType:   pgtype.Text{String: "agent", Valid: true},
		ActorID:     task.AgentID,
		Action:      SquadHandoffAction,
		Details:     details,
	})
	if err != nil {
		slog.Warn("record squad first-executor fallback activity failed",
			"issue_id", util.UUIDToString(issue.ID),
			"squad_id", util.UUIDToString(squad.ID),
			"leader_id", util.UUIDToString(leader.ID),
			"reason", reason,
			"error", err,
		)
	} else {
		s.publishSquadHandoffActivity(row)
	}
	return true, nil
}

// squadDirectFirstExecutorLeader resolves the direct-mode squad leader that
// must recover a failed first-executor assignment run on the squad's own issue.
// Unlike member-to-member comment handoffs, the originating run may be a
// project chat session (no source issue), another issue, the same agent acting
// as Project Lead, or a human action (no source task). Recovery still lands on
// failed.IssueID under the squad's leader.
func squadDirectFirstExecutorLeader(ctx context.Context, q *db.Queries, failed db.AgentTaskQueue) (*db.Issue, *db.Squad, error) {
	firstExecSquadID, ok := SquadFirstExecutorSquadID(failed)
	if !ok || failed.TriggerCommentID.Valid {
		return nil, nil, nil
	}
	issue, err := q.GetIssue(ctx, failed.IssueID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("load failed issue: %w", err)
	}
	if !issue.AssigneeType.Valid || issue.AssigneeType.String != "squad" ||
		!issue.AssigneeID.Valid || issue.AssigneeID != firstExecSquadID {
		return nil, nil, nil
	}
	squad, err := q.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
		ID:          issue.AssigneeID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("load direct first-executor squad: %w", err)
	}
	if squad.ArchivedAt.Valid || squad.HandoffMode != SquadHandoffModeDirect || squad.LeaderID == failed.AgentID {
		return nil, nil, nil
	}
	return &issue, &squad, nil
}

// RecordSquadFirstExecutorDispatch writes a squad_handoff dispatch activity so
// the timeline records the direct dispatch and resets any prior round streak.
func RecordSquadFirstExecutorDispatch(ctx context.Context, q *db.Queries, bus *events.Bus, issue db.Issue, squadID, memberID pgtype.UUID, actorType string, actorID pgtype.UUID) {
	if q == nil {
		return
	}
	if actorType != "agent" && actorType != "member" {
		actorType = "system"
	}
	details, _ := json.Marshal(map[string]string{
		"squad_id": util.UUIDToString(squadID),
		"kind":     "dispatch",
		"to_type":  "agent",
		"to_id":    util.UUIDToString(memberID),
		"source":   "first_executor",
	})
	row, err := q.CreateActivity(ctx, db.CreateActivityParams{
		ID:          dbid.NewV7(),
		WorkspaceID: issue.WorkspaceID,
		IssueID:     issue.ID,
		ActorType:   pgtype.Text{String: actorType, Valid: true},
		ActorID:     actorID,
		Action:      SquadHandoffAction,
		Details:     details,
	})
	if err != nil {
		slog.Warn("record squad first-executor dispatch failed",
			"issue_id", util.UUIDToString(issue.ID),
			"squad_id", util.UUIDToString(squadID),
			"member_id", util.UUIDToString(memberID),
			"error", err,
		)
		return
	}
	if bus == nil {
		return
	}
	actorIDStr := util.UUIDToString(row.ActorID)
	bus.Publish(events.Event{
		Type:        protocol.EventActivityCreated,
		WorkspaceID: util.UUIDToString(row.WorkspaceID),
		ActorType:   actorType,
		ActorID:     actorIDStr,
		Payload: map[string]any{
			"issue_id": util.UUIDToString(row.IssueID),
			"entry": map[string]any{
				"type":       "activity",
				"id":         util.UUIDToString(row.ID),
				"actor_type": actorType,
				"actor_id":   actorIDStr,
				"action":     row.Action,
				"details":    json.RawMessage(row.Details),
				"created_at": row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
			},
		},
	})
}

// squadDirectHandoffLeader returns the squad whose leader should recover a
// failed member run instead of the member that handed the work over. That is
// the case only for a direct-handoff squad's issue, when the run that handed
// off was a member turn on that same issue: a leader dispatch already recovers
// to the leader, a handoff across issues keeps its own coordinator, and a
// failed leader run recovers to the member that woke it, as in leader mode.
func squadDirectHandoffLeader(ctx context.Context, q *db.Queries, issue db.Issue, failed, source db.AgentTaskQueue) *db.Squad {
	if source.IsLeaderTask || failed.IssueID != issue.ID ||
		!issue.AssigneeType.Valid || issue.AssigneeType.String != "squad" || !issue.AssigneeID.Valid {
		return nil
	}
	squad, err := q.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{ID: issue.AssigneeID, WorkspaceID: issue.WorkspaceID})
	if err != nil || squad.ArchivedAt.Valid || squad.HandoffMode != SquadHandoffModeDirect ||
		squad.LeaderID == source.AgentID || squad.LeaderID == failed.AgentID {
		return nil
	}
	isMember, err := q.IsSquadMember(ctx, db.IsSquadMemberParams{SquadID: squad.ID, MemberType: "agent", MemberID: source.AgentID})
	if err != nil || !isMember {
		return nil
	}
	return &squad
}

// createSquadFailureHandoff records the failed member handing the issue back
// to its squad leader, in the transaction that creates the recovery signal.
func createSquadFailureHandoff(ctx context.Context, qtx *db.Queries, target *delegatedFailureRecoveryTarget) (db.ActivityLog, error) {
	details, _ := json.Marshal(map[string]string{
		"squad_id":   util.UUIDToString(target.leaderSquad.ID),
		"comment_id": util.UUIDToString(target.comment.ID),
		"kind":       "leader",
		"to_type":    "agent",
		"to_id":      util.UUIDToString(target.leaderSquad.LeaderID),
		"reason":     "run_failed",
	})
	row, err := qtx.CreateActivity(ctx, db.CreateActivityParams{
		ID:          dbid.NewV7(),
		WorkspaceID: target.issue.WorkspaceID,
		IssueID:     target.issue.ID,
		ActorType:   pgtype.Text{String: "agent", Valid: true},
		ActorID:     target.failed.AgentID,
		Action:      SquadHandoffAction,
		Details:     details,
	})
	if err != nil {
		return db.ActivityLog{}, fmt.Errorf("record squad failure handoff: %w", err)
	}
	return row, nil
}

func (s *TaskService) publishSquadHandoffActivity(row db.ActivityLog) {
	if s.Bus == nil {
		return
	}
	actorID := util.UUIDToString(row.ActorID)
	s.Bus.Publish(events.Event{
		Type:        protocol.EventActivityCreated,
		WorkspaceID: util.UUIDToString(row.WorkspaceID),
		ActorType:   "agent",
		ActorID:     actorID,
		Payload: map[string]any{
			"issue_id": util.UUIDToString(row.IssueID),
			"entry": map[string]any{
				"type":       "activity",
				"id":         util.UUIDToString(row.ID),
				"actor_type": "agent",
				"actor_id":   actorID,
				"action":     row.Action,
				"details":    json.RawMessage(row.Details),
				"created_at": row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
			},
		},
	})
}
