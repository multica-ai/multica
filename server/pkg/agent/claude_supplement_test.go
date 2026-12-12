package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func (s *claudeSupplementSession) handleHook(msg claudeSDKMessage, w io.Writer) (bool, error) {
	reply, handled := s.prepareHook(msg)
	if !handled {
		return false, nil
	}
	return true, reply(w)
}

func claudeSupplementHook(event, agentID string) claudeSDKMessage {
	request, _ := json.Marshal(map[string]any{
		"subtype": "hook_callback", "callback_id": "multica-supplement-" + event,
		"input": map[string]any{"hook_event_name": event, "agent_id": agentID},
	})
	return claudeSDKMessage{Type: "control_request", RequestID: "hook-request", Request: request}
}

func activeClaudeSupplementSession(t *testing.T) *claudeSupplementSession {
	t.Helper()
	s := newClaudeSupplementSession(t.Context())
	if s.ready() {
		t.Fatal("supplements ready before provider hook")
	}
	if _, err := s.handleHook(claudeSupplementHook("UserPromptSubmit", ""), io.Discard); err != nil {
		t.Fatal(err)
	}
	if !s.ready() {
		t.Fatal("provider hook did not enable supplements")
	}
	t.Cleanup(s.end)
	return s
}

func queueClaudeSupplement(t *testing.T, s *claudeSupplementSession, ctx context.Context, text string, count int) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.supplement(ctx, text) }()
	deadline := time.After(3 * time.Second)
	for {
		s.mu.Lock()
		queued := len(s.pending)
		s.mu.Unlock()
		if queued == count {
			return done
		}
		select {
		case err := <-done:
			t.Fatalf("supplement returned before provider accepted it: %v", err)
		case <-deadline:
			t.Fatal("supplement was not queued")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestClaudeSupplementDeliveredAtProviderBoundary(t *testing.T) {
	for _, event := range claudeSupplementEvents {
		t.Run(event, func(t *testing.T) {
			s := activeClaudeSupplementSession(t)
			first := queueClaudeSupplement(t, s, t.Context(), "Keep the original goal; add A.", 1)
			second := queueClaudeSupplement(t, s, t.Context(), "Also add B.", 2)
			select {
			case <-first:
				t.Fatal("local queueing must not acknowledge delivery")
			default:
			}
			var wire bytes.Buffer
			if handled, err := s.handleHook(claudeSupplementHook(event, ""), &wire); !handled || err != nil {
				t.Fatalf("hook: handled=%v err=%v", handled, err)
			}
			for _, done := range []<-chan error{first, second} {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			var frame struct {
				Type     string `json:"type"`
				Response struct {
					RequestID string `json:"request_id"`
					Response  struct {
						Decision string `json:"decision"`
						Reason   string `json:"reason"`
						Hook     struct {
							Context string `json:"additionalContext"`
						} `json:"hookSpecificOutput"`
					} `json:"response"`
				} `json:"response"`
			}
			if err := json.Unmarshal(wire.Bytes(), &frame); err != nil {
				t.Fatal(err)
			}
			if frame.Type != "control_response" || frame.Response.RequestID != "hook-request" {
				t.Fatalf("must reply to the provider hook, not send a new prompt: %s", wire.Bytes())
			}
			text := frame.Response.Response.Hook.Context
			if event == "Stop" {
				if frame.Response.Response.Decision != "block" {
					t.Fatal("pending input must keep the current loop running")
				}
				text = frame.Response.Response.Reason
			}
			if text != "Keep the original goal; add A.\n\nAlso add B." {
				t.Fatalf("delivered instructions = %q", text)
			}
			if !s.ready() {
				t.Fatal("delivery must allow subsequent supplements")
			}
		})
	}
}

func TestClaudeSupplementRejectsAfterStopAndEnd(t *testing.T) {
	s := activeClaudeSupplementSession(t)
	_, _ = s.handleHook(claudeSupplementHook("Stop", ""), io.Discard)
	if s.ready() {
		t.Fatal("empty Stop must close admission before result arrives")
	}
	if err := s.supplement(t.Context(), "too late"); err == nil {
		t.Fatal("supplement accepted after Stop")
	}
	s.end()
	_, _ = s.handleHook(claudeSupplementHook("PreToolUse", ""), io.Discard)
	if s.ready() {
		t.Fatal("late events reopened a completed run")
	}
}

func TestClaudeSupplementRacingStopNeverStartsAnotherTurn(t *testing.T) {
	for i := 0; i < 100; i++ {
		s := activeClaudeSupplementSession(t)
		start := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			<-start
			done <- s.supplement(t.Context(), "racing input")
		}()
		var wire bytes.Buffer
		close(start)
		_, err := s.handleHook(claudeSupplementHook("Stop", ""), &wire)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if strings.Contains(wire.String(), "racing input") {
				if err != nil || !strings.Contains(wire.String(), `"decision":"block"`) {
					t.Fatalf("accepted input must continue this loop: err=%v response=%s", err, wire.Bytes())
				}
			} else if !errors.Is(err, context.Canceled) {
				t.Fatalf("Stop won but input was not rejected: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("Stop left supplement waiting")
		}
		s.end()
	}
}

func TestClaudeSupplementDoesNotReachSubagent(t *testing.T) {
	s := activeClaudeSupplementSession(t)
	done := queueClaudeSupplement(t, s, t.Context(), "main task only", 1)
	for _, event := range []string{"PreToolUse", "Stop"} {
		var wire bytes.Buffer
		_, _ = s.handleHook(claudeSupplementHook(event, "child-agent"), &wire)
		if strings.Contains(wire.String(), "main task only") {
			t.Fatal("subagent consumed main task supplement")
		}
	}
	select {
	case <-done:
		t.Fatal("subagent acknowledged main task supplement")
	default:
	}
	if !s.ready() {
		t.Fatal("subagent Stop closed the main run")
	}
	_, _ = s.handleHook(claudeSupplementHook("Stop", ""), io.Discard)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestClaudeSupplementCancellationCannotDeliverLater(t *testing.T) {
	s := activeClaudeSupplementSession(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := queueClaudeSupplement(t, s, ctx, "cancelled input", 1)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	var wire bytes.Buffer
	_, _ = s.handleHook(claudeSupplementHook("Stop", ""), &wire)
	if strings.Contains(wire.String(), "cancelled input") || strings.Contains(wire.String(), "block") {
		t.Fatalf("cancelled input was delivered: %s", wire.Bytes())
	}
}

func TestClaudeSupplementRunEndReleasesPending(t *testing.T) {
	s := activeClaudeSupplementSession(t)
	done := queueClaudeSupplement(t, s, t.Context(), "pending input", 1)
	s.end()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("run end: %v", err)
	}
}

type failedClaudeInput struct{}

func (failedClaudeInput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestClaudeSupplementWriteFailureIsNotDelivery(t *testing.T) {
	s := activeClaudeSupplementSession(t)
	done := queueClaudeSupplement(t, s, t.Context(), "input", 1)
	_, err := s.handleHook(claudeSupplementHook("PostToolUse", ""), failedClaudeInput{})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write: %v", err)
	}
	if err := <-done; !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("delivery: %v", err)
	}
}

// This fake CLI implements the official SDK initialize/hook_callback exchange.
// It accepts exactly one user prompt; every later input must reply to a hook.
func runFakeClaudeSupplement() {
	reader := bufio.NewReader(os.Stdin)
	read := func() map[string]any {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(10)
		}
		var frame map[string]any
		if json.Unmarshal(line, &frame) != nil {
			os.Exit(11)
		}
		return frame
	}
	if delay := os.Getenv("CLAUDE_SUPPLEMENT_INIT_DELAY"); delay != "" {
		d, err := time.ParseDuration(delay)
		if err != nil {
			os.Exit(20)
		}
		time.Sleep(d)
	}
	init := read()
	if init["type"] != "control_request" {
		os.Exit(12)
	}
	request := init["request"].(map[string]any)
	hooks := request["hooks"].(map[string]any)
	for _, event := range []string{"UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure", "Stop"} {
		if hooks[event] == nil {
			os.Exit(13)
		}
	}
	if failure := os.Getenv("CLAUDE_SUPPLEMENT_INIT_FAILURE"); failure != "" {
		if failure == "reject" {
			_ = writeClaudeFrame(os.Stdout, map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "error", "request_id": init["request_id"], "error": "hooks unsupported",
			}})
		}
		// Unsupported hooks disable supplements, but the original goal still runs.
		if prompt := read(); prompt["type"] != "user" {
			os.Exit(19)
		}
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"original goal completed"}]}}`)
		fmt.Println(`{"type":"result","subtype":"success","result":"original goal completed"}`)
		if _, err := reader.ReadBytes('\n'); err != io.EOF {
			os.Exit(19)
		}
		return
	}
	_ = writeClaudeFrame(os.Stdout, map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": init["request_id"], "response": map[string]any{}}})
	prompt := read()
	if prompt["type"] != "user" {
		os.Exit(14)
	}
	hook := func(event string) map[string]any {
		_ = json.NewEncoder(os.Stdout).Encode(claudeSupplementHook(event, ""))
		if event == "PostToolUse" {
			// Fill stdout before reading a hook reply larger than stdin's pipe
			// buffer. A synchronous reply on the stdout reader deadlocks here.
			for range 8 {
				_ = writeClaudeFrame(os.Stdout, map[string]any{"type": "system", "subtype": "backpressure", "padding": strings.Repeat("x", 32*1024)})
			}
		}
		frame := read()
		if frame["type"] != "control_response" {
			os.Exit(15)
		}
		return frame["response"].(map[string]any)["response"].(map[string]any)
	}
	hook("UserPromptSubmit")
	fmt.Println(`{"type":"system","subtype":"init","session_id":"claude-supplement"}`)
	for {
		out := hook("PostToolUse")
		if specific, ok := out["hookSpecificOutput"].(map[string]any); ok {
			if specific["additionalContext"] != strings.Repeat("context ", 8192) {
				os.Exit(16)
			}
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if out := hook("Stop"); len(out) != 0 {
		os.Exit(17)
	}
	fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"original goal and tests completed"}]}}`)
	fmt.Println(`{"type":"result","subtype":"success","session_id":"claude-supplement","result":"original goal and tests completed"}`)
	if _, err := reader.ReadBytes('\n'); err != io.EOF {
		os.Exit(18)
	}
}

func TestClaudeSupplementExecuteUsesSamePromptUnderBackpressure(t *testing.T) {
	t.Run("immediate initialization", func(t *testing.T) { testClaudeSupplementExecute(t, "", 0) })
	t.Run("slow default initialization", func(t *testing.T) { testClaudeSupplementExecute(t, "3.2s", 0) })
	t.Run("configured initialization budget", func(t *testing.T) { testClaudeSupplementExecute(t, "3.2s", 5*time.Second) })
}

func testClaudeSupplementExecute(t *testing.T, delay string, handshakeTimeout time.Duration) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b := &claudeBackend{cfg: Config{ExecutablePath: self, Logger: slog.Default(), Env: map[string]string{"CLAUDE_FAKE_MODE": "supplement", "CLAUDE_SUPPLEMENT_INIT_DELAY": delay, "IS_SANDBOX": "1"}}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	session, err := b.Execute(ctx, "original goal", ExecOptions{EnableTaskSupplement: true, HandshakeTimeout: handshakeTimeout})
	if err != nil {
		t.Fatal(err)
	}
	if session.Supplement == nil || session.SupplementReady == nil {
		t.Fatal("Claude supplement interface missing")
	}
	for !session.SupplementReady() {
		select {
		case result := <-session.Result:
			t.Fatalf("ended before ready: %+v", result)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	if err := session.Supplement(ctx, strings.Repeat("context ", 8192)); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-session.Result:
		if result.Status != "completed" || result.Output != "original goal and tests completed" {
			t.Fatalf("result: %+v", result)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if session.SupplementReady() {
		t.Fatal("completed process still accepts supplements")
	}
	if err := session.Supplement(ctx, "late input"); err == nil {
		t.Fatal("late input accepted")
	}
}

func TestClaudeSupplementInitializeFailure(t *testing.T) {
	for _, failure := range []string{"reject", "timeout"} {
		t.Run(failure, func(t *testing.T) {
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			b := &claudeBackend{cfg: Config{ExecutablePath: self, Logger: slog.Default(), Env: map[string]string{
				"CLAUDE_FAKE_MODE": "supplement", "CLAUDE_SUPPLEMENT_INIT_FAILURE": failure, "IS_SANDBOX": "1",
			}}}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			session, err := b.Execute(ctx, "original goal", ExecOptions{EnableTaskSupplement: true, HandshakeTimeout: 50 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case result := <-session.Result:
				if result.Status != "completed" || result.Output != "original goal completed" {
					t.Fatalf("handshake failure must preserve ordinary execution: %+v", result)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if session.SupplementReady() {
				t.Fatal("failed handshake enabled supplements")
			}
		})
	}
}

// The oversized request IDs force replies to exceed the pipe capacity. The
// child keeps writing stdout before reading replies, exercising both pipes.
func runFakeClaudePendingControlResult() {
	reader := bufio.NewReader(os.Stdin)
	if _, err := reader.ReadBytes('\n'); err != nil {
		os.Exit(21)
	}
	fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"multica-supplement-initialize"}}`)
	if _, err := reader.ReadBytes('\n'); err != nil {
		os.Exit(22)
	}
	ids := []string{strings.Repeat("a", 1024*1024), strings.Repeat("b", 1024*1024)}
	for _, id := range ids {
		hook := claudeSupplementHook("UserPromptSubmit", "")
		hook.RequestID = id
		if err := json.NewEncoder(os.Stdout).Encode(hook); err != nil {
			os.Exit(23)
		}
	}
	fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`)
	fmt.Println(`{"type":"result","subtype":"success","result":"done"}`)
	for i := 0; i < 128; i++ {
		fmt.Printf(`{"type":"log","log":{"level":"info","message":"%s"}}`+"\n", strings.Repeat("x", 4096))
	}
	fmt.Println(`{"type":"log","log":{"level":"info","message":"release replies"}}`)
	for {
		if _, err := os.Stat(os.Getenv("CLAUDE_REPLY_GATE")); err == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	for range ids {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			fmt.Fprintf(os.Stderr, "read control reply: %v\n", err)
			os.Exit(24)
		}
		var frame struct {
			Type     string `json:"type"`
			Response struct {
				RequestID string `json:"request_id"`
			} `json:"response"`
		}
		if json.Unmarshal(line, &frame) != nil || frame.Type != "control_response" {
			os.Exit(25)
		}
		found := false
		for i, id := range ids {
			if id != "" && frame.Response.RequestID == id {
				ids[i] = ""
				found = true
				break
			}
		}
		if !found {
			os.Exit(26)
		}
	}
	if _, err := reader.ReadBytes('\n'); err != io.EOF {
		os.Exit(27)
	}
}

func TestClaudeResultDrainsPendingControlReplies(t *testing.T) {
	for _, cancelRun := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", cancelRun), func(t *testing.T) {
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			gate := filepath.Join(t.TempDir(), "read-replies")
			b := &claudeBackend{cfg: Config{ExecutablePath: self, Logger: slog.Default(), Env: map[string]string{
				"CLAUDE_FAKE_MODE": "pending_control_result", "CLAUDE_REPLY_GATE": gate, "IS_SANDBOX": "1",
			}}}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			session, err := b.Execute(ctx, "test prompt", ExecOptions{EnableTaskSupplement: true})
			if err != nil {
				t.Fatal(err)
			}
			// The marker proves the reader processed the result and drained the burst
			// while the child still has not read any control reply.
			released := false
			for msg := range session.Messages {
				if msg.Content != "release replies" {
					continue
				}
				released = true
				if session.SupplementReady() {
					t.Error("result must close supplement admission")
				}
				if cancelRun {
					cancel()
				} else if err := os.WriteFile(gate, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			result := <-session.Result
			if !released {
				t.Fatalf("stdout did not drain past result: %+v", result)
			}
			want := "completed"
			if cancelRun {
				want = "aborted"
			}
			if result.Status != want {
				t.Fatalf("status = %s, want %s: %+v", result.Status, want, result)
			}
			if !cancelRun && result.Output != "done" {
				t.Fatalf("output = %q", result.Output)
			}
		})
	}
}

// claudeBackgroundGuardHook builds a PreToolUse hook_callback with the given
// tool input, the shape Claude Code 2.1.329 sends under bypassPermissions.
func claudeBackgroundGuardHook(tool string, toolInput map[string]any) claudeSDKMessage {
	request, _ := json.Marshal(map[string]any{
		"subtype":     "hook_callback",
		"callback_id": "multica-supplement-PreToolUse",
		"input": map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       tool,
			"tool_input":      toolInput,
		},
	})
	return claudeSDKMessage{Type: "control_request", RequestID: "req-guard", Request: request}
}

// The PreToolUse background guard is the structural defence for
// bypassPermissions (GH #11810): run_in_background never reaches the permission
// channel there, but PreToolUse callbacks still arrive, so the daemon denies
// the launch before it starts. Verified against the real CLI: the deny reason
// becomes the tool result and the model retries in the foreground.
func TestClaudeTurnDeniesBackgroundToolViaPreToolUseHook(t *testing.T) {
	t.Parallel()

	var written bytes.Buffer
	turn := &claudeTurn{
		backend:       &claudeBackend{cfg: Config{Logger: slog.Default()}},
		proc:          &claudeProcess{inputWriter: &claudeInputWriter{w: &written}},
		controlErrors: make(chan error, 1),
		cancel:        func() {},
	}

	turn.handleMessage(claudeBackgroundGuardHook("Bash", map[string]any{
		"command": "sleep 60", "run_in_background": true,
	}))
	turn.controlWrites.Wait()

	var resp map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(written.Bytes()), &resp); err != nil {
		t.Fatalf("unmarshal reply: %v", err)
	}
	respInner := resp["response"].(map[string]any)
	if respInner["request_id"] != "req-guard" {
		t.Fatalf("expected request_id req-guard, got %v", respInner["request_id"])
	}
	inner := respInner["response"].(map[string]any)
	hookOut := inner["hookSpecificOutput"].(map[string]any)
	if hookOut["permissionDecision"] != "deny" {
		t.Fatalf("expected permissionDecision deny, got %v", hookOut["permissionDecision"])
	}
	if hookOut["hookEventName"] != "PreToolUse" {
		t.Fatalf("expected hookEventName PreToolUse, got %v", hookOut["hookEventName"])
	}
}

// A foreground tool call must pass the guard untouched — the reply stays the
// empty hook response (allow, no context), never a deny.
func TestClaudeTurnAllowsForegroundToolViaPreToolUseHook(t *testing.T) {
	t.Parallel()

	var written bytes.Buffer
	turn := &claudeTurn{
		backend:       &claudeBackend{cfg: Config{Logger: slog.Default()}},
		proc:          &claudeProcess{inputWriter: &claudeInputWriter{w: &written}},
		controlErrors: make(chan error, 1),
		cancel:        func() {},
	}

	turn.handleMessage(claudeBackgroundGuardHook("Bash", map[string]any{
		"command": "sleep 60", "run_in_background": false,
	}))
	turn.controlWrites.Wait()

	var resp map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(written.Bytes()), &resp); err != nil {
		t.Fatalf("unmarshal reply: %v", err)
	}
	inner := resp["response"].(map[string]any)["response"].(map[string]any)
	if _, blocked := inner["hookSpecificOutput"]; blocked {
		t.Fatalf("foreground call must not be denied, got %v", inner)
	}
	if behavior, ok := inner["behavior"]; ok {
		t.Fatalf("hook callback must not get a permission-shaped reply, got behavior=%v", behavior)
	}
}

// A hook callback with no supplement session still needs a HOOK-shaped reply.
// Previously it fell through to handleControlRequest and got a permission
// payload, which the CLI reads as an invalid hook response and waits out its
// callback timeout on.
func TestClaudeTurnAnswersHookCallbackWithoutSupplementSession(t *testing.T) {
	t.Parallel()

	var written bytes.Buffer
	turn := &claudeTurn{
		backend:       &claudeBackend{cfg: Config{Logger: slog.Default()}},
		proc:          &claudeProcess{inputWriter: &claudeInputWriter{w: &written}},
		controlErrors: make(chan error, 1),
		cancel:        func() {},
	}

	turn.handleMessage(claudeSupplementHook("UserPromptSubmit", ""))
	turn.controlWrites.Wait()

	var resp map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(written.Bytes()), &resp); err != nil {
		t.Fatalf("unmarshal reply: %v", err)
	}
	respInner := resp["response"].(map[string]any)
	inner := respInner["response"].(map[string]any)
	if _, isPermission := inner["behavior"]; isPermission {
		t.Fatalf("hook callback answered with a permission payload: %v", inner)
	}
	if _, isHook := inner["hookSpecificOutput"]; isHook {
		t.Fatalf("empty hook reply should carry no context, got %v", inner)
	}
}

// orphanReplyBuffer lets a test read what the orphan-hook reply goroutine
// wrote without racing it — the reply is intentionally fire-and-forget, so
// the test polls until the write lands.
type orphanReplyBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *orphanReplyBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *orphanReplyBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

func (b *orphanReplyBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}

// After the turn ended (process parked), a hook callback aimed at the dead
// turn must be answered immediately with an explicit block — never left for
// the CLI's 30-second callback timeout to drop silently (observed twice in
// production).
func TestClaudeProcessBlocksOrphanUserPromptSubmitHook(t *testing.T) {
	t.Parallel()

	var written orphanReplyBuffer
	proc := &claudeProcess{
		inputWriter: &claudeInputWriter{w: &written},
		logger:      slog.Default(),
	}
	proc.setActiveTurn(nil)

	proc.dispatchMessage(claudeSupplementHook("UserPromptSubmit", ""))

	deadline := time.After(3 * time.Second)
	for written.Len() == 0 {
		select {
		case <-deadline:
			t.Fatal("orphan hook callback was never answered")
		case <-time.After(time.Millisecond):
		}
	}
	var resp map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(written.Bytes()), &resp); err != nil {
		t.Fatalf("unmarshal reply: %v", err)
	}
	inner := resp["response"].(map[string]any)["response"].(map[string]any)
	if inner["decision"] != "block" {
		t.Fatalf("expected decision block for an orphan prompt, got %v", inner)
	}
}

// Non-prompt orphan hooks (PreToolUse from a subagent, Stop, …) get the empty
// allow response so the CLI proceeds without hanging or losing the session.
func TestClaudeProcessAnswersOrphanOtherHooksWithEmptyReply(t *testing.T) {
	t.Parallel()

	var written orphanReplyBuffer
	proc := &claudeProcess{
		inputWriter: &claudeInputWriter{w: &written},
		logger:      slog.Default(),
	}

	proc.dispatchMessage(claudeSupplementHook("PreToolUse", ""))

	deadline := time.After(3 * time.Second)
	for written.Len() == 0 {
		select {
		case <-deadline:
			t.Fatal("orphan PreToolUse hook was never answered")
		case <-time.After(time.Millisecond):
		}
	}
	var resp map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(written.Bytes()), &resp); err != nil {
		t.Fatalf("unmarshal reply: %v", err)
	}
	inner := resp["response"].(map[string]any)["response"].(map[string]any)
	if inner["decision"] == "block" {
		t.Fatalf("non-prompt orphan hook must not be blocked, got %v", inner)
	}
}

// Events that are not hook callbacks must not provoke an orphan reply.
func TestClaudeProcessIgnoresNonHookEventsWithoutActiveTurn(t *testing.T) {
	t.Parallel()

	var written bytes.Buffer
	proc := &claudeProcess{
		inputWriter: &claudeInputWriter{w: &written},
		logger:      slog.Default(),
	}

	proc.dispatchMessage(claudeSDKMessage{Type: "assistant", Message: json.RawMessage(`{"role":"assistant","content":[]}`)})

	deadline := time.After(200 * time.Millisecond)
	for written.Len() == 0 {
		select {
		case <-deadline:
			return // nothing written: correct
		case <-time.After(time.Millisecond):
		}
	}
	t.Fatalf("non-hook event provoked a reply: %q", written.String())
}

// TestClaudeProcessDispatchNeverWritesAfterDetach pins the detach/handler
// ordering: setActiveTurn(nil) (the run detaching its turn at terminal) must
// not land between a dispatched handler starting and finishing. If it could,
// a late provider event would run against a turn whose channels the run has
// already closed and panic on a send to a closed channel. The handlers run
// under turnMu for exactly this guarantee.
func TestClaudeProcessDispatchNeverWritesAfterDetach(t *testing.T) {
	for _, oldDispatch := range []bool{true, false} {
		t.Run(fmt.Sprintf("dispatch=%v", oldDispatch), func(t *testing.T) {
			ch := make(chan Message, 2)
			turn := &claudeTurn{msgCh: ch}
			proc := &claudeProcess{activeTurn: turn}
			turn.mu.Lock()
			handled := make(chan any, 1)
			go func() {
				defer func() { handled <- recover() }()
				msg := claudeSDKMessage{Type: "system", SessionID: "qa-late-event"}
				if oldDispatch {
					proc.dispatch(func(v *claudeTurn) { v.handleMessage(msg) })
				} else {
					proc.dispatchMessage(msg)
				}
			}()
			deadline := time.Now().Add(2 * time.Second)
			for {
				buf := make([]byte, 1<<20)
				n := runtime.Stack(buf, true)
				if strings.Contains(string(buf[:n]), "(*claudeTurn).handleMessage") {
					break
				}
				if time.Now().After(deadline) {
					turn.mu.Unlock()
					t.Fatal("handler not entered")
				}
				runtime.Gosched()
			}
			detached := make(chan struct{})
			go func() { proc.setActiveTurn(nil); close(detached) }()
			early := false
			select {
			case <-detached:
				early = true
			case <-time.After(50 * time.Millisecond):
			}
			if early {
				close(ch)
			}
			turn.mu.Unlock()
			panicValue := <-handled
			<-detached
			if !early {
				close(ch)
			}
			if panicValue != nil {
				t.Errorf("late provider event panicked after the completed turn detached: %v", panicValue)
			}
		})
	}
}
