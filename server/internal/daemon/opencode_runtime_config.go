package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
)

func decodeOpencodeRuntimeConfig(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	var config struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return "", fmt.Errorf("invalid OpenCode runtime_config.mode: %w", err)
	}
	return strings.TrimSpace(config.Mode), nil
}
