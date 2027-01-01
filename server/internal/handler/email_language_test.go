package handler

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// Capture the actual SMTP message so the test checks the handler's language
// selection and rendered delivery together, without sending external email.
func captureAuthEmail(t *testing.T) (*service.EmailService, <-chan *mail.Message) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	messages := make(chan *mail.Message, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		// 连接随用例结束清理，避免共享数据库繁忙时被固定短时限误判。
		stop := context.AfterFunc(t.Context(), func() { _ = conn.Close() })
		defer stop()
		reader := textproto.NewReader(bufio.NewReader(conn))
		fmt.Fprint(conn, "220 localhost test\r\n")
		for {
			line, err := reader.ReadLine()
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
				fmt.Fprint(conn, "250 localhost\r\n")
			case line == "DATA":
				fmt.Fprint(conn, "354 continue\r\n")
				message, err := mail.ReadMessage(reader.DotReader())
				if err != nil {
					return
				}
				body, err := io.ReadAll(message.Body)
				if err != nil {
					return
				}
				message.Body = strings.NewReader(string(body))
				messages <- message
				fmt.Fprint(conn, "250 accepted\r\n")
			case line == "QUIT":
				fmt.Fprint(conn, "221 bye\r\n")
				return
			default:
				fmt.Fprint(conn, "250 OK\r\n")
			}
		}
	}()
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	t.Setenv("SMTP_HOST", host)
	t.Setenv("SMTP_PORT", port)
	t.Setenv("SMTP_USERNAME", "")
	t.Setenv("SMTP_PASSWORD", "")
	t.Setenv("SMTP_TLS", "starttls")
	t.Setenv("SMTP_FROM_EMAIL", "sender@example.com")
	t.Setenv("SMTP_EHLO_NAME", "localhost")
	t.Setenv("RESEND_API_KEY", "")
	return service.NewEmailService(), messages
}

func TestAuthEmailsFollowRecipientLanguage(t *testing.T) {
	t.Setenv("FRONTEND_ORIGIN", "https://multica.example.com")
	for _, invitation := range []bool{false, true} {
		for _, tc := range []struct {
			language, codeSubject, inviteSubject string
		}{
			{"zh-Hans", "Multica 登录验证码", "邀请你加入工作区"},
			{"zh-Hant", "Multica 登入驗證碼", "邀請你加入工作區"},
			{"en", "Your Multica verification code", "invited you to"},
			{"ja", "Your Multica verification code", "invited you to"},
			{"", "Your Multica verification code", "invited you to"},
			{"new-user", "Your Multica verification code", "invited you to"},
		} {
			t.Run(fmt.Sprintf("%s/invitation=%v", tc.language, invitation), func(t *testing.T) {
				email := fmt.Sprintf("email-language-%d@example.com", time.Now().UnixNano())
				if tc.language != "new-user" {
					dbfx.Insert(t, "user", testutil.Cols{"email": email, "name": "Email recipient", "language": tc.language})
				}
				h := *testHandler
				var messages <-chan *mail.Message
				h.EmailService, messages = captureAuthEmail(t)
				var inv InvitationResponse
				if invitation {
					req := newRequest(http.MethodPost, "/api/workspaces/"+testWorkspaceID+"/members", CreateMemberRequest{Email: email, Role: "member"})
					testutil.Call(t, h.CreateInvitation, withURLParam(req, "id", testWorkspaceID)).Want(http.StatusCreated).JSON(&inv)
					t.Cleanup(func() {
						_, _ = testPool.Exec(context.Background(), "DELETE FROM workspace_invitation WHERE id = $1", inv.ID)
					})
				} else {
					req := testutil.JSONRequest(http.MethodPost, "/auth/send-code", map[string]string{"email": email})
					testutil.Call(t, h.SendCode, req).Want(http.StatusOK)
					t.Cleanup(func() {
						_, _ = testPool.Exec(context.Background(), "DELETE FROM verification_code WHERE email = $1", email)
					})
				}
				select {
				case msg := <-messages:
					subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
					if err != nil {
						t.Fatal(err)
					}
					want := tc.codeSubject
					if invitation {
						want = tc.inviteSubject
					}
					if !strings.Contains(subject, want) {
						t.Errorf("subject = %q; want %q", subject, want)
					}
					if msg.Header.Get("To") != email {
						t.Fatalf("recipient = %q; want %q", msg.Header.Get("To"), email)
					}
					var bodyReader io.Reader = msg.Body
					if strings.EqualFold(msg.Header.Get("Content-Transfer-Encoding"), "quoted-printable") {
						bodyReader = quotedprintable.NewReader(bodyReader)
					}
					body, err := io.ReadAll(bodyReader)
					if err != nil {
						t.Fatal(err)
					}
					if invitation && !strings.Contains(string(body), "https://multica.example.com/invite/"+inv.ID) {
						t.Fatal("invitation lost its original link")
					}
				case <-t.Context().Done():
					t.Fatal("no SMTP email captured")
				}
			})
		}
	}
}
