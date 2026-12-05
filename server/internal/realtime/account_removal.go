package realtime

import (
	"bytes"
	"encoding/json"
	"time"
)

// EventAccountDeleted is the user-scope frame that ends every realtime
// connection of an account deleted by its owner (MUL-10578). It travels the
// ordinary user fanout, so the relay carries it to every node.
const EventAccountDeleted = "account:deleted"

// AccountDeletedFrame builds the frame DisconnectUser and the relay deliver.
func AccountDeletedFrame(userID string) []byte {
	frame, _ := json.Marshal(map[string]any{
		"type":    EventAccountDeleted,
		"payload": map[string]string{"user_id": userID},
	})
	return frame
}

// isAccountDeletedFrame reports whether a user-scope frame is the deletion
// notice for userID. The byte check keeps ordinary frames off the JSON path.
func isAccountDeletedFrame(userID string, raw []byte) bool {
	if !bytes.Contains(raw, []byte(EventAccountDeleted)) {
		return false
	}
	var frame struct {
		Type    string `json:"type"`
		Payload struct {
			UserID string `json:"user_id"`
		} `json:"payload"`
	}
	return json.Unmarshal(raw, &frame) == nil && frame.Type == EventAccountDeleted && frame.Payload.UserID == userID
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
