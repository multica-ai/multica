package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestWorkspaceDocsEnabled(t *testing.T) {
	cases := []struct {
		name     string
		settings json.RawMessage
		want     bool
	}{
		{name: "nil settings", settings: nil, want: true},
		{name: "empty object", settings: json.RawMessage(`{}`), want: true},
		{name: "malformed json", settings: json.RawMessage(`not-json`), want: true},
		{name: "other keys only", settings: json.RawMessage(`{"agent_git_identity_mode":"bot"}`), want: true},
		{name: "explicit true", settings: json.RawMessage(`{"docs_enabled":true}`), want: true},
		{name: "explicit false", settings: json.RawMessage(`{"docs_enabled":false}`), want: false},
		{name: "null value", settings: json.RawMessage(`{"docs_enabled":null}`), want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := workspaceDocsEnabled(tc.settings); got != tc.want {
				t.Fatalf("workspaceDocsEnabled(%s) = %v, want %v", string(tc.settings), got, tc.want)
			}
		})
	}
}

func TestValidateDocsEnabledSetting(t *testing.T) {
	if err := validateDocsEnabledSetting(map[string]any{}); err != nil {
		t.Fatalf("missing key: unexpected err: %v", err)
	}
	if err := validateDocsEnabledSetting(map[string]any{"docs_enabled": nil}); err != nil {
		t.Fatalf("nil value: unexpected err: %v", err)
	}
	if err := validateDocsEnabledSetting(map[string]any{"docs_enabled": true}); err != nil {
		t.Fatalf("true: unexpected err: %v", err)
	}
	if err := validateDocsEnabledSetting(map[string]any{"docs_enabled": false}); err != nil {
		t.Fatalf("false: unexpected err: %v", err)
	}
	if err := validateDocsEnabledSetting(map[string]any{"docs_enabled": "false"}); err == nil {
		t.Fatal("string value: expected validation error")
	}
	if err := validateDocsEnabledSetting(map[string]any{"docs_enabled": 1}); err == nil {
		t.Fatal("numeric value: expected validation error")
	}
}

func TestCreateWorkspaceDisablesDocsByDefaultAndToggleRoundTrip(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	slug := "docs-default-off-" + uuid.NewString()[:8]
	var created WorkspaceResponse
	testutil.Call(t, testHandler.CreateWorkspace, newRequest("POST", "/api/workspaces", map[string]any{
		"name": "Docs Default Off",
		"slug": slug,
	})).Want(http.StatusCreated).JSON(&created)
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, "DELETE FROM doc_version WHERE doc_id IN (SELECT id FROM doc WHERE workspace_id = $1)", created.ID)
		_, _ = testPool.Exec(ctx, "DELETE FROM doc_revision WHERE doc_id IN (SELECT id FROM doc WHERE workspace_id = $1)", created.ID)
		_, _ = testPool.Exec(ctx, "DELETE FROM doc_collab_state WHERE doc_id IN (SELECT id FROM doc WHERE workspace_id = $1)", created.ID)
		_, _ = testPool.Exec(ctx, "DELETE FROM doc WHERE workspace_id = $1", created.ID)
		_, _ = testPool.Exec(ctx, "DELETE FROM workspace_issue_status WHERE workspace_id = $1", created.ID)
		_, _ = testPool.Exec(ctx, "DELETE FROM member WHERE workspace_id = $1", created.ID)
		_, _ = testPool.Exec(ctx, "DELETE FROM workspace WHERE id = $1", created.ID)
	})

	settings, ok := created.Settings.(map[string]any)
	if !ok {
		t.Fatalf("expected settings map, got %T", created.Settings)
	}
	if got, ok := settings["docs_enabled"].(bool); !ok || got {
		t.Fatalf("new workspace docs_enabled = %v (%T), want false", settings["docs_enabled"], settings["docs_enabled"])
	}
	if got := settings["agent_git_identity_mode"]; got != AgentGitIdentityModeBot {
		t.Fatalf("new workspace agent_git_identity_mode = %v, want %q", got, AgentGitIdentityModeBot)
	}

	// Gate middleware blocks /api/docs on the newly created workspace.
	gatedList := testHandler.RequireDocsEnabled(http.HandlerFunc(testHandler.ListDocTree))
	gatedCreate := testHandler.RequireDocsEnabled(http.HandlerFunc(testHandler.CreateDoc))

	req := newRequest("GET", "/api/docs", nil)
	req.Header.Set("X-Workspace-ID", created.ID)
	rr := httptest.NewRecorder()
	gatedList.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("GET /api/docs on new workspace status = %d, want 403; body=%s", rr.Code, rr.Body.String())
	}
	var disabledBody map[string]string
	_ = json.Unmarshal(rr.Body.Bytes(), &disabledBody)
	if disabledBody["code"] != "docs_disabled" {
		t.Fatalf("expected error code docs_disabled, got %+v", disabledBody)
	}

	// Invalid type for docs_enabled is rejected with 400.
	badPatch := withURLParam(newRequest("PATCH", "/api/workspaces/"+created.ID, map[string]any{
		"settings": map[string]any{"docs_enabled": "yes"},
	}), "id", created.ID)
	testutil.Call(t, testHandler.UpdateWorkspace, badPatch).Want(http.StatusBadRequest)

	// Enabling Docs in Workspace Settings unlocks /api/docs.
	enableReq := withURLParam(newRequest("PATCH", "/api/workspaces/"+created.ID, map[string]any{
		"settings": map[string]any{"agent_git_identity_mode": "bot", "docs_enabled": true},
	}), "id", created.ID)
	testutil.Call(t, testHandler.UpdateWorkspace, enableReq).Want(http.StatusOK)

	createReq := newRequest("POST", "/api/docs", map[string]any{"title": "Handbook", "content": "Hello"})
	createReq.Header.Set("X-Workspace-ID", created.ID)
	createRR := httptest.NewRecorder()
	gatedCreate.ServeHTTP(createRR, createReq)
	if createRR.Code != http.StatusCreated {
		t.Fatalf("POST /api/docs after enabling status = %d, want 201; body=%s", createRR.Code, createRR.Body.String())
	}
	var createdDoc DocResponse
	if err := json.Unmarshal(createRR.Body.Bytes(), &createdDoc); err != nil {
		t.Fatalf("unmarshal created doc: %v", err)
	}

	// Turning Docs off again blocks requests without deleting existing docs.
	disableReq := withURLParam(newRequest("PATCH", "/api/workspaces/"+created.ID, map[string]any{
		"settings": map[string]any{"agent_git_identity_mode": "bot", "docs_enabled": false},
	}), "id", created.ID)
	testutil.Call(t, testHandler.UpdateWorkspace, disableReq).Want(http.StatusOK)

	blockedReq := newRequest("GET", "/api/docs", nil)
	blockedReq.Header.Set("X-Workspace-ID", created.ID)
	blockedRR := httptest.NewRecorder()
	gatedList.ServeHTTP(blockedRR, blockedReq)
	if blockedRR.Code != http.StatusForbidden {
		t.Fatalf("GET /api/docs after disabling status = %d, want 403", blockedRR.Code)
	}

	// Re-enabling Docs restores access to previously created docs.
	reEnableReq := withURLParam(newRequest("PATCH", "/api/workspaces/"+created.ID, map[string]any{
		"settings": map[string]any{"agent_git_identity_mode": "bot", "docs_enabled": true},
	}), "id", created.ID)
	testutil.Call(t, testHandler.UpdateWorkspace, reEnableReq).Want(http.StatusOK)

	restoredReq := newRequest("GET", "/api/docs", nil)
	restoredReq.Header.Set("X-Workspace-ID", created.ID)
	restoredRR := httptest.NewRecorder()
	gatedList.ServeHTTP(restoredRR, restoredReq)
	if restoredRR.Code != http.StatusOK {
		t.Fatalf("GET /api/docs after re-enabling status = %d, want 200", restoredRR.Code)
	}
	if !strings.Contains(restoredRR.Body.String(), createdDoc.ID) {
		t.Fatalf("expected existing doc %s to remain after toggle off/on; body=%s", createdDoc.ID, restoredRR.Body.String())
	}
}

func TestClaim_DocsEnabledRespectsWorkspaceSetting(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	fx := newSquadBriefingClaimFixture(t, ctx, "Docs disabled claim")

	if _, err := testPool.Exec(ctx,
		`UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) || '{"docs_enabled":false}'::jsonb WHERE id = $1`,
		testWorkspaceID,
	); err != nil {
		t.Fatalf("disable docs on workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(),
			`UPDATE workspace SET settings = COALESCE(settings, '{}'::jsonb) - 'docs_enabled' WHERE id = $1`,
			testWorkspaceID,
		)
	})

	enqueueClaimTask(t, ctx, fx, false /*isLeader*/, true /*withSquadID*/)
	_, _, _, raw := claimAgentInstructionsForTest(t, fx.RuntimeID)
	if strings.Contains(raw, `"docs_enabled":true`) {
		t.Fatalf("docs_enabled should be false/omitted when workspace disables docs, got: %s", raw)
	}
}
