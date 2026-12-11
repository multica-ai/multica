//go:build agentintegration

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Run with MULTICA_RUN_REAL_AGENT_SMOKE=1, -tags agentintegration, and
// MULTICA_KIMI_TEST_BINARY set to an absolute path to a local Kimi build.
// Only the model is a fixture: Kimi runs its normal goal loop and ACP server.
func TestKimiRealACPGoalContinuationOutput(t *testing.T) {
	requireRealAgentSmoke(t)
	binary := os.Getenv("MULTICA_KIMI_TEST_BINARY")
	if !filepath.IsAbs(binary) {
		t.Skip("set MULTICA_KIMI_TEST_BINARY to the absolute path to a local Kimi build")
	}

	home, cwd := t.TempDir(), t.TempDir()
	marker := filepath.Join(cwd, "continuation.txt")
	model := &kimiGoalModel{
		marker:           marker,
		summaryRequested: make(chan struct{}),
		releaseSummary:   make(chan struct{}),
	}
	server := httptest.NewServer(model)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	config := fmt.Sprintf(`
default_model = "fixture"
default_permission_mode = "auto"
[providers.fixture]
type = "openai"
base_url = %q
api_key = "synthetic"
[models.fixture]
provider = "fixture"
model = "fixture"
max_context_size = 262144
`, server.URL+"/v1")
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	backend, err := New("kimi", Config{
		ExecutablePath: binary,
		Logger:         slog.Default(),
		Env:            map[string]string{"KIMI_CODE_HOME": home},
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := backend.Execute(ctx, "Review the fixture and report your verdict.", ExecOptions{Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	intermediate := make(chan struct{})
	go func() {
		var output strings.Builder
		seen := false
		for msg := range session.Messages {
			if msg.Type != MessageText || seen {
				continue
			}
			output.WriteString(msg.Content)
			if strings.Contains(output.String(), "INTERMEDIATE") {
				close(intermediate)
				seen = true
			}
		}
	}()

	select {
	case <-model.summaryRequested:
		t.Log("Continuation completed its tool work and requested a final visible reply")
	case result := <-session.Result:
		t.Fatalf("run finished before the goal summary: %+v", result)
	case <-ctx.Done():
		t.Fatal("timed out waiting for goal summary")
	}
	select {
	case <-intermediate:
	case <-ctx.Done():
		t.Fatal("the initial turn did not stream INTERMEDIATE")
	}
	select {
	case result := <-session.Result:
		t.Fatalf("run finished while the final model response was held: %+v", result)
	default:
	}
	t.Log("Original run was still open while the final reply was held")
	close(model.releaseSummary)
	select {
	case result := <-session.Result:
		if result.Status != "completed" || strings.TrimSpace(result.Output) != "APPROVED" {
			t.Fatalf("expected completed with visible APPROVED, got %+v", result)
		}
		t.Logf("Terminal Result.Output=%q", result.Output)
	case <-ctx.Done():
		t.Fatal("timed out waiting for Multica result")
	}
}

type kimiGoalModel struct {
	marker           string
	summaryRequested chan struct{}
	releaseSummary   chan struct{}
	requests         atomic.Int32
}

func (m *kimiGoalModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || r.URL.Path != "/v1/chat/completions" {
		http.Error(w, "unexpected model request", http.StatusBadRequest)
		return
	}

	step := m.requests.Add(1)
	var text, tool string
	var args map[string]string
	switch step {
	case 1:
		tool, args = "CreateGoal", map[string]string{"objective": "Review the fixture and report your verdict"}
	case 2:
		text = "INTERMEDIATE"
	case 3:
		tool, args = "Write", map[string]string{"path": m.marker, "content": "continuation tool work"}
	case 4:
		tool, args = "UpdateGoal", map[string]string{"status": "complete"}
	case 5:
		// Require the actual tool result in the final model request. A tool
		// message or a separate issue comment cannot satisfy Result.Output.
		if len(request.Messages) == 0 {
			http.Error(w, "goal completion response missing", http.StatusBadRequest)
			return
		}
		last := request.Messages[len(request.Messages)-1]
		if data, err := os.ReadFile(m.marker); err != nil || string(data) != "continuation tool work" ||
			last.Role != "tool" || !strings.Contains(string(last.Content), "Goal completed successfully") {
			http.Error(w, "expected completed goal and continuation file", http.StatusBadRequest)
			return
		}
		close(m.summaryRequested)
		select {
		case <-m.releaseSummary:
		case <-r.Context().Done():
			return
		}
		text = "APPROVED"
	default:
		http.Error(w, "unexpected extra model request", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	writeDelta := func(delta map[string]any, reason any) {
		chunk, _ := json.Marshal(map[string]any{
			"id": fmt.Sprintf("fixture-%d", step), "object": "chat.completion.chunk",
			"created": 1, "model": "fixture",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}},
		})
		fmt.Fprintf(w, "data: %s\n\n", chunk)
	}
	writeDelta(map[string]any{"role": "assistant"}, nil)
	reason := "stop"
	if tool == "" {
		writeDelta(map[string]any{"content": text}, nil)
	} else {
		arguments, _ := json.Marshal(args)
		writeDelta(map[string]any{"tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("call_%d", step), "type": "function",
			"function": map[string]string{"name": tool, "arguments": string(arguments)},
		}}}, nil)
		reason = "tool_calls"
	}
	writeDelta(map[string]any{}, reason)
	fmt.Fprint(w, "data: [DONE]\n\n")
}
