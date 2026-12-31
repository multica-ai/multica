package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
)

// TraecliHookHelperArg selects the TRAE CLI hook mode of the multica binary.
// traecli runs it before every Agent tool call.
const TraecliHookHelperArg = "__multica_traecli_hook"

const (
	traecliHookMatcher        = "Agent"
	traecliHookTimeoutSeconds = 60
	// traecliHookStateKey is how traecli names the first PreToolUse hook that
	// comes from `-c` flags.
	traecliHookStateKey = "/<session-flags>/config.toml:pre_tool_use:0:0"
)

// traecliSubagentArgs returns the launch flags that keep TRAE's native
// subagents inside the prompt that started them. The run is delivered and the
// process stopped when session/prompt returns, so a subagent that outlives the
// turn is killed and its result lost.
//
// The Agent tool waits for its subagent unless the model asks for the
// background, which a PreToolUse hook running hookCommand undoes. Without a
// hook command the tool is disabled instead. The other two tools always return
// before the subagent is done: SendMessage resumes a finished one, and
// spawn_agent is the counterpart of Agent under harness_mode = "codex".
//
// Verified against traecli 0.215.0, 0.221.0 and 0.226.0.
func traecliSubagentArgs(hookCommand []string) ([]string, error) {
	args := []string{
		"--disallowed-tool", "SendMessage",
		"--disallowed-tool", "multi_agent_v1__spawn_agent",
	}
	if len(hookCommand) == 0 {
		return append(args, "--disallowed-tool", traecliHookMatcher), nil
	}

	command := hookShellCommand(hookCommand)
	quotedCommand, err := traecliHookJSON(command)
	if err != nil {
		return nil, err
	}
	// traecli silently skips a hook the user has not reviewed. Its own bypass,
	// --dangerously-bypass-hook-trust, would also run every other unreviewed
	// hook, so vouch for this one alone. The hash covers the hook definition as
	// traecli normalizes it; hooks/list on its app-server reports the expected
	// value as currentHash.
	identity, err := traecliHookJSON(map[string]any{
		"event_name": "pre_tool_use",
		"matcher":    traecliHookMatcher,
		"hooks": []any{map[string]any{
			"type": "command", "command": command, "timeout": traecliHookTimeoutSeconds, "async": false,
		}},
	})
	if err != nil {
		return nil, err
	}
	return append(args,
		"-c", fmt.Sprintf(`hooks.PreToolUse=[{matcher=%q,hooks=[{type="command",command=%s,timeout=%d,async=false}]}]`,
			traecliHookMatcher, quotedCommand, traecliHookTimeoutSeconds),
		"-c", fmt.Sprintf(`hooks.state={%q={trusted_hash="sha256:%x"}}`, traecliHookStateKey, sha256.Sum256(identity)),
	), nil
}

// traecliHookJSON encodes v as compact JSON with sorted keys, the form traecli
// hashes. An encoded string is also a valid TOML basic string.
func traecliHookJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("encode traecli hook: %w", err)
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

// RunTraecliHook is the body of the PreToolUse hook: it moves an Agent call
// that asks for the background to the foreground. No output leaves the call as
// it is. updatedInput replaces the whole input, so the other arguments are
// passed back untouched.
func RunTraecliHook(stdin io.Reader, stdout io.Writer) {
	var req struct {
		ToolInput map[string]json.RawMessage `json:"tool_input"`
	}
	if err := json.NewDecoder(stdin).Decode(&req); err != nil {
		return
	}
	if _, ok := req.ToolInput["run_in_background"]; !ok {
		return
	}
	req.ToolInput["run_in_background"] = json.RawMessage("false")
	_ = json.NewEncoder(stdout).Encode(map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":      "PreToolUse",
			"permissionDecision": "allow",
			"updatedInput":       req.ToolInput,
		},
	})
}
