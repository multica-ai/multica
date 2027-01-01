package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQoderCatalogPaginationAndRedaction(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("Authorization") != "Bearer private-token" {
			t.Error("missing credential")
		}
		w.Header().Set("Content-Type", "application/json")
		if requests == 1 {
			_, _ = w.Write([]byte(`{"data":[{"id":"env_first","name":"Web","config":{"secret":"do-not-expose"}},{"id":"env_archived","name":"Archived","archived_at":"2026-01-01"}],"has_more":true,"last_id":"env_archived"}`))
		} else {
			if r.URL.Query().Get("after_id") != "env_archived" {
				t.Error("missing pagination cursor")
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"env_second","name":"Build"}],"has_more":false}`))
		}
	}))
	defer server.Close()
	items, err := fetchQoderCatalog(context.Background(), server.URL, "private-token", "environments")
	if err != nil {
		t.Fatal(err)
	}
	if requests != 2 || len(items) != 2 || items[1].ID != "env_second" {
		t.Fatalf("unexpected catalog: %+v", items)
	}
	raw, _ := json.Marshal(items)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "config") {
		t.Fatal("provider configuration leaked")
	}
}
func TestQoderCatalogRejectsMalformedAndRedactsErrors(t *testing.T) {
	for _, body := range []string{`{}`, `{"data":null}`, `{"data":[{"id":"wrong"}]}`, `{"data":[],"has_more":true}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
		if _, err := fetchQoderCatalog(context.Background(), server.URL, "private-token", "environments"); err == nil {
			t.Errorf("accepted %s", body)
		}
		server.Close()
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "private-token", 401) }))
	defer server.Close()
	_, err := fetchQoderCatalog(context.Background(), server.URL, "private-token", "agents")
	if err == nil || strings.Contains(err.Error(), "private-token") {
		t.Fatal("provider error was not redacted")
	}
}

func TestQoderOverridesRejectedAtSave(t *testing.T) {
	if err := (qoderOverrides{mcpConfig: json.RawMessage(`{}`)}).validate(); err != nil {
		t.Fatalf("empty overrides rejected: %v", err)
	}
	for name, o := range map[string]qoderOverrides{
		"skills":         {skills: 1},
		"custom env":     {customEnv: 1},
		"custom args":    {customArgs: 1},
		"mcp config":     {mcpConfig: json.RawMessage(`{"mcpServers":{}}`)},
		"model":          {model: "gpt"},
		"thinking level": {thinkingLevel: "high"},
		"service tier":   {serviceTier: "priority"},
	} {
		if err := o.validate(); err == nil {
			t.Errorf("%s accepted for a Qoder agent", name)
		}
	}
}

func TestQoderEnvironmentsKeepArchivedAndTypeAndRedactSecrets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-token" {
			t.Error("missing credential")
		}
		if r.URL.Query().Get("include_archived") != "true" {
			t.Error("archived environments were not requested")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"env_cloud","name":"Web","type":"environment","config":{"type":"cloud","secret":"do-not-expose"},"metadata":{"token":"nope"}},{"id":"env_archived","name":"Old","type":"environment","config":{"type":"cloud"},"archived_at":"2026-01-01"},{"id":"env_self","name":"Worker","type":"environment","config":{"type":"self_hosted"}}],"has_more":false}`))
	}))
	defer server.Close()
	items, err := fetchQoderEnvironments(context.Background(), server.URL, "private-token")
	if err != nil {
		t.Fatal(err)
	}
	// Usable cloud environments lead the picker; self-hosted and archived
	// entries keep their details but sort after it.
	if len(items) != 3 || items[0].ID != "env_cloud" || items[0].Type != "cloud" || items[1].ID != "env_self" || items[1].Type != "self_hosted" || items[2].ID != "env_archived" || items[2].ArchivedAt == nil {
		t.Fatalf("unexpected environments: %+v", items)
	}
	raw, _ := json.Marshal(items)
	for _, secret := range []string{"secret", "config", "metadata", "token"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("provider secret %q leaked: %s", secret, raw)
		}
	}
}

func TestQoderCatalogRequestsArchivedEnvironmentsOnlyForEnvironments(t *testing.T) {
	var includeArchived []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		includeArchived = append(includeArchived, r.URL.Query().Get("include_archived"))
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/agents") {
			_, _ = w.Write([]byte(`{"data":[{"id":"agent_1","name":"Agent","type":"agent"}],"has_more":false}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"env_1","name":"Web","type":"environment","config":{"type":"cloud"}}],"has_more":false}`))
	}))
	defer server.Close()
	if _, err := fetchQoderEnvironments(context.Background(), server.URL, "private-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := fetchQoderCatalog(context.Background(), server.URL, "private-token", "agents"); err != nil {
		t.Fatal(err)
	}
	if len(includeArchived) != 2 || includeArchived[0] != "true" || includeArchived[1] != "" {
		t.Fatalf("include_archived requests = %q", includeArchived)
	}
}

func TestQoderConnectionEnvironmentCheckRejectsArchived(t *testing.T) {
	for body, want := range map[string]int{
		`{"id":"env_1","type":"environment","config":{"type":"cloud"}}`:                                      0,
		`{"id":"env_1","archived_at":null}`:                                                                  0,
		`{"id":"env_1","type":"environment","config":{"type":"cloud"},"archived_at":"2026-01-01T00:00:00Z"}`: 400,
		`{"id":"env_other"}`: 502,
		`not json`:           502,
	} {
		if status, _ := checkQoderEnvironmentResponse(strings.NewReader(body), "env_1"); status != want {
			t.Errorf("checkQoderEnvironmentResponse(%s) = %d, want %d", body, status, want)
		}
	}
}

func TestValidateQoderEnvironmentSelection(t *testing.T) {
	archived := "2026-01-01"
	items := []qoderEnvironmentItem{
		{ID: "env_ok", Name: "Web", Type: "cloud"},
		{ID: "env_old", Name: "Old", Type: "cloud", ArchivedAt: &archived},
		{ID: "env_self", Name: "Self", Type: "self_hosted"},
	}
	if err := validateQoderEnvironmentSelection(items, "env_ok"); err != nil {
		t.Fatalf("usable environment rejected: %v", err)
	}
	for _, id := range []string{"env_old", "env_self", "env_missing"} {
		if err := validateQoderEnvironmentSelection(items, id); err == nil {
			t.Errorf("environment %s accepted", id)
		}
	}
}

func TestQoderAgentConfigEnvironmentValidation(t *testing.T) {
	if err := validateQoderAgentConfig([]byte(`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_2"}`)); err != nil {
		t.Fatalf("valid environment rejected: %v", err)
	}
	for _, raw := range []string{
		`{"qoder_agent_id":"agent_1","qoder_environment_id":"agent_2"}`,
		`{"qoder_agent_id":"agent_1","qoder_environment_id":"env_bad/id"}`,
	} {
		if err := validateQoderAgentConfig([]byte(raw)); err == nil {
			t.Errorf("invalid environment accepted: %s", raw)
		}
	}
}
