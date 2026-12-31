package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// GH #12094: a comment saved with a refused mention must say so even when the
// table output prints no body.
func TestFinishIssueCommentAddReportsBlockedMentions(t *testing.T) {
	const steeredID = "33333333-3333-4333-8333-333333333333"
	result := map[string]any{
		"id": "new-comment",
		"trigger_outcomes": []any{
			map[string]any{"target_type": "agent", "target_id": "00000000-0000-0000-0000", "status": "blocked", "reason_code": "target_unavailable"},
			map[string]any{"target_type": "squad", "target_id": "44444444-4444-4444-8444-444444444444", "status": "blocked", "reason_code": "invocation_not_allowed"},
			map[string]any{"target_type": "agent", "target_id": "55555555-5555-4555-8555-555555555555", "status": "queued", "reason_code": "queued"},
			map[string]any{"target_type": "agent", "target_id": steeredID, "status": "blocked", "reason_code": "runtime_unusable"},
		},
	}
	cmd := newIssueCommentAddTestCmd()
	if err := cmd.Flags().Set("output", "table"); err != nil {
		t.Fatal(err)
	}
	stderr := captureStderr(t)
	if err := finishIssueCommentAdd(cmd, "TST-1", []steerTarget{{TaskID: "task-1", AgentID: steeredID, AgentName: "Worker"}}, result, false); err != nil {
		t.Fatal(err)
	}
	got := stderr.read()
	for _, want := range []string{
		"Mention not triggered: agent 00000000-0000-0000-0000 was blocked (target_unavailable).",
		"Mention not triggered: squad 44444444-4444-4444-8444-444444444444 was blocked (invocation_not_allowed).",
		"Not steered run task-1 (Worker): blocked (runtime_unusable)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("stderr missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "55555555") || strings.Count(got, steeredID) != 0 {
		t.Errorf("stderr reported a started or already-reported target:\n%s", got)
	}
}

// A comment that names no one can still be refused by the agent it would have
// started; calling that a mention sends the reader looking for one.
func TestFinishIssueCommentAddReportsImplicitRefusal(t *testing.T) {
	for source, want := range map[string]string{
		"issue_assignee": "Assignee not triggered: agent agent-1 was blocked (invocation_not_allowed).",
		"thread_parent":  "Replied-to agent not triggered: agent agent-1 was blocked (invocation_not_allowed).",
	} {
		t.Run(source, func(t *testing.T) {
			cmd := newIssueCommentAddTestCmd()
			if err := cmd.Flags().Set("output", "table"); err != nil {
				t.Fatal(err)
			}
			stderr := captureStderr(t)
			if err := finishIssueCommentAdd(cmd, "TST-1", nil, map[string]any{
				"no_agent_route": true,
				"trigger_outcomes": []any{
					map[string]any{"target_type": "agent", "target_id": "agent-1", "status": "blocked", "reason_code": "invocation_not_allowed", "source": source},
				},
			}, false); err != nil {
				t.Fatal(err)
			}
			got := stderr.read()
			if !strings.Contains(got, want) {
				t.Errorf("stderr missing %q:\n%s", want, got)
			}
			// "mention the agent" would be refused the same way.
			if strings.Contains(got, "Mention not triggered") || strings.Contains(got, "mention the agent") {
				t.Errorf("stderr blames or suggests a mention:\n%s", got)
			}
		})
	}
}

func TestFinishIssueCommentAddNoAgentRoute(t *testing.T) {
	for _, tc := range []struct {
		name, format     string
		result           map[string]any
		replayed, report bool
	}{
		{"table", "table", map[string]any{"no_agent_route": true}, false, true},
		{"json", "json", map[string]any{"no_agent_route": true}, false, true},
		{"implicit route or older server", "table", map[string]any{}, false, false},
		{"replay", "table", map[string]any{"no_agent_route": true}, true, false},
		{"invalid flag", "table", map[string]any{"no_agent_route": "true"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newIssueCommentAddTestCmd()
			if err := cmd.Flags().Set("output", tc.format); err != nil {
				t.Fatal(err)
			}
			stderr := captureStderr(t)
			out, err := captureStdout(t, func() error {
				return finishIssueCommentAdd(cmd, "TST-1", nil, tc.result, tc.replayed)
			})
			report := stderr.read()
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(report, "triggered no agent") != tc.report {
				t.Fatalf("unexpected stderr %q", report)
			}
			if tc.format == "json" {
				var result map[string]any
				if err := json.Unmarshal([]byte(out), &result); err != nil || result["no_agent_route"] != true {
					t.Fatalf("unexpected JSON %q (%v)", out, err)
				}
			} else if out != "" {
				t.Fatalf("unexpected stdout %q", out)
			}
		})
	}
}
