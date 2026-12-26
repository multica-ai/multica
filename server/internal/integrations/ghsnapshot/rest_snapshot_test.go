package ghsnapshot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Only the REST endpoints covered by the App's existing permissions are served.
// Fork PRs deliberately have a head repository outside the installation.
func snapshotServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return snapshotServerWithPermissions(t, map[string]string{"pull_requests": "read", "checks": "read", "statuses": "read"}, handler)
}

func snapshotServerWithPermissions(t *testing.T, permissions map[string]string, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/app/installations/1/access_tokens" {
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "ghs_secret", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339),
				"permissions": permissions,
			})
			return
		}
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer ghs_secret" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler(w, r)
	}))
}

func writeTestPR(w http.ResponseWriter, sha string, mergeable any, state string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"head":      map[string]any{"sha": sha, "repo": map[string]any{"full_name": "external/fork"}},
		"mergeable": mergeable, "mergeable_state": state,
	})
}

func TestFetchPRSnapshotRESTPagination(t *testing.T) {
	prCalls, runPages, statusPages := 0, 0, 0
	srv := snapshotServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/pulls/5":
			prCalls++
			writeTestPR(w, "sha1", true, "clean")
		case "/repos/o/r/commits/sha1/check-runs":
			runPages++
			if r.URL.Query().Get("per_page") != "100" || r.URL.Query().Get("filter") != "latest" {
				t.Errorf("check query = %s", r.URL.RawQuery)
			}
			var runs []map[string]any
			if r.URL.Query().Get("page") == "1" {
				for i := 1; i <= 100; i++ {
					runs = append(runs, map[string]any{"id": i, "head_sha": "sha1", "name": fmt.Sprintf("job%d", i), "status": "completed", "conclusion": "success", "details_url": "https://example.com/run"})
				}
			} else {
				runs = []map[string]any{
					{"id": 101, "head_sha": "sha1", "name": "expired", "status": "completed", "conclusion": "stale"},
					{"id": 102, "head_sha": "sha1", "name": "running", "status": "in_progress", "conclusion": nil},
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 102, "check_runs": runs})
		case "/repos/o/r/commits/sha1/status":
			statusPages++
			var statuses []map[string]any
			if r.URL.Query().Get("page") == "1" {
				for i := 1; i <= 100; i++ {
					statuses = append(statuses, map[string]any{"context": fmt.Sprintf("status%d", i), "state": "success", "target_url": "https://example.com/status"})
				}
			} else {
				statuses = []map[string]any{{"context": "deploy", "state": "pending"}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 101, "statuses": statuses})
		default:
			t.Errorf("request outside base repository REST endpoints: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()
	snap, err := FetchPRSnapshot(context.Background(), newTestClient(t, srv.URL), 1, "o", "r", 5)
	if err != nil {
		t.Fatal(err)
	}
	if snap.HeadSHA != "sha1" || snap.Mergeable != "MERGEABLE" || snap.MergeStateStatus != "CLEAN" || !snap.HasChecks || snap.RollupState != "FAILURE" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if len(snap.Contexts) != 203 || prCalls != 2 || runPages != 2 || statusPages != 2 {
		t.Fatalf("contexts=%d PR calls=%d check pages=%d status pages=%d", len(snap.Contexts), prCalls, runPages, statusPages)
	}
	if snap.Contexts[100].Conclusion != "stale" || snap.Contexts[101].Status != "in_progress" || snap.Contexts[101].Conclusion != "" || snap.Decided() {
		t.Fatalf("failure plus running checks = %+v", snap)
	}
	if last := snap.Contexts[202]; last.Status != "in_progress" || !last.IsStatusContext {
		t.Fatalf("legacy pending status = %+v", last)
	}
}

func TestFetchPRSnapshotRESTResults(t *testing.T) {
	cases := []struct {
		name, runs, statuses, want string
	}{
		{"no checks", `[]`, `[]`, ""},
		{"only check run", `[{"id":1,"head_sha":"sha1","name":"ci","status":"completed","conclusion":"success"}]`, `[]`, "SUCCESS"},
		{"only status", `[]`, `[{"context":"deploy","state":"success"}]`, "SUCCESS"},
		{"status error", `[]`, `[{"context":"deploy","state":"error"}]`, "FAILURE"},
		{"stale fails", `[{"id":1,"head_sha":"sha1","name":"ci","status":"completed","conclusion":"stale"}]`, `[]`, "FAILURE"},
		{"unknown conclusion", `[{"id":1,"head_sha":"sha1","name":"ci","status":"completed","conclusion":"future_result"}]`, `[]`, "PENDING"},
		{"empty conclusion", `[{"id":1,"head_sha":"sha1","name":"ci","status":"completed","conclusion":null}]`, `[]`, "PENDING"},
		{"unknown status", `[]`, `[{"context":"deploy","state":"future_state"}]`, "PENDING"},
		{"failure before pending", `[{"id":1,"head_sha":"sha1","name":"ci","status":"completed","conclusion":"failure"}]`, `[{"context":"deploy","state":"pending"}]`, "FAILURE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := snapshotServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/o/r/pulls/5":
					writeTestPR(w, "sha1", nil, "unknown")
				case "/repos/o/r/commits/sha1/check-runs":
					var entries []json.RawMessage
					_ = json.Unmarshal([]byte(tc.runs), &entries)
					_, _ = fmt.Fprintf(w, `{"total_count":%d,"check_runs":%s}`, len(entries), tc.runs)
				case "/repos/o/r/commits/sha1/status":
					var entries []json.RawMessage
					_ = json.Unmarshal([]byte(tc.statuses), &entries)
					_, _ = fmt.Fprintf(w, `{"total_count":%d,"statuses":%s}`, len(entries), tc.statuses)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			})
			defer srv.Close()
			snap, err := FetchPRSnapshot(context.Background(), newTestClient(t, srv.URL), 1, "o", "r", 5)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "unknown conclusion" || tc.name == "empty conclusion" {
				if snap.Contexts[0].Status == "completed" || snap.Contexts[0].Conclusion != "" {
					t.Fatalf("unknown result must stay running: %+v", snap.Contexts[0])
				}
			}
			if snap.RollupState != tc.want || snap.HasChecks != (tc.want != "") || snap.Mergeable != "UNKNOWN" || snap.MergeStateStatus != "UNKNOWN" || snap.Decided() {
				t.Fatalf("snapshot = %+v, want rollup %q", snap, tc.want)
			}
		})
	}
}

func TestFetchPRSnapshotRESTRejectsPartialResults(t *testing.T) {
	for _, failure := range []string{"head changed", "missing head", "check page failed", "status failed", "page limit", "truncated page", "count changed", "missing collection", "duplicate run", "wrong head"} {
		t.Run(failure, func(t *testing.T) {
			prCalls := 0
			srv := snapshotServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/o/r/pulls/5":
					prCalls++
					sha := "sha1"
					if failure == "head changed" && prCalls == 2 {
						sha = "sha2"
					}
					if failure == "missing head" {
						sha = ""
					}
					writeTestPR(w, sha, false, "dirty")
				case "/repos/o/r/commits/sha1/check-runs":
					page := r.URL.Query().Get("page")
					if failure == "check page failed" && page == "2" {
						w.WriteHeader(500)
						return
					}
					if failure == "missing collection" {
						_, _ = w.Write([]byte(`{"total_count":0}`))
						return
					}
					if failure == "truncated page" {
						_, _ = w.Write([]byte(`{"total_count":1,"check_runs":[]}`))
						return
					}
					count := 0
					var runs []map[string]any = []map[string]any{}
					if failure == "check page failed" || failure == "page limit" || failure == "count changed" || failure == "duplicate run" {
						count = 101
						if failure == "page limit" {
							count = 100*maxSnapshotContextPages + 1
						}
						if failure == "count changed" && page == "2" {
							count = 102
						}
						for i := 0; i < 100; i++ {
							var n int
							_, _ = fmt.Sscan(page, &n)
							id := (n-1)*100 + i + 1
							if failure == "duplicate run" {
								id = 1
							}
							runs = append(runs, map[string]any{"id": id, "head_sha": "sha1", "name": fmt.Sprint(id), "status": "completed", "conclusion": "success"})
						}
					}
					if failure == "wrong head" {
						count = 1
						runs = []map[string]any{{"id": 1, "head_sha": "sha2", "name": "ci", "status": "completed", "conclusion": "success"}}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": count, "check_runs": runs})
				case "/repos/o/r/commits/sha1/status":
					if failure == "status failed" {
						w.WriteHeader(404)
						return
					}
					_, _ = w.Write([]byte(`{"total_count":0,"statuses":[]}`))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			})
			defer srv.Close()
			snap, err := FetchPRSnapshot(context.Background(), newTestClient(t, srv.URL), 1, "o", "r", 5)
			if err == nil || snap != nil {
				t.Fatalf("snapshot=%+v err=%v; partial results must be rejected", snap, err)
			}
			if strings.Contains(err.Error(), "ghs_secret") {
				t.Fatal("error leaked installation token")
			}
		})
	}
}

// A second workflow run on the same head is a separate check suite that
// `filter=latest` keeps. Only Actions can confirm workflow identity.
func TestFetchPRSnapshotRESTSupersededSuites(t *testing.T) {
	check := func(id, suite int, name, status, conclusion string) map[string]any {
		r := map[string]any{"id": id, "head_sha": "sha1", "name": name, "status": status,
			"check_suite": map[string]any{"id": suite}, "app": map[string]any{"slug": "github-actions"}}
		if conclusion != "" {
			r["conclusion"] = conclusion
		}
		return r
	}
	done := func(id, suite int, name, conclusion string) map[string]any {
		return check(id, suite, name, "completed", conclusion)
	}
	otherApp := func(r map[string]any) map[string]any {
		r["app"] = map[string]any{"slug": "other-ci"}
		return r
	}
	workflowRun := func(id, workflow int, event string, suite int, status, conclusion string) map[string]any {
		r := map[string]any{"id": id, "head_sha": "sha1", "workflow_id": workflow, "event": event,
			"check_suite_id": suite, "status": status, "conclusion": nil}
		if conclusion != "" {
			r["conclusion"] = conclusion
		}
		return r
	}
	const ci, docs = 1, 2
	// The case from #9830: run 1 is cancelled and its always() gate fails,
	// run 2 of the same workflow passes.
	replacedByGreenRun := []map[string]any{
		done(1, 10, "test", "cancelled"), done(2, 10, "gate", "failure"),
		done(3, 20, "test", "success"), done(4, 20, "gate", "success"),
	}
	failed := done(1, 10, "test", "failure")
	passed := done(2, 20, "test", "success")
	old := workflowRun(100, ci, "pull_request", 10, "completed", "failure")
	green := workflowRun(200, ci, "pull_request", 20, "completed", "success")
	recovered := []map[string]any{green, old}
	threeRuns := []map[string]any{
		workflowRun(50, ci, "pull_request", 5, "completed", "success"), green, old,
	}
	cases := []struct {
		name         string
		runs         []map[string]any
		workflowRuns []map[string]any
		withStatus   bool
		noActions    bool
		runsFail     bool
		want         string
		wantNames    []string
		wantFetch    bool
		wantErr      bool
	}{
		{
			name: "cancelled run replaced by a green run of the same workflow",
			runs: replacedByGreenRun,
			workflowRuns: []map[string]any{
				workflowRun(100, ci, "pull_request", 10, "completed", "cancelled"),
				workflowRun(200, ci, "pull_request", 20, "completed", "success"),
			},
			want: "SUCCESS", wantNames: []string{"test", "gate"}, wantFetch: true,
		},
		{
			name: "independent workflow with the same check name",
			runs: []map[string]any{
				done(1, 10, "test", "cancelled"), done(2, 10, "gate", "failure"),
				done(3, 20, "test", "success"),
			},
			workflowRuns: []map[string]any{
				workflowRun(100, ci, "pull_request", 10, "completed", "cancelled"),
				workflowRun(200, docs, "pull_request", 20, "completed", "success"),
			},
			want: "FAILURE", wantNames: []string{"test", "gate", "test"}, wantFetch: true,
		},
		{
			name: "same workflow for another event",
			runs: []map[string]any{done(1, 10, "test", "cancelled"), done(2, 20, "test", "success")},
			workflowRuns: []map[string]any{
				workflowRun(100, ci, "push", 10, "completed", "cancelled"),
				workflowRun(200, ci, "pull_request", 20, "completed", "success"),
			},
			want: "FAILURE", wantNames: []string{"test", "test"}, wantFetch: true,
		},
		{
			name: "matrix cancelled before expansion",
			runs: []map[string]any{
				done(1, 10, "changes", "cancelled"), done(2, 10, "build (${{ matrix.os }})", "cancelled"),
				done(3, 20, "changes", "success"), done(4, 20, "build (ubuntu)", "success"),
			},
			workflowRuns: []map[string]any{
				workflowRun(100, ci, "pull_request", 10, "completed", "cancelled"),
				workflowRun(200, ci, "pull_request", 20, "completed", "success"),
			},
			want: "SUCCESS", wantNames: []string{"changes", "build (ubuntu)"}, wantFetch: true,
		},
		{
			name: "replacement still running",
			runs: []map[string]any{done(1, 10, "test", "cancelled"), check(2, 20, "test", "in_progress", "")},
			workflowRuns: []map[string]any{
				workflowRun(100, ci, "pull_request", 10, "completed", "cancelled"),
				workflowRun(200, ci, "pull_request", 20, "in_progress", ""),
			},
			want: "PENDING", wantNames: []string{"test"}, wantFetch: true,
		},
		{
			name: "replacement has not reported checks yet",
			runs: []map[string]any{done(1, 10, "test", "cancelled"), done(2, 30, "lint", "success")},
			workflowRuns: []map[string]any{
				workflowRun(100, ci, "pull_request", 10, "completed", "cancelled"),
				workflowRun(200, ci, "pull_request", 20, "queued", ""),
				workflowRun(300, docs, "pull_request", 30, "completed", "success"),
			},
			want: "FAILURE", wantNames: []string{"test", "lint"}, wantFetch: true,
		},
		{
			name: "replacement between jobs",
			runs: []map[string]any{done(1, 10, "test", "cancelled"), done(2, 20, "test", "success")},
			workflowRuns: []map[string]any{
				workflowRun(100, ci, "pull_request", 10, "completed", "cancelled"),
				workflowRun(200, ci, "pull_request", 20, "in_progress", ""),
			},
			want: "FAILURE", wantNames: []string{"test", "test"}, wantFetch: true,
		},
		{
			name: "failed jobs pass on the newest run despite unrelated skips",
			runs: []map[string]any{failed, passed, done(3, 10, "docs", "skipped"),
				done(4, 20, "docs", "skipped"), otherApp(done(5, 30, "external", "success"))},
			workflowRuns: recovered, withStatus: true,
			want: "SUCCESS", wantNames: []string{"test", "docs", "external", "deploy"}, wantFetch: true,
		},
		{
			name: "skipped then failed then successful counts once",
			runs: []map[string]any{
				done(1, 5, "size", "skipped"), done(2, 10, "size", "failure"), done(3, 20, "size", "success"),
			},
			workflowRuns: threeRuns,
			want:         "SUCCESS", wantNames: []string{"size"}, wantFetch: true,
		},
		{
			name: "recovery keeps a partially covered successful suite",
			runs: []map[string]any{
				done(3, 5, "test", "skipped"), done(4, 5, "lint", "success"), failed, passed,
			},
			workflowRuns: threeRuns,
			want:         "SUCCESS", wantNames: []string{"test", "lint", "test"}, wantFetch: true,
		},
		{
			name: "failed matrix run with a cancelled sibling",
			runs: []map[string]any{
				done(1, 10, "test (a)", "failure"), done(2, 10, "test (b)", "cancelled"),
				done(3, 20, "test (a)", "success"), done(4, 20, "test (b)", "success"),
			},
			workflowRuns: []map[string]any{
				workflowRun(100, ci, "pull_request", 10, "completed", "failure"),
				workflowRun(200, ci, "pull_request", 20, "completed", "success"),
			},
			want: "FAILURE", wantNames: []string{"test (a)", "test (b)", "test (a)", "test (b)"}, wantFetch: true,
		},
		{
			name:         "one failed job missing",
			runs:         []map[string]any{failed, passed, done(3, 10, "lint", "failure")},
			workflowRuns: recovered,
			want:         "FAILURE", wantNames: []string{"test", "test", "lint"}, wantFetch: true,
		},
		{
			name:         "duplicate predecessor name",
			runs:         []map[string]any{failed, passed, done(3, 10, "test", "success")},
			workflowRuns: recovered,
			want:         "FAILURE", wantNames: []string{"test", "test", "test"}, wantFetch: true,
		},
		{
			name:         "duplicate replacement name",
			runs:         []map[string]any{failed, passed, done(3, 20, "test", "success")},
			workflowRuns: recovered,
			want:         "FAILURE", wantNames: []string{"test", "test", "test"}, wantFetch: true,
		},
		{
			name:         "unknown replacement conclusion",
			runs:         []map[string]any{failed, passed, done(3, 20, "lint", "unknown")},
			workflowRuns: recovered,
			want:         "FAILURE", wantNames: []string{"test", "test", "lint"}, wantFetch: true,
		},
		{
			name:         "skipped replacement",
			runs:         []map[string]any{failed, done(2, 20, "test", "skipped")},
			workflowRuns: recovered,
			want:         "FAILURE", wantNames: []string{"test", "test"}, wantFetch: true,
		},
		{
			name:         "neutral replacement",
			runs:         []map[string]any{failed, done(2, 20, "test", "neutral")},
			workflowRuns: recovered,
			want:         "FAILURE", wantNames: []string{"test", "test"}, wantFetch: true,
		},
		{
			name:         "newest run still pending",
			runs:         []map[string]any{failed, passed},
			workflowRuns: []map[string]any{green, old, workflowRun(300, ci, "pull_request", 30, "queued", "")},
			want:         "FAILURE", wantNames: []string{"test", "test"}, wantFetch: true,
		},
		{
			name:         "another workflow",
			runs:         []map[string]any{failed, passed},
			workflowRuns: []map[string]any{old, workflowRun(200, docs, "pull_request", 20, "completed", "success")},
			want:         "FAILURE", wantNames: []string{"test", "test"}, wantFetch: true,
		},
		{
			name:         "another event",
			runs:         []map[string]any{failed, passed},
			workflowRuns: []map[string]any{old, workflowRun(200, ci, "push", 20, "completed", "success")},
			want:         "FAILURE", wantNames: []string{"test", "test"}, wantFetch: true,
		},
		{
			name:         "missing event",
			runs:         []map[string]any{failed, passed},
			workflowRuns: []map[string]any{workflowRun(100, ci, "", 10, "completed", "failure"), workflowRun(200, ci, "", 20, "completed", "success")},
			want:         "FAILURE", wantNames: []string{"test", "test"}, wantFetch: true,
		},
		{
			name: "failure without Actions permission",
			runs: []map[string]any{failed, passed}, noActions: true,
			want: "FAILURE", wantNames: []string{"test", "test"},
		},
		{
			name: "newest run cancelled",
			runs: []map[string]any{done(1, 10, "test", "success"), done(2, 20, "test", "cancelled")},
			workflowRuns: []map[string]any{
				workflowRun(100, ci, "pull_request", 10, "completed", "success"),
				workflowRun(200, ci, "pull_request", 20, "completed", "cancelled"),
			},
			want: "FAILURE", wantNames: []string{"test", "test"}, wantFetch: true,
		},
		{
			name: "without Actions permission",
			runs: replacedByGreenRun, noActions: true,
			want: "FAILURE", wantNames: []string{"test", "gate", "test", "gate"},
		},
		{
			name: "passing checks make no extra request",
			runs: []map[string]any{done(1, 10, "test", "success"), done(2, 20, "lint", "success")},
			want: "SUCCESS", wantNames: []string{"test", "lint"},
		},
		{
			name: "checks from another app make no extra request",
			runs: []map[string]any{otherApp(done(1, 10, "test", "cancelled")), otherApp(done(2, 20, "test", "success"))},
			want: "FAILURE", wantNames: []string{"test", "test"},
		},
		{
			name: "workflow runs page failed",
			runs: replacedByGreenRun, runsFail: true,
			wantFetch: true, wantErr: true,
		},
		{
			name: "workflow run on another head",
			runs: replacedByGreenRun,
			workflowRuns: []map[string]any{
				{"id": 100, "head_sha": "sha2", "workflow_id": ci, "event": "pull_request", "check_suite_id": 10, "status": "completed", "conclusion": "cancelled"},
				workflowRun(200, ci, "pull_request", 20, "completed", "success"),
			},
			wantFetch: true, wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			permissions := map[string]string{"pull_requests": "read", "checks": "read", "statuses": "read", "actions": "read"}
			if tc.noActions {
				delete(permissions, "actions")
			}
			var prCalls, checkCalls, statusCalls, workflowCalls int
			srv := snapshotServerWithPermissions(t, permissions, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/o/r/pulls/5":
					prCalls++
					writeTestPR(w, "sha1", true, "clean")
				case "/repos/o/r/commits/sha1/check-runs":
					checkCalls++
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(tc.runs), "check_runs": tc.runs})
				case "/repos/o/r/commits/sha1/status":
					statusCalls++
					if tc.withStatus {
						_, _ = w.Write([]byte(`{"total_count":1,"statuses":[{"context":"deploy","state":"success"}]}`))
						return
					}
					_, _ = w.Write([]byte(`{"total_count":0,"statuses":[]}`))
				case "/repos/o/r/actions/runs":
					workflowCalls++
					if q := r.URL.Query(); q.Get("head_sha") != "sha1" || q.Get("exclude_pull_requests") != "true" {
						t.Errorf("workflow runs query = %s", r.URL.RawQuery)
					}
					if tc.runsFail {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(tc.workflowRuns), "workflow_runs": tc.workflowRuns})
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			defer srv.Close()
			snap, err := FetchPRSnapshot(context.Background(), newTestClient(t, srv.URL), 1, "o", "r", 5)
			switch {
			case tc.wantErr:
				if err == nil || snap != nil {
					t.Fatalf("snapshot=%+v err=%v; partial results must be rejected", snap, err)
				}
			case err != nil:
				t.Fatal(err)
			default:
				if prCalls != 2 || checkCalls != 1 || statusCalls != 1 {
					t.Fatalf("requests: PR=%d checks=%d statuses=%d", prCalls, checkCalls, statusCalls)
				}
				var names []string
				for _, cc := range snap.Contexts {
					names = append(names, cc.Name)
				}
				if snap.RollupState != tc.want || strings.Join(names, ",") != strings.Join(tc.wantNames, ",") {
					t.Fatalf("rollup = %q contexts = %q, want %q %q", snap.RollupState, names, tc.want, tc.wantNames)
				}
			}
			// The workflow runs list costs a request and needs the optional
			// Actions permission, so it is read only when it can change the
			// result.
			if workflowCalls > 1 || (workflowCalls > 0) != tc.wantFetch {
				t.Fatalf("workflow runs calls = %d, want fetch %v", workflowCalls, tc.wantFetch)
			}
		})
	}
}

// A concurrent 401 elsewhere on the installation empties the token cache while
// this snapshot is between requests. The Actions permission check must wait
// for the shared replacement instead of reading the empty cache as "no
// permission" and keeping a superseded cancelled run in the rollup.
func TestFetchPRSnapshotRESTActionsPermissionDuringTokenRenewal(t *testing.T) {
	runs := []map[string]any{
		{"id": 1, "head_sha": "sha1", "name": "test", "status": "completed", "conclusion": "cancelled", "check_suite": map[string]any{"id": 10}, "app": map[string]any{"slug": "github-actions"}},
		{"id": 2, "head_sha": "sha1", "name": "test", "status": "completed", "conclusion": "success", "check_suite": map[string]any{"id": 20}, "app": map[string]any{"slug": "github-actions"}},
	}
	workflowRuns := []map[string]any{
		{"id": 100, "head_sha": "sha1", "workflow_id": 1, "event": "pull_request", "check_suite_id": 10, "status": "completed", "conclusion": "cancelled"},
		{"id": 200, "head_sha": "sha1", "workflow_id": 1, "event": "pull_request", "check_suite_id": 20, "status": "completed", "conclusion": "success"},
	}
	var c *Client
	var mints atomic.Int32
	minting, release := make(chan struct{}), make(chan struct{})
	other := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		auth := r.Header.Get("Authorization")
		switch {
		case r.URL.Path == "/app/installations/1/access_tokens":
			if mints.Add(1) == 1 {
				close(minting)
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "new", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339),
				"permissions": map[string]string{"pull_requests": "read", "checks": "read", "statuses": "read", "actions": "read"},
			})
		case auth != "Bearer old" && auth != "Bearer new":
			t.Errorf("unexpected credentials for %s", r.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/repos/o/r/pulls/6":
			// Another PR on the installation sees the old token rejected.
			if auth == "Bearer old" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			writeTestPR(w, "sha6", true, "clean")
		case r.URL.Path == "/repos/o/r/pulls/5":
			writeTestPR(w, "sha1", true, "clean")
		case r.URL.Path == "/repos/o/r/commits/sha1/check-runs":
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(runs), "check_runs": runs})
		case r.URL.Path == "/repos/o/r/commits/sha1/status":
			// The old token was accepted for this request; before its response
			// arrives, the other PR's 401 evicts the token and starts a renewal.
			otherDone := make(chan struct{})
			go func() {
				_, err := c.restGet(context.Background(), 1, "/repos/o/r/pulls/6")
				other <- err
				close(otherDone)
			}()
			select {
			case <-minting:
			case <-otherDone:
				t.Error("other PR finished without renewing the token")
				w.WriteHeader(http.StatusInternalServerError)
				return
			case <-r.Context().Done():
				return
			}
			// Hold the renewal until this snapshot has had time to check the
			// Actions permission against the emptied cache.
			time.AfterFunc(100*time.Millisecond, func() { close(release) })
			_, _ = w.Write([]byte(`{"total_count":0,"statuses":[]}`))
		case r.URL.Path == "/repos/o/r/actions/runs":
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(workflowRuns), "workflow_runs": workflowRuns})
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c = newTestClient(t, srv.URL)
	c.tokens[1] = cachedToken{token: "old", expiry: time.Now().Add(time.Hour),
		permissions: map[string]string{"pull_requests": "read", "checks": "read", "statuses": "read", "actions": "read"}}

	snap, err := FetchPRSnapshot(context.Background(), c, 1, "o", "r", 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-other; err != nil {
		t.Fatalf("other PR refresh: %v", err)
	}
	if snap.RollupState != "SUCCESS" || len(snap.Contexts) != 1 {
		t.Fatalf("rollup = %q contexts = %+v, want SUCCESS with the replacement run only", snap.RollupState, snap.Contexts)
	}
	if mints.Load() != 1 {
		t.Fatalf("token mints = %d, want 1", mints.Load())
	}
}
