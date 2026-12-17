package main

// Configurable direct handoff guards — per squad
// (`squad update`) and workspace-wide (`workspace update`). A squad's value
// overrides the workspace's, which overrides the defaults (3 rounds, 20 member
// handoffs per issue per 24h). "default" clears a value so it inherits again.

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func init() {
	squadUpdateCmd.Flags().String("handoff-round-limit", "", "Direct mode: max back-and-forth rounds between two members for this squad (whole number from 1 to 2147483647, or 'default' to inherit the workspace setting)")
	squadUpdateCmd.Flags().String("handoff-daily-limit", "", "Direct mode: max member handoffs per issue in 24 hours for this squad (whole number from 1 to 2147483647, or 'default' to inherit the workspace setting)")
	workspaceUpdateCmd.Flags().String("squad-handoff-round-limit", "", "Default max back-and-forth rounds between two members for direct-mode squads (whole number from 1 to 2147483647, or 'default' for 3)")
	workspaceUpdateCmd.Flags().String("squad-handoff-daily-limit", "", "Default max member handoffs per issue in 24 hours for direct-mode squads (whole number from 1 to 2147483647, or 'default' for 20)")
}

// parseHandoffLimitFlag turns a flag value into the JSON value to send: nil
// for "default", an int otherwise.
func parseHandoffLimitFlag(flag, v string) (any, error) {
	v = strings.TrimSpace(v)
	if strings.EqualFold(v, "default") {
		return nil, nil
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n < 1 {
		return nil, fmt.Errorf("--%s must be a whole number from 1 to 2147483647, or 'default'", flag)
	}
	return n, nil
}

// collectHandoffLimitFlags maps each changed flag to its body key and value.
func collectHandoffLimitFlags(cmd *cobra.Command, keys map[string]string) (map[string]any, error) {
	out := map[string]any{}
	for flag, key := range keys {
		if !cmd.Flags().Changed(flag) {
			continue
		}
		raw, _ := cmd.Flags().GetString(flag)
		v, err := parseHandoffLimitFlag(flag, raw)
		if err != nil {
			return nil, err
		}
		out[key] = v
	}
	return out, nil
}

// addSquadHandoffLimitFlags adds the squad guard overrides to a squad update body.
func addSquadHandoffLimitFlags(cmd *cobra.Command, body map[string]any) error {
	values, err := collectHandoffLimitFlags(cmd, map[string]string{
		"handoff-round-limit": "handoff_round_limit",
		"handoff-daily-limit": "handoff_daily_limit",
	})
	for k, v := range values {
		body[k] = v
	}
	return err
}

// workspaceHandoffLimitFlags returns the workspace guard fields to change,
// keyed by the field names of the squad_handoff_limits object.
func workspaceHandoffLimitFlags(cmd *cobra.Command) (map[string]any, error) {
	return collectHandoffLimitFlags(cmd, map[string]string{
		"squad-handoff-round-limit": "round_limit",
		"squad-handoff-daily-limit": "daily_limit",
	})
}

var workspaceHandoffLimitSettingKeys = map[string]string{
	"round_limit": "squad_handoff_round_limit",
	"daily_limit": "squad_handoff_daily_limit",
}

// checkWorkspaceHandoffLimitsSaved confirms the returned workspace carries the
// requested limits. The limits travel in the same request as the other fields
// (squad_handoff_limits), so a server that saves one saves both; a server
// without the feature ignores that object, which this reports — together with
// whether the other fields were saved.
func checkWorkspaceHandoffLimitsSaved(ws map[string]any, changes map[string]any, otherFields bool) error {
	if len(changes) == 0 {
		return nil
	}
	settings, _ := ws["settings"].(map[string]any)
	for field, want := range changes {
		got, present := settings[workspaceHandoffLimitSettingKeys[field]]
		var ok bool
		if want == nil {
			ok = !present || got == nil
		} else {
			n, isNum := got.(float64)
			ok = isNum && int64(n) == want.(int64)
		}
		if !ok {
			if otherFields {
				return fmt.Errorf("the other fields were saved, but this server does not support the squad handoff limit flags (it ignored them); upgrade the server and run the command again with only the limit flags")
			}
			return fmt.Errorf("this server does not support the squad handoff limit flags (it ignored them); nothing was changed")
		}
	}
	return nil
}
