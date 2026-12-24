package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func postBatchClaimHolding(t *testing.T, runtimeIDs []string, held any) batchClaimResponse {
	t.Helper()
	body := map[string]any{
		"daemon_id":     batchClaimTestDaemonID,
		"runtime_ids":   runtimeIDs,
		"max_tasks":     5,
		"held_task_ids": held,
	}
	w := httptest.NewRecorder()
	testHandler.ClaimTasksByRuntime(w, newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/claim", body))
	if w.Code != http.StatusOK {
		t.Fatalf("claim: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp batchClaimResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp
}

// GH #12028: a daemon that lost a claim response reports the tasks it holds on
// its next claim, and gets every other dispatched task on its own runtimes
// back immediately, with a fresh task token. A runtime not pinned to this
// daemon is left alone, and a malformed list disables the recovery.
func TestClaimTasksByRuntime_HeldTaskIDsRedeliversLostClaims(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	pinned := dbfx.Runtime(t, "Held tasks pinned rt", testutil.Cols{"daemon_id": batchClaimTestDaemonID})
	unpinned := createClaimReclaimRuntime(t, ctx, "Held tasks unpinned rt")
	pinnedAgent, pinnedIssue := createClaimReclaimAgentAndIssue(t, ctx, pinned, "Held tasks pinned agent")
	unpinnedAgent, unpinnedIssue := createClaimReclaimAgentAndIssue(t, ctx, unpinned, "Held tasks unpinned agent")
	pinnedTask := seedQueuedIssueTask(t, ctx, pinnedAgent, pinned, pinnedIssue)
	seedQueuedIssueTask(t, ctx, unpinnedAgent, unpinned, unpinnedIssue)
	runtimes := []string{pinned, unpinned}

	// Both tasks are claimed, and the daemon never sees this response.
	if first := postBatchClaim(t, testWorkspaceID, runtimes, 5); first.Code != http.StatusOK {
		t.Fatalf("first claim: %d %s", first.Code, first.Body.String())
	}
	before, err := testHandler.Queries.GetAgentTask(ctx, util.MustParseUUID(pinnedTask))
	if err != nil {
		t.Fatalf("load task: %v", err)
	}
	if before.Status != "dispatched" {
		t.Fatalf("task status after first claim = %q, want dispatched", before.Status)
	}

	// Holding it: nothing comes back.
	if resp := postBatchClaimHolding(t, runtimes, []string{pinnedTask}); len(resp.Tasks) != 0 {
		t.Fatalf("claim holding the task redelivered %d tasks, want 0", len(resp.Tasks))
	}
	// A malformed list could be missing a task the daemon holds: no recovery.
	if resp := postBatchClaimHolding(t, runtimes, []string{"not-a-uuid"}); len(resp.Tasks) != 0 {
		t.Fatalf("claim with a malformed held list redelivered %d tasks, want 0", len(resp.Tasks))
	}

	resp := postBatchClaimHolding(t, runtimes, []string{})
	if len(resp.Tasks) != 1 || resp.Tasks[0].ID != pinnedTask {
		t.Fatalf("recovery redelivered %+v, want only the pinned runtime's task %s", resp.Tasks, pinnedTask)
	}
	if !strings.HasPrefix(resp.Tasks[0].AuthToken, "mat_") {
		t.Fatalf("redelivered task has no task token: %q", resp.Tasks[0].AuthToken)
	}
	after, err := testHandler.Queries.GetAgentTask(ctx, util.MustParseUUID(pinnedTask))
	if err != nil {
		t.Fatalf("reload task: %v", err)
	}
	if !after.DispatchedAt.Time.After(before.DispatchedAt.Time) || !after.FirstDispatchedAt.Time.Equal(before.FirstDispatchedAt.Time) {
		t.Fatalf("redelivery dispatched_at %v -> %v, first_dispatched_at %v -> %v; want a new generation with the first dispatch kept",
			before.DispatchedAt.Time, after.DispatchedAt.Time, before.FirstDispatchedAt.Time, after.FirstDispatchedAt.Time)
	}
}

func TestUndeliveredClaimRecovery(t *testing.T) {
	pinned := util.MustParseUUID("00000000-0000-7000-8000-000000000001")
	other := util.MustParseUUID("00000000-0000-7000-8000-000000000002")
	unpinned := util.MustParseUUID("00000000-0000-7000-8000-000000000003")
	runtimes := map[string]db.AgentRuntime{
		uuidToString(pinned):   {ID: pinned, DaemonID: pgtype.Text{String: "d1", Valid: true}},
		uuidToString(other):    {ID: other, DaemonID: pgtype.Text{String: "d2", Valid: true}},
		uuidToString(unpinned): {ID: unpinned},
	}
	authorized := []pgtype.UUID{pinned, other, unpinned}
	heldID := "00000000-0000-7000-8000-0000000000aa"

	got := undeliveredClaimRecovery("d1", []string{heldID}, authorized, runtimes)
	if got == nil || len(got.RuntimeIDs) != 1 || got.RuntimeIDs[0] != pinned {
		t.Fatalf("recovery runtimes = %+v, want only the runtime pinned to d1", got)
	}
	if len(got.HeldTaskIDs) != 1 || uuidToString(got.HeldTaskIDs[0]) != heldID {
		t.Fatalf("held = %+v, want [%s]", got.HeldTaskIDs, heldID)
	}

	// Empty must stay a non-nil array: a NULL array would match nothing.
	if got := undeliveredClaimRecovery("d1", []string{}, authorized, runtimes); got == nil || got.HeldTaskIDs == nil {
		t.Fatalf("empty held list = %+v, want recovery with a non-nil empty list", got)
	}
	if got := undeliveredClaimRecovery("d1", []string{heldID, "bogus"}, authorized, runtimes); got != nil {
		t.Fatalf("malformed held list = %+v, want nil", got)
	}
	tooMany := make([]string, claimRecoveryMaxHeldTaskIDs+1)
	for i := range tooMany {
		tooMany[i] = heldID
	}
	if got := undeliveredClaimRecovery("d1", tooMany, authorized, runtimes); got != nil {
		t.Fatalf("oversized held list = %+v, want nil", got)
	}
	if got := undeliveredClaimRecovery("d3", []string{}, authorized, runtimes); got != nil {
		t.Fatalf("daemon with no pinned runtimes = %+v, want nil", got)
	}
}

// A claim handler that rejects its task before launch settles only the claim
// generation it was handed. If the task has since been redelivered and started,
// the stale handler must leave the running generation alone.
func TestClaimRejectionLeavesNewerGenerationAlone(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	rt := dbfx.Runtime(t, "Superseded rejection rt", testutil.Cols{"daemon_id": batchClaimTestDaemonID})
	agent, issue := createClaimReclaimAgentAndIssue(t, ctx, rt, "Superseded rejection agent")
	taskID := seedQueuedIssueTask(t, ctx, agent, rt, issue)
	if w := postBatchClaim(t, testWorkspaceID, []string{rt}, 1); w.Code != http.StatusOK {
		t.Fatalf("claim: %d %s", w.Code, w.Body.String())
	}
	stale, err := testHandler.Queries.GetAgentTask(ctx, util.MustParseUUID(taskID))
	if err != nil {
		t.Fatalf("load task: %v", err)
	}
	// A newer generation was delivered and started.
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue
		SET dispatched_at = now() + interval '1 second', status = 'running', started_at = now()
		WHERE id = $1`, taskID); err != nil {
		t.Fatalf("start newer generation: %v", err)
	}

	for name, settle := range map[string]func() *claimBuildFailure{
		"fail": func() *claimBuildFailure {
			return testHandler.failClaimedTaskBeforeLaunch(ctx, &stale, "rejected", taskfailure.ReasonInvalidTaskIdentity,
				"error_agent_runtime_changed", http.StatusConflict, "rejected")
		},
		"cancel": func() *claimBuildFailure {
			return testHandler.cancelClaimedTaskBeforeLaunch(ctx, &stale, "", "error_task_starter_not_member", "rejected")
		},
	} {
		failure := settle()
		if failure == nil || !failure.settled || failure.outcome == "" {
			t.Fatalf("%s: failure = %+v, want a settled superseded outcome", name, failure)
		}
		current, err := testHandler.Queries.GetAgentTask(ctx, util.MustParseUUID(taskID))
		if err != nil {
			t.Fatalf("%s: reload task: %v", name, err)
		}
		if current.Status != "running" {
			t.Fatalf("%s: stale rejection moved the running task to %q", name, current.Status)
		}
	}
}
