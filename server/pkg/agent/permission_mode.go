package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
)

// Session permission modes shared by every backend that can honour one
// (protocol.ChatPermissionMode* on the server; same string values here).
// Empty is the agent default and keeps each backend's historical behavior.
const (
	PermissionModeDefault     = "default"
	PermissionModeAcceptEdits = "accept_edits"
	PermissionModePlan        = "plan"
	PermissionModeBypass      = "bypass_permissions"
)

// claudePermissionFlagValue maps a session permission mode onto the value
// Claude Code / CodeBuddy accept for --permission-mode. Empty (agent default)
// keeps bypassPermissions — the historical hard-wired autonomous mode.
func claudePermissionFlagValue(mode string) string {
	switch mode {
	case PermissionModeDefault:
		return "default"
	case PermissionModeAcceptEdits:
		return "acceptEdits"
	case PermissionModePlan:
		return "plan"
	default:
		// "" (agent default) and "bypass_permissions".
		return "bypassPermissions"
	}
}

// acpSessionModes is the `modes` object a session/new result advertises
// (ACP: currentModeId + availableModes). ZeroChat runtimes omit it entirely.
type acpSessionModes struct {
	CurrentModeID   string           `json:"currentModeId"`
	AvailableModes  []acpSessionMode `json:"availableModes"`
	CurrentModeIDSn string           `json:"current_mode_id"` // snake_case variants
	AvailableModesS []acpSessionMode `json:"available_modes"`
}

type acpSessionMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (m acpSessionModes) available() []acpSessionMode {
	if len(m.AvailableModes) > 0 {
		return m.AvailableModes
	}
	return m.AvailableModesS
}

func (m acpSessionModes) current() string {
	if m.CurrentModeID != "" {
		return m.CurrentModeID
	}
	return m.CurrentModeIDSn
}

// acpPermissionModeTargets are the mode ids each canonical permission mode
// matches in an ACP session's advertised list, tried in order (exact id, then
// common spellings). An advertised mode none of these match leaves the
// session untouched: guessing an unrelated mode from a keyword would switch
// the session into something the user never asked for.
var acpPermissionModeTargets = map[string][]string{
	PermissionModeDefault:     {"default", "normal", "ask"},
	PermissionModeAcceptEdits: {"acceptEdits", "accept_edits", "accept-edits", "accept"},
	PermissionModePlan:        {"plan", "planMode", "plan_mode"},
	PermissionModeBypass:      {"bypassPermissions", "bypass_permissions", "bypass-permissions", "bypass", "yolo"},
}

// applyACPPermissionMode pushes a session permission mode onto a live ACP
// session, mirroring applyACPEffortOption's failure posture: a mismatched or
// refused switch never blocks the task — the prompt goes out either way and
// the warning is the only record. The mode only applies when the session
// itself advertises a modes list (ACP contract) and one of its advertised ids
// matches the requested mode's known spellings; otherwise the daemon's
// auto-approval of permission requests keeps the historical behavior.
func applyACPPermissionMode(
	ctx context.Context,
	request acpRequestFn,
	backend string,
	logger *slog.Logger,
	sessionID string,
	sessionResult json.RawMessage,
	mode string,
) {
	if mode == "" || mode == PermissionModeBypass {
		// Agent default and explicit bypass are what every backend already
		// does; nothing to negotiate.
		return
	}
	var parsed struct {
		Modes acpSessionModes `json:"modes"`
	}
	if err := json.Unmarshal(sessionResult, &parsed); err != nil {
		return
	}
	available := parsed.Modes.available()
	if len(available) == 0 {
		// The session did not advertise modes: the runtime has nothing to
		// switch, and sending session/set_mode would at best fail.
		return
	}
	targets := acpPermissionModeTargets[mode]
	var modeID string
	for _, candidate := range targets {
		for _, advertised := range available {
			if strings.EqualFold(advertised.ID, candidate) {
				modeID = advertised.ID
				break
			}
		}
		if modeID != "" {
			break
		}
	}
	if modeID == "" {
		logger.Warn("permission mode: no advertised mode matches; leaving session unchanged",
			"backend", backend, "mode", mode,
			"advertised", modeIDList(available))
		return
	}
	if strings.EqualFold(parsed.Modes.current(), modeID) {
		return
	}
	if _, err := request(ctx, "session/set_mode", map[string]any{
		"sessionId": sessionID, "modeId": modeID,
	}); err != nil {
		logger.Warn("permission mode: session/set_mode failed; keeping the session's own mode",
			"backend", backend, "mode", mode, "mode_id", modeID, "error", err)
		return
	}
	logger.Info("permission mode applied", "backend", backend, "mode", mode, "mode_id", modeID)
}

func modeIDList(modes []acpSessionMode) []string {
	ids := make([]string, 0, len(modes))
	for _, m := range modes {
		ids = append(ids, m.ID)
	}
	return ids
}
