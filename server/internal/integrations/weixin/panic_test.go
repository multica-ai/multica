package weixin

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The cursor moves past a batch with a message that panics; otherwise WeChat
// would return the same batch on every poll.
func TestConnectSkipsMessageThatPanics(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &memoryAccount{cancel: cancel, state: db.WeixinAccountState{GetUpdatesBuf: "previous"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "getupdates") {
			_, _ = w.Write([]byte(`{"ret":0}`))
			return
		}
		_, _ = w.Write([]byte(`{"ret":0,"get_updates_buf":"next","msgs":[
			{"message_id":1,"from_user_id":"owner","message_type":1,"item_list":[{"type":1,"text_item":{"text":"bad"}}]},
			{"message_id":2,"from_user_id":"owner","message_type":1,"item_list":[{"type":1,"text_item":{"text":"good"}}]}]}`))
	}))
	defer server.Close()
	var handled []string
	c := &weixinChannel{creds: credentials{installConfig: installConfig{AppID: "bot", UserID: "owner"}}, api: newAPI(server.URL, "token", server.Client()), q: store, box: testBox(t), logger: slog.Default(),
		handler: func(_ context.Context, msg channel.InboundMessage) error {
			if msg.Text == "bad" {
				panic("bad message")
			}
			handled = append(handled, msg.Text)
			return nil
		}}
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if len(handled) != 1 || handled[0] != "good" || store.state.GetUpdatesBuf != "next" {
		t.Fatalf("handled = %v, cursor = %q", handled, store.state.GetUpdatesBuf)
	}
}
