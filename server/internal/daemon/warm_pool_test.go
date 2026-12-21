package daemon

import (
	"io"
	"log/slog"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestSelectTaskWarmPoolDisablesCustomProfileCommands(t *testing.T) {
	t.Parallel()

	pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	defer pool.Close()

	for _, provider := range []string{"claude", "codex", "qoder", "qoderclicn", "qwenpaw", "mcode"} {
		if got := selectTaskWarmPool(pool, provider, false, false); got != pool {
			t.Fatalf("selectTaskWarmPool(pool, %q, false, false) = %v, want %v", provider, got, pool)
		}
	}
	for _, provider := range []string{"opencode", "hermes", "gemini", "cursor"} {
		if got := selectTaskWarmPool(pool, provider, false, false); got != nil {
			t.Fatalf("selectTaskWarmPool(pool, %q, false, false) = %v, want nil for non-pooled provider", provider, got)
		}
	}
	if got := selectTaskWarmPool(pool, "claude", true, false); got != nil {
		t.Fatalf("selectTaskWarmPool(pool, claude, true, false) = %v, want nil for custom profile command", got)
	}
	if got := selectTaskWarmPool(pool, "claude", false, true); got != nil {
		t.Fatalf("selectTaskWarmPool(pool, claude, false, true) = %v, want nil for worktree mode", got)
	}
	if got := selectTaskWarmPool(nil, "claude", false, false); got != nil {
		t.Fatalf("selectTaskWarmPool(nil, claude, false, false) = %v, want nil", got)
	}
}
