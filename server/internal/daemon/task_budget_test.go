package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestTaskBudgetStepBudgetWrapsUpThenStops(t *testing.T) {
	t.Parallel()
	budget := newTaskBudget(8, 0)
	var verdicts []budgetVerdict
	for i := 0; i < 8; i++ {
		verdicts = append(verdicts, budget.Call(fmt.Sprintf("call-%d", i), "exec_command", map[string]any{"cmd": "ls"}))
	}
	// 8 * 2/3 = 5, so the fifth call is the single nudge.
	want := []budgetVerdict{budgetOK, budgetOK, budgetOK, budgetOK, budgetWrapUp, budgetOK, budgetOK, budgetStop}
	for i := range want {
		if verdicts[i] != want[i] {
			t.Fatalf("verdict %d = %v, want %v (all: %v)", i, verdicts[i], want[i], verdicts)
		}
	}
	note := budget.Note()
	if !strings.Contains(note, "8 of its 8 tool calls") {
		t.Fatalf("note does not report the budget: %q", note)
	}
	if !strings.Contains(note, "exec_command: ls") {
		t.Fatalf("note does not quote the last actions: %q", note)
	}
	if notice := budget.WrapUpNotice(); !strings.Contains(notice, "5 of its 8 tool calls") {
		t.Fatalf("wrap-up notice = %q", notice)
	}
}

func TestTaskBudgetNilIsInert(t *testing.T) {
	t.Parallel()
	budget := newTaskBudget(0, 0)
	if budget != nil {
		t.Fatalf("budget = %v, want nil when both limits are disabled", budget)
	}
	if v := budget.Call("", "x", nil); v != budgetOK {
		t.Fatalf("nil budget verdict = %v", v)
	}
	if v := budget.Result("", "x", "y"); v != budgetOK {
		t.Fatalf("nil budget result verdict = %v", v)
	}
	if note := budget.Note(); note != "" {
		t.Fatalf("nil budget note = %q", note)
	}
	if steps := budget.Steps(); steps != 0 {
		t.Fatalf("nil budget steps = %d", steps)
	}
}

func TestTaskBudgetStopsOnRepeatedIdenticalResult(t *testing.T) {
	t.Parallel()
	budget := newTaskBudget(100, 3)
	call := func(id string, output string) budgetVerdict {
		budget.Call(id, "tap", map[string]any{"elementRef": "e45"})
		return budget.Result(id, "tap", output)
	}
	if v := call("a", "ok"); v != budgetOK {
		t.Fatalf("first repeat verdict = %v", v)
	}
	if v := call("b", "ok"); v != budgetOK {
		t.Fatalf("second repeat verdict = %v", v)
	}
	if v := call("c", "ok"); v != budgetStop {
		t.Fatalf("third identical verdict = %v, want stop", v)
	}
	note := budget.Note()
	if !strings.Contains(note, "identical result 3 times") {
		t.Fatalf("note = %q", note)
	}
}

// The failure this was built for alternates rather than repeating: tap an
// element, snapshot to check, tap it again. A strictly consecutive check would
// never fire on that, so the detector counts occurrences inside a window.
func TestTaskBudgetStopsOnAlternatingLoop(t *testing.T) {
	t.Parallel()
	budget := newTaskBudget(100, 3)
	steps := []struct{ tool, input, output string }{
		{"tap", "e45", "tapped"},
		{"snapshot_ui", "{}", "screen-7"},
		{"tap", "e45", "tapped"},
		{"snapshot_ui", "{}", "screen-7"},
		{"tap", "e45", "tapped"},
	}
	last := budgetOK
	for i, step := range steps {
		id := fmt.Sprintf("call-%d", i)
		budget.Call(id, step.tool, map[string]any{"x": step.input})
		last = budget.Result(id, step.tool, step.output)
	}
	if last != budgetStop {
		t.Fatalf("verdict = %v, want stop after the third identical tap", last)
	}
	if note := budget.Note(); !strings.Contains(note, "identical result 3 times") {
		t.Fatalf("note = %q", note)
	}
}

// A value that recurs after the window has moved past it is work, not a loop:
// the whole point of bounding the window is to let a run touch the same file
// twice in a long run without being stopped.
func TestTaskBudgetWindowSlidesPastOldMatches(t *testing.T) {
	t.Parallel()
	budget := newTaskBudget(100, 3)
	// Three matches, then enough distinct steps to push the first two out of
	// the window before the third one is evaluated against it.
	emit := func(i int, tool, output string) budgetVerdict {
		id := fmt.Sprintf("call-%d", i)
		budget.Call(id, tool, map[string]any{"cmd": tool})
		return budget.Result(id, tool, output)
	}
	if v := emit(0, "cat", "same"); v != budgetOK {
		t.Fatalf("verdict = %v", v)
	}
	for i := 1; i <= taskBudgetDigestWindow; i++ {
		if v := emit(i, "grep", fmt.Sprintf("hit %d", i)); v != budgetOK {
			t.Fatalf("filler step %d verdict = %v", i, v)
		}
	}
	if v := emit(taskBudgetDigestWindow+1, "cat", "same"); v != budgetOK {
		t.Fatalf("verdict = %v; a match older than the window must not count", v)
	}
}

func TestTaskBudgetDifferentResultsKeepRunning(t *testing.T) {
	t.Parallel()
	budget := newTaskBudget(100, 3)
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("call-%d", i)
		budget.Call(id, "snapshot_ui", map[string]any{"cmd": "snapshot"})
		if v := budget.Result(id, "snapshot_ui", fmt.Sprintf("screen hash %d", i)); v != budgetOK {
			t.Fatalf("step %d verdict = %v; distinct outputs must never be a loop", i, v)
		}
	}
	if note := budget.Note(); note != "" {
		t.Fatalf("note for a running budget = %q", note)
	}
}

// A run that keeps calling the same tool with different arguments is work, not
// a loop: the digest covers the call, so only the same call counts.
func TestTaskBudgetSameToolDifferentCallIsNotALoop(t *testing.T) {
	t.Parallel()
	budget := newTaskBudget(100, 3)
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("call-%d", i)
		budget.Call(id, "exec_command", map[string]any{"cmd": fmt.Sprintf("ls dir-%d", i)})
		if v := budget.Result(id, "exec_command", "file listing"); v != budgetOK {
			t.Fatalf("step %d verdict = %v", i, v)
		}
	}
}

// loopingBackend behaves like an agent that never converges: it keeps issuing
// the same tool call with the same result until the daemon cancels it.
type loopingBackend struct {
	steps  int
	output func(int) string
	cmd    func(int) string
}

func (b *loopingBackend) Execute(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	messages := make(chan agent.Message, b.steps+2)
	results := make(chan agent.Result, 1)
	go func() {
		defer close(messages)
		defer close(results)
		for i := 0; i < b.steps; i++ {
			callID := fmt.Sprintf("call-%d", i)
			messages <- agent.Message{Type: agent.MessageToolUse, Tool: "tap", CallID: callID, Input: map[string]any{"elementRef": "e45"}}
			messages <- agent.Message{Type: agent.MessageToolResult, Tool: "tap", CallID: callID, Output: b.output(i)}
			select {
			case <-ctx.Done():
				results <- agent.Result{Status: "aborted"}
				return
			default:
			}
		}
		select {
		case <-ctx.Done():
			results <- agent.Result{Status: "aborted"}
		case results <- agent.Result{Status: "completed", Output: "done"}:
		}
	}()
	return &agent.Session{Messages: messages, Result: results}, nil
}

func TestExecuteAndDrainStopsRunAtStepBudget(t *testing.T) {
	t.Parallel()
	d := newTestDaemon(t)
	d.cfg.AgentTaskStepBudget = 4
	d.cfg.AgentTaskStallLimit = 0
	backend := &loopingBackend{steps: 20, output: func(i int) string { return fmt.Sprintf("frame %d", i) }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, _, err := d.executeAndDrain(ctx, backend, "test", agent.ExecOptions{}, slog.Default(), "budget-steps", "", new(atomic.Int32))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "task_budget" {
		t.Fatalf("status = %q (%q), want task_budget", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "4 of its 4 tool calls") {
		t.Fatalf("error = %q", result.Error)
	}
}

func TestExecuteAndDrainStopsRunOnRepeatedAction(t *testing.T) {
	t.Parallel()
	d := newTestDaemon(t)
	d.cfg.AgentTaskStepBudget = 0
	d.cfg.AgentTaskStallLimit = 3
	backend := &loopingBackend{steps: 20, output: func(int) string { return "same frame" }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, _, err := d.executeAndDrain(ctx, backend, "test", agent.ExecOptions{}, slog.Default(), "budget-repeat", "", new(atomic.Int32))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "task_budget" {
		t.Fatalf("status = %q (%q), want task_budget", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "identical result 3 times") {
		t.Fatalf("error = %q", result.Error)
	}
}

func TestExecuteAndDrainLeavesRunsUnderBudgetAlone(t *testing.T) {
	t.Parallel()
	d := newTestDaemon(t)
	d.cfg.AgentTaskStepBudget = 40
	d.cfg.AgentTaskStallLimit = 3
	backend := &loopingBackend{steps: 5, output: func(i int) string { return fmt.Sprintf("frame %d", i) }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, tools, err := d.executeAndDrain(ctx, backend, "test", agent.ExecOptions{}, slog.Default(), "budget-ok", "", new(atomic.Int32))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" {
		t.Fatalf("status = %q (%q), want completed", result.Status, result.Error)
	}
	if tools != 5 {
		t.Fatalf("tools = %d, want 5", tools)
	}
}
