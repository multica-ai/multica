package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// Telegram reports what happened in a chat (a pin, a new member) as a message
// from the member who did it. Nobody wrote anything to the bot.
func TestDispatchIgnoresServiceMessages(t *testing.T) {
	notices := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		notices++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":7,"chat":{"id":3,"type":"private"}}}`))
	}))
	defer srv.Close()

	const (
		private = `"chat":{"id":3,"type":"private"}`
		group   = `"chat":{"id":-100200,"type":"supergroup"}`
	)
	for name, tc := range map[string]struct {
		chat, event string
		wantNotice  bool
	}{
		"pin":                       {chat: private, event: `"pinned_message":{"message_id":4,"date":1,"chat":{"id":3,"type":"private"},"text":"hi"}`},
		"auto-delete timer":         {chat: private, event: `"message_auto_delete_timer_changed":{"message_auto_delete_time":86400}`},
		"background":                {chat: private, event: `"chat_background_set":{"type":{"type":"fill"}}`},
		"new topic":                 {chat: private, event: `"message_thread_id":9,"is_topic_message":true,"forum_topic_created":{"name":"T","icon_color":1}`},
		"group pin":                 {chat: group, event: `"pinned_message":{"message_id":4,"date":1,"chat":{"id":-100200,"type":"supergroup"},"text":"hi"}`},
		"group join":                {chat: group, event: `"new_chat_members":[{"id":5,"first_name":"Eve"}]`},
		"group join from community": {chat: group, event: `"community_chat_joined":{}`},
		"group title":               {chat: group, event: `"new_chat_title":"Team"`},
		"group photo gone":          {chat: group, event: `"delete_chat_photo":true`},
		// Still something the member sent to the bot.
		"sticker": {chat: private, event: `"sticker":{"file_id":"s"}`, wantNotice: true},
		"contact": {chat: private, event: `"contact":{"phone_number":"1","first_name":"Eve"}`, wantNotice: true},
	} {
		t.Run(name, func(t *testing.T) {
			notices = 0
			c := &telegramChannel{
				botID: 999, botUsername: "my_bot", api: newBotAPI(srv.URL, "123:secret", srv.Client()),
				handler: func(_ context.Context, msg channel.InboundMessage) error {
					t.Errorf("reached the engine: %+v", msg)
					return nil
				},
				logger: testLogger(), recent: newRecentContextBuffer(DefaultRecentContextSize),
			}
			var u Update
			if err := json.Unmarshal([]byte(`{"update_id":1,"message":{"message_id":21,"date":2,"from":{"id":3,"first_name":"Ada"},`+tc.chat+`,`+tc.event+`}}`), &u); err != nil {
				t.Fatal(err)
			}
			if err := c.dispatch(context.Background(), u); err != nil {
				t.Fatal(err)
			}
			if got := notices == 1; got != tc.wantNotice || notices > 1 {
				t.Errorf("notices = %d, want notice %v", notices, tc.wantNotice)
			}
			if window := c.recent.Snapshot(-100200, 0); len(window) != 0 {
				t.Errorf("recorded as conversation: %+v", window)
			}
		})
	}
}
