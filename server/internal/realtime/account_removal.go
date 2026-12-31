package realtime

import (
	"bytes"
	"encoding/json"
	"time"
)

// The user-scope frames that end every realtime connection of an account:
// deleted by its owner (MUL-10578), or suspended by an operator. They travel
// the ordinary user fanout, so the relay carries them to every node.
const (
	EventAccountDeleted   = "account:deleted"
	EventAccountSuspended = "account:suspended"
)

// AccountEndedFrame builds the frame DisconnectUser and the relay deliver.
// eventType is EventAccountDeleted or EventAccountSuspended.
func AccountEndedFrame(eventType, userID string) []byte {
	frame, _ := json.Marshal(map[string]any{
		"type":    eventType,
		"payload": map[string]string{"user_id": userID},
	})
	return frame
}

// isAccountEndedFrame reports whether a user-scope frame is the deletion or
// suspension notice for userID. The byte check keeps ordinary frames off the
// JSON path.
func isAccountEndedFrame(userID string, raw []byte) bool {
	if !bytes.Contains(raw, []byte(EventAccountDeleted)) && !bytes.Contains(raw, []byte(EventAccountSuspended)) {
		return false
	}
	var frame struct {
		Type    string `json:"type"`
		Payload struct {
			UserID string `json:"user_id"`
		} `json:"payload"`
	}
	return json.Unmarshal(raw, &frame) == nil &&
		(frame.Type == EventAccountDeleted || frame.Type == EventAccountSuspended) &&
		frame.Payload.UserID == userID
}

// DisconnectUser closes every connection of userID on this node, sending
// notice first where the writer is idle. The account's credentials are
// already refused, so a client cannot reconnect.
func (h *Hub) DisconnectUser(userID string, notice []byte) {
	if h == nil || userID == "" {
		return
	}
	h.mu.RLock()
	var clients []*Client
	for client := range h.clients {
		if client.userID == userID {
			clients = append(clients, client)
		}
	}
	h.mu.RUnlock()
	deadline := time.Now().Add(removalNoticeWait)
	for _, client := range clients {
		h.stopClient(client, notice, deadline)
	}
}
