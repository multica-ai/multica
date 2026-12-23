package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestConditionalBatchRevisionProtectsCombinedFields(t *testing.T) {
	labelID := dbfx.Insert(t, "issue_label", testutil.Cols{"workspace_id": testWorkspaceID, "name": "conditional batch label", "color": "#aabbcc", "resource_type": "issue"})
	for _, tc := range []struct {
		name     string
		expected int
		seed     bool
		status   int
	}{
		{"matching replacement", 7, false, 200}, {"stale replacement", 6, false, 409},
		{"matching no-op", 7, true, 200}, {"stale no-op", 6, true, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := dbfx.Issue(t, "conditional batch", testutil.Cols{"revision": 7})
			t.Cleanup(func() { dbfx.Exec(t, `DELETE FROM issue_to_label WHERE issue_id=$1`, id) })
			if tc.seed {
				dbfx.Exec(t, `INSERT INTO issue_to_label(issue_id,label_id) VALUES($1,$2)`, id, labelID)
			}
			body := map[string]any{"issue_ids": []string{id}, "labels": map[string]any{"clear": true, "add": []string{labelID}}}
			req := newRequest(http.MethodPost, "/api/issues/conditional-batch-update", body)
			req.URL.RawQuery = fmt.Sprintf("expected_revision=%d", tc.expected)
			response := httptest.NewRecorder()
			testHandler.BatchUpdateIssues(response, req)
			if response.Code != tc.status {
				t.Fatalf("status=%d want=%d body=%s", response.Code, tc.status, response.Body)
			}
			var revision int64
			var attached bool
			dbfx.QueryRow(t, `SELECT revision,EXISTS(SELECT 1 FROM issue_to_label WHERE issue_id=$1 AND label_id=$2) FROM issue WHERE id=$1`, id, labelID).Scan(&revision, &attached)
			if tc.status == 409 {
				if revision != 7 || attached != tc.seed {
					t.Fatalf("stale write changed revision=%d attached=%t", revision, attached)
				}
				return
			}
			var result struct {
				Results []struct {
					IssueRevision int64 `json:"issue_revision"`
				} `json:"results"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Results) != 1 || result.Results[0].IssueRevision != revision || !attached {
				t.Fatalf("missing mutation revision: %s", response.Body)
			}
			if tc.seed && revision != 7 {
				t.Fatalf("no-op consumed revision %d", revision)
			}
		})
	}
}

func TestConditionalBatchRejectsManyIssues(t *testing.T) {
	a := dbfx.Issue(t, "conditional batch A")
	b := dbfx.Issue(t, "conditional batch B")
	req := newRequest(http.MethodPost, "/api/issues/conditional-batch-update", map[string]any{"issue_ids": []string{a, b}, "updates": map[string]any{"priority": "high"}})
	req.URL.RawQuery = "expected_revision=1"
	response := httptest.NewRecorder()
	testHandler.BatchUpdateIssues(response, req)
	if response.Code != 400 {
		t.Fatalf("scalar revision must reject many issues: status=%d body=%s", response.Code, response.Body)
	}
}

func TestConditionalBatchProjectDeletedWhileUpdateWaits(t *testing.T) {
	requireDB(t)
	ctx := t.Context()
	id := dbfx.Issue(t, "conditional project move", testutil.Cols{"revision": 7})
	projectID := dbfx.Project(t, "deleted during conditional move")

	// The target has no references. The initial lookup still sees it, but
	// UpdateIssue's FOR KEY SHARE must wait for the delete to commit.
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "DELETE FROM project WHERE id=$1 AND workspace_id=$2", projectID, testWorkspaceID); err != nil {
		t.Fatal(err)
	}
	req := newRequest(http.MethodPost, "/api/issues/conditional-batch-update", map[string]any{
		"issue_ids": []string{id},
		"updates":   map[string]any{"project_id": projectID, "priority": "high"},
	})
	req.URL.RawQuery = "expected_revision=7"
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		testHandler.BatchUpdateIssues(w, req)
	}()
	for !waitForWaiterBlockedBy(t, int(tx.Conn().PgConn().PID()), 50*time.Millisecond) {
		select {
		case <-done:
			t.Fatalf("batch finished before project deletion committed: %d %s", w.Code, w.Body.String())
		default:
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "project not found in this workspace") {
		t.Errorf("batch returned %d %s, want 400 project not found", w.Code, w.Body.String())
	}
	issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	if issue.ProjectID.Valid || issue.Priority != "none" || issue.Revision != 7 {
		t.Errorf("rejected move changed issue: project=%v priority=%s revision=%d", issue.ProjectID, issue.Priority, issue.Revision)
	}
}

func TestConditionalBatchSerializesWithPrimaryWriter(t *testing.T) {
	labelID := dbfx.Insert(t, "issue_label", testutil.Cols{"workspace_id": testWorkspaceID, "name": "batch race label", "color": "#aabbcc", "resource_type": "issue"})
	id := dbfx.Issue(t, "batch versus primary", testutil.Cols{"revision": 7})
	t.Cleanup(func() { dbfx.Exec(t, `DELETE FROM issue_to_label WHERE issue_id=$1`, id) })
	start := make(chan struct{})
	results := make(chan int, 2)
	go func() {
		<-start
		req := newRequest(http.MethodPost, "/api/issues/conditional-batch-update", map[string]any{"issue_ids": []string{id}, "labels": map[string]any{"clear": true, "add": []string{labelID}}})
		req.URL.RawQuery = "expected_revision=7"
		response := httptest.NewRecorder()
		testHandler.BatchUpdateIssues(response, req)
		results <- response.Code
	}()
	go func() {
		<-start
		req := testutil.WithURLParams(newRequest(http.MethodPut, "/api/issues/"+id, map[string]any{"title": "other writer", "expected_revision": 7}), "id", id)
		response := httptest.NewRecorder()
		testHandler.UpdateIssue(response, req)
		results <- response.Code
	}()
	close(start)
	a, b := <-results, <-results
	if !((a == 200 && b == 409) || (a == 409 && b == 200)) {
		t.Fatalf("writers=%d,%d; want one success one conflict", a, b)
	}
	var revision int64
	dbfx.QueryRow(t, `SELECT revision FROM issue WHERE id=$1`, id).Scan(&revision)
	if revision != 8 {
		t.Fatalf("revision=%d; want exactly one writer", revision)
	}
}

func TestConditionalBatchCombinedMutationAdvancesRevisionOnce(t *testing.T) {
	property := createTestProperty(t, map[string]any{"name": "conditional combined property", "type": "text"})
	first := dbfx.Insert(t, "issue_label", testutil.Cols{"workspace_id": testWorkspaceID, "name": "old combined label", "color": "#aabbcc", "resource_type": "issue"})
	second := dbfx.Insert(t, "issue_label", testutil.Cols{"workspace_id": testWorkspaceID, "name": "new combined label", "color": "#aabbcc", "resource_type": "issue"})
	for _, fields := range []bool{false, true} {
		t.Run(fmt.Sprint(fields), func(t *testing.T) {
			id := dbfx.Issue(t, "combined revision once", testutil.Cols{"revision": 7})
			dbfx.Exec(t, `INSERT INTO issue_to_label(issue_id,label_id) VALUES($1,$2)`, id, first)
			t.Cleanup(func() { dbfx.Exec(t, `DELETE FROM issue_to_label WHERE issue_id=$1`, id) })
			body := map[string]any{"issue_ids": []string{id}, "labels": map[string]any{"clear": true, "add": []string{second}}, "properties": map[string]any{"set": map[string]string{property.ID: "after"}}}
			if fields {
				body["updates"] = map[string]any{"priority": "high"}
			}
			req := newRequest(http.MethodPost, "/api/issues/conditional-batch-update", body)
			req.URL.RawQuery = "expected_revision=7"
			response := httptest.NewRecorder()
			testHandler.BatchUpdateIssues(response, req)
			if response.Code != 200 {
				t.Fatalf("status=%d body=%s", response.Code, response.Body)
			}
			var revision int64
			dbfx.QueryRow(t, `SELECT revision FROM issue WHERE id=$1`, id).Scan(&revision)
			if revision != 8 {
				t.Fatalf("one conditional mutation advanced to %d, want 8; body=%s", revision, response.Body)
			}
		})
	}
}

func TestConditionalBatchPreservesMutationActivity(t *testing.T) {
	property := createTestProperty(t, map[string]any{"name": "conditional audit property", "type": "text"})
	label := dbfx.Insert(t, "issue_label", testutil.Cols{"workspace_id": testWorkspaceID, "name": "conditional audit label", "color": "#aabbcc", "resource_type": "issue"})
	id := dbfx.Issue(t, "conditional audit", testutil.Cols{"revision": 7})
	dbfx.Cleanup(t, "DELETE FROM activity_log WHERE issue_id=$1", id)
	dbfx.Cleanup(t, "DELETE FROM issue_to_label WHERE issue_id=$1", id)
	write := func(expected int64, remove bool, value string, status int) {
		t.Helper()
		body := map[string]any{"issue_ids": []string{id}}
		if remove {
			body["labels"] = map[string]any{"remove": []string{label}}
			body["properties"] = map[string]any{"unset": []string{property.ID}}
		} else {
			body["labels"] = map[string]any{"add": []string{label}}
			body["properties"] = map[string]any{"set": map[string]string{property.ID: value}}
		}
		req := newRequest(http.MethodPost, "/api/issues/conditional-batch-update", body)
		req.URL.RawQuery = fmt.Sprintf("expected_revision=%d", expected)
		testutil.Call(t, testHandler.BatchUpdateIssues, req).Want(status)
	}
	check := func(revision int64, propertyEvents, added, removed int) {
		t.Helper()
		var got int64
		dbfx.QueryRow(t, "SELECT revision FROM issue WHERE id=$1", id).Scan(&got)
		if got != revision {
			t.Errorf("revision=%d, want %d", got, revision)
		}
		for action, want := range map[string]int{"property_changed": propertyEvents, "label_added": added, "label_removed": removed} {
			if got := dbfx.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action=$2 AND actor_type='member' AND actor_id=$3", id, action, testUserID); got != want {
				t.Errorf("%s activities=%d, want %d", action, got, want)
			}
		}
	}
	write(7, false, "first", http.StatusOK)
	check(8, 1, 1, 0)
	write(8, false, "first", http.StatusOK)
	check(8, 1, 1, 0)
	write(7, true, "", http.StatusConflict)
	check(8, 1, 1, 0)
	write(8, true, "", http.StatusOK)
	check(9, 2, 1, 1)
}

func TestConditionalBatchReportsRevisionAndRunOutcome(t *testing.T) {
	agentID := seededReadyAgentID(t)
	issue := createIssueForTest(t, map[string]any{"title": "conditional assignment", "status": "todo"})
	req := newRequest(http.MethodPost, "/api/issues/conditional-batch-update", map[string]any{
		"issue_ids": []string{issue.ID},
		"updates":   map[string]any{"assignee_type": "agent", "assignee_id": agentID},
	})
	req.URL.RawQuery = fmt.Sprintf("expected_revision=%d", issue.Revision)
	var resp batchUpdateTestResponse
	testutil.Call(t, testHandler.BatchUpdateIssues, req).Want(http.StatusOK).JSON(&resp)
	result := resultFor(t, resp, issue.ID)
	if result.IssueRevision <= issue.Revision {
		t.Fatalf("revision = %d, want greater than %d", result.IssueRevision, issue.Revision)
	}
	wantRunOutcome(t, result.RunOutcome, "agent", agentID, DispatchQueued, ReasonQueued)
}
