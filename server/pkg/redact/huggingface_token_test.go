package redact

import (
	"strings"
	"testing"
)

func TestRedactHuggingFaceToken(t *testing.T) {
	t.Parallel()
	tok34 := asm("hf_", "abcdefghijklmnopqrstuvwxyzABCDEFGH")
	tok40 := asm("hf_", "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN")
	for _, tok := range []string{tok34, tok40} {
		for _, input := range []string{
			"token " + tok + " leaked",
			"https://user:" + tok + "@huggingface.co/org/repo",
			"Authorization: Bearer " + tok,
		} {
			got := Text(input)
			if strings.Contains(got, tok) {
				t.Errorf("hugging face token not redacted: %q -> %q", input, got)
			}
			if !strings.Contains(got, "[REDACTED") {
				t.Errorf("expected a redaction placeholder: %q -> %q", input, got)
			}
		}
		once := Text("token " + tok)
		if twice := Text(once); twice != once {
			t.Errorf("second pass changed %q to %q", once, twice)
		}
	}
	// The token rule runs before the generic assignment rule, which keeps the
	// placeholder because it is the whole value.
	assigned := Text("HF_TOKEN=" + tok34)
	if assigned != "HF_TOKEN=[REDACTED_HUGGING_FACE_TOKEN]" {
		t.Errorf("HF_TOKEN assignment = %q", assigned)
	}
}

// A token glued inside an assigned value must not leave the rest of the value
// visible: the placeholder has no spaces, so the assignment rule still covers
// the whole value.
func TestRedactHuggingFaceTokenInsideAssignedValue(t *testing.T) {
	t.Parallel()
	tok := asm("hf_", "abcdefghijklmnopqrstuvwxyzABCDEFGH")
	once := Text("DB_PASSWORD=pre-" + tok + "-tail")
	if once != "DB_PASSWORD=[REDACTED CREDENTIAL]" {
		t.Errorf("first pass = %q", once)
	}
	if twice := Text(once); twice != once {
		t.Errorf("second pass changed %q to %q", once, twice)
	}
}

func TestRedactHuggingFaceTokenJSONEscape(t *testing.T) {
	t.Parallel()
	tok := asm("hf_", "abcdefghijklmnopqrstuvwxyzABCDEFGH")
	in := `{"t":"line1\n` + tok + `\t` + tok + `"}`
	want := `{"t":"line1\n[REDACTED_HUGGING_FACE_TOKEN]\t[REDACTED_HUGGING_FACE_TOKEN]"}`
	if got := Text(in); got != want {
		t.Errorf("Text(%q) = %q, want %q", in, got, want)
	}
}

func TestRedactHuggingFaceTokenKeepsConnectionPassword(t *testing.T) {
	t.Parallel()
	tok := asm("hf_", "abcdefghijklmnopqrstuvwxyzABCDEFGH")
	got := Text("redis://app:pre-" + tok + "-tail@cache.example.com:6379")
	for _, leak := range []string{tok, "pre-", "-tail"} {
		if strings.Contains(got, leak) {
			t.Errorf("connection string leaked %q: %q", leak, got)
		}
	}
}

func TestRedactHuggingFaceTokenBoundaries(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		"hf_abcdefghijklmnopqrstuvwxyzABCDEFG",         // 33 chars: too short
		"hf_abcdefghijklmnopqrstuvwxyzABCDEFGHI",       // 35 chars
		"hf_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLM",   // 39 chars
		"hf_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNO", // 41 chars
		"hf_short",
		"Xhf_abcdefghijklmnopqrstuvwxyzABCDEFGH", // glued to a preceding word char
	} {
		if got := Text(input); got != input {
			t.Errorf("non-token %q changed to %q", input, got)
		}
	}
}

func TestFindHuggingFaceToken(t *testing.T) {
	t.Parallel()
	tok := asm("hf_", "abcdefghijklmnopqrstuvwxyzABCDEFGH")
	ms := FindBounded("download with "+tok, 1<<20)
	if len(ms) != 1 || ms[0].Rule != RuleHuggingFaceToken || ms[0].Value != tok {
		t.Fatalf("FindBounded = %+v, want one huggingface_token match for %q", ms, tok)
	}
	if got, want := Mask(ms[0]), "hf_••••••••EFGH"; got != want {
		t.Fatalf("Mask = %q, want %q", got, want)
	}
}
