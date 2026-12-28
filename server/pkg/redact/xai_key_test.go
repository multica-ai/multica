package redact

import (
	"encoding/base64"
	"strings"
	"testing"
)

// xaiKey has the shape the rule matches: xai- and 80 letters, digits and
// underscores.
var xaiKey = asm("xai-", strings.Repeat("aB3_dE6f", 10))

func TestRedactXAIKey(t *testing.T) {
	t.Parallel()
	const marker = "[REDACTED_XAI_API_KEY]"
	for _, tc := range []struct{ name, input, want string }{
		{"bare", "key is " + xaiKey + " ok", "key is " + marker + " ok"},
		{"inline code", "`" + xaiKey + "`", "`" + marker + "`"},
		{"non-ASCII neighbours", "密钥" + xaiKey + "。", "密钥" + marker + "。"},
		{"JSON value", `{"XAI_API_KEY":"` + xaiKey + `"}`, `{"XAI_API_KEY":"` + marker + `"}`},
		{"after JSON escapes", `{"t":"line1\n` + xaiKey + `\t` + xaiKey + `"}`, `{"t":"line1\n` + marker + `\t` + marker + `"}`},
		{"URL query", "https://example.com/v1?key=" + xaiKey + "&a=1", "https://example.com/v1?key=" + marker + "&a=1"},
		{"URL password", "https://user:" + xaiKey + "@example.com/x", "https://user:" + marker + "@example.com/x"},
		{"header", "x-api-key: " + xaiKey, "x-api-key: " + marker},
		{"adjacent keys", xaiKey + "," + xaiKey, marker + "," + marker},
		{"hyphen after", xaiKey + "-tail", marker + "-tail"},
		{"assignment", "XAI_API_KEY=" + xaiKey, "XAI_API_KEY=" + marker},
		{"bearer", "Authorization: Bearer " + xaiKey, "Authorization: Bearer [REDACTED]"},
		{"glued to sk-", "sk-" + xaiKey, "[REDACTED API KEY]"},
		{"inside connection password", "redis://app:pre-" + xaiKey + "-tail@cache.example.com:6379", "[REDACTED CONNECTION STRING]@cache.example.com:6379"},
		{"inside assigned value", "DB_PASSWORD=pre-" + xaiKey + "-tail", "DB_PASSWORD=[REDACTED CREDENTIAL]"},
		{"base64", base64.StdEncoding.EncodeToString([]byte("key " + xaiKey + " ok\n")), base64Placeholder},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, redact := range map[string]func(string) string{"Text": Text, "Prose": Prose} {
				got := redact(tc.input)
				if got != tc.want {
					t.Errorf("%s(%q) = %q, want %q", name, tc.input, got, tc.want)
				}
				if again := redact(got); again != got {
					t.Errorf("second %s changed %q to %q", name, got, again)
				}
			}
		})
	}
}

func TestRedactXAIKeyBoundaries(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		xaiKey[:len(xaiKey)-1],               // 79 characters
		xaiKey + "0",                         // 81 characters
		xaiKey + "_",                         // an underscore counts towards the length
		"X" + xaiKey,                         // glued to a preceding word character
		"_" + xaiKey,                         // same, for an underscore
		xaiKey[:40] + "-" + xaiKey[41:],      // hyphen in the body
		"xai-grok-runtime",                   // ordinary name
		"xai-" + strings.Repeat("grok-", 16), // right length, wrong characters
	} {
		if got := Text(input); got != input {
			t.Errorf("non-key %q changed to %q", input, got)
		}
		if ms := Find(input); len(ms) != 0 {
			t.Errorf("Find(%q) = %+v, want nothing", input, ms)
		}
	}
}

func TestFindXAIKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, input, want string }{
		{"bare", "use " + xaiKey, "use [REDACTED_XAI_API_KEY]"},
		{"after JSON escape", `{"t":"\n` + xaiKey + `"}`, `{"t":"\n[REDACTED_XAI_API_KEY]"}`},
		{"escaped Markdown", "use " + strings.ReplaceAll(xaiKey, "_", `\_`), "use [REDACTED_XAI_API_KEY]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ms := FindBoundedMarkdownEscaped(tc.input, 1<<20)
			if len(ms) != 1 || ms[0].Rule != RuleXAIKey || ms[0].Value != xaiKey {
				t.Fatalf("FindBoundedMarkdownEscaped = %+v, want one %s match for %q", ms, RuleXAIKey, xaiKey)
			}
			if got := Replace(tc.input, ms); got != tc.want {
				t.Errorf("Replace = %q, want %q", got, tc.want)
			}
		})
	}
}

// The preview shows the last four characters only, also when the key body
// starts with lowercase words and underscores that look like more prefix.
func TestMaskXAIKeyHidesUnderscoredBody(t *testing.T) {
	t.Parallel()
	ms := Find(asm("xai-", "abc_def_", strings.Repeat("aB3dE6fG", 9)))
	if len(ms) != 1 {
		t.Fatalf("Find = %+v, want one match", ms)
	}
	if got, want := Mask(ms[0]), "xai-••••••••E6fG"; got != want {
		t.Errorf("Mask = %q, want %q", got, want)
	}
}
