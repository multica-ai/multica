package redact

import (
	"encoding/base64"
	"strings"
	"testing"
)

// Code and prose in a comment stay as written, even where Text would mask the
// value after a secret-sounding name.
func TestCommentKeepsNamedValues(t *testing.T) {
	for _, in := range []string{
		`token := r.Header.Get("X-Token")`,
		"interface Login {\n  password: string;\n}",
		`apiKey := os.Getenv("API_KEY"); SECRET_KEY: settings.secret`,
		"set DATABASE_URL=postgres://localhost/dev before running",
		"```sh\nexport TOKEN=$(gh auth token)\nAPI_KEY=${API_KEY} make test\n```",
		"[Join](https://example.com/add?link_token=abc123)",
		"env:\n  - name: DB_PASSWORD\n    value: from-the-vault",
		"send it as a Bearer token in the Authorization header",
		`{"password": "<your-password>"}`,
		base64.StdEncoding.EncodeToString([]byte("ACCESS_TOKEN=placeholder-value")),
	} {
		if got := Comment(in); got != in {
			t.Errorf("Comment(%q) = %q, want unchanged", in, got)
		}
		if Text(in) == in {
			t.Errorf("Text(%q) unchanged; the case no longer shows the difference", in)
		}
	}
}

// Credentials recognised by their shape are masked in comments as in Text,
// including after a name or "Bearer", Markdown-escaped or base64-encoded.
func TestCommentMasksCredentialShapes(t *testing.T) {
	hex40 := "0123456789abcdef0123456789abcdef01234567"
	ghp := "ghp_abcdefghijklmnopqrstuvwxyz0123456789AB"
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJzeW50aGV0aWMifQ.abcdefghijklm"
	encoded := base64.StdEncoding.EncodeToString([]byte("GH=" + ghp + "\n"))
	for _, tc := range []struct{ name, in, secret string }{
		{"multica token", "posted mat_" + hex40, hex40},
		{"named multica token", "MULTICA_TOKEN=mul_" + hex40, hex40},
		{"github token", "push with " + ghp, ghp[4:]},
		{"api key", "key sk-ant-abcdefghijklmnopqrstuvwxyz", "abcdefghijklmnopqrstuvwxyz"},
		{"jwt", "jwt " + jwt, jwt[20:]},
		{"bearer jwt", "Authorization: Bearer " + jwt, jwt[20:]},
		{"connection string", "postgres://app:s3cretpw@db:5432/app", "s3cretpw"},
		{"escaped github token", "ghp\\_" + ghp[4:], ghp[4:]},
		{"base64 github token", "blob " + encoded, encoded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Comment(tc.in)
			if strings.Contains(got, tc.secret) || !strings.Contains(got, "[REDACTED") {
				t.Fatalf("Comment(%q) = %q, secret survived", tc.in, got)
			}
		})
	}
}
