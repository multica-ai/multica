package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// albumPhoto is one item of a group album. Telegram puts the caption on a
// single item and sends the others without any text.
func albumPhoto(id int64, album, caption string) Update {
	return Update{UpdateID: id, Message: &Message{
		MessageID: id, From: &User{ID: 3, FirstName: "Ada"}, Chat: Chat{ID: -42, Type: "supergroup"},
		MediaGroupID: album, Caption: caption,
		Photo: []PhotoSize{{FileID: "p" + string(rune('0'+id))}},
	}}
}

// runPolls feeds batches through the real polling loop, one getUpdates answer
// each, and returns what reached the engine.
func runPolls(t *testing.T, batches ...[]Update) []channel.InboundMessage {
	t.Helper()
	var handled []channel.InboundMessage
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/getUpdates") {
			t.Errorf("unexpected call %s", r.URL.Path)
		}
		if polls == len(batches) {
			cancel()
			return
		}
		result, err := json.Marshal(batches[polls])
		if err != nil {
			t.Error(err)
		}
		polls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":` + string(result) + `}`))
	}))
	defer srv.Close()
	c := &telegramChannel{
		botID: 999, botUsername: "my_bot", acceptsMedia: true,
		api:     newBotAPI(srv.URL, "123:secret", srv.Client()),
		handler: func(_ context.Context, m channel.InboundMessage) error { handled = append(handled, m); return nil },
		logger:  testLogger(),
		recent:  newRecentContextBuffer(DefaultRecentContextSize),
	}
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if polls != len(batches) {
		t.Fatalf("polled %d of %d batches", polls, len(batches))
	}
	return handled
}

func TestGroupAlbumReachesTheEngineWhole(t *testing.T) {
	const caption = "@my_bot compare these"
	for _, tt := range []struct {
		name    string
		batches [][]Update
		want    []string
	}{
		{
			name:    "one batch",
			batches: [][]Update{{albumPhoto(1, "a", caption), albumPhoto(2, "a", ""), albumPhoto(3, "a", "")}},
			want:    []string{"p1", "p2", "p3"},
		},
		{
			name:    "split across polls",
			batches: [][]Update{{albumPhoto(1, "a", caption)}, {albumPhoto(2, "a", ""), albumPhoto(3, "a", "")}},
			want:    []string{"p1", "p2", "p3"},
		},
		{
			name:    "caption on a later item",
			batches: [][]Update{{albumPhoto(1, "a", ""), albumPhoto(2, "a", caption)}},
			want:    []string{"p1", "p2"},
		},
		{
			name:    "another album stays out",
			batches: [][]Update{{albumPhoto(1, "a", caption), albumPhoto(2, "b", ""), albumPhoto(3, "a", "")}},
			want:    []string{"p1", "p3"},
		},
		{
			name:    "a plain photo after a mention stays out",
			batches: [][]Update{{albumPhoto(1, "", caption), albumPhoto(2, "", "")}},
			want:    []string{"p1"},
		},
		{
			name:    "an album nobody addressed stays out",
			batches: [][]Update{{albumPhoto(1, "a", "holiday"), albumPhoto(2, "a", "")}},
		},
		{
			// /issue ends the command without an agent run; the other items
			// must not start one.
			name:    "an issue command keeps its own photo only",
			batches: [][]Update{{albumPhoto(1, "a", "/issue@my_bot broken page"), albumPhoto(2, "a", "")}},
			want:    []string{"p1"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, msg := range runPolls(t, tt.batches...) {
				if !msg.AddressedToBot {
					t.Errorf("message %s reached the engine unaddressed", msg.MessageID)
				}
				raw, err := decodeTelegramRaw(msg)
				if err != nil || len(raw.Media) != 1 {
					t.Fatalf("raw = %+v, err = %v", raw, err)
				}
				got = append(got, raw.Media[0].FileID)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("files reaching the engine = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGroupAlbumItemCarriesOnlyItsOwnPhoto(t *testing.T) {
	chatter := Update{UpdateID: 1, Message: &Message{
		MessageID: 1, From: &User{ID: 4, FirstName: "Bob"}, Chat: Chat{ID: -42, Type: "supergroup"}, Text: "hello all",
	}}
	handled := runPolls(t, []Update{chatter}, []Update{albumPhoto(2, "a", "@my_bot compare"), albumPhoto(3, "a", "")})
	if len(handled) != 3 || handled[0].AddressedToBot {
		t.Fatalf("handled = %+v, want the chatter and both photos", handled)
	}
	handled = handled[1:]
	if !strings.Contains(handled[0].Text, "hello all") {
		t.Fatalf("the captioned item lost its recent context: %q", handled[0].Text)
	}
	if handled[1].Text != "[Image]" {
		t.Fatalf("second item text = %q, want its marker alone", handled[1].Text)
	}
}

func TestUnboundSenderGetsOneHintPerGroupAlbum(t *testing.T) {
	var hints []sendMessageParams
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body sendMessageParams
		_ = json.NewDecoder(r.Body).Decode(&body)
		hints = append(hints, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":9,"chat":{"id":-42,"type":"supergroup"}}}`))
	}))
	defer srv.Close()
	r := NewOutboundReplier(OutboundReplierConfig{APIBase: srv.URL, HTTPClient: srv.Client(), Logger: testLogger()})
	inst := engine.ResolvedInstallation{Platform: db.ChannelInstallation{Config: []byte(`{"bot_token_encrypted":"MTIzOnNlY3JldA=="}`)}}

	for _, msg := range runPolls(t, []Update{albumPhoto(1, "a", "@my_bot compare"), albumPhoto(2, "a", ""), albumPhoto(3, "a", "")}) {
		r.Reply(context.Background(), inst, msg, engine.Result{Outcome: engine.OutcomeNeedsBinding})
	}
	if len(hints) != 1 || hints[0].Text != msgBindingGroupHint || hints[0].ReplyParameters == nil || hints[0].ReplyParameters.MessageID != 1 {
		t.Fatalf("hints = %+v, want one on the captioned item", hints)
	}
}
