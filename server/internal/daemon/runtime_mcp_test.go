package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestListRuntimeLocalMcpServersCodexRedactsDetails(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("CODEX_HOME", "")
	configDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := `[mcp_servers.fetch]
command = "uvx"
args = ["mcp-server-fetch", "--token", "secret"]

[mcp_servers.docs]
url = "https://secret.example/mcp"
enabled = false
`
	if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	servers, supported, err := listRuntimeLocalMcpServers("codex", "")
	if err != nil {
		t.Fatal(err)
	}
	if !supported || len(servers) != 2 {
		t.Fatalf("supported=%v servers=%#v", supported, servers)
	}
	if servers[0].Name != "docs" || servers[0].Transport != "http" || servers[0].Enabled {
		t.Fatalf("docs summary = %#v", servers[0])
	}
	if servers[1].Name != "fetch" || servers[1].Transport != "stdio" || !servers[1].Enabled {
		t.Fatalf("fetch summary = %#v", servers[1])
	}
}

func TestListRuntimeLocalMcpServersClaudeMissingConfig(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	servers, supported, err := listRuntimeLocalMcpServers("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	if !supported || len(servers) != 0 {
		t.Fatalf("supported=%v servers=%#v", supported, servers)
	}
}

func TestListRuntimeLocalMcpServersOmpReadsNativeConfig(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	configDir := filepath.Join(home, ".omp", "agent")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := `{"mcpServers":{"native":{"command":"native-server","enabled":false}}}`
	if err := os.WriteFile(filepath.Join(configDir, "mcp.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	servers, supported, err := listRuntimeLocalMcpServers("omp", "")
	if err != nil {
		t.Fatal(err)
	}
	if !supported || len(servers) != 1 {
		t.Fatalf("supported=%v servers=%#v", supported, servers)
	}
	if servers[0].Name != "native" || servers[0].Transport != "stdio" || servers[0].Enabled {
		t.Fatalf("native summary = %#v", servers[0])
	}
}

func TestListRuntimeLocalMcpServersClaudeEnabledPlugin(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	installPath := writeTestClaudePlugin(t, home, "paper-desktop@paper", "paper-desktop", true)
	config := `{"mcpServers":{"paper":{"type":"http","url":"http://127.0.0.1:29979/mcp"}}}`
	if err := os.WriteFile(filepath.Join(installPath, "mcp.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	servers, supported, err := listRuntimeLocalMcpServers("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	if !supported || len(servers) != 1 {
		t.Fatalf("supported=%v servers=%#v", supported, servers)
	}
	if servers[0].Name != "paper" || servers[0].Transport != "http" || !servers[0].Enabled {
		t.Fatalf("plugin MCP summary = %#v", servers[0])
	}
	if servers[0].Source != "Claude Plugin · paper-desktop" {
		t.Fatalf("plugin MCP source = %q", servers[0].Source)
	}
}

func TestListRuntimeLocalMcpServersUnknownProvider(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	servers, supported, err := listRuntimeLocalMcpServers("future-runtime", "")
	if err != nil {
		t.Fatal(err)
	}
	if supported || len(servers) != 0 {
		t.Fatalf("supported=%v servers=%#v", supported, servers)
	}
}

func TestListRuntimeLocalMcpServersPi(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	configDir := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := `{"mcpServers":{"native":{"command":"native-server","enabled":false}}}`
	if err := os.WriteFile(filepath.Join(configDir, "mcp.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	servers, supported, err := listRuntimeLocalMcpServers("pi", "")
	if err != nil {
		t.Fatal(err)
	}
	if !supported || len(servers) != 1 {
		t.Fatalf("supported=%v servers=%#v", supported, servers)
	}
	if servers[0].Name != "native" || servers[0].Transport != "stdio" || servers[0].Enabled {
		t.Fatalf("native summary = %#v", servers[0])
	}
}

func TestMergeRuntimeAndAgentMcpConfigPiLeavesUserFileAlone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	configDir := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "mcp.json"), []byte(`{"mcpServers":{"runtime-only":{"command":"runtime-server"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	merged, err := mergeRuntimeAndAgentMcpConfig("pi", "", json.RawMessage(`{"mcpServers":{"agent":{"command":"agent-server"}}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		McpServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(merged, &document); err != nil {
		t.Fatal(err)
	}
	if _, ok := document.McpServers["runtime-only"]; ok {
		t.Fatalf("user server was copied into the task config: %#v", document.McpServers)
	}
	if document.McpServers["agent"]["command"] != "agent-server" {
		t.Fatalf("merged servers = %#v", document.McpServers)
	}
}

func TestListRuntimeLocalMcpServersAntigravity(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	configDir := filepath.Join(home, ".gemini", "config")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(configDir, "mcp_config.json")

	// agy creates the file empty; that is no servers, not a parse failure.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	servers, supported, err := listRuntimeLocalMcpServers("antigravity", "")
	if err != nil || !supported || len(servers) != 0 {
		t.Fatalf("empty file: supported=%v servers=%#v err=%v", supported, servers, err)
	}

	config := `{"mcpServers":{"legacy":{"serverUrl":"https://example.test/mcp","headers":{"Authorization":"Bearer secret"}},"local":{"command":"local-server","disabled":true}}}`
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	servers, supported, err = listRuntimeLocalMcpServers("antigravity", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []runtimeLocalMcpServerSummary{
		{Name: "legacy", Transport: "http", Source: "User config", Enabled: true},
		{Name: "local", Transport: "stdio", Source: "User config", Enabled: false},
	}
	if !supported || !reflect.DeepEqual(servers, want) {
		t.Fatalf("supported=%v servers=%#v", supported, servers)
	}
}

// agy loads its global file on every run by itself, so the task config must
// carry only what Multica manages.
func TestMergeRuntimeAndAgentMcpConfigAntigravityLeavesUserFileAlone(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	configDir := filepath.Join(home, ".gemini", "config")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "mcp_config.json"), []byte(`{"mcpServers":{"runtime-only":{"command":"runtime-server"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	agentConfig := json.RawMessage(`{"mcpServers":{"agent":{"command":"agent-server"}}}`)
	merged, err := mergeRuntimeAndAgentMcpConfig("antigravity", "1.5.32", agentConfig, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(merged) != string(agentConfig) {
		t.Fatalf("merged = %s, want the agent config unchanged", merged)
	}
}

func TestMergeRuntimeAndAgentMcpConfigOmpUsesAgentConfig(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	merged, err := mergeRuntimeAndAgentMcpConfig("omp", "", json.RawMessage(`{"mcpServers":{"agent":{"command":"agent-server"}}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		McpServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(merged, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.McpServers) != 1 || document.McpServers["agent"]["command"] != "agent-server" {
		t.Fatalf("merged servers = %#v", document.McpServers)
	}
}

func TestMergeRuntimeAndAgentMcpConfigClaudeCombinesAndAgentWins(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	runtimeConfig := `{"mcpServers":{"runtime-only":{"command":"runtime-cmd","env":{"TOKEN":"local-secret"}},"shared":{"command":"runtime-shared"}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(runtimeConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	installPath := writeTestClaudePlugin(t, home, "paper-desktop@paper", "paper-desktop", true)
	if err := os.WriteFile(filepath.Join(installPath, "mcp.json"), []byte(`{"mcpServers":{"paper":{"type":"http","url":"http://127.0.0.1:29979/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	merged, err := mergeRuntimeAndAgentMcpConfig("claude", "", json.RawMessage(`{"mcpServers":{"shared":{"command":"agent-shared"},"agent-only":{"url":"https://agent.example/mcp"}}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		McpServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(merged, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.McpServers) != 4 {
		t.Fatalf("merged servers = %#v", document.McpServers)
	}
	if got := document.McpServers["shared"]["command"]; got != "agent-shared" {
		t.Fatalf("shared command = %#v, want agent-shared", got)
	}
	if got := document.McpServers["runtime-only"]["command"]; got != "runtime-cmd" {
		t.Fatalf("runtime-only command = %#v", got)
	}
	if got := document.McpServers["runtime-only"]["env"].(map[string]any)["TOKEN"]; got != "local-secret" {
		t.Fatalf("runtime secret was not preserved locally: %#v", got)
	}
	if got := document.McpServers["paper"]["url"]; got != "http://127.0.0.1:29979/mcp" {
		t.Fatalf("plugin server url = %#v", got)
	}
}

func TestNormalizeClaudeMcpTransports(t *testing.T) {
	for _, tc := range []struct{ name, entry, want string }{
		{"url only", `{"url":"https://a.example","headers":{"X":"1"},"timeout":9007199254740993}`, `{"headers":{"X":"1"},"timeout":9007199254740993,"type":"http","url":"https://a.example"}`},
		{"blank type", `{"type":" ","url":"https://a.example"}`, `{"type":"http","url":"https://a.example"}`},
		{"null type", `{"type":null,"url":"https://a.example"}`, `{"type":"http","url":"https://a.example"}`},
		{"remote", `{"type":"remote","url":"https://a.example"}`, `{"type":"http","url":"https://a.example"}`},
		{"uppercase", `{"type":"HTTP","url":"https://a.example"}`, `{"type":"http","url":"https://a.example"}`},
		{"streamable", `{"type":"streamable-http","url":"https://a.example"}`, `{"type":"http","url":"https://a.example"}`},
		{"sse", `{"type":"SSE","url":"https://a.example"}`, `{"type":"sse","url":"https://a.example"}`},
		{"local", `{"type":"local","command":"a"}`, `{"command":"a","type":"stdio"}`},
		{"blank type with command", `{"type":"","command":"a"}`, `{"command":"a","type":"stdio"}`},
		{"command only", `{"command":"a"}`, ""},
		{"command and url", `{"command":"a","url":"https://a.example"}`, ""},
		{"command list and url", `{"command":["a"],"url":"https://a.example"}`, ""},
		{"remote with command", `{"type":"remote","command":"a","url":"https://a.example"}`, ""},
		{"local with url", `{"type":"local","command":"a","url":"https://a.example"}`, ""},
		{"empty command and url", `{"command":"","url":"https://a.example"}`, `{"command":"","type":"http","url":"https://a.example"}`},
		{"websocket", `{"type":"ws","url":"wss://a.example"}`, ""},
		{"scheme as type", `{"type":"https","url":"https://a.example"}`, ""},
		{"type is not a string", `{"type":1,"url":"https://a.example"}`, ""},
		{"blank url", `{"url":" "}`, ""},
		{"disabled", `{"disabled":true,"url":"https://a.example"}`, ""},
		{"not enabled", `{"enabled":false,"url":"https://a.example"}`, ""},
		{"not an object", `"a"`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if want == "" {
				want = tc.entry
			}
			got := normalizeClaudeMcpTransports(json.RawMessage(`{"mcpServers":{"a":` + tc.entry + `}}`))
			if string(got) != `{"mcpServers":{"a":`+want+`}}` {
				t.Errorf("got %s, want entry %s", got, want)
			}
		})
	}
	// Whether a config is managed at all must survive, malformed or not.
	for _, raw := range []string{``, `null`, `{}`, `{"mcpServers":null}`, `{"mcpServers":{}}`, `{"mcpServers":[]}`, `[`} {
		if got := normalizeClaudeMcpTransports(json.RawMessage(raw)); string(got) != raw {
			t.Errorf("normalize(%q) = %q", raw, got)
		}
	}
}

func TestMergeRuntimeAndAgentMcpConfigCodexNormalizesHeaders(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("CODEX_HOME", "")
	configDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := `[mcp_servers.docs]
url = "https://runtime.example/mcp"
http_headers = { Authorization = "Bearer local-secret" }

[mcp_servers.fetch]
command = "uvx"
args = ["mcp-server-fetch"]
`
	if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	merged, err := mergeRuntimeAndAgentMcpConfig("codex", "", json.RawMessage(`{"mcpServers":{"agent":{"command":"node","args":["agent.js"]}}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		McpServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(merged, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.McpServers) != 3 {
		t.Fatalf("merged servers = %#v", document.McpServers)
	}
	if got := document.McpServers["docs"]["type"]; got != "http" {
		t.Fatalf("docs type = %#v", got)
	}
	headers := document.McpServers["docs"]["headers"].(map[string]any)
	if got := headers["Authorization"]; got != "Bearer local-secret" {
		t.Fatalf("docs Authorization = %#v", got)
	}
}

func TestMergeRuntimeAndAgentMcpConfigNullKeepsNativeInheritance(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	for _, raw := range []json.RawMessage{nil, json.RawMessage("null"), json.RawMessage(" null ")} {
		merged, err := mergeRuntimeAndAgentMcpConfig("claude", "", raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if string(merged) != string(raw) {
			t.Fatalf("merged %q = %q", string(raw), string(merged))
		}
	}
}

func TestCodeArtsMcpConfigLoadsJSONCAndAgentWins(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("USERPROFILE", home)
	configDir := filepath.Join(home, ".codeartsdoer")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := `{
  // CodeArts uses the OpenCode-compatible top-level key.
  "mcp": {
    "runtime-only": {"command": "runtime-cmd"},
    "shared": {"url": "https://runtime.example/mcp"},
  },
}`
	if err := os.WriteFile(filepath.Join(configDir, "codearts_cli.jsonc"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	merged, err := mergeRuntimeAndAgentMcpConfig("codearts", "", json.RawMessage(`{"mcp":{"shared":{"command":"agent-shared"},"agent-only":{"command":"agent-cmd"}}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		McpServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(merged, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.McpServers) != 3 {
		t.Fatalf("merged servers = %#v", document.McpServers)
	}
	if got := document.McpServers["shared"]["command"]; got != "agent-shared" {
		t.Fatalf("shared command = %#v, want agent-shared", got)
	}

	servers, supported, err := listRuntimeLocalMcpServers("codearts", "")
	if err != nil {
		t.Fatal(err)
	}
	if !supported || len(servers) != 2 {
		t.Fatalf("supported=%v servers=%#v", supported, servers)
	}
}

func TestCodeArtsMcpConfigPrefersJSONOverJSONC(t *testing.T) {
	home := t.TempDir()
	configDir := filepath.Join(home, ".codeartsdoer")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonPath := filepath.Join(configDir, "codearts_cli.json")
	jsoncPath := filepath.Join(configDir, "codearts_cli.jsonc")
	if err := os.WriteFile(jsoncPath, []byte(`{"mcp":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := codeArtsUserConfigPath(home); got != jsoncPath {
		t.Fatalf("JSONC-only path = %q, want %q", got, jsoncPath)
	}
	if err := os.WriteFile(jsonPath, []byte(`{"mcp":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := codeArtsUserConfigPath(home); got != jsonPath {
		t.Fatalf("JSON path = %q, want %q", got, jsonPath)
	}
}

// CodeBuddy resolves its own config: `$CODEBUDDY_CONFIG_DIR` (default
// `~/.codebuddy`), user-scope MCP from the first existing of
// `<configDir>/.mcp.json` -> `<configDir>/mcp.json` -> `~/.codebuddy.json`,
// parsed as JSONC. `~/.claude.json` is never consulted (MUL-5846).
func TestCodebuddyUserMcpConfigPathPrecedence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEBUDDY_CONFIG_DIR", "")
	configDir := filepath.Join(home, ".codebuddy")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path string) {
		if err := os.WriteFile(path, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Nothing on disk: the caller must still get a stable path so the read
	// fails with ErrNotExist rather than the provider looking unsupported.
	if got, want := codebuddyUserMcpConfigPath(home), filepath.Join(configDir, ".mcp.json"); got != want {
		t.Fatalf("no files: got %q, want %q", got, want)
	}

	legacy := filepath.Join(home, ".codebuddy.json")
	write(legacy)
	if got := codebuddyUserMcpConfigPath(home); got != legacy {
		t.Fatalf("legacy only: got %q, want %q", got, legacy)
	}

	plain := filepath.Join(configDir, "mcp.json")
	write(plain)
	if got := codebuddyUserMcpConfigPath(home); got != plain {
		t.Fatalf("mcp.json must win over ~/.codebuddy.json: got %q", got)
	}

	dotted := filepath.Join(configDir, ".mcp.json")
	write(dotted)
	if got := codebuddyUserMcpConfigPath(home); got != dotted {
		t.Fatalf(".mcp.json must win over mcp.json: got %q", got)
	}
}

func TestCodebuddyUserMcpConfigPathHonorsConfigDirEnv(t *testing.T) {
	home := t.TempDir()
	configDir := t.TempDir()
	t.Setenv("CODEBUDDY_CONFIG_DIR", configDir)
	want := filepath.Join(configDir, ".mcp.json")
	if err := os.WriteFile(want, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := codebuddyUserMcpConfigPath(home); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestListRuntimeLocalMcpServersCodebuddyReadsItsOwnConfig(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("CODEBUDDY_CONFIG_DIR", "")
	configDir := filepath.Join(home, ".codebuddy")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"claude-only":{"command":"claude-cmd"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// JSONC: a comment and a trailing comma must not lose the server.
	jsonc := "{\n  // user scope\n  \"mcpServers\": {\n    \"buddy\": { \"command\": \"buddy-cmd\", },\n  },\n}\n"
	if err := os.WriteFile(filepath.Join(configDir, ".mcp.json"), []byte(jsonc), 0o600); err != nil {
		t.Fatal(err)
	}
	// A Claude plugin server must not be attributed to CodeBuddy either:
	// CodeBuddy plugins live under <configDir>/plugins, not ~/.claude/plugins.
	installPath := writeTestClaudePlugin(t, home, "paper-desktop@paper", "paper-desktop", true)
	if err := os.WriteFile(filepath.Join(installPath, "mcp.json"), []byte(`{"mcpServers":{"paper":{"type":"http","url":"http://127.0.0.1:29979/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	servers, supported, err := listRuntimeLocalMcpServers("codebuddy", "")
	if err != nil {
		t.Fatal(err)
	}
	if !supported || len(servers) != 1 || servers[0].Name != "buddy" {
		t.Fatalf("supported=%v servers=%#v", supported, servers)
	}
}

// CodeBuddy loads its own user/project/local scopes on every launch, so the
// daemon must NOT pre-merge them: doing so would duplicate the CLI's own work
// while losing scope precedence and the project-scope approval gate.
func TestMergeRuntimeAndAgentMcpConfigCodebuddyIsPassthrough(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("CODEBUDDY_CONFIG_DIR", "")
	configDir := filepath.Join(home, ".codebuddy")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, ".mcp.json"), []byte(`{"mcpServers":{"local-only":{"command":"local-cmd"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	agentConfig := json.RawMessage(`{"mcpServers":{"agent-only":{"command":"agent-cmd"}}}`)
	merged, err := mergeRuntimeAndAgentMcpConfig("codebuddy", "", agentConfig, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(merged) != string(agentConfig) {
		t.Fatalf("codebuddy merge must be a passthrough, got %s", merged)
	}
}

func TestStripJSONC(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want map[string]any
	}{
		{"line comment", "{\n// hi\n\"a\":1\n}", map[string]any{"a": float64(1)}},
		{"block comment", "{/* hi */\"a\":1}", map[string]any{"a": float64(1)}},
		{"trailing comma object", `{"a":1,}`, map[string]any{"a": float64(1)}},
		{"trailing comma nested", `{"a":{"b":1,},}`, map[string]any{"a": map[string]any{"b": float64(1)}}},
		{
			"comment-like text inside a string is preserved",
			`{"a":"http://x//y, /* not a comment */"}`,
			map[string]any{"a": "http://x//y, /* not a comment */"},
		},
		{"escaped quote in string", `{"a":"say \"//\" ok"}`, map[string]any{"a": `say "//" ok`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stripped, err := stripJSONC([]byte(tc.in))
			if err != nil {
				t.Fatalf("stripJSONC %q: %v", tc.in, err)
			}
			var got map[string]any
			if err := json.Unmarshal(stripped, &got); err != nil {
				t.Fatalf("unmarshal %q -> %q: %v", tc.in, stripped, err)
			}
			if fmt.Sprintf("%v", got) != fmt.Sprintf("%v", tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

// A trailing comma that is NOT trailing must survive: blanking it would merge
// two array elements into one.
func TestStripJSONCKeepsSeparatorCommas(t *testing.T) {
	stripped, err := stripJSONC([]byte(`["a","b",]`))
	if err != nil {
		t.Fatal(err)
	}
	var got []any
	if err := json.Unmarshal(stripped, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("got %#v, want [a b]", got)
	}
}

// Repairing only a genuine trailing comma keeps malformed input malformed —
// a config the CLI would reject must not be silently accepted here.
func TestStripJSONCLeavesMalformedInputInvalid(t *testing.T) {
	for _, in := range []string{`[1,,,]`, `{"a":1,,}`, `[1,,2]`} {
		stripped, err := stripJSONC([]byte(in))
		if err != nil {
			continue
		}
		var got any
		if err := json.Unmarshal(stripped, &got); err == nil {
			t.Fatalf("%q must stay invalid, got %#v", in, got)
		}
	}
}

// Comments and the dropped comma are blanked, never deleted, so a parse-error
// offset still points at the byte the user wrote.
func TestStripJSONCPreservesByteLength(t *testing.T) {
	for _, in := range []string{
		"{\n  // c\n  \"a\": 1,\n}\n",
		`{/* block */"a":1,}`,
		`{"a":"// not a comment"}`,
		`{/**/"a":1}`,
		"{}",
	} {
		stripped, err := stripJSONC([]byte(in))
		if err != nil {
			t.Fatalf("stripJSONC %q: %v", in, err)
		}
		if got, want := len(stripped), len(in); got != want {
			t.Fatalf("%q: length %d, want %d (%q)", in, got, want, stripped)
		}
	}
}

// A file CodeBuddy itself rejects must not produce an inventory listing. The
// CLI answers "No MCP servers configured" for both of these; blanking an
// unterminated comment to EOF would instead have turned the first into valid
// JSON, and letting the opener's `*` double as the closer's would have made
// `/*/` a complete comment.
func TestStripJSONCRejectsUnterminatedBlockComment(t *testing.T) {
	cases := map[string]string{
		"unterminated":              `{"mcpServers":{}} /* oops`,
		"opener not closer":         `/*/ {"mcpServers":{}}`,
		"unterminated after opener": `/*`,
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if stripped, err := stripJSONC([]byte(in)); err == nil {
				t.Fatalf("%q must fail to parse, got %q", in, stripped)
			}
		})
	}
}

// The same input must reach the caller as a parse error, so the inventory
// surfaces the problem rather than silently reporting zero servers.
func TestListRuntimeLocalMcpServersCodebuddyRejectsUnterminatedComment(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("CODEBUDDY_CONFIG_DIR", "")
	configDir := filepath.Join(home, ".codebuddy")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	broken := `{"mcpServers":{"buddy":{"command":"buddy-cmd"}}} /* oops`
	if err := os.WriteFile(filepath.Join(configDir, ".mcp.json"), []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := listRuntimeLocalMcpServers("codebuddy", ""); err == nil {
		t.Fatal("expected a parse error for a config CodeBuddy itself rejects")
	}
}

func TestListRuntimeLocalMcpServersKimi(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("KIMI_CODE_HOME", "")
	kimiHome := filepath.Join(home, ".kimi-code")
	if err := os.MkdirAll(kimiHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kimiHome, "mcp.json"), []byte(`{"mcpServers":{"paper":{"url":"https://paper.example/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	servers, supported, err := listRuntimeLocalMcpServers("kimi", "")
	if err != nil {
		t.Fatal(err)
	}
	if !supported || len(servers) != 1 || servers[0].Name != "paper" {
		t.Fatalf("supported=%v servers=%#v", supported, servers)
	}
}

// Preserve both layouts when the OpenCode CLI version is unavailable. A
// nested config must still list the individual servers, including servers
// whose names are also valid legacy entry fields.
func TestOpencodeNativeMcpServers(t *testing.T) {
	cases := []struct {
		name    string
		cfgJSON string
		wantOK  bool
		want    []string
	}{
		{
			name:    "v2 timeout defaults are not a server",
			cfgJSON: `{"mcp":{"timeout":{"catalog":5000}}}`,
			wantOK:  true,
		},
		{
			name:    "v1 server named timeout is still a server",
			cfgJSON: `{"mcp":{"timeout":{"type":"local","command":["fixture"]}}}`,
			wantOK:  true,
			want:    []string{"timeout"},
		},
		{
			name:    "v2 nested under mcp.servers",
			cfgJSON: `{"mcp":{"servers":{"github":{"type":"remote","url":"https://g.example/mcp"},"grafana":{"type":"local","command":["grafana-mcp"]}}}}`,
			wantOK:  true,
			want:    []string{"github", "grafana"},
		},
		{
			name:    "v1 flat under mcp",
			cfgJSON: `{"mcp":{"github":{"type":"remote","url":"https://g.example/mcp"},"grafana":{"type":"local","command":["grafana-mcp"]}}}`,
			wantOK:  true,
			want:    []string{"github", "grafana"},
		},
		{
			name:    "v1 local server named servers",
			cfgJSON: `{"mcp":{"servers":{"type":"local","command":["local-mcp"]},"github":{"type":"remote","url":"https://g.example/mcp"}}}`,
			wantOK:  true,
			want:    []string{"servers", "github"},
		},
		{
			name:    "v1 remote server named servers",
			cfgJSON: `{"mcp":{"servers":{"type":"remote","url":"https://g.example/mcp"}}}`,
			wantOK:  true,
			want:    []string{"servers"},
		},
		{
			name:    "v1 enabled override named servers",
			cfgJSON: `{"mcp":{"servers":{"enabled":false}}}`,
			wantOK:  true,
			want:    []string{"servers"},
		},
		{
			name:    "v2 server names matching entry fields",
			cfgJSON: `{"mcp":{"servers":{"type":{"type":"local","command":["a"]},"url":{"type":"local","command":["b"]},"command":{"type":"local","command":["c"]},"enabled":{"type":"local","command":["d"]},"disabled":{"type":"local","command":["e"]}}}}`,
			wantOK:  true,
			want:    []string{"type", "url", "command", "enabled", "disabled"},
		},
		{
			name:    "no mcp key",
			cfgJSON: `{"$schema":"https://opencode.ai/config.json"}`,
			wantOK:  false,
			want:    nil,
		},
		{
			name:    "mcp is not a map",
			cfgJSON: `{"mcp":"oops"}`,
			wantOK:  false,
			want:    nil,
		},
		{
			name:    "v2 empty servers",
			cfgJSON: `{"mcp":{"servers":{}}}`,
			wantOK:  true,
			want:    nil,
		},
		{
			name:    "v1 empty mcp",
			cfgJSON: `{"mcp":{}}`,
			wantOK:  true,
			want:    nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cfg map[string]any
			if err := json.Unmarshal([]byte(tc.cfgJSON), &cfg); err != nil {
				t.Fatalf("unmarshal fixture: %v", err)
			}
			got := opencodeMcpServers(cfg, "mcp", false)
			ok := got != nil
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (got=%#v)", ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %d servers %#v, want %d %v", len(got), got, len(tc.want), tc.want)
			}
			for _, name := range tc.want {
				if _, exists := got[name]; !exists {
					t.Fatalf("server %q missing: %#v", name, got)
				}
			}
		})
	}
}

// Both OpenCode layouts must yield actual server names.
func TestReadRuntimeMcpServersOpencode(t *testing.T) {
	cases := []struct {
		name   string
		config string
		want   []string
	}{
		{
			name: "v2 nested config parses real server names",
			config: `{"$schema":"https://opencode.ai/config.json","mcp":{"servers":{` +
				`"github":{"type":"remote","url":"https://g.example/mcp","headers":{"Authorization":"{env:GITHUB_MCP_TOKEN}"}},` +
				`"grafana":{"type":"local","command":["grafana-mcp","start"]}}}}`,
			want: []string{"github", "grafana"},
		},
		{
			name:   "v1 flat config still parses",
			config: `{"mcp":{"github":{"type":"remote","url":"https://g.example/mcp"},"grafana":{"type":"local","command":["grafana-mcp","start"]}}}`,
			want:   []string{"github", "grafana"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			configDir := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", configDir)
			opencodeDir := filepath.Join(configDir, "opencode")
			if err := os.MkdirAll(opencodeDir, 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(opencodeDir, "opencode.json")
			if err := os.WriteFile(path, []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}

			servers, err := readRuntimeMcpServers("opencode", "", path, "mcp", "json")
			if err != nil {
				t.Fatal(err)
			}
			if _, misparsed := servers["servers"]; misparsed {
				t.Fatalf("config was mis-parsed as a literal %q server: %#v", "servers", servers)
			}
			if len(servers) != len(tc.want) {
				t.Fatalf("got %d servers, want %d: %#v", len(servers), len(tc.want), servers)
			}
			for _, name := range tc.want {
				if _, ok := servers[name]; !ok {
					t.Fatalf("server %q missing: %#v", name, servers)
				}
			}
		})
	}
}

func TestListRuntimeLocalMcpServersOpencodeDisabledServers(t *testing.T) {
	writeOpencodeRuntimeConfig(t, `{"servers":{
		"local-off":{"type":"local","command":["disabled-local"],"disabled":true},
		"remote-off":{"type":"remote","url":"https://disabled.example.invalid/mcp","disabled":true},
		"local-on":{"type":"local","command":["enabled-local"]},
		"remote-on":{"type":"remote","url":"https://enabled.example.invalid/mcp","disabled":false}
	}}`)

	inventory, supported, err := listRuntimeLocalMcpServers("opencode", "2.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if !supported || len(inventory) != 4 {
		t.Fatalf("supported=%v inventory=%#v", supported, inventory)
	}
	for _, server := range inventory {
		wantEnabled := server.Name == "local-on" || server.Name == "remote-on"
		if server.Enabled != wantEnabled {
			t.Errorf("inventory server %q enabled=%v, want %v", server.Name, server.Enabled, wantEnabled)
		}
	}
}

// OpenCode loads its own global config on every launch, so the task-local
// merge must hand the agent's config through untouched. The fixture is a
// valid OpenCode 2.x user config whose entries the OpenCode adapter's
// schema rejects (object timeout, snake_case oauth, disabled): copying them
// into the task config failed every task of an agent with a managed server
// (GH #12568).
func TestMergeRuntimeAndAgentMcpConfigOpencodeLeavesUserServersToOpenCode(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	dir := filepath.Join(configHome, "opencode")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "opencode.jsonc"), []byte(`{"mcp":{"servers":{
		// Valid OpenCode 2.x entries.
		"jobs":{"type":"remote","url":"https://jobs.example.invalid/mcp","timeout":{"catalog":30000,"execution":30000}},
		"chat":{"type":"remote","url":"https://chat.example.invalid/mcp","oauth":{"client_id":"fixture","client_secret":"fixture","redirect_uri":"http://localhost:3118/mcp/oauth/callback"}},
		"tool":{"type":"local","command":["fixture"],"disabled":false},
	}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, version := range []string{"opencode v2.5.1", "1.19.4", ""} {
		for _, agentConfig := range []string{
			`{"mcpServers":{"managed":{"url":"https://managed.example.invalid/mcp"}}}`,
			`{"mcp":{"private":{"type":"local","command":["private-server"]}}}`,
			`{"mcpServers":{}}`,
		} {
			merged, err := mergeRuntimeAndAgentMcpConfig("opencode", version, json.RawMessage(agentConfig), nil)
			if err != nil {
				t.Fatalf("version %q: %v", version, err)
			}
			if string(merged) != agentConfig {
				t.Fatalf("version %q: opencode merge must be a passthrough, got %s", version, merged)
			}
		}
	}

	inventory, supported, err := listRuntimeLocalMcpServers("opencode", "opencode v2.5.1")
	if err != nil || !supported || len(inventory) != 3 {
		t.Fatalf("user servers must stay in the inventory: supported=%v inventory=%+v err=%v", supported, inventory, err)
	}
}

// The same shape detection must hold on the public inventory path that feeds
// the agent capabilities endpoint.
func TestListRuntimeLocalMcpServersOpencode(t *testing.T) {
	cases := []struct {
		name   string
		config string
		want   []string
	}{
		{
			name: "v2 nested config lists real server names",
			config: `{"mcp":{"servers":{` +
				`"github":{"type":"remote","url":"https://g.example/mcp","disabled":false},` +
				`"grafana":{"type":"local","command":["grafana-mcp","start"]}}}}`,
			want: []string{"github", "grafana"},
		},
		{
			name:   "v1 flat config lists real server names",
			config: `{"mcp":{"github":{"type":"remote","url":"https://g.example/mcp"},"grafana":{"type":"local","command":["grafana-mcp","start"]}}}`,
			want:   []string{"github", "grafana"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			configDir := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", configDir)
			opencodeDir := filepath.Join(configDir, "opencode")
			if err := os.MkdirAll(opencodeDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(opencodeDir, "opencode.json"), []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}

			servers, supported, err := listRuntimeLocalMcpServers("opencode", "")
			if err != nil {
				t.Fatal(err)
			}
			if !supported {
				t.Fatal("opencode reported unsupported")
			}
			if len(servers) != len(tc.want) {
				t.Fatalf("got %d servers, want %d: %#v", len(servers), len(tc.want), servers)
			}
			byName := make(map[string]runtimeLocalMcpServerSummary, len(servers))
			for _, server := range servers {
				byName[server.Name] = server
			}
			for _, name := range tc.want {
				if _, ok := byName[name]; !ok {
					t.Fatalf("server %q missing: %#v", name, servers)
				}
			}
		})
	}
}

// kimi merges <KIMI_CODE_HOME>/mcp.json with the ephemeral `mcpServers` array
// the ACP backend sends in session/new, and a duplicate name spawns the server
// twice. So kimi is inventory-only: the task-local merge must leave the agent's
// config untouched.
func TestMergeRuntimeAndAgentMcpConfigKimiIsPassthrough(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("KIMI_CODE_HOME", "")
	kimiHome := filepath.Join(home, ".kimi-code")
	if err := os.MkdirAll(kimiHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kimiHome, "mcp.json"), []byte(`{"mcpServers":{"paper":{"url":"https://paper.example/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	agentConfig := json.RawMessage(`{"mcpServers":{"agent-only":{"command":"agent-cmd"}}}`)
	merged, err := mergeRuntimeAndAgentMcpConfig("kimi", "", agentConfig, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(merged) != string(agentConfig) {
		t.Fatalf("kimi merge must be a passthrough, got %s", merged)
	}
}

func TestOpenCodeGlobalMCPReadsJSONC(t *testing.T) {
	tests := []struct {
		name           string
		cliVersion     string
		base           string
		overlay        string
		wantURL        string
		wantKey        string
		wantOffEnabled bool
	}{
		{
			name:       "v1 keeps fields from the JSON base",
			cliVersion: "1.19.4",
			base:       `{"mcp":{"keep":{"type":"remote","url":"https://base.example/mcp","headers":{"Test-Key":"fixture"}},"off":{"type":"local","command":["fixture"]}}}`,
			overlay: `{"mcp":{
				// Override the URL and keep the other fields from the base.
				"keep":{"type":"remote","url":"https://overlay.example/mcp"},
				"off":{"enabled":false},
				"added":{"type":"local","command":["fixture"]},
			}}`,
			wantURL: "https://overlay.example/mcp", wantKey: "fixture",
		},
		{
			name:       "v2 replaces named servers",
			cliVersion: "opencode v2.2.0",
			base:       `{"mcp":{"servers":{"keep":{"type":"remote","url":"https://base.example/mcp","headers":{"Test-Key":"fixture"}},"off":{"type":"local","command":["fixture"]}}}}`,
			overlay: `{"mcp":{"timeout":{"catalog":5000},
				"added":{"type":"local","command":["fixture"]},
				"keep":{"type":"remote","url":"https://legacy.example/mcp"},"servers":{
				// Replace this server without inheriting the old headers.
				"keep":{"type":"remote","url":"https://overlay.example/mcp"},
				"off":{"type":"local","command":["fixture"],"disabled":true},
			}}}`,
			wantURL: "https://overlay.example/mcp",
		},
		{
			name:       "v2 replaces legacy entries and ignores enabled-only overrides",
			cliVersion: "opencode v2.2.0",
			base:       `{"mcp":{"keep":{"type":"remote","url":"https://base.example/mcp","headers":{"Test-Key":"fixture"}},"off":{"type":"local","command":["fixture"]}}}`,
			overlay: `{"mcp":{
				"keep":{"type":"remote","url":"https://overlay.example/mcp"},
				"off":{"enabled":false},
				"ignored":{"enabled":true},
				"added":{"type":"local","command":["fixture"]},
			}}`,
			wantURL: "https://overlay.example/mcp", wantOffEnabled: true,
		},
		{
			name:       "v2 JSONC alone skips legacy overrides and disables typed legacy servers",
			cliVersion: "2.2.0",
			overlay: `{"mcp":{
				"keep":{"type":"remote","url":"https://overlay.example/mcp"},
				"off":{"type":"local","command":["fixture"],"enabled":false},
				"ignored":{"enabled":false},
				"added":{"type":"local","command":["fixture"]},
			}}`,
			wantURL: "https://overlay.example/mcp",
		},
		{
			name: "unknown version JSONC alone uses legacy rules",
			overlay: `{"mcp":{
				// A standalone global JSONC file.
				"keep":{"type":"remote","url":"https://overlay.example/mcp"},
				"off":{"type":"local","command":["fixture"],"enabled":false},
				"added":{"type":"local","command":["fixture"]},
			}}`,
			wantURL: "https://overlay.example/mcp",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			configHome := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", configHome)
			dir := filepath.Join(configHome, "opencode")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for filename, body := range map[string]string{"opencode.json": tc.base, "opencode.jsonc": tc.overlay} {
				if body != "" {
					if err := os.WriteFile(filepath.Join(dir, filename), []byte(body), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			inventory, supported, err := listRuntimeLocalMcpServers("opencode", tc.cliVersion)
			if err != nil || !supported {
				t.Fatalf("list MCP inventory: supported=%v, err=%v", supported, err)
			}
			if len(inventory) != 3 || inventory[0].Name != "added" || inventory[1].Name != "keep" || inventory[2].Name != "off" || inventory[2].Enabled != tc.wantOffEnabled {
				t.Fatalf("inventory did not reflect the JSONC layer: %+v", inventory)
			}

			servers, err := readRuntimeMcpServers("opencode", tc.cliVersion, filepath.Join(dir, "opencode.json"), "mcp", "json")
			if err != nil {
				t.Fatal(err)
			}
			if servers["added"] == nil || servers["ignored"] != nil {
				t.Fatalf("unexpected servers: %+v", servers)
			}
			keep, ok := servers["keep"].(map[string]any)
			if !ok || keep["url"] != tc.wantURL {
				t.Fatalf("unexpected merged server: %+v", keep)
			}
			headers, _ := keep["headers"].(map[string]any)
			gotKey, _ := headers["Test-Key"].(string)
			if gotKey != tc.wantKey {
				t.Fatalf("header = %q, want %q", gotKey, tc.wantKey)
			}
		})
	}
}

// writeClaudeConfigDirFixture puts a personal server (and plugin) under the
// real home and an isolated server (and plugin) under an absolute
// CLAUDE_CONFIG_DIR, the setup issue #12507 uses to keep agents away from a
// person's own Claude configuration.
func writeClaudeConfigDirFixture(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	redirectTestHome(t, home)
	isolatedHome := t.TempDir()
	configDir := filepath.Join(isolatedHome, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)

	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"personal":{"command":"personal-cmd","env":{"TOKEN":"personal-secret"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	hostPlugin := writeTestClaudePlugin(t, home, "host@fixture", "host", true)
	if err := os.WriteFile(filepath.Join(hostPlugin, "mcp.json"), []byte(`{"mcpServers":{"host-plugin":{"command":"host-plugin-cmd"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	isolatedPlugin := writeTestClaudePlugin(t, isolatedHome, "isolated@fixture", "isolated", true)
	if err := os.WriteFile(filepath.Join(isolatedPlugin, "mcp.json"), []byte(`{"mcpServers":{"isolated-plugin":{"command":"isolated-plugin-cmd"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, ".claude.json"), []byte(`{"mcpServers":{"isolated":{"command":"isolated-cmd"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMergeRuntimeAndAgentMcpConfigClaudeHonorsConfigDir(t *testing.T) {
	writeClaudeConfigDirFixture(t)

	merged, err := mergeRuntimeAndAgentMcpConfig("claude", "", json.RawMessage(`{"mcpServers":{"agent":{"command":"agent-cmd"}}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		McpServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(merged, &document); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"personal", "host-plugin"} {
		if _, ok := document.McpServers[name]; ok {
			t.Errorf("server %q from the real home leaked into the task config: %#v", name, document.McpServers)
		}
	}
	for _, name := range []string{"agent", "isolated", "isolated-plugin"} {
		if _, ok := document.McpServers[name]; !ok {
			t.Errorf("missing server %q: %#v", name, document.McpServers)
		}
	}
}

func TestListRuntimeLocalMcpServersClaudeHonorsConfigDir(t *testing.T) {
	writeClaudeConfigDirFixture(t)

	servers, supported, err := listRuntimeLocalMcpServers("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	if !supported {
		t.Fatal("claude inventory should be supported")
	}
	got := make([]string, 0, len(servers))
	for _, server := range servers {
		got = append(got, server.Name)
	}
	if len(got) != 2 || got[0] != "isolated" || got[1] != "isolated-plugin" {
		t.Fatalf("inventory = %v, want [isolated isolated-plugin]", got)
	}
}

func TestClaudeRuntimeMcpSkipsRelativeConfigDir(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	// Claude resolves a relative value against the task working directory and
	// never reads ~/.claude.json then; these reads have no working directory,
	// so they must read nothing rather than fall back to the home config.
	t.Setenv("CLAUDE_CONFIG_DIR", "relative-claude")
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"personal":{"command":"personal-cmd"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	merged, err := mergeRuntimeAndAgentMcpConfig("claude", "", json.RawMessage(`{"mcpServers":{"agent":{"command":"agent-cmd"}}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		McpServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(merged, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.McpServers) != 1 || document.McpServers["agent"] == nil {
		t.Fatalf("merged servers = %#v, want only the agent server", document.McpServers)
	}

	servers, supported, err := listRuntimeLocalMcpServers("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	if !supported || len(servers) != 0 {
		t.Fatalf("supported=%v servers=%#v", supported, servers)
	}
}

func TestClaudeRuntimeMcpMissingConfigDirFileDoesNotFallBackToHome(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "empty-claude"))
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"personal":{"command":"personal-cmd"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	merged, err := mergeRuntimeAndAgentMcpConfig("claude", "", json.RawMessage(`{"mcpServers":{}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		McpServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(merged, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.McpServers) != 0 {
		t.Fatalf("merged servers = %#v, want none", document.McpServers)
	}
}

func TestMergeRuntimeAndAgentMcpConfigClaudeHonorsAgentCustomEnv(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"personal":{"command":"personal-cmd"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	daemonDir := filepath.Join(t.TempDir(), "daemon-claude")
	agentDir := filepath.Join(t.TempDir(), "agent-claude")
	for dir, server := range map[string]string{daemonDir: "daemon", agentDir: "isolated"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		config := `{"mcpServers":{"` + server + `":{"command":"` + server + `-cmd"}}}`
		if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", daemonDir)

	serverNames := func(customEnv map[string]string) map[string]bool {
		t.Helper()
		merged, err := mergeRuntimeAndAgentMcpConfig("claude", "", json.RawMessage(`{"mcpServers":{}}`), customEnv)
		if err != nil {
			t.Fatal(err)
		}
		var document struct {
			McpServers map[string]any `json:"mcpServers"`
		}
		if err := json.Unmarshal(merged, &document); err != nil {
			t.Fatal(err)
		}
		names := map[string]bool{}
		for name := range document.McpServers {
			names[name] = true
		}
		return names
	}

	if got := serverNames(map[string]string{"CLAUDE_CONFIG_DIR": agentDir}); len(got) != 1 || !got["isolated"] {
		t.Fatalf("agent override: servers = %v, want [isolated]", got)
	}
	if got := serverNames(map[string]string{"CLAUDE_CONFIG_DIR": "relative-claude"}); len(got) != 0 {
		t.Fatalf("relative agent override: servers = %v, want none", got)
	}
	if got := serverNames(nil); len(got) != 1 || !got["daemon"] {
		t.Fatalf("daemon environment: servers = %v, want [daemon]", got)
	}
}

// writeTestJSON JSON-encodes value so fixture paths stay valid JSON on Windows.
func writeTestJSON(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeTestClaudePluginManifest(t *testing.T, installPath, name string, mcpServers any) {
	t.Helper()
	writeTestJSON(t, filepath.Join(installPath, ".claude-plugin", "plugin.json"), map[string]any{
		"name":       name,
		"mcpServers": mcpServers,
	})
}

func stdioServer(command string, args ...any) map[string]any {
	return map[string]any{"command": command, "args": args}
}

// Prevue 0.26.0 ships a Codex-style .mcp.json with a relative script and an
// inline plugin.json entry using ${CLAUDE_PLUGIN_ROOT} for the same name.
func TestLoadClaudePluginMcpServersPrevueManifestReplacesMcpJSON(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	installPath := writeTestClaudePlugin(t, home, "prevue@prevue", "prevue", true)
	writeTestJSON(t, filepath.Join(installPath, ".mcp.json"), map[string]any{
		"mcpServers": map[string]any{
			"prevue": map[string]any{
				"command":  "sh",
				"args":     []any{"./bin/prevue-mcp"},
				"cwd":      ".",
				"env_vars": []any{"PREVUE_HOME"},
			},
		},
	})
	writeTestClaudePluginManifest(t, installPath, "prevue", map[string]any{
		"prevue": map[string]any{
			"command": "sh",
			"args":    []any{"${CLAUDE_PLUGIN_ROOT}/bin/prevue-mcp"},
			"env":     map[string]any{"PLUGIN_DIR": "${CLAUDE_PLUGIN_ROOT}"},
		},
	})

	entry, ok := loadClaudePluginMcpServerConfigs(filepath.Join(home, ".claude"))["prevue"].(map[string]any)
	if !ok {
		t.Fatal("prevue server missing")
	}
	if got, want := entry["args"].([]any)[0], installPath+"/bin/prevue-mcp"; got != want {
		t.Fatalf("args[0] = %#v, want %q", got, want)
	}
	if got := entry["env"].(map[string]any)["PLUGIN_DIR"]; got != installPath {
		t.Fatalf("env PLUGIN_DIR = %#v, want %q", got, installPath)
	}
	for _, key := range []string{"cwd", "env_vars"} {
		if _, carried := entry[key]; carried {
			t.Fatalf("%s carried over from .mcp.json: %#v", key, entry)
		}
	}
}

// Many published plugins (GitHub, Linear, Playwright) ship a .mcp.json that
// maps server names directly, without the mcpServers wrapper.
func TestLoadClaudePluginMcpServersReadsUnwrappedMcpJSON(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	installPath := writeTestClaudePlugin(t, home, "github@fixture", "github", true)
	writeTestJSON(t, filepath.Join(installPath, ".mcp.json"), map[string]any{
		"github": map[string]any{"type": "http", "url": "https://api.githubcopilot.com/mcp/"},
	})
	writeTestJSON(t, filepath.Join(installPath, "extra.json"), map[string]any{
		"$schema": "https://example.com/schema.json",
		"extra":   stdioServer("${CLAUDE_PLUGIN_ROOT}/bin/extra"),
	})
	writeTestClaudePluginManifest(t, installPath, "github", "./extra.json")

	configDir := filepath.Join(home, ".claude")
	servers := loadClaudePluginMcpServerConfigs(configDir)
	if len(servers) != 2 {
		t.Fatalf("servers = %#v, want github and extra", servers)
	}
	if got := servers["github"].(map[string]any)["url"]; got != "https://api.githubcopilot.com/mcp/" {
		t.Fatalf("github url = %#v", got)
	}
	if got, want := servers["extra"].(map[string]any)["command"], installPath+"/bin/extra"; got != want {
		t.Fatalf("extra command = %#v, want %q", got, want)
	}
	if got := listClaudePluginMcpServers(configDir); len(got) != 2 {
		t.Fatalf("inventory = %#v, want github and extra", got)
	}
}

func TestLoadClaudePluginMcpServersLeavesRelativePathsUnchanged(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	installPath := writeTestClaudePlugin(t, home, "tool@fixture", "tool", true)
	writeTestJSON(t, filepath.Join(installPath, "mcp.json"), map[string]any{
		"mcpServers": map[string]any{
			"tool": map[string]any{
				"command": "./bin/tool",
				"args":    []any{"--config", "./project.json", "../shared.json"},
				"cwd":     ".",
			},
		},
	})

	entry := loadClaudePluginMcpServerConfigs(filepath.Join(home, ".claude"))["tool"].(map[string]any)
	if entry["command"] != "./bin/tool" || entry["cwd"] != "." {
		t.Fatalf("entry = %#v", entry)
	}
	args := entry["args"].([]any)
	if len(args) != 3 || args[0] != "--config" || args[1] != "./project.json" || args[2] != "../shared.json" {
		t.Fatalf("args = %#v", args)
	}
}

func TestLoadClaudePluginMcpServersLaterSourceReplacesName(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	installPath := writeTestClaudePlugin(t, home, "tool@fixture", "tool", true)
	writeTestJSON(t, filepath.Join(installPath, ".mcp.json"), map[string]any{
		"mcpServers": map[string]any{
			"tool":    map[string]any{"command": "default-tool", "cwd": "/somewhere"},
			"default": stdioServer("default-only"),
		},
	})
	writeTestJSON(t, filepath.Join(installPath, "mcp.json"), map[string]any{
		"mcpServers": map[string]any{"tool": stdioServer("manifest-tool")},
	})

	servers := loadClaudePluginMcpServerConfigs(filepath.Join(home, ".claude"))
	entry := servers["tool"].(map[string]any)
	if entry["command"] != "manifest-tool" {
		t.Fatalf("tool command = %#v, want manifest-tool", entry["command"])
	}
	if _, carried := entry["cwd"]; carried {
		t.Fatalf("cwd carried over from .mcp.json: %#v", entry)
	}
	if servers["default"] == nil {
		t.Fatalf("servers only in .mcp.json are kept: %#v", servers)
	}
}

func TestLoadClaudePluginMcpServersMixedArrayInOrder(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	installPath := writeTestClaudePlugin(t, home, "tool@fixture", "tool", true)
	writeTestJSON(t, filepath.Join(installPath, "a.json"), map[string]any{
		"mcpServers": map[string]any{"first": stdioServer("a-first"), "shared": stdioServer("a-shared")},
	})
	writeTestJSON(t, filepath.Join(installPath, "c.json"), map[string]any{
		"mcpServers": map[string]any{"shared": stdioServer("c-shared")},
	})
	writeTestClaudePluginManifest(t, installPath, "tool", []any{
		"./a.json",
		map[string]any{"inline": stdioServer("${CLAUDE_PLUGIN_ROOT}/bin/inline"), "shared": stdioServer("b-shared")},
		"./c.json",
	})

	servers := loadClaudePluginMcpServerConfigs(filepath.Join(home, ".claude"))
	if len(servers) != 3 {
		t.Fatalf("servers = %#v", servers)
	}
	if got := servers["first"].(map[string]any)["command"]; got != "a-first" {
		t.Fatalf("first command = %#v", got)
	}
	if got, want := servers["inline"].(map[string]any)["command"], installPath+"/bin/inline"; got != want {
		t.Fatalf("inline command = %#v, want %q", got, want)
	}
	if got := servers["shared"].(map[string]any)["command"]; got != "c-shared" {
		t.Fatalf("shared command = %#v, want c-shared (last source wins)", got)
	}
}

func TestMergeRuntimeAndAgentMcpConfigClaudeUserServerBeatsPlugin(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	writeTestJSON(t, filepath.Join(home, ".claude.json"), map[string]any{
		"mcpServers": map[string]any{"prevue": stdioServer("user-prevue")},
	})
	installPath := writeTestClaudePlugin(t, home, "prevue@prevue", "prevue", true)
	writeTestClaudePluginManifest(t, installPath, "prevue", map[string]any{
		"prevue": stdioServer("sh", "${CLAUDE_PLUGIN_ROOT}/bin/prevue-mcp"),
	})

	merged, err := mergeRuntimeAndAgentMcpConfig("claude", "", json.RawMessage(`{"mcpServers":{"agent-only":{"command":"agent"}}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		McpServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(merged, &document); err != nil {
		t.Fatal(err)
	}
	if got := document.McpServers["prevue"]["command"]; got != "user-prevue" {
		t.Fatalf("prevue command = %#v, want user-prevue", got)
	}
}
