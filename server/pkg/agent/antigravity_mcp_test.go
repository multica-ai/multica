package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuildAntigravityMcpServersConvertsEntries(t *testing.T) {
	t.Parallel()

	raw := json.RawMessage(`{"mcpServers":{
		"fs":{"command":"npx","args":["-y","server-filesystem","."],"env":{"ROOT":"/work"}},
		"pinned":{"command":"./bin/mcp","cwd":"/tools"},
		"remote":{"type":"http","url":"https://mcp.example.com/mcp","headers":{"Authorization":"Bearer token"}},
		"untyped":{"url":"https://other.example.com/mcp"},
		"legacy":{"type":"sse","url":"https://sse.example.com/sse"},
		"broken":{"args":["--flag"]}
	}}`)
	got, err := buildAntigravityMcpServers(raw, "/work", quietAntigravityLogger())
	if err != nil {
		t.Fatalf("buildAntigravityMcpServers: %v", err)
	}
	want := map[string]antigravityMcpServer{
		"fs":      {Command: "npx", Args: []string{"-y", "server-filesystem", "."}, Env: map[string]string{"ROOT": "/work"}, Cwd: "/work"},
		"pinned":  {Command: "./bin/mcp", Cwd: "/tools"},
		"remote":  {ServerURL: "https://mcp.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer token"}},
		"untyped": {ServerURL: "https://other.example.com/mcp"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("servers mismatch\n got: %+v\nwant: %+v", got, want)
	}
}

func TestBuildAntigravityMcpServersReturnsNothingWithoutServers(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{``, `null`, `{}`, `{"mcpServers":{}}`} {
		got, err := buildAntigravityMcpServers(json.RawMessage(raw), "/work", quietAntigravityLogger())
		if err != nil {
			t.Fatalf("buildAntigravityMcpServers(%q): %v", raw, err)
		}
		if len(got) != 0 {
			t.Fatalf("buildAntigravityMcpServers(%q) = %+v, want no servers", raw, got)
		}
	}
}

func TestBuildAntigravityMcpServersRejectsInvalidJSON(t *testing.T) {
	t.Parallel()

	if _, err := buildAntigravityMcpServers(json.RawMessage(`{"mcpServers":`), "/work", quietAntigravityLogger()); err == nil {
		t.Fatal("expected an error for malformed mcp_config")
	}
}

func TestValidateAntigravityMcpVersion(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"1.5.27", "1.6.0", "agy 2.0.1"} {
		if err := validateAntigravityMcpVersion(version); err != nil {
			t.Fatalf("validateAntigravityMcpVersion(%q) = %v, want nil", version, err)
		}
	}
	for _, version := range []string{"1.5.26", "1.1.10", "", "unknown"} {
		if err := validateAntigravityMcpVersion(version); err == nil {
			t.Fatalf("validateAntigravityMcpVersion(%q) = nil, want an error", version)
		}
	}
}

func TestWriteAntigravityMcpPluginWritesPrivatePlugin(t *testing.T) {
	t.Parallel()

	servers := map[string]antigravityMcpServer{
		"remote": {ServerURL: "https://mcp.example.com/mcp", Headers: map[string]string{"X-Key": "secret"}},
	}
	root, err := writeAntigravityMcpPlugin(servers)
	if err != nil {
		t.Fatalf("writeAntigravityMcpPlugin: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	pluginDir := filepath.Join(root, ".agents", "plugins", antigravityMcpPluginName)
	manifest, err := os.ReadFile(filepath.Join(pluginDir, "plugin.json"))
	if err != nil {
		t.Fatalf("read plugin.json: %v", err)
	}
	if string(manifest) != `{"name":"multica"}` {
		t.Fatalf("plugin.json = %s", manifest)
	}

	configPath := filepath.Join(pluginDir, "mcp_config.json")
	config, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read mcp_config.json: %v", err)
	}
	want := `{"mcpServers":{"remote":{"serverUrl":"https://mcp.example.com/mcp","headers":{"X-Key":"secret"}}}}`
	if string(config) != want {
		t.Fatalf("mcp_config.json = %s\nwant %s", config, want)
	}
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("stat mcp_config.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("mcp_config.json mode = %o, want 600", perm)
	}
}

func TestWriteAntigravityMcpPluginSkipsEmptyConfig(t *testing.T) {
	t.Parallel()

	root, err := writeAntigravityMcpPlugin(nil)
	if err != nil {
		t.Fatalf("writeAntigravityMcpPlugin: %v", err)
	}
	if root != "" {
		_ = os.RemoveAll(root)
		t.Fatalf("root = %q, want no plugin directory", root)
	}
}

// fakeAgyMcpCaptureScript copies the plugin config from any --add-dir that
// holds one, records that directory, and then completes a turn.
func fakeAgyMcpCaptureScript(capturePath string) string {
	return fmt.Sprintf(`#!/bin/sh
prev=""
for arg in "$@"; do
  if [ "$prev" = "--add-dir" ] && [ -f "$arg/.agents/plugins/multica/mcp_config.json" ]; then
    cp "$arg/.agents/plugins/multica/mcp_config.json" %[1]q
    printf '%%s' "$arg" > %[1]q.dir
  fi
  prev="$arg"
done
printf '%%s\n' '{"event":"result","result":{"conversation_id":"87a6d8f2-8523-46fc-8fc9-87e630cbe295","status":"SUCCESS","response":"ok\n"}}'
exit 0
`, capturePath)
}

func runAntigravityWithMcpConfig(t *testing.T, mcpConfig json.RawMessage) (capturePath, workDir string) {
	t.Helper()
	dir := t.TempDir()
	capturePath = filepath.Join(dir, "captured.json")
	fakePath := filepath.Join(dir, "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyMcpCaptureScript(capturePath)))

	backend, err := New("antigravity", Config{ExecutablePath: fakePath, CLIVersion: antigravityMcpMinVersion, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "prompt", ExecOptions{Cwd: dir, McpConfig: mcpConfig})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "completed" {
		t.Fatalf("result = status %q error %q", result.Status, result.Error)
	}
	return capturePath, dir
}

func TestAntigravityBackendDeliversMcpServersThroughPlugin(t *testing.T) {
	t.Parallel()

	capturePath, workDir := runAntigravityWithMcpConfig(t, json.RawMessage(
		`{"mcpServers":{"local":{"command":"mcp-server"},"remote":{"type":"http","url":"https://mcp.example.com/mcp","headers":{"X-Key":"secret"}}}}`))

	captured, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("agy did not see a plugin in any --add-dir: %v", err)
	}
	wantServers := map[string]antigravityMcpServer{
		"local":  {Command: "mcp-server", Cwd: workDir},
		"remote": {ServerURL: "https://mcp.example.com/mcp", Headers: map[string]string{"X-Key": "secret"}},
	}
	wantBytes, err := json.Marshal(map[string]any{"mcpServers": wantServers})
	if err != nil {
		t.Fatalf("encode want: %v", err)
	}
	if want := string(wantBytes); string(captured) != want {
		t.Fatalf("plugin config = %s\nwant %s", captured, want)
	}

	pluginRoot, err := os.ReadFile(capturePath + ".dir")
	if err != nil {
		t.Fatalf("read captured plugin dir: %v", err)
	}
	if _, err := os.Stat(string(pluginRoot)); !os.IsNotExist(err) {
		t.Fatalf("plugin dir %s still exists after the run (stat err %v)", pluginRoot, err)
	}
}

func TestAntigravityBackendAddsNoPluginWithoutMcpConfig(t *testing.T) {
	t.Parallel()

	capturePath, _ := runAntigravityWithMcpConfig(t, nil)
	if _, err := os.Stat(capturePath); !os.IsNotExist(err) {
		t.Fatalf("agy saw an MCP plugin with no mcp_config (stat err %v)", err)
	}
}

func TestAntigravityBackendRejectsMcpOnOldAgy(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	fakePath := filepath.Join(dir, "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyMcpCaptureScript(filepath.Join(dir, "captured.json"))))
	backend, err := New("antigravity", Config{ExecutablePath: fakePath, CLIVersion: "1.5.26", Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	_, err = backend.Execute(context.Background(), "prompt", ExecOptions{
		Cwd:       dir,
		McpConfig: json.RawMessage(`{"mcpServers":{"local":{"command":"mcp-server"}}}`),
	})
	if err == nil || !strings.Contains(err.Error(), antigravityMcpMinVersion) {
		t.Fatalf("execute error = %v, want one naming agy %s", err, antigravityMcpMinVersion)
	}
}
