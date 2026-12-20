package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
)

func TestBuildMCPBridgeConfig(t *testing.T) {
	cfgSlug := buildMCPBridgeConfig("https://api.multica.ai/", "mul_abc", "acme", "1.2.3", nil)
	if cfgSlug.EndpointURL != "https://api.multica.ai/w/acme/mcp" {
		t.Fatalf("slug EndpointURL = %q, want /w/acme/mcp", cfgSlug.EndpointURL)
	}
	if cfgSlug.WorkspaceHeader != "" {
		t.Fatalf("slug WorkspaceHeader = %q, want empty", cfgSlug.WorkspaceHeader)
	}

	wsUUID := "a05b0e10-ee7a-4603-a72d-a548b2390cb2"
	cfgUUID := buildMCPBridgeConfig("https://api.multica.ai", "mul_abc", wsUUID, "1.2.3", nil)
	if cfgUUID.EndpointURL != "https://api.multica.ai/mcp" {
		t.Fatalf("uuid EndpointURL = %q, want /mcp", cfgUUID.EndpointURL)
	}
	if cfgUUID.WorkspaceHeader != wsUUID {
		t.Fatalf("uuid WorkspaceHeader = %q, want %q", cfgUUID.WorkspaceHeader, wsUUID)
	}
}

func TestServeMCPStdio_ForwardsRequestsAndNotifications(t *testing.T) {
	var seenAuth, seenWS, seenPath string
	var callCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		seenAuth = r.Header.Get("Authorization")
		seenWS = r.Header.Get("X-Workspace-ID")
		seenPath = r.URL.Path

		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\n  \"jsonrpc\": \"2.0\",\n  \"id\": 1,\n  \"result\": {\"ok\": true}\n}"))
	}))
	defer srv.Close()

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		"",
	}, "\n")

	var out, errOut bytes.Buffer
	wsUUID := "a05b0e10-ee7a-4603-a72d-a548b2390cb2"
	cfg := buildMCPBridgeConfig(srv.URL, "mul_secret_token", wsUUID, "0.9.0", srv.Client())
	if err := serveMCPStdio(context.Background(), strings.NewReader(input), &out, &errOut, cfg); err != nil {
		t.Fatalf("serveMCPStdio: %v", err)
	}

	if callCount != 2 {
		t.Fatalf("callCount = %d, want 2", callCount)
	}
	if seenAuth != "Bearer mul_secret_token" {
		t.Fatalf("Authorization = %q, want Bearer mul_secret_token", seenAuth)
	}
	if seenWS != wsUUID || seenPath != "/mcp" {
		t.Fatalf("workspace header=%q path=%q", seenWS, seenPath)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("stdout lines = %d, want 1 (notification must not print); got: %q", len(lines), out.String())
	}
	if lines[0] != `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}` {
		t.Fatalf("compacted response = %q", lines[0])
	}
}

func TestServeMCPStdio_SynthesizesJSONRPCErrorOnHTTPFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid token"}`))
	}))
	defer srv.Close()

	var out, errOut bytes.Buffer
	cfg := buildMCPBridgeConfig(srv.URL, "mul_bad_token", "acme", "0.9.0", srv.Client())
	if err := serveMCPStdio(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":"req-7","method":"tools/list"}`+"\n"), &out, &errOut, cfg); err != nil {
		t.Fatalf("serveMCPStdio: %v", err)
	}

	var resp struct {
		ID    string `json:"id"`
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal synthesized error: %v (raw: %s)", err, out.String())
	}
	if resp.ID != "req-7" || resp.Error.Code != -32000 || resp.Error.Message != "Multica MCP error (HTTP 401): invalid token" {
		t.Fatalf("unexpected error response: %+v", resp)
	}
	if strings.Contains(out.String(), "mul_bad_token") || strings.Contains(errOut.String(), "mul_bad_token") {
		t.Fatal("raw token leaked into stdout/stderr")
	}
}

func TestServeMCPStdio_ResponseFraming(t *testing.T) {
	const (
		ok         = `{"jsonrpc":"2.0","id":"req-1","result":{}}`
		invalid    = `{"jsonrpc":"2.0","id":"req-1","error":{"code":-32000,"message":"invalid MCP response"}}`
		tooLarge   = `{"jsonrpc":"2.0","id":"req-1","error":{"code":-32000,"message":"MCP response exceeds maximum message size"}}`
		badGateway = `{"jsonrpc":"2.0","id":"req-1","error":{"code":-32000,"message":"Multica MCP error (HTTP 502)"}}`
	)
	atLimit := ok + strings.Repeat(" ", mcpBridgeMaxLineBytes-len(ok))
	const apiError = `{"error":"private"}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"empty", http.StatusOK, "", invalid},
		{"whitespace", http.StatusOK, " \t\r\n", invalid},
		{"proxy HTML", http.StatusOK, "<html>\nprivate\n</html>", invalid},
		{"truncated", http.StatusOK, `{"result":"private"`, invalid},
		{"multiple values", http.StatusOK, ok + "\n" + apiError, invalid},
		{"invalid UTF-8", http.StatusOK, "{\"result\":\"private\xff\"}", invalid},
		{"at limit", http.StatusOK, atLimit, ok},
		{"valid prefix at limit", http.StatusOK, atLimit + " ", tooLarge},
		{"oversized JSON", http.StatusOK, `{"result":"private` + strings.Repeat("x", mcpBridgeMaxLineBytes) + `"}`, tooLarge},
		{"oversized HTTP error", http.StatusBadGateway, apiError + strings.Repeat(" ", mcpBridgeMaxLineBytes), badGateway},
		{"accepted", http.StatusAccepted, "private", ""},
		{"no content", http.StatusNoContent, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			var out, errOut bytes.Buffer
			cfg := buildMCPBridgeConfig(srv.URL, "mul_tok", "", "", srv.Client())
			input := `{"jsonrpc":"2.0","id":"req-1","method":"ping"}` + "\n"
			if err := serveMCPStdio(t.Context(), strings.NewReader(input), &out, &errOut, cfg); err != nil {
				t.Fatal(err)
			}
			want := tc.want
			if want != "" {
				want += "\n"
			}
			if out.String() != want {
				t.Errorf("stdout = %.200q, want %q", out.String(), want)
			}
			if strings.Contains(errOut.String(), "private") {
				t.Error("response body leaked to stderr")
			}
		})
	}
}

func TestServeMCPStdio_RecoversAfterInvalidResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Method string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.Method == "ping" {
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":2,"result":{}}`)
			return
		}
		_, _ = io.WriteString(w, "<html>\nprivate\n</html>")
	}))
	defer srv.Close()

	const input = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"ping"}
`
	var out, errOut bytes.Buffer
	cfg := buildMCPBridgeConfig(srv.URL, "mul_tok", "", "", srv.Client())
	if err := serveMCPStdio(t.Context(), strings.NewReader(input), &out, &errOut, cfg); err != nil {
		t.Fatal(err)
	}
	const want = `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"invalid MCP response"}}
{"jsonrpc":"2.0","id":2,"result":{}}
`
	if out.String() != want || strings.Contains(errOut.String(), "private") {
		t.Fatalf("stdout = %q, stderr = %q", out.String(), errOut.String())
	}
}

func TestServeMCPStdio_ForwardsInitializeClientName(t *testing.T) {
	var seenClients []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenClients = append(seenClients, r.Header.Get("X-MCP-Client"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
	}))
	defer srv.Close()

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"codex-cli","version":"0.1.0"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_workspaces","arguments":{}}}`,
		"",
	}, "\n")

	var out, errOut bytes.Buffer
	cfg := buildMCPBridgeConfig(srv.URL, "mul_tok", "acme", "0.9.0", srv.Client())
	if err := serveMCPStdio(context.Background(), strings.NewReader(input), &out, &errOut, cfg); err != nil {
		t.Fatalf("serveMCPStdio: %v", err)
	}
	if len(seenClients) != 2 || seenClients[0] != "codex-cli" || seenClients[1] != "codex-cli" {
		t.Fatalf("seen X-MCP-Client headers = %v, want [codex-cli codex-cli]", seenClients)
	}
}

// MCP tool calls made through the local bridge are part of the run's tool-read
// attribution too: each call records its tool label, argument digest, response
// bytes and duration, and tools/list keeps reporting the fixed schema size.
func TestServeMCPStdio_RecordsToolReadTelemetry(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "tool_reads.jsonl")
	t.Setenv(cli.ToolReadLogEnv, logPath)

	const listBody = `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"get_issue","description":"Read an issue"}]}}`
	const callBody = `{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"issue body"}]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "tools/list" {
			_, _ = w.Write([]byte(listBody))
			return
		}
		_, _ = w.Write([]byte(callBody))
	}))
	defer srv.Close()

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_issue","arguments":{"issue":"MUL-1"}}}`,
		"",
	}, "\n")
	var out, errOut bytes.Buffer
	cfg := buildMCPBridgeConfig(srv.URL, "mul_tok", "acme", "0.9.0", srv.Client())
	if err := serveMCPStdio(context.Background(), strings.NewReader(input), &out, &errOut, cfg); err != nil {
		t.Fatalf("serveMCPStdio: %v", err)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read tool read log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("log lines = %d, want 2 (%s)", len(lines), raw)
	}
	var records []cli.ToolReadRecord
	for _, line := range lines {
		var rec cli.ToolReadRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode record %q: %v", line, err)
		}
		records = append(records, rec)
	}
	if records[0].Command != "mcp tools/list" || records[0].MCPToolCount != 1 || records[0].MCPSchemaBytes == 0 {
		t.Fatalf("tools/list record = %+v", records[0])
	}
	if records[1].Command != "mcp get_issue" || records[1].ResultBytes != int64(len(callBody)) {
		t.Fatalf("tools/call record = %+v", records[1])
	}
	if records[1].ArgsDigest == "" {
		t.Fatal("tools/call record missing args digest")
	}
}
