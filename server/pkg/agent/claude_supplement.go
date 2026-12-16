package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	claudeSupplementInitializeID     = "multica-supplement-initialize"
	claudeSupplementHandshakeTimeout = 60 * time.Second
)

// All four context events support additionalContext; Stop uses decision/reason.
// https://code.claude.com/docs/en/hooks#add-context-for-claude
var claudeSupplementEvents = []string{"UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure", "Stop"}

// claudeHookCallbackInput is the subset of a hook_callback control_request's
// input the daemon reads. Claude Code passes tool_name/tool_input on
// PreToolUse; callback_id itself rides at the request's top level.
type claudeHookCallbackInput struct {
	Event     string         `json:"hook_event_name"`
	AgentID   string         `json:"agent_id"`
	ToolName  string         `json:"tool_name"`
	ToolInput map[string]any `json:"tool_input"`
}

// Claude has no conditional, current-turn-only user input request. SDK hooks
// instead insert context while the provider is waiting at a turn boundary.
// A Stop hook with pending input continues the same loop; an empty Stop closes
// admission before releasing Claude. No supplement is ever a new user prompt.
// The same SDK control session discovers commands without installing hooks when
// only explicit skills need initialization.
// Wire contract: anthropics/claude-agent-sdk-python, _internal/query.py.
type claudeSupplementSession struct {
	ctx         context.Context
	mu          sync.Mutex
	active      bool
	started     bool
	ended       bool
	pending     []*claudeSupplementInput
	initialized chan error
	commands    map[string]bool
}

type claudeSupplementInput struct {
	ctx     context.Context
	text    string
	done    chan error
	writing bool
}

func newClaudeSupplementSession(ctx context.Context) *claudeSupplementSession {
	return &claudeSupplementSession{ctx: ctx, initialized: make(chan error, 1)}
}

func (s *claudeSupplementSession) initialize(w io.Writer, timeout time.Duration, installHooks bool) error {
	if timeout <= 0 {
		timeout = claudeSupplementHandshakeTimeout
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	hooks := make(map[string]any, len(claudeSupplementEvents))
	if installHooks {
		for _, event := range claudeSupplementEvents {
			hooks[event] = []any{map[string]any{"hookCallbackIds": []string{"multica-supplement-" + event}}}
		}
	}
	if err := writeClaudeFrame(w, map[string]any{
		"type": "control_request", "request_id": claudeSupplementInitializeID,
		"request": map[string]any{"subtype": "initialize", "hooks": hooks},
	}); err != nil {
		return err
	}
	select {
	case err := <-s.initialized:
		return err
	case <-ctx.Done():
		return fmt.Errorf("claude SDK initialization: %w", ctx.Err())
	}
}

func (s *claudeSupplementSession) handleResponse(raw json.RawMessage) {
	var response struct {
		RequestID string `json:"request_id"`
		Subtype   string `json:"subtype"`
		Error     string `json:"error"`
		Response  struct {
			Commands []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"commands"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &response) != nil || response.RequestID != claudeSupplementInitializeID {
		return
	}
	var err error
	if response.Subtype != "success" {
		err = fmt.Errorf("claude SDK initialization rejected: %s", response.Error)
	} else {
		s.mu.Lock()
		s.commands = make(map[string]bool, len(response.Response.Commands))
		for _, command := range response.Response.Commands {
			// Claude resolves personal skills ahead of project skills with the
			// same name. Only an explicitly project-scoped catalog entry can
			// authorize native expansion of our installed skill. Unknown scope
			// (including a changed SDK format) safely falls back to injection.
			s.commands[command.Name] = strings.HasSuffix(command.Description, " (project)")
		}
		s.mu.Unlock()
	}
	select {
	case s.initialized <- err:
	default:
	}
}

func (s *claudeSupplementSession) availableCommands() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commands
}

func (s *claudeSupplementSession) ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active && !s.ended && s.ctx.Err() == nil
}

func (s *claudeSupplementSession) supplement(ctx context.Context, text string) error {
	input := &claudeSupplementInput{ctx: ctx, text: text, done: make(chan error, 1)}
	s.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return err
	}
	if s.ended || s.ctx.Err() != nil {
		s.mu.Unlock()
		return context.Canceled
	}
	if !s.active {
		started := s.started
		s.mu.Unlock()
		if started {
			return context.Canceled
		}
		return errors.New("claude turn has not started")
	}
	s.pending = append(s.pending, input)
	s.mu.Unlock()
	select {
	case err := <-input.done:
		return err
	case <-ctx.Done():
	case <-s.ctx.Done():
	}
	// Serialize cancellation with hook delivery. If delivery won, preserve its
	// outcome; otherwise remove the message so a later hook cannot replay it.
	s.mu.Lock()
	if input.writing {
		// Once a hook owns the frame, its write decides delivery. Cancellation
		// closes the process pipe; it must not report failure before that write.
		s.mu.Unlock()
		return <-input.done
	}
	defer s.mu.Unlock()
	select {
	case err := <-input.done:
		return err
	default:
	}
	for i, pending := range s.pending {
		if pending == input {
			s.pending = append(s.pending[:i], s.pending[i+1:]...)
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.ctx.Err()
}

func (s *claudeSupplementSession) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended, s.active = true, false
	for _, input := range s.pending {
		input.done <- context.Canceled
	}
	s.pending = nil
	select {
	case s.initialized <- context.Canceled:
	default:
	}
}

// parseClaudeHookCallback decodes a control_request that carries a hook
// callback. ok is false for every other control_request shape.
func parseClaudeHookCallback(msg claudeSDKMessage) (input claudeHookCallbackInput, callbackID string, ok bool) {
	var req struct {
		Subtype    string `json:"subtype"`
		CallbackID string `json:"callback_id"`
		Input      claudeHookCallbackInput
	}
	if err := json.Unmarshal(msg.Request, &req); err != nil || req.Subtype != "hook_callback" {
		return claudeHookCallbackInput{}, "", false
	}
	return req.Input, req.CallbackID, true
}

const claudeSupplementCallbackPrefix = "multica-supplement-"

// claudeBackgroundDenyReason tells the model WHY the call was denied and what
// to do instead — Claude Code surfaces the reason as the tool result (verified
// against CLI 2.1.329: the model retries in the foreground).
const claudeBackgroundDenyReason = "Multica-managed runs require foreground execution: background tasks outlive the turn and their results are lost. Re-run this tool with run_in_background set to false."

// claudeToolInputRunsBackground reports whether a tool_use input asks to run
// detached. Claude Code's Bash and Agent tools share the run_in_background
// boolean (verified against CLI 2.1.329).
func claudeToolInputRunsBackground(input map[string]any) bool {
	if input == nil {
		return false
	}
	runInBackground, ok := input["run_in_background"].(bool)
	return ok && runInBackground
}

// claudeDenyBackgroundToolReply builds the PreToolUse hook response that
// denies one tool call. permissionDecision:"deny" is the Claude Code hook
// contract for blocking a tool before it starts; the CLI turns the reason
// into the tool result so the model can adapt (verified against CLI 2.1.329
// under --permission-mode bypassPermissions).
func claudeDenyBackgroundToolReply(requestID string) func(io.Writer) error {
	frame := map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": requestID,
			"response": map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "deny",
					"permissionDecisionReason": claudeBackgroundDenyReason,
				},
			},
		},
	}
	return func(w io.Writer) error { return writeClaudeFrame(w, frame) }
}

// claudeEmptyHookReply answers a hook callback with the empty response —
// allow the action, attach no context. It is the correct shape for any
// callback this run cannot service with content.
func claudeEmptyHookReply(requestID string) func(io.Writer) error {
	frame := map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": requestID,
			"response":   map[string]any{},
		},
	}
	return func(w io.Writer) error { return writeClaudeFrame(w, frame) }
}

// claudeBlockOrphanPromptReply rejects a UserPromptSubmit callback that
// arrived after the task's turn ended. "decision":"block" makes the CLI drop
// the prompt AT ONCE (promptKept=false) instead of waiting out its callback
// timeout — the 30-second hangs observed in production ("UserPromptSubmit
// hook callback timed out") happened because a parked process had nobody to
// answer this request.
func claudeBlockOrphanPromptReply(requestID string) func(io.Writer) error {
	frame := map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": requestID,
			"response": map[string]any{
				"decision": "block",
				"reason":   "the Multica task has already finished; this input arrived after the turn ended and was dropped",
			},
		},
	}
	return func(w io.Writer) error { return writeClaudeFrame(w, frame) }
}

// prepareHook claims pending input synchronously, but leaves pipe I/O to the
// caller's writer goroutine so stdout can keep draining under backpressure.
func (s *claudeSupplementSession) prepareHook(msg claudeSDKMessage) (func(io.Writer) error, bool) {
	input, callbackID, ok := parseClaudeHookCallback(msg)
	if !ok {
		return nil, false
	}

	output := map[string]any{}
	s.mu.Lock()
	// Hook registrations are inherited by subagents. Only the main loop may
	// consume instructions addressed to this Multica task.
	owned := slices.Contains(claudeSupplementEvents, input.Event) && callbackID == claudeSupplementCallbackPrefix+input.Event
	var delivered []*claudeSupplementInput
	if owned && input.AgentID == "" && msg.ParentToolUseID == "" && !s.ended && s.ctx.Err() == nil {
		s.started = true
		var texts []string
		for _, pending := range s.pending {
			if err := pending.ctx.Err(); err != nil {
				pending.done <- err
				continue
			}
			delivered = append(delivered, pending)
			pending.writing = true
			texts = append(texts, pending.text)
		}
		s.pending = nil
		s.active = input.Event != "Stop" || len(delivered) > 0
		if len(delivered) > 0 {
			text := strings.Join(texts, "\n\n")
			if input.Event == "Stop" {
				output = map[string]any{"decision": "block", "reason": text}
			} else {
				output["hookSpecificOutput"] = map[string]any{"hookEventName": input.Event, "additionalContext": text}
			}
		}
	}
	frame := map[string]any{
		"type":     "control_response",
		"response": map[string]any{"subtype": "success", "request_id": msg.RequestID, "response": output},
	}
	s.mu.Unlock()
	return func(w io.Writer) error {
		err := writeClaudeFrame(w, frame)
		for _, pending := range delivered {
			pending.done <- err
		}
		return err
	}, true
}

func writeClaudeFrame(w io.Writer, frame any) error {
	return json.NewEncoder(w).Encode(frame)
}

// errClaudeInputClosed is returned for a write to stdin after the daemon
// closed it. The daemon closes stdin on purpose (after a result, on stdout EOF,
// on shutdown), so such a write is expected to go unanswered and is not a
// protocol failure. A pipe the child closed still reports its own error.
var errClaudeInputClosed = errors.New("claude input already closed by the daemon")

// The initial prompt and SDK control replies share stdin. Serialize entire
// frames, including prompts larger than a pipe's atomic-write limit.
//
// The writer also owns closing stdin, so it can tell a write the daemon's own
// close cut off from a pipe the child broke. Close does not take mu: it must
// be able to interrupt a write blocked on a full pipe.
type claudeInputWriter struct {
	mu        sync.Mutex
	w         io.WriteCloser
	closed    atomic.Bool
	closeOnce sync.Once
}

func (w *claudeInputWriter) Write(data []byte) (int, error) {
	if w.closed.Load() {
		return 0, errClaudeInputClosed
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed.Load() {
		return 0, errClaudeInputClosed
	}
	n, err := w.w.Write(data)
	if err != nil && w.closed.Load() && errors.Is(err, os.ErrClosed) {
		return n, errClaudeInputClosed
	}
	return n, err
}

// Close closes stdin once. The closed flag is set first, so a write that the
// close interrupts already sees it.
func (w *claudeInputWriter) Close() error {
	var err error
	w.closeOnce.Do(func() {
		w.closed.Store(true)
		err = w.w.Close()
	})
	return err
}

// Closed reports whether the daemon has closed stdin.
func (w *claudeInputWriter) Closed() bool {
	return w.closed.Load()
}
