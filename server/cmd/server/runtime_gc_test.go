package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestRuntimeGC_KeepsTerminalTaskHistory(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "history")
	agentID := createRuntimeGCFixtureAgent(t, ctx, runtimeID, "history")
	if _, err := testPool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1`, agentID); err != nil {
		t.Fatalf("archive fixture agent: %v", err)
	}

	tasks := make([]string, 0, 3)
	for _, status := range []string{"completed", "failed", "cancelled"} {
		tasks = append(tasks, createRuntimeGCFixtureTask(t, ctx, runtimeID, agentID, status, true))
	}
	taskID := tasks[0]
	if _, err := testPool.Exec(ctx, `
		INSERT INTO task_message (task_id, seq, type, content)
		VALUES ($1, 1, 'assistant', 'runtime GC must preserve this transcript')
	`, taskID); err != nil {
		t.Fatalf("insert task message: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO task_usage (task_id, provider, model, input_tokens, output_tokens)
		VALUES ($1, 'test', 'runtime-gc', 10, 20)
	`, taskID); err != nil {
		t.Fatalf("insert task usage: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
		VALUES ($1, $2, $3, $4, $5, now() + interval '1 hour')
	`, "runtime-gc-"+taskID, taskID, agentID, testWorkspaceID, testUserID); err != nil {
		t.Fatalf("insert task token: %v", err)
	}

	result, err := gcRuntime(ctx, testPool, db.New(testPool), parseUUID(runtimeID))
	if err != nil {
		t.Fatalf("gcRuntime: %v", err)
	}
	if !result.deleted || result.skipReason != "" {
		t.Fatalf("gc result deleted=%v skip_reason=%q, want deleted", result.deleted, result.skipReason)
	}
	if result.workspaceID != testWorkspaceID {
		t.Fatalf("workspace id = %q, want %q", result.workspaceID, testWorkspaceID)
	}
	if len(result.teardown.CancelledTasks) != 0 {
		t.Fatalf("automatic GC cancelled %d tasks, want none", len(result.teardown.CancelledTasks))
	}

	var runtimeRows int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&runtimeRows); err != nil {
		t.Fatalf("count runtime: %v", err)
	}
	if runtimeRows != 0 {
		t.Fatalf("runtime rows = %d, want 0", runtimeRows)
	}
	var survivingAgents int
	var agentUnbound bool
	if err := testPool.QueryRow(ctx, `
		SELECT count(*), bool_and(runtime_id IS NULL)
		FROM agent WHERE id = $1
	`, agentID).Scan(&survivingAgents, &agentUnbound); err != nil {
		t.Fatalf("read archived agent: %v", err)
	}
	if survivingAgents != 1 || !agentUnbound {
		t.Fatalf("archived agent rows=%d unbound=%v, want preserved and unbound", survivingAgents, agentUnbound)
	}
	for _, id := range tasks {
		var taskRows int
		var runtimeDetached bool
		if err := testPool.QueryRow(ctx, `
			SELECT count(*), bool_and(runtime_id IS NULL)
			FROM agent_task_queue WHERE id = $1
		`, id).Scan(&taskRows, &runtimeDetached); err != nil {
			t.Fatalf("read task %s: %v", id, err)
		}
		if taskRows != 1 || !runtimeDetached {
			t.Fatalf("task %s rows=%d detached=%v, want preserved and detached", id, taskRows, runtimeDetached)
		}
	}
	for table, want := range map[string]int{"task_message": 1, "task_usage": 1, "task_token": 1} {
		var rows int
		if err := testPool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE task_id = $1`, taskID).Scan(&rows); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if rows != want {
			t.Fatalf("%s rows = %d, want %d", table, rows, want)
		}
	}
	repeated, err := gcRuntime(ctx, testPool, db.New(testPool), parseUUID(runtimeID))
	if err != nil || repeated.deleted || repeated.skipReason != "" {
		t.Fatalf("repeated GC result deleted=%v skip_reason=%q err=%v, want idempotent no-op", repeated.deleted, repeated.skipReason, err)
	}
}

func TestRuntimeGC_ProtectsEveryNonTerminalTaskStatus(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	agentID := runtimeGCFixtureAgentID(t, ctx)

	for _, status := range []string{"queued", "dispatched", "running", "waiting_local_directory", "deferred"} {
		t.Run(status, func(t *testing.T) {
			runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "blocked-"+status)
			taskID := createRuntimeGCFixtureTask(t, ctx, runtimeID, agentID, status, false)

			result, err := gcRuntime(ctx, testPool, db.New(testPool), parseUUID(runtimeID))
			if err != nil {
				t.Fatalf("gcRuntime: %v", err)
			}
			if result.deleted || result.skipReason != "non_terminal_task" {
				t.Fatalf("gc result deleted=%v skip_reason=%q, want safely task-blocked", result.deleted, result.skipReason)
			}

			var runtimeRows, taskRows int
			var taskRuntime string
			if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&runtimeRows); err != nil {
				t.Fatalf("count runtime: %v", err)
			}
			if err := testPool.QueryRow(ctx, `
				SELECT count(*), min(runtime_id::text) FROM agent_task_queue WHERE id = $1
			`, taskID).Scan(&taskRows, &taskRuntime); err != nil {
				t.Fatalf("read task: %v", err)
			}
			if runtimeRows != 1 || taskRows != 1 || taskRuntime != runtimeID {
				t.Fatalf("runtime rows=%d task rows=%d task runtime=%q; GC changed blocked data", runtimeRows, taskRows, taskRuntime)
			}
		})
	}
}

func TestRuntimeGCCandidates_ExcludeBlockedRuntimes(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	agentID := runtimeGCFixtureAgentID(t, ctx)
	drainableRuntimeID := createRuntimeGCFixtureRuntime(t, ctx, "candidate-drainable")
	blockedRuntimeID := createRuntimeGCFixtureRuntime(t, ctx, "candidate-blocked")
	activeRuntimeID := createRuntimeGCFixtureRuntime(t, ctx, "candidate-active")
	_ = createRuntimeGCFixtureAgent(t, ctx, activeRuntimeID, "candidate-active")
	archivedRuntimeID := createRuntimeGCFixtureRuntime(t, ctx, "candidate-archived")
	archivedAgentID := createRuntimeGCFixtureAgent(t, ctx, archivedRuntimeID, "candidate-archived")
	if _, err := testPool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1`, archivedAgentID); err != nil {
		t.Fatalf("archive candidate agent: %v", err)
	}
	systemRuntimeID := createRuntimeGCFixtureRuntime(t, ctx, "candidate-system")
	systemAgentID := createRuntimeGCFixtureAgent(t, ctx, systemRuntimeID, "candidate-system")
	if _, err := testPool.Exec(ctx, `UPDATE agent SET kind = 'system', system_key = $2 WHERE id = $1`, systemAgentID, "runtime_gc_candidate_"+systemAgentID); err != nil {
		t.Fatalf("convert candidate to system agent: %v", err)
	}
	_ = createRuntimeGCFixtureTask(t, ctx, blockedRuntimeID, agentID, "deferred", false)
	queries := db.New(testPool)

	candidates, err := queries.ListStaleOfflineRuntimeGCCandidates(ctx, db.ListStaleOfflineRuntimeGCCandidatesParams{
		StaleSeconds: offlineRuntimeTTLSeconds,
		MaxPerTick:   runtimeGCBatchSize,
	})
	if err != nil {
		t.Fatalf("list GC candidates: %v", err)
	}
	foundDrainable, foundArchived, foundSystem := false, false, false
	for _, id := range candidates {
		idString := util.UUIDToString(id)
		if idString == blockedRuntimeID {
			t.Fatal("non-terminal task owner entered the bounded GC batch")
		}
		if idString == activeRuntimeID {
			t.Fatal("runtime with an active user agent entered the bounded GC batch")
		}
		if idString == drainableRuntimeID {
			foundDrainable = true
		}
		if idString == archivedRuntimeID {
			foundArchived = true
		}
		if idString == systemRuntimeID {
			foundSystem = true
		}
	}
	if !foundDrainable {
		t.Fatal("drainable runtime missing from GC candidates")
	}
	if !foundArchived || !foundSystem {
		t.Fatalf("archived/system candidates found=%v/%v, want both", foundArchived, foundSystem)
	}
}

func TestRuntimeGC_ArchivedAgentTaskPinnedToAnotherRuntimeFailsClosed(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	staleRuntimeID := createRuntimeGCFixtureRuntime(t, ctx, "cross-runtime-owner")
	otherRuntimeID := createRuntimeGCFixtureRuntime(t, ctx, "cross-runtime-task")
	agentID := createRuntimeGCFixtureAgent(t, ctx, staleRuntimeID, "cross-runtime")
	if _, err := testPool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1`, agentID); err != nil {
		t.Fatalf("archive fixture agent: %v", err)
	}
	taskID := createRuntimeGCFixtureTask(t, ctx, otherRuntimeID, agentID, "queued", false)

	result, err := gcRuntime(ctx, testPool, db.New(testPool), parseUUID(staleRuntimeID))
	if err != nil {
		t.Fatalf("gcRuntime: %v", err)
	}
	if result.deleted || result.skipReason != "non_terminal_task" {
		t.Fatalf("gc result deleted=%v skip_reason=%q, want non-terminal-task skip", result.deleted, result.skipReason)
	}

	var agentRuntime, taskRuntime, taskStatus string
	if err := testPool.QueryRow(ctx, `SELECT runtime_id::text FROM agent WHERE id = $1`, agentID).Scan(&agentRuntime); err != nil {
		t.Fatalf("read agent runtime: %v", err)
	}
	if err := testPool.QueryRow(ctx, `SELECT runtime_id::text, status FROM agent_task_queue WHERE id = $1`, taskID).Scan(&taskRuntime, &taskStatus); err != nil {
		t.Fatalf("read task: %v", err)
	}
	if agentRuntime != staleRuntimeID || taskRuntime != otherRuntimeID || taskStatus != "queued" {
		t.Fatalf("GC mutated blocked data: agent runtime=%q task runtime=%q status=%q", agentRuntime, taskRuntime, taskStatus)
	}
}

func TestRuntimeGC_RechecksRuntimeEligibilityUnderLock(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "eligibility-changed")
	if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET status = 'online', last_seen_at = now() WHERE id = $1`, runtimeID); err != nil {
		t.Fatalf("bring fixture runtime online: %v", err)
	}

	result, err := gcRuntime(ctx, testPool, db.New(testPool), parseUUID(runtimeID))
	if err != nil {
		t.Fatalf("gcRuntime: %v", err)
	}
	if result.deleted || result.skipReason != "eligibility_changed" {
		t.Fatalf("gc result deleted=%v skip_reason=%q, want eligibility-changed skip", result.deleted, result.skipReason)
	}
	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&status); err != nil {
		t.Fatalf("read runtime: %v", err)
	}
	if status != "online" {
		t.Fatalf("runtime status=%q, want online", status)
	}
}

func TestRuntimeGC_DeletesSystemAgentAndRuntime(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "system-agent")
	agentID := createRuntimeGCFixtureAgent(t, ctx, runtimeID, "system-agent")
	if _, err := testPool.Exec(ctx, `
		UPDATE agent SET kind = 'system', system_key = $2 WHERE id = $1
	`, agentID, "runtime_gc_probe_"+agentID); err != nil {
		t.Fatalf("convert fixture to system agent: %v", err)
	}

	result, err := gcRuntime(ctx, testPool, db.New(testPool), parseUUID(runtimeID))
	if err != nil {
		t.Fatalf("gcRuntime: %v", err)
	}
	if !result.deleted || result.skipReason != "" {
		t.Fatalf("gc result deleted=%v skip_reason=%q, want deleted", result.deleted, result.skipReason)
	}
	var runtimeRows, agentRows int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&runtimeRows); err != nil {
		t.Fatalf("count runtime: %v", err)
	}
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent WHERE id = $1`, agentID).Scan(&agentRows); err != nil {
		t.Fatalf("count system agent: %v", err)
	}
	if runtimeRows != 0 || agentRows != 0 {
		t.Fatalf("runtime rows=%d system agent rows=%d, want both deleted", runtimeRows, agentRows)
	}
}

// Retention GC removes a machine nobody chose to give up on, so it keeps every
// Builder conversation its creator can return to (a message or a saved
// configuration) by unbinding the carrier, and still removes untouched ones.
func TestRuntimeGC_KeepsBuilderConversationsUnbound(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "builder-conversations")
	newCarrier := func(suffix string) (string, string) {
		t.Helper()
		agentID := createRuntimeGCFixtureAgent(t, ctx, runtimeID, suffix)
		if _, err := testPool.Exec(ctx, `
			UPDATE agent SET kind = 'system', system_key = 'agent_builder:' || $2 WHERE id = $1
		`, agentID, uuid.NewString()); err != nil {
			t.Fatalf("convert fixture to builder carrier: %v", err)
		}
		var sessionID string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, runtime_id)
			VALUES ($1, $2, $3, 'Create an agent', $4)
			RETURNING id
		`, testWorkspaceID, agentID, testUserID, runtimeID).Scan(&sessionID); err != nil {
			t.Fatalf("insert builder session: %v", err)
		}
		t.Cleanup(func() {
			_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_builder_draft WHERE chat_session_id = $1`, sessionID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM chat_session WHERE id = $1`, sessionID)
		})
		return agentID, sessionID
	}
	keptAgent, keptSession := newCarrier("builder-with-draft")
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_builder_draft (chat_session_id, workspace_id, draft)
		VALUES ($1, $2, '{"name":"Kept"}'::jsonb)
	`, keptSession, testWorkspaceID); err != nil {
		t.Fatalf("insert builder draft: %v", err)
	}
	blankAgent, blankSession := newCarrier("builder-untouched")

	result, err := gcRuntime(ctx, testPool, db.New(testPool), parseUUID(runtimeID))
	if err != nil {
		t.Fatalf("gcRuntime: %v", err)
	}
	if !result.deleted || result.skipReason != "" {
		t.Fatalf("gc result deleted=%v skip_reason=%q, want deleted", result.deleted, result.skipReason)
	}
	var keptUnbound bool
	var keptDrafts, keptSessions, blankAgents, blankSessions int
	if err := testPool.QueryRow(ctx, `
		SELECT
			(SELECT runtime_id IS NULL FROM agent WHERE id = $1),
			(SELECT count(*) FROM agent_builder_draft WHERE chat_session_id = $2),
			(SELECT count(*) FROM chat_session WHERE id = $2),
			(SELECT count(*) FROM agent WHERE id = $3),
			(SELECT count(*) FROM chat_session WHERE id = $4)
	`, keptAgent, keptSession, blankAgent, blankSession).Scan(&keptUnbound, &keptDrafts, &keptSessions, &blankAgents, &blankSessions); err != nil {
		t.Fatalf("inspect builder rows: %v", err)
	}
	if !keptUnbound || keptDrafts != 1 || keptSessions != 1 {
		t.Fatalf("kept conversation: unbound=%v drafts=%d sessions=%d", keptUnbound, keptDrafts, keptSessions)
	}
	if blankAgents != 0 || blankSessions != 0 {
		t.Fatalf("untouched conversation left behind: agents=%d sessions=%d", blankAgents, blankSessions)
	}
}

// A system agent bound to the candidate can own an unfinished run pinned to
// another runtime. Teardown deletes that agent, which would cascade to the
// run, so GC keeps the runtime like manual retirement does.
func TestRuntimeGC_SystemAgentTaskOnAnotherRuntimeKeepsRuntime(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "system-task-elsewhere")
	otherRuntimeID := createRuntimeGCFixtureRuntime(t, ctx, "system-task-host")
	agentID := createRuntimeGCFixtureAgent(t, ctx, runtimeID, "system-task-elsewhere")
	if _, err := testPool.Exec(ctx, `
		UPDATE agent SET kind = 'system', system_key = $2 WHERE id = $1
	`, agentID, "runtime_gc_probe_"+agentID); err != nil {
		t.Fatalf("convert fixture to system agent: %v", err)
	}
	var taskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, status, priority)
		VALUES ($1, $2, 'queued', 0)
		RETURNING id
	`, agentID, otherRuntimeID).Scan(&taskID); err != nil {
		t.Fatalf("insert task on another runtime: %v", err)
	}

	result, err := gcRuntime(ctx, testPool, db.New(testPool), parseUUID(runtimeID))
	if err != nil {
		t.Fatalf("gcRuntime: %v", err)
	}
	if result.deleted || result.skipReason != obsmetrics.RuntimeGCSkipNonTerminalTask {
		t.Fatalf("gc result deleted=%v skip_reason=%q, want skipped for a non-terminal task", result.deleted, result.skipReason)
	}
	var runtimes, agents int
	var status string
	if err := testPool.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM agent_runtime WHERE id = $1),
			(SELECT count(*) FROM agent WHERE id = $2),
			(SELECT status FROM agent_task_queue WHERE id = $3)
	`, runtimeID, agentID, taskID).Scan(&runtimes, &agents, &status); err != nil {
		t.Fatalf("inspect rows: %v", err)
	}
	if runtimes != 1 || agents != 1 || status != "queued" {
		t.Fatalf("runtime rows=%d system agent rows=%d task status=%q, want all kept", runtimes, agents, status)
	}
}

// A chat send holds its session and agent and then waits for the runtime that
// GC has locked. GC must give way instead of waiting on the session behind it.
func TestRuntimeGC_YieldsToBusyDependency(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "busy-dependency")
	agentID := createRuntimeGCFixtureAgent(t, ctx, runtimeID, "busy-dependency")
	if _, err := testPool.Exec(ctx, `
		UPDATE agent SET kind = 'system', system_key = 'agent_builder:' || $2 WHERE id = $1
	`, agentID, uuid.NewString()); err != nil {
		t.Fatalf("convert fixture to builder carrier: %v", err)
	}
	var sessionID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, runtime_id)
		VALUES ($1, $2, $3, 'Create an agent', $4)
		RETURNING id
	`, testWorkspaceID, agentID, testUserID, runtimeID).Scan(&sessionID); err != nil {
		t.Fatalf("insert builder session: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM chat_session WHERE id = $1`, sessionID)
	})

	holder, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	defer holder.Rollback(context.Background())
	if _, err := holder.Exec(ctx, `SELECT id FROM chat_session WHERE id = $1 FOR UPDATE`, sessionID); err != nil {
		t.Fatalf("hold session lock: %v", err)
	}

	result, err := gcRuntime(t.Context(), testPool, db.New(testPool), parseUUID(runtimeID))
	if err != nil {
		t.Fatalf("gcRuntime: %v", err)
	}
	if result.deleted || result.skipReason != obsmetrics.RuntimeGCSkipDependencyBusy {
		t.Fatalf("gc result deleted=%v skip_reason=%q, want skipped as busy", result.deleted, result.skipReason)
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatalf("release holder: %v", err)
	}
	result, err = gcRuntime(ctx, testPool, db.New(testPool), parseUUID(runtimeID))
	if err != nil {
		t.Fatalf("gcRuntime after release: %v", err)
	}
	if !result.deleted {
		t.Fatalf("gc after release deleted=%v skip_reason=%q, want deleted", result.deleted, result.skipReason)
	}
}

func TestRuntimeGC_ProfileBackedInstanceKeepsProfile(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	profileID := createRuntimeGCFixtureProfile(t, ctx, "preserved")
	runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "profile-backed")
	workspaceFixture(t).Exec(t, `UPDATE runtime_profile SET daemon_id = $2 WHERE id = $1`, profileID, "gc-bound-machine")
	if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET profile_id = $2 WHERE id = $1`, runtimeID, profileID); err != nil {
		t.Fatalf("bind runtime profile: %v", err)
	}

	result, err := gcRuntime(ctx, testPool, db.New(testPool), parseUUID(runtimeID))
	if err != nil {
		t.Fatalf("gcRuntime: %v", err)
	}
	if !result.deleted || result.skipReason != "" {
		t.Fatalf("gc result deleted=%v skip_reason=%q, want deleted", result.deleted, result.skipReason)
	}
	var profiles int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM runtime_profile WHERE id = $1`, profileID).Scan(&profiles); err != nil {
		t.Fatalf("count runtime profile: %v", err)
	}
	if profiles != 1 {
		t.Fatalf("runtime profile rows=%d, want preserved", profiles)
	}
}

func TestRuntimeGC_LegacyProfileProtectsOnlyCreatorsMachines(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	for _, tc := range []struct {
		name, dependency                    string
		creatorOwns, noCreator, wantDeleted bool
	}{
		{name: "creator anchor", creatorOwns: true},
		{name: "other member copy", wantDeleted: true},
		{name: "unknown creator", noCreator: true, wantDeleted: true},
		{name: "other member active agent", dependency: "agent"},
		{name: "other member unfinished task", dependency: "task"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := workspaceFixture(t)
			var creator any = testUserID
			if tc.noCreator {
				creator = nil
			} else if !tc.creatorOwns {
				creator = fx.User(t, "Profile creator", uuid.NewString()+"@example.com")
				fx.Member(t, testWorkspaceID, creator.(string), "member")
			}
			profile := fx.Insert(t, "runtime_profile", testutil.Cols{"workspace_id": testWorkspaceID, "display_name": "Legacy GC " + uuid.NewString(), "protocol_family": "codex", "command_name": "codex", "created_by": creator})
			runtime := fx.Runtime(t, "Legacy offline machine", testutil.Cols{"daemon_id": "legacy-gc-" + uuid.NewString(), "runtime_mode": "local", "profile_id": profile, "status": "offline", "last_seen_at": testutil.Raw("now()-interval '10 days'")})
			if tc.dependency != "" {
				cols := testutil.Cols{}
				if tc.dependency == "task" {
					cols["archived_at"] = testutil.Raw("now()")
				}
				agent := fx.Agent(t, "Protected agent", runtime, cols)
				if tc.dependency == "task" {
					fx.Task(t, agent, testutil.Cols{"runtime_id": runtime})
				}
			}
			candidates, err := db.New(testPool).ListStaleOfflineRuntimeGCCandidates(context.Background(), db.ListStaleOfflineRuntimeGCCandidatesParams{StaleSeconds: offlineRuntimeTTLSeconds, MaxPerTick: 1000})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, candidate := range candidates {
				found = found || candidate == parseUUID(runtime)
			}
			if found != tc.wantDeleted {
				t.Fatalf("GC candidate=%v, want %v", found, tc.wantDeleted)
			}
			result, err := gcRuntime(context.Background(), testPool, db.New(testPool), parseUUID(runtime))
			if err != nil || result.deleted != tc.wantDeleted {
				t.Fatalf("GC result=%+v, err=%v, want deleted=%v", result, err, tc.wantDeleted)
			}
			if n := fx.Count(t, `SELECT count(*) FROM agent_runtime WHERE id=$1`, runtime); (n == 0) != tc.wantDeleted {
				t.Fatalf("runtime rows=%d, want deleted=%v", n, tc.wantDeleted)
			}
		})
	}
}

func TestRuntimeGC_CrossWorkspaceAgentReferenceFailsClosed(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	foreignWorkspaceID := createRuntimeGCFixtureWorkspace(t, ctx, "mismatch")
	runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "workspace-mismatch")
	agentID := createRuntimeGCFixtureAgentForWorkspace(t, ctx, foreignWorkspaceID, runtimeID, "workspace-mismatch")
	if _, err := testPool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1`, agentID); err != nil {
		t.Fatalf("archive cross-workspace agent: %v", err)
	}

	result, err := gcRuntime(ctx, testPool, db.New(testPool), parseUUID(runtimeID))
	if err != nil {
		t.Fatalf("gcRuntime: %v", err)
	}
	if result.deleted || result.skipReason != "workspace_mismatch" {
		t.Fatalf("gc result deleted=%v skip_reason=%q, want workspace-mismatch skip", result.deleted, result.skipReason)
	}
	var runtimeRows int
	var agentRuntime string
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&runtimeRows); err != nil {
		t.Fatalf("count runtime: %v", err)
	}
	if err := testPool.QueryRow(ctx, `SELECT runtime_id::text FROM agent WHERE id = $1`, agentID).Scan(&agentRuntime); err != nil {
		t.Fatalf("read cross-workspace agent: %v", err)
	}
	if runtimeRows != 1 || agentRuntime != runtimeID {
		t.Fatalf("workspace mismatch mutated data: runtime rows=%d agent runtime=%q", runtimeRows, agentRuntime)
	}
}

func TestRuntimeGCBatch_PublishesSystemActorAndDeduplicatesWorkspaceRefresh(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	workspaceID := createRuntimeGCFixtureWorkspace(t, ctx, "events")
	runtimeA := createRuntimeGCFixtureRuntimeForWorkspace(t, ctx, workspaceID, "events-a")
	runtimeB := createRuntimeGCFixtureRuntimeForWorkspace(t, ctx, workspaceID, "events-b")
	publisher := &recordingRuntimeGCPublisher{}

	gcRuntimesWithBudget(ctx, testPool, db.New(testPool), nil, publisher, 5*time.Second)

	var teardownCalls, refreshCalls int
	gone := make(map[string]int)
	for _, call := range publisher.calls {
		if call.kind == "runtime_gone" {
			gone[call.runtimeID]++
			continue
		}
		if call.workspaceID != workspaceID {
			continue
		}
		if call.actorType != "system" || call.actorID != "" || call.action != "runtime_gc" {
			t.Fatalf("unexpected GC event metadata: %+v", call)
		}
		if call.kind == "teardown" {
			teardownCalls++
			if call.publishRuntimeRefresh {
				t.Fatal("per-runtime teardown published an undeduplicated refresh")
			}
			if call.cancelledTasks != 0 {
				t.Fatalf("automatic GC exposed %d cancelled tasks", call.cancelledTasks)
			}
		} else if call.kind == "refresh" {
			refreshCalls++
		}
	}
	if teardownCalls != 2 || refreshCalls != 1 {
		t.Fatalf("workspace GC events: teardown=%d refresh=%d, want 2 and 1", teardownCalls, refreshCalls)
	}
	if gone[runtimeA] != 1 || gone[runtimeB] != 1 {
		t.Fatalf("runtime-gone notifications = %v, want one each for %s and %s", gone, runtimeA, runtimeB)
	}
}

func TestRuntimeGC_RollsBackDetachedHistoryWhenDeleteFails(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "rollback")
	agentID := runtimeGCFixtureAgentID(t, ctx)
	taskID := createRuntimeGCFixtureTask(t, ctx, runtimeID, agentID, "completed", true)

	starter := failRuntimeDeleteTxStarter{pool: testPool}
	result, err := gcRuntime(ctx, starter, db.New(testPool), parseUUID(runtimeID))
	if err == nil || !strings.Contains(err.Error(), "injected runtime delete failure") {
		t.Fatalf("gcRuntime error = %v, want injected delete failure", err)
	}
	if result.deleted || result.skipReason != "" {
		t.Fatalf("gc result deleted=%v skip_reason=%q after error", result.deleted, result.skipReason)
	}

	var runtimeRows int
	var taskRuntime string
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&runtimeRows); err != nil {
		t.Fatalf("count runtime: %v", err)
	}
	if err := testPool.QueryRow(ctx, `SELECT runtime_id::text FROM agent_task_queue WHERE id = $1`, taskID).Scan(&taskRuntime); err != nil {
		t.Fatalf("read rolled-back task: %v", err)
	}
	if runtimeRows != 1 || taskRuntime != runtimeID {
		t.Fatalf("rollback left runtime rows=%d task runtime=%q", runtimeRows, taskRuntime)
	}
}

func TestRuntimeGC_RuntimeLockRejectsConcurrentEnqueue(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "enqueue-race")
	// A bound agent now routes to its current runtime instead of this stale
	// hint. Use an unbound agent so the enqueue still targets the runtime
	// being deleted and exercises the owner fence's lock and refusal.
	agentID := testutil.New(testPool, testWorkspaceID, testUserID).Agent(t, "runtime-gc-enqueue-race", "")

	locked := make(chan struct{})
	proceed := make(chan struct{})
	starter := signalRuntimeLockTxStarter{pool: testPool, locked: locked, proceed: proceed}
	type gcResult struct {
		result runtimeGCResult
		err    error
	}
	gcDone := make(chan gcResult, 1)
	go func() {
		result, err := gcRuntime(ctx, starter, db.New(testPool), parseUUID(runtimeID))
		gcDone <- gcResult{result: result, err: err}
	}()
	select {
	case <-locked:
	case <-ctx.Done():
		t.Fatal("runtime GC never acquired its FOR UPDATE lock")
	}

	writer, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire writer connection: %v", err)
	}
	defer writer.Release()
	var writerPID int32
	if err := writer.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&writerPID); err != nil {
		t.Fatalf("read writer pid: %v", err)
	}
	writerDone := make(chan error, 1)
	go func() {
		_, err := db.New(writer).CreateAgentTask(ctx, db.CreateAgentTaskParams{
			AgentID:   parseUUID(agentID),
			RuntimeID: parseUUID(runtimeID),
			Priority:  0,
		})
		writerDone <- err
	}()
	waitErr := waitForRuntimeGCBlockedWriter(ctx, writerPID)
	close(proceed)
	if waitErr != nil {
		t.Fatal(waitErr)
	}

	result := <-gcDone
	if result.err != nil || !result.result.deleted || result.result.skipReason != "" {
		t.Fatalf("gc result deleted=%v skip_reason=%q err=%v", result.result.deleted, result.result.skipReason, result.err)
	}
	if err := <-writerDone; !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("concurrent enqueue error = %v, want pgx.ErrNoRows from ownership fence", err)
	}
	var tasks int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE runtime_id = $1`, runtimeID).Scan(&tasks); err != nil {
		t.Fatalf("count raced tasks: %v", err)
	}
	if tasks != 0 {
		t.Fatalf("concurrent enqueue created %d tasks for deleted runtime", tasks)
	}
}

func TestRuntimeGC_TickBudgetBoundsWholeBatch(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	runtimeID := createRuntimeGCFixtureRuntime(t, ctx, "tick-budget")
	starter := &blockingRuntimeGCTxStarter{}

	startedAt := time.Now()
	gcRuntimesWithBudget(ctx, starter, db.New(testPool), nil, nil, 250*time.Millisecond)
	elapsed := time.Since(startedAt)

	if got := starter.begins.Load(); got != 1 {
		t.Fatalf("GC transactions started = %d, want 1 before the tick budget stopped the batch", got)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("GC exceeded its tick budget by too much: %s", elapsed)
	}
	var runtimeRows int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&runtimeRows); err != nil {
		t.Fatalf("count budget-blocked runtime: %v", err)
	}
	if runtimeRows != 1 {
		t.Fatalf("runtime rows after tick timeout = %d, want 1", runtimeRows)
	}
}

type blockingRuntimeGCTxStarter struct {
	begins atomic.Int32
}

type runtimeGCPublishCall struct {
	kind                  string
	workspaceID           string
	actorType             string
	actorID               string
	action                string
	publishRuntimeRefresh bool
	cancelledTasks        int
	runtimeID             string
}

type recordingRuntimeGCPublisher struct {
	calls []runtimeGCPublishCall
}

func (p *recordingRuntimeGCPublisher) PublishRuntimeTeardown(_ context.Context, result service.RuntimeTeardownResult, workspaceID, actorType, actorID, action string, publishRuntimeRefresh bool) {
	p.calls = append(p.calls, runtimeGCPublishCall{
		kind:                  "teardown",
		workspaceID:           workspaceID,
		actorType:             actorType,
		actorID:               actorID,
		action:                action,
		publishRuntimeRefresh: publishRuntimeRefresh,
		cancelledTasks:        len(result.CancelledTasks),
	})
}

func (p *recordingRuntimeGCPublisher) PublishRuntimeRefresh(workspaceID, actorType, actorID, action string) {
	p.calls = append(p.calls, runtimeGCPublishCall{
		kind:        "refresh",
		workspaceID: workspaceID,
		actorType:   actorType,
		actorID:     actorID,
		action:      action,
	})
}

func (p *recordingRuntimeGCPublisher) NotifyRuntimeGone(runtimeID string) {
	p.calls = append(p.calls, runtimeGCPublishCall{
		kind:      "runtime_gone",
		runtimeID: runtimeID,
	})
}

func (s *blockingRuntimeGCTxStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	s.begins.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

type failRuntimeDeleteTxStarter struct {
	pool *pgxpool.Pool
}

func (s failRuntimeDeleteTxStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return failRuntimeDeleteTx{Tx: tx}, nil
}

type failRuntimeDeleteTx struct {
	pgx.Tx
}

func (tx failRuntimeDeleteTx) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	if strings.Contains(sql, "-- name: DeleteAgentRuntime") {
		return pgconn.CommandTag{}, errors.New("injected runtime delete failure")
	}
	return tx.Tx.Exec(ctx, sql, arguments...)
}

type signalRuntimeLockTxStarter struct {
	pool    *pgxpool.Pool
	locked  chan struct{}
	proceed chan struct{}
}

func (s signalRuntimeLockTxStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return signalRuntimeLockTx{Tx: tx, locked: s.locked, proceed: s.proceed}, nil
}

type signalRuntimeLockTx struct {
	pgx.Tx
	locked  chan struct{}
	proceed chan struct{}
}

func (tx signalRuntimeLockTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	row := tx.Tx.QueryRow(ctx, sql, args...)
	if !strings.Contains(sql, "-- name: LockAgentRuntime") {
		return row
	}
	return signalRuntimeLockRow{Row: row, locked: tx.locked, proceed: tx.proceed}
}

type signalRuntimeLockRow struct {
	pgx.Row
	locked  chan struct{}
	proceed chan struct{}
}

func (row signalRuntimeLockRow) Scan(dest ...any) error {
	err := row.Row.Scan(dest...)
	select {
	case <-row.locked:
		// The shared teardown defensively re-acquires the same runtime lock.
		// Only the first acquisition is the synchronization point for this test.
	default:
		close(row.locked)
		<-row.proceed
	}
	return err
}

func waitForRuntimeGCBlockedWriter(ctx context.Context, pid int32) error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var waiting bool
		if err := testPool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM pg_stat_activity
				WHERE pid = $1 AND state = 'active' AND wait_event_type = 'Lock'
			)
		`, pid).Scan(&waiting); err != nil {
			return fmt.Errorf("poll writer lock: %w", err)
		}
		if waiting {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("writer backend %d never blocked on the runtime GC lock", pid)
}

func createRuntimeGCFixtureRuntime(t *testing.T, ctx context.Context, suffix string) string {
	return createRuntimeGCFixtureRuntimeForWorkspace(t, ctx, testWorkspaceID, suffix)
}

func createRuntimeGCFixtureRuntimeForWorkspace(t *testing.T, ctx context.Context, workspaceID, suffix string) string {
	t.Helper()
	var runtimeID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_runtime (
			workspace_id, name, runtime_mode, provider, status,
			device_info, metadata, owner_id, last_seen_at
		)
		VALUES ($1, $2, 'cloud', 'runtime-gc-test', 'offline',
			'', '{}'::jsonb, $3, now() - interval '8 days')
		RETURNING id
	`, workspaceID, "Runtime GC "+suffix, testUserID).Scan(&runtimeID); err != nil {
		t.Fatalf("create runtime fixture: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE runtime_id = $1`, runtimeID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_runtime WHERE id = $1`, runtimeID)
	})
	return runtimeID
}

func createRuntimeGCFixtureAgent(t *testing.T, ctx context.Context, runtimeID, suffix string) string {
	return createRuntimeGCFixtureAgentForWorkspace(t, ctx, testWorkspaceID, runtimeID, suffix)
}

func createRuntimeGCFixtureAgentForWorkspace(t *testing.T, ctx context.Context, workspaceID, runtimeID, suffix string) string {
	t.Helper()
	var agentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (
			workspace_id, name, description, runtime_mode, runtime_config,
			runtime_id, visibility, max_concurrent_tasks, owner_id
		)
		VALUES ($1, $2, '', 'cloud', '{}'::jsonb, $3, 'private', 1, $4)
		RETURNING id
	`, workspaceID, "Runtime GC Agent "+suffix, runtimeID, testUserID).Scan(&agentID); err != nil {
		t.Fatalf("create agent fixture: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE agent_id = $1`, agentID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent WHERE id = $1`, agentID)
	})
	return agentID
}

func createRuntimeGCFixtureProfile(t *testing.T, ctx context.Context, suffix string) string {
	t.Helper()
	var profileID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO runtime_profile (
			workspace_id, display_name, protocol_family, command_name, created_by
		)
		VALUES ($1, $2, 'codex', $3, $4)
		RETURNING id
	`, testWorkspaceID, "Runtime GC Profile "+suffix, "runtime-gc-"+suffix, testUserID).Scan(&profileID); err != nil {
		t.Fatalf("create runtime profile fixture: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM runtime_profile WHERE id = $1`, profileID)
	})
	return profileID
}

func createRuntimeGCFixtureWorkspace(t *testing.T, ctx context.Context, suffix string) string {
	t.Helper()
	var workspaceID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description)
		VALUES ($1, $2 || '-' || substr(gen_random_uuid()::text, 1, 8), '')
		RETURNING id
	`, "Runtime GC "+suffix, "runtime-gc-"+suffix).Scan(&workspaceID); err != nil {
		t.Fatalf("create workspace fixture: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, workspaceID)
	})
	return workspaceID
}

func runtimeGCFixtureAgentID(t *testing.T, ctx context.Context) string {
	t.Helper()
	var agentID string
	if err := testPool.QueryRow(ctx, `
		SELECT id FROM agent
		WHERE workspace_id = $1 AND name = 'Integration Test Agent'
		LIMIT 1
	`, testWorkspaceID).Scan(&agentID); err != nil {
		t.Fatalf("load integration fixture agent: %v", err)
	}
	return agentID
}

func createRuntimeGCFixtureTask(t *testing.T, ctx context.Context, runtimeID, agentID, status string, terminal bool) string {
	t.Helper()
	completedAt := "NULL"
	if terminal {
		completedAt = "now()"
	}
	var taskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, status, context, completed_at)
		VALUES ($1, $2, $3, '{"runtime_gc_fixture":true}'::jsonb, `+completedAt+`)
		RETURNING id
	`, agentID, runtimeID, status).Scan(&taskID); err != nil {
		t.Fatalf("create %s task fixture: %v", status, err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, taskID)
	})
	return taskID
}
