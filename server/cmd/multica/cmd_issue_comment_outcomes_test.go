package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestCommentAddReportsRefusedMentionsWithoutRetrying(t *testing.T) {
	const issueID = "11111111-1111-4111-8111-111111111111"
	const agentID = "22222222-2222-4222-8222-222222222222"
	for _, tc := range []struct {
		name, output string
		replayed     bool
		legacy       bool
	}{
		{name: "table", output: "table"},
		{name: "json", output: "json"},
		{name: "replayed receipt", output: "table", replayed: true},
		{name: "older response", output: "table", legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := map[string]any{"id": "comment-1"}
			if !tc.legacy {
				response["trigger_outcomes"] = []any{map[string]any{
					"target_type": "agent", "target_id": agentID,
					"status": "blocked", "reason_code": "target_not_found_or_no_permission",
				}}
			}
			posts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/issues/"+issueID:
					_ = json.NewEncoder(w).Encode(map[string]any{"id": issueID, "identifier": "TST-1"})
				case r.Method == http.MethodPost && r.URL.Path == "/api/issues/"+issueID+"/comments":
					posts++
					if tc.replayed {
						w.Header().Set("Idempotent-Replayed", "true")
					}
					_ = json.NewEncoder(w).Encode(response)
				default:
					t.Errorf("unexpected API request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			setCLITestServerEnv(t, server.URL)
			t.Setenv("MULTICA_TASK_ID", "")
			t.Setenv("MULTICA_AGENT_ID", "")
			cmd := newIssueCommentAddTestCmd()
			_ = cmd.Flags().Set("content", "[@Worker](mention://agent/"+agentID+") Please review.")
			_ = cmd.Flags().Set("output", tc.output)
			stderr := captureStderr(t)
			defer stderr.restore()
			stdout, err := captureStdout(t, func() error { return runIssueCommentAdd(cmd, []string{issueID}) })
			if err != nil {
				t.Fatalf("saved comment must not fail and invite a duplicate: %v", err)
			}
			if posts != 1 {
				t.Fatalf("posted %d times, want one", posts)
			}
			report := stderr.read()
			if tc.legacy {
				if strings.Contains(report, "Warning:") {
					t.Fatalf("older response gained a false warning: %s", report)
				}
			} else if !strings.Contains(report, agentID) || !strings.Contains(report, "target_not_found_or_no_permission") {
				t.Fatalf("saved comment hid its refused mention: %s", report)
			}
			if tc.replayed && !strings.Contains(report, "already posted") {
				t.Fatalf("replay lost its existing receipt: %s", report)
			}
			if tc.output == "json" {
				var got map[string]any
				if err := json.Unmarshal([]byte(stdout), &got); err != nil || !reflect.DeepEqual(got, response) {
					t.Fatalf("JSON stdout changed: %q (%v)", stdout, err)
				}
			} else if stdout != "" {
				t.Fatalf("table mode gained stdout data: %q", stdout)
			}
		})
	}
}

func TestCommentTriggerFailureReport(t *testing.T) {
	outcome := func(kind, id, status, reason string) map[string]any {
		return map[string]any{"target_type": kind, "target_id": id, "status": status, "reason_code": reason}
	}
	for _, tc := range []struct {
		name     string
		result   map[string]any
		reported map[string]bool
		count    int
		want     []string
		omit     []string
	}{
		{name: "older response"},
		{name: "malformed collection", result: map[string]any{"trigger_outcomes": "invalid"}},
		{name: "malformed entries", result: map[string]any{"trigger_outcomes": []any{nil, "invalid", 42, map[string]any{}}}},
		{
			name: "mixed admission results", count: 2,
			result: map[string]any{"trigger_outcomes": []any{
				outcome("agent", "blocked-agent", "blocked", "target_not_found_or_no_permission"),
				outcome("squad", "failed-squad", "failed", "internal_error"),
				outcome("agent", "queued-agent", "queued", "queued"),
				outcome("agent", "coalesced-agent", "coalesced", "coalesced"),
				outcome("agent", "deferred-agent", "deferred", "already_active"),
				outcome("agent", "steered-agent", "steered", ""),
				outcome("agent", "future-agent", "future_status", ""),
			}},
			want: []string{"agent mention blocked-agent", "target_not_found_or_no_permission", "squad mention failed-squad", "internal_error"},
			omit: []string{"queued-agent", "coalesced-agent", "deferred-agent", "steered-agent", "future-agent"},
		},
		{
			name: "steering covers only the reported agent", count: 2, reported: map[string]bool{"same-id": true},
			result: map[string]any{"trigger_outcomes": []any{
				outcome("agent", "same-id", "blocked", "already_reported"),
				outcome("squad", "same-id", "blocked", "squad_refused"),
				outcome("agent", "other-agent", "failed", "internal_error"),
			}},
			want: []string{"squad mention same-id", "squad_refused", "agent mention other-agent"},
			omit: []string{"agent mention same-id", "already_reported"},
		},
		{
			name: "missing optional details", count: 1,
			result: map[string]any{"trigger_outcomes": []any{map[string]any{"status": "blocked"}}},
			want:   []string{"mention was not triggered", "(blocked)"}, omit: []string{"<nil>"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var report strings.Builder
			reportCommentTriggerFailures(&report, tc.result, tc.reported)
			text := report.String()
			if got := strings.Count(text, "Warning:"); got != tc.count {
				t.Fatalf("warnings = %d, want %d: %s", got, tc.count, text)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("warning omitted %q: %s", want, text)
				}
			}
			for _, omit := range tc.omit {
				if strings.Contains(text, omit) {
					t.Errorf("unexpected warning for %q: %s", omit, text)
				}
			}
		})
	}
}

func TestCommentReceiptAvoidsDuplicateSteerWarnings(t *testing.T) {
	for _, status := range []string{"blocked", "failed"} {
		for _, replayed := range []bool{false, true} {
			t.Run(status+"/replayed="+fmt.Sprint(replayed), func(t *testing.T) {
				cmd := newIssueCommentAddTestCmd()
				_ = cmd.Flags().Set("output", "table")
				stderr := captureStderr(t)
				defer stderr.restore()
				result := map[string]any{"trigger_outcomes": []any{
					map[string]any{"target_type": "agent", "target_id": "agent-id", "status": status, "reason_code": "target_not_found_or_no_permission"},
					map[string]any{"target_type": "squad", "target_id": "squad-id", "status": "blocked", "reason_code": "target_unavailable"},
				}}
				err := finishIssueCommentAdd(cmd, "TST-1", []steerTarget{{TaskID: "task-id", AgentID: "agent-id", AgentName: "Worker"}}, result, replayed)
				if err != nil {
					t.Fatal(err)
				}
				report := stderr.read()
				wantWarnings := 1
				if replayed {
					wantWarnings = 2
					if strings.Contains(report, "Not steered run") || strings.Contains(report, "Steered run") {
						t.Fatalf("replayed receipt implied another steering attempt: %s", report)
					}
				} else if !strings.Contains(report, "Not steered run task-id (Worker): "+status) || strings.Contains(report, "Warning: agent mention") {
					t.Fatalf("steering refusal was missing or duplicated: %s", report)
				}
				if strings.Count(report, "Warning:") != wantWarnings || !strings.Contains(report, "squad-id") || strings.Contains(report, "follow-up run") {
					t.Fatalf("refusal report = %s", report)
				}
			})
		}
	}
}
