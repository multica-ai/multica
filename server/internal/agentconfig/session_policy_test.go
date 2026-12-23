package agentconfig

import "testing"

func TestParseSessionPolicy(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want SessionPolicy
	}{
		{name: "empty", raw: "", want: SessionPolicyAuto},
		{name: "null", raw: "null", want: SessionPolicyAuto},
		{name: "missing", raw: `{"mode":"gateway"}`, want: SessionPolicyAuto},
		{name: "malformed", raw: `{"session_policy":`, want: SessionPolicyAuto},
		{name: "wrong type", raw: `{"session_policy":true}`, want: SessionPolicyAuto},
		{name: "unknown", raw: `{"session_policy":"always"}`, want: SessionPolicyAuto},
		{name: "auto", raw: `{"session_policy":"auto"}`, want: SessionPolicyAuto},
		{name: "fresh", raw: `{"session_policy":"fresh"}`, want: SessionPolicyFresh},
		{name: "resume", raw: `{"session_policy":"resume"}`, want: SessionPolicyResume},
		{name: "trimmed and cased", raw: `{"session_policy":" Fresh "}`, want: SessionPolicyFresh},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseSessionPolicy([]byte(tc.raw)); got != tc.want {
				t.Fatalf("ParseSessionPolicy(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestValidateRuntimeSessionPolicy(t *testing.T) {
	valid := []any{
		nil,
		map[string]any{},
		map[string]any{"session_policy": "auto"},
		map[string]any{"session_policy": "fresh"},
		map[string]any{"session_policy": "resume"},
		map[string]any{"session_policy": " Fresh "},
		map[string]any{"session_policy": ""},
		map[string]any{"session_policy": nil},
	}
	for _, cfg := range valid {
		if err := ValidateRuntimeSessionPolicy(cfg); err != nil {
			t.Fatalf("ValidateRuntimeSessionPolicy(%#v) = %v, want nil", cfg, err)
		}
	}

	invalid := []any{
		map[string]any{"session_policy": "always"},
		map[string]any{"session_policy": true},
		map[string]any{"session_policy": 1},
	}
	for _, cfg := range invalid {
		if err := ValidateRuntimeSessionPolicy(cfg); err == nil {
			t.Fatalf("ValidateRuntimeSessionPolicy(%#v) = nil, want error", cfg)
		}
	}
}
