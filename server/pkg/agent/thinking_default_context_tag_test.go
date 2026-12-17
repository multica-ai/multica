package agent

import "testing"

// TestCheckThinkingLevelWith_ClaudeDefaultContextTag covers #12863: when the
// agent leaves the model unset, a Claude default reported with a context-window
// tag must pass the same capability check as that ID selected explicitly.
func TestCheckThinkingLevelWith_ClaudeDefaultContextTag(t *testing.T) {
	t.Parallel()
	levels := &ModelThinking{SupportedLevels: []ThinkingLevel{{Value: "low"}, {Value: "high"}}}
	catalogWithDefault := func(id string) func() (Catalog, error) {
		return func() (Catalog, error) {
			return Catalog{Models: []Model{
				{ID: id, Default: true, Thinking: levels},
				{ID: "claude-sonnet-4-6", Thinking: &ModelThinking{SupportedLevels: []ThinkingLevel{{Value: "low"}}}},
			}}, nil
		}
	}

	tests := []struct {
		name      string
		defaultID string
		model     string
		level     string
		wantValid bool
	}{
		{name: "tagged default, model unset", defaultID: "claude-opus-5[1m]", model: "", level: "low", wantValid: true},
		{name: "tagged default, tagged ID explicit", defaultID: "claude-opus-5[1m]", model: "claude-opus-5[1m]", level: "low", wantValid: true},
		{name: "tagged default, base ID explicit", defaultID: "claude-opus-5[1m]", model: "claude-opus-5", level: "high", wantValid: true},
		{name: "untagged default, model unset", defaultID: "claude-opus-5", model: "", level: "low", wantValid: true},
		{name: "tagged default, unsupported level still rejected", defaultID: "claude-opus-5[1m]", model: "", level: "max", wantValid: false},
		{name: "tagged default, other model unsupported level still rejected", defaultID: "claude-opus-5[1m]", model: "claude-sonnet-4-6", level: "high", wantValid: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check, err := CheckThinkingLevelWith(catalogWithDefault(tt.defaultID), "claude", tt.model, tt.level)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if check.Valid != tt.wantValid {
				t.Errorf("CheckThinkingLevelWith(claude, %q, %q) with default %q = %+v, want valid=%v",
					tt.model, tt.level, tt.defaultID, check, tt.wantValid)
			}
		})
	}
}
