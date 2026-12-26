package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/replyaction"
)

func TestParseAndResolveReplyActions(t *testing.T) {
	dupUUID := "0196a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	memberUUID := "0196a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c"
	wsUUID := "0196a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5d"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/issues/MUL-842":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": dupUUID, "identifier": "MUL-842"})
		case r.URL.Path == "/api/workspaces/"+wsUUID+"/members":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"user_id": memberUUID, "name": "Alice"}})
		case r.URL.Path == "/api/agents":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.URL.Path == "/api/squads":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := cli.NewAPIClient(srv.URL, wsUUID, "test-token")

	actions, err := parseAndResolveReplyActions(context.Background(), client, []string{
		"status=done",
		"duplicate=MUL-842",
		"resolve",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(actions) != 3 {
		t.Fatalf("got %d actions, want 3", len(actions))
	}
	if actions[0].Type != replyaction.TypeSetStatus || actions[0].Status != "done" {
		t.Fatalf("action[0] = %+v", actions[0])
	}
	if actions[1].Type != replyaction.TypeMarkDuplicate || actions[1].DuplicateOfIssueID != dupUUID {
		t.Fatalf("action[1] = %+v", actions[1])
	}
	if actions[2].Type != replyaction.TypeResolveThread {
		t.Fatalf("action[2] = %+v", actions[2])
	}

	assignActions, err := parseAndResolveReplyActions(context.Background(), client, []string{
		"assign=Alice",
		"assign=none",
		"priority=high",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if assignActions[0].AssigneeType != "member" || assignActions[0].AssigneeID != memberUUID {
		t.Fatalf("assign action = %+v", assignActions[0])
	}
	if assignActions[1].AssigneeType != "" || assignActions[1].AssigneeID != "" {
		t.Fatalf("unassign action = %+v", assignActions[1])
	}
	if assignActions[2].Priority != "high" {
		t.Fatalf("priority action = %+v", assignActions[2])
	}
}

func TestParseAndResolveReplyActionsErrors(t *testing.T) {
	client := cli.NewAPIClient("http://127.0.0.1:0", "ws-1", "test-token")
	cases := []struct {
		name    string
		specs   []string
		wantErr string
	}{
		{"too_many", []string{"status=done", "priority=high", "assign=none", "resolve"}, "at most 3"},
		{"missing_eq", []string{"status"}, "expected status=<key>"},
		{"empty_val", []string{"status="}, "value after '='"},
		{"bad_kind", []string{"delete=now"}, "unsupported kind"},
		{"bad_priority", []string{"priority=p0"}, "must be one of"},
		{"duplicate", []string{"resolve", "resolve"}, "duplicate action"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseAndResolveReplyActions(context.Background(), client, tc.specs)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}
