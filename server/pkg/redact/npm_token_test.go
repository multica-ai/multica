package redact

import (
	"strings"
	"testing"
)

func TestRedactNPMAccessToken(t *testing.T) {
	t.Parallel()
	tok := asm("npm_", "0123456789abcdefghijklmnopqrstuvwxyz")
	for _, input := range []string{
		"npm token " + tok + " leaked",
		"//registry.npmjs.org/:_authToken=" + tok,
		"NPM_TOKEN=" + tok,
		"token=\"" + tok + "\"",
	} {
		got := Text(input)
		if strings.Contains(got, tok) {
			t.Errorf("npm token not redacted: %q -> %q", input, got)
		}
		if !strings.Contains(got, "[REDACTED") {
			t.Errorf("expected a redaction placeholder: %q -> %q", input, got)
		}
	}
	// A second pass must leave the placeholder intact.
	once := Text("npm token " + tok)
	if twice := Text(once); twice != once {
		t.Errorf("second pass changed %q to %q", once, twice)
	}
}

func TestRedactNPMAccessTokenBoundaries(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		"npm_0123456789abcdefghijklmnopqrstuvwxy",   // 35 chars: too short
		"npm_0123456789abcdefghijklmnopqrstuvwxyz0", // 37 chars: too long
		"npm_config_verify_deps_before_run_abcdefghijklmnop",
		"npm_package_json_abcdefghijklmnopqrstuvwxyz0123",
		"npm_lifecycle_script_abcdefghijklmnopqrstuvwxyz",
		"npm_config_registry",
		"Xnpm_0123456789abcdefghijklmnopqrstuvwxyz", // glued to a preceding word char
	} {
		if got := Text(input); got != input {
			t.Errorf("non-token %q changed to %q", input, got)
		}
	}
}

func TestFindNPMAccessToken(t *testing.T) {
	t.Parallel()
	tok := asm("npm_", "0123456789abcdefghijklmnopqrstuvwxyz")
	ms := FindBounded("publish with "+tok, 1<<20)
	if len(ms) != 1 || ms[0].Rule != RuleNPMToken || ms[0].Value != tok {
		t.Fatalf("FindBounded = %+v, want one npm_token match for %q", ms, tok)
	}
	if got, want := Mask(ms[0]), "npm_••••••••wxyz"; got != want {
		t.Fatalf("Mask = %q, want %q", got, want)
	}
}

// A token inside a connection-string password must not split the password:
// the connection-string rule claims the whole password first, so neither Text
// nor Find/Replace leaves the parts around the token in the clear.
func TestRedactNPMAccessTokenInsideConnectionPassword(t *testing.T) {
	t.Parallel()
	tok := asm("npm_", "0123456789abcdefghijklmnopqrstuvwxyz")
	input := "redis://app:pre-" + tok + "-tail@cache.example.com:6379"

	got := Text(input)
	for _, leak := range []string{tok, "pre-", "-tail"} {
		if strings.Contains(got, leak) {
			t.Errorf("Text(%q) = %q, leaks %q", input, got, leak)
		}
	}

	ms := FindBounded(input, 1<<20)
	if len(ms) != 1 || ms[0].Rule != RuleConnectionPassword || ms[0].Value != "pre-"+tok+"-tail" {
		t.Fatalf("FindBounded = %+v, want one connection_string_password match covering the whole password", ms)
	}
	replaced := Replace(input, ms)
	for _, leak := range []string{tok, "pre-", "-tail"} {
		if strings.Contains(replaced, leak) {
			t.Errorf("Replace = %q, leaks %q", replaced, leak)
		}
	}
}

// Serialized JSON tool output puts a token right after a short control escape
// such as a literal `\t`, where a leading \b does not hold. The escape is kept
// and only the token is replaced, in Text and in Find/Replace.
func TestRedactNPMAccessTokenAfterJSONEscape(t *testing.T) {
	t.Parallel()
	tok := asm("npm_", "0123456789abcdefghijklmnopqrstuvwxyz")
	input := `{"value":"line1\n` + tok + `\t` + tok + `"}`
	want := `{"value":"line1\n[REDACTED_NPM_TOKEN]\t[REDACTED_NPM_TOKEN]"}`
	if got := Text(input); got != want {
		t.Errorf("Text() = %q, want %q", got, want)
	}

	ms := FindBounded(input, 1<<20)
	if len(ms) != 2 {
		t.Fatalf("FindBounded = %+v, want two npm_token matches", ms)
	}
	for _, m := range ms {
		if m.Rule != RuleNPMToken || m.Value != tok || input[m.Start:m.End] != tok {
			t.Errorf("match %+v does not cover exactly the token", m)
		}
		if got, want := Mask(m), "npm_••••••••wxyz"; got != want {
			t.Errorf("Mask = %q, want %q", got, want)
		}
	}
	if got := Replace(input, ms); got != want {
		t.Errorf("Replace() = %q, want %q", got, want)
	}
}

// A token glued inside an assigned value must not leave the rest of the value
// visible: the placeholder has no spaces, so the assignment rule still covers
// the whole value.
func TestRedactNPMAccessTokenInsideAssignedValue(t *testing.T) {
	t.Parallel()
	tok := asm("npm_", "0123456789abcdefghijklmnopqrstuvwxyz")
	once := Text("DB_PASSWORD=pre-" + tok + "-tail")
	if once != "DB_PASSWORD=[REDACTED CREDENTIAL]" {
		t.Errorf("first pass = %q", once)
	}
	if twice := Text(once); twice != once {
		t.Errorf("second pass changed %q to %q", once, twice)
	}
	assigned := Text("NPM_TOKEN=" + tok)
	if assigned != "NPM_TOKEN=[REDACTED_NPM_TOKEN]" {
		t.Errorf("assignment = %q", assigned)
	}
	if twice := Text(assigned); twice != assigned {
		t.Errorf("second pass changed %q to %q", assigned, twice)
	}
}
