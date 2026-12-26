package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// A Claude turn whose model service never answers fails after a bounded wait
// instead of running until the execution timeout.
//
// When the model service stops responding, Claude Code starts, reports its
// session (system/init) and then sits silent: no stream event, no assistant
// message, no result. The CLI's own request timeout is long, so the run shows
// "waiting for the agent" until the overall execution timeout or the idle
// watchdog. Codex has a first-turn no-progress ceiling for the same situation;
// this is Claude's.
//
// The timer starts with the turn and stops for good at the first event that
// shows the model answered: a stream event (--include-partial-messages emits
// one as soon as the response starts), an assistant message, or the result.
// System frames (init, api_retry), rate-limit notices, logs, control traffic
// and user messages do not count: Claude Code emits them without the model
// having said anything, and a user message may be the CLI echoing the prompt.
// A real tool result always follows an assistant message, so leaving "user"
// out loses nothing. Once output has been seen the timer is gone, so a turn
// that later goes quiet (a slow tool, a long think) is left to the idle
// watchdog as before.

// ClaudeFirstTurnNoOutputMarker starts the error text of a turn ended by this
// timer.
const ClaudeFirstTurnNoOutputMarker = "claude no model output timeout"

// DefaultClaudeFirstTurnTimeout is the wait for the model's first output when
// MULTICA_CLAUDE_FIRST_TURN_TIMEOUT is unset. It is longer than Codex's 60s
// because Claude Code retries overloaded and 5xx responses itself with
// backoff (reported as system/api_retry) and often recovers within a few
// minutes; a shorter window would cut those recoveries off.
const DefaultClaudeFirstTurnTimeout = 5 * time.Minute

type claudeFirstTurnWatch struct {
	timeout time.Duration
	timer   *time.Timer

	mu             sync.Mutex
	done           bool   // output observed, or the timeout already claimed
	lastSystem     string // subtype of the last system frame
	apiRetries     int    // system/api_retry events seen
	lastRetryError string // last api_retry status and category, e.g. "529 overloaded"
}

// newClaudeFirstTurnWatch returns nil when the timeout is disabled. Every
// method accepts a nil receiver.
func newClaudeFirstTurnWatch(timeout time.Duration) *claudeFirstTurnWatch {
	if timeout <= 0 {
		return nil
	}
	return &claudeFirstTurnWatch{timeout: timeout, timer: time.NewTimer(timeout)}
}

// expired fires once when the timeout passes. A nil watch returns a nil
// channel, which never fires in a select.
func (w *claudeFirstTurnWatch) expired() <-chan time.Time {
	if w == nil {
		return nil
	}
	return w.timer.C
}

// observe records one event from the Claude process.
func (w *claudeFirstTurnWatch) observe(msg claudeSDKMessage) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.done {
		return
	}
	switch msg.Type {
	case "stream_event", "assistant", "result":
		w.done = true
		w.timer.Stop()
	case "system":
		if msg.Subtype != "" {
			w.lastSystem = msg.Subtype
		}
		if msg.Subtype == "api_retry" {
			w.apiRetries++
			if reason := claudeAPIRetryReason(msg.ErrorStatus, msg.Error); reason != "" {
				w.lastRetryError = reason
			}
		}
	}
}

// claudeAPIRetryReason reads an api_retry event's HTTP status (a number, or
// null when the request never got one) and error category ("overloaded",
// "rate_limit", "server_error", ...). Either may be missing or malformed;
// what can be read is kept.
func claudeAPIRetryReason(errorStatus, errorKind json.RawMessage) string {
	var parts []string
	var status json.Number
	if json.Unmarshal(errorStatus, &status) == nil && status != "" {
		parts = append(parts, status.String())
	}
	var kind string
	if json.Unmarshal(errorKind, &kind) == nil && strings.TrimSpace(kind) != "" {
		parts = append(parts, strings.TrimSpace(kind))
	}
	return strings.Join(parts, " ")
}

// claimTimeout is called when expired() fires. It reports whether the turn
// really went without output: an event observed just before the timer fired
// wins, because Stop does not drain a timer that has already sent.
func (w *claudeFirstTurnWatch) claimTimeout() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.done {
		return false
	}
	w.done = true
	return true
}

// stop releases the timer when the turn ends.
func (w *claudeFirstTurnWatch) stop() {
	if w == nil {
		return
	}
	w.timer.Stop()
}

// timeoutError is the turn's error after the timer fired.
func (w *claudeFirstTurnWatch) timeoutError() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	msg := fmt.Sprintf("%s after %s: Claude started but the model service sent no output", ClaudeFirstTurnNoOutputMarker, w.timeout)
	if w.apiRetries > 0 {
		msg += fmt.Sprintf("; Claude retried the request %d time(s)", w.apiRetries)
		if w.lastRetryError != "" {
			msg += ", last error: " + w.lastRetryError
		}
	}
	if w.lastSystem != "" {
		msg += "; last system event: " + w.lastSystem
	}
	return msg
}
