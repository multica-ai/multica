//go:build linux || darwin

package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestPiCleanupDetachedTool(t *testing.T) {
	for _, provider := range []string{"pi", "omp"} {
		for _, mode := range []string{"graceful", "ignore", "exit"} {
			t.Run(provider+"/"+mode, func(t *testing.T) {
				t.Parallel()
				fake, dir, env := testutil.PiCleanupExecutable(t, mode)
				backend, err := ResolveBackend(provider, Config{ExecutablePath: fake, Env: env, Logger: slog.Default()})
				if err != nil {
					t.Fatal(err)
				}
				backend.(*piBackend).terminateGrace = 100 * time.Millisecond
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if err := os.WriteFile(filepath.Join(dir, "session.jsonl"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				session, err := backend.Execute(ctx, "test", ExecOptions{Cwd: dir, ResumeSessionID: filepath.Join(dir, "session.jsonl")})
				if err != nil {
					t.Fatal(err)
				}
				for msg := range session.Messages {
					if msg.Type == MessageToolUse {
						break
					}
				}
				// The fixture has already published its PID/PGID before cancel.
				data, err := os.ReadFile(filepath.Join(dir, "pids.json"))
				var pids []int
				if err != nil || json.Unmarshal(data, &pids) != nil || len(pids) != 2 {
					t.Fatalf("fixture pids=%q err=%v", data, err)
				}
				started := time.Now()
				if mode != "exit" {
					cancel()
				}
				result := waitPiResult(t, session, 4*time.Second)
				if result.Status == "cleanup_unconfirmed" {
					t.Fatalf("cleanup failed: %s", result.Error)
				}
				if time.Since(started) > 3*time.Second {
					t.Fatal("cleanup exceeded the bounded handoff")
				}
				for _, pid := range pids {
					waitProcessGone(t, pid)
				}
				before, err := os.ReadFile(filepath.Join(dir, "receipt"))
				if err != nil || len(before) == 0 {
					t.Fatalf("missing writer receipt: %v", err)
				}
				time.Sleep(100 * time.Millisecond)
				after, _ := os.ReadFile(filepath.Join(dir, "receipt"))
				if len(before) != len(after) {
					t.Fatalf("writes continued after Result: %d -> %d", len(before), len(after))
				}
				if mode == "graceful" {
					if _, err := os.Stat(filepath.Join(dir, "term")); err != nil {
						t.Fatal("Pi never received its graceful-cleanup signal")
					}
				}
			})
		}
	}
}

// A successful run ends everything it started, including a service detached
// into a session of its own (GH #8153): the run scope's marker proves it.
// `multica env start` is the supported way to keep a service running.
func TestPiCleanupSuccessfulRunStopsItsBackgroundService(t *testing.T) {
	for _, provider := range []string{"pi", "omp"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			fake, dir, env := testutil.PiCleanupExecutable(t, "success")
			backend, err := ResolveBackend(provider, Config{ExecutablePath: fake, Env: env, Logger: slog.Default()})
			if err != nil {
				t.Fatal(err)
			}
			backend.(*piBackend).terminateGrace = 100 * time.Millisecond
			sessionFile := filepath.Join(dir, "session.jsonl")
			if err := os.WriteFile(sessionFile, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			session, err := backend.Execute(context.Background(), "start a background service", ExecOptions{Cwd: dir, ResumeSessionID: sessionFile})
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				for range session.Messages {
				}
			}()
			result := waitPiResult(t, session, 4*time.Second+runScopeTermGrace)
			if result.Status != "completed" {
				t.Fatalf("successful run = %s: %s", result.Status, result.Error)
			}
			data, err := os.ReadFile(filepath.Join(dir, "pids.json"))
			if err != nil {
				t.Fatal(err)
			}
			var pids []int
			if err := json.Unmarshal(data, &pids); err != nil || len(pids) != 2 {
				t.Fatalf("pids.json = %s (%v), want the runtime and its service", data, err)
			}
			// The stop runs before Result is sent.
			waitRunScopeProcessesGone(t, pids[1:], 0)
		})
	}
}

func TestPiCleanupInProcessToolCancelIsConfirmed(t *testing.T) {
	for _, provider := range []string{"pi", "omp"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			fake, dir, env := testutil.PiCleanupExecutable(t, "inprocess")
			backend, err := ResolveBackend(provider, Config{ExecutablePath: fake, Env: env, Logger: slog.Default()})
			if err != nil {
				t.Fatal(err)
			}
			backend.(*piBackend).terminateGrace = 100 * time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if err := os.WriteFile(filepath.Join(dir, "session.jsonl"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			session, err := backend.Execute(ctx, "test", ExecOptions{Cwd: dir, ResumeSessionID: filepath.Join(dir, "session.jsonl")})
			if err != nil {
				t.Fatal(err)
			}
			for msg := range session.Messages {
				if msg.Type == MessageToolUse {
					break
				}
			}
			cancel()
			result := waitPiResult(t, session, 4*time.Second)
			if result.Status == "cleanup_unconfirmed" {
				t.Fatalf("in-process tool cancel reported unconfirmed cleanup: %s", result.Error)
			}
			if result.Status != "aborted" {
				t.Fatalf("status = %s: %s", result.Status, result.Error)
			}
		})
	}
}

func TestPiCleanupRuntimeExitBeforeToolOwnershipConfirmed(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	configureProcessGroup(cmd)
	if err := startOwnedProcessTree(cmd, slog.Default()); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()

	cleanup := newPiRunCleanup(cmd)
	closeNothing := func() {}
	defer cleanup.complete(closeNothing, closeNothing)
	cleanup.observe("tool_execution_start")

	// Wait for the runtime to exit without reaping it, as Execute does.
	select {
	case <-cleanup.exited:
	case <-time.After(3 * time.Second):
		t.Fatal("runtime exit was not observed")
	}
	if err := cleanup.finish(cmd, closeNothing, closeNothing, 0); err != nil {
		t.Fatalf("final cleanup checks failed: %v", err)
	}
	if err := cleanup.toolOwnershipError(); err == nil {
		t.Fatal("unfinished tool ownership was reported as confirmed after runtime exit")
	}
}

func TestProcessesExitedChecksBirthIdentity(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	info, err := readCursorUnixProcessInfo(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	live := ProcessIdentity{PID: info.pid, Start: info.start}
	if exited, err := ProcessesExited([]ProcessIdentity{live}); err != nil || exited {
		t.Fatalf("live process: exited=%v err=%v", exited, err)
	}
	// The same PID with another start time is a different process.
	reused := ProcessIdentity{PID: info.pid, Start: info.start + 1}
	if exited, err := ProcessesExited([]ProcessIdentity{reused}); err != nil || !exited {
		t.Fatalf("reused PID: exited=%v err=%v", exited, err)
	}
	if exited, err := ProcessesExited([]ProcessIdentity{{PID: info.pid}}); err == nil || exited {
		t.Fatalf("identity without start time: exited=%v err=%v", exited, err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if exited, err := ProcessesExited([]ProcessIdentity{live}); err != nil || !exited {
		t.Fatalf("reaped process: exited=%v err=%v", exited, err)
	}
}
