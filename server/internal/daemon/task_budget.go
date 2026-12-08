package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
)

// Task budget: a run that is circling has to stop itself and say so.
//
// The idle watchdog measures silence, so it cannot fire on the failure mode
// that costs the most: a run that is busy — dozens of tool calls a minute —
// and making no progress. The run behind MUL-4 spent 104 minutes and 223 tool
// calls on a four-file visual tweak, roughly 200 of them rebuilding an iOS
// simulator environment it could not build, while the watchdog saw steady
// activity the whole time and would have waited out its two-hour window.
//
// Two independent signals end such a run:
//
//   - a tool-call budget, with one wrap-up turn at three quarters of it, so
//     the agent gets to summarise what it was doing while it still has context;
//   - the same call producing the same output `stallLimit` times inside a short
//     window, which is what "retrying the same dead end" looks like from the
//     outside — including the alternating kind (tap, snapshot, tap again).
//
// Neither signal claims the work is wrong. Both mean only that the run should
// hand back to a human with an explanation, which is why the stop is reported
// as agent_blocked with a comment on the issue rather than as an error.
//
// A nil *taskBudget is valid and inert: callers build one only when a limit is
// configured, and every method tolerates the nil receiver.

const (
	// DefaultAgentTaskStepBudget bounds one run's tool calls. Measured against
	// this daemon's own history: ordinary issue runs on the tracker land at
	// 45-85 calls and complete, a long refactor at 250-300. 150 leaves the
	// normal shape untouched and still ends a run that is going nowhere, while
	// the loop detector below catches the sharper failure far earlier.
	DefaultAgentTaskStepBudget = 150
	// DefaultAgentTaskStallLimit is how many times the same call may return
	// the same output inside the digest window before the run is treated as
	// looping.
	DefaultAgentTaskStallLimit = 3
	// taskBudgetWrapUpRatio is where the single "wrap up" nudge fires.
	taskBudgetWrapUpRatio = 3
	// taskBudgetRecentSteps is how many recent calls the stop note quotes.
	taskBudgetRecentSteps = 6
	// taskBudgetDigestBytes bounds how much of a tool output feeds the loop
	// digest. Screenshots and file dumps are megabytes; the head of the
	// output already distinguishes "changed" from "unchanged".
	taskBudgetDigestBytes = 4096
	// taskBudgetDigestWindow is how many recent results count toward a loop.
	// A window rather than a run of consecutive matches: the failure this was
	// built for alternates (tap an element, snapshot, tap it again), so a
	// strictly consecutive check would never see three in a row.
	taskBudgetDigestWindow = 8
	// taskBudgetPendingCalls bounds the call-id map so a backend that emits
	// tool_use without a matching tool_result cannot grow it without limit.
	taskBudgetPendingCalls = 64
)

// budgetVerdict is what the tracker wants done with the run right now.
type budgetVerdict int

const (
	budgetOK budgetVerdict = iota
	// budgetWrapUp asks for one wrap-up turn. Delivered at most once.
	budgetWrapUp
	// budgetStop means the run is over: cancel it and explain why.
	budgetStop
)

// taskBudgetStop records why a run was stopped, for the note the user reads.
type taskBudgetStop struct {
	kind    string // "steps" or "repeat"
	steps   int
	limit   int
	repeats int
	tool    string
	recent  []string
}

type taskBudget struct {
	mu sync.Mutex

	stepLimit  int
	stallLimit int
	wrapUpAt   int

	steps     int
	warned    bool
	warnSteps int
	stopped   *taskBudgetStop

	// pending maps a call id to the digest basis of its call, so the result
	// can be compared with the result of an identical call.
	pending map[string]string
	// recentDigests holds the digests of the last few (call, output) pairs;
	// repeats is how many of them match the newest one.
	recentDigests [][sha256.Size]byte
	repeats       int
	recent        []string
}

func newTaskBudget(stepLimit, stallLimit int) *taskBudget {
	if stepLimit <= 0 && stallLimit <= 0 {
		return nil
	}
	b := &taskBudget{stepLimit: stepLimit, stallLimit: stallLimit, pending: map[string]string{}}
	if stepLimit > 0 {
		b.wrapUpAt = stepLimit * 2 / taskBudgetWrapUpRatio
		if b.wrapUpAt < 1 {
			b.wrapUpAt = 1
		}
	}
	return b
}

// Call records a tool call and reports whether the budget has something to say
// about the run. callID may be empty for providers that do not correlate.
func (b *taskBudget) Call(callID, tool string, input map[string]any) budgetVerdict {
	if b == nil {
		return budgetOK
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped != nil {
		return budgetOK
	}
	b.steps++
	b.recent = appendRecentStep(b.recent, describeBudgetCall(tool, input))
	if callID != "" {
		if len(b.pending) >= taskBudgetPendingCalls {
			b.pending = map[string]string{}
		}
		b.pending[callID] = digestBasis(tool, input)
	}
	if b.stepLimit > 0 && b.steps >= b.stepLimit {
		b.stopped = &taskBudgetStop{
			kind:   "steps",
			steps:  b.steps,
			limit:  b.stepLimit,
			tool:   tool,
			recent: append([]string(nil), b.recent...),
		}
		return budgetStop
	}
	if b.stepLimit > 0 && !b.warned && b.steps >= b.wrapUpAt {
		b.warned = true
		b.warnSteps = b.steps
		return budgetWrapUp
	}
	return budgetOK
}

// Result records a tool result and reports whether the same call has now
// returned the same output often enough to call the run a loop.
func (b *taskBudget) Result(callID, tool, output string) budgetVerdict {
	if b == nil {
		return budgetOK
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped != nil || b.stallLimit <= 0 {
		return budgetOK
	}
	basis := b.pending[callID]
	delete(b.pending, callID)
	digest := digestResult(basis, tool, output)
	b.recentDigests = append(b.recentDigests, digest)
	if len(b.recentDigests) > taskBudgetDigestWindow {
		b.recentDigests = b.recentDigests[len(b.recentDigests)-taskBudgetDigestWindow:]
	}
	b.repeats = 0
	for _, seen := range b.recentDigests {
		if seen == digest {
			b.repeats++
		}
	}
	if b.repeats >= b.stallLimit {
		b.stopped = &taskBudgetStop{
			kind:    "repeat",
			steps:   b.steps,
			limit:   b.stepLimit,
			repeats: b.repeats,
			tool:    tool,
			recent:  append([]string(nil), b.recent...),
		}
		return budgetStop
	}
	return budgetOK
}

// Steps reports how many tool calls the run has made.
func (b *taskBudget) Steps() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.steps
}

// WrapUpNotice is the mid-run steer sent once the run crosses the wrap-up
// threshold. It is a user-role instruction so the model treats it as a turn
// directive rather than as tool output.
func (b *taskBudget) WrapUpNotice() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	steps, limit := b.steps, b.stepLimit
	if b.warnSteps > 0 {
		// Quote the count the nudge was raised at, not whatever the run has
		// reached by the time it is delivered.
		steps = b.warnSteps
	}
	b.mu.Unlock()
	return fmt.Sprintf(
		"Budget check: this run has used %d of its %d tool calls. Stop exploring now. "+
			"Finish only the step you are on, then write up where the work stands — what changed, what is verified, what is still blocking you — "+
			"post it with `multica issue comment add`, and end the run. Do not start any new investigation, environment setup, or verification attempt.",
		steps, limit,
	)
}

// Note is the issue comment that explains a stopped run. It is written to be
// read on its own: the run's transcript may be long, and the user needs to know
// what to do next without reading it.
func (b *taskBudget) Note() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	stop := b.stopped
	b.mu.Unlock()
	if stop == nil {
		return ""
	}
	var sb strings.Builder
	switch stop.kind {
	case "repeat":
		sb.WriteString("**The run stopped itself: the same action kept returning the same result.**\n\n")
		fmt.Fprintf(&sb, "`%s` produced an identical result %d times within the last %d steps, so the run was treated as looping and ended after %d tool calls.\n\n",
			stop.tool, stop.repeats, taskBudgetDigestWindow, stop.steps)
	default:
		sb.WriteString("**The run stopped itself: it reached its tool-call budget without finishing.**\n\n")
		fmt.Fprintf(&sb, "It used %d of its %d tool calls on this run.\n\n", stop.steps, stop.limit)
	}
	if len(stop.recent) > 0 {
		sb.WriteString("Last actions:\n\n")
		for _, step := range stop.recent {
			fmt.Fprintf(&sb, "- `%s`\n", step)
		}
		sb.WriteString("\n")
	}
	sb.WriteString("Nothing was discarded — the working tree and the session are intact. " +
		"Reply on this issue to continue, or split the remaining work into a smaller task; " +
		"if the run was rebuilding something (a simulator, a build, a login), say what the environment should already provide so the next run does not repeat it.")
	return sb.String()
}

// describeBudgetCall renders one call for the stop note. It keeps the first
// line of the command so the user can recognise what the run was doing without
// pasting a whole script.
func describeBudgetCall(tool string, input map[string]any) string {
	if tool == "" {
		tool = "tool"
	}
	summary := toolInputSummary(input)
	if summary == "" {
		return tool
	}
	return tool + ": " + summary
}

func toolInputSummary(input map[string]any) string {
	if len(input) == 0 {
		return ""
	}
	for _, key := range []string{"cmd", "command", "path", "file_path", "query", "elementRef", "text"} {
		if value, ok := input[key].(string); ok && strings.TrimSpace(value) != "" {
			return firstLine(value, 120)
		}
	}
	// Unknown shape: fall back to the first short scalar so the note still
	// names something specific.
	for _, value := range input {
		if s, ok := value.(string); ok && strings.TrimSpace(s) != "" {
			return firstLine(s, 120)
		}
	}
	return ""
}

func firstLine(value string, limit int) string {
	value = strings.TrimSpace(value)
	if idx := strings.IndexByte(value, '\n'); idx >= 0 {
		value = strings.TrimSpace(value[:idx])
	}
	if len(value) > limit {
		value = value[:limit] + "…"
	}
	return value
}

func digestBasis(tool string, input map[string]any) string {
	encoded, err := json.Marshal(input)
	if err != nil {
		encoded = []byte(fmt.Sprintf("%v", input))
	}
	return tool + "\x00" + string(encoded)
}

func digestResult(basis, tool, output string) [sha256.Size]byte {
	if len(output) > taskBudgetDigestBytes {
		output = output[:taskBudgetDigestBytes]
	}
	return sha256.Sum256([]byte(basis + "\x00" + tool + "\x00" + output))
}

func appendRecentStep(recent []string, step string) []string {
	recent = append(recent, step)
	if len(recent) > taskBudgetRecentSteps {
		recent = recent[len(recent)-taskBudgetRecentSteps:]
	}
	return recent
}

// postTaskBudgetNote puts the stop explanation in the issue thread.
//
// The failure report alone is not enough: a blocked task shows a status and a
// reason code, while the user needs the run's own account of where it got
// stuck to decide between "continue" and "split this up". A completed run gets
// that for free — the server synthesises a comment from its output — but a
// failed one does not, so the daemon writes it here with the same task-scoped
// token the agent's own `multica issue comment add` would have used.
//
// Best-effort by design: a run is already over, and failing it a second time
// because a note could not be delivered would hide the original outcome.
func (d *Daemon) postTaskBudgetNote(task Task, body string, taskLog *slog.Logger) {
	if task.IssueID == "" || strings.TrimSpace(body) == "" {
		return
	}
	token, err := taskScopedAuthToken(task)
	if err != nil {
		taskLog.Debug("task budget note skipped: no task-scoped token", "error", err)
		return
	}
	client := cli.NewAPIClient(d.cfg.ServerBaseURL, task.WorkspaceID, token)
	payload := map[string]any{"content": body}
	if task.TriggerCommentID != "" {
		// Thread it under the comment that triggered the run, the same place
		// the agent's own reply would have gone.
		payload["parent_id"] = task.TriggerCommentID
	}
	headers := map[string]string{"Idempotency-Key": "task-budget-stop:" + task.ID}
	// The run's context may already be cancelled (that is usually what stopped
	// it), so post on a detached context with its own bound.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(context.Background()), 15*time.Second)
	defer cancel()
	var out map[string]any
	if _, err := client.PostJSONWithHeaders(ctx, "/api/issues/"+task.IssueID+"/comments", payload, headers, &out); err != nil {
		taskLog.Warn("task budget note could not be posted", "error", err)
		return
	}
	taskLog.Info("task budget note posted to issue")
}
