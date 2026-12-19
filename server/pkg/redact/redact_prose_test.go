package redact

import (
	"encoding/base64"
	"strings"
	"testing"
)

// Prose keeps ordinary URL query parameters, Markdown links, lowercase code
// snippets, comparisons (==), and ordinary prose intact while Text masks them
// via namedValuePatterns.
func TestProseKeepsURLsCodeAndProse(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"[Join group](https://example.com/add?link_token=abc123def456)",
		"https://api.example.com/items?page_token=xyz789&limit=20",
		`token := r.Header.Get("X-Token")`,
		"interface Login {\n  password: string;\n}",
		`apiKey := os.Getenv("API_KEY"); SECRET_KEY: settings.secret`,
		"send it as a Bearer token in the Authorization header",
		"if (TOKEN==expected) { return }",
		"send as Bearer\nserver/pkg/redact/redact.go",
		"DB_PASSWORD=<your-password>",
	} {
		if got := Prose(in); got != in {
			t.Errorf("Prose(%q) = %q, want unchanged", in, got)
		}
		if Text(in) == in {
			t.Errorf("Text(%q) unchanged; test case no longer distinguishes Prose from Text", in)
		}
	}

	// Non-secret URL with an @ in a query parameter must stay intact in both
	// Prose and Text.
	emailURL := "postgres://localhost:5432/app?email=alice@example.com"
	if got := Prose(emailURL); got != emailURL {
		t.Errorf("Prose(%q) = %q, want unchanged", emailURL, got)
	}
	if got := Text(emailURL); got != emailURL {
		t.Errorf("Text(%q) = %q, want unchanged", emailURL, got)
	}
}

// Prose still masks every credential recognized by its own shape, including
// inside URLs, after a parameter/env label or "Bearer", or base64-encoded.
func TestProseMasksCredentialShapes(t *testing.T) {
	t.Parallel()
	const hex40 = "0123456789abcdef0123456789abcdef01234567"
	awsAccess := asm("AKIA", "IOSFODNN7EXAMPLE")
	awsSecret := asm("aws_secret_access_key = ", "wJalrXUtnFEMI/K7MDENG/", "bPxRfiCYEXAMPLEKEY")
	pemKey := asm("-----BEGIN RSA ", "PRIVATE KEY-----\n", "MIIEowIBAAKCAQEA\n", "-----END RSA ", "PRIVATE KEY-----")
	ghp := asm("ghp_", "abcdefghijklmnopqrstuvwxyz0123456789AB")
	ghFine := asm("github_", "pat_", "11ABCDE0Q0abcdefghijkl_MNOPQRSTUVWXYZ0123456789abcdefghijklmnopqrstuvwxyzABCD")
	openAI := asm("sk-", "ant-", "abcdefghijklmnopqrstuvwxyz")
	slackBot := asm("xox", "b-123456789012-1234567890123-AbCdEfGhIjKl")
	slackApp := asm("xa", "pp-1-A0000000000-1111111111-abcdefdeadbeefcafe")
	gitlab := asm("glpat-", "AbCdEfGhIjKlMnOpQrStUvWx")
	google := asm("AIza", "SyD1234567890abcdefghijklmnopqrstuv")
	stripeSK := asm("sk_", "live_", "51Abcdef0000000000000000")
	stripeRK := asm("rk_", "live_", "51Abcdef0000000000000000")
	jwt := asm("eyJ", "hbGciOiJIUzI1NiJ9.", "eyJzdWIiOiJzeW50aGV0aWMifQ.", "abcdefghijklm")
	connStr := asm("postgres://app:", "s3cretpw", "@db.example.com:5432/app")
	slashConn := asm("postgres://app:", "ab/cd", "@db/x")
	redissConn := asm("rediss://:", "Pa55word", "@cache:6380")
	redisConn := asm("redis://:", "Pa55word", "@cache:6379")
	mongoSrvConn := asm("mongodb+srv://app:", "s3cretpw", "@cluster0.example.mongodb.net/app")
	amqpsConn := asm("amqps://mq:", "s3cretpw", "@broker.example.com:5671/vhost")
	encodedGHP := base64.StdEncoding.EncodeToString([]byte("GH=" + ghp + "\n"))
	encodedMat := base64.StdEncoding.EncodeToString([]byte(asm("mat_", hex40) + "\n"))

	for _, tc := range []struct {
		name        string
		in          string
		secret      string
		placeholder string
	}{
		{"aws access key", "key " + awsAccess, awsAccess, "[REDACTED AWS KEY]"},
		{"aws secret key", awsSecret, "wJalrXUtnFEMI", "[REDACTED AWS SECRET]"},
		{"pem private key", pemKey, "MIIEowIBAAKCAQEA", "[REDACTED PRIVATE KEY]"},
		{"github classic", "push with " + ghp, ghp[4:], "[REDACTED GITHUB TOKEN]"},
		{"github fine-grained", "clone " + ghFine, ghFine[11:], "[REDACTED GITHUB TOKEN]"},
		{"openai/anthropic", "key " + openAI, openAI[7:], "[REDACTED API KEY]"},
		{"slack bot", "bot " + slackBot, "AbCdEfGhIjKl", "[REDACTED SLACK TOKEN]"},
		{"slack app", "app " + slackApp, "abcdefdeadbeefcafe", "[REDACTED SLACK TOKEN]"},
		{"gitlab", "gl " + gitlab, gitlab[6:], "[REDACTED GITLAB TOKEN]"},
		{"multica mat", "posted " + asm("mat_", hex40), hex40, "[REDACTED_MULTICA_TOKEN]"},
		{"multica mul", "MULTICA_TOKEN=" + asm("mul_", hex40), hex40, "[REDACTED_MULTICA_TOKEN]"},
		{"multica mdt", "daemon " + asm("mdt_", hex40), hex40, "[REDACTED_MULTICA_TOKEN]"},
		{"multica mcn", "cloud " + asm("mcn_", hex40), hex40, "[REDACTED_MULTICA_TOKEN]"},
		{"google api key", "gemini " + google, google[4:], "[REDACTED GOOGLE API KEY]"},
		{"stripe sk_live", "stripe " + stripeSK, stripeSK[8:], "[REDACTED STRIPE KEY]"},
		{"stripe rk_live", "stripe " + stripeRK, stripeRK[8:], "[REDACTED STRIPE KEY]"},
		{"jwt", "jwt " + jwt, jwt[20:], "[REDACTED JWT]"},
		{"bearer jwt", "Authorization: Bearer " + jwt, jwt[20:], "[REDACTED JWT]"},
		{"connection string", connStr, "s3cretpw", "[REDACTED CONNECTION STRING]@"},
		{"connection string password with slash", slashConn, "ab/cd", "[REDACTED CONNECTION STRING]@"},
		{"rediss password-only", redissConn, "Pa55word", "[REDACTED CONNECTION STRING]@"},
		{"redis password-only", redisConn, "Pa55word", "[REDACTED CONNECTION STRING]@"},
		{"mongodb+srv connection string", mongoSrvConn, "s3cretpw", "[REDACTED CONNECTION STRING]@"},
		{"amqps connection string", amqpsConn, "s3cretpw", "[REDACTED CONNECTION STRING]@"},
		{"base64 github token", "blob " + encodedGHP, encodedGHP, base64Placeholder},
		{"base64 multica token", "blob " + encodedMat, encodedMat, base64Placeholder},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Prose(tc.in)
			if strings.Contains(got, tc.secret) {
				t.Fatalf("Prose(%q) = %q, secret %q survived", tc.in, got, tc.secret)
			}
			if !strings.Contains(got, tc.placeholder) {
				t.Fatalf("Prose(%q) = %q, want placeholder %q", tc.in, got, tc.placeholder)
			}
		})
	}
}

func TestProsePreservesLinkWhileMaskingCredentialInSameMessage(t *testing.T) {
	t.Parallel()
	ghp := asm("ghp_", "abcdefghijklmnopqrstuvwxyz0123456789AB")
	in := "[Join group](https://example.com/add?link_token=abc123) with token " + ghp
	got := Prose(in)
	want := "[Join group](https://example.com/add?link_token=abc123) with token [REDACTED GITHUB TOKEN]"
	if got != want {
		t.Fatalf("Prose(%q) = %q, want %q", in, got, want)
	}
}

func TestProseMasksNarrowedEnvAndOpaqueBearer(t *testing.T) {
	t.Parallel()
	encodedAccessEnv := base64.StdEncoding.EncodeToString([]byte("ACCESS_TOKEN=placeholder-value"))
	redissConn := asm("rediss://:", "Pa55word", "@cache:6380")
	dbPass := asm("Hunter2-", "Prod-9")
	whsec := asm("whsec_", "live_", "q8Zr0aPp")
	opaqueBearer := asm("7f3c9a1e5b2d4f6a", "8c0e1b3d5f7a9c2e")

	for _, tc := range []struct {
		name   string
		in     string
		secret string
		want   string
	}{
		{"db password env", "DB_PASSWORD=" + dbPass, dbPass, "[REDACTED CREDENTIAL]"},
		{"stripe webhook secret env", "STRIPE_WEBHOOK_SECRET=" + whsec, whsec, "[REDACTED CREDENTIAL]"},
		{"opaque bearer token", "Authorization: Bearer " + opaqueBearer, opaqueBearer, "Authorization: Bearer [REDACTED]"},
		{"opaque bearer token with padding", "Authorization: Bearer " + opaqueBearer + "==", opaqueBearer, "Authorization: Bearer [REDACTED]"},
		{"redis url env with rediss", "REDIS_URL=" + redissConn, "Pa55word", "REDIS_URL=[REDACTED CONNECTION STRING]@cache:6380"},
		{"database url env", "set DATABASE_URL=postgres://localhost/dev before running", "postgres://localhost/dev", "set [REDACTED CREDENTIAL] before running"},
		{"base64 access token env", encodedAccessEnv, encodedAccessEnv, base64Placeholder},
		{"double quoted env", `DB_PASSWORD="` + dbPass + `"`, dbPass, "[REDACTED CREDENTIAL]"},
		{"double quoted env containing angle bracket", `DB_PASSWORD="` + asm("s3c<", "ret") + `"`, "s3c<ret", "[REDACTED CREDENTIAL]"},
		{"single quoted env", "STRIPE_WEBHOOK_SECRET='" + whsec + "'", whsec, "[REDACTED CREDENTIAL]"},
		{"inline code env preserves backticks", "`DB_PASSWORD=" + dbPass + "`", dbPass, "`[REDACTED CREDENTIAL]`"},
		{"parenthesized env preserves parens", "(DB_PASSWORD=" + dbPass + ")", dbPass, "([REDACTED CREDENTIAL])"},
		{"angle bracketed env preserves angle brackets", "<DB_PASSWORD=" + dbPass + ">", dbPass, "<[REDACTED CREDENTIAL]>"},
		{"trailing html br tag after env", asm("DB_PASSWORD=", "sample") + "<br>next", "sample", "[REDACTED CREDENTIAL]<br>next"},
		{"html code tags around env", "<code>" + asm("DB_PASSWORD=", "sample") + "</code>", "sample", "<code>[REDACTED CREDENTIAL]</code>"},
		{"html code tags around quoted env", `<code>DB_PASSWORD="` + dbPass + `"</code>`, dbPass, "<code>[REDACTED CREDENTIAL]</code>"},
		{"markdown link uppercase query param preserves parens", "[link](https://example.com/?API_KEY=" + asm("secret", "value123") + ")", "secretvalue123", "[link](https://example.com/?[REDACTED CREDENTIAL])"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Prose(tc.in)
			if strings.Contains(got, tc.secret) {
				t.Fatalf("Prose(%q) = %q, secret %q survived", tc.in, got, tc.secret)
			}
			if got != tc.want {
				t.Fatalf("Prose(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if twice := Prose(got); twice != got {
				t.Fatalf("Prose is not idempotent: once=%q twice=%q", got, twice)
			}
		})
	}

	// Text still masks bare rediss:// password-only URIs and passwords containing '/'.
	if got := Text(redissConn); got != "[REDACTED CONNECTION STRING]@cache:6380" {
		t.Fatalf("Text(%q) = %q, want [REDACTED CONNECTION STRING]@cache:6380", redissConn, got)
	}
	slashConn := asm("postgres://app:", "ab/cd", "@db/x")
	if got := Text(slashConn); got != "[REDACTED CONNECTION STRING]@db/x" {
		t.Fatalf("Text(%q) = %q, want [REDACTED CONNECTION STRING]@db/x", slashConn, got)
	}
}
