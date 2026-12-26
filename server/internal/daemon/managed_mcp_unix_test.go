//go:build unix

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
