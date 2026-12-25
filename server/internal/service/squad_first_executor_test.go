package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

// TestDelegatedFailureRecoveryForDirectSquadFirstExecutor verifies that when a
// direct-handoff squad's first-executor assignment run fails terminally, the
// squad leader recovers the failed issue across all origination shapes:
//   - project main chat task (source.issue_id is NULL)
//   - same-agent dual role (source.agent_id == failed.agent_id)
//   - human-created issue (delegated_from_task_id is NULL)
//   - cross-issue creation (source.issue_id != failed.issue_id)
//
// Leader-mode squads must not trigger direct first-executor recovery.
func TestDelegatedFailureRecoveryForDirectSquadFirstExecutor(t *testing.T) {
	cases := []struct {
		name             string
		mode             string
		origin           string // "chat" | "dual_role_chat" | "human" | "cross_issue"
		wantRecovery     bool
		wantParentNil    bool
	}{
		{name: "direct_from_project_chat", mode: SquadHandoffModeDirect, origin: "chat", wantRecovery: true, wantParentNil: true},
		{name: "direct_same_agent_dual_role", mode: SquadHandoffModeDirect, origin: "dual_role_chat", wantRecovery: true, wantParentNil: true},
		{name: "direct_from_human", mode: SquadHandoffModeDirect, origin: "human", wantRecovery: true, wantParentNil: true},
		{name: "direct_from_cross_issue", mode: SquadHandoffModeDirect, origin: "cross_issue", wantRecovery: true, wantParentNil: true},
		{name: "leader_mode_from_chat_no_direct_recovery", mode: SquadHandoffModeLeader, origin: "chat", wantRecovery: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f, svc := seedDelegatedFailureFixture(t)

			var leaderID, squadID string
			if err := f.pool.QueryRow(ctx, `
				INSERT INTO agent (
					workspace_id, name, runtime_mode, runtime_config, runtime_id, visibility,
					max_concurrent_tasks, owner_id, instructions, custom_env, custom_args
				)
				VALUES ($1, 'first-exec-leader', 'cloud', '{}'::jsonb, $2, 'workspace', 1, $3, '', '{}'::jsonb, '[]'::jsonb)
				RETURNING id`, f.workspaceID, f.runtimeID, f.userID).Scan(&leaderID); err != nil {
				t.Fatalf("seed leader: %v", err)
			}
			if err := f.pool.QueryRow(ctx, `
				INSERT INTO squad (workspace_id, name, description, leader_id, creator_id, handoff_mode)
				VALUES ($1, 'first-exec squad', '', $2, $3, $4)
				RETURNING id`, f.workspaceID, leaderID, f.userID, tc.mode).Scan(&squadID); err != nil {
				t.Fatalf("seed squad: %v", err)
			}
			t.Cleanup(func() {
				f.pool.Exec(context.Background(), `DELETE FROM squad_member WHERE squad_id = $1`, squadID)
				f.pool.Exec(context.Background(), testutil.DeleteSquadByID, squadID)
			})
			if _, err := f.pool.Exec(ctx, `INSERT INTO squad_member (squad_id, member_type, member_id) VALUES ($1, 'agent', $2)`, squadID, f.worker); err != nil {
				t.Fatalf("seed squad member: %v", err)
			}

			// Create a target issue assigned to the squad (distinct from f.issueID so cross-issue origin is real).
			var targetIssueID string
			if err := f.pool.QueryRow(ctx, `
				INSERT INTO issue (workspace_id, number, title, status, priority, assignee_type, assignee_id, creator_type, creator_id)
				VALUES ($1, 9001, 'first-exec target', 'in_progress', 'none', 'squad', $2, 'member', $3)
				RETURNING id`, f.workspaceID, squadID, f.userID).Scan(&targetIssueID); err != nil {
				t.Fatalf("seed target issue: %v", err)
			}

			var delegatedFrom pgtype.UUID
			switch tc.origin {
			case "chat", "dual_role_chat":
				chatAgent := f.coordinator
				if tc.origin == "dual_role_chat" {
					chatAgent = f.worker
				}
				var chatSessionID string
				if err := f.pool.QueryRow(ctx, `
					INSERT INTO chat_session (workspace_id, creator_id, agent_id, title, status)
					VALUES ($1, $2, $3, 'project chat', 'active')
					RETURNING id`, f.workspaceID, f.userID, chatAgent).Scan(&chatSessionID); err != nil {
					t.Fatalf("seed chat session: %v", err)
				}
				if err := f.pool.QueryRow(ctx, `
					INSERT INTO agent_task_queue (
						agent_id, runtime_id, chat_session_id, status, priority, attempt, max_attempts,
						originator_user_id, accountable_user_id, originator_source, trigger_evidence_kind, trigger_evidence_ref_id
					)
					VALUES ($1, $2, $3, 'completed', 0, 1, 1, $4, $4, 'direct_human', 'chat', $3)
					RETURNING id`, chatAgent, f.runtimeID, chatSessionID, f.userID).Scan(&delegatedFrom); err != nil {
					t.Fatalf("seed chat source task: %v", err)
				}
			case "cross_issue":
				// Give f.sourceTask a trigger comment on f.issueID so we verify
				// recovery on targetIssueID never borrows a foreign comment as parent_id.
				var parentCommentID string
				if err := f.pool.QueryRow(ctx, `
					INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content, type)
					VALUES ($1, $2, 'member', $3, 'parent thread', 'comment')
					RETURNING id`, f.workspaceID, f.issueID, f.userID).Scan(&parentCommentID); err != nil {
					t.Fatalf("seed parent issue comment: %v", err)
				}
				if _, err := f.pool.Exec(ctx, `UPDATE agent_task_queue SET trigger_comment_id = $2 WHERE id = $1`, f.sourceTask, parentCommentID); err != nil {
					t.Fatalf("attach parent trigger comment: %v", err)
				}
				delegatedFrom = util.MustParseUUID(f.sourceTask)
			case "human":
				// delegatedFrom stays invalid (NULL).
			}

			var failedID pgtype.UUID
			if err := f.pool.QueryRow(ctx, `
				INSERT INTO agent_task_queue (
					agent_id, runtime_id, issue_id, status, priority, attempt, max_attempts,
					originator_user_id, accountable_user_id, originator_source,
					delegated_from_task_id, trigger_evidence_kind, trigger_evidence_ref_id,
					is_leader_task, squad_id, usage_squad_id
				)
				VALUES ($1, $2, $3, 'failed', 0, 1, 1, $4, $4, 'delegation', $5, $6, $3, false, NULL, $7)
				RETURNING id`,
				f.worker, f.runtimeID, targetIssueID, f.userID,
				delegatedFrom, string(attribution.EvidenceIssueAssignment), squadID,
			).Scan(&failedID); err != nil {
				t.Fatalf("seed failed first-executor task: %v", err)
			}

			target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
			if err != nil {
				t.Fatalf("ensureDelegatedFailureRecoveryComment: %v", err)
			}
			if !tc.wantRecovery {
				if target != nil || created {
					t.Fatalf("expected no recovery target for %s, got target=%v created=%v", tc.name, target != nil, created)
				}
				return
			}
			if target == nil || !created {
				t.Fatalf("expected recovery target + created comment, got target=%v created=%v", target != nil, created)
			}
			if util.UUIDToString(target.issue.ID) != targetIssueID {
				t.Fatalf("recovery issue = %s, want %s", util.UUIDToString(target.issue.ID), targetIssueID)
			}
			if util.UUIDToString(target.agent.ID) != leaderID || target.leaderSquad == nil || util.UUIDToString(target.leaderSquad.ID) != squadID {
				t.Fatalf("recovery agent = %s (leaderSquad=%v), want leader %s", util.UUIDToString(target.agent.ID), target.leaderSquad != nil, leaderID)
			}
			if tc.wantParentNil && target.comment.ParentID.Valid {
				t.Fatalf("recovery comment parent_id = %s, want NULL", util.UUIDToString(target.comment.ParentID))
			}

			// Verify squad_handoff activity recorded.
			var rawDetails json.RawMessage
			if err := f.pool.QueryRow(ctx, `
				SELECT details FROM activity_log WHERE issue_id = $1 AND action = $2`,
				targetIssueID, SquadHandoffAction).Scan(&rawDetails); err != nil {
				t.Fatalf("load failure handoff activity: %v", err)
			}
			var details map[string]string
			if err := json.Unmarshal(rawDetails, &details); err != nil {
				t.Fatalf("unmarshal handoff details: %v", err)
			}
			if details["kind"] != "leader" || details["reason"] != "run_failed" || details["to_id"] != leaderID || details["squad_id"] != squadID {
				t.Fatalf("unexpected handoff details = %v", details)
			}

			// Durable sweeper must see the unsettled recovery signal.
			if !recoveryPending(t, svc, target.comment.ID) {
				t.Fatal("recovery signal not found by ListPendingDelegatedFailureRecoveries")
			}

			// Dispatching recovery enqueues a leader task on targetIssueID.
			outcome, err := svc.dispatchDelegatedFailureRecovery(ctx, target, pgtype.UUID{})
			if err != nil || outcome != delegatedFailureRecoveryReplayed {
				t.Fatalf("dispatchDelegatedFailureRecovery = %v, %v", outcome, err)
			}
			var isLeader bool
			var taskSquad, usageSquad string
			if err := f.pool.QueryRow(ctx, `
				SELECT is_leader_task, squad_id::text, usage_squad_id::text
				FROM agent_task_queue
				WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`,
				targetIssueID, leaderID).Scan(&isLeader, &taskSquad, &usageSquad); err != nil {
				t.Fatalf("load leader recovery task: %v", err)
			}
			if !isLeader || taskSquad != squadID || usageSquad != squadID {
				t.Fatalf("recovery task is_leader=%v squad=%s usage_squad=%s, want true/%s/%s", isLeader, taskSquad, usageSquad, squadID, squadID)
			}
			if recoveryPending(t, svc, target.comment.ID) {
				t.Fatal("recovery signal still pending after leader recovery task queued")
			}
		})
	}
}
