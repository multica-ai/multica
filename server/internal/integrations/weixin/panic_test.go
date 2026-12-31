package weixin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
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

type panicTypingStore struct {
	*memoryTypingStore
	calls atomic.Int32
}

func (s *panicTypingStore) IsWeixinTypingActive(context.Context, db.IsWeixinTypingActiveParams) (bool, error) {
	s.calls.Add(1)
	panic("typing lookup")
}

// A keepalive that panics removes itself, so the next message starts another.
func TestTypingKeepaliveThatPanicsIsCleanedUp(t *testing.T) {
	box := testBox(t)
	encrypted, err := box.Seal([]byte("token"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(installConfig{AppID: "bot", UserID: "owner", BaseURL: DefaultBaseURL, TokenEncrypted: base64.StdEncoding.EncodeToString(encrypted)})
	store := &panicTypingStore{memoryTypingStore: &memoryTypingStore{}}
	n := NewTypingNotifier(store, box, nil)
	n.Start(t.Context())
	sessionID := dbid.NewV7()
	inst := engine.ResolvedInstallation{ID: dbid.NewV7(), Platform: db.ChannelInstallation{Config: cfg}}
	msg := channel.InboundMessage{Source: channel.Source{SenderID: "owner"}}
	for want := int32(1); want <= 2; want++ {
		n.OnIngested(t.Context(), inst, msg, sessionID, dbid.NewV7())
		n.wg.Wait()
		if got := store.calls.Load(); got != want {
			t.Fatalf("keepalives started = %d, want %d", got, want)
		}
	}
}
