package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMetadataCommandsAndListFilter(t *testing.T) {
	for noun, basePath := range map[string]string{
		"autopilot": "/api/autopilots",
		"agent":     "/api/agents",
		"squad":     "/api/squads",
	} {
		t.Run(noun, func(t *testing.T) { testMetadataCommands(t, noun, basePath) })
	}
}

func testMetadataCommands(t *testing.T, noun, basePath string) {
	const id = "11111111-1111-4111-8111-111111111111"
	var calls []string
	var setBody, listFilter string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			setBody = string(raw)
		case r.URL.Path == basePath:
			listFilter = r.URL.Query().Get("metadata")
			if noun == "autopilot" {
				_ = json.NewEncoder(w).Encode(map[string]any{"autopilots": []any{}, "total": 0})
			} else {
				_ = json.NewEncoder(w).Encode([]any{})
			}
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"tier": 1}})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "22222222-2222-4222-8222-222222222222")
	t.Setenv("MULTICA_TOKEN", "test-token")

	run := func(args ...string) {
		t.Helper()
		rootCmd.SetArgs(args)
		t.Cleanup(func() { rootCmd.SetArgs(nil) })
		if err := rootCmd.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	run(noun, "metadata", "set", id, "--key", "tier", "--value", "1")
	run(noun, "metadata", "delete", id, "--key", "tier")
	run(noun, "list", "--metadata", "team=payments", "--metadata", "tier=1", "--output", "json")

	if setBody != `{"value":1}` {
		t.Errorf("set body = %s, want a typed number", setBody)
	}
	if listFilter != `{"team":"payments","tier":1}` {
		t.Errorf("list filter = %s", listFilter)
	}
	for _, want := range []string{
		"PUT " + basePath + "/" + id + "/metadata/tier",
		"DELETE " + basePath + "/" + id + "/metadata/tier",
	} {
		found := false
		for _, call := range calls {
			found = found || call == want
		}
		if !found {
			t.Errorf("missing call %q in %v", want, calls)
		}
	}
}
