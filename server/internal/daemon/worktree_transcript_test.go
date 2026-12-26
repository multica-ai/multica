package daemon

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func testTranscriptStore(provider string, childEnv map[string]string, customArgs []string) cwdTranscriptStore {
	store, ok := worktreeTranscriptStore(provider, true, childEnv, customArgs)
	if !ok {
		panic("no transcript store for " + provider)
	}
	return store
}

func TestWorktreeTranscriptStoreProviders(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		provider string
		builtin  bool
		want     bool
	}{
		{"claude", true, true},
		{"claude", false, true},
		{"qoder", true, true},
		{"qoder", false, false},
		{"qoderclicn", true, false},
		{"codex", true, false},
	} {
		if _, got := worktreeTranscriptStore(tt.provider, tt.builtin, nil, nil); got != tt.want {
			t.Errorf("worktreeTranscriptStore(%q, builtin=%v) = %v, want %v", tt.provider, tt.builtin, got, tt.want)
		}
	}
}

// Claude Code and Qoder share one migration, so every rule — including the
// empty-transcript handling Claude adopted from the Qoder fix (#11816) — is
// pinned for both providers.
func TestMigrateWorktreeTranscript(t *testing.T) {
	t.Parallel()
	for provider, configEnv := range map[string]string{"claude": "CLAUDE_CONFIG_DIR", "qoder": "QODER_CONFIG_DIR"} {
		for _, tt := range []struct {
			name, prior, existing, sessionID        string
			relative, missing, blocked, emptyTarget bool
			want                                    bool
		}{
			{name: "copy history", prior: "original\n", want: true},
			{name: "preserve current history", prior: "original\n", existing: "current\n", want: true},
			{name: "existing history without prior", missing: true, existing: "current\n", want: true},
			{name: "missing history", missing: true},
			{name: "empty history"},
			{name: "preserve invalid empty destination", prior: "original\n", emptyTarget: true},
			{name: "blocked destination", prior: "original\n", blocked: true},
			{name: "relative config in each worktree", prior: "original\n", relative: true, want: true},
			{name: "invalid session", prior: "original\n", sessionID: "../session"},
		} {
			t.Run(provider+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				prior, current := filepath.Join(root, "old"), filepath.Join(root, "new")
				config := filepath.Join(root, "config")
				priorConfig, currentConfig := config, config
				if tt.relative {
					config = ".config"
					priorConfig, currentConfig = filepath.Join(prior, config), filepath.Join(current, config)
				}
				id := "session-test"
				if tt.sessionID != "" {
					id = tt.sessionID
				}
				src := filepath.Join(priorConfig, "projects", encodeTranscriptCwd(prior), "session-test.jsonl")
				dst := filepath.Join(currentConfig, "projects", encodeTranscriptCwd(current), "session-test.jsonl")
				write := func(path, value string) {
					t.Helper()
					if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if !tt.missing {
					write(src, tt.prior)
				}
				if tt.existing != "" || tt.emptyTarget {
					write(dst, tt.existing)
				}
				if tt.blocked {
					write(filepath.Dir(dst), "not a directory")
				}
				env := &execenv.Environment{WorkDir: current, LocalWorktree: &execenv.LocalWorktree{Continued: true}}
				store := testTranscriptStore(provider, map[string]string{configEnv: config}, nil)
				got := migrateWorktreeTranscript(store, env, id, current, prior, slog.Default())
				if got != tt.want {
					t.Fatalf("migration=%v, want %v", got, tt.want)
				}
				if got {
					want := tt.prior
					if tt.existing != "" {
						want = tt.existing
					}
					data, err := os.ReadFile(dst)
					if err != nil || string(data) != want {
						t.Fatalf("history=%q, %v; want %q", data, err, want)
					}
				} else if tt.emptyTarget {
					if data, err := os.ReadFile(dst); err != nil || len(data) != 0 {
						t.Fatalf("empty destination changed: %q, %v", data, err)
					}
				} else if _, err := os.Stat(dst); err == nil {
					t.Fatal("failed migration created history")
				}
				if !tt.missing {
					data, err := os.ReadFile(src)
					if err != nil || string(data) != tt.prior {
						t.Fatalf("source changed: %q, %v", data, err)
					}
				}
				if !tt.blocked && !tt.relative {
					entries, _ := os.ReadDir(filepath.Dir(dst))
					for _, entry := range entries {
						if strings.HasSuffix(entry.Name(), ".tmp") {
							t.Fatalf("staging file left behind: %s", entry.Name())
						}
					}
				}
			})
		}
	}
}

type failingReader struct{ remaining string }

func (r *failingReader) Read(p []byte) (int, error) {
	if r.remaining == "" {
		return 0, errors.New("interrupted")
	}
	n := copy(p, r.remaining)
	r.remaining = r.remaining[n:]
	return n, nil
}

// A copy that fails partway must leave neither a truncated transcript (which
// the next run would treat as already migrated) nor its staging file.
func TestCopyFileAtomicallyLeavesNoPartialTranscript(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dst := filepath.Join(dir, "session.jsonl")
	if err := copyFileAtomically(dst, &failingReader{remaining: "{\"partial\":"}); err == nil {
		t.Fatal("interrupted copy reported success")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("interrupted copy left files: %v, %v", entries, err)
	}
	if err := copyFileAtomically(dst, strings.NewReader("complete\n")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dst)
	if err != nil || string(data) != "complete\n" {
		t.Fatalf("transcript = %q, %v", data, err)
	}
	if info, err := os.Stat(dst); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("transcript is readable by others: %v, %v", info, err)
	}
}

func TestGateNativeQoderResumeAcrossLocalWorktrees(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name          string
		provider      string
		builtin       bool
		worktree      *execenv.LocalWorktree
		transcript    bool
		noPriorDir    bool
		sameWorkdir   bool
		blockedTarget bool
		wantResume    bool
	}{
		{name: "Qoder continued worktree", provider: "qoder", builtin: true, worktree: &execenv.LocalWorktree{Continued: true}, transcript: true, wantResume: true},
		{name: "blocked target directory", provider: "qoder", builtin: true, worktree: &execenv.LocalWorktree{Continued: true}, transcript: true, blockedTarget: true},
		{name: "missing transcript", provider: "qoder", builtin: true, worktree: &execenv.LocalWorktree{Continued: true}},
		{name: "Qoder CN continued worktree", provider: "qoderclicn", builtin: true, worktree: &execenv.LocalWorktree{Continued: true}, transcript: true},
		{name: "new branch", provider: "qoder", builtin: true, worktree: &execenv.LocalWorktree{}, transcript: true},
		{name: "no prior directory", provider: "qoder", builtin: true, worktree: &execenv.LocalWorktree{Continued: true}, noPriorDir: true},
		{name: "other execution mode", provider: "qoder", builtin: true},
		{name: "custom profile", provider: "qoder", worktree: &execenv.LocalWorktree{Continued: true}, transcript: true},
		{name: "custom profile same directory", provider: "qoder", sameWorkdir: true, wantResume: true},
		{name: "other provider", provider: "cursor", builtin: true, worktree: &execenv.LocalWorktree{Continued: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			workDir, configDir := t.TempDir(), t.TempDir()
			// Finalize removes a completed run's worktree before the next run.
			priorDir := filepath.Join(t.TempDir(), "removed-worktree")
			if tt.sameWorkdir {
				priorDir = workDir
			}
			if tt.noPriorDir {
				priorDir = ""
			}

			const sessionID = "7302e688-7af4-447f-a3a7-06ac8be73d7e"
			if tt.transcript {
				from := filepath.Join(configDir, "projects", encodeTranscriptCwd(priorDir))
				if err := os.MkdirAll(from, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(from, sessionID+".jsonl"), []byte("{}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tt.blockedTarget {
				if err := os.WriteFile(filepath.Join(configDir, "projects", encodeTranscriptCwd(workDir)), []byte("not a directory"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			task := Task{PriorSessionID: sessionID, PriorWorkDir: priorDir}
			taskCtx := execenv.TaskContextForEnv{PriorSessionResumed: true}
			env := &execenv.Environment{WorkDir: workDir, LocalWorktree: tt.worktree}
			ready := false
			if store, ok := worktreeTranscriptStore(tt.provider, tt.builtin, map[string]string{"QODER_CONFIG_DIR": configDir}, nil); ok {
				ready = migrateWorktreeTranscript(store, env, task.PriorSessionID, env.WorkDir, task.PriorWorkDir, slog.Default())
			}
			got := gateResumeToReachableSession(&task, &taskCtx, tt.provider, workDir, true, false, false, ready, slog.Default())
			if got != tt.wantResume || (task.PriorSessionID == sessionID) != tt.wantResume ||
				taskCtx.PriorSessionResumed != tt.wantResume || task.PriorSessionResumeUnavailable == tt.wantResume {
				t.Fatalf("resume reachable=%v, session=%q, resumed=%v, unavailable=%v; want resume=%v",
					got, task.PriorSessionID, taskCtx.PriorSessionResumed, task.PriorSessionResumeUnavailable, tt.wantResume)
			}
			_, err := os.Stat(filepath.Join(configDir, "projects", encodeTranscriptCwd(workDir), sessionID+".jsonl"))
			if ready && err != nil || !ready && err == nil {
				t.Fatalf("transcript staged=%v, stat error=%v", ready, err)
			}
		})
	}
}
