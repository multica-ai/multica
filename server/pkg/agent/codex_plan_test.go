package agent

import (
	"log/slog"
	"reflect"
	"testing"
)

func TestBuildCodexArgsEnablesUpdatePlanBeforeUserArgs(t *testing.T) {
	t.Parallel()

	args := buildCodexArgs(ExecOptions{
		CustomArgs: []string{"-c", "tools.update_plan.enabled=false"},
	}, slog.Default())

	want := []string{
		"app-server", "--listen", "stdio://",
		"-c", "tools.update_plan.enabled=true",
		"-c", "tools.update_plan.enabled=false",
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("buildCodexArgs = %v, want %v (user override must come after default)", args, want)
	}
}

func TestCodexHandlePlanUpdatedEmitsCompletedToolCall(t *testing.T) {
	t.Parallel()

	var got []Message
	client := &codexClient{onMessage: func(m Message) { got = append(got, m) }}

	params := map[string]any{
		"threadId":    "thr-1",
		"turnId":      "turn-1",
		"explanation": "why",
		"plan": []any{
			map[string]any{"step": "Read code", "status": "completed"},
			map[string]any{"step": "Write fix", "status": "inProgress"},
			map[string]any{"step": "", "status": "pending"},
		},
	}
	client.handleRawNotification("turn/plan/updated", params)
	client.handleRawNotification("turn/plan/updated", params)

	if len(got) != 4 {
		t.Fatalf("expected two use/result pairs, got %d messages: %+v", len(got), got)
	}
	use, res := got[0], got[1]
	if use.Type != MessageToolUse || use.Tool != "update_plan" || res.Type != MessageToolResult || res.CallID != use.CallID {
		t.Fatalf("unexpected first pair: use=%+v res=%+v", use, res)
	}
	wantPlan := []any{
		map[string]any{"step": "Read code", "status": "completed"},
		map[string]any{"step": "Write fix", "status": "inProgress"},
	}
	if !reflect.DeepEqual(use.Input["plan"], wantPlan) || use.Input["explanation"] != "why" {
		t.Fatalf("unexpected input: %#v", use.Input)
	}
	if got[2].CallID == use.CallID {
		t.Fatalf("each snapshot needs its own call id, both %q", use.CallID)
	}
}

func TestCodexTurnGateDropsPlanUpdatesFromAnotherTurn(t *testing.T) {
	t.Parallel()

	gate := &codexTurnNotificationGate{}
	gate.arm()
	if !gate.accept("turn/started", map[string]any{"turn": map[string]any{"id": "turn-2"}}) {
		t.Fatal("turn/started must be accepted")
	}
	if gate.accept("turn/plan/updated", map[string]any{"turnId": "turn-1"}) {
		t.Fatal("a plan from an earlier turn must be dropped")
	}
	if !gate.accept("turn/plan/updated", map[string]any{"turnId": "turn-2"}) {
		t.Fatal("the current turn's plan must be accepted")
	}
}
