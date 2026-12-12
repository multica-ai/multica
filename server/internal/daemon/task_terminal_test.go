package daemon

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// statusServer answers GetTaskStatus with the stored status and counts calls.
func statusServer(t *testing.T, status *atomic.Value) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/status") {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"` + status.Load().(string) + `"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// attachHintedWS simulates a live WebSocket whose server advertised the given
// capabilities in its heartbeat ack.
func attachHintedWS(d *Daemon, capabilities ...string) {
	generation := d.wsRPC.attach(func(frame []byte) (*wsOutbound, error) {
		return &wsOutbound{data: frame}, nil
	})
	d.handleWSHeartbeatAckForConnection(context.Background(), &HeartbeatResponse{
		RuntimeID:          "rt-1",
		Status:             "ok",
		ServerCapabilities: capabilities,
	}, generation)
}

// A terminal hint must interrupt the run without waiting for the poll, and must
// reach every watcher of the task: a pre-run lock wait and the run-wide watcher
// can watch the same task at once.
func TestWatchTaskCancellation_TerminalHintWakesEveryWatcher(t *testing.T) {
	t.Parallel()

	var status atomic.Value
	status.Store("running")
	srv, _ := statusServer(t, &status)
	d := &Daemon{client: NewClient(srv.URL), logger: slog.Default()}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	first := d.watchTaskCancellation(ctx, "task-1", time.Hour, slog.Default())
	second := d.watchTaskCancellation(ctx, "task-1", time.Hour, slog.Default())
	other := d.watchTaskCancellation(ctx, "task-2", time.Hour, slog.Default())

	status.Store("cancelled")
	d.taskTerminalSignals.notify("task-1")

	for name, ch := range map[string]<-chan struct{}{"first": first, "second": second} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s watcher was not interrupted by the terminal hint", name)
		}
	}
	select {
	case <-other:
		t.Fatal("a hint for task-1 interrupted task-2")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestWatchTaskCancellation_PollIntervalFollowsTerminalHints(t *testing.T) {
	t.Parallel()

	t.Run("hinted server stretches the poll until the connection drops", func(t *testing.T) {
		t.Parallel()
		var status atomic.Value
		status.Store("running")
		srv, calls := statusServer(t, &status)
		d := freshDaemon(srv.URL)
		d.wsRPC = newWSRPCClient(wsRPCResponseGrace)
		d.hintedCancelPollInterval = time.Hour
		attachHintedWS(d, protocol.DaemonCapabilityRPCV1, protocol.DaemonCapabilityTaskTerminalHintV1)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)

		d.watchTaskCancellation(ctx, "task-1", 10*time.Millisecond, slog.Default())
		time.Sleep(150 * time.Millisecond)
		if got := calls.Load(); got != 0 {
			t.Fatalf("status polls with live terminal hints = %d, want 0", got)
		}

		d.wsRPC.attach(nil) // WebSocket dropped
		deadline := time.Now().Add(2 * time.Second)
		for calls.Load() == 0 {
			if time.Now().After(deadline) {
				t.Fatal("watcher did not return to the base poll after the WebSocket dropped")
			}
			time.Sleep(5 * time.Millisecond)
		}
	})

	t.Run("server without the capability keeps the base poll", func(t *testing.T) {
		t.Parallel()
		var status atomic.Value
		status.Store("running")
		srv, calls := statusServer(t, &status)
		d := freshDaemon(srv.URL)
		d.wsRPC = newWSRPCClient(wsRPCResponseGrace)
		d.hintedCancelPollInterval = time.Hour
		attachHintedWS(d, protocol.DaemonCapabilityRPCV1)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)

		d.watchTaskCancellation(ctx, "task-1", 10*time.Millisecond, slog.Default())
		time.Sleep(150 * time.Millisecond)
		if got := calls.Load(); got < 5 {
			t.Fatalf("status polls against an older server = %d, want at least 5", got)
		}
	})
}

// A hint consumed by a failed status request must not leave the cancellation
// waiting for the hinted interval: the next base tick retries.
func TestWatchTaskCancellation_FailedHintCheckRetriesOnBaseTick(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"cancelled"}`))
	}))
	t.Cleanup(srv.Close)
	d := freshDaemon(srv.URL)
	d.wsRPC = newWSRPCClient(wsRPCResponseGrace)
	d.hintedCancelPollInterval = time.Hour
	attachHintedWS(d, protocol.DaemonCapabilityTaskTerminalHintV1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	cancelled := d.watchTaskCancellation(ctx, "task-1", 20*time.Millisecond, slog.Default())
	d.taskTerminalSignals.notify("task-1")

	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatalf("cancellation waited for the hinted interval after a failed check (calls=%d)", calls.Load())
	}
}

func TestHintedPollDue(t *testing.T) {
	t.Parallel()

	base, hinted := 5*time.Second, 60*time.Second
	for _, tc := range []struct {
		since time.Duration
		want  bool
	}{
		{55 * time.Second, false},
		// The twelfth base tick lands a hair under 60s after a check that
		// started on a tick; it must still poll rather than slip to 65s.
		{60*time.Second - time.Millisecond, true},
		{60 * time.Second, true},
	} {
		if got := hintedPollDue(tc.since, base, hinted); got != tc.want {
			t.Errorf("hintedPollDue(%v) = %v, want %v", tc.since, got, tc.want)
		}
	}
}

// The capability belongs to one connection: a reconnect starts without it, and
// an ack from the previous connection cannot grant it.
func TestWSRPCClient_TaskTerminalHintsFollowConnection(t *testing.T) {
	t.Parallel()

	c := newWSRPCClient(wsRPCResponseGrace)
	send := func(frame []byte) (*wsOutbound, error) { return &wsOutbound{data: frame}, nil }
	if c.supportsTaskTerminalHints() || c.connected() {
		t.Fatal("detached client reports a live connection")
	}
	first := c.attach(send)
	c.markTaskTerminalHintsSupported(first)
	if !c.supportsTaskTerminalHints() || !c.connected() {
		t.Fatal("negotiated connection does not report terminal hints")
	}
	c.attach(send)
	c.markTaskTerminalHintsSupported(first)
	if c.supportsTaskTerminalHints() {
		t.Fatal("stale generation granted terminal hints to the new connection")
	}
	if !c.connected() {
		t.Fatal("reattached client is not connected")
	}
	c.attach(nil)
	if c.supportsTaskTerminalHints() || c.connected() {
		t.Fatal("detached client still reports a live connection")
	}
}

func TestRunTaskWakeupConnectionRoutesTaskTerminalHint(t *testing.T) {
	upgrader := websocket.Upgrader{}
	sendHint := make(chan struct{})
	serverDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		<-sendHint
		payload, _ := json.Marshal(protocol.TaskAvailablePayload{RuntimeID: "runtime-1", TaskID: "task-1"})
		_ = conn.WriteJSON(protocol.Message{Type: protocol.EventDaemonTaskTerminal, Payload: payload})
		<-serverDone
	}))
	defer srv.Close()

	d := New(Config{ServerBaseURL: srv.URL, HeartbeatInterval: time.Hour}, slog.Default())
	terminal, unsubscribe := d.taskTerminalSignals.subscribe("task-1")
	defer unsubscribe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, err := d.runTaskWakeupConnection(ctx, []string{"runtime-1"}, make(chan taskWakeup, 2), make(chan struct{}))
		errCh <- err
	}()
	close(sendHint)
	select {
	case <-terminal:
	case <-time.After(time.Second):
		t.Fatal("task terminal hint did not wake its task's watcher")
	}
	close(serverDone)
	cancel()
	select {
	case <-errCh:
	case <-time.After(time.Second):
		t.Fatal("websocket reader did not release after cancellation")
	}
}

func TestWaitTaskSupplementPoll(t *testing.T) {
	t.Parallel()

	newDaemon := func() *Daemon {
		d := freshDaemon("")
		d.wsRPC = newWSRPCClient(wsRPCResponseGrace)
		d.taskSupplementPollInterval = 10 * time.Millisecond
		d.hintedTaskSupplementPollInterval = time.Hour
		return d
	}
	waitAsync := func(d *Daemon, wakeup <-chan struct{}) <-chan bool {
		done := make(chan bool, 1)
		go func() { done <- d.waitTaskSupplementPoll(context.Background(), wakeup, nil) }()
		return done
	}

	t.Run("without a WebSocket the base interval claims", func(t *testing.T) {
		t.Parallel()
		select {
		case <-waitAsync(newDaemon(), nil):
		case <-time.After(2 * time.Second):
			t.Fatal("wait did not return after the base interval")
		}
	})

	t.Run("live WebSocket waits for the hint, then the drop restores the base interval", func(t *testing.T) {
		t.Parallel()
		d := newDaemon()
		attachHintedWS(d)
		done := waitAsync(d, nil)
		select {
		case <-done:
			t.Fatal("wait claimed on a base tick while hints are live")
		case <-time.After(150 * time.Millisecond):
		}
		d.wsRPC.attach(nil)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("wait did not fall back to the base interval after the WebSocket dropped")
		}
	})

	t.Run("hint returns immediately", func(t *testing.T) {
		t.Parallel()
		d := newDaemon()
		attachHintedWS(d)
		wakeup := make(chan struct{}, 1)
		wakeup <- struct{}{}
		select {
		case <-waitAsync(d, wakeup):
		case <-time.After(2 * time.Second):
			t.Fatal("hint did not end the wait")
		}
	})
}
