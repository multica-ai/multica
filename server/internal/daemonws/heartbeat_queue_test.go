package daemonws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func writeHeartbeatFrame(t *testing.T, conn *websocket.Conn, runtimeID string) {
	t.Helper()
	frame, err := json.Marshal(protocol.Message{
		Type:    protocol.EventDaemonHeartbeat,
		Payload: mustMarshalRaw(protocol.DaemonHeartbeatRequestPayload{RuntimeID: runtimeID}),
	})
	if err != nil {
		t.Fatalf("marshal heartbeat: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, frame); err != nil {
		t.Fatalf("write heartbeat: %v", err)
	}
}

func writeRPCFrame(t *testing.T, conn *websocket.Conn, req protocol.RPCRequestPayload) {
	t.Helper()
	frame, err := json.Marshal(protocol.Message{
		Type:    protocol.EventDaemonRPCRequest,
		Payload: mustMarshalRaw(req),
	})
	if err != nil {
		t.Fatalf("marshal rpc: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, frame); err != nil {
		t.Fatalf("write rpc: %v", err)
	}
}

func readDaemonFrame(t *testing.T, conn *websocket.Conn, timeout time.Duration) protocol.Message {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal frame: %v", err)
	}
	return msg
}

func waitForSignal(t *testing.T, ch <-chan string, what string) string {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return ""
	}
}

// TestHeartbeatDoesNotBlockRPC pins the reason the heartbeat runs off the read
// pump: while one heartbeat is stuck in a slow store, a tasks.claim RPC that
// arrives after it on the same connection must still be answered.
func TestHeartbeatDoesNotBlockRPC(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	release := make(chan struct{})
	entered := make(chan string, 1)
	hub.SetHeartbeatHandler(func(_ context.Context, _ ClientIdentity, runtimeID string, _ protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error) {
		entered <- runtimeID
		<-release
		return &protocol.DaemonHeartbeatAckPayload{RuntimeID: runtimeID, Status: "ok"}, nil
	})
	hub.SetRPCHandler(func(_ context.Context, _ ClientIdentity, method string, _ json.RawMessage) (int, json.RawMessage, error) {
		return http.StatusOK, json.RawMessage(`{"method":"` + method + `"}`), nil
	})
	conn := dialRPCTestConn(t, hub, ClientIdentity{RuntimeIDs: []string{"runtime-1"}})

	writeHeartbeatFrame(t, conn, "runtime-1")
	waitForSignal(t, entered, "heartbeat handler")
	writeRPCFrame(t, conn, protocol.RPCRequestPayload{RequestID: "claim-1", Method: "tasks.claim"})

	msg := readDaemonFrame(t, conn, time.Second)
	if msg.Type != protocol.EventDaemonRPCResponse {
		close(release)
		t.Fatalf("first frame = %q, want the rpc response while the heartbeat is still running", msg.Type)
	}
	var resp protocol.RPCResponsePayload
	if err := json.Unmarshal(msg.Payload, &resp); err != nil {
		t.Fatalf("unmarshal rpc response: %v", err)
	}
	if resp.RequestID != "claim-1" || resp.Status != http.StatusOK {
		t.Fatalf("rpc response = %+v, want claim-1 / 200", resp)
	}

	close(release)
	if msg := readDaemonFrame(t, conn, time.Second); msg.Type != protocol.EventDaemonHeartbeatAck {
		t.Fatalf("frame after release = %q, want %q", msg.Type, protocol.EventDaemonHeartbeatAck)
	}
}

// TestHeartbeatQueueProcessesInOrderOneAtATime pins the ordering contract: a
// connection's heartbeats are handled one at a time, in the order they
// arrived, so a runtime's beats are never processed out of order.
func TestHeartbeatQueueProcessesInOrderOneAtATime(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	var (
		mu        sync.Mutex
		order     []string
		inFlight  atomic.Int32
		maxFlight atomic.Int32
	)
	const beats = 20
	done := make(chan struct{})
	hub.SetHeartbeatHandler(func(_ context.Context, _ ClientIdentity, runtimeID string, _ protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error) {
		n := inFlight.Add(1)
		for {
			prev := maxFlight.Load()
			if n <= prev || maxFlight.CompareAndSwap(prev, n) {
				break
			}
		}
		time.Sleep(time.Millisecond)
		inFlight.Add(-1)
		mu.Lock()
		order = append(order, runtimeID)
		if len(order) == beats {
			close(done)
		}
		mu.Unlock()
		return nil, nil
	})
	runtimes := []string{"runtime-a", "runtime-b"}
	conn := dialRPCTestConn(t, hub, ClientIdentity{RuntimeIDs: runtimes})

	want := make([]string, 0, beats)
	for i := 0; i < beats; i++ {
		runtimeID := runtimes[i%len(runtimes)]
		want = append(want, runtimeID)
		writeHeartbeatFrame(t, conn, runtimeID)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for queued heartbeats")
	}

	mu.Lock()
	defer mu.Unlock()
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("heartbeat order = %v, want %v", order, want)
		}
	}
	if got := maxFlight.Load(); got != 1 {
		t.Fatalf("max concurrent heartbeats on one connection = %d, want 1", got)
	}
}

// TestHeartbeatQueueDropsWhenFull pins the overload policy: once a stalled
// store has filled the connection's queue, further beats are dropped and
// counted instead of queueing without bound, and everything already queued
// still runs once the store recovers.
func TestHeartbeatQueueDropsWhenFull(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	release := make(chan struct{})
	entered := make(chan string, 1)
	var calls atomic.Int32
	hub.SetHeartbeatHandler(func(_ context.Context, _ ClientIdentity, runtimeID string, _ protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error) {
		if calls.Add(1) == 1 {
			entered <- runtimeID
			<-release
		}
		return nil, nil
	})
	conn := dialRPCTestConn(t, hub, ClientIdentity{RuntimeIDs: []string{"runtime-1"}})

	// The first beat occupies the worker; the next fill the queue.
	writeHeartbeatFrame(t, conn, "runtime-1")
	waitForSignal(t, entered, "first heartbeat")
	const overflow = 3
	for i := 0; i < maxQueuedHeartbeatsPerClient+overflow; i++ {
		writeHeartbeatFrame(t, conn, "runtime-1")
	}
	// A trailing RPC proves the read pump consumed every heartbeat frame
	// before we look at the drop counter.
	writeRPCFrame(t, conn, protocol.RPCRequestPayload{RequestID: "sync-1", Method: "noop"})
	if msg := readDaemonFrame(t, conn, time.Second); msg.Type != protocol.EventDaemonRPCResponse {
		t.Fatalf("frame = %q, want rpc response", msg.Type)
	}
	if got := M.HeartbeatDroppedTotal.Load(); got != overflow {
		t.Fatalf("dropped heartbeats = %d, want %d", got, overflow)
	}

	close(release)
	want := int32(1 + maxQueuedHeartbeatsPerClient)
	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() < want && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := calls.Load(); got != want {
		t.Fatalf("heartbeat handler calls = %d, want %d", got, want)
	}
}

// TestHeartbeatQueueAbsorbsFullRoundOnManyRuntimeConnection pins that the
// queue limit scales with the connection's runtime count. The daemon sends one
// beat per runtime back to back, so while the worker waits on the store for
// the first beat the rest of the round lands in the queue at once; a fixed
// limit below the runtime count would drop the same tail runtimes every round
// even with a healthy store. The limit still bounds the queue past one round.
func TestHeartbeatQueueAbsorbsFullRoundOnManyRuntimeConnection(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	release := make(chan struct{})
	entered := make(chan string, 1)
	var calls atomic.Int32
	hub.SetHeartbeatHandler(func(_ context.Context, _ ClientIdentity, runtimeID string, _ protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error) {
		if calls.Add(1) == 1 {
			entered <- runtimeID
			<-release
		}
		return nil, nil
	})
	hub.SetRPCHandler(func(context.Context, ClientIdentity, string, json.RawMessage) (int, json.RawMessage, error) {
		return http.StatusOK, nil, nil
	})
	runtimes := make([]string, 2*maxQueuedHeartbeatsPerClient)
	for i := range runtimes {
		runtimes[i] = fmt.Sprintf("runtime-%d", i)
	}
	conn := dialRPCTestConn(t, hub, ClientIdentity{RuntimeIDs: runtimes})

	// The first beat of the round occupies the worker; the rest queue up.
	writeHeartbeatFrame(t, conn, runtimes[0])
	waitForSignal(t, entered, "first heartbeat")
	for _, runtimeID := range runtimes[1:] {
		writeHeartbeatFrame(t, conn, runtimeID)
	}
	syncReadPump := func(requestID string) {
		t.Helper()
		writeRPCFrame(t, conn, protocol.RPCRequestPayload{RequestID: requestID, Method: "noop"})
		if msg := readDaemonFrame(t, conn, time.Second); msg.Type != protocol.EventDaemonRPCResponse {
			t.Fatalf("frame = %q, want rpc response", msg.Type)
		}
	}
	syncReadPump("sync-1")
	if got := M.HeartbeatDroppedTotal.Load(); got != 0 {
		t.Fatalf("dropped heartbeats = %d after one round of %d runtimes, want 0", got, len(runtimes))
	}

	// One more beat fills the queue to the runtime count; the next is dropped.
	writeHeartbeatFrame(t, conn, runtimes[0])
	writeHeartbeatFrame(t, conn, runtimes[1])
	syncReadPump("sync-2")
	if got := M.HeartbeatDroppedTotal.Load(); got != 1 {
		t.Fatalf("dropped heartbeats = %d past a full queue, want 1", got)
	}

	close(release)
	want := int32(len(runtimes) + 1)
	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() < want && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := calls.Load(); got != want {
		t.Fatalf("heartbeat handler calls = %d, want %d", got, want)
	}
}

// TestHeartbeatQueueSkipsRuntimeInvalidatedWhileQueued pins that a beat
// queued before its runtime was invalidated (deleted, membership revoked) is
// not processed afterwards, so it cannot refresh the runtime's liveness.
func TestHeartbeatQueueSkipsRuntimeInvalidatedWhileQueued(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	release := make(chan struct{})
	entered := make(chan string, 4)
	var mu sync.Mutex
	var handled []string
	hub.SetHeartbeatHandler(func(_ context.Context, _ ClientIdentity, runtimeID string, _ protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error) {
		mu.Lock()
		handled = append(handled, runtimeID)
		mu.Unlock()
		entered <- runtimeID
		if runtimeID == "runtime-1" {
			<-release
		}
		return nil, nil
	})
	hub.SetRPCHandler(func(context.Context, ClientIdentity, string, json.RawMessage) (int, json.RawMessage, error) {
		return http.StatusOK, nil, nil
	})
	conn := dialRPCTestConn(t, hub, ClientIdentity{RuntimeIDs: []string{"runtime-1", "runtime-2"}})

	writeHeartbeatFrame(t, conn, "runtime-1")
	waitForSignal(t, entered, "runtime-1 heartbeat")
	writeHeartbeatFrame(t, conn, "runtime-2")
	writeRPCFrame(t, conn, protocol.RPCRequestPayload{RequestID: "sync-1", Method: "noop"})
	if msg := readDaemonFrame(t, conn, time.Second); msg.Type != protocol.EventDaemonRPCResponse {
		t.Fatalf("frame = %q, want rpc response", msg.Type)
	}

	hub.NotifyRuntimeGone("runtime-2")
	if msg := readDaemonFrame(t, conn, time.Second); msg.Type != protocol.EventDaemonHeartbeatAck {
		t.Fatalf("frame = %q, want runtime_gone ack", msg.Type)
	}
	close(release)

	// A later beat for the surviving runtime shows the worker moved past the
	// invalidated one.
	writeHeartbeatFrame(t, conn, "runtime-1")
	if got := waitForSignal(t, entered, "second runtime-1 heartbeat"); got != "runtime-1" {
		t.Fatalf("handled %q after invalidation, want runtime-1", got)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, runtimeID := range handled {
		if runtimeID == "runtime-2" {
			t.Fatalf("handled heartbeats = %v; runtime-2 was invalidated while queued", handled)
		}
	}
}

// TestHeartbeatHandlerPanicKeepsQueueRunning pins that a panic while handling
// one beat only loses that beat: the worker survives, so beats already queued
// behind it and beats sent later on the connection are still acknowledged.
func TestHeartbeatHandlerPanicKeepsQueueRunning(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	release := make(chan struct{})
	entered := make(chan string, 1)
	hub.SetHeartbeatHandler(func(_ context.Context, _ ClientIdentity, runtimeID string, _ protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error) {
		if runtimeID == "runtime-panic" {
			entered <- runtimeID
			<-release
			panic("boom")
		}
		return &protocol.DaemonHeartbeatAckPayload{RuntimeID: runtimeID, Status: "ok"}, nil
	})
	hub.SetRPCHandler(func(context.Context, ClientIdentity, string, json.RawMessage) (int, json.RawMessage, error) {
		return http.StatusOK, nil, nil
	})
	conn := dialRPCTestConn(t, hub, ClientIdentity{RuntimeIDs: []string{"runtime-panic", "runtime-queued", "runtime-later"}})
	wantAck := func(runtimeID string) {
		t.Helper()
		msg := readDaemonFrame(t, conn, 2*time.Second)
		var ack protocol.DaemonHeartbeatAckPayload
		if err := json.Unmarshal(msg.Payload, &ack); err != nil {
			t.Fatalf("unmarshal ack: %v", err)
		}
		if msg.Type != protocol.EventDaemonHeartbeatAck || ack.RuntimeID != runtimeID {
			t.Fatalf("frame = %q for %q, want heartbeat ack for %q", msg.Type, ack.RuntimeID, runtimeID)
		}
	}

	writeHeartbeatFrame(t, conn, "runtime-panic")
	waitForSignal(t, entered, "panicking heartbeat")
	writeHeartbeatFrame(t, conn, "runtime-queued")
	// The RPC reply proves the read pump queued the second beat behind the first.
	writeRPCFrame(t, conn, protocol.RPCRequestPayload{RequestID: "sync-1", Method: "noop"})
	if msg := readDaemonFrame(t, conn, 2*time.Second); msg.Type != protocol.EventDaemonRPCResponse {
		t.Fatalf("frame = %q, want rpc response", msg.Type)
	}
	close(release)
	wantAck("runtime-queued")

	writeHeartbeatFrame(t, conn, "runtime-later")
	wantAck("runtime-later")
}
