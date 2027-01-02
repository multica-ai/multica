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

// part is one message of a group send by Ada (user 3) at second 100.
func part(id int64, text string, change ...func(*Message)) Update {
	m := &Message{
		MessageID: id, From: &User{ID: 3, FirstName: "Ada"},
		Chat: Chat{ID: -42, Type: "supergroup"}, Date: 100, Text: text,
	}
	for _, f := range change {
		f(m)
	}
	return Update{UpdateID: id, Message: m}
}

func from(id int64) func(*Message) {
	return func(m *Message) { m.From = &User{ID: id, FirstName: "Bob"} }
}
func at(date int64) func(*Message) { return func(m *Message) { m.Date = date } }
func inTopic(id int64) func(*Message) {
	return func(m *Message) { m.IsTopicMessage, m.MessageThreadID = true, id }
}
func forwarded(m *Message) { m.ForwardOrigin = &struct{}{} }
func sticker(m *Message)   { m.Text, m.Sticker = "", &struct{}{} }

// longText is as long as the shortest piece Telegram Desktop cuts off.
func longText(lead string) string {
	return lead + strings.Repeat("x", minSplitPartUnits+1-len(lead))
}

// pollGroup feeds batches through the real polling loop, one getUpdates answer
// each, and returns the messages the engine would act on.
func pollGroup(t *testing.T, batches ...[]Update) []channel.InboundMessage {
	t.Helper()
	var addressed []channel.InboundMessage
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
		api: newBotAPI(srv.URL, "123:secret", srv.Client()),
		handler: func(_ context.Context, m channel.InboundMessage) error {
			if m.AddressedToBot {
				addressed = append(addressed, m)
			}
			return nil
		},
		logger: testLogger(),
		recent: newRecentContextBuffer(DefaultRecentContextSize),
	}
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if polls != len(batches) {
		t.Fatalf("polled %d of %d batches", polls, len(batches))
	}
	return addressed
}

func TestGroupSendReachesTheEngineWhole(t *testing.T) {
	ask := longText("@my_bot why does this fail? ")
	for _, tt := range []struct {
		name    string
		batches [][]Update
		want    string
	}{
		{"long text in one batch", [][]Update{{part(1, ask), part(2, longText("b")), part(3, "c")}}, "1,2,3"},
		{"long text across polls", [][]Update{{part(1, ask)}, {part(2, longText("b"), at(102))}, {part(3, "c", at(104))}}, "1,2,3"},
		{"someone else writes in between", [][]Update{{part(1, ask), part(2, "lunch?", from(4)), part(3, "c")}}, "1,3"},
		{"two people send long texts at once", [][]Update{{
			part(1, ask), part(2, ask, from(4)), part(3, longText("b")), part(4, longText("d"), from(4)), part(5, "c"), part(6, "e", from(4)),
		}}, "1,2,3,4,5,6"},
		{"forwards sent with a comment", [][]Update{{part(1, "@my_bot summarise"), part(2, "a", forwarded), part(3, "b", forwarded)}}, "1,2,3"},
		{"a later message stays out", [][]Update{{part(1, ask), part(2, "thanks", at(103))}}, "1"},
		{"a short message is complete", [][]Update{{part(1, "@my_bot hi"), part(2, "lunch?")}}, "1"},
		{"the last part is complete", [][]Update{{part(1, ask), part(2, "end"), part(3, "lunch?")}}, "1,2"},
		{"another topic stays out", [][]Update{{part(1, ask, inTopic(7)), part(2, "c", inTopic(8))}}, "1"},
		{"a long message nobody addressed stays out", [][]Update{{part(1, longText("a")), part(2, "b")}}, ""},
		{"a forwarded sticker stays out", [][]Update{{part(1, "@my_bot summarise"), part(2, "", sticker, forwarded)}}, "1"},
		// It ends without an agent run; the rest must not start one.
		{"a help command", [][]Update{{part(1, "/help@my_bot"), part(2, "a", forwarded)}}, "1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, msg := range pollGroup(t, tt.batches...) {
				got = append(got, strings.TrimPrefix(msg.MessageID, "-42:"))
			}
			if strings.Join(got, ",") != tt.want {
				t.Fatalf("messages reaching the agent = %v, want %s", got, tt.want)
			}
		})
	}
}

// /issue reads the message it is in. The rest of the send cannot join the
// issue, so its first message gets a notice instead of starting a chat.
func TestRestOfAnIssueSendGetsOneNotice(t *testing.T) {
	issue := longText("/issue@my_bot broken ")
	for _, tt := range []struct {
		name    string
		updates []Update
		// notice is the message the notice answers, 0 for none.
		notice int64
	}{
		{"long text", []Update{part(1, issue), part(2, longText("b")), part(3, "c")}, 2},
		{"forwards sent with the command", []Update{part(1, "/issue@my_bot broken"), part(2, "a", forwarded), part(3, "b", forwarded)}, 2},
		{"in a topic", []Update{part(1, issue, inTopic(7)), part(2, "c", inTopic(7))}, 2},
		{"a short command is complete", []Update{part(1, "/issue@my_bot broken"), part(2, "lunch?")}, 0},
		{"a command without a title creates no issue", []Update{part(1, "/issue@my_bot"), part(2, "a", forwarded)}, 0},
		{"a later message", []Update{part(1, issue), part(2, "thanks", at(103))}, 0},
		{"someone else", []Update{part(1, issue), part(2, "lunch?", from(4))}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakePoller{batches: batches(tt.updates)}
			handled := addressedOnly(f.connect(t, 0))
			if len(handled) != 1 || handled[0].MessageID != "-42:1" {
				t.Fatalf("handled = %+v, want the issue command alone", handled)
			}
			if tt.notice == 0 {
				if len(f.notices) != 0 {
					t.Fatalf("notices = %+v, want none", f.notices)
				}
				return
			}
			if len(f.notices) != 1 || f.notices[0].Text != msgRestAfterIssue || f.notices[0].ReplyParameters.MessageID != tt.notice {
				t.Fatalf("notices = %+v, want one on message %d", f.notices, tt.notice)
			}
			if got, want := f.notices[0].MessageThreadID, tt.updates[0].Message.MessageThreadID; got != want {
				t.Fatalf("notice went to topic %d, want %d", got, want)
			}
		})
	}
}

func TestLaterPartsOfAGroupSendAreTextOnly(t *testing.T) {
	// A cut can leave a command at the start of a part. It is pasted text.
	got := pollGroup(t, []Update{
		part(1, "morning", from(4)), part(2, longText("@my_bot explain ")), part(3, longText("/clear b ")), part(4, "/issue c"),
	})
	if len(got) != 3 {
		t.Fatalf("got %d messages, want 3", len(got))
	}
	if !strings.Contains(got[0].Text, "[Bob]: morning") {
		t.Fatalf("the first part lost its recent context: %.80q", got[0].Text)
	}
	if got[1].Text != longText("/clear b ") || got[2].Text != "/issue c" {
		t.Fatalf("later parts = %.40q, %.40q, want them as typed", got[1].Text, got[2].Text)
	}
	for _, msg := range got[1:] {
		if _, ok := engine.ParseControlCommand(msg.CommandText); ok || msg.ForceFresh {
			t.Fatalf("part %s runs as a control command", msg.MessageID)
		}
		if _, ok := engine.ParseIssueCommand(msg.CommandText); ok {
			t.Fatalf("part %s runs as /issue", msg.MessageID)
		}
	}
}

func TestMentionInTheLastPartStillCarriesTheWholeText(t *testing.T) {
	older, first := longText("older "), longText("first ")
	got := pollGroup(t, []Update{
		part(1, older, at(50)), part(2, first), part(3, longText("bob "), from(4)), part(4, "the end. @my_bot explain"),
	})
	if len(got) != 1 {
		t.Fatalf("got %d messages, want 1", len(got))
	}
	if !strings.Contains(got[0].Text, "[Ada]: "+first+"\n") {
		t.Fatal("the first part was cut")
	}
	if strings.Contains(got[0].Text, older) || strings.Contains(got[0].Text, longText("bob ")) {
		t.Fatal("a message outside the send was not shortened")
	}
}

func TestUnboundSenderGetsOneHintPerGroupSend(t *testing.T) {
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

	for _, msg := range pollGroup(t, []Update{part(1, longText("@my_bot ")), part(2, longText("b")), part(3, "c")}) {
		r.Reply(context.Background(), inst, msg, engine.Result{Outcome: engine.OutcomeNeedsBinding})
	}
	if len(hints) != 1 || hints[0].ReplyParameters == nil || hints[0].ReplyParameters.MessageID != 1 {
		t.Fatalf("hints = %+v, want one on the first part", hints)
	}
}

func TestAlbumForwardedWithACommentReachesTheEngine(t *testing.T) {
	t.Parallel()
	fwd := func(u Update) Update { u.Message.ForwardOrigin = &struct{}{}; return u }
	f := &fakePoller{batches: batches([]Update{
		groupText(1, ada, "@my_bot summarise"),
		fwd(albumPhoto(2, ada, albumGroup, "a", "")), fwd(albumPhoto(3, ada, albumGroup, "a", "")),
	})}
	handled := addressedOnly(f.connect(t, 0))
	if len(handled) != 2 || handled[0].MessageID != "-42:1" {
		t.Fatalf("handled = %+v, want the comment and then the album", handled)
	}
	if got := strings.Join(fileIDs(t, handled[1]), ","); got != "p2,p3" {
		t.Fatalf("album files = %s, want p2,p3", got)
	}
}
