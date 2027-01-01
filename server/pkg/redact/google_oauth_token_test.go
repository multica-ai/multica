package redact

import (
	"encoding/base64"
	"strings"
	"testing"
)

func googleOAuthTokens() []string {
	return []string{
		asm("ya29.", "a0AfH6SMBx0123456789abcdef_XYZ-1234"), // standard user OAuth token
		asm("ya29.", "c.b0AXv0zT0123456789abcdef_9876"),     // service account / GCE dot-segmented token
		asm("ya29.", "a0AfH6SMBx0123456789abcdef-"),         // ends with hyphen
		asm("ya29.", "a0AfH6SMBx0123456789abcdef_"),         // ends with underscore
	}
}

func TestRedactGoogleOAuthToken(t *testing.T) {
	t.Parallel()
	const marker = "[REDACTED_GOOGLE_OAUTH_TOKEN]"
	for i, tok := range googleOAuthTokens() {
		for _, tc := range []struct{ name, input, want string }{
			{"bare", "token " + tok + " leaked", "token " + marker + " leaked"},
			{"inline code", "`" + tok + "`", "`" + marker + "`"},
			{"trailing period", "got " + tok + ".", "got " + marker + "."},
			{"non-ASCII neighbours", "令牌" + tok + "。", "令牌" + marker + "。"},
			{"JSON value", `{"GOOGLE_OAUTH_ACCESS_TOKEN":"` + tok + `"}`, `{"GOOGLE_OAUTH_ACCESS_TOKEN":"` + marker + `"}`},
			{"after JSON escapes", `{"t":"line1\n` + tok + `\t` + tok + `"}`, `{"t":"line1\n` + marker + `\t` + marker + `"}`},
			{"assignment", "GOOGLE_OAUTH_ACCESS_TOKEN=" + tok, "GOOGLE_OAUTH_ACCESS_TOKEN=" + marker},
			{"adjacent tokens", tok + "," + tok, marker + "," + marker},
			{"inside connection password", "redis://app:pre-" + tok + "-tail@cache.example.com:6379", "[REDACTED CONNECTION STRING]@cache.example.com:6379"},
			{"inside assigned value", "DB_PASSWORD=pre-" + tok + "-tail", "DB_PASSWORD=[REDACTED CREDENTIAL]"},
			{"base64", base64.StdEncoding.EncodeToString([]byte("token " + tok + " ok\n")), base64Placeholder},
		} {
			t.Run(string(rune('0'+i))+"/"+tc.name, func(t *testing.T) {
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

func TestRedactGoogleOAuthTokenBoundaries(t *testing.T) {
	t.Parallel()
	tok := asm("ya29.", "a0AfH6SMBx0123456789abcdef")
	for _, input := range []string{
		asm("ya29.", "0123456789abcdef123"),        // 19 chars (too short)
		asm("ya29.", ".0123456789abcdef123456789"), // dot immediately after prefix
		asm("YA29.", "a0AfH6SMBx0123456789abcdef"), // uppercase prefix
		"X" + tok,      // glued to preceding word char
		"_" + tok,      // glued to preceding underscore
		"ya29.example", // short placeholder
	} {
		if got := Text(input); got != input {
			t.Errorf("non-token %q changed to %q", input, got)
		}
		if ms := Find(input); len(ms) != 0 {
			t.Errorf("Find(%q) = %+v, want nothing", input, ms)
		}
	}
}

func TestFindGoogleOAuthToken(t *testing.T) {
	t.Parallel()
	for i, tok := range googleOAuthTokens() {
		for _, tc := range []struct{ name, input, want string }{
			{"bare", "use " + tok, "use [REDACTED_GOOGLE_OAUTH_TOKEN]"},
			{"trailing period", "use " + tok + ".", "use [REDACTED_GOOGLE_OAUTH_TOKEN]."},
			{"after JSON escape", `{"t":"\n` + tok + `"}`, `{"t":"\n[REDACTED_GOOGLE_OAUTH_TOKEN]"}`},
			{"escaped Markdown", "use " + strings.ReplaceAll(tok, "_", `\_`), "use [REDACTED_GOOGLE_OAUTH_TOKEN]"},
		} {
			t.Run(string(rune('0'+i))+"/"+tc.name, func(t *testing.T) {
				ms := FindBoundedMarkdownEscaped(tc.input, 1<<20)
				if len(ms) != 1 || ms[0].Rule != RuleGoogleOAuthToken || ms[0].Value != tok {
					t.Fatalf("FindBoundedMarkdownEscaped = %+v, want one %s match for %q", ms, RuleGoogleOAuthToken, tok)
				}
				if got := Replace(tc.input, ms); got != tc.want {
					t.Errorf("Replace = %q, want %q", got, tc.want)
				}
			})
		}
	}
	ms := Find("use " + asm("ya29.", "a0AfH6SMBx0123456789abcdef_XYZ-1234"))
	if len(ms) != 1 {
		t.Fatalf("Find = %+v, want one match", ms)
	}
	if got, want := Mask(ms[0]), "ya29.••••••••1234"; got != want {
		t.Errorf("Mask = %q, want %q", got, want)
	}
}

func TestRedactGoogleOAuthTokenBearer(t *testing.T) {
	t.Parallel()
	for _, tok := range []string{
		asm("ya29.", "a0AfH6SMBx0123456789abcdef_XYZ-1234"),
		asm("ya29.", "c.b0AXv0zT0123456789abcdef_9876"),
	} {
		input := "Authorization: Bearer " + tok
		const want = "Authorization: Bearer [REDACTED]"
		for name, fn := range map[string]func(string) string{"Text": Text, "Prose": Prose} {
			if got := fn(input); got != want {
				t.Errorf("%s(%q) = %q, want %q", name, input, got, want)
			}
		}
	}
}

// Early and late Markdown-escaped underscores must redact in Text/Prose and
// fingerprint as the unescaped token in Find / FindBoundedMarkdownEscaped.
func TestRedactGoogleOAuthTokenMarkdownEscapedUnderscore(t *testing.T) {
	t.Parallel()
	const marker = "[REDACTED_GOOGLE_OAUTH_TOKEN]"
	early := asm("ya29.", "a") + `\_` + asm("", "AfH6SMBx0123456789abcdefXY")
	late := asm("ya29.", "a0AfH6SMBx0123456789abcdef") + `\_` + asm("", "XYZ-1")
	earlyTok := strings.ReplaceAll(early, `\_`, "_")
	lateTok := strings.ReplaceAll(late, `\_`, "_")
	for _, tc := range []struct{ name, escaped, tok string }{
		{"early", early, earlyTok},
		{"late", late, lateTok},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Text/Prose run redactEscapedRuns first, which replaces a Markdown-escaped
			// secret run with the generic credential marker.
			for name, redact := range map[string]func(string) string{"Text": Text, "Prose": Prose} {
				if got, want := redact("token "+tc.escaped+" leaked"), "token [REDACTED CREDENTIAL] leaked"; got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			for _, find := range []struct {
				name string
				fn   func(string) []Match
			}{
				{"Find", Find},
				{"FindBounded", func(s string) []Match { return FindBounded(s, 1<<20) }},
				{"FindBoundedMarkdownEscaped", func(s string) []Match { return FindBoundedMarkdownEscaped(s, 1<<20) }},
			} {
				ms := find.fn("use " + tc.escaped)
				if len(ms) != 1 || ms[0].Rule != RuleGoogleOAuthToken || ms[0].Value != tc.tok {
					t.Fatalf("%s = %+v, want one match with Value %q", find.name, ms, tc.tok)
				}
				if got := Replace("use "+tc.escaped, ms); got != "use "+marker {
					t.Errorf("%s Replace = %q", find.name, got)
				}
			}
		})
	}
}

// Question cards Markdown-escape underscores in option text. Manual redact
// fingerprints Match.Value; FindBounded and FindBoundedMarkdownEscaped must
// agree so a finding recorded from the card still matches when redacting.
func TestGoogleOAuthTokenQuestionCardManualRedactFingerprint(t *testing.T) {
	t.Parallel()
	tok := asm("ya29.", "a0AfH6SMBx0123456789abcdef_XYZ-1")
	escaped := "Choose an environment.\n\n- Yes: Token " + strings.ReplaceAll(tok, "_", `\_`)
	msCard := FindBoundedMarkdownEscaped(escaped, 1<<20)
	msBound := FindBounded(escaped, 1<<20)
	if len(msCard) != 1 || len(msBound) != 1 {
		t.Fatalf("card=%+v bound=%+v, want one match each", msCard, msBound)
	}
	if msCard[0].Value != tok || msBound[0].Value != tok {
		t.Fatalf("fingerprints disagree: card=%q bound=%q want=%q", msCard[0].Value, msBound[0].Value, tok)
	}
	got := Replace(escaped, msCard)
	if strings.Contains(got, tok) || (strings.Contains(got, "ya29.") && strings.Contains(got, `\_`)) {
		t.Fatalf("manual redact left token material: %q", got)
	}
	if !strings.Contains(got, "[REDACTED_GOOGLE_OAUTH_TOKEN]") {
		t.Fatalf("manual redact missing placeholder: %q", got)
	}
}

// glpat- + 20 body chars + escaped-underscore tail must keep the same Match.Value as on main.
func TestGitLabMarkdownEscapedTailFingerprintUnchanged(t *testing.T) {
	t.Parallel()
	body := asm("glpat-", "abcdefghijklmnopqrst") // 20 body chars
	escaped := body + `\_` + "tail"
	msBound := FindBounded(escaped, 1<<20)
	msEsc := FindBoundedMarkdownEscaped(escaped, 1<<20)
	if len(msBound) != 1 || msBound[0].Rule != RuleGitLabToken || msBound[0].Value != body {
		t.Fatalf("FindBounded = %+v, want Value %q", msBound, body)
	}
	if len(msEsc) != 1 || msEsc[0].Rule != RuleGitLabToken || msEsc[0].Value != body {
		t.Fatalf("FindBoundedMarkdownEscaped = %+v, want Value %q (same as main)", msEsc, body)
	}
}

// Early and late Markdown-escaped hyphens must redact in Text/Prose and
// fingerprint as the unescaped token in Find / FindBoundedMarkdownEscaped.
func TestRedactGoogleOAuthTokenMarkdownEscapedHyphen(t *testing.T) {
	t.Parallel()
	const marker = "[REDACTED_GOOGLE_OAUTH_TOKEN]"
	early := asm("ya29.", "a") + `\-` + asm("", "AfH6SMBx0123456789abcdefXY")
	late := asm("ya29.", "01234567890123456789") + `\-` + asm("", "XYZ1234")
	earlyTok := strings.ReplaceAll(early, `\-`, "-")
	lateTok := strings.ReplaceAll(late, `\-`, "-")
	for _, tc := range []struct{ name, escaped, tok string }{
		{"early", early, earlyTok},
		{"late", late, lateTok},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, redact := range map[string]func(string) string{"Text": Text, "Prose": Prose} {
				if got, want := redact("token "+tc.escaped+" leaked"), "token [REDACTED CREDENTIAL] leaked"; got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			for _, find := range []struct {
				name string
				fn   func(string) []Match
			}{
				{"Find", Find},
				{"FindBounded", func(s string) []Match { return FindBounded(s, 1<<20) }},
				{"FindBoundedMarkdownEscaped", func(s string) []Match { return FindBoundedMarkdownEscaped(s, 1<<20) }},
			} {
				ms := find.fn("use " + tc.escaped)
				if len(ms) != 1 || ms[0].Rule != RuleGoogleOAuthToken || ms[0].Value != tc.tok {
					t.Fatalf("%s = %+v, want one match with Value %q", find.name, ms, tc.tok)
				}
				if got := Replace("use "+tc.escaped, ms); got != "use "+marker {
					t.Errorf("%s Replace = %q", find.name, got)
				}
			}
		})
	}
}

// Connection strings whose password contains a Markdown-escaped token must still
// have the entire password masked rather than leaving a trailing suffix visible.
func TestRedactConnectionStringWithMarkdownEscapedToken(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, input, want string }{
		{
			"escaped underscore",
			"redis://app:" + asm("ya29.", "01234567890123456789") + `\_` + "XYZ!tail@cache:6379",
			"[REDACTED CONNECTION STRING]@cache:6379",
		},
		{
			"escaped hyphen",
			"redis://app:" + asm("ya29.", "01234567890123456789") + `\-` + "XYZ!tail@cache:6379",
			"[REDACTED CONNECTION STRING]@cache:6379",
		},
		{
			"token as the user name",
			"redis://" + asm("ya29.", "01234567890123456789") + `\_` + "XYZ:secret@cache:6379",
			"[REDACTED CONNECTION STRING]@cache:6379",
		},
		{
			"token as the user name and a comma in the password",
			"redis://" + asm("ya29.", "01234567890123456789") + `\_` + "XYZ:secret,part@cache:6379",
			"[REDACTED CONNECTION STRING]@cache:6379",
		},
		{
			"comma after the token in the password",
			"redis://app:" + asm("ya29.", "01234567890123456789") + `\_` + "XYZ,tail@cache:6379",
			"[REDACTED CONNECTION STRING]@cache:6379",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, redact := range map[string]func(string) string{"Text": Text, "Prose": Prose} {
				if got := redact(tc.input); got != tc.want {
					t.Errorf("%s(%q) = %q, want %q", name, tc.input, got, tc.want)
				}
			}
		})
	}
}

// A URL without a password must not reach the "@" of a value in a later field,
// which would leave the end of that value visible.
func TestRedactConnectionStringStopsAtNextField(t *testing.T) {
	t.Parallel()
	escaped := asm("ya29.", "01234567890123456789") + `\_XYZ`
	for _, tc := range []struct{ name, input, want string }{
		{
			"plain password",
			`{"url":"redis://cache:6379","password":"p@ssword"}`,
			`{"url":"redis://cache:6379","password":"[REDACTED]"}`,
		},
		{
			"password with an escape",
			`{"url":"redis://cache:6379","password":"p\_a@ssword"}`,
			`{"url":"redis://cache:6379","password":"[REDACTED]"}`,
		},
		{
			"password starting with an escaped token",
			`{"url":"redis://cache:6379","password":"` + escaped + `@ssword"}`,
			`{"url":"redis://cache:6379","password":"[REDACTED]"}`,
		},
		{
			"escaped token before an assignment",
			`["redis://cache:6379","` + escaped + `","TOKEN=p@ssword"]`,
			`["redis://cache:6379","[REDACTED CREDENTIAL]","TOKEN=[REDACTED CREDENTIAL]"]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Text(tc.input); got != tc.want {
				t.Errorf("Text(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

// A labelled password that contains an escaped token is masked to its end.
func TestRedactLabelledPasswordWithMarkdownEscapedToken(t *testing.T) {
	t.Parallel()
	in := "密码：" + asm("ya29.", "01234567890123456789") + `\_XYZ!tail`
	if got, want := Text(in), "密码：[REDACTED]"; got != want {
		t.Errorf("Text(%q) = %q, want %q", in, got, want)
	}
}

// An escaped token in the middle of an assigned value must not end that value.
func TestRedactAssignmentWithMarkdownEscapedToken(t *testing.T) {
	t.Parallel()
	in := "TOKEN=x@y:" + asm("ya29.", "01234567890123456789") + `\_XYZ!tail next`
	want := "TOKEN=[REDACTED CREDENTIAL] next"
	for name, redact := range map[string]func(string) string{"Text": Text, "Prose": Prose} {
		if got := redact(in); got != want {
			t.Errorf("%s(%q) = %q, want %q", name, in, got, want)
		}
	}
}
