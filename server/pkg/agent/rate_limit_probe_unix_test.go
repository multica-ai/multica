//go:build !windows

package agent

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestHelperDetachedStderrProcess(t *testing.T) {
	switch os.Getenv("MULTICA_TEST_CODEX_DETACHED_ROLE") {
	case "leader":
		// Spawn a detached grandchild (new session via Setsid) that inherits ONLY
		// stderr and sleeps 1.5s, then block waiting until killed by timeout.
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		grand := exec.Command(exe, "-test.run=^TestHelperDetachedStderrProcess$")
		grand.Env = append(os.Environ(), "MULTICA_TEST_CODEX_DETACHED_ROLE=grandchild")
		grand.Stdin = nil
		grand.Stdout = nil
		grand.Stderr = os.Stderr
		grand.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := grand.Start(); err != nil {
			os.Exit(3)
		}
		time.Sleep(10 * time.Second)
		os.Exit(0)
	case "grandchild":
		time.Sleep(1500 * time.Millisecond)
		os.Exit(0)
	default:
		return
	}
}

func TestProbeCodexTimeout_DetachedHelperInheritingStderr(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("MULTICA_TEST_CODEX_DETACHED_ROLE", "leader")

	// With proc.Stderr = nil (os.DevNull), a detached grandchild inheriting stderr
	// must NOT block proc.Wait() past the 200ms probe timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = probeCodexRateLimits(ctx, Command{
		Path:   exe,
		Prefix: []string{"-test.run=^TestHelperDetachedStderrProcess$", "--"},
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed > 800*time.Millisecond {
		t.Fatalf("probeCodexRateLimits took %v on 200ms timeout (detached helper held stderr open)", elapsed)
	}
}
