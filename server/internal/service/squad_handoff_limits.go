package service

// Configurable direct handoff guards. A squad's own
// override wins over the workspace setting, which wins over the built-in
// defaults (SquadHandoffRoundLimit / SquadHandoffDailyLimit). There is no upper
// bound; a missing or invalid value falls through to the next level.

import (
	"encoding/json"
	"math"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Workspace settings keys holding the workspace-wide guard values.
const (
	WorkspaceSquadHandoffRoundLimitKey = "squad_handoff_round_limit"
	WorkspaceSquadHandoffDailyLimitKey = "squad_handoff_daily_limit"
)

// SquadHandoffLimits are the effective direct handoff guards of one squad.
type SquadHandoffLimits struct {
	Round int
	Daily int
}

// ResolveSquadHandoffLimits applies squad override → workspace setting →
// built-in default to each guard. workspaceSettings is the raw workspace
// settings JSON (may be nil).
func ResolveSquadHandoffLimits(squad db.Squad, workspaceSettings []byte) SquadHandoffLimits {
	limits := SquadHandoffLimits{Round: SquadHandoffRoundLimit, Daily: SquadHandoffDailyLimit}
	var settings map[string]any
	if len(workspaceSettings) > 0 {
		_ = json.Unmarshal(workspaceSettings, &settings)
	}
	if v, ok := positiveLimit(settings[WorkspaceSquadHandoffRoundLimitKey]); ok {
		limits.Round = v
	}
	if v, ok := positiveLimit(settings[WorkspaceSquadHandoffDailyLimitKey]); ok {
		limits.Daily = v
	}
	if squad.HandoffRoundLimit.Valid && squad.HandoffRoundLimit.Int32 >= 1 {
		limits.Round = int(squad.HandoffRoundLimit.Int32)
	}
	if squad.HandoffDailyLimit.Valid && squad.HandoffDailyLimit.Int32 >= 1 {
		limits.Daily = int(squad.HandoffDailyLimit.Int32)
	}
	return limits
}

// ValidSquadHandoffLimit reports whether n is a usable guard value.
func ValidSquadHandoffLimit(n int64) bool {
	return n >= 1 && n <= math.MaxInt32
}

func positiveLimit(v any) (int, bool) {
	f, ok := v.(float64)
	if !ok || f != math.Trunc(f) || !ValidSquadHandoffLimit(int64(f)) || f > math.MaxInt32 {
		return 0, false
	}
	return int(f), true
}
