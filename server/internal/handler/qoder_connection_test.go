package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	agentpkg "github.com/multica-ai/multica/server/pkg/agent"
)

func TestQoderConnectionSecrets(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1)`, testWorkspaceID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID)
	})
	body := map[string]any{"name": "Managed QCA", "base_url": "https://api.qoder.com/api/v1/cloud", "environment_id": "env_test", "qoder_token": "qca-test-secret", "github_tokens": map[string]string{"https://github.com/owner/repo": "github-test-secret"}}
	var view qoderSettingsView
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(200).JSON(&view)
	if !view.Configured || !view.HasToken || len(view.Repositories) != 1 {
		t.Fatalf("unexpected view: %+v", view)
	}
	var encrypted string
	dbfx.QueryRow(t, `SELECT config_encrypted FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID).Scan(&encrypted)
	raw, _ := json.Marshal(view)
	for _, secret := range []string{"qca-test-secret", "github-test-secret"} {
		if strings.Contains(encrypted, secret) || strings.Contains(string(raw), secret) {
			t.Fatal("plaintext credential exposed")
		}
	}
	body["qoder_token"] = ""
	body["github_tokens"] = map[string]string{"https://github.com/owner/repo": ""}
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(200)
	cfg, _, _, _, err := testHandler.readQoderSettings(context.Background(), testWorkspaceID)
	if err != nil || cfg.QoderToken != "qca-test-secret" || cfg.GitHubTokens["https://github.com/owner/repo"] != "github-test-secret" {
		t.Fatal("blank field did not retain credentials")
	}
	if !strings.HasPrefix(cfg.MulticaToken, "mdt_") {
		t.Fatal("managed bridge must use a daemon credential")
	}
	var credentialWorkspace, daemonID string
	var expiring bool
	dbfx.QueryRow(t, `SELECT workspace_id::text,daemon_id,expires_at>now() AND expires_at<now()+interval '2 hours' FROM daemon_token WHERE token_hash=$1`, auth.HashToken(cfg.MulticaToken)).Scan(&credentialWorkspace, &daemonID, &expiring)
	if credentialWorkspace != testWorkspaceID || daemonID != "qoder-managed-"+testWorkspaceID || !expiring {
		t.Fatal("unscoped or non-expiring service credential")
	}
	body["github_tokens"] = map[string]string{}
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(200)
	cfg, _, _, _, err = testHandler.readQoderSettings(context.Background(), testWorkspaceID)
	if err != nil || len(cfg.GitHubTokens) != 0 {
		t.Fatal("removed repository retained credential")
	}
	testutil.Call(t, testHandler.StopQoderConnection, vcsHandlerRequest("POST", "/qoder/stop", nil, "")).Want(200).JSON(&view)
	var tokenCount int
	dbfx.QueryRow(t, `SELECT count(*) FROM daemon_token d JOIN cloud_agent_connection c ON c.token_id=d.id AND c.provider='qoder_cloud' WHERE c.workspace_id=$1`, testWorkspaceID).Scan(&tokenCount)
	if tokenCount != 0 {
		t.Fatal("stopped credential still exists")
	}
	if view.Enabled {
		t.Fatal("connection did not stop")
	}
	runtimeID := dbfx.Runtime(t, "active QCA", testutil.Cols{"provider": "qoder_cloud", "runtime_mode": "cloud"})
	var revision int64
	dbfx.QueryRow(t, `SELECT revision FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID).Scan(&revision)
	if err := testHandler.qoderReady(context.Background(), testWorkspaceID, revision, runtimeID); err != nil {
		t.Fatal(err)
	}
	var visibility string
	dbfx.QueryRow(t, `SELECT visibility FROM agent_runtime WHERE id=$1`, runtimeID).Scan(&visibility)
	if visibility != "public" {
		t.Fatal("managed runtime is not available to workspace members")
	}
	agentID := dbfx.Agent(t, "active QCA agent", runtimeID)
	dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "status": "running"})
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(409)
	testutil.Call(t, testHandler.StopQoderConnection, vcsHandlerRequest("POST", "/qoder/stop", nil, "")).Want(409)

	body["base_url"] = "http://127.0.0.1:1"
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(400)
	body["base_url"] = "https://api.qoder.com/api/v1/cloud"
	body["multica_token"] = "injected"
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(400)
}

func TestQoderBaseURL(t *testing.T) {
	for raw, want := range map[string]string{
		"":                                       qoderAPIURL,
		"https://api.qoder.com/api/v1/cloud/":    qoderAPIURL,
		" https://api.qoder.com.cn/api/v1/cloud": "https://api.qoder.com.cn/api/v1/cloud",
	} {
		if got, ok := qoderBaseURL(raw, nil); !ok || got != want {
			t.Fatalf("qoderBaseURL(%q, nil) = %q, %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"https://api.qoder.com.cn.evil.test/api/v1/cloud", "http://api.qoder.com/api/v1/cloud", "https://api.qoder.com.cn/api/v1"} {
		if _, ok := qoderBaseURL(raw, nil); ok {
			t.Fatalf("qoderBaseURL(%q, nil) accepted", raw)
		}
	}

	custom := ParseQoderAllowedBaseURLs(strings.Join([]string{
		" https://vpc.qoder.internal/api/v1/cloud/ ",
		"https://10.20.30.40:8443/api/v1/cloud",
		"http://127.0.0.1:18080/api/v1/cloud/",
		"https://api.qoder.com/api/v1/cloud/",
		"https://vpc.qoder.internal/api/v1/cloud",
		"http://vpc.qoder.internal/api/v1/cloud",
		"https://user:pass@vpc.qoder.internal/api/v1/cloud",
		"https://vpc.qoder.internal/api/v1/cloud?env=prod",
		"https://vpc.qoder.internal/api/v1/cloud#frag",
		"ftp://vpc.qoder.internal/api/v1/cloud",
	}, ","), nil)
	wantCustom := []string{
		"https://vpc.qoder.internal/api/v1/cloud",
		"https://10.20.30.40:8443/api/v1/cloud",
		"http://127.0.0.1:18080/api/v1/cloud",
	}
	if len(custom) != len(wantCustom) {
		t.Fatalf("ParseQoderAllowedBaseURLs = %v, want %v", custom, wantCustom)
	}
	for i := range wantCustom {
		if custom[i] != wantCustom[i] {
			t.Fatalf("ParseQoderAllowedBaseURLs[%d] = %q, want %q", i, custom[i], wantCustom[i])
		}
	}
	if got, ok := qoderBaseURL("https://vpc.qoder.internal/api/v1/cloud/", custom); !ok || got != "https://vpc.qoder.internal/api/v1/cloud" {
		t.Fatalf("allowlisted VPC URL rejected: %q, %v", got, ok)
	}
	if _, ok := qoderBaseURL("https://vpc.qoder.internal/api/v1/cloud/v2", custom); ok {
		t.Fatal("subpath outside exact allowlisted base URL was accepted")
	}
	if _, ok := qoderBaseURL("http://vpc.qoder.internal/api/v1/cloud", []string{"http://vpc.qoder.internal/api/v1/cloud"}); ok {
		t.Fatal("non-HTTPS non-loopback custom base URL was accepted")
	}
}

func TestQoderCustomEndpointAllowlist(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/cloud/environments":
			_, _ = w.Write([]byte(`{"data":[{"id":"env_vpc","name":"VPC Env"}],"has_more":false}`))
		case "/api/v1/cloud/environments/env_vpc":
			_, _ = w.Write([]byte(`{"id":"env_vpc"}`))
		case "/api/v1/cloud/agents":
			_, _ = w.Write([]byte(`{"data":[{"id":"agent_vpc","name":"VPC Agent"}],"has_more":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()

	vpcBaseURL := remote.URL + "/api/v1/cloud"
	prevAllowed := testHandler.cfg.QoderAllowedBaseURLs
	t.Cleanup(func() {
		testHandler.cfg.QoderAllowedBaseURLs = prevAllowed
		_, _ = testPool.Exec(context.Background(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1)`, testWorkspaceID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID)
	})

	// Without operator allowlisting, custom base URLs are rejected across all endpoints.
	testHandler.cfg.QoderAllowedBaseURLs = nil
	body := map[string]any{"name": "VPC Qoder", "base_url": vpcBaseURL, "environment_id": "env_vpc", "qoder_token": "vpc-pat"}
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(400)
	testutil.Call(t, testHandler.CheckQoderConnection, vcsHandlerRequest("POST", "/qoder/check", body, "")).Want(400)
	testutil.Call(t, testHandler.ListQoderEnvironments, vcsHandlerRequest("POST", "/qoder/environments", map[string]any{"qoder_token": "vpc-pat", "base_url": vpcBaseURL}, "")).Want(400)

	// Once allowlisted on the server, custom base URLs are surfaced and accepted.
	testHandler.cfg.QoderAllowedBaseURLs = []string{vpcBaseURL + "/"}
	var initialView qoderSettingsView
	testutil.Call(t, testHandler.GetQoderConnection, vcsHandlerRequest("GET", "/qoder", nil, "")).Want(200).JSON(&initialView)
	if len(initialView.CustomBaseURLs) != 1 || initialView.CustomBaseURLs[0] != vpcBaseURL {
		t.Fatalf("expected custom_base_urls=[%q], got %+v", vpcBaseURL, initialView.CustomBaseURLs)
	}

	var envCatalog struct {
		Items []qoderCatalogItem `json:"items"`
	}
	testutil.Call(t, testHandler.ListQoderEnvironments, vcsHandlerRequest("POST", "/qoder/environments", map[string]any{"qoder_token": "vpc-pat", "base_url": vpcBaseURL + "/"}, "")).Want(200).JSON(&envCatalog)
	if len(envCatalog.Items) != 1 || envCatalog.Items[0].ID != "env_vpc" {
		t.Fatalf("unexpected environments from custom endpoint: %+v", envCatalog.Items)
	}

	testutil.Call(t, testHandler.CheckQoderConnection, vcsHandlerRequest("POST", "/qoder/check", body, "")).Want(200)
	var savedView qoderSettingsView
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(200).JSON(&savedView)
	if savedView.BaseURL != vpcBaseURL {
		t.Fatalf("saved base_url = %q, want %q", savedView.BaseURL, vpcBaseURL)
	}

	var agentCatalog struct {
		Items []qoderCatalogItem `json:"items"`
	}
	testutil.Call(t, testHandler.ListQoderAgents, vcsHandlerRequest("GET", "/qoder/agents", nil, "")).Want(200).JSON(&agentCatalog)
	if len(agentCatalog.Items) != 1 || agentCatalog.Items[0].ID != "agent_vpc" {
		t.Fatalf("unexpected agents from custom endpoint: %+v", agentCatalog.Items)
	}

	// Removing the URL from the allowlist blocks catalog reads for the stored connection.
	testHandler.cfg.QoderAllowedBaseURLs = nil
	testutil.Call(t, testHandler.ListQoderAgents, vcsHandlerRequest("GET", "/qoder/agents", nil, "")).Want(409)
}

func TestQoderConnectionLimits(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1)`, testWorkspaceID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID)
	})
	body := map[string]any{"name": "Managed QCA", "base_url": "https://api.qoder.com/api/v1/cloud", "environment_id": "env_test", "qoder_token": "qca-test-secret"}
	var view qoderSettingsView
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(200).JSON(&view)
	if view.MaxConcurrency != defaultQoderConcurrency || view.RunTimeoutMinutes != defaultQoderRunTimeout {
		t.Fatalf("defaults not applied: %+v", view)
	}
	for _, invalid := range []map[string]any{{"max_concurrency": 11}, {"max_concurrency": -1}, {"run_timeout_minutes": 4}, {"run_timeout_minutes": 241}} {
		req := map[string]any{}
		for k, v := range body {
			req[k] = v
		}
		for k, v := range invalid {
			req[k] = v
		}
		testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", req, "")).Want(400)
	}
	body["base_url"] = "https://api.qoder.com.cn/api/v1/cloud/"
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(200).JSON(&view)
	if view.BaseURL != "https://api.qoder.com.cn/api/v1/cloud" {
		t.Fatalf("China region not saved: %+v", view)
	}
	body["max_concurrency"] = 5
	body["run_timeout_minutes"] = 90
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(200).JSON(&view)
	if view.MaxConcurrency != 5 || view.RunTimeoutMinutes != 90 {
		t.Fatalf("limits not saved: %+v", view)
	}
	// Omitted limits keep the saved values rather than resetting to defaults.
	delete(body, "max_concurrency")
	delete(body, "run_timeout_minutes")
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(200).JSON(&view)
	if view.MaxConcurrency != 5 || view.RunTimeoutMinutes != 90 {
		t.Fatalf("limits reset on save: %+v", view)
	}
	// A journal holding concurrent runs blocks configuration changes.
	journal, err := testHandler.sealVCSSecret(`{"binding":"b","runs":[{"task_id":"t","phase":"prepared"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE cloud_agent_connection SET journal_encrypted=$2 WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID, journal); err != nil {
		t.Fatal(err)
	}
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(409)
}

func TestQoderSaveKeepsPausedConnectionPaused(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1)`, testWorkspaceID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID)
	})
	body := map[string]any{"name": "QCA", "base_url": qoderAPIURL, "environment_id": "env_test", "qoder_token": "fixture-token"}
	var view qoderSettingsView
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(200).JSON(&view)
	if !view.Enabled {
		t.Fatal("first connect must enable execution")
	}
	testutil.Call(t, testHandler.StopQoderConnection, vcsHandlerRequest("POST", "/qoder/stop", nil, "")).Want(200)

	body["max_concurrency"] = 3
	body["github_tokens"] = map[string]string{"https://github.com/owner/repo": "github-test-secret"}
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", body, "")).Want(200).JSON(&view)
	var status string
	dbfx.QueryRow(t, `SELECT status FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID).Scan(&status)
	if view.Enabled || status != "stopped" || view.MaxConcurrency != 3 {
		t.Fatalf("saving a paused connection resumed it: enabled=%v status=%s view=%+v", view.Enabled, status, view)
	}

	testutil.Call(t, testHandler.ResumeQoderConnection, vcsHandlerRequest("POST", "/qoder/resume", body, "")).Want(200).JSON(&view)
	dbfx.QueryRow(t, `SELECT status FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID).Scan(&status)
	if !view.Enabled || status != "starting" {
		t.Fatalf("resume did not enable execution: enabled=%v status=%s", view.Enabled, status)
	}
}

func TestQoderManagedRegistrationAndRevocation(t *testing.T) {
	withVCSBox(t)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1)`, testWorkspaceID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID)
	})
	input := map[string]any{"name": "QCA", "base_url": qoderAPIURL, "environment_id": "env_test", "qoder_token": "fixture-token"}
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", input, "")).Want(200)
	cfg, _, _, _, err := testHandler.readQoderSettings(context.Background(), testWorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	daemonID := "qoder-managed-" + testWorkspaceID
	req := newDaemonTokenRequest("POST", "/api/daemon/register", map[string]any{"workspace_id": testWorkspaceID, "daemon_id": daemonID, "runtimes": []map[string]any{{"name": "QCA", "type": "qoder_cloud", "runtime_mode": "cloud", "status": "online"}}}, testWorkspaceID, daemonID)
	req.Header.Set("Authorization", "Bearer "+cfg.MulticaToken)
	testutil.Call(t, testHandler.DaemonRegister, req).Want(200)
	testutil.Call(t, testHandler.StopQoderConnection, vcsHandlerRequest("POST", "/qoder/stop", nil, "")).Want(200)
	allowed, err := testHandler.qoderCredentialAllowed(req, testWorkspaceID, daemonID)
	if err != nil || allowed {
		t.Fatalf("stopped credential accepted: %v %v", allowed, err)
	}
}

func TestQoderRetirementCancelsRemoteAndClearsPrompt(t *testing.T) {
	withVCSBox(t)
	ctx := context.Background()
	cancelled := 0
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			cancelled++
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"idle"}`))
	}))
	defer remote.Close()
	runtimeID := dbfx.Runtime(t, "retired QCA", testutil.Cols{"provider": "qoder_cloud", "runtime_mode": "cloud"})
	agentID := dbfx.Agent(t, "retired agent", runtimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "status": "running"})
	cfg, _ := json.Marshal(qoderSettings{BaseURL: remote.URL, QoderToken: "fixture-secret"})
	encrypted, err := testHandler.sealVCSSecret(string(cfg))
	if err != nil {
		t.Fatal(err)
	}
	state, _ := json.Marshal(map[string]any{"run": map[string]any{"task_id": taskID, "session_id": "sess_fixture", "prompt": "private issue content"}})
	journal, err := testHandler.sealVCSSecret(string(state))
	if err != nil {
		t.Fatal(err)
	}
	_, err = testPool.Exec(ctx, `INSERT INTO cloud_agent_connection(workspace_id,provider,owner_id,token_id,config_encrypted,enabled,journal_encrypted) VALUES($1,'qoder_cloud',$2,$2,$3,false,$4)`, testWorkspaceID, testUserID, encrypted, journal)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID)
	})
	if err = testHandler.cleanupQoderJournal(ctx, testWorkspaceID); err != nil {
		t.Fatal(err)
	}
	var remaining, status string
	dbfx.QueryRow(t, `SELECT journal_encrypted FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID).Scan(&remaining)
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id=$1`, taskID).Scan(&status)
	if cancelled != 1 || remaining != "" || status != "failed" {
		t.Fatalf("retirement: cancels=%d journal cleared=%v status=%s", cancelled, remaining == "", status)
	}
}

func TestQoderStepLeaseReleasesDatabaseConnection(t *testing.T) {
	withVCSBox(t)
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1)`, testWorkspaceID)
		_, _ = testPool.Exec(ctx, `DELETE FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID)
	})
	input := map[string]any{"name": "QCA", "base_url": qoderAPIURL, "environment_id": "env_test", "qoder_token": "fixture-token"}
	testutil.Call(t, testHandler.SaveQoderConnection, vcsHandlerRequest("PUT", "/qoder", input, "")).Want(200)
	var revision int64
	dbfx.QueryRow(t, `SELECT revision FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID).Scan(&revision)
	baseline := testPool.Stat().AcquiredConns()
	release, err := testHandler.acquireQoderStep(ctx, testWorkspaceID, revision)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if testPool.Stat().AcquiredConns() != baseline {
		t.Fatal("step retained a database connection")
	}
	testutil.Call(t, testHandler.StopQoderConnection, vcsHandlerRequest("POST", "/qoder/stop", nil, "")).Want(409)
	release()
	testutil.Call(t, testHandler.StopQoderConnection, vcsHandlerRequest("POST", "/qoder/stop", nil, "")).Want(200)
}

func TestQoderSquadQuickCreate(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(t, "Qoder squad quick-create", testutil.Cols{"provider": "qoder_cloud"})
	leaderID := dbfx.Agent(t, "Qoder squad leader", runtimeID, testutil.Cols{"runtime_config": `{"qoder_agent_id":"agent_1"}`})
	squadID := dbfx.Squad(t, "Qoder quick-create squad", leaderID)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE agent_id=$1`, leaderID)

	var response QuickCreateIssueResponse
	testutil.Call(t, testHandler.QuickCreateIssue, newRequest(http.MethodPost, "/api/issues/quick-create", map[string]any{
		"squad_id": squadID, "prompt": "Add a settings page",
	})).Want(http.StatusAccepted).JSON(&response)

	var agentID string
	var raw []byte
	dbfx.QueryRow(t, `SELECT agent_id::text, context FROM agent_task_queue WHERE id=$1`, response.TaskID).Scan(&agentID, &raw)
	var qc service.QuickCreateContext
	if err := json.Unmarshal(raw, &qc); err != nil {
		t.Fatal(err)
	}
	if agentID != leaderID || qc.SquadID != squadID {
		t.Fatalf("quick-create must route to the Qoder leader and retain the squad: agent=%s context=%+v", agentID, qc)
	}

	testutil.Call(t, testHandler.QuickCreateIssue, newRequest(http.MethodPost, "/api/issues/quick-create", map[string]any{
		"squad_id": squadID, "prompt": "Read the screenshot", "attachment_ids": []string{"019ec09d-6222-722b-bdfa-427b105d80be"},
	})).Want(http.StatusUnprocessableEntity)
}

func TestQoderQuickCreateLimits(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	qoderID := parseUUID(dbfx.Runtime(t, "Qoder quick-create limits runtime", testutil.Cols{"provider": "qoder_cloud", "runtime_mode": "cloud", "metadata": `{}`}))
	if status, payload := testHandler.checkQuickCreateQoderLimits(ctx, "issue", qoderID, true); status != http.StatusUnprocessableEntity || payload["code"] != "agent_unavailable" || !strings.Contains(payload["reason"].(string), "attachments") {
		t.Fatalf("Qoder quick-create attachments should be rejected, got %d: %v", status, payload)
	}
	if status, payload := testHandler.checkQuickCreateQoderLimits(ctx, "issue", qoderID, false); status != 0 {
		t.Fatalf("plain Qoder quick-create should be accepted, got %d: %v", status, payload)
	}
	if status, payload := testHandler.checkQuickCreateQoderLimits(ctx, "issue", parseUUID(testRuntimeID), true); status != 0 {
		t.Fatalf("daemon runtime should be accepted, got %d: %v", status, payload)
	}
}

func TestQoderQuickCreateSkipsCLIVersionGate(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(t, "Qoder quick-create runtime", testutil.Cols{"provider": "qoder_cloud", "runtime_mode": "cloud", "metadata": `{}`})
	for _, minimum := range []string{agentpkg.MinQuickCreateCLIVersion, agentpkg.MinQuickCreateFieldsCLIVersion} {
		if status, payload := testHandler.checkQuickCreateDaemonVersionAtLeast(context.Background(), "issue", parseUUID(runtimeID), minimum); status != 0 {
			t.Fatalf("Qoder quick-create should not require a CLI version, got %d: %v", status, payload)
		}
	}
}

// A managed bridge hears the same task wakeups as a daemon's WebSocket, so
// it can claim on enqueue instead of polling.
func TestQoderTaskSignalsFollowTaskWakeups(t *testing.T) {
	if (&Handler{}).qoderTaskSignals() != nil {
		t.Fatal("task signals offered without a daemon hub")
	}
	h := New(testHandler.Queries, testPool, nil, nil, nil, nil, nil, analytics.NoopClient{}, Config{}, daemonws.NewHub())
	runtimeID := "22222222-2222-4222-8222-222222222222"
	signals, stop := h.qoderTaskSignals()(runtimeID)
	defer stop()
	h.TaskService.NotifyRuntimeMayHaveWork(parseUUID(runtimeID))
	select {
	case <-signals:
	case <-time.After(5 * time.Second):
		t.Fatal("task wakeup did not reach the bridge subscription")
	}
}
