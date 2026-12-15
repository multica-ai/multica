package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestProviderRejectsManagedMcp(t *testing.T) {
	for _, provider := range []string{"droid", "amp"} {
		if !providerRejectsManagedMcp(provider) {
			t.Errorf("providerRejectsManagedMcp(%q) = false, want true", provider)
		}
	}
	for _, provider := range []string{"", "claude", "codex", "cursor", "opencode", "antigravity"} {
		if providerRejectsManagedMcp(provider) {
			t.Errorf("providerRejectsManagedMcp(%q) = true, want false", provider)
		}
	}
}

func TestConnectedAppsWithoutMCPKeepsOnlyCLIApps(t *testing.T) {
	apps := []ConnectedAppData{
		{Provider: connectedapps.Provider, ServerName: connectedapps.GatewayServerName, ToolkitSlug: "gmail"},
		{Provider: connectedapps.RemoteProvider, ServerName: "linear", ToolkitSlug: "linear"},
		{Provider: connectedapps.CLIProvider, ServerName: "lark-cli", ToolkitSlug: "feishu"},
	}
	got := connectedAppsWithoutMCP(apps)
	if len(got) != 1 || got[0].ToolkitSlug != "feishu" {
		t.Fatalf("connectedAppsWithoutMCP() = %+v, want only the feishu CLI app", got)
	}
	if got := connectedAppsWithoutMCP(apps[:2]); got != nil {
		t.Fatalf("connectedAppsWithoutMCP() = %+v, want nil when no CLI app remains", got)
	}
}

func TestStripPlatformMcpServers(t *testing.T) {
	apps := []ConnectedAppData{
		{Provider: connectedapps.RemoteProvider, ServerName: "linear", ToolkitSlug: "linear"},
		{Provider: connectedapps.CLIProvider, ServerName: "lark-cli", ToolkitSlug: "feishu"},
	}
	cases := []struct {
		name        string
		cfg         string
		wantNil     bool
		wantServers []string
		wantRemoved []string
		wantKeys    []string
	}{
		{
			name:        "gateway only becomes no managed MCP",
			cfg:         `{"mcpServers":{"multica_apps":{"type":"http","url":"https://example.test/mcp"}}}`,
			wantNil:     true,
			wantRemoved: []string{"multica_apps"},
		},
		{
			name:        "gateway, app and plugin servers are all removed",
			cfg:         `{"mcpServers":{"multica_apps":{"type":"http"},"linear":{"type":"http"},"multica-plugins":{"type":"http"}}}`,
			wantNil:     true,
			wantRemoved: []string{"linear", "multica-plugins", "multica_apps"},
		},
		{
			name:        "user server is kept",
			cfg:         `{"mcpServers":{"multica_apps":{"type":"http"},"mine":{"command":"example"}}}`,
			wantServers: []string{"mine"},
			wantRemoved: []string{"multica_apps"},
		},
		{
			name:        "CLI app server name is not treated as injected MCP",
			cfg:         `{"mcpServers":{"lark-cli":{"command":"example"}}}`,
			wantServers: []string{"lark-cli"},
		},
		{
			name:        "other top-level keys are kept",
			cfg:         `{"mcp":{"x":{}},"mcpServers":{"multica_apps":{"type":"http"}}}`,
			wantRemoved: []string{"multica_apps"},
			wantKeys:    []string{"mcp"},
		},
		{
			name:        "explicit empty set is unchanged",
			cfg:         `{"mcpServers":{}}`,
			wantServers: []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, removed, err := stripPlatformMcpServers(json.RawMessage(tc.cfg), apps)
			if err != nil {
				t.Fatalf("stripPlatformMcpServers() error = %v", err)
			}
			if !reflect.DeepEqual(removed, tc.wantRemoved) {
				t.Fatalf("removed = %v, want %v", removed, tc.wantRemoved)
			}
			if tc.wantNil {
				if got != nil {
					t.Fatalf("config = %s, want nil", got)
				}
				return
			}
			if len(tc.wantRemoved) == 0 && string(got) != tc.cfg {
				t.Fatalf("config = %s, want unchanged %s", got, tc.cfg)
			}
			var document map[string]json.RawMessage
			if err := json.Unmarshal(got, &document); err != nil {
				t.Fatalf("result is not JSON: %v", err)
			}
			for _, key := range tc.wantKeys {
				if _, ok := document[key]; !ok {
					t.Fatalf("config = %s, missing top-level key %q", got, key)
				}
			}
			if tc.wantServers == nil {
				if _, ok := document["mcpServers"]; ok {
					t.Fatalf("config = %s, want no mcpServers", got)
				}
				return
			}
			var servers map[string]json.RawMessage
			if err := json.Unmarshal(document["mcpServers"], &servers); err != nil {
				t.Fatalf("mcpServers is not an object: %v", err)
			}
			if len(servers) != len(tc.wantServers) {
				t.Fatalf("mcpServers = %s, want %v", document["mcpServers"], tc.wantServers)
			}
			for _, name := range tc.wantServers {
				if _, ok := servers[name]; !ok {
					t.Fatalf("mcpServers = %s, missing %q", document["mcpServers"], name)
				}
			}
		})
	}
}

func TestStripPlatformMcpServersPassesThroughAbsentAndMalformed(t *testing.T) {
	for _, cfg := range []json.RawMessage{nil, json.RawMessage("null"), json.RawMessage(`{"other":1}`)} {
		got, removed, err := stripPlatformMcpServers(cfg, nil)
		if err != nil || removed != nil || string(got) != string(cfg) {
			t.Fatalf("stripPlatformMcpServers(%s) = %s, %v, %v; want unchanged", cfg, got, removed, err)
		}
	}
	bad := json.RawMessage(`{"mcpServers":[1]}`)
	got, removed, err := stripPlatformMcpServers(bad, nil)
	if err == nil || removed != nil || string(got) != string(bad) {
		t.Fatalf("malformed config = %s, %v, %v; want unchanged with error", got, removed, err)
	}
}

// The droid backend checks for managed MCP before it looks for the
// executable, so the error tells which check stopped the launch.
func TestDroidLaunchAfterStrippingPlatformMcp(t *testing.T) {
	backend, err := agent.New("droid", agent.Config{ExecutablePath: filepath.Join(t.TempDir(), "droid")})
	if err != nil {
		t.Fatal(err)
	}
	launch := func(cfg string) error {
		stripped, _, err := stripPlatformMcpServers(json.RawMessage(cfg), nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = backend.Execute(context.Background(), "task", agent.ExecOptions{McpConfig: stripped})
		return err
	}
	if err := launch(`{"mcpServers":{"multica_apps":{"type":"http"},"multica-plugins":{"type":"http"}}}`); err == nil || strings.Contains(err.Error(), "managed MCP") {
		t.Fatalf("injected servers only: error = %v, want the missing-executable error", err)
	}
	if err := launch(`{"mcpServers":{"multica_apps":{"type":"http"},"mine":{"command":"example"}}}`); err == nil || !strings.Contains(err.Error(), "managed MCP") {
		t.Fatalf("user server kept: error = %v, want the managed MCP error", err)
	}
}
