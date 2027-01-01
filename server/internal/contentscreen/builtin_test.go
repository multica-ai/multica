package contentscreen

import (
	"context"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/pkg/redact"
)

// Every credential in these tests is assembled at run time from a split
// prefix and random characters, so no credential-shaped literal appears in
// the source for secret scanners to flag.

const (
	alnum    = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	upperNum = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
)

var rng = rand.New(rand.NewPCG(1, 2))

// chars returns n random characters from alphabet, with at least one digit
// when the alphabet has digits.
func chars(n int, alphabet string) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = alphabet[rng.IntN(len(alphabet))]
	}
	if i := strings.IndexAny(alphabet, "0123456789"); i >= 0 && n > 0 {
		b[n/2] = alphabet[i]
	}
	return string(b)
}

func join(parts ...string) string { return strings.Join(parts, "") }

func fakeGitHubToken() string { return join("gh", "p_", chars(36, alnum)) }

// redacted is what the detector comment secret scanning uses makes of s.
func redacted(s string) string { return redact.Replace(s, redact.Find(s)) }

func screenOne(t *testing.T, in string) (string, int) {
	t.Helper()
	res, err := Builtin{}.Screen(context.Background(), Request{Texts: []string{in}})
	if err != nil {
		t.Fatal(err)
	}
	return res.Texts[0], res.Redactions
}

func TestBuiltinUsesTheSecretScanningDetector(t *testing.T) {
	for name, secret := range map[string]string{
		"github":  fakeGitHubToken(),
		"aws key": join("AK", "IA", chars(16, upperNum)),
		"stripe":  join("sk", "_live_", chars(24, alnum)),
	} {
		t.Run(name, func(t *testing.T) {
			in := "please use " + secret + " for the deploy"
			got, n := screenOne(t, in)
			if strings.Contains(got, secret) || n != 1 {
				t.Fatalf("got %q (%d redactions)", got, n)
			}
			if want := redacted(in); got != want {
				t.Fatalf("got %q, want the secret scanning result %q", got, want)
			}
		})
	}
}

func TestBuiltinFindsMarkdownEscapedTokens(t *testing.T) {
	token := fakeGitHubToken()
	escaped := strings.Replace(token, "_", `\_`, 1)
	got, n := screenOne(t, "token "+escaped+" here")
	if n != 1 || strings.Contains(got, escaped) || strings.Contains(got, token[4:]) {
		t.Fatalf("escaped token survived: %q (%d)", got, n)
	}
}

func TestBuiltinLeavesOrdinaryTextAlone(t *testing.T) {
	for _, in := range []string{
		"",
		"Set PASSWORD in the env file, then restart the worker.",
		"The deploy key lives in the vault under deploy/github.",
		"Connect to db.internal:5432 as the app user.",
	} {
		if got, n := screenOne(t, in); got != in || n != 0 {
			t.Fatalf("%q became %q (%d)", in, got, n)
		}
	}
}

func TestBuiltinNeverGrowsText(t *testing.T) {
	// A short connection-string password: the descriptive placeholder is
	// longer than the secret, so a shorter one is used.
	in := join("postgres://app:", "x9", "@db.internal:5432/app")
	got, n := screenOne(t, in)
	if n != 1 || strings.Contains(got, ":x9@") {
		t.Fatalf("got %q (%d)", got, n)
	}
	if utf8.RuneCountInString(got) > utf8.RuneCountInString(in) {
		t.Fatalf("%q grew to %q", in, got)
	}
}

func TestBuiltinIsIdempotent(t *testing.T) {
	in := "a " + fakeGitHubToken() + " and " + join("postgres://app:", chars(12, alnum), "@db:5432/x")
	once, n := screenOne(t, in)
	if n != 2 {
		t.Fatalf("first pass redacted %d, want 2: %q", n, once)
	}
	if twice, m := screenOne(t, once); twice != once || m != 0 {
		t.Fatalf("second pass changed %q to %q (%d)", once, twice, m)
	}
}

func TestBuiltinScreensEachText(t *testing.T) {
	a, b := fakeGitHubToken(), fakeGitHubToken()
	res := Builtin{}.screen([]string{"one " + a, "plain", "two " + b})
	if res.Redactions != 2 || res.Texts[1] != "plain" ||
		strings.Contains(res.Texts[0], a) || strings.Contains(res.Texts[2], b) {
		t.Fatalf("got %q (%d)", res.Texts, res.Redactions)
	}
}
