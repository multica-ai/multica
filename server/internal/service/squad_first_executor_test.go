package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSquadFirstExecutorMarkerIgnoresBillingUsageSquadID(t *testing.T) {
	squadID := util.MustParseUUID("11111111-1111-4111-8111-111111111111")
	issueID := util.MustParseUUID("22222222-2222-4222-8222-222222222222")

	// Personal sub-issue created inside a squad task inherits usage_squad_id
	// for billing but carries NO squad_first_executor_squad_id context marker.
	personalTask := db.AgentTaskQueue{
		IssueID:             issueID,
		UsageSquadID:        squadID,
		TriggerEvidenceKind: pgtype.Text{String: string(attribution.EvidenceIssueAssignment), Valid: true},
	}
	if IsSquadFirstExecutorTask(personalTask) {
		t.Fatal("personal task with only billing usage_squad_id must not be classified as squad first-executor")
	}

	// Explicit first-executor task carries the context marker.
	firstExecTask := personalTask
	firstExecTask.Context = []byte(`{"squad_first_executor_squad_id":"11111111-1111-4111-8111-111111111111"}`)
	gotSquad, ok := SquadFirstExecutorSquadID(firstExecTask)
	if !ok || gotSquad != squadID {
		t.Fatalf("SquadFirstExecutorSquadID = (%v, %v), want (%v, true)", gotSquad, ok, squadID)
	}
}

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
		name          string
		mode          string
		origin        string // "chat" | "dual_role_chat" | "human" | "cross_issue"
		wantRecovery  bool
		wantParentNil bool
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
					is_leader_task, squad_id, usage_squad_id, context
				)
				VALUES ($1, $2, $3, 'failed', 0, 1, 1, $4, $4, 'delegation', $5, $6, $3, false, NULL, $7, jsonb_build_object('squad_first_executor_squad_id', $7::uuid::text))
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

// TestDelegatedFailureRecoveryChecksCurrentLeaderInvocationPermission verifies
// that when direct-squad failure recovery resolves the squad's current leader,
// it re-checks the original human originator's invocation permission before
// both merging into a pending task and creating a new recovery task.
func TestDelegatedFailureRecoveryChecksCurrentLeaderInvocationPermission(t *testing.T) {
	ctx := context.Background()

	seedSquadFailure := func(t *testing.T, leaderOwnerID, leaderPermMode string, grantWorkspaceTarget bool) (
		f *delegatedFailureFixture, svc *TaskService, squadID, leaderID, targetIssueID string, failedID pgtype.UUID,
	) {
		t.Helper()
		f, svc = seedDelegatedFailureFixture(t)
		if leaderOwnerID == "" {
			leaderOwnerID = f.userID
		}
		if err := f.pool.QueryRow(ctx, `
			INSERT INTO agent (
				workspace_id, name, runtime_mode, runtime_config, runtime_id, visibility,
				permission_mode, max_concurrent_tasks, owner_id, instructions, custom_env, custom_args
			)
			VALUES ($1, 'perm-leader', 'cloud', '{}'::jsonb, $2, 'workspace', $3, 1, $4, '', '{}'::jsonb, '[]'::jsonb)
			RETURNING id`, f.workspaceID, f.runtimeID, leaderPermMode, leaderOwnerID).Scan(&leaderID); err != nil {
			t.Fatalf("seed leader: %v", err)
		}
		if grantWorkspaceTarget {
			if _, err := f.pool.Exec(ctx, `
				INSERT INTO agent_invocation_target (agent_id, target_type, target_id)
				VALUES ($1, 'workspace', $2)`, leaderID, f.workspaceID); err != nil {
				t.Fatalf("grant workspace target: %v", err)
			}
		}
		if err := f.pool.QueryRow(ctx, `
			INSERT INTO squad (workspace_id, name, description, leader_id, creator_id, handoff_mode)
			VALUES ($1, 'perm-check squad', '', $2, $3, 'direct')
			RETURNING id`, f.workspaceID, leaderID, f.userID).Scan(&squadID); err != nil {
			t.Fatalf("seed squad: %v", err)
		}
		t.Cleanup(func() {
			f.pool.Exec(context.Background(), `DELETE FROM squad_member WHERE squad_id = $1`, squadID)
			f.pool.Exec(context.Background(), testutil.DeleteSquadByID, squadID)
		})
		if _, err := f.pool.Exec(ctx, `INSERT INTO squad_member (squad_id, member_type, member_id) VALUES ($1, 'agent', $2)`, squadID, f.worker); err != nil {
			t.Fatalf("seed squad member: %v", err)
		}
		if err := f.pool.QueryRow(ctx, `
			INSERT INTO issue (workspace_id, number, title, status, priority, assignee_type, assignee_id, creator_type, creator_id)
			VALUES ($1, 9010, 'perm-check target', 'in_progress', 'none', 'squad', $2, 'member', $3)
			RETURNING id`, f.workspaceID, squadID, f.userID).Scan(&targetIssueID); err != nil {
			t.Fatalf("seed target issue: %v", err)
		}
		if err := f.pool.QueryRow(ctx, `
			INSERT INTO agent_task_queue (
				agent_id, runtime_id, issue_id, status, priority, attempt, max_attempts,
				originator_user_id, accountable_user_id, originator_source,
				trigger_evidence_kind, trigger_evidence_ref_id,
				is_leader_task, squad_id, usage_squad_id, context
			)
			VALUES ($1, $2, $3, 'failed', 0, 1, 1, $4, $4, 'direct_human', $5, $3, false, NULL, $6, jsonb_build_object('squad_first_executor_squad_id', $6::uuid::text))
			RETURNING id`,
			f.worker, f.runtimeID, targetIssueID, f.userID,
			string(attribution.EvidenceIssueAssignment), squadID,
		).Scan(&failedID); err != nil {
			t.Fatalf("seed failed first-executor task: %v", err)
		}
		return f, svc, squadID, leaderID, targetIssueID, failedID
	}

	seedOtherMember := func(t *testing.T, f *delegatedFailureFixture, email string) string {
		t.Helper()
		var uid string
		if err := f.pool.QueryRow(ctx, `
			INSERT INTO "user" (name, email) VALUES ('Other Owner', $1) RETURNING id`, email).Scan(&uid); err != nil {
			t.Fatalf("seed other user: %v", err)
		}
		if _, err := f.pool.Exec(ctx, `
			INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')`, f.workspaceID, uid); err != nil {
			t.Fatalf("seed other member: %v", err)
		}
		t.Cleanup(func() {
			f.pool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, uid)
		})
		return uid
	}

	t.Run("leader_swapped_to_private_agent_blocks_merge_and_create", func(t *testing.T) {
		f, svc, squadID, _, targetIssueID, failedID := seedSquadFailure(t, "", "public_to", true)
		otherUser := seedOtherMember(t, f, "swap-private-owner@example.test")

		// Seed a private replacement leader owned by otherUser (originator f.userID cannot invoke it).
		var newLeaderID string
		if err := f.pool.QueryRow(ctx, `
			INSERT INTO agent (
				workspace_id, name, runtime_mode, runtime_config, runtime_id, visibility,
				permission_mode, max_concurrent_tasks, owner_id, instructions, custom_env, custom_args
			)
			VALUES ($1, 'private-replacement-leader', 'cloud', '{}'::jsonb, $2, 'private', 'private', 1, $3, '', '{}'::jsonb, '[]'::jsonb)
			RETURNING id`, f.workspaceID, f.runtimeID, otherUser).Scan(&newLeaderID); err != nil {
			t.Fatalf("seed replacement leader: %v", err)
		}
		if _, err := f.pool.Exec(ctx, `UPDATE squad SET leader_id = $2 WHERE id = $1`, squadID, newLeaderID); err != nil {
			t.Fatalf("swap squad leader: %v", err)
		}
		// Seed an existing pending queued task for newLeaderID to prove merge is also blocked.
		var pendingTaskID string
		if err := f.pool.QueryRow(ctx, `
			INSERT INTO agent_task_queue (
				agent_id, runtime_id, issue_id, status, priority, attempt, max_attempts,
				originator_user_id, accountable_user_id, originator_source,
				is_leader_task, squad_id, usage_squad_id
			)
			VALUES ($1, $2, $3, 'queued', 0, 0, 3, $4, $4, 'direct_human', true, $5, $5)
			RETURNING id`, newLeaderID, f.runtimeID, targetIssueID, otherUser, squadID).Scan(&pendingTaskID); err != nil {
			t.Fatalf("seed pending task for new leader: %v", err)
		}

		target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
		if err != nil || target == nil || !created {
			t.Fatalf("ensureDelegatedFailureRecoveryComment = (%v, %v, %v)", target != nil, created, err)
		}
		outcome, err := svc.dispatchDelegatedFailureRecovery(ctx, target, pgtype.UUID{})
		if err != nil || outcome != delegatedFailureRecoveryCovered {
			t.Fatalf("dispatchDelegatedFailureRecovery = (%v, %v), want (covered, nil)", outcome, err)
		}
		// Pending task must NOT have absorbed the recovery comment, and no extra task may exist.
		var coalescedLen, taskCount int
		if err := f.pool.QueryRow(ctx, `SELECT cardinality(coalesced_comment_ids) FROM agent_task_queue WHERE id = $1`, pendingTaskID).Scan(&coalescedLen); err != nil {
			t.Fatalf("read pending task: %v", err)
		}
		if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, targetIssueID, newLeaderID).Scan(&taskCount); err != nil {
			t.Fatalf("count leader tasks: %v", err)
		}
		if coalescedLen != 0 || taskCount != 1 {
			t.Fatalf("unauthorized leader received recovery: coalesced=%d taskCount=%d (want 0, 1)", coalescedLen, taskCount)
		}
		if !recoveryPending(t, svc, target.comment.ID) {
			t.Fatal("recovery comment should remain pending when leader invocation is denied")
		}
	})

	t.Run("leader_permission_revoked_blocks_create", func(t *testing.T) {
		f, svc, _, leaderID, targetIssueID, failedID := seedSquadFailure(t, "", "public_to", true)
		otherUser := seedOtherMember(t, f, "revoked-leader-owner@example.test")
		if _, err := f.pool.Exec(ctx, `UPDATE agent SET owner_id = $2, visibility = 'private', permission_mode = 'private' WHERE id = $1`, leaderID, otherUser); err != nil {
			t.Fatalf("revoke leader permission: %v", err)
		}
		if _, err := f.pool.Exec(ctx, `DELETE FROM agent_invocation_target WHERE agent_id = $1`, leaderID); err != nil {
			t.Fatalf("delete invocation targets: %v", err)
		}

		target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
		if err != nil || target == nil || !created {
			t.Fatalf("ensureDelegatedFailureRecoveryComment = (%v, %v, %v)", target != nil, created, err)
		}
		outcome, err := svc.dispatchDelegatedFailureRecovery(ctx, target, pgtype.UUID{})
		if err != nil || outcome != delegatedFailureRecoveryCovered {
			t.Fatalf("dispatchDelegatedFailureRecovery = (%v, %v), want (covered, nil)", outcome, err)
		}
		var taskCount int
		if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, targetIssueID, leaderID).Scan(&taskCount); err != nil {
			t.Fatalf("count leader tasks: %v", err)
		}
		if taskCount != 0 {
			t.Fatalf("revoked leader got %d recovery tasks, want 0", taskCount)
		}
	})

	t.Run("leader_swapped_to_authorized_agent_recovers", func(t *testing.T) {
		f, svc, squadID, _, targetIssueID, failedID := seedSquadFailure(t, "", "public_to", true)
		otherUser := seedOtherMember(t, f, "swap-public-owner@example.test")
		var newLeaderID string
		if err := f.pool.QueryRow(ctx, `
			INSERT INTO agent (
				workspace_id, name, runtime_mode, runtime_config, runtime_id, visibility,
				permission_mode, max_concurrent_tasks, owner_id, instructions, custom_env, custom_args
			)
			VALUES ($1, 'public-replacement-leader', 'cloud', '{}'::jsonb, $2, 'workspace', 'public_to', 1, $3, '', '{}'::jsonb, '[]'::jsonb)
			RETURNING id`, f.workspaceID, f.runtimeID, otherUser).Scan(&newLeaderID); err != nil {
			t.Fatalf("seed public replacement leader: %v", err)
		}
		if _, err := f.pool.Exec(ctx, `INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, 'workspace', $2)`, newLeaderID, f.workspaceID); err != nil {
			t.Fatalf("grant workspace target: %v", err)
		}
		if _, err := f.pool.Exec(ctx, `UPDATE squad SET leader_id = $2 WHERE id = $1`, squadID, newLeaderID); err != nil {
			t.Fatalf("swap squad leader: %v", err)
		}

		target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
		if err != nil || target == nil || !created {
			t.Fatalf("ensureDelegatedFailureRecoveryComment = (%v, %v, %v)", target != nil, created, err)
		}
		outcome, err := svc.dispatchDelegatedFailureRecovery(ctx, target, pgtype.UUID{})
		if err != nil || outcome != delegatedFailureRecoveryReplayed {
			t.Fatalf("dispatchDelegatedFailureRecovery = (%v, %v), want (replayed, nil)", outcome, err)
		}
		var taskCount int
		if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, targetIssueID, newLeaderID).Scan(&taskCount); err != nil {
			t.Fatalf("count new leader tasks: %v", err)
		}
		if taskCount != 1 {
			t.Fatalf("authorized replacement leader got %d recovery tasks, want 1", taskCount)
		}
	})
}
