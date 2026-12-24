package handler

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// MUL-11329: the batched GetIssue must answer every viewer exactly as the
// handler that read each part on its own (legacyGetIssue) did, including what
// a private project hides from blockers, dependents, the duplicate mark and
// the source context.
func TestGetIssueMatchesLegacyReads(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	marker := fmt.Sprintf("eq%d", time.Now().UnixNano())
	outsider := createPlainMember(t, marker+"-outsider@multica.test")
	guest := createPlainMember(t, marker+"-guest@multica.test")
	dbfx.Exec(t, `UPDATE member SET role = 'guest' WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, guest)

	projectID := dbfx.Project(t, marker+" private", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
	addProjectMemberRow(t, projectID, testUserID)
	addProjectMemberRow(t, projectID, guest)

	base := 700000 + int(time.Now().UnixNano()%100000)*10
	issue := func(title string, n int, cols testutil.Cols) string {
		if cols == nil {
			cols = testutil.Cols{}
		}
		cols["number"] = base + n
		return dbfx.Issue(t, marker+" "+title, cols)
	}
	secret := issue("secret", 0, testutil.Cols{"project_id": projectID})
	specURL := "https://cdn.example.com/" + marker + "/spec.txt"
	public := issue("public", 1, testutil.Cols{"description": "See [spec.txt](" + specURL + ")"})
	doneBlocker := issue("done blocker", 2, testutil.Cols{"status": "done"})
	publicDependent := issue("public dependent", 3, nil)
	secretDependent := issue("secret dependent", 4, testutil.Cols{"project_id": projectID})
	duplicate := issue("duplicate", 5, testutil.Cols{"status": "cancelled", "duplicate_of_issue_id": secret})
	createTestCustomStatus(t, "eq_custom", "started")
	custom := issue("custom", 6, testutil.Cols{"status": "eq_custom", "project_id": projectID})

	block := func(issueID, blockerID string) {
		dbfx.InsertNoID(t, "issue_blocker", testutil.Cols{
			"workspace_id": testWorkspaceID, "issue_id": issueID, "blocker_issue_id": blockerID,
			"created_by_type": "member", "created_by_id": testUserID,
		}, "issue_id = $1 AND blocker_issue_id = $2", issueID, blockerID)
	}
	block(public, secret)
	block(public, doneBlocker)
	block(publicDependent, public)
	block(secretDependent, public)
	block(custom, public)

	label := dbfx.Insert(t, "issue_label", testutil.Cols{"workspace_id": testWorkspaceID, "name": marker, "color": "#f00", "resource_type": "issue"})
	dbfx.Exec(t, `INSERT INTO issue_to_label (issue_id, label_id) VALUES ($1, $2), ($3, $2)`, public, label, custom)
	dbfx.Cleanup(t, `DELETE FROM issue_to_label WHERE label_id = $1`, label)
	dbfx.Insert(t, "issue_reaction", testutil.Cols{
		"issue_id": public, "workspace_id": testWorkspaceID, "actor_type": "member", "actor_id": testUserID, "emoji": "+1",
	})
	dbfx.Insert(t, "attachment", testutil.Cols{
		"workspace_id": testWorkspaceID, "issue_id": public, "uploader_type": "member", "uploader_id": testUserID,
		"filename": "spec.txt", "url": specURL, "content_type": "text/plain", "size_bytes": 4,
	})
	// The public issue was split out of a comment on the secret one.
	anchor := dbfx.Comment(t, secret, marker+" anchor")
	dbfx.Insert(t, "issue_source_context", testutil.Cols{
		"id": uuid.NewString(), "workspace_id": testWorkspaceID, "issue_id": public, "source_issue_id": secret,
		"anchor_comment_id": anchor, "captured_by_user_id": testUserID, "snapshot_version": 1,
		"snapshot":       fmt.Sprintf(`{"version":1,"source_issue":{"id":%q,"title":"secret"},"comment_thread":[],"anchor_comment_id":%q}`, secret, anchor),
		"capture_digest": marker, "state": "attached", "attached_at": testutil.Raw("now()"),
	})

	runtimeID := dbfx.Runtime(t, marker+" runtime")
	agentID := dbfx.Agent(t, marker+" agent", runtimeID)
	runToken := func(originator string) string {
		taskID := dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id": runtimeID, "issue_id": public, "status": "running",
			"originator_user_id": originator, "accountable_user_id": originator,
		})
		return inboxTaskCredential(t, taskID, agentID, testWorkspaceID, testUserID)
	}

	viewers := []struct{ name, userID, token string }{
		{"project member", testUserID, ""},
		{"outsider", outsider, ""},
		{"guest", guest, ""},
		{"run for a project member", "", runToken(testUserID)},
		{"run for an outsider", "", runToken(outsider)},
	}
	key := func(n int) string { return fmt.Sprintf("HAN-%d", base+n) }
	refs := []string{
		secret, key(0), public, key(1), doneBlocker, publicDependent, secretDependent,
		duplicate, key(5), custom, uuid.NewString(), "HAN-999999999", "OTHER-1",
	}

	serve := func(handle http.HandlerFunc, viewerID, token, ref, query string) *testutil.Response {
		chain := middleware.RequireWorkspaceMember(testHandler.Queries)(handle)
		req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/issues/"+ref+query, nil), "X-Workspace-ID", testWorkspaceID)
		req = testutil.WithURLParams(req, "id", ref)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
			return testutil.Call(t, middleware.Auth(testHandler.Queries, nil, nil)(chain).ServeHTTP, req)
		}
		req.Header.Set("X-User-ID", viewerID)
		return testutil.Call(t, chain.ServeHTTP, req)
	}

	seen := map[int]int{}
	refsSeen := map[string][2]int{}
	countRefs := func(t *testing.T, resp *testutil.Response) [2]int {
		var body IssueResponse
		resp.Want(http.StatusOK).JSON(&body)
		if body.SourceContext == nil || body.Blocking == nil {
			t.Fatalf("public issue detail lacks its source context or dependents: %s", resp.Body.String())
		}
		return [2]int{len(body.BlockedBy), len(*body.Blocking)}
	}
	for _, viewer := range viewers {
		for _, ref := range refs {
			for _, query := range []string{"", "?include=pinned_comments"} {
				legacy := serve(testHandler.legacyGetIssue, viewer.userID, viewer.token, ref, query)
				batched := serve(testHandler.GetIssue, viewer.userID, viewer.token, ref, query)
				if legacy.Code != batched.Code || legacy.Body.String() != batched.Body.String() {
					t.Fatalf("%s GET %s%s:\n  legacy  %d %s\n  batched %d %s", viewer.name, ref, query,
						legacy.Code, legacy.Body.String(), batched.Code, batched.Body.String())
				}
				seen[batched.Code]++
				if ref == public && query == "" && batched.Code == http.StatusOK {
					refsSeen[viewer.name] = countRefs(t, batched)
				}
			}
		}
	}
	// The matrix exercises both visible and hidden answers.
	if seen[http.StatusOK] == 0 || seen[http.StatusNotFound] == 0 {
		t.Fatalf("status mix = %v", seen)
	}
	// blocked_by, blocking: a viewer outside the project sees neither secret
	// blocker nor secret dependents; the guest cannot open the public issue.
	want := map[string][2]int{
		"project member": {2, 3}, "run for a project member": {2, 3},
		"outsider": {1, 1}, "run for an outsider": {1, 1},
	}
	if fmt.Sprint(refsSeen) != fmt.Sprint(want) {
		t.Fatalf("public issue blocker refs by viewer = %v, want %v", refsSeen, want)
	}
}
