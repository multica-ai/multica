package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type runtimeOwnerTestFixture struct {
	workspaceID      pgtype.UUID
	creatorID        pgtype.UUID
	creatorRuntimeID pgtype.UUID
	collabID         pgtype.UUID
	collabRuntimeID  pgtype.UUID
	otherID          pgtype.UUID
	otherRuntimeID   pgtype.UUID
	smartAgentA      pgtype.UUID
	smartAgentB      pgtype.UUID
	fixedAgent       pgtype.UUID
	sharedRuntimeID  pgtype.UUID
	issue            db.Issue
	seedCommentID    pgtype.UUID
	collabCommentID  pgtype.UUID
}

func cleanupROTestRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, label, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(ctx, sql, args...); err != nil {
		t.Logf("cleanup %s: %v", label, err)
	}
}

func seedRuntimeOwnerTestFixture(t *testing.T, pool *pgxpool.Pool) runtimeOwnerTestFixture {
	t.Helper()
	ctx := context.Background()
	q := db.New(pool)
	suffix := time.Now().UnixNano()

	var wsID, creatorID, collabID, otherID string
	var creatorRT, collabRT, otherRT, sharedRT string
	var smartA, smartB, fixedAg string
	var issueID, seedCommentID, collabCommentID string

	if err := pool.QueryRow(ctx, `
		INSERT INTO "user" (name, email) VALUES ('RO Creator', $1) RETURNING id
	`, fmt.Sprintf("ro-creator-%d@multica.test", suffix)).Scan(&creatorID); err != nil {
		t.Fatalf("seed creator: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO "user" (name, email) VALUES ('RO Collab', $1) RETURNING id
	`, fmt.Sprintf("ro-collab-%d@multica.test", suffix)).Scan(&collabID); err != nil {
		t.Fatalf("seed collab: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO "user" (name, email) VALUES ('RO Other', $1) RETURNING id
	`, fmt.Sprintf("ro-other-%d@multica.test", suffix)).Scan(&otherID); err != nil {
		t.Fatalf("seed other: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug) VALUES ('ro test ws', $1) RETURNING id
	`, fmt.Sprintf("ro-test-%d", suffix)).Scan(&wsID); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}

	t.Cleanup(func() {
		c := context.Background()
		if issueID != "" {
			cleanupROTestRows(t, c, pool, "ro tasks", `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
			cleanupROTestRows(t, c, pool, "ro comments", `DELETE FROM comment WHERE issue_id = $1`, issueID)
			cleanupROTestRows(t, c, pool, "ro issue", `DELETE FROM issue WHERE id = $1`, issueID)
		}
		cleanupROTestRows(t, c, pool, "ro agents", `DELETE FROM agent WHERE workspace_id = $1`, wsID)
		cleanupROTestRows(t, c, pool, "ro runtimes", `DELETE FROM agent_runtime WHERE workspace_id = $1`, wsID)
		cleanupROTestRows(t, c, pool, "ro members", `DELETE FROM member WHERE workspace_id = $1`, wsID)
		cleanupROTestRows(t, c, pool, "ro workspace", `DELETE FROM workspace WHERE id = $1`, wsID)
		cleanupROTestRows(t, c, pool, "ro users", `DELETE FROM "user" WHERE id IN ($1, $2, $3)`, creatorID, collabID, otherID)
	})

	if _, err := pool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role)
		VALUES ($1, $2, 'owner'), ($1, $3, 'member'), ($1, $4, 'member')
	`, wsID, creatorID, collabID, otherID); err != nil {
		t.Fatalf("seed members: %v", err)
	}

	insertRuntime := func(name, ownerID, visibility string) string {
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO agent_runtime (
				workspace_id, name, runtime_mode, provider, status, device_info, metadata, owner_id, visibility
			) VALUES ($1, $2, 'local', 'claude', 'online', '', '{}'::jsonb, $3, $4)
			RETURNING id
		`, wsID, name, ownerID, visibility).Scan(&id); err != nil {
			t.Fatalf("seed runtime %s: %v", name, err)
		}
		return id
	}
	creatorRT = insertRuntime("creator-rt", creatorID, "private")
	collabRT = insertRuntime("collab-rt", collabID, "private")
	otherRT = insertRuntime("other-rt", otherID, "private")
	sharedRT = insertRuntime("shared-rt", creatorID, "public")

	insertAgent := func(name string, share bool, runtimeID *string) string {
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO agent (
				workspace_id, name, runtime_mode, runtime_config,
				runtime_id, recommended_cli, visibility, permission_mode, max_concurrent_tasks, owner_id,
				instructions, custom_env, custom_args, share_runtime
			)
			VALUES ($1, $2, 'local', '{}'::jsonb,
			        $3, 'claude', 'workspace', 'public_to', 1, $4, '', '{}'::jsonb, '[]'::jsonb, $5)
			RETURNING id
		`, wsID, name, runtimeID, creatorID, share).Scan(&id); err != nil {
			t.Fatalf("seed agent %s: %v", name, err)
		}
		return id
	}
	smartA = insertAgent("smart-a", false, nil)
	smartB = insertAgent("smart-b", false, nil)
	fixedAg = insertAgent("fixed-hop", true, &sharedRT)

	for _, ag := range []string{smartA, smartB} {
		for _, pair := range [][2]string{{creatorID, creatorRT}, {collabID, collabRT}, {otherID, otherRT}} {
			if _, err := pool.Exec(ctx, `
				INSERT INTO agent_user_runtime_config (
					agent_id, user_id, runtime_id, runtime_config, max_concurrent_tasks
				) VALUES ($1, $2, $3, '{}'::jsonb, 1)
			`, ag, pair[0], pair[1]); err != nil {
				t.Fatalf("seed user runtime config: %v", err)
			}
		}
	}

	if err := pool.QueryRow(ctx, `
		INSERT INTO issue (
			workspace_id, number, title, creator_type, creator_id, assignee_type, assignee_id, status, priority
		) VALUES ($1, (SELECT COALESCE(MAX(number), 0) + 1 FROM issue WHERE workspace_id = $1), 'runtime owner issue', 'member', $2, 'agent', $3, 'todo', 'none')
		RETURNING id
	`, wsID, creatorID, smartA).Scan(&issueID); err != nil {
		t.Fatalf("seed issue: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content)
		VALUES ($1, $2, 'member', $3, 'creator seed comment') RETURNING id
	`, issueID, wsID, creatorID).Scan(&seedCommentID); err != nil {
		t.Fatalf("seed creator comment: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content)
		VALUES ($1, $2, 'member', $3, 'collab plain comment') RETURNING id
	`, issueID, wsID, collabID).Scan(&collabCommentID); err != nil {
		t.Fatalf("seed collab comment: %v", err)
	}

	issue, err := q.GetIssue(ctx, util.MustParseUUID(issueID))
	if err != nil {
		t.Fatalf("load issue: %v", err)
	}

	return runtimeOwnerTestFixture{
		workspaceID:      util.MustParseUUID(wsID),
		creatorID:        util.MustParseUUID(creatorID),
		creatorRuntimeID: util.MustParseUUID(creatorRT),
		collabID:         util.MustParseUUID(collabID),
		collabRuntimeID:  util.MustParseUUID(collabRT),
		otherID:          util.MustParseUUID(otherID),
		otherRuntimeID:   util.MustParseUUID(otherRT),
		smartAgentA:      util.MustParseUUID(smartA),
		smartAgentB:      util.MustParseUUID(smartB),
		fixedAgent:       util.MustParseUUID(fixedAg),
		sharedRuntimeID:  util.MustParseUUID(sharedRT),
		issue:            issue,
		seedCommentID:    util.MustParseUUID(seedCommentID),
		collabCommentID:  util.MustParseUUID(collabCommentID),
	}
}

func TestCrossIssueAgentCommentDoesNotOverrideRuntimeOwner(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := context.Background()
	q := db.New(pool)
	fx := seedRuntimeOwnerTestFixture(t, pool)
	svc := NewTaskService(q, pool, nil, events.New())

	var foreignIssueID, foreignTaskID, crossCommentID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO issue (
			workspace_id, number, title, creator_type, creator_id, status, priority
		) VALUES ($1, (SELECT COALESCE(MAX(number), 0) + 1 FROM issue WHERE workspace_id = $1), 'foreign issue', 'member', $2, 'todo', 'none')
		RETURNING id
	`, fx.workspaceID, fx.collabID).Scan(&foreignIssueID); err != nil {
		t.Fatalf("seed foreign issue: %v", err)
	}
	t.Cleanup(func() {
		c := context.Background()
		cleanupROTestRows(t, c, pool, "foreign tasks", `DELETE FROM agent_task_queue WHERE issue_id = $1`, foreignIssueID)
		cleanupROTestRows(t, c, pool, "foreign issue", `DELETE FROM issue WHERE id = $1`, foreignIssueID)
	})
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority,
			originator_user_id, accountable_user_id, runtime_config_source, context
		) VALUES (
			$1, $2, $3, 'completed', 0, $4::uuid, $4::uuid, 'user_override',
			jsonb_build_object('execution_member_user_id', $4::text, 'runtime_override_user_id', $4::text)
		) RETURNING id
	`, fx.smartAgentA, fx.collabRuntimeID, foreignIssueID, fx.collabID).Scan(&foreignTaskID); err != nil {
		t.Fatalf("seed foreign task: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, source_task_id)
		VALUES ($1, $2, 'agent', $3, 'cross-issue comment', $4)
		RETURNING id
	`, fx.issue.ID, fx.workspaceID, fx.smartAgentA, foreignTaskID).Scan(&crossCommentID); err != nil {
		t.Fatalf("seed cross-issue comment: %v", err)
	}

	task, err := svc.EnqueueTaskForMention(ctx, fx.issue, fx.smartAgentB, util.MustParseUUID(crossCommentID), OriginNamed)
	if err != nil {
		t.Fatalf("EnqueueTaskForMention: %v", err)
	}
	if task.RuntimeID != fx.creatorRuntimeID {
		t.Fatalf("cross-issue comment runtime = %s, want creator runtime %s", util.UUIDToString(task.RuntimeID), util.UUIDToString(fx.creatorRuntimeID))
	}
	if TaskContextRuntimeOverride(task).Valid {
		t.Fatalf("cross-issue comment must not stamp runtime_override_user_id, got %s", util.UUIDToString(TaskContextRuntimeOverride(task)))
	}
}

func TestOneShotRuntimeOverridePropagatesAcrossSameIssueAgentChainAndResets(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := context.Background()
	q := db.New(pool)
	fx := seedRuntimeOwnerTestFixture(t, pool)
	svc := NewTaskService(q, pool, nil, events.New())

	// Step 1: explicit one-shot override by collaborator on smartAgentA.
	firstTask, err := svc.enqueueMentionTaskWithCommentPlan(
		ctx, fx.issue, fx.smartAgentA, fx.collabCommentID, nil, false, pgtype.UUID{},
		false, "", RunActor{UserID: fx.collabID}, pgtype.UUID{}, fx.collabID, pgtype.UUID{},
		OriginNamed, false, false, nil,
	)
	if err != nil {
		t.Fatalf("enqueue override task: %v", err)
	}
	if firstTask.RuntimeID != fx.collabRuntimeID {
		t.Fatalf("override task runtime = %s, want collab runtime %s", util.UUIDToString(firstTask.RuntimeID), util.UUIDToString(fx.collabRuntimeID))
	}
	if TaskContextRuntimeOverride(firstTask) != fx.collabID {
		t.Fatalf("override task missing runtime_override_user_id = %s", util.UUIDToString(fx.collabID))
	}

	// Step 2: smartAgentA replies and hands off to fixedAgent (intermediate fixed hop).
	var commentA, commentFixed string
	if err := pool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, source_task_id)
		VALUES ($1, $2, 'agent', $3, 'agent A -> fixed', $4) RETURNING id
	`, fx.issue.ID, fx.workspaceID, fx.smartAgentA, firstTask.ID).Scan(&commentA); err != nil {
		t.Fatalf("seed comment A: %v", err)
	}
	fixedTask, err := svc.EnqueueTaskForMention(ctx, fx.issue, fx.fixedAgent, util.MustParseUUID(commentA), OriginNamed)
	if err != nil {
		t.Fatalf("enqueue fixed hop: %v", err)
	}
	if fixedTask.RuntimeID != fx.sharedRuntimeID {
		t.Fatalf("fixed hop runtime = %s, want shared runtime %s", util.UUIDToString(fixedTask.RuntimeID), util.UUIDToString(fx.sharedRuntimeID))
	}
	if TaskContextRuntimeOverride(fixedTask) != fx.collabID {
		t.Fatalf("fixed hop lost runtime_override_user_id = %s", util.UUIDToString(TaskContextRuntimeOverride(fixedTask)))
	}

	// Step 3: fixedAgent replies and hands off to smartAgentB -> still uses collaborator's override.
	if err := pool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, source_task_id)
		VALUES ($1, $2, 'agent', $3, 'fixed -> agent B', $4) RETURNING id
	`, fx.issue.ID, fx.workspaceID, fx.fixedAgent, fixedTask.ID).Scan(&commentFixed); err != nil {
		t.Fatalf("seed fixed comment: %v", err)
	}
	hopTaskB, err := svc.EnqueueTaskForMention(ctx, fx.issue, fx.smartAgentB, util.MustParseUUID(commentFixed), OriginNamed)
	if err != nil {
		t.Fatalf("enqueue smartB hop: %v", err)
	}
	if hopTaskB.RuntimeID != fx.collabRuntimeID {
		t.Fatalf("smartB hop runtime = %s, want collab runtime %s", util.UUIDToString(hopTaskB.RuntimeID), util.UUIDToString(fx.collabRuntimeID))
	}
	if TaskContextRuntimeOverride(hopTaskB) != fx.collabID {
		t.Fatalf("smartB hop lost runtime_override_user_id = %s", util.UUIDToString(TaskContextRuntimeOverride(hopTaskB)))
	}

	// Complete smartAgentA's override task and post a plain member comment -> reverts to creator.
	if _, err := pool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, firstTask.ID); err != nil {
		t.Fatalf("complete first task: %v", err)
	}
	plainTask, err := svc.EnqueueTaskForIssue(ctx, fx.issue, fx.collabCommentID)
	if err != nil {
		t.Fatalf("enqueue plain followup: %v", err)
	}
	if plainTask.RuntimeID != fx.creatorRuntimeID {
		t.Fatalf("plain followup runtime = %s, want creator runtime %s", util.UUIDToString(plainTask.RuntimeID), util.UUIDToString(fx.creatorRuntimeID))
	}
	if TaskContextRuntimeOverride(plainTask).Valid {
		t.Fatalf("plain followup must clear runtime_override_user_id, got %s", util.UUIDToString(TaskContextRuntimeOverride(plainTask)))
	}
	if TaskContextExecutionMember(plainTask) != fx.creatorID {
		t.Fatalf("plain followup execution_member_user_id = %s, want creator %s", util.UUIDToString(TaskContextExecutionMember(plainTask)), util.UUIDToString(fx.creatorID))
	}
}

func TestPersistentRuntimeOwnerSupersedesOverrideAndResetsToCreator(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := context.Background()
	q := db.New(pool)
	fx := seedRuntimeOwnerTestFixture(t, pool)
	svc := NewTaskService(q, pool, nil, events.New())

	// Seed a one-shot override task under collaborator.
	overrideTask, err := svc.enqueueMentionTaskWithCommentPlan(
		ctx, fx.issue, fx.smartAgentA, fx.collabCommentID, nil, false, pgtype.UUID{},
		false, "", RunActor{UserID: fx.collabID}, pgtype.UUID{}, fx.collabID, pgtype.UUID{},
		OriginNamed, false, false, nil,
	)
	if err != nil {
		t.Fatalf("enqueue override task: %v", err)
	}
	var agentCommentID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, source_task_id)
		VALUES ($1, $2, 'agent', $3, 'post-override agent reply', $4) RETURNING id
	`, fx.issue.ID, fx.workspaceID, fx.smartAgentA, overrideTask.ID).Scan(&agentCommentID); err != nil {
		t.Fatalf("seed agent reply: %v", err)
	}

	// Switch persistent runtime_owner_user_id to otherID AFTER overrideTask was created.
	updatedIssue, err := q.UpdateIssue(ctx, db.UpdateIssueParams{
		ID:                    fx.issue.ID,
		SetRuntimeOwnerUserID: pgtype.Bool{Bool: true, Valid: true},
		RuntimeOwnerUserID:    fx.otherID,
	})
	if err != nil {
		t.Fatalf("update persistent runtime owner: %v", err)
	}

	// Ensure updated_at >= overrideTask.created_at in case clocks tie within a microsecond.
	if updatedIssue.RuntimeOwnerUpdatedAt.Time.Before(overrideTask.CreatedAt.Time) {
		t.Fatalf("runtime_owner_updated_at %v preceded override task created_at %v", updatedIssue.RuntimeOwnerUpdatedAt.Time, overrideTask.CreatedAt.Time)
	}

	nextTask, err := svc.EnqueueTaskForMention(ctx, updatedIssue, fx.smartAgentB, util.MustParseUUID(agentCommentID), OriginNamed)
	if err != nil {
		t.Fatalf("enqueue after persistent owner switch: %v", err)
	}
	if nextTask.RuntimeID != fx.otherRuntimeID {
		t.Fatalf("after persistent owner switch runtime = %s, want other runtime %s", util.UUIDToString(nextTask.RuntimeID), util.UUIDToString(fx.otherRuntimeID))
	}
	if TaskContextRuntimeOverride(nextTask).Valid {
		t.Fatalf("superseded override must not propagate, got %s", util.UUIDToString(TaskContextRuntimeOverride(nextTask)))
	}

	// Clearing persistent runtime_owner_user_id reverts back to creator.
	clearedIssue, err := q.UpdateIssue(ctx, db.UpdateIssueParams{
		ID:                    fx.issue.ID,
		SetRuntimeOwnerUserID: pgtype.Bool{Bool: true, Valid: true},
		RuntimeOwnerUserID:    pgtype.UUID{},
	})
	if err != nil {
		t.Fatalf("clear persistent runtime owner: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, nextTask.ID); err != nil {
		t.Fatalf("complete next task: %v", err)
	}
	revertedTask, err := svc.EnqueueTaskForMention(ctx, clearedIssue, fx.smartAgentB, fx.collabCommentID, OriginNamed)
	if err != nil {
		t.Fatalf("enqueue after clear: %v", err)
	}
	if revertedTask.RuntimeID != fx.creatorRuntimeID {
		t.Fatalf("after clear runtime = %s, want creator runtime %s", util.UUIDToString(revertedTask.RuntimeID), util.UUIDToString(fx.creatorRuntimeID))
	}
}

func TestCollaboratorRerunKeepsDefaultOwnerAndOriginlessFallsBack(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := context.Background()
	q := db.New(pool)
	fx := seedRuntimeOwnerTestFixture(t, pool)
	svc := NewTaskService(q, pool, nil, events.New())

	rerunTask, err := svc.enqueueRerunTask(
		ctx, fx.issue, fx.smartAgentA, fx.collabCommentID, nil, false, pgtype.UUID{},
		fx.collabID, pgtype.UUID{}, OriginDerived, true,
	)
	if err != nil {
		t.Fatalf("enqueueRerunTask: %v", err)
	}
	if rerunTask.RuntimeID != fx.creatorRuntimeID {
		t.Fatalf("collaborator rerun runtime = %s, want creator runtime %s", util.UUIDToString(rerunTask.RuntimeID), util.UUIDToString(fx.creatorRuntimeID))
	}
	if rerunTask.OriginatorUserID != fx.collabID {
		t.Fatalf("collaborator rerun originator = %s, want collaborator %s", util.UUIDToString(rerunTask.OriginatorUserID), util.UUIDToString(fx.collabID))
	}

	// Originless issue with no default owner and no prior task history falls back to actor.
	var originlessID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO issue (
			workspace_id, number, title, creator_type, creator_id, assignee_type, assignee_id, status, priority
		) VALUES ($1, (SELECT COALESCE(MAX(number), 0) + 1 FROM issue WHERE workspace_id = $1), 'originless issue', 'agent', $2, 'agent', $2, 'todo', 'none')
		RETURNING id
	`, fx.workspaceID, fx.smartAgentA).Scan(&originlessID); err != nil {
		t.Fatalf("seed originless issue: %v", err)
	}
	t.Cleanup(func() {
		c := context.Background()
		cleanupROTestRows(t, c, pool, "originless tasks", `DELETE FROM agent_task_queue WHERE issue_id = $1`, originlessID)
		cleanupROTestRows(t, c, pool, "originless issue", `DELETE FROM issue WHERE id = $1`, originlessID)
	})
	originless, err := q.GetIssue(ctx, util.MustParseUUID(originlessID))
	if err != nil {
		t.Fatalf("load originless issue: %v", err)
	}
	fallbackTask, err := svc.enqueueRerunTask(
		ctx, originless, fx.smartAgentA, pgtype.UUID{}, nil, false, pgtype.UUID{},
		fx.collabID, pgtype.UUID{}, OriginDerived, true,
	)
	if err != nil {
		t.Fatalf("originless enqueueRerunTask: %v", err)
	}
	if fallbackTask.RuntimeID != fx.collabRuntimeID {
		t.Fatalf("originless rerun runtime = %s, want actor runtime %s", util.UUIDToString(fallbackTask.RuntimeID), util.UUIDToString(fx.collabRuntimeID))
	}
}

func TestDelegatedFailureRecoveryPreservesOverrideAndExecutionMember(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := context.Background()
	q := db.New(pool)
	fx := seedRuntimeOwnerTestFixture(t, pool)
	svc := NewTaskService(q, pool, nil, events.New())

	sourceTask, err := svc.EnqueueTaskForIssue(ctx, fx.issue, fx.collabCommentID)
	if err != nil {
		t.Fatalf("seed source task: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, sourceTask.ID); err != nil {
		t.Fatalf("complete source task: %v", err)
	}

	var failedTaskID, recoveryCommentID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, trigger_comment_id,
			originator_user_id, accountable_user_id, runtime_config_source, context
		) VALUES (
			$1, $2, $3, 'failed', 0, $4,
			$5::uuid, $5::uuid, 'user_override',
			jsonb_build_object('execution_member_user_id', $6::text, 'runtime_override_user_id', $6::text)
		) RETURNING id
	`, fx.smartAgentA, fx.collabRuntimeID, fx.issue.ID, fx.collabCommentID, fx.creatorID, fx.collabID).Scan(&failedTaskID); err != nil {
		t.Fatalf("seed failed task: %v", err)
	}
	failedTask, err := q.GetAgentTask(ctx, util.MustParseUUID(failedTaskID))
	if err != nil {
		t.Fatalf("load failed task: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content)
		VALUES ($1, $2, 'system', $3, 'delegated failure recovery') RETURNING id
	`, fx.issue.ID, fx.workspaceID, fx.smartAgentA).Scan(&recoveryCommentID); err != nil {
		t.Fatalf("seed recovery comment: %v", err)
	}
	recoveryComment, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
		ID:          util.MustParseUUID(recoveryCommentID),
		WorkspaceID: fx.workspaceID,
	})
	if err != nil {
		t.Fatalf("load recovery comment: %v", err)
	}
	agent, err := q.GetAgent(ctx, fx.smartAgentA)
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}

	outcome, err := svc.dispatchDelegatedFailureRecovery(ctx, &delegatedFailureRecoveryTarget{
		failed:  failedTask,
		source:  sourceTask,
		issue:   fx.issue,
		agent:   agent,
		comment: recoveryComment,
	}, pgtype.UUID{})
	if err != nil {
		t.Fatalf("dispatchDelegatedFailureRecovery: %v", err)
	}
	if outcome != delegatedFailureRecoveryReplayed {
		t.Fatalf("recovery outcome = %v, want replayed", outcome)
	}

	var gotTask db.AgentTaskQueue
	if err := pool.QueryRow(ctx, `
		SELECT id, runtime_id, originator_user_id, context
		FROM agent_task_queue
		WHERE issue_id = $1 AND trigger_comment_id = $2
	`, fx.issue.ID, recoveryComment.ID).Scan(&gotTask.ID, &gotTask.RuntimeID, &gotTask.OriginatorUserID, &gotTask.Context); err != nil {
		t.Fatalf("load recovery task: %v", err)
	}
	if gotTask.RuntimeID != fx.collabRuntimeID {
		t.Fatalf("recovery runtime = %s, want override runtime %s", util.UUIDToString(gotTask.RuntimeID), util.UUIDToString(fx.collabRuntimeID))
	}
	if TaskContextRuntimeOverride(gotTask) != fx.collabID {
		t.Fatalf("recovery lost runtime_override_user_id = %s", util.UUIDToString(TaskContextRuntimeOverride(gotTask)))
	}
	if TaskContextExecutionMember(gotTask) != fx.collabID {
		t.Fatalf("recovery execution_member_user_id = %s, want %s", util.UUIDToString(TaskContextExecutionMember(gotTask)), util.UUIDToString(fx.collabID))
	}
}

func TestDepartedMemberFailsClosedStickyScopingAndPrivateClaim(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := context.Background()
	q := db.New(pool)
	fx := seedRuntimeOwnerTestFixture(t, pool)
	svc := NewTaskService(q, pool, nil, events.New())

	// 1. GetLatestIssueTaskStickyRuntime scopes by owner_user_id.
	var creatorTaskID, collabTaskID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority,
			originator_user_id, accountable_user_id, runtime_config_source,
			context, started_at
		) VALUES (
			$1, $2, $3, 'completed', 0, $4::uuid, $4::uuid, 'user_override',
			jsonb_build_object('execution_member_user_id', $5::text),
			now() - interval '10 seconds'
		) RETURNING id
	`, fx.smartAgentA, fx.creatorRuntimeID, fx.issue.ID, fx.collabID, fx.creatorID).Scan(&creatorTaskID); err != nil {
		t.Fatalf("seed creator sticky task: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority,
			originator_user_id, accountable_user_id, runtime_config_source,
			started_at
		) VALUES (
			$1, $2, $3, 'completed', 0, $4, $4, 'user_override', now()
		) RETURNING id
	`, fx.smartAgentA, fx.collabRuntimeID, fx.issue.ID, fx.collabID).Scan(&collabTaskID); err != nil {
		t.Fatalf("seed collab sticky task: %v", err)
	}

	gotCreatorSticky, ok := svc.stickyRuntimeForContinuation(ctx, fx.issue.ID, fx.smartAgentA, fx.creatorID)
	if !ok || util.UUIDToString(gotCreatorSticky.SourceTaskID) != creatorTaskID {
		t.Fatalf("sticky for creator = (%v, %s), want %s", ok, util.UUIDToString(gotCreatorSticky.SourceTaskID), creatorTaskID)
	}
	gotCollabSticky, ok := svc.stickyRuntimeForContinuation(ctx, fx.issue.ID, fx.smartAgentA, fx.collabID)
	if !ok || util.UUIDToString(gotCollabSticky.SourceTaskID) != collabTaskID {
		t.Fatalf("sticky for collab = (%v, %s), want %s", ok, util.UUIDToString(gotCollabSticky.SourceTaskID), collabTaskID)
	}

	// 2. Private runtime claim allows creator's runtime to claim a collaborator-triggered task via execution_member_user_id.
	var claimTaskID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority,
			originator_user_id, accountable_user_id, runtime_config_source,
			context, created_at
		) VALUES (
			$1, $2, $3, 'queued', 4, $4::uuid, $4::uuid, 'user_override',
			jsonb_build_object('execution_member_user_id', $5::text),
			now()
		) RETURNING id
	`, fx.smartAgentA, fx.creatorRuntimeID, fx.issue.ID, fx.collabID, fx.creatorID).Scan(&claimTaskID); err != nil {
		t.Fatalf("seed queued private-runtime task: %v", err)
	}
	claimed, err := svc.ClaimTaskForRuntime(ctx, fx.creatorRuntimeID)
	if err != nil || claimed == nil || util.UUIDToString(claimed.ID) != claimTaskID {
		t.Fatalf("creator private runtime failed to claim execution_member task (claimed=%v, err=%v)", claimed, err)
	}

	// 3. Departed member fails closed in ResolveEffectiveRuntimeConfig.
	if _, err := pool.Exec(ctx, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, fx.workspaceID, fx.creatorID); err != nil {
		t.Fatalf("remove creator membership: %v", err)
	}
	agent, err := q.GetAgent(ctx, fx.smartAgentA)
	if err != nil {
		t.Fatalf("load smart agent: %v", err)
	}
	_, resolveErr := ResolveEffectiveRuntimeConfig(ctx, q, agent, fx.creatorID, nil)
	status, _, isRes := RuntimeConfigResolutionFromError(resolveErr)
	if !isRes || status != RuntimeConfigResolutionNoUserRuntime {
		t.Fatalf("departed member resolution = (%v, %v, %v), want no_user_runtime", status, isRes, resolveErr)
	}
}

func TestRevokedPrivateProjectRuntimeOwnerSkipsRecoveryAndAutoRetry(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := context.Background()
	q := db.New(pool)
	fx := seedRuntimeOwnerTestFixture(t, pool)
	svc := NewTaskService(q, pool, nil, events.New())
	svc.TxStarter = pool

	var projectID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO project (workspace_id, title, visibility, lead_type, lead_id, creator_type, creator_id)
		VALUES ($1, 'ro private revoke proj', 'private', 'member', $2, 'member', $2)
		RETURNING id
	`, fx.workspaceID, fx.creatorID).Scan(&projectID); err != nil {
		t.Fatalf("seed private project: %v", err)
	}
	t.Cleanup(func() {
		cleanupROTestRows(t, context.Background(), pool, "ro private project", `DELETE FROM project WHERE id = $1`, projectID)
	})
	if _, err := pool.Exec(ctx, `
		INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
		VALUES ($1, $2, $3, $3)
	`, fx.workspaceID, projectID, fx.creatorID); err != nil {
		t.Fatalf("add creator to private project: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE issue SET project_id = $2 WHERE id = $1`, fx.issue.ID, projectID); err != nil {
		t.Fatalf("attach issue to private project: %v", err)
	}
	issue, err := q.GetIssue(ctx, fx.issue.ID)
	if err != nil {
		t.Fatalf("reload issue: %v", err)
	}
	agent, err := q.GetAgent(ctx, fx.smartAgentA)
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}

	// Seed a failed task whose execution/override member is collabID (NOT in private project).
	var sourceTaskID, failedTaskID, recoveryCommentID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, trigger_comment_id,
			originator_user_id, accountable_user_id, runtime_config_source, completed_at
		) VALUES ($1, $2, $3, 'completed', 0, $4, $5, $5, 'user_override', now())
		RETURNING id
	`, fx.smartAgentA, fx.creatorRuntimeID, issue.ID, fx.seedCommentID, fx.creatorID).Scan(&sourceTaskID); err != nil {
		t.Fatalf("seed source task: %v", err)
	}
	sourceTask, err := q.GetAgentTask(ctx, util.MustParseUUID(sourceTaskID))
	if err != nil {
		t.Fatalf("load source task: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, trigger_comment_id,
			originator_user_id, accountable_user_id, runtime_config_source,
			failure_reason, attempt, max_attempts, context
		) VALUES (
			$1, $2, $3, 'failed', 0, $4, $5::uuid, $5::uuid, 'user_override',
			'provider_network', 1, 3,
			jsonb_build_object('execution_member_user_id', $6::text, 'runtime_override_user_id', $6::text)
		) RETURNING id
	`, fx.smartAgentA, fx.collabRuntimeID, issue.ID, fx.collabCommentID, fx.creatorID, fx.collabID).Scan(&failedTaskID); err != nil {
		t.Fatalf("seed failed task: %v", err)
	}
	failedTask, err := q.GetAgentTask(ctx, util.MustParseUUID(failedTaskID))
	if err != nil {
		t.Fatalf("load failed task: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content)
		VALUES ($1, $2, 'system', $3, 'recovery after revoke') RETURNING id
	`, issue.ID, fx.workspaceID, fx.smartAgentA).Scan(&recoveryCommentID); err != nil {
		t.Fatalf("seed recovery comment: %v", err)
	}
	recoveryComment, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
		ID:          util.MustParseUUID(recoveryCommentID),
		WorkspaceID: fx.workspaceID,
	})
	if err != nil {
		t.Fatalf("load recovery comment: %v", err)
	}

	// 1. Delegated failure recovery refuses to enqueue for revoked runtime owner.
	outcome, err := svc.dispatchDelegatedFailureRecovery(ctx, &delegatedFailureRecoveryTarget{
		failed:  failedTask,
		source:  sourceTask,
		issue:   issue,
		agent:   agent,
		comment: recoveryComment,
	}, pgtype.UUID{})
	if err != nil {
		t.Fatalf("dispatchDelegatedFailureRecovery returned error: %v", err)
	}
	if outcome != delegatedFailureRecoveryCovered {
		t.Fatalf("recovery outcome = %v, want covered (skipped)", outcome)
	}

	// 2. MaybeRetryFailedTask refuses to create retry for revoked execution member.
	retryChild, err := svc.MaybeRetryFailedTask(ctx, failedTask)
	if err != nil {
		t.Fatalf("MaybeRetryFailedTask returned error: %v", err)
	}
	if retryChild != nil {
		t.Fatalf("expected no retry task for revoked runtime owner, got %s", util.UUIDToString(retryChild.ID))
	}
}
