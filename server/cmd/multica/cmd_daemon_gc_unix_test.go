//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/daemon"
)

// isolateStandaloneGCTestEnv redirects external cleanup paths to test temp dirs
// and blocks daemon.LoadConfig from probing host agent CLIs.
func isolateStandaloneGCTestEnv(t *testing.T) string {
	t.Helper()
	sleepBin, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatalf("find sleep binary: %v", err)
	}
	for _, kv := range os.Environ() {
		if key, _, ok := strings.Cut(kv, "="); ok && ((strings.HasPrefix(key, "MULTICA_") && strings.HasSuffix(key, "_PATH")) || strings.HasPrefix(key, "MULTICA_GC_")) {
			t.Setenv(key, "")
		}
	}
	emptyPath := t.TempDir()
	redirectTestHome(t, t.TempDir())
	for _, key := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "MULTICA_AGENT_TEMP_BASE", "CURSOR_DATA_DIR"} {
		t.Setenv(key, t.TempDir())
	}
	for _, key := range []string{"MULTICA_TASK_CONFIG_ROOT", "MULTICA_SERVER_URL", "MULTICA_MUSEAPP_ENDPOINT", "SHELL"} {
		t.Setenv(key, "")
	}
	t.Setenv("PATH", emptyPath)
	missingBin := filepath.Join(emptyPath, "missing-agent")
	for _, key := range []string{"MULTICA_CODEX_PATH", "MULTICA_DSH_PATH", "MULTICA_ZCODE_PATH", "MULTICA_CODEARTS_PATH"} {
		t.Setenv(key, missingBin)
	}
	return sleepBin
}

func startTestProcessGroup(t *testing.T, sleepBin string) *exec.Cmd {
	t.Helper()
	proc := exec.Command(sleepBin, "30")
	proc.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if proc.ProcessState == nil {
			_ = syscall.Kill(-proc.Process.Pid, syscall.SIGKILL)
			_ = proc.Wait()
		}
	})
	return proc
}

func newStandaloneGCFixture(t *testing.T) (string, string, *cobra.Command) {
	t.Helper()
	root, cmd := t.TempDir(), &cobra.Command{}
	cmd.SetContext(t.Context())
	return root, seedCLIGCTaskDir(t, root, "ws-cli", "task1111"), cmd
}

func seedLiveLocalEnv(t *testing.T, root, taskDir string, pid int, mtime time.Time) (string, string) {
	t.Helper()
	repoRoot, err := filepath.EvalSymlinks(filepath.Join(taskDir, "workdir"))
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(root, ".environments", "v1", "env1", "state.json")
	body := fmt.Sprintf(`{"id":"env1","task_id":"task1111","issue_id":"iss-1","workspace_id":"ws-cli","name":"web","repo_root":%q,"pid":%d,"state":"running"}`, repoRoot, pid)
	if os.MkdirAll(filepath.Dir(statePath), 0o700) != nil || os.WriteFile(statePath, []byte(body), 0o600) != nil || os.Chtimes(statePath, mtime, mtime) != nil {
		t.Fatal("seed state.json failed")
	}
	return statePath, body
}

func TestStandaloneDaemonGC_ProtectsActiveLocalEnvironments(t *testing.T) {
	sleepBin := isolateStandaloneGCTestEnv(t)
	root, taskDir, cmd := newStandaloneGCFixture(t)
	proc, past := startTestProcessGroup(t, sleepBin), time.Now().Add(-time.Hour).Truncate(time.Second)
	statePath, body := seedLiveLocalEnv(t, root, taskDir, proc.Process.Pid, past)
	artifact := filepath.Join(taskDir, "workdir", "node_modules", "pkg.js")
	for _, opts := range []daemon.ManualGCOptions{{DryRun: true, ArtifactsOnly: true}, {ArtifactsOnly: true}, {MaxBytes: 1, HasMaxBytes: true}} {
		rep, err := runStandaloneDaemonGC(cmd, "", root, opts)
		if _, sErr := os.Stat(artifact); err != nil || sErr != nil || rep.TotalItems != 0 || rep.SkippedActive != 1 {
			t.Fatalf("%+v: err=%v statErr=%v items=%d skipped=%d", opts, err, sErr, rep.TotalItems, rep.SkippedActive)
		}
	}
	_ = syscall.Kill(-proc.Process.Pid, syscall.SIGKILL)
	_ = proc.Wait()
	rep, err := runStandaloneDaemonGC(cmd, "", root, daemon.ManualGCOptions{ArtifactsOnly: true})
	got, rErr := os.ReadFile(statePath)
	info, iErr := os.Stat(statePath)
	if _, sErr := os.Stat(filepath.Dir(artifact)); err != nil || !os.IsNotExist(sErr) || rep.TotalBytesReclaimed != 256 || rep.SkippedActive != 0 || rErr != nil || iErr != nil || string(got) != body || !info.ModTime().Equal(past) {
		t.Fatalf("after exit: err=%v stat=%v bytes=%d skipped=%d stateErr=%v/%v", err, sErr, rep.TotalBytesReclaimed, rep.SkippedActive, rErr, iErr)
	}
}

func TestStandaloneDaemonGC_FailsClosedOnBadLocalEnvState(t *testing.T) {
	sleepBin := isolateStandaloneGCTestEnv(t)
	proc := startTestProcessGroup(t, sleepBin)
	cases := []struct{ name, relPath, wantRel, body string }{
		{"non_dir_state_root", "", "", "x"},
		{"missing_state_json", "env1/output.log", "env1/state.json", "boot\n"},
		{"malformed_json", "env1/state.json", "env1/state.json", "{bad"},
		{"missing_repo_root", "env1/state.json", "env1/state.json", fmt.Sprintf(`{"id":"env1","pid":%d,"state":"running"}`, proc.Process.Pid)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, taskDir, cmd := newStandaloneGCFixture(t)
			v1 := filepath.Join(root, ".environments", "v1")
			target, wantPath := filepath.Join(v1, filepath.FromSlash(tc.relPath)), filepath.Join(v1, filepath.FromSlash(tc.wantRel))
			if os.MkdirAll(filepath.Dir(target), 0o700) != nil || os.WriteFile(target, []byte(tc.body), 0o600) != nil {
				t.Fatalf("seed %s failed", tc.name)
			}
			artifact := filepath.Join(taskDir, "workdir", "node_modules", "pkg.js")
			_, err := runStandaloneDaemonGC(cmd, "", root, daemon.ManualGCOptions{ArtifactsOnly: true})
			if _, sErr := os.Stat(artifact); err == nil || !strings.Contains(err.Error(), wantPath) || sErr != nil {
				t.Fatalf("%s: err=%v statErr=%v (want error containing %s and artifact preserved)", tc.name, err, sErr, wantPath)
			}
		})
	}
}

func TestStandaloneDaemonGC_ProtectsExpiredTaskDirPastTTL(t *testing.T) {
	sleepBin := isolateStandaloneGCTestEnv(t)
	root, taskDir, cmd := newStandaloneGCFixture(t)
	old := time.Now().Add(-daemon.DefaultGCOrphanTTL - time.Hour)
	if os.Remove(filepath.Join(taskDir, ".gc_meta.json")) != nil || os.Chtimes(taskDir, old, old) != nil {
		t.Fatal("expire task dir failed")
	}
	proc := startTestProcessGroup(t, sleepBin)
	seedLiveLocalEnv(t, root, taskDir, proc.Process.Pid, old)
	rep, err := runStandaloneDaemonGC(cmd, "", root, daemon.ManualGCOptions{})
	if _, sErr := os.Stat(filepath.Join(taskDir, "workdir", "node_modules", "pkg.js")); err != nil || sErr != nil || rep.TotalItems != 0 || rep.SkippedActive != 1 {
		t.Fatalf("while live: err=%v statErr=%v items=%d skipped=%d", err, sErr, rep.TotalItems, rep.SkippedActive)
	}
	_ = syscall.Kill(-proc.Process.Pid, syscall.SIGKILL)
	_ = proc.Wait()
	rep, err = runStandaloneDaemonGC(cmd, "", root, daemon.ManualGCOptions{})
	if _, sErr := os.Stat(taskDir); err != nil || !os.IsNotExist(sErr) || rep.TotalItems != 1 || rep.Items[0].Action != "remove_task_dir" || rep.SkippedActive != 0 {
		t.Fatalf("after exit: err=%v statErr=%v report=%+v", err, sErr, rep)
	}
}
