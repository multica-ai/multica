package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

var residualProcess = []agent.ProcessIdentity{{PID: 4242, Start: 99}}

// lateCleanupBackend force-stops like Pi: once cancelled it hands over its
// cleanup verdict after a delay, possibly after the daemon stopped waiting.
type lateCleanupBackend struct {
	delay      time.Duration
	result     *agent.Result // nil closes the result channel without a verdict
	terminalOK bool          // publishes a terminal boundary, so the daemon waits for it
}

func (b lateCleanupBackend) Execute(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	messages := make(chan agent.Message, 1)
	results := make(chan agent.Result, 1)
	messages <- agent.Message{Type: agent.MessageToolUse, Tool: "bash", CallID: "t"}
	go func() {
		<-ctx.Done()
		close(messages)
		time.Sleep(b.delay)
		if b.result != nil {
			results <- *b.result
		}
		close(results)
	}()
	session := &agent.Session{Messages: messages, Result: results, CleanupRequired: true}
	if b.terminalOK {
		session.TerminalObserved = func() bool { return false }
	}
	return session, nil
}

func runCleanupEvidence(t *testing.T, backend agent.Backend) (*processCleanupEvidence, agent.Result) {
	t.Helper()
	d := newTestDaemon(t)
	d.cfg.AgentIdleWatchdog, d.cfg.AgentToolWatchdog = 50*time.Millisecond, 50*time.Millisecond
	evidence := &processCleanupEvidence{}
	ctx := withProcessCleanupEvidence(context.Background(), evidence)
	result, _, err := d.executeAndDrain(ctx, backend, "test", agent.ExecOptions{}, slog.Default(), "cleanup", "", new(atomic.Int32))
	if err != nil || result.Status != "cleanup_unconfirmed" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	return evidence, result
}

func TestExecuteAndDrainRecordsProcessCleanupEvidence(t *testing.T) {
	t.Run("handed-over residual processes", func(t *testing.T) {
		evidence, _ := runCleanupEvidence(t, lateCleanupBackend{terminalOK: true, result: &agent.Result{Status: "cleanup_unconfirmed", ResidualProcesses: residualProcess}})
		residual, late, ok := evidence.snapshot()
		if !ok || len(late) != 0 || len(residual) != 1 || residual[0] != residualProcess[0] {
			t.Fatalf("residual=%v late=%d ok=%v", residual, len(late), ok)
		}
	})
	t.Run("handed-over verdict without identities", func(t *testing.T) {
		evidence, _ := runCleanupEvidence(t, lateCleanupBackend{terminalOK: true, result: &agent.Result{Status: "cleanup_unconfirmed"}})
		if _, _, ok := evidence.snapshot(); ok {
			t.Fatal("a verdict without identities became checkable")
		}
	})
	t.Run("runtime closed without a verdict", func(t *testing.T) {
		evidence, _ := runCleanupEvidence(t, lateCleanupBackend{terminalOK: true})
		if _, _, ok := evidence.snapshot(); ok {
			t.Fatal("a missing verdict became checkable")
		}
	})
	t.Run("verdict not handed over in time", func(t *testing.T) {
		// Without a terminal boundary the daemon does not wait at all, which
		// stands in for a backend that outlives the hand-off budget.
		evidence, _ := runCleanupEvidence(t, lateCleanupBackend{delay: 50 * time.Millisecond, result: &agent.Result{Status: "completed"}})
		residual, late, ok := evidence.snapshot()
		if !ok || len(residual) != 0 || len(late) != 1 {
			t.Fatalf("residual=%v late=%d ok=%v", residual, len(late), ok)
		}
		select {
		case result := <-late[0]:
			if result.Status != "completed" {
				t.Fatalf("late verdict = %+v", result)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("late verdict never arrived")
		}
	})
}

type fakeCleanupServer struct {
	mu        sync.Mutex
	confirms  []string
	conflicts int // answer 409 this many times first
}

func (s *fakeCleanupServer) confirm(_ context.Context, taskID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.confirms = append(s.confirms, taskID)
	if s.conflicts > 0 {
		s.conflicts--
		return false, &requestError{Method: http.MethodPost, Path: "/confirm", StatusCode: http.StatusConflict}
	}
	return true, nil
}

func (s *fakeCleanupServer) calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.confirms...)
}

type fakeExitCheck struct{ exited atomic.Bool }

func (f *fakeExitCheck) check([]agent.ProcessIdentity) (bool, error) { return f.exited.Load(), nil }

func newTestCleanupLedger(t *testing.T, dir string, server *fakeCleanupServer, exits *fakeExitCheck) *processCleanupLedger {
	t.Helper()
	l := newProcessCleanupLedger(Config{}, nil, slog.Default())
	l.dir, l.confirm, l.exited = dir, server.confirm, exits.check
	l.check, l.retry = 5*time.Millisecond, 5*time.Millisecond
	return l
}

func cleanupTask(id string) Task {
	return Task{ID: id, AgentID: "agent-1", RuntimeID: "runtime-1"}
}

func evidenceWith(residual []agent.ProcessIdentity, late ...<-chan agent.Result) *processCleanupEvidence {
	return &processCleanupEvidence{residual: residual, late: late}
}

func waitReleased(t *testing.T, l *processCleanupLedger, agentID, runtimeID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := l.wait(ctx, agentID, runtimeID); err != nil {
		t.Fatalf("watch never ended: %v", err)
	}
}

func TestProcessCleanupLedgerConfirmsAfterExit(t *testing.T) {
	dir := t.TempDir()
	server := &fakeCleanupServer{conflicts: 2} // The failure report lands late.
	exits := &fakeExitCheck{}
	l := newTestCleanupLedger(t, dir, server, exits)
	l.start(t.Context())
	l.arm(cleanupTask("task-1"), evidenceWith(residualProcess), slog.Default())

	if holder, held := l.holding("agent-1", "runtime-1"); !held || holder != "task-1" {
		t.Fatalf("holding=%q,%v", holder, held)
	}
	if _, held := l.holding("agent-2", "runtime-1"); held {
		t.Fatal("another agent was held")
	}
	if _, err := os.Stat(filepath.Join(dir, processCleanupFileName("task-1"))); err != nil {
		t.Fatalf("checkable watch was not persisted: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if len(server.calls()) != 0 {
		t.Fatal("confirmed while a process was still running")
	}
	exits.exited.Store(true)
	waitReleased(t, l, "agent-1", "runtime-1")
	if calls := server.calls(); len(calls) != 3 || calls[2] != "task-1" {
		t.Fatalf("confirm calls = %v, want three attempts for task-1", calls)
	}
	if _, err := os.Stat(filepath.Join(dir, processCleanupFileName("task-1"))); !os.IsNotExist(err) {
		t.Fatalf("finished watch left its record: %v", err)
	}
}

func TestProcessCleanupLedgerLateVerdict(t *testing.T) {
	for _, tc := range []struct {
		name        string
		verdict     *agent.Result
		wantConfirm bool
	}{
		{name: "backend confirmed its cleanup", verdict: &agent.Result{Status: "failed"}, wantConfirm: true},
		{name: "residual processes exit", verdict: &agent.Result{Status: "cleanup_unconfirmed", ResidualProcesses: residualProcess}, wantConfirm: true},
		{name: "verdict without identities", verdict: &agent.Result{Status: "cleanup_unconfirmed"}},
		{name: "no verdict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &fakeCleanupServer{}
			exits := &fakeExitCheck{}
			exits.exited.Store(true)
			l := newTestCleanupLedger(t, t.TempDir(), server, exits)
			l.start(t.Context())
			late := make(chan agent.Result, 1)
			l.arm(cleanupTask("task-late"), evidenceWith(nil, late), slog.Default())
			if _, held := l.holding("agent-1", "runtime-1"); !held {
				t.Fatal("pending verdict did not hold later runs")
			}
			if tc.verdict != nil {
				late <- *tc.verdict
			}
			close(late)
			waitReleased(t, l, "agent-1", "runtime-1")
			if got := len(server.calls()) == 1; got != tc.wantConfirm {
				t.Fatalf("confirmed=%v, want %v", got, tc.wantConfirm)
			}
		})
	}
}

func TestProcessCleanupLedgerGivesUpAtDeadline(t *testing.T) {
	server := &fakeCleanupServer{}
	l := newTestCleanupLedger(t, t.TempDir(), server, &fakeExitCheck{})
	l.start(t.Context())
	l.begin(&processCleanupWatch{
		TaskID: "task-stuck", AgentID: "agent-1", RuntimeID: "runtime-1",
		Residual: residualProcess, Deadline: time.Now().Add(50 * time.Millisecond),
	}, nil)
	waitReleased(t, l, "agent-1", "runtime-1")
	if calls := server.calls(); len(calls) != 0 {
		t.Fatalf("confirmed a process that never exited: %v", calls)
	}
}

func TestProcessCleanupLedgerResumesAfterRestart(t *testing.T) {
	dir := t.TempDir()
	server := &fakeCleanupServer{}
	stopped, stop := context.WithCancel(context.Background())
	first := newTestCleanupLedger(t, dir, server, &fakeExitCheck{})
	first.start(stopped)
	first.arm(cleanupTask("task-restart"), evidenceWith(residualProcess), slog.Default())
	stop()
	waitReleased(t, first, "agent-1", "runtime-1")
	if _, err := os.Stat(filepath.Join(dir, processCleanupFileName("task-restart"))); err != nil {
		t.Fatalf("a stopping daemon dropped its checkable record: %v", err)
	}

	// A pending verdict cannot survive the restart, so it is never persisted.
	first.arm(cleanupTask("task-pending"), evidenceWith(residualProcess, make(chan agent.Result)), slog.Default())
	waitReleased(t, first, "agent-1", "runtime-1")
	if _, err := os.Stat(filepath.Join(dir, processCleanupFileName("task-pending"))); !os.IsNotExist(err) {
		t.Fatalf("persisted a watch that still waited for a verdict: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "corrupt.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	exits := &fakeExitCheck{}
	exits.exited.Store(true)
	second := newTestCleanupLedger(t, dir, server, exits)
	second.start(t.Context())
	waitReleased(t, second, "agent-1", "runtime-1")
	if calls := server.calls(); len(calls) != 1 || calls[0] != "task-restart" {
		t.Fatalf("confirm calls after restart = %v", calls)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("records left after resume: %v", entries)
	}
}

func TestProcessCleanupEvidenceNeedsEveryRunCheckable(t *testing.T) {
	evidence := &processCleanupEvidence{}
	evidence.record(agent.Result{Status: "cleanup_unconfirmed", ResidualProcesses: residualProcess}, nil)
	if _, _, ok := evidence.snapshot(); !ok {
		t.Fatal("residual processes were not checkable")
	}
	evidence.record(agent.Result{Status: "failed"}, nil) // Not a cleanup verdict.
	if _, _, ok := evidence.snapshot(); !ok {
		t.Fatal("an ordinary failure changed the evidence")
	}
	evidence.record(agent.Result{Status: "cleanup_unconfirmed"}, nil)
	if _, _, ok := evidence.snapshot(); ok {
		t.Fatal("one uncheckable run must keep the manual fence")
	}
}

func newCleanupWaitDaemon(t *testing.T, status *atomic.Value) *Daemon {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/status") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"` + status.Load().(string) + `"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	d := &Daemon{client: NewClient(srv.URL), logger: slog.Default(), cancelPollInterval: 10 * time.Millisecond}
	d.processCleanups = newTestCleanupLedger(t, "", &fakeCleanupServer{}, &fakeExitCheck{})
	d.processCleanups.start(t.Context())
	return d
}

func TestWaitForEarlierProcessCleanup(t *testing.T) {
	status := &atomic.Value{}
	status.Store("dispatched")
	d := newCleanupWaitDaemon(t, status)
	late := make(chan agent.Result, 1)
	d.processCleanups.arm(cleanupTask("earlier"), evidenceWith(nil, late), slog.Default())

	for _, tc := range []struct {
		name     string
		task     Task
		provider string
	}{
		{name: "manual rerun", task: Task{ID: "manual", AgentID: "agent-1", RuntimeID: "runtime-1", ManualRerun: true}, provider: "pi"},
		{name: "other agent", task: Task{ID: "other", AgentID: "agent-2", RuntimeID: "runtime-1"}, provider: "pi"},
		{name: "other provider", task: Task{ID: "codex", AgentID: "agent-1", RuntimeID: "runtime-1"}, provider: "codex"},
	} {
		if d.waitForEarlierProcessCleanup(t.Context(), tc.task, tc.provider, slog.Default(), nil) {
			t.Fatalf("%s: aborted", tc.name)
		}
	}

	slots := make(chan int, 1)
	slot := newTaskSlotLease(slots, 0, nil)
	done := make(chan bool, 1)
	go func() {
		done <- d.waitForEarlierProcessCleanup(t.Context(), cleanupTask("later"), "omp", slog.Default(), slot)
	}()
	select {
	case <-slots:
		slots <- 0 // The waiting task returned its slot; hand it back.
	case <-time.After(5 * time.Second):
		t.Fatal("waiting task kept its execution slot")
	}
	select {
	case <-done:
		t.Fatal("started before the earlier run's check ended")
	case <-time.After(50 * time.Millisecond):
	}
	late <- agent.Result{Status: "completed"}
	close(late)
	select {
	case aborted := <-done:
		if aborted || !slot.held {
			t.Fatalf("aborted=%v held=%v", aborted, slot.held)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting task never started")
	}

	// A task cancelled on the server stops waiting.
	d.processCleanups.arm(cleanupTask("earlier-2"), evidenceWith(residualProcess), slog.Default())
	status.Store("cancelled")
	if !d.waitForEarlierProcessCleanup(t.Context(), cleanupTask("cancelled"), "pi", slog.Default(), nil) {
		t.Fatal("a cancelled task kept waiting")
	}
}

// A Pi run that fails with leftover processes holds the agent's next run on
// this daemon until the processes exit and the server lifts the fence; then
// that run starts instead of failing as cleanup_blocked.
func TestHandleTaskHoldsNextRunUntilProcessCleanupConfirmed(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/status"):
			_, _ = w.Write([]byte(`{"status":"running"}`))
		case strings.HasSuffix(r.URL.Path, "/process-cleanup-confirmed"):
			_, _ = w.Write([]byte(`{"confirmed":true}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	called := func(suffix string) int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, path := range calls {
			if strings.HasSuffix(path, suffix) {
				n++
			}
		}
		return n
	}

	client := NewClient(srv.URL)
	d := &Daemon{
		client:             client,
		logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		runtimeIndex:       map[string]Runtime{"rt-1": {ID: "rt-1", Provider: "pi"}},
		cancelPollInterval: 10 * time.Millisecond,
	}
	exits := &fakeExitCheck{}
	d.processCleanups = newProcessCleanupLedger(Config{}, client, d.logger)
	d.processCleanups.exited, d.processCleanups.check = exits.check, 5*time.Millisecond
	d.processCleanups.start(t.Context())

	started := make(chan string, 2)
	d.runner = taskRunnerFunc(func(runCtx context.Context, task Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		started <- task.ID
		if task.ID == "first" {
			processCleanupEvidenceFromContext(runCtx).record(agent.Result{Status: "cleanup_unconfirmed", ResidualProcesses: residualProcess}, nil)
			return TaskResult{Status: "blocked", Comment: "processes still active", FailureReason: "cleanup_unconfirmed"}, nil
		}
		return TaskResult{Status: "completed"}, nil
	})

	d.handleTask(t.Context(), Task{ID: "first", AgentID: "agent-1", RuntimeID: "rt-1"}, newTestTaskSlot(0))
	<-started
	if called("/first/fail") != 1 {
		t.Fatal("the cleanup failure was not reported first")
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.handleTask(t.Context(), Task{ID: "second", AgentID: "agent-1", RuntimeID: "rt-1"}, newTestTaskSlot(1))
	}()
	select {
	case id := <-started:
		t.Fatalf("%s started while the earlier run's processes were alive", id)
	case <-time.After(100 * time.Millisecond):
	}
	exits.exited.Store(true)
	select {
	case id := <-started:
		if id != "second" {
			t.Fatalf("started %s", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("held run never started")
	}
	<-done
	if called("/first/process-cleanup-confirmed") != 1 {
		t.Fatal("the server was not told that the processes exited")
	}
}
