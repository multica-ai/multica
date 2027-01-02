package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestRuntimeLastClaimAt(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	idle := dbfx.Runtime(t, "idle")
	busy := dbfx.Runtime(t, "busy")
	other := dbfx.Runtime(t, "different daemon", testutil.Cols{"daemon_id": "different-daemon"})
	list := func() map[string]any {
		t.Helper()
		var rows []map[string]any
		testutil.Call(t, testHandler.ListAgentRuntimes, newRequestAs(testUserID, http.MethodGet, "/api/runtimes", nil)).Want(http.StatusOK).JSON(&rows)
		polls := make(map[string]any)
		for _, row := range rows {
			id := row["id"].(string)
			if id != idle && id != busy && id != other {
				continue
			}
			stamp, ok := row["last_claim_at"]
			if !ok {
				t.Fatalf("runtime %s lacks last_claim_at", id)
			}
			polls[id] = stamp
		}
		if len(polls) != 3 {
			t.Fatalf("expected all three fixture runtimes, got %v", polls)
		}
		return polls
	}
	// A fresh heartbeat and a zero-capacity request do not ask for work.
	testutil.Call(t, testHandler.DaemonHeartbeat, newOwnerDaemonRequest(http.MethodPost, "/api/daemon/heartbeat", map[string]any{"runtime_id": idle})).Want(http.StatusOK)
	ids := []string{idle, busy, other}
	testutil.Call(t, testHandler.ClaimTasksByRuntime, batchClaimRequest(testWorkspaceID, ids, 0, "")).Want(http.StatusOK)
	for id, stamp := range list() {
		if stamp != nil {
			t.Fatalf("last_claim_at for %s before polling = %v", id, stamp)
		}
	}
	ctx := context.Background()
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, busy, "polling agent")
	taskID := seedQueuedIssueTask(t, ctx, agentID, busy, issueID)
	resp := testutil.Decode[batchClaimResponse](t, testHandler.ClaimTasksByRuntime, batchClaimRequest(testWorkspaceID, ids, 1, ""), http.StatusOK)
	if len(resp.Tasks) != 1 || resp.Tasks[0].ID != taskID {
		t.Fatal("expected the queued task")
	}
	polls := list()
	if polls[other] != nil {
		t.Fatalf("recorded a poll for another daemon: %v", polls)
	}
	for _, id := range []string{idle, busy} {
		stamp, _ := polls[id].(string)
		if _, err := time.Parse(time.RFC3339, stamp); err != nil {
			t.Errorf("last_claim_at for %s: %v", id, err)
		}
	}
}

func TestSingleRuntimeEmptyPollThrottlesClaimTime(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	id := dbfx.Runtime(t, "empty poll")
	poll := func() {
		t.Helper()
		if code, task, _ := claimTaskForTest(t, id); code != http.StatusOK || task != nil {
			t.Fatalf("expected empty poll, status %d", code)
		}
	}
	runtime := func() db.AgentRuntime {
		t.Helper()
		rt, err := testHandler.Queries.GetAgentRuntime(t.Context(), parseUUID(id))
		if err != nil {
			t.Fatal(err)
		}
		return rt
	}
	before := runtime()
	poll()
	first := runtime()
	if !first.LastClaimAt.Valid || first.LastSeenAt != before.LastSeenAt || first.UpdatedAt != before.UpdatedAt {
		t.Fatal("empty poll must update only the claim timestamp")
	}
	poll()
	// Exercise the SQL guard too, as if another request saw the same
	// pre-poll snapshot and also decided that a write was due.
	testHandler.recordRuntimeClaims(t.Context(), []pgtype.UUID{first.ID})
	if runtime().LastClaimAt != first.LastClaimAt {
		t.Fatal("repeated poll wrote a new timestamp")
	}
	dbfx.Exec(t, "UPDATE agent_runtime SET last_claim_at = now() - interval '1 minute' WHERE id = $1", id)
	old := runtime().LastClaimAt
	poll()
	if next := runtime().LastClaimAt; !next.Valid || !next.Time.After(old.Time) {
		t.Fatal("old claim timestamp was not refreshed")
	}
}

func TestRuntimeClaimTimeSkipsBusyRows(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	busy := dbfx.Runtime(t, "being edited")
	free := dbfx.Runtime(t, "free")
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT id FROM agent_runtime WHERE id = $1 FOR NO KEY UPDATE", busy); err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, testHandler.ClaimTasksByRuntime, batchClaimRequest(testWorkspaceID, []string{busy, free}, 1, "")).Want(http.StatusOK)
	var sampled bool
	dbfx.QueryRow(t, "SELECT last_claim_at IS NOT NULL FROM agent_runtime WHERE id = $1", free).Scan(&sampled)
	if !sampled {
		t.Fatal("a busy runtime prevented recording an unrelated poll")
	}
	dbfx.QueryRow(t, "SELECT last_claim_at IS NOT NULL FROM agent_runtime WHERE id = $1", busy).Scan(&sampled)
	if sampled {
		t.Fatal("wrote to a locked runtime")
	}
}
