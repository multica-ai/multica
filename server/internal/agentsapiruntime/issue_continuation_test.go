package agentsapiruntime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIssueContinuationOnlySendsChangedContext(t *testing.T) {
	description := "Original issue requirements"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/issues/issue-a" {
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{"title":"Issue title","description":%q}`, description)
	}))
	defer s.Close()
	const workspace = "a0000000-0000-4000-8000-000000000001"
	b, err := New(Config{MulticaURL: s.URL, APIURL: s.URL, MulticaToken: "test", APIToken: "test",
		WorkspaceID: workspace, StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.state = &journal{RuntimeID: "runtime"}
	claim := &claimedTask{
		ID: "task-a", IssueID: "issue-a", IssueIdentifier: "TEST-1", RuntimeID: "runtime",
		WorkspaceID: workspace, AuthToken: "mat_test", WorkspaceContext: "Workspace background",
		ProjectDescription: "Project background",
		Agent:              &claimedAgent{ID: "a-1", RuntimeConfig: json.RawMessage(`{"agent_id":"agent_a","environment_id":"env_a"}`)},
	}
	first, err := b.prepare(t.Context(), claim)
	if err != nil {
		t.Fatal(err)
	}
	first.SessionID, first.Started = "sess_old", true
	b.rememberIssueContext(first)
	claim.ID, claim.PriorSessionID = "task-b", "sess_old"
	claim.IssueStateDeltaKnown = true
	claim.TriggerCommentContent = "Please review the existing patch"
	second, err := b.prepare(t.Context(), claim)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(second.Prompt, description) || !strings.Contains(second.ContinuationPrompt, claim.TriggerCommentContent) ||
		strings.Contains(second.ContinuationPrompt, description) || strings.Contains(second.ContinuationPrompt, "Project background") ||
		strings.Contains(second.ContinuationPrompt, "Complete the following Multica issue") {
		t.Fatalf("full prompt: %q\ncontinuation: %q", second.Prompt, second.ContinuationPrompt)
	}
	description = ""
	claim.IssueChangedFields = []string{"description"}
	cleared, err := b.prepare(t.Context(), claim)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cleared.ContinuationPrompt, "Issue description was cleared.") {
		t.Fatalf("cleared description was omitted: %q", cleared.ContinuationPrompt)
	}
	claim.PriorSessionID = "sess_unknown"
	unverified, err := b.prepare(t.Context(), claim)
	if err != nil {
		t.Fatal(err)
	}
	if unverified.ContinuationPrompt != "" || !strings.Contains(unverified.Prompt, "Project background") {
		t.Fatal("unverified session must get full context")
	}
}

func TestIssueSessionInitializesFixedInstructionsOrSupportsOldServer(t *testing.T) {
	for _, supported := range []bool{true, false} {
		t.Run(fmt.Sprintf("supported=%t", supported), func(t *testing.T) {
			var creates int
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				creates++
				has := body["additional_system_instructions"] == issueBridgeInstructions
				if (creates == 1) != has {
					t.Errorf("attempt %d: initialization instructions present = %t", creates, has)
				}
				if !supported && has {
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error":{"type":"invalid_request_error","message":"Invalid Session fields"}}`)
					return
				}
				fmt.Fprint(w, `{"id":"sess_new"}`)
			}))
			defer s.Close()
			b, err := New(Config{MulticaURL: s.URL, APIURL: s.URL, MulticaToken: "test", APIToken: "test",
				WorkspaceID: "a0000000-0000-4000-8000-000000000001", StateDir: t.TempDir()}, nil)
			if err != nil {
				t.Fatal(err)
			}
			r := &run{TaskID: "task-a", AgentID: "agent_a", EnvironmentID: "env_a", Prompt: issueBridgeInstructions + "\nIssue requirements",
				IssueContext: &issueContextDigest{IssueID: "issue-a"}}
			b.state = &journal{Runs: []*run{r}}
			if err := b.createSession(t.Context(), r, nil, ""); err != nil {
				t.Fatal(err)
			}
			wantAttempts := 1
			if !supported {
				wantAttempts = 2
			}
			if creates != wantAttempts || r.SessionID != "sess_new" || strings.Contains(r.Prompt, issueBridgeInstructions) == supported ||
				!strings.Contains(r.Prompt, "Issue requirements") {
				t.Fatalf("creates=%d phase=%s session=%s prompt=%q", creates, r.Phase, r.SessionID, r.Prompt)
			}
		})
	}
}
