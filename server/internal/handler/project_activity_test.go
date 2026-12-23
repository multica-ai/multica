package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestListProjectActivityEndpoint(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	w := httptest.NewRecorder()
	testHandler.CreateProject(w, newRequest("POST", "/api/projects?workspace_id="+testWorkspaceID, map[string]any{"title": "Activity endpoint"}))
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateProject: %d %s", w.Code, w.Body.String())
	}
	var project ProjectResponse
	if err := json.NewDecoder(w.Body).Decode(&project); err != nil {
		t.Fatalf("decode project: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM issue WHERE project_id = $1`, project.ID)
		testPool.Exec(ctx, `DELETE FROM project WHERE id = $1`, project.ID)
	})

	var issueID string
	var number int
	if err := testPool.QueryRow(ctx, `
		WITH n AS (
			UPDATE workspace
			SET issue_counter = GREATEST(issue_counter, (SELECT COALESCE(MAX(number), 0) FROM issue WHERE workspace_id = $1)) + 1
			WHERE id = $1 RETURNING issue_counter
		)
		INSERT INTO issue (workspace_id, creator_type, creator_id, title, status, priority, project_id, number, position)
		SELECT $1, 'member', $2, 'activity issue', 'in_progress', 'none', $3, issue_counter, 0 FROM n
		RETURNING id, number
	`, testWorkspaceID, testUserID, project.ID).Scan(&issueID, &number); err != nil {
		t.Fatalf("insert issue: %v", err)
	}

	// Oldest first; the description autosave must not reach the feed.
	for i, action := range []string{"created", "description_updated", "status_changed", "priority_changed"} {
		if _, err := testPool.Exec(ctx, `
			INSERT INTO activity_log (workspace_id, issue_id, actor_type, actor_id, action, details, created_at)
			VALUES ($1, $2, 'member', $3, $4, '{"from":"todo","to":"in_progress"}'::jsonb, now() - make_interval(mins => $5))
		`, testWorkspaceID, issueID, testUserID, action, 10-i); err != nil {
			t.Fatalf("insert %s activity: %v", action, err)
		}
	}

	read := func(t *testing.T, query string) (int, ProjectActivityResponse) {
		t.Helper()
		w := httptest.NewRecorder()
		req := withURLParam(newRequest("GET", "/api/projects/"+project.ID+"/activity"+query, nil), "id", project.ID)
		testHandler.ListProjectActivity(w, req)
		var resp ProjectActivityResponse
		if w.Code == http.StatusOK {
			if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
				t.Fatalf("decode activity: %v", err)
			}
		}
		return w.Code, resp
	}

	code, first := read(t, "?limit=2")
	if code != http.StatusOK {
		t.Fatalf("first page: %d", code)
	}
	if len(first.Entries) != 2 || first.Entries[0].Action != "priority_changed" || first.Entries[1].Action != "status_changed" {
		t.Fatalf("first page = %+v, want priority then status, newest first", first.Entries)
	}
	if e := first.Entries[0]; e.IssueID != issueID || e.IssueTitle != "activity issue" || e.IssueStatus != "in_progress" ||
		!strings.HasSuffix(e.IssueIdentifier, "-"+strconv.Itoa(number)) || e.ActorType != "member" || e.ActorID != testUserID {
		t.Errorf("entry = %+v, want the issue and its actor", e)
	}
	if first.NextCursor == nil {
		t.Fatal("next_cursor = nil, want a cursor for the remaining entry")
	}

	code, second := read(t, "?limit=2&before="+url.QueryEscape(*first.NextCursor))
	if code != http.StatusOK {
		t.Fatalf("second page: %d", code)
	}
	if len(second.Entries) != 1 || second.Entries[0].Action != "created" || second.NextCursor != nil {
		t.Fatalf("second page = %+v (cursor %v), want only created and no cursor", second.Entries, second.NextCursor)
	}

	if code, _ := read(t, "?before=garbage"); code != http.StatusBadRequest {
		t.Errorf("malformed cursor: %d, want 400", code)
	}
	if code, _ := read(t, "?limit=0"); code != http.StatusBadRequest {
		t.Errorf("zero limit: %d, want 400", code)
	}

	w = httptest.NewRecorder()
	missing := "00000000-0000-0000-0000-000000000000"
	testHandler.ListProjectActivity(w, withURLParam(newRequest("GET", "/api/projects/"+missing+"/activity", nil), "id", missing))
	if w.Code != http.StatusNotFound {
		t.Errorf("missing project: %d, want 404", w.Code)
	}
}

// MUL-11444: the feed picks each issue's newest rows first and merges them.
// Paging must still walk every project row exactly once, newest first, when
// rows on different issues and on one issue share a timestamp.
func TestListProjectActivityPagesAcrossIssues(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	w := httptest.NewRecorder()
	testHandler.CreateProject(w, newRequest("POST", "/api/projects?workspace_id="+testWorkspaceID, map[string]any{"title": "Activity paging"}))
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateProject: %d %s", w.Code, w.Body.String())
	}
	var project ProjectResponse
	if err := json.NewDecoder(w.Body).Decode(&project); err != nil {
		t.Fatalf("decode project: %v", err)
	}
	var issueIDs []string
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM activity_log WHERE issue_id = ANY($1::uuid[])`, issueIDs)
		testPool.Exec(ctx, `DELETE FROM issue WHERE id = ANY($1::uuid[])`, issueIDs)
		testPool.Exec(ctx, `DELETE FROM project WHERE id = $1`, project.ID)
	})

	newIssue := func(projectID any) string {
		t.Helper()
		var id string
		if err := testPool.QueryRow(ctx, `
			WITH n AS (
				UPDATE workspace
				SET issue_counter = GREATEST(issue_counter, (SELECT COALESCE(MAX(number), 0) FROM issue WHERE workspace_id = $1)) + 1
				WHERE id = $1 RETURNING issue_counter
			)
			INSERT INTO issue (workspace_id, creator_type, creator_id, title, status, priority, project_id, number, position)
			SELECT $1, 'member', $2, 'paging issue', 'todo', 'none', $3, issue_counter, 0 FROM n
			RETURNING id
		`, testWorkspaceID, testUserID, projectID).Scan(&id); err != nil {
			t.Fatalf("insert issue: %v", err)
		}
		issueIDs = append(issueIDs, id)
		return id
	}
	a, b, c := newIssue(project.ID), newIssue(project.ID), newIssue(project.ID)
	elsewhere := newIssue(nil)

	var want []string
	add := func(issueID, action string, minutes int, inFeed bool) {
		t.Helper()
		var id string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO activity_log (workspace_id, issue_id, actor_type, actor_id, action, details, created_at)
			VALUES ($1, $2, 'member', $3, $4, '{}'::jsonb, date_trunc('minute', now()) - interval '1 hour' + make_interval(mins => $5))
			RETURNING id
		`, testWorkspaceID, issueID, testUserID, action, minutes).Scan(&id); err != nil {
			t.Fatalf("insert %s activity: %v", action, err)
		}
		if inFeed {
			want = append(want, id)
		}
	}
	add(a, "created", -10, true)
	add(b, "created", -10, true)
	add(c, "created", -5, true)
	add(a, "status_changed", 0, true)
	add(a, "priority_changed", 0, true)
	add(b, "assignee_changed", 0, true)
	add(a, "title_changed", 1, true)
	add(b, "due_date_changed", 1, true)
	add(a, "description_updated", 2, false)
	add(a, "task_completed", 3, false)
	add(elsewhere, "status_changed", 0, false)
	add(elsewhere, "created", 4, false)

	// Postgres orders the expected rows, so uuid ties break the way the
	// query breaks them.
	if err := testPool.QueryRow(ctx, `
		SELECT array_agg(id::text ORDER BY created_at DESC, id DESC) FROM activity_log WHERE id = ANY($1::uuid[])
	`, want).Scan(&want); err != nil {
		t.Fatalf("order expected rows: %v", err)
	}

	for _, limit := range []int{1, 2, 3, 100} {
		var got []string
		query := "?limit=" + strconv.Itoa(limit)
		for pages := 0; ; pages++ {
			if pages > len(want) {
				t.Fatalf("limit %d: paging did not end", limit)
			}
			w := httptest.NewRecorder()
			req := withURLParam(newRequest("GET", "/api/projects/"+project.ID+"/activity"+query, nil), "id", project.ID)
			testHandler.ListProjectActivity(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("limit %d: %d %s", limit, w.Code, w.Body.String())
			}
			var resp ProjectActivityResponse
			if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
				t.Fatalf("decode activity: %v", err)
			}
			if len(resp.Entries) > limit {
				t.Fatalf("limit %d: page has %d entries", limit, len(resp.Entries))
			}
			for _, e := range resp.Entries {
				got = append(got, e.ID)
			}
			if resp.NextCursor == nil {
				break
			}
			query = "?limit=" + strconv.Itoa(limit) + "&before=" + url.QueryEscape(*resp.NextCursor)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("limit %d: feed = %v, want %v", limit, got, want)
		}
	}
}
