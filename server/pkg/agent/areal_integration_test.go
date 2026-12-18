//go:build agentintegration

package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Run the installed ACP stack and a built Multica CLI against loopback model
// and checkout endpoints. A successful final answer alone cannot prove the CLI
// received this run's credential, especially when resuming a previous session.
func TestArealRealTaskResume(t *testing.T) {
	requireRealAgentSmoke(t)
	binary, cli := os.Getenv("MULTICA_AREAL_PATH"), os.Getenv("MULTICA_CLI_PATH")
	if !filepath.IsAbs(binary) || !filepath.IsAbs(cli) {
		t.Skip("set MULTICA_AREAL_PATH and MULTICA_CLI_PATH to absolute executable paths")
	}
	home, work, configRoot := t.TempDir(), t.TempDir(), t.TempDir()
	for _, key := range []string{"HOME", "AREAL_GUI_USER_DATA", "AREAL_HARNESS_SERVICE_HOME", "AREAL_CORE_HOME"} {
		t.Setenv(key, filepath.Join(home, key))
	}
	t.Setenv("AREAL_HARNESS_HOME", home)
	t.Setenv("TMPDIR", home)
	t.Setenv("AREAL_HARNESS_CONFIG", filepath.Join(home, "config.toml"))
	t.Setenv("TEST_MODEL_KEY", "fixture")
	if err := os.WriteFile(filepath.Join(work, "AGENTS.md"), []byte("test-project-instructions"), 0600); err != nil {
		t.Fatal(err)
	}

	var requests, checkouts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path == "/repo/checkout" {
			index := checkouts.Add(1)
			var req struct {
				Task      string `json:"task_id"`
				Workspace string `json:"workspace_id"`
			}
			if json.Unmarshal(body, &req) != nil || req.Task != fmt.Sprintf("task-%d", index) ||
				req.Workspace != "workspace" || r.Header.Get("Authorization") != fmt.Sprintf("Bearer fixture-%d", index) {
				t.Error("checkout did not use this turn's identity")
				http.Error(w, "wrong identity", http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"path":"checkout-ok","branch_name":"main"}`)
			return
		}
		var request struct {
			Model  string
			Effort string `json:"reasoning_effort"`
		}
		if json.Unmarshal(body, &request) != nil || request.Model != "pro" || request.Effort != "high" ||
			!strings.Contains(string(body), "test-project-instructions") || !strings.Contains(string(body), cli) {
			t.Error("model, effort, task instructions or CLI path missing")
		}
		n := requests.Add(1)
		delta := map[string]any{"role": "assistant"}
		finish := "stop"
		if n%2 == 1 {
			args, _ := json.Marshal(map[string]any{"argv": []string{cli, "repo", "checkout", "https://example.com/repo.git"}})
			delta["tool_calls"] = []any{map[string]any{
				"index": 0, "id": fmt.Sprintf("checkout%d", n), "type": "function",
				"function": map[string]string{"name": "run_command", "arguments": string(args)},
			}}
			finish = "tool_calls"
		} else {
			if !strings.Contains(string(body), "checkout-ok") || checkouts.Load() != n/2 {
				t.Error("missing successful checkout result")
			}
			delta["content"] = "done"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		content, _ := json.Marshal(delta)
		fmt.Fprintf(w, `data: {"id":"test","object":"chat.completion.chunk","model":"pro","choices":[{"index":0,"delta":%s}]}

data: {"id":"test","object":"chat.completion.chunk","model":"pro","choices":[{"index":0,"delta":{},"finish_reason":%q}],"usage":{"prompt_tokens":41,"completion_tokens":7,"total_tokens":48}}

data: [DONE]

`, content, finish)
	}))
	defer server.Close()
	config := fmt.Sprintf(`schema_version = 1
[model]
catalog_version = 1
provider = "test"
name = "basic"
[model.providers.test]
name = "Test"
endpoint = "%s/v1/chat/completions"
protocol = "chat-completions"
api_key_env = "TEST_MODEL_KEY"
models = [
 { id = "basic", capabilities = { tools = true, vision = false, reasoning = false } },
 { id = "pro", capabilities = { tools = true, vision = false, reasoning = true, reasoning_effort_options = ["low", "high"] } }
]
`, server.URL)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	catalog, err := discoverArealModels(t.Context(), NewCommand(binary, nil))
	if err != nil || len(catalog.Models) != 2 {
		t.Fatalf("model discovery: %v, %v", catalog, err)
	}
	opts := ExecOptions{Cwd: work, Model: "test:pro", ThinkingLevel: "high", Timeout: time.Minute, EnableTaskSupplement: true}
	for i := 1; i <= 2; i++ {
		backend, err := New("areal", Config{ExecutablePath: binary, Env: map[string]string{
			"MULTICA_TASK_CONFIG_ROOT": configRoot, "MULTICA_CLI_PATH": cli,
			"MULTICA_TASK_ID": fmt.Sprintf("task-%d", i), "MULTICA_TOKEN": fmt.Sprintf("fixture-%d", i),
			"MULTICA_SERVER_URL": server.URL, "MULTICA_WORKSPACE_ID": "workspace",
			"MULTICA_AGENT_ID": "agent", "MULTICA_TASK_SLOT": "1",
			"MULTICA_DAEMON_PORT": strings.TrimPrefix(server.URL, "http://127.0.0.1:"),
		}})
		if err != nil {
			t.Fatal(err)
		}
		session, err := backend.Execute(t.Context(), "Check out the test repository for turn "+strconv.Itoa(i), opts)
		if err != nil {
			t.Fatal(err)
		}
		for range session.Messages {
		}
		result := <-session.Result
		if session.TerminalObserved == nil || !session.TerminalObserved() || result.Status != "completed" || result.Output != "done" || result.SessionID == "" || (i == 2 && result.SessionID != opts.ResumeSessionID) {
			t.Fatalf("turn %d: %+v", i, result)
		}
		usage := result.Usage["test:pro"]
		if usage.InputTokens != 82 || usage.OutputTokens != 14 || checkouts.Load() != int32(i) || session.Supplement != nil {
			t.Fatalf("turn %d: usage=%+v, checkouts=%d, steering=%t", i, usage, checkouts.Load(), session.Supplement != nil)
		}
		opts.ResumeSessionID = result.SessionID
	}
}
