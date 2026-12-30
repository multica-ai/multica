package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Exercise the claim through the real Claude launch path. The fake CLI copies
// the config before cleanup so dropping the Apps server can't make this pass.
func TestRunTaskClaudeAppsOverlay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	redirectTestHome(t, home)
	const local = `{"url":"https://local.example/mcp"}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"local":`+local+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fake, []byte(`#!/bin/sh
printf '%s\n' "$@" > "$CAPTURE/args"
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--mcp-config" ]; then
    cp "$2" "$CAPTURE/config" || exit 1
  fi
  shift
done
IFS= read -r _
printf '%s\n' '{"type":"result","subtype":"success","session_id":"fixture","result":"done"}'
`))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	d := &Daemon{
		client: NewClient(srv.URL), logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
		cfg: Config{
			WorkspacesRoot: t.TempDir(), AgentTimeout: 5 * time.Second, ServerBaseURL: srv.URL,
			Agents: map[string]AgentEntry{"claude": {Path: fake}},
		},
	}

	const apps = `"multica_apps":{"type":"http","url":"https://apps.example/mcp"}`
	const config = `"mcp_config":{"mcpServers":{` + apps + `}}`
	const overlay = `"apps_overlay_merged":true,` + config
	const shared = `"shared":{"command":"workspace"}`
	const workspace = `{"agent":{
		"apps_overlay_merged":true,
		"mcp_config_without_apps":{"mcpServers":{` + shared + `}},
		"mcp_config":{"mcpServers":{` + shared + `,` + apps + `}}
	}}`
	const collision = `{"agent":{` + overlay + `,
		"mcp_config_without_apps":{"mcpServers":{"multica_apps":{"command":"mine"}}}
	}}`
	for _, tc := range []struct {
		name, claim string
		strict      bool
		servers     []string
	}{
		{"unmanaged", `{}`, false, nil},
		{"null", `{"agent":{"mcp_config":null}}`, false, nil},
		{"empty", `{"agent":{"mcp_config":{}}}`, true, []string{"local"}},
		{"apps only", `{"agent":{` + overlay + `}}`, false, []string{"multica_apps"}},
		{"null plus apps", `{"agent":{` + overlay + `,"mcp_config_without_apps":null}}`, false, []string{"multica_apps"}},
		{"empty plus apps", `{"agent":{` + overlay + `,"mcp_config_without_apps":{}}}`, true, []string{"local", "multica_apps"}},
		{"empty servers plus apps", `{"agent":{` + overlay + `,"mcp_config_without_apps":{"mcpServers":{}}}}`,
			true, []string{"local", "multica_apps"}},
		{"workspace plus apps", workspace, true, []string{"local", "multica_apps", "shared"}},
		{"saved name collision", collision, true, []string{"local", "multica_apps"}},
		{"no transport declared", `{"agent":{"mcp_config":{"mcpServers":{"remote":{"url":"https://remote.example/mcp"}}}}}`,
			true, []string{"local", "remote"}},
		{"legacy claim", `{"agent":{` + config + `}}`, true, []string{"local", "multica_apps"}},
		{"explicit strict", `{"agent":{` + overlay + `,"custom_args":["--strict-mcp-config"]}}`, true, []string{"multica_apps"}},
		{"plugin plus apps", `{"agent":{` + overlay + `},"plugin_hook_tools":[{"name":"example"}]}`,
			true, []string{"local", "multica-plugins", "multica_apps"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capture := t.TempDir()
			t.Setenv("CAPTURE", capture)
			task := Task{
				AuthToken: "mat_fixture",
				ID:        strings.ReplaceAll(tc.name, " ", "-"), WorkspaceID: "ws", RuntimeID: "rt",
				IssueID: "issue", AgentID: "agent", Agent: &AgentData{ID: "agent", Name: "test"},
			}
			if err := json.Unmarshal([]byte(tc.claim), &task); err != nil {
				t.Fatal(err)
			}
			result, err := d.runTask(t.Context(), task, "claude", 0, d.logger)
			if err != nil || result.Status != "completed" {
				t.Fatalf("run status = %q, err = %v", result.Status, err)
			}
			raw, err := os.ReadFile(filepath.Join(capture, "args"))
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(string(raw), "\n")
			if got := slices.Contains(args, "--strict-mcp-config"); got != tc.strict {
				t.Errorf("--strict-mcp-config = %t, want %t", got, tc.strict)
			}
			if got := slices.Contains(args, "--mcp-config"); got != (tc.servers != nil) {
				t.Fatalf("--mcp-config = %t, want servers %v", got, tc.servers)
			}
			if tc.servers == nil {
				return
			}
			data, err := os.ReadFile(filepath.Join(capture, "config"))
			if err != nil {
				t.Fatal(err)
			}
			var cfg struct {
				Servers map[string]json.RawMessage `json:"mcpServers"`
			}
			if err := json.Unmarshal(data, &cfg); err != nil {
				t.Fatal(err)
			}
			if got := slices.Sorted(maps.Keys(cfg.Servers)); !slices.Equal(got, tc.servers) {
				t.Errorf("config servers = %v, want %v", got, tc.servers)
			}
			// Claude Code needs the transport spelled out. Only the servers
			// Multica manages get it; the user's own file is passed on as it is.
			if got, ok := cfg.Servers["local"]; ok && string(got) != local {
				t.Errorf("local server = %s, want %s", got, local)
			}
			const remote = `{"type":"http","url":"https://remote.example/mcp"}`
			if got, ok := cfg.Servers["remote"]; ok && string(got) != remote {
				t.Errorf("remote server = %s, want %s", got, remote)
			}
		})
	}
}
