package daemon

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// claimBodyRecorder is an HTTP claim endpoint that records each request body
// and can fail the first N claims.
type claimBodyRecorder struct {
	mu     sync.Mutex
	bodies []map[string]any
	failN  atomic.Int64
}

func (r *claimBodyRecorder) handler(w http.ResponseWriter, req *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(req.Body).Decode(&body)
	// The daemon may probe the legacy per-runtime route after a transient
	// batch failure. Keep this recorder focused on batch requests so that
	// compatibility probes do not consume the injected batch failures or shift
	// the recovery assertions below.
	isBatch := strings.HasSuffix(req.URL.Path, "/api/daemon/tasks/claim")
	if isBatch {
		r.mu.Lock()
		r.bodies = append(r.bodies, body)
		r.mu.Unlock()
	}
	if isBatch && r.failN.Add(-1) >= 0 {
		http.Error(w, "boom", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"tasks":[]}`))
}

func (r *claimBodyRecorder) body(t *testing.T, i int) map[string]any {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if i >= len(r.bodies) {
		t.Fatalf("claim request %d not received; got %d", i, len(r.bodies))
	}
	return r.bodies[i]
}

func heldTaskIDsOf(t *testing.T, body map[string]any) ([]string, bool) {
	t.Helper()
	raw, ok := body["held_task_ids"]
	if !ok {
		return nil, false
	}
	list, isList := raw.([]any)
	if !isList {
		t.Fatalf("held_task_ids = %#v, want a JSON array", raw)
	}
	ids := make([]string, 0, len(list))
	for _, v := range list {
		ids = append(ids, v.(string))
	}
	slices.Sort(ids)
	return ids, true
}

// GH #12028: a WS claim whose frame went out but whose response never came
// back may have committed tasks. The next claim that actually reaches the
// server must carry the held list so the server redelivers the rest at once;
// the claim after that is a normal claim again.
func TestClaimTasksWSFirst_UncertainClaimSendsHeldTaskIDsOnNextClaim(t *testing.T) {
	originalDelay := wsClaimUncertainFallbackDelay
	wsClaimUncertainFallbackDelay = 25 * time.Millisecond
	t.Cleanup(func() { wsClaimUncertainFallbackDelay = originalDelay })

	rec := &claimBodyRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()

	d := New(Config{ServerBaseURL: srv.URL, MaxConcurrentTasks: 4}, slog.New(slog.NewTextHandler(noopWriter{}, nil)))
	d.holdTask("task-running")

	var mu sync.Mutex
	var item *wsOutbound
	frameQueued := make(chan struct{})
	generation := d.wsRPC.attach(func(frame []byte) (*wsOutbound, error) {
		mu.Lock()
		defer mu.Unlock()
		item = &wsOutbound{data: frame}
		close(frameQueued)
		return item, nil
	})
	d.wsRPC.markRPCV1Supported(generation)

	done := make(chan struct{})
	go func() {
		_, _, _ = d.ClaimTasksWSFirst(context.Background(), "daemon-x", []string{"rt1"}, 2)
		close(done)
	}()
	select {
	case <-frameQueued:
	case <-time.After(time.Second):
		t.Fatal("WS claim frame was not queued")
	}
	// The steady-state WS claim carried no held list.
	mu.Lock()
	var envelope struct {
		Payload struct {
			Body map[string]any `json:"body"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(item.data, &envelope); err != nil {
		mu.Unlock()
		t.Fatalf("decode WS frame: %v", err)
	}
	item.beginWrite() // on the wire: the outcome is now uncertain
	mu.Unlock()
	if _, ok := envelope.Payload.Body["held_task_ids"]; ok {
		t.Fatalf("steady-state claim carried held_task_ids: %#v", envelope.Payload.Body)
	}
	d.wsRPC.attach(nil)
	<-done

	time.Sleep(2 * wsClaimUncertainFallbackDelay)
	if _, _, err := d.ClaimTasksWSFirst(context.Background(), "daemon-x", []string{"rt1"}, 2); err != nil {
		t.Fatalf("recovery claim: %v", err)
	}
	held, ok := heldTaskIDsOf(t, rec.body(t, 0))
	if !ok || !slices.Equal(held, []string{"task-running"}) {
		t.Fatalf("recovery claim held_task_ids = %v (present=%v), want [task-running]", held, ok)
	}

	if _, _, err := d.ClaimTasksWSFirst(context.Background(), "daemon-x", []string{"rt1"}, 2); err != nil {
		t.Fatalf("follow-up claim: %v", err)
	}
	if _, ok := heldTaskIDsOf(t, rec.body(t, 1)); ok {
		t.Fatal("claim after a successful recovery still carried held_task_ids")
	}
}

// A failed HTTP claim can follow the server's commit (a timeout after the
// UPDATE), so recovery stays pending until a claim carrying the held list gets
// a response. Released tasks drop out of the list; an empty list is still sent
// because it is what tells the server to redeliver everything dispatched.
func TestClaimTasksWSFirst_FailedHTTPClaimKeepsRecoveryPendingUntilAnswered(t *testing.T) {
	rec := &claimBodyRecorder{}
	rec.failN.Store(2)
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()

	d := New(Config{ServerBaseURL: srv.URL, MaxConcurrentTasks: 4}, slog.New(slog.NewTextHandler(noopWriter{}, nil)))
	d.holdTask("task-a")

	if _, _, err := d.ClaimTasksWSFirst(context.Background(), "daemon-x", []string{"rt1"}, 2); err == nil {
		t.Fatal("first claim: want the injected 500")
	}
	if _, ok := heldTaskIDsOf(t, rec.body(t, 0)); ok {
		t.Fatal("first claim carried held_task_ids before anything was lost")
	}

	if _, _, err := d.ClaimTasksWSFirst(context.Background(), "daemon-x", []string{"rt1"}, 2); err == nil {
		t.Fatal("second claim: want the injected 500")
	}
	if held, ok := heldTaskIDsOf(t, rec.body(t, 1)); !ok || !slices.Equal(held, []string{"task-a"}) {
		t.Fatalf("second claim held_task_ids = %v (present=%v), want [task-a]", held, ok)
	}

	d.releaseHeldTask("task-a")
	if _, _, err := d.ClaimTasksWSFirst(context.Background(), "daemon-x", []string{"rt1"}, 2); err != nil {
		t.Fatalf("third claim: %v", err)
	}
	if held, ok := heldTaskIDsOf(t, rec.body(t, 2)); !ok || len(held) != 0 {
		t.Fatalf("third claim held_task_ids = %v (present=%v), want an empty list", held, ok)
	}

	if _, _, err := d.ClaimTasksWSFirst(context.Background(), "daemon-x", []string{"rt1"}, 2); err != nil {
		t.Fatalf("fourth claim: %v", err)
	}
	if _, ok := heldTaskIDsOf(t, rec.body(t, 3)); ok {
		t.Fatal("recovery stayed pending after an answered recovery claim")
	}
}

// A task that failed before StartTask is still dispatched server-side until
// its queued terminal report is delivered, so it counts as held.
func TestClaimRecoveryHeldTaskIDs_IncludesPendingTerminalReports(t *testing.T) {
	d := New(Config{MaxConcurrentTasks: 4}, slog.New(slog.NewTextHandler(noopWriter{}, nil)))
	d.terminalReports = newTerminalReportStore(Config{
		WorkspacesRoot: t.TempDir(),
		ServerBaseURL:  "https://api.example.test",
		DaemonID:       "daemon-x",
	})
	if err := d.terminalReports.enqueue(terminalTaskReport{
		kind:         terminalTaskReportFail,
		taskID:       "task-failed-before-start",
		errorMessage: "prepare failed",
	}); err != nil {
		t.Fatalf("enqueue terminal report: %v", err)
	}
	d.holdTask("task-running")

	if _, ok := d.claimRecoveryHeldTaskIDs(); ok {
		t.Fatal("held list produced while no recovery is pending")
	}
	d.markClaimRecoveryPending()
	held, ok := d.claimRecoveryHeldTaskIDs()
	if !ok {
		t.Fatal("no held list while recovery is pending")
	}
	slices.Sort(held)
	if want := []string{"task-failed-before-start", "task-running"}; !slices.Equal(held, want) {
		t.Fatalf("held = %v, want %v", held, want)
	}
}
