//go:build linux

package processtree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// denyGroupSignals makes every process-group signal fail with EPERM, as
// OpenShell's seccomp filter does, while signals to single pids still work.
// Tests using it must not call t.Parallel: it replaces a package variable.
func denyGroupSignals(t *testing.T) {
	t.Helper()
	original := killGroup
	killGroup = func(int, syscall.Signal) error { return syscall.EPERM }
	t.Cleanup(func() { killGroup = original })
}

func TestCombinedOutputSucceedsWhenGroupSignalsAreDenied(t *testing.T) {
	denyGroupSignals(t)

	// The leader exits 0 and leaves a descendant in its process group.
	out, err := CombinedOutput(context.Background(),
		exec.Command("sh", "-c", "sleep 30 >/dev/null 2>&1 & echo $!"), time.Second)
	if err != nil {
		t.Fatalf("CombinedOutput error = %v, want nil", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("parse descendant pid from %q: %v", out, err)
	}
	if !processGone(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("descendant %d survived a successful run", pid)
	}
}

func TestCombinedOutputCancelsTreeWhenGroupSignalsAreDenied(t *testing.T) {
	denyGroupSignals(t)

	dir := t.TempDir()
	marker := filepath.Join(dir, "descendant-survived")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := CombinedOutput(ctx,
		exec.Command("sh", "-c", `(sleep 0.5; echo leaked > "$1") & wait`, "sh", marker), 250*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CombinedOutput error = %v, want deadline exceeded", err)
	}

	time.Sleep(600 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("descendant survived process-tree cancellation, stat error = %v", err)
	}
}

func TestCombinedOutputStopsTreeIgnoringSIGTERMWhenGroupSignalsAreDenied(t *testing.T) {
	denyGroupSignals(t)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := CombinedOutput(ctx,
		exec.Command("sh", "-c", "trap '' TERM; sleep 30 & wait"), 250*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CombinedOutput error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("CombinedOutput took %s, want SIGKILL fallback after the graceful stop", elapsed)
	}
}

func TestStatProcessGroup(t *testing.T) {
	t.Parallel()

	got, ok := statProcessGroup([]byte("4242 (a) (b c) S 1 4240 4240 0 -1 4194560"))
	if !ok || got != 4240 {
		t.Fatalf("statProcessGroup = %d, %v; want 4240, true", got, ok)
	}
	if _, ok := statProcessGroup([]byte("4242 (truncated")); ok {
		t.Fatal("statProcessGroup accepted a stat line without a closing parenthesis")
	}
}

// processGone waits briefly for pid to be reaped or left as a zombie.
func processGone(pid int) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return true
		}
		if end := strings.LastIndexByte(string(stat), ')'); end >= 0 {
			if fields := strings.Fields(string(stat[end+1:])); len(fields) > 0 && fields[0] == "Z" {
				return true
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
