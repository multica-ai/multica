package handler

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Guidance that reached a run after it had already
// posted its reply, and that the run then never answered, gets a follow-up run
// on completion. Everything the run did answer stays bound to the turn.
func TestCompletionReplaysOnlyUnansweredSteeredGuidance(t *testing.T) {
	for _, tc := range []struct {
		name string
		// delivered acknowledges the receipt with a delivery time; otherwise
		// the receipt is marked failed.
		delivered bool
		// agentComment is when the run commented: "none", "before" or "after"
		// the guidance was delivered.
		agentComment string
		// output is the run's final output; a non-trivial one becomes the
		// completion fallback comment when the run posted nothing.
		output   string
		fail     bool
		wantNext bool
	}{
		{name: "unanswered after delivery", delivered: true, agentComment: "none", output: "done", wantNext: true},
		{name: "reply posted before delivery only", delivered: true, agentComment: "before", output: "done", wantNext: true},
		{name: "reply posted after delivery", delivered: true, agentComment: "after", output: "done", wantNext: false},
		{name: "fallback comment answers it", delivered: true, agentComment: "none", output: "Handled the added guidance: ran the tests.", wantNext: false},
		{name: "delivery failed", delivered: false, agentComment: "none", output: "done", wantNext: false},
		{name: "run failed", delivered: true, agentComment: "none", fail: true, wantNext: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newSupplementFixture(t, "codex", "running", true)
			dbfx.Exec(t, `UPDATE comment SET content = $2 WHERE id = $1`, fixture.triggerID,
				fmt.Sprintf("[@Supplement](mention://agent/%s) original objective", fixture.agentID))
			dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, fixture.taskID)
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, fixture.issueID)

			if tc.agentComment == "before" {
				dbfx.Comment(t, fixture.issueID, "Results posted.", testutil.Cols{
					"author_type": "agent", "author_id": fixture.agentID, "parent_id": fixture.triggerID,
					"source_task_id": fixture.taskID, "created_at": testutil.Raw("now() - interval '1 minute'"),
				})
			}

			var supplement CommentResponse
			supplementRequest(t, fixture, "0199a4e8-22ce-7b01-bba5-254254254254", "Run the data product tests and report.").
				Want(http.StatusCreated).JSON(&supplement)
			if tc.delivered {
				if _, err := testHandler.Queries.ClaimNextTaskSupplement(t.Context(), db.ClaimNextTaskSupplementParams{
					TaskID: parseUUID(fixture.taskID), IncludeAgentAuthored: true,
				}); err != nil {
					t.Fatalf("claim: %v", err)
				}
				if _, err := testHandler.Queries.AckTaskSupplementDelivered(t.Context(), db.AckTaskSupplementDeliveredParams{
					TaskID: parseUUID(fixture.taskID), CommentID: parseUUID(supplement.ID),
				}); err != nil {
					t.Fatalf("ack: %v", err)
				}
			} else {
				dbfx.Exec(t, `UPDATE task_supplement SET status = 'failed' WHERE comment_id = $1`, supplement.ID)
			}

			if tc.agentComment == "after" {
				dbfx.Comment(t, fixture.issueID, "Ran the tests as asked.", testutil.Cols{
					"author_type": "agent", "author_id": fixture.agentID, "parent_id": fixture.triggerID,
					"source_task_id": fixture.taskID, "created_at": testutil.Raw("now() + interval '1 second'"),
				})
			}

			if tc.fail {
				req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+fixture.taskID+"/fail",
					map[string]any{"error": "boom"})
				testutil.Call(t, testHandler.FailTask, withURLParam(req, "taskId", fixture.taskID)).Want(http.StatusOK)
			} else {
				req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+fixture.taskID+"/complete",
					map[string]any{"output": tc.output})
				testutil.Call(t, testHandler.CompleteTask, withURLParam(req, "taskId", fixture.taskID)).Want(http.StatusOK)
			}

			n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue
				WHERE issue_id = $1 AND id <> $2 AND trigger_comment_id = $3 AND status = 'queued'`,
				fixture.issueID, fixture.taskID, supplement.ID)
			if tc.wantNext && n != 1 {
				t.Fatalf("follow-up runs for the unanswered guidance = %d, want 1", n)
			}
			if tc.wantNext {
				// At most one replay: the follow-up runs to completion without
				// commenting and nothing new arrives; no third run may start.
				var followID string
				dbfx.QueryRow(t, `SELECT id FROM agent_task_queue WHERE issue_id = $1 AND id <> $2`,
					fixture.issueID, fixture.taskID).Scan(&followID)
				dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running', dispatched_at = now(), started_at = now(),
					delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, followID)
				req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+followID+"/complete",
					map[string]any{"output": "done"})
				testutil.Call(t, testHandler.CompleteTask, withURLParam(req, "taskId", followID)).Want(http.StatusOK)
				if extra := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND id NOT IN ($2, $3)`,
					fixture.issueID, fixture.taskID, followID); extra != 0 {
					t.Fatalf("completing the follow-up started %d more runs, want none", extra)
				}
			}
			if !tc.wantNext {
				if total := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND id <> $2`,
					fixture.issueID, fixture.taskID); total != 0 {
					t.Fatalf("completion created %d runs, want none", total)
				}
			}
		})
	}
}
