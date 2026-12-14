package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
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
		"/api/issue-views", "/api/issue-views?scope_type=all", "/api/issue-views?scope_type=workspace",
		"/api/issue-views/" + viewID, "/api/issue-views/invalid", "/api/issue-views/" + uuid.NewString(),
		"/api/projects/private", "/api/projects/search", "/api/projects/search?q=Demo", "/api/projects/search?q=50%25", "/api/projects/search?q=Unicode+Demo", "/api/projects/search?q=Restricted", "/api/projects/search?q=Demo&offset=1",
		"/api/projects/" + projectID + "/activity", "/api/projects/" + projectID + "/activity?limit=1",
		"/api/projects/" + projectID + "/activity?before=invalid", "/api/projects/" + hiddenID + "/activity",
		"/api/projects/" + projectID + "/subscription", "/api/projects/" + hiddenID + "/subscription",
		"/api/projects/" + projectID + "/resources", "/api/projects/" + hiddenID + "/resources",
		"/api/dashboard/usage/daily", "/api/dashboard/usage/by-agent", "/api/dashboard/usage/by-squad",
		"/api/projects", "/api/projects?status=planned&priority=none&limit=1&offset=1", "/api/projects?sort=invalid",
		"/api/projects/" + projectID, "/api/projects/" + uuid.NewString(), "/api/projects/invalid",
		"/api/projects/" + hiddenID, "/api/projects/" + projectID + "/members", "/api/projects/" + hiddenID + "/members",
		"/api/workspaces/" + testWorkspaceID + "/members", "/api/notification-preferences",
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
