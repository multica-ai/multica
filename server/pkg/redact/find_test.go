package redact

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFindReportsEachRule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, input, rule, secret string
	}{
		{"github classic", "export GITHUB_TOKEN=" + asm("ghp_", "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghij"), RuleGitHubToken, asm("ghp_", "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghij")},
		{"github fine-grained", "token " + asm("github_", "pat_", "11ABCDE0Q0abcdefghijkl_MNOP"), RuleGitHubToken, asm("github_", "pat_", "11ABCDE0Q0abcdefghijkl_MNOP")},
		{"anthropic", "key: " + asm("sk-", "ant-", "api03-abcdefghijklmnopqrstu"), RuleAnthropicKey, asm("sk-", "ant-", "api03-abcdefghijklmnopqrstu")},
		{"openai", "key " + asm("sk-", "proj-", "Rf8vK2nQ0wLx4ZtY7bMcP3sH"), RuleOpenAIKey, asm("sk-", "proj-", "Rf8vK2nQ0wLx4ZtY7bMcP3sH")},
		{"aws access", "id " + asm("AKIA", "IOSFODNN7EXAMPLE"), RuleAWSAccessKey, asm("AKIA", "IOSFODNN7EXAMPLE")},
		{"aws secret value only", "aws_secret_access_key = " + asm("wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY"), RuleAWSSecretKey, asm("wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY")},
		{"aws secret uppercase", "AWS_SECRET_ACCESS_KEY=" + asm("wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY"), RuleAWSSecretKey, asm("wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY")},
		{"slack xoxb", "bot " + asm("xoxb-", "1234567890-abcdef123456"), RuleSlackToken, asm("xoxb-", "1234567890-abcdef123456")},
		{"slack xapp", "app " + asm("xapp-", "1-A012345-abcdef123456"), RuleSlackToken, asm("xapp-", "1-A012345-abcdef123456")},
		{"gitlab", "gl " + asm("glpat-", "abcdefghijklmnopqrst1234"), RuleGitLabToken, asm("glpat-", "abcdefghijklmnopqrst1234")},
		{"google trailing dash", `"` + asm("AIza", "SyB1cD3fGhIjKlMnOpQrStUvWxYz012345-") + `"`, RuleGoogleAPIKey, asm("AIza", "SyB1cD3fGhIjKlMnOpQrStUvWxYz012345-")},
		{"stripe", "use " + asm("sk_", "live_", "abcdefghijklmnop1234"), RuleStripeKey, asm("sk_", "live_", "abcdefghijklmnop1234")},
		{"multica", "MULTICA_TOKEN " + asm("mul_", strings.Repeat("ab12", 10)), RuleMulticaToken, asm("mul_", strings.Repeat("ab12", 10))},
		{"connection password only", "DATABASE_URL=postgres://app:" + asm("hunter", "2pass") + "@db.internal:5432/orders", RuleConnectionPassword, asm("hunter", "2pass")},
		{"private key", "-----BEGIN RSA PRIVATE KEY-----\nMIIEow\n-----END RSA PRIVATE KEY-----", RulePrivateKey, "-----BEGIN RSA PRIVATE KEY-----\nMIIEow\n-----END RSA PRIVATE KEY-----"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ms := Find(tc.input)
			if len(ms) != 1 {
				t.Fatalf("Find(%q) = %+v, want one match", tc.input, ms)
			}
			m := ms[0]
			if m.Rule != tc.rule || m.Value != tc.secret || tc.input[m.Start:m.End] != tc.secret {
				t.Fatalf("Find(%q) = %+v, want rule %s secret %q", tc.input, m, tc.rule, tc.secret)
			}
		})
	}
}

func TestFindSkipsNoisyRules(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		"PASSWORD=changeme",
		"Authorization: Bearer abcdefghijklmnop",
		"jwt " + asm("eyJhbGciOiJIUzI1", ".eyJzdWIiOiIxMjM0", ".SflKxwRJSMeKKF2QT4"),
		"the sk-learn package",
		"publishable " + asm("pk_", "live_", "abcdefghijklmnop1234"),
	} {
		if ms := Find(input); len(ms) != 0 {
			t.Fatalf("Find(%q) = %+v, want nothing", input, ms)
		}
	}
}

func TestFindOrdersAndReplaces(t *testing.T) {
	t.Parallel()
	gh := asm("ghp_", "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghij")
	stripe := asm("sk_", "live_", "abcdefghijklmnop1234")
	input := "stripe " + stripe + " then github " + gh + " and again " + gh
	ms := Find(input)
	if len(ms) != 3 || ms[0].Rule != RuleStripeKey || ms[1].Rule != RuleGitHubToken || ms[2].Value != gh {
		t.Fatalf("Find = %+v, want stripe then two github matches in order", ms)
	}
	got := Replace(input, ms)
	want := "stripe [REDACTED STRIPE KEY] then github [REDACTED GITHUB TOKEN] and again [REDACTED GITHUB TOKEN]"
	if got != want {
		t.Fatalf("Replace = %q, want %q", got, want)
	}

	conn := "postgres://app:" + asm("hunter", "2pass") + "@db"
	if got := Replace(conn, Find(conn)); got != "postgres://app:[REDACTED PASSWORD]@db" {
		t.Fatalf("Replace(connection string) = %q", got)
	}
}

func TestFindBoundedRespectsLimitAndUTF8Boundary(t *testing.T) {
	t.Parallel()
	gh := asm("ghp_", "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghij")
	prefix := strings.Repeat("界", 20) // 60 bytes (3 bytes per rune)
	input := prefix + " " + gh
	// Cut right in the middle of a 3-byte UTF-8 rune before the secret: no panic, no match past limit.
	if ms := FindBounded(input, 59); len(ms) != 0 {
		t.Fatalf("FindBounded(59) = %+v, want empty", ms)
	}
	// Secret within limit is found and Replace keeps the full string intact.
	tail := strings.Repeat("x", 100) + " " + gh
	full := "lead " + gh + " " + tail
	ms := FindBounded(full, 60)
	if len(ms) != 1 || ms[0].Value != gh {
		t.Fatalf("FindBounded(60) = %+v, want only first match", ms)
	}
	got := Replace(full, ms)
	if got != "lead [REDACTED GITHUB TOKEN] "+tail {
		t.Fatalf("Replace after FindBounded = %q", got)
	}
}

func TestReplaceFittingKeepsMaxRunesWithoutTruncatingBody(t *testing.T) {
	t.Parallel()
	const limit = 65536
	url := "postgres://u:" + asm("p", "w") + "@h"
	pad := strings.Repeat("a", limit-utf8.RuneCountInString(url))
	input := pad + url
	if got := utf8.RuneCountInString(input); got != limit {
		t.Fatalf("fixture runes = %d, want %d", got, limit)
	}
	ms := Find(input)
	if len(ms) != 1 {
		t.Fatalf("Find = %+v, want 1 match", ms)
	}
	out := ReplaceFitting(input, ms, limit)
	if got := utf8.RuneCountInString(out); got > limit {
		t.Fatalf("ReplaceFitting grew to %d runes (limit %d)", got, limit)
	}
	if !strings.HasPrefix(out, pad+"postgres://u:") || !strings.HasSuffix(out, "@h") {
		t.Fatal("ReplaceFitting altered or truncated unrelated body text")
	}
	if strings.Contains(out, asm("p", "w")) {
		t.Fatal("ReplaceFitting left secret in output")
	}
	if again := Find(out); len(again) != 0 {
		t.Fatalf("Find(redacted) = %+v, want idempotent empty result", again)
	}
}

func TestFindBoundedMarkdownEscapedMatchesEscapedSecrets(t *testing.T) {
	t.Parallel()
	tok := asm("ghp_", "7Hq2LmZx9VbR4tKp1sWcY8nDf3GjU6aE0oQi")
	escaped := "- Other: use " + strings.ReplaceAll(tok, "_", `\_`)
	ms := FindBoundedMarkdownEscaped(escaped, 0)
	if len(ms) != 1 || ms[0].Rule != RuleGitHubToken || ms[0].Value != tok {
		t.Fatalf("FindBoundedMarkdownEscaped = %+v, want single match for %q", ms, tok)
	}
	redacted := ReplaceFitting(escaped, ms, 0)
	if strings.Contains(redacted, "7Hq2LmZx") || !strings.Contains(redacted, "[REDACTED GITHUB TOKEN]") {
		t.Fatalf("redacted = %q", redacted)
	}
	if again := FindBoundedMarkdownEscaped(redacted, 0); len(again) != 0 {
		t.Fatalf("rescan = %+v, want empty", again)
	}
	// Escaped password placeholder stays idempotent.
	escapedPlaceholder := `postgres://u:\[REDACTED PASSWORD\]@h`
	if ms := FindBoundedMarkdownEscaped(escapedPlaceholder, 0); len(ms) != 0 {
		t.Fatalf("escaped placeholder matched: %+v", ms)
	}
}

func TestMask(t *testing.T) {
	t.Parallel()
	mask := func(input string) string {
		ms := Find(input)
		if len(ms) != 1 {
			t.Fatalf("Find(%q) = %+v, want one match", input, ms)
		}
		return Mask(ms[0])
	}
	for _, tc := range []struct{ input, want string }{
		{asm("ghp_", "7Hq2LmZx9VbR4tKp1sWcY8nDf3GjU6aE0oQi"), "ghp_••••••••0oQi"},
		{asm("sk-", "proj-", "Rf8vK2nQ0wLx4ZtY7bMcP3sH9dJ6aE1uX7aQ"), "sk-proj-••••••••X7aQ"},
		{asm("AKIA", "IOSFODNN7EXAMPLE"), "AKIA••••••••MPLE"},
		{asm("glpat-", "abcdefghijklmnopqrst"), "glpat-••••••••qrst"},
		{"postgres://app:" + asm("my_", "secret_pass") + "@db", "••••"},
		{"-----BEGIN OPENSSH PRIVATE KEY-----\nb3Bl\n-----END OPENSSH PRIVATE KEY-----", "-----BEGIN PRIVATE KEY----- ••••"},
	} {
		if got := mask(tc.input); got != tc.want {
			t.Fatalf("Mask(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func BenchmarkFindCleanText(b *testing.B) {
	line := "Reviewed the deployment diff, ran local migrations and verified the rollout checklist.\n"
	for _, tc := range []struct {
		name string
		size int
	}{
		{"4KB", 4 << 10},
		{"64KB", 64 << 10},
		{"256KB", 256 << 10},
	} {
		text := strings.Repeat(line, tc.size/len(line)+1)[:tc.size]
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(text)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if ms := Find(text); len(ms) != 0 {
					b.Fatalf("unexpected matches: %d", len(ms))
				}
			}
		})
	}
}
