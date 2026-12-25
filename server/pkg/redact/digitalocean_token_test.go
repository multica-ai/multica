package redact

import (
	"encoding/base64"
	"strings"
	"testing"
)

// doHex64 is a 64-character lowercase hex body, the shape every DigitalOcean
// token carries after its prefix.
const doHex64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func digitalOceanTokens() []string {
	return []string{
		asm("dop_v1_", doHex64), // personal access token
		asm("doo_v1_", doHex64), // OAuth access token
		asm("dor_v1_", doHex64), // OAuth refresh token
	}
}

func TestRedactDigitalOceanToken(t *testing.T) {
	t.Parallel()
	const marker = "[REDACTED_DIGITALOCEAN_TOKEN]"
	for _, tok := range digitalOceanTokens() {
		for _, tc := range []struct{ name, input, want string }{
			{"bare", "token " + tok + " leaked", "token " + marker + " leaked"},
			{"inline code", "`" + tok + "`", "`" + marker + "`"},
			{"non-ASCII neighbours", "令牌" + tok + "。", "令牌" + marker + "。"},
			{"JSON value", `{"DIGITALOCEAN_ACCESS_TOKEN":"` + tok + `"}`, `{"DIGITALOCEAN_ACCESS_TOKEN":"` + marker + `"}`},
			{"after JSON escapes", `{"t":"line1\n` + tok + `\t` + tok + `"}`, `{"t":"line1\n` + marker + `\t` + marker + `"}`},
			{"header", "Authorization: Bearer " + tok, "Authorization: Bearer [REDACTED]"},
			{"assignment", "DIGITALOCEAN_TOKEN=" + tok, "DIGITALOCEAN_TOKEN=" + marker},
			{"adjacent tokens", tok + "," + tok, marker + "," + marker},
			{"inside connection password", "redis://app:pre-" + tok + "-tail@cache.example.com:6379", "[REDACTED CONNECTION STRING]@cache.example.com:6379"},
			{"inside assigned value", "DB_PASSWORD=pre-" + tok + "-tail", "DB_PASSWORD=[REDACTED CREDENTIAL]"},
			{"base64", base64.StdEncoding.EncodeToString([]byte("token " + tok + " ok\n")), base64Placeholder},
		} {
			t.Run(tok[:7]+"/"+tc.name, func(t *testing.T) {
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
}

func TestRedactDigitalOceanTokenBoundaries(t *testing.T) {
	t.Parallel()
	tok := asm("dop_v1_", doHex64)
	for _, input := range []string{
		tok[:len(tok)-1],                         // 63 hex characters
		tok + "0",                                // 65 hex characters
		asm("dop_v1_", strings.ToUpper(doHex64)), // uppercase hex is not the token shape
		asm("dox_v1_", doHex64),                  // unknown kind letter
		asm("dop_v2_", doHex64),                  // unknown version
		"X" + tok,                                // glued to a preceding word character
		"_" + tok,                                // same, for an underscore
		"dop_v1_short",
	} {
		if got := Text(input); got != input {
			t.Errorf("non-token %q changed to %q", input, got)
		}
		if ms := Find(input); len(ms) != 0 {
			t.Errorf("Find(%q) = %+v, want nothing", input, ms)
		}
	}
}

func TestFindDigitalOceanToken(t *testing.T) {
	t.Parallel()
	for _, tok := range digitalOceanTokens() {
		for _, tc := range []struct{ name, input, want string }{
			{"bare", "use " + tok, "use [REDACTED_DIGITALOCEAN_TOKEN]"},
			{"after JSON escape", `{"t":"\n` + tok + `"}`, `{"t":"\n[REDACTED_DIGITALOCEAN_TOKEN]"}`},
			{"escaped Markdown", "use " + strings.ReplaceAll(tok, "_", `\_`), "use [REDACTED_DIGITALOCEAN_TOKEN]"},
		} {
			t.Run(tok[:7]+"/"+tc.name, func(t *testing.T) {
				ms := FindBoundedMarkdownEscaped(tc.input, 1<<20)
				if len(ms) != 1 || ms[0].Rule != RuleDigitalOceanToken || ms[0].Value != tok {
					t.Fatalf("FindBoundedMarkdownEscaped = %+v, want one %s match for %q", ms, RuleDigitalOceanToken, tok)
				}
				if got := Replace(tc.input, ms); got != tc.want {
					t.Errorf("Replace = %q, want %q", got, tc.want)
				}
			})
		}
	}
	ms := Find("use " + asm("dop_v1_", doHex64))
	if len(ms) != 1 {
		t.Fatalf("Find = %+v, want one match", ms)
	}
	if got, want := Mask(ms[0]), "dop_••••••••cdef"; got != want {
		t.Errorf("Mask = %q, want %q", got, want)
	}
}
