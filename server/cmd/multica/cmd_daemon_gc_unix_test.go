//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/daemon"
)

func TestStandaloneDaemonGC_ProtectsActiveLocalEnvironments(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MULTICA_SERVER_URL", "")
	root, cmd := t.TempDir(), &cobra.Command{}
	cmd.SetContext(t.Context())
	taskDir := seedCLIGCTaskDir(t, root, "ws-cli", "task1111")
	repoRoot, _ := filepath.EvalSymlinks(filepath.Join(taskDir, "workdir"))
	proc := exec.Command("sleep", "30")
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
	v1 := filepath.Join(root, ".environments", "v1")
	statePath, past := filepath.Join(v1, "env1", "state.json"), time.Now().Add(-time.Hour).Truncate(time.Second)
	body := fmt.Sprintf(`{"id":"env1","task_id":"task1111","issue_id":"iss-1","workspace_id":"ws-cli","name":"web","repo_root":%q,"pid":%d,"state":"running"}`, repoRoot, proc.Process.Pid)
	if os.MkdirAll(filepath.Dir(statePath), 0o700) != nil || os.WriteFile(statePath, []byte(body), 0o600) != nil || os.Chtimes(statePath, past, past) != nil {
		t.Fatal("seed state.json failed")
	}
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
	if os.RemoveAll(v1) != nil || os.WriteFile(v1, []byte("x"), 0o600) != nil || os.MkdirAll(filepath.Dir(artifact), 0o755) != nil || os.WriteFile(artifact, []byte("a"), 0o644) != nil {
		t.Fatal("seed fail-closed case failed")
	}
	_, err = runStandaloneDaemonGC(cmd, "", root, daemon.ManualGCOptions{ArtifactsOnly: true})
	if _, sErr := os.Stat(artifact); err == nil || sErr != nil {
		t.Fatalf("fail-closed: err=%v statErr=%v", err, sErr)
	}
}
