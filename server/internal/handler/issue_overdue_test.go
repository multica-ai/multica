package handler

import (
	"net/http"
	"slices"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestListIssuesOverdueValidation(t *testing.T) {
	for _, value := range []string{
		"", "2025-02-29", "0000-01-01", "2024-2-29", "2024-02-29T00:00:00Z", "2024-02-29+",
		"2024-02-29&overdue_before=2024-03-01", "2024-02-29&open_only=true",
	} {
		t.Run(value, func(t *testing.T) {
			req := newRequest(http.MethodGet, "/api/issues?overdue_before="+value, nil)
			testutil.Call(t, testHandler.ListIssues, req).Want(http.StatusBadRequest)
		})
	}
}

func TestListIssuesOverdue(t *testing.T) {
	f := newPrivateProjectFixture(t)
	for _, category := range []string{"unstarted", "started", "done", "closed"} {
		createTestCustomStatus(t, "late_"+category, category)
	}
	squad := dbfx.Squad(t, "Support", handlerTestAgentID(t))
	add := func(title, status string, due any) string {
		t.Helper()
		return dbfx.Issue(t, title, testutil.Cols{
			"project_id": f.projectID, "status": status, "due_date": due,
			"assignee_type": "squad", "assignee_id": squad, "updated_at": "2024-02-28T12:00:00Z",
		})
	}
	for _, status := range []string{"done", "cancelled", "late_done", "late_closed"} {
		add("A "+status, status, "2024-02-01")
	}
	today := add("B today", "todo", "2024-02-29")
	add("C future", "todo", "2024-03-01")
	add("D undated", "todo", nil)
	waiting := add("E waiting", "todo", "2024-02-28")
	queued := add("F queued", "late_unstarted", "2024-02-28")
	active := add("G active", "late_started", "2024-02-28")
	dbfx.Issue(t, "Other assignee", testutil.Cols{"project_id": f.projectID, "due_date": "2024-02-28"})
	dbfx.Issue(t, "Other project", testutil.Cols{"assignee_type": "squad", "assignee_id": squad, "due_date": "2024-02-28"})
	dbfx.Issue(t, "Other actor type", testutil.Cols{"project_id": f.projectID, "assignee_type": "agent", "assignee_id": squad, "due_date": "2024-02-28"})
	dbfx.InsertNoID(t, "issue_blocker", testutil.Cols{
		"workspace_id": testWorkspaceID, "issue_id": waiting, "blocker_issue_id": today,
		"created_by_type": "member", "created_by_id": testUserID,
	}, "issue_id = $1", waiting)

	check := func(user, day, filters string, total int, ids ...string) {
		t.Helper()
		path := "/api/issues?sort=title&assignee_types=squad&project_id=" + f.projectID + "&assignee_id=" + squad + filters
		if day != "" {
			path += "&overdue_before=" + day
		}
		req := asUser(newRequest(http.MethodGet, path, nil), user)
		var page struct {
			Issues []IssueResponse
			Total  int
		}
		resp := testutil.Call(t, testHandler.ListIssues, req).Want(http.StatusOK).JSON(&page)
		var got []string
		for _, issue := range page.Issues {
			got = append(got, issue.ID)
		}
		if page.Total != total || !slices.Equal(got, ids) {
			t.Errorf("%s: total %d, IDs %v, want %d and %v", path, page.Total, got, total, ids)
		}
		if ack := resp.Header().Get("X-Multica-Overdue-Before"); ack != day {
			t.Errorf("confirmed date %q, want %q", ack, day)
		}
	}
	const day = "2024-02-29"
	check(f.insider, day, "", 3, waiting, queued, active)
	check(f.insider, day, "&limit=1&offset=1", 3, queued)
	check(f.insider, day, "&offset=3", 3)
	check(f.insider, day, "&blocked=true", 1, waiting)
	check(f.insider, day, "&status=late_started,late_done", 1, active)
	check(f.insider, day, "&status_category=done,closed", 0)
	check(f.insider, day, "&status_categories=started,done", 1, active)
	check(f.insider, day, "&date_field=updated_at&date_start=2024-02-28T12:00:00Z&date_end=2024-02-29T00:00:00Z", 3, waiting, queued, active)
	check(f.insider, day, "&date_field=updated_at&date_start=2024-02-01T00:00:00Z&date_end=2024-02-28T12:00:00Z", 0)
	check(f.insider, "2024-03-01", "", 4, today, waiting, queued, active)
	check(f.insider, "", "&offset=10", 10)
	check(f.outsider, day, "", 0)
}
