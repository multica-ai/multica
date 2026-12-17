package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseHandoffLimitFlag(t *testing.T) {
	if v, err := parseHandoffLimitFlag("x", "default"); err != nil || v != nil {
		t.Fatalf("default: %v %v", v, err)
	}
	if v, err := parseHandoffLimitFlag("x", " 250 "); err != nil || v != int64(250) {
		t.Fatalf("250: %v %v", v, err)
	}
	for _, bad := range []string{"0", "-2", "1.5", "abc", ""} {
		if _, err := parseHandoffLimitFlag("x", bad); err == nil {
			t.Fatalf("%q: want an error", bad)
		}
	}
}

// runWorkspaceUpdateAgainst runs `workspace update <id>` with the given flags
// against a fake server that answers with respond and records each request.
func runWorkspaceUpdateAgainst(t *testing.T, flags map[string]string, respond func(body map[string]any) map[string]any) ([]string, []map[string]any, error) {
	t.Helper()
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TOKEN", "test-token")
	var paths []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		paths = append(paths, r.Method+" "+r.URL.Path)
		bodies = append(bodies, body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(respond(body))
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	resetWorkspaceUpdateFlags(t)
	all := []string{"squad-handoff-round-limit", "squad-handoff-daily-limit"}
	reset := func() {
		for _, name := range all {
			_ = workspaceUpdateCmd.Flags().Set(name, "")
			workspaceUpdateCmd.Flags().Lookup(name).Changed = false
		}
		resetWorkspaceUpdateFlags(t)
	}
	reset()
	t.Cleanup(reset)
	for name, v := range flags {
		setStringFlag(t, name, v)
	}
	err := runWorkspaceUpdate(workspaceUpdateCmd, []string{"7f8c1a2e-0000-4000-8000-000000000001"})
	return paths, bodies, err
}

// The regular fields and the limits go in one request, so they are saved
// together or not at all.
func TestWorkspaceUpdateSendsLimitsInOneRequest(t *testing.T) {
	paths, bodies, err := runWorkspaceUpdateAgainst(t,
		map[string]string{"name": "Renamed", "squad-handoff-daily-limit": "80", "squad-handoff-round-limit": "default"},
		func(map[string]any) map[string]any {
			return map[string]any{"id": "ws", "name": "Renamed", "settings": map[string]any{"squad_handoff_daily_limit": 80}}
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != "PATCH /api/workspaces/7f8c1a2e-0000-4000-8000-000000000001" {
		t.Fatalf("requests = %v", paths)
	}
	limits, _ := bodies[0]["squad_handoff_limits"].(map[string]any)
	if bodies[0]["name"] != "Renamed" || len(limits) != 2 || limits["daily_limit"] != float64(80) || limits["round_limit"] != nil {
		t.Fatalf("body = %v", bodies[0])
	}
	if _, ok := bodies[0]["settings"]; ok {
		t.Fatal("must not send a settings snapshot")
	}
}

// A server without the feature ignores squad_handoff_limits; the CLI says so,
// and whether the other fields were saved.
func TestWorkspaceUpdateReportsIgnoredLimits(t *testing.T) {
	oldServer := func(map[string]any) map[string]any {
		return map[string]any{"id": "ws", "name": "Renamed", "settings": map[string]any{}}
	}
	_, _, err := runWorkspaceUpdateAgainst(t, map[string]string{"name": "Renamed", "squad-handoff-daily-limit": "80"}, oldServer)
	if err == nil || !strings.Contains(err.Error(), "other fields were saved") {
		t.Fatalf("with other fields: err = %v", err)
	}
	_, _, err = runWorkspaceUpdateAgainst(t, map[string]string{"squad-handoff-daily-limit": "80"}, oldServer)
	if err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("limits only: err = %v", err)
	}
}
