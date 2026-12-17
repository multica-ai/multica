package handler

import (
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestReview12841MissedSteerReceiptAndLatestRoute(t *testing.T) {
	for _, mode := range []string{"replay", "late delivery", "suppressed", "mention removed"} {
		t.Run(mode, func(t *testing.T) {
			f := newSupplementFixture(t, "pi", "running", true)
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
			dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, f.taskID)
			var c CommentResponse
			postSteeredComment(t, f.issueID, "", agentMention("Pi", f.agentID)+" follow up", f.taskID).
				Want(http.StatusCreated).JSON(&c)
			testutil.Call(t, testHandler.ClaimTaskSupplement, withURLParam(
				newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", f.taskID)).Want(http.StatusOK)
			ack := func(delivered bool) taskSupplementReceiptResponse {
				t.Helper()
				var result taskSupplementReceiptResponse
				testutil.Call(t, testHandler.AckTaskSupplement, withURLParams(
					newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": delivered, "error": "turn_missed"}),
					"taskId", f.taskID, "commentId", c.ID)).Want(http.StatusOK).JSON(&result)
				return result
			}
			if result := ack(false); result.Status != "delivering" || result.FailureReason != nil {
				t.Fatalf("confirmed miss exposed a failed/resend receipt before completion: %+v", result)
			}
			switch mode {
			case "late delivery":
				if result := ack(true); result.Status != "delivered" || result.FailureReason != nil {
					t.Fatalf("late delivery did not replace miss: %+v", result)
				}
			case "suppressed":
				// Completion must respect the latest persisted composer choice.
				dbfx.Exec(t, `UPDATE comment SET suppressed_agent_ids = ARRAY[$2::uuid] WHERE id = $1`, c.ID, f.agentID)
			case "mention removed":
				dbfx.Exec(t, `UPDATE comment SET content = 'No agent recipient remains', revision = revision + 1 WHERE id = $1`, c.ID)
			}
			completeTaskViaDaemon(t, f.taskID)
			completeTaskViaDaemon(t, f.taskID)
			wantRuns := 0
			if mode == "replay" {
				wantRuns = 1
			}
			if got := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1 AND trigger_comment_id = $2`, f.agentID, c.ID); got != wantRuns {
				t.Fatalf("follow-up count = %d, want %d", got, wantRuns)
			}
			receipts := testHandler.listCommentSupplements(t.Context(), parseUUID(testWorkspaceID), []pgtype.UUID{parseUUID(c.ID)})[c.ID]
			if mode == "replay" {
				if len(receipts) != 0 {
					t.Fatalf("handled follow-up retained stale resend receipt: %+v", receipts)
				}
				return
			}
			if len(receipts) != 1 {
				t.Fatalf("non-replayed guidance lost its receipt: %+v", receipts)
			}
			if mode == "late delivery" {
				if receipts[0].Status != "delivered" || receipts[0].FailureReason != nil {
					t.Fatalf("confirmed delivery changed after completion: %+v", receipts)
				}
			} else if receipts[0].Status != "failed" || receipts[0].FailureReason == nil || *receipts[0].FailureReason != "turn_ended" {
				t.Fatalf("unrouted guidance lacks existing manual recovery: %+v", receipts)
			}
		})
	}
}
