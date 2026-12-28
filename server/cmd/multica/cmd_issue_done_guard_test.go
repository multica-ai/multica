package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"
)

func TestIssueDonePRGuardCLI(t *testing.T) {
	for _, cmd := range []*cobra.Command{issueUpdateCmd, issueStatusCmd, issueBatchUpdateCmd} {
		if cmd.Flags().Lookup("pr-not-needed-reason") == nil {
			t.Fatalf("%s has no override flag", cmd.CommandPath())
		}
	}
	t.Chdir(t.TempDir())
	const issue = "11111111-1111-4111-8111-111111111111"
	var received map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
				t.Error(err)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": issue, "identifier": "MUL-42", "status": "done"})
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	cmd := newIssueUpdateTestCmd()
	addPRNotNeededFlag(cmd)
	if err := cmd.ParseFlags([]string{"--status", "done", "--pr-not-needed-reason", "  already shipped  "}); err != nil {
		t.Fatal(err)
	}
	if err := runIssueUpdate(cmd, []string{issue}); err != nil {
		t.Fatal(err)
	}
	if received["status"] != "done" || received["pr_not_needed_reason"] != "already shipped" {
		t.Fatalf("update body = %v", received)
	}
}
