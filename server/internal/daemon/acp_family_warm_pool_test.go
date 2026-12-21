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

func TestRunTaskACPFamilyWarmPoolHitAppsProxyAndRotatingManagedGH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}

	for _, provider := range []string{"qoder", "qoderclicn", "qwenpaw", "mcode"} {
		t.Run(provider, func(t *testing.T) {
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
					tok := "ghs_" + provider + "_1"
					if n >= 2 {
						tok = "ghs_" + provider + "_2"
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
			fakeBin := filepath.Join(t.TempDir(), provider)
			writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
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
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"`+provider+`-warm-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      echo "$$" >> '`+captureDir+`/pids.log'
      if [ -n "$apps_url" ]; then
        curl -sS -X POST -H "Content-Type: application/json" -d '{"jsonrpc":"2.0","id":1,"method":"ping"}' "$apps_url" >/dev/null 2>&1 || true
      fi
      gh_out=$(PATH="`+realGHDir+`:$PATH" "$MULTICA_GH_PATH" auth status 2>&1 || true)
      printf '%s\n' "$gh_out" >> '`+captureDir+`/gh.log'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"`+provider+`-warm-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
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
			pool.SetOnEvict(func(p, sid string) {
				proxy.DetachSession(p, sid)
			})
			d := &Daemon{
				client:          NewClient(appsSrv.URL),
				logger:          logger,
				warmPool:        pool,
				sessionMCPProxy: proxy,
				workspaces: map[string]*workspaceState{
					"ws-" + provider: {settings: json.RawMessage(`{"agent_git_identity_mode":"bot"}`)},
				},
				activeEnvRoots: make(map[string]int),
				cfg: Config{
					WorkspacesRoot: workspacesRoot,
					AgentTimeout:   15 * time.Second,
					ServerBaseURL:  appsSrv.URL,
					Agents:         map[string]AgentEntry{provider: {Path: fakeBin}},
				},
			}
			defer d.closeSessionMCPProxy()

			makeTask := func(taskID, appToken, priorSession, priorWorkDir string) Task {
				mcpCfg := json.RawMessage(`{"mcpServers":{"multica_apps":{"type":"http","url":"` + appsSrv.URL + `/api/apps/mcp","headers":{"Authorization":"Bearer ` + appToken + `"}}}}`)
				return Task{
					ID:                   taskID,
					AuthToken:            "mat_" + taskID,
					WorkspaceID:          "ws-" + provider,
					RuntimeID:            "rt-" + provider,
					IssueID:              "issue-" + provider,
					AgentID:              "agent-" + provider,
					AgentGitIdentityMode: "bot",
					Repos:                []RepoData{{URL: "https://github.com/example/repo"}},
					PriorSessionID:       priorSession,
					PriorWorkDir:         priorWorkDir,
					ConnectedApps: []ConnectedAppData{{
						Provider: "multica", ServerName: "multica_apps", ToolkitSlug: "discord", ToolkitName: "Discord",
						AccountScope: "personal", Level: "write", AccountStatus: "connected",
					}},
					Agent: &AgentData{
						ID:                "agent-" + provider,
						Name:              "ACPAgent",
						McpConfig:         mcpCfg,
						AppsOverlayMerged: true,
					},
				}
			}

			res1, err := d.runTask(t.Context(), makeTask("task-"+provider+"-1", "gateway-tok-1", "", ""), provider, 0, logger)
			if err != nil || res1.Status != "completed" {
				t.Fatalf("turn 1 failed: status=%q err=%v", res1.Status, err)
			}
			if pool.Len() != 1 {
				t.Fatalf("warm pool len after turn 1 = %d, want 1", pool.Len())
			}
			res2, err := d.runTask(t.Context(), makeTask("task-"+provider+"-2", "gateway-tok-2", res1.SessionID, res1.WorkDir), provider, 0, logger)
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
			ghLog, err := os.ReadFile(filepath.Join(captureDir, "gh.log"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(ghLog), "GH_TOKEN=ghs_"+provider+"_1|HOST_CFG=no") ||
				!strings.Contains(string(ghLog), "GH_TOKEN=ghs_"+provider+"_2|HOST_CFG=no") {
				t.Fatalf("gh relay output = %q", ghLog)
			}
			mu.Lock()
			wantAuths := []string{"Bearer gateway-tok-1", "Bearer gateway-tok-2"}
			if len(upstreamAuths) != 2 || upstreamAuths[0] != wantAuths[0] || upstreamAuths[1] != wantAuths[1] {
				mu.Unlock()
				t.Fatalf("upstream auths = %v, want %v", upstreamAuths, wantAuths)
			}
			mu.Unlock()

			pool.Evict(provider, res2.SessionID)
			if _, _, stillParked, _ := proxy.PeekParkedSlot(provider, res2.SessionID); stillParked {
				t.Fatalf("evicting warm %s session must detach its session MCP proxy slot", provider)
			}
		})
	}
}
