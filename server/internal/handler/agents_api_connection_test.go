package handler

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestManagedCloudSettingsReadProviderToken(t *testing.T) {
	for _, tc := range []struct{ raw, agents, qoder string }{
		{`{"qoder_token":"qca"}`, "", "qca"},
		{`{"token":"api"}`, "api", ""},
		{`{"token":"api","qoder_token":"qca"}`, "api", "qca"},
		{`{"token":null,"qoder_token":"qca"}`, "", "qca"},
	} {
		for provider, want := range map[string]string{agentsAPIProviderID: tc.agents, qoderProviderID: tc.qoder} {
			var cfg managedCloudSettings
			if err := managedCloudProviders[provider].decodeSettings([]byte(tc.raw), &cfg); err != nil || cfg.Token != want {
				t.Fatalf("incorrect persisted credential for %s", provider)
			}
		}
	}
}

func TestAgentsAPIConnectionReadsCurrentProductName(t *testing.T) {
	for _, tt := range []struct{ saved, want string }{
		{"Apsara Agents API", "ContextDB Agents API"},
		{"Agents API", "ContextDB Agents API"},
		{"ContextDB Agents API", "ContextDB Agents API"},
		{"Custom connection", "Custom connection"},
	} {
		t.Run(tt.saved, func(t *testing.T) {
			raw, err := json.Marshal(managedCloudSettings{Name: tt.saved})
			if err != nil {
				t.Fatal(err)
			}
			var config managedCloudSettings
			if err := agentsAPIProvider.decodeSettings(raw, &config); err != nil {
				t.Fatal(err)
			}
			if config.Name != tt.want {
				t.Fatalf("connection name = %q, want %q", config.Name, tt.want)
			}
		})
	}
}

func savedManagedCloudFields(t *testing.T, provider string) map[string]json.RawMessage {
	t.Helper()
	var encrypted string
	dbfx.QueryRow(t, `SELECT config_encrypted FROM cloud_agent_connection WHERE provider=$1 AND workspace_id=$2`, provider, testWorkspaceID).Scan(&encrypted)
	raw, err := testHandler.openVCSSecret(encrypted)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		t.Fatal(err)
	}
	return fields
}

func TestAgentsAPIConnectionKeepsCredentialsScopedToURLAndProvider(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1)`, testWorkspaceID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID)
	})
	body := map[string]any{
		"name": "Agents API", "base_url": "https://agents.example.test",
		"token": "agents-api-test-secret",
	}
	save := testHandler.SaveAgentsAPIConnection
	var view managedCloudSettingsView
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", body, "")).Want(200).JSON(&view)
	raw, _ := json.Marshal(view)
	if view.BaseURL != "https://agents.example.test/v1/agents-api" || !view.HasToken ||
		view.PassTokenViaEnvironment ||
		strings.Contains(string(raw), "agents-api-test-secret") {
		t.Fatalf("unexpected public connection view: %+v", view)
	}
	ctx := context.Background()
	cfg, _, _, _, err := testHandler.readManagedCloudSettings(ctx, "agents_api", testWorkspaceID)
	if err != nil || !strings.HasPrefix(cfg.MulticaToken, "mdt_") ||
		cfg.Token != "agents-api-test-secret" || cfg.PassTokenViaEnvironment {
		t.Fatal("managed credentials not stored")
	}
	stored := savedManagedCloudFields(t, agentsAPIProviderID)
	if string(stored["token"]) != `"agents-api-test-secret"` || stored["qoder_token"] != nil {
		t.Fatal("Agents API did not save its canonical token field")
	}
	// A foreign field must not be accepted even when there is already a usable saved token.
	body["qoder_token"] = "foreign"
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", body, "")).Want(400)
	delete(body, "qoder_token")
	body["token"] = ""
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", body, "")).Want(200)
	// Seed a record containing only another provider's credential.
	stored["qoder_token"] = stored["token"]
	delete(stored, "token")
	legacy, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := testHandler.sealVCSSecret(string(legacy))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE cloud_agent_connection SET config_encrypted=$2 WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID, encrypted); err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, testHandler.GetAgentsAPIConnection, vcsHandlerRequest("GET", "/agents-api", nil, "")).Want(200).JSON(&view)
	if view.HasToken {
		t.Fatal("foreign credential reported as an Agents API token")
	}
	testutil.Call(t, testHandler.ListAgentsAPIAgents, vcsHandlerRequest("GET", "/agents-api/agents", nil, "")).Want(409)
	var qoderView managedCloudSettingsView
	testutil.Call(t, testHandler.GetQoderConnection, vcsHandlerRequest("GET", "/qoder", nil, "")).Want(200).JSON(&qoderView)
	if qoderView.BaseURL == view.BaseURL {
		t.Fatal("Agents API connection leaked into Qoder")
	}
	body["token"] = ""
	body["base_url"] = "https://other.example.test"
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", body, "")).Want(400)
	testutil.Call(t, testHandler.ListAgentsAPIEnvironments, vcsHandlerRequest("GET", "/agents-api/environments", nil, "")).Want(409)
	testutil.Call(t, testHandler.StopAgentsAPIConnection, vcsHandlerRequest("POST", "/agents-api/stop", nil, "")).Want(200)
	body["base_url"] = view.BaseURL
	body["pass_token_via_environment"] = true
	testutil.Call(t, testHandler.ResumeAgentsAPIConnection, vcsHandlerRequest("POST", "/agents-api/resume", body, "")).Want(400)
	body["token"] = "agents-api-test-secret"
	testutil.Call(t, testHandler.ResumeAgentsAPIConnection, vcsHandlerRequest("POST", "/agents-api/resume", body, "")).Want(200).JSON(&view)
	stored = savedManagedCloudFields(t, agentsAPIProviderID)
	if string(stored["token"]) != `"agents-api-test-secret"` || stored["qoder_token"] != nil {
		t.Fatal("resuming with an explicit token did not persist the Agents API credential")
	}
	if !view.PassTokenViaEnvironment {
		t.Fatal("token environment injection was not saved")
	}
	cfg, _, _, _, err = testHandler.readManagedCloudSettings(ctx, "agents_api", testWorkspaceID)
	if err != nil || !cfg.PassTokenViaEnvironment {
		t.Fatal("token environment injection was not persisted")
	}
	testutil.Call(t, testHandler.DisconnectAgentsAPIConnection, vcsHandlerRequest("DELETE", "/agents-api",
		map[string]any{"expected_active_agent_ids": []string{}}, "")).Want(200).JSON(&view)
	if view.Configured {
		t.Fatal("connection survived disconnect")
	}
}

func TestAgentsAPIDisconnectPreservesQoderConnection(t *testing.T) {
	withVCSBox(t)
	ctx := context.Background()
	for _, provider := range []string{"qoder_cloud", "agents_api"} {
		t.Cleanup(func() {
			_, _ = testPool.Exec(ctx, `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1)`, testWorkspaceID, provider)
			_, _ = testPool.Exec(ctx, `DELETE FROM cloud_agent_connection WHERE provider=$2 AND workspace_id=$1`, testWorkspaceID, provider)
		})
	}
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", map[string]any{
		"name": "QCA", "base_url": qoderAPIURL, "environment_id": "env_qoder", "qoder_token": "qoder-secret",
	}, "")).Want(200)
	before, enabled, _, _, err := testHandler.readManagedCloudSettings(ctx, "qoder_cloud", testWorkspaceID)
	if err != nil || !enabled || before.MulticaToken == "" {
		t.Fatal("missing Qoder connection")
	}
	testutil.Call(t, testHandler.SaveAgentsAPIConnection, vcsHandlerRequest("PUT", "/agents-api", map[string]any{
		"name": "Agents API", "base_url": "https://agents.example.test", "environment_id": "env_api", "token": "api-secret",
	}, "")).Want(200)
	testutil.Call(t, testHandler.DisconnectAgentsAPIConnection, vcsHandlerRequest("DELETE", "/agents-api", nil, "")).Want(200)
	after, enabled, _, _, err := testHandler.readManagedCloudSettings(ctx, "qoder_cloud", testWorkspaceID)
	if err != nil || !enabled || after.MulticaToken != before.MulticaToken || after.Token != "qoder-secret" || after.EnvironmentID != "env_qoder" {
		t.Fatal("disconnect disturbed the other provider's connection")
	}
}

func TestAgentsAPIBindingWritesCanonicalID(t *testing.T) {
	runtime := dbfx.Runtime(t, "Agents API binding", testutil.Cols{"provider": agentsAPIProviderID})
	var created AgentResponse
	testutil.Call(t, testHandler.CreateAgent, newRequest("POST", "/api/agents", map[string]any{
		"name": "api binding test", "runtime_id": runtime, "runtime_config": map[string]any{"qoder_agent_id": "agent_old", "extra": true},
	})).Want(400)
	testutil.Call(t, testHandler.CreateAgent, newRequest("POST", "/api/agents", map[string]any{
		"name": "api binding test", "runtime_id": runtime, "runtime_config": map[string]any{"agent_id": "agent_api", "environment_id": "env_a", "extra": true},
	})).Want(201).JSON(&created)
	dbfx.Cleanup(t, `DELETE FROM agent WHERE id=$1`, created.ID)
	check := func(id string) {
		t.Helper()
		var matches bool
		dbfx.QueryRow(t, `SELECT runtime_config->>'agent_id'=$2 AND NOT (runtime_config ? 'qoder_agent_id') AND runtime_config->>'extra'='true' FROM agent WHERE id=$1`, created.ID, id).Scan(&matches)
		if !matches {
			t.Fatal("incorrect stored agent binding")
		}
	}
	check("agent_api")
	testutil.Call(t, testHandler.UpdateAgent, withURLParam(newRequest("PUT", "/api/agents/"+created.ID, map[string]any{
		"runtime_config": map[string]any{"qoder_agent_id": "agent_old"},
	}), "id", created.ID)).Want(400)
	check("agent_api")
	testutil.Call(t, testHandler.UpdateAgent, withURLParam(newRequest("PUT", "/api/agents/"+created.ID, map[string]any{
		"runtime_config": map[string]any{"agent_id": "agent_new", "environment_id": "env_b", "extra": true},
	}), "id", created.ID)).Want(200)
	check("agent_new")
}

func TestAgentsAPILimitsOnly(t *testing.T) {
	previous := managedCloudSettings{
		Name: "Agents API", BaseURL: "https://agents.example.test/api/v1/cloud",
		Token: "api-token", MulticaToken: "old-multica-token",
		MaxConcurrency: 3, RunTimeoutMinutes: 60,
		AgentsAPICleanup: []agentsAPICleanupSession{{SessionID: "sess_old"}},
	}
	next := previous
	next.MaxConcurrency = 5
	next.RunTimeoutMinutes = 90
	next.MulticaToken = "new-runtime-token"
	next.AgentsAPICleanup = nil
	if !agentsAPILimitsOnly(previous, next) {
		t.Fatal("runtime-managed fields or limits blocked an execution settings save")
	}
	next.BaseURL = "https://other.example.test/api/v1/cloud"
	if agentsAPILimitsOnly(previous, next) {
		t.Fatal("connection edit was misclassified as an execution settings save")
	}
	next = previous
	next.Token = "rotated-token"
	if agentsAPILimitsOnly(previous, next) {
		t.Fatal("credential rotation was misclassified as an execution settings save")
	}
	next = previous
	next.PassTokenViaEnvironment = !previous.PassTokenViaEnvironment
	if agentsAPILimitsOnly(previous, next) {
		t.Fatal("session environment change was misclassified as an execution settings save")
	}
}

func TestAgentsAPIConnectionChangesPreservePendingCleanup(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1)`, testWorkspaceID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID)
	})
	save := testHandler.SaveAgentsAPIConnection
	body := map[string]any{
		"name": "Agents API", "base_url": "https://old.example.test",
		"environment_id": "env_old", "token": "old-api-secret",
	}
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", body, "")).Want(200)
	journal, err := testHandler.sealVCSSecret(`{"binding":"old","cleanup":["sess_old"],"runs":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE cloud_agent_connection SET journal_encrypted=$2 WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID, journal); err != nil {
		t.Fatal(err)
	}
	body["base_url"], body["environment_id"], body["token"] = "https://new.example.test", "env_new", "new-api-secret"
	var view managedCloudSettingsView
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", body, "")).Want(200).JSON(&view)
	body["name"], body["token"] = "Renamed", ""
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", body, "")).Want(200).JSON(&view)

	cfg, _, _, _, err := testHandler.readManagedCloudSettings(ctx, "agents_api", testWorkspaceID)
	if err != nil || cfg.BaseURL != "https://new.example.test/v1/agents-api" || cfg.Token != "new-api-secret" {
		t.Fatal("current connection was not updated")
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Cleanup []struct {
			URL       string `json:"base_url"`
			Token     string `json:"token"`
			SessionID string `json:"session_id"`
		} `json:"agents_api_cleanup"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Cleanup) != 1 || stored.Cleanup[0].URL != "https://old.example.test/v1/agents-api" ||
		stored.Cleanup[0].Token != "old-api-secret" || stored.Cleanup[0].SessionID != "sess_old" {
		t.Fatal("old cleanup identity was lost or duplicated")
	}
	public, _ := json.Marshal(view)
	if strings.Contains(string(public), "old-api-secret") || strings.Contains(string(public), "new-api-secret") {
		t.Fatal("cleanup credentials leaked")
	}
	var encrypted, remaining string
	dbfx.QueryRow(t, `SELECT config_encrypted,journal_encrypted FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID).Scan(&encrypted, &remaining)
	if remaining != "" || strings.Contains(encrypted, "old-api-secret") {
		t.Fatal("old journal was not retired into encrypted configuration")
	}
	journal, err = testHandler.sealVCSSecret(`{"binding":"new","runs":[{"task_id":"pending","phase":"prepared"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE cloud_agent_connection SET journal_encrypted=$2 WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID, journal); err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", body, "")).Want(409)
}

func TestAgentsAPILimitsCanChangeWhileSynchronizing(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1)`, testWorkspaceID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID)
	})
	save := testHandler.SaveAgentsAPIConnection
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", map[string]any{
		"name": "Agents API", "base_url": "https://agents.example.test",
		"token": "agents-api-test-secret",
	}, "")).Want(200)
	ctx := context.Background()
	limitsBody := map[string]any{
		"name": "Agents API", "base_url": "https://agents.example.test/v1/agents-api",
		"token":           "",
		"max_concurrency": 5, "run_timeout_minutes": 90,
	}
	inspect := vcsHandlerRequest("PUT", "/agents-api", limitsBody, "")
	input, limitsSubmitted, ok := testHandler.managedCloudInput("agents_api", httptest.NewRecorder(), inspect, testWorkspaceID)
	if !ok || !limitsSubmitted {
		t.Fatal("execution limits were not recognized in the request")
	}
	stored, _, _, _, err := testHandler.readManagedCloudSettings(ctx, "agents_api", testWorkspaceID)
	if err != nil || !agentsAPILimitsOnly(stored, input) {
		t.Fatal("limits request was not recognized as configuration-compatible")
	}

	var revision int64
	var tokenID, originalJournal string
	dbfx.QueryRow(t, `SELECT revision,token_id::text,journal_encrypted FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID).Scan(&revision, &tokenID, &originalJournal)
	journal, err := testHandler.sealVCSSecret(`{"binding":"busy","runs":[{"task_id":"task-busy","phase":"running"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE cloud_agent_connection SET busy_until=$2,journal_encrypted=$3 WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID, time.Now().Add(time.Minute), journal); err != nil {
		t.Fatal(err)
	}

	var view managedCloudSettingsView
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", limitsBody, "")).Want(200).JSON(&view)
	if view.MaxConcurrency != 5 || view.RunTimeoutMinutes != 90 {
		t.Fatalf("limits were not saved: %+v", view)
	}

	var savedRevision int64
	var savedTokenID, savedJournal string
	dbfx.QueryRow(t, `SELECT revision,token_id::text,journal_encrypted FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID).Scan(&savedRevision, &savedTokenID, &savedJournal)
	if savedRevision != revision || savedTokenID != tokenID || savedJournal != journal {
		t.Fatal("saving limits restarted the connection or disturbed the active journal")
	}
	cfg, _, _, _, err := testHandler.readManagedCloudSettings(ctx, "agents_api", testWorkspaceID)
	if err != nil || cfg.Token != "agents-api-test-secret" || cfg.MaxConcurrency != 5 || cfg.RunTimeoutMinutes != 90 {
		t.Fatal("limits save changed credentials or did not persist limits")
	}
}

func TestRecoverAgentsAPILeaderTokenRequiresLiveGrant(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ws := dbfx.Workspace(t, "Recovery", "recover-"+uuid.NewString())
	f := testutil.New(testPool, ws, dbfx.UserID)
	runtime := f.Runtime(t, "runtime", testutil.Cols{"provider": agentsAPIProviderID, "daemon_id": managedDaemonID(agentsAPIProviderID, ws)})
	agent := f.Agent(t, "leader", runtime)
	squad := f.Squad(t, "squad", agent)
	issue := f.Issue(t, "issue")
	task := f.Task(t, agent, testutil.Cols{"runtime_id": runtime, "squad_id": squad, "is_leader_task": true, "status": "running", "issue_id": issue})
	f.InsertNoID(t, "cloud_agent_connection", testutil.Cols{"workspace_id": ws, "provider": agentsAPIProviderID, "owner_id": f.UserID, "token_id": uuid.NewString(), "config_encrypted": "fixture"}, "workspace_id=$1", ws)
	recover := func(w string, rev int64, iss string, want bool) {
		t.Helper()
		token, err := testHandler.recoverAgentsAPILeaderToken(context.Background(), w, rev, runtime, task, iss)
		if err != nil || (token != "") != want {
			t.Fatalf("expected grant %t, err=%v", want, err)
		}
	}
	recover(ws, 1, issue, false)
	f.Insert(t, "task_token", testutil.Cols{"workspace_id": ws, "user_id": f.UserID, "agent_id": agent, "task_id": task, "token_hash": uuid.NewString(), "expires_at": testutil.Raw("now()+interval '1 hour'")})
	t.Cleanup(func() { testPool.Exec(context.Background(), "DELETE FROM task_token WHERE task_id=$1", task) })
	recover(ws, 1, issue, true)
	recover(ws, 2, issue, false)
	recover(ws, 1, uuid.NewString(), false)
	recover(uuid.NewString(), 1, issue, false)
	f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task)
	recover(ws, 1, issue, false)
}

func TestAgentsAPIProviderCapAllowsThousand(t *testing.T) {
	if agentsAPIProvider.maxConcurrency != 1000 {
		t.Fatalf("handler concurrency cap = %d, want 1000", agentsAPIProvider.maxConcurrency)
	}
	cfg := managedCloudSettings{MaxConcurrency: 1000, RunTimeoutMinutes: 60}.withDefaults()
	if cfg.MaxConcurrency != 1000 {
		t.Fatalf("defaults clamped 1000 to %d", cfg.MaxConcurrency)
	}
}

func TestAgentsAPIExecutionLimits(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1)`, testWorkspaceID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM cloud_agent_connection WHERE provider='agents_api' AND workspace_id=$1`, testWorkspaceID)
	})
	save := testHandler.SaveAgentsAPIConnection
	body := map[string]any{
		"name": "Agents API", "base_url": "https://agents.example.test",
		"token": "agents-api-test-secret", "max_concurrency": 1000,
		"run_timeout_minutes": 1440,
	}
	var view managedCloudSettingsView
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", body, "")).Want(200).JSON(&view)
	if view.MaxConcurrency != 1000 || view.RunTimeoutMinutes != 1440 {
		t.Fatalf("execution limits not saved: %+v", view)
	}
	body["token"] = ""
	body["max_concurrency"] = 1001
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", body, "")).Want(400)
	body["max_concurrency"] = 1000
	body["run_timeout_minutes"] = 1441
	testutil.Call(t, save, vcsHandlerRequest("PUT", "/agents-api", body, "")).Want(400)
	cfg, _, _, _, err := testHandler.readManagedCloudSettings(context.Background(), "agents_api", testWorkspaceID)
	if err != nil || cfg.MaxConcurrency != 1000 || cfg.RunTimeoutMinutes != 1440 {
		t.Fatalf("rejected update disturbed the saved limit: %+v, %v", cfg, err)
	}
}
