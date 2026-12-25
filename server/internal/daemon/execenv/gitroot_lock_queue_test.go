package execenv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a bytes.Buffer safe to log into from several goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func setGitRootLockTimings(t *testing.T, wait, maxWait, check time.Duration) {
	t.Helper()
	origWait, origMax, origCheck := gitRootLockWait, gitRootLockMaxWait, gitRootHolderCheckEvery
	gitRootLockWait, gitRootLockMaxWait, gitRootHolderCheckEvery = wait, maxWait, check
	t.Cleanup(func() {
		gitRootLockWait, gitRootLockMaxWait, gitRootHolderCheckEvery = origWait, origMax, origCheck
	})
}

// holdGitRootLock takes repo's lock through a second open file description,
// which is excluded exactly like another process, and returns its lock path.
func holdGitRootLock(t *testing.T, repo string) (lockPath string, release func()) {
	t.Helper()
	path, err := gitRootLockPath(repo)
	if err != nil {
		t.Fatalf("gitRootLockPath: %v", err)
	}
	f, err := openLockFile(path)
	if err != nil {
		t.Fatalf("open lock file: %v", err)
	}
	if ok, err := lockFileExclusiveNonBlocking(f); !ok || err != nil {
		f.Close()
		t.Fatalf("hold the repository lock: ok=%v err=%v", ok, err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			_ = unlockFile(f)
			f.Close()
		})
	}
	t.Cleanup(release)
	return path, release
}

func writeGitRootHolderRecord(t *testing.T, lockPath string, h gitRootHolder) {
	t.Helper()
	data, err := json.Marshal(h)
	if err != nil {
		t.Fatalf("marshal holder: %v", err)
	}
	if err := os.WriteFile(gitRootHolderPath(lockPath), data, 0o644); err != nil {
		t.Fatalf("write holder record: %v", err)
	}
}

// A timeout names the task that kept the lock, so the failure points at the
// sibling to look at instead of only at the lock file.
func TestGitRootLockTimeoutNamesTheHolder(t *testing.T) {
	setGitRootLockTimings(t, 300*time.Millisecond, time.Minute, 20*time.Millisecond)
	repo := newTestRepo(t)
	startLockHolderAs(t, repo, "task-wedged")

	lease, err := lockGitRoot(repo, gitSection{TaskID: "task-waiting", Op: "finalize"}, worktreeTestLogger())
	lease.unlock()
	if !errors.Is(err, errGitRootLockBusy) {
		t.Fatalf("lockGitRoot error = %v, want errGitRootLockBusy", err)
	}
	if !strings.Contains(err.Error(), "task task-wedged (test, pid ") {
		t.Fatalf("timeout does not name the holder: %v", err)
	}
}

// A waiter behind a queue that keeps moving must not time out: each holder
// that finishes restarts the bound, so only one wedged holder fails it.
func TestGitRootLockWaitRestartsWhenTheHolderChanges(t *testing.T) {
	const hold = 550 * time.Millisecond
	setGitRootLockTimings(t, time.Second, time.Minute, 20*time.Millisecond)
	repo := newTestRepo(t)
	lockPath, release := holdGitRootLock(t, repo)

	base := time.Now()
	writeGitRootHolderRecord(t, lockPath, gitRootHolder{TaskID: "sibling-1", Op: "finalize", PID: 1, Since: base})
	go func() {
		// Four holders of 550ms each: 2.2s in all, more than twice the bound,
		// while each stays far enough below it for a loaded CI machine.
		for i, id := range []string{"sibling-2", "sibling-3", "sibling-4"} {
			time.Sleep(hold)
			data, _ := json.Marshal(gitRootHolder{TaskID: id, Op: "prepare", PID: 2 + i, Since: time.Now()})
			_ = os.WriteFile(gitRootHolderPath(lockPath), data, 0o644)
		}
		time.Sleep(hold)
		release()
	}()

	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	lease, err := lockGitRoot(repo, gitSection{TaskID: "task-waiting", Op: "finalize"}, logger)
	lease.unlock()
	if err != nil {
		t.Fatalf("lockGitRoot behind a moving queue: %v", err)
	}
	if waited := time.Since(base); waited < 4*hold {
		t.Fatalf("acquired after %s; the holders should have kept it for about %s", waited, 4*hold)
	}
	out := logs.String()
	for _, want := range []string{"holder_task=sibling-1", "holder_task=sibling-4", "holders_seen=4"} {
		if !strings.Contains(out, want) {
			t.Errorf("log missing %q:\n%s", want, out)
		}
	}
}

// However often the holder changes, the total wait stays bounded, so a waiter
// that keeps losing the race to newcomers gives its slot back.
func TestGitRootLockMaxWaitBoundsAMovingQueue(t *testing.T) {
	setGitRootLockTimings(t, 300*time.Millisecond, 700*time.Millisecond, 20*time.Millisecond)
	repo := newTestRepo(t)
	lockPath, _ := holdGitRootLock(t, repo)

	stop := make(chan struct{})
	done := make(chan struct{})
	defer func() {
		close(stop)
		<-done // Finish the last holder write before TempDir removes the repo.
	}()
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			data, _ := json.Marshal(gitRootHolder{TaskID: "sibling", Op: "prepare", PID: i + 1, Since: time.Now()})
			_ = os.WriteFile(gitRootHolderPath(lockPath), data, 0o644)
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()

	start := time.Now()
	lease, err := lockGitRoot(repo, gitSection{Op: "finalize"}, worktreeTestLogger())
	lease.unlock()
	if !errors.Is(err, errGitRootLockBusy) {
		t.Fatalf("lockGitRoot error = %v, want errGitRootLockBusy", err)
	}
	if waited := time.Since(start); waited < 700*time.Millisecond || waited > 5*time.Second {
		t.Fatalf("gave up after %s, want about gitRootLockMaxWait (700ms)", waited)
	}
}

// waitForLog blocks until logs contains want, so a test can act once a waiter
// is known to have reached a given point.
func waitForLog(logs *syncBuffer, want string, within time.Duration) bool {
	for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if strings.Contains(logs.String(), want) {
			return true
		}
	}
	return false
}

// A holder that writes no record (an older daemon) can take the lock after one
// that did. The timeout must not blame the task that already finished.
func TestGitRootLockTimeoutDoesNotNameAFinishedHolder(t *testing.T) {
	setGitRootLockTimings(t, 400*time.Millisecond, time.Minute, 20*time.Millisecond)
	repo := newTestRepo(t)
	lockPath, _ := holdGitRootLock(t, repo)
	writeGitRootHolderRecord(t, lockPath, gitRootHolder{TaskID: "task-finished", Op: "finalize", PID: 1, Since: time.Now()})

	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	removed := make(chan bool, 1)
	go func() {
		seen := waitForLog(logs, "holder_task=task-finished", 10*time.Second)
		removed <- seen && os.Remove(gitRootHolderPath(lockPath)) == nil
	}()

	lease, err := lockGitRoot(repo, gitSection{TaskID: "task-waiting", Op: "prepare"}, logger)
	lease.unlock()
	if !<-removed {
		t.Fatalf("the waiter never saw the first holder:\n%s", logs.String())
	}
	if !errors.Is(err, errGitRootLockBusy) {
		t.Fatalf("lockGitRoot error = %v, want errGitRootLockBusy", err)
	}
	if strings.Contains(err.Error(), "task-finished") {
		t.Fatalf("timeout names a task that no longer holds the lock: %v", err)
	}
}

// A crashed holder leaves its record behind. An unchanging record must not
// restart the bound, so a holder without one still times out after a single
// gitRootLockWait.
func TestGitRootLockStaleHolderRecordDoesNotExtendTheWait(t *testing.T) {
	setGitRootLockTimings(t, 300*time.Millisecond, time.Minute, 20*time.Millisecond)
	repo := newTestRepo(t)
	lockPath, _ := holdGitRootLock(t, repo)
	writeGitRootHolderRecord(t, lockPath, gitRootHolder{TaskID: "task-crashed", Op: "prepare", PID: 1, Since: time.Now().Add(-time.Hour)})

	start := time.Now()
	lease, err := lockGitRoot(repo, gitSection{TaskID: "task-waiting", Op: "finalize"}, worktreeTestLogger())
	lease.unlock()
	if !errors.Is(err, errGitRootLockBusy) {
		t.Fatalf("lockGitRoot error = %v, want errGitRootLockBusy", err)
	}
	if waited := time.Since(start); waited < 300*time.Millisecond || waited > 5*time.Second {
		t.Fatalf("gave up after %s, want about gitRootLockWait (300ms)", waited)
	}
}

// The holder can change after the last periodic check and before the bound
// expires. That still counts as the queue moving.
func TestGitRootLockSeesAHolderChangeRightBeforeTheDeadline(t *testing.T) {
	// A check interval longer than the test leaves only the first read and the
	// one at the deadline.
	setGitRootLockTimings(t, time.Second, time.Minute, time.Minute)
	repo := newTestRepo(t)
	lockPath, release := holdGitRootLock(t, repo)
	writeGitRootHolderRecord(t, lockPath, gitRootHolder{TaskID: "sibling-1", Op: "finalize", PID: 1, Since: time.Now()})
	second, err := json.Marshal(gitRootHolder{TaskID: "sibling-2", Op: "finalize", PID: 2, Since: time.Now()})
	if err != nil {
		t.Fatalf("marshal holder: %v", err)
	}

	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	go func() {
		waitForLog(logs, "holder_task=sibling-1", 10*time.Second)
		_ = os.WriteFile(gitRootHolderPath(lockPath), second, 0o644)
		time.Sleep(1400 * time.Millisecond)
		release()
	}()

	lease, err := lockGitRoot(repo, gitSection{TaskID: "task-waiting", Op: "finalize"}, logger)
	lease.unlock()
	if err != nil {
		t.Fatalf("lockGitRoot after the holder changed: %v", err)
	}
	if !strings.Contains(logs.String(), "holders_seen=2") {
		t.Fatalf("the waiter missed the second holder:\n%s", logs.String())
	}
}

// The holder record exists exactly while the lock is held, and the release
// logs the hold time with the per-step breakdown.
func TestGitRootLeaseRecordsTheHolderAndItsPhases(t *testing.T) {
	setGitRootLockTimings(t, time.Minute, time.Minute, 20*time.Millisecond)
	repo := newTestRepo(t)
	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	lease, err := lockGitRoot(repo, gitSection{TaskID: "task-1", Op: "prepare"}, logger)
	if err != nil {
		t.Fatalf("lockGitRoot: %v", err)
	}
	lockPath, err := gitRootLockPath(repo)
	if err != nil {
		t.Fatalf("gitRootLockPath: %v", err)
	}
	holder, ok := readGitRootHolder(lockPath)
	if !ok || holder.TaskID != "task-1" || holder.Op != "prepare" || holder.PID != os.Getpid() {
		t.Fatalf("holder record = %+v (ok=%v), want task-1/prepare/pid %d", holder, ok, os.Getpid())
	}

	lease.mark("snapshot")
	lease.mark("worktree_add")
	lease.unlock()

	if _, ok := readGitRootHolder(lockPath); ok {
		t.Fatal("holder record outlived the lock")
	}
	out := logs.String()
	if !strings.Contains(out, "released the repository's git section") ||
		!strings.Contains(out, "op=prepare") ||
		!strings.Contains(out, `phases="snapshot=`) ||
		!strings.Contains(out, " worktree_add=") {
		t.Fatalf("release log missing hold details:\n%s", out)
	}
}

// helperStderr replays the helper's log records into the parent's logger and
// keeps everything else as the failure detail.
func TestHelperStderrForwardsLogRecordsAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	var helperOut bytes.Buffer
	NewPreparationHelperLogger(&helperOut).Info("execenv: waiting for another task's git section on this repository",
		"holder_task", "task-sibling", "waited", 1500*time.Millisecond)
	record := helperOut.Bytes()

	logs := &syncBuffer{}
	h := &helperStderr{logger: slog.New(slog.NewTextHandler(logs, nil)).With("task", "task-parent")}
	// Split mid-record: stderr arrives in arbitrary chunks.
	_, _ = h.Write(record[:10])
	_, _ = h.Write(record[10:])
	_, _ = h.Write([]byte("panic: boom\n{not json"))
	h.flush()

	out := logs.String()
	for _, want := range []string{
		"level=INFO",
		"waiting for another task's git section",
		"task=task-parent",
		"holder_task=task-sibling",
		"waited=1.5s",
		"source=preparation_helper",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("forwarded log missing %q:\n%s", want, out)
		}
	}
	if got := h.detail.String(); got != "panic: boom\n{not json\n" {
		t.Fatalf("detail = %q, want only the non-record lines", got)
	}
}

// Integers survive the replay exactly: a pid or byte count in scientific
// notation cannot be searched for.
func TestHelperStderrKeepsIntegersExact(t *testing.T) {
	t.Parallel()
	var helperOut bytes.Buffer
	NewPreparationHelperLogger(&helperOut).Info("numbers", "holder_pid", 1234567, "max_bytes", int64(2<<30))

	logs := &syncBuffer{}
	h := &helperStderr{logger: slog.New(slog.NewTextHandler(logs, nil))}
	_, _ = h.Write(helperOut.Bytes())
	for _, want := range []string{"holder_pid=1234567", "max_bytes=2147483648"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("forwarded log missing %q:\n%s", want, logs.String())
		}
	}
}

// A line that only starts with a log record is not one. Forwarding it would
// drop the rest, which can be the reason the helper failed.
func TestHelperStderrKeepsARecordWithTrailingText(t *testing.T) {
	t.Parallel()
	const line = `{"level":"INFO","msg":"ready"} panic: boom`
	logs := &syncBuffer{}
	h := &helperStderr{logger: slog.New(slog.NewTextHandler(logs, nil))}
	_, _ = h.Write([]byte(line + "\n"))
	if got := h.detail.String(); got != line+"\n" {
		t.Fatalf("detail = %q, want the whole line", got)
	}
	if logs.String() != "" {
		t.Fatalf("a partial record was forwarded:\n%s", logs.String())
	}
}

// End to end: a prepare waiting in its helper process for a sibling's git
// section shows up in the daemon's log while it waits, naming the sibling.
func TestIsolatedPrepareLogsItsWaitForTheGitSection(t *testing.T) {
	t.Parallel()
	repo := newTestRepo(t)
	release := startLockHolderAs(t, repo, "task-sibling")

	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	taskID := "bbbbbbbb-2222-4222-8222-bbbbbbbbbbb1"
	done := make(chan error, 1)
	go func() {
		_, err := PrepareIsolated(ctx, preparationHelperTestCommand(), PrepareParams{
			WorkspacesRoot: t.TempDir(),
			WorkspaceID:    "ws-wait-log",
			TaskID:         taskID,
			Provider:       "claude",
			AgentName:      "J",
			Task:           TaskContextForEnv{IssueID: "issue-wait-log"},
			LocalWorktree:  &LocalWorktreeParams{LocalPath: repo},
		}, logger)
		done <- err
	}()

	deadline := time.Now().Add(30 * time.Second)
	for !strings.Contains(logs.String(), "holder_task=task-sibling") {
		if time.Now().After(deadline) {
			t.Fatalf("the helper's wait never reached the parent log:\n%s", logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	release()
	if err := <-done; err != nil {
		t.Fatalf("PrepareIsolated: %v", err)
	}
	out := logs.String()
	for _, want := range []string{
		"waiting for another task's git section",
		"acquired the repository's git section after waiting",
		"source=preparation_helper",
		"released the repository's git section",
		"phases=",
		" baseline=",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("parent log missing %q:\n%s", want, out)
		}
	}
}
