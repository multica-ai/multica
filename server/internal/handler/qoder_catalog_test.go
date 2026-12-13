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

func TestQoderModelCatalogParseAndRedaction(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer private-token" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":[
			{"id":"ultimate","display_name":"Ultimate","is_enabled":true,"efforts":["low","high"],"default_effort":"high","available_context_windows":[200000,400000],"default_context_window":200000,"max_input_tokens":1000000,"price_factor":1.6,"source":"system"},
			{"id":"disabled","display_name":"Disabled","is_enabled":false},
			{"id":"ultimate","display_name":"Duplicate"}
		],"has_more":false}`))
	}))
	defer server.Close()
	models, err := fetchQoderModels(context.Background(), server.URL, "private-token")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "ultimate" || models[0].DefaultEffort != "high" || len(models[0].AvailableContextWindows) != 2 {
		t.Fatalf("unexpected models: %+v", models)
	}
	raw, _ := json.Marshal(models)
	for _, leaked := range []string{"price_factor", "source", "private-token"} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("sensitive field %q leaked", leaked)
		}
	}
}

func TestQoderModelCatalogErrors(t *testing.T) {
	for _, body := range []string{`{}`, `{"data":null}`, `{"data":[],"has_more":true}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
		if _, err := fetchQoderModels(context.Background(), server.URL, "private-token"); err == nil {
			t.Errorf("accepted %s", body)
		}
		server.Close()
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "private-token", 401) }))
	defer server.Close()
	_, err := fetchQoderModels(context.Background(), server.URL, "private-token")
	if err == nil || strings.Contains(err.Error(), "private-token") {
		t.Fatal("provider error was not redacted")
	}
}

func TestQoderContextWindow(t *testing.T) {
	for _, tc := range []struct {
		raw  any
		want int
		ok   bool
	}{
		{nil, 0, true},
		{json.RawMessage(`{}`), 0, true},
		{json.RawMessage(`{"qoder_context_window":null}`), 0, true},
		{map[string]any{"qoder_context_window": float64(400000)}, 400000, true},
		{[]byte(`{"qoder_context_window":400000}`), 400000, true},
		{json.RawMessage(`{"qoder_context_window":0}`), 0, false},
		{json.RawMessage(`{"qoder_context_window":-1}`), 0, false},
		{json.RawMessage(`{"qoder_context_window":"400000"}`), 0, false},
		{json.RawMessage(`{"qoder_context_window":1.5}`), 0, false},
	} {
		got, err := qoderContextWindow(tc.raw)
		if tc.ok {
			if err != nil || got != tc.want {
				t.Errorf("qoderContextWindow(%s) = %d, %v", tc.raw, got, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("qoderContextWindow(%s) accepted", tc.raw)
		}
	}
}

func TestQoderOverridesRejectedAtSave(t *testing.T) {
	if err := (qoderOverrides{mcpConfig: json.RawMessage(`{}`)}).validate(); err != nil {
		t.Fatalf("empty overrides rejected: %v", err)
	}
	for name, o := range map[string]qoderOverrides{
		"skills":       {skills: 1},
		"custom env":   {customEnv: 1},
		"custom args":  {customArgs: 1},
		"mcp config":   {mcpConfig: json.RawMessage(`{"mcpServers":{}}`)},
		"service tier": {serviceTier: "priority"},
	} {
		if err := o.validate(); err == nil {
			t.Errorf("%s accepted for a Qoder agent", name)
		}
	}
	// Model, effort and context are no longer "overrides" rejected at save;
	// they are session-level patches validated against the model catalog.
	if err := (qoderOverrides{}).validate(); err != nil {
		t.Fatalf("model selection rejected as an override: %v", err)
	}
}
