package agentsecret

import (
	"reflect"
	"testing"
)

func TestMaskArgs(t *testing.T) {
	cases := []struct {
		in   []string
		want []string
	}{
		{[]string{"--api-key=abcdefghijkl", "--model", "gpt-5"}, []string{"--api-key=****", "--model", "gpt-5"}},
		{[]string{"--token", "abcdefghijkl", "--verbose"}, []string{"--token", "****", "--verbose"}},
		{[]string{"GITHUB_TOKEN=abcdefghijkl"}, []string{"GITHUB_TOKEN=****"}},
		{[]string{"-H", "Authorization: Bearer abcdefghijkl"}, []string{"-H", "****"}},
		{[]string{"sk-abcdefghijklmnopqrstuvwx"}, []string{"****"}},
		// Not credentials: paths, env var references, short values, names of
		// env vars, ordinary flags.
		{[]string{"--key-file", "/etc/x/key.pem"}, nil},
		{[]string{"--token", "$MY_TOKEN"}, nil},
		{[]string{"--auth", "oauth"}, nil},
		{[]string{"-c", "model_providers.azure.env_key=AZURE_OPENAI_API_KEY"}, nil},
		{[]string{"--max-tokens", "4096", "--permission-mode", "bypassPermissions"}, nil},
		{[]string{"--api-key=****"}, nil},
	}
	for _, tc := range cases {
		got, changed := MaskArgs(tc.in)
		want := tc.want
		if want == nil {
			want = tc.in
		}
		if !reflect.DeepEqual(got, want) || changed != (tc.want != nil) {
			t.Errorf("MaskArgs(%q) = %q, %v; want %q", tc.in, got, changed, want)
		}
	}
}

func TestRestoreMaskedArgs(t *testing.T) {
	stored := []string{"--api-key=first-secret-value", "--model", "x", "--token", "second-secret-value"}
	masked, _ := MaskArgs(stored)
	if got := RestoreMaskedArgs(masked, stored); !reflect.DeepEqual(got, stored) {
		t.Fatalf("round trip = %q, want %q", got, stored)
	}
	edited := append([]string{"--verbose"}, masked...)
	if got := RestoreMaskedArgs(edited, stored); !reflect.DeepEqual(got, append([]string{"--verbose"}, stored...)) {
		t.Fatalf("edited round trip = %q", got)
	}
	// A mask that matches nothing stored stays a mask, and is caught.
	foreign := []string{"--other-key=****"}
	got := RestoreMaskedArgs(foreign, stored)
	if !HasMaskedValue(got) {
		t.Fatalf("foreign mask was resolved: %q", got)
	}
	if HasMaskedValue(stored) {
		t.Fatal("HasMaskedValue on real values")
	}
}

func TestRestoreMaskedArgsKeepsValuesOnTheirFlag(t *testing.T) {
	stored := []string{"--api-key", "first-secret-value", "--other-token", "second-secret-value"}
	// Dropping the first pair must not hand its value to the second flag.
	got := RestoreMaskedArgs([]string{"--other-token", ArgMask}, stored)
	if !reflect.DeepEqual(got, []string{"--other-token", "second-secret-value"}) {
		t.Fatalf("restore after removing a pair = %q", got)
	}
	// A mask moved under a flag that is not masked stays a mask (rejected).
	got = RestoreMaskedArgs([]string{"--note", ArgMask}, []string{"--password", "my-custom-pass-123"})
	if !HasMaskedValue(got) {
		t.Fatalf("mask moved to another flag was restored: %q", got)
	}
	// A bare known-shape token keeps its place only at the same position.
	bare := []string{"sk-abcdefghijklmnopqrstuvwx"}
	if got := RestoreMaskedArgs([]string{ArgMask}, bare); !reflect.DeepEqual(got, bare) {
		t.Fatalf("bare token round trip = %q", got)
	}
	if got := RestoreMaskedArgs([]string{"--note", ArgMask}, bare); !HasMaskedValue(got) {
		t.Fatalf("bare token moved under --note was restored: %q", got)
	}
}

func TestFirstSecretArg(t *testing.T) {
	if i := FirstSecretArg([]string{"--model", "x", "--api-key=abcdefghijkl"}); i != 2 {
		t.Fatalf("FirstSecretArg = %d, want 2", i)
	}
	if i := FirstSecretArg([]string{"--model", "x", "--add-dir", "/tmp/work"}); i != -1 {
		t.Fatalf("FirstSecretArg = %d, want -1", i)
	}
}
