package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// ListIssueHandoffTasks is the narrow projection ListTimeline needs instead of
// loading full task rows (including result/context/issue_snapshot JSONB) for
// every run on the issue. It must keep the three comment-link fields intact.
func TestListIssueHandoffTasksReturnsTimelineLinks(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	issueID := dbfx.Issue(t, "timeline handoff projection")
	agentID := dbfx.Agent(t, "timeline projection agent "+t.Name(), testRuntimeID)
	primary := dbfx.Comment(t, issueID, "trigger")
	coalesced := dbfx.Comment(t, issueID, "coalesced")
	delivered := dbfx.Comment(t, issueID, "delivered")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id":              issueID,
		"runtime_id":            testRuntimeID,
		"status":                "completed",
		"trigger_comment_id":    primary,
		"coalesced_comment_ids": testutil.Raw("ARRAY['" + coalesced + "']::uuid[]"),
		"delivered_comment_ids": testutil.Raw("ARRAY['" + delivered + "']::uuid[]"),
	})

	rows, err := testHandler.Queries.ListIssueHandoffTasks(context.Background(), parseUUID(issueID))
	if err != nil {
		t.Fatalf("ListIssueHandoffTasks: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if uuidToString(row.ID) != taskID {
		t.Errorf("id = %s, want %s", uuidToString(row.ID), taskID)
	}
	if uuidToString(row.AgentID) != agentID {
		t.Errorf("agent_id = %s, want %s", uuidToString(row.AgentID), agentID)
	}
	if row.Status != "completed" {
		t.Errorf("status = %q, want completed", row.Status)
	}
	if uuidToString(row.TriggerCommentID) != primary {
		t.Errorf("trigger_comment_id = %s, want %s", uuidToString(row.TriggerCommentID), primary)
	}
	if len(row.CoalescedCommentIds) != 1 || uuidToString(row.CoalescedCommentIds[0]) != coalesced {
		t.Errorf("coalesced_comment_ids = %v, want [%s]", row.CoalescedCommentIds, coalesced)
	}
	if len(row.DeliveredCommentIds) != 1 || uuidToString(row.DeliveredCommentIds[0]) != delivered {
		t.Errorf("delivered_comment_ids = %v, want [%s]", row.DeliveredCommentIds, delivered)
	}
}

// The timeline's handoff marker is derived from the narrow projection. A
// completed run triggered by an agent comment, whose successor replied after
// that comment, must still mark the original comment foldable.
func TestListTimelineHandoffFoldableUsesProjection(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	issueID := createIssueForTimeline(t, "timeline handoff projection foldable")
	runtimeID := testRuntimeID
	agentA := dbfx.Agent(t, "timeline handoff author "+t.Name(), runtimeID)
	agentB := dbfx.Agent(t, "timeline handoff successor "+t.Name(), runtimeID)

	base := time.Now().UTC().Add(-5 * time.Minute)
	human := dbfx.Comment(t, issueID, "Please handle this", testutil.Cols{
		"created_at": base, "updated_at": base,
	})
	taskA := dbfx.Task(t, agentA, testutil.Cols{
		"issue_id": issueID, "runtime_id": runtimeID, "status": "completed",
		"trigger_comment_id": human,
	})
	first := dbfx.Comment(t, issueID, "I am on it", testutil.Cols{
		"author_type": "agent", "author_id": agentA, "source_task_id": taskA,
		"created_at": base.Add(time.Minute), "updated_at": base.Add(time.Minute),
	})
	taskB := dbfx.Task(t, agentB, testutil.Cols{
		"issue_id": issueID, "runtime_id": runtimeID, "status": "completed",
		"delivered_comment_ids": testutil.Raw("ARRAY['" + first + "']::uuid[]"),
	})
	second := dbfx.Comment(t, issueID, "Done: follow-up from the successor", testutil.Cols{
		"author_type": "agent", "author_id": agentB, "source_task_id": taskB,
		"created_at": base.Add(2 * time.Minute), "updated_at": base.Add(2 * time.Minute),
	})

	entries, status := fetchTimeline(t, issueID)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	byID := make(map[string]TimelineEntry, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
	}
	foldable := func(id string) bool {
		entry, ok := byID[id]
		if !ok {
			t.Fatalf("comment %s missing from timeline", id)
		}
		if entry.HandoffFoldable == nil {
			t.Fatalf("comment %s has no handoff_foldable flag", id)
		}
		return *entry.HandoffFoldable
	}
	if !foldable(first) {
		t.Errorf("first agent comment %s = not foldable, want foldable", first)
	}
	if foldable(second) {
		t.Errorf("final agent comment %s = foldable, want unfolded", second)
	}
}
