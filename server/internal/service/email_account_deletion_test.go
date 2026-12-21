package service

import (
	"html"
	"strings"
	"testing"
	"time"
)

func TestAccountDeletionCodeEmailStatesConsequencesBeforeTheCode(t *testing.T) {
	t.Setenv("MULTICA_SUPPORT_EMAIL", "")
	subject, body := buildAccountDeletionCodeEmail(AccountDeletionCodeEmail{
		To:                   "alex@example.com",
		Code:                 "482915",
		ExpiresIn:            10 * time.Minute,
		SoleMemberWorkspaces: []string{"<script>alert(1)</script>"},
	})
	if subject != "Confirm permanent deletion of your Multica account" {
		t.Fatalf("subject = %q", subject)
	}
	for _, want := range []string{
		"482915",
		"can't be undone",
		"1 workspace will be deleted with your account.",
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		"Didn't ask to delete your account?",
		"support@multica.ai",
		"expires in 10 minutes",
	} {
		if !strings.Contains(body, html.EscapeString(want)) && !strings.Contains(body, want) {
			t.Errorf("body is missing %q", want)
		}
	}
	if strings.Contains(body, "<script>") {
		t.Fatal("workspace names must be escaped")
	}
}

func TestAccountDeletionEmailsFollowTheUsersLanguage(t *testing.T) {
	for _, tc := range []struct {
		lang, codeSubject, doneSubject string
	}{
		{"zh-Hans", "确认永久删除你的 Multica 账号", "你的 Multica 账号已删除"},
		{"zh-Hant", "確認永久刪除你的 Multica 帳號", "你的 Multica 帳號已刪除"},
		{"ja", "Confirm permanent deletion of your Multica account", "Your Multica account has been deleted"},
		{"", "Confirm permanent deletion of your Multica account", "Your Multica account has been deleted"},
	} {
		codeSubject, _ := buildAccountDeletionCodeEmail(AccountDeletionCodeEmail{To: "a@example.com", Code: "111111", Language: tc.lang})
		doneSubject, _ := buildAccountDeletedEmail(AccountDeletedEmail{To: "a@example.com", Language: tc.lang})
		if codeSubject != tc.codeSubject || doneSubject != tc.doneSubject {
			t.Errorf("%q: subjects = %q / %q", tc.lang, codeSubject, doneSubject)
		}
	}
}

func TestAccountDeletionEmailCapsTheWorkspaceList(t *testing.T) {
	names := make([]string, maxListedWorkspaces+3)
	for i := range names {
		names[i] = "Workspace"
	}
	names[0] = strings.Repeat("x", 200)
	_, body := buildAccountDeletedEmail(AccountDeletedEmail{To: "a@example.com", DeletedWorkspaces: names})
	if !strings.Contains(body, "and 3 more") {
		t.Fatal("names past the cap should be summarized")
	}
	if strings.Contains(body, strings.Repeat("x", maxWorkspaceNameRunes+1)) {
		t.Fatal("a long workspace name should be truncated")
	}
}

func TestAccountDeletionEmailsUseTheSenderOverride(t *testing.T) {
	svc := &EmailService{}
	var sent []OutboundEmail
	svc.SetAccountEmailSender(func(msg OutboundEmail) error {
		sent = append(sent, msg)
		return nil
	})
	if err := svc.SendAccountDeletionCode(AccountDeletionCodeEmail{To: "a@example.com", Code: "123456"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SendAccountDeletedEmail(AccountDeletedEmail{To: "a@example.com"}); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[0].Code != "123456" || sent[1].Code != "" {
		t.Fatalf("sent = %+v", sent)
	}
}

func TestAccountDeletionCodeIsLoggedOnlyWithoutAnEmailBackend(t *testing.T) {
	t.Setenv("RESEND_API_KEY", "")
	t.Setenv("SMTP_HOST", "")
	svc := NewEmailService()
	out := captureStdout(t, func() {
		_ = svc.SendAccountDeletionCode(AccountDeletionCodeEmail{To: "a@example.com", Code: "654321"})
	})
	if !strings.Contains(out, "654321") {
		t.Fatalf("dev fallback should print the code, got %q", out)
	}
}

func TestAccountDeletionEmailsUseTheConfiguredSupportEmail(t *testing.T) {
	t.Setenv("MULTICA_SUPPORT_EMAIL", "help@example.test")
	_, codeBody := buildAccountDeletionCodeEmail(AccountDeletionCodeEmail{To: "a@example.com", Code: "111111"})
	_, doneBody := buildAccountDeletedEmail(AccountDeletedEmail{To: "a@example.com"})
	for name, body := range map[string]string{"code": codeBody, "done": doneBody} {
		if !strings.Contains(body, "mailto:help@example.test") {
			t.Errorf("%s email should link the configured support address", name)
		}
		if strings.Contains(body, "support@multica.ai") {
			t.Errorf("%s email should not mention the upstream support address", name)
		}
	}

	// An invalid value falls back instead of being rendered into the email.
	t.Setenv("MULTICA_SUPPORT_EMAIL", `x"><script>@example.test`)
	_, body := buildAccountDeletedEmail(AccountDeletedEmail{To: "a@example.com"})
	if !strings.Contains(body, "support@multica.ai") || strings.Contains(body, "<script>") {
		t.Fatal("an invalid support address must fall back to the default")
	}
}
