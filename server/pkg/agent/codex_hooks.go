package agent

import (
	"context"
	"encoding/json"
	"time"
)

// Hooks are optional. Surface failures in the task transcript without changing
// the turn result or exposing hook commands, paths, output or RPC payloads.
func (c *codexClient) reportHookProblem(hint, notice string) {
	c.cfg.Logger.Warn(hint, "task_id", c.cfg.TaskID)
	if notice != "" && c.onMessage != nil {
		c.onMessage(Message{Type: MessageNotice, Content: "Multica: " + notice})
	}
}

// Project, plugin and managed hooks are outside the user inheritance setting.
func (c *codexClient) reportUserHookFailure(params map[string]any) {
	if extractNestedString(params, "run", "source") != "user" || extractNestedString(params, "run", "status") != "failed" {
		return
	}
	c.reportHookProblem("Codex user hook failed. Check /hooks, executable permissions, dependencies and PATH on the daemon host. Use an absolute script path instead of $CODEX_HOME/hooks/.", "A Codex user hook failed. Ask the runtime owner to check the daemon log.")
}

// Only a clean result can be reused. Otherwise the next task needs its own
// diagnostic, even when it acquires the same process.
func (c *codexClient) checkUserHooks(ctx context.Context, threadID string) bool {
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := c.request(checkCtx, "hooks/list", map[string]string{"threadId": threadID})
	if ctx.Err() != nil {
		return false
	}
	var result struct {
		Data []struct {
			Hooks []struct {
				Source      string
				Enabled     *bool
				TrustStatus string
			}
			Errors   []json.RawMessage
			Warnings []json.RawMessage
		}
	}
	const unavailable = "Cannot verify Codex user hooks. Check the daemon's Codex version and hooks/list support, then inspect /hooks on the daemon host."
	if err != nil || json.Unmarshal(raw, &result) != nil || len(result.Data) != 1 {
		c.reportHookProblem(unavailable, "")
		return false
	}
	entry := result.Data[0]
	found, review, unknown := false, false, false
	for _, hook := range entry.Hooks {
		if hook.Source == "" || hook.Source == "unknown" {
			unknown = true
		}
		if hook.Source != "user" {
			continue
		}
		found = true
		if hook.Enabled == nil {
			unknown = true
			continue
		}
		if !*hook.Enabled {
			continue
		}
		switch hook.TrustStatus {
		case "untrusted", "modified":
			review = true
		case "trusted", "managed":
		default:
			unknown = true
		}
	}
	if len(entry.Errors)+len(entry.Warnings) > 0 {
		c.reportHookProblem("Codex reported hook loading issues. Check /hooks and validate hooks.json and config.toml on the daemon host.", "")
	}
	if review {
		c.reportHookProblem("New or modified Codex user hooks need review. Open /hooks as the daemon user, review the definitions, then retry the task.", "Some Codex user hooks need review by the runtime owner.")
	}
	if unknown {
		c.reportHookProblem(unavailable, "")
	} else if !found && len(entry.Errors)+len(entry.Warnings) == 0 {
		c.reportHookProblem("No Codex user hooks were loaded. Check the daemon user's CODEX_HOME, hooks.json, inline hooks in config.toml and /hooks. Disable codex_inherit_user_hooks if this is intentional.", "")
	}
	return !review && !unknown && len(entry.Errors)+len(entry.Warnings) == 0
}
