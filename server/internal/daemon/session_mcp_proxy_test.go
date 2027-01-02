package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/httptransport"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
	"github.com/multica-ai/multica/server/pkg/remotemcp/remotemcptest"
)

func TestSessionMCPProxy_HotSwapIdleFailClosedAndAuthAntiSpoofing(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var seenAuth []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenAuth = append(seenAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
	}))
	defer upstream.Close()

	proxy := newDaemonSessionMCPProxy(true, slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer proxy.Close()

	addr1, token1, reused1, err := proxy.AcquireSlotForRun("claude", "", true)
	if err != nil || reused1 {
		t.Fatalf("AcquireSlotForRun turn 1: reused=%v err=%v", reused1, err)
	}

	rawTurn1 := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"` + upstream.URL + `","headers":{"Authorization":"Bearer task-1-secret"}}}}`)
	routes1 := make(map[string]sessionMCPRoute)
	rewritten1, changed1, err := extractAppsOverlayProxyRoutes(rawTurn1, true, nil, "", "", addr1, token1, routes1)
	if err != nil || !changed1 {
		t.Fatalf("extractAppsOverlayProxyRoutes turn 1: changed=%v err=%v", changed1, err)
	}
	if strings.Contains(string(rewritten1), "task-1-secret") {
		t.Fatalf("rewritten config must not leak per-task secret: %s", rewritten1)
	}

	unbind1, err := proxy.BindTurn(t.Context(), token1, "task-1", routes1)
	if err != nil {
		t.Fatalf("BindTurn 1: %v", err)
	}

	var parsed1 struct {
		MCPServers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(rewritten1, &parsed1); err != nil {
		t.Fatal(err)
	}
	localURL := parsed1.MCPServers["multica_apps"].URL

	// Client attempts to spoof Authorization header; proxy must overwrite with turn 1 secret.
	req1, _ := http.NewRequest(http.MethodPost, localURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Authorization", "Bearer spoofed-attacker-token")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("turn 1 call failed: %v", err)
	}
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("turn 1 status = %d, want 200", resp1.StatusCode)
	}

	// Unbind Turn 1 -> idle process must fail closed with 503; attaching the
	// parked session keeps the slot available strictly for that parked process.
	unbind1()
	proxy.AttachParkedSession(token1, "claude", "sess-1")
	idleReq, _ := http.NewRequest(http.MethodPost, localURL, strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"ping"}`))
	idleResp, err := http.DefaultClient.Do(idleReq)
	if err != nil {
		t.Fatalf("idle call failed: %v", err)
	}
	_ = idleResp.Body.Close()
	if idleResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("idle status = %d, want 503", idleResp.StatusCode)
	}

	// Turn 2 resuming the parked session gets the exact same slot token and rewritten URL.
	addr2, token2, reused2, err := proxy.AcquireSlotForRun("claude", "sess-1", true)
	if err != nil || !reused2 {
		t.Fatalf("AcquireSlotForRun turn 2: reused=%v err=%v", reused2, err)
	}
	if addr2 != addr1 || token2 != token1 {
		t.Fatalf("slot not stable across turns: (%s,%s) vs (%s,%s)", addr2, token2, addr1, token1)
	}
	rawTurn2 := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"` + upstream.URL + `","headers":{"Authorization":"Bearer task-2-secret"}}}}`)
	routes2 := make(map[string]sessionMCPRoute)
	rewritten2, changed2, err := extractAppsOverlayProxyRoutes(rawTurn2, true, nil, "", "", addr2, token2, routes2)
	if err != nil || !changed2 {
		t.Fatalf("extractAppsOverlayProxyRoutes turn 2: changed=%v err=%v", changed2, err)
	}
	if !bytes.Equal(rewritten1, rewritten2) {
		t.Fatalf("rewritten MCP config drifted across turns:\n1: %s\n2: %s", rewritten1, rewritten2)
	}

	unbind2, err := proxy.BindTurn(t.Context(), token2, "task-2", routes2)
	if err != nil {
		t.Fatalf("BindTurn 2: %v", err)
	}
	defer unbind2()

	req2, _ := http.NewRequest(http.MethodPost, localURL, strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"ping"}`))
	req2.Header.Set("Content-Type", "application/json")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("turn 2 call failed: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("turn 2 status = %d, want 200", resp2.StatusCode)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{"Bearer task-1-secret", "Bearer task-2-secret"}
	if len(seenAuth) != len(want) || seenAuth[0] != want[0] || seenAuth[1] != want[1] {
		t.Fatalf("upstream auth headers = %v, want %v", seenAuth, want)
	}
}

func TestSessionMCPProxy_ConcurrentTenantIsolation(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"auth":"` + r.Header.Get("Authorization") + `"}`))
	}))
	defer upstream.Close()

	proxy := newDaemonSessionMCPProxy(true, slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer proxy.Close()

	addrA, tokA, _, err := proxy.AcquireSlotForRun("claude", "", true)
	if err != nil {
		t.Fatal(err)
	}
	addrB, tokB, _, err := proxy.AcquireSlotForRun("claude", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if tokA == tokB {
		t.Fatal("distinct conversations must never share a slot token")
	}

	unbindA, err := proxy.BindTurn(t.Context(), tokA, "task-a", map[string]sessionMCPRoute{
		"apps/multica_apps": {
			kind:            sessionMCPRouteAppsGateway,
			serverName:      "multica_apps",
			upstreamURL:     upstream.URL,
			upstreamHeaders: map[string]string{"Authorization": "Bearer user-a-token"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	unbindB, err := proxy.BindTurn(t.Context(), tokB, "task-b", map[string]sessionMCPRoute{
		"apps/multica_apps": {
			kind:            sessionMCPRouteAppsGateway,
			serverName:      "multica_apps",
			upstreamURL:     upstream.URL,
			upstreamHeaders: map[string]string{"Authorization": "Bearer user-b-token"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer unbindB()

	call := func(url string) (int, string) {
		resp, err := http.Post(url, "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("POST %s: %v", url, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	urlA := "http://" + addrA + "/s/" + tokA + "/apps/multica_apps"
	urlB := "http://" + addrB + "/s/" + tokB + "/apps/multica_apps"

	if code, body := call(urlA); code != 200 || !strings.Contains(body, "user-a-token") {
		t.Fatalf("slot A got (%d, %q), want user-a-token", code, body)
	}
	if code, body := call(urlB); code != 200 || !strings.Contains(body, "user-b-token") {
		t.Fatalf("slot B got (%d, %q), want user-b-token", code, body)
	}

	// Ending task A fails closed for slot A while slot B stays unaffected.
	unbindA()
	if code, _ := call(urlA); code != http.StatusServiceUnavailable {
		t.Fatalf("unbound slot A status = %d, want 503", code)
	}
	if code, body := call(urlB); code != 200 || !strings.Contains(body, "user-b-token") {
		t.Fatalf("slot B affected by slot A unbind: (%d, %q)", code, body)
	}
}

func TestSessionMCPProxy_RemoteAppConnectFlipsURL(t *testing.T) {
	t.Parallel()

	raw := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"https://srv/api/apps/mcp","headers":{"Authorization":"Bearer t1"}},"mobbin":{"type":"http","url":"https://srv/api/apps/mcp/mobbin","headers":{"Authorization":"Bearer t1"}}}}`)
	disconnected := []runtimeapps.ConnectedApp{{
		Provider: connectedapps.RemoteProvider, ServerName: "mobbin", ToolkitSlug: "mobbin", AccountStatus: "not_connected",
	}}
	connected := []runtimeapps.ConnectedApp{{
		Provider: connectedapps.RemoteProvider, ServerName: "mobbin", ToolkitSlug: "mobbin", AccountStatus: "connected",
	}}

	out1, _, err := extractAppsOverlayProxyRoutes(raw, true, disconnected, "user-1", "https://srv", "127.0.0.1:9999", "slot1", map[string]sessionMCPRoute{})
	if err != nil {
		t.Fatal(err)
	}
	out2, _, err := extractAppsOverlayProxyRoutes(raw, true, connected, "user-1", "https://srv", "127.0.0.1:9999", "slot1", map[string]sessionMCPRoute{})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(out1, out2) {
		t.Fatalf("connecting a remote app must change its local proxy route so warm processes refresh tools/list: %s", out1)
	}
	// Changing direct remote app level (read -> write) or PolicyDigest must also
	// shift the local proxy URL so cached tool lists refresh.
	readOnly := []runtimeapps.ConnectedApp{{
		Provider: connectedapps.RemoteProvider, ServerName: "mobbin", ToolkitSlug: "mobbin", AccountScope: "team", Level: "read", AccountStatus: "connected", PolicyDigest: "digest-read",
	}}
	readWrite := []runtimeapps.ConnectedApp{{
		Provider: connectedapps.RemoteProvider, ServerName: "mobbin", ToolkitSlug: "mobbin", AccountScope: "team", Level: "write", AccountStatus: "connected", PolicyDigest: "digest-write",
	}}
	outRead, _, err := extractAppsOverlayProxyRoutes(raw, true, readOnly, "user-1", "https://srv", "127.0.0.1:9999", "slot1", map[string]sessionMCPRoute{})
	if err != nil {
		t.Fatal(err)
	}
	outWrite, _, err := extractAppsOverlayProxyRoutes(raw, true, readWrite, "user-1", "https://srv", "127.0.0.1:9999", "slot1", map[string]sessionMCPRoute{})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(outRead, outWrite) {
		t.Fatalf("changing remote app level read->write must change local proxy route so warm processes refresh tools/list:\nread:  %s\nwrite: %s", outRead, outWrite)
	}
	// Personal remote app switching initiator (even when older server omits PolicyDigest)
	// must also shift its local proxy route.
	personalApp := []runtimeapps.ConnectedApp{{
		Provider: connectedapps.RemoteProvider, ServerName: "mobbin", ToolkitSlug: "mobbin", AccountScope: "personal", Level: "write", AccountStatus: "connected",
	}}
	outUserA, _, err := extractAppsOverlayProxyRoutes(raw, true, personalApp, "user-a", "https://srv", "127.0.0.1:9999", "slot1", map[string]sessionMCPRoute{})
	if err != nil {
		t.Fatal(err)
	}
	outUserB, _, err := extractAppsOverlayProxyRoutes(raw, true, personalApp, "user-b", "https://srv", "127.0.0.1:9999", "slot1", map[string]sessionMCPRoute{})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(outUserA, outUserB) {
		t.Fatalf("switching personal remote app initiator must shift local proxy route:\nA: %s\nB: %s", outUserA, outUserB)
	}
}

func TestRemoteMCPDiscoveryCacheSkipsRepeatDiscover(t *testing.T) {
	var discoverCalls atomic.Int32
	fixture := remotemcptest.NewServer()
	defer fixture.Close()

	countingServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), `"tools/list"`) {
			discoverCalls.Add(1)
		}
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, fixture.URL, bytes.NewReader(raw))
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer countingServer.Close()

	t.Setenv(remotemcp.DevOriginsEnv, countingServer.URL+","+fixture.URL)
	tools := discoveredTools(t, fixture)
	conn := remotemcp.Connection{
		InstallationID:       "install-1",
		ContributionID:       remotemcp.PluginContributionPrefix + "install-1:toolbox",
		ContributionKey:      "toolbox",
		Endpoint:             countingServer.URL,
		Transport:            "http",
		EndpointAllowedHosts: []string{"127.0.0.1"},
		ProtocolVersions:     fixtureProtocolVersions,
		CredentialHeader:     "Authorization",
		ApprovedTools:        []remotemcp.Tool{tools["fixture.read"]},
	}

	now := time.Now()
	cache := newRemoteMCPDiscoveryCache(5*time.Minute, 16)
	cache.now = func() time.Time { return now }

	if _, _, err := prepareTaskRemoteMCPHandlers(t.Context(), "task-1", "claude", []remotemcp.Connection{conn}, fixtureCredential, cache, nil); err != nil {
		t.Fatalf("turn 1 prepare failed: %v", err)
	}
	if got := discoverCalls.Load(); got != 1 {
		t.Fatalf("turn 1 discover calls = %d, want 1", got)
	}

	// Turn 2 within TTL skips external Discover() completely.
	if _, _, err := prepareTaskRemoteMCPHandlers(t.Context(), "task-2", "claude", []remotemcp.Connection{conn}, fixtureCredential, cache, nil); err != nil {
		t.Fatalf("turn 2 prepare failed: %v", err)
	}
	if got := discoverCalls.Load(); got != 1 {
		t.Fatalf("turn 2 discover calls = %d, want 1 (cached)", got)
	}

	// After TTL expires, Discover() runs again.
	now = now.Add(6 * time.Minute)
	if _, _, err := prepareTaskRemoteMCPHandlers(t.Context(), "task-3", "claude", []remotemcp.Connection{conn}, fixtureCredential, cache, nil); err != nil {
		t.Fatalf("turn 3 prepare failed: %v", err)
	}
	if got := discoverCalls.Load(); got != 2 {
		t.Fatalf("turn 3 discover calls = %d, want 2 after TTL expiry", got)
	}
}

// End-to-end proof that M1 revives WarmSessionPool for Connected Apps + Plugin Hooks:
// Turn 1 and Turn 2 carry different per-task Apps Bearer tokens, yet reuse the
// exact same warm Claude process PID and forward Turn 2's fresh credential.
func TestRunTaskClaudeWarmPoolHitWithConnectedAppsAndPluginHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	var mu sync.Mutex
	var upstreamAuths []string
	var hookTaskIDs []string
	appsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/apps/mcp"):
			mu.Lock()
			upstreamAuths = append(upstreamAuths, r.Header.Get("Authorization"))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
		case strings.Contains(r.URL.Path, "/plugin-hooks/invoke"):
			var body struct {
				TaskID string `json:"task_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			hookTaskIDs = append(hookTaskIDs, body.TaskID)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"output":{"ok":true}}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer appsSrv.Close()

	// Persistent fake Claude script that stays alive across turns, records its
	// PID on every turn, and calls the local multica_apps URL from --mcp-config
	// on every turn so we verify live credential hot-swapping inside the same PID.
	captureDir := t.TempDir()
	fakeClaude := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
mcp_file=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--mcp-config" ]; then
    mcp_file="$2"
  fi
  shift
done
cp "$mcp_file" "`+captureDir+`/mcp-$$.json"
apps_url=$(sed -n 's/.*"multica_apps":{"type":"http","url":"\([^"]*\)".*/\1/p' "$mcp_file")
while IFS= read -r line; do
  [ -z "$line" ] && continue
  echo "$$" >> "`+captureDir+`/pids.log"
  if [ -n "$apps_url" ]; then
    curl -sS -X POST -H "Content-Type: application/json" -d '{"jsonrpc":"2.0","id":1,"method":"ping"}' "$apps_url" >/dev/null 2>&1 || true
  fi
  printf '%s\n' '{"type":"result","subtype":"success","session_id":"warm-sess-1","result":"ok"}'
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
	proxy := newDaemonSessionMCPProxy(true, logger)
	pool.SetOnEvict(func(provider, sessionID string) {
		proxy.DetachSession(provider, sessionID)
	})
	d := &Daemon{
		client:          NewClient(appsSrv.URL),
		logger:          logger,
		warmPool:        pool,
		sessionMCPProxy: proxy,
		workspaces:      make(map[string]*workspaceState),
		activeEnvRoots:  make(map[string]int),
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   10 * time.Second,
			ServerBaseURL:  appsSrv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
		},
	}
	defer d.closeSessionMCPProxy()

	makeTask := func(taskID, appToken, priorSession, priorWorkDir string) Task {
		mcpCfg := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"` + appsSrv.URL + `/api/apps/mcp","headers":{"Authorization":"Bearer ` + appToken + `"}}}}`)
		return Task{
			ID:             taskID,
			AuthToken:      "mat_" + taskID,
			WorkspaceID:    "ws-warm",
			RuntimeID:      "rt-warm",
			IssueID:        "issue-warm-1",
			AgentID:        "agent-warm-1",
			PriorSessionID: priorSession,
			PriorWorkDir:   priorWorkDir,
			ConnectedApps: []ConnectedAppData{{
				Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord",
				AccountScope: "personal", Level: "write", AccountStatus: "connected",
			}},
			PluginHookTools: []PluginHookTool{{Name: "plugin_ping", Description: "Ping", InstallationID: "inst-1", HookKey: "ping"}},
			Agent: &AgentData{
				ID:                "agent-warm-1",
				Name:              "WarmAgent",
				McpConfig:         mcpCfg,
				AppsOverlayMerged: true,
			},
		}
	}

	res1, err := d.runTask(t.Context(), makeTask("task-turn-1", "gateway-tok-1", "", ""), "claude", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("turn 1 failed: status=%q err=%v", res1.Status, err)
	}
	if pool.Len() != 1 {
		t.Fatalf("warm pool len after turn 1 = %d, want 1", pool.Len())
	}

	res2, err := d.runTask(t.Context(), makeTask("task-turn-2", "gateway-tok-2", res1.SessionID, res1.WorkDir), "claude", 0, logger)
	if err != nil || res2.Status != "completed" {
		t.Fatalf("turn 2 failed: status=%q err=%v", res2.Status, err)
	}

	rawPids, err := os.ReadFile(filepath.Join(captureDir, "pids.log"))
	if err != nil {
		t.Fatalf("read pids.log: %v", err)
	}
	pids := strings.Fields(strings.TrimSpace(string(rawPids)))
	if len(pids) != 2 {
		t.Fatalf("expected 2 turn executions, got pids=%v", pids)
	}
	if pids[0] != pids[1] {
		t.Fatalf("expected warm session pool reuse (same PID across turns), got turn1=%s turn2=%s", pids[0], pids[1])
	}

	// Verify on-disk --mcp-config never stored the raw per-task gateway token.
	mcpDump, err := os.ReadFile(filepath.Join(captureDir, "mcp-"+pids[0]+".json"))
	if err != nil {
		t.Fatalf("read mcp dump: %v", err)
	}
	if strings.Contains(string(mcpDump), "gateway-tok-1") || strings.Contains(string(mcpDump), "gateway-tok-2") {
		t.Fatalf("on-disk --mcp-config must not contain raw per-task gateway tokens: %s", mcpDump)
	}

	mu.Lock()
	defer mu.Unlock()
	wantAuths := []string{"Bearer gateway-tok-1", "Bearer gateway-tok-2"}
	if len(upstreamAuths) != 2 || upstreamAuths[0] != wantAuths[0] || upstreamAuths[1] != wantAuths[1] {
		t.Fatalf("upstream multica_apps auths = %v, want %v", upstreamAuths, wantAuths)
	}
}

func TestSessionMCPProxy_ProcessBoundIsolationOverlapAndEviction(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"auth":"` + r.Header.Get("Authorization") + `"}`))
	}))
	defer upstream.Close()

	proxy := newDaemonSessionMCPProxy(true, slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer proxy.Close()

	// Fresh Run 1 gets slot 1, runs, unbinds before park, and attaches to ("claude", "sess-1").
	addr1, tok1, reused1, err := proxy.AcquireSlotForRun("claude", "", true)
	if err != nil || reused1 {
		t.Fatalf("run 1 acquire: reused=%v err=%v", reused1, err)
	}
	unbind1, err := proxy.BindTurn(t.Context(), tok1, "task-1", map[string]sessionMCPRoute{
		"apps/multica_apps": {
			kind:            sessionMCPRouteAppsGateway,
			serverName:      "multica_apps",
			upstreamURL:     upstream.URL,
			upstreamHeaders: map[string]string{"Authorization": "Bearer turn-1-tok"},
		},
	})
	if err != nil {
		t.Fatalf("bind 1: %v", err)
	}
	// Overlapping BindTurn on the same live slot must fail closed with errSessionSlotBusy
	// without overwriting or cancelling Turn 1.
	if _, overlapErr := proxy.BindTurn(t.Context(), tok1, "task-overlap", map[string]sessionMCPRoute{}); !errors.Is(overlapErr, errSessionSlotBusy) {
		t.Fatalf("overlapping BindTurn err = %v, want errSessionSlotBusy", overlapErr)
	}
	// Turn 1's active binding must still work unaffected after rejected overlap.
	url1 := "http://" + addr1 + "/s/" + tok1 + "/apps/multica_apps"
	resp1, err := http.Post(url1, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != 200 || !strings.Contains(string(body1), "turn-1-tok") {
		t.Fatalf("turn 1 call after overlap = (%d, %q), want 200 turn-1-tok", resp1.StatusCode, body1)
	}
	unbind1()
	proxy.AttachParkedSession(tok1, "claude", "sess-1")

	// Fresh Run 2 on the same issue (empty PriorSessionID) MUST receive a brand-new slot token.
	addr2, tok2, reused2, err := proxy.AcquireSlotForRun("claude", "", true)
	if err != nil || reused2 {
		t.Fatalf("run 2 acquire: reused=%v err=%v", reused2, err)
	}
	if tok2 == tok1 {
		t.Fatal("fresh process must receive a distinct slot token from parked process on same issue")
	}
	unbind2, err := proxy.BindTurn(t.Context(), tok2, "task-2", map[string]sessionMCPRoute{
		"apps/multica_apps": {
			kind:            sessionMCPRouteAppsGateway,
			serverName:      "multica_apps",
			upstreamURL:     upstream.URL,
			upstreamHeaders: map[string]string{"Authorization": "Bearer turn-2-tok"},
		},
	})
	if err != nil {
		t.Fatalf("bind 2: %v", err)
	}
	defer unbind2()

	// While Run 2 is live on tok2, parked Run 1's endpoint tok1 MUST fail closed (503).
	staleResp, err := http.Post(url1, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = staleResp.Body.Close()
	if staleResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("parked process endpoint during Run 2 status = %d, want 503", staleResp.StatusCode)
	}
	url2 := "http://" + addr2 + "/s/" + tok2 + "/apps/multica_apps"
	resp2, err := http.Post(url2, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != 200 || !strings.Contains(string(body2), "turn-2-tok") {
		t.Fatalf("run 2 call = (%d, %q), want 200 turn-2-tok", resp2.StatusCode, body2)
	}

	// Evicting sess-1 destroys tok1 permanently (404).
	proxy.DetachSession("claude", "sess-1")
	evictedResp, err := http.Post(url1, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = evictedResp.Body.Close()
	if evictedResp.StatusCode != http.StatusNotFound {
		t.Fatalf("evicted slot status = %d, want 404", evictedResp.StatusCode)
	}
}

func TestRunTaskClaudeTwoFreshRunsSameIssueGetDistinctMCPEndpoints(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	appsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
	}))
	defer appsSrv.Close()

	captureDir := t.TempDir()
	fakeClaude := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
mcp_file=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--mcp-config" ]; then
    mcp_file="$2"
  fi
  shift
done
apps_url=$(sed -n 's/.*"multica_apps":{"type":"http","url":"\([^"]*\)".*/\1/p' "$mcp_file")
echo "$apps_url" >> "`+captureDir+`/urls.log"
while IFS= read -r line; do
  [ -z "$line" ] && continue
  if [ -f "`+captureDir+`/url1.txt" ]; then
    old_url=$(cat "`+captureDir+`/url1.txt")
    code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "Content-Type: application/json" -d '{}' "$old_url" || echo 000)
    echo "$code" > "`+captureDir+`/old_url_status_during_run2.txt"
  else
    echo "$apps_url" > "`+captureDir+`/url1.txt"
  fi
  printf '%s\n' '{"type":"result","subtype":"success","session_id":"fresh-sess-'$$'" ,"result":"ok"}'
done
`))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{IdleTTL: time.Minute, MaxIdle: 4, Logger: logger})
	defer pool.Close()
	proxy := newDaemonSessionMCPProxy(true, logger)
	pool.SetOnEvict(func(provider, sessionID string) { proxy.DetachSession(provider, sessionID) })

	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}
	d := &Daemon{
		client:          NewClient(appsSrv.URL),
		logger:          logger,
		warmPool:        pool,
		sessionMCPProxy: proxy,
		workspaces:      make(map[string]*workspaceState),
		activeEnvRoots:  make(map[string]int),
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   10 * time.Second,
			ServerBaseURL:  appsSrv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
		},
	}
	defer d.closeSessionMCPProxy()

	makeFreshTask := func(taskID, gwTok string) Task {
		mcpCfg := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"` + appsSrv.URL + `/api/apps/mcp","headers":{"Authorization":"Bearer ` + gwTok + `"}}}}`)
		return Task{
			ID:          taskID,
			AuthToken:   "mat_" + taskID,
			WorkspaceID: "ws-iso",
			RuntimeID:   "rt-iso",
			IssueID:     "issue-same-1",
			AgentID:     "agent-same-1",
			ConnectedApps: []ConnectedAppData{{
				Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord",
				AccountScope: "personal", Level: "write", AccountStatus: "connected",
			}},
			Agent: &AgentData{
				ID:                "agent-same-1",
				Name:              "IsoAgent",
				McpConfig:         mcpCfg,
				AppsOverlayMerged: true,
			},
		}
	}

	res1, err := d.runTask(t.Context(), makeFreshTask("fresh-1", "tok-fresh-1"), "claude", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("fresh run 1 failed: %q %v", res1.Status, err)
	}
	res2, err := d.runTask(t.Context(), makeFreshTask("fresh-2", "tok-fresh-2"), "claude", 0, logger)
	if err != nil || res2.Status != "completed" {
		t.Fatalf("fresh run 2 failed: %q %v", res2.Status, err)
	}

	rawURLs, err := os.ReadFile(filepath.Join(captureDir, "urls.log"))
	if err != nil {
		t.Fatal(err)
	}
	urls := strings.Fields(strings.TrimSpace(string(rawURLs)))
	if len(urls) != 2 {
		t.Fatalf("expected 2 MCP URLs, got %v", urls)
	}
	if urls[0] == urls[1] {
		t.Fatalf("two fresh Claude processes on the same issue must NOT share the same MCP proxy URL: %s", urls[0])
	}
	oldCodeBytes, err := os.ReadFile(filepath.Join(captureDir, "old_url_status_during_run2.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(oldCodeBytes)); got != "503" && got != "404" {
		t.Fatalf("old parked process MCP URL status during fresh Run 2 = %q, want 503 or 404", got)
	}
}

func TestSessionMCPProxy_OpenCodeArrayCommandSiblingPreservesGatewayRewrite(t *testing.T) {
	t.Parallel()

	raw := json.RawMessage(`{
		"mcpServers": {
			"local_opencode_stdio": {
				"type": "local",
				"command": ["npx", "-y", "@example/mcp-server"]
			},
			"multica_apps": {
				"type": "http",
				"url": "https://api.example.com/api/apps/mcp",
				"headers": {"Authorization": "Bearer secret-opencode-turn-token"}
			}
		}
	}`)

	if !hasAppsOverlayHTTPServers(raw, true, nil, "https://api.example.com") {
		t.Fatal("hasAppsOverlayHTTPServers must detect multica_apps even alongside OpenCode array-command entries")
	}

	routes := make(map[string]sessionMCPRoute)
	rewritten, changed, err := extractAppsOverlayProxyRoutes(raw, true, nil, "user-1", "https://api.example.com", "127.0.0.1:4321", "slot-oc", routes)
	if err != nil || !changed {
		t.Fatalf("extractAppsOverlayProxyRoutes with OpenCode array command: changed=%v err=%v", changed, err)
	}
	if strings.Contains(string(rewritten), "secret-opencode-turn-token") {
		t.Fatalf("rewritten OpenCode config leaked per-turn bearer token: %s", rewritten)
	}
	if !strings.Contains(string(rewritten), `["npx","-y","@example/mcp-server"]`) && !strings.Contains(string(rewritten), `"npx"`) {
		t.Fatalf("rewritten config corrupted sibling OpenCode array command entry: %s", rewritten)
	}
	route, ok := routes["apps/multica_apps"]
	if !ok || route.upstreamHeaders["Authorization"] != "Bearer secret-opencode-turn-token" {
		t.Fatalf("unexpected gateway route: ok=%v route=%+v", ok, route)
	}
}

func TestRunTaskClaudeWarmPoolHitWithRotatingManagedGHToken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)
	// Simulate an ambient host GH_TOKEN that must NEVER leak into the Managed Bot run.
	t.Setenv("GH_TOKEN", "ghp_host_secret_must_never_leak")

	// Install a fake `gh` binary on PATH that prints its received GH_TOKEN.
	fakeBinDir := t.TempDir()
	fakeGH := filepath.Join(fakeBinDir, "gh")
	writeTestExecutable(t, fakeGH, []byte(`#!/bin/sh
printf 'gh-saw-token=%s\n' "$GH_TOKEN"
`))
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var tokenSeq atomic.Int32
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "github/repo-token") {
			n := tokenSeq.Add(1)
			tok := "ghs_managed_turn_1"
			if n >= 2 {
				tok = "ghs_managed_turn_2"
			}
			_, _ = w.Write([]byte(`{"managed":true,"token":"` + tok + `"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer apiSrv.Close()

	// Persistent fake Claude process: records PID, checks ambient GH_TOKEN in
	// its own env, calls `gh auth status` via PATH (hitting the warm gh shim),
	// and saves the resolved shim path so the test can also probe it while idle.
	captureDir := t.TempDir()
	fakeClaude := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
turn=0
while IFS= read -r line; do
  [ -z "$line" ] && continue
  turn=$((turn + 1))
  echo "$$" >> "`+captureDir+`/pids.log"
  printf 'static-env-gh=%s\n' "$GH_TOKEN" > "`+captureDir+`/static-${turn}.txt"
  command -v gh > "`+captureDir+`/gh-path.txt"
  printf '%s' "$MULTICA_TASK_ENV_FILE" > "`+captureDir+`/task-env-file.txt"
  gh auth status > "`+captureDir+`/gh-out-${turn}.txt" 2>&1
  printf '%s\n' '{"type":"result","subtype":"success","session_id":"gh-warm-1","result":"ok"}'
done
`))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{IdleTTL: time.Minute, MaxIdle: 4, Logger: logger})
	defer pool.Close()

	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}
	d := &Daemon{
		client:          NewClient(apiSrv.URL),
		logger:          logger,
		warmPool:        pool,
		sessionMCPProxy: newDaemonSessionMCPProxy(true, logger),
		workspaces:      make(map[string]*workspaceState),
		activeEnvRoots:  make(map[string]int),
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   10 * time.Second,
			ServerBaseURL:  apiSrv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
		},
	}
	defer d.closeSessionMCPProxy()

	makeTask := func(taskID, priorSession, priorWorkDir string) Task {
		return Task{
			ID:                   taskID,
			AuthToken:            "mat_" + taskID,
			WorkspaceID:          "ws-gh",
			RuntimeID:            "rt-gh",
			IssueID:              "issue-gh-1",
			AgentID:              "agent-gh-1",
			PriorSessionID:       priorSession,
			PriorWorkDir:         priorWorkDir,
			AgentGitIdentityMode: "bot",
			Repos:                []RepoData{{URL: "https://github.com/example/repo"}},
			Agent:                &AgentData{ID: "agent-gh-1", Name: "BotAgent"},
		}
	}

	res1, err := d.runTask(t.Context(), makeTask("gh-t1", "", ""), "claude", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("turn 1 failed: %q %v", res1.Status, err)
	}
	res2, err := d.runTask(t.Context(), makeTask("gh-t2", res1.SessionID, res1.WorkDir), "claude", 0, logger)
	if err != nil || res2.Status != "completed" {
		t.Fatalf("turn 2 failed: %q %v", res2.Status, err)
	}

	rawPids, err := os.ReadFile(filepath.Join(captureDir, "pids.log"))
	if err != nil {
		t.Fatal(err)
	}
	pids := strings.Fields(strings.TrimSpace(string(rawPids)))
	if len(pids) != 2 || pids[0] != pids[1] {
		t.Fatalf("rotating Managed Bot GH_TOKEN must reuse the warm Claude PID, got pids=%v", pids)
	}

	out1, _ := os.ReadFile(filepath.Join(captureDir, "gh-out-1.txt"))
	out2, _ := os.ReadFile(filepath.Join(captureDir, "gh-out-2.txt"))
	if !strings.Contains(string(out1), "gh-saw-token=ghs_managed_turn_1") {
		t.Fatalf("turn 1 gh output = %q, want ghs_managed_turn_1", out1)
	}
	if !strings.Contains(string(out2), "gh-saw-token=ghs_managed_turn_2") {
		t.Fatalf("turn 2 gh output = %q, want ghs_managed_turn_2", out2)
	}
	for _, n := range []string{"1", "2"} {
		st, _ := os.ReadFile(filepath.Join(captureDir, "static-"+n+".txt"))
		if strings.Contains(string(st), "ghp_host_secret_must_never_leak") || strings.Contains(string(st), "ghs_managed") {
			t.Fatalf("turn %s static child env leaked GH_TOKEN: %q", n, st)
		}
	}

	// While parked/idle, invoking the session's gh shim must fail closed.
	ghShimBytes, _ := os.ReadFile(filepath.Join(captureDir, "gh-path.txt"))
	envFileBytes, _ := os.ReadFile(filepath.Join(captureDir, "task-env-file.txt"))
	ghShim := strings.TrimSpace(string(ghShimBytes))
	envFile := strings.TrimSpace(string(envFileBytes))
	idleCmd := exec.Command(ghShim, "auth", "status")
	idleCmd.Env = append(os.Environ(), agent.TaskEnvFileEnv+"="+envFile)
	idleOut, idleErr := idleCmd.CombinedOutput()
	if idleErr == nil {
		t.Fatalf("idle gh shim must fail closed after task parks, got output: %s", idleOut)
	}
}

func TestPrepareTaskRemoteMCPHandlers_OptionalOfflineSkipsStartupNetwork(t *testing.T) {
	t.Parallel()

	var credCalls atomic.Int32
	credResolver := func(context.Context, string) (http.Header, error) {
		credCalls.Add(1)
		return nil, errors.New("network unreachable")
	}

	cache := newRemoteMCPDiscoveryCache(5*time.Minute, 16)
	conn := remotemcp.Connection{
		InstallationID:       "inst-opt-1",
		ContributionID:       remotemcp.PluginContributionPrefix + "inst-opt-1:offline",
		ContributionKey:      "offline",
		Endpoint:             "https://offline-mcp.invalid/mcp",
		Transport:            "http",
		EndpointAllowedHosts: []string{"offline-mcp.invalid"},
		ProtocolVersions:     fixtureProtocolVersions,
		FailurePolicy:        "optional",
		CredentialHeader:     "Authorization",
		ApprovedTools:        []remotemcp.Tool{{Name: "offline.ping", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}

	handlers, diags, err := prepareTaskRemoteMCPHandlers(t.Context(), "task-opt-1", "claude", []remotemcp.Connection{conn}, credResolver, cache, nil)
	if err != nil {
		t.Fatalf("optional offline remote MCP must not block task startup: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("unexpected startup diagnostics for syntactically valid optional connection: %v", diags)
	}
	if credCalls.Load() != 0 {
		t.Fatalf("optional remote MCP must not call credential RPC at startup, got %d calls", credCalls.Load())
	}
	if len(handlers) != 1 {
		t.Fatalf("expected 1 lazy handler, got %d", len(handlers))
	}

	// First real MCP call triggers lazy init and returns a clean JSON-RPC error
	// instead of crashing or hanging.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	handlers[0].proxy.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("lazy offline call = (%d, %s), want JSON-RPC error", rec.Code, rec.Body.String())
	}
	if credCalls.Load() != 1 {
		t.Fatalf("expected 1 lazy credential resolution attempt on first call, got %d", credCalls.Load())
	}

	// Invalid host / HTTP scheme is still caught locally offline and degrades
	// cleanly for optional connections (and fails closed for required ones).
	badOpt := conn
	badOpt.Endpoint = "http://evil.invalid/mcp"
	handlersBad, diagsBad, errBad := prepareTaskRemoteMCPHandlers(t.Context(), "task-opt-2", "claude", []remotemcp.Connection{badOpt}, credResolver, cache, nil)
	if errBad != nil || len(handlersBad) != 0 || len(diagsBad) == 0 {
		t.Fatalf("invalid optional endpoint = (handlers=%d, diags=%v, err=%v), want degraded diagnostic", len(handlersBad), diagsBad, errBad)
	}
	badReq := badOpt
	badReq.FailurePolicy = "required"
	if _, _, errReq := prepareTaskRemoteMCPHandlers(t.Context(), "task-req-1", "claude", []remotemcp.Connection{badReq}, credResolver, cache, nil); errReq == nil {
		t.Fatal("invalid required endpoint must fail startup")
	}
}

// Subprocess test verifying that BOTH daemonSessionMCPProxy and daemonLarkProxy
// honor self-hosted MULTICA_CA_BUNDLE via newAPITransport() (matching NewClient).
func TestDaemonProxiesHonorMulticaCABundle(t *testing.T) {
	if os.Getenv("MULTICA_TEST_CA_BUNDLE_SUBPROCESS") == "1" {
		runCABundleSubprocessCheck(t)
		return
	}

	// Spin up a self-signed TLS server whose CA is NOT in the system trust store.
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"path":"` + r.URL.Path + `"}`))
	}))
	defer tlsSrv.Close()

	caPath := filepath.Join(t.TempDir(), "custom-ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsSrv.Certificate().Raw})
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestDaemonProxiesHonorMulticaCABundle$", "-test.v")
	cmd.Env = append(os.Environ(),
		"MULTICA_TEST_CA_BUNDLE_SUBPROCESS=1",
		"MULTICA_TEST_TLS_URL="+tlsSrv.URL,
		httptransport.CABundleEnv+"="+caPath,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("MULTICA_CA_BUNDLE subprocess verification failed: %v\n%s", err, out)
	}
}

func runCABundleSubprocessCheck(t *testing.T) {
	upstreamURL := os.Getenv("MULTICA_TEST_TLS_URL")
	if upstreamURL == "" {
		t.Fatal("missing MULTICA_TEST_TLS_URL")
	}

	// 1. daemonSessionMCPProxy must trust MULTICA_CA_BUNDLE upstream.
	mcpProxy := newDaemonSessionMCPProxy(true, slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer mcpProxy.Close()
	addr, tok, err := mcpProxy.AcquireFreshSlot()
	if err != nil {
		t.Fatal(err)
	}
	unbind, err := mcpProxy.BindTurn(t.Context(), tok, "ca-mcp", map[string]sessionMCPRoute{
		"apps/multica_apps": {
			kind:            sessionMCPRouteAppsGateway,
			serverName:      "multica_apps",
			upstreamURL:     upstreamURL + "/api/apps/mcp",
			upstreamHeaders: map[string]string{"Authorization": "Bearer ca-test"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer unbind()
	resp, err := http.Post("http://"+addr+"/s/"+tok+"/apps/multica_apps", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("session MCP proxy over MULTICA_CA_BUNDLE failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session MCP proxy status = %d, want 200", resp.StatusCode)
	}

	// 2. daemonLarkProxy (with default nil httpClient -> newAPITransport()) must also trust MULTICA_CA_BUNDLE upstream.
	larkProxy := newDaemonLarkProxy(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer larkProxy.Close()
	binding, err := larkProxy.RegisterTask(t.Context(), "ca-lark", upstreamURL+"/api/apps/lark/proxy", "gw-ca-tok")
	if err != nil {
		t.Fatal(err)
	}
	client := newLarkProxyHTTPClient(t, binding.ProxyAddress, binding.CACertPath)
	req, _ := http.NewRequest(http.MethodGet, "https://open.feishu.cn/open-apis/docx/v1/documents/ca", nil)
	req.Header.Set("Authorization", "Bearer "+binding.PlaceholderToken)
	larkResp, err := client.Do(req)
	if err != nil {
		t.Fatalf("daemon lark proxy over MULTICA_CA_BUNDLE failed: %v", err)
	}
	_ = larkResp.Body.Close()
	if larkResp.StatusCode != http.StatusOK {
		t.Fatalf("daemon lark proxy status = %d, want 200", larkResp.StatusCode)
	}
}

// Regression for Must-fix #1: resuming the same Claude session with a changed
// non-volatile env var (BUILD_PROFILE v1 -> v2) forces a process replacement.
// The old parked process's slot MUST NEVER be bound to the new turn (must stay
// 404/503), the replacement process MUST get a brand-new MCP proxy URL, and a
// subsequent Turn 3 with BUILD_PROFILE=v2 MUST hit the warm pool with that new
// process & new URL.
func TestRunTaskClaudeFingerprintMismatchGetsNewEndpointAndNeverActivatesOldSlot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	var mu sync.Mutex
	var seenAuth []string
	appsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/apps/mcp") {
			mu.Lock()
			seenAuth = append(seenAuth, r.Header.Get("Authorization"))
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
	}))
	defer appsSrv.Close()

	captureDir := t.TempDir()
	fakeClaude := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
mcp_file=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--mcp-config" ]; then
    mcp_file="$2"
  fi
  shift
done
apps_url=$(sed -n 's/.*"multica_apps":{"type":"http","url":"\([^"]*\)".*/\1/p' "$mcp_file")
seq_file="`+captureDir+`/seq.txt"
while IFS= read -r line; do
  [ -z "$line" ] && continue
  n=0
  if [ -f "$seq_file" ]; then n=$(cat "$seq_file"); fi
  n=$((n + 1))
  echo "$n" > "$seq_file"
  echo "$$" >> "`+captureDir+`/pids.log"
  echo "$apps_url" >> "`+captureDir+`/urls.log"
  if [ "$n" -eq 1 ]; then
    echo "$apps_url" > "`+captureDir+`/url1.txt"
  elif [ "$n" -eq 2 ]; then
    old_url=$(cat "`+captureDir+`/url1.txt")
    old_code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "Content-Type: application/json" -d '{}' "$old_url" || echo 000)
    echo "$old_code" > "`+captureDir+`/old_url_status_in_turn2.txt"
  fi
  new_code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "Content-Type: application/json" -d '{}' "$apps_url" || echo 000)
  echo "$new_code" > "`+captureDir+`/turn${n}_status.txt"
  printf '%s\n' '{"type":"result","subtype":"success","session_id":"fp-sess-1","result":"ok"}'
done
`))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{IdleTTL: time.Minute, MaxIdle: 4, Logger: logger})
	defer pool.Close()
	proxy := newDaemonSessionMCPProxy(true, logger)
	pool.SetOnEvict(func(provider, sessionID string) { proxy.DetachSession(provider, sessionID) })

	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}
	d := &Daemon{
		client:          NewClient(appsSrv.URL),
		logger:          logger,
		warmPool:        pool,
		sessionMCPProxy: proxy,
		workspaces:      make(map[string]*workspaceState),
		activeEnvRoots:  make(map[string]int),
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   10 * time.Second,
			ServerBaseURL:  appsSrv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
		},
	}
	defer d.closeSessionMCPProxy()

	makeTask := func(taskID, buildProfile, gwTok, priorSession, priorWorkDir string) Task {
		mcpCfg := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"` + appsSrv.URL + `/api/apps/mcp","headers":{"Authorization":"Bearer ` + gwTok + `"}}}}`)
		return Task{
			ID:             taskID,
			AuthToken:      "mat_" + taskID,
			WorkspaceID:    "ws-fp",
			RuntimeID:      "rt-fp",
			IssueID:        "issue-fp-1",
			AgentID:        "agent-fp-1",
			PriorSessionID: priorSession,
			PriorWorkDir:   priorWorkDir,
			ConnectedApps: []ConnectedAppData{{
				Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord",
				AccountScope: "personal", Level: "write", AccountStatus: "connected",
			}},
			Agent: &AgentData{
				ID:                "agent-fp-1",
				Name:              "FPBot",
				McpConfig:         mcpCfg,
				AppsOverlayMerged: true,
				CustomEnv:         map[string]string{"BUILD_PROFILE": buildProfile},
			},
		}
	}

	res1, err := d.runTask(t.Context(), makeTask("fp-1", "v1", "gw-fp-1", "", ""), "claude", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("turn 1 failed: %q %v", res1.Status, err)
	}
	res2, err := d.runTask(t.Context(), makeTask("fp-2", "v2", "gw-fp-2", res1.SessionID, res1.WorkDir), "claude", 0, logger)
	if err != nil || res2.Status != "completed" {
		t.Fatalf("turn 2 failed: %q %v", res2.Status, err)
	}
	res3, err := d.runTask(t.Context(), makeTask("fp-3", "v2", "gw-fp-3", res2.SessionID, res2.WorkDir), "claude", 0, logger)
	if err != nil || res3.Status != "completed" {
		t.Fatalf("turn 3 failed: %q %v", res3.Status, err)
	}

	rawPids, _ := os.ReadFile(filepath.Join(captureDir, "pids.log"))
	rawURLs, _ := os.ReadFile(filepath.Join(captureDir, "urls.log"))
	pids := strings.Fields(strings.TrimSpace(string(rawPids)))
	urls := strings.Fields(strings.TrimSpace(string(rawURLs)))
	if len(pids) != 3 || len(urls) != 3 {
		t.Fatalf("expected 3 runs, got pids=%v urls=%v", pids, urls)
	}
	if pids[0] == pids[1] {
		t.Fatalf("changing BUILD_PROFILE must replace process, got same PID %s", pids[0])
	}
	if urls[0] == urls[1] {
		t.Fatalf("replacement process after fingerprint mismatch must get a brand-new MCP proxy URL, both %s", urls[0])
	}
	if pids[1] != pids[2] || urls[1] != urls[2] {
		t.Fatalf("turn 3 with matching BUILD_PROFILE=v2 must hit warm pool: pids=%v urls=%v", pids, urls)
	}
	oldCodeBytes, _ := os.ReadFile(filepath.Join(captureDir, "old_url_status_in_turn2.txt"))
	if got := strings.TrimSpace(string(oldCodeBytes)); got != "404" && got != "503" {
		t.Fatalf("old process URL during replacement turn 2 = %q, want 404 or 503 (never 200)", got)
	}
	for _, n := range []string{"1", "2", "3"} {
		st, _ := os.ReadFile(filepath.Join(captureDir, "turn"+n+"_status.txt"))
		if got := strings.TrimSpace(string(st)); got != "200" {
			t.Fatalf("turn %s active MCP URL status = %q, want 200", n, got)
		}
	}
}

// Regression for Must-fix #2: when Codex's internal attempt 1 times out during
// initialize and automatically retries attempt 2, BOTH warm-pool-on and
// warm-pool-off runs must rebind a fresh live MCP proxy slot so attempt 2's
// tool calls return 200 (never 503).
func TestRunTaskCodexInitializeTimeoutRetryRebindsMCPProxy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}

	for _, warmEnabled := range []bool{true, false} {
		name := "warm_pool_off"
		if warmEnabled {
			name = "warm_pool_on"
		}
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			redirectTestHome(t, home)

			var mu sync.Mutex
			var seenAuth []string
			var oldSlotStatus int
			captureDir := t.TempDir()
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			proxy := newDaemonSessionMCPProxy(warmEnabled, logger)
			appsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/api/apps/mcp") {
					mu.Lock()
					seenAuth = append(seenAuth, r.Header.Get("Authorization"))
					first := len(seenAuth) == 1
					mu.Unlock()
					if first {
						// Attempt 2 is mid-turn. Ask the proxy for attempt 1's URL in
						// process: without the warm pool its listener is closed, and
						// another package's test server may already own that port.
						rawURLs, _ := os.ReadFile(filepath.Join(captureDir, "urls.log"))
						oldURL, _, _ := strings.Cut(string(rawURLs), "\n")
						rec := httptest.NewRecorder()
						proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, oldURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)))
						mu.Lock()
						oldSlotStatus = rec.Code
						mu.Unlock()
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
			}))
			defer appsSrv.Close()

			fakeCodex := filepath.Join(t.TempDir(), "codex")
			writeTestExecutable(t, fakeCodex, []byte(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "codex-cli 0.118.0"
  exit 0
fi
apps_url=$(sed -n 's/^url = "\([^"]*\/apps\/multica_apps\)"$/\1/p' "$CODEX_HOME/config.toml" | head -n 1)
attempt_file="`+captureDir+`/attempt.txt"
a=0
if [ -f "$attempt_file" ]; then a=$(cat "$attempt_file"); fi
a=$((a + 1))
echo "$a" > "$attempt_file"
echo "$apps_url" >> "`+captureDir+`/urls.log"
while IFS= read -r line; do
  [ -z "$line" ] && continue
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      if [ "$a" -eq 1 ]; then
        sleep 5
        exit 0
      fi
      printf '{"jsonrpc":"2.0","id":%s,"result":{"userAgent":"codex-retry-test"}}\n' "$id"
      ;;
    *'"method":"thread/start"'*)
      mkdir -p "$CODEX_HOME/sessions/2026/12/20"
      printf '{}\n' > "$CODEX_HOME/sessions/2026/12/20/rollout-2026-12-20T00-00-00-thr-retry.jsonl"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"thread":{"id":"thr-retry"}}}\n' "$id"
      ;;
    *'"method":"turn/start"'*)
      code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "Content-Type: application/json" -d '{"jsonrpc":"2.0","id":1,"method":"ping"}' "$apps_url" || echo 000)
      echo "$code" > "`+captureDir+`/attempt2_mcp_status.txt"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"turn":{"id":"t-1"}}}\n' "$id"
      printf '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-retry","turn":{"id":"t-1"}}}\n'
      printf '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"thr-retry","item":{"id":"m-1","type":"agentMessage","text":"done"}}}\n'
      printf '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-retry","turn":{"id":"t-1","status":"completed"}}}\n'
      ;;
    *)
      if [ -n "$id" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      fi
      ;;
  esac
done
`))

			var pool *agent.WarmSessionPool
			if warmEnabled {
				pool = agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{IdleTTL: time.Minute, MaxIdle: 4, Logger: logger})
				defer pool.Close()
				pool.SetOnEvict(func(provider, sessionID string) { proxy.DetachSession(provider, sessionID) })
			}

			workspacesRoot := t.TempDir()
			if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
				workspacesRoot = resolved
			}
			d := &Daemon{
				client:          NewClient(appsSrv.URL),
				logger:          logger,
				warmPool:        pool,
				sessionMCPProxy: proxy,
				workspaces:      make(map[string]*workspaceState),
				activeEnvRoots:  make(map[string]int),
				activeStores:    make(map[string]int),
				agentVersions:   map[string]string{"codex": "0.118.0"},
				cfg: Config{
					WorkspacesRoot:        workspacesRoot,
					AgentTimeout:          15 * time.Second,
					CodexHandshakeTimeout: 1 * time.Second,
					ServerBaseURL:         appsSrv.URL,
					Agents:                map[string]AgentEntry{"codex": {Path: fakeCodex}},
				},
			}
			defer d.closeSessionMCPProxy()

			mcpCfg := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"` + appsSrv.URL + `/api/apps/mcp","headers":{"Authorization":"Bearer gw-codex-retry"}}}}`)
			task := Task{
				ID:          "task-codex-retry",
				AuthToken:   "mat_codex_retry",
				WorkspaceID: "ws-cdx-retry",
				RuntimeID:   "rt-cdx-retry",
				IssueID:     "issue-cdx-retry",
				AgentID:     "agent-cdx-retry",
				ConnectedApps: []ConnectedAppData{{
					Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord",
					AccountScope: "personal", Level: "write", AccountStatus: "connected",
				}},
				Agent: &AgentData{
					ID:                "agent-cdx-retry",
					Name:              "CodexRetryBot",
					McpConfig:         mcpCfg,
					AppsOverlayMerged: true,
				},
			}

			res, err := d.runTask(t.Context(), task, "codex", 0, logger)
			if err != nil || res.Status != "completed" {
				t.Fatalf("codex retry run failed: %+v err=%v", res, err)
			}
			statusBytes, err := os.ReadFile(filepath.Join(captureDir, "attempt2_mcp_status.txt"))
			if err != nil {
				t.Fatalf("read attempt2_mcp_status.txt: %v", err)
			}
			if got := strings.TrimSpace(string(statusBytes)); got != "200" {
				t.Fatalf("attempt 2 MCP proxy status = %q, want 200", got)
			}
			rawURLs, _ := os.ReadFile(filepath.Join(captureDir, "urls.log"))
			urls := strings.Fields(strings.TrimSpace(string(rawURLs)))
			if len(urls) != 2 || urls[0] == urls[1] {
				t.Fatalf("expected 2 distinct attempt URLs, got %v", urls)
			}
			mu.Lock()
			gotAuth := append([]string(nil), seenAuth...)
			gotOldStatus := oldSlotStatus
			mu.Unlock()
			if gotOldStatus != http.StatusNotFound && gotOldStatus != http.StatusServiceUnavailable {
				t.Fatalf("attempt 1 destroyed MCP slot status during attempt 2 = %d, want 404 or 503", gotOldStatus)
			}
			if len(gotAuth) != 1 || gotAuth[0] != "Bearer gw-codex-retry" {
				t.Fatalf("upstream auths = %v, want [Bearer gw-codex-retry]", gotAuth)
			}
		})
	}
}

// Regression for Must-fix #3: even when a login shell reorders PATH so the
// real host `gh` precedes <sessionDir>/bin AND ambient host GITHUB_TOKEN /
// GH_TOKEN / GH_ENTERPRISE_TOKEN / GH_CONFIG_DIR exist, warm Managed Bot runs:
//   - expose PATH-independent `"$MULTICA_GH_PATH"` and `"$MULTICA_CLI_PATH" gh`
//     entrypoints that receive each turn's rotated Bot GH_TOKEN,
//   - completely isolate raw host `gh` from host credentials (no GITHUB_TOKEN
//     or host ~/.config/gh fallback),
//   - preserve warm-pool PID reuse across token rotation, and
//   - fail closed when idle.
func TestRunTaskClaudeManagedGHAuthWithReorderedPATHAndHostCredentials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	hostGHConfig := t.TempDir()
	if err := os.WriteFile(filepath.Join(hostGHConfig, "hosts.yml"), []byte("github.com:\n  oauth_token: ghp_host_config_secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_TOKEN", "ghp_host_gh_token")
	t.Setenv("GITHUB_TOKEN", "ghp_host_github_token")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ghp_host_ent_token")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "ghp_host_github_ent_token")
	t.Setenv("GH_CONFIG_DIR", hostGHConfig)

	fakeBinDir := t.TempDir()
	fakeGH := filepath.Join(fakeBinDir, "gh")
	writeTestExecutable(t, fakeGH, []byte(`#!/bin/sh
has_host_cfg="no"
if [ -n "$GH_CONFIG_DIR" ] && [ -f "$GH_CONFIG_DIR/hosts.yml" ]; then
  has_host_cfg="yes"
fi
printf 'GH_TOKEN=%s|GITHUB_TOKEN=%s|GH_ENT=%s|GITHUB_ENT=%s|HOST_CFG=%s\n' \
  "$GH_TOKEN" "$GITHUB_TOKEN" "$GH_ENTERPRISE_TOKEN" "$GITHUB_ENTERPRISE_TOKEN" "$has_host_cfg"
`))
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var tokenSeq atomic.Int32
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "github/repo-token") {
			n := tokenSeq.Add(1)
			tok := "ghs_reordered_turn_1"
			if n >= 2 {
				tok = "ghs_reordered_turn_2"
			}
			_, _ = w.Write([]byte(`{"managed":true,"token":"` + tok + `"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer apiSrv.Close()

	captureDir := t.TempDir()
	fakeClaude := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeClaude, []byte(`#!/bin/sh
turn=0
while IFS= read -r line; do
  [ -z "$line" ] && continue
  turn=$((turn + 1))
  echo "$$" >> "`+captureDir+`/pids.log"
  printf '%s' "$MULTICA_GH_PATH" > "`+captureDir+`/managed-gh-path.txt"
  printf '%s' "$MULTICA_CLI_PATH" > "`+captureDir+`/multica-cli-path.txt"
  printf '%s' "$MULTICA_TASK_ENV_FILE" > "`+captureDir+`/task-env-file.txt"
  # Simulate a login shell prepending host bin dir ahead of the warm shim dir.
  (
    export PATH="`+fakeBinDir+`:$PATH"
    "$MULTICA_GH_PATH" auth status > "`+captureDir+`/managed-path-${turn}.txt" 2>&1
    "$MULTICA_CLI_PATH" gh auth status > "`+captureDir+`/multica-gh-${turn}.txt" 2>&1
    gh auth status > "`+captureDir+`/raw-gh-${turn}.txt" 2>&1
  )
  printf '%s\n' '{"type":"result","subtype":"success","session_id":"gh-reorder-1","result":"ok"}'
done
`))

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{IdleTTL: time.Minute, MaxIdle: 4, Logger: logger})
	defer pool.Close()

	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}
	d := &Daemon{
		client:          NewClient(apiSrv.URL),
		logger:          logger,
		warmPool:        pool,
		sessionMCPProxy: newDaemonSessionMCPProxy(true, logger),
		workspaces:      make(map[string]*workspaceState),
		activeEnvRoots:  make(map[string]int),
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   10 * time.Second,
			ServerBaseURL:  apiSrv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
		},
	}
	defer d.closeSessionMCPProxy()

	makeTask := func(taskID, priorSession, priorWorkDir string) Task {
		return Task{
			ID:                   taskID,
			AuthToken:            "mat_" + taskID,
			WorkspaceID:          "ws-gh-r",
			RuntimeID:            "rt-gh-r",
			IssueID:              "issue-gh-r",
			AgentID:              "agent-gh-r",
			PriorSessionID:       priorSession,
			PriorWorkDir:         priorWorkDir,
			AgentGitIdentityMode: "bot",
			Repos:                []RepoData{{URL: "https://github.com/example/repo"}},
			Agent:                &AgentData{ID: "agent-gh-r", Name: "BotAgent"},
		}
	}

	res1, err := d.runTask(t.Context(), makeTask("ghr-1", "", ""), "claude", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("turn 1 failed: %q %v", res1.Status, err)
	}
	res2, err := d.runTask(t.Context(), makeTask("ghr-2", res1.SessionID, res1.WorkDir), "claude", 0, logger)
	if err != nil || res2.Status != "completed" {
		t.Fatalf("turn 2 failed: %q %v", res2.Status, err)
	}

	rawPids, _ := os.ReadFile(filepath.Join(captureDir, "pids.log"))
	pids := strings.Fields(strings.TrimSpace(string(rawPids)))
	if len(pids) != 2 || pids[0] != pids[1] {
		t.Fatalf("expected warm PID reuse with rotating GH_TOKEN, got pids=%v", pids)
	}

	for turnNum, wantTok := range map[string]string{"1": "ghs_reordered_turn_1", "2": "ghs_reordered_turn_2"} {
		wantLine := "GH_TOKEN=" + wantTok + "|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|HOST_CFG=no"
		for _, prefix := range []string{"managed-path-", "multica-gh-"} {
			gotBytes, err := os.ReadFile(filepath.Join(captureDir, prefix+turnNum+".txt"))
			if err != nil {
				t.Fatalf("read %s%s.txt: %v", prefix, turnNum, err)
			}
			if got := strings.TrimSpace(string(gotBytes)); got != wantLine {
				t.Fatalf("turn %s %s = %q, want %q", turnNum, prefix, got, wantLine)
			}
		}
		// Raw `gh` bypassing shim after PATH reorder MUST see zero host credentials.
		rawBytes, err := os.ReadFile(filepath.Join(captureDir, "raw-gh-"+turnNum+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		wantIsolated := "GH_TOKEN=|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|HOST_CFG=no"
		if got := strings.TrimSpace(string(rawBytes)); got != wantIsolated {
			t.Fatalf("turn %s raw gh after PATH reorder leaked host credentials: got %q, want %q", turnNum, got, wantIsolated)
		}
	}

	// While idle (parked), both MULTICA_GH_PATH and `multica gh` MUST fail closed.
	managedGHPathBytes, _ := os.ReadFile(filepath.Join(captureDir, "managed-gh-path.txt"))
	multicaCLIBytes, _ := os.ReadFile(filepath.Join(captureDir, "multica-cli-path.txt"))
	envFileBytes, _ := os.ReadFile(filepath.Join(captureDir, "task-env-file.txt"))
	envFile := strings.TrimSpace(string(envFileBytes))

	idleShim := exec.Command(strings.TrimSpace(string(managedGHPathBytes)), "auth", "status")
	idleShim.Env = []string{"PATH=" + os.Getenv("PATH"), agent.TaskEnvFileEnv + "=" + envFile}
	if out, err := idleShim.CombinedOutput(); err == nil {
		t.Fatalf("idle MULTICA_GH_PATH must fail closed, got: %s", out)
	}
	idleCLI := exec.Command(strings.TrimSpace(string(multicaCLIBytes)), "gh", "auth", "status")
	idleCLI.Env = []string{"PATH=" + os.Getenv("PATH"), agent.TaskEnvFileEnv + "=" + envFile, agent.ManagedGHAuthEnv + "=1"}
	if out, err := idleCLI.CombinedOutput(); err == nil {
		t.Fatalf("idle multica gh must fail closed, got: %s", out)
	}
}

// TestRunTaskClaudeCrossUserManagedBotMintFailureIsolatesHostCredentials
// verifies that when Managed Bot token minting fails (e.g. HTTP 503) on a
// cross-user task, BOTH warm-pooled and cold runs decouple host credential
// isolation from token minting: all inherited host GitHub tokens and host
// GH_CONFIG_DIR are stripped/isolated, `gh` / MULTICA_GH_PATH / `multica gh`
// fail closed, and the prompt matches reality (does not advertise managed
// relay entrypoints).
func TestRunTaskClaudeCrossUserManagedBotMintFailureIsolatesHostCredentials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell scripts")
	}

	for _, warmEnabled := range []bool{true, false} {
		name := "warm_pool_off"
		if warmEnabled {
			name = "warm_pool_on"
		}
		t.Run(name, func(t *testing.T) {
			hostGHConfig := filepath.Join(t.TempDir(), "host-gh-config")
			if err := os.MkdirAll(hostGHConfig, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(hostGHConfig, "hosts.yml"), []byte("github.com:\n  oauth_token: ghp_host_file_secret\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GH_TOKEN", "ghp_host_gh_token")
			t.Setenv("GITHUB_TOKEN", "ghp_host_github_token")
			t.Setenv("GH_ENTERPRISE_TOKEN", "ghp_host_ent_token")
			t.Setenv("GITHUB_ENTERPRISE_TOKEN", "ghp_host_github_ent_token")
			t.Setenv("GH_CONFIG_DIR", hostGHConfig)

			realGHBinDir := t.TempDir()
			realGH := filepath.Join(realGHBinDir, "gh")
			realGHScript := `#!/bin/sh
has_host_cfg="no"
if [ -n "$GH_CONFIG_DIR" ] && [ -f "$GH_CONFIG_DIR/hosts.yml" ]; then
  has_host_cfg="yes"
fi
printf 'GH_TOKEN=%s|GITHUB_TOKEN=%s|GH_ENT=%s|GITHUB_ENT=%s|HOST_CFG=%s\n' \
  "$GH_TOKEN" "$GITHUB_TOKEN" "$GH_ENTERPRISE_TOKEN" "$GITHUB_ENTERPRISE_TOKEN" "$has_host_cfg"
`
			if err := os.WriteFile(realGH, []byte(realGHScript), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", realGHBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

			captureDir := t.TempDir()
			fakeClaude := filepath.Join(t.TempDir(), "fake-claude-503.sh")
			script := `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "--version" ]; then
    echo "2.1.78 (Claude Code)"
    exit 0
  fi
done
while IFS= read -r line; do
  [ -z "$line" ] && continue
  printf '%s\n' "$line" > "` + captureDir + `/prompt.txt"
  has_host_cfg="no"
  if [ -n "$GH_CONFIG_DIR" ] && [ -f "$GH_CONFIG_DIR/hosts.yml" ]; then
    has_host_cfg="yes"
  fi
  printf 'GH_TOKEN=%s|GITHUB_TOKEN=%s|GH_ENT=%s|GITHUB_ENT=%s|CFG_SET=%s|HOST_CFG=%s\n' \
    "$GH_TOKEN" "$GITHUB_TOKEN" "$GH_ENTERPRISE_TOKEN" "$GITHUB_ENTERPRISE_TOKEN" "$([ -n "$GH_CONFIG_DIR" ] && echo yes || echo no)" "$has_host_cfg" > "` + captureDir + `/env.txt"
  if gh auth status >/dev/null 2>&1; then echo "ok" > "` + captureDir + `/plain-gh.txt"; else echo "denied" > "` + captureDir + `/plain-gh.txt"; fi
  if "$MULTICA_GH_PATH" auth status >/dev/null 2>&1; then echo "ok" > "` + captureDir + `/managed-path.txt"; else echo "denied" > "` + captureDir + `/managed-path.txt"; fi
  if "$MULTICA_CLI_PATH" gh auth status >/dev/null 2>&1; then echo "ok" > "` + captureDir + `/multica-gh.txt"; else echo "denied" > "` + captureDir + `/multica-gh.txt"; fi
  PATH="` + realGHBinDir + `:$PATH" ` + realGH + ` auth status > "` + captureDir + `/raw-gh.txt"
  printf '{"type":"system","subtype":"init","session_id":"sess-503"}\n'
  printf '{"type":"result","subtype":"success","session_id":"sess-503","result":"ok"}\n'
done
`
			if err := os.WriteFile(fakeClaude, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}

			// Server always returns 503 for Bot token minting.
			var mintCalls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "github/repo-token") {
					mintCalls.Add(1)
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"error":"github app temporarily unavailable"}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()

			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			var pool *agent.WarmSessionPool
			if warmEnabled {
				pool = agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{
					IdleTTL: 5 * time.Minute,
					MaxIdle: 4,
					Logger:  logger,
				})
				defer pool.Close()
			}
			workspacesRoot := t.TempDir()
			if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
				workspacesRoot = resolved
			}
			d := &Daemon{
				cfg: Config{
					ServerBaseURL:  srv.URL,
					WorkspacesRoot: workspacesRoot,
					AgentTimeout:   30 * time.Second,
					CLIVersion:     "test",
					Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
				},
				client:          NewClient(srv.URL),
				sessionMCPProxy: newDaemonSessionMCPProxy(true, logger),
				workspaces: map[string]*workspaceState{
					"ws-503": {settings: json.RawMessage(`{"agent_git_identity_mode":"bot"}`)},
				},
				activeEnvRoots: make(map[string]int),
				warmPool:       pool,
				logger:         logger,
			}
			defer d.closeSessionMCPProxy()

			task := Task{
				ID:                   "task-503-" + name,
				AuthToken:            "mat_503_" + name,
				WorkspaceID:          "ws-503",
				RuntimeID:            "rt-503",
				IssueID:              "issue-503",
				AgentID:              "agent-503",
				InitiatorID:          "user-requester",
				RuntimeOwnerID:       "user-runtime-owner",
				AgentGitIdentityMode: "bot",
				Repos:                []RepoData{{URL: "https://github.com/example/repo"}},
				Agent:                &AgentData{ID: "agent-503", Name: "BotAgent"},
			}
			res, err := d.runTask(t.Context(), task, "claude", 0, logger)
			if err != nil || res.Status != "completed" {
				t.Fatalf("runTask (%s) failed: %q %v", name, res.Status, err)
			}
			if mintCalls.Load() == 0 {
				t.Fatalf("%s expected github/repo-token endpoint to be called", name)
			}

			envGot, err := os.ReadFile(filepath.Join(captureDir, "env.txt"))
			if err != nil {
				t.Fatal(err)
			}
			wantEnv := "GH_TOKEN=|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|CFG_SET=yes|HOST_CFG=no"
			if got := strings.TrimSpace(string(envGot)); got != wantEnv {
				t.Fatalf("%s child env leaked host credentials: got %q, want %q", name, got, wantEnv)
			}
			for _, f := range []string{"plain-gh.txt", "managed-path.txt", "multica-gh.txt"} {
				got, err := os.ReadFile(filepath.Join(captureDir, f))
				if err != nil {
					t.Fatalf("read %s: %v", f, err)
				}
				if strings.TrimSpace(string(got)) != "denied" {
					t.Fatalf("%s %s = %q, want denied", name, f, strings.TrimSpace(string(got)))
				}
			}
			rawGH, err := os.ReadFile(filepath.Join(captureDir, "raw-gh.txt"))
			if err != nil {
				t.Fatal(err)
			}
			wantRaw := "GH_TOKEN=|GITHUB_TOKEN=|GH_ENT=|GITHUB_ENT=|HOST_CFG=no"
			if got := strings.TrimSpace(string(rawGH)); got != wantRaw {
				t.Fatalf("%s raw gh after PATH reorder leaked host credentials: got %q, want %q", name, got, wantRaw)
			}

			promptRaw, err := os.ReadFile(filepath.Join(captureDir, "prompt.txt"))
			if err != nil {
				t.Fatal(err)
			}
			promptText := string(promptRaw)
			if strings.Contains(promptText, "MULTICA_GH_PATH") {
				t.Fatalf("%s prompt must not advertise MULTICA_GH_PATH when minting failed:\n%s", name, promptText)
			}
			if !strings.Contains(promptText, "unavailable") {
				t.Fatalf("%s prompt should report managed GitHub CLI auth unavailable:\n%s", name, promptText)
			}
		})
	}
}

// TestRunTaskOpenCodeManagedGHAuthWithWarmPoolEnabled verifies that non-pooled
// providers like OpenCode select cold Managed Bot GH initialization even when
// the daemon's warm pool is enabled by default, so MULTICA_GH_PATH, isolated
// GH_CONFIG_DIR, `multica gh`, and prompt instructions all align.
func TestRunTaskOpenCodeManagedGHAuthWithWarmPoolEnabled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell scripts")
	}

	hostGHConfig := filepath.Join(t.TempDir(), "host-gh-config")
	if err := os.MkdirAll(hostGHConfig, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostGHConfig, "hosts.yml"), []byte("github.com:\n  oauth_token: ghp_host_file_secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_TOKEN", "ghp_host_gh_token")
	t.Setenv("GITHUB_TOKEN", "ghp_host_github_token")
	t.Setenv("GH_CONFIG_DIR", hostGHConfig)

	realGHBinDir := t.TempDir()
	realGH := filepath.Join(realGHBinDir, "gh")
	realGHScript := `#!/bin/sh
has_host_cfg="no"
if [ -n "$GH_CONFIG_DIR" ] && [ -f "$GH_CONFIG_DIR/hosts.yml" ]; then
  has_host_cfg="yes"
fi
printf 'GH_TOKEN=%s|GITHUB_TOKEN=%s|HOST_CFG=%s\n' "$GH_TOKEN" "$GITHUB_TOKEN" "$has_host_cfg"
`
	if err := os.WriteFile(realGH, []byte(realGHScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", realGHBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	captureDir := t.TempDir()
	fakeOpenCode := filepath.Join(t.TempDir(), "fake-opencode.sh")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "1.2.15"
  exit 0
fi
cat > "` + captureDir + `/prompt.txt"
printf '%s\n' "$MULTICA_GH_PATH" > "` + captureDir + `/managed-gh-path.txt"
printf '%s\n' "$GH_CONFIG_DIR" > "` + captureDir + `/gh-config-dir.txt"
PATH="` + realGHBinDir + `:$PATH" "$MULTICA_GH_PATH" auth status > "` + captureDir + `/via-managed-path.txt"
PATH="` + realGHBinDir + `:$PATH" "$MULTICA_CLI_PATH" gh auth status > "` + captureDir + `/via-multica-gh.txt"
gh auth status > "` + captureDir + `/via-plain-gh.txt"
printf '{"type":"step_start","timestamp":1000,"sessionID":"ses_oc_1","part":{"type":"step-start"}}\n'
printf '{"type":"text","timestamp":1001,"sessionID":"ses_oc_1","part":{"type":"text","text":"ok"}}\n'
printf '{"type":"step_finish","timestamp":1002,"sessionID":"ses_oc_1","part":{"type":"step-finish","reason":"stop"}}\n'
`
	if err := os.WriteFile(fakeOpenCode, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var mintCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "github/repo-token") {
			mintCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: true, Token: "ghs_opencode_bot_1"})
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	// Daemon warm pool is ENABLED (the default production setting).
	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{
		IdleTTL: 5 * time.Minute,
		MaxIdle: 4,
		Logger:  logger,
	})
	defer pool.Close()

	workspacesRoot := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
		workspacesRoot = resolved
	}
	d := &Daemon{
		cfg: Config{
			ServerBaseURL:  srv.URL,
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   30 * time.Second,
			CLIVersion:     "test",
			Agents:         map[string]AgentEntry{"opencode": {Path: fakeOpenCode}},
		},
		client:          NewClient(srv.URL),
		sessionMCPProxy: newDaemonSessionMCPProxy(true, logger),
		workspaces: map[string]*workspaceState{
			"ws-oc": {settings: json.RawMessage(`{"agent_git_identity_mode":"bot"}`)},
		},
		activeEnvRoots: make(map[string]int),
		warmPool:       pool,
		logger:         logger,
	}
	defer d.closeSessionMCPProxy()

	task := Task{
		ID:                   "task-oc-1",
		AuthToken:            "mat_oc_1",
		WorkspaceID:          "ws-oc",
		RuntimeID:            "rt-oc",
		IssueID:              "issue-oc",
		AgentID:              "agent-oc",
		AgentGitIdentityMode: "bot",
		Repos:                []RepoData{{URL: "https://github.com/example/repo"}},
		Agent:                &AgentData{ID: "agent-oc", Name: "BotAgent"},
	}
	res, err := d.runTask(t.Context(), task, "opencode", 0, logger)
	if err != nil || res.Status != "completed" {
		t.Fatalf("opencode runTask failed: %q %v", res.Status, err)
	}
	if mintCalls.Load() == 0 {
		t.Fatal("opencode expected github/repo-token endpoint to be called")
	}

	ghPathBytes, _ := os.ReadFile(filepath.Join(captureDir, "managed-gh-path.txt"))
	ghCfgBytes, _ := os.ReadFile(filepath.Join(captureDir, "gh-config-dir.txt"))
	if strings.TrimSpace(string(ghPathBytes)) == "" {
		t.Fatal("opencode run with default warmPool enabled must populate MULTICA_GH_PATH")
	}
	if cfgDir := strings.TrimSpace(string(ghCfgBytes)); cfgDir == "" || cfgDir == hostGHConfig {
		t.Fatalf("opencode run with default warmPool enabled must isolate GH_CONFIG_DIR, got %q", cfgDir)
	}
	wantLine := "GH_TOKEN=ghs_opencode_bot_1|GITHUB_TOKEN=|HOST_CFG=no"
	for _, f := range []string{"via-managed-path.txt", "via-multica-gh.txt", "via-plain-gh.txt"} {
		gotBytes, err := os.ReadFile(filepath.Join(captureDir, f))
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if got := strings.TrimSpace(string(gotBytes)); got != wantLine {
			t.Fatalf("opencode %s = %q, want %q", f, got, wantLine)
		}
	}
	promptBytes, _ := os.ReadFile(filepath.Join(captureDir, "prompt.txt"))
	if !strings.Contains(string(promptBytes), `"$MULTICA_GH_PATH"`) || !strings.Contains(string(promptBytes), `"$MULTICA_CLI_PATH" gh`) {
		t.Fatalf("opencode prompt missing managed gh instructions:\n%s", string(promptBytes))
	}
}

// TestRunTaskClaudeCustomEnvGHTokenPreservedAndMatchesPrompt verifies that when
// an agent explicitly sets custom_env.GH_TOKEN under a Managed Bot workspace,
// the static token is preserved on both warm-pooled and cold runs, host
// credentials remain isolated on cross-user runs, warm pool reuse still hits,
// and the prompt tells the agent to invoke `gh` directly rather than pointing
// at unavailable MULTICA_GH_PATH / `multica gh` entrypoints.
func TestRunTaskClaudeCustomEnvGHTokenPreservedAndMatchesPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell scripts")
	}

	for _, warmEnabled := range []bool{true, false} {
		name := "warm_pool_off"
		if warmEnabled {
			name = "warm_pool_on"
		}
		t.Run(name, func(t *testing.T) {
			hostGHConfig := filepath.Join(t.TempDir(), "host-gh-config")
			if err := os.MkdirAll(hostGHConfig, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(hostGHConfig, "hosts.yml"), []byte("github.com:\n  oauth_token: ghp_host_file_secret\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GH_TOKEN", "ghp_host_gh_token")
			t.Setenv("GITHUB_TOKEN", "ghp_host_github_token")
			t.Setenv("GH_CONFIG_DIR", hostGHConfig)

			realGHBinDir := t.TempDir()
			realGH := filepath.Join(realGHBinDir, "gh")
			realGHScript := `#!/bin/sh
has_host_cfg="no"
if [ -n "$GH_CONFIG_DIR" ] && [ -f "$GH_CONFIG_DIR/hosts.yml" ]; then
  has_host_cfg="yes"
fi
printf 'GH_TOKEN=%s|GITHUB_TOKEN=%s|HOST_CFG=%s\n' "$GH_TOKEN" "$GITHUB_TOKEN" "$has_host_cfg"
`
			if err := os.WriteFile(realGH, []byte(realGHScript), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", realGHBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

			captureDir := t.TempDir()
			fakeClaude := filepath.Join(t.TempDir(), "fake-claude-custom-gh.sh")
			script := `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "--version" ]; then
    echo "2.1.78 (Claude Code)"
    exit 0
  fi
done
turn=0
while IFS= read -r line; do
  [ -z "$line" ] && continue
  turn=$((turn + 1))
  echo "$$" >> "` + captureDir + `/pids.log"
  printf '%s\n' "$line" > "` + captureDir + `/prompt-${turn}.txt"
  gh auth status > "` + captureDir + `/gh-${turn}.txt"
  printf '%s\n' "$MULTICA_GH_PATH" > "` + captureDir + `/managed-path-${turn}.txt"
  printf '{"type":"system","subtype":"init","session_id":"sess-custom-gh"}\n'
  printf '{"type":"result","subtype":"success","session_id":"sess-custom-gh","result":"ok"}\n'
done
`
			if err := os.WriteFile(fakeClaude, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}

			var mintCalls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "github/repo-token") {
					mintCalls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: true, Token: "ghs_bot_should_be_overridden"})
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()

			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			var pool *agent.WarmSessionPool
			if warmEnabled {
				pool = agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{
					IdleTTL: 5 * time.Minute,
					MaxIdle: 4,
					Logger:  logger,
				})
				defer pool.Close()
			}
			workspacesRoot := t.TempDir()
			if resolved, err := filepath.EvalSymlinks(workspacesRoot); err == nil {
				workspacesRoot = resolved
			}
			d := &Daemon{
				cfg: Config{
					ServerBaseURL:  srv.URL,
					WorkspacesRoot: workspacesRoot,
					AgentTimeout:   30 * time.Second,
					CLIVersion:     "test",
					Agents:         map[string]AgentEntry{"claude": {Path: fakeClaude}},
				},
				client:          NewClient(srv.URL),
				sessionMCPProxy: newDaemonSessionMCPProxy(true, logger),
				workspaces: map[string]*workspaceState{
					"ws-cgh": {settings: json.RawMessage(`{"agent_git_identity_mode":"bot"}`)},
				},
				activeEnvRoots: make(map[string]int),
				warmPool:       pool,
				logger:         logger,
			}
			defer d.closeSessionMCPProxy()

			makeTask := func(taskID, priorSess, priorDir string) Task {
				return Task{
					ID:                   taskID,
					AuthToken:            "mat_" + taskID,
					WorkspaceID:          "ws-cgh",
					RuntimeID:            "rt-cgh",
					IssueID:              "issue-cgh",
					AgentID:              "agent-cgh",
					PriorSessionID:       priorSess,
					PriorWorkDir:         priorDir,
					InitiatorID:          "user-requester",
					RuntimeOwnerID:       "user-runtime-owner",
					AgentGitIdentityMode: "bot",
					Repos:                []RepoData{{URL: "https://github.com/example/repo"}},
					Agent: &AgentData{
						ID:        "agent-cgh",
						Name:      "BotAgent",
						CustomEnv: map[string]string{"GH_TOKEN": "ghp_custom_static_999"},
					},
				}
			}

			res1, err := d.runTask(t.Context(), makeTask("cgh-1", "", ""), "claude", 0, logger)
			if err != nil || res1.Status != "completed" {
				t.Fatalf("%s turn 1 failed: %q %v", name, res1.Status, err)
			}
			if mintCalls.Load() == 0 {
				t.Fatalf("%s expected github/repo-token endpoint to be called", name)
			}

			wantGH := "GH_TOKEN=ghp_custom_static_999|GITHUB_TOKEN=|HOST_CFG=no"
			gotGH1, err := os.ReadFile(filepath.Join(captureDir, "gh-1.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(string(gotGH1)); got != wantGH {
				t.Fatalf("%s turn 1 gh = %q, want %q", name, got, wantGH)
			}
			if mp, _ := os.ReadFile(filepath.Join(captureDir, "managed-path-1.txt")); strings.TrimSpace(string(mp)) != "" {
				t.Fatalf("%s custom_env run must not set MULTICA_GH_PATH, got %q", name, strings.TrimSpace(string(mp)))
			}
			p1Bytes, _ := os.ReadFile(filepath.Join(captureDir, "prompt-1.txt"))
			p1 := string(p1Bytes)
			if strings.Contains(p1, "MULTICA_GH_PATH") {
				t.Fatalf("%s prompt must not advertise MULTICA_GH_PATH when custom_env.GH_TOKEN overrides managed relay:\n%s", name, p1)
			}
			if !strings.Contains(p1, "configured environment credentials") {
				t.Fatalf("%s prompt should direct direct gh invocation with configured credentials:\n%s", name, p1)
			}

			if warmEnabled {
				res2, err := d.runTask(t.Context(), makeTask("cgh-2", res1.SessionID, res1.WorkDir), "claude", 0, logger)
				if err != nil || res2.Status != "completed" {
					t.Fatalf("%s turn 2 failed: %q %v", name, res2.Status, err)
				}
				rawPids, _ := os.ReadFile(filepath.Join(captureDir, "pids.log"))
				pids := strings.Fields(strings.TrimSpace(string(rawPids)))
				if len(pids) != 2 || pids[0] != pids[1] {
					t.Fatalf("%s expected warm PID reuse with static custom_env.GH_TOKEN, got pids=%v", name, pids)
				}
				gotGH2, _ := os.ReadFile(filepath.Join(captureDir, "gh-2.txt"))
				if got := strings.TrimSpace(string(gotGH2)); got != wantGH {
					t.Fatalf("%s turn 2 gh = %q, want %q", name, got, wantGH)
				}
				p2Bytes, _ := os.ReadFile(filepath.Join(captureDir, "prompt-2.txt"))
				if strings.Contains(string(p2Bytes), "## Managed Git Identity") {
					t.Fatalf("%s turn 2 should deduplicate unchanged Managed Git Identity block:\n%s", name, string(p2Bytes))
				}
			}
		})
	}
}
