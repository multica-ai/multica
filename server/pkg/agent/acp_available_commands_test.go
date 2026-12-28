package agent

import (
	"encoding/json"
	"testing"
)

// OpenCode sends available_commands_update before the prompt (on session/new
// or session/load). Normalizing its type lets the ACP turn gate let it through
// instead of treating it as an unknown update so the composer's `/` picker
// receives the runtime's built-in commands.
func TestNormalizeACPUpdateType_AvailableCommands(t *testing.T) {
	for _, tc := range []struct {
		update string
		want   string
	}{
		{`{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"review"}]}`, "available_commands_update"},
		{`{"type":"available_commands_update","availableCommands":[]}`, "available_commands_update"},
		{`{"availableCommandsUpdate":{"availableCommands":[]}}`, "available_commands_update"},
	} {
		got, _ := normalizeACPUpdate(json.RawMessage(tc.update))
		if got != tc.want {
			t.Errorf("normalizeACPUpdate(%s) type = %q, want %q", tc.update, got, tc.want)
		}
	}
}
