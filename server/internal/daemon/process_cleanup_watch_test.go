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

func following(l *processCleanupLedger, taskID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.watches[taskID]
	return ok
}

func waitWatchEnded(t *testing.T, l *processCleanupLedger, taskID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for following(l, taskID) {
		if time.Now().After(deadline) {
			t.Fatalf("watch for %s never ended", taskID)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestProcessCleanupLedgerConfirmsAfterExit(t *testing.T) {
	dir := t.TempDir()
	server := &fakeCleanupServer{conflicts: 2} // The failure report lands late.
	exits := &fakeExitCheck{}
	l := newTestCleanupLedger(t, dir, server, exits)
	l.start(t.Context())
	if !l.arm(cleanupTask("task-1"), evidenceWith(residualProcess), slog.Default()) {
		t.Fatal("checkable evidence did not start a check")
	}
	if _, err := os.Stat(filepath.Join(dir, processCleanupFileName("task-1"))); err != nil {
		t.Fatalf("checkable watch was not persisted: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if len(server.calls()) != 0 {
		t.Fatal("confirmed while a process was still running")
	}
	exits.exited.Store(true)
	waitWatchEnded(t, l, "task-1")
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
			if !l.arm(cleanupTask("task-late"), evidenceWith(nil, late), slog.Default()) {
				t.Fatal("a pending verdict did not start a check")
			}
			if tc.verdict != nil {
				late <- *tc.verdict
			}
			close(late)
			waitWatchEnded(t, l, "task-late")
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
	waitWatchEnded(t, l, "task-stuck")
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
	waitWatchEnded(t, first, "task-restart")
	if _, err := os.Stat(filepath.Join(dir, processCleanupFileName("task-restart"))); err != nil {
		t.Fatalf("a stopping daemon dropped its checkable record: %v", err)
	}

	// A pending verdict cannot survive the restart, so it is never persisted.
	first.arm(cleanupTask("task-pending"), evidenceWith(residualProcess, make(chan agent.Result)), slog.Default())
	waitWatchEnded(t, first, "task-pending")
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
	waitWatchEnded(t, second, "task-restart")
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

// A proven exit whose report the server has not acknowledged survives a
// restart, even when no process identities were left to check.
func TestProcessCleanupLedgerKeepsUnreportedProofAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	stopped, stop := context.WithCancel(context.Background())
	busy := &fakeCleanupServer{conflicts: 1 << 30} // The failure report has not landed.
	first := newTestCleanupLedger(t, dir, busy, &fakeExitCheck{})
	first.start(stopped)
	late := make(chan agent.Result, 1)
	late <- agent.Result{Status: "failed"} // Pi confirmed its own cleanup late.
	first.arm(cleanupTask("task-verified"), evidenceWith(nil, late), slog.Default())
	for len(busy.calls()) == 0 {
		time.Sleep(2 * time.Millisecond)
	}
	stop()
	waitWatchEnded(t, first, "task-verified")

	server := &fakeCleanupServer{}
	second := newTestCleanupLedger(t, dir, server, &fakeExitCheck{}) // Nothing left to check.
	second.start(t.Context())
	waitWatchEnded(t, second, "task-verified")
	if calls := server.calls(); len(calls) != 1 || calls[0] != "task-verified" {
		t.Fatalf("confirm calls after restart = %v", calls)
	}
}

// A Pi run that fails with leftover processes reports that a check is
// pending, so the server holds later runs; once the processes exit the
// daemon confirms it.
func TestHandleTaskReportsPendingProcessCleanupCheck(t *testing.T) {
	var mu sync.Mutex
	var failBody, ackBody string
	var confirms int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/fail"):
			failBody = string(body)
		case strings.HasSuffix(r.URL.Path, "/cancel-ack"):
			ackBody = string(body)
		case strings.HasSuffix(r.URL.Path, "/process-cleanup-confirmed"):
			confirms++
		}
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

	client := NewClient(srv.URL)
	d := &Daemon{
		client:             client,
		logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		runtimeIndex:       map[string]Runtime{"rt-1": {ID: "rt-1", Provider: "pi"}, "rt-2": {ID: "rt-2", Provider: "codex"}},
		cancelPollInterval: time.Hour,
	}
	exits := &fakeExitCheck{}
	d.processCleanups = newProcessCleanupLedger(Config{}, client, d.logger)
	d.processCleanups.exited, d.processCleanups.check = exits.check, 5*time.Millisecond
	d.processCleanups.start(t.Context())
	d.runner = taskRunnerFunc(func(runCtx context.Context, task Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		evidence := processCleanupEvidenceFromContext(runCtx)
		evidence.record(agent.Result{Status: "cleanup_unconfirmed", ResidualProcesses: residualProcess}, nil)
		return TaskResult{Status: "blocked", Comment: "processes still active", FailureReason: "cleanup_unconfirmed"}, nil
	})

	d.handleTask(t.Context(), Task{ID: "first", AgentID: "agent-1", RuntimeID: "rt-1"}, newTestTaskSlot(0))
	mu.Lock()
	reported := failBody
	mu.Unlock()
	if !strings.Contains(reported, `"process_cleanup_check":true`) {
		t.Fatalf("failure report did not announce the pending check: %s", reported)
	}
	// Only Pi/omp runs are followed.
	d.handleTask(t.Context(), Task{ID: "codex", AgentID: "agent-2", RuntimeID: "rt-2"}, newTestTaskSlot(1))
	if following(d.processCleanups, "codex") {
		t.Fatal("followed a run of another provider")
	}

	exits.exited.Store(true)
	waitWatchEnded(t, d.processCleanups, "first")
	mu.Lock()
	defer mu.Unlock()
	if confirms != 1 {
		t.Fatalf("confirmations = %d, want 1", confirms)
	}
	if ackBody != "" {
		t.Fatalf("unexpected cancel acknowledgement: %s", ackBody)
	}
}

func TestCancelAcknowledgementCarriesPendingProcessCleanupCheck(t *testing.T) {
	ack := taskCancelAcknowledgement(TaskResult{
		Status: "blocked", FailureReason: "cleanup_unconfirmed", Comment: "processes still active", ProcessCleanupCheck: true,
	}, nil, "pi")
	if !ack.ProcessCleanupCheck || ack.ProcessCleanupConfirmed == nil || *ack.ProcessCleanupConfirmed {
		t.Fatalf("ack = %+v", ack)
	}
	if ack := taskCancelAcknowledgement(TaskResult{Status: "cancelled", ProcessCleanupCheck: true}, nil, "pi"); ack.ProcessCleanupCheck {
		t.Fatal("a confirmed cleanup announced a pending check")
	}
}
