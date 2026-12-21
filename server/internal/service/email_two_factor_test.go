package service

import (
	"html"
	"strings"
	"testing"
	"time"
)

func TestTwoFactorSetupCodeEmail(t *testing.T) {
	subject, body := buildTwoFactorSetupCodeEmail(TwoFactorCodeEmail{
		To:        "alex+<b>@example.com",
		Code:      "482915",
		ExpiresIn: 10 * time.Minute,
	})
	if subject != "Your code to turn on two-step verification" {
		t.Fatalf("subject = %q", subject)
	}
	for _, want := range []string{
		"482915",
		"alex+&lt;b&gt;@example.com",
		"This code expires in 10 minutes.",
		"Didn&#39;t ask for this?",
		"support@multica.ai",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body is missing %q", want)
		}
	}
	if strings.Contains(body, "<b>@example.com") {
		t.Fatal("the address must be escaped")
	}
}

func TestTwoFactorNoticeEmailsSayWhatHappened(t *testing.T) {
	at := time.Date(2026, time.March, 4, 9, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		event   TwoFactorEvent
		subject string
		want    string
	}{
		{TwoFactorEnabled, "Two-step verification is on for your Multica account", "Keep your recovery codes somewhere safe"},
		{TwoFactorDisabled, "Two-step verification was turned off for your Multica account", "no longer asks for a second step"},
		{TwoFactorRecoveryCodesRenewed, "Your Multica recovery codes were replaced", "The previous codes no longer work."},
		{TwoFactorRecoveryCodeUsed, "A recovery code was used on your Multica account", "You have 4 recovery codes left."},
		{TwoFactorPasskeyAdded, "A passkey was added to your Multica account", "A new passkey can now be used as the second step"},
		{TwoFactorPasskeyRemoved, "A passkey was removed from your Multica account", "It can no longer be used to sign in."},
		{TwoFactorAuthenticatorAdded, "An authenticator app was added to your Multica account", "Codes from an authenticator app can now be used"},
		{TwoFactorAuthenticatorRemoved, "The authenticator app was removed from your Multica account", "no longer work."},
	} {
		subject, body := buildTwoFactorNoticeEmail(TwoFactorNoticeEmail{
			To: "alex@example.com", Event: tc.event, At: at, RecoveryCodesLeft: 4,
		})
		if subject != tc.subject {
			t.Errorf("%s: subject = %q, want %q", tc.event, subject, tc.subject)
		}
		for _, want := range []string{tc.want, "alex@example.com", "March 4, 2026 at 09:30 UTC", "Wasn&#39;t you?", "support@multica.ai"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: body is missing %q", tc.event, want)
			}
		}
		if tc.event != TwoFactorRecoveryCodeUsed && strings.Contains(body, "recovery codes left") {
			t.Errorf("%s: only a used recovery code reports how many are left", tc.event)
		}
	}
}

func TestTwoFactorNoticeCountsRecoveryCodesLeft(t *testing.T) {
	for _, tc := range []struct {
		lang string
		left int
		want string
	}{
		{"", 9, "You have 9 recovery codes left."},
		{"", 1, "You have 1 recovery code left. Generate a new set in Settings."},
		{"", 0, "You have no recovery codes left. Generate a new set in Settings."},
		{"zh-Hans", 9, "你还剩 9 个恢复码。"},
		{"zh-Hans", 1, "你还剩 1 个恢复码。"},
		{"zh-Hans", 0, "你的恢复码已用完，请在设置中重新生成。"},
		{"zh-Hant", 0, "你的復原碼已用完，請在設定中重新產生。"},
	} {
		_, body := buildTwoFactorNoticeEmail(TwoFactorNoticeEmail{
			To: "a@example.com", Language: tc.lang, Event: TwoFactorRecoveryCodeUsed, RecoveryCodesLeft: tc.left,
		})
		if !strings.Contains(body, tc.want) {
			t.Errorf("%q with %d left: body is missing %q", tc.lang, tc.left, tc.want)
		}
	}
}

// A count that is not known is left out, not reported as none.
func TestTwoFactorNoticeLeavesOutACountItDoesNotKnow(t *testing.T) {
	for _, lang := range []string{"", "zh-Hans", "zh-Hant"} {
		_, body := buildTwoFactorNoticeEmail(TwoFactorNoticeEmail{
			To: "a@example.com", Language: lang, Event: TwoFactorRecoveryCodeUsed, RecoveryCodesLeft: -1,
		})
		c := twoFactorEmailLocale(lang)
		if !strings.Contains(body, html.EscapeString(c.notices[TwoFactorRecoveryCodeUsed].title)) {
			t.Errorf("%q: the notice lost its title", lang)
		}
		if strings.Contains(body, html.EscapeString(c.codesLeftNone)) {
			t.Errorf("%q: the notice says no recovery codes are left, and the count is not known", lang)
		}
	}
}

func TestTwoFactorEmailsFollowTheUsersLanguage(t *testing.T) {
	for _, tc := range []struct {
		lang, codeSubject, enabledSubject string
	}{
		{"zh-Hans", "开启两步验证的验证码", "你的 Multica 账号已开启两步验证"},
		{"zh-Hant", "開啟兩步驟驗證的驗證碼", "你的 Multica 帳號已開啟兩步驟驗證"},
		{"ja", "Your code to turn on two-step verification", "Two-step verification is on for your Multica account"},
		{"", "Your code to turn on two-step verification", "Two-step verification is on for your Multica account"},
	} {
		codeSubject, _ := buildTwoFactorSetupCodeEmail(TwoFactorCodeEmail{To: "a@example.com", Code: "111111", Language: tc.lang})
		enabledSubject, _ := buildTwoFactorNoticeEmail(TwoFactorNoticeEmail{To: "a@example.com", Language: tc.lang, Event: TwoFactorEnabled})
		if codeSubject != tc.codeSubject || enabledSubject != tc.enabledSubject {
			t.Errorf("%q: subjects = %q / %q", tc.lang, codeSubject, enabledSubject)
		}
	}
	// Every locale words every notice, and no notice exists in one locale only.
	events := []TwoFactorEvent{
		TwoFactorEnabled, TwoFactorDisabled, TwoFactorRecoveryCodesRenewed, TwoFactorRecoveryCodeUsed,
		TwoFactorPasskeyAdded, TwoFactorPasskeyRemoved, TwoFactorAuthenticatorAdded, TwoFactorAuthenticatorRemoved,
	}
	for _, c := range []twoFactorEmailCopy{twoFactorEmailEn, twoFactorEmailZhHans, twoFactorEmailZhHant} {
		for _, event := range events {
			if n := c.notices[event]; n.subject == "" || n.title == "" || !strings.Contains(n.body, "%s") {
				t.Errorf("%s: notice %q is incomplete", c.lang, event)
			}
		}
		if len(c.notices) != len(events) {
			t.Errorf("%s: %d notices, want %d", c.lang, len(c.notices), len(events))
		}
	}
}

func TestTwoFactorEmailsUseTheSenderOverride(t *testing.T) {
	svc := &EmailService{}
	var sent []OutboundEmail
	svc.SetAccountEmailSender(func(msg OutboundEmail) error {
		sent = append(sent, msg)
		return nil
	})
	if err := svc.SendTwoFactorSetupCode(TwoFactorCodeEmail{To: "a@example.com", Code: "135790"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SendTwoFactorNotice(TwoFactorNoticeEmail{To: "a@example.com", Event: TwoFactorDisabled}); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[0].Code != "135790" || sent[1].Code != "" ||
		sent[1].Subject != "Two-step verification was turned off for your Multica account" {
		t.Fatalf("sent = %+v", sent)
	}
}

func TestTwoFactorEmailsUseTheConfiguredSupportEmail(t *testing.T) {
	t.Setenv("MULTICA_SUPPORT_EMAIL", "help@example.test")
	_, codeBody := buildTwoFactorSetupCodeEmail(TwoFactorCodeEmail{To: "a@example.com", Code: "111111"})
	_, noticeBody := buildTwoFactorNoticeEmail(TwoFactorNoticeEmail{To: "a@example.com", Event: TwoFactorEnabled})
	for name, body := range map[string]string{"code": codeBody, "notice": noticeBody} {
		if !strings.Contains(body, "help@example.test") {
			t.Errorf("%s email should name the configured support address", name)
		}
		if strings.Contains(body, "support@multica.ai") {
			t.Errorf("%s email should not mention the upstream support address", name)
		}
	}
}
