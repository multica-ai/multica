package service

import (
	"strings"
	"testing"
	"time"
)

func TestChannelAccountLinkedEmail(t *testing.T) {
	msg := ChannelAccountLinkedEmail{
		To: "alex@example.com", Platform: "feishu", AccountID: "ou_1", AccountName: "<b>Ada</b>",
		WorkspaceName: "Acme & Co", At: time.Date(2026, time.March, 4, 9, 30, 0, 0, time.UTC),
		SettingsURL: "https://app.example.com/acme/settings?tab=profile&section=linked-chat-accounts",
	}
	for _, tc := range []struct {
		language, subject string
		want              []string
	}{
		{"", "A Feishu / Lark account was linked to your Multica account", []string{"run as alex@example.com", "March 4, 2026 at 09:30 UTC", "Wasn&#39;t you?"}},
		{"ja", "A Feishu / Lark account was linked to your Multica account", nil},
		{"zh-Hans", "你的 Multica 账号绑定了一个飞书账号", []string{"以 alex@example.com 的身份运行", "2026年3月4日 09:30 (UTC)"}},
		{"zh-Hant", "你的 Multica 帳號綁定了一個飛書帳號", []string{"以 alex@example.com 的身分執行"}},
	} {
		msg.Language = tc.language
		subject, body := buildChannelAccountLinkedEmail(msg)
		if subject != tc.subject {
			t.Errorf("%q: subject = %q, want %q", tc.language, subject, tc.subject)
		}
		for _, want := range append(tc.want, "&lt;b&gt;Ada&lt;/b&gt; (ou_1)", "Acme &amp; Co", "support@multica.ai",
			`href="https://app.example.com/acme/settings?tab=profile&amp;section=linked-chat-accounts"`) {
			if !strings.Contains(body, want) {
				t.Errorf("%q: body is missing %q", tc.language, want)
			}
		}
		if strings.Contains(body, "<b>Ada") || strings.Contains(body, "%!") {
			t.Errorf("%q: body has unescaped or malformed text", tc.language)
		}
	}
}

func TestChannelAccountLinkedEmailLeavesOutWhatIsUnknown(t *testing.T) {
	_, body := buildChannelAccountLinkedEmail(ChannelAccountLinkedEmail{To: "alex@example.com", Platform: "wecom", AccountID: "T-1"})
	if !strings.Contains(body, ">T-1<") || strings.Contains(body, "href=\"\"") {
		t.Fatal("an account without a name or a settings link must show its id and no empty link")
	}
}
