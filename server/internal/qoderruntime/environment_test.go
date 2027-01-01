package qoderruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseAgentConfigEnvironment(t *testing.T) {
	cfg, err := ParseAgentConfig(json.RawMessage(`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_2"}`))
	if err != nil || cfg.EnvironmentID != "env_2" {
		t.Fatalf("valid environment rejected: %+v, %v", cfg, err)
	}
	for _, raw := range []string{
		`{"qoder_agent_id":"agent_1","qoder_environment_id":"agent_2"}`,
		`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_"}`,
		`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_2/../x"}`,
		`{"qoder_agent_id":"agent_1","qoder_environment_id":1}`,
	} {
		if _, err := ParseAgentConfig(json.RawMessage(raw)); err == nil {
			t.Errorf("invalid environment accepted: %s", raw)
		}
	}
}

func TestAgentEnvironmentOverridesConnectionDefault(t *testing.T) {
	h := setup(t)
	h.task.Agent.RuntimeConfig = json.RawMessage(`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_2"}`)
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.sessionEnvironment != "env_2" || h.sessionMetadata[environmentMetadataKey] != "env_2" {
		t.Fatalf("session used environment %q metadata %v", h.sessionEnvironment, h.sessionMetadata)
	}
	restored, err := readJournal(h.b.path, "test")
	if err != nil {
		t.Fatal(err)
	}
	run := restored.first()
	if run == nil || run.EnvironmentID != "env_2" || run.EnvironmentSource != "agent" {
		t.Fatalf("resolved environment not journaled: %#v", run)
	}
}

func TestAgentEnvironmentIgnoredWhenDisabled(t *testing.T) {
	h := setup(t)
	h.b.cfg.AgentEnvironmentsEnabled = false
	h.task.Agent.RuntimeConfig = json.RawMessage(`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_2"}`)
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.sessionEnvironment != "env_1" || h.sessionMetadata[environmentMetadataKey] != "env_1" {
		t.Fatalf("disabled override used environment %q", h.sessionEnvironment)
	}
	restored, err := readJournal(h.b.path, "test")
	if err != nil {
		t.Fatal(err)
	}
	run := restored.first()
	if run == nil || run.EnvironmentID != "env_1" || run.EnvironmentSource != "connection_default" {
		t.Fatalf("disabled override resolved to %#v", run)
	}
}

func TestLegacyJournalUsesConnectionDefaultEnvironment(t *testing.T) {
	h := setup(t)
	h.b.state.Runs = []*run{{TaskID: "task-1", Phase: "prepared", Deadline: time.Now().Add(time.Hour), AgentID: "agent_1"}}
	if err := h.b.persist(); err != nil {
		t.Fatal(err)
	}
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.sessionEnvironment != "env_1" {
		t.Fatalf("legacy journal used environment %q", h.sessionEnvironment)
	}
}

func TestFollowUpEnvironmentSemantics(t *testing.T) {
	t.Run("reuses a session in the same environment", func(t *testing.T) {
		first := newTask("task-1", "")
		first.Agent.RuntimeConfig = json.RawMessage(`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_2"}`)
		h := setupMulti(t, 1, first)
		ctx := context.Background()
		if err := h.b.step(ctx); err != nil {
			t.Fatal(err)
		}
		h.finish("sess_new_1")
		if err := h.b.step(ctx); err != nil {
			t.Fatal(err)
		}
		second := newTask("task-2", "sess_new_1")
		second.Agent.RuntimeConfig = json.RawMessage(`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_2"}`)
		h.queue = append(h.queue, second)
		if err := h.b.step(ctx); err != nil {
			t.Fatal(err)
		}
		if h.creates != 1 || len(h.sentTo) != 2 || h.sentTo[1] != "sess_new_1" {
			t.Fatalf("same-environment follow-up did not reuse: creates=%d sentTo=%v", h.creates, h.sentTo)
		}
		if h.environment["sess_new_1"] != "env_2" {
			t.Fatalf("created session environment = %q", h.environment["sess_new_1"])
		}
	})

	t.Run("does not reuse across environments", func(t *testing.T) {
		first := newTask("task-1", "")
		first.Agent.RuntimeConfig = json.RawMessage(`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_2"}`)
		h := setupMulti(t, 1, first)
		ctx := context.Background()
		if err := h.b.step(ctx); err != nil {
			t.Fatal(err)
		}
		h.finish("sess_new_1")
		if err := h.b.step(ctx); err != nil {
			t.Fatal(err)
		}
		second := newTask("task-2", "sess_new_1")
		second.Agent.RuntimeConfig = json.RawMessage(`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_3"}`)
		h.queue = append(h.queue, second)
		if err := h.b.step(ctx); err != nil {
			t.Fatal(err)
		}
		if h.creates != 2 || len(h.sentTo) != 2 || h.sentTo[1] != "sess_new_2" {
			t.Fatalf("cross-environment follow-up reused: creates=%d sentTo=%v", h.creates, h.sentTo)
		}
		if h.environment["sess_new_2"] != "env_3" {
			t.Fatalf("new session environment = %q", h.environment["sess_new_2"])
		}
	})
}

func TestCreateSessionUnavailableEnvironmentReportsReason(t *testing.T) {
	h := setup(t)
	h.task.Agent.RuntimeConfig = json.RawMessage(`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_missing"}`)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"type":"not_found_error","message":"environment not found"}}`))
	}))
	defer bad.Close()
	h.b.qoder.base = bad.URL
	if err := h.b.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.failure == nil || h.status != "failed" {
		t.Fatalf("missing environment did not fail run: %#v", h.failure)
	}
	message, _ := h.failure["error"].(string)
	if !contains(message, "agent_1") || !contains(message, "env_missing") || !contains(message, "unavailable") {
		t.Fatalf("failure did not explain agent and environment: %q", message)
	}
}

func TestCheckRejectsArchivedConnectionEnvironment(t *testing.T) {
	h := setup(t)
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"id": workspaceID})
	}))
	defer m.Close()
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Qoder returns archived environments with a 200 response and archived_at set.
		json.NewEncoder(w).Encode(map[string]any{"id": "env_1", "type": "environment", "config": map[string]string{"type": "cloud"}, "archived_at": "2026-01-01T00:00:00Z"})
	}))
	defer q.Close()
	h.b.multica.base = m.URL
	h.b.qoder.base = q.URL
	if err := h.b.Check(context.Background()); err == nil || !contains(err.Error(), "archived") {
		t.Fatalf("archived connection environment accepted: %v", err)
	}
}

func contains(value, needle string) bool {
	for i := 0; i+len(needle) <= len(value); i++ {
		if value[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
