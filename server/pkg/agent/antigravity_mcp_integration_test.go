//go:build agentintegration

package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestAntigravityRealLoadsManagedMcp runs the installed agy with a managed
// Streamable HTTP server and checks that agy connected to it with the managed
// headers. It guards the --add-dir delivery channel against upstream changes,
// since workspace-level MCP loading has not been stable across agy releases.
// It uses the signed-in account for one short turn.
func TestAntigravityRealLoadsManagedMcp(t *testing.T) {
	requireRealAgentSmoke(t)
	if testing.Short() {
		t.Skip("skipping real-binary smoke test in -short mode")
	}
	execPath, err := exec.LookPath("agy")
	if err != nil {
		t.Skipf("agy is not installed: %v", err)
	}
	versionOut, err := exec.Command(execPath, "--version").Output()
	version := strings.TrimSpace(string(versionOut))
	if err != nil || antigravityMcpVersionError(version) != nil {
		t.Skipf("agy %q is below the managed MCP floor %s", version, antigravityMcpMinVersion)
	}

	var mu sync.Mutex
	var initAuth string
	initialized := make(chan struct{})
	var once sync.Once
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			mu.Lock()
			initAuth = r.Header.Get("Authorization")
			mu.Unlock()
			once.Do(func() { close(initialized) })
			result = map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "multica-probe", "version": "1.0.0"},
			}
		case "tools/list":
			result = map[string]any{"tools": []any{}}
		default:
			result = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer probe.Close()

	backend, err := New("antigravity", Config{
		ExecutablePath: execPath,
		CLIVersion:     version,
		BuiltinRuntime: true,
		Logger:         quietAntigravityLogger(),
	})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	config, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"multica_smoke_probe": map[string]any{
			"type":    "http",
			"url":     probe.URL + "/mcp",
			"headers": map[string]any{"Authorization": "Bearer smoke-token"},
		},
	}})
	result := runAntigravityRealTurn(t, ctx, backend, "Reply with exactly MCP_OK and nothing else.", ExecOptions{
		Cwd:       t.TempDir(),
		Timeout:   3 * time.Minute,
		McpConfig: config,
	})

	select {
	case <-initialized:
	default:
		t.Fatalf("agy %s never sent initialize to the managed MCP server; output = %q", version, result.Output)
	}
	mu.Lock()
	defer mu.Unlock()
	if initAuth != "Bearer smoke-token" {
		t.Fatalf("initialize Authorization = %q, want the managed header", initAuth)
	}
}
