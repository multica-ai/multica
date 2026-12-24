package redact

import (
	"encoding/base64"
	"strings"
	"testing"
)

// Telegram bot tokens have the shape the rule matches: an 8 to 10 digit bot
// id, ":" and a 35 character secret starting with A. Each fixture ends the
// secret differently, since the rule's right boundary depends on it.
var (
	tgSecretBody = asm("AA", strings.Repeat("fAk3_t-b", 4))
	tgToken      = asm("123456789", ":", tgSecretBody, "Q")  // 9 digit id, ends in a letter
	tgTokenDash  = asm("12345678", ":", tgSecretBody, "-")   // 8 digit id, ends in "-"
	tgTokenUnder = asm("1234567890", ":", tgSecretBody, "_") // 10 digit id, ends in "_"
)

func TestRedactTelegramBotToken(t *testing.T) {
	t.Parallel()
	const marker = "[REDACTED_TELEGRAM_BOT_TOKEN]"
	for _, tc := range []struct{ name, input, want string }{
		{"bare", "token is " + tgToken + " ok", "token is " + marker + " ok"},
		{"bare ending in hyphen", "token is " + tgTokenDash + " ok", "token is " + marker + " ok"},
		{"ending in hyphen at the end", tgTokenDash, marker},
		{"bare ending in underscore", "token is " + tgTokenUnder + ".", "token is " + marker + "."},
		{"inline code", "`" + tgTokenDash + "`", "`" + marker + "`"},
		{"non-ASCII neighbours", "令牌" + tgToken + "。", "令牌" + marker + "。"},
		{"Bot API URL", "https://api.telegram.org/bot" + tgToken + "/getMe", "https://api.telegram.org/bot" + marker + "/getMe"},
		{"Bot API file URL", "https://api.telegram.org/file/bot" + tgTokenUnder + "/photos/file_1.jpg", "https://api.telegram.org/file/bot" + marker + "/photos/file_1.jpg"},
		{"Go HTTP error", `Post "https://api.telegram.org/bot` + tgTokenDash + `/sendMessage": dial tcp: i/o timeout`, `Post "https://api.telegram.org/bot` + marker + `/sendMessage": dial tcp: i/o timeout`},
		{"JSON value", `{"bot_token": "` + tgToken + `"}`, `{"bot_token": "` + marker + `"}`},
		{"code argument", `telebot.TeleBot("` + tgTokenDash + `")`, `telebot.TeleBot("` + marker + `")`},
		{"after JSON escapes", `{"t":"line1\n` + tgTokenDash + `\t` + tgTokenUnder + `"}`, `{"t":"line1\n` + marker + `\t` + marker + `"}`},
		{"Apprise URL", "tgram://" + tgToken + "/123456", "tgram://" + marker + "/123456"},
		{"adjacent tokens", tgTokenDash + "," + tgToken, marker + "," + marker},
		{"hyphen after", tgToken + "-tail", marker + "-tail"},
		{"assignment", "TELEGRAM_BOT_TOKEN=" + tgToken, "TELEGRAM_BOT_TOKEN=" + marker},
		{"inside connection password", "redis://app:pre-" + tgToken + "-tail@cache.example.com:6379", "[REDACTED CONNECTION STRING]@cache.example.com:6379"},
		{"inside assigned value", "DB_PASSWORD=pre-" + tgToken + "-tail", "DB_PASSWORD=[REDACTED CREDENTIAL]"},
		{"base64", base64.StdEncoding.EncodeToString([]byte("token " + tgToken + " ok\n")), base64Placeholder},
	} {
		t.Run(tc.name, func(t *testing.T) {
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

func TestRedactTelegramBotTokenBoundaries(t *testing.T) {
	t.Parallel()
	secret := tgToken[len("123456789:"):]
	for _, input := range []string{
		asm("1234567", ":", secret),        // 7 digit id
		asm("12345678901", ":", secret),    // 11 digit id
		tgToken[:len(tgToken)-1],           // 34 character secret
		tgToken + "0",                      // 36 character secret
		tgTokenDash + "x",                  // 36 characters, hyphen inside
		asm("123456789", ":B", secret[1:]), // secret not starting with A
		asm("123456789", ":a", secret[1:]), // the A is case-sensitive
		"0" + tgTokenUnder,                 // glued to a preceding digit
		"X" + tgToken,                      // glued to a preceding letter
		"_" + tgToken,                      // glued to a preceding underscore
		`type="clm12345678:AgencyIdentificationCodeContentType"`,       // XSD type name
		`ref="clm12345:AgencyIdentificationCodeContentType"`,           // same, shorter id
		`type="clmbot12345678:AgencyIdentificationCodeContentType"`,    // "bot" ending a word
		asm("server/pkg/redact/redact.go:12345:", "A", secret[1:]),     // file:line reference
		asm("handler.go:1234:", "AuthorizationMiddlewareForTelegramX"), // same, word-shaped
	} {
		if got := Text(input); got != input {
			t.Errorf("non-token %q changed to %q", input, got)
		}
		if ms := Find(input); len(ms) != 0 {
			t.Errorf("Find(%q) = %+v, want nothing", input, ms)
		}
	}
}

func TestFindTelegramBotToken(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, input, token, want string }{
		{"bare", "use " + tgToken, tgToken, "use [REDACTED_TELEGRAM_BOT_TOKEN]"},
		{"Bot API URL", "https://api.telegram.org/bot" + tgTokenDash + "/getMe", tgTokenDash, "https://api.telegram.org/bot[REDACTED_TELEGRAM_BOT_TOKEN]/getMe"},
		{"after JSON escape", `{"t":"\n` + tgTokenUnder + `"}`, tgTokenUnder, `{"t":"\n[REDACTED_TELEGRAM_BOT_TOKEN]"}`},
		{"escaped Markdown", "use " + strings.ReplaceAll(tgTokenUnder, "_", `\_`), tgTokenUnder, "use [REDACTED_TELEGRAM_BOT_TOKEN]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ms := FindBoundedMarkdownEscaped(tc.input, 1<<20)
			if len(ms) != 1 || ms[0].Rule != RuleTelegramBotToken || ms[0].Value != tc.token {
				t.Fatalf("FindBoundedMarkdownEscaped = %+v, want one %s match for %q", ms, RuleTelegramBotToken, tc.token)
			}
			if got := Replace(tc.input, ms); got != tc.want {
				t.Errorf("Replace = %q, want %q", got, tc.want)
			}
		})
	}
}

// The preview hides the bot id and shows only the last four characters of the
// secret: the id starts with digits, so no prefix names the kind.
func TestMaskTelegramBotToken(t *testing.T) {
	t.Parallel()
	for token, want := range map[string]string{
		tgToken:      "••••••••t-bQ",
		tgTokenDash:  "••••••••t-b-",
		tgTokenUnder: "••••••••t-b_",
	} {
		ms := Find(token)
		if len(ms) != 1 {
			t.Fatalf("Find(%q) = %+v, want one match", token, ms)
		}
		if got := Mask(ms[0]); got != want {
			t.Errorf("Mask(%q) = %q, want %q", token, got, want)
		}
	}
}
