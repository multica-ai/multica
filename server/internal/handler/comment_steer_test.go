package handler

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func agentMention(name, id string) string {
	return fmt.Sprintf("[@%s](mention://agent/%s)", name, id)
}

func postSteeredComment(t *testing.T, issueID, parentID, content string, steerTaskIDs ...string) *testutil.Response {
	t.Helper()
	body := map[string]any{"content": content, "steer_task_ids": steerTaskIDs}
	if parentID != "" {
		body["parent_id"] = parentID
	}
	return testutil.Call(t, testHandler.CreateComment, withURLParam(
		newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", body), "id", issueID))
}

// runningSteerableTask starts another agent's running, steer-capable turn on
// the fixture's issue.
func runningSteerableTask(t *testing.T, f supplementFixture, name string) (agentID, taskID string) {
	t.Helper()
	runtimeID := dbfx.Runtime(t, "steer-"+name, testutil.Cols{"provider": "claude"})
	agentID = dbfx.Agent(t, name, runtimeID)
	taskID = dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": f.issueID, "runtime_id": runtimeID, "status": "running", "started_at": testutil.Raw("now()"),
	})
	dbfx.Exec(t, `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, $4)`,
		taskID, testWorkspaceID, f.issueID, protocol.DaemonCapabilityTaskSupplementV1)
	dbfx.Cleanup(t, `DELETE FROM task_supplement_capability WHERE task_id = $1`, taskID)
	dbfx.Cleanup(t, `DELETE FROM task_supplement WHERE task_id = $1`, taskID)
	return agentID, taskID
}

func completeTaskViaDaemon(t *testing.T, taskID string) {
	t.Helper()
	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/complete",
		map[string]any{"output": "done"})
	testutil.Call(t, testHandler.CompleteTask, withURLParam(req, "taskId", taskID)).Want(http.StatusOK)
}

func outcomeFor(outcomes []CommentTriggerOutcome, agentID string) (CommentTriggerOutcome, bool) {
	for _, outcome := range outcomes {
		if outcome.TargetType == "agent" && outcome.TargetID == agentID {
			return outcome, true
		}
	}
	return CommentTriggerOutcome{}, false
}

func TestCreateCommentSteersTheThreadAgentsRunningTurn(t *testing.T) {
	for _, provider := range []string{"codex", "grok", "cursor", "kiro", "pi", "omp", "antigravity", "hermes", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			f := newSupplementFixture(t, provider, "running", true)
			dbfx.Exec(t, `UPDATE comment SET content = $2 WHERE id = $1`, f.triggerID,
				agentMention("Supplement", f.agentID)+" original objective")
			dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, f.taskID)
			dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)

			var created CommentResponse
			postSteeredComment(t, f.issueID, f.triggerID, "Only fix web.", f.taskID).Want(http.StatusCreated).JSON(&created)
			if len(created.Supplements) != 1 {
				t.Fatalf("receipts = %+v, want one for the running turn", created.Supplements)
			}
			receipt := created.Supplements[0]
			if receipt.TaskID != f.taskID || receipt.AgentID != f.agentID || receipt.Status != "pending" {
				t.Fatalf("receipt = %+v, want pending for task %s / agent %s", receipt, f.taskID, f.agentID)
			}
			if created.SupplementTaskID != f.taskID || created.SupplementStatus != "pending" {
				t.Fatalf("legacy receipt fields = %s/%s, want the first receipt", created.SupplementTaskID, created.SupplementStatus)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, f.issueID); n != 1 {
				t.Fatalf("steering created %d runs, want the running turn only", n)
			}

			// The turn completed before the daemon ever claimed the comment.
			completeTaskViaDaemon(t, f.taskID)
			if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1 AND trigger_comment_id = $2`, f.agentID, created.ID); n != 1 {
				t.Fatalf("unclaimed steer got %d follow-ups, want 1", n)
			}
		})
	}
}

// steer=true (all recipients) discovers each agent's own running turn. A turn
// that cannot take additional input (no negotiated supplement capability) must
// not be discovered at all: the comment keeps its deferred trigger instead of
// resolving a turn the bind would only reject.
func TestSteerAllSkipsATurnThatCannotTakeInput(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", false)
	dbfx.Exec(t, `UPDATE comment SET content = $2 WHERE id = $1`, f.triggerID,
		agentMention("Supplement", f.agentID)+" original objective")
	dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, f.taskID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)

	var created CommentResponse
	body := map[string]any{"content": agentMention("Supplement", f.agentID) + " only fix web", "steer": true}
	testutil.Call(t, testHandler.CreateComment, withURLParam(
		newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body), "id", f.issueID),
	).Want(http.StatusCreated).JSON(&created)
	if len(created.Supplements) != 0 {
		t.Fatalf("bound an un-negotiated turn: %+v", created.Supplements)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE comment_id = $1`, created.ID); n != 0 {
		t.Fatalf("stored %d receipts", n)
	}
	// The comment keeps its deferred trigger and becomes the follow-up.
	completeTaskViaDaemon(t, f.taskID)
	var trigger string
	dbfx.QueryRow(t, `SELECT trigger_comment_id FROM agent_task_queue WHERE issue_id = $1 AND id <> $2`,
		f.issueID, f.taskID).Scan(&trigger)
	if trigger != created.ID {
		t.Fatalf("follow-up trigger = %s, want the unsteered comment %s", trigger, created.ID)
	}
}

func TestCreateCommentSteerKeepsTheNormalTriggerWhenTheTurnCannotTakeInput(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     string
		negotiated bool
	}{
		{name: "turn without the capability", status: "running", negotiated: false},
		{name: "turn not started", status: "dispatched", negotiated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSupplementFixture(t, "codex", tc.status, tc.negotiated)
			dbfx.Exec(t, `UPDATE comment SET content = $2 WHERE id = $1`, f.triggerID,
				agentMention("Supplement", f.agentID)+" original objective")
			dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, f.taskID)
			dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)

			var created CommentResponse
			postSteeredComment(t, f.issueID, f.triggerID, "Only fix web.", f.taskID).Want(http.StatusCreated).JSON(&created)
			if len(created.Supplements) != 0 {
				t.Fatalf("bound a turn that cannot take input: %+v", created.Supplements)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE comment_id = $1`, created.ID); n != 0 {
				t.Fatalf("stored %d receipts", n)
			}
			if tc.status != "running" {
				return
			}
			// The comment keeps its deferred trigger and becomes the follow-up.
			completeTaskViaDaemon(t, f.taskID)
			var trigger string
			dbfx.QueryRow(t, `SELECT trigger_comment_id FROM agent_task_queue WHERE issue_id = $1 AND id <> $2`,
				f.issueID, f.taskID).Scan(&trigger)
			if trigger != created.ID {
				t.Fatalf("follow-up trigger = %s, want the unsteered comment %s", trigger, created.ID)
			}
		})
	}
}

func TestCreateCommentSteersOnlyRunningRecipients(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	idleAgentID := dbfx.Agent(t, "Idle recipient", f.runtimeID)
	content := agentMention("Supplement", f.agentID) + " only web; " + agentMention("Idle recipient", idleAgentID) + " check desktop"

	var created CommentResponse
	postSteeredComment(t, f.issueID, "", content, f.taskID).Want(http.StatusCreated).JSON(&created)
	if len(created.Supplements) != 1 || created.Supplements[0].AgentID != f.agentID {
		t.Fatalf("receipts = %+v, want the running agent only", created.Supplements)
	}
	if outcome, ok := outcomeFor(created.TriggerOutcomes, f.agentID); !ok || outcome.Status != DispatchSteered || outcome.ReasonCode != ReasonSteered {
		t.Fatalf("running recipient outcome = %+v (%v), want steered", outcome, ok)
	}
	if outcome, ok := outcomeFor(created.TriggerOutcomes, idleAgentID); !ok || outcome.Status == DispatchSteered || outcome.Status == DispatchBlocked {
		t.Fatalf("idle recipient outcome = %+v (%v), want a normal trigger", outcome, ok)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1 AND trigger_comment_id = $2`, idleAgentID, created.ID); n != 1 {
		t.Fatalf("idle recipient has %d runs for the comment, want 1", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1`, f.agentID); n != 1 {
		t.Fatalf("steered recipient has %d runs, want its running turn only", n)
	}
}

func TestCreateCommentSteersSeveralRunningTurns(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	otherAgentID, otherTaskID := runningSteerableTask(t, f, "Second runner")
	content := agentMention("Supplement", f.agentID) + " and " + agentMention("Second runner", otherAgentID) + " stop touching desktop"

	var created CommentResponse
	postSteeredComment(t, f.issueID, "", content, f.taskID, otherTaskID).Want(http.StatusCreated).JSON(&created)
	got := map[string]string{}
	for _, receipt := range created.Supplements {
		got[receipt.AgentID] = receipt.TaskID
	}
	if len(created.Supplements) != 2 || got[f.agentID] != f.taskID || got[otherAgentID] != otherTaskID {
		t.Fatalf("receipts = %+v, want one per running turn", created.Supplements)
	}

	var timeline []TimelineEntry
	testutil.Call(t, testHandler.ListTimeline, withURLParam(
		newRequest(http.MethodGet, "/api/issues/"+f.issueID+"/timeline", nil), "id", f.issueID)).Want(http.StatusOK).JSON(&timeline)
	for _, entry := range timeline {
		if entry.ID == created.ID && len(entry.Supplements) != 2 {
			t.Fatalf("timeline receipts = %+v, want both runs", entry.Supplements)
		}
	}
}

func TestCompletionReplaysASteeredCommentOnlyForAgentsItDidNotSteer(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, f.taskID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	otherAgentID, otherTaskID := runningSteerableTask(t, f, "Waits its turn")
	content := agentMention("Supplement", f.agentID) + " only web; " + agentMention("Waits its turn", otherAgentID) + " next round"

	var created CommentResponse
	postSteeredComment(t, f.issueID, "", content, f.taskID).Want(http.StatusCreated).JSON(&created)
	if len(created.Supplements) != 1 || created.Supplements[0].AgentID != f.agentID {
		t.Fatalf("receipts = %+v, want the steered agent only", created.Supplements)
	}

	dbfx.Exec(t, `UPDATE task_supplement SET status = 'delivered', delivered_at = now() WHERE task_id = $1`, f.taskID)
	completeTaskViaDaemon(t, otherTaskID)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1 AND trigger_comment_id = $2`, otherAgentID, created.ID); n != 1 {
		t.Fatalf("unsteered recipient got %d follow-ups, want 1", n)
	}
	completeTaskViaDaemon(t, f.taskID)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1`, f.agentID); n != 1 {
		t.Fatalf("steered recipient has %d runs, want no follow-up", n)
	}
}

// newMemberSteer steers a member comment, from a thread of its own, into the
// fixture's running turn.
func newMemberSteer(t *testing.T, provider string) (supplementFixture, CommentResponse) {
	t.Helper()
	f := newSupplementFixture(t, provider, "running", true)
	dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, f.taskID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id = $1`, f.issueID)
	var c CommentResponse
	postSteeredComment(t, f.issueID, "", agentMention("Supplement", f.agentID)+" follow up", f.taskID).
		Want(http.StatusCreated).JSON(&c)
	return f, c
}

func claimSteer(t *testing.T, taskID string) {
	t.Helper()
	testutil.Call(t, testHandler.ClaimTaskSupplement, withURLParam(
		newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", taskID)).Want(http.StatusOK)
}

func ackSteer(t *testing.T, taskID, commentID string, delivered bool, reason string) taskSupplementReceiptResponse {
	t.Helper()
	var receipt taskSupplementReceiptResponse
	testutil.Call(t, testHandler.AckTaskSupplement, withURLParams(
		newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": delivered, "error": reason}),
		"taskId", taskID, "commentId", commentID)).Want(http.StatusOK).JSON(&receipt)
	return receipt
}

// drainSteerHandOff runs the background replay for the fixture's issue now.
func drainSteerHandOff(t *testing.T, issueID string) {
	t.Helper()
	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at = '-infinity' WHERE issue_id = $1`, issueID)
	if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
}

func runsCovering(t *testing.T, agentID, commentID string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1 AND (trigger_comment_id = $2 OR $2 = ANY(coalesced_comment_ids))`, agentID, commentID)
}

func steerReceipts(t *testing.T, commentID string) []CommentSupplementResponse {
	t.Helper()
	return testHandler.listCommentSupplements(t.Context(), parseUUID(testWorkspaceID), []pgtype.UUID{parseUUID(commentID)})[commentID]
}

// Only a definitive miss restores a member comment's ordinary trigger, never a
// missing acknowledgement or an unsuccessful run.
func TestMemberSteerCompletionHandoff(t *testing.T) {
	for _, tc := range []struct {
		name, reason                              string
		unclaimed, failed, direct, retry, handOff bool
	}{
		{name: "never claimed", unclaimed: true, handOff: true},
		{name: "confirmed miss", reason: "turn_missed", handOff: true},
		{name: "never claimed by a failed run", unclaimed: true, failed: true},
		{name: "missed by a failed run", reason: "turn_missed", failed: true},
		{name: "sent to one exact run", reason: "turn_missed", direct: true},
		{name: "manual retry", reason: "turn_missed", retry: true},
		{name: "lost ack"},
		{name: "cancelled injection", reason: "turn_ended"},
		{name: "timeout", reason: "timeout"},
		{name: "rejected", reason: "provider_rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c := newMemberSteer(t, "pi")
			if tc.direct {
				// Leave only the run-only supplement bound to the turn.
				dbfx.Exec(t, `DELETE FROM task_supplement WHERE task_id = $1`, f.taskID)
				supplementRequest(t, f, "0199a4e8-22ce-7b01-bba5-888888888888", agentMention("Supplement", f.agentID)+" this run only").
					Want(http.StatusCreated).JSON(&c)
			}
			if tc.retry {
				// RetryTaskSupplement reopens a failed row and keeps its attempt count.
				dbfx.Exec(t, `UPDATE task_supplement SET attempt_count = 1 WHERE task_id = $1`, f.taskID)
			}
			if !tc.unclaimed {
				claimSteer(t, f.taskID)
			}
			if tc.reason != "" {
				ackSteer(t, f.taskID, c.ID, false, tc.reason)
			}
			if tc.failed {
				testutil.Call(t, testHandler.FailTask, withURLParam(
					newOwnerDaemonRequest(http.MethodPost, "/fail", map[string]any{"error": "boom", "failure_reason": "agent_error"}),
					"taskId", f.taskID)).Want(http.StatusOK)
			} else {
				completeTaskViaDaemon(t, f.taskID)
				completeTaskViaDaemon(t, f.taskID) // duplicate terminal callback
			}
			if tc.name == "lost ack" {
				ackSteer(t, f.taskID, c.ID, true, "") // the provider had accepted the message
				if got := steerReceipts(t, c.ID); len(got) != 1 || got[0].Status != "delivered" {
					t.Fatalf("late delivery was not recorded: %+v", got)
				}
			}
			drainSteerHandOff(t, f.issueID)
			wantRuns, wantReceipts := 0, 1
			if tc.handOff {
				wantRuns, wantReceipts = 1, 0
			}
			if n := runsCovering(t, f.agentID, c.ID); n != wantRuns {
				t.Fatalf("follow-ups = %d, want %d", n, wantRuns)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE task_id = $1 AND comment_id = $2`, f.taskID, c.ID); n != wantReceipts {
				t.Fatalf("stored receipts = %d, want %d", n, wantReceipts)
			}
			for _, receipt := range steerReceipts(t, c.ID) {
				if receipt.FailureReason != nil && *receipt.FailureReason == "turn_missed" {
					t.Fatalf("internal reason reached clients: %+v", receipt)
				}
			}
		})
	}
}

// A confirmed miss stays in flight until the run ends. A delivery confirmed
// meanwhile wins, and a hand-off that current routing refuses leaves the
// member the ordinary failure and its manual resend.
func TestMissedSteerReceiptFollowsTheHandOff(t *testing.T) {
	for _, mode := range []string{"late delivery", "suppressed", "mention removed"} {
		t.Run(mode, func(t *testing.T) {
			f, c := newMemberSteer(t, "pi")
			claimSteer(t, f.taskID)
			if got := ackSteer(t, f.taskID, c.ID, false, "turn_missed"); got.Status != "delivering" || got.FailureReason != nil {
				t.Fatalf("confirmed miss offered a resend before the run ended: %+v", got)
			}
			want := "failed"
			switch mode {
			case "late delivery":
				want = "delivered"
				ackSteer(t, f.taskID, c.ID, true, "")
			case "suppressed":
				dbfx.Exec(t, `UPDATE comment SET suppressed_agent_ids = ARRAY[$2::uuid] WHERE id = $1`, c.ID, f.agentID)
			case "mention removed":
				dbfx.Exec(t, `UPDATE comment SET content = 'No agent recipient remains', revision = revision + 1 WHERE id = $1`, c.ID)
			}
			var published []CommentSupplementResponse
			testHandler.Bus.Subscribe(protocol.EventCommentUpdated, func(e events.Event) {
				payload, _ := e.Payload.(map[string]any)
				if comment, ok := payload["comment"].(CommentResponse); ok && comment.ID == c.ID {
					published = comment.Supplements
				}
			})
			completeTaskViaDaemon(t, f.taskID)
			drainSteerHandOff(t, f.issueID)
			if n := runsCovering(t, f.agentID, c.ID); n != 0 {
				t.Fatalf("follow-ups = %d, want none", n)
			}
			receipts := steerReceipts(t, c.ID)
			if len(receipts) != 1 || receipts[0].Status != want {
				t.Fatalf("receipts = %+v, want one %s", receipts, want)
			}
			if want == "failed" {
				if receipts[0].FailureReason == nil || *receipts[0].FailureReason != "turn_ended" {
					t.Fatalf("refused hand-off lacks the manual recovery: %+v", receipts)
				}
				if len(published) != 1 || published[0].Status != "failed" {
					t.Fatalf("clients were not told about the refused hand-off: %+v", published)
				}
			}
		})
	}
}

// Clients offer to resend a comment once its run has ended without reading it,
// so the hand-off has to be visible before the end of the run is.
func TestMissedSteerIsHandedOffBeforeClientsSeeTheRunEnd(t *testing.T) {
	f, c := newMemberSteer(t, "codex")
	receiptGone, runEnded := false, false
	testHandler.Bus.Subscribe(protocol.EventCommentUpdated, func(e events.Event) {
		payload, _ := e.Payload.(map[string]any)
		if comment, ok := payload["comment"].(CommentResponse); ok && comment.ID == c.ID {
			receiptGone = len(comment.Supplements) == 0 && comment.SupplementStatus == ""
		}
	})
	testHandler.Bus.Subscribe(protocol.EventTaskCompleted, func(e events.Event) {
		if e.TaskID != f.taskID {
			if payload, _ := e.Payload.(map[string]any); payload["task_id"] != f.taskID {
				return
			}
		}
		runEnded = true
		if !receiptGone {
			t.Error("the run ended for clients that still hold its receipt")
		}
		// A client that refetches now, before reconciliation, sees no receipt either.
		if got := steerReceipts(t, c.ID); len(got) != 0 {
			t.Errorf("refetch during completion returned %+v", got)
		}
	})
	completeTaskViaDaemon(t, f.taskID)
	if !runEnded {
		t.Fatal("no completion event observed")
	}
	if n := runsCovering(t, f.agentID, c.ID); n != 1 {
		t.Fatalf("follow-ups = %d, want 1", n)
	}
}

// The member steers C into A, then queues B in the same thread. When B is
// claimed before A's completion reconciles, C can neither join B nor start a
// run of its own, and must still be handled exactly once after B.
func TestMissedSteerWaitsForAnActiveSuccessor(t *testing.T) {
	f, c := newMemberSteer(t, "codex")
	var next CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(
		newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
			"content": agentMention("Supplement", f.agentID) + " next round", "parent_id": c.ID,
		}), "id", f.issueID)).Want(http.StatusCreated).JSON(&next)
	var successor string
	dbfx.QueryRow(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = now(), delivered_comment_ids = ARRAY[trigger_comment_id]
		WHERE agent_id = $1 AND trigger_comment_id = $2 RETURNING id`, f.agentID, next.ID).Scan(&successor)

	completeTaskViaDaemon(t, f.taskID)
	drainSteerHandOff(t, f.issueID)
	if n := runsCovering(t, f.agentID, c.ID); n != 0 {
		t.Fatalf("the claimed successor took over a comment it was not given (%d runs)", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id = $1 AND agent_id = $2`, c.ID, f.agentID); n != 1 {
		t.Fatalf("accepted input records = %d, want 1", n)
	}
	if got := steerReceipts(t, c.ID); len(got) != 0 {
		t.Fatalf("a waiting hand-off offers a resend: %+v", got)
	}

	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1`, successor)
	completeTaskViaDaemon(t, successor)
	drainSteerHandOff(t, f.issueID)
	var followUp string
	dbfx.QueryRow(t, `UPDATE agent_task_queue SET status = 'running', dispatched_at = now(), started_at = now(), delivered_comment_ids = ARRAY[trigger_comment_id]
		WHERE agent_id = $1 AND trigger_comment_id = $2 RETURNING id`, f.agentID, c.ID).Scan(&followUp)
	completeTaskViaDaemon(t, followUp)
	drainSteerHandOff(t, f.issueID)
	if n := runsCovering(t, f.agentID, c.ID); n != 1 {
		t.Fatalf("the comment got %d runs, want exactly 1", n)
	}
	if n := dbfx.Count(t, `SELECT (SELECT count(*) FROM comment_delivery_obligation WHERE comment_id = $1) + (SELECT count(*) FROM task_supplement WHERE comment_id = $1)`, c.ID); n != 0 {
		t.Fatalf("%d hand-off records left after delivery", n)
	}
}

func TestCreateCommentSteerNeverRetargetsAnotherTurn(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	dbfx.Exec(t, `UPDATE comment SET content = $2 WHERE id = $1`, f.triggerID, agentMention("A", f.agentID)+" original thread")
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	// The chosen turn ends before the send arrives, and the same agent has
	// meanwhile started a turn for another thread.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)
	otherRoot := dbfx.Comment(t, f.issueID, agentMention("A", f.agentID)+" unrelated thread")
	successor := dbfx.Task(t, f.agentID, testutil.Cols{
		"issue_id": f.issueID, "runtime_id": f.runtimeID, "trigger_comment_id": otherRoot,
		"status": "running", "started_at": testutil.Raw("now()"),
	})
	dbfx.Exec(t, `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, $4)`,
		successor, testWorkspaceID, f.issueID, protocol.DaemonCapabilityTaskSupplementV1)
	dbfx.Cleanup(t, `DELETE FROM task_supplement_capability WHERE task_id = $1`, successor)
	dbfx.Cleanup(t, `DELETE FROM task_supplement WHERE task_id = $1`, successor)

	var sent CommentResponse
	postSteeredComment(t, f.issueID, f.triggerID, "Only change the original task", f.taskID).Want(http.StatusCreated).JSON(&sent)
	if len(sent.Supplements) != 0 {
		t.Fatalf("the chosen turn ended, but the send steered another turn: %+v", sent.Supplements)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE task_id = $1`, successor); n != 0 {
		t.Fatalf("successor turn received %d steered messages", n)
	}
}

func TestCompletionKeepsAnAgentTheAuthorChoseNotToStart(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	otherAgent, otherTask := runningSteerableTask(t, f, "Other recipient")
	content := agentMention("A", f.agentID) + " and " + agentMention("B", otherAgent) + " only do this once"
	dbfx.Exec(t, `UPDATE comment SET content = $2 WHERE id = $1`, f.triggerID, content)
	dbfx.Exec(t, `UPDATE agent_task_queue SET trigger_comment_id = $2, comment_thread_id = $2, delivered_comment_ids = ARRAY[$2::uuid] WHERE id = $1`, otherTask, f.triggerID)
	// B is working in this thread; the reply goes to A only ("Won't start
	// this time" for B, or "Send as a new run" for a receipt A missed).
	body := map[string]any{"content": content, "parent_id": f.triggerID, "suppress_agent_ids": []string{otherAgent}}
	testutil.Call(t, testHandler.CreateComment, withURLParam(
		newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body), "id", f.issueID)).Want(http.StatusCreated)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1`, otherAgent); n != 1 {
		t.Fatalf("the reply started another B run: %d", n)
	}
	completeTaskViaDaemon(t, otherTask)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1`, otherAgent); n != 1 {
		t.Fatalf("B's completion replayed the reply into %d runs, want 1", n)
	}
}

func TestCreateCommentSteerIgnoresATurnOfAnotherIssue(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	// The same agent is also running on another issue.
	otherIssueID := dbfx.Issue(t, "Another issue")
	elsewhere := dbfx.Task(t, f.agentID, testutil.Cols{
		"issue_id": otherIssueID, "runtime_id": f.runtimeID, "status": "running", "started_at": testutil.Raw("now()"),
	})
	dbfx.Exec(t, `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, $4)`,
		elsewhere, testWorkspaceID, otherIssueID, protocol.DaemonCapabilityTaskSupplementV1)
	dbfx.Cleanup(t, `DELETE FROM task_supplement_capability WHERE task_id = $1`, elsewhere)
	content := agentMention("Supplement", f.agentID) + " only web"

	var created CommentResponse
	postSteeredComment(t, f.issueID, "", content, elsewhere).Want(http.StatusCreated).JSON(&created)
	if len(created.Supplements) != 0 {
		t.Fatalf("receipts = %+v, want none for a turn of another issue", created.Supplements)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE task_id = $1`, elsewhere); n != 0 {
		t.Fatalf("another issue's turn received %d messages", n)
	}
	if outcome, ok := outcomeFor(created.TriggerOutcomes, f.agentID); !ok || outcome.Status == DispatchSteered {
		t.Fatalf("recipient outcome = %+v (%v), want its normal trigger", outcome, ok)
	}
}

func TestUpdateCommentKeepsTheLatestEditsSuppression(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)
	commentID := dbfx.Comment(t, f.issueID, "initial body")
	h := *testHandler
	h.Bus = events.New()
	laterContent := agentMention("A", f.agentID) + " latest edit"
	nested := false
	h.Bus.Subscribe(protocol.EventCommentUpdated, func(events.Event) {
		if nested {
			return
		}
		nested = true
		// A second editor saves right after the first edit's text commits.
		later := withURLParam(newRequest(http.MethodPut, "/api/comments/"+commentID, map[string]any{
			"content": laterContent, "expected_revision": 2, "suppress_agent_ids": []string{},
		}), "commentId", commentID)
		testutil.Call(t, h.UpdateComment, later).Want(http.StatusOK)
	})
	first := withURLParam(newRequest(http.MethodPut, "/api/comments/"+commentID, map[string]any{
		"content": agentMention("A", f.agentID) + " first edit", "expected_revision": 1, "suppress_agent_ids": []string{f.agentID},
	}), "commentId", commentID)
	testutil.Call(t, h.UpdateComment, first).Want(http.StatusOK)
	saved, err := testHandler.Queries.GetComment(context.Background(), parseUUID(commentID))
	if err != nil {
		t.Fatal(err)
	}
	if saved.Content != laterContent || saved.Revision != 3 {
		t.Fatalf("latest body/revision = %q/%d", saved.Content, saved.Revision)
	}
	if len(saved.SuppressedAgentIds) != 0 {
		t.Fatalf("the latest edit starts A, but an earlier edit's choice stayed: %v", saved.SuppressedAgentIds)
	}
}

func TestCreateCommentSteerKeepsSkillCapsuleCommentsAsOwnTurns(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	dbfx.Exec(t, `UPDATE comment SET content = $2 WHERE id = $1`, f.triggerID,
		agentMention("Supplement", f.agentID)+" original objective")
	dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, f.taskID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)

	// A member's explicit skill selection cannot ride the text-only
	// supplement channel: the comment must keep its own deferred turn even
	// when the client asked to steer the running one.
	var created CommentResponse
	postSteeredComment(t, f.issueID, f.triggerID, "[/review](slash://skill/selected) review this", f.taskID).Want(http.StatusCreated).JSON(&created)
	if len(created.Supplements) != 0 {
		t.Fatalf("member skill capsule merged into the running turn's text channel: %+v", created.Supplements)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE comment_id = $1`, created.ID); n != 0 {
		t.Fatalf("stored %d supplement receipts", n)
	}
	completeTaskViaDaemon(t, f.taskID)
	var trigger string
	dbfx.QueryRow(t, `SELECT trigger_comment_id FROM agent_task_queue WHERE issue_id = $1 AND id <> $2`,
		f.issueID, f.taskID).Scan(&trigger)
	if trigger != created.ID {
		t.Fatalf("follow-up trigger = %s, want the skill-capsule comment %s", trigger, created.ID)
	}
}

// steerMemberAttachment inserts an attachment row owned by the steering member
// so LinkAttachmentsToComment accepts the bind.
func steerMemberAttachment(t *testing.T, issueID, uploaderID, filename string) string {
	t.Helper()
	return dbfx.Insert(t, "attachment", testutil.Cols{
		"workspace_id": testWorkspaceID, "issue_id": issueID,
		"uploader_type": "member", "uploader_id": uploaderID,
		"filename": filename, "url": "https://example.test/" + filename,
		"content_type": "image/png", "size_bytes": 7,
	})
}

// A comment carrying attachments steers the running turn instead of being
// forced into a follow-up. The claim hands the daemon the attachment
// metadata, and content that does not already name an attachment gains the
// inline reference — the composer and the CLI inline it themselves; this is
// the fallback that keeps reference-blind API callers (and daemons predating
// the metadata field, which read only the content) working.
func TestCreateCommentSteersWithAttachments(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	dbfx.Exec(t, `UPDATE comment SET content = $2 WHERE id = $1`, f.triggerID,
		agentMention("Supplement", f.agentID)+" original objective")
	dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, f.taskID)
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), f.issueID)

	referenced := steerMemberAttachment(t, f.issueID, testUserID, "referenced.png")
	unreferenced := steerMemberAttachment(t, f.issueID, testUserID, "unreferenced.png")
	content := agentMention("Supplement", f.agentID) + " see ![shot](/api/attachments/" + referenced + "/download)"
	body := map[string]any{
		"content":        content,
		"attachment_ids": []string{referenced, unreferenced},
		"steer_task_ids": []string{f.taskID},
	}
	var created CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(
		newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body), "id", f.issueID),
	).Want(http.StatusCreated).JSON(&created)
	if len(created.Supplements) != 1 || created.Supplements[0].TaskID != f.taskID || created.Supplements[0].Status != "pending" {
		t.Fatalf("receipts = %+v, want pending for the steered running turn", created.Supplements)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, f.issueID); n != 1 {
		t.Fatalf("steering created %d runs, want the running turn only", n)
	}

	var claimed struct {
		CommentID   string `json:"comment_id"`
		Content     string `json:"content"`
		Attachments []struct {
			ID          string `json:"id"`
			Filename    string `json:"filename"`
			ContentType string `json:"content_type"`
			SizeBytes   int64  `json:"size_bytes"`
		} `json:"attachments"`
	}
	testutil.Call(t, testHandler.ClaimTaskSupplement, withURLParam(
		newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", f.taskID)).Want(http.StatusOK).JSON(&claimed)
	if claimed.CommentID != created.ID {
		t.Fatalf("claim comment = %s, want %s", claimed.CommentID, created.ID)
	}
	if len(claimed.Attachments) != 2 {
		t.Fatalf("claim attachments = %+v, want both", claimed.Attachments)
	}
	ids := map[string]string{}
	for _, a := range claimed.Attachments {
		ids[a.ID] = a.Filename
	}
	if ids[referenced] != "referenced.png" || ids[unreferenced] != "unreferenced.png" {
		t.Fatalf("claim attachment ids = %v, want the posted pair", ids)
	}
	if got := strings.Count(claimed.Content, "/api/attachments/"+referenced+"/download"); got != 1 {
		t.Fatalf("referenced attachment appears %d times in the claim content, want the composer's one reference", got)
	}
	if !strings.Contains(claimed.Content, "![](/api/attachments/"+unreferenced+"/download)") {
		t.Fatalf("unreferenced attachment gained no inline reference: %q", claimed.Content)
	}

	// The receipt update re-broadcasts the whole comment; clients replace their
	// cached copy with it, so it must keep the comment's attachments.
	rec := newCommentEventRecorder()
	testutil.Call(t, rec.h.AckTaskSupplement, withURLParams(
		newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": true}),
		"taskId", f.taskID, "commentId", created.ID)).Want(http.StatusOK)
	if len(rec.events) != 1 || rec.events[0].Type != protocol.EventCommentUpdated {
		t.Fatalf("ack events = %+v, want one comment:updated", rec.events)
	}
	broadcast := rec.events[0].Payload.(map[string]any)["comment"].(CommentResponse)
	got := map[string]bool{}
	for _, a := range broadcast.Attachments {
		got[a.ID] = true
	}
	if len(broadcast.Attachments) != 2 || !got[referenced] || !got[unreferenced] {
		t.Fatalf("comment:updated attachments = %+v, want the posted pair", broadcast.Attachments)
	}
}

// statementCounter counts the reads that go through a Queries value.
type statementCounter struct {
	db.DBTX
	reads int
}

func (c *statementCounter) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.reads++
	return c.DBTX.Query(ctx, sql, args...)
}

func (c *statementCounter) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.reads++
	return c.DBTX.QueryRow(ctx, sql, args...)
}

// Receipts and pending hand-offs come from one statement. Reading them apart
// costs a query per missed receipt, and a hand-off that finishes in between
// brings back the failure of a comment a run has already taken.
func TestMissedSteerReceiptsAreReadInOneStatement(t *testing.T) {
	f, waiting := newMemberSteer(t, "codex")
	ids := []pgtype.UUID{parseUUID(waiting.ID)}
	var refused []string
	for range 2 {
		var c CommentResponse
		postSteeredComment(t, f.issueID, "", agentMention("Supplement", f.agentID)+" one more thing", f.taskID).
			Want(http.StatusCreated).JSON(&c)
		refused, ids = append(refused, c.ID), append(ids, parseUUID(c.ID))
	}
	dbfx.Exec(t, `UPDATE task_supplement SET status = 'failed', failure_reason = 'turn_missed' WHERE task_id = $1`, f.taskID)
	if _, err := testHandler.Queries.HandOffMissedSteers(t.Context(), []pgtype.UUID{parseUUID(f.taskID)}); err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, `DELETE FROM comment_delivery_obligation WHERE issue_id = $1 AND comment_id <> $2`, f.issueID, waiting.ID)

	counter := &statementCounter{DBTX: testPool}
	h := *testHandler
	h.Queries = db.New(counter)
	receipts := h.listCommentSupplements(t.Context(), parseUUID(testWorkspaceID), ids)
	if counter.reads != 1 {
		t.Errorf("reading 3 receipts took %d statements, want 1", counter.reads)
	}
	if got := receipts[waiting.ID]; len(got) != 0 {
		t.Errorf("a waiting hand-off offers a resend: %+v", got)
	}
	for _, id := range refused {
		if got := receipts[id]; len(got) != 1 || got[0].Status != "failed" {
			t.Errorf("a refused hand-off lost its receipt: %+v", got)
		}
	}
}
