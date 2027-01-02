package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// completeTaskViaHandler drives the daemon CompleteTask endpoint for taskID.
func completeTaskViaHandler(t *testing.T, taskID, output string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+taskID+"/complete",
		map[string]any{"output": output},
	)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("taskId", taskID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	testHandler.CompleteTask(w, req)
	return w
}

// pendingTaskCountForAgentIssue counts claimable (queued/dispatched) tasks for
// an (issue, agent) pair.
func pendingTaskCountForAgentIssue(t *testing.T, issueID, agentID string) int {
	t.Helper()
	return dbfx.Count(t,
		`SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status IN ('queued', 'dispatched')`,
		issueID, agentID)
}

// queuedTaskCountForAgentIssue counts only QUEUED (not dispatched) tasks for an
// (issue, agent) pair.
func queuedTaskCountForAgentIssue(t *testing.T, issueID, agentID string) int {
	t.Helper()
	return dbfx.Count(t,
		`SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`,
		issueID, agentID)
}

// taskTriggerOriginatorCoalesced returns (trigger_comment_id, originator_user_id,
// coalesced_comment_ids) as text for the most recent task of (issue, agent).
func taskTriggerOriginatorCoalesced(t *testing.T, issueID, agentID string) (string, string, []string) {
	t.Helper()
	var trigger, originator string
	var coalesced []string
	dbfx.QueryRow(t, `
		SELECT COALESCE(trigger_comment_id::text, ''),
		       COALESCE(originator_user_id::text, ''),
		       coalesced_comment_ids::text[]
		  FROM agent_task_queue
		 WHERE issue_id = $1 AND agent_id = $2
		 ORDER BY created_at DESC
		 LIMIT 1
	`, issueID, agentID).Scan(&trigger, &originator, &coalesced)
	return trigger, originator, coalesced
}

func minutesAgo(n int) time.Time { return time.Now().Add(-time.Duration(n) * time.Minute) }

// reconcileFixture is a run that was created 10 minutes ago for rootID,
// claimed 6 minutes ago and started 5 minutes ago.
type reconcileFixture struct {
	issueID, rootID       string
	agentID, otherAgentID string
}

func newReconcileFixture(t *testing.T) reconcileFixture {
	t.Helper()
	fx := reconcileFixture{
		agentID:      createHandlerTestAgent(t, "Reconcile agent", nil),
		otherAgentID: createHandlerTestAgent(t, "Reconcile other agent", nil),
	}
	fx.issueID = createCommentTriggerPreviewIssue(t, "reconcile", "agent", fx.agentID)
	fx.rootID = dbfx.Comment(t, fx.issueID, "initial request", testutil.Cols{"created_at": minutesAgo(10)})
	return fx
}

func (fx reconcileFixture) comment(t *testing.T, minutes int, content string, over ...testutil.Cols) string {
	t.Helper()
	cols := testutil.Cols{"parent_id": fx.rootID, "created_at": minutesAgo(minutes), "updated_at": minutesAgo(minutes)}
	for _, o := range over {
		for k, v := range o {
			cols[k] = v
		}
	}
	return dbfx.Comment(t, fx.issueID, content, cols)
}

func (fx reconcileFixture) run(t *testing.T, over testutil.Cols) string {
	t.Helper()
	cols := testutil.Cols{
		"runtime_id": testRuntimeID, "issue_id": fx.issueID, "status": "running",
		"trigger_comment_id": fx.rootID, "delivered_comment_ids": []string{fx.rootID},
		"created_at": minutesAgo(10), "dispatched_at": minutesAgo(6), "started_at": minutesAgo(5),
	}
	for k, v := range over {
		cols[k] = v
	}
	return dbfx.Task(t, fx.agentID, cols)
}

func completeRun(t *testing.T, taskID string) {
	t.Helper()
	if w := completeTaskViaHandler(t, taskID, "done"); w.Code != http.StatusOK {
		t.Fatalf("CompleteTask: %d: %s", w.Code, w.Body.String())
	}
}

// requireFollowUp checks that exactly the given comments wait in one follow-up
// run of the agent and that nobody else was started.
func (fx reconcileFixture) requireFollowUp(t *testing.T, commentIDs ...string) {
	t.Helper()
	if len(commentIDs) == 0 {
		requireQueuedRuns(t, fx.issueID, nil)
		return
	}
	if runs := queuedRuns(t, fx.issueID); len(runs) != 1 || runs[0].AgentID != fx.agentID {
		t.Fatalf("queued runs = %+v, want one follow-up of the agent", runs)
	}
	trigger, _, coalesced := taskTriggerOriginatorCoalesced(t, fx.issueID, fx.agentID)
	if got, want := sortedCopy(append(coalesced, trigger)...), sortedCopy(commentIDs...); !sameIDs(got, want) {
		t.Fatalf("follow-up covers %v, want %v", got, want)
	}
}

// TestCompletionReconcilesMissedComments: a comment meant for the agent that
// its run never received gets one follow-up when the run completes. Agent
// comments need an explicit mention, or two agents could keep each other busy.
func TestCompletionReconcilesMissedComments(t *testing.T) {
	agentAuthor := func(fx reconcileFixture) testutil.Cols {
		return testutil.Cols{"author_type": "agent", "author_id": fx.otherAgentID}
	}
	for _, tc := range []struct {
		name string
		// arrange adds comments and may change the run; it returns the comments
		// the follow-up must cover.
		arrange func(t *testing.T, fx reconcileFixture, run testutil.Cols) []string
	}{
		{"nothing new", func(*testing.T, reconcileFixture, testutil.Cols) []string { return nil }},
		{"during the run", func(t *testing.T, fx reconcileFixture, _ testutil.Cols) []string {
			return []string{fx.comment(t, 1, "also handle this")}
		}},
		{"between claim and start", func(t *testing.T, fx reconcileFixture, _ testutil.Cols) []string {
			return []string{fx.comment(t, 5, "squeezed in", testutil.Cols{"created_at": time.Now().Add(-330 * time.Second)})}
		}},
		{"before the claim, next to a delivered one", func(t *testing.T, fx reconcileFixture, run testutil.Cols) []string {
			delivered := fx.comment(t, 8, "folded in while queued")
			run["coalesced_comment_ids"] = []string{delivered}
			run["delivered_comment_ids"] = []string{fx.rootID, delivered}
			return []string{fx.comment(t, 7, "lost the merge race")}
		}},
		// A retry's planned comments are older than the retry itself.
		{"planned, part delivered", func(t *testing.T, fx reconcileFixture, run testutil.Cols) []string {
			self := agentMention("Agent", fx.agentID)
			first, second, trigger := fx.comment(t, 9, self+" one"), fx.comment(t, 8, self+" two"), fx.comment(t, 7, self+" three")
			run["created_at"] = minutesAgo(6)
			run["trigger_comment_id"], run["coalesced_comment_ids"] = trigger, []string{first, second}
			run["delivered_comment_ids"] = []string{first, trigger}
			return []string{second}
		}},
		{"planned, only the trigger delivered", func(t *testing.T, fx reconcileFixture, run testutil.Cols) []string {
			self := agentMention("Agent", fx.agentID)
			first, second, trigger := fx.comment(t, 9, self+" one"), fx.comment(t, 8, self+" two"), fx.comment(t, 7, self+" three")
			run["created_at"] = minutesAgo(6)
			run["trigger_comment_id"], run["coalesced_comment_ids"] = trigger, []string{first, second}
			run["delivered_comment_ids"] = []string{trigger}
			return []string{first, second}
		}},
		// The other agent was started when the comment was posted.
		{"for another agent", func(t *testing.T, fx reconcileFixture, _ testutil.Cols) []string {
			fx.comment(t, 1, agentMention("Other", fx.otherAgentID)+" take a look")
			return nil
		}},
		{"agent names the agent", func(t *testing.T, fx reconcileFixture, _ testutil.Cols) []string {
			return []string{fx.comment(t, 1, agentMention("Agent", fx.agentID)+" also handle this", agentAuthor(fx))}
		}},
		{"agent names nobody", func(t *testing.T, fx reconcileFixture, _ testutil.Cols) []string {
			fx.comment(t, 1, "looks good to me", agentAuthor(fx))
			return nil
		}},
		// Posting it would have woken the leader; the clock alone must not.
		{"worker reply to a leader", func(t *testing.T, fx reconcileFixture, run testutil.Cols) []string {
			squadID := dbfx.Squad(t, "Reconcile squad", fx.agentID)
			dbfx.Exec(t, `UPDATE issue SET assignee_type = 'squad', assignee_id = $2 WHERE id = $1`, fx.issueID, squadID)
			run["is_leader_task"], run["squad_id"] = true, squadID
			fx.comment(t, 1, "done, pushed the change", agentAuthor(fx))
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newReconcileFixture(t)
			cols := testutil.Cols{}
			want := tc.arrange(t, fx, cols)
			taskID := fx.run(t, cols)
			completeRun(t, taskID)
			fx.requireFollowUp(t, want...)

			// The daemon repeats /complete when the response was lost. The
			// follow-up may have finished by then.
			dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1 AND status = 'queued'`, fx.issueID)
			completeRun(t, taskID)
			requireQueuedRuns(t, fx.issueID, nil)
		})
	}
}

// TestCompletionAfterCancelledFollowUp: a follow-up someone cancelled stays
// cancelled when the earlier run completes. A system cancellation, or an edit
// made after the cancellation, still needs an answer.
func TestCompletionAfterCancelledFollowUp(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		byAgent, system, edit, wants bool
	}{
		{name: "by a member"},
		{name: "by a member, agent comment", byAgent: true},
		{name: "by the system", system: true, wants: true},
		{name: "by a member, then edited", edit: true, wants: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newReconcileFixture(t)
			content, cols := "reviewer request", testutil.Cols{}
			if tc.byAgent {
				content = agentMention("Agent", fx.agentID) + " review result"
				cols["author_type"], cols["author_id"] = "agent", fx.otherAgentID
			}
			commentID := fx.comment(t, 1, content, cols)
			runningID := fx.run(t, nil)
			followUpID := fx.run(t, testutil.Cols{
				"status": "queued", "trigger_comment_id": commentID, "delivered_comment_ids": []string{},
				"created_at": minutesAgo(1), "dispatched_at": nil, "started_at": nil,
			})
			if tc.system {
				if _, err := testHandler.TaskService.CancelTask(t.Context(), parseUUID(followUpID)); err != nil {
					t.Fatal(err)
				}
			} else {
				testutil.Call(t, testHandler.CancelTaskByUser, cancelTaskByUserRequest(t, testUserID, followUpID)).Want(http.StatusOK)
			}
			if tc.edit {
				updateCommentForTriggerPreviewTest(t, commentID, map[string]any{"content": "edited reviewer request"})
			}
			completeRun(t, runningID)
			if tc.wants {
				fx.requireFollowUp(t, commentID)
				return
			}
			fx.requireFollowUp(t)
			newer := postCommentForTriggerPreviewTest(t, fx.issueID, map[string]any{"content": "new input", "parent_id": fx.rootID})
			fx.requireFollowUp(t, newer)
		})
	}
}

// A cancellation older than the completing run belongs to an earlier attempt
// and must not hide the comment from a later retry.
func TestReconcileIgnoresCancellationBeforeTheRun(t *testing.T) {
	fx := newReconcileFixture(t)
	commentID := fx.comment(t, 120, "retry this exact input")
	fx.run(t, testutil.Cols{
		"status": "cancelled", "trigger_comment_id": commentID, "delivered_comment_ids": []string{},
		"created_at": minutesAgo(120), "completed_at": minutesAgo(90), "cancelled_by_type": "member", "cancelled_by_id": testUserID,
	})
	comments, err := testHandler.Queries.ListReconcilableCommentsForIssueSince(t.Context(), db.ListReconcilableCommentsForIssueSinceParams{
		IssueID: parseUUID(fx.issueID), AgentID: parseUUID(fx.agentID),
		PlannedCommentIds: []pgtype.UUID{parseUUID(commentID)},
		Since:             pgtype.Timestamptz{Time: minutesAgo(60), Valid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 || comments[0].ID != parseUUID(commentID) {
		t.Fatalf("reconcilable comments = %d, want the retried one", len(comments))
	}
}
