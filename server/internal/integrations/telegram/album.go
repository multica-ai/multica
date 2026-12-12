package telegram

import (
	"encoding/json"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

// Telegram delivers an album as one message per item, and only the captioned
// item carries the @bot mention. In a group the other items would read as
// unaddressed chatter, so the polling loop remembers which album addressed the
// bot and lets its remaining items through. The engine's run debounce then
// answers the whole album in one turn, as it does in a private chat.

// noteAddressedAlbums records the albums in one getUpdates batch whose caption
// addresses the bot. It runs before the batch is dispatched because the
// caption may sit on a later item. Remembering one album per chat is enough:
// an album's items arrive together.
func (c *telegramChannel) noteAddressedAlbums(updates []Update) {
	for _, u := range updates {
		if u.Message == nil || u.Message.MediaGroupID == "" {
			continue
		}
		msg, ok := inboundFromUpdate(u, c.botID, c.botUsername)
		if !ok || msg.Source.ChatType != channel.ChatTypeGroup || !msg.AddressedToBot {
			continue
		}
		// /issue and /help end without an agent run. The other items must not
		// start one.
		if _, isIssue := engine.ParseIssueCommand(msg.CommandText); isIssue || engine.IsHelpCommand(msg.CommandText) {
			continue
		}
		if c.addressedAlbums == nil {
			c.addressedAlbums = map[int64]string{}
		}
		c.addressedAlbums[u.Message.Chat.ID] = u.Message.MediaGroupID
	}
}

// addressAlbumItem marks an unaddressed item of an album that addressed the bot
// as addressed too. Quoted and recent context stay with the captioned item.
func (c *telegramChannel) addressAlbumItem(m *Message, msg *channel.InboundMessage) {
	if msg.AddressedToBot || !c.acceptsMedia || m.MediaGroupID == "" || c.addressedAlbums[m.Chat.ID] != m.MediaGroupID {
		return
	}
	raw, err := decodeTelegramRaw(*msg)
	if err != nil {
		return
	}
	raw.AlbumItem = true
	msg.Raw, _ = json.Marshal(raw)
	msg.AddressedToBot = true
}
