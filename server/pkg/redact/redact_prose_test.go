package redact

import (
	"encoding/base64"
	"strings"
	"testing"
)

// Prose keeps ordinary URL query parameters, Markdown links, lowercase code
// snippets, comparisons (==), and ordinary prose intact while Text masks them.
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
		"DB_PASSWORD=<your password>",
		`strings.HasPrefix(l, "API_KEY=") || strings.HasPrefix(l, "TOKEN=")`,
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

// An uppercase NAME=value keeps its name and loses its whole value, and the
// Markdown around it stays as written.
func TestProseMasksAssignments(t *testing.T) {
	t.Parallel()
	const masked = "DB_PASSWORD=[REDACTED CREDENTIAL]"
	npm := asm("npm_", "0123456789abcdefghijklmnopqrstuvwxyz")
	hf := asm("hf_", "abcdefghijklmnopqrstuvwxyzABCDEFGH")
	ghp := asm("ghp_", "abcdefghijklmnopqrstuvwxyz0123456789AB")

	for _, tc := range []struct{ name, in, want string }{
		{"plain", "EXAMPLE_TOKEN=abc123def456", "EXAMPLE_TOKEN=[REDACTED CREDENTIAL]"},
		{"unknown prefix", "STRIPE_WEBHOOK_SECRET=" + asm("whsec_", "live_", "q8Zr0aPp"), "STRIPE_WEBHOOK_SECRET=[REDACTED CREDENTIAL]"},
		{"name without underscore", "PGPASSWORD=hunter2", "PGPASSWORD=[REDACTED CREDENTIAL]"},
		{"url without password", "set DATABASE_URL=postgres://localhost/dev before running", "set DATABASE_URL=[REDACTED CREDENTIAL] before running"},
		{"connection string", "REDIS_URL=" + asm("rediss://:", "Pa55word", "@cache:6380"), "REDIS_URL=[REDACTED CREDENTIAL]"},
		{"connection string, @ in password", "DATABASE_URL=" + asm("postgres://u:", "p@ss", "@host/db"), "DATABASE_URL=[REDACTED CREDENTIAL]"},
		{"known token keeps its label", "GITHUB_TOKEN=" + ghp, "GITHUB_TOKEN=[REDACTED GITHUB TOKEN]"},

		// Delimiters nobody opened before the name are part of the value.
		{"quoted, brackets", `DB_PASSWORD="p@ss[123]"`, masked},
		{"quoted, other quote", `DB_PASSWORD="foo'bar" DB_PASSWORD='foo"bar'`, masked + " " + masked},
		{"quoted, backtick", "DB_PASSWORD=\"p@ss`word\"", masked},
		{"quoted, spaces", `DB_PASSWORD="my secret pass"`, masked},
		{"quoted, escaped quote", `DB_PASSWORD="foo\"bar baz"`, masked},
		{"quoted, angle bracket", `DB_PASSWORD="s3c<ret"`, masked},
		{"brackets", "DB_PASSWORD=[mysecret] DB_PASSWORD=(mysecret)", masked + " " + masked},
		{"backticks", "DB_PASSWORD=`hunter2`", masked},
		{"closers inside", "DB_PASSWORD=a)b]c>d`e\"f'g<h", masked},
		{"angle brackets, not a placeholder", "DB_PASSWORD=<Hunter2-9>", masked},
		{"quoted name", `echo 'DB_PASSWORD='hunter2 "DB_PASSWORD="hunter2`, `echo '` + masked + ` "` + masked},
		{"nested quotes", `"DB_PASSWORD="hunter2" next"`, `"` + masked + ` next"`},
		{"escaped json", `{"env":"DB_PASSWORD=\"hunter2\"","n":1}`, `{"env":"` + masked + `","n":1}`},
		{"escaped json, trailing backslash", `{"env":"DB_PASSWORD=hunter2\\","n":1}`, `{"env":"` + masked + `","n":1}`},

		// Only an exact marker is kept, and a token inside a value does not split it.
		{"marker-like value", "API_KEY=[REDACTED_" + asm("my_real", "_secret_key") + "]", "API_KEY=[REDACTED CREDENTIAL]"},
		{"npm token inside", "DB_PASSWORD=pre-" + npm + "-tail", masked},
		{"hugging face token inside", "DB_PASSWORD=pre-" + hf + "-tail", masked},
		{"github token inside", "DB_PASSWORD=pre-" + ghp + "-tail", masked},
		{"quoted token inside", `DB_PASSWORD="pre-` + npm + `-tail"`, masked},

		// Markdown, HTML and quotes around the assignment survive.
		{"inline code", "run `export DB_PASSWORD=hunter2`，然后重启", "run `export " + masked + "`，然后重启"},
		{"inline code, quoted", "`DB_PASSWORD=\"a b\"`, `B_TOKEN=x`.", "`" + masked + "`, `B_TOKEN=[REDACTED CREDENTIAL]`."},
		{"parentheses", "(DB_PASSWORD=hunter2).", "(" + masked + ")."},
		{"markdown link", "[a](https://example.com/?API_KEY=hunter2)，[b](https://example.com/?link_token=x)", "[a](https://example.com/?API_KEY=[REDACTED CREDENTIAL])，[b](https://example.com/?link_token=x)"},
		{"angle brackets", "<DB_PASSWORD=hunter2>", "<" + masked + ">"},
		{"quotes", `docker run -e "DB_PASSWORD=hunter2" -e 'A_TOKEN=x' app`, `docker run -e "` + masked + `" -e 'A_TOKEN=[REDACTED CREDENTIAL]' app`},
		{"html break", "DB_PASSWORD=hunter2<br>A_TOKEN=x<br />next", masked + "<br>A_TOKEN=[REDACTED CREDENTIAL]<br />next"},
		{"html code", "<code>DB_PASSWORD=hunter2</code>", "<code>" + masked + "</code>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Prose(tc.in)
			if got != tc.want {
				t.Fatalf("Prose(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if twice := Prose(got); twice != got {
				t.Fatalf("Prose is not idempotent: once=%q twice=%q", got, twice)
			}
		})
	}

	for _, secret := range []string{
		"ACCESS_TOKEN=placeholder-value",
		`DB_PASSWORD="my secret pass"`,
		"PASSWORD=[REDACTED " + asm("hunter", "2") + "]",
	} {
		encoded := base64.StdEncoding.EncodeToString([]byte(secret))
		if got := Prose(encoded); got != base64Placeholder {
			t.Errorf("Prose(base64 of %q) = %q, want %q", secret, got, base64Placeholder)
		}
	}
}

// The Bearer rule runs before the npm and Hugging Face rules in both modes, so
// a known token inside an opaque one does not leave the rest readable.
func TestProseMasksOpaqueBearer(t *testing.T) {
	t.Parallel()
	const want = "Authorization: Bearer [REDACTED]"
	opaque := asm("7f3c9a1e5b2d4f6a", "8c0e1b3d5f7a9c2e")
	npm := asm("npm_", "0123456789abcdefghijklmnopqrstuvwxyz")
	hf := asm("hf_", "abcdefghijklmnopqrstuvwxyzABCDEFGH")
	for _, in := range []string{
		"Authorization: Bearer " + opaque,
		"Authorization: Bearer " + opaque + "==",
		"Authorization: bearer " + opaque,
		"Authorization: Bearer pre-" + npm + "-tail",
		"Authorization: Bearer pre-" + hf + "-tail",
	} {
		if got := Prose(in); got != want {
			t.Errorf("Prose(%q) = %q, want %q", in, got, want)
		}
		if got := Text(in); !strings.HasPrefix(got, want) || strings.Contains(got, "-tail") {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactConnectionStringForms(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		asm("rediss://:", "Pa55word", "@cache:6380"):           "[REDACTED CONNECTION STRING]@cache:6380",
		asm("postgres://app:", "ab/cd", "@db/x"):               "[REDACTED CONNECTION STRING]@db/x",
		asm("postgres://app:", "ab//cd", "@db/x"):              "[REDACTED CONNECTION STRING]@db/x",
		asm("postgres://app:", "/abcd", "@db/x"):               "[REDACTED CONNECTION STRING]@db/x",
		asm("postgres://app@server:", "Pa55word", "@db.net/x"): "[REDACTED CONNECTION STRING]@db.net/x",
	} {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
		if got := Prose(in); got != want {
			t.Errorf("Prose(%q) = %q, want %q", in, got, want)
		}
	}
}
