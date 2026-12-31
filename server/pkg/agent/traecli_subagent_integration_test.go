//go:build agentintegration

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestTraecliRealBackgroundSubagentStaysInTheTurn makes the model of a real
// traecli run ask for a background subagent and asserts the run's answer still
// carries the subagent's result. It is what catches traecli changing how it
// names, hashes or applies the foreground hook, which it would otherwise skip
// silently. The model is a local stand-in, so no TRAE account is involved.
func TestTraecliRealBackgroundSubagentStaysInTheTurn(t *testing.T) {
	requireRealAgentSmoke(t)
	if testing.Short() {
		t.Skip("skipping real-binary smoke test in -short mode")
	}
	path, err := exec.LookPath("traecli")
	if err != nil {
		t.Skip("traecli not on PATH; skipping real-binary smoke test")
	}
	hook := filepath.Join(t.TempDir(), "multica")
	if out, err := exec.Command("go", "build", "-o", hook, "github.com/multica-ai/multica/server/cmd/multica").CombinedOutput(); err != nil {
		t.Fatalf("build multica hook: %v\n%s", err, out)
	}

	const childTask, childResult = "SUBAGENT-TASK", "SUBAGENT-RESULT"
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Input []struct {
				Type   string
				Output any
			}
		}
		_ = json.Unmarshal(body, &req)
		var toolOutput any
		for _, item := range req.Input {
			if item.Type == "function_call_output" {
				toolOutput = item.Output
			}
		}
		say := func(text string) map[string]any {
			return map[string]any{"type": "message", "role": "assistant", "id": "msg", "content": []any{map[string]any{"type": "output_text", "text": text}}}
		}
		call := func(name string, args map[string]any) map[string]any {
			raw, _ := json.Marshal(args)
			return map[string]any{"type": "function_call", "call_id": fmt.Sprintf("call_%d", time.Now().UnixNano()), "name": name, "arguments": string(raw)}
		}
		var item map[string]any
		switch isParent := strings.Contains(string(body), "PARENT-TASK"); {
		case isParent && toolOutput == nil:
			item = call("Agent", map[string]any{"description": "probe", "prompt": childTask, "run_in_background": true})
		case isParent:
			item = say(fmt.Sprintf("the subagent said: %v", toolOutput))
		case toolOutput == nil:
			item = call("Bash", map[string]any{"command": "sleep 5"})
		default:
			item = say(childResult)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []map[string]any{
			{"type": "response.created", "response": map[string]any{"id": "resp"}},
			{"type": "response.output_item.done", "output_index": 0, "item": item},
			{"type": "response.completed", "response": map[string]any{"id": "resp", "output": []any{}}},
		} {
			data, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], data)
		}
	}))
	defer model.Close()

	backend, err := New("traecli", Config{ExecutablePath: path, Logger: slog.Default(), Env: map[string]string{"HOME": t.TempDir(), "STAND_IN_KEY": "x"}})
	if err != nil {
		t.Fatalf("new traecli backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 170*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "PARENT-TASK", ExecOptions{
		Cwd:                t.TempDir(),
		Timeout:            160 * time.Second,
		TraecliHookCommand: []string{hook, TraecliHookHelperArg},
		CustomArgs: []string{
			"-c", `model="stand-in"`, "-c", `model_provider="stand-in"`,
			"-c", fmt.Sprintf(`model_providers.stand-in={name="stand-in",base_url="%s/v1",wire_api="responses",env_key="STAND_IN_KEY"}`, model.URL),
		},
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	result := <-session.Result
	if result.Status != "completed" || !strings.Contains(result.Output, childResult) {
		t.Fatalf("status=%q error=%q output=%q, want the answer to carry %q", result.Status, result.Error, result.Output, childResult)
	}
}
