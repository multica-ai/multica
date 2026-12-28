package telegram

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Telegram delivers an album as one message per item, sharing a
// media_group_id, and usually only one item carries the caption. To a member
// the album is one message, so the polling loop collects its items and hands
// them on as one: one InboundMessage with every file, read from the item
// that speaks for the album (see albumLead). Addressing, commands and the
// recent-context window are then decided once for the whole album, the way
// they are for any single message.
//
// The Bot API says neither how many items an album has nor which one is last,
// so collecting ends on a timer: albumQuietWindow after the newest item, and
// never later than albumMaxWait after the first. A sender's next message in
// the same chat or topic ends it at once: Telegram sends an album's items
// before anything that follows them.
//
// Order is kept per chat and forum topic: whatever arrives there after an
// album that is still collecting waits behind it, so another member's /new
// cannot overtake the album it followed.
//
// Held messages stay unconfirmed with Telegram until they are handed on: the
// polling loop asks getUpdates from the oldest one, so a restart, or a crash,
// gets them delivered again instead of losing them. Because a replay can
// group an album differently than the first time (an item that arrived late,
// or items on either side of the confirmed offset), every item handed on is
// recorded in an AlbumLedger, and a later hand-off of the same album passes
// on only the items not handed on before. Those follow the album the way it
// went: into the same conversation when it started an agent turn, and with a
// notice instead when it created an issue, which cannot take files anymore.

const (
	// albumQuietWindow is how long an album keeps collecting after its newest
	// item. Telegram creates an album's messages together, so its items
	// normally arrive in one getUpdates answer or within a few hundred
	// milliseconds of each other.
	albumQuietWindow = time.Second
	// albumMaxWait bounds how long the first item of an album is held.
	albumMaxWait = 3 * time.Second
	// albumPollInterval spaces the getUpdates calls made while a message is
	// held. Those calls cannot long-poll: the held updates are still pending,
	// so Telegram answers at once.
	albumPollInterval = 250 * time.Millisecond
)

// AlbumLedger records the album items handed to the engine, as keys, so a
// replayed or late part of an album passes on only what is new. The
// production ledger (NewAlbumLedger) keeps them in the inbound dedup table
// beside the engine's own claims, which survives restarts and moves between
// replicas with the polling lease.
type AlbumLedger interface {
	// Handed returns which of keys were recorded for the installation.
	Handed(ctx context.Context, installationID pgtype.UUID, keys []string) (map[string]bool, error)
	// Record records keys for the installation.
	Record(ctx context.Context, installationID pgtype.UUID, keys []string) error
}

// NewAlbumLedger keeps the ledger in channel_inbound_message_dedup. The item
// keys are the engine's own message ids, so the row the engine wrote for the
// album's message counts as well, and the table's 24-hour purge outlasts
// anything Telegram can still deliver again.
func NewAlbumLedger(q *db.Queries) AlbumLedger { return dbAlbumLedger{q: q} }

type dbAlbumLedger struct{ q *db.Queries }

func (l dbAlbumLedger) Handed(ctx context.Context, installationID pgtype.UUID, keys []string) (map[string]bool, error) {
	found, err := l.q.ListChannelInboundDedupMessageIDs(ctx, db.ListChannelInboundDedupMessageIDsParams{
		InstallationID: installationID,
		MessageIds:     keys,
	})
	if err != nil {
		return nil, fmt.Errorf("telegram: read album ledger: %w", err)
	}
	handed := make(map[string]bool, len(found))
	for _, key := range found {
		handed[key] = true
	}
	return handed, nil
}

func (l dbAlbumLedger) Record(ctx context.Context, installationID pgtype.UUID, keys []string) error {
	if err := l.q.RecordChannelInboundDedupProcessed(ctx, db.RecordChannelInboundDedupProcessedParams{
		InstallationID: installationID,
		MessageIds:     keys,
	}); err != nil {
		return fmt.Errorf("telegram: record album ledger: %w", err)
	}
	return nil
}

// maxMemoryLedgerKeys bounds the in-memory ledger.
const maxMemoryLedgerKeys = 4096

// memoryAlbumLedger is the ledger of a polling loop built without one: it
// covers late items, but not a restart.
type memoryAlbumLedger struct {
	mu    sync.Mutex
	keys  map[string]bool
	order []string
}

func newMemoryAlbumLedger() *memoryAlbumLedger {
	return &memoryAlbumLedger{keys: map[string]bool{}}
}

func (l *memoryAlbumLedger) Handed(_ context.Context, _ pgtype.UUID, keys []string) (map[string]bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	handed := map[string]bool{}
	for _, key := range keys {
		if l.keys[key] {
			handed[key] = true
		}
	}
	return handed, nil
}

func (l *memoryAlbumLedger) Record(_ context.Context, _ pgtype.UUID, keys []string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, key := range keys {
		if l.keys[key] {
			continue
		}
		if len(l.order) >= maxMemoryLedgerKeys {
			delete(l.keys, l.order[0])
			l.order = l.order[1:]
		}
		l.keys[key] = true
		l.order = append(l.order, key)
	}
	return nil
}

// albumKind is what an album became when it was handed on, recorded in the
// ledger as a marker key so its later items follow it.
type albumKind string

const (
	albumUnseen albumKind = ""
	// albumTurn: the album reached the agent; later items follow it there.
	albumTurn albumKind = "turn"
	// albumIssue: the album created an issue, which takes no later files.
	albumIssue albumKind = "issue"
	// albumHelp: the album asked for /help, or for /issue without a title,
	// and got the usage reply; later items are dropped.
	albumHelp albumKind = "help"
)

var albumKinds = []albumKind{albumTurn, albumIssue, albumHelp}

type albumKey struct {
	chatID  int64
	groupID string
}

func (k albumKey) marker(kind albumKind) string {
	return fmt.Sprintf("%d:album:%s:%s", k.chatID, k.groupID, kind)
}

func albumKeyOf(u Update) (albumKey, bool) {
	m := u.Message
	if m == nil || m.MediaGroupID == "" || m.From == nil {
		return albumKey{}, false
	}
	return albumKey{chatID: m.Chat.ID, groupID: m.MediaGroupID}, true
}

// pendingAlbum is one album still collecting.
type pendingAlbum struct {
	key      albumKey
	senderID int64
	items    []Update
	first    time.Time
	last     time.Time
	// ended is set when the sender sent something else after it.
	ended bool
}

func (a *pendingAlbum) dueAt() time.Time {
	quiet := a.last.Add(albumQuietWindow)
	if limit := a.first.Add(albumMaxWait); limit.Before(quiet) {
		return limit
	}
	return quiet
}

func (a *pendingAlbum) ready(now time.Time) bool {
	return a.ended || !now.Before(a.dueAt())
}

// itemKeys are the engine message ids of the album's items.
func itemKeys(items []Update) []string {
	keys := make([]string, 0, len(items))
	for _, u := range items {
		keys = append(keys, messageKey(u.Message.Chat.ID, u.Message.MessageID))
	}
	return keys
}

// scope is where Telegram's order matters: a chat, or a forum topic in one.
type scope struct {
	chatID   int64
	threadID int64
}

func scopeOf(m *Message) scope {
	s := scope{chatID: m.Chat.ID}
	if m.IsTopicMessage {
		s.threadID = m.MessageThreadID
	}
	return s
}

// held is one entry in a scope's queue: an album still collecting, or a
// message waiting behind one.
type held struct {
	album  *pendingAlbum
	update Update
}

func (h *held) firstUpdateID() int64 {
	if h.album != nil {
		return h.album.items[0].UpdateID
	}
	return h.update.UpdateID
}

// albumBuffer is the polling loop's album state. It lives for one Connect
// call and is touched only by the polling goroutine.
type albumBuffer struct {
	ledger AlbumLedger
	// scopes lists the scopes with a queue, in the order they got one, so
	// dispatch order does not depend on map iteration.
	scopes []scope
	queues map[scope][]*held
}

func newAlbumBuffer(ledger AlbumLedger) *albumBuffer {
	if ledger == nil {
		ledger = newMemoryAlbumLedger()
	}
	return &albumBuffer{ledger: ledger, queues: map[scope][]*held{}}
}

// hold queues u when it is an album item or arrives behind one, and reports
// whether it did; a message it does not hold is the caller's to dispatch.
func (b *albumBuffer) hold(u Update, now time.Time) bool {
	m := u.Message
	if m == nil {
		return false
	}
	sc := scopeOf(m)
	queue := b.queues[sc]
	key, isItem := albumKeyOf(u)
	for _, h := range queue {
		a := h.album
		if a == nil || a.ended || m.From == nil || a.senderID != m.From.ID {
			continue
		}
		if isItem && a.key == key {
			a.items = append(a.items, u)
			a.last = now
			return true
		}
		// The sender's next message ends their album.
		a.ended = true
	}
	var h *held
	switch {
	case isItem:
		h = &held{album: &pendingAlbum{key: key, senderID: m.From.ID, items: []Update{u}, first: now, last: now}}
	case len(queue) > 0:
		h = &held{update: u}
	default:
		return false
	}
	if len(queue) == 0 {
		b.scopes = append(b.scopes, sc)
	}
	b.queues[sc] = append(queue, h)
	return true
}

// ready removes and returns, scope by scope, the entries now free to go: the
// head of each queue for as long as it is a message or an album done
// collecting.
func (b *albumBuffer) ready(now time.Time) []*held {
	var out []*held
	kept := b.scopes[:0]
	for _, sc := range b.scopes {
		queue := b.queues[sc]
		for len(queue) > 0 && (queue[0].album == nil || queue[0].album.ready(now)) {
			out = append(out, queue[0])
			queue = queue[1:]
		}
		if len(queue) == 0 {
			delete(b.queues, sc)
			continue
		}
		b.queues[sc] = queue
		kept = append(kept, sc)
	}
	b.scopes = kept
	return out
}

// oldestUpdateID is the first update id the loop must keep unconfirmed.
func (b *albumBuffer) oldestUpdateID() (int64, bool) {
	var (
		oldest int64
		found  bool
	)
	for _, queue := range b.queues {
		for _, h := range queue {
			if id := h.firstUpdateID(); !found || id < oldest {
				oldest, found = id, true
			}
		}
	}
	return oldest, found
}

// nextDue is when the earliest album at the head of a queue is due; only a
// head holds anything up.
func (b *albumBuffer) nextDue() time.Time {
	var next time.Time
	for _, queue := range b.queues {
		if a := queue[0].album; a != nil {
			if d := a.dueAt(); next.IsZero() || d.Before(next) {
				next = d
			}
		}
	}
	return next
}

// albumLead picks the item that speaks for an album: the one whose text
// addresses the bot, else the first with text, else the first. A single
// message leads itself.
func albumLead(items []Update, botUsername string) int {
	for i, u := range items {
		if m := u.Message; m != nil && mentionsBot(m, botUsername) {
			return i
		}
	}
	for i, u := range items {
		if m := u.Message; m != nil && strings.TrimSpace(messageText(m)) != "" {
			return i
		}
	}
	return 0
}

// albumReply is the first item that replies to something, so an album whose
// caption and reply sit on different items still carries both. Nil when none
// does.
func albumReply(items []Update) *Message {
	for _, u := range items {
		if m := u.Message; m != nil && (withoutTopicOpener(m).ReplyToMessage != nil || m.ExternalReply != nil) {
			return m
		}
	}
	return nil
}
