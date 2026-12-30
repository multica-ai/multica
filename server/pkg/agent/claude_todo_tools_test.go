package agent

import (
	"slices"
	"testing"
)

func TestWithClaudeTodoTools(t *testing.T) {
	t.Parallel()

	got := withClaudeTodoTools([]string{"PATH=/bin"})
	if !slices.Contains(got, "CLAUDE_CODE_ENABLE_TODO_TOOLS=1") {
		t.Fatalf("expected todo tools enabled by default, got %v", got)
	}

	// Explicit user opt-out (or opt-in) wins.
	for _, existing := range []string{"CLAUDE_CODE_ENABLE_TODO_TOOLS=0", "CLAUDE_CODE_ENABLE_TODO_TOOLS=1"} {
		got := withClaudeTodoTools([]string{"PATH=/bin", existing})
		if count := countKey(got, claudeTodoToolsEnv); count != 1 || !slices.Contains(got, existing) {
			t.Fatalf("existing %q must be preserved untouched, got %v", existing, got)
		}
	}
}

func countKey(env []string, key string) int {
	n := 0
	for _, entry := range env {
		if len(entry) > len(key) && entry[:len(key)+1] == key+"=" {
			n++
		}
	}
	return n
}
