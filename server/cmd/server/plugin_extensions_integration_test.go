package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/service"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/plugincontract"
)

const extensionPluginManifest = `{
  "manifest_version": 1,
  "key": "ai.multica.extensions.it",
  "name": "Extensions Integration",
  "version": "1.0.0",
  "author": {"name": "multica"},
  "scopes": ["issues:read", "tasks:read", "tasks:write", "agents:read", "members:read", "data:read", "data:write"],
  "contributes": {
    "surfaces": [{"key": "main", "type": "page", "name": "QA Suite", "entry": "ui/main.js", "platforms": ["web", "desktop"]}],
    "entities": [
      {
        "key": "test_case",
        "name": "Test Case",
        "fields": [
          {"key": "title", "type": "string", "required": true, "index": true},
          {"key": "status", "type": "string", "required": true, "index": true},
          {"key": "issue_id", "type": "reference", "ref_type": "issue", "index": true},
          {"key": "owner", "type": "reference", "ref_type": "member"}
          %s
        ]
      }
    ],
    "agents": [{"key": "triage", "name": "QA Triage", "instructions": "Triage bugs and test cases."}]
  }
}`

func extensionManifest(extraFields string) string {
	return strings.Replace(extensionPluginManifest, "%s", strings.TrimSpace(extraFields), 1)
}

func TestPluginExtensionsLifecycle(t *testing.T) {
	if testPool == nil {
		t.Skip("database not configured")
	}
	ctx := context.Background()
	f := dbfx.New(testPool, testWorkspaceID, testUserID)
	workspaceID := f.Workspace(t, "Plugin extensions", "plugin-extensions-"+uuid.NewString())
	f.WorkspaceID = workspaceID
	f.Member(t, workspaceID, f.UserID, "owner")
	runtimeID := f.Runtime(t, "Plugin extensions")
	f.Agent(t, "Plugin extensions", runtimeID)
	issueID := f.Issue(t, "Extensions issue")

	otherWorkspaceID := f.Workspace(t, "Plugin extensions other", "plugin-extensions-other-"+uuid.NewString())
	f.Member(t, otherWorkspaceID, f.UserID, "owner")
	f.WorkspaceID = otherWorkspaceID
	otherIssueID := f.Issue(t, "Foreign issue")
	f.WorkspaceID = workspaceID

	t.Setenv("MULTICA_PLUGIN_SECRET_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	t.Setenv("MULTICA_PLUGIN_SURFACE_ORIGIN", "https://plugin-content.example.test")
	flags := featureflag.NewStaticProvider()
	flags.Set(featureflags.PluginsV1, featureflag.Rule{Default: true})
	router, h := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil,
		RouterOptions{FeatureFlags: featureflag.NewService(flags)})
	h.PluginService.LocalDir = t.TempDir()
	dir := filepath.Join(h.PluginService.LocalDir, "extensions")
	if err := os.MkdirAll(filepath.Join(dir, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeManifest := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, plugincontract.ManifestFilename), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeManifest(extensionManifest(""))
	if err := os.WriteFile(filepath.Join(dir, "ui", "main.js"), []byte("window.__multica_plugin_surface = true;"), 0o644); err != nil {
		t.Fatal(err)
	}

	workspaceUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	userUUID, err := util.ParseUUID(f.UserID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Queries.DeleteWorkspacePluginData(context.Background(), workspaceUUID); err != nil {
			t.Errorf("clean up plugin data: %v", err)
		}
	})

	published, err := h.PluginService.PublishLocalBundle(ctx, workspaceUUID, userUUID, "extensions")
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	grantedScopes := []string{
		"issues:read", "tasks:read", "tasks:write", "agents:read", "members:read", "data:read", "data:write",
	}
	installed, err := h.PluginService.InstallPlugin(ctx, workspaceUUID, userUUID, published.Versions[0].ID, grantedScopes)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	token, err := h.PluginService.IssueInstallToken(ctx, installed.ID)
	if err != nil {
		t.Fatalf("issue install token: %v", err)
	}
	caller, err := h.PluginService.AuthorizePluginAction(ctx, util.UUIDToString(installed.ID), userUUID, plugincontract.ScopeDataWrite)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	agentSystemKey := plugincontract.PluginAgentSystemKey("ai.multica.extensions.it", "triage")

	// Installation created the isolated physical table, schema row, and agent.
	var tableName string
	if err := testPool.QueryRow(ctx, `SELECT table_name FROM plugin_entity_schema WHERE installation_id = $1 AND entity_key = 'test_case'`, installed.ID).Scan(&tableName); err != nil {
		t.Fatalf("load entity schema: %v", err)
	}
	if !strings.HasPrefix(tableName, "plugin_data_") {
		t.Fatalf("unexpected table name %q", tableName)
	}
	var count int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent WHERE workspace_id = $1 AND system_key = $2`,
		workspaceUUID, agentSystemKey).Scan(&count); err != nil {
		t.Fatalf("count plugin agents: %v", err)
	}
	if count != 1 {
		t.Fatalf("plugin agent count = %d, want 1", count)
	}

	// Create, get, filter, and patch a record with valid references.
	created, err := h.PluginService.CreatePluginEntityRecord(ctx, caller, "test_case", map[string]any{
		"title":    "Login flow",
		"status":   "draft",
		"issue_id": issueID,
		"owner":    f.UserID,
	})
	if err != nil {
		t.Fatalf("create record: %v", err)
	}
	recordID, _ := created["id"].(string)
	if recordID == "" {
		t.Fatalf("created record has no id: %+v", created)
	}
	got, err := h.PluginService.GetPluginEntityRecord(ctx, caller, "test_case", recordID)
	if err != nil || got["title"] != "Login flow" {
		t.Fatalf("get record = %+v, err = %v", got, err)
	}
	list, err := h.PluginService.ListPluginEntityRecords(ctx, caller, "test_case", map[string]string{"status": "draft"}, "", 0)
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("filtered list = %+v, err = %v", list, err)
	}
	patched, err := h.PluginService.PatchPluginEntityRecord(ctx, caller, "test_case", recordID, map[string]any{"status": "ready"})
	if err != nil || patched["status"] != "ready" {
		t.Fatalf("patch record = %+v, err = %v", patched, err)
	}

	// Reference fields must name a core row in the same workspace (Q18).
	if _, err := h.PluginService.CreatePluginEntityRecord(ctx, caller, "test_case", map[string]any{
		"title": "Cross-workspace", "status": "draft", "issue_id": otherIssueID,
	}); err == nil {
		t.Fatal("cross-workspace issue reference was accepted")
	}
	if _, err := h.PluginService.CreatePluginEntityRecord(ctx, caller, "test_case", map[string]any{
		"title": "Unknown field", "status": "draft", "issue_id": issueID, "sql": "DROP TABLE issue",
	}); err == nil {
		t.Fatal("unknown entity field was accepted")
	}

	// The Action API enforces the same scopes on the HTTP path.
	bridgeServer := httptest.NewServer(router)
	defer bridgeServer.Close()
	req, err := http.NewRequest(http.MethodGet, bridgeServer.URL+"/v1/data/test_case?status=ready", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/data/test_case status = %d", response.StatusCode)
	}
	var body service.PluginEntityList
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil || len(body.Items) != 1 {
		t.Fatalf("Action API body = %+v, err = %v", body, err)
	}

	// Backward-compatible upgrade: add a nullable field, keep existing rows.
	writeManifest(extensionManifest(`, {"key": "notes", "type": "string", "index": true}`))
	upgraded, err := h.PluginService.PublishLocalBundle(ctx, workspaceUUID, userUUID, "extensions")
	if err != nil {
		t.Fatalf("publish upgrade: %v", err)
	}
	if _, err := h.PluginService.InstallPlugin(ctx, workspaceUUID, userUUID, upgraded.Versions[0].ID, grantedScopes); err != nil {
		t.Fatalf("compatible upgrade: %v", err)
	}
	if _, err := h.PluginService.GetPluginEntityRecord(ctx, caller, "test_case", recordID); err != nil {
		t.Fatalf("record lost after compatible upgrade: %v", err)
	}

	// Breaking upgrade: remove a declared field; the installation must refuse.
	breaking := strings.Replace(extensionManifest(""),
		",\n          {\"key\": \"owner\", \"type\": \"reference\", \"ref_type\": \"member\"}", "", 1)
	if strings.Contains(breaking, `"owner"`) {
		t.Fatalf("breaking manifest still contains owner field")
	}
	writeManifest(breaking)
	broken, err := h.PluginService.PublishLocalBundle(ctx, workspaceUUID, userUUID, "extensions")
	if err != nil {
		t.Fatalf("publish breaking: %v", err)
	}
	if _, err := h.PluginService.InstallPlugin(ctx, workspaceUUID, userUUID, broken.Versions[0].ID, grantedScopes); err == nil {
		t.Fatal("breaking upgrade was accepted")
	}

	// Disable archives the plugin agent; uninstall drops the entity table and
	// leaves the archived agent in place so historical tasks stay valid.
	if _, err := h.PluginService.SetEnabled(ctx, installed, false); err != nil {
		t.Fatalf("disable plugin: %v", err)
	}
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent WHERE workspace_id = $1 AND system_key = $2 AND archived_at IS NOT NULL`,
		workspaceUUID, agentSystemKey).Scan(&count); err != nil {
		t.Fatalf("count archived plugin agents: %v", err)
	}
	if count != 1 {
		t.Fatalf("archived plugin agent count = %d, want 1", count)
	}
	if err := h.PluginService.Uninstall(ctx, installed); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	var remaining int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM plugin_entity_schema WHERE installation_id = $1`, installed.ID).Scan(&remaining); err != nil {
		t.Fatalf("count schema rows: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("schema rows left after uninstall = %d", remaining)
	}
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = current_schema() AND tablename = $1`, tableName).Scan(&remaining); err != nil {
		t.Fatalf("check entity table: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("entity table %q still exists after uninstall", tableName)
	}
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent WHERE workspace_id = $1 AND system_key = $2`,
		workspaceUUID, agentSystemKey).Scan(&count); err != nil {
		t.Fatalf("count plugin agents after uninstall: %v", err)
	}
	if count != 1 {
		t.Fatalf("plugin agent was deleted on uninstall (count = %d), want archived in place", count)
	}
}

func TestQASuiteExampleInstallAndUse(t *testing.T) {
	if testPool == nil {
		t.Skip("database not configured")
	}
	examplesDir, err := filepath.Abs(filepath.Join("..", "..", "..", "examples", "plugins"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(examplesDir, "qa-suite", plugincontract.ManifestFilename)); err != nil {
		t.Fatalf("qa-suite example not found at %s: %v", examplesDir, err)
	}
	ctx := context.Background()
	f := dbfx.New(testPool, testWorkspaceID, testUserID)
	workspaceID := f.Workspace(t, "QA Suite example", "qa-suite-example-"+uuid.NewString())
	f.WorkspaceID = workspaceID
	f.Member(t, workspaceID, f.UserID, "owner")
	runtimeID := f.Runtime(t, "QA Suite runtime")
	f.Agent(t, "QA Suite host", runtimeID)
	issueID := f.Issue(t, "QA Suite issue")

	t.Setenv("MULTICA_PLUGIN_SECRET_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	t.Setenv("MULTICA_PLUGIN_SURFACE_ORIGIN", "https://plugin-content.example.test")
	flags := featureflag.NewStaticProvider()
	flags.Set(featureflags.PluginsV1, featureflag.Rule{Default: true})
	_, h := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil,
		RouterOptions{FeatureFlags: featureflag.NewService(flags)})
	h.PluginService.LocalDir = examplesDir
	workspaceUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	userUUID, err := util.ParseUUID(f.UserID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Queries.DeleteWorkspacePluginData(context.Background(), workspaceUUID); err != nil {
			t.Errorf("clean up plugin data: %v", err)
		}
	})

	published, err := h.PluginService.PublishLocalBundle(ctx, workspaceUUID, userUUID, "qa-suite")
	if err != nil {
		t.Fatalf("publish qa-suite: %v", err)
	}
	scopes := []string{
		"issues:read", "tasks:read", "tasks:write", "agents:read", "members:read", "data:read", "data:write",
	}
	installed, err := h.PluginService.InstallPlugin(ctx, workspaceUUID, userUUID, published.Versions[0].ID, scopes)
	if err != nil {
		t.Fatalf("install qa-suite: %v", err)
	}
	caller, err := h.PluginService.AuthorizePluginAction(ctx, util.UUIDToString(installed.ID), userUUID, plugincontract.ScopeDataWrite)
	if err != nil {
		t.Fatalf("authorize qa-suite: %v", err)
	}

	var schemaCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM plugin_entity_schema WHERE installation_id = $1`, installed.ID).Scan(&schemaCount); err != nil {
		t.Fatal(err)
	}
	if schemaCount != 2 {
		t.Fatalf("qa-suite entity schema count = %d, want 2", schemaCount)
	}
	var agentCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent WHERE workspace_id = $1 AND system_key = $2`,
		workspaceUUID, plugincontract.PluginAgentSystemKey("ai.multica.qa-suite", "triage")).Scan(&agentCount); err != nil {
		t.Fatal(err)
	}
	if agentCount != 1 {
		t.Fatalf("qa-suite agent count = %d, want 1", agentCount)
	}

	testCase, err := h.PluginService.CreatePluginEntityRecord(ctx, caller, "test_case", map[string]any{
		"title":    "Verify login redirect",
		"status":   "draft",
		"owner":    f.UserID,
		"issue_id": issueID,
		"steps":    "Open /login, sign in, check redirect.",
	})
	if err != nil {
		t.Fatalf("create test case: %v", err)
	}
	bug, err := h.PluginService.CreatePluginEntityRecord(ctx, caller, "bug", map[string]any{
		"title":    "Redirect loops on Safari",
		"severity": "high",
		"status":   "open",
		"assignee": f.UserID,
		"issue_id": issueID,
	})
	if err != nil {
		t.Fatalf("create bug: %v", err)
	}
	if testCase["id"] == "" || bug["id"] == "" {
		t.Fatalf("missing record ids: test_case=%+v bug=%+v", testCase, bug)
	}
	if err := h.PluginService.Uninstall(ctx, installed); err != nil {
		t.Fatalf("uninstall qa-suite: %v", err)
	}
}
