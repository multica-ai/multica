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

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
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
	// ledger outlives each loop, the way the production one in the database
	// does.
	ledger *memoryAlbumLedger
	// notices records the sendMessage calls.
	notices []sendMessageParams
}

func (f *fakePoller) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/sendMessage") {
		var p sendMessageParams
		_ = json.NewDecoder(r.Body).Decode(&p)
		f.mu.Lock()
		f.notices = append(f.notices, p)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":900,"chat":{"id":-42,"type":"supergroup"}}}`))
		return
	}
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
	if f.ledger == nil {
		f.ledger = newMemoryAlbumLedger()
	}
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
		albums: f.ledger,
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

// A crash after an album was handed on but before it was confirmed replays
// it, and the ledger keeps it from reaching the engine twice.
func TestAlbumReplayHandsNothingOnTwice(t *testing.T) {
	t.Parallel()
	album := []Update{albumPhoto(1, ada, albumGroup, "a", ""), albumPhoto(2, ada, albumGroup, "a", "@my_bot compare")}
	f := &fakePoller{batches: batches(album)}
	if first := f.connect(t, 1); len(first) != 1 {
		t.Fatalf("first run handled %+v", first)
	}
	if got := f.maxOffset(); got > 1 {
		t.Fatalf("confirmed up to %d before the crash", got)
	}
	if again := f.connect(t, 0); len(again) != 0 {
		t.Fatalf("replay handed on %+v", again)
	}
}

// A replay that brings an item the first hand-off did not have passes on
// that item alone, following the album.
func TestAlbumReplayPassesOnOnlyTheNewItem(t *testing.T) {
	t.Parallel()
	f := &fakePoller{batches: batches([]Update{albumPhoto(1, ada, albumGroup, "a", "@my_bot compare"), albumPhoto(2, ada, albumGroup, "a", "")})}
	if first := f.connect(t, 1); len(first) != 1 || strings.Join(fileIDs(t, first[0]), ",") != "p1,p2" {
		t.Fatalf("first run handled %+v", first)
	}
	f.batches = batches([]Update{albumPhoto(3, ada, albumGroup, "a", "")})
	again := f.connect(t, 0)
	if len(again) != 1 || strings.Join(fileIDs(t, again[0]), ",") != "p3" || again[0].MessageID != "-42:3" || !again[0].AddressedToBot {
		t.Fatalf("replay = %+v, want the new photo alone, addressed", again)
	}
}

// Album A is handed on while album B, older than A's last item, is still
// collecting, so the crash leaves A's last item unconfirmed. The replay must
// not hand it on again under a new message id.
func TestAlbumReplayAcrossTheConfirmedOffset(t *testing.T) {
	t.Parallel()
	next := Update{UpdateID: 4, Message: &Message{MessageID: 4, From: ada, Chat: albumPrivate, Text: "next"}}
	f := &fakePoller{crashAt: 3, batches: batches([]Update{
		albumPhoto(1, ada, albumPrivate, "a", "compare"),
		albumPhoto(2, bob, albumGroup, "b", "@my_bot hello"),
		albumPhoto(3, ada, albumPrivate, "a", ""),
		next,
	})}
	first := f.connect(t, 0)
	if len(first) != 2 || strings.Join(fileIDs(t, first[0]), ",") != "p1,p3" {
		t.Fatalf("first run handled %+v, want album a and the text", first)
	}
	for _, m := range f.connect(t, 0) {
		if strings.Contains(strings.Join(fileIDs(t, m), ","), "p1") || strings.Contains(strings.Join(fileIDs(t, m), ","), "p3") {
			t.Errorf("album a handed on again as %s with %v", m.MessageID, fileIDs(t, m))
		}
	}
}

// Another member's message waits behind the album it followed, so their /new
// cannot pull the album into a new chat.
func TestMessagesWaitBehindAnAlbumInTheirChat(t *testing.T) {
	t.Parallel()
	f := &fakePoller{batches: batches([]Update{
		albumPhoto(1, ada, albumGroup, "a", "@my_bot compare"), albumPhoto(2, ada, albumGroup, "a", ""),
		groupText(3, bob, "@my_bot /new next"),
	})}
	handled := f.connect(t, 0)
	if len(handled) != 2 || handled[0].MessageID != "-42:1" || handled[1].MessageID != "-42:3" || strings.Contains(handled[0].Text, "next") {
		t.Fatalf("handled = %+v, want the album and then the /new", handled)
	}
}

// A file that arrives after its album created an issue cannot join the issue,
// so it gets a notice instead of starting a chat.
func TestLateItemOfAnIssueAlbumGetsANotice(t *testing.T) {
	t.Parallel()
	f := &fakePoller{batches: []pollBatch{
		{updates: []Update{albumPhoto(1, ada, albumGroup, "a", "/issue@my_bot broken page")}},
		{minOffset: 2, updates: []Update{albumPhoto(2, ada, albumGroup, "a", "")}},
	}}
	handled := f.connect(t, 0)
	if len(handled) != 1 || handled[0].MessageID != "-42:1" {
		t.Fatalf("handled = %+v, want the issue command alone", handled)
	}
	if len(f.notices) != 1 || f.notices[0].Text != msgFileAfterIssue || f.notices[0].ReplyParameters.MessageID != 2 {
		t.Fatalf("notices = %+v", f.notices)
	}
}

// The caption and the reply can sit on different items: the command comes
// from the caption, the addressing and quote from the reply.
func TestAlbumTakesItsCommandAndReplyFromDifferentItems(t *testing.T) {
	a := albumPhoto(1, ada, albumGroup, "a", "")
	a.Message.ReplyToMessage = &Message{MessageID: 77, From: &User{ID: 999, IsBot: true}, Chat: albumGroup, Text: "hi"}
	b := albumPhoto(2, ada, albumGroup, "a", "/issue@my_bot broken page")
	msg, ok := inboundFromUpdates([]Update{a, b}, 999, "my_bot", nil, false)
	if !ok || !msg.AddressedToBot || msg.ReplyTo == nil || msg.ReplyTo.MessageID != "-42:77" {
		t.Fatalf("msg = %+v", msg)
	}
	if _, isIssue := engine.ParseIssueCommand(msg.CommandText); !isIssue || msg.MessageID != "-42:2" {
		t.Fatalf("command = %q message = %s", msg.CommandText, msg.MessageID)
	}
}

func TestMemoryAlbumLedgerIsBounded(t *testing.T) {
	l := newMemoryAlbumLedger()
	for i := range maxMemoryLedgerKeys + 1 {
		_ = l.Record(t.Context(), pgtype.UUID{}, []string{strconv.Itoa(i)})
	}
	handed, _ := l.Handed(t.Context(), pgtype.UUID{}, []string{"0", "1"})
	if len(l.keys) != maxMemoryLedgerKeys || handed["0"] || !handed["1"] {
		t.Fatalf("kept %d keys, handed = %v", len(l.keys), handed)
	}
}

// The engine took the album's message, and the crash came before the ledger
// recorded what it became: a replay reads that off the album again, so the
// rest of an /issue album gets the notice rather than a chat turn, and the
// marker is written for the items after it.
func TestReplayAfterALostRecordFollowsWhatTheAlbumBecame(t *testing.T) {
	t.Parallel()
	f := &fakePoller{
		ledger: newMemoryAlbumLedger(),
		batches: []pollBatch{
			{updates: []Update{albumPhoto(1, ada, albumGroup, "a", "/issue@my_bot broken page"), albumPhoto(2, ada, albumGroup, "a", "")}},
			{minOffset: 3, updates: []Update{albumPhoto(3, ada, albumGroup, "a", "")}},
		},
	}
	_ = f.ledger.Record(t.Context(), pgtype.UUID{}, []string{"-42:1"})
	if handled := f.connect(t, 0); len(handled) != 0 {
		t.Fatalf("handled = %+v, want no turn", handled)
	}
	if len(f.notices) != 2 || f.notices[0].ReplyParameters.MessageID != 2 || f.notices[1].ReplyParameters.MessageID != 3 {
		t.Fatalf("notices = %+v, want one for each item after the issue", f.notices)
	}
}

// A bare /issue only gets the usage reply, so a late item has no issue to
// miss and is dropped quietly.
func TestLateItemOfABareIssueAlbumIsDropped(t *testing.T) {
	t.Parallel()
	f := &fakePoller{batches: []pollBatch{
		{updates: []Update{albumPhoto(1, ada, albumGroup, "a", "/issue@my_bot")}},
		{minOffset: 2, updates: []Update{albumPhoto(2, ada, albumGroup, "a", "")}},
	}}
	if handled := f.connect(t, 0); len(handled) != 1 || handled[0].MessageID != "-42:1" {
		t.Fatalf("handled = %+v, want the bare /issue alone", handled)
	}
	if len(f.notices) != 0 {
		t.Fatalf("notices = %+v, want none", f.notices)
	}
}
