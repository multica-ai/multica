package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TestParkedCommentStaysPendingAcrossClaimRetry pins the requeue half of the
// scope rule. A comment parked for completion reconciliation behind a claimed
// turn must not become a deliverable input when that turn's claim fails and the
// row goes back to the queue: it belongs to a run whose squad scope it does not
// share, so the retry has to leave it pending for the completion replay.
func TestParkedCommentStaysPendingAcrossClaimRetry(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := newSquadMemberEnvClaimFixture(t, "parked input")
	squadID := fx.addSquad(t, "parked squad", `{"SQUAD":"A"}`)

	triggerID := dbfx.Comment(t, fx.IssueID, "original objective", testutil.Cols{
		"author_type": "member", "author_id": testUserID,
	})
	// A cross-squad delegation lands while the run is already claimed, so it can
	// only be parked for reconciliation.
	parkedID := dbfx.Comment(t, fx.IssueID, "cross-squad delegation", testutil.Cols{
		"author_type": "member", "author_id": testUserID, "parent_id": triggerID,
	})

	taskID := fx.enqueue(t, testutil.Cols{
		"is_leader_task": false, "squad_id": squadID, "trigger_comment_id": triggerID,
		"status": "dispatched", "dispatched_at": testutil.Raw("now()"),
	})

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

	// The claim fails before any response is written, so the run goes back to
	// the queue for another attempt.
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	requeued, err := testHandler.TaskService.RequeueTaskAfterClaimFailure(ctx, task)
	if err != nil || requeued.Status != "queued" {
		t.Fatalf("requeue = (%+v, %v), want a queued run", requeued, err)
	}

	w := httptest.NewRecorder()
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+fx.RuntimeID+"/tasks/claim", nil), "runtimeId", fx.RuntimeID)
	// A daemon that does not advertise the capability gets the structured
	// fields cleared, which would make the assertions below vacuous.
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
	// The trigger rides in the trigger fields, so the structured coalesced list
	// must not name it; the receipt must name the trigger and never the parked
	// comment.
	if slices.Contains(resp.Task.CoalescedCommentIDs, parkedID) {
		t.Fatalf("the retry delivered the parked cross-squad comment: %v", resp.Task.CoalescedCommentIDs)
	}
	if !slices.Contains(resp.Task.DeliveredCommentIDs, triggerID) || slices.Contains(resp.Task.DeliveredCommentIDs, parkedID) {
		t.Fatalf("claim response receipt = %v, want the trigger only", resp.Task.DeliveredCommentIDs)
	}
	if receipt := deliveredCommentIDsForTask(t, taskID); !slices.Contains(receipt, triggerID) || slices.Contains(receipt, parkedID) {
		t.Fatalf("stored delivery receipt = %v, want the trigger only", receipt)
	}

	// It stays in the planned set, so completion reconciliation still replays it.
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
		t.Fatalf("parked comment is not marked reconcile-only: %v", marker)
	}
}
