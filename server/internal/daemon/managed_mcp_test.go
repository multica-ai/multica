package daemon

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/multica-ai/multica/server/internal/connectedapps"
)

func TestStripConnectedAppMcpServers(t *testing.T) {
	apps := []ConnectedAppData{
		{Provider: connectedapps.Provider, ServerName: connectedapps.GatewayServerName, ToolkitSlug: "gmail"},
		{Provider: connectedapps.RemoteProvider, ServerName: "linear", ToolkitSlug: "linear"},
		{Provider: connectedapps.CLIProvider, ServerName: "lark-cli", ToolkitSlug: "feishu"},
	}
	cases := []struct {
		name        string
		cfg         string
		want        string // "" means nil
		wantRemoved []string
	}{
		{
			name:        "gateway only becomes no managed MCP",
			cfg:         `{"mcpServers":{"multica_apps":{"type":"http","url":"https://example.test/mcp"}}}`,
			wantRemoved: []string{"multica_apps"},
		},
		{
			name:        "gateway and remote app servers are removed",
			cfg:         `{"mcpServers":{"multica_apps":{"type":"http"},"linear":{"type":"http"}}}`,
			wantRemoved: []string{"linear", "multica_apps"},
		},
		{
			name:        "user server is kept",
			cfg:         `{"mcpServers":{"multica_apps":{"type":"http"},"mine":{"command":"example"}}}`,
			want:        `{"mcpServers":{"mine":{"command":"example"}}}`,
			wantRemoved: []string{"multica_apps"},
		},
		{
			name: "CLI app server name is not an MCP server",
			cfg:  `{"mcpServers":{"lark-cli":{"command":"example"}}}`,
			want: `{"mcpServers":{"lark-cli":{"command":"example"}}}`,
		},
		{
			name:        "other top-level keys are kept",
			cfg:         `{"mcp":{"x":{}},"mcpServers":{"multica_apps":{"type":"http"}}}`,
			want:        `{"mcp":{"x":{}}}`,
			wantRemoved: []string{"multica_apps"},
		},
		{name: "explicit empty set is unchanged", cfg: `{"mcpServers":{}}`, want: `{"mcpServers":{}}`},
		{name: "no mcpServers key is unchanged", cfg: `{"other":1}`, want: `{"other":1}`},
		{name: "null is unchanged", cfg: `null`, want: `null`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, removed, err := stripConnectedAppMcpServers(json.RawMessage(tc.cfg), apps)
			if err != nil {
				t.Fatalf("error = %v", err)
			}
			if !reflect.DeepEqual(removed, tc.wantRemoved) {
				t.Fatalf("removed = %v, want %v", removed, tc.wantRemoved)
			}
			if tc.want == "" {
				if got != nil {
					t.Fatalf("config = %s, want nil", got)
				}
				return
			}
			if string(got) != tc.want {
				t.Fatalf("config = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestStripConnectedAppMcpServersRejectsMalformed(t *testing.T) {
	bad := json.RawMessage(`{"mcpServers":[1]}`)
	got, removed, err := stripConnectedAppMcpServers(bad, nil)
	if err == nil || removed != nil || string(got) != string(bad) {
		t.Fatalf("got %s, %v, %v; want unchanged with an error", got, removed, err)
	}
}

func TestMarkAppsWithoutManagedMcpCopies(t *testing.T) {
	apps := []ConnectedAppData{{Provider: connectedapps.Provider, ServerName: connectedapps.GatewayServerName, ToolkitSlug: "gmail"}}
	marked := markAppsWithoutManagedMcp(apps)
	if !marked[0].MCPUnavailable {
		t.Fatal("app not marked")
	}
	if apps[0].MCPUnavailable {
		t.Fatal("claimed app list was modified in place")
	}
	if got := markAppsWithoutManagedMcp(nil); got != nil {
		t.Fatalf("nil apps = %v", got)
	}
}
