package max

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

const groupUpdate = `{"update_type":"message_created","timestamp":1,"message":{"sender":{"user_id":51},"recipient":{"chat_id":-100,"chat_type":"chat"},"body":{"mid":"mid.original","text":"@multica_bot /help","markup":[{"type":"user_mention","user_link":"@multica_bot","from":0,"length":12}]}}}`

func TestWebhookAuthenticationAndPayload(t *testing.T) {
	cases := []struct {
		name, secret, body string
		status             int
		deliveries         int
	}{
		{"valid", "secret-test", groupUpdate, 200, 1},
		{"missing secret", "", groupUpdate, 401, 0},
		{"wrong secret", "attacker", "invalid json", 401, 0},
		{"invalid json", "secret-test", "invalid json", 400, 0},
		{"trailing json", "secret-test", groupUpdate + "{}", 400, 0},
		{"unknown event", "secret-test", `{"update_type":"bot_stopped"}`, 200, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			ch := &Channel{handle: func(_ context.Context, msg channel.InboundMessage) error {
				calls++
				if msg.Source.ChatID != "chat:-100" || msg.Text != "/help" || !msg.AddressedToBot || msg.MessageID != "mid.original" {
					t.Errorf("unexpected normalized message: %+v", msg)
				}
				return nil
			}}
			req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(tc.body))
			req.Header.Set(secretHeader, tc.secret)
			out := httptest.NewRecorder()
			ch.serveUpdate(out, req, pgtype.UUID{}, PublicConfig{BotID: "320", BotUsername: "multica_bot"}, "secret-test")
			if out.Code != tc.status || calls != tc.deliveries {
				t.Fatalf("got status %d, dispatches %d", out.Code, calls)
			}
		})
	}
}

func TestGroupReplyAddressesOnlyTheInstalledBot(t *testing.T) {
	body := `{"update_type":"message_created","message":{"sender":{"user_id":51},"recipient":{"chat_id":-100,"chat_type":"chat"},"link":{"type":"reply","sender":{"user_id":320,"is_bot":true},"message":{"mid":"mid.bot"}},"body":{"mid":"mid.response","text":"Thanks!"}}}`
	for _, tc := range []struct {
		bot  string
		want bool
	}{{"320", true}, {"321", false}} {
		msg, ok, err := decodeUpdate([]byte(body), pgtype.UUID{}, PublicConfig{BotID: tc.bot, BotUsername: "multica_bot"})
		if err != nil || !ok || msg.AddressedToBot != tc.want || msg.ReplyTo == nil || msg.ReplyTo.MessageID != "mid.bot" {
			t.Fatalf("decoded message %+v, %v, %v", msg, ok, err)
		}
	}
}
