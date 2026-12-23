package agentconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// SessionPolicy controls whether an agent resumes the provider session from a
// previous run or starts a new one. It is stored under
// runtime_config.session_policy so every runtime can share the same setting.
type SessionPolicy string

const (
	// SessionPolicyAuto resumes a safe prior session and falls back to a fresh
	// one when continuity is unavailable or unsafe.
	SessionPolicyAuto SessionPolicy = "auto"
	// SessionPolicyFresh starts a fresh provider session on every run. The
	// working directory and issue/chat context are still provided.
	SessionPolicyFresh SessionPolicy = "fresh"
	// SessionPolicyResume always prefers resuming a safe prior session.
	SessionPolicyResume SessionPolicy = "resume"
)

const sessionPolicyField = "session_policy"

// ParseSessionPolicy reads runtime_config.session_policy. Missing, malformed,
// or unknown values fall back to auto so an old or damaged row can always run.
func ParseSessionPolicy(raw []byte) SessionPolicy {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return SessionPolicyAuto
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &cfg); err != nil {
		return SessionPolicyAuto
	}
	value, ok := cfg[sessionPolicyField]
	if !ok {
		return SessionPolicyAuto
	}
	var policy string
	if err := json.Unmarshal(value, &policy); err != nil {
		return SessionPolicyAuto
	}
	policy = strings.ToLower(strings.TrimSpace(policy))
	switch SessionPolicy(policy) {
	case SessionPolicyFresh, SessionPolicyResume:
		return SessionPolicy(policy)
	default:
		return SessionPolicyAuto
	}
}

// ValidateRuntimeSessionPolicy rejects an invalid or wrongly-typed
// runtime_config.session_policy before it is persisted. Omitted, null, or an
// empty string means auto; a supplied value must be auto, fresh, or resume.
func ValidateRuntimeSessionPolicy(runtimeConfig any) error {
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
		// only rejects an explicit, invalid session_policy value.
		return nil
	}
	value, ok := cfg[sessionPolicyField]
	if !ok {
		return nil
	}
	if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return nil
	}
	var policy string
	if err := json.Unmarshal(value, &policy); err != nil {
		return fmt.Errorf("%s must be one of auto, fresh, or resume", sessionPolicyField)
	}
	switch SessionPolicy(strings.ToLower(strings.TrimSpace(policy))) {
	case "", SessionPolicyAuto, SessionPolicyFresh, SessionPolicyResume:
		return nil
	default:
		return fmt.Errorf("%s must be one of auto, fresh, or resume", sessionPolicyField)
	}
}
