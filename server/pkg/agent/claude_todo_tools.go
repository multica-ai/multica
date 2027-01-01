package agent

import "strings"

// claudeTodoToolsEnv is the switch that exposes Claude Code's checklist tools
// (TaskCreate/TaskUpdate/TaskList/TaskGet) in non-interactive `-p` runs, where
// they are off by default. The transcript renders that checklist as run
// progress.
const claudeTodoToolsEnv = "CLAUDE_CODE_ENABLE_TODO_TOOLS"

// withClaudeTodoTools enables the checklist tools unless the runtime env
// already sets CLAUDE_CODE_ENABLE_TODO_TOOLS.
func withClaudeTodoTools(env []string) []string {
	for _, entry := range env {
		if key, _, _ := strings.Cut(entry, "="); key == claudeTodoToolsEnv {
			return env
		}
	}
	return append(env, claudeTodoToolsEnv+"=1")
}
