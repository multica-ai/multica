package agentconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
)

const (
	// MaxResumeTurnsField is the runtime_config key that bounds how many
	// follow-up issue runs may resume the same provider session.
	MaxResumeTurnsField = "max_resume_turns"

	MinMaxResumeTurns = 1
	MaxMaxResumeTurns = 100
)

// ParseMaxResumeTurns reads runtime_config.max_resume_turns. Missing, null,
// malformed, or out-of-range values return 0 (no limit) so an old or damaged
// agent row can still run.
func ParseMaxResumeTurns(raw []byte) int {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &cfg); err != nil {
		return 0
	}
	value, ok := cfg[MaxResumeTurnsField]
	if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return 0
	}
	var turns int
	if err := json.Unmarshal(value, &turns); err != nil {
		return 0
	}
	if turns < MinMaxResumeTurns || turns > MaxMaxResumeTurns {
		return 0
	}
	return turns
}

// ValidateRuntimeMaxResumeTurns rejects an invalid runtime_config.max_resume_turns
// before it is persisted. Omitted or null disables the limit; a supplied value
// must be an integer between 1 and 100.
func ValidateRuntimeMaxResumeTurns(runtimeConfig any) error {
	if runtimeConfig == nil {
		return nil
	}
	raw, err := json.Marshal(runtimeConfig)
	if err != nil {
		return fmt.Errorf("invalid runtime_config: %w", err)
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cfg); err != nil {
		// Other validation owns malformed runtime_config shapes; this helper
		// only rejects an explicit, invalid max_resume_turns value.
		return nil
	}
	value, ok := cfg[MaxResumeTurnsField]
	if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return nil
	}
	var turns int
	if err := json.Unmarshal(value, &turns); err != nil {
		return fmt.Errorf("%s must be an integer between %d and %d", MaxResumeTurnsField, MinMaxResumeTurns, MaxMaxResumeTurns)
	}
	if turns < MinMaxResumeTurns || turns > MaxMaxResumeTurns {
		return fmt.Errorf("%s must be an integer between %d and %d", MaxResumeTurnsField, MinMaxResumeTurns, MaxMaxResumeTurns)
	}
	return nil
}
