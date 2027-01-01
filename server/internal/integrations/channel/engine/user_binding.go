package engine

import (
	"encoding/json"
	"time"
)

// DisplayNameTimeout bounds looking up a sender's display name while a binding
// prompt is on its way. The name is optional and the lookup shares the reply's
// deadline (RouterConfig.ReplyTimeout), so a slow platform costs the name,
// never the prompt.
const DisplayNameTimeout = 800 * time.Millisecond

// UserBindingConfig is the channel_user_binding config of a chat account that
// was just linked: the display name captured when its link was minted, if any.
func UserBindingConfig(displayName string) []byte {
	if displayName == "" {
		return []byte(`{}`)
	}
	config, _ := json.Marshal(map[string]string{"display_name": displayName})
	return config
}
