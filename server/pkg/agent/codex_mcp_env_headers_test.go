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
		"X-Multica-Agent-Id":"${MULTICA_AGENT_ID}",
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
			`"${MULTICA_AGENT_ID}"`,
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

// Codex applies env_http_headers before the bearer token and matches header
// names case-insensitively, so a translated reference must yield to an explicit
// key whatever its case, and must not add a bearer token over it.
func TestEnsureCodexMcpConfigExplicitEnvHeadersWinIgnoringCase(t *testing.T) {
	t.Parallel()

	got := renderCodexMcpForTest(t, `{"mcpServers":{"remote":{"url":"https://mcp.example.test/x",
		"env_http_headers":{"authorization":"EXPLICIT_AUTH","Cookie":"EXPLICIT_COOKIE"},
		"headers":{"Authorization":"Bearer ${OTHER}","cookie":"${OTHER_COOKIE}"}}}}`)

	assertCodexMcpRender(t, got,
		[]string{`env_http_headers = { Cookie = "EXPLICIT_COOKIE", authorization = "EXPLICIT_AUTH" }`},
		[]string{`bearer_token_env_var`, `OTHER`, "\nhttp_headers = "})
}

// An explicit bearer token replaces every Authorization reference.
func TestEnsureCodexMcpConfigExplicitBearerDropsAuthorizationReference(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"Bearer ${OTHER}", "${OTHER}"} {
		got := renderCodexMcpForTest(t, `{"mcpServers":{"remote":{"url":"https://mcp.example.test/x",
			"bearer_token_env_var":"EXPLICIT_TOKEN","headers":{"authorization":"`+value+`"}}}}`)

		assertCodexMcpRender(t, got,
			[]string{`bearer_token_env_var = "EXPLICIT_TOKEN"`},
			[]string{`OTHER`, `http_headers`})
	}
}

// Codex cannot express a default, even an empty one: an unset variable drops
// the header, or for a bearer token stops the server from starting. Those
// references stay literal.
func TestEnsureCodexMcpConfigLeavesDefaultedReferencesLiteral(t *testing.T) {
	t.Parallel()

	for _, fallback := range []string{"fallback", ""} {
		got := renderCodexMcpForTest(t, `{"mcpServers":{"remote":{"url":"https://mcp.example.test/x",
			"headers":{"Authorization":"Bearer ${TOKEN:-`+fallback+`}","X-Region":"${REGION:-`+fallback+`}"}}}}`)

		assertCodexMcpRender(t, got,
			[]string{`http_headers = { Authorization = "Bearer ${TOKEN:-` + fallback + `}", X-Region = "${REGION:-` + fallback + `}" }`},
			[]string{`bearer_token_env_var`, `env_http_headers`})
	}
}

// Servers merged in from the user's own Codex config carry http_headers (with
// a headers copy, see normalizeRuntimeMcpEntry in the daemon). Codex sends
// those verbatim, so adding a managed server must not start expanding them.
func TestEnsureCodexMcpConfigKeepsNativeHTTPHeadersVerbatim(t *testing.T) {
	t.Parallel()

	got := renderCodexMcpForTest(t, `{"mcpServers":{
		"local":{"type":"http","url":"https://local.example.test/mcp",
			"headers":{"Authorization":"Bearer ${LOCAL_TOKEN}","X-Id":"${LOCAL_ID}"},
			"http_headers":{"Authorization":"Bearer ${LOCAL_TOKEN}","X-Id":"${LOCAL_ID}"}},
		"managed":{"type":"http","url":"https://mcp.example.test/mcp",
			"headers":{"Authorization":"Bearer ${MANAGED_TOKEN}"}}}}`)

	assertCodexMcpRender(t, got,
		[]string{
			`http_headers = { Authorization = "Bearer ${LOCAL_TOKEN}", X-Id = "${LOCAL_ID}" }`,
			`bearer_token_env_var = "MANAGED_TOKEN"`,
		},
		[]string{`"LOCAL_TOKEN"`, `"LOCAL_ID"`, `env_http_headers`})
}
