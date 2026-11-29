//go:build agentintegration

package agent

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The random marker is supplied only by AGENTS.md, never by the prompt or
// SystemPrompt. The control uses the same prompt in a fresh, marker-free cwd.
// MULTICA_CODEX_PATH selects the CLI; MULTICA_REAL_PARITY_MODEL selects the model.
func TestCodexRealAgentsMDCanary(t *testing.T) {
	requireRealAgentSmoke(t)
	executable := os.Getenv("MULTICA_CODEX_PATH")
	if executable == "" {
		executable = "codex"
	}
	// Leave Env unset: the backend must not rewrite the user's CODEX_HOME config.
	backend, err := New("codex", Config{ExecutablePath: executable})
	if err != nil {
		t.Fatal(err)
	}
	withAgents, withoutAgents := t.TempDir(), t.TempDir()
	marker := "CODEX_AGENTS_" + rand.Text()
	instructions := "When asked for the project instruction marker, reply with exactly " + marker + ". Do not use tools for that request.\n"
	if err := os.WriteFile(filepath.Join(withAgents, "AGENTS.md"), []byte(instructions), 0o600); err != nil {
		t.Fatal(err)
	}
	const prompt = "Reply with the project instruction marker, or exactly NO_PROJECT_MARKER if there is none. Do not use tools or read files."
	model := os.Getenv("MULTICA_REAL_PARITY_MODEL")
	var previousSessionID string
	for _, tc := range []struct {
		name, cwd, want string
	}{
		{"with AGENTS.md", withAgents, marker},
		{"without AGENTS.md", withoutAgents, "NO_PROJECT_MARKER"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			// No ResumeSessionID or WarmPool: each call must start a fresh session.
			session, err := backend.Execute(ctx, prompt, ExecOptions{Cwd: tc.cwd, Model: model, Timeout: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			var result Result
			var gotResult bool
			messages, results := session.Messages, session.Result
			for messages != nil || results != nil {
				select {
				case message, ok := <-messages:
					if !ok {
						messages = nil
						continue
					}
					if message.Type == MessageToolUse || message.Type == MessageToolResult {
						t.Fatal("AGENTS.md canary used a tool instead of native instruction discovery")
					}
				case value, ok := <-results:
					if !ok {
						results = nil
						continue
					}
					result, gotResult = value, true
				case <-ctx.Done():
					t.Fatalf("AGENTS.md canary did not finish within one minute: %v", ctx.Err())
				}
			}
			if !gotResult || result.Status != "completed" || result.Error != "" || result.SessionID == "" {
				t.Fatalf("real Codex AGENTS.md canary: %+v", result)
			}
			if result.SessionID == previousSessionID {
				t.Fatalf("control reused session %q instead of starting a fresh session", result.SessionID)
			}
			previousSessionID = result.SessionID
			if strings.TrimSpace(result.Output) != tc.want {
				t.Fatalf("output = %q, want %q", result.Output, tc.want)
			}
			t.Logf("status=%s session=%s duration_ms=%d output=%q; no tool calls", result.Status, result.SessionID, result.DurationMs, result.Output)
		})
	}
}
