//go:build darwin || linux

package agent

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"syscall"
	"testing"
)

func TestClaudePooledCloseReapsChildAfterLeaderEOF(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pids")
	fake := filepath.Join(dir, "fake-claude")
	writeTestExecutable(t, fake, []byte(`#!/bin/sh
/bin/sleep 30 </dev/null >/dev/null 2>&1 &
child=$!
if ! printf '%s %s\n' "$$" "$child" > "$CLAUDE_PID_FILE"; then
  kill "$child"
  wait "$child"
  exit 1
fi
while IFS= read -r line; do :; done
exit 0
`))
	backend, err := New("claude", Config{
		ExecutablePath: fake,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Env:            map[string]string{"CLAUDE_PID_FILE": pidFile, "IS_SANDBOX": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	p, _, err := backend.(*claudeBackend).spawnClaudeProcess(ctx, fake, ExecOptions{Cwd: dir}, true, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	go p.readStdout()
	t.Cleanup(func() { p.Close() })
	pids := waitForPids(t, pidFile)
	if len(pids) != 2 || pids[0] != p.cmd.Process.Pid {
		t.Fatalf("unexpected fixture identities: %v", pids)
	}
	child := pids[1]
	t.Cleanup(func() {
		// The negative control deliberately leaves this bounded fixture alive.
		// Never signal a PID that has moved outside the fixture's group.
		if group, err := syscall.Getpgid(child); err == nil && group == pids[0] {
			_ = syscall.Kill(child, syscall.SIGKILL)
		}
		waitProcessGone(t, child)
	})
	if group, err := syscall.Getpgid(child); err != nil || group != pids[0] {
		t.Fatalf("fixture child is outside the owned group: %d %v", group, err)
	}
	if !p.Close() {
		t.Fatal("pooled process close failed")
	}
	if scanErr, exitErr := p.getErrors(); scanErr != nil || exitErr != nil {
		t.Fatalf("clean leader exit changed: %v %v", scanErr, exitErr)
	}
	waitProcessGone(t, pids[0])
	waitProcessGone(t, child)
}
