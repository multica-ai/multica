//go:build unix

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/connectedapps"
)

// A Droid agent with no MCP of its own, run by a person in a workspace with
// Connected Apps and plugin hooks, used to fail before the CLI started
// because droid refuses any managed MCP set (MUL-11297). It must now start,
// with a brief that does not send it to `multica_apps`; a server the user
// configured must still fail it loudly, even one named like the gateway.
func TestRunTaskDroidWithoutManagedMcp(t *testing.T) {
	for _, tc := range []struct {
		name          string
		mcpConfig     string
		overlayMerged bool
		withoutApps   string
		wantStatus    string
	}{
		{name: "gateway only", mcpConfig: `{"mcpServers":{"multica_apps":{"type":"http","url":"https://example.test/mcp"}}}`, overlayMerged: true, wantStatus: "completed"},
		{
			name:          "user server beside the gateway",
			mcpConfig:     `{"mcpServers":{"multica_apps":{"type":"http"},"mine":{"command":"example"}}}`,
			overlayMerged: true,
			withoutApps:   `{"mcpServers":{"mine":{"command":"example"}}}`,
			wantStatus:    "blocked",
		},
		{name: "user server named like the gateway", mcpConfig: `{"mcpServers":{"multica_apps":{"command":"mine"}}}`, wantStatus: "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			t.Setenv("MULTICA_TASK_CONFIG_ROOT", "")
			dir := t.TempDir()
			promptFile := filepath.Join(dir, "prompt")
			fakeBin := filepath.Join(dir, "droid")
			writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
cat > "$DROID_PROMPT"
printf '%s\n' '{"type":"system","subtype":"init","session_id":"s-1"}' '{"type":"completion","finalText":"done"}'
`))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
			defer srv.Close()
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			d := &Daemon{
				client: NewClient(srv.URL), logger: logger,
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
				runtimeIndex: map[string]Runtime{"rt-droid": {ID: "rt-droid", Provider: "droid"}},
				cfg: Config{WorkspacesRoot: t.TempDir(), AgentTimeout: 10 * time.Second, ServerBaseURL: srv.URL,
					Agents: map[string]AgentEntry{"droid": {Path: fakeBin}}},
			}
			task := Task{
				ID: "task-droid", WorkspaceID: "ws-droid", RuntimeID: "rt-droid", IssueID: "issue-droid",
				AgentID: "agent-droid", AuthToken: "mat_droid_fixture",
				Agent: &AgentData{
					ID: "agent-droid", Name: "droid-agent",
					CustomEnv:         map[string]string{"DROID_PROMPT": promptFile},
					McpConfig:         json.RawMessage(tc.mcpConfig),
					AppsOverlayMerged: tc.overlayMerged,
				},
				ConnectedApps: []ConnectedAppData{{
					Provider: connectedapps.Provider, ServerName: connectedapps.GatewayServerName,
					ToolkitSlug: "gmail", ToolkitName: "Gmail", AccountStatus: "connected",
				}},
				PluginHookTools: testHookTools(),
			}
			if tc.withoutApps != "" {
				task.Agent.McpConfigWithoutApps = json.RawMessage(tc.withoutApps)
			}
			result, err := d.runTask(context.Background(), task, "droid", 0, logger)
			if tc.wantStatus == "blocked" {
				if err == nil && result.Status != "blocked" {
					t.Fatalf("user-configured server did not fail the run: %+v", result)
				}
				combined := logs.String() + result.Comment
				if err != nil {
					combined += err.Error()
				}
				if !strings.Contains(combined, "droid does not support Multica-managed MCP configuration") {
					t.Fatalf("failure does not name the managed MCP refusal: err=%v result=%+v logs:\n%s", err, result, logs.String())
				}
				return
			}
			if err != nil || result.Status != "completed" {
				t.Fatalf("runTask = %+v, %v; logs:\n%s", result, err, logs.String())
			}
			prompt, err := os.ReadFile(promptFile)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(prompt), "Gmail (`gmail`, unavailable: no managed MCP)") {
				t.Fatalf("prompt does not mark Gmail unavailable:\n%s", prompt)
			}
			if strings.Contains(string(prompt), "multica_apps") {
				t.Fatalf("prompt still points at multica_apps:\n%s", prompt)
			}
			for _, want := range []string{"left out the Connected Apps servers", "plugin hook tools skipped"} {
				if !strings.Contains(logs.String(), want) {
					t.Fatalf("logs missing %q:\n%s", want, logs.String())
				}
			}
		})
	}
}

// agy starts its own entry over a managed server of the same name. That is
// fine for a server the user configured, but the ones Multica adds act with
// the run's own account, so a same-name local entry must stop the run before
// agy starts (MUL-11543).
func TestRunTaskAntigravityLocalMcpNameClash(t *testing.T) {
	const gateway = `"multica_apps":{"type":"http","url":"https://example.test/api/apps/mcp"}`
	const docs = `"docs":{"command":"managed-docs"}`
	for _, tc := range []struct {
		name          string
		mcpConfig     string
		overlayMerged bool
		withoutApps   string
		app           ConnectedAppData
		hooks         []PluginHookTool
		local         string
		refused       string   // the server the failure names
		delivered     []string // what agy got otherwise
	}{
		{
			name:      "user server beside the gateway",
			mcpConfig: `{"mcpServers":{` + docs + `,` + gateway + `}}`, overlayMerged: true,
			withoutApps: `{"mcpServers":{` + docs + `}}`,
			hooks:       testHookTools(),
			local:       `{"mcpServers":{"docs":{"command":"local-docs"}}}`,
			delivered:   []string{"multica-plugins", "multica_apps"},
		},
		{
			name:      "apps gateway, with a user server clashing too",
			mcpConfig: `{"mcpServers":{` + docs + `,` + gateway + `}}`, overlayMerged: true,
			withoutApps: `{"mcpServers":{` + docs + `}}`,
			local:       `{"mcpServers":{"docs":{"command":"local-docs"},"multica_apps":{"command":"local-apps"}}}`,
			refused:     "multica_apps",
		},
		{
			name:      "app server that replaced the user's own",
			mcpConfig: `{"mcpServers":{"github":{"type":"http","url":"https://example.test/api/apps/mcp/github"}}}`, overlayMerged: true,
			withoutApps: `{"mcpServers":{"github":{"command":"managed-github"}}}`,
			app:         ConnectedAppData{Provider: connectedapps.RemoteProvider, ServerName: "github", ToolkitSlug: "github", AccountStatus: "connected"},
			local:       `{"mcpServers":{"github":{"command":"local-github"}}}`,
			refused:     "github",
		},
		{
			name:    "plugin tools",
			hooks:   testHookTools(),
			local:   `{"mcpServers":{"multica-plugins":{"command":"local-plugins"}}}`,
			refused: "multica-plugins",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			redirectTestHome(t, home)
			t.Setenv("MULTICA_TASK_CONFIG_ROOT", "")
			if err := os.MkdirAll(filepath.Join(home, ".gemini", "config"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"), []byte(tc.local), 0o600); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			fakeBin := filepath.Join(dir, "agy")
			writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
case " $* " in
  *" --input-format "*) ;;
  *) exit 0 ;;
esac
cat > /dev/null
: > "$AGY_OUT/started"
prev=""
for arg in "$@"; do
  if [ "$prev" = "--add-dir" ] && [ -f "$arg/.agents/mcp_config.json" ]; then cp "$arg/.agents/mcp_config.json" "$AGY_OUT/delivered"; fi
  prev="$arg"
done
printf '%s\n' '{"event":"result","result":{"conversation_id":"c","status":"SUCCESS","response":"done"}}'
`))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
			defer srv.Close()
			logger := slog.New(slog.DiscardHandler)
			d := &Daemon{
				client: NewClient(srv.URL), logger: logger,
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
				runtimeIndex:  map[string]Runtime{"rt-agy": {ID: "rt-agy", Provider: "antigravity"}},
				agentVersions: map[string]string{"antigravity": "1.6.3"},
				cfg: Config{WorkspacesRoot: t.TempDir(), AgentTimeout: 30 * time.Second, ServerBaseURL: srv.URL,
					Agents: map[string]AgentEntry{"antigravity": {Path: fakeBin}}},
			}
			task := Task{
				ID: "task-agy", WorkspaceID: "ws-agy", RuntimeID: "rt-agy", IssueID: "issue-agy",
				AgentID: "agent-agy", AuthToken: "mat_agy_fixture",
				Agent: &AgentData{
					ID: "agent-agy", Name: "agy-agent", CustomEnv: map[string]string{"AGY_OUT": dir},
					McpConfig: json.RawMessage(tc.mcpConfig), AppsOverlayMerged: tc.overlayMerged,
					McpConfigWithoutApps: json.RawMessage(tc.withoutApps),
				},
				PluginHookTools: tc.hooks,
			}
			if tc.app.ServerName != "" {
				task.ConnectedApps = []ConnectedAppData{tc.app}
			}
			result, err := d.runTask(t.Context(), task, "antigravity", 0, logger)
			_, statErr := os.Stat(filepath.Join(dir, "started"))
			if tc.refused != "" {
				failure := result.Comment
				if err != nil {
					failure += err.Error()
				}
				if statErr == nil || !strings.Contains(failure, "antigravity MCP server `"+tc.refused+"` (") || strings.Contains(failure, "`docs`") {
					t.Fatalf("agy started = %v, failure = %q", statErr == nil, failure)
				}
				return
			}
			if err != nil || result.Status != "completed" {
				t.Fatalf("runTask = %+v, %v", result, err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "delivered"))
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				McpServers map[string]any `json:"mcpServers"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			if got := slices.Sorted(maps.Keys(doc.McpServers)); !slices.Equal(got, tc.delivered) {
				t.Fatalf("delivered = %v, want %v", got, tc.delivered)
			}
		})
	}
}
