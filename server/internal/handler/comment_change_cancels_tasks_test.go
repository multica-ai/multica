package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// Editing or deleting a comment cancels every active run on its issue that
// planned to act on it, as the trigger or as a coalesced input, and leaves the
// issue's other runs alone (MUL-12030).
func TestCommentChangeCancelsOnlyRunsPlannedOnIt(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for name, change := range map[string]func(t *testing.T, commentID string){
		"edit": func(t *testing.T, commentID string) {
			testutil.Call(t, testHandler.UpdateComment, withURLParam(newRequest(http.MethodPut, "/api/comments/"+commentID, map[string]any{
				"content": "revised words",
			}), "commentId", commentID)).Want(http.StatusOK)
		},
		"delete": func(t *testing.T, commentID string) {
			testutil.Call(t, testHandler.DeleteComment, withURLParam(newRequest(http.MethodDelete, "/api/comments/"+commentID, nil), "commentId", commentID)).Want(http.StatusNoContent)
		},
	} {
		t.Run(name, func(t *testing.T) {
			issueID := dbfx.Issue(t, "comment change cancels its runs")
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
			changed := dbfx.Comment(t, issueID, "original words")
			other := dbfx.Comment(t, issueID, "separate request")

			// One agent each: an agent holds one pending run per thread.
			task := func(agentName, trigger string, coalesced ...string) string {
				return dbfx.Task(t, dbfx.Agent(t, agentName+" "+name, testRuntimeID), testutil.Cols{
					"runtime_id": testRuntimeID, "issue_id": issueID, "status": "queued",
					"trigger_comment_id": trigger, "coalesced_comment_ids": append([]string{}, coalesced...),
				})
			}
			want := map[string]string{
				task("triggered", changed):        "cancelled",
				task("coalesced", other, changed): "cancelled",
				task("unrelated", other):          "queued",
			}

			change(t, changed)

			for id, status := range want {
				var got, agent string
				dbfx.QueryRow(t, `SELECT t.status, a.name FROM agent_task_queue t JOIN agent a ON a.id = t.agent_id WHERE t.id=$1`, id).Scan(&got, &agent)
				if got != status {
					t.Errorf("%s run is %s, want %s", agent, got, status)
				}
			}
		})
	}
}
