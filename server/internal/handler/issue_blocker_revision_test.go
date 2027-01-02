package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestConditionalBlockerRevisionOnce(t *testing.T) {
	for _, surface := range []string{"update", "batch"} {
		t.Run(surface, func(t *testing.T) {
			for _, tc := range []struct {
				name                     string
				seed, add, remove, title bool
				expected, revision       int64
				attached                 bool
				status                   int
			}{
				{"field and new blocker", false, true, false, true, 7, 8, true, 200},
				{"new blocker only", false, true, false, false, 7, 8, true, 200},
				{"existing blocker is unchanged", true, true, false, false, 7, 7, true, 200},
				{"absent removal is unchanged", false, false, true, false, 7, 7, false, 200},
				{"remove existing blocker", true, false, true, false, 7, 8, false, 200},
				{"field and unchanged blocker", true, true, false, true, 7, 8, true, 200},
				{"remove and readd existing blocker", true, true, true, false, 7, 7, true, 200},
				{"stale combined write", false, true, false, true, 6, 7, false, 409},
				{"legacy combined revision", false, true, false, true, 0, 9, true, 200},
				{"legacy repeated blocker revision", true, true, false, false, 0, 8, true, 200},
			} {
				t.Run(tc.name, func(t *testing.T) {
					id := dbfx.Issue(t, "conditional blocker original", testutil.Cols{"revision": 7, "status": "todo"})
					blocker := dbfx.Issue(t, "conditional blocker prerequisite", testutil.Cols{"status": "todo"})
					dbfx.Cleanup(t, "DELETE FROM issue_blocker WHERE issue_id=$1", id)
					dbfx.Cleanup(t, "DELETE FROM activity_log WHERE issue_id=$1", id)
					if tc.seed {
						dbfx.Exec(t, `INSERT INTO issue_blocker(workspace_id,issue_id,blocker_issue_id,created_by_type,created_by_id) VALUES($1,$2,$3,'member',$4)`, testWorkspaceID, id, blocker, testUserID)
					}
					updates := map[string]any{}
					if tc.add {
						updates["blocked_by"] = []string{blocker}
					}
					if tc.remove {
						updates["remove_blocked_by"] = []string{blocker}
					}
					if tc.title {
						updates["title"] = "conditional blocker changed"
					}
					var req *http.Request
					if surface == "batch" {
						req = newRequest(http.MethodPost, "/api/issues/conditional-batch-update", map[string]any{"issue_ids": []string{id}, "updates": updates})
					} else {
						if tc.expected > 0 {
							updates["expected_revision"] = tc.expected
						}
						req = newRequest(http.MethodPut, "/api/issues/"+id, updates)
					}
					if tc.expected > 0 {
						req.URL.RawQuery = fmt.Sprintf("expected_revision=%d", tc.expected)
					}
					req = req.WithContext(t.Context())
					if surface == "update" {
						req = testutil.WithURLParams(req, "id", id)
					}
					response := httptest.NewRecorder()
					if surface == "batch" {
						testHandler.BatchUpdateIssues(response, req)
					} else {
						testHandler.UpdateIssue(response, req)
					}
					if response.Code != tc.status {
						t.Fatalf("status=%d want=%d body=%s", response.Code, tc.status, response.Body)
					}
					var revision int64
					var title string
					var attached bool
					if err := testPool.QueryRow(t.Context(), `SELECT revision,title,EXISTS(SELECT 1 FROM issue_blocker WHERE issue_id=$1 AND blocker_issue_id=$2) FROM issue WHERE id=$1`, id, blocker).Scan(&revision, &title, &attached); err != nil {
						t.Fatal(err)
					}
					wantTitle := "conditional blocker original"
					if tc.title && tc.status == 200 {
						wantTitle = "conditional blocker changed"
					}
					if revision != tc.revision || attached != tc.attached || title != wantTitle {
						t.Fatalf("stored revision=%d title=%q attached=%t, want %d %q %t", revision, title, attached, tc.revision, wantTitle, tc.attached)
					}
					var result struct {
						Revision       int64  `json:"revision"`
						Code           string `json:"code"`
						ActualRevision int64  `json:"actual_revision"`
						Results        []struct {
							Revision int64 `json:"issue_revision"`
						} `json:"results"`
					}
					if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
						t.Fatal(err)
					}
					if tc.status == 409 {
						if result.Code != "revision_conflict" || result.ActualRevision != 7 {
							t.Fatalf("conflict=%s", response.Body)
						}
						if n := dbfx.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1", id); n != 0 {
							t.Fatalf("stale write emitted %d activities", n)
						}
					} else if tc.expected > 0 {
						got := result.Revision
						if surface == "batch" {
							if len(result.Results) != 1 {
								t.Fatalf("batch result=%s", response.Body)
							}
							got = result.Results[0].Revision
						}
						if got != tc.revision {
							t.Fatalf("response revision=%d, want=%d", got, tc.revision)
						}
					}
				})
			}
		})
	}
}
