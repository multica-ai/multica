package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/integrations/jira"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type mockJiraClient struct {
	account       jira.Account
	issues        map[string]jira.Issue
	searchResults []jira.Issue
	err           error
	calls         int
	lastJQL       string
}

func (m *mockJiraClient) ValidateCredentials(_ context.Context, _, _, _ string) (jira.Account, error) {
	m.calls++
	return m.account, m.err
}

func (m *mockJiraClient) GetIssue(_ context.Context, _, _, _, key string) (jira.Issue, error) {
	m.calls++
	if m.err != nil {
		return jira.Issue{}, m.err
	}
	if issue, ok := m.issues[key]; ok {
		return issue, nil
	}
	return jira.Issue{}, jira.ErrIssueNotFound
}

func (m *mockJiraClient) SearchIssues(_ context.Context, _, _, _, jql string, _ int) ([]jira.Issue, error) {
	m.calls++
	m.lastJQL = jql
	if m.err != nil {
		return nil, m.err
	}
	return m.searchResults, nil
}

func withJiraBox(t *testing.T) *secretbox.Box {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte("j"), 32))
	if err != nil {
		t.Fatalf("secretbox.New: %v", err)
	}
	prev := testHandler.JiraSecretBox
	prevClient := testHandler.JiraClient
	testHandler.JiraSecretBox = box
	t.Cleanup(func() {
		testHandler.JiraSecretBox = prev
		testHandler.JiraClient = prevClient
	})
	return box
}

func seedJiraConnection(t *testing.T, ctx context.Context, box *secretbox.Box, baseURL string) db.JiraConnection {
	t.Helper()
	sealedToken, err := box.Seal([]byte("api-token"))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	conn, err := testHandler.Queries.UpsertJiraConnection(ctx, db.UpsertJiraConnectionParams{
		WorkspaceID:       parseUUID(testWorkspaceID),
		BaseUrl:           baseURL,
		AccountEmail:      "ops@acme.test",
		ApiTokenEncrypted: base64.StdEncoding.EncodeToString(sealedToken),
		ConnectedByID:     parseUUID(testUserID),
	})
	if err != nil {
		t.Fatalf("UpsertJiraConnection: %v", err)
	}
	return conn
}

func cleanupJira(ctx context.Context) {
	testPool.Exec(ctx, `DELETE FROM activity_log WHERE issue_id IN (SELECT multica_issue_id FROM jira_issue_link WHERE workspace_id = $1)`, testWorkspaceID)
	testPool.Exec(ctx, `DELETE FROM issue WHERE id IN (SELECT multica_issue_id FROM jira_issue_link WHERE workspace_id = $1)`, testWorkspaceID)
	testPool.Exec(ctx, `DELETE FROM jira_issue_link WHERE workspace_id = $1`, testWorkspaceID)
	testPool.Exec(ctx, `DELETE FROM jira_connection WHERE workspace_id = $1`, testWorkspaceID)
}

func jiraSyncReq(wsID, connID string) *http.Request {
	req := httptest.NewRequest("POST", "/api/workspaces/"+wsID+"/jira/connections/"+connID+"/sync", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", wsID)
	rctx.URLParams.Add("connectionId", connID)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

func TestJiraConnect_RejectsMissingSecretBox(t *testing.T) {
	prev := testHandler.JiraSecretBox
	testHandler.JiraSecretBox = nil
	t.Cleanup(func() { testHandler.JiraSecretBox = prev })

	body := `{"base_url":"https://acme.atlassian.net","account_email":"a@b.c","api_token":"tok"}`
	req := httptest.NewRequest("POST", "/api/workspaces/"+testWorkspaceID+"/jira/connections", strings.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", testWorkspaceID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	testHandler.ConnectJira(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (%s)", w.Code, w.Body.String())
	}
}

func TestJiraConnect_DoesNotEchoToken(t *testing.T) {
	ctx := context.Background()
	box := withJiraBox(t)
	mock := &mockJiraClient{account: jira.Account{AccountID: "acc-1", DisplayName: "Ops"}}
	testHandler.JiraClient = mock
	t.Cleanup(func() { cleanupJira(ctx) })

	body := `{"base_url":"https://acme.atlassian.net/","account_email":"ops@acme.test","api_token":"super-secret-token","jql":"project = OPS"}`
	req := httptest.NewRequest("POST", "/api/workspaces/"+testWorkspaceID+"/jira/connections", strings.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", testWorkspaceID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	testHandler.ConnectJira(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
	raw := w.Body.String()
	if strings.Contains(raw, "super-secret-token") {
		t.Fatalf("response leaked api token: %s", raw)
	}
	var resp JiraConnectionResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.BaseURL != "https://acme.atlassian.net" {
		t.Errorf("base_url = %q", resp.BaseURL)
	}
	if resp.JQL != "project = OPS" {
		t.Errorf("jql = %q", resp.JQL)
	}
	_ = box
}

func TestJiraSync_PullCreatesAndUpdates(t *testing.T) {
	ctx := context.Background()
	box := withJiraBox(t)
	mock := &mockJiraClient{searchResults: []jira.Issue{
		{ID: "10001", Key: "PULL-1", Summary: "First pulled issue", Description: "details one", Status: "To Do"},
		{ID: "10002", Key: "PULL-2", Summary: "Second pulled issue", Status: "In Progress"},
	}}
	testHandler.JiraClient = mock
	conn := seedJiraConnection(t, ctx, box, "https://acme.atlassian.net")
	t.Cleanup(func() { cleanupJira(ctx) })

	fire := func() JiraSyncResponse {
		t.Helper()
		w := httptest.NewRecorder()
		testHandler.SyncJiraConnection(w, jiraSyncReq(testWorkspaceID, uuidToString(conn.ID)))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d (%s)", w.Code, w.Body.String())
		}
		var resp JiraSyncResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return resp
	}

	resp := fire()
	if resp.Created != 2 || resp.Updated != 0 || resp.Total != 2 {
		t.Errorf("first sync = %+v, want {2 0 2}", resp)
	}
	if mock.lastJQL != defaultJiraSyncJQL {
		t.Errorf("jql = %q, want default %q", mock.lastJQL, defaultJiraSyncJQL)
	}

	link, err := testHandler.Queries.GetJiraIssueLink(ctx, db.GetJiraIssueLinkParams{
		ConnectionID: conn.ID,
		JiraIssueKey: "PULL-1",
	})
	if err != nil {
		t.Fatalf("GetJiraIssueLink: %v", err)
	}
	issue, err := testHandler.Queries.GetIssue(ctx, link.MulticaIssueID)
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if issue.Title != "First pulled issue" || issue.Description.String != "details one" {
		t.Errorf("unexpected issue: title=%q description=%q", issue.Title, issue.Description.String)
	}
	if issue.OriginType.String != "jira" {
		t.Errorf("origin_type = %q, want jira", issue.OriginType.String)
	}
	meta := parseIssueMetadata(issue.Metadata)
	if meta["jira.key"] != "PULL-1" {
		t.Errorf("jira.key metadata = %#v", meta["jira.key"])
	}
	if meta["jira.url"] != "https://acme.atlassian.net/browse/PULL-1" {
		t.Errorf("jira.url metadata = %#v", meta["jira.url"])
	}
	if meta["jira.status"] != "To Do" {
		t.Errorf("jira.status metadata = %#v", meta["jira.status"])
	}

	mock.searchResults[0].Summary = "Renamed pulled issue"
	mock.searchResults[0].Status = "Done"
	resp = fire()
	if resp.Created != 0 || resp.Updated != 2 || resp.Total != 2 {
		t.Errorf("second sync = %+v, want {0 2 2}", resp)
	}
	issue, err = testHandler.Queries.GetIssue(ctx, link.MulticaIssueID)
	if err != nil {
		t.Fatalf("GetIssue after resync: %v", err)
	}
	if issue.Title != "Renamed pulled issue" {
		t.Errorf("title not synced, got %q", issue.Title)
	}
	meta = parseIssueMetadata(issue.Metadata)
	if meta["jira.status"] != "Done" {
		t.Errorf("jira.status after resync = %#v", meta["jira.status"])
	}
}

func TestJiraSync_UsesStoredJQL(t *testing.T) {
	ctx := context.Background()
	box := withJiraBox(t)
	mock := &mockJiraClient{}
	testHandler.JiraClient = mock
	conn := seedJiraConnection(t, ctx, box, "https://acme.atlassian.net")
	t.Cleanup(func() { cleanupJira(ctx) })
	if _, err := testPool.Exec(ctx, `UPDATE jira_connection SET jql = 'project = OPS ORDER BY updated DESC' WHERE id = $1`, uuidToString(conn.ID)); err != nil {
		t.Fatalf("set jql: %v", err)
	}

	w := httptest.NewRecorder()
	testHandler.SyncJiraConnection(w, jiraSyncReq(testWorkspaceID, uuidToString(conn.ID)))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d (%s)", w.Code, w.Body.String())
	}
	if mock.lastJQL != "project = OPS ORDER BY updated DESC" {
		t.Errorf("jql = %q, want the stored one", mock.lastJQL)
	}
}

func TestJiraSync_SearchErrors(t *testing.T) {
	ctx := context.Background()
	box := withJiraBox(t)
	conn := seedJiraConnection(t, ctx, box, "https://acme.atlassian.net")
	t.Cleanup(func() { cleanupJira(ctx) })

	cases := []struct {
		name string
		err  error
		want int
	}{
		{"unauthorized", jira.ErrUnauthorized, http.StatusBadRequest},
		{"bad jql", jira.ErrBadRequest, http.StatusBadRequest},
		{"unreachable", context.DeadlineExceeded, http.StatusBadGateway},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			testHandler.JiraClient = &mockJiraClient{err: tc.err}
			w := httptest.NewRecorder()
			testHandler.SyncJiraConnection(w, jiraSyncReq(testWorkspaceID, uuidToString(conn.ID)))
			if w.Code != tc.want {
				t.Errorf("status = %d, want %d (%s)", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

func TestJiraSync_WrongWorkspaceIs404(t *testing.T) {
	ctx := context.Background()
	box := withJiraBox(t)
	testHandler.JiraClient = &mockJiraClient{}
	conn := seedJiraConnection(t, ctx, box, "https://acme.atlassian.net")
	t.Cleanup(func() { cleanupJira(ctx) })

	w := httptest.NewRecorder()
	testHandler.SyncJiraConnection(w, jiraSyncReq("00000000-0000-0000-0000-000000000001", uuidToString(conn.ID)))
	if w.Code != http.StatusNotFound {
		t.Errorf("cross-workspace sync: status = %d, want 404", w.Code)
	}
}

func TestJiraSync_EmptySearchIsOk(t *testing.T) {
	ctx := context.Background()
	box := withJiraBox(t)
	testHandler.JiraClient = &mockJiraClient{searchResults: nil}
	conn := seedJiraConnection(t, ctx, box, "https://acme.atlassian.net")
	t.Cleanup(func() { cleanupJira(ctx) })

	w := httptest.NewRecorder()
	testHandler.SyncJiraConnection(w, jiraSyncReq(testWorkspaceID, uuidToString(conn.ID)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
	var resp JiraSyncResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Created != 0 || resp.Updated != 0 || resp.Total != 0 {
		t.Errorf("empty sync = %+v, want zeros", resp)
	}
	var n int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM jira_issue_link WHERE connection_id = $1`, uuidToString(conn.ID)).Scan(&n); err != nil {
		t.Fatalf("count links: %v", err)
	}
	if n != 0 {
		t.Errorf("links = %d, want 0 after empty sync", n)
	}
}

func TestJiraList_DoesNotLeakToken(t *testing.T) {
	ctx := context.Background()
	box := withJiraBox(t)
	testHandler.JiraClient = &mockJiraClient{}
	_ = seedJiraConnection(t, ctx, box, "https://acme.atlassian.net")
	t.Cleanup(func() { cleanupJira(ctx) })

	req := httptest.NewRequest("GET", "/api/workspaces/"+testWorkspaceID+"/jira/connections", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", testWorkspaceID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

	w := httptest.NewRecorder()
	testHandler.ListJiraConnections(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
	raw := w.Body.String()
	for _, leak := range []string{"api-token", "api_token", "ApiTokenEncrypted", "api_token_encrypted"} {
		if strings.Contains(raw, leak) {
			t.Fatalf("list leaked %q: %s", leak, raw)
		}
	}
	var payload struct {
		Connections []JiraConnectionResponse `json:"connections"`
		Configured  bool                     `json:"configured"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !payload.Configured || len(payload.Connections) != 1 {
		t.Fatalf("payload = %+v", payload)
	}
}
