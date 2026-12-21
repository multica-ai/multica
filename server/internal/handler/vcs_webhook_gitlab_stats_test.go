package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// GitLab merge request hooks carry no line counts, so the webhook looks them up
// through GraphQL. A failed lookup must never block mirroring the merge request.
func TestVCSWebhook_GitlabMergeRequestDiffStats(t *testing.T) {
	// The stats lookup calls the stored instance URL, an httptest server on loopback.
	t.Cleanup(allowLoopbackVCSInstances(t))
	for _, tc := range []struct {
		name      string
		respond   func(w http.ResponseWriter, r *http.Request)
		noToken   bool
		wantCalls int32
		want      [3]int32
	}{
		{
			name: "filled",
			respond: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"data":{"project":{"mergeRequest":{"diffStatsSummary":{"additions":26,"deletions":2,"fileCount":3}}}}}`))
			},
			wantCalls: 1,
			want:      [3]int32{26, 2, 3},
		},
		{
			name:      "server_error",
			respond:   func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
			wantCalls: 1,
		},
		{
			name: "graphql_error",
			respond: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"data":{"project":null},"errors":[{"message":"forbidden"}]}`))
			},
			wantCalls: 1,
		},
		{
			name: "merge_request_not_visible",
			respond: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"data":{"project":{"mergeRequest":null}}}`))
			},
			wantCalls: 1,
		},
		{
			name:      "timeout",
			respond:   func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
			wantCalls: 1,
		},
		{
			name:    "no_access_token",
			respond: func(w http.ResponseWriter, r *http.Request) { t.Error("lookup without a token") },
			noToken: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			box := withVCSBox(t)
			var calls atomic.Int32
			gitlab := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct {
					Variables map[string]string `json:"variables"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if r.Method != http.MethodPost || r.URL.Path != "/api/graphql" ||
					r.Header.Get("Authorization") != "Bearer tok" ||
					body.Variables["path"] != "acme/widget" || body.Variables["iid"] != "42" {
					t.Errorf("unexpected lookup: %s %s auth=%q vars=%v", r.Method, r.URL.Path, r.Header.Get("Authorization"), body.Variables)
				}
				tc.respond(w, r)
			}))
			defer gitlab.Close()
			if tc.name == "timeout" {
				// The stats lookup shares the webhook's lookup budget.
				withVCSWebhookLookupBudget(t, 200*time.Millisecond)
			}
			connID := seedVCSConnection(t, ctx, box, "gitlab", gitlab.URL)
			t.Cleanup(func() { cleanupVCS(ctx, "") })
			if tc.noToken {
				dbfx.Exec(t, `UPDATE vcs_connection SET access_token_encrypted = '' WHERE id = $1`, connID)
			}

			raw, _ := json.Marshal(map[string]any{
				"object_kind": "merge_request",
				"user":        map[string]any{"username": "alice"},
				"project":     map[string]any{"path_with_namespace": "acme/widget"},
				"object_attributes": map[string]any{
					"iid": 42, "title": "Add widget", "state": "opened", "action": "open",
					"source_branch": "feat", "url": gitlab.URL + "/acme/widget/-/merge_requests/42",
					"last_commit": map[string]any{"id": "deadbeef"},
				},
			})
			started := time.Now()
			w := httptest.NewRecorder()
			testHandler.HandleVCSWebhook(w, vcsWebhookReq(connID, map[string]string{
				"X-Gitlab-Event": "Merge Request Hook", "X-Gitlab-Token": vcsTestSecret,
			}, raw))
			if w.Code != http.StatusAccepted {
				t.Fatalf("expected 202, got %d (%s)", w.Code, w.Body.String())
			}
			if elapsed := time.Since(started); elapsed > 5*time.Second {
				t.Fatalf("stats lookup exceeded its cap: %s", elapsed)
			}
			if calls.Load() != tc.wantCalls {
				t.Fatalf("lookups = %d, want %d", calls.Load(), tc.wantCalls)
			}
			var got [3]int32
			if err := testPool.QueryRow(ctx,
				`SELECT additions, deletions, changed_files FROM vcs_pull_request WHERE connection_id = $1 AND pr_number = 42`,
				connID).Scan(&got[0], &got[1], &got[2]); err != nil {
				t.Fatalf("merge request was not mirrored: %v", err)
			}
			if got != tc.want {
				t.Fatalf("stats = %v, want %v", got, tc.want)
			}
		})
	}
}

// A failed lookup sends zeros. For the same head they must not erase counts an
// earlier lookup stored; after a push to a new head, zeros (hidden) are right.
func TestVCSWebhook_GitlabFailedStatsLookupKeepsStoredCounts(t *testing.T) {
	t.Cleanup(allowLoopbackVCSInstances(t))
	ctx := context.Background()
	box := withVCSBox(t)
	var fail atomic.Bool
	gitlab := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"project":{"mergeRequest":{"diffStatsSummary":{"additions":26,"deletions":2,"fileCount":3}}}}}`))
	}))
	defer gitlab.Close()
	connID := seedVCSConnection(t, ctx, box, "gitlab", gitlab.URL)
	t.Cleanup(func() { cleanupVCS(ctx, "") })

	deliver := func(title, headSHA, updatedAt string) [3]int32 {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{
			"object_kind": "merge_request",
			"user":        map[string]any{"username": "alice"},
			"project":     map[string]any{"path_with_namespace": "acme/widget"},
			"object_attributes": map[string]any{
				"iid": 42, "title": title, "state": "opened", "action": "update",
				"source_branch": "feat", "url": gitlab.URL + "/acme/widget/-/merge_requests/42",
				"updated_at":  updatedAt,
				"last_commit": map[string]any{"id": headSHA},
			},
		})
		w := httptest.NewRecorder()
		testHandler.HandleVCSWebhook(w, vcsWebhookReq(connID, map[string]string{
			"X-Gitlab-Event": "Merge Request Hook", "X-Gitlab-Token": vcsTestSecret,
		}, raw))
		if w.Code != http.StatusAccepted {
			t.Fatalf("expected 202, got %d (%s)", w.Code, w.Body.String())
		}
		var got [3]int32
		var title2 string
		if err := testPool.QueryRow(ctx,
			`SELECT additions, deletions, changed_files, title FROM vcs_pull_request WHERE connection_id = $1 AND pr_number = 42`,
			connID).Scan(&got[0], &got[1], &got[2], &title2); err != nil {
			t.Fatalf("merge request was not mirrored: %v", err)
		}
		if title2 != title {
			t.Fatalf("title = %q, want %q (event was not applied)", title2, title)
		}
		return got
	}

	if got := deliver("Add widget", "aaaa", "2026-12-01T10:00:00Z"); got != [3]int32{26, 2, 3} {
		t.Fatalf("first delivery stats = %v, want [26 2 3]", got)
	}
	fail.Store(true)
	if got := deliver("Add widget (renamed)", "aaaa", "2026-12-01T10:05:00Z"); got != [3]int32{26, 2, 3} {
		t.Fatalf("failed lookup on the same head erased stats: %v", got)
	}
	if got := deliver("Add widget (pushed)", "bbbb", "2026-12-01T10:10:00Z"); got != [3]int32{} {
		t.Fatalf("failed lookup on a new head kept stale stats: %v", got)
	}
}

// Keeping stored counts on an all-zero summary is only for GitLab, whose
// counts come from a lookup that can fail, and only when the head is known.
// Forgejo/Gitea payloads carry the counts, so a real drop to zero (e.g. the
// target branch absorbed the change without a new commit) must still apply,
// and an unknown head is never "the same head".
func TestUpsertVCSPullRequest_ZeroStatsKeepRules(t *testing.T) {
	ctx := context.Background()
	box := withVCSBox(t)
	t.Cleanup(func() { cleanupVCS(ctx, "") })

	for _, tc := range []struct {
		name     string
		provider string
		headSHA  string
		want     [3]int32
	}{
		{name: "gitlab_same_head_keeps", provider: "gitlab", headSHA: "aaaa", want: [3]int32{26, 2, 3}},
		{name: "gitlab_empty_head_clears", provider: "gitlab", headSHA: "", want: [3]int32{}},
		{name: "forgejo_same_head_clears", provider: "forgejo", headSHA: "aaaa", want: [3]int32{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connID := seedVCSConnection(t, ctx, box, tc.provider, "https://"+tc.name+".example.com")
			upsert := func(stats [3]int32, updatedAt string) [3]int32 {
				t.Helper()
				pr, err := testHandler.Queries.UpsertVCSPullRequest(ctx, db.UpsertVCSPullRequestParams{
					WorkspaceID:  parseUUID(testWorkspaceID),
					ConnectionID: parseUUID(connID),
					Provider:     tc.provider,
					RepoOwner:    "acme",
					RepoName:     "widget",
					PrNumber:     42,
					Title:        "Add widget",
					State:        "open",
					HtmlUrl:      "https://example.com/acme/widget/pulls/42",
					PrCreatedAt:  parseGHTimeRequired("2026-12-01T09:00:00Z"),
					PrUpdatedAt:  parseGHTimeRequired(updatedAt),
					Additions:    stats[0],
					Deletions:    stats[1],
					ChangedFiles: stats[2],
					HeadSha:      tc.headSHA,
				})
				if err != nil {
					t.Fatalf("upsert: %v", err)
				}
				return [3]int32{pr.Additions, pr.Deletions, pr.ChangedFiles}
			}
			if got := upsert([3]int32{26, 2, 3}, "2026-12-01T10:00:00Z"); got != [3]int32{26, 2, 3} {
				t.Fatalf("first upsert stats = %v, want [26 2 3]", got)
			}
			if got := upsert([3]int32{}, "2026-12-01T10:05:00Z"); got != tc.want {
				t.Fatalf("zero-stats upsert = %v, want %v", got, tc.want)
			}
		})
	}
}
