package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// A message that panics is skipped and confirmed to Telegram, so it is not
// delivered again, and the messages after it are handled.
func TestConnectSkipsMessageThatPanics(t *testing.T) {
	var confirmed atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.Contains(r.URL.Path, "getUpdates") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
			return
		}
		var body getUpdatesParams
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Offset == 0 {
			_, _ = w.Write([]byte(`{"ok":true,"result":[
				{"update_id":10,"message":{"message_id":1,"from":{"id":42},"chat":{"id":42,"type":"private"},"text":"bad"}},
				{"update_id":11,"message":{"message_id":2,"from":{"id":42},"chat":{"id":42,"type":"private"},"text":"good"}}]}`))
			return
		}
		confirmed.Store(body.Offset)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	handled := make(chan string, 4)
	ch := &telegramChannel{botID: 999, botUsername: "my_bot", api: newBotAPI(srv.URL, "123:abc", srv.Client()), logger: testLogger(),
		handler: func(_ context.Context, m channel.InboundMessage) error {
			if m.Text == "bad" {
				panic("bad message")
			}
			handled <- m.Text
			return nil
		}}
	done := make(chan error, 1)
	go func() { done <- ch.Connect(ctx) }()

	select {
	case got := <-handled:
		if got != "good" {
			t.Fatalf("handled %q, want good", got)
		}
	case <-ctx.Done():
		t.Fatal("the message after the panic was not handled")
	}
	for confirmed.Load() == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if got := confirmed.Load(); got != 12 {
		t.Fatalf("next offset = %d, want 12", got)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Connect: %v", err)
	}
}

func TestHandOffAlbumSkipsAlbumThatPanics(t *testing.T) {
	ch := &telegramChannel{botID: 999, botUsername: "my_bot", logger: testLogger(), acceptsMedia: true,
		handler: func(context.Context, channel.InboundMessage) error { panic("bad album") }}
	item := Update{UpdateID: 10, Message: &Message{MessageID: 1, MediaGroupID: "g", From: &User{ID: 42},
		Chat: Chat{ID: 42, Type: "private"}, Photo: []PhotoSize{{FileID: "p"}}}}
	key, _ := albumKeyOf(item)
	if err := ch.handOffAlbum(context.Background(), newMemoryAlbumLedger(), &pendingAlbum{key: key, senderID: 42, items: []Update{item}}); err != nil {
		t.Fatalf("handOffAlbum: %v", err)
	}
}

// Telegram's updates are decoded as one batch, so this decoder must not panic
// out of it. A nil receiver is the simplest way to make it panic.
func TestRichMessageDecodePanicDoesNotEscape(t *testing.T) {
	var r *richMessage
	if err := r.UnmarshalJSON([]byte(`{"blocks":[]}`)); err != nil {
		t.Fatalf("err = %v, want nil so the rest of the batch decodes", err)
	}
}
