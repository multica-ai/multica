package agentconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	FreshSessionStatusTransitionsField = "fresh_session_status_transitions"
	MaxFreshSessionStatusTransitions   = 20
	maxStatusTransitionKeyRunes        = 64
)

// FreshSessionStatusTransition names one issue status move that should start a
// fresh agent session on the next automatic follow-up run.
type FreshSessionStatusTransition struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// ParseFreshSessionStatusTransitions reads the agent's configured status
// transitions. Any missing, malformed, or out-of-range value is ignored rather
// than treated as a reset policy, so a bad stored setting fails safe to the
// existing resume behaviour.
func ParseFreshSessionStatusTransitions(runtimeConfig []byte) []FreshSessionStatusTransition {
	if len(bytes.TrimSpace(runtimeConfig)) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(runtimeConfig, &fields); err != nil {
		return nil
	}
	value, ok := fields[FreshSessionStatusTransitionsField]
	if !ok {
		return nil
	}
	transitions, err := decodeFreshSessionStatusTransitions(value)
	if err != nil {
		return nil
	}
	return transitions
}

// ValidateRuntimeFreshSessionStatusTransitions rejects malformed transition
// entries when an agent is created or updated. Omission and null both disable
// the policy.
func ValidateRuntimeFreshSessionStatusTransitions(runtimeConfig any) error {
	if runtimeConfig == nil {
		return nil
	}
	raw, err := json.Marshal(runtimeConfig)
	if err != nil {
		return fmt.Errorf("%s must be valid JSON", FreshSessionStatusTransitionsField)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil
	}
	value, ok := fields[FreshSessionStatusTransitionsField]
	if !ok {
		return nil
	}
	_, err = decodeFreshSessionStatusTransitions(value)
	return err
}

func decodeFreshSessionStatusTransitions(raw json.RawMessage) ([]FreshSessionStatusTransition, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var transitions []FreshSessionStatusTransition
	if err := json.Unmarshal(trimmed, &transitions); err != nil {
		return nil, fmt.Errorf("%s must be an array of {\"from\", \"to\"} issue status pairs", FreshSessionStatusTransitionsField)
	}
	if len(transitions) > MaxFreshSessionStatusTransitions {
		return nil, fmt.Errorf("%s must contain at most %d transitions", FreshSessionStatusTransitionsField, MaxFreshSessionStatusTransitions)
	}
	for i, transition := range transitions {
		if !validStatusTransitionKey(transition.From) || !validStatusTransitionKey(transition.To) {
			return nil, fmt.Errorf("%s[%d] from and to must be non-empty issue status keys of at most %d characters without surrounding whitespace", FreshSessionStatusTransitionsField, i, maxStatusTransitionKeyRunes)
		}
		if transition.From == transition.To {
			return nil, fmt.Errorf("%s[%d] from and to must differ", FreshSessionStatusTransitionsField, i)
		}
	}
	return transitions, nil
}

func validStatusTransitionKey(status string) bool {
	return status != "" &&
		status == strings.TrimSpace(status) &&
		utf8.RuneCountInString(status) <= maxStatusTransitionKeyRunes
}
