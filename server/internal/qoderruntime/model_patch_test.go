package qoderruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon"
)

func withModelOverride(task *daemon.Task, model, effort string, window int) *daemon.Task {
	task.Agent.Model = model
	task.Agent.ThinkingLevel = effort
	config := map[string]any{"qoder_agent_id": "agent_1"}
	if window != 0 {
		config["qoder_context_window"] = window
	}
	raw, _ := json.Marshal(config)
	task.Agent.RuntimeConfig = raw
	return task
}

func patchFingerprint(model, effort string, window int) string {
	return (&run{Model: model, ThinkingLevel: effort, ContextWindow: window}).modelPatchFingerprint()
}

func TestModelPatchAppliedBeforeNewSessionMessage(t *testing.T) {
	task := withModelOverride(newTask("task-1", ""), "ultimate", "high", 400000)
	h := setupMulti(t, 1, task)
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	patches := h.patches["sess_new_1"]
	if len(patches) != 1 {
		t.Fatalf("patches = %v", patches)
	}
	agent, _ := patches[0]["agent"].(map[string]any)
	model, _ := agent["model"].(map[string]any)
	if model["id"] != "ultimate" || model["effort"] != "high" || model["context_window"] != float64(400000) {
		t.Fatalf("patch body = %#v", patches[0])
	}
	metadata, _ := patches[0]["metadata"].(map[string]any)
	if metadata[modelPatchMetadataKey] != patchFingerprint("ultimate", "high", 400000) {
		t.Fatalf("patch metadata = %#v", metadata)
	}
	if len(h.betas) != 1 || h.betas[0] != sessionAgentPatchBeta {
		t.Fatalf("beta header = %v", h.betas)
	}
	if fmt.Sprint(h.calls) != "[patch sess_new_1 send sess_new_1]" {
		t.Fatalf("calls = %v", h.calls)
	}
}

func TestModelPatchNotSentWithoutOverrides(t *testing.T) {
	h := setupMulti(t, 1, newTask("task-1", ""))
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(h.patches) != 0 || len(h.betas) != 0 || fmt.Sprint(h.calls) != "[send sess_new_1]" {
		t.Fatalf("patches=%v calls=%v", h.patches, h.calls)
	}
}

func TestModelPatchSkippedWhenFollowUpUsesSameOverride(t *testing.T) {
	task := withModelOverride(newTask("task-1", "sess_prev"), "ultimate", "high", 0)
	h := setupMulti(t, 1, task)
	h.sessionStatus["sess_prev"] = "idle"
	h.metadata["sess_prev"] = map[string]string{
		resourcesMetadataKey:  resourceFingerprint(nil),
		modelPatchMetadataKey: patchFingerprint("ultimate", "high", 0),
	}
	h.sessions["sess_prev"] = []map[string]any{
		{"id": "evt_old", "type": "session.status_idle", "stop_reason": map[string]string{"type": "end_turn"}},
	}
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.creates != 0 || len(h.patches) != 0 || fmt.Sprint(h.calls) != "[send sess_prev]" {
		t.Fatalf("creates=%d patches=%v calls=%v", h.creates, h.patches, h.calls)
	}
}

func TestModelPatchReappliedWhenFollowUpOverrideChanges(t *testing.T) {
	task := withModelOverride(newTask("task-1", "sess_prev"), "ultimate", "max", 0)
	h := setupMulti(t, 1, task)
	h.sessionStatus["sess_prev"] = "idle"
	h.metadata["sess_prev"] = map[string]string{
		resourcesMetadataKey:  resourceFingerprint(nil),
		modelPatchMetadataKey: patchFingerprint("ultimate", "high", 0),
	}
	h.sessions["sess_prev"] = []map[string]any{
		{"id": "evt_old", "type": "session.status_idle", "stop_reason": map[string]string{"type": "end_turn"}},
	}
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.creates != 0 || len(h.patches["sess_prev"]) != 1 || fmt.Sprint(h.calls) != "[patch sess_prev send sess_prev]" {
		t.Fatalf("creates=%d patches=%v calls=%v", h.creates, h.patches, h.calls)
	}
}

// A session carrying an override cannot be returned to the Qoder Agent
// defaults; a run with no override starts a fresh session instead.
func TestClearedOverrideStartsFreshSession(t *testing.T) {
	task := newTask("task-1", "sess_prev")
	h := setupMulti(t, 1, task)
	h.sessionStatus["sess_prev"] = "idle"
	h.metadata["sess_prev"] = map[string]string{
		resourcesMetadataKey:  resourceFingerprint(nil),
		modelPatchMetadataKey: patchFingerprint("ultimate", "high", 0),
	}
	h.sessions["sess_prev"] = []map[string]any{
		{"id": "evt_old", "type": "session.status_idle", "stop_reason": map[string]string{"type": "end_turn"}},
	}
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.creates != 1 || fmt.Sprint(h.sentTo) != "[sess_new_1]" || len(h.patches) != 0 {
		t.Fatalf("creates=%d sentTo=%v patches=%v", h.creates, h.sentTo, h.patches)
	}
	if _, ok := h.metadata["sess_new_1"][modelPatchMetadataKey]; ok {
		t.Fatal("fresh default session recorded a model patch")
	}
}

func TestModelPatchRejectionFailsBeforeSendingMessage(t *testing.T) {
	for _, status := range []int{400, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			task := withModelOverride(newTask("task-1", ""), "ultimate", "high", 0)
			h := setupMulti(t, 1, task)
			h.patchStatus = status
			ctx := context.Background()
			if err := h.b.step(ctx); err != nil {
				t.Fatal(err)
			}
			if len(h.sentTo) != 0 {
				t.Fatalf("message sent before a rejected patch: %v", h.sentTo)
			}
			if h.failed["task-1"] == nil {
				t.Fatalf("run did not fail: %v", h.b.state.Runs)
			}
			if failure := fmt.Sprint(h.failed["task-1"]["error"]); failure == "" {
				t.Fatalf("failure lacks an explanation: %#v", h.failed["task-1"])
			}
		})
	}
}

func TestModelPatchTransientFailureRetriesWithoutSending(t *testing.T) {
	task := withModelOverride(newTask("task-1", ""), "ultimate", "high", 0)
	h := setupMulti(t, 1, task)
	h.patchStatus = 503
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(h.sentTo) != 0 || h.failed["task-1"] != nil {
		t.Fatalf("sentTo=%v failed=%v", h.sentTo, h.failed)
	}
	if len(h.b.state.Runs) != 1 || h.b.state.Runs[0].Phase != "created" {
		t.Fatalf("run phase = %#v", h.b.state.Runs)
	}
}

func TestPrepareAcceptsQoderModelOverrides(t *testing.T) {
	b := &Bridge{cfg: Config{WorkspaceID: workspaceID}, state: &journal{RuntimeID: "runtime-1"}}
	task := &claimedTask{
		ID: "task-1", RuntimeID: "runtime-1", WorkspaceID: workspaceID,
		QuickCreatePrompt: "make an issue", AuthToken: "mat_task",
		Agent: &claimedAgent{
			Model: "ultimate", ThinkingLevel: "high",
			RuntimeConfig: json.RawMessage(`{"qoder_agent_id":"agent_1","qoder_context_window":400000}`),
		},
	}
	r, err := b.prepare(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if r.Model != "ultimate" || r.ThinkingLevel != "high" || r.ContextWindow != 400000 {
		t.Fatalf("run overrides = %#v", r)
	}
}

func TestPrepareStillRejectsUnsupportedQoderOverrides(t *testing.T) {
	for name, agent := range map[string]*claimedAgent{
		"service tier": {RuntimeConfig: json.RawMessage(`{"qoder_agent_id":"agent_1"}`), ServiceTier: "priority"},
		"custom env":   {RuntimeConfig: json.RawMessage(`{"qoder_agent_id":"agent_1"}`), CustomEnv: map[string]string{"A": "b"}},
		"model only":   {RuntimeConfig: json.RawMessage(`{"qoder_agent_id":"agent_1"}`), ThinkingLevel: "high"},
	} {
		b := &Bridge{cfg: Config{WorkspaceID: workspaceID}, state: &journal{RuntimeID: "runtime-1"}}
		task := &claimedTask{
			ID: "task-1", RuntimeID: "runtime-1", WorkspaceID: workspaceID,
			QuickCreatePrompt: "make an issue", AuthToken: "mat_task", Agent: agent,
		}
		if _, err := b.prepare(context.Background(), task); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// Journal entries written before model overrides existed still decode.
func TestOldJournalWithoutModelOverrides(t *testing.T) {
	raw := []byte(`{"binding":"b","runs":[{"task_id":"t","phase":"created","session_id":"sess_1","deadline":"2026-01-01T00:00:00Z"}]}`)
	j, err := decodeJournal(raw, "b")
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Runs) != 1 || j.Runs[0].Model != "" || j.Runs[0].modelPatchFingerprint() != "" {
		t.Fatalf("unexpected run: %#v", j.Runs)
	}
}
