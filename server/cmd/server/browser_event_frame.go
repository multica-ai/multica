package main

import (
	"encoding/json"
	"time"
)

// browserEventFrame is the WebSocket frame every browser event is sent as. ts
// is the server time, in Unix milliseconds, at which the frame was built; the
// event's write committed before it was published. Clients keep the newest ts
// they have seen as their read watermark (handler.HeaderReadAfter).
func browserEventFrame(eventType string, payload any, actorID, actorType string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"type":       eventType,
		"payload":    payload,
		"actor_id":   actorID,
		"actor_type": actorType,
		"ts":         time.Now().UnixMilli(),
	})
}
