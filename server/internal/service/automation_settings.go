package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

const (
	WorkspaceSettingAutomationQuietHours             = "automation_quiet_hours"
	WorkspaceSettingAutomationSilentOnSelfHandled    = "automation_silent_on_self_handled"
	WorkspaceSettingAutomationCheckinDedupeInbox     = "automation_checkin_dedupe_inbox"
	WorkspaceSettingAutomationExternalChannelSilence = "automation_external_channel_silence"
)

// WorkspaceAutomationSettings holds workspace-level defaults for Multica 1.0
// Automation guardrails, persisted inside workspace.settings JSONB so older
// clients and rollouts remain 100% backward compatible.
type WorkspaceAutomationSettings struct {
	QuietHours             *CheckinQuietHours `json:"automation_quiet_hours,omitempty"`
	SilentOnSelfHandled    bool               `json:"automation_silent_on_self_handled"`
	CheckinDedupeInbox     bool               `json:"automation_checkin_dedupe_inbox"`
	ExternalChannelSilence bool               `json:"automation_external_channel_silence"`
}

// ParseWorkspaceAutomationSettings extracts automation defaults from raw
// workspace.settings JSONB. Boolean silence guardrails default to true when
// omitted or null. Quiet hours are off until explicitly configured.
func ParseWorkspaceAutomationSettings(raw []byte) WorkspaceAutomationSettings {
	out := WorkspaceAutomationSettings{
		SilentOnSelfHandled:    true,
		CheckinDedupeInbox:     true,
		ExternalChannelSilence: true,
	}
	if len(raw) == 0 {
		return out
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return out
	}
	if qRaw, ok := m[WorkspaceSettingAutomationQuietHours]; ok && len(bytes.TrimSpace(qRaw)) > 0 && !bytes.Equal(bytes.TrimSpace(qRaw), []byte("null")) {
		var h CheckinQuietHours
		if err := json.Unmarshal(qRaw, &h); err == nil && h.Valid() {
			out.QuietHours = &h
		}
	}
	// Decode into each default directly. JSON null leaves a bool unchanged,
	// and a type error in one setting does not affect the others.
	if v, ok := m[WorkspaceSettingAutomationSilentOnSelfHandled]; ok {
		_ = json.Unmarshal(v, &out.SilentOnSelfHandled)
	}
	if v, ok := m[WorkspaceSettingAutomationCheckinDedupeInbox]; ok {
		_ = json.Unmarshal(v, &out.CheckinDedupeInbox)
	}
	if v, ok := m[WorkspaceSettingAutomationExternalChannelSilence]; ok {
		_ = json.Unmarshal(v, &out.ExternalChannelSilence)
	}
	return out
}

// ValidateWorkspaceAutomationSettings validates automation keys in an incoming
// workspace settings patch map.
func ValidateWorkspaceAutomationSettings(incoming map[string]any) error {
	if raw, ok := incoming[WorkspaceSettingAutomationQuietHours]; ok && raw != nil {
		b, err := json.Marshal(raw)
		if err != nil {
			return fmt.Errorf("invalid %s", WorkspaceSettingAutomationQuietHours)
		}
		var h CheckinQuietHours
		if err := json.Unmarshal(b, &h); err != nil || !h.Valid() {
			return fmt.Errorf("invalid %s: start, end (HH:MM, non-equal), and valid IANA timezone are required", WorkspaceSettingAutomationQuietHours)
		}
	}
	for _, key := range []string{
		WorkspaceSettingAutomationSilentOnSelfHandled,
		WorkspaceSettingAutomationCheckinDedupeInbox,
		WorkspaceSettingAutomationExternalChannelSilence,
	} {
		if raw, ok := incoming[key]; ok && raw != nil {
			if _, isBool := raw.(bool); !isBool {
				return fmt.Errorf("invalid %s: must be a boolean", key)
			}
		}
	}
	return nil
}

// ResolveEffectiveQuietHours resolves a per-item quiet hours override against
// the workspace default. An explicit non-null override (even with enabled=false)
// wins over the workspace default so an individual routine can explicitly opt
// into 24/7 operation.
func ResolveEffectiveQuietHours(override []byte, wsDefault *CheckinQuietHours) (hours CheckinQuietHours, inherited bool) {
	trimmed := bytes.TrimSpace(override)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var h CheckinQuietHours
		if err := json.Unmarshal(trimmed, &h); err == nil {
			return h, false
		}
	}
	if wsDefault != nil && wsDefault.Enabled && wsDefault.Valid() {
		return *wsDefault, true
	}
	return CheckinQuietHours{}, false
}

// NextAutopilotRunAtUTC computes the next effective run time strictly after
// `after` for a schedule trigger under `quietHours`. Any cron occurrence that
// lands inside quiet hours is deferred to the end of that quiet window
// (`quietHours.Next(occ)`) rather than dropped, matching the scheduler's
// dispatch deferral rule.
func NextAutopilotRunAtUTC(cronExpr, timezone string, after time.Time, quietHours CheckinQuietHours) (time.Time, error) {
	occ, err := NextOccurrenceAfterUTC(cronExpr, timezone, after)
	if err != nil || occ.IsZero() {
		return occ, err
	}
	if !quietHours.Enabled {
		return occ, nil
	}
	return quietHours.Next(occ), nil
}
