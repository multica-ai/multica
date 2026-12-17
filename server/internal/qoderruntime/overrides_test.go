package qoderruntime

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/pkg/skillbundle"
)

const overrideMessage = "configure skills, tools, credentials and model on the Qoder Agent; Multica execution overrides are not supported by this bridge: "

func TestClaimSkillRefs(t *testing.T) {
	// Simulate a server sending refs despite the bridge's empty capabilities.
	skill := skillbundle.Skill{Source: "builtin", ID: "builtin:multica-platform", Name: "multica-platform", Content: "local CLI only"}
	manifest := skillbundle.BuildManifest(skill)
	builtin := daemon.SkillRefData{ID: skill.ID, Source: skill.Source, Name: skill.Name, Hash: manifest.Hash, SizeBytes: manifest.SizeBytes}
	workspace := daemon.SkillRefData{ID: "private-id", Source: "workspace", Name: "private-skill"}
	for _, tc := range []struct {
		name   string
		refs   []daemon.SkillRefData
		reject bool
	}{
		{"builtin", []daemon.SkillRefData{builtin}, false},
		{"workspace", []daemon.SkillRefData{workspace}, true},
		{"mixed", []daemon.SkillRefData{builtin, workspace}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := setup(t)
			h.task.Agent.Skills = nil
			h.task.Agent.SkillRefs = tc.refs
			if err := h.b.step(t.Context()); err != nil {
				t.Fatal(err)
			}
			if tc.reject {
				if h.failure["error"] != overrideMessage+"skill_refs" || h.creates != 0 || h.sends != 0 {
					t.Fatalf("unexpected execution or failure: %v", h.failure)
				}
				return
			}
			if h.creates != 1 || h.sends != 1 || strings.Contains(h.prompt, skill.Name) {
				t.Fatalf("expected a session without builtin skills, failure: %v", h.failure)
			}
		})
	}
}

func TestPrepareExecutionOverrides(t *testing.T) {
	b := &Bridge{state: &journal{RuntimeID: "runtime"}, cfg: Config{WorkspaceID: workspaceID}}
	for _, tc := range []struct {
		name, agent, field string
	}{
		{"empty", `{}`, ""},
		{"inline builtin", `{"skills":[{"id":"","name":"multica-platform","content":"local only"}]}`, ""},
		{"inline mixed", `{"skills":[{"id":""},{"id":"private-id"}]}`, "skills"},
		{"empty refs", `{"skill_refs":[]}`, ""},
		{"null ref", `{"skill_refs":[null]}`, "skill_refs"},
		{"empty ref", `{"skill_refs":[{}]}`, "skill_refs"},
		{"scalar ref", `{"skill_refs":["private-id"]}`, "skill_refs"},
		{"wrong type", `{"skill_refs":[{"source":"builtin","name":42,"id":"builtin:42"}]}`, "skill_refs"},
		{"missing source", `{"skill_refs":[{"id":"builtin:x","name":"x"}]}`, "skill_refs"},
		{"unknown source", `{"skill_refs":[{"source":"private-source","id":"builtin:x","name":"x"}]}`, "skill_refs"},
		{"missing id", `{"skill_refs":[{"source":"builtin","name":"x"}]}`, "skill_refs"},
		{"missing name", `{"skill_refs":[{"source":"builtin","id":"builtin:x"}]}`, "skill_refs"},
		{"blank name", `{"skill_refs":[{"source":"builtin","id":"builtin: ","name":" "}]}`, "skill_refs"},
		{"empty name", `{"skill_refs":[{"source":"builtin","id":"builtin:","name":""}]}`, "skill_refs"},
		{"mismatched id", `{"skill_refs":[{"source":"builtin","id":"builtin:y","name":"x"}]}`, "skill_refs"},
		{"workspace id", `{"skill_refs":[{"source":"builtin","id":"private-id","name":"x"}]}`, "skill_refs"},
		{"builtin with override", `{"skill_refs":[{"source":"builtin","id":"builtin:x","name":"x"}],"model":"private-model"}`, "model"},
		{"env", `{"custom_env":{"PRIVATE_KEY":"secret-value"}}`, "custom_env"},
		{"args", `{"custom_args":["--token=secret-value"]}`, "custom_args"},
		{"null MCP", `{"mcp_config":null}`, ""},
		{"empty MCP", `{"mcp_config":{}}`, ""},
		{"MCP", `{"mcp_config":{"private-server":"secret-value"}}`, "mcp_config"},
		{"MCP array", `{"mcp_config":[]}`, "mcp_config"},
		{"model", `{"model":"private-model"}`, "model"},
		{"thinking", `{"thinking_level":"private-level"}`, "thinking_level"},
		{"tier", `{"service_tier":"private-tier"}`, "service_tier"},
		{"first override", `{"custom_args":["private-arg"],"model":"private-model"}`, "custom_args"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &claimedTask{RuntimeID: "runtime", WorkspaceID: workspaceID, AuthToken: "mat_test", QuickCreatePrompt: "draft"}
			if err := json.Unmarshal([]byte(tc.agent), &task.Agent); err != nil {
				t.Fatal(err)
			}
			task.Agent.RuntimeConfig = json.RawMessage(`{"qoder_agent_id":"agent_1"}`)
			_, err := b.prepare(t.Context(), task)
			if tc.field == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || err.Error() != overrideMessage+tc.field {
				t.Fatalf("expected only field %q, got %v", tc.field, err)
			}
		})
	}
}

func TestPrepareMissingAgentAndTools(t *testing.T) {
	b := &Bridge{state: &journal{RuntimeID: "runtime"}, cfg: Config{WorkspaceID: workspaceID}}
	task := &claimedTask{RuntimeID: "runtime", WorkspaceID: workspaceID, AuthToken: "mat_test", QuickCreatePrompt: "draft"}
	if _, err := b.prepare(t.Context(), task); err == nil || !strings.Contains(err.Error(), "associate an agent") {
		t.Fatalf("missing agent: %v", err)
	}
	task.Agent = &claimedAgent{Model: "private-model"}
	for _, field := range []string{"remote_mcp_connections", "connected_apps", "plugin_hook_tools"} {
		withTool := *task
		if err := json.Unmarshal([]byte(`{"`+field+`":[{"name":"private-tool"}]}`), &withTool); err != nil {
			t.Fatal(err)
		}
		if _, err := b.prepare(t.Context(), &withTool); err == nil || err.Error() != "Multica connected apps and runtime MCP tools are not supported by the Qoder bridge" {
			t.Fatalf("%s must precede overrides: %v", field, err)
		}
	}
}
