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

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestMain intercepts when the test binary is re-executed as a fake
// child process by the agent backend. The fake's behavior is selected via
// CLAUDE_FAKE_MODE; absent that env var, this is a normal `go test` run.
//
// Dispatching here rather than from a Test function is what lets a fake be
// invoked with a real agent CLI's argv: TestMain runs before the testing
// package parses flags, so arguments like `run --format json` never reach it.
func TestMain(m *testing.M) {
	if testutil.RunPiCleanupFixture() {
		os.Exit(0)
	}
	if os.Getenv(codeartsModelHelperEnv) == "1" {
		runFakeCodeArtsModelHelper()
		os.Exit(0)
	}
	if os.Getenv(opencodeStdinHelperEnv) == "1" {
		runFakeOpencodeStdinHelper()
		os.Exit(0)
	}
	// Cursor lifecycle fixtures re-execute this binary with the CLI's real argv.
	if mode := os.Getenv(cursorFakeModeEnv); mode != "" {
		runFakeCursorStream(mode)
		os.Exit(0)
	}
	switch mode := os.Getenv("CLAUDE_FAKE_MODE"); mode {
	case "":
		// Preserve the production relationships while avoiding hundreds of
		// milliseconds of intentional silence in every ACP fixture.
		acpNotificationQuietTime = 100 * time.Millisecond
		hermesNotificationQuietTime = 100 * time.Millisecond
		grokNotificationQuietTime = 100 * time.Millisecond
		zeroclawNotificationQuietTime = 100 * time.Millisecond
		dimNotificationQuietTime = 100 * time.Millisecond
		dimSessionLoadRetryDelay = 200 * time.Millisecond
		collectDrainGrace = 750 * time.Millisecond
		collectSettleGrace = 100 * time.Millisecond
		probeWaitDelay = 500 * time.Millisecond
		// Shortened outright rather than in proportion: no test compares these
		// with another delay. The catalog retry floor now sits below the 75ms
		// initialize retry backoff, the reverse of production.
		openclawResultIdleGrace = 300 * time.Millisecond
		codexCatalogRetryBackoff = 25 * time.Millisecond
		// Fixtures that re-execute this binary inherit this environment. Under
		// -race the runtime sleeps atexit_sleep_ms (1s by default) before every
		// exit, which each of those fake CLIs would otherwise add to its test.
		os.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
		os.Exit(m.Run())
	case "usage_fixture":
		runFakeClaudeUsageFixture()
		os.Exit(0)
	case "pending_control_result":
		runFakeClaudePendingControlResult()
		os.Exit(0)
	case "early_result_before_init":
		runFakeClaudeEarlyResultBeforeInit()
		os.Exit(0)
	case "early_exit_before_init":
		runFakeClaudeEarlyExitBeforeInit()
		os.Exit(0)
	case "post_result_control_request":
		runFakeClaudePostResultControlRequest()
		os.Exit(0)
	case "broken_pipe_after_result":
		runFakeClaudeBrokenPipeAfterResult()
		os.Exit(0)
	case "supplement":
		runFakeClaudeSupplement()
		os.Exit(0)
	case "startup_stdout_burst":
		runFakeClaudeStartupStdoutBurst()
		os.Exit(0)
	case "control_request":
		runFakeClaudeControlRequest()
		os.Exit(0)
	case "background_control_request":
		runFakeClaudeBackgroundControlRequest()
		os.Exit(0)
	case "resume_interrupted_turn":
		runFakeClaudeResumeInterruptedTurn()
		os.Exit(0)
	case "async_launched_tool_result":
		runFakeClaudeAsyncLaunchedToolResult()
		os.Exit(0)
	case "empty_result_no_turn":
		runFakeClaudeEmptyResultNoTurn()
		os.Exit(0)
	case "background_text_tool_result":
		runFakeClaudeBackgroundTextToolResult()
		os.Exit(0)
	case "foreground_prints_background_ack":
		runFakeClaudeForegroundPrintsBackgroundAck()
		os.Exit(0)
	case "hook_blocked_resume":
		runFakeClaudeHookBlockedResume()
		os.Exit(0)
	default:
		fmt.Fprintf(os.Stderr, "unknown CLAUDE_FAKE_MODE: %q\n", mode)
		os.Exit(2)
	}
}

// runFakeClaudeStartupStdoutBurst writes ~256 KiB to stdout BEFORE
// reading any byte from stdin, then reads the first stdin frame and emits a
// stream-json result. Reproduces the stdio deadlock: if the daemon writes
// the prompt to stdin before a stdout reader is running, the child blocks
// writing stdout and the daemon blocks writing stdin — neither side can
// progress until the per-task context times out and the child is killed.
func runFakeClaudeStartupStdoutBurst() {
	line := strings.Repeat("x", 1020)
	bw := bufio.NewWriter(os.Stdout)
	for i := 0; i < 256; i++ {
		if _, err := fmt.Fprintf(bw, `{"type":"log","log":{"level":"info","message":"%s"}}`+"\n", line); err != nil {
			os.Exit(11)
		}
	}
	if err := bw.Flush(); err != nil {
		os.Exit(12)
	}
	if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
		os.Exit(13)
	}
	fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`)
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"session_id":"sess-deadlock","result":"done"}`)
}

func runFakeClaudeControlRequest() {
	reader := bufio.NewReader(os.Stdin)
	if _, err := reader.ReadString('\n'); err != nil {
		fmt.Fprintf(os.Stderr, "read prompt: %v\n", err)
		os.Exit(21)
	}
	fmt.Println(`{"type":"system","session_id":"sess-control"}`)
	fmt.Println(`{"type":"control_request","request_id":"req-42","request":{"subtype":"tool_use","tool_name":"Bash","input":{"command":"pwd"}}}`)

	line, err := reader.ReadString('\n')
	if err != nil {
		fmt.Fprintf(os.Stderr, "read control response: %v\n", err)
		os.Exit(22)
	}
	var resp struct {
		Type     string `json:"type"`
		Response struct {
			RequestID string `json:"request_id"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &resp); err != nil {
		fmt.Fprintf(os.Stderr, "decode control response: %v\n", err)
		os.Exit(23)
	}
	if resp.Type != "control_response" || resp.Response.RequestID != "req-42" {
		fmt.Fprintf(os.Stderr, "unexpected control response: %s\n", line)
		os.Exit(24)
	}
	fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"approved"}]}}`)
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"session_id":"sess-control","result":"done after control"}`)
}

func runFakeClaudeBackgroundControlRequest() {
	reader := bufio.NewReader(os.Stdin)
	if _, err := reader.ReadString('\n'); err != nil {
		fmt.Fprintf(os.Stderr, "read prompt: %v\n", err)
		os.Exit(31)
	}
	fmt.Println(`{"type":"system","session_id":"sess-background-control"}`)
	fmt.Println(`{"type":"control_request","request_id":"req-bg","request":{"subtype":"tool_use","tool_name":"Bash","input":{"command":"sleep 60","run_in_background":true}}}`)

	line, err := reader.ReadString('\n')
	if err != nil {
		fmt.Fprintf(os.Stderr, "read control response: %v\n", err)
		os.Exit(32)
	}
	var resp struct {
		Type     string `json:"type"`
		Response struct {
			RequestID string `json:"request_id"`
			Response  struct {
				UpdatedInput map[string]any `json:"updatedInput"`
			} `json:"response"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &resp); err != nil {
		fmt.Fprintf(os.Stderr, "decode control response: %v\n", err)
		os.Exit(33)
	}
	if resp.Type != "control_response" || resp.Response.RequestID != "req-bg" {
		fmt.Fprintf(os.Stderr, "unexpected control response: %s\n", line)
		os.Exit(34)
	}
	if runInBackground, ok := resp.Response.Response.UpdatedInput["run_in_background"].(bool); !ok || runInBackground {
		fmt.Fprintf(os.Stderr, "expected foreground updatedInput, got: %s\n", line)
		os.Exit(35)
	}

	fmt.Println(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call-bg","content":"foreground completed"}]}}`)
	fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done after foreground rewrite"}]}}`)
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"session_id":"sess-background-control","result":"done after foreground rewrite"}`)
}

func runFakeClaudeAsyncLaunchedToolResult() {
	reader := bufio.NewReader(os.Stdin)
	if _, err := reader.ReadString('\n'); err != nil {
		fmt.Fprintf(os.Stderr, "read prompt: %v\n", err)
		os.Exit(41)
	}
	fmt.Println(`{"type":"system","session_id":"sess-async-launched"}`)
	fmt.Println(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call-async","content":{"status":"async_launched","message":"background task launched"}}]}}`)
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"session_id":"sess-async-launched","result":"parent turn completed early"}`)
}

// runFakeClaudeEmptyResultNoTurn reproduces the GH #11810 shape: a resume
// whose prompt submission died at the UserPromptSubmit hook. The CLI never
// starts a turn — zero assistant events, zero tool uses — then emits a clean
// empty result and exits 0.
func runFakeClaudeEmptyResultNoTurn() {
	reader := bufio.NewReader(os.Stdin)
	if _, err := reader.ReadString('\n'); err != nil {
		fmt.Fprintf(os.Stderr, "read prompt: %v\n", err)
		os.Exit(51)
	}
	fmt.Println(`{"type":"system","session_id":"sess-empty-result"}`)
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"session_id":"sess-empty-result","result":""}`)
}

// runFakeClaudeHookBlockedResume reproduces the non-empty diagnostics variant
// of the same failure: a resume whose prompt submission is rejected by a
// failing UserPromptSubmit hook. The CLI never starts a turn (zero assistant
// events, zero tool uses) but emits a NON-EMPTY diagnostics result —
// "UserPromptSubmit operation blocked by hook" plus prose — and exits 0.
// Reporting completed ships CLI diagnostics as the task's output.
func runFakeClaudeHookBlockedResume() {
	reader := bufio.NewReader(os.Stdin)
	if _, err := reader.ReadString('\n'); err != nil {
		fmt.Fprintf(os.Stderr, "read prompt: %v\n", err)
		os.Exit(81)
	}
	fmt.Println(`{"type":"system","session_id":"sess-hook-blocked"}`)
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"session_id":"sess-hook-blocked","result":"UserPromptSubmit operation blocked by hook: hook command exited with code 2 after printing HOOK_BLOCK_TEST_MARKER to stderr. The queued prompt was not delivered to the model (promptKept=false); no turn was started for this session."}`)
}

// runFakeClaudeBackgroundTextToolResult reproduces the GH #11810 shape under
// CLI 2.1.329: a Bash tool launched with run_in_background:true returns PLAIN
// TEXT (no status:"async_launched" JSON), then the parent turn ends with a
// result before the background task finishes.
func runFakeClaudeBackgroundTextToolResult() {
	reader := bufio.NewReader(os.Stdin)
	if _, err := reader.ReadString('\n'); err != nil {
		fmt.Fprintf(os.Stderr, "read prompt: %v\n", err)
		os.Exit(61)
	}
	fmt.Println(`{"type":"system","session_id":"sess-bg-text"}`)
	fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"call-bg-text","name":"Bash","input":{"command":"sleep 30","run_in_background":true}}]}}`)
	fmt.Println(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call-bg-text","content":"Command running in background with ID: b1abc123. Output is being written to: /tmp/tasks/b1abc123.output. You will be notified when it completes."}]}}`)
	fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"waiting for the background task"}]}}`)
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"session_id":"sess-bg-text","result":"waiting for the background task"}`)
}

// runFakeClaudeForegroundPrintsBackgroundAck reproduces the D1 regression: a
// FOREGROUND Bash call (run_in_background:false) whose command merely PRINTS
// the CLI's launch-ack line. The tool_result text matches the ack, but the
// recorded tool_use intent proves the call was foreground — the run must
// complete with the model's answer, not fail.
func runFakeClaudeForegroundPrintsBackgroundAck() {
	reader := bufio.NewReader(os.Stdin)
	if _, err := reader.ReadString('\n'); err != nil {
		fmt.Fprintf(os.Stderr, "read prompt: %v\n", err)
		os.Exit(71)
	}
	fmt.Println(`{"type":"system","session_id":"sess-fg-echo"}`)
	fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"call-fg-echo","name":"Bash","input":{"command":"printf 'Command running in background with ID: documentation-example'","run_in_background":false}}]}}`)
	fmt.Println(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call-fg-echo","content":"Command running in background with ID: documentation-example"}]}}`)
	fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"FG_ECHO_REPLY_OK"}]}}`)
	fmt.Println(`{"type":"result","subtype":"success","is_error":false,"session_id":"sess-fg-echo","result":"FG_ECHO_REPLY_OK"}`)
}

// TestClaudeExecuteFailsEmptyResultWithoutTurn pins the GH #11810 fix:
// a result event the model never earned — zero assistant events, zero tool
// uses, empty result text, exit 0 — must NOT report completed. On a resume
// whose prompt died at the UserPromptSubmit hook this shape previously
// completed silently, and the user's message was never seen by the model.
// The failure must carry a clue naming the dropped prompt.
func TestClaudeExecuteFailsEmptyResultWithoutTurn(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	backend, err := New("claude", Config{
		ExecutablePath: self,
		Env:            map[string]string{"CLAUDE_FAKE_MODE": "empty_result_no_turn", "IS_SANDBOX": "1"},
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}

	const prompt = "有结论了吗 — the user is asking whether the research finished"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, prompt, ExecOptions{Timeout: 8 * time.Second})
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
		if result.Status != "failed" {
			t.Fatalf("expected status=failed for a result the turn never started, got %q (output=%q, error=%q)", result.Status, result.Output, result.Error)
		}
		if result.Output != "" {
			t.Fatalf("expected empty output for a failed run, got %q", result.Output)
		}
		if !strings.Contains(result.Error, "without the model ever starting a turn") {
			t.Fatalf("expected the error to name the never-started turn, got %q", result.Error)
		}
		if !strings.Contains(result.Error, "有结论了吗") {
			t.Fatalf("expected the error to carry the dropped-prompt clue, got %q", result.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for result — claude backend did not finish the empty-result run")
	}
}

// TestClaudeExecuteFailsHookBlockedResume pins the non-empty diagnostics
// variant: a resume whose UserPromptSubmit hook rejected the prompt ends with
// a full diagnostics result and zero model activity. The result text is CLI
// diagnostics, not a model answer — reporting completed shipped those
// diagnostics as the task's output (output must clear and the failure must
// carry both the diagnostics and the dropped prompt as clues).
func TestClaudeExecuteFailsHookBlockedResume(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	backend, err := New("claude", Config{
		ExecutablePath: self,
		Env:            map[string]string{"CLAUDE_FAKE_MODE": "hook_blocked_resume", "IS_SANDBOX": "1"},
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}

	const prompt = "有结论了吗 — asking whether the research finished"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, prompt, ExecOptions{Timeout: 8 * time.Second})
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
		if result.Status != "failed" {
			t.Fatalf("expected status=failed for a hook-blocked resume, got %q (output=%q)", result.Status, result.Output)
		}
		if result.Output != "" {
			t.Fatalf("CLI diagnostics must not ship as the output of a failed run, got %q", result.Output)
		}
		if !strings.Contains(result.Error, "UserPromptSubmit operation blocked by hook") {
			t.Fatalf("expected the CLI diagnostics in the error, got %q", result.Error)
		}
		if !strings.Contains(result.Error, "有结论了吗") {
			t.Fatalf("expected the dropped-prompt clue in the error, got %q", result.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for result — claude backend did not finish the hook-blocked run")
	}
}

// TestClaudeExecuteFailsPlainTextBackgroundLaunch pins the GH #11810 fix:
// under CLI 2.1.329 a launched background task returns plain text, so the
// legacy status:"async_launched" guard never fired and a turn that abandoned
// the task parked the process and reported the waiting announcement as a
// completed result. The text launch ack must trip the async guard: no park,
// status failed, and no fabricated output.
func TestClaudeExecuteFailsPlainTextBackgroundLaunch(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	backend, err := New("claude", Config{
		ExecutablePath: self,
		Env:            map[string]string{"CLAUDE_FAKE_MODE": "background_text_tool_result", "IS_SANDBOX": "1"},
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, "poll the task in the background", ExecOptions{Timeout: 8 * time.Second})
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
		if result.Status != "failed" {
			t.Fatalf("expected status=failed for an abandoned background task, got %q (output=%q, error=%q)", result.Status, result.Output, result.Error)
		}
		if result.Output != "" {
			t.Fatalf("expected empty output for a failed run, got %q", result.Output)
		}
		if !strings.Contains(result.Error, "background task(s) whose results it never read") {
			t.Fatalf("expected the unread-background-task guard in the error, got %q", result.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for result — claude backend did not finish the background-launch run")
	}
}

// TestClaudeExecuteCompletesWhenForegroundToolPrintsBackgroundAck pins the
// D1 regression: a foreground Bash call whose OUTPUT merely echoes the CLI's
// launch-ack line must complete with the model's answer. The recorded
// tool_use intent (run_in_background:false, tool Bash) is positive evidence
// no task went background; text matching alone is not the verdict.
func TestClaudeExecuteCompletesWhenForegroundToolPrintsBackgroundAck(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	backend, err := New("claude", Config{
		ExecutablePath: self,
		Env:            map[string]string{"CLAUDE_FAKE_MODE": "foreground_prints_background_ack", "IS_SANDBOX": "1"},
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, "quote the docs example", ExecOptions{Timeout: 8 * time.Second})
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
		if result.Status != "completed" {
			t.Fatalf("expected status=completed for a foreground echo of the ack line, got %q (error=%q)", result.Status, result.Error)
		}
		if result.Output != "FG_ECHO_REPLY_OK" {
			t.Fatalf("expected the model's answer to survive, got %q", result.Output)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for result — claude backend did not finish the foreground-echo run")
	}
}

// TestClaudeExecuteDoesNotDeadlockOnStartupStdoutBurst verifies that the
// claude backend drains stdout concurrently with writing the prompt to
// stdin. The buggy path serialises the two: writeClaudeInput runs before
// the reader goroutine starts, so a child that emits startup output
// before its first stdin read deadlocks both directions. Field evidence
// in the daemon log shows tasks failing exactly at the 2 h per-task
// timeout with "write |1: The pipe has been ended.", produced when
// runCtx fires, the child is killed, and the blocked stdin Write
// finally unwinds.
//
// The fake child writes 256 KiB to stdout then 128 KiB of prompt is
// pushed at stdin — both well past any plausible OS pipe buffer
// (Linux ~64 KiB, Windows 4-64 KiB) — so a regression here hangs until
// the test deadline rather than passing slowly.
func TestClaudeExecuteDoesNotDeadlockOnStartupStdoutBurst(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	backend, err := New("claude", Config{
		ExecutablePath: self,
		Env:            map[string]string{"CLAUDE_FAKE_MODE": "startup_stdout_burst", "IS_SANDBOX": "1"},
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}

	// 128 KiB prompt forces writeClaudeInput to block until the child
	// drains stdin, which the buggy code cannot reach because the reader
	// goroutine hasn't started yet.
	prompt := strings.Repeat("p", 128*1024)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, prompt, ExecOptions{Timeout: 20 * time.Second})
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
		if result.Status != "completed" {
			t.Fatalf("expected status=completed, got %q (error=%q)", result.Status, result.Error)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("timeout waiting for result — claude backend is deadlocked on writeClaudeInput because stdout is not being drained concurrently")
	}
}

func TestClaudeExecuteRespondsToControlRequest(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	backend, err := New("claude", Config{
		ExecutablePath: self,
		Env:            map[string]string{"CLAUDE_FAKE_MODE": "control_request", "IS_SANDBOX": "1"},
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, "run a command", ExecOptions{Timeout: 8 * time.Second})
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
		if result.Status != "completed" {
			t.Fatalf("expected status=completed, got %q (error=%q)", result.Status, result.Error)
		}
		if result.Output != "done after control" {
			t.Fatalf("expected result output from fake claude, got %q", result.Output)
		}
		if result.SessionID != "sess-control" {
			t.Fatalf("expected session id sess-control, got %q", result.SessionID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for result — claude backend did not answer control_request")
	}
}

func TestClaudeExecuteForcesBackgroundControlRequestForeground(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	backend, err := New("claude", Config{
		ExecutablePath: self,
		Env:            map[string]string{"CLAUDE_FAKE_MODE": "background_control_request", "IS_SANDBOX": "1"},
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, "run a background command", ExecOptions{Timeout: 8 * time.Second})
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
		if result.Status != "completed" {
			t.Fatalf("expected status=completed, got %q (error=%q)", result.Status, result.Error)
		}
		if result.Output != "done after foreground rewrite" {
			t.Fatalf("expected foreground rewrite result, got %q", result.Output)
		}
		if result.SessionID != "sess-background-control" {
			t.Fatalf("expected session id sess-background-control, got %q", result.SessionID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for result — claude backend did not foreground background control_request")
	}
}

func TestClaudeExecuteFailsLoudlyOnAsyncLaunchedToolResult(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	backend, err := New("claude", Config{
		ExecutablePath: self,
		Env:            map[string]string{"CLAUDE_FAKE_MODE": "async_launched_tool_result", "IS_SANDBOX": "1"},
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, "launch async work", ExecOptions{Timeout: 8 * time.Second})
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
		if result.Status != "failed" {
			t.Fatalf("expected status=failed, got %q (error=%q)", result.Status, result.Error)
		}
		if !strings.Contains(result.Error, "background task(s) whose results it never read") {
			t.Fatalf("expected unread background task error, got %q", result.Error)
		}
		if result.SessionID != "sess-async-launched" {
			t.Fatalf("expected session id sess-async-launched, got %q", result.SessionID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for result — claude backend did not fail async_launched tool result")
	}
}
