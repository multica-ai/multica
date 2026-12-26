package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestRunTaskCursorWarmPoolHitWithAppsProxyAndRotatingManagedGH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	var mu sync.Mutex
	var upstreamAuths []string
	var mintCount atomic.Int32
	appsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/apps/mcp"):
			mu.Lock()
			upstreamAuths = append(upstreamAuths, r.Header.Get("Authorization"))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
		case strings.Contains(r.URL.Path, "github/repo-token"):
			n := mintCount.Add(1)
			tok := "ghs_cursor_1"
			if n >= 2 {
				tok = "ghs_cursor_2"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: true, Token: tok})
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer appsSrv.Close()

	realGHDir := t.TempDir()
	writeTestExecutable(t, filepath.Join(realGHDir, "gh"), []byte("#!/bin/sh\nprintf 'GH_TOKEN=%s|HOST_CFG=%s' \"$GH_TOKEN\" \"$([ -f \"$GH_CONFIG_DIR/hosts.yml\" ] && echo yes || echo no)\"\n"))
	t.Setenv("GH_TOKEN", "ghp_host_secret")
	t.Setenv("PATH", realGHDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	captureDir := t.TempDir()
	fakeCursor := filepath.Join(t.TempDir(), "cursor-agent")
	writeTestExecutable(t, fakeCursor, []byte(`#!/bin/sh
apps_url=""
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true}}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '%s\n' "$line" >> '`+captureDir+`/session-new.log'
      apps_url=$(printf '%s' "$line" | sed -n 's/.*"url":"\([^"]*\)".*/\1/p')
      if [ -f ".cursor/mcp.json" ]; then
        cat ".cursor/mcp.json" >> '`+captureDir+`/mcp-json.log'
        printf '\n---\n' >> '`+captureDir+`/mcp-json.log'
      fi
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"cursor-warm-1","models":{"currentModelId":"composer-2.5"}}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      echo "$$" >> '`+captureDir+`/pids.log'
      if [ -n "$apps_url" ]; then
        curl -sS -X POST -H "Content-Type: application/json" -d '{"jsonrpc":"2.0","id":1,"method":"ping"}' "$apps_url" >/dev/null 2>&1 || true
      fi
      gh_out=$(PATH="`+realGHDir+`:$PATH" "$MULTICA_GH_PATH" auth status 2>&1 || true)
      printf '%s\n' "$gh_out" >> '`+captureDir+`/gh.log'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"cursor-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":100,"outputTokens":10}}}\n' "$id"
      ;;
  esac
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
		workspaces: map[string]*workspaceState{
			"ws-cursor": {settings: json.RawMessage(`{"agent_git_identity_mode":"bot"}`)},
		},
		activeEnvRoots: make(map[string]int),
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   15 * time.Second,
			ServerBaseURL:  appsSrv.URL,
			Agents:         map[string]AgentEntry{"cursor": {Path: fakeCursor}},
		},
	}
	defer d.closeSessionMCPProxy()

	makeTask := func(taskID, appToken, priorSession, priorWorkDir string) Task {
		mcpCfg := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"` + appsSrv.URL + `/api/apps/mcp","headers":{"Authorization":"Bearer ` + appToken + `"}}}}`)
		return Task{
			ID:                   taskID,
			AuthToken:            "mat_" + taskID,
			WorkspaceID:          "ws-cursor",
			RuntimeID:            "rt-cursor",
			IssueID:              "issue-cursor-1",
			AgentID:              "agent-cursor-1",
			AgentGitIdentityMode: "bot",
			Repos:                []RepoData{{URL: "https://github.com/example/repo"}},
			PriorSessionID:       priorSession,
			PriorWorkDir:         priorWorkDir,
			ConnectedApps: []ConnectedAppData{{
				Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord",
				AccountScope: "personal", Level: "write", AccountStatus: "connected",
			}},
			Agent: &AgentData{
				ID:                "agent-cursor-1",
				Name:              "CursorAgent",
				McpConfig:         mcpCfg,
				AppsOverlayMerged: true,
			},
		}
	}

	res1, err := d.runTask(t.Context(), makeTask("task-c1", "gateway-tok-1", "", ""), "cursor", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("turn 1 failed: status=%q err=%v", res1.Status, err)
	}
	if pool.Len() != 1 {
		t.Fatalf("warm pool len after turn 1 = %d, want 1", pool.Len())
	}
	_, tok1, ok, err := proxy.PeekParkedSlot("cursor", res1.SessionID)
	if err != nil || !ok || tok1 == "" {
		t.Fatalf("expected parked slot for cursor/%s: tok=%q ok=%v err=%v", res1.SessionID, tok1, ok, err)
	}

	res2, err := d.runTask(t.Context(), makeTask("task-c2", "gateway-tok-2", res1.SessionID, res1.WorkDir), "cursor", 0, logger)
	if err != nil || res2.Status != "completed" {
		t.Fatalf("turn 2 failed: status=%q err=%v", res2.Status, err)
	}

	rawPids, err := os.ReadFile(filepath.Join(captureDir, "pids.log"))
	if err != nil {
		t.Fatal(err)
	}
	pids := strings.Fields(strings.TrimSpace(string(rawPids)))
	if len(pids) != 2 || pids[0] != pids[1] {
		t.Fatalf("expected warm pool reuse (same PID), got %v", pids)
	}

	sessionNewRaw, err := os.ReadFile(filepath.Join(captureDir, "session-new.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"/s/pending/", "gateway-tok-1", "gateway-tok-2"} {
		if strings.Contains(string(sessionNewRaw), banned) {
			t.Fatalf("session/new leaked %q: %s", banned, sessionNewRaw)
		}
	}

	mcpJSONRaw, err := os.ReadFile(filepath.Join(captureDir, "mcp-json.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mcpJSONRaw), "/s/pending/") || !strings.Contains(string(mcpJSONRaw), "/s/"+tok1+"/") {
		t.Fatalf(".cursor/mcp.json = %s, want live slot %q without pending", mcpJSONRaw, tok1)
	}

	ghLog, err := os.ReadFile(filepath.Join(captureDir, "gh.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ghLog), "GH_TOKEN=ghs_cursor_1|HOST_CFG=no") ||
		!strings.Contains(string(ghLog), "GH_TOKEN=ghs_cursor_2|HOST_CFG=no") {
		t.Fatalf("gh relay output = %q", ghLog)
	}

	mu.Lock()
	wantAuths := []string{"Bearer gateway-tok-1", "Bearer gateway-tok-2"}
	if len(upstreamAuths) != 2 || upstreamAuths[0] != wantAuths[0] || upstreamAuths[1] != wantAuths[1] {
		mu.Unlock()
		t.Fatalf("upstream auths = %v, want %v", upstreamAuths, wantAuths)
	}
	mu.Unlock()

	pool.Evict("cursor", res2.SessionID)
	if _, _, stillParked, _ := proxy.PeekParkedSlot("cursor", res2.SessionID); stillParked {
		t.Fatal("evicting warm cursor session must detach its session MCP proxy slot")
	}
}

func TestRunTaskAntigravityWarmPoolHitAndRotatingManagedGH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)

	var mintCount atomic.Int32
	appsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "github/repo-token"):
			n := mintCount.Add(1)
			tok := "ghs_agy_1"
			if n >= 2 {
				tok = "ghs_agy_2"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GitHubRepoTokenResponse{Managed: true, Token: tok})
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer appsSrv.Close()

	realGHDir := t.TempDir()
	writeTestExecutable(t, filepath.Join(realGHDir, "gh"), []byte("#!/bin/sh\nprintf 'GH_TOKEN=%s|HOST_CFG=%s' \"$GH_TOKEN\" \"$([ -f \"$GH_CONFIG_DIR/hosts.yml\" ] && echo yes || echo no)\"\n"))
	t.Setenv("GH_TOKEN", "ghp_host_secret")
	t.Setenv("PATH", realGHDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	captureDir := t.TempDir()
	fakeAgy := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakeAgy, []byte(`#!/bin/sh
if [ "$1" = "--version" ]; then
  printf '1.5.31\n'
  exit 0
fi
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"agy-warm-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      echo "$$" >> '`+captureDir+`/pids.log'
      gh_out=$(PATH="`+realGHDir+`:$PATH" "$MULTICA_GH_PATH" auth status 2>&1 || true)
      printf '%s\n' "$gh_out" >> '`+captureDir+`/gh.log'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"agy-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":50,"outputTokens":5}}}\n' "$id"
      ;;
  esac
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
		workspaces: map[string]*workspaceState{
			"ws-agy": {settings: json.RawMessage(`{"agent_git_identity_mode":"bot"}`)},
		},
		activeEnvRoots: make(map[string]int),
		agentVersions:  map[string]string{"antigravity": "1.5.31"},
		cfg: Config{
			WorkspacesRoot: workspacesRoot,
			AgentTimeout:   15 * time.Second,
			ServerBaseURL:  appsSrv.URL,
			Agents:         map[string]AgentEntry{"antigravity": {Path: fakeAgy}},
		},
	}
	defer d.closeSessionMCPProxy()

	makeTask := func(taskID, priorSession, priorWorkDir string) Task {
		mcpCfg := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"` + appsSrv.URL + `/api/apps/mcp","headers":{"Authorization":"Bearer gateway-tok"}}}}`)
		return Task{
			ID:                   taskID,
			AuthToken:            "mat_" + taskID,
			WorkspaceID:          "ws-agy",
			RuntimeID:            "rt-agy",
			IssueID:              "issue-agy-1",
			AgentID:              "agent-agy-1",
			AgentGitIdentityMode: "bot",
			Repos:                []RepoData{{URL: "https://github.com/example/repo"}},
			PriorSessionID:       priorSession,
			PriorWorkDir:         priorWorkDir,
			ConnectedApps: []ConnectedAppData{{
				Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord",
				AccountScope: "personal", Level: "write", AccountStatus: "connected",
			}},
			Agent: &AgentData{
				ID:                "agent-agy-1",
				Name:              "AntigravityAgent",
				McpConfig:         mcpCfg,
				AppsOverlayMerged: true,
			},
		}
	}

	res1, err := d.runTask(t.Context(), makeTask("task-a1", "", ""), "antigravity", 0, logger)
	if err != nil || res1.Status != "completed" {
		t.Fatalf("turn 1 failed: status=%q err=%v", res1.Status, err)
	}
	if pool.Len() != 1 {
		t.Fatalf("warm pool len after turn 1 = %d, want 1", pool.Len())
	}
	_, tok1, ok, err := proxy.PeekParkedSlot("antigravity", res1.SessionID)
	if err != nil || !ok || tok1 == "" {
		t.Fatalf("expected parked slot for antigravity/%s: tok=%q ok=%v err=%v", res1.SessionID, tok1, ok, err)
	}

	res2, err := d.runTask(t.Context(), makeTask("task-a2", res1.SessionID, res1.WorkDir), "antigravity", 0, logger)
	if err != nil || res2.Status != "completed" {
		t.Fatalf("turn 2 failed: status=%q err=%v", res2.Status, err)
	}

	rawPids, err := os.ReadFile(filepath.Join(captureDir, "pids.log"))
	if err != nil {
		t.Fatal(err)
	}
	pids := strings.Fields(strings.TrimSpace(string(rawPids)))
	if len(pids) != 2 || pids[0] != pids[1] {
		t.Fatalf("expected warm pool reuse (same PID), got %v", pids)
	}

	ghLog, err := os.ReadFile(filepath.Join(captureDir, "gh.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ghLog), "GH_TOKEN=ghs_agy_1|HOST_CFG=no") ||
		!strings.Contains(string(ghLog), "GH_TOKEN=ghs_agy_2|HOST_CFG=no") {
		t.Fatalf("gh relay output = %q", ghLog)
	}

	pool.Evict("antigravity", res2.SessionID)
	if _, _, stillParked, _ := proxy.PeekParkedSlot("antigravity", res2.SessionID); stillParked {
		t.Fatal("evicting warm antigravity session must detach its session MCP proxy slot")
	}
}
