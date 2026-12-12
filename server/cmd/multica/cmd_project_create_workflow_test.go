package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProjectCreateWorkflowFlag(t *testing.T) {
	if projectCreateCmd.Flags().Lookup("workflow") == nil {
		t.Fatal("project create does not accept --workflow")
	}
}

func TestRunProjectCreateWorkflow(t *testing.T) {
	for _, tt := range []struct {
		name       string
		ref        string
		set        bool
		lookupCode int
		wantID     string
		wantError  string
	}{
		{name: "omitted"},
		{name: "default", ref: "default", set: true},
		{name: "normalized default", ref: " DEFAULT ", set: true},
		{name: "name", ref: "Review flow", set: true, wantID: testWorkflowUUID},
		{name: "UUID", ref: testWorkflowUUID, set: true, wantID: testWorkflowUUID},
		{name: "prefix", ref: "22222222", set: true, wantID: testWorkflowUUID},
		{name: "unknown", ref: "Missing flow", set: true, wantError: "resolve workflow"},
		{name: "ambiguous prefix", ref: "2222", set: true, wantError: "resolve workflow"},
		{name: "blank", ref: "  ", set: true, wantError: "workflow is required"},
		{name: "forbidden lookup", ref: "Review flow", set: true, lookupCode: http.StatusForbidden, wantError: "resolve workflow"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var created map[string]any
			lookups, creates := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/issue-workflows"):
					lookups++
					if tt.lookupCode != 0 {
						w.WriteHeader(tt.lookupCode)
						_ = json.NewEncoder(w).Encode(map[string]any{"error": "workflow access denied"})
						return
					}
					workflow := map[string]any{"id": testWorkflowUUID, "name": "Review flow", "is_default": false}
					if r.URL.Path == "/api/issue-workflows/"+testWorkflowUUID {
						_ = json.NewEncoder(w).Encode(workflow)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"workflows": []any{
						workflow,
						map[string]any{"id": "22229999-9999-4999-8999-999999999999", "name": "Other flow"},
					}, "total": 2})
				case r.Method == http.MethodPost && r.URL.Path == "/api/projects":
					creates++
					if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
						t.Errorf("decode project: %v", err)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"id": testProjectUUID, "title": "Release"})
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")
			cmd := newProjectCreateVisibilityTestCmd()
			cmd.Flags().String("workflow", "", "")
			_ = cmd.Flags().Set("title", "Release")
			if tt.set {
				_ = cmd.Flags().Set("workflow", tt.ref)
			}
			err := runProjectCreate(cmd, nil)
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("error = %v, want %q", err, tt.wantError)
				}
				if creates != 0 {
					t.Fatalf("invalid workflow created %d project(s)", creates)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if creates != 1 || created["title"] != "Release" {
				t.Fatalf("creates = %d, payload = %#v", creates, created)
			}
			if tt.wantID != "" {
				if created["workflow_id"] != tt.wantID {
					t.Fatalf("workflow_id = %v, want %s", created["workflow_id"], tt.wantID)
				}
			} else {
				if _, exists := created["workflow_id"]; exists {
					t.Fatalf("default workflow must be omitted: %#v", created)
				}
				if lookups != 0 {
					t.Fatalf("default creation made %d workflow lookup(s)", lookups)
				}
			}
		})
	}
}
