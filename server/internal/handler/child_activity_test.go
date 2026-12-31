package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func readChildActivity(t *testing.T, h *Handler, parent, user string) []childActivity {
	t.Helper()
	req := asUser(newRequest(http.MethodGet, "/api/issues/"+parent+"/child-activity", nil), user)
	w := httptest.NewRecorder()
	h.ListChildActivity(w, withURLParam(req, "id", parent))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "private payload") {
		t.Fatalf("child activity: %d %s", w.Code, w.Body.String())
	}
	var rows []childActivity
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || rows == nil {
		t.Fatalf("expected activity array: %v %s", err, w.Body.String())
	}
	return rows
}

func TestListChildActivityMilestones(t *testing.T) {
	parent := dbfx.Issue(t, "Release")
	root := dbfx.Comment(t, parent, "Parent comment")
	now := time.Now().UTC().Truncate(time.Second)
	child := dbfx.Issue(t, "Draft", testutil.Cols{"parent_issue_id": parent, "created_at": now.Add(-time.Hour)})
	dbfx.Comment(t, child, "private payload")
	agent := dbfx.Agent(t, "Draft agent", testRuntimeID)
	dbfx.Task(t, agent, testutil.Cols{
		"issue_id": child, "status": "completed", "runtime_id": testRuntimeID,
		"started_at": now.Add(-time.Minute), "completed_at": now,
		"result": `{"comment":"private payload","output":"private payload"}`,
	})
	dbfx.Task(t, agent, testutil.Cols{"issue_id": child, "runtime_id": testRuntimeID})
	for i, action := range []string{"created", "description_updated", "status_changed", "assignee_changed", "squad_handoff", "task_reassigned", "task_completed"} {
		details := map[string]string{"reason": "private payload"}
		switch action {
		case "status_changed":
			details["from"], details["to"] = "todo", "in_progress"
			details["handoff_to_type"], details["handoff_to_id"] = "agent", agent
			details["handoff_note"] = "private payload"
		case "squad_handoff":
			details["kind"], details["to_type"], details["to_id"] = "member", "agent", agent
		}
		dbfx.Insert(t, "activity_log", testutil.Cols{
			"workspace_id": testWorkspaceID, "issue_id": child, "actor_id": agent, "actor_type": "agent",
			"action": action, "created_at": now.Add(time.Duration(i-10) * time.Second),
			"details": details,
		})
	}
	rows := readChildActivity(t, testHandler, parent, testUserID)
	var actions []string
	seen := make(map[string]bool)
	for _, row := range rows {
		if row.IssueID != child || seen[row.ID] || row.ID == "" {
			t.Fatalf("unexpected or duplicate milestone: %+v", row)
		}
		seen[row.ID] = true
		actions = append(actions, row.Action)
	}
	want := []string{"task_completed", "task_reassigned", "squad_handoff", "assignee_changed", "status_changed", "task_started", "created"}
	if !slices.Equal(actions, want) || rows[0].ActorID != agent ||
		!strings.Contains(string(rows[2].Details), agent) ||
		!strings.Contains(string(rows[4].Details), "handoff_to_id") {
		t.Fatalf("wrong milestones: %+v", rows)
	}
	entries := decodeTimelineEntries(t, fetchTimelineRecorder(t, parent, ""))
	if len(entries) != 1 || entries[0].ID != root {
		t.Fatalf("child events changed the parent timeline: %+v", entries)
	}
}

func TestListChildActivityVisibility(t *testing.T) {
	f := newPrivateProjectFixture(t)
	dbfx.Exec(t, "UPDATE issue SET parent_issue_id = $1 WHERE id = $2", f.publicIssue, f.secretIssue)
	dbfx.Issue(t, "Grandchild", testutil.Cols{"parent_issue_id": f.secretIssue})
	archived := dbfx.Project(t, "Archived", testutil.Cols{"archived_at": time.Now()})
	dbfx.Issue(t, "Archived project", testutil.Cols{"project_id": archived, "parent_issue_id": f.publicIssue})
	if rows := readChildActivity(t, testHandler, f.publicIssue, f.outsider); len(rows) != 0 {
		t.Fatalf("outsider saw hidden activity: %+v", rows)
	}
	if rows := readChildActivity(t, testHandler, f.publicIssue, f.insider); len(rows) != 1 || rows[0].IssueID != f.secretIssue {
		t.Fatalf("expected only the direct child: %+v", rows)
	}
	dbfx.Exec(t, "UPDATE issue SET parent_issue_id = NULL WHERE id = $1", f.secretIssue)
	if rows := readChildActivity(t, testHandler, f.publicIssue, f.insider); len(rows) != 0 {
		t.Fatalf("former child still shown: %+v", rows)
	}
	child := dbfx.Issue(t, "Temporary", testutil.Cols{"parent_issue_id": f.publicIssue})
	if rows := readChildActivity(t, testHandler, f.publicIssue, f.insider); len(rows) != 1 || rows[0].IssueID != child {
		t.Fatalf("missing new child: %+v", rows)
	}
	dbfx.Exec(t, "DELETE FROM issue WHERE id = $1", child)
	if rows := readChildActivity(t, testHandler, f.publicIssue, f.insider); len(rows) != 0 {
		t.Fatalf("deleted child still shown: %+v", rows)
	}
}

func TestListChildActivityBounded(t *testing.T) {
	h, recorder := newRecordingSearchHandler(t)
	parent := dbfx.Issue(t, "Large release")
	// An old child with new activity must outrank newly created idle siblings.
	active := dbfx.Issue(t, "Active", testutil.Cols{
		"parent_issue_id": parent, "created_at": time.Now().Add(-time.Hour), "last_activity_at": time.Now().Add(time.Minute),
	})
	dbfx.Insert(t, "activity_log", testutil.Cols{
		"workspace_id": testWorkspaceID, "issue_id": active, "actor_type": "member", "actor_id": testUserID,
		"action": "status_changed", "created_at": time.Now().Add(time.Minute),
	})
	for i := 0; i < childActivityLimit+2; i++ {
		dbfx.Issue(t, "Part", testutil.Cols{"parent_issue_id": parent})
	}
	recorder.reset()
	rows := readChildActivity(t, h, parent, testUserID)
	if got := recorder.count("-- name: ListChildActivity :many"); got != 1 || len(rows) != childActivityLimit {
		t.Fatalf("got %d batch queries and %d rows", got, len(rows))
	}
	if rows[0].IssueID != active || rows[0].Action != "status_changed" {
		t.Fatalf("newest event lost at limit: %+v", rows[0])
	}
}
