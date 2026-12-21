package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TestWakeupContextWriteKeepsReconcileOnlyMarker pins the race between a
// claim's wakeup join and a planned registration that lands after that claim
// read the row. The join owns only its wakeup keys, so its write must merge
// into the row's CURRENT context: rebuilding the whole document from the
// claim-time snapshot would drop the marker while coalesced_comment_ids kept
// the parked comment, and the requeued claim would then deliver that
// cross-squad comment to this run.
func TestWakeupContextWriteKeepsReconcileOnlyMarker(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := newSquadMemberEnvClaimFixture(t, "wakeup marker race")
	squadID := fx.addSquad(t, "wakeup marker squad", `{"SQUAD":"A"}`)

	triggerID := dbfx.Comment(t, fx.IssueID, "original objective", testutil.Cols{
		"author_type": "member", "author_id": testUserID,
	})
	parkedID := dbfx.Comment(t, fx.IssueID, "cross-squad delegation", testutil.Cols{
		"author_type": "member", "author_id": testUserID, "parent_id": triggerID,
	})
	taskID := fx.enqueue(t, testutil.Cols{
		"is_leader_task": false, "squad_id": squadID, "trigger_comment_id": triggerID,
		"status": "dispatched", "dispatched_at": testutil.Raw("now()"),
	})

	// The claim reads the row before the registration lands.
	snapshot, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
	if err != nil {
		t.Fatalf("get task: %v", err)
	}

	// A cross-squad comment is parked for reconciliation while that claim is in
	// flight, so it adds its marker to the row this claim has already read.
	issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(fx.IssueID))
	if err != nil {
		t.Fatalf("get issue: %v", err)
	}
	agent, err := testHandler.Queries.GetAgent(ctx, parseUUID(fx.AgentID))
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	trigger := commentAgentTrigger{Agent: agent, Source: commentTriggerSourceThreadParent}
	accepted := commentDeliveryRecordForTest(t, parseUUID(parkedID), agent.ID)
	parked, err := testHandler.registerPlannedCommentForActiveTask(ctx, issue, trigger, accepted, pgtype.Text{})
	if err != nil || !parked {
		t.Fatalf("register planned comment = (%v, %v), want it parked on the dispatched run", parked, err)
	}

	// The claim's wakeup join then writes its own keys. This is the pre-fix
	// payload shape — the whole document rebuilt from the stale snapshot — so
	// the test fails if the write stops merging into the current row.
	stale := map[string]json.RawMessage{}
	_ = json.Unmarshal(snapshot.Context, &stale)
	stale["wakeup_joined"], _ = json.Marshal([]map[string]any{{"wakeup_id": "w1", "revision": 1, "note": "joined"}})
	payload, _ := json.Marshal(stale)
	if bytes.Contains(payload, []byte("reconcile_only_comment_ids")) {
		t.Fatal("the stale payload already carries the marker, so this write cannot lose it and the race is not exercised")
	}
	if _, err := testHandler.Queries.SetClaimedTaskContext(ctx, db.SetClaimedTaskContextParams{
		Context: payload, ID: parseUUID(taskID), DispatchedAt: snapshot.DispatchedAt,
	}); err != nil {
		t.Fatalf("wakeup context write: %v", err)
	}

	// The claim fails before any response is written, so the run goes back to
	// the queue for another attempt.
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
	if err != nil {
		t.Fatalf("reload task: %v", err)
	}
	requeued, err := testHandler.TaskService.RequeueTaskAfterClaimFailure(ctx, task)
	if err != nil || requeued.Status != "queued" {
		t.Fatalf("requeue = (%+v, %v), want a queued run", requeued, err)
	}

	w := httptest.NewRecorder()
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+fx.RuntimeID+"/tasks/claim", nil), "runtimeId", fx.RuntimeID)
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityCoalescedCommentsV1)
	testHandler.ClaimTaskByRuntime(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ClaimTaskByRuntime: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Task *struct {
			ID                  string   `json:"id"`
			CoalescedCommentIDs []string `json:"coalesced_comment_ids"`
			DeliveredCommentIDs []string `json:"delivered_comment_ids"`
		} `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Task == nil {
		t.Fatalf("decode claim response: %v (%s)", err, w.Body.String())
	}
	if resp.Task.ID != taskID {
		t.Fatalf("claimed %s, want the requeued run %s", resp.Task.ID, taskID)
	}
	if slices.Contains(resp.Task.CoalescedCommentIDs, parkedID) {
		t.Fatalf("retry delivered the parked cross-squad comment: %v", resp.Task.CoalescedCommentIDs)
	}
	if !slices.Contains(resp.Task.DeliveredCommentIDs, triggerID) || slices.Contains(resp.Task.DeliveredCommentIDs, parkedID) {
		t.Fatalf("retry receipt = %v, want the trigger only", resp.Task.DeliveredCommentIDs)
	}
	if receipt := deliveredCommentIDsForTask(t, taskID); !slices.Contains(receipt, triggerID) || slices.Contains(receipt, parkedID) {
		t.Fatalf("stored delivery receipt = %v, want the trigger only", receipt)
	}

	// The marker survived the join's write, and the comment is still parked for
	// the completion replay.
	var coalesced, marker []string
	dbfx.QueryRow(t, `
		SELECT COALESCE(ARRAY(SELECT x::text FROM unnest(coalesced_comment_ids) x), '{}'),
		       COALESCE(ARRAY(SELECT jsonb_array_elements_text(COALESCE(context->'reconcile_only_comment_ids', '[]'::jsonb))), '{}')
		FROM agent_task_queue WHERE id = $1
	`, taskID).Scan(&coalesced, &marker)
	if !slices.Contains(coalesced, parkedID) {
		t.Fatalf("parked comment left the planned set: %v", coalesced)
	}
	if !slices.Contains(marker, parkedID) {
		t.Fatalf("the join's context write dropped the reconcile-only marker: %v", marker)
	}
}
