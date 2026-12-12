//go:build unix

package agent

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestOpencodeACPModeKeepsMCPOnNewAndResumedSessions(t *testing.T) {
	t.Parallel()
	for _, resume := range []string{"", "ses_existing"} {
		t.Run("resume="+resume, func(t *testing.T) {
			t.Parallel()
			backend, logPath := newFakeOpencodeACP(t, "opencode v2.2.0", "")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			session, err := backend.Execute(ctx, "synthetic request", ExecOptions{
				Cwd: t.TempDir(), Timeout: 15 * time.Second,
				OpenCodeMode: "reviewer", ResumeSessionID: resume, Model: "opencode/picked",
				McpConfig: json.RawMessage(`{"mcpServers":{"probe":{"url":"https://example.invalid/mcp"}}}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			if result.Status != "completed" || result.Output != "parent answer" {
				t.Fatalf("result = %+v", result)
			}
			data, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			var methods []string
			var selected, prompted bool
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				var request struct {
					Method string `json:"method"`
					Params struct {
						ConfigID   string            `json:"configId"`
						Value      string            `json:"value"`
						MCPServers []json.RawMessage `json:"mcpServers"`
					} `json:"params"`
				}
				if err := json.Unmarshal([]byte(line), &request); err != nil {
					t.Fatal(err)
				}
				methods = append(methods, request.Method)
				if request.Method == "session/new" || request.Method == "session/load" {
					if len(request.Params.MCPServers) != 1 || !strings.Contains(string(request.Params.MCPServers[0]), "https://example.invalid/mcp") {
						t.Fatalf("assigned MCP lost: %s", line)
					}
				}
				if request.Method == "session/set_config_option" && request.Params.ConfigID == "mode" {
					if prompted || request.Params.Value != "reviewer" {
						t.Fatalf("wrong mode selection or ordering: %s", line)
					}
					selected = true
				}
				if request.Method == "session/prompt" {
					if !selected {
						t.Fatal("prompt sent before selecting the per-agent mode")
					}
					prompted = true
				}
			}
			if !selected || !prompted {
				t.Fatalf("mode/prompt missing: %v", methods)
			}
		})
	}
}

func TestOpencodeACPInvalidModeFailsBeforePrompt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ mode, fixture string }{{"missing", ""}, {"plan", "mode-refused"}} {
		t.Run(tc.mode+tc.fixture, func(t *testing.T) {
			t.Parallel()
			backend, logPath := newFakeOpencodeACP(t, "opencode v2.2.0", tc.fixture)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			session, err := backend.Execute(ctx, "must not be sent", ExecOptions{
				Cwd: t.TempDir(), Timeout: 15 * time.Second, OpenCodeMode: tc.mode,
			})
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			if result.Status != "failed" || !strings.Contains(result.Error, "mode") {
				t.Fatalf("result = %+v", result)
			}
			data, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), `"method":"session/prompt"`) {
				t.Fatalf("invalid mode still prompted: %s", data)
			}
		})
	}
}
