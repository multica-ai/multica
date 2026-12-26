package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

// runFakeClaudeFirstTurn reads the prompt, then behaves like Claude Code
// talking to a model service that does not answer:
//
//   - no_output: reports its session and sits silent.
//   - no_output_api_retry: also reports two request retries (the shape of
//     SDKAPIRetryMessage in @anthropic-ai/claude-agent-sdk).
//   - no_output_echoed_user: also echoes the prompt as a user message.
//   - slow_output: starts streaming at once, then takes longer than the
//     first-turn window before it finishes.
func runFakeClaudeFirstTurn(mode string) {
	if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
		fmt.Fprintf(os.Stderr, "read prompt: %v\n", err)
		os.Exit(91)
	}
	fmt.Println(`{"type":"system","subtype":"init","session_id":"sess-first-turn"}`)
	switch mode {
	case "no_output_api_retry":
		fmt.Println(`{"type":"system","subtype":"api_retry","attempt":1,"max_retries":10,"retry_delay_ms":500,"error_status":529,"error":"overloaded","uuid":"00000000-0000-0000-0000-000000000001","session_id":"sess-first-turn"}`)
		fmt.Println(`{"type":"system","subtype":"api_retry","attempt":2,"max_retries":10,"retry_delay_ms":1000,"error_status":503,"error":"server_error","uuid":"00000000-0000-0000-0000-000000000002","session_id":"sess-first-turn"}`)
	case "no_output_echoed_user":
		fmt.Println(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hello"}]},"parent_tool_use_id":null,"session_id":"sess-first-turn","uuid":"00000000-0000-0000-0000-000000000003","isReplay":true}`)
	case "slow_output":
		fmt.Println(`{"type":"stream_event","event":{"type":"message_start","message":{"role":"assistant","content":[]}}}`)
		time.Sleep(2500 * time.Millisecond)
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`)
		fmt.Println(`{"type":"result","subtype":"success","is_error":false,"session_id":"sess-first-turn","result":"done"}`)
		return
	}
	time.Sleep(time.Minute)
}

func runClaudeFirstTurnFixture(t *testing.T, mode string, opts ExecOptions) Result {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	backend, err := New("claude", Config{
		ExecutablePath: self,
		Env:            map[string]string{"CLAUDE_FAKE_MODE": mode, "IS_SANDBOX": "1"},
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "hello", opts)
	if err != nil {
		t.Fatalf("execute returned error: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	select {
	case result, ok := <-session.Result:
		if !ok {
			t.Fatal("result channel closed without a value")
		}
		return result
	case <-time.After(10 * time.Second):
		t.Fatal("no result within 10s: the silent Claude turn was not stopped")
	}
	return Result{}
}

// A model service that never answers ends the turn after the first-turn
// window, as a timeout, instead of at the execution timeout.
func TestClaudeExecuteFailsWhenModelSendsNoOutput(t *testing.T) {
	t.Parallel()
	start := time.Now()
	result := runClaudeFirstTurnFixture(t, "no_output", ExecOptions{
		Timeout:                time.Minute,
		ClaudeFirstTurnTimeout: time.Second,
	})
	if result.Status != "timeout" {
		t.Fatalf("status = %q, want timeout (error=%q)", result.Status, result.Error)
	}
	if !strings.HasPrefix(result.Error, ClaudeFirstTurnNoOutputMarker+" after 1s") {
		t.Fatalf("error = %q, want it to start with %q", result.Error, ClaudeFirstTurnNoOutputMarker)
	}
	if !strings.Contains(result.Error, "last system event: init") {
		t.Fatalf("error = %q, want the last system event", result.Error)
	}
	if result.SessionID != "sess-first-turn" {
		t.Fatalf("session = %q, want the reported session kept", result.SessionID)
	}
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("took %s, want about the 1s window", elapsed)
	}
}

// The error says how often Claude retried and the last reason it gave.
func TestClaudeExecuteNoOutputReportsAPIRetries(t *testing.T) {
	t.Parallel()
	result := runClaudeFirstTurnFixture(t, "no_output_api_retry", ExecOptions{
		Timeout:                time.Minute,
		ClaudeFirstTurnTimeout: time.Second,
	})
	if result.Status != "timeout" {
		t.Fatalf("status = %q, want timeout (error=%q)", result.Status, result.Error)
	}
	for _, want := range []string{"Claude retried the request 2 time(s)", "last error: 503 server_error", "last system event: api_retry"} {
		if !strings.Contains(result.Error, want) {
			t.Fatalf("error = %q, want %q", result.Error, want)
		}
	}
}

// Claude Code echoing the prompt back is not model output.
func TestClaudeExecuteEchoedPromptIsNotOutput(t *testing.T) {
	t.Parallel()
	result := runClaudeFirstTurnFixture(t, "no_output_echoed_user", ExecOptions{
		Timeout:                time.Minute,
		ClaudeFirstTurnTimeout: time.Second,
	})
	if result.Status != "timeout" || !strings.HasPrefix(result.Error, ClaudeFirstTurnNoOutputMarker) {
		t.Fatalf("status = %q error = %q, want the no-output timeout", result.Status, result.Error)
	}
}

// Once the model has started answering, the window no longer applies: a turn
// that takes longer than it to finish completes normally.
func TestClaudeExecuteOutputStopsFirstTurnTimer(t *testing.T) {
	t.Parallel()
	result := runClaudeFirstTurnFixture(t, "slow_output", ExecOptions{
		Timeout:                time.Minute,
		ClaudeFirstTurnTimeout: time.Second,
	})
	if result.Status != "completed" || result.Output != "done" {
		t.Fatalf("status = %q output = %q error = %q, want completed with the answer", result.Status, result.Output, result.Error)
	}
}

// Zero disables the window: the silent turn runs until the execution timeout.
func TestClaudeExecuteFirstTurnTimeoutDisabled(t *testing.T) {
	t.Parallel()
	result := runClaudeFirstTurnFixture(t, "no_output", ExecOptions{
		Timeout: 2 * time.Second,
	})
	if result.Status != "timeout" || strings.Contains(result.Error, ClaudeFirstTurnNoOutputMarker) {
		t.Fatalf("status = %q error = %q, want the execution timeout", result.Status, result.Error)
	}
}

func TestClaudeAPIRetryReason(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status, kind string
		want         string
	}{
		{`529`, `"overloaded"`, "529 overloaded"},
		{`null`, `"unknown"`, "unknown"},
		{`503`, ``, "503"},
		{``, ``, ""},
		{`"bad"`, `{"x":1}`, ""},
		{`429`, `"  rate_limit  "`, "429 rate_limit"},
	}
	for _, tc := range cases {
		if got := claudeAPIRetryReason(json.RawMessage(tc.status), json.RawMessage(tc.kind)); got != tc.want {
			t.Errorf("claudeAPIRetryReason(%s, %s) = %q, want %q", tc.status, tc.kind, got, tc.want)
		}
	}
}

// An event that arrives just before the timer fires wins.
func TestClaudeFirstTurnWatchOutputBeforeClaim(t *testing.T) {
	t.Parallel()
	w := newClaudeFirstTurnWatch(time.Hour)
	w.observe(claudeSDKMessage{Type: "assistant"})
	if w.claimTimeout() {
		t.Fatal("claimTimeout after output = true, want false")
	}
	var disabled *claudeFirstTurnWatch = newClaudeFirstTurnWatch(0)
	if disabled != nil || disabled.expired() != nil || disabled.claimTimeout() {
		t.Fatal("a zero timeout must disable the watch")
	}
	disabled.observe(claudeSDKMessage{Type: "system"})
	disabled.stop()
}
