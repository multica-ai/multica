package main

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestIssueTransitionDatesThroughRouter(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	var before []byte
	f.QueryRow(t, "SELECT settings FROM workspace WHERE id=$1", testWorkspaceID).Scan(&before)
	f.Cleanup(t, "UPDATE workspace SET settings=$1 WHERE id=$2", before, testWorkspaceID)
	f.Cleanup(t, "UPDATE member SET role='owner' WHERE user_id=$1 AND workspace_id=$2", testUserID, testWorkspaceID)
	save := func(zone any, want int) {
		t.Helper()
		resp := authRequest(t, http.MethodPatch, "/api/workspaces/"+testWorkspaceID, map[string]any{
			"issue_transition_date_timezone": zone,
		})
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("setting %v: got %d, want %d", zone, resp.StatusCode, want)
		}
	}
	otherWS := f.Workspace(t, "Separate workspace", "dates-other")
	cross := authRequest(t, "PATCH", "/api/workspaces/"+otherWS, map[string]any{"issue_transition_date_timezone": "UTC"})
	cross.Body.Close()
	if cross.StatusCode != http.StatusForbidden && cross.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-workspace update: %d", cross.StatusCode)
	}
	f.Exec(t, "UPDATE member SET role='member' WHERE user_id=$1 AND workspace_id=$2", testUserID, testWorkspaceID)
	save("Asia/Tokyo", http.StatusForbidden)
	f.Exec(t, "UPDATE member SET role='admin' WHERE user_id=$1 AND workspace_id=$2", testUserID, testWorkspaceID)
	for _, bad := range []any{true, "Local", "invalid/zone"} {
		save(bad, http.StatusBadRequest)
	}
	f.Exec(t, `UPDATE workspace SET settings=settings || '{"pr_merge_status":"none"}'::jsonb WHERE id=$1`, testWorkspaceID)
	save("America/Los_Angeles", http.StatusOK)
	for _, invalid := range []any{"bad", []any{}} {
		resp := authRequest(t, "PATCH", "/api/workspaces/"+testWorkspaceID, map[string]any{"settings": invalid})
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("malformed settings could replace the policy: %d", resp.StatusCode)
		}
	}
	var kept bool
	f.QueryRow(t, `SELECT settings->>'pr_merge_status'='none' FROM workspace WHERE id=$1`, testWorkspaceID).Scan(&kept)
	if !kept {
		t.Fatal("lost another workspace preference")
	}

	id := f.Issue(t, "Date activity")
	f.Cleanup(t, "DELETE FROM activity_log WHERE issue_id=$1", id)
	path := "/api/issues/" + id
	resp := authRequest(t, "PUT", path, map[string]any{"status": "in_progress", "due_date": "2030-11-23"})
	var updated map[string]any
	readJSON(t, resp, &updated)
	if updated["start_date"] == nil || updated["due_date"] != "2030-11-23" {
		t.Fatalf("dates: %v", updated)
	}
	var entries []struct {
		Action  string                      `json:"action"`
		Details struct{ Source, To string } `json:"details"`
	}
	readJSON(t, authRequest(t, "GET", path+"/timeline", nil), &entries)
	var automatic, manual int
	for _, entry := range entries {
		switch entry.Action {
		case "start_date_changed":
			automatic++
			if entry.Details.Source != "auto" || entry.Details.To != updated["start_date"] {
				t.Errorf("start date activity: %+v", entry)
			}
		case "due_date_changed":
			manual++
			if entry.Details.Source != "" || entry.Details.To != "2030-11-23" {
				t.Errorf("manual date activity: %+v", entry)
			}
		}
	}
	if automatic != 1 || manual != 1 {
		t.Fatalf("want one activity per date, got %+v", entries)
	}
	save("", http.StatusOK)
	// Saving an old copy of settings after disabling cannot re-enable the rule.
	stale := authRequest(t, "PATCH", "/api/workspaces/"+testWorkspaceID, map[string]any{"settings": map[string]any{"issue_transition_date_timezone": "Asia/Tokyo"}})
	stale.Body.Close()
	if stale.StatusCode != http.StatusOK {
		t.Fatalf("unrelated settings edit: %d", stale.StatusCode)
	}
	other := f.Issue(t, "Rule disabled")
	f.Cleanup(t, "DELETE FROM activity_log WHERE issue_id=$1", other)
	readJSON(t, authRequest(t, "PUT", "/api/issues/"+other, map[string]any{"status": "done"}), &updated)
	if updated["status"] != "done" || updated["due_date"] != nil {
		t.Fatal("disabled policy set a deadline")
	}
}
