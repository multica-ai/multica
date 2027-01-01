package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/resend/resend-go/v2"
)

func TestAuthEmailResendLanguage(t *testing.T) {
	t.Setenv("FRONTEND_ORIGIN", "https://multica.example.com")
	for _, tc := range []struct {
		language, codeTitle, expiry, ignore, inviteTitle, action, signIn string
	}{
		{"zh-Hans", "你的登录验证码", "10 分钟", "如果不是你本人操作", "邀请你加入工作区", "接受邀请", "你需要先登录"},
		{"zh-Hant", "你的登入驗證碼", "10 分鐘", "如果不是你本人操作", "邀請你加入工作區", "接受邀請", "你需要先登入"},
		{"en", "Your verification code", "10 minutes", "If you didn't request this code", "You're invited to join", "Accept invitation", "You'll need to sign in"},
		{"ja", "Your verification code", "10 minutes", "If you didn't request this code", "You're invited to join", "Accept invitation", "You'll need to sign in"},
		{"", "Your verification code", "10 minutes", "If you didn't request this code", "You're invited to join", "Accept invitation", "You'll need to sign in"},
	} {
		for _, invitation := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/invitation=%v", tc.language, invitation), func(t *testing.T) {
				captured := make(chan resend.SendEmailRequest, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var message resend.SendEmailRequest
					if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					captured <- message
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"id":"test-message"}`)
				}))
				defer server.Close()
				client := resend.NewCustomClient(&http.Client{Timeout: 5 * time.Second}, "test-only")
				client.BaseURL, _ = url.Parse(server.URL + "/")
				svc := &EmailService{client: client, fromEmail: "sender@example.com"}
				var err error
				if invitation {
					err = svc.SendInvitationEmail("recipient@example.com", "Alex", "Demo & Team", "test-invite", tc.language)
				} else {
					err = svc.SendVerificationCode("recipient@example.com", "123456", tc.language)
				}
				if err != nil {
					t.Fatal(err)
				}
				select {
				case msg := <-captured:
					if msg.From != "sender@example.com" || len(msg.To) != 1 || msg.To[0] != "recipient@example.com" {
						t.Fatalf("unexpected sender or recipient: %q %v", msg.From, msg.To)
					}
					want := []string{tc.codeTitle, tc.expiry, tc.ignore, "123456"}
					if invitation {
						want = []string{tc.inviteTitle, tc.action, tc.signIn, "Alex", "Demo &amp; Team", "https://multica.example.com/invite/test-invite"}
					}
					for _, text := range want {
						if !strings.Contains(msg.Html, text) {
							t.Errorf("body missing %q", text)
						}
					}
				case <-time.After(time.Second):
					t.Fatal("no Resend request captured")
				}
			})
		}
	}
}

func TestLocalizedInvitationPreservesEscaping(t *testing.T) {
	for _, language := range []string{"zh-Hans", "zh-Hant"} {
		t.Run(language, func(t *testing.T) {
			msg := buildInvitationParams("sender@example.com", "recipient@example.com", "Alex\r\n<script>", "Demo & "+strings.Repeat("x", 100), "https://multica.example.com/invite/test", language)
			if strings.ContainsAny(msg.Subject, "\r\n\t") || strings.Contains(msg.Subject, "&amp;") {
				t.Fatalf("subject lost its sanitization: %q", msg.Subject)
			}
			if len([]rune(msg.Subject)) > 2*maxSubjectFieldRunes+40 {
				t.Fatal("subject fields were not truncated")
			}
			if strings.Contains(msg.Html, "<script>") || !strings.Contains(msg.Html, "&lt;script&gt;") || !strings.Contains(msg.Html, "Demo &amp;") {
				t.Fatal("body lost HTML escaping")
			}
		})
	}
}
