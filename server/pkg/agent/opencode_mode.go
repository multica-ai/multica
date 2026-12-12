package agent

import (
	"context"
	"encoding/json"
	"fmt"
)

type opencodeModeChoice struct {
	Value   string               `json:"value"`
	Options []opencodeModeChoice `json:"options"`
}

func opencodeModeAdvertised(choices []opencodeModeChoice, mode string) bool {
	for _, choice := range choices {
		if choice.Value == mode || opencodeModeAdvertised(choice.Options, mode) {
			return true
		}
	}
	return false
}

// Select before model and effort: changing mode can replace their catalogs.
// An explicit mode is never dropped or retried on another transport.
func opencodeACPSelectMode(ctx context.Context, request acpRequestFn, sessionID, mode string, sessionResult json.RawMessage) (json.RawMessage, error) {
	if mode == "" {
		return sessionResult, nil
	}
	var session struct {
		ConfigOptions []json.RawMessage `json:"configOptions"`
		Modes         json.RawMessage   `json:"modes"`
	}
	if err := json.Unmarshal(sessionResult, &session); err != nil {
		return nil, fmt.Errorf("read OpenCode mode catalog: %w", err)
	}
	for _, raw := range session.ConfigOptions {
		var header struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &header) != nil || header.ID != "mode" {
			continue
		}
		var option struct {
			Type         string               `json:"type"`
			CurrentValue string               `json:"currentValue"`
			Options      []opencodeModeChoice `json:"options"`
		}
		if err := json.Unmarshal(raw, &option); err != nil {
			return nil, fmt.Errorf("read OpenCode mode option: %w", err)
		}
		if option.Type != "select" {
			return nil, fmt.Errorf("OpenCode mode option is not a select control")
		}
		if !opencodeModeAdvertised(option.Options, mode) {
			return nil, fmt.Errorf("OpenCode mode %q is not advertised by this session", mode)
		}
		if option.CurrentValue == mode {
			return sessionResult, nil
		}
		result, err := request(ctx, "session/set_config_option", map[string]any{
			"sessionId": sessionID, "configId": header.ID, "value": mode,
		})
		if err != nil {
			return nil, fmt.Errorf("select OpenCode mode %q: %w", mode, err)
		}
		current, ok := acpConfigOptionCurrentValue(result, header.ID)
		if !ok {
			return nil, fmt.Errorf("OpenCode did not confirm mode %q", mode)
		}
		if current != mode {
			return nil, fmt.Errorf("select OpenCode mode %q: OpenCode kept mode %q", mode, current)
		}
		return result, nil
	}
	var modes struct {
		CurrentModeID  string `json:"currentModeId"`
		AvailableModes []struct {
			ID string `json:"id"`
		} `json:"availableModes"`
	}
	if len(session.Modes) == 0 {
		return nil, fmt.Errorf("OpenCode session does not advertise selectable modes")
	}
	if err := json.Unmarshal(session.Modes, &modes); err != nil {
		return nil, fmt.Errorf("read OpenCode modes: %w", err)
	}
	for _, available := range modes.AvailableModes {
		if available.ID != mode {
			continue
		}
		if modes.CurrentModeID == mode {
			return sessionResult, nil
		}
		result, err := request(ctx, "session/set_mode", map[string]any{
			"sessionId": sessionID, "modeId": mode,
		})
		if err != nil {
			return nil, fmt.Errorf("select OpenCode mode %q: %w", mode, err)
		}
		if hasACPConfigOptions(result) {
			return result, nil
		}
		return sessionResult, nil
	}
	return nil, fmt.Errorf("OpenCode mode %q is not advertised by this session", mode)
}
