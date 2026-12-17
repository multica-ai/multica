package handler

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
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
	for _, provider := range []string{"codex", "grok", "cursor", "kiro", "pi", "antigravity", "hermes"} {
		t.Run(provider, func(t *testing.T) {
			f := newSupplementFixture(t, provider, "running", true)
			dbfx.Exec(t, `UPDATE comment SET content = $2 WHERE id = $1`, f.triggerID,
				agentMention("Supplement", f.agentID)+" original objective")
			dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, f.taskID)
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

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
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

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
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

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
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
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
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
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

// A normal comment can steer a run from a different thread. Only a
// definitive miss should restore its ordinary trigger, never an absent ACK.
func TestMemberSteerCompletionHandoff(t *testing.T) {
	for _, tc := range []struct {
		name, reason          string
		direct, retry, replay bool
	}{
		{name: "missed", reason: "turn_missed", replay: true},
		{name: "explicit run only", reason: "turn_missed", direct: true},
		{name: "manual retry", reason: "turn_missed", retry: true},
		{name: "lost ack"},
		{name: "cancelled injection", reason: "turn_ended"},
		{name: "timeout", reason: "timeout"},
		{name: "rejected", reason: "provider_rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSupplementFixture(t, "pi", "running", true)
			dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, f.taskID)
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
			var c CommentResponse
			content := agentMention("Pi", f.agentID) + " follow up"
			if tc.direct {
				supplementRequest(t, f, "0199a4e8-22ce-7b01-bba5-888888888888", content).Want(http.StatusCreated).JSON(&c)
			} else {
				postSteeredComment(t, f.issueID, "", content, f.taskID).Want(http.StatusCreated).JSON(&c)
			}
			if tc.retry {
				// RetryTaskSupplement reopens a failed row without resetting the attempt count.
				dbfx.Exec(t, "UPDATE task_supplement SET attempt_count = 1 WHERE task_id = $1", f.taskID)
			}
			testutil.Call(t, testHandler.ClaimTaskSupplement, withURLParam(
				newOwnerDaemonRequest(http.MethodPost, "/claim", nil), "taskId", f.taskID)).Want(http.StatusOK)
			ack := func(delivered bool) {
				t.Helper()
				testutil.Call(t, testHandler.AckTaskSupplement, withURLParams(
					newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": delivered, "error": tc.reason}),
					"taskId", f.taskID, "commentId", c.ID)).Want(http.StatusOK)
			}
			if tc.reason != "" {
				ack(false)
			}
			completeTaskViaDaemon(t, f.taskID)
			completeTaskViaDaemon(t, f.taskID) // duplicate terminal callback
			if tc.reason == "" {
				ack(true) // the provider had accepted the message
				if n := dbfx.Count(t, "SELECT count(*) FROM task_supplement WHERE task_id = $1 AND status = 'delivered'", f.taskID); n != 1 {
					t.Fatal("late delivery was not recorded")
				}
			}
			want := 0
			if tc.replay {
				want = 1
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1 AND trigger_comment_id = $2`, f.agentID, c.ID); n != want {
				t.Fatalf("follow-ups = %d, want %d", n, want)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE task_id = $1 AND comment_id = $2`, f.taskID, c.ID); n != 1-want {
				t.Fatalf("remaining receipts = %d, want %d", n, 1-want)
			}
		})
	}
}

func TestCreateCommentSteerNeverRetargetsAnotherTurn(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	dbfx.Exec(t, `UPDATE comment SET content = $2 WHERE id = $1`, f.triggerID, agentMention("A", f.agentID)+" original thread")
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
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
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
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
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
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
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)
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
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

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
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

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
