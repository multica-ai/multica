package agent

import (
	"runtime"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// TestCodexRoutingTimeoutRetriesOnlyBeforeTools replays the notifications the
// Codex app-server sends when workspace routing times out: its own reconnects,
// a terminal error, then a failed turn/completed carrying the same message.
func TestCodexRoutingTimeoutRetriesOnlyBeforeTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	const (
		timeout   = "workspace routing discovery timed out"
		compact   = "Error running remote compact task: " + timeout
		handshake = `read -r line
echo '{"jsonrpc":"2.0","id":1,"result":{}}'
read -r line
read -r line
echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thread"}}}'
read -r line
echo '{"jsonrpc":"2.0","id":3,"result":{"turn":{"id":"turn"}}}'
echo '{"method":"turn/started","params":{"threadId":"thread","turn":{"id":"turn"}}}'
echo '{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"type":"userMessage","id":"input"}}}'
`
		reconnect = `echo '{"method":"error","params":{"threadId":"thread","turnId":"turn","willRetry":true,"error":{"message":"Reconnecting... 5/5","codexErrorInfo":"other","additionalDetails":"` + timeout + `"}}}'
`
	)
	item := func(method, body string) string {
		return `echo '{"method":"item/` + method + `","params":{"threadId":"thread","turnId":"turn","item":{` + body + `}}}'` + "\n"
	}
	terminalError := func(message string) string {
		return `echo '{"method":"error","params":{"threadId":"thread","turnId":"turn","willRetry":false,"error":{"message":"` + message + `","codexErrorInfo":"other"}}}'` + "\n"
	}
	failed := func(message string) string {
		return terminalError(message) +
			`echo '{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","items":[],"status":"failed","error":{"message":"` + message + `","codexErrorInfo":"other"}}}}'` + "\n"
	}

	for _, tc := range []struct {
		name, events, codexError string
		retryable                bool
	}{
		{"sampling", reconnect + failed(timeout), timeout, true},
		{"remote compaction", item("started", `"type":"contextCompaction","id":"compact"`) + reconnect + failed(compact), compact, true},
		{"after reasoning and text", item("completed", `"type":"reasoning","id":"r"`) +
			item("completed", `"type":"agentMessage","id":"m","text":"Let me check."`) + failed(timeout), timeout, true},
		{"after a finished command", item("started", `"type":"commandExecution","id":"cmd","command":"true"`) +
			item("completed", `"type":"commandExecution","id":"cmd","command":"true","status":"completed"`) + reconnect + failed(timeout), timeout, false},
		{"compaction after a tool", item("completed", `"type":"mcpToolCall","id":"mcp","server":"s","tool":"t","status":"completed"`) + failed(compact), compact, false},
		{"after a subagent started", item("completed", `"type":"subAgentActivity","id":"sub","kind":"started"`) + failed(timeout), timeout, false},
		{"another turn error", reconnect + failed("unexpected reply"), "unexpected reply", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakePath := writeFakeCodexAppServer(t, handshake+tc.events)
			result := executeFakeCodex(t, fakePath, ExecOptions{Timeout: 5 * time.Second})

			wantError, wantReason := tc.codexError, taskfailure.ReasonAgentUnknown
			if tc.retryable {
				wantError = taskfailure.CodexRoutingFailurePrefix + ": " + tc.codexError
				wantReason = taskfailure.ReasonAgentProviderNetwork
			}
			if result.Status != "failed" || result.Error != wantError {
				t.Fatalf("result = %q %q, want failed %q", result.Status, result.Error, wantError)
			}
			if got := taskfailure.Classify(result.Error); got != wantReason {
				t.Fatalf("failure reason = %q, want %q", got, wantReason)
			}
			if result.SessionID != "thread" {
				t.Fatalf("session = %q, want the thread kept for the retry", result.SessionID)
			}
		})
	}

	// Codex can stall instead of ending the turn. The watchdog owns that
	// failure and restarts on a fresh session, whatever the last reconnect said.
	t.Run("watchdog keeps its own failure", func(t *testing.T) {
		fakePath := writeFakeCodexAppServer(t, handshake+reconnect+"while read -r line; do :; done\n")
		result := executeFakeCodex(t, fakePath, ExecOptions{Timeout: 8 * time.Second, SemanticInactivityTimeout: 300 * time.Millisecond, FirstTurnNoProgressTimeout: 5 * time.Second})
		if result.Status != "timeout" || taskfailure.Classify(result.Error) == taskfailure.ReasonAgentProviderNetwork {
			t.Fatalf("result = %q %q, want the watchdog timeout", result.Status, result.Error)
		}
	})
}
