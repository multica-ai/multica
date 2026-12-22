package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/replyaction"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestCommentReplyActionsCreateAndTimeline(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

	// Create another issue in the same workspace to reference as duplicate target.
	dupTargetID := createTestIssue(t, "Original issue", "todo", "none")

	comment := postAgentComment(t, f.issueID, f.agentID, f.taskID, map[string]any{
		"content":   "Merged PR #412; ready to close or mark duplicate.",
		"parent_id": f.triggerID,
		"reply_actions": []map[string]any{
			{"type": replyaction.TypeSetStatus, "status": "done"},
			{"type": replyaction.TypeMarkDuplicate, "duplicate_of_issue_id": dupTargetID},
			{"type": replyaction.TypeResolveThread},
		},
	})
	if len(comment.ReplyActions) == 0 {
		t.Fatalf("expected reply_actions in CreateComment response")
	}

	var stored []replyaction.Action
	if err := json.Unmarshal(comment.ReplyActions, &stored); err != nil {
		t.Fatalf("decode reply_actions: %v", err)
	}
	if len(stored) != 3 {
		t.Fatalf("got %d actions, want 3", len(stored))
	}
	if stored[0].Type != replyaction.TypeSetStatus || stored[0].Status != "done" {
		t.Fatalf("action[0] = %+v", stored[0])
	}
	if stored[1].Type != replyaction.TypeMarkDuplicate || stored[1].DuplicateOfIssueID != dupTargetID || !strings.Contains(stored[1].DuplicateOfIdentifier, "-") {
		t.Fatalf("expected hydrated duplicate_of_identifier, got %+v", stored[1])
	}
	if stored[2].Type != replyaction.TypeResolveThread {
		t.Fatalf("action[2] = %+v", stored[2])
	}

	// Timeline endpoint must include the same reply_actions payload.
	req := newRequest(http.MethodGet, "/api/issues/"+f.issueID+"/timeline", nil)
	var entries []TimelineEntry
	testutil.Call(t, testHandler.ListTimeline, withURLParam(req, "id", f.issueID)).Want(http.StatusOK).JSON(&entries)

	found := false
	for _, entry := range entries {
		if entry.ID == comment.ID {
			found = true
			if len(entry.ReplyActions) == 0 {
				t.Fatalf("timeline entry missing reply_actions")
			}
		}
	}
	if !found {
		t.Fatalf("comment %s not found in timeline", comment.ID)
	}
}

func TestCommentReplyActionsForbiddenForMembers(t *testing.T) {
	issueID := createTestIssue(t, "Member forgery test", "in_progress", "none")
	req := newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content": "Trying to forge an action bar",
		"reply_actions": []map[string]any{
			{"type": replyaction.TypeSetStatus, "status": "done"},
		},
	})
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", issueID)).Want(http.StatusForbidden)
}

func TestCommentReplyActionsRejectInvalidTargets(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

	postRaw := func(actions []map[string]any) *testutil.Response {
		req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
			"content":       "Body",
			"parent_id":     f.triggerID,
			"reply_actions": actions,
		})
		req.Header.Set("X-Agent-ID", f.agentID)
		req.Header.Set("X-Task-ID", f.taskID)
		return testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID))
	}

	// Self-duplicate rejected.
	postRaw([]map[string]any{
		{"type": replyaction.TypeMarkDuplicate, "duplicate_of_issue_id": f.issueID},
	}).Want(http.StatusBadRequest)

	// Unknown status rejected.
	postRaw([]map[string]any{
		{"type": replyaction.TypeSetStatus, "status": "nonexistent_status_key"},
	}).Want(http.StatusBadRequest)

	// Valid assign & priority accepted.
	postRaw([]map[string]any{
		{"type": replyaction.TypeAssign, "assignee_type": "member", "assignee_id": testUserID},
		{"type": replyaction.TypeSetPriority, "priority": "high"},
	}).Want(http.StatusCreated)
}
