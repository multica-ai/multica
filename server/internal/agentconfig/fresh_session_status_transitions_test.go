package agentconfig

import (
	"strings"
	"testing"
)

func TestParseFreshSessionStatusTransitions(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []FreshSessionStatusTransition
	}{
		{name: "missing", raw: `{}`},
		{name: "null", raw: `{"fresh_session_status_transitions": null}`},
		{name: "empty array", raw: `{"fresh_session_status_transitions": []}`},
		{
			name: "valid transitions",
			raw:  `{"fresh_session_status_transitions":[{"from":"in_review","to":"in_progress"},{"from":"in_review","to":"todo"}]}`,
			want: []FreshSessionStatusTransition{
				{From: "in_review", To: "in_progress"},
				{From: "in_review", To: "todo"},
			},
		},
		{name: "wrong type", raw: `{"fresh_session_status_transitions":"in_review"}`},
		{name: "missing destination", raw: `{"fresh_session_status_transitions":[{"from":"in_review"}]}`},
		{name: "same status", raw: `{"fresh_session_status_transitions":[{"from":"in_review","to":"in_review"}]}`},
		{name: "surrounding whitespace", raw: `{"fresh_session_status_transitions":[{"from":" in_review","to":"in_progress"}]}`},
		{name: "too many transitions", raw: `{"fresh_session_status_transitions":[` + strings.Repeat(`{"from":"a","to":"b"},`, MaxFreshSessionStatusTransitions) + `{"from":"a","to":"b"}]}`},
		{name: "malformed json", raw: `{"fresh_session_status_transitions":[`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseFreshSessionStatusTransitions([]byte(tc.raw))
			if len(got) != len(tc.want) {
				t.Fatalf("ParseFreshSessionStatusTransitions() = %+v, want %+v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("ParseFreshSessionStatusTransitions()[%d] = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestValidateRuntimeFreshSessionStatusTransitions(t *testing.T) {
	valid := []any{
		nil,
		map[string]any{},
		map[string]any{"fresh_session_status_transitions": nil},
		map[string]any{"fresh_session_status_transitions": []any{}},
		map[string]any{"fresh_session_status_transitions": []any{
			map[string]any{"from": "in_review", "to": "in_progress"},
		}},
	}
	for _, runtimeConfig := range valid {
		if err := ValidateRuntimeFreshSessionStatusTransitions(runtimeConfig); err != nil {
			t.Fatalf("valid runtime_config %#v rejected: %v", runtimeConfig, err)
		}
	}

	invalid := []any{
		map[string]any{"fresh_session_status_transitions": "in_review"},
		map[string]any{"fresh_session_status_transitions": []any{map[string]any{"from": "in_review"}}},
		map[string]any{"fresh_session_status_transitions": []any{map[string]any{"from": "in_review", "to": "in_review"}}},
		map[string]any{"fresh_session_status_transitions": []any{map[string]any{"from": "in_review", "to": " in_progress"}}},
		map[string]any{"fresh_session_status_transitions": []any{map[string]any{"from": 1, "to": "in_progress"}}},
	}
	for _, runtimeConfig := range invalid {
		if err := ValidateRuntimeFreshSessionStatusTransitions(runtimeConfig); err == nil {
			t.Fatalf("invalid runtime_config %#v was accepted", runtimeConfig)
		}
	}
}
