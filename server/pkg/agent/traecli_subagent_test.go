package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"log/slog"
)

// fakeTraecliSubagentScript answers the prompt, then keeps the connection
// open while a background subagent reports progress, the way traecli does.
// Mode comes from TRAE_TEST_SUBAGENT: "completes", "stalls" (never reports
// the lifecycle call), or "foreground" (the spawn is not a background one).
func fakeTraecliSubagentScript() string {
	return `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_new"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      bg=true
      [ "$TRAE_TEST_SUBAGENT" != "foreground" ] || bg=false
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"tool_call","toolCallId":"call_spawn","title":"Spawn worker","kind":"think","status":"completed","rawInput":{"prompt":"work","receiverThreadIds":["child-1"],"runInBackground":%s},"_meta":{"traex":{"childThreadId":"child-1","agentNickname":"worker"}}}}}\n' "$bg"
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"main answer"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      [ "$bg" = true ] || exit 0
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"tool_call","toolCallId":"subagent:child-1:exec:call-1","title":"sleep 1","kind":"execute","status":"in_progress","rawInput":{"command":"sleep 1"}}}}\n'
      sleep 0.4
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"tool_call_update","toolCallId":"subagent:child-1:exec:call-1","title":"sleep 1","status":"completed","rawOutput":{"exit_code":0,"stdout":"worker output"}}}}\n'
      sleep 0.4
      [ "$TRAE_TEST_SUBAGENT" = "stalls" ] || printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"tool_call","toolCallId":"subagent:child-1:lifecycle:turn-1","title":"Background subagent","kind":"think","status":"completed","rawOutput":{"type":"subagent_completion","status":"completed","turnId":"turn-1"}}}}\n'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"follow-up note"}}}}\n'
      # Stay alive until the client closes stdin.
      read -r _
      exit 0
      ;;
  esac
done
`
}

func runTraecliSubagent(t *testing.T, mode string, opts ExecOptions) (Result, []Message, time.Duration) {
	t.Helper()
	fake := filepath.Join(t.TempDir(), "traecli")
	writeTestExecutable(t, fake, []byte(fakeTraecliSubagentScript()))
	backend, err := New("traecli", Config{
		ExecutablePath: fake,
		Logger:         slog.Default(),
		Env:            map[string]string{"TRAE_TEST_SUBAGENT": mode},
	})
	if err != nil {
		t.Fatalf("new traecli backend: %v", err)
	}
	session, err := backend.Execute(context.Background(), "task", opts)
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
	started := time.Now()
	result := <-session.Result
	elapsed := time.Since(started)
	<-done
	return result, messages, elapsed
}

func TestTraecliWaitsForBackgroundSubagents(t *testing.T) {
	t.Parallel()
	result, messages, elapsed := runTraecliSubagent(t, "completes", ExecOptions{})

	if result.Status != "completed" {
		t.Fatalf("expected completed, got status=%q error=%q", result.Status, result.Error)
	}
	// The subagent reports 0.8s after the prompt response. Returning sooner
	// means the runtime was torn down while it was still working.
	if elapsed < 800*time.Millisecond {
		t.Fatalf("run returned after %v, before the subagent finished", elapsed)
	}
	if strings.Contains(result.Output, "follow-up note") {
		t.Fatalf("post-turn agent text leaked into the turn's output: %q", result.Output)
	}
	var execUse, execResult, lifecycleResult bool
	for _, m := range messages {
		switch {
		case m.Type == MessageToolUse && m.CallID == "subagent:child-1:exec:call-1":
			execUse = true
		case m.Type == MessageToolResult && m.CallID == "subagent:child-1:exec:call-1" && strings.Contains(m.Output, "worker output"):
			execResult = true
		case m.Type == MessageToolResult && m.CallID == "subagent:child-1:lifecycle:turn-1":
			lifecycleResult = true
		}
	}
	if !execUse || !execResult || !lifecycleResult {
		t.Fatalf("subagent activity missing from the transcript (use=%t result=%t lifecycle=%t): %+v", execUse, execResult, lifecycleResult, messages)
	}
}

// The two tests that override traecliSubagentMaxWait are not parallel: the
// variable is package-wide.
func TestTraecliSubagentWaitIsBounded(t *testing.T) {
	old := traecliSubagentMaxWait
	traecliSubagentMaxWait = 300 * time.Millisecond
	t.Cleanup(func() { traecliSubagentMaxWait = old })

	// Without a task timeout the fallback limit ends the wait, and the turn's
	// own answer is still what the run reports.
	result, _, elapsed := runTraecliSubagent(t, "stalls", ExecOptions{})
	if result.Status != "completed" || !strings.Contains(result.Output, "main answer") {
		t.Fatalf("stalled subagent changed the run outcome: status=%q output=%q error=%q", result.Status, result.Output, result.Error)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("run waited %v for a subagent that never finishes", elapsed)
	}

	// A configured task timeout is the bound instead. It leaves room for the
	// turn itself on a loaded runner.
	result, _, _ = runTraecliSubagent(t, "stalls", ExecOptions{Timeout: 2 * time.Second})
	if result.Status != "completed" || !strings.Contains(result.Output, "main answer") {
		t.Fatalf("task timeout changed the run outcome: status=%q output=%q error=%q", result.Status, result.Output, result.Error)
	}
}

func TestTraecliDoesNotWaitForForegroundSubagent(t *testing.T) {
	old := traecliSubagentMaxWait
	traecliSubagentMaxWait = 10 * time.Second
	t.Cleanup(func() { traecliSubagentMaxWait = old })

	// The runtime stays alive after the response; only the bounded reader
	// drain may keep the run open, never the subagent wait.
	_, _, elapsed := runTraecliSubagent(t, "foreground", ExecOptions{})
	if elapsed > 5*time.Second {
		t.Fatalf("run waited %v for a subagent that was not started in the background", elapsed)
	}
}

func TestTraecliSubagentsObserve(t *testing.T) {
	t.Parallel()
	update := func(body string) json.RawMessage {
		return json.RawMessage(`{"sessionId":"ses_new","update":` + body + `}`)
	}
	spawn := update(`{"sessionUpdate":"tool_call","toolCallId":"c1","status":"completed","rawInput":{"receiverThreadIds":["child-1"],"runInBackground":true}}`)
	for _, tc := range []struct {
		name       string
		frames     []json.RawMessage
		unfinished int
	}{
		{name: "no subagent", frames: []json.RawMessage{update(`{"sessionUpdate":"tool_call","toolCallId":"c0","status":"completed","rawInput":{"command":"ls"}}`)}, unfinished: 0},
		{name: "foreground spawn is not tracked", frames: []json.RawMessage{update(`{"sessionUpdate":"tool_call","toolCallId":"c1","status":"completed","rawInput":{"receiverThreadIds":["child-1"],"runInBackground":false}}`)}, unfinished: 0},
		{name: "background spawn", frames: []json.RawMessage{spawn}, unfinished: 1},
		{name: "exec calls keep it running", frames: []json.RawMessage{spawn, update(`{"sessionUpdate":"tool_call","toolCallId":"subagent:child-1:exec:c","status":"completed"}`)}, unfinished: 1},
		{name: "lifecycle call ends it", frames: []json.RawMessage{spawn, update(`{"sessionUpdate":"tool_call","toolCallId":"subagent:child-1:lifecycle:t","status":"completed","rawOutput":{"type":"subagent_completion","status":"errored"}}`)}, unfinished: 0},
		{name: "failed lifecycle call ends it", frames: []json.RawMessage{spawn, update(`{"sessionUpdate":"tool_call","toolCallId":"subagent:child-1:lifecycle:t","status":"failed"}`)}, unfinished: 0},
		{name: "other subagent's lifecycle is ignored", frames: []json.RawMessage{spawn, update(`{"sessionUpdate":"tool_call","toolCallId":"subagent:child-2:lifecycle:t","status":"completed"}`)}, unfinished: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newTraecliSubagents()
			for _, f := range tc.frames {
				s.observe(f)
			}
			if got := s.unfinished(); got != tc.unfinished {
				t.Fatalf("unfinished = %d, want %d", got, tc.unfinished)
			}
		})
	}
}

func TestTraecliSubagentsWaitReturnsOnContextCancel(t *testing.T) {
	t.Parallel()
	s := newTraecliSubagents()
	s.observe(json.RawMessage(`{"update":{"sessionUpdate":"tool_call","toolCallId":"c1","status":"completed","rawInput":{"receiverThreadIds":["child-1"],"runInBackground":true}}}`))
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	if n := s.wait(ctx, make(chan struct{}), 0); n != 1 {
		t.Fatalf("wait returned %d unfinished, want 1 after cancellation", n)
	}
}
