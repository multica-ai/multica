package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/pkg/agent"
)

func newLarkProxyHTTPClient(t *testing.T, proxyAddr, caPath string) *http.Client {
	return newLarkProxyHTTPClientWithClock(t, proxyAddr, caPath, nil)
}

func newLarkProxyHTTPClientWithClock(t *testing.T, proxyAddr, caPath string, nowFn func() time.Time) *http.Client {
	t.Helper()
	caBytes, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatalf("read CA PEM %s: %v", caPath, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caBytes) {
		t.Fatal("failed to parse CA PEM")
	}
	proxyURL, err := url.Parse(proxyAddr)
	if err != nil {
		t.Fatalf("parse proxy url %q: %v", proxyAddr, err)
	}
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12, Time: nowFn},
		},
	}
}

func TestDaemonLarkProxy_LazyStartMultiUserIsolationAndCertRotation(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"auth":"` + r.Header.Get("Authorization") + `","target":"` + r.Header.Get(connectedapps.HeaderLarkProxyTarget) + `"}`))
	}))
	defer upstream.Close()

	var nowMu sync.RWMutex
	now := time.Now()
	getNow := func() time.Time {
		nowMu.RLock()
		defer nowMu.RUnlock()
		return now
	}
	advanceNow := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}
	proxy := newDaemonLarkProxy(upstream.Client(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	proxy.now = getNow
	defer proxy.Close()

	if proxy.isStarted() {
		t.Fatal("daemon lark proxy must not start before first task registration")
	}

	bindA, err := proxy.RegisterTask(t.Context(), "task-a", upstream.URL, "gw-tok-a")
	if err != nil {
		t.Fatalf("RegisterTask A: %v", err)
	}
	if !proxy.isStarted() {
		t.Fatal("daemon lark proxy must start on first task registration")
	}
	bindB, err := proxy.RegisterTask(t.Context(), "task-b", upstream.URL, "gw-tok-b")
	if err != nil {
		t.Fatalf("RegisterTask B: %v", err)
	}
	if bindA.ProxyAddress != bindB.ProxyAddress {
		t.Fatalf("shared daemon proxy address mismatch: A=%s B=%s", bindA.ProxyAddress, bindB.ProxyAddress)
	}
	if bindA.PlaceholderToken == bindB.PlaceholderToken {
		t.Fatal("distinct tasks must receive distinct placeholder tokens")
	}

	// Idempotent re-registration within the same task returns the same token.
	bindA2, err := proxy.RegisterTask(t.Context(), "task-a", upstream.URL, "gw-tok-a")
	if err != nil || bindA2.PlaceholderToken != bindA.PlaceholderToken {
		t.Fatalf("re-register task-a changed token or failed: %+v err=%v", bindA2, err)
	}

	clientA := newLarkProxyHTTPClientWithClock(t, bindA.ProxyAddress, bindA.CACertPath, getNow)
	clientB := newLarkProxyHTTPClientWithClock(t, bindB.ProxyAddress, bindB.CACertPath, getNow)

	callLark := func(c *http.Client, host, bearer string) (int, string, error) {
		req, _ := http.NewRequest(http.MethodGet, "https://"+host+"/open-apis/docx/v1/documents/abc", nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := c.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), nil
	}

	if code, body, err := callLark(clientA, "open.feishu.cn", bindA.PlaceholderToken); err != nil || code != 200 || !strings.Contains(body, "Bearer gw-tok-a") {
		t.Fatalf("task A call = (%d, %q, %v), want 200 with gw-tok-a", code, body, err)
	}
	if code, body, err := callLark(clientB, "open.larksuite.com", bindB.PlaceholderToken); err != nil || code != 200 || !strings.Contains(body, "Bearer gw-tok-b") {
		t.Fatalf("task B call = (%d, %q, %v), want 200 with gw-tok-b", code, body, err)
	}
	// SSRF host must be rejected.
	if _, _, err := callLark(clientA, "evil.example.com", bindA.PlaceholderToken); err == nil {
		t.Fatal("non-allowlisted CONNECT host must fail")
	}
	// Forged placeholder token must be rejected with 401.
	if code, _, err := callLark(clientA, "open.feishu.cn", "multica-proxy-forged"); err != nil || code != http.StatusUnauthorized {
		t.Fatalf("forged token = (%d, %v), want 401", code, err)
	}

	// Revoking task A immediately blocks task A while leaving task B active.
	proxy.UnregisterTask("task-a")
	if code, _, err := callLark(clientA, "open.feishu.cn", bindA.PlaceholderToken); err != nil || code != http.StatusUnauthorized {
		t.Fatalf("revoked task A = (%d, %v), want 401", code, err)
	}
	if code, body, err := callLark(clientB, "open.larksuite.com", bindB.PlaceholderToken); err != nil || code != 200 || !strings.Contains(body, "Bearer gw-tok-b") {
		t.Fatalf("task B affected by task A revocation: (%d, %q, %v)", code, body, err)
	}

	// Leaf certificate rotation before expiry rotates ONLY the leaf cert while
	// keeping the daemon CA stable so already-active clients (like clientB,
	// which loaded the CA pool before rotation) continue reconnecting seamlessly!
	proxy.mu.RLock()
	oldLeafDER := append([]byte(nil), proxy.leafCert.Certificate[0]...)
	proxy.mu.RUnlock()

	advanceNow(daemonLarkCertLifetime - daemonLarkCertRotateAhead + time.Minute)
	bindC, err := proxy.RegisterTask(t.Context(), "task-c", upstream.URL, "gw-tok-c")
	if err != nil {
		t.Fatalf("RegisterTask C after rotation window: %v", err)
	}
	proxy.mu.RLock()
	newLeafDER := append([]byte(nil), proxy.leafCert.Certificate[0]...)
	proxy.mu.RUnlock()
	if string(oldLeafDER) == string(newLeafDER) {
		t.Fatal("expected daemon lark proxy leaf certificate to rotate before expiry")
	}
	// Force clientB onto a brand-new TLS connection using its ORIGINAL pre-rotation
	// CertPool (no CA reload!): must still trust the rotated leaf seamlessly.
	clientB.CloseIdleConnections()
	if code, body, err := callLark(clientB, "open.larksuite.com", bindB.PlaceholderToken); err != nil || code != 200 || !strings.Contains(body, "Bearer gw-tok-b") {
		t.Fatalf("active clientB reconnect after leaf rotation = (%d, %q, %v), want 200 with gw-tok-b", code, body, err)
	}
	clientC := newLarkProxyHTTPClientWithClock(t, bindC.ProxyAddress, bindC.CACertPath, getNow)
	if code, body, err := callLark(clientC, "open.feishu.cn", bindC.PlaceholderToken); err != nil || code != 200 || !strings.Contains(body, "Bearer gw-tok-c") {
		t.Fatalf("task C after cert rotation = (%d, %q, %v), want 200 with gw-tok-c", code, body, err)
	}

	// CA rollover overlap: advancing into the pre-stage window writes a dual-CA
	// bundle [CA1, CA2]; a client activated during pre-stage continues trusting
	// leaves seamlessly after CA2 is promoted.
	advanceNow(daemonLarkCALifetime - daemonLarkCAPrestageAhead)
	bindD, err := proxy.RegisterTask(t.Context(), "task-d", upstream.URL, "gw-tok-d")
	if err != nil {
		t.Fatalf("RegisterTask D during CA prestage: %v", err)
	}
	clientD := newLarkProxyHTTPClientWithClock(t, bindD.ProxyAddress, bindD.CACertPath, getNow)
	advanceNow(daemonLarkCAPrestageAhead - daemonLarkCAPromoteAhead + time.Hour)
	if _, err := proxy.RegisterTask(t.Context(), "task-e", upstream.URL, "gw-tok-e"); err != nil {
		t.Fatalf("RegisterTask E after CA promotion: %v", err)
	}
	clientD.CloseIdleConnections()
	if code, body, err := callLark(clientD, "open.feishu.cn", bindD.PlaceholderToken); err != nil || code != 200 || !strings.Contains(body, "Bearer gw-tok-d") {
		t.Fatalf("clientD reconnect after CA promotion = (%d, %q, %v), want 200 with gw-tok-d", code, body, err)
	}
}

func TestDaemonCLIAppsActivate_ClearTaskCancelsInFlightAndPreventsOrphanRoute(t *testing.T) {
	t.Parallel()

	fakeBin := filepath.Join(t.TempDir(), "lark-cli")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	ensureEntered := make(chan struct{})
	ensureRelease := make(chan struct{})
	var ensureCtxCancelled atomic.Bool
	installer := offlineStubLarkInstaller(fakeBin)
	installer.probeBinary = func(ctx context.Context, _ string) (string, error) {
		close(ensureEntered)
		select {
		case <-ctx.Done():
			ensureCtxCancelled.Store(true)
		case <-time.After(5 * time.Second):
		}
		<-ensureRelease
		// Deliberately return success even after cancellation to prove the
		// handler's post-Ensure check and atomic registration guard BOTH reject
		// the stale task and leave zero orphan proxy route behind.
		return "v1.0.101", nil
	}

	d := &Daemon{
		logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		larkCLIInstaller: installer,
		cfg:              Config{ServerBaseURL: "https://server.example"},
	}
	defer d.closeLarkProxy()

	d.registerActiveRepoCheckoutTask("tok-race", activeRepoCheckoutTask{
		TaskID:           "task-race",
		TaskCtx:          t.Context(),
		AppsGatewayToken: "gw-race-secret",
		ConnectedApps: []runtimeapps.ConnectedApp{{
			Provider:      connectedapps.CLIProvider,
			ServerName:    "lark-cli",
			ToolkitSlug:   connectedapps.LarkAppSlug,
			AccountScope:  connectedapps.ScopePersonal,
			Level:         "write",
			AccountStatus: "connected",
			CLIBrand:      connectedapps.LarkBrandFeishu,
			CLIAppID:      "cli_race",
		}},
	})

	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequest(http.MethodPost, "/apps/cli/activate", strings.NewReader(`{"app":"feishu"}`))
		req.Header.Set("Authorization", "Bearer tok-race")
		d.cliAppsActivateHandler().ServeHTTP(rec, req)
	}()

	<-ensureEntered
	// Task exits while binary probe is in flight.
	d.clearActiveRepoCheckoutTask("tok-race")
	close(ensureRelease)
	<-done

	if !ensureCtxCancelled.Load() {
		t.Fatal("clearActiveRepoCheckoutTask must cancel in-flight larkInstaller.Ensure context")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("activation after clearActiveRepoCheckoutTask status = %d (%s), want 401", rec.Code, rec.Body.String())
	}
	if d.larkProxy != nil {
		d.larkProxy.mu.RLock()
		_, leaked := d.larkProxy.routesByTask["task-race"]
		d.larkProxy.mu.RUnlock()
		if leaked {
			t.Fatal("cleared task must never leave an orphan route in daemon lark proxy")
		}
	}
}

func TestDaemonCLIAppsHandlers_LazyActivationAndErrors(t *testing.T) {
	t.Parallel()

	fakeBin := filepath.Join(t.TempDir(), "lark-cli")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	d := &Daemon{
		logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		larkCLIInstaller: offlineStubLarkInstaller(fakeBin),
		cfg:              Config{ServerBaseURL: "https://server.example"},
	}
	defer d.closeLarkProxy()

	listHandler := d.cliAppsListHandler()
	activateHandler := d.cliAppsActivateHandler()

	// 1. Unauthenticated / unknown token fails closed.
	rec := httptest.NewRecorder()
	activateHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/apps/cli/activate", strings.NewReader(`{"app":"feishu"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}

	// 2. App not attached -> 404 app_not_attached.
	d.registerActiveRepoCheckoutTask("tok-none", activeRepoCheckoutTask{
		TaskID:  "task-none",
		TaskCtx: t.Context(),
	})
	req := httptest.NewRequest(http.MethodPost, "/apps/cli/activate", strings.NewReader(`{"app":"feishu"}`))
	req.Header.Set("Authorization", "Bearer tok-none")
	rec = httptest.NewRecorder()
	activateHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "app_not_attached") {
		t.Fatalf("unattached = (%d, %s), want 404 app_not_attached", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"local `lark-cli` is installed on `PATH`", "apps_request_connection"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("unattached message missing %q: %s", want, rec.Body.String())
		}
	}

	// 3. Account not connected -> 409 account_not_connected.
	d.registerActiveRepoCheckoutTask("tok-disconn", activeRepoCheckoutTask{
		TaskID:  "task-disconn",
		TaskCtx: t.Context(),
		ConnectedApps: []runtimeapps.ConnectedApp{{
			Provider:      connectedapps.CLIProvider,
			ServerName:    "lark-cli",
			ToolkitSlug:   connectedapps.LarkAppSlug,
			AccountScope:  connectedapps.ScopePersonal,
			Level:         "write",
			AccountStatus: "not_connected",
		}},
	})
	req = httptest.NewRequest(http.MethodPost, "/apps/cli/activate", strings.NewReader(`{"app":"feishu"}`))
	req.Header.Set("Authorization", "Bearer tok-disconn")
	rec = httptest.NewRecorder()
	activateHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "account_not_connected") {
		t.Fatalf("not_connected = (%d, %s), want 409 account_not_connected", rec.Code, rec.Body.String())
	}

	// 4. Connected & ready -> 200 with lazy daemon proxy & verified binary, and /apps/cli/list hides secrets.
	d.registerActiveRepoCheckoutTask("tok-ready", activeRepoCheckoutTask{
		TaskID:           "task-ready",
		TaskCtx:          t.Context(),
		AppsGatewayToken: "gw-secret-token",
		ConnectedApps: []runtimeapps.ConnectedApp{{
			Provider:      connectedapps.CLIProvider,
			ServerName:    "lark-cli",
			ToolkitSlug:   connectedapps.LarkAppSlug,
			ToolkitName:   connectedapps.LarkAppName,
			AccountScope:  connectedapps.ScopePersonal,
			Level:         "write",
			AccountStatus: "connected",
			CLIBrand:      connectedapps.LarkBrandLark,
			CLIAppID:      "cli_abc123",
		}},
	})
	listReq := httptest.NewRequest(http.MethodGet, "/apps/cli/list", nil)
	listReq.Header.Set("Authorization", "Bearer tok-ready")
	listRec := httptest.NewRecorder()
	listHandler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"feishu"`) {
		t.Fatalf("list = (%d, %s)", listRec.Code, listRec.Body.String())
	}
	if strings.Contains(listRec.Body.String(), "gw-secret-token") {
		t.Fatalf("list response leaked gateway token: %s", listRec.Body.String())
	}

	if d.larkProxy != nil {
		t.Fatal("lark proxy must remain nil until /apps/cli/activate is called")
	}
	actReq := httptest.NewRequest(http.MethodPost, "/apps/cli/activate", strings.NewReader(`{"app":"lark"}`))
	actReq.Header.Set("Authorization", "Bearer tok-ready")
	actRec := httptest.NewRecorder()
	activateHandler.ServeHTTP(actRec, actReq)
	if actRec.Code != http.StatusOK {
		t.Fatalf("activate = (%d, %s), want 200", actRec.Code, actRec.Body.String())
	}
	var actResp cliAppActivateResponse
	if err := json.Unmarshal(actRec.Body.Bytes(), &actResp); err != nil {
		t.Fatalf("decode activate response: %v", err)
	}
	if actResp.BinaryPath != fakeBin || actResp.Env["LARKSUITE_CLI_APP_ID"] != "cli_abc123" || actResp.Env["LARKSUITE_CLI_BRAND"] != "lark" {
		t.Fatalf("unexpected activate response: %+v", actResp)
	}
	if d.larkProxy == nil || !d.larkProxy.isStarted() {
		t.Fatal("daemon lark proxy should be lazily started after activation")
	}

	// Clearing active task revokes its Lark proxy route immediately.
	d.clearActiveRepoCheckoutTask("tok-ready")
	d.larkProxy.mu.RLock()
	_, stillRegistered := d.larkProxy.routesByTask["task-ready"]
	d.larkProxy.mu.RUnlock()
	if stillRegistered {
		t.Fatal("clearing active task must unregister its daemon lark proxy route")
	}
}

// End-to-end M2 proof:
//   - Turn 1 (zero Feishu calls) on a Feishu-bound agent starts ZERO Lark proxy,
//     runs ZERO binary probes, injects ZERO LARKSUITE_CLI_* env vars, and parks
//     in WarmSessionPool.
//   - Turn 2 (different user & brand: feishu -> lark) reuses the EXACT SAME warm
//     Claude PID and lazily activates Feishu via /apps/cli/activate using the
//     active turn's MULTICA_TOKEN from MULTICA_TASK_ENV_FILE.
func TestRunTaskFeishuZeroCallAndWarmPoolCrossUserSwitch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	var probeCalls atomic.Int32
	fakeLarkBin := filepath.Join(t.TempDir(), "lark-cli")
	if err := os.WriteFile(fakeLarkBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	stubInstaller := offlineStubLarkInstaller(fakeLarkBin)
	stubInstaller.probeBinary = func(context.Context, string) (string, error) {
		probeCalls.Add(1)
		return "v1.0.101", nil
	}

	appsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer appsSrv.Close()

	// Persistent fake Claude process:
	// - Turn 1: dumps env (must have zero LARKSUITE_CLI_* / LARK_CLI_PATH) and does NOT call Feishu.
	// - Turn 2: reads active MULTICA_TOKEN from MULTICA_TASK_ENV_FILE and calls /apps/cli/activate.
	captureDir := t.TempDir()
	fakeClaude := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
turn=0
while IFS= read -r line; do
  [ -z "$line" ] && continue
  turn=$((turn + 1))
  echo "$$" >> "`+captureDir+`/pids.log"
  if [ "$turn" -eq 1 ]; then
    env > "`+captureDir+`/turn1.env"
  else
    tok=$(sed -n 's/.*"MULTICA_TOKEN":"\([^"]*\)".*/\1/p' "$MULTICA_TASK_ENV_FILE")
    curl -sS -X POST \
      -H "Authorization: Bearer $tok" \
      -H "Content-Type: application/json" \
      -d '{"app":"feishu"}' \
      "http://127.0.0.1:${MULTICA_DAEMON_PORT}/apps/cli/activate" > "`+captureDir+`/turn2-activate.json"
  fi
  printf '%s\n' '{"type":"result","subtype":"success","session_id":"feishu-warm-1","result":"ok"}'
done
`))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{
		IdleTTL: time.Minute,
		MaxIdle: 4,
		Logger:  logger,
	})
	defer pool.Close()

	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	healthPort := ln.Addr().(*net.TCPAddr).Port

	d := &Daemon{
		client:           NewClient(appsSrv.URL),
		logger:           logger,
		warmPool:         pool,
		sessionMCPProxy:  newDaemonSessionMCPProxy(true, logger),
		larkCLIInstaller: stubInstaller,
		workspaces:       make(map[string]*workspaceState),
		activeEnvRoots:   make(map[string]int),
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   10 * time.Second,
			ServerBaseURL:  appsSrv.URL,
			HealthPort:     healthPort,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
		},
	}
	defer d.closeSessionMCPProxy()
	defer d.closeLarkProxy()

	healthCtx, healthCancel := context.WithCancel(t.Context())
	var healthWG sync.WaitGroup
	healthWG.Add(1)
	go func() {
		defer healthWG.Done()
		d.serveHealth(healthCtx, ln, time.Now())
	}()
	defer func() {
		healthCancel()
		_ = ln.Close()
		healthWG.Wait()
	}()

	makeFeishuTask := func(taskID, brand, appID, gwTok, priorSession, priorWorkDir string) Task {
		mcpCfg := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"` + appsSrv.URL + `/api/apps/mcp","headers":{"Authorization":"Bearer ` + gwTok + `"}}}}`)
		return Task{
			ID:               taskID,
			AuthToken:        "mat_" + taskID,
			WorkspaceID:      "ws-feishu",
			RuntimeID:        "rt-feishu",
			IssueID:          "issue-feishu-1",
			AgentID:          "agent-feishu-1",
			PriorSessionID:   priorSession,
			PriorWorkDir:     priorWorkDir,
			AppsGatewayToken: gwTok,
			ConnectedApps: []ConnectedAppData{{
				Provider:      connectedapps.CLIProvider,
				ServerName:    "lark-cli",
				ToolkitSlug:   connectedapps.LarkAppSlug,
				ToolkitName:   connectedapps.LarkAppName,
				AccountScope:  connectedapps.ScopePersonal,
				Level:         "write",
				AccountStatus: "connected",
				CLIBrand:      brand,
				CLIAppID:      appID,
			}},
			Agent: &AgentData{
				ID:                "agent-feishu-1",
				Name:              "FeishuAgent",
				McpConfig:         mcpCfg,
				AppsOverlayMerged: true,
			},
		}
	}

	// Turn 1: User A (Feishu China), zero Feishu calls.
	res1, err := d.runTask(t.Context(), makeFeishuTask("task-f1", "feishu", "cli_user_a", "gw-a", "", ""), "claude", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("turn 1 failed: status=%q err=%v", res1.Status, err)
	}
	if probeCalls.Load() != 0 {
		t.Fatalf("zero-call turn must not probe lark-cli binary, got %d probes", probeCalls.Load())
	}
	if d.larkProxy != nil {
		t.Fatal("zero-call turn must not initialize daemon lark proxy")
	}
	envDump, err := os.ReadFile(filepath.Join(captureDir, "turn1.env"))
	if err != nil {
		t.Fatalf("read turn1.env: %v", err)
	}
	for _, forbidden := range []string{"LARKSUITE_CLI_", "LARK_CLI_PATH="} {
		if strings.Contains(string(envDump), forbidden) {
			t.Fatalf("turn 1 env must not carry %s:\n%s", forbidden, envDump)
		}
	}
	if pool.Len() != 1 {
		t.Fatalf("Feishu-bound agent must park in WarmSessionPool, got len=%d", pool.Len())
	}

	// Turn 2: User B (Lark international), warm hit + lazy Feishu activation.
	res2, err := d.runTask(t.Context(), makeFeishuTask("task-f2", "lark", "cli_user_b", "gw-b", res1.SessionID, res1.WorkDir), "claude", 0, logger)
	if err != nil || res2.Status != "completed" {
		t.Fatalf("turn 2 failed: status=%q err=%v", res2.Status, err)
	}

	rawPids, err := os.ReadFile(filepath.Join(captureDir, "pids.log"))
	if err != nil {
		t.Fatal(err)
	}
	pids := strings.Fields(strings.TrimSpace(string(rawPids)))
	if len(pids) != 2 || pids[0] != pids[1] {
		t.Fatalf("expected warm session reuse across Feishu turns, got pids=%v", pids)
	}
	if probeCalls.Load() == 0 {
		t.Fatal("expected lazy activation on turn 2 to probe lark-cli binary")
	}

	rawAct, err := os.ReadFile(filepath.Join(captureDir, "turn2-activate.json"))
	if err != nil {
		t.Fatalf("read turn2-activate.json: %v", err)
	}
	var actResp cliAppActivateResponse
	if err := json.Unmarshal(rawAct, &actResp); err != nil {
		t.Fatalf("decode turn2-activate.json (%q): %v", string(rawAct), err)
	}
	if actResp.Env["LARKSUITE_CLI_BRAND"] != "lark" || actResp.Env["LARKSUITE_CLI_APP_ID"] != "cli_user_b" {
		t.Fatalf("turn 2 activation did not switch to User B's brand/app_id: %+v", actResp.Env)
	}
	if actResp.BinaryPath != fakeLarkBin {
		t.Fatalf("turn 2 binary = %q, want %q", actResp.BinaryPath, fakeLarkBin)
	}
	// After turn 2 exits, task-f2 must be unregistered from daemon lark proxy.
	d.larkProxy.mu.RLock()
	_, remaining := d.larkProxy.routesByTask["task-f2"]
	d.larkProxy.mu.RUnlock()
	if remaining {
		t.Fatal("turn 2 lark proxy route must be cleaned up when turn ends")
	}

	_ = strconv.Itoa(healthPort)
}

// runTestFakeLarkCLI simulates an official Proxy-Plugin lark-cli binary using
// Go's net/http + crypto/x509 so isolated integration tests can exercise real
// TLS CONNECT requests through daemonLarkProxy across skills, read, and write.
func runTestFakeLarkCLI(args []string) int {
	if len(args) >= 2 && args[0] == "skills" && args[1] == "list" {
		fmt.Println("docs\tim\tcalendar\tbitable")
		return 0
	}
	if len(args) >= 3 && args[0] == "skills" && args[1] == "read" {
		fmt.Printf("# Skill %s\nUse `lark-cli %s +fetch` or `+create`.\n", args[2], args[2])
		return 0
	}
	proxyAddr := os.Getenv("LARKSUITE_CLI_PROXY_ADDRESS")
	caPath := os.Getenv("LARKSUITE_CLI_CA_PATH")
	token := os.Getenv("LARKSUITE_CLI_USER_ACCESS_TOKEN")
	if proxyAddr == "" || caPath == "" || token == "" {
		fmt.Fprintln(os.Stderr, "fake-lark-cli: missing proxy env")
		return 2
	}
	caBytes, err := os.ReadFile(caPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake-lark-cli: read ca: %v\n", err)
		return 2
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caBytes) {
		fmt.Fprintln(os.Stderr, "fake-lark-cli: invalid ca pem")
		return 2
	}
	pu, err := url.Parse(proxyAddr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake-lark-cli: parse proxy: %v\n", err)
		return 2
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(pu),
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		},
	}

	var req *http.Request
	switch {
	case len(args) >= 2 && args[0] == "docs" && args[1] == "+fetch":
		req, err = http.NewRequest(http.MethodGet, "https://open.feishu.cn/open-apis/docx/v1/documents/doc_isolated_1", nil)
	case len(args) >= 2 && args[0] == "docs" && args[1] == "+create":
		req, err = http.NewRequest(http.MethodPost, "https://open.feishu.cn/open-apis/docx/v1/documents", strings.NewReader(`{"title":"Isolated Acceptance"}`))
		if req != nil {
			req.Header.Set("Content-Type", "application/json")
		}
	default:
		fmt.Fprintf(os.Stderr, "fake-lark-cli: unsupported args %v\n", args)
		return 3
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake-lark-cli: request: %v\n", err)
		return 2
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake-lark-cli: proxy request failed: %v\n", err)
		return 4
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	fmt.Print(string(body))
	if resp.StatusCode >= 400 {
		return 5
	}
	return 0
}

// TestIsolatedFeishuCLI_SkillsReadWriteAndBlockedEndToEnd builds the real
// `multica` CLI binary and exercises `multica app feishu` end-to-end against an
// isolated daemon health server, shared daemonLarkProxy, and mock
// `/api/apps/lark/proxy` backend covering:
//   - skills list / skills read
//   - Feishu read (GET via TLS CONNECT -> gateway token swap)
//   - Feishu write (POST with JSON body via TLS CONNECT -> gateway token swap)
//   - hard block of config / auth / event +subscribe
//   - fail-closed rejection after task completion.
func TestIsolatedFeishuCLI_SkillsReadWriteAndBlockedEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell wrapper fixture is POSIX-only")
	}

	// Build the real multica CLI binary into a scratch directory.
	multicaBin := filepath.Join(t.TempDir(), "multica")
	buildCmd := exec.Command("go", "build", "-o", multicaBin, "../../cmd/multica")
	buildCmd.Env = append(os.Environ(), testGoBuildCacheEnv...)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ../../cmd/multica failed: %v\n%s", err, out)
	}

	// Wrapper pointing to this test binary's fake Proxy-Plugin lark-cli helper.
	fakeLarkBin := filepath.Join(t.TempDir(), "lark-cli")
	writeTestExecutable(t, fakeLarkBin, []byte("#!/bin/sh\nexec \""+os.Args[0]+"\" __multica-test-fake-lark-cli \"$@\"\n"))

	type recordedProxyCall struct {
		Auth   string
		Target string
		Method string
		Path   string
		Body   string
	}
	var mu sync.Mutex
	var calls []recordedProxyCall
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != connectedapps.LarkProxyPath {
			http.NotFound(w, r)
			return
		}
		rawBody, _ := io.ReadAll(r.Body)
		rec := recordedProxyCall{
			Auth:   r.Header.Get("Authorization"),
			Target: r.Header.Get(connectedapps.HeaderLarkProxyTarget),
			Method: r.Header.Get(connectedapps.HeaderLarkProxyMethod),
			Path:   r.Header.Get(connectedapps.HeaderLarkProxyPath),
			Body:   string(rawBody),
		}
		mu.Lock()
		calls = append(calls, rec)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if rec.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"code":0,"data":{"document":{"document_id":"doc_isolated_1","title":"Read OK"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"document":{"document_id":"doc_created_2","title":"Isolated Acceptance"}}}`))
	}))
	defer mockServer.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	healthPort := ln.Addr().(*net.TCPAddr).Port

	d := &Daemon{
		logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		larkCLIInstaller: offlineStubLarkInstaller(fakeLarkBin),
		cfg: Config{
			ServerBaseURL: mockServer.URL,
			HealthPort:    healthPort,
		},
	}
	defer d.closeLarkProxy()

	healthCtx, healthCancel := context.WithCancel(t.Context())
	var healthWG sync.WaitGroup
	healthWG.Add(1)
	go func() {
		defer healthWG.Done()
		d.serveHealth(healthCtx, ln, time.Now())
	}()
	defer func() {
		healthCancel()
		_ = ln.Close()
		healthWG.Wait()
	}()

	d.registerActiveRepoCheckoutTask("mat_iso_feishu", activeRepoCheckoutTask{
		TaskID:           "task-iso-feishu",
		TaskCtx:          t.Context(),
		AppsGatewayToken: "gw-isolated-secret",
		ConnectedApps: []runtimeapps.ConnectedApp{{
			Provider:      connectedapps.CLIProvider,
			ServerName:    "lark-cli",
			ToolkitSlug:   connectedapps.LarkAppSlug,
			ToolkitName:   connectedapps.LarkAppName,
			AccountScope:  connectedapps.ScopePersonal,
			Level:         "write",
			AccountStatus: "connected",
			CLIBrand:      connectedapps.LarkBrandFeishu,
			CLIAppID:      "cli_isolated_test",
			CLIProxyURL:   mockServer.URL + connectedapps.LarkProxyPath,
		}},
	})

	runCLI := func(args ...string) (string, error) {
		cmd := exec.Command(multicaBin, args...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + t.TempDir(),
			"MULTICA_DAEMON_PORT=" + strconv.Itoa(healthPort),
			"MULTICA_TOKEN=mat_iso_feishu",
			"MULTICA_TASK_ID=task-iso-feishu",
		}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// 1. Skills query.
	outSkills, err := runCLI("app", "feishu", "skills", "list")
	if err != nil || !strings.Contains(outSkills, "docs") {
		t.Fatalf("multica app feishu skills list = (%q, %v), want docs", outSkills, err)
	}
	outSkillRead, err := runCLI("app", "feishu", "skills", "read", "docs")
	if err != nil || !strings.Contains(outSkillRead, "# Skill docs") {
		t.Fatalf("multica app feishu skills read docs = (%q, %v)", outSkillRead, err)
	}

	// 2. Feishu READ (GET over TLS CONNECT + gateway token injection).
	outRead, err := runCLI("app", "feishu", "docs", "+fetch", "--doc", "doc_isolated_1")
	if err != nil || !strings.Contains(outRead, `"title":"Read OK"`) {
		t.Fatalf("multica app feishu docs +fetch = (%q, %v)", outRead, err)
	}

	// 3. Feishu WRITE (POST with JSON body over TLS CONNECT + gateway token injection).
	outWrite, err := runCLI("app", "feishu", "docs", "+create", "--title", "Isolated Acceptance")
	if err != nil || !strings.Contains(outWrite, `"document_id":"doc_created_2"`) {
		t.Fatalf("multica app feishu docs +create = (%q, %v)", outWrite, err)
	}

	// 4. Blocked subcommands fail closed client-side.
	for _, blocked := range [][]string{{"app", "feishu", "config", "set"}, {"app", "feishu", "auth", "login"}, {"app", "feishu", "event", "+subscribe"}} {
		out, blockErr := runCLI(blocked...)
		if blockErr == nil || !strings.Contains(out, "blocked") {
			t.Fatalf("%v = (%q, %v), want blocked error", blocked, out, blockErr)
		}
	}

	// Verify server proxy received exact GET and POST calls with swapped gateway token.
	mu.Lock()
	gotCalls := append([]recordedProxyCall(nil), calls...)
	mu.Unlock()
	if len(gotCalls) != 2 {
		t.Fatalf("expected 2 server proxy calls (GET + POST), got %d: %+v", len(gotCalls), gotCalls)
	}
	if gotCalls[0].Method != http.MethodGet || gotCalls[0].Target != "https://open.feishu.cn" ||
		gotCalls[0].Path != "/open-apis/docx/v1/documents/doc_isolated_1" || gotCalls[0].Auth != "Bearer gw-isolated-secret" {
		t.Fatalf("unexpected GET proxy call: %+v", gotCalls[0])
	}
	if gotCalls[1].Method != http.MethodPost || gotCalls[1].Target != "https://open.feishu.cn" ||
		gotCalls[1].Path != "/open-apis/docx/v1/documents" || !strings.Contains(gotCalls[1].Body, "Isolated Acceptance") ||
		gotCalls[1].Auth != "Bearer gw-isolated-secret" {
		t.Fatalf("unexpected POST proxy call: %+v", gotCalls[1])
	}

	// 5. After task exits, further `multica app feishu` calls fail closed.
	d.clearActiveRepoCheckoutTask("mat_iso_feishu")
	if outAfter, errAfter := runCLI("app", "feishu", "docs", "+fetch"); errAfter == nil {
		t.Fatalf("expected fail-closed after task exit, got output: %s", outAfter)
	}
}

// TestIsolatedOfficialLarkCLI_RealBinarySmoke exercises the real compiled
// `multica app feishu` CLI + an official `lark-cli` binary specified via
// MULTICA_TEST_REAL_LARK_CLI against an isolated daemon health server,
// daemonLarkProxy, and mock `/api/apps/lark/proxy` (zero real Feishu account).
func TestIsolatedOfficialLarkCLI_RealBinarySmoke(t *testing.T) {
	realBin := strings.TrimSpace(os.Getenv("MULTICA_TEST_REAL_LARK_CLI"))
	if realBin == "" {
		t.Skip("set MULTICA_TEST_REAL_LARK_CLI to run real official lark-cli isolated smoke")
	}

	multicaBin := filepath.Join(t.TempDir(), "multica")
	buildCmd := exec.Command("go", "build", "-o", multicaBin, "../../cmd/multica")
	buildCmd.Env = append(os.Environ(), testGoBuildCacheEnv...)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ../../cmd/multica failed: %v\n%s", err, out)
	}

	type recordedCall struct {
		Auth   string
		Target string
		Method string
		Path   string
		Body   string
	}
	var mu sync.Mutex
	var calls []recordedCall
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != connectedapps.LarkProxyPath {
			http.NotFound(w, r)
			return
		}
		rawBody, _ := io.ReadAll(r.Body)
		rec := recordedCall{
			Auth:   r.Header.Get("Authorization"),
			Target: r.Header.Get(connectedapps.HeaderLarkProxyTarget),
			Method: r.Header.Get(connectedapps.HeaderLarkProxyMethod),
			Path:   r.Header.Get(connectedapps.HeaderLarkProxyPath),
			Body:   string(rawBody),
		}
		mu.Lock()
		calls = append(calls, rec)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if rec.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"calendar_list":[{"calendar_id":"cal_iso_1","summary":"Isolated Calendar"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"message_id":"om_iso_created_1"}}`))
	}))
	defer mockServer.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	healthPort := ln.Addr().(*net.TCPAddr).Port

	d := &Daemon{
		logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		larkCLIInstaller: offlineStubLarkInstaller(realBin),
		cfg: Config{
			ServerBaseURL: mockServer.URL,
			HealthPort:    healthPort,
		},
	}
	defer d.closeLarkProxy()

	healthCtx, healthCancel := context.WithCancel(t.Context())
	var healthWG sync.WaitGroup
	healthWG.Add(1)
	go func() {
		defer healthWG.Done()
		d.serveHealth(healthCtx, ln, time.Now())
	}()
	defer func() {
		healthCancel()
		_ = ln.Close()
		healthWG.Wait()
	}()

	d.registerActiveRepoCheckoutTask("mat_real_lark", activeRepoCheckoutTask{
		TaskID:           "task-real-lark",
		TaskCtx:          t.Context(),
		AppsGatewayToken: "gw-real-lark-secret",
		ConnectedApps: []runtimeapps.ConnectedApp{{
			Provider:      connectedapps.CLIProvider,
			ServerName:    "lark-cli",
			ToolkitSlug:   connectedapps.LarkAppSlug,
			ToolkitName:   connectedapps.LarkAppName,
			AccountScope:  connectedapps.ScopePersonal,
			Level:         "write",
			AccountStatus: "connected",
			CLIBrand:      connectedapps.LarkBrandFeishu,
			CLIAppID:      "cli_isolated_real",
			CLIProxyURL:   mockServer.URL + connectedapps.LarkProxyPath,
		}},
	})

	isolatedHome := t.TempDir()
	runCLI := func(args ...string) (string, error) {
		cmd := exec.Command(multicaBin, args...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + isolatedHome,
			"MULTICA_DAEMON_PORT=" + strconv.Itoa(healthPort),
			"MULTICA_TOKEN=mat_real_lark",
			"MULTICA_TASK_ID=task-real-lark",
		}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// 1. Official lark-cli skills list.
	outSkills, err := runCLI("app", "feishu", "skills", "list")
	if err != nil || !strings.Contains(outSkills, `"ok": true`) || !strings.Contains(outSkills, "lark-doc") {
		t.Fatalf("real lark-cli skills list failed: err=%v\n%s", err, outSkills)
	}

	// 2. Official lark-cli READ (GET through daemonLarkProxy TLS CONNECT).
	outRead, err := runCLI("app", "feishu", "api", "GET", "/open-apis/calendar/v4/calendars")
	if err != nil || !strings.Contains(outRead, "cal_iso_1") {
		t.Fatalf("real lark-cli GET failed: err=%v\n%s", err, outRead)
	}

	// 3. Official lark-cli WRITE (POST with JSON body through daemonLarkProxy TLS CONNECT).
	outWrite, err := runCLI("app", "feishu", "api", "POST", "/open-apis/im/v1/messages", "--data", `{"msg_type":"text","content":"{\"text\":\"isolated acceptance\"}"}`)
	if err != nil || !strings.Contains(outWrite, "om_iso_created_1") {
		t.Fatalf("real lark-cli POST failed: err=%v\n%s", err, outWrite)
	}

	// 4. Hard-blocked subcommands never reach lark-cli or daemon.
	for _, blocked := range [][]string{{"app", "feishu", "config", "show"}, {"app", "feishu", "auth", "login"}, {"app", "feishu", "event", "+subscribe"}} {
		out, blockErr := runCLI(blocked...)
		if blockErr == nil || !strings.Contains(out, "blocked") {
			t.Fatalf("%v = (%q, %v), want blocked", blocked, out, blockErr)
		}
	}

	mu.Lock()
	got := append([]recordedCall(nil), calls...)
	mu.Unlock()
	var sawRead, sawWrite bool
	for _, c := range got {
		if c.Auth != "Bearer gw-real-lark-secret" || c.Target != "https://open.feishu.cn" {
			t.Fatalf("unexpected proxy call auth/target: %+v", c)
		}
		if c.Method == http.MethodGet && c.Path == "/open-apis/calendar/v4/calendars" {
			sawRead = true
		}
		if c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(c.Body, "isolated acceptance") {
			sawWrite = true
		}
	}
	if !sawRead || !sawWrite {
		t.Fatalf("expected real lark-cli GET read and POST write calls (sawRead=%v sawWrite=%v), got: %+v", sawRead, sawWrite, got)
	}
}
