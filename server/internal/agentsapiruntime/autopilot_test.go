package agentsapiruntime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestPrepareRunOnlyAutomation(t *testing.T) {
	b := &Bridge{cfg: Config{WorkspaceID: "workspace"}, state: &journal{RuntimeID: "runtime"}}
	for _, source := range []string{"manual", "schedule", "webhook"} {
		t.Run(source, func(t *testing.T) {
			task := claimedTask{
				ID: "task", RuntimeID: "runtime", WorkspaceID: "workspace", AuthToken: "mat_test",
				AutopilotRunID: "run-123", AutopilotTitle: "Daily check", AutopilotDescription: "Report the receipt",
				AutopilotSource: source, AutopilotTriggerPayload: json.RawMessage(`{"receipt":"sample"}`),
				Agent: &claimedAgent{RuntimeConfig: json.RawMessage(`{"agent_id":"agent_a","environment_id":"env_a"}`)},
			}
			run, err := b.prepare(context.Background(), &task)
			if err != nil {
				t.Fatal(err)
			}
			for _, part := range []string{task.AutopilotRunID, task.AutopilotTitle, task.AutopilotDescription, source, string(task.AutopilotTriggerPayload)} {
				if !strings.Contains(run.Prompt, part) {
					t.Errorf("missing %q in automation prompt", part)
				}
			}
			if run.QuickCreate != nil || run.Leader != nil || run.PriorSessionID != "" {
				t.Fatal("run-only automation must execute as an independent task")
			}
		})
	}
}
