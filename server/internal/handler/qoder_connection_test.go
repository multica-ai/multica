package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/qoderruntime"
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
		if got, ok := qoderBaseURL(raw); !ok || got != want {
			t.Fatalf("qoderBaseURL(%q) = %q, %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"https://api.qoder.com.cn.evil.test/api/v1/cloud", "http://api.qoder.com/api/v1/cloud", "https://api.qoder.com.cn/api/v1"} {
		if _, ok := qoderBaseURL(raw); ok {
			t.Fatalf("qoderBaseURL(%q) accepted", raw)
		}
	}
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
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`agent_id=$1`), leaderID)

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

// The in-process heartbeat brings a runtime back online and reports a deleted
// one distinctly, so the bridge stops for it but retries any other failure.
func TestQoderHeartbeat(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(t, "Qoder heartbeat", testutil.Cols{"provider": "qoder_cloud", "runtime_mode": "cloud", "status": "offline"})
	if err := testHandler.qoderHeartbeat(t.Context(), runtimeID); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := readRuntimeRow(t, runtimeID); status != "online" {
		t.Fatalf("runtime status = %q after a heartbeat, want online", status)
	}

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := testHandler.qoderHeartbeat(cancelled, runtimeID); err == nil || errors.Is(err, qoderruntime.ErrRuntimeGone) {
		t.Fatalf("interrupted heartbeat returned %v, want a retryable error", err)
	}

	dbfx.Exec(t, `DELETE FROM agent_runtime WHERE id=$1`, runtimeID)
	if err := testHandler.qoderHeartbeat(t.Context(), runtimeID); !errors.Is(err, qoderruntime.ErrRuntimeGone) {
		t.Fatalf("heartbeat for a deleted runtime returned %v, want ErrRuntimeGone", err)
	}
}

// The in-process heartbeat does not check the connection, so the supervisor
// alone must stop a running bridge and its remote session once the
// connection's owner loses access.
func TestQoderSupervisorStopsRemoteWorkAfterOwnerDemotion(t *testing.T) {
	withVCSBox(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	runtimeID := dbfx.Runtime(t, "demoted owner QCA", testutil.Cols{"provider": "qoder_cloud", "runtime_mode": "cloud", "status": "offline"})
	agentID := dbfx.Agent(t, "demoted owner agent", runtimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "status": "running"})
	ownerID := dbfx.User(t, "Qoder owner", "qoder-demoted-owner@multica.test")
	memberID := dbfx.Member(t, testWorkspaceID, ownerID, "admin")

	multica := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/daemon/register":
			_, _ = w.Write([]byte(`{"runtimes":[{"id":"` + runtimeID + `","provider":"qoder_cloud"}]}`))
		case strings.HasSuffix(r.URL.Path, "/status"):
			_, _ = w.Write([]byte(`{"status":"running"}`))
		case r.URL.Path == "/api/daemon/heartbeat":
			t.Error("managed bridge sent an HTTP heartbeat")
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer multica.Close()
	cancelled := make(chan struct{}, 8)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sessions/sess_demoted/cancel" {
			cancelled <- struct{}{}
		}
		_, _ = w.Write([]byte(`{"status":"idle","data":[]}`))
	}))
	defer remote.Close()

	seedQoderCleanupConnection(t, remote.URL)
	state, _ := json.Marshal(map[string]any{
		"binding": qoderruntime.Binding("", testWorkspaceID, remote.URL, "env_test"), "runtime_id": runtimeID,
		"runs": []map[string]any{{"task_id": taskID, "session_id": "sess_demoted", "phase": "running", "started": true, "deadline": time.Now().Add(time.Hour)}},
	})
	journal, err := testHandler.sealVCSSecret(string(state))
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, `UPDATE cloud_agent_connection SET owner_id=$2,enabled=true,journal_encrypted=$3 WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID, ownerID, journal)

	conn, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer conn.Release()
		testHandler.runQoderSupervisor(ctx, conn, multica.URL)
	}()
	defer func() {
		stop()
		<-done
	}()

	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(time.Minute); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	waitFor("the bridge's first heartbeat", func() bool {
		status, _, _ := readRuntimeRow(t, runtimeID)
		return status == "online"
	})
	if len(cancelled) != 0 {
		t.Fatal("remote session cancelled while the owner still had access")
	}

	dbfx.Exec(t, `UPDATE member SET role='member' WHERE id=$1`, memberID)
	waitFor("the remote session to be cancelled", func() bool { return len(cancelled) > 0 })
	waitFor("the task to fail", func() bool {
		return dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='failed'`, taskID) == 1
	})
}
