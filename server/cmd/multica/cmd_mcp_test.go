package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
	if resp.ID != "req-7" || resp.Error.Code != -32000 || !strings.Contains(resp.Error.Message, "HTTP 401") {
		t.Fatalf("unexpected error response: %+v", resp)
	}
	if strings.Contains(out.String(), "mul_bad_token") || strings.Contains(errOut.String(), "mul_bad_token") {
		t.Fatal("raw token leaked into stdout/stderr")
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

func TestServeMCPStdio_RejectsMalformedHTTP200ResponseAndContinues(t *testing.T) {
	var callCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		if callCount == 1 {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>\nMaintenance page\n</html>"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}`))
	}))
	defer srv.Close()

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		"",
	}, "\n")

	var out, errOut bytes.Buffer
	cfg := buildMCPBridgeConfig(srv.URL, "mul_tok", "acme", "0.9.0", srv.Client())
	if err := serveMCPStdio(context.Background(), strings.NewReader(input), &out, &errOut, cfg); err != nil {
		t.Fatalf("serveMCPStdio: %v", err)
	}

	if strings.Contains(out.String(), "<html>") || strings.Contains(out.String(), "Maintenance page") {
		t.Fatalf("raw HTML leaked to stdout: %q", out.String())
	}
	if strings.Contains(errOut.String(), "<html>") || strings.Contains(errOut.String(), "Maintenance page") {
		t.Fatalf("raw HTML leaked to stderr: %q", errOut.String())
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("stdout lines = %d, want 2; got: %q", len(lines), out.String())
	}

	var errResp struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &errResp); err != nil {
		t.Fatalf("first line is not valid JSON-RPC: %v (line: %q)", err, lines[0])
	}
	if errResp.JSONRPC != "2.0" || errResp.ID != 1 || errResp.Error.Code != -32000 {
		t.Fatalf("unexpected error response: %+v", errResp)
	}

	if lines[1] != `{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}` {
		t.Fatalf("second line = %q, want valid follow-up response", lines[1])
	}
}

func TestServeMCPStdio_RejectsNonObjectJSONResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`"maintenance"`))
	}))
	defer srv.Close()

	var out, errOut bytes.Buffer
	cfg := buildMCPBridgeConfig(srv.URL, "mul_tok", "acme", "0.9.0", srv.Client())
	if err := serveMCPStdio(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"ping"}`+"\n"), &out, &errOut, cfg); err != nil {
		t.Fatalf("serveMCPStdio: %v", err)
	}

	if strings.Contains(out.String(), "maintenance") || strings.Contains(errOut.String(), "maintenance") {
		t.Fatalf("raw response leaked to stdout/stderr: out=%q err=%q", out.String(), errOut.String())
	}

	var errResp struct {
		ID    int `json:"id"`
		Error struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal error response: %v (raw: %q)", err, out.String())
	}
	if errResp.ID != 9 || errResp.Error.Code != -32000 {
		t.Fatalf("unexpected error response: %+v", errResp)
	}
}

func TestServeMCPStdio_RejectsOversizedHTTP200ResponseAndContinues(t *testing.T) {
	prefix := `{"jsonrpc":"2.0","id":1,"result":{"text":"`
	suffix := `"}}`
	exactPad := mcpBridgeMaxLineBytes - len(prefix) - len(suffix)
	exactPayload := prefix + strings.Repeat("a", exactPad) + suffix
	oversizedPayload := prefix + strings.Repeat("b", exactPad+1) + suffix

	if len(exactPayload) != mcpBridgeMaxLineBytes {
		t.Fatalf("len(exactPayload) = %d, want %d", len(exactPayload), mcpBridgeMaxLineBytes)
	}
	if len(oversizedPayload) != mcpBridgeMaxLineBytes+1 {
		t.Fatalf("len(oversizedPayload) = %d, want %d", len(oversizedPayload), mcpBridgeMaxLineBytes+1)
	}

	for _, tc := range []struct {
		name    string
		chunked bool
	}{
		{name: "with Content-Length", chunked: false},
		{name: "without Content-Length (chunked)", chunked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var callCount int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				callCount++
				w.Header().Set("Content-Type", "application/json")
				if callCount == 1 {
					if tc.chunked {
						flusher, _ := w.(http.Flusher)
						w.WriteHeader(http.StatusOK)
						_, _ = w.Write([]byte(oversizedPayload[:1024]))
						if flusher != nil {
							flusher.Flush()
						}
						_, _ = w.Write([]byte(oversizedPayload[1024:]))
						return
					}
					w.Header().Set("Content-Length", fmt.Sprintf("%d", len(oversizedPayload)))
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(oversizedPayload))
					return
				}
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}`))
			}))
			defer srv.Close()

			input := strings.Join([]string{
				`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
				`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
				"",
			}, "\n")

			var out, errOut bytes.Buffer
			cfg := buildMCPBridgeConfig(srv.URL, "mul_tok", "acme", "0.9.0", srv.Client())
			if err := serveMCPStdio(context.Background(), strings.NewReader(input), &out, &errOut, cfg); err != nil {
				t.Fatalf("serveMCPStdio: %v", err)
			}

			if strings.Contains(out.String(), "bbbbbbbb") || strings.Contains(errOut.String(), "bbbbbbbb") {
				t.Fatalf("raw oversized payload leaked into stdout/stderr")
			}

			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			if len(lines) != 2 {
				t.Fatalf("stdout lines = %d, want 2; got: %q", len(lines), out.String())
			}

			var errResp struct {
				JSONRPC string `json:"jsonrpc"`
				ID      int    `json:"id"`
				Error   struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(lines[0]), &errResp); err != nil {
				t.Fatalf("first line is not valid JSON-RPC: %v (line: %q)", err, lines[0])
			}
			if errResp.JSONRPC != "2.0" || errResp.ID != 1 || errResp.Error.Code != -32000 {
				t.Fatalf("unexpected error response: %+v", errResp)
			}
			if !strings.Contains(errResp.Error.Message, "maximum message size") {
				t.Fatalf("unexpected error message: %q", errResp.Error.Message)
			}
			if lines[1] != `{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}` {
				t.Fatalf("second line = %q, want valid follow-up response", lines[1])
			}
		})
	}

	t.Run("exact limit succeeds", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(exactPayload))
		}))
		defer srv.Close()

		var out, errOut bytes.Buffer
		cfg := buildMCPBridgeConfig(srv.URL, "mul_tok", "acme", "0.9.0", srv.Client())
		if err := serveMCPStdio(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &out, &errOut, cfg); err != nil {
			t.Fatalf("serveMCPStdio: %v", err)
		}
		if strings.TrimSpace(out.String()) != exactPayload {
			t.Fatalf("exact-limit response length = %d, want %d", len(strings.TrimSpace(out.String())), len(exactPayload))
		}
		if errOut.Len() != 0 {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})
}

func TestServeMCPStdio_NotificationMalformedOrOversizedProducesNoStdout(t *testing.T) {
	prefix := `{"jsonrpc":"2.0","result":{"text":"`
	suffix := `"}}`
	oversized := prefix + strings.Repeat("z", mcpBridgeMaxLineBytes-len(prefix)-len(suffix)+1) + suffix

	var callCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		switch callCount {
		case 1:
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>\nMaintenance\n</html>"))
		case 2:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(oversized))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":3,"result":{"ok":true}}`))
		}
	}))
	defer srv.Close()

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled"}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
		"",
	}, "\n")

	var out, errOut bytes.Buffer
	cfg := buildMCPBridgeConfig(srv.URL, "mul_tok", "acme", "0.9.0", srv.Client())
	if err := serveMCPStdio(context.Background(), strings.NewReader(input), &out, &errOut, cfg); err != nil {
		t.Fatalf("serveMCPStdio: %v", err)
	}

	if strings.Contains(out.String(), "Maintenance") || strings.Contains(errOut.String(), "Maintenance") {
		t.Fatalf("raw HTML leaked into stdout/stderr")
	}
	if strings.Contains(out.String(), "zzzzzzzz") || strings.Contains(errOut.String(), "zzzzzzzz") {
		t.Fatalf("raw oversized payload leaked into stdout/stderr")
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 || lines[0] != `{"jsonrpc":"2.0","id":3,"result":{"ok":true}}` {
		t.Fatalf("stdout = %q, want only follow-up response line", out.String())
	}
}
