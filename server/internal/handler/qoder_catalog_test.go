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
			_, _ = w.Write([]byte(`{"data":[{"id":"env_first","name":"Web","config":{"secret":"do-not-expose"}},{"id":"env_archived","name":"Archived","archived_at":"2026-01-01"}],"has_more":true,"last_id":"env_archived","next_page":{"unused":true}}`))
		} else {
			if r.URL.Query().Get("after_id") != "env_archived" || r.URL.Query().Has("page") {
				t.Error("missing pagination cursor")
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"env_second","name":"Build"}],"has_more":false}`))
		}
	}))
	defer server.Close()
	items, err := fetchManagedCloudCatalog(context.Background(), "qoder_cloud", server.URL, "private-token", "environments")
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
		if _, err := fetchManagedCloudCatalog(context.Background(), "qoder_cloud", server.URL, "private-token", "environments"); err == nil {
			t.Errorf("accepted %s", body)
		}
		server.Close()
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "private-token", 401) }))
	defer server.Close()
	_, err := fetchManagedCloudCatalog(context.Background(), "qoder_cloud", server.URL, "private-token", "agents")
	if err == nil || strings.Contains(err.Error(), "private-token") {
		t.Fatal("provider error was not redacted")
	}
}

func TestQoderOverridesRejectedAtSave(t *testing.T) {
	if err := (managedCloudOverrides{mcpConfig: json.RawMessage(`{}`)}).validate("qoder_cloud"); err != nil {
		t.Fatalf("empty overrides rejected: %v", err)
	}
	for name, o := range map[string]managedCloudOverrides{
		"skills":         {skills: 1},
		"custom env":     {customEnv: 1},
		"custom args":    {customArgs: 1},
		"mcp config":     {mcpConfig: json.RawMessage(`{"mcpServers":{}}`)},
		"model":          {model: "gpt"},
		"thinking level": {thinkingLevel: "high"},
		"service tier":   {serviceTier: "priority"},
	} {
		if err := o.validate("qoder_cloud"); err == nil {
			t.Errorf("%s accepted for a Qoder agent", name)
		}
	}
}

func TestAgentsAPIOverridesAllowWorkspaceSkills(t *testing.T) {
	if err := (managedCloudOverrides{skills: 1}).validate("agents_api"); err != nil {
		t.Fatalf("workspace skill rejected: %v", err)
	}
	err := (managedCloudOverrides{skills: 1, model: "override"}).validate("agents_api")
	if err == nil || strings.Contains(err.Error(), "skills") {
		t.Fatalf("expected error limited to execution settings, got %v", err)
	}
}

func TestQoderCatalogForbiddenIsBadGateway(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "private upstream details", http.StatusForbidden)
	}))
	defer server.Close()
	_, err := fetchManagedCloudCatalog(context.Background(), qoderProviderID, server.URL, "fixture-token", "agents")
	if err == nil {
		t.Fatal("expected catalog error")
	}
	rec := httptest.NewRecorder()
	writeManagedCloudError(rec, http.StatusBadGateway, err)
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "private upstream details") || strings.Contains(rec.Body.String(), "agents_api_forbidden") {
		t.Fatalf("unexpected Qoder catalog error: %d %s", rec.Code, rec.Body.String())
	}
}
