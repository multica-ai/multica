package agent

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func renderCodexMcpForTest(t *testing.T, raw string) string {
	t.Helper()
	tmp := filepath.Join(t.TempDir(), "config.toml")
	if err := ensureCodexMcpConfig(tmp, json.RawMessage(raw), slog.Default()); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	data, err := os.ReadFile(tmp)
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	return string(data)
}

func assertCodexMcpRender(t *testing.T, got string, want, unexpected []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Fatalf("expected %q in:\n%s", w, got)
		}
	}
	for _, u := range unexpected {
		if strings.Contains(got, u) {
			t.Fatalf("did not expect %q in:\n%s", u, got)
		}
	}
}

// Codex sends http_headers verbatim, so `${NAME}` written for Claude Code would
// reach the server as the literal placeholder. References must move to the keys
// Codex resolves from its environment; static and mixed values stay static.
func TestEnsureCodexMcpConfigResolvesEnvHeaderReferences(t *testing.T) {
	t.Parallel()

	got := renderCodexMcpForTest(t, `{"mcpServers":{"remote":{"type":"http","url":"https://mcp.example.test/mcp","headers":{
		"Authorization":"Bearer ${MCP_TOKEN}",
		"X-Multica-Agent-Id":"${MULTICA_AGENT_ID:-}",
		"X-Static":"plain",
		"X-Mixed":"id-${FOO}"}}}}`)

	assertCodexMcpRender(t, got,
		[]string{
			`[mcp_servers.remote]`,
			`bearer_token_env_var = "MCP_TOKEN"`,
			`env_http_headers = { X-Multica-Agent-Id = "MULTICA_AGENT_ID" }`,
			`http_headers = { X-Mixed = "id-${FOO}", X-Static = "plain" }`,
		},
		[]string{
			`Bearer ${MCP_TOKEN}`,
			`"${MULTICA_AGENT_ID:-}"`,
		})
}

func TestEnsureCodexMcpConfigDropsEmptyStaticHeaders(t *testing.T) {
	t.Parallel()

	got := renderCodexMcpForTest(t, `{"mcpServers":{"remote":{"url":"https://mcp.example.test/x","headers":{"Authorization":"Bearer ${TOKEN}"}}}}`)

	assertCodexMcpRender(t, got,
		[]string{`bearer_token_env_var = "TOKEN"`},
		[]string{"\nhttp_headers = ", "\nenv_http_headers = "})
}

// Keys the server config sets explicitly win over a translated header.
func TestEnsureCodexMcpConfigKeepsExplicitEnvKeys(t *testing.T) {
	t.Parallel()

	got := renderCodexMcpForTest(t, `{"mcpServers":{"remote":{"url":"https://mcp.example.test/x",
		"bearer_token_env_var":"EXPLICIT_TOKEN",
		"env_http_headers":{"X-Id":"EXPLICIT_ID"},
		"headers":{"Authorization":"Bearer ${OTHER}","X-Id":"${OTHER_ID}"}}}}`)

	assertCodexMcpRender(t, got,
		[]string{
			`bearer_token_env_var = "EXPLICIT_TOKEN"`,
			`env_http_headers = { X-Id = "EXPLICIT_ID" }`,
		},
		[]string{`"OTHER_ID"`, `bearer_token_env_var = "OTHER"`})
}
