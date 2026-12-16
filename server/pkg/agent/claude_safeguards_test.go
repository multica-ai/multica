package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// claudeSafeguardsInterruptedFixture is the stream-json Claude Code 2.1.335
// writes when the safety classifier stops a main-thread response that holds a
// Write call. Captured by running the real CLI with the daemon's flags against
// an endpoint that streams the tool_use and ends that response with
// stop_reason=refusal (stop_details.category=frontier_llm), then answers the
// continuation normally. Sanitized: the init frame's local inventory and paths
// were stripped, the session ID and event UUIDs were replaced with fixed test
// values, and wall-clock timestamps, latencies and the result frame's usage and
// cost metering were removed. Frame order, message IDs, tool_use IDs and the
// refusal_retry linkage are unchanged.
const claudeSafeguardsInterruptedFixture = "testdata/claude-code-2.1.335-safeguards-interrupted.jsonl"

func TestClaudeExecuteWarnsWhenSafeguardsStopAResponse(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	frames, err := os.ReadFile(claudeSafeguardsInterruptedFixture)
	if err != nil {
		t.Fatalf("read captured frames: %v", err)
	}
	result := runClaudeFixture(t, string(frames), "")

	// The run itself ends normally: the continuation explains what was not done.
	if result.Status != "completed" || result.Error != "" {
		t.Fatalf("expected a clean completion, got status=%q error=%q", result.Status, result.Error)
	}
	if !strings.Contains(result.Output, "safety classifier") {
		t.Fatalf("expected the continuation's answer as output, got %q", result.Output)
	}
	want := protocol.TaskRunWarning{
		Code:            protocol.RunWarningSafeguardsInterrupted,
		Category:        "frontier_llm",
		Stops:           1,
		ToolCallsNotRun: 1,
	}
	if len(result.Warnings) != 1 || result.Warnings[0] != want {
		t.Fatalf("expected warning %+v, got %+v", want, result.Warnings)
	}
}

// A refusal the fallback model answered loses no work, so it is not a warning.
func TestClaudeExecuteDoesNotWarnWhenFallbackAnswered(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	frames, err := os.ReadFile(claudeRefusalFallbackAnsweredFixture)
	if err != nil {
		t.Fatalf("read captured frames: %v", err)
	}
	result := runClaudeFixture(t, string(frames), "")
	if result.Status != "completed" {
		t.Fatalf("expected status=completed, got %q (error %q)", result.Status, result.Error)
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("expected no warning, got %+v", result.Warnings)
	}
}

func TestClaudeSafeguardsTracker(t *testing.T) {
	t.Parallel()

	start := func(id string) json.RawMessage {
		return json.RawMessage(`{"type":"message_start","message":{"id":"` + id + `","type":"message"}}`)
	}
	refusal := func(category string) json.RawMessage {
		return json.RawMessage(`{"type":"message_delta","delta":{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"` + category + `"}}}`)
	}
	retryNote := func(id string) claudeSDKMessage {
		return claudeSDKMessage{Type: "user", RefusalRetry: json.RawMessage(`true`), RefusedMessageID: json.RawMessage(`"` + id + `"`)}
	}
	retryTools := func(kinds ...string) claudeSDKMessage {
		metas := make([]string, len(kinds))
		for i, k := range kinds {
			metas[i] = `{"id":"t` + string(rune('a'+i)) + `","non_execution_kind":"` + k + `"}`
		}
		return claudeSDKMessage{Type: "user", RefusalRetry: json.RawMessage(`true`), ToolResultMeta: json.RawMessage("[" + strings.Join(metas, ",") + "]")}
	}
	w := func(category string, stops, notRun, interrupted int) []protocol.TaskRunWarning {
		return []protocol.TaskRunWarning{{Code: protocol.RunWarningSafeguardsInterrupted, Category: category, Stops: stops, ToolCallsNotRun: notRun, ToolCallsInterrupted: interrupted}}
	}

	tests := []struct {
		name string
		feed func(*claudeSafeguardsTracker)
		want []protocol.TaskRunWarning
	}{
		{
			name: "ordinary turn",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, start("m1"))
				s.observeStreamEvent(nil, json.RawMessage(`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`))
				s.observeUser(claudeSDKMessage{Type: "user"})
			},
		},
		{
			name: "text that mentions a refusal is not one",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, json.RawMessage(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"\"message_delta\" stop_reason refusal"}}`))
			},
		},
		{
			name: "stop with an interrupted and a dropped call",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, start("m1"))
				s.observeStreamEvent(nil, refusal("cyber"))
				s.observeUser(retryTools("interrupted", "cancelled"))
				s.observeUser(retryNote("m1"))
			},
			want: w("cyber", 1, 1, 1),
		},
		{
			name: "tool counts without refusal_retry are ignored",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, start("m1"))
				s.observeStreamEvent(nil, refusal("cyber"))
				s.observeUser(claudeSDKMessage{Type: "user", ToolResultMeta: json.RawMessage(`[{"id":"a","non_execution_kind":"cancelled"}]`)})
			},
			want: w("cyber", 1, 0, 0),
		},
		{
			name: "a stop the fallback model answered",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, start("m1"))
				s.observeSystem(claudeSubtypeModelRefusalFallback)
				s.observeStreamEvent(nil, refusal("cyber"))
				s.observeStreamEvent(nil, start("m2"))
			},
		},
		{
			name: "an unpaired fallback event after a confirmed drop does not erase it",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, start("m1"))
				s.observeStreamEvent(nil, refusal("frontier_llm"))
				s.observeUser(retryTools("cancelled"))
				s.observeSystem(claudeSubtypeModelRefusalFallback)
			},
			want: w("frontier_llm", 1, 1, 0),
		},
		{
			name: "a retried response stays stopped even if marked answered",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, start("m1"))
				s.observeStreamEvent(nil, refusal("frontier_llm"))
				s.observeUser(retryNote("m1"))
				s.observeSystem(claudeSubtypeModelRefusalFallback)
			},
			want: w("frontier_llm", 1, 0, 0),
		},
		{
			name: "a later fallback-answered refusal keeps the real stop's category",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, start("m1"))
				s.observeStreamEvent(nil, refusal("frontier_llm"))
				s.observeUser(retryTools("cancelled"))
				s.observeUser(retryNote("m1"))
				s.observeStreamEvent(nil, start("m2"))
				s.observeSystem(claudeSubtypeModelRefusalFallback)
				s.observeStreamEvent(nil, refusal("cyber"))
			},
			want: w("frontier_llm", 1, 1, 0),
		},
		{
			name: "a fallback event after the refused response ended does not erase it",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, start("m1"))
				s.observeStreamEvent(nil, refusal("frontier_llm"))
				s.observeStreamEvent(nil, json.RawMessage(`{"type":"message_stop"}`))
				s.observeSystem(claudeSubtypeModelRefusalFallback)
			},
			want: w("frontier_llm", 1, 0, 0),
		},
		{
			name: "a fallback event for the next response does not reach back",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(json.RawMessage(`"m1"`), start("m1"))
				s.observeStreamEvent(json.RawMessage(`"m1"`), refusal("frontier_llm"))
				s.observeStreamEvent(json.RawMessage(`"m1"`), json.RawMessage(`{"type":"message_stop"}`))
				s.observeStreamEvent(json.RawMessage(`"m2"`), start("m2"))
				s.observeSystem(claudeSubtypeModelRefusalFallback)
				s.observeStreamEvent(json.RawMessage(`"m2"`), refusal("cyber"))
			},
			want: w("frontier_llm", 1, 0, 0),
		},
		{
			name: "a credential-shaped category is dropped",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, start("m1"))
				s.observeStreamEvent(nil, refusal("ghp_"+strings.Repeat("a", 36)))
			},
			want: w("", 1, 0, 0),
		},
		{
			name: "envelope message id wins over message_start",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(json.RawMessage(`"m9"`), start("m1"))
				s.observeStreamEvent(json.RawMessage(`"m9"`), refusal("cyber"))
				s.observeUser(retryNote("m9"))
			},
			want: w("cyber", 1, 0, 0),
		},
		{
			name: "an unsafe category is dropped",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, start("m1"))
				s.observeStreamEvent(nil, json.RawMessage(`{"type":"message_delta","delta":{"stop_reason":"refusal","stop_details":{"category":"a b`+"`"+`"}}}`))
			},
			want: w("", 1, 0, 0),
		},
		{
			name: "malformed optional fields are ignored",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(json.RawMessage(`7`), start("m1"))
				s.observeStreamEvent(nil, json.RawMessage(`{"type":"message_delta","delta":{"stop_reason":["refusal"],"stop_details":"x"}}`))
				s.observeUser(claudeSDKMessage{Type: "user", RefusalRetry: json.RawMessage(`"yes"`), ToolResultMeta: json.RawMessage(`[{"non_execution_kind":"cancelled"}]`)})
				s.observeUser(claudeSDKMessage{Type: "user", RefusalRetry: json.RawMessage(`true`), RefusedMessageID: json.RawMessage(`{}`), ToolResultMeta: json.RawMessage(`{"x":1}`)})
			},
		},
		{
			name: "reset forgets an earlier command's stop",
			feed: func(s *claudeSafeguardsTracker) {
				s.observeStreamEvent(nil, start("m1"))
				s.observeStreamEvent(nil, refusal("cyber"))
				s.reset()
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var s claudeSafeguardsTracker
			tt.feed(&s)
			got := s.warnings()
			if len(got) != len(tt.want) || (len(got) == 1 && got[0] != tt.want[0]) {
				t.Fatalf("warnings = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// The optional fields arrive with whatever shape a CLI release gives them. A
// shape the tracker does not expect must not cost the frame itself: the user
// frame's tool_result still has to reach the transcript.
func TestClaudeExecuteKeepsFrameWithMalformedSafeguardsMetadata(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	frames := `{"type":"system","subtype":"init","session_id":"sess-meta"}` + "\n" +
		`{"type":"assistant","message":{"id":"m1","role":"assistant","model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"true"}}]},"session_id":"sess-meta"}` + "\n" +
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"tool output kept"}]},"refusal_retry":"maybe","tool_result_meta":{"id":3},"refused_message_id":[1],"session_id":"sess-meta"}` + "\n" +
		`{"type":"result","subtype":"success","is_error":false,"stop_reason":"end_turn","session_id":"sess-meta","result":"done"}` + "\n"
	result, messages := runClaudeFixtureWithMessages(t, frames)
	if result.Status != "completed" || len(result.Warnings) != 0 {
		t.Fatalf("status=%q warnings=%+v", result.Status, result.Warnings)
	}
	found := false
	for _, m := range messages {
		if m.Type == MessageToolResult && strings.Contains(m.Output, "tool output kept") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the tool_result frame was dropped; messages = %+v", messages)
	}
}

// A subagent's stop reaches the main thread as a tool result; only the main
// thread's own stops count.
func TestClaudeExecuteIgnoresSubagentSafeguardsStop(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	frames := `{"type":"system","subtype":"init","session_id":"sess-sub"}` + "\n" +
		`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"refusal"}},"session_id":"sess-sub","parent_tool_use_id":"toolu_task"}` + "\n" +
		`{"type":"user","message":{"role":"user","content":[]},"refusal_retry":true,"tool_result_meta":[{"id":"x","non_execution_kind":"cancelled"}],"session_id":"sess-sub","parent_tool_use_id":"toolu_task"}` + "\n" +
		`{"type":"result","subtype":"success","is_error":false,"stop_reason":"end_turn","session_id":"sess-sub","result":"done"}` + "\n"
	result := runClaudeFixture(t, frames, "")
	if result.Status != "completed" {
		t.Fatalf("expected status=completed, got %q (error %q)", result.Status, result.Error)
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("a subagent's stop must not warn, got %+v", result.Warnings)
	}
}

// runClaudeFixtureWithMessages is runClaudeFixture that also returns the
// streamed messages.
func runClaudeFixtureWithMessages(t *testing.T, frames string) (Result, []Message) {
	t.Helper()
	fixturePath := filepath.Join(t.TempDir(), "frames.jsonl")
	if err := os.WriteFile(fixturePath, []byte(frames), 0o600); err != nil {
		t.Fatalf("write frames: %v", err)
	}
	fakePath := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakePath, []byte("#!/bin/sh\nIFS= read -r _\ncat "+fixturePath+"\n"))
	backend, err := New("claude", Config{ExecutablePath: fakePath, Env: map[string]string{"IS_SANDBOX": "1"}, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "prompt", ExecOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var messages []Message
	done := make(chan struct{})
	go func() {
		defer close(done)
		for m := range session.Messages {
			messages = append(messages, m)
		}
	}()
	select {
	case result, ok := <-session.Result:
		if !ok {
			t.Fatal("result channel closed without a value")
		}
		<-done
		return result, messages
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for result")
	}
	return Result{}, nil
}
