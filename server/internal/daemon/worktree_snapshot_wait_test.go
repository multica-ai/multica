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

func TestLocalPathLockerSharedConcurrentAndExclusiveBarrier(t *testing.T) {
	t.Parallel()
	locker := NewLocalPathLocker()
	const path = "/repo/shared"

	// Multiple shared holders (worktree snapshots) overlap concurrently.
	relS1, err := locker.AcquireShared(context.Background(), path, "wt-1", nil)
	if err != nil {
		t.Fatalf("first AcquireShared failed: %v", err)
	}
	if got := locker.Holder(path); got != "wt-1" {
		t.Fatalf("Holder = %q, want wt-1", got)
	}
	relS2, err := locker.AcquireShared(context.Background(), path, "wt-2", nil)
	if err != nil {
		t.Fatalf("second AcquireShared blocked behind first shared holder: %v", err)
	}

	// An exclusive waiter (in_place task) blocks until both shared holders release.
	exWaiting := make(chan string, 1)
	exAcquired := make(chan func(), 1)
	exCtx, exCancel := context.WithCancel(context.Background())
	defer exCancel()
	go func() {
		rel, acqErr := locker.Acquire(exCtx, path, "in-place-1", func(holder string) {
			exWaiting <- holder
		})
		if acqErr != nil {
			exAcquired <- nil
			return
		}
		exAcquired <- rel
	}()

	select {
	case holder := <-exWaiting:
		if holder != "wt-1" {
			t.Fatalf("exclusive onWait holder = %q, want wt-1", holder)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("exclusive Acquire did not park behind shared holders")
	}

	// A shared caller queued behind an exclusive waiter waits (no writer starvation),
	// and unblocks immediately if the exclusive waiter is cancelled.
	s3Waiting := make(chan struct{}, 1)
	s3Acquired := make(chan func(), 1)
	go func() {
		rel, acqErr := locker.AcquireShared(context.Background(), path, "wt-3", func(string) {
			s3Waiting <- struct{}{}
		})
		if acqErr != nil {
			s3Acquired <- nil
			return
		}
		s3Acquired <- rel
	}()

	select {
	case <-s3Waiting:
	case <-time.After(2 * time.Second):
		t.Fatal("shared waiter behind exclusive waiter did not park")
	}

	// Cancelling the queued exclusive waiter unblocks wt-3 immediately while wt-1/wt-2 still hold shared.
	exCancel()
	if rel := <-exAcquired; rel != nil {
		rel()
		t.Fatal("cancelled exclusive waiter unexpectedly acquired lock")
	}
	var relS3 func()
	select {
	case relS3 = <-s3Acquired:
		if relS3 == nil {
			t.Fatal("wt-3 failed to acquire shared lock after exclusive waiter cancelled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wt-3 did not wake after exclusive waiter cancelled")
	}

	relS1()
	relS2()
	relS3()
	if got := locker.Holder(path); got != "" {
		t.Fatalf("Holder after all shared releases = %q, want empty", got)
	}

	// While an exclusive holder owns the path, multiple shared callers park and
	// wake together once the exclusive holder releases.
	relEx, err := locker.Acquire(context.Background(), path, "in-place-2", nil)
	if err != nil {
		t.Fatalf("exclusive Acquire on free path failed: %v", err)
	}
	var parked atomic.Int32
	allParked := make(chan struct{})
	sharedDone := make(chan func(), 2)
	for _, id := range []string{"wt-a", "wt-b"} {
		id := id
		go func() {
			rel, acqErr := locker.AcquireShared(context.Background(), path, id, func(holder string) {
				if holder == "in-place-2" && parked.Add(1) == 2 {
					close(allParked)
				}
			})
			if acqErr != nil {
				sharedDone <- nil
				return
			}
			sharedDone <- rel
		}()
	}

	select {
	case <-allParked:
	case <-time.After(2 * time.Second):
		t.Fatal("shared callers did not park behind exclusive holder")
	}

	relEx()

	rels := make([]func(), 0, 2)
	for i := 0; i < 2; i++ {
		select {
		case rel := <-sharedDone:
			if rel == nil {
				t.Fatal("queued shared caller failed to acquire after exclusive release")
			}
			rels = append(rels, rel)
		case <-time.After(2 * time.Second):
			t.Fatal("queued shared callers did not wake together on exclusive release")
		}
	}
	for _, rel := range rels {
		rel()
	}
}

func TestRunTask_WorktreeSnapshotWaitDoesNotHitPrepareTimeout(t *testing.T) {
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
	writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
IFS= read -r _
printf '%s\n' '{"type":"system","session_id":"session-wt-wait"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"session-wt-wait","result":"done"}'
`))

	waiting := make(chan struct{})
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
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &Daemon{
		client:              NewClient(srv.URL),
		logger:              logger,
		localPathLocks:      NewLocalPathLocker(),
		workspaces:          make(map[string]*workspaceState),
		activeEnvRoots:      make(map[string]int),
		taskPrepareTimeout:  2500 * time.Millisecond,
		prepareLeaseRefresh: 100 * time.Millisecond,
		cancelPollInterval:  time.Hour,
		cfg: Config{
			DaemonID:       "daemon-wt-wait",
			WorkspacesRoot: t.TempDir(),
			AgentTimeout:   5 * time.Second,
			ServerBaseURL:  srv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeBin}},
		},
	}

	// Simulate a long-running in_place task holding the exclusive directory lock.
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

	slots := newTaskSlotSemaphore(1)
	slotLease := newTaskSlotLease(slots, <-slots, nil)

	type runOutcome struct {
		res TaskResult
		err error
	}
	done := make(chan runOutcome, 1)
	go func() {
		defer slotLease.release()
		ctx := withTaskSlotLease(context.Background(), slotLease)
		res, runErr := d.runTask(ctx, task, "claude", slotLease.index, logger)
		done <- runOutcome{res: res, err: runErr}
	}()

	select {
	case <-waiting:
	case <-time.After(3 * time.Second):
		t.Fatal("worktree task did not park in waiting_local_directory")
	}

	// Parked worktree task must release its execution slot so sibling work can run.
	var borrowedSlot int
	select {
	case borrowedSlot = <-slots:
	case <-time.After(2 * time.Second):
		t.Fatal("parked worktree task did not release its execution slot")
	}

	// Hold the in_place lock past taskPrepareTimeout (2.5s) so the prepare
	// deadline would have fired if the snapshot wait counted against it.
	time.Sleep(2700 * time.Millisecond)

	select {
	case out := <-done:
		t.Fatalf("worktree task exited early while parked behind in_place holder: res=%+v err=%v", out.res, out.err)
	default:
	}

	// Return capacity and release the in_place holder.
	slots <- borrowedSlot
	releaseInPlace()

	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("worktree task failed after in_place holder released: %v (isTimeout=%v)", out.err, errors.Is(out.err, errTaskPrepareTimeout))
		}
		if out.res.Status != "completed" {
			t.Fatalf("worktree task status = %q, want completed", out.res.Status)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("worktree task did not complete after in_place holder released")
	}

	if got := d.resourceWaitTasks.Load(); got != 0 {
		t.Fatalf("resourceWaitTasks = %d, want 0", got)
	}
	if got := leaseExtensions.Load(); got == 0 {
		t.Fatal("expected prepare-lease extender to keep running during snapshot wait")
	}
	if got := len(slots); got != 1 {
		t.Fatalf("free slots after completion = %d, want 1", got)
	}
}

func TestRunTask_WorktreeSnapshotWaitCancelledDoesNotReportPrepareTimeout(t *testing.T) {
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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/wait-local-directory") {
			waitOnce.Do(func() { close(waiting) })
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &Daemon{
		client:             NewClient(srv.URL),
		logger:             logger,
		localPathLocks:     NewLocalPathLocker(),
		workspaces:         make(map[string]*workspaceState),
		activeEnvRoots:     make(map[string]int),
		taskPrepareTimeout: 150 * time.Millisecond,
		cancelPollInterval: time.Hour,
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

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, runErr := d.runTask(ctx, task, "claude", 0, logger)
		done <- runErr
	}()

	select {
	case <-waiting:
	case <-time.After(3 * time.Second):
		t.Fatal("worktree task did not park in waiting_local_directory")
	}

	// Wait past taskPrepareTimeout, then cancel parent ctx.
	time.Sleep(250 * time.Millisecond)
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
}
