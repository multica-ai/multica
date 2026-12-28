package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

func decodeCloudFrontBase64(t *testing.T, encoded string) string {
	t.Helper()
	standard := strings.NewReplacer("-", "+", "_", "=", "~", "/").Replace(encoded)
	decoded, err := base64.StdEncoding.DecodeString(standard)
	if err != nil {
		t.Fatalf("decode CloudFront base64: %v", err)
	}
	return string(decoded)
}

func TestCloudFrontSignedURLWithContentDisposition(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	signer := &CloudFrontSigner{
		keyPairID:  "K123",
		privateKey: key,
	}

	got := signer.SignedURLWithContentDisposition(
		"https://static.example.test/uploads/report.md",
		`attachment; filename="report.md"`,
		time.Unix(1893456000, 0),
	)
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse signed URL: %v", err)
	}
	q := u.Query()
	if got := q.Get("response-content-disposition"); got != `attachment; filename="report.md"` {
		t.Fatalf("response-content-disposition = %q", got)
	}
	if got := q.Get("Key-Pair-Id"); got != "K123" {
		t.Fatalf("Key-Pair-Id = %q", got)
	}
	if q.Get("Signature") == "" {
		t.Fatalf("missing Signature in %q", got)
	}

	policy := decodeCloudFrontBase64(t, q.Get("Policy"))
	if !strings.Contains(policy, "response-content-disposition=attachment%3B+filename%3D%22report.md%22") {
		t.Fatalf("policy did not include signed response-content-disposition: %s", policy)
	}
}

func newTestCloudFrontSigner(t *testing.T) *CloudFrontSigner {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return &CloudFrontSigner{keyPairID: "K123", privateKey: key, domain: "static.example.test"}
}

// verifiedPolicy returns the policy text after checking signature covers it.
func verifiedPolicy(t *testing.T, s *CloudFrontSigner, policy, signature string) string {
	t.Helper()
	doc := decodeCloudFrontBase64(t, policy)
	sum := sha1.Sum([]byte(doc))
	if err := rsa.VerifyPKCS1v15(&s.privateKey.PublicKey, crypto.SHA1, sum[:], []byte(decodeCloudFrontBase64(t, signature))); err != nil {
		t.Fatalf("signature does not cover policy %s: %v", doc, err)
	}
	return doc
}

func TestCloudFrontPolicyFormat(t *testing.T) {
	signer := newTestCloudFrontSigner(t)
	expiry := time.Unix(1893456000, 0)

	cookies := map[string]string{}
	for _, c := range signer.SignedCookies(expiry) {
		cookies[c.Name] = c.Value
	}
	want := `{"Statement":[{"Resource":"https://static.example.test/*","Condition":{"DateLessThan":{"AWS:EpochTime":1893456000}}}]}`
	if got := verifiedPolicy(t, signer, cookies["CloudFront-Policy"], cookies["CloudFront-Signature"]); got != want {
		t.Fatalf("cookie policy = %s, want %s", got, want)
	}

	const objectURL = "https://static.example.test/workspaces/w1/a1.png"
	signed := signer.SignedURL(objectURL, expiry)
	if !strings.HasPrefix(signed, objectURL+"?Policy=") {
		t.Fatalf("signed URL = %q, want %q unchanged", signed, objectURL)
	}
	u, err := url.Parse(signed)
	if err != nil {
		t.Fatalf("parse signed URL: %v", err)
	}
	want = `{"Statement":[{"Resource":"` + objectURL + `","Condition":{"DateLessThan":{"AWS:EpochTime":1893456000}}}]}`
	if got := verifiedPolicy(t, signer, u.Query().Get("Policy"), u.Query().Get("Signature")); got != want {
		t.Fatalf("URL policy = %s, want %s", got, want)
	}
}

func TestCloudFrontSignedURLEncodesObjectKey(t *testing.T) {
	signer := newTestCloudFrontSigner(t)
	expiry := time.Unix(1893456000, 0)

	for _, tc := range []struct{ name, key, encoded string }{
		{"plain", "workspaces/w1/a1.tar", "workspaces/w1/a1.tar"},
		{"no extension", "workspaces/w1/a1", "workspaces/w1/a1"},
		{"non-ASCII", "workspaces/w1/a1.\u6587", "workspaces/w1/a1.%E6%96%87"},
		{"space and hash", "workspaces/w1/a1.a b#c", "workspaces/w1/a1.a%20b%23c"},
		{"quote and backslash", `workspaces/w1/a1.a"b\c`, "workspaces/w1/a1.a%22b%5Cc"},
		{"control character", "workspaces/w1/a1.a\nb", "workspaces/w1/a1.a%0Ab"},
		{"asterisk", "users/u1/a*.png", "users/u1/a%2A.png"},
		{"question mark", "users/u1/a?b.png", "users/u1/a%3Fb.png"},
		{"percent", "users/u1/a%2Fb.png", "users/u1/a%252Fb.png"},
		{"malformed percent", "users/u1/a%zz.png", "users/u1/a%25zz.png"},
	} {
		for _, disposition := range []string{"", `attachment; filename="a*b?.md"; filename*=UTF-8''a%2Ab`} {
			t.Run(tc.name+"/"+disposition, func(t *testing.T) {
				resource := "https://static.example.test/" + tc.encoded
				if disposition != "" {
					resource += "?response-content-disposition=" + url.QueryEscape(disposition)
				}

				signed := signer.SignedURLWithContentDisposition("https://static.example.test/"+tc.key, disposition, expiry)
				if !strings.HasPrefix(signed, resource) {
					t.Fatalf("signed URL = %q, want prefix %q", signed, resource)
				}
				u, err := url.Parse(signed)
				if err != nil {
					t.Fatalf("parse signed URL: %v", err)
				}
				if u.Path != "/"+tc.key {
					t.Fatalf("signed path = %q, want object key %q", u.Path, tc.key)
				}

				doc := verifiedPolicy(t, signer, u.Query().Get("Policy"), u.Query().Get("Signature"))
				want, err := json.Marshal(resource)
				if err != nil {
					t.Fatal(err)
				}
				if wantDoc := `{"Statement":[{"Resource":` + string(want) + `,"Condition":{"DateLessThan":{"AWS:EpochTime":1893456000}}}]}`; doc != wantDoc {
					t.Fatalf("policy = %s, want %s", doc, wantDoc)
				}
				if strings.Contains(resource, "*") {
					t.Fatalf("resource has an unencoded asterisk: %q", resource)
				}
			})
		}
	}
}

func TestCloudFrontSignerTrailingSlashDomain(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
	t.Setenv("CLOUDFRONT_KEY_PAIR_ID", "K123")
	t.Setenv("CLOUDFRONT_DOMAIN", "static.example.test/")
	t.Setenv("COOKIE_DOMAIN", ".example.test")
	t.Setenv("CLOUDFRONT_PRIVATE_KEY_SECRET", "")
	t.Setenv("CLOUDFRONT_PRIVATE_KEY", base64.StdEncoding.EncodeToString(pemBytes))

	signer := NewCloudFrontSignerFromEnv()
	if signer == nil {
		t.Fatal("NewCloudFrontSignerFromEnv() returned nil")
	}
	if signer.domain != "static.example.test" {
		t.Fatalf("signer.domain = %q, want static.example.test", signer.domain)
	}

	expiry := time.Unix(1893456000, 0)
	want := `{"Statement":[{"Resource":"https://static.example.test/*","Condition":{"DateLessThan":{"AWS:EpochTime":1893456000}}}]}`

	for name, s := range map[string]*CloudFrontSigner{
		"env":    signer,
		"direct": {keyPairID: "K123", privateKey: key, domain: "static.example.test/"},
	} {
		t.Run(name, func(t *testing.T) {
			cookies := map[string]string{}
			for _, c := range s.SignedCookies(expiry) {
				cookies[c.Name] = c.Value
			}
			if got := verifiedPolicy(t, s, cookies["CloudFront-Policy"], cookies["CloudFront-Signature"]); got != want {
				t.Fatalf("cookie policy = %s, want %s", got, want)
			}
		})
	}
}
