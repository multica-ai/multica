package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// claudeSessionStateEnv makes Claude Code report system/session_state_changed
// events. "idle" is the CLI's own statement that it has nothing left to
// process: no turn is in flight and no input is queued, including the
// notification of a background task that ended. Verified against Claude Code
// 2.1.280 and 2.1.346.
//
// Without it the daemon cannot tell when a run's work is over. A background
// task's notification either folds into the running turn or, once that turn
// has ended, starts a turn of its own, and the CLI marks neither on the
// stream: the first turn's result carries queued_turn_count 0 in both cases.
// The fixtures in testdata/claude-code-2.1.346-background-*.jsonl record the
// three orders a real CLI produced.
const claudeSessionStateEnv = "CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS"

// claudeBackgroundTask is one entry of system/background_tasks_changed, the
// full set of the process's live background tasks after a change.
type claudeBackgroundTask struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	// Ambient marks a task the CLI does not count as activity: watchers it
	// started itself and tasks it keeps out of the transcript. Such a task
	// can live as long as the process, so it must not hold a run open.
	Ambient bool `json:"ambient"`
}

// claudeResultOrigin names the input a result's turn answered. A background
// task's notification turn reports kind "task-notification" and, on 2.1.346,
// the task run's id.
type claudeResultOrigin struct {
	Kind  string `json:"kind"`
	RunID string `json:"runId"`
}

// claudePromptSubmitOutcome rides on the system/informational event that ends
// a submitted prompt before any model call (Claude Code 2.1.346; absent on
// 2.1.280). The CLI still reports the turn as a successful result, whose text
// quotes the dropped prompt.
type claudePromptSubmitOutcome struct {
	Kind string `json:"kind"`
	// PromptKept is the CLI's statement that the prompt stays in the
	// conversation for the next turn. It is read as stated, never inferred
	// from Kind.
	PromptKept *bool  `json:"prompt_kept"`
	Reason     string `json:"reason"`
}

// claudePromptSubmitOutcomeKinds are the kinds Claude Code documents. The CLI
// asks hosts to treat an unknown kind as if the field were absent.
var claudePromptSubmitOutcomeKinds = map[string]bool{
	"blocked_by_hook": true,
	"stopped_by_hook": true,
	"dropped_by_hook": true,
	"not_passed_on":   true,
	"no_verdict":      true,
}

// claudePromptDroppedFailure returns the failure for a prompt the CLI ended
// before the model saw it and did not keep, or "" when the outcome says
// nothing of the sort. The CLI's own text for the turn is left out: it quotes
// the dropped prompt.
func claudePromptDroppedFailure(outcome *claudePromptSubmitOutcome) string {
	if outcome == nil || !claudePromptSubmitOutcomeKinds[outcome.Kind] || outcome.PromptKept == nil || *outcome.PromptKept {
		return ""
	}
	msg := "claude did not run the prompt: Claude Code ended it before the model saw it (prompt_submit_outcome " + outcome.Kind + ")"
	if reason := strings.TrimSpace(outcome.Reason); reason != "" {
		msg += ": " + truncateUTF8(reason, 300)
	}
	return msg
}

// claudeBackgroundState follows the CLI's background tasks and session state
// for one turn. A run that starts on a fresh process, or on a parked one, starts
// with no live task: a process is only parked once its tasks are gone.
type claudeBackgroundState struct {
	// stateReported is set by the first session_state_changed. A CLI that
	// never sends one keeps the old contract: the run ends at its result.
	stateReported bool
	idle          bool
	live          map[string]struct{}
	// unread holds the ended tasks whose report the CLI has not yet handled.
	// A task is added when it leaves the live set or its task_notification
	// arrives, whichever comes first: 2.1.346 sends the notification first,
	// 2.1.280 drops the task from the set first, in the same tick (a stopped
	// task too, fixtured in testdata/claude-code-2.1.280-*). Reaching idle
	// handles them all; a result whose origin names one handles that one.
	unread map[string]struct{}
}

func claudeBackgroundKey(taskID, runID string) string {
	if runID != "" {
		return runID
	}
	return taskID
}

func (s *claudeBackgroundState) sessionState(state string) {
	s.stateReported = true
	s.idle = state == "idle"
	if s.idle {
		clear(s.unread)
	}
}

func (s *claudeBackgroundState) tasksChanged(tasks []claudeBackgroundTask) {
	live := make(map[string]struct{}, len(tasks))
	listed := make(map[string]struct{}, len(tasks))
	for _, task := range tasks {
		key := claudeBackgroundKey(task.TaskID, task.RunID)
		listed[key] = struct{}{}
		if !task.Ambient {
			live[key] = struct{}{}
		}
	}
	for key := range s.live {
		// A task that turned ambient is still running and sends no report.
		if _, ok := listed[key]; !ok {
			s.markUnread(key)
		}
	}
	s.live = live
}

func (s *claudeBackgroundState) notified(taskID, runID string) {
	s.markUnread(claudeBackgroundKey(taskID, runID))
}

func (s *claudeBackgroundState) markUnread(key string) {
	if s.unread == nil {
		s.unread = make(map[string]struct{})
	}
	s.unread[key] = struct{}{}
}

func (s *claudeBackgroundState) answered(origin *claudeResultOrigin) {
	if origin != nil && origin.RunID != "" {
		delete(s.unread, origin.RunID)
	}
}

// settled reports whether nothing the turn started is still to report back.
func (s *claudeBackgroundState) settled() bool {
	if !s.stateReported {
		return true
	}
	return s.idle && len(s.live) == 0 && len(s.unread) == 0
}

// pending describes the background work still out, or "" when there is none.
// Without session state nothing says when a report was handled, so only
// running tasks count.
func (s *claudeBackgroundState) pending() string {
	unread := len(s.unread)
	if !s.stateReported {
		unread = 0
	}
	if len(s.live) == 0 && unread == 0 {
		return ""
	}
	return fmt.Sprintf("%d background task(s) still running, %d finished task report(s) not yet handled", len(s.live), unread)
}

// claudeHookReply answers a hook_callback control request with output.
func claudeHookReply(requestID string, output map[string]any) func(io.Writer) error {
	frame := map[string]any{
		"type":     "control_response",
		"response": map[string]any{"subtype": "success", "request_id": requestID, "response": output},
	}
	return func(w io.Writer) error { return writeClaudeFrame(w, frame) }
}

// claudeDetachedReason is what a parked process is told when it asks to act.
const claudeDetachedReason = "No Multica run is attached to this Claude Code session; nothing may run until the next run resumes it."

// claudeDetachedReply answers a control request that reaches a process no run
// is attached to. Every request is answered at once, so the CLI never waits
// out a callback timeout. Nothing is allowed to run: a prompt is blocked and
// a tool call denied. acting reports that the process tried to start work.
func claudeDetachedReply(msg claudeSDKMessage) (reply func(io.Writer) error, acting bool) {
	var req struct {
		Subtype string `json:"subtype"`
		Input   struct {
			Event string `json:"hook_event_name"`
		} `json:"input"`
	}
	_ = json.Unmarshal(msg.Request, &req)
	switch req.Subtype {
	case "hook_callback":
		switch req.Input.Event {
		case "UserPromptSubmit":
			return claudeHookReply(msg.RequestID, map[string]any{"decision": "block", "reason": claudeDetachedReason}), true
		case "PreToolUse":
			return claudeHookReply(msg.RequestID, map[string]any{"hookSpecificOutput": map[string]any{
				"hookEventName":            "PreToolUse",
				"permissionDecision":       "deny",
				"permissionDecisionReason": claudeDetachedReason,
			}}), true
		default:
			return claudeHookReply(msg.RequestID, map[string]any{}), false
		}
	case "can_use_tool":
		return claudeHookReply(msg.RequestID, map[string]any{"behavior": "deny", "message": claudeDetachedReason}), true
	default:
		frame := map[string]any{
			"type":     "control_response",
			"response": map[string]any{"subtype": "error", "request_id": msg.RequestID, "error": claudeDetachedReason},
		}
		return func(w io.Writer) error { return writeClaudeFrame(w, frame) }, false
	}
}
