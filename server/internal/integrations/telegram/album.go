package telegram

import (
	"strings"
	"time"
)

// Telegram delivers an album as one message per item, sharing a
// media_group_id, and usually only one item carries the caption. To a member
// the album is one message, so the polling loop collects its items and hands
// them on as one: one InboundMessage with every file, translated from the item
// that speaks for the album (see albumLead). Addressing, commands and the
// recent-context window are then decided once for the whole album, the way
// they are for any single message.
//
// The Bot API says neither how many items an album has nor which one is last,
// so collecting ends on a timer: albumQuietWindow after the newest item, and
// never later than albumMaxWait after the first. A sender's next message ends
// it at once (Telegram sends an album's items before anything that follows),
// so their messages still reach the engine in the order they were sent.
//
// An item that turns up after its album was handed on is passed on alone. If
// the album addressed the bot, the item does too, as a follow-up the agent
// receives in the same conversation; otherwise it is ordinary group traffic
// like any other message.
//
// Collected items stay unconfirmed with Telegram until their album is handed
// on: the polling loop asks getUpdates from the oldest one, so a restart or a
// crash while an album is collecting gets the whole album delivered again
// instead of losing the items already read. What the loop handed on meanwhile
// is delivered again too, and the engine's (installation, message_id) dedup
// absorbs it.

const (
	// albumQuietWindow is how long an album keeps collecting after its newest
	// item. Telegram creates an album's messages together, so its items
	// normally arrive in one getUpdates answer or within a few hundred
	// milliseconds of each other.
	albumQuietWindow = time.Second
	// albumMaxWait bounds how long the first item of an album is held.
	albumMaxWait = 3 * time.Second
	// albumPollInterval spaces the getUpdates calls made while an album is
	// collecting. Those calls cannot long-poll: the held items are still
	// pending, so Telegram answers at once.
	albumPollInterval = 250 * time.Millisecond
	// maxRecentAlbums bounds how many handed-on albums the loop remembers for
	// their late items.
	maxRecentAlbums = 256
)

type albumKey struct {
	chatID  int64
	groupID string
}

// pendingAlbum is one album still collecting.
type pendingAlbum struct {
	key      albumKey
	senderID int64
	items    []Update
	first    time.Time
	last     time.Time
}

func (a *pendingAlbum) dueAt() time.Time {
	quiet := a.last.Add(albumQuietWindow)
	if limit := a.first.Add(albumMaxWait); limit.Before(quiet) {
		return limit
	}
	return quiet
}

// albumBuffer is the polling loop's album state. It lives for one Connect
// call and is touched only by the polling goroutine.
type albumBuffer struct {
	// pending holds the albums still collecting, oldest first.
	pending []*pendingAlbum
	// handedOn remembers, for recent albums, whether they addressed the bot;
	// order evicts the oldest past maxRecentAlbums.
	handedOn map[albumKey]bool
	order    []albumKey
}

func newAlbumBuffer() *albumBuffer {
	return &albumBuffer{handedOn: map[albumKey]bool{}}
}

func albumKeyOf(u Update) (albumKey, bool) {
	m := u.Message
	if m == nil || m.MediaGroupID == "" || m.From == nil {
		return albumKey{}, false
	}
	return albumKey{chatID: m.Chat.ID, groupID: m.MediaGroupID}, true
}

// add collects u if it is an album item and reports whether it did.
func (b *albumBuffer) add(u Update, now time.Time) bool {
	key, ok := albumKeyOf(u)
	if !ok {
		return false
	}
	for _, a := range b.pending {
		if a.key == key {
			a.items = append(a.items, u)
			a.last = now
			return true
		}
	}
	b.pending = append(b.pending, &pendingAlbum{key: key, senderID: u.Message.From.ID, items: []Update{u}, first: now, last: now})
	return true
}

// endedBy removes and returns the albums u ends: the ones its sender is
// still sending in the same chat, other than the album u belongs to.
func (b *albumBuffer) endedBy(u Update) []*pendingAlbum {
	m := u.Message
	if m == nil || m.From == nil || len(b.pending) == 0 {
		return nil
	}
	key, _ := albumKeyOf(u)
	return b.take(func(a *pendingAlbum) bool {
		return a.key.chatID == m.Chat.ID && a.senderID == m.From.ID && a.key != key
	})
}

// due removes and returns the albums whose collecting time is over.
func (b *albumBuffer) due(now time.Time) []*pendingAlbum {
	return b.take(func(a *pendingAlbum) bool { return !now.Before(a.dueAt()) })
}

func (b *albumBuffer) take(match func(*pendingAlbum) bool) []*pendingAlbum {
	var taken []*pendingAlbum
	kept := b.pending[:0]
	for _, a := range b.pending {
		if match(a) {
			taken = append(taken, a)
		} else {
			kept = append(kept, a)
		}
	}
	b.pending = kept
	return taken
}

// oldestUpdateID is the first update id the loop must keep unconfirmed.
func (b *albumBuffer) oldestUpdateID() (int64, bool) {
	if len(b.pending) == 0 {
		return 0, false
	}
	oldest := b.pending[0].items[0].UpdateID
	for _, a := range b.pending[1:] {
		oldest = min(oldest, a.items[0].UpdateID)
	}
	return oldest, true
}

// nextDue is when the earliest collecting album is due.
func (b *albumBuffer) nextDue() time.Time {
	var next time.Time
	for _, a := range b.pending {
		if d := a.dueAt(); next.IsZero() || d.Before(next) {
			next = d
		}
	}
	return next
}

// addressedBefore reports whether an earlier part of this album was handed on
// addressed to the bot.
func (b *albumBuffer) addressedBefore(key albumKey) bool {
	return b.handedOn[key]
}

// handOff records that part of an album was handed on. Once an album has
// addressed the bot it stays addressed.
func (b *albumBuffer) handOff(key albumKey, addressed bool) {
	if _, seen := b.handedOn[key]; !seen {
		if len(b.order) >= maxRecentAlbums {
			delete(b.handedOn, b.order[0])
			b.order = b.order[1:]
		}
		b.order = append(b.order, key)
	}
	b.handedOn[key] = b.handedOn[key] || addressed
}

// albumLead picks the item that speaks for an album: the one that addresses
// the bot, else the first with text, else the first. A single message leads
// itself.
func albumLead(items []Update, botID int64, botUsername string) int {
	for i, u := range items {
		if m := u.Message; m != nil && (mentionsBot(m, botUsername) || repliesToBot(m, botID)) {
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
