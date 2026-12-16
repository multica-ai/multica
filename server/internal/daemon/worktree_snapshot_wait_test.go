package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	minWorktreeWaitTestBudget = 500 * time.Millisecond
	maxWorktreeWaitTestBudget = 8 * time.Second
)

func TestRunTask_WorktreeSnapshotWaitDoesNotHitPrepareTimeout(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	fakeBin := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
IFS= read -r _
printf '%s\n' '{"type":"system","session_id":"session-wt-wait"}'
printf '%s\n' '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"session-wt-wait","result":"done"}'
`))

	for budget := minWorktreeWaitTestBudget; ; budget *= 2 {
		if runWorktreeSnapshotWaitPastDeadlineAttempt(t, fakeBin, budget) {
			return
		}
		if budget >= maxWorktreeWaitTestBudget {
			t.Fatalf("worktree task never completed a parked wait within a %s prepare budget", budget)
		}
	}
}

// runWorktreeSnapshotWaitPastDeadlineAttempt returns false when the prepare
// budget was too small for this machine (either before the task parked or
// during the fresh prepare window after it resumed) so the caller can retry
// with a larger budget. Each attempt uses its own repository because a
// timed-out resume can leave worktree state behind in the user's repo.
func runWorktreeSnapshotWaitPastDeadlineAttempt(t *testing.T, fakeBin string, budget time.Duration) bool {
	t.Helper()

	repo := createDaemonTestRepo(t)
	realRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}

	const leaseRefresh = 25 * time.Millisecond
	waiting := make(chan struct{})
	leaseTick := make(chan struct{}, 1)
	var waitOnce sync.Once
	var leaseExtensions atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/wait-local-directory"):
			waitOnce.Do(func() { close(waiting) })
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/prepare-lease"):
			leaseExtensions.Add(1)
			select {
			case leaseTick <- struct{}{}:
			default:
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &Daemon{
		client:              NewClient(srv.URL),
		logger:              logger,
		localPathLocks:      NewLocalPathLocker(),
		workspaces:          make(map[string]*workspaceState),
		activeEnvRoots:      make(map[string]int),
		taskPrepareTimeout:  budget,
		prepareLeaseRefresh: leaseRefresh,
		cancelPollInterval:  time.Hour,
		cfg: Config{
			DaemonID:       "daemon-wt-wait",
			WorkspacesRoot: t.TempDir(),
			AgentTimeout:   5 * time.Second,
			ServerBaseURL:  srv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeBin}},
		},
	}

	releaseInPlace, err := d.localPathLocks.Acquire(context.Background(), realRepo, "in-place-holder", nil)
	if err != nil {
		t.Fatal(err)
	}
	var releaseOnce sync.Once
	releaseHolder := func() { releaseOnce.Do(releaseInPlace) }
	defer releaseHolder()

	ref, err := json.Marshal(localDirectoryRef{
		LocalPath:     repo,
		DaemonID:      d.cfg.DaemonID,
		ExecutionMode: localDirectoryModeWorktree,
	})
	if err != nil {
		t.Fatal(err)
	}
	task := Task{
		ID:              "task-wt-wait",
		WorkspaceID:     "ws-wt-wait",
		IssueID:         "issue-wt-wait",
		IssueIdentifier: "MUL-12129",
		RuntimeID:       "runtime-wt-wait",
		AgentID:         "agent-wt-wait",
		AuthToken:       "mat_wt_wait_test",
		Agent:           &AgentData{ID: "agent-wt-wait", Name: "wt-agent"},
		ProjectResources: []ProjectResourceData{{
			ID:           "repo-wt-wait",
			ResourceType: localDirectoryResourceType,
			ResourceRef:  ref,
		}},
	}

	// Provision two slots and hold the second slot so we can verify that the
	// parked task releases its original slot, waits for capacity when the
	// directory unlocks, and resumes on a different reacquired slot.
	slots := newTaskSlotSemaphore(2)
	initialSlot := <-slots
	replacementSlot := <-slots
	slotLease := newTaskSlotLease(slots, initialSlot, nil)

	type runOutcome struct {
		res TaskResult
		err error
	}
	done := make(chan runOutcome, 1)
	startedAt := time.Now()
	go func() {
		ctx := withTaskSlotLease(context.Background(), slotLease)
		res, runErr := d.runTask(ctx, task, "claude", slotLease.index, logger)
		// Return the slot before signalling done so the receiver's slot-count
		// assertions happen after the release (send/receive is the sync point).
		slotLease.release()
		done <- runOutcome{res: res, err: runErr}
	}()

	select {
	case <-waiting:
	case out := <-done:
		if errors.Is(out.err, errTaskPrepareTimeout) {
			return false
		}
		t.Fatalf("worktree task exited before waiting_local_directory: res=%+v err=%v", out.res, out.err)
	case <-time.After(budget + 3*time.Second):
		t.Fatal("worktree task did not park in waiting_local_directory")
	}

	// Parked worktree task must release its execution slot so sibling work can run.
	var releasedSlot int
	select {
	case releasedSlot = <-slots:
	case <-time.After(2 * time.Second):
		t.Fatal("parked worktree task did not release its execution slot")
	}
	if releasedSlot != initialSlot {
		t.Fatalf("released slot = %d, want %d", releasedSlot, initialSlot)
	}

	// Hold the in_place lock past the original taskPrepareTimeout deadline.
	if rem := time.Until(startedAt.Add(budget + 2*leaseRefresh)); rem > 0 {
		time.Sleep(rem)
	}

	// Drain any pre-deadline lease tick, then assert that the lease continues
	// renewing after the original prepare deadline has passed.
	leasesAfterDeadlineStart := leaseExtensions.Load()
	select {
	case <-leaseTick:
	default:
	}
	deadlineWait := time.NewTimer(2 * time.Second)
	defer deadlineWait.Stop()
	for leaseExtensions.Load() <= leasesAfterDeadlineStart {
		select {
		case <-leaseTick:
		case out := <-done:
			t.Fatalf("worktree task exited while parked past prepare deadline: res=%+v err=%v", out.res, out.err)
		case <-deadlineWait.C:
			t.Fatalf("prepare lease stopped renewing after original prepare deadline (%s); total renewals=%d",
				budget, leaseExtensions.Load())
		}
	}

	select {
	case out := <-done:
		t.Fatalf("worktree task exited early while parked behind in_place holder: res=%+v err=%v", out.res, out.err)
	default:
	}

	// Release the in_place holder while no execution slot is free, then return
	// only replacementSlot so the task must resume on that reacquired slot.
	releaseHolder()
	slots <- replacementSlot

	select {
	case out := <-done:
		if errors.Is(out.err, errTaskPrepareTimeout) {
			// The fresh prepare budget after resuming was too small under
			// load; the parked wait itself already behaved correctly.
			return false
		}
		if out.err != nil {
			t.Fatalf("worktree task failed after in_place holder released: %v (isTimeout=%v)", out.err, errors.Is(out.err, errTaskPrepareTimeout))
		}
		if out.res.Status != "completed" {
			t.Fatalf("worktree task status = %q, want completed", out.res.Status)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("worktree task did not complete after in_place holder released")
	}

	if slotLease.index != replacementSlot {
		t.Fatalf("resumed slot index = %d, want reacquired slot %d", slotLease.index, replacementSlot)
	}
	if got := d.resourceWaitTasks.Load(); got != 0 {
		t.Fatalf("resourceWaitTasks = %d, want 0", got)
	}
	// replacementSlot was returned by slotLease.release(); we still hold releasedSlot.
	if got := len(slots); got != 1 {
		t.Fatalf("free slots after completion = %d, want 1", got)
	}
	if got := <-slots; got != replacementSlot {
		t.Fatalf("returned slot = %d, want %d", got, replacementSlot)
	}
	slots <- releasedSlot
	slots <- replacementSlot
	return true
}

func TestRunTask_WorktreeSnapshotWaitCancelledDoesNotReportPrepareTimeout(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	repo := createDaemonTestRepo(t)
	realRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	fakeBin := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeBin, []byte("#!/bin/sh\nexit 0\n"))

	for budget := minWorktreeWaitTestBudget; ; budget *= 2 {
		if runWorktreeSnapshotWaitCancelAttempt(t, repo, realRepo, fakeBin, budget) {
			return
		}
		if budget >= maxWorktreeWaitTestBudget {
			t.Fatalf("worktree task never reached waiting_local_directory even with %s prepare budget", budget)
		}
	}
}

func runWorktreeSnapshotWaitCancelAttempt(t *testing.T, repo, realRepo, fakeBin string, budget time.Duration) bool {
	t.Helper()

	const leaseRefresh = 25 * time.Millisecond
	waiting := make(chan struct{})
	leaseTick := make(chan struct{}, 1)
	var waitOnce sync.Once
	var leaseExtensions atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/wait-local-directory"):
			waitOnce.Do(func() { close(waiting) })
		case strings.HasSuffix(r.URL.Path, "/prepare-lease"):
			leaseExtensions.Add(1)
			select {
			case leaseTick <- struct{}{}:
			default:
			}
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &Daemon{
		client:              NewClient(srv.URL),
		logger:              logger,
		localPathLocks:      NewLocalPathLocker(),
		workspaces:          make(map[string]*workspaceState),
		activeEnvRoots:      make(map[string]int),
		taskPrepareTimeout:  budget,
		prepareLeaseRefresh: leaseRefresh,
		cancelPollInterval:  time.Hour,
		cfg: Config{
			DaemonID:       "daemon-wt-cancel",
			WorkspacesRoot: t.TempDir(),
			AgentTimeout:   5 * time.Second,
			ServerBaseURL:  srv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeBin}},
		},
	}

	releaseInPlace, err := d.localPathLocks.Acquire(context.Background(), realRepo, "in-place-holder", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseInPlace()

	ref, err := json.Marshal(localDirectoryRef{
		LocalPath:     repo,
		DaemonID:      d.cfg.DaemonID,
		ExecutionMode: localDirectoryModeWorktree,
	})
	if err != nil {
		t.Fatal(err)
	}
	task := Task{
		ID:              "task-wt-cancel",
		WorkspaceID:     "ws-wt-cancel",
		IssueID:         "issue-wt-cancel",
		IssueIdentifier: "MUL-12129",
		RuntimeID:       "runtime-wt-cancel",
		AgentID:         "agent-wt-cancel",
		AuthToken:       "mat_wt_cancel_test",
		Agent:           &AgentData{ID: "agent-wt-cancel", Name: "wt-agent"},
		ProjectResources: []ProjectResourceData{{
			ID:           "repo-wt-cancel",
			ResourceType: localDirectoryResourceType,
			ResourceRef:  ref,
		}},
	}

	slots := newTaskSlotSemaphore(1)
	slotLease := newTaskSlotLease(slots, <-slots, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	startedAt := time.Now()
	go func() {
		_, runErr := d.runTask(withTaskSlotLease(ctx, slotLease), task, "claude", slotLease.index, logger)
		// Return the slot before signalling done; see the past-deadline test.
		slotLease.release()
		done <- runErr
	}()

	// Wait deterministically until the task has enqueued on the path lock and
	// reported waiting_local_directory before advancing past the deadline.
	select {
	case <-waiting:
	case runErr := <-done:
		if errors.Is(runErr, errTaskPrepareTimeout) {
			return false
		}
		t.Fatalf("worktree task exited before waiting_local_directory: %v", runErr)
	case <-time.After(budget + 3*time.Second):
		t.Fatal("worktree task did not park in waiting_local_directory")
	}

	// Confirm the parked task released its slot while enqueued on the lock.
	select {
	case releasedSlot := <-slots:
		slots <- releasedSlot
	case <-time.After(2 * time.Second):
		t.Fatal("parked worktree task did not release its execution slot")
	}

	// Advance past the original taskPrepareTimeout and confirm lease renewal
	// continues while parked, then cancel.
	if rem := time.Until(startedAt.Add(budget + 2*leaseRefresh)); rem > 0 {
		time.Sleep(rem)
	}
	leasesAtDeadline := leaseExtensions.Load()
	select {
	case <-leaseTick:
	default:
	}
	deadlineWait := time.NewTimer(2 * time.Second)
	defer deadlineWait.Stop()
	for leaseExtensions.Load() <= leasesAtDeadline {
		select {
		case <-leaseTick:
		case runErr := <-done:
			t.Fatalf("worktree task exited before cancel: %v", runErr)
		case <-deadlineWait.C:
			t.Fatalf("prepare lease stopped renewing after original prepare deadline (%s)", budget)
		}
	}

	cancel()

	select {
	case runErr := <-done:
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("runTask error = %v, want context.Canceled", runErr)
		}
		if errors.Is(runErr, errTaskPrepareTimeout) {
			t.Fatalf("cancelled parked worktree wait must not report errTaskPrepareTimeout: %v", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worktree task did not exit after cancellation")
	}

	if got := d.resourceWaitTasks.Load(); got != 0 {
		t.Fatalf("resourceWaitTasks = %d, want 0", got)
	}
	if got := len(slots); got != 1 {
		t.Fatalf("free slots after cancel = %d, want 1", got)
	}
	return true
}

func TestHandleTask_WorktreeSnapshotWaitServerCancelUsesSinglePoller(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	repo := createDaemonTestRepo(t)
	realRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	fakeBin := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeBin, []byte("#!/bin/sh\nexit 0\n"))

	waiting := make(chan struct{})
	var waitOnce sync.Once
	var cancelledOnServer atomic.Bool
	var failCalls atomic.Int32
	var cancelAckCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/wait-local-directory"):
			waitOnce.Do(func() { close(waiting) })
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/status"):
			status := "waiting_local_directory"
			if cancelledOnServer.Load() {
				status = "cancelled"
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"status": status})
		case strings.HasSuffix(r.URL.Path, "/cancel-ack"):
			cancelAckCalls.Add(1)
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/fail"):
			failCalls.Add(1)
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(Config{
		DaemonID:       "daemon-wt-server-cancel",
		WorkspacesRoot: t.TempDir(),
		AgentTimeout:   5 * time.Second,
		ServerBaseURL:  srv.URL,
		Agents:         map[string]AgentEntry{"claude": {Path: fakeBin}},
	}, logger)
	d.runtimeIndex["runtime-wt-server-cancel"] = Runtime{ID: "runtime-wt-server-cancel", Provider: "claude"}
	d.taskPrepareTimeout = 5 * time.Second
	d.prepareLeaseRefresh = 25 * time.Millisecond
	d.cancelPollInterval = 25 * time.Millisecond

	releaseInPlace, err := d.localPathLocks.Acquire(context.Background(), realRepo, "in-place-holder", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseInPlace()

	ref, err := json.Marshal(localDirectoryRef{
		LocalPath:     repo,
		DaemonID:      d.cfg.DaemonID,
		ExecutionMode: localDirectoryModeWorktree,
	})
	if err != nil {
		t.Fatal(err)
	}
	task := Task{
		ID:              "task-wt-server-cancel",
		WorkspaceID:     "ws-wt-server-cancel",
		IssueID:         "issue-wt-server-cancel",
		IssueIdentifier: "MUL-12129",
		RuntimeID:       "runtime-wt-server-cancel",
		AgentID:         "agent-wt-server-cancel",
		AuthToken:       "mat_wt_server_cancel_test",
		Agent:           &AgentData{ID: "agent-wt-server-cancel", Name: "wt-agent"},
		ProjectResources: []ProjectResourceData{{
			ID:           "repo-wt-server-cancel",
			ResourceType: localDirectoryResourceType,
			ResourceRef:  ref,
		}},
	}

	slots := newTaskSlotSemaphore(1)
	slotLease := newTaskSlotLease(slots, <-slots, nil)

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.handleTask(context.Background(), task, slotLease)
	}()

	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("worktree task did not park in waiting_local_directory")
	}

	cancelledOnServer.Store(true)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handleTask did not abort parked worktree wait after server cancellation")
	}

	if got := failCalls.Load(); got != 0 {
		t.Fatalf("FailTask calls = %d, want 0 (spurious failure reported on cancel)", got)
	}
	if got := cancelAckCalls.Load(); got != 1 {
		t.Fatalf("AckTaskCancelled calls = %d, want 1", got)
	}
	if got := d.resourceWaitTasks.Load(); got != 0 {
		t.Fatalf("resourceWaitTasks = %d, want 0", got)
	}
	if got := len(slots); got != 1 {
		t.Fatalf("free slots after server cancel = %d, want 1", got)
	}
}
