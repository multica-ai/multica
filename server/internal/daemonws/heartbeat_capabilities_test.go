package daemonws

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var testServerCapabilities = []string{protocol.DaemonCapabilityRPCV1, protocol.DaemonCapabilityTaskTerminalHintV1}

// testHeartbeatAck is what the test heartbeat handlers answer: every ack
// carries the capabilities, exactly like the production handler.
func testHeartbeatAck(runtimeID string) *protocol.DaemonHeartbeatAckPayload {
	return &protocol.DaemonHeartbeatAckPayload{
		RuntimeID:          runtimeID,
		Status:             "ok",
		ServerCapabilities: testServerCapabilities,
		PendingUpdate:      &protocol.DaemonHeartbeatPendingUpdate{ID: "update-1", TargetVersion: "v1.2.3"},
	}
}

func newCapabilitiesTestHub() *Hub {
	hub := NewHub()
	hub.SetHeartbeatHandler(func(_ context.Context, _ ClientIdentity, runtimeID string, _ protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error) {
		return testHeartbeatAck(runtimeID), nil
	})
	return hub
}

func decodeHeartbeatAck(t *testing.T, msg protocol.Message) protocol.DaemonHeartbeatAckPayload {
	t.Helper()
	if msg.Type != protocol.EventDaemonHeartbeatAck {
		t.Fatalf("message type = %q, want %q", msg.Type, protocol.EventDaemonHeartbeatAck)
	}
	var ack protocol.DaemonHeartbeatAckPayload
	if err := json.Unmarshal(msg.Payload, &ack); err != nil {
		t.Fatalf("unmarshal heartbeat ack: %v", err)
	}
	return ack
}

func heartbeatRoundTrip(t *testing.T, conn *websocket.Conn, runtimeID string) protocol.DaemonHeartbeatAckPayload {
	t.Helper()
	writeHeartbeatFrame(t, conn, runtimeID)
	return decodeHeartbeatAck(t, readDaemonFrame(t, conn, 2*time.Second))
}

// TestHeartbeatAckSendsCapabilitiesOncePerConnection pins that only the first
// ack on a connection carries the server capabilities, across all of its
// runtimes, that the rest of the ack is untouched, and that a reconnect
// negotiates again.
func TestHeartbeatAckSendsCapabilitiesOncePerConnection(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := newCapabilitiesTestHub()
	identity := ClientIdentity{RuntimeIDs: []string{"runtime-1", "runtime-2"}}

	for _, connection := range []string{"first connection", "reconnect"} {
		conn := dialRPCTestConn(t, hub, identity)
		for i, runtimeID := range []string{"runtime-1", "runtime-2", "runtime-1", "runtime-2"} {
			want := *testHeartbeatAck(runtimeID)
			if i > 0 {
				want.ServerCapabilities = nil
			}
			if got := heartbeatRoundTrip(t, conn, runtimeID); !reflect.DeepEqual(got, want) {
				t.Fatalf("%s: ack %d = %+v, want %+v", connection, i, got, want)
			}
		}
		conn.Close()
	}
}

// TestHeartbeatAckRepeatsCapabilitiesUntilQueued pins that an ack dropped on a
// full send buffer does not count as delivered. Treating it as sent would
// leave the daemon without the capabilities until it reconnects.
func TestHeartbeatAckRepeatsCapabilitiesUntilQueued(t *testing.T) {
	hub := newCapabilitiesTestHub()
	c := attachDaemonTestClient(hub, "runtime-1")
	c.hub = hub
	beat := protocol.DaemonHeartbeatRequestPayload{RuntimeID: "runtime-1"}
	nextAck := func() protocol.DaemonHeartbeatAckPayload {
		t.Helper()
		select {
		case frame := <-c.send:
			var msg protocol.Message
			if err := json.Unmarshal(frame, &msg); err != nil {
				t.Fatalf("unmarshal frame: %v", err)
			}
			return decodeHeartbeatAck(t, msg)
		default:
			t.Fatal("heartbeat ack was not queued")
			return protocol.DaemonHeartbeatAckPayload{}
		}
	}

	for len(c.send) < cap(c.send) {
		c.send <- nil
	}
	c.processHeartbeat(beat)
	for len(c.send) > 0 {
		if frame := <-c.send; frame != nil {
			t.Fatalf("ack was queued on a full send buffer: %s", frame)
		}
	}

	c.processHeartbeat(beat)
	if got := nextAck().ServerCapabilities; !reflect.DeepEqual(got, testServerCapabilities) {
		t.Fatalf("capabilities after a dropped ack = %v, want %v", got, testServerCapabilities)
	}
	c.processHeartbeat(beat)
	if got := nextAck().ServerCapabilities; got != nil {
		t.Fatalf("capabilities after a queued ack = %v, want none", got)
	}
}

// TestRuntimeGoneAckDoesNotCountAsCapabilitiesSent pins that a runtime_gone
// ack leaves the capabilities pending: the daemon returns before reading them.
func TestRuntimeGoneAckDoesNotCountAsCapabilitiesSent(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	hub.SetHeartbeatHandler(func(_ context.Context, _ ClientIdentity, runtimeID string, _ protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error) {
		ack := testHeartbeatAck(runtimeID)
		if runtimeID == "runtime-gone" {
			ack.Status = protocol.HeartbeatStatusRuntimeGone
			ack.RuntimeGone = true
		}
		return ack, nil
	})
	conn := dialRPCTestConn(t, hub, ClientIdentity{RuntimeIDs: []string{"runtime-gone", "runtime-1"}})

	if ack := heartbeatRoundTrip(t, conn, "runtime-gone"); !ack.RuntimeGone {
		t.Fatalf("ack = %+v, want runtime_gone", ack)
	}
	if got := heartbeatRoundTrip(t, conn, "runtime-1").ServerCapabilities; !reflect.DeepEqual(got, testServerCapabilities) {
		t.Fatalf("capabilities after a runtime_gone ack = %v, want %v", got, testServerCapabilities)
	}
}
