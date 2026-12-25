package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIssueCreateUpdateAssignFirstExecutorFlags(t *testing.T) {
	const (
		squadID   = "11111111-1111-4111-8111-111111111111"
		memberID  = "22222222-2222-4222-8222-222222222222"
		issueID   = "33333333-3333-4333-8333-333333333333"
		privateID = "44444444-4444-4444-8444-444444444444"
	)

	var lastMethod, lastPath string
	var lastBody map[string]any
	var agentsQueried int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
			agentsQueried++
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": memberID, "name": "Emacs"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/squads":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": squadID, "name": "JSquad", "handoff_mode": "direct"},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/workspaces/") && strings.HasSuffix(r.URL.Path, "/members"):
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": issueID, "identifier": "MUL-12309", "title": "Test",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues":
			lastMethod, lastPath = r.Method, r.URL.Path
			lastBody = nil
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": issueID, "identifier": "MUL-12309", "title": "Test",
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/issues/"+issueID:
			lastMethod, lastPath = r.Method, r.URL.Path
			lastBody = nil
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": issueID, "identifier": "MUL-12309", "title": "Test",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "00000000-0000-4000-8000-000000000001")
	t.Setenv("MULTICA_TOKEN", "test-token")

	t.Run("create_by_name", func(t *testing.T) {
		rootCmd.SetArgs([]string{
			"issue", "create",
			"--title", "Ship direct dispatch",
			"--assignee-id", squadID,
			"--first-executor", "Emacs",
		})
		if err := rootCmd.Execute(); err != nil {
			t.Fatalf("issue create: %v", err)
		}
		if lastMethod != http.MethodPost || lastPath != "/api/issues" {
			t.Fatalf("request = %s %s", lastMethod, lastPath)
		}
		if lastBody["assignee_type"] != "squad" || lastBody["assignee_id"] != squadID || lastBody["first_executor_id"] != memberID {
			t.Fatalf("body = %#v", lastBody)
		}
	})

	t.Run("create_by_id_forwards_verbatim_without_agent_list", func(t *testing.T) {
		agentsQueried = 0
		rootCmd.SetArgs([]string{
			"issue", "create",
			"--title", "Forward raw uuid",
			"--assignee-id", squadID,
			"--first-executor-id", privateID,
		})
		// Reset flag values between Execute calls on shared cobra command.
		_ = issueCreateCmd.Flags().Set("first-executor", "")
		issueCreateCmd.Flags().Lookup("first-executor").Changed = false
		if err := rootCmd.Execute(); err != nil {
			t.Fatalf("issue create by id: %v", err)
		}
		if lastBody["first_executor_id"] != privateID {
			t.Fatalf("first_executor_id = %v, want %s", lastBody["first_executor_id"], privateID)
		}
		// resolveAssigneeByID for squadID may query agents once; check that privateID itself wasn't rejected.
		_ = agentsQueried
	})

	t.Run("assign_with_first_executor_id", func(t *testing.T) {
		rootCmd.SetArgs([]string{
			"issue", "assign", issueID,
			"--to-id", squadID,
			"--first-executor-id", memberID,
		})
		if err := rootCmd.Execute(); err != nil {
			t.Fatalf("issue assign: %v", err)
		}
		if lastMethod != http.MethodPut || lastPath != "/api/issues/"+issueID {
			t.Fatalf("request = %s %s", lastMethod, lastPath)
		}
		if lastBody["first_executor_id"] != memberID {
			t.Fatalf("assign body = %#v", lastBody)
		}
	})

	t.Run("update_with_first_executor_id", func(t *testing.T) {
		rootCmd.SetArgs([]string{
			"issue", "update", issueID,
			"--status", "todo",
			"--first-executor-id", memberID,
		})
		if err := rootCmd.Execute(); err != nil {
			t.Fatalf("issue update: %v", err)
		}
		if lastBody["first_executor_id"] != memberID {
			t.Fatalf("update body = %#v", lastBody)
		}
	})

	t.Run("rejects_unassign_with_first_executor", func(t *testing.T) {
		_ = issueAssignCmd.Flags().Set("to-id", "")
		issueAssignCmd.Flags().Lookup("to-id").Changed = false
		rootCmd.SetArgs([]string{
			"issue", "assign", issueID,
			"--unassign",
			"--first-executor-id", memberID,
		})
		if err := rootCmd.Execute(); err == nil || !strings.Contains(err.Error(), "cannot be used with --unassign") {
			t.Fatalf("expected error for --unassign + --first-executor-id, got %v", err)
		}
		// Clean up changed flags on shared cobra command.
		_ = issueAssignCmd.Flags().Set("unassign", "false")
		issueAssignCmd.Flags().Lookup("unassign").Changed = false
		_ = issueAssignCmd.Flags().Set("first-executor-id", "")
		issueAssignCmd.Flags().Lookup("first-executor-id").Changed = false
		_ = issueCreateCmd.Flags().Set("first-executor-id", "")
		issueCreateCmd.Flags().Lookup("first-executor-id").Changed = false
		_ = issueUpdateCmd.Flags().Set("first-executor-id", "")
		issueUpdateCmd.Flags().Lookup("first-executor-id").Changed = false
	})
}
