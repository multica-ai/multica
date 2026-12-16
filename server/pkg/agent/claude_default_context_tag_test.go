package agent

import "testing"

func TestClaudeDefaultWithContextTag(t *testing.T) {
	m := Model{
		ID:      "claude-opus-5[1m]",
		Default: true,
		Thinking: &ModelThinking{SupportedLevels: []ThinkingLevel{
			{Value: "low"},
		}},
	}
	load := func() (Catalog, error) { return Catalog{Models: []Model{m}}, nil }

	for _, id := range []string{m.ID, ""} {
		check, err := CheckThinkingLevelWith(load, "claude", id, "low")
		if err != nil || !check.Valid {
			t.Errorf("model=%q: valid=%v reason=%q (err=%v)", id, check.Valid, check.Reason, err)
		}
	}
}
