package daemon

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestPiManagedWorktreeResumeGate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := agent.PiSessionDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	session := filepath.Join(store, "prior.jsonl")
	if err := os.WriteFile(session, []byte(`{"type":"session","cwd":"/gone"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, provider                        string
		builtin, worktree, conversation, want bool
	}{
		{"native Pi worktree", "pi", true, true, true, true},
		{"custom Pi command", "pi", false, true, true, false},
		{"OMP", "omp", true, true, true, false},
		{"in-place", "pi", true, false, true, false},
		{"no conversation", "pi", true, true, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := &execenv.Environment{WorkDir: t.TempDir()}
			if test.worktree {
				env.LocalWorktree = &execenv.LocalWorktree{}
			}
			taskCtx := execenv.TaskContextForEnv{PriorSessionResumed: true}
			if test.conversation {
				taskCtx.IssueID = "issue"
			}
			ready := piWorktreeResumeEligible(test.provider, test.builtin, env, session, taskCtx)
			if ready != test.want {
				t.Fatalf("relocation = %v, want %v", ready, test.want)
			}
			task := Task{PriorSessionID: session}
			got := gateResumeToReachableSession(&task, &taskCtx, test.provider, env.WorkDir, true,
				providerRefusesMissingSessionCwd(test.provider, test.builtin) && !ready, false, false, slog.Default())
			if test.provider == "pi" && test.builtin && got != test.want {
				t.Fatalf("gate = %v, want %v", got, test.want)
			}
			if ready && (task.PriorSessionID != session || !taskCtx.PriorSessionResumed || task.PriorSessionResumeUnavailable) {
				t.Fatalf("managed worktree lost continuity: %+v", task)
			}
		})
	}
	if piWorktreeResumeEligible("pi", true, &execenv.Environment{LocalWorktree: &execenv.LocalWorktree{}}, filepath.Join(store, "missing.jsonl"), execenv.TaskContextForEnv{ChatSessionID: "chat"}) {
		t.Fatal("missing transcript eligible for relocation")
	}
}
