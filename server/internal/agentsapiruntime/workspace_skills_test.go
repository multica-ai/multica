package agentsapiruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkspaceSkillCatalogFromClaim(t *testing.T) {
	const id = "c8888800-0000-4000-8000-000000000001"
	hash := "sha256:" + strings.Repeat("1", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/environments/env_local" {
			t.Errorf("unexpected fetch during preparation: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"id":"env_local","config":{"type":"self_hosted"}}`))
	}))
	defer server.Close()
	remote, err := newAPI(server.URL, "test", "")
	if err != nil {
		t.Fatal(err)
	}
	b := &Bridge{cfg: Config{WorkspaceID: "workspace", PassTokenViaEnvironment: true}, state: &journal{RuntimeID: "runtime"}, remote: remote}
	task := &claimedTask{ID: "task", WorkspaceID: "workspace", RuntimeID: "runtime", ChatSessionID: "chat", AuthToken: "mat_test", Agent: &claimedAgent{RuntimeConfig: json.RawMessage(`{"agent_id":"agent_a","environment_id":"env_local"}`), SkillRefs: []claimedSkill{
		{ID: "platform", Source: "builtin", Name: "builtin-platform"},
		{ID: id, Source: "workspace", Name: "receipt", Description: "Read a team receipt", Hash: hash},
	}}}
	// Exercise both fields on the wire: only the versioned references on this claim apply.
	if err := json.Unmarshal([]byte(`{"skills":[{"id":"c8888800-0000-4000-8000-000000000002","source":"workspace","name":"old-skill"}]}`), task.Agent); err != nil {
		t.Fatal(err)
	}
	r, err := b.prepare(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Read a team receipt", "multica skill download " + id + " --hash " + hash} {
		if !strings.Contains(r.Prompt, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(r.Prompt, "builtin-platform") || strings.Contains(r.Prompt, "old-skill") || strings.Contains(r.Prompt, task.AuthToken) {
		t.Fatal("unexpected built-in or credential in prompt")
	}
	b.cfg.PassTokenViaEnvironment = false
	task.ChatMessage = "Hello"
	r, err = b.prepare(context.Background(), task)
	if err != nil {
		t.Fatalf("a bound skill without a task credential blocked ordinary chat: %v", err)
	}
	if !strings.Contains(r.Prompt, task.ChatMessage) || !strings.Contains(r.Prompt, "Multica task token") ||
		!strings.Contains(r.Prompt, "receipt") || strings.Contains(r.Prompt, "multica skill download") || strings.Contains(r.Prompt, task.AuthToken) {
		t.Fatal("expected a usable chat with a scoped skill configuration notice")
	}

	task.Agent.SkillRefs = nil
	r, err = b.prepare(context.Background(), task)
	if err != nil {
		t.Fatalf("ordinary chat without skill references: %v", err)
	}
	if !strings.Contains(r.Prompt, task.ChatMessage) || strings.Contains(r.Prompt, "old-skill") || strings.Contains(r.Prompt, "Multica task token") {
		t.Fatal("a claim without skill references should have no workspace skill catalog or token notice")
	}
}
