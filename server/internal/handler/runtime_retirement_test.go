package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestDeleteAgentRuntime_RetiresOnlyDrainedProfileInstance(t *testing.T) {
	ctx := context.Background()
	target, profile := createProfileBackedRuntime(t, ctx, "Retired laptop")
	sibling := insertProfileRuntimeFixture(t, ctx, profile, "Office desktop", "codex")
	worker := dbfx.Agent(t, "Production agent", sibling)
	dbfx.Exec(t, `UPDATE agent_runtime SET status = 'offline', last_seen_at = now() WHERE id = $1`, target)
	archived := dbfx.Agent(t, "Archived agent", target, testutil.Cols{"archived_at": testutil.Raw("now()")})
	history := dbfx.Task(t, archived, testutil.Cols{
		"runtime_id": target, "issue_id": dbfx.Issue(t, "Finished work"), "status": "completed", "completed_at": testutil.Raw("now()"),
	})
	req := withURLParam(newRequest("DELETE", "/api/runtimes/"+target, nil), "runtimeId", target)
	testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(http.StatusOK)

	var targetExists, siblingExists, profileExists bool
	dbfx.QueryRow(t, `SELECT EXISTS(SELECT FROM agent_runtime WHERE id=$1),
		EXISTS(SELECT FROM agent_runtime r JOIN agent a ON a.runtime_id=r.id
			WHERE r.id=$2 AND r.profile_id=$3 AND r.status='online' AND a.id=$4 AND a.archived_at IS NULL),
		EXISTS(SELECT FROM runtime_profile WHERE id=$3)`, target, sibling, profile, worker).
		Scan(&targetExists, &siblingExists, &profileExists)
	if targetExists || !siblingExists || !profileExists {
		t.Fatalf("after retirement: target=%t sibling=%t profile=%t", targetExists, siblingExists, profileExists)
	}
	var detachedAgent, detachedHistory bool
	dbfx.QueryRow(t, `SELECT archived_at IS NOT NULL AND runtime_id IS NULL FROM agent WHERE id=$1`, archived).Scan(&detachedAgent)
	dbfx.QueryRow(t, `SELECT completed_at IS NOT NULL AND runtime_id IS NULL FROM agent_task_queue WHERE id=$1`, history).Scan(&detachedHistory)
	if !detachedAgent || !detachedHistory {
		t.Fatalf("archived agent or history lost: agent detached=%t history detached=%t", detachedAgent, detachedHistory)
	}
}

func TestProfileRuntimeRetirementRefusesCascadePreflight(t *testing.T) {
	target, _ := createProfileBackedRuntime(t, t.Context(), "Cascade preflight")
	dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, target)
	req := withURLParam(newRequest("DELETE", "/api/runtimes/"+target+"?cascade_preflight=true", nil), "runtimeId", target)
	var body map[string]any
	testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(http.StatusConflict).JSON(&body)
	if body["code"] != "runtime_profile_instance_delete_unsupported" || !strings.Contains(conflictMessage(t, body), "multica runtime delete "+target) {
		t.Fatalf("unexpected cascade refusal: %v", body)
	}
}

func TestProfileRuntimeRetirementRequiresWorkspaceManager(t *testing.T) {
	for _, tc := range []struct {
		role string
		want int
	}{{"member", http.StatusForbidden}, {"admin", http.StatusOK}, {"owner", http.StatusOK}} {
		t.Run(tc.role, func(t *testing.T) {
			target, _ := createProfileBackedRuntime(t, t.Context(), "Role "+tc.role)
			user := dbfx.User(t, tc.role, target+"@example.com")
			dbfx.Member(t, testWorkspaceID, user, tc.role)
			dbfx.Exec(t, `UPDATE agent_runtime SET status='offline', owner_id=$2 WHERE id=$1`, target, user)
			req := withURLParam(newRequestAs(user, "DELETE", "/", nil), "runtimeId", target)
			testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(tc.want)
			var present bool
			dbfx.QueryRow(t, `SELECT EXISTS(SELECT FROM agent_runtime WHERE id=$1)`, target).Scan(&present)
			if present != (tc.want == http.StatusForbidden) {
				t.Fatalf("role=%s runtime present=%t", tc.role, present)
			}
		})
	}
}

func TestProfileRuntimeRetirementRechecksPreflight(t *testing.T) {
	for _, change := range []string{"reconnected", "demoted", "agent restored", "task queued", "profile removed"} {
		t.Run(change, func(t *testing.T) {
			target, profile := createProfileBackedRuntime(t, t.Context(), change)
			user := dbfx.User(t, "Retiring admin", target+"@example.com")
			member := dbfx.Member(t, testWorkspaceID, user, "admin")
			agent := dbfx.Agent(t, "Archived", target, testutil.Cols{"archived_at": testutil.Raw("now()")})
			dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, target)
			var task string
			h := *testHandler
			h.TxStarter = hookedTxStarter{base: testPool, hook: func() error {
				switch change {
				case "reconnected":
					dbfx.Exec(t, `UPDATE agent_runtime SET status='online' WHERE id=$1`, target)
				case "demoted":
					dbfx.Exec(t, `UPDATE member SET role='member' WHERE id=$1`, member)
				case "agent restored":
					dbfx.Exec(t, `UPDATE agent SET archived_at=NULL WHERE id=$1`, agent)
				case "task queued":
					task = dbfx.Task(t, agent, testutil.Cols{"runtime_id": target, "issue_id": dbfx.Issue(t, "Queued during retirement")})
				case "profile removed":
					dbfx.Exec(t, `DELETE FROM runtime_profile WHERE id=$1`, profile)
				}
				return nil
			}}
			req := withURLParam(newRequestAs(user, "DELETE", "/", nil), "runtimeId", target)
			testutil.Call(t, h.DeleteAgentRuntime, req).Want(http.StatusConflict)
			var binding string
			dbfx.QueryRow(t, `SELECT a.runtime_id FROM agent a JOIN agent_runtime r ON r.id=a.runtime_id WHERE a.id=$1`, agent).Scan(&binding)
			if task != "" {
				var status string
				dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1 AND runtime_id=$2`, task, target).Scan(&status)
				if status != "queued" {
					t.Fatalf("queued task changed to %s", status)
				}
			}
			if binding != target {
				t.Fatalf("binding after refusal=%q, want %q", binding, target)
			}
		})
	}
}

func TestProfileRuntimeRetirementYieldsToBusyDependencies(t *testing.T) {
	target, _ := createProfileBackedRuntime(t, t.Context(), "Busy laptop")
	dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, target)
	agent := dbfx.Agent(t, "Archived agent", target, testutil.Cols{"archived_at": testutil.Raw("now()")})
	session := dbfx.ChatSession(t, agent, testutil.Cols{"runtime_id": target})
	task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": target, "issue_id": dbfx.Issue(t, "Done"), "status": "completed", "completed_at": testutil.Raw("now()")})
	for _, tc := range []struct{ table, id string }{{"agent", agent}, {"chat_session", session}, {"agent_task_queue", task}} {
		t.Run(tc.table, func(t *testing.T) {
			req := withURLParam(newRequest("DELETE", "/", nil), "runtimeId", target)
			ctx, cancel := context.WithTimeout(req.Context(), 3*time.Second)
			defer cancel()
			tx, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(context.Background())
			if _, err := tx.Exec(ctx, "SELECT id FROM "+tc.table+" WHERE id=$1 FOR UPDATE", tc.id); err != nil {
				t.Fatal(err)
			}
			testutil.Call(t, testHandler.DeleteAgentRuntime, req.WithContext(ctx)).Want(http.StatusConflict)
		})
	}
	req := withURLParam(newRequest("DELETE", "/", nil), "runtimeId", target)
	testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(http.StatusOK)
}

func TestProfileRuntimeRetirementPreservesUnfinishedSystemAgentWork(t *testing.T) {
	target, _ := createProfileBackedRuntime(t, t.Context(), "Retired Builder machine")
	other := dbfx.Runtime(t, "Other Builder machine")
	carrier := dbfx.Agent(t, "Builder", target, testutil.Cols{"kind": "system", "system_key": "agent-builder:" + target})
	task := dbfx.Task(t, carrier, testutil.Cols{"runtime_id": other, "issue_id": dbfx.Issue(t, "Outstanding Builder work")})
	dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, target)
	req := withURLParam(newRequest("DELETE", "/", nil), "runtimeId", target)
	testutil.Call(t, testHandler.DeleteAgentRuntime, req).Want(http.StatusConflict)
	var status string
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1 AND runtime_id=$2`, task, other).Scan(&status)
	if status != "queued" {
		t.Fatalf("system agent's run changed to %q", status)
	}
}

func TestProfileRuntimeRetirementDrainQueryFailureRollsBack(t *testing.T) {
	target, _ := createProfileBackedRuntime(t, t.Context(), "Drain query unavailable")
	dbfx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, target)
	archived := dbfx.Agent(t, "Archived agent", target, testutil.Cols{"archived_at": testutil.Raw("now()")})
	h := *testHandler
	h.TxStarter = privacyBeginHook(func(ctx context.Context) (pgx.Tx, error) {
		tx, err := testPool.Begin(ctx)
		if err != nil {
			return nil, err
		}
		// Omit completed_at so the drain check fails in this transaction alone.
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE agent_task_queue(id uuid, runtime_id uuid, agent_id uuid) ON COMMIT DROP`); err != nil {
			tx.Rollback(ctx)
			return nil, err
		}
		return tx, nil
	})
	req := withURLParam(newRequest("DELETE", "/", nil), "runtimeId", target)
	testutil.Call(t, h.DeleteAgentRuntime, req).Want(http.StatusInternalServerError)
	var bound string
	dbfx.QueryRow(t, `SELECT runtime_id FROM agent WHERE id=$1`, archived).Scan(&bound)
	if bound != target {
		t.Fatalf("query failure detached agent from %s", target)
	}
}
