package protocol

import (
	"reflect"
	"strings"
	"testing"
)

func TestIsRunWarningIdentifier(t *testing.T) {
	for _, ok := range []string{"safeguards_interrupted", "frontier_llm", "cyber", "a", "v2.cyber-x"} {
		if !IsRunWarningIdentifier(ok) {
			t.Errorf("%q should be accepted", ok)
		}
	}
	for _, bad := range []string{"", "_x", "a b", "a\nb", "x`y", "**bold**", "a/b", "k=v", strings.Repeat("a", MaxRunWarningIdentifierLen+1), "类别"} {
		if IsRunWarningIdentifier(bad) {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestParseRunWarnings(t *testing.T) {
	raw := `[
		"not an object",
		{"code": 3},
		{"code": "bad code"},
		{"code": "safeguards_interrupted", "category": "x\n` + "`" + `y", "stops": "1", "tool_calls_not_run": -2, "tool_calls_interrupted": 2},
		{"code": "safeguards_interrupted", "category": "frontier_llm", "stops": 1e12}
	]`
	got := ParseRunWarnings([]byte(raw))
	want := []TaskRunWarning{
		{Code: "safeguards_interrupted", ToolCallsInterrupted: 2},
		{Code: "safeguards_interrupted", Category: "frontier_llm", Stops: maxRunWarningCount},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseRunWarnings = %+v, want %+v", got, want)
	}
	for _, raw := range []string{"", "null", `{"code":"x"}`, `"x"`, "[", "[]"} {
		if got := ParseRunWarnings([]byte(raw)); got != nil {
			t.Errorf("ParseRunWarnings(%q) = %+v, want nil", raw, got)
		}
	}
	many := "[" + strings.TrimSuffix(strings.Repeat(`{"code":"x"},`, MaxRunWarnings+3), ",") + "]"
	if n := len(ParseRunWarnings([]byte(many))); n != MaxRunWarnings {
		t.Fatalf("kept %d, want %d", n, MaxRunWarnings)
	}
}

func TestRunWarningsFromResult(t *testing.T) {
	if got := RunWarningsFromResult([]byte(`{"output":"x","warnings":[{"code":"safeguards_interrupted"}]}`)); len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	for _, r := range []string{"", "{", `{"warnings":7}`, `[]`} {
		if got := RunWarningsFromResult([]byte(r)); got != nil {
			t.Errorf("RunWarningsFromResult(%q) = %+v", r, got)
		}
	}
}

// An identifier-shaped credential is still a credential: it must not travel
// as a warning code or category.
func TestIsRunWarningIdentifierRejectsCredentials(t *testing.T) {
	for _, secret := range []string{"ghp_" + strings.Repeat("a", 36), "sk-ant-api03-" + strings.Repeat("A", 40)} {
		if IsRunWarningIdentifier(secret) {
			t.Errorf("%q should be rejected", secret)
		}
		got := ParseRunWarnings([]byte(`[{"code":"safeguards_interrupted","category":"` + secret + `","stops":1,"tool_calls_not_run":2}]`))
		want := []TaskRunWarning{{Code: "safeguards_interrupted", Stops: 1, ToolCallsNotRun: 2}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ParseRunWarnings with %q = %+v, want %+v", secret, got, want)
		}
	}
}
