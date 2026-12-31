package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// taskCheckFixture is a daemon on a live WebSocket whose server never pushes a
// hint, with every poll interval shortened to milliseconds.
type taskCheckFixture struct {
	d *Daemon
	// states is what the server knows, for both tasks.check and the status
	// endpoint. A task that is not in it is gone.
	mu     sync.Mutex
	states map[string]protocol.TaskCheckResult
	// answer, when set, replaces the tasks.check answer; returning false leaves
	// the request unanswered.
	answer     func(taskIDs []string) (protocol.RPCResponsePayload, bool)
	checks     atomic.Int32
	statusGets sync.Map // task ID -> *atomic.Int32
}

func newTaskCheckFixture(t *testing.T, states map[string]protocol.TaskCheckResult, capabilities ...string) *taskCheckFixture {
	t.Helper()
	f := &taskCheckFixture{states: states}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		taskID, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/daemon/tasks/"), "/status")
		if !ok {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		f.statusCounter(taskID).Add(1)
		f.mu.Lock()
		state, found := f.states[taskID]
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !found {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"task not found"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"status": state.Status})
	}))
	t.Cleanup(srv.Close)

	f.d = freshDaemon(srv.URL)
	// The client waits the server budget plus this grace: 50ms in total.
	f.d.wsRPC = newWSRPCClient(50*time.Millisecond - taskCheckTimeout)
	f.d.hintedCancelPollInterval = 20 * time.Millisecond
	f.d.taskSupplementPollInterval = 5 * time.Millisecond
	f.d.hintedTaskSupplementPollInterval = 20 * time.Millisecond
	f.attach(capabilities...)
	return f
}

func (f *taskCheckFixture) attach(capabilities ...string) {
	generation := f.d.wsRPC.attach(func(frame []byte) (*wsOutbound, error) {
		item := &wsOutbound{data: frame}
		item.beginWrite()
		go f.serve(frame)
		return item, nil
	})
	f.d.handleWSHeartbeatAckForConnection(context.Background(), &HeartbeatResponse{
		RuntimeID: "rt-1", Status: "ok", ServerCapabilities: capabilities,
	}, generation)
}

func (f *taskCheckFixture) serve(frame []byte) {
	var msg protocol.Message
	var rpc protocol.RPCRequestPayload
	var req protocol.TaskCheckRequest
	_ = json.Unmarshal(frame, &msg)
	_ = json.Unmarshal(msg.Payload, &rpc)
	_ = json.Unmarshal(rpc.Body, &req)
	f.checks.Add(1)
	resp, ok := protocol.RPCResponsePayload{Status: http.StatusNotFound, Error: "unknown rpc method"}, true
	f.mu.Lock()
	if f.answer != nil {
		resp, ok = f.answer(req.TaskIDs)
	} else if rpc.Method == "tasks.check" {
		var body protocol.TaskCheckResponse
		for _, id := range req.TaskIDs {
			if state, found := f.states[id]; found {
				state.TaskID = id
				body.Tasks = append(body.Tasks, state)
			}
		}
		resp = protocol.RPCResponsePayload{Status: http.StatusOK, Body: marshalRaw(body)}
	}
	f.mu.Unlock()
	if ok {
		resp.RequestID = rpc.RequestID
		f.d.wsRPC.deliver(resp)
	}
}

func (f *taskCheckFixture) statusCounter(taskID string) *atomic.Int32 {
	counter, _ := f.statusGets.LoadOrStore(taskID, new(atomic.Int32))
	return counter.(*atomic.Int32)
}

func (f *taskCheckFixture) set(taskID string, state protocol.TaskCheckResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states[taskID] = state
}

func (f *taskCheckFixture) watch(t *testing.T, taskID string) <-chan struct{} {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return f.d.watchTaskCancellation(ctx, taskID, 5*time.Millisecond, slog.Default())
}

// Take the baseline before triggering the check. The watcher may confirm
// the hint immediately and skip all further HTTP polls.
func (f *taskCheckFixture) waitForStatusGet(t *testing.T, taskID string, before int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for f.statusCounter(taskID).Load() == before {
		if time.Now().After(deadline) {
			t.Fatalf("task %s was not polled over HTTP", taskID)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal(what)
	}
}

var taskCheckCapabilities = []string{
	protocol.DaemonCapabilityRPCV1, protocol.DaemonCapabilityTaskTerminalHintV1, protocol.DaemonCapabilityTaskCheckV1,
}

// One check covers every running task: a lost push is recovered for exactly the
// task that missed it, and the others cost no HTTP request.
func TestCheckRunningTasks_RecoversLostHintsForEveryTask(t *testing.T) {
	t.Parallel()

	running := protocol.TaskCheckResult{Status: "running"}
	f := newTaskCheckFixture(t, map[string]protocol.TaskCheckResult{
		"healthy": running, "cancelled": running, "deleted": running, "supplemented": running,
	}, taskCheckCapabilities...)
	f.d.wsRPC.recordTaskCheck(f.d.wsRPC.currentGeneration(), true)
	healthy, cancelled, deleted, supplemented := f.watch(t, "healthy"), f.watch(t, "cancelled"), f.watch(t, "deleted"), f.watch(t, "supplemented")
	healthyWakeup, unsubscribeHealthy := f.d.taskSupplementSignals.subscribe("healthy")
	defer unsubscribeHealthy()
	supplementWakeup, unsubscribe := f.d.taskSupplementSignals.subscribe("supplemented")
	defer unsubscribe()

	f.set("cancelled", protocol.TaskCheckResult{Status: "cancelled"})
	f.set("supplemented", protocol.TaskCheckResult{Status: "running", SupplementPending: true})
	f.mu.Lock()
	delete(f.states, "deleted")
	f.mu.Unlock()
	f.d.checkRunningTasks(context.Background())

	waitClosed(t, cancelled, "the cancelled task was not interrupted")
	waitClosed(t, deleted, "the deleted task was not interrupted")
	waitClosed(t, supplementWakeup, "the pending supplement did not wake its task")
	if got := f.checks.Load(); got != 1 {
		t.Fatalf("tasks.check requests = %d, want one for all tasks", got)
	}

	// Well past the hinted interval, the tasks that missed nothing stay quiet.
	time.Sleep(100 * time.Millisecond)
	for name, ch := range map[string]<-chan struct{}{"healthy": healthy, "supplemented": supplemented} {
		select {
		case <-ch:
			t.Fatalf("task %s was interrupted", name)
		default:
		}
		if got := f.statusCounter(name).Load(); got != 0 {
			t.Fatalf("task %s made %d status requests while checks succeed, want 0", name, got)
		}
	}
	select {
	case <-healthyWakeup:
		t.Fatal("a task without a pending supplement was told to claim")
	default:
	}
}

// The answer is only a hint: a run survives a check that wrongly calls its task
// finished or gone, because the status endpoint decides.
func TestCheckRunningTasks_WrongAnswerDoesNotInterrupt(t *testing.T) {
	t.Parallel()

	for name, tasks := range map[string][]protocol.TaskCheckResult{
		"terminal": {{TaskID: "task-1", Status: "cancelled"}},
		"missing":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newTaskCheckFixture(t, map[string]protocol.TaskCheckResult{"task-1": {Status: "running"}}, taskCheckCapabilities...)
			f.d.wsRPC.recordTaskCheck(f.d.wsRPC.currentGeneration(), true)
			f.answer = func([]string) (protocol.RPCResponsePayload, bool) {
				return protocol.RPCResponsePayload{Status: http.StatusOK, Body: marshalRaw(protocol.TaskCheckResponse{Tasks: tasks})}, true
			}
			interrupted := f.watch(t, "task-1")
			before := f.statusCounter("task-1").Load()
			f.d.checkRunningTasks(context.Background())
			f.waitForStatusGet(t, "task-1", before)
			select {
			case <-interrupted:
				t.Fatal("the run was interrupted without the status endpoint confirming it")
			case <-time.After(50 * time.Millisecond):
			}
		})
	}
}

// Per-task polls resume when the latest check timed out or was refused, and
// stop again once a check succeeds.
func TestCheckRunningTasks_FailureFallsBackToHTTPPolls(t *testing.T) {
	t.Parallel()

	for name, answer := range map[string]func([]string) (protocol.RPCResponsePayload, bool){
		"timeout": func([]string) (protocol.RPCResponsePayload, bool) { return protocol.RPCResponsePayload{}, false },
		"error": func([]string) (protocol.RPCResponsePayload, bool) {
			return protocol.RPCResponsePayload{Status: http.StatusInternalServerError, Error: "failed to check tasks"}, true
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newTaskCheckFixture(t, map[string]protocol.TaskCheckResult{"task-1": {Status: "running"}}, taskCheckCapabilities...)
			f.d.wsRPC.recordTaskCheck(f.d.wsRPC.currentGeneration(), true)
			f.answer = answer
			interrupted := f.watch(t, "task-1")
			claimDue := make(chan struct{})
			go func() {
				defer close(claimDue)
				f.d.waitTaskSupplementPoll(context.Background(), nil, nil)
			}()
			time.Sleep(60 * time.Millisecond)
			if got := f.statusCounter("task-1").Load(); got != 0 {
				t.Fatalf("status requests after a successful check = %d, want 0", got)
			}
			select {
			case <-claimDue:
				t.Fatal("a claim was due after a successful check")
			default:
			}

			before := f.statusCounter("task-1").Load()
			f.d.checkRunningTasks(context.Background())
			f.waitForStatusGet(t, "task-1", before)
			waitClosed(t, claimDue, "no claim was due after the check failed")

			// The push for this cancellation is lost too; only the poll can see it.
			f.set("task-1", protocol.TaskCheckResult{Status: "cancelled"})
			waitClosed(t, interrupted, "the fallback poll did not interrupt the cancelled task")
		})
	}
}

// A server without the capability is never sent the RPC, and a reconnect starts
// without the previous connection's result.
func TestCheckRunningTasks_FollowsTheConnection(t *testing.T) {
	t.Parallel()

	f := newTaskCheckFixture(t, map[string]protocol.TaskCheckResult{"task-1": {Status: "running"}}, taskCheckCapabilities...)
	f.watch(t, "task-1")
	f.d.checkRunningTasks(context.Background())
	if !f.d.wsRPC.tasksChecked() {
		t.Fatal("a successful check was not recorded")
	}
	stale := f.d.wsRPC.currentGeneration()

	before := f.statusCounter("task-1").Load()
	f.attach(protocol.DaemonCapabilityRPCV1, protocol.DaemonCapabilityTaskTerminalHintV1)
	f.d.wsRPC.recordTaskCheck(stale, true)
	f.d.checkRunningTasks(context.Background())
	if got := f.checks.Load(); got != 1 {
		t.Fatalf("tasks.check requests = %d, want none on a connection without the capability", got-1)
	}
	if f.d.wsRPC.tasksChecked() {
		t.Fatal("a check on the previous connection counts for its replacement")
	}
	f.waitForStatusGet(t, "task-1", before)
}

// A status request that fails after a check reported the task terminal is
// retried on the next base tick, not at the next check.
func TestCheckRunningTasks_FailedConfirmationIsRetried(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"cancelled"}`))
	}))
	t.Cleanup(srv.Close)
	f := newTaskCheckFixture(t, map[string]protocol.TaskCheckResult{"task-1": {Status: "cancelled"}}, taskCheckCapabilities...)
	f.d.client = NewClient(srv.URL)
	f.d.hintedCancelPollInterval = time.Hour
	interrupted := f.watch(t, "task-1")
	f.d.checkRunningTasks(context.Background())
	waitClosed(t, interrupted, "the failed confirmation was not retried")
}

func TestCheckRunningTasks_SplitsLargeSets(t *testing.T) {
	t.Parallel()

	f := newTaskCheckFixture(t, map[string]protocol.TaskCheckResult{}, taskCheckCapabilities...)
	f.d.checkRunningTasks(context.Background())
	if got := f.checks.Load(); got != 0 {
		t.Fatalf("an idle daemon sent %d checks, want 0", got)
	}

	const total = protocol.MaxTaskCheckIDs + 1
	seen := map[string]int{}
	f.answer = func(taskIDs []string) (protocol.RPCResponsePayload, bool) {
		if len(taskIDs) > protocol.MaxTaskCheckIDs {
			t.Errorf("one check carried %d tasks, limit %d", len(taskIDs), protocol.MaxTaskCheckIDs)
		}
		for _, id := range taskIDs {
			seen[id]++
		}
		return protocol.RPCResponsePayload{Status: http.StatusOK, Body: json.RawMessage(`{"tasks":[]}`)}, true
	}
	for i := range total {
		id := fmt.Sprintf("task-%d", i)
		_, unsubscribeTerminal := f.d.taskTerminalSignals.subscribe(id)
		defer unsubscribeTerminal()
		_, unsubscribeSupplement := f.d.taskSupplementSignals.subscribe(id)
		defer unsubscribeSupplement()
	}
	f.d.checkRunningTasks(context.Background())
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.checks.Load() != 2 || len(seen) != total {
		t.Fatalf("checks = %d covering %d tasks, want 2 covering %d", f.checks.Load(), len(seen), total)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("task %s was checked %d times", id, n)
		}
	}
}
