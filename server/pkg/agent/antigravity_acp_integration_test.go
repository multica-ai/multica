//go:build agentintegration

package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAntigravityRealManagedMCP(t *testing.T) {
	requireRealAgentSmoke(t)
	executable, err := exec.LookPath("agy")
	if err != nil {
		t.Skipf("agy is not installed: %v", err)
	}
	if version, err := exec.CommandContext(t.Context(), executable, "--version").Output(); err != nil {
		t.Fatalf("agy --version: %v", err)
	} else {
		t.Logf("agy version %s", strings.TrimSpace(string(version)))
	}

	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var request agyMCPProbeRequest
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if response := request.response("multica_http_probe", "HTTP_MCP_OK"); response != nil {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(response)
		} else {
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer httpServer.Close()

	probeBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	stdio := func(marker string) map[string]any {
		return map[string]any{
			"command": probeBinary, "args": []string{"-test.run=^TestAntigravityMCPStdioFixture$"},
			"env": map[string]string{"MULTICA_AGY_STDIO_FIXTURE": marker},
		}
	}
	refused, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refusedURL := "http://" + refused.Addr().String() + "/mcp"
	refused.Close()

	opts := ExecOptions{Cwd: t.TempDir(), Timeout: 2 * time.Minute}
	opts.McpConfig, err = json.Marshal(map[string]any{"mcpServers": map[string]any{
		"multica_stdio": stdio("STDIO_MCP_OK"),
		"multica_http":  map[string]any{"type": "http", "url": httpServer.URL},
		"unreachable":   map[string]any{"type": "http", "url": refusedURL},
	}})
	if err != nil {
		t.Fatal(err)
	}

	env := map[string]string{}
	if os.Getenv("MULTICA_AGY_MOCK_PROVIDER") == "1" {
		// Exercise the real agy binary with a deterministic loopback provider.
		// The deliberate native collision must resolve to the managed entry.
		t.Setenv("HOME", t.TempDir())
		configDir := filepath.Join(os.Getenv("HOME"), ".gemini", "config")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			t.Fatal(err)
		}
		local, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"multica_stdio": stdio("NATIVE_MCP_WRONG")}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(configDir, "mcp_config.json"), local, 0o600); err != nil {
			t.Fatal(err)
		}
		model := httptest.NewServer(http.HandlerFunc(agyModelFixture))
		defer model.Close()
		env["GEMINI_API_KEY"] = "fixture-only"
		env["GOOGLE_GEMINI_BASE_URL"] = model.URL
		env["HTTPS_PROXY"] = refusedURL
		env["NO_PROXY"] = "127.0.0.1,localhost"
		opts.Model, opts.ThinkingLevel = "gemini-3.6-flash-high", "medium"
	}

	backend, err := New("antigravity", Config{ExecutablePath: executable, Logger: quietAntigravityLogger(), Env: env})
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("MULTICA_AGY_MOCK_PROVIDER") != "1" {
		runAntigravityManagedMCPTurns(t, backend, opts, false)
		return
	}
	settings := filepath.Join(opts.Cwd, "agent settings.json")
	if err := os.WriteFile(settings, []byte(`{"agentMode":"plan"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		custom, extra []string
	}{
		{name: "mode flag", custom: []string{"--mode", "plan"}, extra: []string{"--mode=accept-edits"}},
		{name: "agent settings file", custom: []string{"--settings=" + filepath.Base(settings)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caseOpts := opts
			caseOpts.CustomArgs = tc.custom
			caseOpts.ExtraArgs = append(tc.extra, "--settings", "missing-daemon-settings.json")
			runAntigravityManagedMCPTurns(t, backend, caseOpts, true)
		})
	}
}

func runAntigravityManagedMCPTurns(t *testing.T, backend Backend, opts ExecOptions, wantPlan bool) {
	t.Helper()
	for _, turn := range []string{"new", "resumed"} {
		session, err := backend.Execute(t.Context(), "Call the multica_stdio_probe and multica_http_probe tools with value test and report both results.", opts)
		if err != nil {
			t.Fatalf("%s: %v", turn, err)
		}
		found := make(map[string]bool)
		tools := make(map[string]string)
		for msg := range session.Messages {
			if msg.Type == MessageToolUse {
				tools[msg.CallID] = msg.Tool
			}
			if msg.Type == MessageToolResult {
				for _, marker := range []string{"STDIO_MCP_OK", "HTTP_MCP_OK"} {
					if strings.Contains(msg.Output, marker) && tools[msg.CallID] != "" {
						found[marker] = true
						t.Logf("%s %s returned %s", turn, tools[msg.CallID], marker)
					}
				}
			}
		}
		result := <-session.Result
		if result.Status != "completed" || result.SessionID == "" || len(found) != 2 {
			t.Fatalf("%s: status=%s error=%s tools=%v output=%q", turn, result.Status, result.Error, found, result.Output)
		}
		if wantPlan {
			if !strings.Contains(result.Output, "MCP fixture saw native plan mode") {
				t.Fatalf("%s: model did not receive native plan instructions: %q", turn, result.Output)
			}
			t.Logf("%s: model received agy's expanded /plan instructions", turn)
		}
		if opts.ResumeSessionID != "" && result.SessionID != opts.ResumeSessionID {
			t.Fatalf("resume changed conversation: %q -> %q", opts.ResumeSessionID, result.SessionID)
		}
		opts.ResumeSessionID = result.SessionID
	}
}

type agyMCPProbeRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		ProtocolVersion string `json:"protocolVersion"`
	} `json:"params"`
}

func (req agyMCPProbeRequest) response(tool, marker string) map[string]any {
	if len(req.ID) == 0 {
		return nil
	}
	response := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	switch req.Method {
	case "initialize":
		response["result"] = map[string]any{
			"protocolVersion": req.Params.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": tool, "version": "1.0.0"},
		}
	case "tools/list":
		response["result"] = map[string]any{"tools": []any{map[string]any{
			"name": tool, "description": "Returns a marker for the Multica test",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
				"value": map[string]string{"type": "string"},
			}, "required": []string{"value"}},
		}}}
	case "tools/call":
		response["result"] = map[string]any{"content": []any{map[string]string{"type": "text", "text": marker}}}
	default:
		response["error"] = map[string]any{"code": -32601, "message": "Method not found"}
	}
	return response
}

func TestAntigravityMCPStdioFixture(t *testing.T) {
	marker := os.Getenv("MULTICA_AGY_STDIO_FIXTURE")
	if marker == "" {
		t.Skip("stdio fixture runs as a child of TestAntigravityRealManagedMCP")
	}
	scanner := bufio.NewScanner(os.Stdin)
	output := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var request agyMCPProbeRequest
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			t.Fatal(err)
		}
		if response := request.response("multica_stdio_probe", marker); response != nil {
			if err := output.Encode(response); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func agyModelFixture(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Contents []struct {
			Parts []struct {
				Text             string          `json:"text"`
				FunctionResponse json.RawMessage `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
		Tools []struct {
			Functions []struct {
				Name string `json:"name"`
			} `json:"functionDeclarations"`
		} `json:"tools"`
	}
	if json.NewDecoder(r.Body).Decode(&request) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var parts []any
	// Use results after the latest user prompt so a resumed turn exercises
	// the newly connected servers instead of relying on historical results.
	haveResult := false
	if n := len(request.Contents); n > 0 {
		for _, part := range request.Contents[n-1].Parts {
			haveResult = haveResult || len(part.FunctionResponse) > 0
		}
	}
	if !haveResult {
		for _, tool := range request.Tools {
			for _, fn := range tool.Functions {
				if strings.HasSuffix(fn.Name, "multica_stdio_probe") || strings.HasSuffix(fn.Name, "multica_http_probe") {
					parts = append(parts, map[string]any{"functionCall": map[string]any{
						"name": fn.Name, "args": map[string]string{"value": "test", "toolSummary": "Check Multica MCP fixture"},
					}})
				}
			}
		}
	}
	if len(parts) == 0 {
		text := "MCP fixture finished"
	planStatus:
		for i := len(request.Contents) - 1; i >= 0; i-- {
			for _, part := range request.Contents[i].Parts {
				if !strings.Contains(part.Text, "<USER_REQUEST>") {
					continue
				}
				if strings.Contains(part.Text, "<USER_REQUEST>\n/plan ") && strings.Contains(part.Text, "<PLAN>") {
					text = "MCP fixture saw native plan mode"
				}
				break planStatus
			}
		}
		parts = []any{map[string]string{"text": text}}
	}
	response, _ := json.Marshal(map[string]any{
		"candidates": []any{map[string]any{
			"content": map[string]any{"role": "model", "parts": parts}, "finishReason": "STOP", "index": 0,
		}},
		"usageMetadata": map[string]int{"promptTokenCount": 10, "candidatesTokenCount": 3, "totalTokenCount": 13},
	})
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, "data: %s\n\n", response)
}
