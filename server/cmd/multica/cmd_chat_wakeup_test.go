package main

import (
	"strings"
	"testing"
)

func TestChatWakeupContinueOnBlocked(t *testing.T) {
	const issue = "a57c0511-1ebc-471d-a314-438ca16cc75d"
	for _, tc := range []struct {
		name          string
		args          []string
		want, invalid bool
	}{
		{"one-shot", []string{"--until-issues", issue}, false, false},
		{"continue", []string{"--until-issues", issue, "--continue-on-blocked"}, true, false},
		{"other condition", []string{"--until-issue", issue, "--continue-on-blocked"}, false, true},
		{"disabled", []string{"--until-issues", issue, "--wake-on-blocked=false", "--continue-on-blocked"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, _, err := newChatWakeupCommand().Find([]string{"create"})
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.ParseFlags(tc.args); err != nil {
				t.Fatal(err)
			}
			cond, err := chatWakeupConditionFromFlags(t.Context(), cmd, nil)
			if tc.invalid {
				if err == nil || !strings.Contains(err.Error(), "--continue-on-blocked") {
					t.Fatalf("invalid flags: %v", err)
				}
				return
			}
			if err != nil || cond["wake_on_blocked"] != true || cond["state"] != "ready" {
				t.Fatalf("condition = %v, err = %v", cond, err)
			}
			if value, sent := cond["continue_on_blocked"]; sent != tc.want || (sent && value != true) {
				t.Fatalf("unexpected opt-in field in %v", cond)
			}
		})
	}
}
