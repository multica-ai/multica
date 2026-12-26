package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

// A member run that fails on a direct-handoff squad's issue goes back to the
// squad leader in its leader role, not to the member that handed the work
// over; under leader dispatch the coordinator stays the recovery target.
func TestDelegatedFailureRecoveryGoesToDirectSquadLeader(t *testing.T) {
	for _, mode := range []string{SquadHandoffModeDirect, SquadHandoffModeLeader} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			f, svc := seedDelegatedFailureFixture(t)
			var leaderID, squadID string
			if err := f.pool.QueryRow(ctx, `
				INSERT INTO agent (
					workspace_id, name, runtime_mode, runtime_config, runtime_id, visibility,
					max_concurrent_tasks, owner_id, instructions, custom_env, custom_args
				)
				VALUES ($1, 'squad-leader', 'cloud', '{}'::jsonb, $2, 'workspace', 1, $3, '', '{}'::jsonb, '[]'::jsonb)
				RETURNING id`, f.workspaceID, f.runtimeID, f.userID).Scan(&leaderID); err != nil {
				t.Fatalf("seed leader: %v", err)
			}
			if err := f.pool.QueryRow(ctx, `
				INSERT INTO squad (workspace_id, name, description, leader_id, creator_id, handoff_mode)
				VALUES ($1, 'handoff squad', '', $2, $3, $4)
				RETURNING id`, f.workspaceID, leaderID, f.userID, mode).Scan(&squadID); err != nil {
				t.Fatalf("seed squad: %v", err)
			}
			t.Cleanup(func() {
				f.pool.Exec(context.Background(), `DELETE FROM squad_member WHERE squad_id = $1`, squadID)
				f.pool.Exec(context.Background(), testutil.DeleteSquadByID, squadID)
			})
			for _, member := range []string{f.coordinator, f.worker} {
				if _, err := f.pool.Exec(ctx, `INSERT INTO squad_member (squad_id, member_type, member_id) VALUES ($1, 'agent', $2)`, squadID, member); err != nil {
					t.Fatalf("seed squad member: %v", err)
				}
			}
			if _, err := f.pool.Exec(ctx, `UPDATE issue SET assignee_type = 'squad', assignee_id = $2 WHERE id = $1`, f.issueID, squadID); err != nil {
				t.Fatalf("assign squad: %v", err)
			}
			var failedID pgtype.UUID
			if err := f.pool.QueryRow(ctx, `
				INSERT INTO agent_task_queue (
					agent_id, runtime_id, issue_id, status, priority, attempt, max_attempts,
					originator_user_id, accountable_user_id, originator_source, delegated_from_task_id
				)
				VALUES ($1, $2, $3, 'failed', 0, 1, 1, $4, $4, 'delegation', $5)
				RETURNING id`, f.worker, f.runtimeID, f.issueID, f.userID, f.sourceTask).Scan(&failedID); err != nil {
				t.Fatalf("seed failed member task: %v", err)
			}

			target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
			if err != nil || target == nil || !created {
				t.Fatalf("recovery signal: created=%v err=%v", created, err)
			}
			wantAgent := f.coordinator
			if mode == SquadHandoffModeDirect {
				wantAgent = leaderID
			}
			if util.UUIDToString(target.agent.ID) != wantAgent || (target.leaderSquad != nil) != (mode == SquadHandoffModeDirect) {
				t.Fatalf("recovery target = %s (leader squad %v), want %s", util.UUIDToString(target.agent.ID), target.leaderSquad != nil, wantAgent)
			}

			var handoffs []json.RawMessage
			rows, err := f.pool.Query(ctx, `SELECT details FROM activity_log WHERE issue_id = $1 AND action = $2`, f.issueID, SquadHandoffAction)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var d json.RawMessage
				if err := rows.Scan(&d); err != nil {
					t.Fatal(err)
				}
				handoffs = append(handoffs, d)
			}
			rows.Close()
			if mode == SquadHandoffModeLeader {
				if len(handoffs) != 0 {
					t.Fatalf("leader mode must not record a handoff, got %s", handoffs)
				}
				return
			}
			var d map[string]string
			if len(handoffs) != 1 || json.Unmarshal(handoffs[0], &d) != nil || d["kind"] != "leader" || d["reason"] != "run_failed" || d["to_id"] != leaderID {
				t.Fatalf("failure handoff = %s", handoffs)
			}

			// The sweeper must judge the leader, not the member that handed
			// off: that member going away cannot strand the signal, and the
			// leader's queued run covers it.
			if _, err := f.pool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1`, f.coordinator); err != nil {
				t.Fatalf("archive handing-off member: %v", err)
			}
			if !recoveryPending(t, svc, target.comment.ID) {
				t.Fatal("recovery signal not pending for the leader after the handing-off member was archived")
			}

			if outcome, err := svc.dispatchDelegatedFailureRecovery(ctx, target, pgtype.UUID{}); err != nil || outcome != delegatedFailureRecoveryReplayed {
				t.Fatalf("dispatch = %v, %v", outcome, err)
			}
			var isLeader bool
			var taskSquad string
			if err := f.pool.QueryRow(ctx, `
				SELECT is_leader_task, squad_id::text FROM agent_task_queue
				WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, f.issueID, leaderID).Scan(&isLeader, &taskSquad); err != nil {
				t.Fatalf("load leader recovery run: %v", err)
			}
			if !isLeader || taskSquad != squadID {
				t.Fatalf("leader recovery run is_leader_task=%v squad=%s, want true/%s", isLeader, taskSquad, squadID)
			}
			if recoveryPending(t, svc, target.comment.ID) {
				t.Fatal("recovery signal still pending while the leader's recovery run is queued")
			}
		})
	}
}

func recoveryPending(t *testing.T, svc *TaskService, commentID pgtype.UUID) bool {
	t.Helper()
	pending, err := svc.Queries.ListPendingDelegatedFailureRecoveries(context.Background(), 1000)
	if err != nil {
		t.Fatalf("ListPendingDelegatedFailureRecoveries: %v", err)
	}
	for _, c := range pending {
		if c.ID == commentID {
			return true
		}
	}
	return false
}

// A leader run woken by a member's comment on a direct-handoff squad's issue
// fails: the member that handed it over recovers, as under leader dispatch.
// Retargeting to the leader would make the failed leader its own recovery
// target and drop the signal.
func TestDelegatedFailureRecoveryForFailedDirectSquadLeader(t *testing.T) {
	for _, mode := range []string{SquadHandoffModeDirect, SquadHandoffModeLeader} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			f, svc := seedDelegatedFailureFixture(t)
			var squadID string
			if err := f.pool.QueryRow(ctx, `
				INSERT INTO squad (workspace_id, name, description, leader_id, creator_id, handoff_mode)
				VALUES ($1, 'handoff squad', '', $2, $3, $4)
				RETURNING id`, f.workspaceID, f.worker, f.userID, mode).Scan(&squadID); err != nil {
				t.Fatalf("seed squad: %v", err)
			}
			t.Cleanup(func() {
				f.pool.Exec(context.Background(), `DELETE FROM squad_member WHERE squad_id = $1`, squadID)
				f.pool.Exec(context.Background(), testutil.DeleteSquadByID, squadID)
			})
			for _, member := range []string{f.coordinator, f.worker} {
				if _, err := f.pool.Exec(ctx, `INSERT INTO squad_member (squad_id, member_type, member_id) VALUES ($1, 'agent', $2)`, squadID, member); err != nil {
					t.Fatalf("seed squad member: %v", err)
				}
			}
			if _, err := f.pool.Exec(ctx, `UPDATE issue SET assignee_type = 'squad', assignee_id = $2 WHERE id = $1`, f.issueID, squadID); err != nil {
				t.Fatalf("assign squad: %v", err)
			}
			var failedID pgtype.UUID
			if err := f.pool.QueryRow(ctx, `
				INSERT INTO agent_task_queue (
					agent_id, runtime_id, issue_id, status, priority, attempt, max_attempts,
					originator_user_id, accountable_user_id, originator_source, delegated_from_task_id,
					is_leader_task, squad_id
				)
				VALUES ($1, $2, $3, 'failed', 0, 1, 1, $4, $4, 'delegation', $5, true, $6)
				RETURNING id`, f.worker, f.runtimeID, f.issueID, f.userID, f.sourceTask, squadID).Scan(&failedID); err != nil {
				t.Fatalf("seed failed leader task: %v", err)
			}

			target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
			if err != nil || target == nil || !created {
				t.Fatalf("recovery signal: target=%v created=%v err=%v", target != nil, created, err)
			}
			if util.UUIDToString(target.agent.ID) != f.coordinator || target.leaderSquad != nil {
				t.Fatalf("recovery target = %s (leader squad %v), want member %s", util.UUIDToString(target.agent.ID), target.leaderSquad != nil, f.coordinator)
			}
			var handoffs int
			if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM activity_log WHERE issue_id = $1 AND action = $2`, f.issueID, SquadHandoffAction).Scan(&handoffs); err != nil {
				t.Fatal(err)
			}
			if handoffs != 0 {
				t.Fatalf("a failed leader run must not record a handoff to itself, got %d", handoffs)
			}
			if !recoveryPending(t, svc, target.comment.ID) {
				t.Fatal("recovery signal not pending for the member that woke the leader")
			}
		})
	}
}

// seedHandoffSquad creates a squad led by a new agent, with the fixture's
// coordinator and worker as members, and assigns the fixture's issue to it.
func seedHandoffSquad(t *testing.T, f *delegatedFailureFixture, mode string) (leaderID, squadID string) {
	t.Helper()
	ctx := context.Background()
	if err := f.pool.QueryRow(ctx, `
		INSERT INTO agent (
			workspace_id, name, runtime_mode, runtime_config, runtime_id, visibility,
			max_concurrent_tasks, owner_id, instructions, custom_env, custom_args
		)
		VALUES ($1, 'squad-leader', 'cloud', '{}'::jsonb, $2, 'workspace', 1, $3, '', '{}'::jsonb, '[]'::jsonb)
		RETURNING id`, f.workspaceID, f.runtimeID, f.userID).Scan(&leaderID); err != nil {
		t.Fatalf("seed leader: %v", err)
	}
	if err := f.pool.QueryRow(ctx, `
		INSERT INTO squad (workspace_id, name, description, leader_id, creator_id, handoff_mode)
		VALUES ($1, 'handoff squad', '', $2, $3, $4)
		RETURNING id`, f.workspaceID, leaderID, f.userID, mode).Scan(&squadID); err != nil {
		t.Fatalf("seed squad: %v", err)
	}
	t.Cleanup(func() {
		f.pool.Exec(context.Background(), `DELETE FROM squad_member WHERE squad_id = $1`, squadID)
		f.pool.Exec(context.Background(), `DELETE FROM squad WHERE id = $1`, squadID)
	})
	for _, member := range []string{f.coordinator, f.worker} {
		if _, err := f.pool.Exec(ctx, `INSERT INTO squad_member (squad_id, member_type, member_id) VALUES ($1, 'agent', $2)`, squadID, member); err != nil {
			t.Fatalf("seed squad member: %v", err)
		}
	}
	if _, err := f.pool.Exec(ctx, `UPDATE issue SET assignee_type = 'squad', assignee_id = $2 WHERE id = $1`, f.issueID, squadID); err != nil {
		t.Fatalf("assign squad: %v", err)
	}
	return leaderID, squadID
}

// insertFailedIssueTask seeds a final failure of agentID on the fixture's
// issue. delegatedFrom and evidenceKind are optional ("" leaves them NULL).
func insertFailedIssueTask(t *testing.T, f *delegatedFailureFixture, agentID, delegatedFrom, evidenceKind string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := f.pool.QueryRow(context.Background(), `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, attempt, max_attempts,
			originator_user_id, accountable_user_id, originator_source,
			delegated_from_task_id, trigger_evidence_kind, failure_reason
		)
		VALUES ($1, $2, $3, 'failed', 0, 1, 1, $4, $4, 'trigger_owner',
			NULLIF($5, '')::uuid, NULLIF($6, ''), 'agent_error.provider_quota_limit')
		RETURNING id`, agentID, f.runtimeID, f.issueID, f.userID, delegatedFrom, evidenceKind).Scan(&id); err != nil {
		t.Fatalf("seed failed task: %v", err)
	}
	return id
}

// insertCompletedIssueTask seeds an earlier finished run of agentID on the
// fixture's issue, such as the run that registered a wakeup for itself.
func insertCompletedIssueTask(t *testing.T, f *delegatedFailureFixture, agentID string) string {
	t.Helper()
	var id string
	if err := f.pool.QueryRow(context.Background(), `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority,
			originator_user_id, accountable_user_id, originator_source
		)
		VALUES ($1, $2, $3, 'completed', 0, $4, $4, 'delegation')
		RETURNING id::text`, agentID, f.runtimeID, f.issueID, f.userID).Scan(&id); err != nil {
		t.Fatalf("seed completed task: %v", err)
	}
	return id
}

// A member run with no other agent's run behind it — a wakeup the member
// registered for itself, or a wakeup with no source run — goes back to the
// leader of the direct-handoff squad the issue is assigned to, through both
// the immediate path and the recovery sweep.
func TestSelfSourcedMemberFailureRecoversToDirectSquadLeader(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ownWakeup bool
	}{
		{name: "own wakeup", ownWakeup: true},
		{name: "wakeup without source run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f, svc := seedDelegatedFailureFixture(t)
			leaderID, squadID := seedHandoffSquad(t, f, SquadHandoffModeDirect)
			delegatedFrom := ""
			if tc.ownWakeup {
				delegatedFrom = insertCompletedIssueTask(t, f, f.worker)
			}
			failedID := insertFailedIssueTask(t, f, f.worker, delegatedFrom, "issue_wakeup")

			target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
			if err != nil || target == nil || !created {
				t.Fatalf("recovery signal: target=%v created=%v err=%v", target != nil, created, err)
			}
			if util.UUIDToString(target.agent.ID) != leaderID || target.leaderSquad == nil || util.UUIDToString(target.leaderSquad.ID) != squadID {
				t.Fatalf("recovery target = %s (leader squad %v), want leader %s", util.UUIDToString(target.agent.ID), target.leaderSquad != nil, leaderID)
			}
			var details json.RawMessage
			if err := f.pool.QueryRow(ctx, `SELECT details FROM activity_log WHERE issue_id = $1 AND action = $2`, f.issueID, SquadHandoffAction).Scan(&details); err != nil {
				t.Fatalf("load failure handoff: %v", err)
			}
			var d map[string]string
			if json.Unmarshal(details, &d) != nil || d["reason"] != "run_failed" || d["to_id"] != leaderID {
				t.Fatalf("failure handoff = %s", details)
			}

			// The sweep must resolve the same source and target, or a signal
			// whose first dispatch was lost would never be replayed.
			if !recoveryPending(t, svc, target.comment.ID) {
				t.Fatal("recovery signal not pending for the direct squad leader")
			}
			sweepDelegatedFailureRecoveries(t, svc)
			var isLeader bool
			var taskSquad string
			if err := f.pool.QueryRow(ctx, `
				SELECT is_leader_task, squad_id::text FROM agent_task_queue
				WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
				  AND trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $3`,
				f.issueID, leaderID, failedID).Scan(&isLeader, &taskSquad); err != nil {
				t.Fatalf("load leader recovery run: %v", err)
			}
			if !isLeader || taskSquad != squadID {
				t.Fatalf("leader recovery run is_leader_task=%v squad=%s, want true/%s", isLeader, taskSquad, squadID)
			}
			if n := f.recoveryTasks(t, failedID); n != 1 {
				t.Fatalf("recovery runs = %d, want 1", n)
			}
		})
	}
}

// Self-sourced failures that have no leader to hand back to keep starting
// nothing: outside a direct-handoff squad, the leader's own wakeup, and a
// failed recovery run. The sweep must agree, or a stray signal would wake
// someone the immediate path refused.
func TestSelfSourcedFailureWithoutDirectLeaderDoesNotRecover(t *testing.T) {
	for _, tc := range []struct {
		name string
		// setup returns the failed task to check.
		setup func(t *testing.T, f *delegatedFailureFixture) pgtype.UUID
	}{
		{name: "issue assigned to an agent", setup: func(t *testing.T, f *delegatedFailureFixture) pgtype.UUID {
			return insertFailedIssueTask(t, f, f.worker, insertCompletedIssueTask(t, f, f.worker), "issue_wakeup")
		}},
		{name: "leader dispatch squad", setup: func(t *testing.T, f *delegatedFailureFixture) pgtype.UUID {
			seedHandoffSquad(t, f, SquadHandoffModeLeader)
			return insertFailedIssueTask(t, f, f.worker, insertCompletedIssueTask(t, f, f.worker), "issue_wakeup")
		}},
		{name: "direct squad leader's own wakeup", setup: func(t *testing.T, f *delegatedFailureFixture) pgtype.UUID {
			leaderID, _ := seedHandoffSquad(t, f, SquadHandoffModeDirect)
			return insertFailedIssueTask(t, f, leaderID, insertCompletedIssueTask(t, f, leaderID), "issue_wakeup")
		}},
		{name: "direct squad leader's wakeup without source run", setup: func(t *testing.T, f *delegatedFailureFixture) pgtype.UUID {
			leaderID, _ := seedHandoffSquad(t, f, SquadHandoffModeDirect)
			return insertFailedIssueTask(t, f, leaderID, "", "issue_wakeup")
		}},
		{name: "direct squad leader's failed recovery run", setup: func(t *testing.T, f *delegatedFailureFixture) pgtype.UUID {
			leaderID, _ := seedHandoffSquad(t, f, SquadHandoffModeDirect)
			memberFailed := insertFailedIssueTask(t, f, f.worker, "", "issue_wakeup")
			return insertFailedIssueTask(t, f, leaderID, util.UUIDToString(memberFailed), "delegated_failure")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f, svc := seedDelegatedFailureFixture(t)
			failedID := tc.setup(t, f)

			target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
			if err != nil || target != nil || created {
				t.Fatalf("recovery signal: target=%v created=%v err=%v, want none", target != nil, created, err)
			}
			var signalID pgtype.UUID
			if err := f.pool.QueryRow(ctx, `
				INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content, type, source_task_id)
				VALUES ($1, $2, 'system', '00000000-0000-0000-0000-000000000000', 'stray recovery signal', $3, $4)
				RETURNING id`, f.workspaceID, f.issueID, delegatedFailureRecoveryCommentType, failedID).Scan(&signalID); err != nil {
				t.Fatalf("seed stray recovery signal: %v", err)
			}
			if recoveryPending(t, svc, signalID) {
				t.Fatal("recovery sweep would replay a signal the immediate path refused")
			}
		})
	}
}
