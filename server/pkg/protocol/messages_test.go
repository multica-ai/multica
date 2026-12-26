package protocol

import (
	"encoding/json"
	"testing"
)

func TestChatSessionUpdatedPayloadOmitsUnsetTimestamp(t *testing.T) {
	payload := ChatSessionUpdatedPayload{ChatSessionID: "session-1", Title: "hello"}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if value, ok := fields["updated_at"]; ok {
		t.Errorf("title-only event includes updated_at = %s", value)
	}
}
