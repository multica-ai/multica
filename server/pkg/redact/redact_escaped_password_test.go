package redact

import (
	"strings"
	"testing"
)

// Markdown-escaped credentials: none of these may keep any part of the secret.
func TestRedactMarkdownEscapedSecrets(t *testing.T) {
	hex40 := "0123456789abcdef0123456789abcdef01234567"
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJzeW50aGV0aWMifQ.abcdefghijklm"
	for _, tc := range []struct{ name, in, secret string }{
		{"multica token", "token mul\\_" + hex40 + " end", hex40},
		{"github token", "ghp\\_abcdefghijklmnopqrstuvwxyz0123456789AB", "abcdefghijklmnopqrstuvwxyz0123456789AB"},
		{"api key", "key sk\\-ant\\-abcdefghijklmnopqrstuvwxyz", "abcdefghijklmnopqrstuvwxyz"},
		{"jwt tail", "jwt " + jwt + "\\_tail42 end", "tail42"},
		{"jwt dash tail", "jwt " + jwt + "\\-tail42 end", "tail42"},
		{"bearer tail", "Authorization: Bearer abcdefghijklmnop\\_qrstuv123 end", "qrstuv123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Text(tc.in)
			if strings.Contains(got, tc.secret) || !strings.Contains(got, "[REDACTED") {
				t.Fatalf("escaped secret survived: %q -> %q", tc.in, got)
			}
		})
	}
}

// Escaped words that are not secrets stay as written.
func TestRedactMarkdownEscapedOrdinaryText(t *testing.T) {
	for _, in := range []string{
		"rename my\\_file\\_name.go to other\\_name.go",
		"run `make test\\-all` again",
		"snake\\_case and kebab\\-case",
	} {
		if got := Text(in); got != in {
			t.Fatalf("ordinary escaped text changed: %q -> %q", in, got)
		}
	}
}

func TestRedactNamedPasswords(t *testing.T) {
	const pw = "Qa3!m8_r"
	for _, tc := range []struct{ name, in, want string }{
		{"passwd", "passwd=" + pw, "passwd=[REDACTED]"},
		{"json key", `{"password": "` + pw + `"}`, `{"password": "[REDACTED]"}`},
		{"full-width colon", "password：" + pw, "password：[REDACTED]"},
		{"chinese", "数据库密码：" + pw + "。", "数据库密码：[REDACTED]。"},
		{"chinese passphrase", "口令 = " + pw, "口令 = [REDACTED]"},
		{"quoted with spaces and commas", `{"password": "a b,c}\"d", "user": "bob"}`, `{"password": "[REDACTED]", "user": "bob"}`},
		{"bare json value", `{"db":{"password": null}}`, `{"db":{"password": [REDACTED]}}`},
		{"bare with a comma", "passwd=ab,cd next", "passwd=[REDACTED] next"},
		{"known format", `{"password": "ghp_abcdefghijklmnopqrstuvwxyz0123456789AB"}`, `{"password": "[REDACTED]"}`},
		{"generic label keeps its marker", "password: " + pw, "password: [REDACTED CREDENTIAL]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Text(tc.in)
			if got != tc.want {
				t.Fatalf("Text(%q) = %q, want %q", tc.in, got, tc.want)
			}
			// Transcripts are filtered by the daemon and again by the server.
			if again := Text(got); again != got {
				t.Fatalf("second pass changed %q to %q", got, again)
			}
		})
	}
	// Covered by the generic rule before this change; must not regress.
	if got := Text("db password: " + pw); strings.Contains(got, pw) {
		t.Fatalf("generic password rule regressed: %q", got)
	}
	// Shells export the working directory as PWD; it is not a password.
	for _, in := range []string{"PWD=/home/u1/project", "pwd: " + pw} {
		if got := Text(in); got != in {
			t.Fatalf("Text(%q) = %q, want unchanged", in, got)
		}
	}
}
