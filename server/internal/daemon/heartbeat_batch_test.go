package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// heartbeatRequest is one POST /api/daemon/heartbeat body as a test server
// saw it, in either form.
type heartbeatRequest struct {
	RuntimeID  string   `json:"runtime_id"`
	RuntimeIDs []string `json:"runtime_ids"`
	Reason     string   `json:"reason"`
}

// heartbeatServer records every heartbeat request and answers it with
// respond, or with an "ok" entry per runtime when respond is nil.
type heartbeatServer struct {
	mu       sync.Mutex
	requests []heartbeatRequest
	respond  func(w http.ResponseWriter, req heartbeatRequest)
}

func newHeartbeatServer(t *testing.T, respond func(w http.ResponseWriter, req heartbeatRequest)) (*heartbeatServer, *httptest.Server) {
	t.Helper()
	hs := &heartbeatServer{respond: respond}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/heartbeat" {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{}`))
			return
		}
		var req heartbeatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		hs.mu.Lock()
		hs.requests = append(hs.requests, req)
		hs.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if hs.respond != nil {
			hs.respond(w, req)
			return
		}
		okBatch(w, req, 0)
	}))
	t.Cleanup(srv.Close)
	return hs, srv
}

func (hs *heartbeatServer) snapshot() []heartbeatRequest {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	return append([]heartbeatRequest(nil), hs.requests...)
}

// okBatch answers a batch with an "ok" entry per runtime, and a single-form
// request with a single ok.
func okBatch(w http.ResponseWriter, req heartbeatRequest, nextMs int64) {
	if len(req.RuntimeIDs) == 0 {
		json.NewEncoder(w).Encode(protocol.DaemonHeartbeatAckPayload{RuntimeID: req.RuntimeID, Status: "ok"})
		return
	}
	resp := protocol.DaemonHeartbeatBatchResponse{Status: "ok", NextHeartbeatMs: nextMs}
	for _, id := range req.RuntimeIDs {
		resp.Runtimes = append(resp.Runtimes, protocol.DaemonHeartbeatAckPayload{RuntimeID: id, Status: "ok"})
	}
	json.NewEncoder(w).Encode(resp)
}

// oldServerReject answers the batch form the way a server that predates it
// does: it reads the body as a single heartbeat without runtime_id.
func oldServerReject(w http.ResponseWriter, req heartbeatRequest) bool {
	if req.RuntimeID != "" {
		return false
	}
	w.WriteHeader(http.StatusBadRequest)
	w.Write([]byte(`{"error":"runtime_id is required"}`))
	return true
}

func newHeartbeatTestDaemon(serverURL string, interval time.Duration, runtimeIDs ...string) *Daemon {
	d := New(Config{ServerBaseURL: serverURL, HeartbeatInterval: interval}, slog.New(slog.NewTextHandler(noopWriter{}, nil)))
	d.workspaces["ws-1"] = &workspaceState{workspaceID: "ws-1", runtimeIDs: runtimeIDs}
	for _, id := range runtimeIDs {
		d.runtimeIndex[id] = Runtime{ID: id, Provider: "codex"}
	}
	return d
}

func sortedCopy(ids []string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

// TestHeartbeatLoopSendsOneRequestPerRound is the MUL-11328 regression: with
// no WebSocket, every round heartbeats all of the daemon's runtimes in one
// request. The loop used to send one request per runtime every interval.
func TestHeartbeatLoopSendsOneRequestPerRound(t *testing.T) {
	t.Parallel()

	hs, srv := newHeartbeatServer(t, nil)
	runtimes := []string{"rt-1", "rt-2", "rt-3", "rt-4", "rt-5"}
	d := newHeartbeatTestDaemon(srv.URL, 20*time.Millisecond, runtimes...)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.heartbeatLoop(ctx)
	}()
	deadline := time.After(5 * time.Second)
	for len(hs.snapshot()) < 3 {
		select {
		case <-deadline:
			cancel()
			t.Fatalf("heartbeat loop sent %d requests, want at least 3", len(hs.snapshot()))
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	<-done

	for i, req := range hs.snapshot() {
		if req.RuntimeID != "" || !slices.Equal(sortedCopy(req.RuntimeIDs), runtimes) {
			t.Fatalf("request %d = %+v, want one batch of all %d runtimes", i, req, len(runtimes))
		}
		if req.Reason != protocol.HeartbeatReasonWSDisconnected {
			t.Fatalf("request %d reason = %q, want %q", i, req.Reason, protocol.HeartbeatReasonWSDisconnected)
		}
	}
}

func TestHeartbeatRoundSkipsFreshRuntimesAndNamesReason(t *testing.T) {
	t.Parallel()

	hs, srv := newHeartbeatServer(t, nil)
	d := newHeartbeatTestDaemon(srv.URL, 15*time.Second, "rt-fresh", "rt-stale")
	d.recordWSHeartbeatAck("rt-fresh")
	state := &heartbeatRoundState{interval: 15 * time.Second}

	d.runHeartbeatRound(context.Background(), state)
	// A WebSocket that is attached but whose ack went stale is a different
	// cause from no WebSocket at all.
	d.wsRPC.attach(func([]byte) (*wsOutbound, error) { return nil, errWSRPCUnavailable })
	d.runHeartbeatRound(context.Background(), state)

	reqs := hs.snapshot()
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v, want 2", reqs)
	}
	for i, wantReason := range []string{protocol.HeartbeatReasonWSDisconnected, protocol.HeartbeatReasonWSAckStale} {
		if !slices.Equal(reqs[i].RuntimeIDs, []string{"rt-stale"}) || reqs[i].Reason != wantReason {
			t.Fatalf("request %d = %+v, want rt-stale only with reason %q", i, reqs[i], wantReason)
		}
	}
}

func TestHeartbeatRoundSplitsLargeBatches(t *testing.T) {
	t.Parallel()

	hs, srv := newHeartbeatServer(t, nil)
	runtimes := make([]string, protocol.DaemonHeartbeatMaxBatchRuntimes+1)
	for i := range runtimes {
		runtimes[i] = fmt.Sprintf("rt-%03d", i)
	}
	d := newHeartbeatTestDaemon(srv.URL, 15*time.Second, runtimes...)

	d.runHeartbeatRound(context.Background(), &heartbeatRoundState{interval: 15 * time.Second})

	reqs := hs.snapshot()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(reqs))
	}
	if len(reqs[0].RuntimeIDs) != protocol.DaemonHeartbeatMaxBatchRuntimes || len(reqs[1].RuntimeIDs) != 1 {
		t.Fatalf("batch sizes = %d, %d; want %d, 1", len(reqs[0].RuntimeIDs), len(reqs[1].RuntimeIDs), protocol.DaemonHeartbeatMaxBatchRuntimes)
	}
	sent := sortedCopy(append(slices.Clone(reqs[0].RuntimeIDs), reqs[1].RuntimeIDs...))
	if !slices.Equal(sent, runtimes) {
		t.Fatal("the two batches do not cover every runtime exactly once")
	}
}

func TestHeartbeatRoundAdoptsServerInterval(t *testing.T) {
	t.Parallel()

	var nextMs int64
	var mu sync.Mutex
	_, srv := newHeartbeatServer(t, func(w http.ResponseWriter, req heartbeatRequest) {
		mu.Lock()
		defer mu.Unlock()
		okBatch(w, req, nextMs)
	})
	d := newHeartbeatTestDaemon(srv.URL, 15*time.Second, "rt-1")
	state := &heartbeatRoundState{interval: 15 * time.Second}

	for _, tc := range []struct {
		nextMs int64
		want   time.Duration
	}{
		{0, 15 * time.Second}, // no field: keep the configured interval
		{30_000, 30 * time.Second},
		{1, minHTTPHeartbeatInterval},
		{3_600_000, maxHTTPHeartbeatInterval},
	} {
		mu.Lock()
		nextMs = tc.nextMs
		mu.Unlock()
		if got, _ := d.runHeartbeatRound(context.Background(), state); got != tc.want {
			t.Fatalf("next_heartbeat_ms=%d: next round in %s, want %s", tc.nextMs, got, tc.want)
		}
	}
}

// TestHeartbeatRoundFallsBackForOldServer covers a new daemon against a
// server without the batch form: it sends one request per runtime, keeps
// doing so without re-probing every round, and tries the batch again once
// the re-probe window has passed.
func TestHeartbeatRoundFallsBackForOldServer(t *testing.T) {
	t.Parallel()

	hs, srv := newHeartbeatServer(t, func(w http.ResponseWriter, req heartbeatRequest) {
		if oldServerReject(w, req) {
			return
		}
		okBatch(w, req, 0)
	})
	d := newHeartbeatTestDaemon(srv.URL, 15*time.Second, "rt-1", "rt-2")
	state := &heartbeatRoundState{interval: 15 * time.Second}

	countRound := func() (batches int, singles []string) {
		before := len(hs.snapshot())
		d.runHeartbeatRound(context.Background(), state)
		for _, req := range hs.snapshot()[before:] {
			if len(req.RuntimeIDs) > 0 {
				batches++
			} else {
				singles = append(singles, req.RuntimeID)
				if req.Reason != protocol.HeartbeatReasonWSDisconnected {
					t.Fatalf("single heartbeat reason = %q, want %q", req.Reason, protocol.HeartbeatReasonWSDisconnected)
				}
			}
		}
		return batches, sortedCopy(singles)
	}

	if batches, singles := countRound(); batches != 1 || !slices.Equal(singles, []string{"rt-1", "rt-2"}) {
		t.Fatalf("first round: %d batch probes and singles %v; want 1 and both runtimes", batches, singles)
	}
	if batches, singles := countRound(); batches != 0 || !slices.Equal(singles, []string{"rt-1", "rt-2"}) {
		t.Fatalf("second round: %d batch probes and singles %v; want 0 and both runtimes", batches, singles)
	}
	state.batchUnsupportedUntil = time.Now().Add(-time.Second)
	if batches, _ := countRound(); batches != 1 {
		t.Fatalf("after the re-probe window: %d batch probes, want 1", batches)
	}
}

// TestHeartbeatRoundFallbackSendsRuntimesConcurrently keeps the property the
// per-runtime heartbeat goroutines had for a server without the batch form:
// a runtime whose request hangs does not hold back the others' requests.
func TestHeartbeatRoundFallbackSendsRuntimesConcurrently(t *testing.T) {
	t.Parallel()

	slowEntered := make(chan struct{})
	fastServed := make(chan struct{})
	release := make(chan struct{})
	_, srv := newHeartbeatServer(t, func(w http.ResponseWriter, req heartbeatRequest) {
		if oldServerReject(w, req) {
			return
		}
		if req.RuntimeID == "rt-slow" {
			close(slowEntered)
			<-release
		} else {
			close(fastServed)
		}
		okBatch(w, req, 0)
	})
	d := newHeartbeatTestDaemon(srv.URL, 15*time.Second, "rt-slow", "rt-fast")

	roundDone := make(chan struct{})
	go func() {
		defer close(roundDone)
		d.runHeartbeatRound(context.Background(), &heartbeatRoundState{interval: 15 * time.Second})
	}()
	for _, ch := range []chan struct{}{slowEntered, fastServed} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatal("the fast runtime's heartbeat waited for the slow one")
		}
	}
	close(release)
	<-roundDone
}

// TestHeartbeatRoundPrunesGoneRuntime: a runtime the server answers as gone
// is dropped from local state, like a single-form 404 "runtime not found".
func TestHeartbeatRoundPrunesGoneRuntime(t *testing.T) {
	t.Parallel()

	_, srv := newHeartbeatServer(t, func(w http.ResponseWriter, req heartbeatRequest) {
		json.NewEncoder(w).Encode(protocol.DaemonHeartbeatBatchResponse{
			Status: "ok",
			Runtimes: []protocol.DaemonHeartbeatAckPayload{
				{RuntimeID: "rt-live", Status: "ok"},
				{RuntimeID: "rt-gone", Status: protocol.HeartbeatStatusRuntimeGone, RuntimeGone: true},
				{RuntimeID: "rt-denied", Status: protocol.HeartbeatStatusDenied},
			},
		})
	})
	d := newHeartbeatTestDaemon(srv.URL, 15*time.Second, "rt-live", "rt-gone", "rt-denied")

	d.runHeartbeatRound(context.Background(), &heartbeatRoundState{interval: 15 * time.Second})

	deadline := time.After(5 * time.Second)
	for d.findRuntime("rt-gone") != nil {
		select {
		case <-deadline:
			t.Fatal("runtime answered as gone was not pruned")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if d.findRuntime("rt-live") == nil || d.findRuntime("rt-denied") == nil {
		t.Fatal("only the runtime answered as gone may be pruned")
	}
}

func TestClampHTTPHeartbeatInterval(t *testing.T) {
	for _, tc := range []struct {
		nextMs     int64
		configured time.Duration
		want       time.Duration
	}{
		{0, 5 * time.Second, 5 * time.Second},
		{-1, 5 * time.Second, 5 * time.Second},
		{15_000, 5 * time.Second, 15 * time.Second},
		{20_000, 5 * time.Second, 20 * time.Second},
		{100, 5 * time.Second, minHTTPHeartbeatInterval},
		{600_000, 5 * time.Second, maxHTTPHeartbeatInterval},
		// A longer configured interval is never shortened by the server.
		{20_000, 30 * time.Second, 30 * time.Second},
		{600_000, 2 * time.Minute, 2 * time.Minute},
	} {
		if got := clampHTTPHeartbeatInterval(tc.nextMs, tc.configured); got != tc.want {
			t.Errorf("clampHTTPHeartbeatInterval(%d, %s) = %s, want %s", tc.nextMs, tc.configured, got, tc.want)
		}
	}
}
