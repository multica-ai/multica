package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

var testRuntimeMcpServers = []map[string]any{{"name": "fs", "transport": "stdio", "source": "User config", "enabled": false}}

func runtimeMcpTestCmd(t *testing.T, discovery map[string]any, output string) *cobra.Command {
	t.Helper()
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/runtimes/rt-1/local-skills":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "req-1", "status": "pending"})
		case "GET /api/runtimes/rt-1/local-skills/req-1":
			_ = json.NewEncoder(w).Encode(discovery)
		case "GET /api/agents/ag-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"runtime_id": "rt-1"})
		case "GET /api/agents/ag-1/mcp-servers":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "srv-1", "name": "linear", "transport": "http", "enabled": true}})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)

	cmd := &cobra.Command{}
	for _, f := range []string{"server-url", "workspace-id", "profile", "output"} {
		cmd.Flags().String(f, "", "")
	}
	_ = cmd.Flags().Set("server-url", srv.URL)
	_ = cmd.Flags().Set("workspace-id", "ws-1")
	_ = cmd.Flags().Set("output", output)
	return cmd
}

func TestRunRuntimeMcpList(t *testing.T) {
	cases := []struct {
		name, output, wantOut, wantErr string
		discovery                      map[string]any
	}{
		{"json", "json", `"name": "fs"`, "", map[string]any{"status": "completed", "mcp_supported": true, "mcp_servers": testRuntimeMcpServers}},
		{"table", "table", "disabled", "", map[string]any{"status": "completed", "mcp_supported": true, "mcp_servers": testRuntimeMcpServers}},
		{"empty", "json", "[]", "", map[string]any{"status": "completed", "mcp_supported": true}},
		{"failed", "json", "", "discovery failed boom", map[string]any{"status": "failed", "error": "boom"}},
		{"unsupported", "json", "", "does not report", map[string]any{"status": "completed"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := runtimeMcpTestCmd(t, tc.discovery, tc.output)
			out, err := captureRuntimeStdout(t, func() error { return runRuntimeMcpList(cmd, []string{"rt-1"}) })
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || !strings.Contains(out, tc.wantOut) {
				t.Fatalf("out = %q, err = %v, want %q", out, err, tc.wantOut)
			}
		})
	}
}

func TestRunAgentMcpListIncludesInheritedServers(t *testing.T) {
	discovery := map[string]any{"status": "completed", "mcp_supported": true, "mcp_servers": testRuntimeMcpServers}
	for output, want := range map[string][]string{
		"json":  {`"name": "linear"`, `"name": "fs"`, `"inherited": true`},
		"table": {"linear", "Inherited from runtime:", "fs"},
	} {
		t.Run(output, func(t *testing.T) {
			cmd := runtimeMcpTestCmd(t, discovery, output)
			out, err := captureRuntimeStdout(t, func() error { return runAgentMcpList(cmd, []string{"ag-1"}) })
			if err != nil {
				t.Fatalf("runAgentMcpList: %v", err)
			}
			for _, w := range want {
				if !strings.Contains(out, w) {
					t.Fatalf("output missing %q:\n%s", w, out)
				}
			}
		})
	}
}
