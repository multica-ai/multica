package redact

import (
	"encoding/base64"
	"strings"
	"testing"
)

// shopifyHex32 is a 32-character hex body, the shape every Shopify token
// carries after its prefix.
const shopifyHex32 = "0123456789abcdef0123456789abcdef"

func shopifyTokens() []string {
	return []string{
		asm("shpat_", shopifyHex32),                  // Admin API access token
		asm("shpca_", shopifyHex32),                  // custom-app access token
		asm("shppa_", shopifyHex32),                  // private-app access token
		asm("shpss_", shopifyHex32),                  // shared secret
		asm("shpat_", strings.ToUpper(shopifyHex32)), // uppercase hex is still the token shape
	}
}

func TestRedactShopifyToken(t *testing.T) {
	t.Parallel()
	const marker = "[REDACTED_SHOPIFY_TOKEN]"
	for _, tok := range shopifyTokens() {
		for _, tc := range []struct{ name, input, want string }{
			{"bare", "token " + tok + " leaked", "token " + marker + " leaked"},
			{"inline code", "`" + tok + "`", "`" + marker + "`"},
			{"non-ASCII neighbours", "令牌" + tok + "。", "令牌" + marker + "。"},
			{"JSON value", `{"SHOPIFY_ACCESS_TOKEN":"` + tok + `"}`, `{"SHOPIFY_ACCESS_TOKEN":"` + marker + `"}`},
			{"after JSON escapes", `{"t":"line1\n` + tok + `\t` + tok + `"}`, `{"t":"line1\n` + marker + `\t` + marker + `"}`},
			{"header", "Authorization: Bearer " + tok, "Authorization: Bearer [REDACTED]"},
			{"assignment", "SHOPIFY_TOKEN=" + tok, "SHOPIFY_TOKEN=" + marker},
			{"adjacent tokens", tok + "," + tok, marker + "," + marker},
			{"inside connection password", "redis://app:pre-" + tok + "-tail@cache.example.com:6379", "[REDACTED CONNECTION STRING]@cache.example.com:6379"},
			{"inside assigned value", "DB_PASSWORD=pre-" + tok + "-tail", "DB_PASSWORD=[REDACTED CREDENTIAL]"},
			{"base64", base64.StdEncoding.EncodeToString([]byte("token " + tok + " ok\n")), base64Placeholder},
		} {
			t.Run(tok[:6]+"/"+tc.name, func(t *testing.T) {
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

func TestRedactShopifyTokenBoundaries(t *testing.T) {
	t.Parallel()
	tok := asm("shpat_", shopifyHex32)
	for _, input := range []string{
		tok[:len(tok)-1],            // 31 hex characters
		tok + "0",                   // 33 hex characters
		asm("shpxx_", shopifyHex32), // unknown kind
		asm("shpat_", "ghijklmnopqrstuvwxyz0123456789ab"), // non-hex body
		"X" + tok, // glued to a preceding word character
		"_" + tok, // same, for an underscore
		"shpat_short",
	} {
		if got := Text(input); got != input {
			t.Errorf("non-token %q changed to %q", input, got)
		}
		if ms := Find(input); len(ms) != 0 {
			t.Errorf("Find(%q) = %+v, want nothing", input, ms)
		}
	}
}

func TestFindShopifyToken(t *testing.T) {
	t.Parallel()
	for _, tok := range shopifyTokens() {
		for _, tc := range []struct{ name, input, want string }{
			{"bare", "use " + tok, "use [REDACTED_SHOPIFY_TOKEN]"},
			{"after JSON escape", `{"t":"\n` + tok + `"}`, `{"t":"\n[REDACTED_SHOPIFY_TOKEN]"}`},
			{"escaped Markdown", "use " + strings.ReplaceAll(tok, "_", `\_`), "use [REDACTED_SHOPIFY_TOKEN]"},
		} {
			t.Run(tok[:6]+"/"+tc.name, func(t *testing.T) {
				ms := FindBoundedMarkdownEscaped(tc.input, 1<<20)
				if len(ms) != 1 || ms[0].Rule != RuleShopifyToken || ms[0].Value != tok {
					t.Fatalf("FindBoundedMarkdownEscaped = %+v, want one %s match for %q", ms, RuleShopifyToken, tok)
				}
				if got := Replace(tc.input, ms); got != tc.want {
					t.Errorf("Replace = %q, want %q", got, tc.want)
				}
			})
		}
	}
	ms := Find("use " + asm("shpat_", shopifyHex32))
	if len(ms) != 1 {
		t.Fatalf("Find = %+v, want one match", ms)
	}
	if got, want := Mask(ms[0]), "shpat_••••••••cdef"; got != want {
		t.Errorf("Mask = %q, want %q", got, want)
	}
}
