package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func readRouter(t *testing.T, port, key string) http.Handler {
	t.Helper()
	reads, err := handler.NewJavaBackend(port, key, true)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{JavaBackend: reads})
	return r
}

func authenticatedRead(router http.Handler, path, token string) *httptest.ResponseRecorder {
	return authenticatedRequest(router, http.MethodGet, path, token, "")
}

func authenticatedRequest(router http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	req.Header.Set("X-User-ID", uuid.NewString())
	req.Header.Set("X-Actor-Source", "task_token")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestJavaBackendOnlyAfterAuthorization(t *testing.T) {
	calls := make(chan string, 4)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/internal/dispatch" || r.Header.Get("Authorization") != "" ||
			r.Header.Get("X-User-ID") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Multica-Signature") == "" {
			t.Error("unexpected internal read request")
		}
		body, _ := io.ReadAll(r.Body)
		calls <- string(body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "untrusted=1")
		io.WriteString(w, "{\"labels\":[],\"total\":0}\n")
	}))
	defer peer.Close()
	router := readRouter(t, strings.TrimPrefix(peer.URL, "http://127.0.0.1:"), strings.Repeat("ab", 32))
	for path, status := range map[string]int{
		"/api/labels": 401,
		"/api/workspaces/" + uuid.NewString() + "/invitations": 404,
	} {
		token := testToken
		if status == 401 {
			token = ""
		}
		if got := authenticatedRead(router, path, token); got.Code != status {
			t.Fatalf("%s status = %d, want %d", path, got.Code, status)
		}
	}
	if len(calls) != 0 {
		t.Fatal("unauthorized requests reached the Java backend")
	}
	got := authenticatedRead(router, "/api/labels?resource_type=skill", testToken)
	if got.Code != 200 || got.Header().Get("Set-Cookie") != "" || len(calls) != 1 {
		t.Fatalf("status = %d, calls = %d", got.Code, len(calls))
	}
	var read struct {
		Operation string `json:"operation"`
		Context   struct {
			UserID      string   `json:"user_id"`
			WorkspaceID string   `json:"workspace_id"`
			Resource    string   `json:"resource_type"`
			Hidden      []string `json:"hidden_project_ids"`
		} `json:"context"`
	}
	if err := json.Unmarshal([]byte(<-calls), &read); err != nil || read.Operation != "labels" ||
		read.Context.UserID != testUserID || read.Context.WorkspaceID != testWorkspaceID ||
		read.Context.Resource != "skill" || read.Context.Hidden == nil {
		t.Fatal("Java backend did not receive the authenticated scope")
	}
	peer.Close()
	if got := authenticatedRead(router, "/api/labels", testToken); got.Code != http.StatusBadGateway {
		t.Fatalf("peer outage status = %d", got.Code)
	}
}

func TestJavaBackendDoesNotRetryUncertainWrites(t *testing.T) {
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer peer.Close()
	port := strings.TrimPrefix(peer.URL, "http://127.0.0.1:")
	key := strings.Repeat("cd", 32)
	disabled, err := handler.NewJavaBackend(port, key, false)
	if err != nil {
		t.Fatal(err)
	}
	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{JavaBackend: disabled})
	const path = "/api/notification-preferences"
	const body = `{"preferences":{"comments":"muted"}}`
	if got := authenticatedRequest(router, "PUT", path, testToken, "{"); got.Code != 400 || calls.Load() != 0 {
		t.Fatalf("disabled writes status = %d, calls = %d", got.Code, calls.Load())
	}
	enabled := readRouter(t, port, key)
	if got := authenticatedRequest(enabled, "PATCH", path, testToken, body); got.Code != 502 || calls.Load() != 1 {
		t.Fatalf("uncertain write status = %d, calls = %d", got.Code, calls.Load())
	}
}

func TestJavaBackendRechecksProjectVisibility(t *testing.T) {
	id := uuid.NewString()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := testPool.Exec(r.Context(), `INSERT INTO project(id,workspace_id,title,status,priority,visibility)
			VALUES ($1,$2,'Concurrent','planned','none','private')`, id, testWorkspaceID); err != nil {
			t.Error(err)
		}
		io.WriteString(w, `{"title":"Concurrent"}`)
	}))
	defer peer.Close()
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), "DELETE FROM project WHERE id=$1", id); err != nil {
			t.Error(err)
		}
	})
	router := readRouter(t, strings.TrimPrefix(peer.URL, "http://127.0.0.1:"), strings.Repeat("ab", 32))
	if got := authenticatedRead(router, "/api/projects/"+id, testToken); got.Code != 404 || strings.Contains(got.Body.String(), "Concurrent") {
		t.Fatalf("private project should have been hidden, status = %d", got.Code)
	}
}

// Compare the two implementations against the same migrated database and real middleware.
// nativeJava sends the same requests directly to Spring MVC, without Go middleware
// or a dispatch signature. Restrict the destination to the local test process.
func nativeJava(t *testing.T) http.Handler {
	t.Helper()
	port := os.Getenv("MULTICA_TEST_JAVA_PORT")
	if port == "" {
		t.Skip("requires the Java backend")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, err := http.NewRequestWithContext(t.Context(), r.Method, "http://127.0.0.1:"+port+r.URL.RequestURI(), r.Body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header = r.Header.Clone()
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		for key, values := range resp.Header {
			w.Header()[key] = values
		}
		w.WriteHeader(resp.StatusCode)
		if _, err := io.Copy(w, resp.Body); err != nil {
			t.Fatal(err)
		}
	})
}

func TestJavaBackendParity(t *testing.T) {
	port := os.Getenv("MULTICA_TEST_JAVA_PORT")
	if port == "" {
		t.Skip("requires the Java backend")
	}
	original := readRouter(t, "", "")
	candidate := readRouter(t, port, os.Getenv("MULTICA_JAVA_SECRET"))
	direct := nativeJava(t)
	ctx := t.Context()
	labelID, inviteID, shareID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	insert := func(table, id, query string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := testPool.Exec(context.Background(), "DELETE FROM "+table+" WHERE id = $1", id); err != nil {
				t.Error(err)
			}
		})
	}
	insert("issue_label", labelID, `INSERT INTO issue_label(id,workspace_id,name,color) VALUES ($1,$2,$3,'#aabbcc')`, labelID, testWorkspaceID, "Demo 🚀")
	insert("workspace_invitation", inviteID, `INSERT INTO workspace_invitation(id,workspace_id,inviter_id,invitee_email,role,expires_at)
		VALUES ($1,$2,$3,$4,'member',now()+interval '1 hour')`, inviteID, testWorkspaceID, testUserID, integrationTestEmail)
	insert("workspace_share_link", shareID, `INSERT INTO workspace_share_link(id,workspace_id,created_by,code,role)
		VALUES ($1,$2,$3,$4,'member')`, shareID, testWorkspaceID, testUserID, uuid.NewString())
	projectID, viewID := uuid.NewString(), uuid.NewString()
	insert("project", projectID, `INSERT INTO project(id,workspace_id,title,status,priority,description)
		VALUES ($1,$2,'Demo project','planned','none','A description with 50% usage 🚀 and Unicode')`, projectID, testWorkspaceID)
	insert("issue_view", viewID, `INSERT INTO issue_view(id,workspace_id,owner_id,name,scope_type,query)
		VALUES ($1,$2,$3,'Demo view','workspace','{"tags":["first","second"]}')`, viewID, testWorkspaceID, testUserID)
	docID, hiddenID := uuid.NewString(), uuid.NewString()
	insert("doc", docID, `INSERT INTO doc(id,workspace_id,title,content,visibility,owner_id,created_by_type,created_by_id,updated_by_type,updated_by_id)
		VALUES ($1,$2,'Demo','Hello <world>', 'private', $3, 'member',$3,'member',$3)`, docID, testWorkspaceID, testUserID)
	threadID := uuid.NewString()
	insert("doc_comment", threadID, `INSERT INTO doc_comment(id,workspace_id,doc_id,author_type,author_id,content,anchor_quote)
		VALUES ($1,$2,$3,'member',$4,'Feedback','Hello')`, threadID, testWorkspaceID, docID, testUserID)
	if _, err := testPool.Exec(ctx, `INSERT INTO doc_version(doc_id,workspace_id,number,title,content,author_type,author_id,action)
		VALUES ($1,$2,1,'Demo','Hello <world>','member',$3,'create')`, docID, testWorkspaceID, testUserID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), "DELETE FROM doc_version WHERE doc_id=$1 AND workspace_id=$2", docID, testWorkspaceID); err != nil {
			t.Error(err)
		}
	})
	insert("project", hiddenID, `INSERT INTO project(id,workspace_id,title,status,priority,visibility)
		VALUES ($1,$2,'Restricted','planned','none','private')`, hiddenID, testWorkspaceID)
	guestID, memberID := uuid.NewString(), uuid.NewString()
	guestEmail := guestID + "@example.test"
	insert(`"user"`, guestID, `INSERT INTO "user"(id,name,email) VALUES ($1,'Guest',$2)`, guestID, guestEmail)
	insert("member", memberID, `INSERT INTO member(id,workspace_id,user_id,role) VALUES ($1,$2,$3,'guest')`, memberID, testWorkspaceID, guestID)
	guestToken, err := generateTestJWT(guestID, guestEmail, "Guest")
	if err != nil {
		t.Fatal(err)
	}
	issueID := seedIssue(t, ctx)
	issuePath := "/api/issues/" + issueID.String()
	fx := workspaceFixture(t)
	child := fx.Issue(t, "Completed child", testutil.Cols{
		"parent_issue_id": issueID.String(), "project_id": projectID, "status": "done",
	})
	duplicate := fx.Issue(t, "Duplicate", testutil.Cols{
		"duplicate_of_issue_id": issueID.String(), "project_id": projectID, "status": "cancelled",
	})
	hiddenIssue := fx.Issue(t, "Private child", testutil.Cols{
		"parent_issue_id": issueID.String(), "project_id": hiddenID,
	})
	thread := fx.Comment(t, issueID.String(), "First 🚀")
	reply := fx.Comment(t, issueID.String(), "Follow-up", testutil.Cols{"parent_id": thread})
	fx.Comment(t, issueID.String(), "Second root")
	if _, err := testPool.Exec(ctx, "INSERT INTO issue_to_label(issue_id,label_id) VALUES ($1,$3),($2,$3)", child, issueID, labelID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), "DELETE FROM issue_to_label WHERE label_id=$1", labelID); err != nil {
			t.Error(err)
		}
	})
	if _, err := testPool.Exec(ctx, "UPDATE issue SET project_id=$1 WHERE id=$2 AND workspace_id=$3", projectID, issueID, testWorkspaceID); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"created", "duplicate_marked", "status_changed"} {
		activityID := uuid.NewString()
		insert("activity_log", activityID, `INSERT INTO activity_log(id,workspace_id,issue_id,actor_type,actor_id,action,details,created_at)
            VALUES ($1,$2,$3,'member',$4,$5,'{"original_identifier":"absent","from":"todo"}',date_trunc('second',now()) - interval '2.34567 seconds')`, activityID, testWorkspaceID, issueID, testUserID, action)
	}
	t.Cleanup(func() {
		for _, query := range []string{
			"DELETE FROM activity_log WHERE issue_id = $1",
			"DELETE FROM issue_reaction WHERE issue_id = $1",
			"DELETE FROM issue_unread WHERE issue_id = $1",
			"DELETE FROM issue_subscriber WHERE issue_id = $1",
			"DELETE FROM issue WHERE id = $1",
		} {
			if _, err := testPool.Exec(context.Background(), query, issueID); err != nil {
				t.Error(err)
			}
		}
	})
	if _, err := testPool.Exec(ctx, `INSERT INTO issue_unread(workspace_id,user_id,issue_id,outcome)
		VALUES ($1,$2,$3,'manual')`, testWorkspaceID, testUserID, issueID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO issue_subscriber(issue_id,user_type,user_id,reason)
		VALUES ($1,'member',$2,'manual')`, issueID, testUserID); err != nil {
		t.Fatal(err)
	}
	// Exercise the Java path on the first read of a workspace without a catalog.
	for _, path := range []string{"/api/issue-statuses", "/api/issue-workflows"} {
		if got := authenticatedRead(candidate, path, testToken); got.Code != 200 {
			t.Fatalf("initial %s status = %d", path, got.Code)
		}
	}
	var workflowID string
	if err := testPool.QueryRow(ctx, "SELECT id FROM issue_workflow WHERE workspace_id=$1 AND is_default", testWorkspaceID).Scan(&workflowID); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/api/me", "/api/tokens", "/api/inbox", "/api/inbox/archived", "/api/inbox/archived/page",
		"/api/inbox/archived/facets", "/api/inbox/archived/page?cursor=invalid", "/api/inbox/snoozed",
		"/api/inbox/unread-count", "/api/inbox/unread-summary", "/api/pins", "/api/pins?include=view",
		"/api/chat/pinned-agents", "/api/issue-view-preferences?scope_type=workspace",
		"/api/issue-view-preferences?scope_type=project&scope_id=" + hiddenID,
		"/api/issue-view-preferences?scope_type=project&scope_id=" + projectID,
		"/api/issue-view-preferences?scope_type=unknown", "/api/labels", "/api/labels/" + labelID, "/api/labels/invalid", "/api/labels/" + uuid.NewString(),
		"/api/labels?resource_type=bad", "/api/labels?resource_type=skill",
		"/api/workspaces", "/api/workspaces/" + testWorkspaceID, "/api/workspaces/" + testWorkspaceID + "/invitations",
		"/api/workspaces/" + testWorkspaceID + "/share-links", "/api/invitations", "/api/invitations/" + inviteID,
		"/api/invitations/invalid", "/api/invitations/" + uuid.NewString(),
		"/api/issues/unread", "/api/issues/unread?cursor=bad", "/api/issues/subscribed",
		issuePath, "/api/issues/" + child, "/api/issues/" + duplicate, "/api/issues/" + hiddenIssue,
		"/api/issues", "/api/issues/", "/api/issues?open_only=true", "/api/issues?ids=" + issueID.String(),
		"/api/issues?project_id=" + hiddenID, "/api/issues?limit=2&offset=1&sort=created_at",
		"/api/issues?status=todo&priority=none", "/api/issues?assignee_type=invalid",
		"/api/issues/search", "/api/issues/search?q=Demo", "/api/issues/search?q=First", "/api/issues/search?q=First&offset=1",
		"/api/properties", "/api/properties?include_archived=true", "/api/properties/invalid", "/api/properties/" + uuid.NewString(),
		"/api/tasks/invalid/usage", "/api/tasks/" + uuid.NewString() + "/messages",
		"/api/agent-activity-30d", "/api/agent-run-counts", "/api/agent-task-snapshot", "/api/agents/invalid/tasks",
		"/api/assignee-frequency", issuePath + "/timeline", issuePath + "/timeline?around=" + reply,
		issuePath + "/timeline?limit=2", "/api/issues/" + hiddenIssue + "/timeline",
		issuePath + "/attachments", "/api/issues/" + hiddenIssue + "/attachments",
		issuePath + "/task-runs", issuePath + "/task-runs?active=true", issuePath + "/task-runs?scope=subtree",
		issuePath + "/task-runs?scope=family", issuePath + "/task-runs?view=timeline", issuePath + "/task-runs?active=tru",
		issuePath + "/task-runs?scope=unknown", issuePath + "/task-runs?view=log",
		issuePath + "/active-task", issuePath + "/usage", "/api/issues/" + hiddenIssue + "/active-task",
		issuePath + "/comments", issuePath + "/comments?roots_only=true&summary=true", issuePath + "/comments?fold=true",
		issuePath + "/comments?thread=" + reply + "&tail=1", issuePath + "/comments?recent=1", issuePath + "/comments?since=bad",
		issuePath + "/comments/idempotent", issuePath + "/pinned-comments", "/api/issues/" + hiddenIssue + "/comments",
		issuePath + "/metadata", issuePath + "/labels", issuePath + "/children", issuePath + "/duplicates",
		issuePath + "/subscribers", "/api/issues/" + duplicate + "/duplicates", "/api/issues/" + hiddenIssue + "/metadata",
		"/api/issues/children", "/api/issues/children?parent_ids=bad", "/api/issues/children?parent_ids=" + issueID.String(),
		"/api/issues/child-progress", "/api/issues/invalid/children", "/api/issues/" + uuid.NewString() + "/labels",
		"/api/issue-views", "/api/issue-views?scope_type=all", "/api/issue-views?scope_type=workspace",
		"/api/issue-views/" + viewID, "/api/issue-views/invalid", "/api/issue-views/" + uuid.NewString(),
		"/api/projects/private", "/api/projects/search", "/api/projects/search?q=Demo", "/api/projects/search?q=50%25", "/api/projects/search?q=Unicode+Demo", "/api/projects/search?q=Restricted", "/api/projects/search?q=Demo&offset=1",
		"/api/projects/" + projectID + "/activity", "/api/projects/" + projectID + "/activity?limit=1",
		"/api/projects/" + projectID + "/activity?before=invalid", "/api/projects/" + hiddenID + "/activity",
		"/api/projects/" + projectID + "/subscription", "/api/projects/" + hiddenID + "/subscription",
		"/api/projects/" + projectID + "/resources", "/api/projects/" + hiddenID + "/resources",
		"/api/dashboard/usage/daily", "/api/dashboard/usage/by-agent", "/api/dashboard/usage/by-squad",
		"/api/dashboard/runtime/daily", "/api/dashboard/agent-runtime", "/api/dashboard/squad-runtime",
		"/api/dashboard/failures/daily", "/api/dashboard/failures/by-agent", "/api/dashboard/failures/by-squad",
		"/api/projects", "/api/projects?status=planned&priority=none&limit=1&offset=1", "/api/projects?sort=invalid",
		"/api/projects/" + projectID, "/api/projects/" + uuid.NewString(), "/api/projects/invalid",
		"/api/projects/" + hiddenID, "/api/projects/" + projectID + "/members", "/api/projects/" + hiddenID + "/members",
		"/api/workspaces/" + testWorkspaceID + "/members", "/api/notification-preferences",
		"/api/docs/search", "/api/docs/search?q=Demo", "/api/docs/search?q=Demo&scope=private",
		"/api/docs/search?q=hello&scope=invalid", "/api/docs/search?q=Demo&offset=1",
		"/api/docs/" + docID + "/versions", "/api/docs/" + docID + "/versions/1",
		"/api/docs/" + docID + "/versions/2", "/api/docs/" + docID + "/versions/invalid",
		"/api/docs/" + docID + "/comments", "/api/docs/" + docID + "/task-runs",
		"/api/docs", "/api/docs?scope=workspace", "/api/docs?scope=private", "/api/docs?scope=invalid",
		"/api/docs/" + docID, "/api/docs/" + uuid.NewString(), "/api/docs/invalid",
		"/api/projects/" + projectID + "/progress", "/api/projects/" + hiddenID + "/progress", "/api/projects/invalid/progress",
		"/api/issue-statuses", "/api/issue-statuses?include_archived=TRUE", "/api/issue-workflows",
		"/api/issue-workflows/" + workflowID, "/api/issue-workflows/" + uuid.NewString(), "/api/issue-workflows/invalid",
	} {
		t.Run(path, func(t *testing.T) {
			a := authenticatedRead(original, path, testToken)
			for _, router := range []http.Handler{candidate, direct} {
				b := authenticatedRead(router, path, testToken)
				for _, header := range []string{"X-Multica-Next-Before", "X-Multica-Next-Before-Id", "X-Comments-Truncated", "X-Active-Runs-Truncated", "X-Timeline-Truncated"} {
					if a.Header().Get(header) != b.Header().Get(header) {
						t.Fatalf("%s header mismatch", header)
					}
				}
				var want, got any
				if a.Code >= 500 || a.Code == 401 || a.Code != b.Code || a.Header().Get("Content-Type") != b.Header().Get("Content-Type") ||
					json.Unmarshal(a.Body.Bytes(), &want) != nil || json.Unmarshal(b.Body.Bytes(), &got) != nil ||
					!reflect.DeepEqual(want, got) {
					t.Fatalf("read mismatch (Go %d, Java %d)", a.Code, b.Code)
				}
			}
		})
	}
	for _, path := range []string{"/api/projects/" + projectID + "/members", "/api/docs", "/api/docs/" + docID} {
		t.Run("guest"+path, func(t *testing.T) {
			for _, router := range []http.Handler{original, candidate, direct} {
				if got := authenticatedRead(router, path, guestToken); got.Code != 403 {
					t.Fatalf("guest status = %d, want 403", got.Code)
				}
			}
		})
	}

	t.Run("issue-query", func(t *testing.T) {
		for _, body := range []string{`{}`, `{"ids":"` + issueID.String() + `"}`, `{"limit":"1","status":"todo"}`, `{"ids":"invalid"}`} {
			a := authenticatedRequest(original, http.MethodPost, "/api/issues/query", testToken, body)
			b := authenticatedRequest(direct, http.MethodPost, "/api/issues/query", testToken, body)
			var want, got any
			if a.Code >= 500 || a.Code == 401 || a.Code != b.Code || json.Unmarshal(a.Body.Bytes(), &want) != nil ||
				json.Unmarshal(b.Body.Bytes(), &got) != nil || !reflect.DeepEqual(want, got) {
				t.Errorf("issue query mismatch (Go %d, Java %d)", a.Code, b.Code)
			}
		}
	})

	t.Run("catalog-writes", func(t *testing.T) {
		compareJavaCatalogWrites(t, original, direct, projectID)
	})

	t.Run("task-reads", func(t *testing.T) {
		var agent, task string
		if err := testPool.QueryRow(t.Context(), `
            INSERT INTO agent_task_queue(agent_id,runtime_id,status,priority,originator_user_id,accountable_user_id,
                originator_source,issue_id,trigger_summary,work_dir,context,started_at)
            SELECT id,runtime_id,'running',0,$2,$2,'direct_human',$3,'Example','/home/test/project',
                '{"wakeup_joined":[{"note":"Review"}]}'::jsonb,now()
            FROM agent WHERE workspace_id=$1 AND owner_id=$2 AND kind='user' LIMIT 1
            RETURNING agent_id,id`, testWorkspaceID, testUserID, issueID).Scan(&agent, &task); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := testPool.Exec(context.Background(), "DELETE FROM agent_task_queue WHERE id=$1", task); err != nil {
				t.Error(err)
			}
		})
		token := mintAgentTaskToken(t, agent, task, testUserID)
		fx.Insert(t, "task_usage", testutil.Cols{"task_id": task, "model": "example", "input_tokens": 30, "output_tokens": 4})
		fx.Insert(t, "task_message", testutil.Cols{"task_id": task, "seq": 1, "type": "text", "content": "Hello"})
		fx.Insert(t, "task_message", testutil.Cols{"task_id": task, "seq": 2, "type": "tool_result", "tool": "read", "output": "example", "output_truncated": false, "call_id": "fixture"})
		fx.InsertNoID(t, "task_context_receipt", testutil.Cols{"task_id": task, "workspace_id": testWorkspaceID,
			"issue_id": issueID.String(), "receipt": `{"version":1}`}, "task_id = $1", task)
		completed := uuid.NewString()
		insert("agent_task_queue", completed, `INSERT INTO agent_task_queue (id, agent_id, runtime_id, issue_id, status, started_at, completed_at)
			SELECT $1, agent_id, runtime_id, issue_id, 'completed', now()-interval '1 minute', now() FROM agent_task_queue WHERE id=$2`, completed, task)
		compare := func(t *testing.T, method, path string) {
			t.Helper()
			a := authenticatedRequest(original, method, path, token, "")
			b := authenticatedRequest(direct, method, path, token, "")
			var want, got any
			if a.Code >= 500 || a.Code == 401 || a.Code != b.Code || a.Header().Get("Content-Type") != b.Header().Get("Content-Type") ||
				json.Unmarshal(a.Body.Bytes(), &want) != nil || json.Unmarshal(b.Body.Bytes(), &got) != nil || !reflect.DeepEqual(want, got) {
				t.Errorf("task mismatch %s %s (Go %d, Java %d)", method, path, a.Code, b.Code)
			}
		}
		compare(t, http.MethodDelete, "/api/inbox/"+uuid.NewString())
		for _, path := range []string{
			"/api/workspaces/" + testWorkspaceID, "/api/workspaces/" + testWorkspaceID + "/members",
			"/api/workspaces/" + testWorkspaceID + "/invitations", "/api/workspaces/" + uuid.NewString() + "/members",
			"/api/docs/search?q=Demo", "/api/docs/search?q=Demo&scope=all",
			"/api/docs/" + docID + "/versions", "/api/docs/" + docID + "/versions/1",
			"/api/docs/" + docID + "/comments", "/api/docs/" + docID + "/task-runs",
			"/api/me", "/api/workspaces", "/api/docs", "/api/docs?scope=private", "/api/docs/" + docID,
			"/api/issue-views?scope_type=all", "/api/issue-views/" + viewID, "/api/issues/unread", "/api/issues/subscribed",
			issuePath + "/metadata", issuePath + "/labels", issuePath + "/children", issuePath + "/duplicates",
			"/api/assignee-frequency", issuePath + "/timeline", "/api/dashboard/failures/by-agent",
			"/api/tasks/" + task + "/messages", "/api/tasks/" + task + "/messages?since=1",
			"/api/tasks/" + task + "/messages?since=bad", "/api/tasks/" + task + "/context-receipt", "/api/tasks/" + task + "/usage",
			"/api/tasks/" + completed + "/context-receipt", "/api/tasks/" + completed + "/usage",
			"/api/agent-activity-30d", "/api/agent-task-snapshot", "/api/agent-run-counts", "/api/agents/" + agent + "/tasks",
			"/api/agents/" + agent + "/tasks?include_usage=true", "/api/issues?ids=" + issueID.String(),
			issuePath, issuePath + "/active-task", issuePath + "/usage", issuePath + "/attachments",
			issuePath + "/task-runs", issuePath + "/task-runs?scope=family", issuePath + "/task-runs?view=timeline",
			issuePath + "/task-runs?active=true", issuePath + "/task-runs?scope=subtree",
			issuePath + "/subscribers", "/api/issues/" + hiddenIssue + "/metadata", "/api/issues/child-progress",
			"/api/notification-preferences", "/api/issue-view-preferences?scope_type=workspace",
			"/api/inbox", "/api/inbox/unread-summary", "/api/pins", "/api/chat/pinned-agents",
			"/api/labels", "/api/labels/" + labelID, "/api/labels?workspace_id=" + testWorkspaceID + "&workspace_id=" + uuid.NewString(),
			"/api/projects", "/api/projects/" + projectID, "/api/projects/" + hiddenID,
			"/api/projects/" + projectID + "/activity", "/api/projects/" + projectID + "/progress",
			"/api/projects/" + projectID + "/members", "/api/projects/search?q=Demo", "/api/projects/private",
			"/api/issue-statuses", "/api/issue-workflows", "/api/issue-workflows/" + workflowID,
		} {
			compare(t, http.MethodGet, path)
		}
		for _, principal := range []struct {
			name       string
			originator any
		}{{"guest", guestID}, {"no-trigger", nil}} {
			t.Run(principal.name, func(t *testing.T) {
				if _, err := testPool.Exec(t.Context(), "UPDATE agent_task_queue SET originator_user_id=$2,accountable_user_id=$2 WHERE id=$1", task, principal.originator); err != nil {
					t.Fatal(err)
				}
				for _, path := range []string{
					"/api/docs", "/api/docs?scope=private", "/api/docs/" + docID, "/api/docs/search?q=Demo&scope=all",
					"/api/issue-views?scope_type=all", "/api/issue-views/" + viewID, "/api/issue-view-preferences?scope_type=workspace",
					"/api/notification-preferences", "/api/inbox", "/api/pins", "/api/projects", "/api/projects/" + hiddenID,
				} {
					compare(t, http.MethodGet, path)
				}
			})
		}
		if _, err := testPool.Exec(t.Context(), "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", task); err != nil {
			t.Fatal(err)
		}
		for _, router := range []http.Handler{original, direct} {
			if rec := authenticatedRead(router, "/api/labels", token); rec.Code != 401 {
				t.Fatalf("terminal task got %d", rec.Code)
			}
		}
	})

	t.Run("comment-actions", func(t *testing.T) {
		for _, step := range []struct {
			writer               http.Handler
			method, action, body string
			status               int
		}{
			{direct, "POST", "pin", "", 200}, {original, "DELETE", "pin", "", 200},
			{original, "POST", "pin", "", 200}, {direct, "DELETE", "pin", "", 200},
			{direct, "POST", "resolve", "", 200}, {original, "DELETE", "resolve", "", 200},
			{original, "POST", "resolve", "", 200}, {direct, "DELETE", "resolve", "", 200},
			{direct, "POST", "reactions", `{"emoji":"👍"}`, 201}, {original, "DELETE", "reactions", `{"emoji":"👍"}`, 204},
			{original, "POST", "reactions", `{"emoji":"🚀"}`, 201}, {direct, "DELETE", "reactions", `{"emoji":"🚀"}`, 204},
		} {
			rec := authenticatedRequest(step.writer, step.method, "/api/comments/"+thread+"/"+step.action, testToken, step.body)
			if rec.Code != step.status {
				t.Fatalf("%s %s got %d, want %d", step.method, step.action, rec.Code, step.status)
			}
			for _, suffix := range []string{"/comments", "/timeline", "/pinned-comments"} {
				a := authenticatedRead(original, issuePath+suffix, testToken)
				b := authenticatedRead(direct, issuePath+suffix, testToken)
				var want, got any
				if a.Code != 200 || b.Code != 200 || json.Unmarshal(a.Body.Bytes(), &want) != nil ||
					json.Unmarshal(b.Body.Bytes(), &got) != nil || !reflect.DeepEqual(want, got) {
					t.Fatalf("%s mismatch after %s %s (Go %d, Java %d)", suffix, step.method, step.action, a.Code, b.Code)
				}
			}
		}
	})

	t.Run("issue-properties", func(t *testing.T) {
		create := authenticatedRequest(direct, "POST", "/api/properties", testToken, `{"name":"Review note","type":"text"}`)
		var definition struct{ ID string }
		if create.Code != http.StatusCreated || json.Unmarshal(create.Body.Bytes(), &definition) != nil || definition.ID == "" {
			t.Fatalf("create property status = %d", create.Code)
		}
		t.Cleanup(func() {
			if _, err := testPool.Exec(context.Background(), "DELETE FROM issue_property WHERE workspace_id=$1 AND id=$2", testWorkspaceID, definition.ID); err != nil {
				t.Error(err)
			}
		})
		catalog := "/api/properties/" + definition.ID
		value := issuePath + "/properties/" + definition.ID
		for _, step := range []struct {
			writer             http.Handler
			method, path, body string
		}{
			{original, "PATCH", catalog, `{"icon":"tag"}`},
			{direct, "PUT", value, `{"value":"First"}`},
			{original, "PUT", value, `{"value":"Changed"}`},
			{direct, "DELETE", value, ""},
			{direct, "PATCH", catalog, `{"archived":true}`},
		} {
			rec := authenticatedRequest(step.writer, step.method, step.path, testToken, step.body)
			if rec.Code != http.StatusOK {
				t.Fatalf("property %s status = %d", step.method, rec.Code)
			}
			for _, path := range []string{catalog, "/api/properties?include_archived=true", issuePath, issuePath + "/timeline"} {
				a := authenticatedRead(original, path, testToken)
				b := authenticatedRead(direct, path, testToken)
				var want, got any
				if a.Code != 200 || b.Code != 200 || json.Unmarshal(a.Body.Bytes(), &want) != nil ||
					json.Unmarshal(b.Body.Bytes(), &got) != nil || !reflect.DeepEqual(want, got) {
					t.Fatalf("%s mismatch after property %s (Go %d, Java %d)", path, step.method, a.Code, b.Code)
				}
			}
		}
	})

	t.Run("issue-attributes", func(t *testing.T) {
		var revision int64
		if err := testPool.QueryRow(t.Context(), "SELECT revision FROM issue WHERE id=$1", issueID).Scan(&revision); err != nil {
			t.Fatal(err)
		}
		for _, step := range []struct {
			writer               http.Handler
			method, suffix, body string
			status               int
			increment            int64
		}{
			{direct, "PUT", "/metadata/verified", `{"value":true}`, 200, 1},
			{original, "PUT", "/metadata/verified", `{"value":true}`, 200, 0},
			{direct, "PUT", "/metadata/verified", `{"value":[]}`, 400, 0},
			{original, "PUT", "/metadata/verified", `{"value":42}`, 200, 1},
			{direct, "DELETE", "/metadata/verified", "", 200, 1},
			{direct, "DELETE", "/labels/" + labelID, "", 200, 1},
			{original, "DELETE", "/labels/" + labelID, "", 200, 0},
			{direct, "POST", "/labels", `{"label_id":"` + labelID + `"}`, 200, 1},
			{original, "POST", "/labels", `{"label_id":"` + labelID + `"}`, 200, 0},
			{direct, "POST", "/reactions", `{"emoji":"🚀"}`, 201, 1},
			{original, "DELETE", "/reactions", `{"emoji":"🚀"}`, 204, 1},
			{original, "POST", "/reactions", `{"emoji":"👍"}`, 201, 1},
			{direct, "DELETE", "/reactions", `{"emoji":"👍"}`, 204, 1},
		} {
			rec := authenticatedRequest(step.writer, step.method, issuePath+step.suffix, testToken, step.body)
			if rec.Code != step.status {
				t.Fatalf("%s %s got %d, want %d", step.method, step.suffix, rec.Code, step.status)
			}
			revision += step.increment
			var want, got map[string]any
			a := authenticatedRead(original, issuePath, testToken)
			b := authenticatedRead(direct, issuePath, testToken)
			if a.Code != 200 || b.Code != 200 || json.Unmarshal(a.Body.Bytes(), &want) != nil ||
				json.Unmarshal(b.Body.Bytes(), &got) != nil || !reflect.DeepEqual(want, got) || got["revision"] != float64(revision) {
				t.Fatalf("issue mismatch after %s %s (Go %d, Java %d, revision %v, want %d)", step.method, step.suffix, a.Code, b.Code, got["revision"], revision)
			}
		}
	})

	t.Run("issue-subscriptions", func(t *testing.T) {
		for i, step := range []struct {
			action string
			status int
		}{
			{"read", 200}, {"unread", 200}, {"unread", 200}, {"read", 200},
			{"unsubscribe", 200}, {"unsubscribe/undo", 200}, {"unsubscribe/undo", 409},
			{"unsubscribe", 200}, {"unsubscribe/undo", 200}, {"subscribe", 200},
			{"unsubscribe/subtree", 200}, {"subscribe", 200},
		} {
			writer := []http.Handler{direct, original}[i%2]
			rec := authenticatedRequest(writer, "POST", issuePath+"/"+step.action, testToken, "{}")
			if rec.Code != step.status {
				t.Fatalf("step %d %s got %d, want %d", i, step.action, rec.Code, step.status)
			}
			for _, path := range []string{issuePath + "/subscribers", "/api/issues/subscribed", "/api/issues/unread"} {
				a := authenticatedRead(original, path, testToken)
				b := authenticatedRead(direct, path, testToken)
				var want, got any
				if a.Code != 200 || b.Code != 200 || json.Unmarshal(a.Body.Bytes(), &want) != nil ||
					json.Unmarshal(b.Body.Bytes(), &got) != nil || !reflect.DeepEqual(want, got) {
					t.Fatalf("issue state mismatch at step %d for %s (Go %d, Java %d)", i, path, a.Code, b.Code)
				}
			}
		}
	})

	t.Run("pins", func(t *testing.T) {
		var agentID string
		if err := testPool.QueryRow(t.Context(), "SELECT id FROM agent WHERE workspace_id=$1 AND owner_id=$2 AND kind='user' LIMIT 1", testWorkspaceID, testUserID).Scan(&agentID); err != nil {
			t.Fatal(err)
		}
		reset := func() {
			for _, table := range []string{"pinned_item", "chat_pinned_agent"} {
				if _, err := testPool.Exec(context.Background(), "DELETE FROM "+table+" WHERE workspace_id=$1 AND user_id=$2", testWorkspaceID, testUserID); err != nil {
					t.Error(err)
				}
			}
			if _, err := testPool.Exec(context.Background(), "UPDATE member SET pinned_at=NULL WHERE workspace_id=$1 AND user_id=$2", testWorkspaceID, testUserID); err != nil {
				t.Error(err)
			}
		}
		t.Cleanup(reset)
		for _, router := range []http.Handler{original, direct} {
			reset()
			call := func(method, path, body string, status int) *httptest.ResponseRecorder {
				t.Helper()
				rec := authenticatedRequest(router, method, path, testToken, body)
				if rec.Code != status {
					t.Fatalf("%s %s status = %d, want %d", method, path, rec.Code, status)
				}
				return rec
			}
			call("POST", "/api/pins", `{"item_type":"project","item_id":"`+hiddenID+`"}`, 404)
			for _, item := range []struct{ kind, id string }{{"project", projectID}, {"issue", issueID.String()}, {"view", viewID}} {
				body := `{"item_type":"` + item.kind + `","item_id":"` + item.id + `"}`
				call("POST", "/api/pins", body, 201)
				call("POST", "/api/pins", body, 409)
			}
			type pin struct {
				ID       string
				Position float64
				Type     string `json:"item_type"`
			}
			list := func(suffix string) []pin {
				rec := call("GET", "/api/pins"+suffix, "", 200)
				var pins []pin
				if err := json.Unmarshal(rec.Body.Bytes(), &pins); err != nil {
					t.Fatal(err)
				}
				return pins
			}
			pins := list("?include=view")
			if len(pins) != 3 || len(list("")) != 2 || pins[2].Type != "view" || pins[1].Position != 2 {
				t.Fatal("unexpected pins")
			}
			call("PUT", "/api/pins/reorder", `{"items":[{"id":"`+pins[1].ID+`","position":0.25}]}`, 204)
			if list("")[0].Type != "issue" {
				t.Fatal("reorder did not persist")
			}
			call("DELETE", "/api/pins/issue/"+issueID.String(), "", 204)
			if len(list("")) != 1 {
				t.Fatal("deletion did not persist")
			}
			workspacePath := "/api/workspaces/" + testWorkspaceID + "/pin"
			call("PUT", workspacePath, `{"pinned":1}`, 400)
			pinned := call("PUT", workspacePath, `{"pinned":true}`, 200)
			if pinned.Body.String() != call("PUT", workspacePath, `{"pinned":true}`, 200).Body.String() {
				t.Fatal("workspace pin changed on retry")
			}
			if !strings.Contains(call("PUT", workspacePath, `{"pinned":false}`, 200).Body.String(), `"pinned_at":null`) {
				t.Fatal("workspace still pinned")
			}
			agentPath := "/api/chat/pinned-agents"
			body := `{"agent_id":"` + agentID + `"}`
			for range 2 {
				call("POST", agentPath, body, 200)
			}
			if strings.Count(call("GET", agentPath, "", 200).Body.String(), agentID) != 1 {
				t.Fatal("duplicate pinned agent")
			}
			call("DELETE", agentPath+"/"+agentID, "", 204)
			if strings.TrimSpace(call("GET", agentPath, "", 200).Body.String()) != "[]" {
				t.Fatal("agent still pinned")
			}
		}
	})

	t.Run("preferences", func(t *testing.T) {
		path := "/api/notification-preferences"
		reset := func() {
			if _, err := testPool.Exec(context.Background(), "DELETE FROM notification_preference WHERE workspace_id=$1 AND user_id=$2", testWorkspaceID, testUserID); err != nil {
				t.Error(err)
			}
		}
		t.Cleanup(reset)
		sequence := func(router http.Handler) []any {
			reset()
			var responses []any
			for _, step := range []struct {
				method, body string
				status       int
			}{
				{"PUT", `{"preferences":{"comments":"all"}}`, 200},
				{"PATCH", `{"preferences":{"assignments":"muted"}}`, 200},
				{"PATCH", `{"preferences":{"unknown":"all"}}`, 400},
				{"PUT", `{"preferences":{"others_issues":"muted"}}`, 400},
				{"PATCH", `{`, 400},
				{"GET", "", 200},
			} {
				rec := authenticatedRequest(router, step.method, path, testToken, step.body)
				var body any
				if rec.Code != step.status || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
					t.Fatalf("%s status = %d, want %d and JSON", step.method, rec.Code, step.status)
				}
				responses = append(responses, body)
			}
			return responses
		}
		want := sequence(original)
		if !reflect.DeepEqual(want, sequence(candidate)) || !reflect.DeepEqual(want, sequence(direct)) {
			t.Fatal("notification preferences differ from Go")
		}
	})
}

func TestJavaBackendSessionInterop(t *testing.T) {
	direct := nativeJava(t)
	original := readRouter(t, "", "")
	for _, token := range []string{"", "invalid", "mul_invalid"} {
		if rec := authenticatedRead(direct, "/api/me", token); rec.Code != 401 {
			t.Fatalf("invalid credentials and forged identity headers got %d", rec.Code)
		}
	}
	email := uuid.NewString() + "@example.test"
	t.Cleanup(func() {
		for _, query := range []string{
			"DELETE FROM verification_code WHERE email=$1",
			"DELETE FROM verification_code_lockout WHERE email=$1",
			`DELETE FROM "user" WHERE email=$1`,
		} {
			if _, err := testPool.Exec(context.Background(), query, email); err != nil {
				t.Error(err)
			}
		}
	})
	// A code created by Go must survive a cutover between sending and verification.
	if _, err := testPool.Exec(t.Context(), `INSERT INTO verification_code(email,code,code_hash,expires_at,purpose)
		VALUES ($1,'',$2,now()+interval '10 minutes','login')`, email, auth.HashVerificationCode(email, "123456")); err != nil {
		t.Fatal(err)
	}
	verify := func() *httptest.ResponseRecorder {
		return authenticatedRequest(direct, "POST", "/auth/verify-code", "", `{"email":" `+strings.ToUpper(email)+` ","code":" 123456 "}`)
	}
	resp := verify()
	var login struct {
		Token string
		User  struct{ ID, Email string }
	}
	if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &login) != nil || login.User.Email != email || login.User.ID == "" {
		t.Fatalf("verification status = %d, want a new user", resp.Code)
	}
	if second := verify(); second.Code != 400 {
		t.Fatalf("reused code got %d", second.Code)
	}
	if claims, err := auth.ParseSessionToken(login.Token); err != nil || claims["sub"] != login.User.ID || auth.SessionIDFromToken(login.Token) == "" {
		t.Fatal("Go could not authenticate the Java-issued session")
	}
	if rec := authenticatedRead(original, "/api/me", login.Token); rec.Code != 200 {
		t.Fatalf("Go rejected Java session: %d", rec.Code)
	}
	cookies := resp.Result().Cookies()
	if len(cookies) != 3 {
		t.Fatalf("got %d cookies, want 3", len(cookies))
	}
	for _, name := range []string{"", auth.CSRFCookieName, auth.SessionCSRFCookieName} {
		req := httptest.NewRequest("POST", "/api/cli-token", nil)
		for _, cookie := range cookies {
			req.AddCookie(cookie)
			if cookie.Name == name {
				req.Header.Set(auth.CSRFHeaderName, cookie.Value)
			}
		}
		if auth.ValidateCSRF(req) != (name != "") {
			t.Fatal("unexpected Go CSRF validation result")
		}
		rec := httptest.NewRecorder()
		direct.ServeHTTP(rec, req)
		if name == "" {
			if rec.Code != 403 {
				t.Fatalf("missing CSRF got %d", rec.Code)
			}
			continue
		}
		var issued struct{ Token string }
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &issued) != nil || issued.Token == login.Token || len(rec.Result().Cookies()) != 0 {
			t.Fatalf("CLI exchange status = %d, want a separate session without cookies", rec.Code)
		}
		if claims, err := auth.ParseSessionToken(issued.Token); err != nil || claims["sub"] != login.User.ID {
			t.Fatal("invalid CLI session")
		}
	}
	rec := authenticatedRequest(direct, "POST", "/api/auth/refresh", testToken, "")
	var refresh struct {
		Token   string
		Renewed bool
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &refresh) != nil || !refresh.Renewed {
		t.Fatalf("Go session renewal got %d", rec.Code)
	}
	if claims, err := auth.ParseSessionToken(refresh.Token); err != nil || claims["sub"] != testUserID {
		t.Fatal("Go rejected renewed token")
	}
	if _, err := testPool.Exec(t.Context(), `UPDATE "user" SET deleted_at=now() WHERE email=$1`, email); err != nil {
		t.Fatal(err)
	}
	if got := authenticatedRead(direct, "/api/me", login.Token); got.Code != 401 || !strings.Contains(got.Body.String(), "account_deleted") {
		t.Fatalf("deleted account status = %d", got.Code)
	}
}

func TestJavaBackendPersonalTokenInterop(t *testing.T) {
	direct := nativeJava(t)
	original := readRouter(t, "", "")
	for _, pair := range []struct{ issuer, reader http.Handler }{{direct, original}, {original, direct}} {
		body := `{"name":"test-` + uuid.NewString() + `","workspace_id":"` + testWorkspaceID + `"}`
		rec := authenticatedRequest(pair.issuer, "POST", "/api/tokens", testToken, body)
		var pat struct{ ID, Token string }
		if rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &pat) != nil || !strings.HasPrefix(pat.Token, "mul_") || pat.ID == "" {
			t.Fatalf("create personal access token got %d", rec.Code)
		}
		t.Cleanup(func() {
			if _, err := testPool.Exec(context.Background(), "DELETE FROM personal_access_token WHERE id=$1 AND user_id=$2", pat.ID, testUserID); err != nil {
				t.Error(err)
			}
		})
		if got := authenticatedRead(pair.reader, "/api/labels", pat.Token); got.Code != 200 {
			t.Fatalf("workspace token got %d", got.Code)
		}
		if got := authenticatedRead(pair.reader, "/api/workspaces/"+uuid.NewString(), pat.Token); got.Code != 403 {
			t.Fatalf("workspace restriction got %d", got.Code)
		}
		if got := authenticatedRequest(pair.reader, "POST", "/api/cli-token", pat.Token, ""); got.Code != 403 {
			t.Fatalf("workspace token exchange got %d", got.Code)
		}
		if got := authenticatedRequest(pair.reader, "DELETE", "/api/tokens/"+pat.ID, testToken, ""); got.Code != 204 {
			t.Fatalf("revoke got %d", got.Code)
		}
		if got := authenticatedRead(pair.issuer, "/api/labels", pat.Token); got.Code != 401 {
			t.Fatalf("revoked token got %d", got.Code)
		}
	}
}

// Only the Java test process is configured with this loopback mail provider.
// The code stays in memory and travels through the real Go verification handler.
func TestJavaBackendVerificationDelivery(t *testing.T) {
	direct := nativeJava(t)
	port := os.Getenv("MULTICA_TEST_MAIL_PORT")
	if port == "" {
		t.Skip("requires a loopback mail provider")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	email := uuid.NewString() + "@example.test"
	code := make(chan string, 1)
	provider := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var message struct {
			To   []string
			HTML string
		}
		if r.Method != "POST" || r.URL.Path != "/emails" || json.NewDecoder(r.Body).Decode(&message) != nil || len(message.To) != 1 || message.To[0] != email {
			w.WriteHeader(400)
			return
		}
		value := regexp.MustCompile(`>([0-9]{6})<`).FindStringSubmatch(message.HTML)
		if len(value) != 2 {
			w.WriteHeader(400)
			return
		}
		select {
		case code <- value[1]:
		default:
			w.WriteHeader(409)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"local"}`)
	})}
	go func() { _ = provider.Serve(listener) }()
	t.Cleanup(func() {
		_ = provider.Close()
		for _, query := range []string{
			"DELETE FROM verification_code WHERE email=$1",
			"DELETE FROM verification_code_lockout WHERE email=$1",
			`DELETE FROM "user" WHERE email=$1`,
		} {
			if _, err := testPool.Exec(context.Background(), query, email); err != nil {
				t.Error(err)
			}
		}
	})
	body := `{"email":"` + email + `"}`
	if rec := authenticatedRequest(direct, "POST", "/auth/send-code", "", body); rec.Code != 200 {
		t.Fatalf("code delivery got %d", rec.Code)
	}
	var delivered string
	select {
	case delivered = <-code:
	default:
		t.Fatal("no verification email was delivered to the local provider")
	}
	var digest string
	if err := testPool.QueryRow(t.Context(), "SELECT code_hash FROM verification_code WHERE email=$1 AND purpose='login' AND code='' AND NOT used", email).Scan(&digest); err != nil {
		t.Fatal(err)
	}
	if !auth.VerifyVerificationCodeHash(email, delivered, digest) {
		t.Fatal("Go failed to verify the stored digest")
	}
	if rec := authenticatedRequest(direct, "POST", "/auth/send-code", "", body); rec.Code != 429 {
		t.Fatalf("reissue during cooldown got %d", rec.Code)
	}
	verify := `{"email":"` + email + `","code":"` + delivered + `"}`
	if rec := authenticatedRequest(readRouter(t, "", ""), "POST", "/auth/verify-code", "", verify); rec.Code != 200 {
		t.Fatalf("Go code redemption got %d", rec.Code)
	}
	if rec := authenticatedRequest(direct, "POST", "/auth/verify-code", "", verify); rec.Code != 400 {
		t.Fatalf("reused code got %d", rec.Code)
	}
}

// Alternate writers and read back the same rows from both servers. A write
// must reach only one backend, including the dry-run and conflict paths.
func compareJavaCatalogWrites(t *testing.T, original, direct http.Handler, projectID string) {
	t.Helper()
	request := func(router http.Handler, method, path, body string, status int) map[string]any {
		t.Helper()
		rec := authenticatedRequest(router, method, path, testToken, body)
		if rec.Code != status {
			t.Fatalf("%s %s got %d, want %d", method, path, rec.Code, status)
		}
		if status == http.StatusNoContent {
			if rec.Body.Len() != 0 {
				t.Error("nonempty delete response")
			}
			return nil
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	compare := func(method, path, body string, status int) map[string]any {
		t.Helper()
		want := request(original, method, path, body, status)
		got := request(direct, method, path, body, status)
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("catalog response mismatch %s %s", method, path)
		}
		return got
	}
	id := func(row map[string]any) string {
		t.Helper()
		raw, ok := row["id"].(string)
		if !ok || uuid.Validate(raw) != nil {
			t.Fatal("invalid catalog id")
		}
		return raw
	}
	const statuses = "/api/issue-statuses"
	const workflows = "/api/issue-workflows"
	compare("POST", statuses, `{"name":"TODO","category":"in_progress"}`, 400)
	status := request(direct, "POST", statuses, `{"name":"Review gate","category":"in_review","icon":"half","color":" AA00bb "}`, 201)
	statusID := id(status)
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), "DELETE FROM issue_status WHERE workspace_id=$1 AND id=$2", testWorkspaceID, statusID); err != nil {
			t.Error(err)
		}
	})
	if status["key"] != "review_gate" || status["color"] != "#aa00bb" || status["category"] != "in_progress" {
		t.Fatal("unexpected status normalization")
	}
	request(original, "PATCH", statuses+"/"+statusID, `{"description":"Complete review"}`, 200)
	request(direct, "PATCH", statuses+"/"+statusID, `{"icon":"three_quarters"}`, 200)
	request(direct, "PATCH", statuses+"/reorder", `{"category":"started","ids":["`+statusID+`"]}`, 200)
	compare("GET", statuses, "", 200)
	workflow := request(original, "POST", workflows, `{"name":"Check","steps":[{"status_key":"todo"},{"status_key":"review_gate"}]}`, 201)
	path := workflows + "/" + id(workflow)
	compare("GET", path, "", 200)
	compare("DELETE", statuses+"/"+statusID, "", 409)
	updated := request(direct, "PATCH", path, `{"name":"Review"}`, 200)
	if !reflect.DeepEqual(updated, compare("GET", path, "", 200)) {
		t.Error("workflow update differs from readback")
	}
	request(direct, "PUT", path+"/handoffs/todo", `{"handler":{"type":"member","id":"`+testUserID+`"},"instructions":" Check the release "}`, 200)
	compare("GET", path, "", 200)
	compare("POST", path+"/brief", `{"status_key":"todo","handler":{"type":"member","id":"`+testUserID+`"},"instructions":"Draft"}`, 200)
	switchPath := "/api/projects/" + projectID + "/workflow"
	compare("POST", switchPath, `{"workflow_id":"`+id(workflow)+`","dry_run":true}`, 200)
	request(direct, "POST", switchPath, `{"workflow_id":"`+id(workflow)+`"}`, 200)
	compare("GET", "/api/projects/"+projectID, "", 200)
	compare("DELETE", path, "", 409)
	request(original, "POST", switchPath, `{"workflow_id":null}`, 200)
	request(direct, "DELETE", path, "", 204)
	compare("GET", path, "", 404)
	created := request(direct, "POST", workflows, `{"name":"Validation","steps":[{"status_key":"todo"}]}`, 201)
	createdPath := workflows + "/" + id(created)
	if !reflect.DeepEqual(created, compare("GET", createdPath, "", 200)) {
		t.Error("workflow creation differs from readback")
	}
	request(original, "DELETE", createdPath, "", 204)
	request(direct, "DELETE", statuses+"/"+statusID, "", 200)
	compare("GET", statuses+"?include_archived=true", "", 200)
	compare("GET", workflows, "", 200)
}
