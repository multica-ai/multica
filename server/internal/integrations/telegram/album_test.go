package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

var (
	albumGroup   = Chat{ID: -42, Type: "supergroup"}
	albumPrivate = Chat{ID: 3, Type: "private"}
	ada          = &User{ID: 3, FirstName: "Ada"}
	bob          = &User{ID: 4, FirstName: "Bob"}
)

// albumPhoto is one item of an album. Telegram usually puts the caption on a
// single item and sends the others without any text.
func albumPhoto(id int64, from *User, chat Chat, album, caption string) Update {
	return Update{UpdateID: id, Message: &Message{
		MessageID: id, From: from, Chat: chat, MediaGroupID: album, Caption: caption,
		Photo: []PhotoSize{{FileID: "p" + strconv.FormatInt(id, 10)}},
	}}
}

func groupText(id int64, from *User, text string) Update {
	return Update{UpdateID: id, Message: &Message{MessageID: id, From: from, Chat: albumGroup, Text: text}}
}

// pollBatch is what one getUpdates call releases: the first call that asks
// from minOffset or later, so a batch can wait until the loop has confirmed
// what came before it.
type pollBatch struct {
	minOffset int64
	updates   []Update
}

// fakePoller plays getUpdates: an update stays pending, and is answered again,
// until a call asks past it.
type fakePoller struct {
	mu      sync.Mutex
	batches []pollBatch
	pending []Update
	offsets []int64
	// crashAt cancels the loop on that call, before answering it.
	crashAt int
	stop    context.CancelFunc
}

func (f *fakePoller) serve(w http.ResponseWriter, r *http.Request) {
	var p getUpdatesParams
	_ = json.NewDecoder(r.Body).Decode(&p)
	f.mu.Lock()
	f.offsets = append(f.offsets, p.Offset)
	if len(f.offsets) == f.crashAt {
		f.mu.Unlock()
		f.stop()
		return
	}
	kept := f.pending[:0]
	for _, u := range f.pending {
		if u.UpdateID >= p.Offset {
			kept = append(kept, u)
		}
	}
	f.pending = kept
	if len(f.batches) > 0 && p.Offset >= f.batches[0].minOffset {
		f.pending = append(f.pending, f.batches[0].updates...)
		f.batches = f.batches[1:]
	}
	idle := len(f.pending) == 0 && len(f.batches) == 0
	result, _ := json.Marshal(f.pending)
	f.mu.Unlock()
	if idle {
		f.stop()
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true,"result":` + string(result) + `}`))
}

func (f *fakePoller) maxOffset() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	var most int64
	for _, o := range f.offsets {
		most = max(most, o)
	}
	return most
}

// connect runs one polling loop against f until f runs out of traffic (or
// crashes it) and returns what reached the engine. stopIn, when set, ends the
// loop from inside the handler once that many messages arrived.
func (f *fakePoller) connect(t *testing.T, stopIn int) []channel.InboundMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f.mu.Lock()
	f.stop, f.offsets = cancel, nil
	f.mu.Unlock()
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	defer srv.Close()
	var handled []channel.InboundMessage
	c := &telegramChannel{
		botID: 999, botUsername: "my_bot", acceptsMedia: true,
		api: newBotAPI(srv.URL, "123:secret", srv.Client()),
		handler: func(_ context.Context, m channel.InboundMessage) error {
			handled = append(handled, m)
			if len(handled) == stopIn {
				cancel()
			}
			return nil
		},
		logger: testLogger(),
		recent: newRecentContextBuffer(DefaultRecentContextSize),
	}
	if err := c.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if context.Cause(ctx) == context.DeadlineExceeded {
		t.Fatal("polling loop did not finish")
	}
	return handled
}

// addressedOnly drops the group chatter the polling loop passes on for the
// Router to keep silent.
func addressedOnly(handled []channel.InboundMessage) []channel.InboundMessage {
	var out []channel.InboundMessage
	for _, m := range handled {
		if m.AddressedToBot {
			out = append(out, m)
		}
	}
	return out
}

func batches(groups ...[]Update) []pollBatch {
	out := make([]pollBatch, 0, len(groups))
	for _, g := range groups {
		out = append(out, pollBatch{updates: g})
	}
	return out
}

func fileIDs(t *testing.T, msg channel.InboundMessage) []string {
	t.Helper()
	raw, err := decodeTelegramRaw(msg)
	if err != nil {
		t.Fatalf("decode raw: %v", err)
	}
	ids := make([]string, 0, len(raw.Media))
	for _, m := range raw.Media {
		ids = append(ids, m.FileID)
	}
	return ids
}

func TestAlbumReachesTheEngineAsOneMessage(t *testing.T) {
	const caption = "@my_bot compare these"
	for _, tc := range []struct {
		name    string
		batches []pollBatch
		// want is one entry per message: its file ids, then its MessageID.
		want [][]string
	}{
		{
			name:    "one batch",
			batches: batches([]Update{albumPhoto(1, ada, albumGroup, "a", caption), albumPhoto(2, ada, albumGroup, "a", ""), albumPhoto(3, ada, albumGroup, "a", "")}),
			want:    [][]string{{"p1", "p2", "p3", "-42:1"}},
		},
		{
			name:    "caption in a later poll",
			batches: batches([]Update{albumPhoto(1, ada, albumGroup, "a", ""), albumPhoto(2, ada, albumGroup, "a", "")}, []Update{albumPhoto(3, ada, albumGroup, "a", caption)}),
			want:    [][]string{{"p1", "p2", "p3", "-42:3"}},
		},
		{
			name: "interleaved albums stay apart",
			batches: batches([]Update{
				albumPhoto(1, ada, albumGroup, "a", caption), albumPhoto(2, bob, albumGroup, "b", ""),
				albumPhoto(3, ada, albumGroup, "a", ""), albumPhoto(4, bob, albumGroup, "b", "@my_bot and these"),
			}),
			want: [][]string{{"p1", "p3", "-42:1"}, {"p2", "p4", "-42:4"}},
		},
		{
			name:    "an album nobody addressed stays out",
			batches: batches([]Update{albumPhoto(1, ada, albumGroup, "a", "holiday"), albumPhoto(2, ada, albumGroup, "a", "")}),
		},
		{
			name:    "an issue command takes every photo",
			batches: batches([]Update{albumPhoto(1, ada, albumGroup, "a", ""), albumPhoto(2, ada, albumGroup, "a", "/issue@my_bot broken page")}),
			want:    [][]string{{"p1", "p2", "-42:2"}},
		},
		{
			name:    "a private album",
			batches: batches([]Update{albumPhoto(1, ada, albumPrivate, "a", "what is this"), albumPhoto(2, ada, albumPrivate, "a", "")}),
			want:    [][]string{{"p1", "p2", "3:1"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fakePoller{batches: tc.batches}
			handled := f.connect(t, 0)
			if len(handled) != len(tc.want) {
				t.Fatalf("handled %d messages, want %d: %+v", len(handled), len(tc.want), handled)
			}
			for i, msg := range handled {
				got := append(fileIDs(t, msg), msg.MessageID)
				if strings.Join(got, ",") != strings.Join(tc.want[i], ",") {
					t.Errorf("message %d = %v, want %v", i, got, tc.want[i])
				}
				if !msg.AddressedToBot {
					t.Errorf("message %d reached the engine unaddressed", i)
				}
			}
		})
	}
}

func TestAlbumTextLaysOutEveryFileAboveTheCaption(t *testing.T) {
	t.Parallel()
	f := &fakePoller{batches: batches(
		[]Update{groupText(1, bob, "hello all")},
		[]Update{albumPhoto(2, ada, albumGroup, "a", ""), albumPhoto(3, ada, albumGroup, "a", "@my_bot compare [Image]")},
	)}
	handled := addressedOnly(f.connect(t, 0))
	if len(handled) != 1 {
		t.Fatalf("handled = %+v, want the album alone", handled)
	}
	msg := handled[0]
	// The chatter is context; the album's own photos are not, and the
	// caption's typed marker does not take a file.
	want := "<recent_context count=\"1\">\n[Bob]: hello all\n</recent_context>\n\n[Image]\n[Image]\ncompare [Image]"
	if msg.Text != want {
		t.Fatalf("text = %q, want %q", msg.Text, want)
	}
	raw, _ := decodeTelegramRaw(msg)
	if raw.Media[0].PlaceholderIndex != 0 || raw.Media[1].PlaceholderIndex != 1 {
		t.Fatalf("placeholder indexes = %+v", raw.Media)
	}
	if msg.CommandText != "compare [Image]" {
		t.Fatalf("command text = %q", msg.CommandText)
	}
}

func TestAlbumWithNewChatCommandStartsOneChat(t *testing.T) {
	t.Parallel()
	f := &fakePoller{batches: batches([]Update{
		albumPhoto(1, ada, albumGroup, "a", ""), albumPhoto(2, ada, albumGroup, "a", "@my_bot /new look at these"),
	})}
	handled := f.connect(t, 0)
	if len(handled) != 1 || strings.Join(fileIDs(t, handled[0]), ",") != "p1,p2" {
		t.Fatalf("handled = %+v, want one message with both photos", handled)
	}
	if handled[0].CommandText != "/new look at these" || handled[0].Text != "[Image]\n[Image]\nlook at these" {
		t.Fatalf("command = %q text = %q", handled[0].CommandText, handled[0].Text)
	}
}

func TestSendersNextMessageEndsTheirAlbum(t *testing.T) {
	t.Parallel()
	f := &fakePoller{batches: batches([]Update{
		albumPhoto(1, ada, albumGroup, "a", "@my_bot compare"), albumPhoto(2, ada, albumGroup, "a", ""),
		groupText(3, ada, "@my_bot and tell me which is newer"),
	})}
	handled := f.connect(t, 0)
	if len(handled) != 2 || handled[0].MessageID != "-42:1" || handled[1].MessageID != "-42:3" {
		t.Fatalf("handled = %+v, want the album and then the text", handled)
	}
}

func TestLateAlbumItemFollowsItsAlbum(t *testing.T) {
	t.Parallel()
	// Released only once the loop confirmed the album, so after it was
	// handed on.
	late := []pollBatch{{minOffset: 3, updates: []Update{albumPhoto(3, ada, albumGroup, "a", "")}}}
	f := &fakePoller{batches: append(batches(
		[]Update{groupText(1, bob, "hello all")},
		[]Update{albumPhoto(2, ada, albumGroup, "a", "@my_bot compare")},
	), late...)}
	handled := addressedOnly(f.connect(t, 0))
	if len(handled) != 2 {
		t.Fatalf("handled = %+v, want the album and its late item", handled)
	}
	if got := handled[1]; !got.AddressedToBot || got.Text != "[Image]" || strings.Join(fileIDs(t, got), ",") != "p3" {
		t.Fatalf("late item = %+v, want it addressed with its photo alone", got)
	}

	// The late item of an album nobody addressed is group traffic.
	f = &fakePoller{batches: append(batches([]Update{albumPhoto(2, ada, albumGroup, "a", "holiday")}), late...)}
	if handled := f.connect(t, 0); len(handled) != 0 {
		t.Fatalf("handled = %+v, want nothing", handled)
	}
}

// A crash while an album is collecting loses nothing: its items were never
// confirmed, so the next loop reads them again.
func TestAlbumSurvivesARestartWhileCollecting(t *testing.T) {
	t.Parallel()
	f := &fakePoller{batches: batches([]Update{albumPhoto(1, ada, albumGroup, "a", ""), albumPhoto(2, ada, albumGroup, "a", "")}), crashAt: 2}
	if handled := f.connect(t, 0); len(handled) != 0 {
		t.Fatalf("handled before the crash = %+v", handled)
	}
	if got := f.maxOffset(); got > 1 {
		t.Fatalf("confirmed up to %d while the album was collecting", got)
	}
	f.batches, f.crashAt = batches([]Update{albumPhoto(3, ada, albumGroup, "a", "@my_bot compare")}), 0
	handled := f.connect(t, 0)
	if len(handled) != 1 || strings.Join(fileIDs(t, handled[0]), ",") != "p1,p2,p3" {
		t.Fatalf("handled after the restart = %+v, want the whole album", handled)
	}
}

// A crash after an album was handed on but before it was confirmed hands it
// on again under the same message id, which the engine's dedup absorbs.
func TestAlbumReplayKeepsItsMessageID(t *testing.T) {
	t.Parallel()
	album := []Update{albumPhoto(1, ada, albumGroup, "a", ""), albumPhoto(2, ada, albumGroup, "a", "@my_bot /issue broken page")}
	f := &fakePoller{batches: batches(album)}
	first := f.connect(t, 1)
	if len(first) != 1 {
		t.Fatalf("first run handled %+v", first)
	}
	if got := f.maxOffset(); got > 1 {
		t.Fatalf("confirmed up to %d before the crash", got)
	}
	again := f.connect(t, 0)
	if len(again) != 1 || again[0].MessageID != first[0].MessageID || again[0].Text != first[0].Text {
		t.Fatalf("replay = %+v, want %+v", again, first)
	}
}

func TestAlbumBufferForgetsOldAlbums(t *testing.T) {
	b := newAlbumBuffer()
	for i := range maxRecentAlbums + 1 {
		b.handOff(albumKey{chatID: -42, groupID: strconv.Itoa(i)}, true)
	}
	if len(b.handedOn) != maxRecentAlbums || b.addressedBefore(albumKey{chatID: -42, groupID: "0"}) {
		t.Fatalf("remembered %d albums, oldest kept = %v", len(b.handedOn), b.addressedBefore(albumKey{chatID: -42, groupID: "0"}))
	}
	b.handOff(albumKey{chatID: -42, groupID: "1"}, false)
	if !b.addressedBefore(albumKey{chatID: -42, groupID: "1"}) {
		t.Fatal("an addressed album lost its addressing")
	}
}
