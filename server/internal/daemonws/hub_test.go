package daemonws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestNotifyTaskAvailable(t *testing.T) {
	for eventType, notify := range map[string]func(*Hub, string, string){
		protocol.EventDaemonTaskAvailable:           (*Hub).NotifyTaskAvailable,
		protocol.EventDaemonTaskSupplementAvailable: (*Hub).NotifyTaskSupplementAvailable,
		protocol.EventDaemonTaskTerminal:            (*Hub).NotifyTaskTerminal,
	} {
		t.Run(eventType, func(t *testing.T) {
			M.Reset()
			defer M.Reset()

			hub := NewHub()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hub.HandleWebSocket(w, r, ClientIdentity{RuntimeIDs: []string{"runtime-1"}})
			}))
			defer server.Close()

			wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
			conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
			if err != nil {
				t.Fatalf("Dial: %v", err)
			}
			defer conn.Close()

			deadline := time.Now().Add(time.Second)
			for hub.RuntimeConnectionCount("runtime-1") == 0 {
				if time.Now().After(deadline) {
					t.Fatal("runtime connection was not registered")
				}
				time.Sleep(10 * time.Millisecond)
			}

			notify(hub, "runtime-1", "task-1")

			if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatalf("SetReadDeadline: %v", err)
			}
			_, raw, err := conn.ReadMessage()
			if err != nil {
				t.Fatalf("ReadMessage: %v", err)
			}

			var msg protocol.Message
			if err := json.Unmarshal(raw, &msg); err != nil {
				t.Fatalf("unmarshal message: %v", err)
			}
			if msg.Type != eventType {
				t.Fatalf("message type = %q, want %q", msg.Type, eventType)
			}

			var payload protocol.TaskAvailablePayload
			if err := json.Unmarshal(msg.Payload, &payload); err != nil {
				t.Fatalf("unmarshal payload: %v", err)
			}
			if payload.RuntimeID != "runtime-1" || payload.TaskID != "task-1" {
				t.Fatalf("payload = %+v, want runtime/task IDs", payload)
			}
		})
	}
}

func TestNotifyRuntimeProfilesChanged(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r, ClientIdentity{
			WorkspaceID: "ws-1",
			RuntimeIDs:  []string{"runtime-1"},
		})
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	deadline := time.Now().Add(time.Second)
	for hub.WorkspaceConnectionCount("ws-1") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("workspace connection was not registered")
		}
		time.Sleep(10 * time.Millisecond)
	}

	hub.NotifyRuntimeProfilesChanged("ws-1", "profile-1")

	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}

	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal message: %v", err)
	}
	if msg.Type != protocol.EventDaemonRuntimeProfilesChanged {
		t.Fatalf("message type = %q, want %q", msg.Type, protocol.EventDaemonRuntimeProfilesChanged)
	}

	var payload protocol.RuntimeProfilesChangedPayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.WorkspaceID != "ws-1" || payload.RuntimeProfileID != "profile-1" {
		t.Fatalf("payload = %+v, want workspace/profile IDs", payload)
	}
}

func TestNotifyWorkspacesChangedSupportsAccountOnlyConnection(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r, ClientIdentity{UserID: "user-1"})
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	deadline := time.Now().Add(time.Second)
	for hub.UserConnectionCount("user-1") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("user connection was not registered")
		}
		time.Sleep(10 * time.Millisecond)
	}

	hub.NotifyWorkspacesChanged("user-1")

	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal message: %v", err)
	}
	if msg.Type != protocol.EventDaemonWorkspacesChanged {
		t.Fatalf("message type = %q, want %q", msg.Type, protocol.EventDaemonWorkspacesChanged)
	}
}

func TestNotifyRuntimeProfilesChangedIndexesAllAuthorizedWorkspaces(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r, ClientIdentity{
			WorkspaceIDs: []string{"ws-1", "ws-2"},
			RuntimeIDs:   []string{"runtime-1", "runtime-2"},
		})
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	deadline := time.Now().Add(time.Second)
	for hub.WorkspaceConnectionCount("ws-1") == 0 || hub.WorkspaceConnectionCount("ws-2") == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("workspace connections not registered: ws-1=%d ws-2=%d",
				hub.WorkspaceConnectionCount("ws-1"),
				hub.WorkspaceConnectionCount("ws-2"))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := hub.WorkspaceConnectionCount("ws-3"); got != 0 {
		t.Fatalf("workspace ws-3 connection count = %d, want 0", got)
	}

	hub.NotifyRuntimeProfilesChanged("ws-1", "profile-1")
	hub.NotifyRuntimeProfilesChanged("ws-2", "profile-2")

	got := map[string]string{}
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	for len(got) < 2 {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage: %v", err)
		}
		var msg protocol.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("unmarshal message: %v", err)
		}
		if msg.Type != protocol.EventDaemonRuntimeProfilesChanged {
			t.Fatalf("message type = %q, want %q", msg.Type, protocol.EventDaemonRuntimeProfilesChanged)
		}
		var payload protocol.RuntimeProfilesChangedPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		got[payload.WorkspaceID] = payload.RuntimeProfileID
	}
	if got["ws-1"] != "profile-1" || got["ws-2"] != "profile-2" {
		t.Fatalf("profile refresh payloads = %+v, want ws-1/profile-1 and ws-2/profile-2", got)
	}
}

func TestRelayNotifierPublishesDaemonRuntimeScope(t *testing.T) {
	for eventType, notify := range map[string]func(*RelayNotifier, string, string){
		protocol.EventDaemonTaskAvailable:           (*RelayNotifier).NotifyTaskAvailable,
		protocol.EventDaemonTaskSupplementAvailable: (*RelayNotifier).NotifyTaskSupplementAvailable,
		protocol.EventDaemonTaskTerminal:            (*RelayNotifier).NotifyTaskTerminal,
	} {
		t.Run(eventType, func(t *testing.T) {
			M.Reset()
			defer M.Reset()

			relay := &recordingRelayPublisher{}
			notifier := NewRelayNotifier(nil, relay)

			notify(notifier, "runtime-1", "task-1")

			if relay.scopeType != realtime.ScopeDaemonRuntime {
				t.Fatalf("scopeType = %q, want %q", relay.scopeType, realtime.ScopeDaemonRuntime)
			}
			if relay.scopeID != "task-1" {
				t.Fatalf("scopeID = %q, want task_id shard key", relay.scopeID)
			}
			if relay.eventID == "" {
				t.Fatal("expected event id")
			}
			if M.WakeupPublishedTotal.Load() != 1 {
				t.Fatalf("published metric = %d, want 1", M.WakeupPublishedTotal.Load())
			}

			var msg protocol.Message
			if err := json.Unmarshal(relay.frame, &msg); err != nil {
				t.Fatalf("unmarshal frame: %v", err)
			}
			if msg.Type != eventType {
				t.Fatalf("message type = %q, want %q", msg.Type, eventType)
			}
			var payload protocol.TaskAvailablePayload
			if err := json.Unmarshal(msg.Payload, &payload); err != nil {
				t.Fatalf("unmarshal payload: %v", err)
			}
			if payload.RuntimeID != "runtime-1" || payload.TaskID != "task-1" {
				t.Fatalf("payload = %+v, want runtime/task IDs", payload)
			}
		})
	}
}

func TestRelayNotifierPublishesRuntimeProfilesChanged(t *testing.T) {
	M.Reset()
	defer M.Reset()

	relay := &recordingRelayPublisher{}
	notifier := NewRelayNotifier(nil, relay)

	notifier.NotifyRuntimeProfilesChanged("ws-1", "profile-1")

	if relay.scopeType != realtime.ScopeDaemonRuntime {
		t.Fatalf("scopeType = %q, want %q", relay.scopeType, realtime.ScopeDaemonRuntime)
	}
	if relay.scopeID != "ws-1" {
		t.Fatalf("scopeID = %q, want workspace shard key", relay.scopeID)
	}
	if relay.eventID == "" {
		t.Fatal("expected event id")
	}
	if M.WakeupPublishedTotal.Load() != 1 {
		t.Fatalf("published metric = %d, want 1", M.WakeupPublishedTotal.Load())
	}

	var msg protocol.Message
	if err := json.Unmarshal(relay.frame, &msg); err != nil {
		t.Fatalf("unmarshal frame: %v", err)
	}
	if msg.Type != protocol.EventDaemonRuntimeProfilesChanged {
		t.Fatalf("message type = %q, want %q", msg.Type, protocol.EventDaemonRuntimeProfilesChanged)
	}
	var payload protocol.RuntimeProfilesChangedPayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.WorkspaceID != "ws-1" || payload.RuntimeProfileID != "profile-1" {
		t.Fatalf("payload = %+v, want workspace/profile IDs", payload)
	}
}

func TestRelayNotifierPublishesWorkspacesChanged(t *testing.T) {
	M.Reset()
	defer M.Reset()

	relay := &recordingRelayPublisher{}
	notifier := NewRelayNotifier(nil, relay)

	notifier.NotifyWorkspacesChanged("user-1")

	if relay.scopeType != realtime.ScopeDaemonRuntime {
		t.Fatalf("scopeType = %q, want %q", relay.scopeType, realtime.ScopeDaemonRuntime)
	}
	if relay.scopeID != "user-1" {
		t.Fatalf("scopeID = %q, want user shard key", relay.scopeID)
	}
	if relay.eventID == "" {
		t.Fatal("expected event id")
	}
	var msg protocol.Message
	if err := json.Unmarshal(relay.frame, &msg); err != nil {
		t.Fatalf("unmarshal frame: %v", err)
	}
	if msg.Type != protocol.EventDaemonWorkspacesChanged {
		t.Fatalf("message type = %q, want %q", msg.Type, protocol.EventDaemonWorkspacesChanged)
	}
}

func TestRelayNotifierDedupsLocalRedisLoopback(t *testing.T) {
	for eventType, notify := range map[string]func(*RelayNotifier, string, string){
		protocol.EventDaemonTaskAvailable:           (*RelayNotifier).NotifyTaskAvailable,
		protocol.EventDaemonTaskSupplementAvailable: (*RelayNotifier).NotifyTaskSupplementAvailable,
		protocol.EventDaemonTaskTerminal:            (*RelayNotifier).NotifyTaskTerminal,
	} {
		t.Run(eventType, func(t *testing.T) {
			M.Reset()
			defer M.Reset()

			hub := NewHub()
			client := attachDaemonTestClient(hub, "runtime-1")
			relay := &localFirstDaemonRelayPublisher{t: t, client: client}
			notifier := NewRelayNotifier(hub, relay)

			notify(notifier, "runtime-1", "task-1")

			if !relay.called {
				t.Fatal("expected relay publish to be invoked")
			}
			if relay.eventID == "" {
				t.Fatal("expected event id")
			}
			if M.WakeupDeliveredHit.Load() != 1 {
				t.Fatalf("delivered hit metric = %d, want 1", M.WakeupDeliveredHit.Load())
			}

			hub.DeliverDaemonRuntime(relay.scopeID, relay.frame, relay.eventID)

			select {
			case duplicate := <-client.send:
				t.Fatalf("expected redis loopback to be deduped, got duplicate %s", duplicate)
			case <-time.After(20 * time.Millisecond):
			}
			if M.WakeupDeliveredHit.Load() != 1 {
				t.Fatalf("delivered hit metric after loopback = %d, want 1", M.WakeupDeliveredHit.Load())
			}
			if M.WakeupDeliveredMiss.Load() != 0 {
				t.Fatalf("delivered miss metric after dedup = %d, want 0", M.WakeupDeliveredMiss.Load())
			}
		})
	}
}

func TestRelayNotifierDedupsRuntimeProfilesChangedLoopback(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	client := attachDaemonWorkspaceTestClient(hub, "ws-1")
	relay := &localFirstDaemonRelayPublisher{t: t, client: client}
	notifier := NewRelayNotifier(hub, relay)

	notifier.NotifyRuntimeProfilesChanged("ws-1", "profile-1")

	if !relay.called {
		t.Fatal("expected relay publish to be invoked")
	}
	if relay.eventID == "" {
		t.Fatal("expected event id")
	}
	if M.WakeupDeliveredHit.Load() != 0 {
		t.Fatalf("delivered hit metric = %d, want 0 before redis relay delivery", M.WakeupDeliveredHit.Load())
	}

	hub.DeliverDaemonRuntime(relay.scopeID, relay.frame, relay.eventID)

	select {
	case duplicate := <-client.send:
		t.Fatalf("expected redis loopback to be deduped, got duplicate %s", duplicate)
	case <-time.After(20 * time.Millisecond):
	}
	if M.WakeupDeliveredHit.Load() != 0 {
		t.Fatalf("delivered hit metric after loopback = %d, want 0", M.WakeupDeliveredHit.Load())
	}
	if M.WakeupDeliveredMiss.Load() != 0 {
		t.Fatalf("delivered miss metric after dedup = %d, want 0", M.WakeupDeliveredMiss.Load())
	}
}

func TestRelayNotifierDedupsWorkspacesChangedLoopback(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	client := attachDaemonUserTestClient(hub, "user-1")
	relay := &localFirstDaemonRelayPublisher{t: t, client: client}
	notifier := NewRelayNotifier(hub, relay)

	notifier.NotifyWorkspacesChanged("user-1")
	if !relay.called || relay.eventID == "" {
		t.Fatal("expected local delivery followed by relay publish")
	}

	hub.DeliverDaemonRuntime(relay.scopeID, relay.frame, relay.eventID)
	select {
	case duplicate := <-client.send:
		t.Fatalf("expected redis loopback to be deduped, got duplicate %s", duplicate)
	case <-time.After(20 * time.Millisecond):
	}
}

// The local PRs hint reaches only connections of the user it names that are
// authorized for the workspace it names: once on the node that raised it, and
// through the relay on every other node.
func TestRelayNotifierDeliversLocalPRsChangedToUser(t *testing.T) {
	M.Reset()
	defer M.Reset()

	boundTo := func(workspaceID string) *PersonalAccessToken {
		return &PersonalAccessToken{WorkspaceID: workspaceID}
	}
	connections := map[string]struct {
		identity ClientIdentity
		want     int
	}{
		"in ws-1":                          {ClientIdentity{UserID: "user-1", WorkspaceIDs: []string{"ws-1"}}, 1},
		"in ws-1 and ws-2":                 {ClientIdentity{UserID: "user-1", WorkspaceIDs: []string{"ws-2", "ws-1"}}, 1},
		"in ws-1, token bound to ws-1":     {ClientIdentity{UserID: "user-1", WorkspaceIDs: []string{"ws-1"}, PersonalAccessToken: boundTo("ws-1")}, 1},
		"in ws-1, unbound token":           {ClientIdentity{UserID: "user-1", WorkspaceIDs: []string{"ws-1"}, PersonalAccessToken: boundTo("")}, 1},
		"in ws-2":                          {ClientIdentity{UserID: "user-1", WorkspaceIDs: []string{"ws-2"}}, 0},
		"in ws-1, token bound to ws-2":     {ClientIdentity{UserID: "user-1", WorkspaceIDs: []string{"ws-1"}, PersonalAccessToken: boundTo("ws-2")}, 0},
		"no runtimes":                      {ClientIdentity{UserID: "user-1"}, 0},
		"no runtimes, token bound to ws-2": {ClientIdentity{UserID: "user-1", PersonalAccessToken: boundTo("ws-2")}, 0},
		"another user in ws-1":             {ClientIdentity{UserID: "user-2", WorkspaceIDs: []string{"ws-1"}}, 0},
	}
	hub, remoteHub := NewHub(), NewHub()
	clients := map[string]map[string]*client{"local": {}, "remote": {}}
	for name, tc := range connections {
		clients["local"][name] = registerDaemonTestClient(hub, tc.identity)
		clients["remote"][name] = registerDaemonTestClient(remoteHub, tc.identity)
	}

	relay := &recordingRelayPublisher{}
	NewRelayNotifier(hub, relay).NotifyLocalPRsChanged("user-1", "ws-1")
	hub.DeliverDaemonRuntime(relay.scopeID, relay.frame, relay.eventID) // Redis loopback
	remoteHub.DeliverDaemonRuntime(relay.scopeID, relay.frame, relay.eventID)

	for node, byName := range clients {
		for name, c := range byName {
			if got, want := len(c.send), connections[name].want; got != want {
				t.Errorf("%s connection %q received %d hints, want %d", node, name, got, want)
				continue
			}
			if len(c.send) == 0 {
				continue
			}
			var msg protocol.Message
			var payload protocol.LocalPRsChangedPayload
			if err := json.Unmarshal(<-c.send, &msg); err != nil {
				t.Fatalf("%s %q: unmarshal frame: %v", node, name, err)
			}
			if err := json.Unmarshal(msg.Payload, &payload); err != nil {
				t.Fatalf("%s %q: unmarshal payload: %v", node, name, err)
			}
			if msg.Type != protocol.EventDaemonLocalPRsChanged || payload.WorkspaceID != "ws-1" {
				t.Fatalf("%s %q: got %s %+v, want %s for ws-1", node, name, msg.Type, payload, protocol.EventDaemonLocalPRsChanged)
			}
		}
	}
}

// Workspace membership is account-level, so unlike the local PRs hint this one
// must reach a connection whatever workspaces it is authorized for: that is how
// a daemon learns about a workspace it is not in yet.
func TestRelayNotifierDeliversWorkspacesChangedToEveryUserConnection(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub, remoteHub := NewHub(), NewHub()
	var clients []*client
	for _, h := range []*Hub{hub, remoteHub} {
		clients = append(clients,
			registerDaemonTestClient(h, ClientIdentity{UserID: "user-1", WorkspaceIDs: []string{"ws-1"}}),
			registerDaemonTestClient(h, ClientIdentity{UserID: "user-1"}),
		)
	}
	relay := &recordingRelayPublisher{}
	NewRelayNotifier(hub, relay).NotifyWorkspacesChanged("user-1")
	remoteHub.DeliverDaemonRuntime(relay.scopeID, relay.frame, relay.eventID)

	for i, c := range clients {
		if len(c.send) != 1 {
			t.Errorf("connection %d received %d frames, want 1", i, len(c.send))
		}
	}
}

// TestHeartbeatRoundTrip pins the WS heartbeat contract: a daemon:heartbeat
// frame invokes the registered HeartbeatHandler with the runtime ID, and the
// hub serializes the returned ack as a daemon:heartbeat_ack on the wire.
func TestHeartbeatRoundTrip(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	var calls atomic.Int32
	hub.SetHeartbeatHandler(func(_ context.Context, identity ClientIdentity, runtimeID string, _ protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error) {
		calls.Add(1)
		if identity.WorkspaceID != "ws-1" {
			t.Errorf("identity workspace = %q, want ws-1", identity.WorkspaceID)
		}
		return &protocol.DaemonHeartbeatAckPayload{
			RuntimeID: runtimeID,
			Status:    "ok",
			PendingUpdate: &protocol.DaemonHeartbeatPendingUpdate{
				ID:            "update-1",
				TargetVersion: "0.1.99",
			},
		}, nil
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r, ClientIdentity{
			WorkspaceID: "ws-1",
			RuntimeIDs:  []string{"runtime-1"},
		})
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	hbFrame, err := json.Marshal(protocol.Message{
		Type:    protocol.EventDaemonHeartbeat,
		Payload: mustMarshalRaw(protocol.DaemonHeartbeatRequestPayload{RuntimeID: "runtime-1"}),
	})
	if err != nil {
		t.Fatalf("marshal heartbeat: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, hbFrame); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}

	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}

	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal ack envelope: %v", err)
	}
	if msg.Type != protocol.EventDaemonHeartbeatAck {
		t.Fatalf("ack type = %q, want %q", msg.Type, protocol.EventDaemonHeartbeatAck)
	}
	var ack protocol.DaemonHeartbeatAckPayload
	if err := json.Unmarshal(msg.Payload, &ack); err != nil {
		t.Fatalf("unmarshal ack payload: %v", err)
	}
	if ack.RuntimeID != "runtime-1" {
		t.Fatalf("ack runtime_id = %q, want runtime-1", ack.RuntimeID)
	}
	if ack.PendingUpdate == nil || ack.PendingUpdate.ID != "update-1" {
		t.Fatalf("ack pending_update = %+v, want update-1", ack.PendingUpdate)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("HeartbeatHandler invocations = %d, want 1", got)
	}
}

// TestHeartbeatHandlerCtxNotTimeBounded pins the PopPending invariant: the
// hub must not wrap the handler ctx with a short WithTimeout, otherwise the
// Redis Lua claim script can be cancelled mid-flight after its side effects
// have already landed. We assert by stalling the handler past any timeout
// the hub might be tempted to add and verifying the ack still arrives.
func TestHeartbeatHandlerCtxNotTimeBounded(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	const stall = 250 * time.Millisecond
	hub.SetHeartbeatHandler(func(ctx context.Context, _ ClientIdentity, runtimeID string, _ protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error) {
		select {
		case <-time.After(stall):
		case <-ctx.Done():
			t.Errorf("handler ctx was cancelled (deadline=%v) — PopPending invariant violated", ctx.Err())
			return nil, ctx.Err()
		}
		if _, ok := ctx.Deadline(); ok {
			t.Errorf("handler ctx must not carry a deadline; PopPending side effects cannot be safely un-run")
		}
		return &protocol.DaemonHeartbeatAckPayload{RuntimeID: runtimeID, Status: "ok"}, nil
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r, ClientIdentity{RuntimeIDs: []string{"runtime-1"}})
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	hbFrame, err := json.Marshal(protocol.Message{
		Type:    protocol.EventDaemonHeartbeat,
		Payload: mustMarshalRaw(protocol.DaemonHeartbeatRequestPayload{RuntimeID: "runtime-1"}),
	})
	if err != nil {
		t.Fatalf("marshal heartbeat: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, hbFrame); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}

	if err := conn.SetReadDeadline(time.Now().Add(stall + 2*time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal ack: %v", err)
	}
	if msg.Type != protocol.EventDaemonHeartbeatAck {
		t.Fatalf("ack type = %q, want %q", msg.Type, protocol.EventDaemonHeartbeatAck)
	}
}

// TestHeartbeatRejectsUnauthorizedRuntime verifies that a heartbeat for a
// runtime outside the connection's authenticated set is dropped silently —
// no handler call, no ack frame.
func TestHeartbeatRejectsUnauthorizedRuntime(t *testing.T) {
	M.Reset()
	defer M.Reset()

	hub := NewHub()
	var called atomic.Bool
	hub.SetHeartbeatHandler(func(context.Context, ClientIdentity, string, protocol.DaemonHeartbeatRequestPayload) (*protocol.DaemonHeartbeatAckPayload, error) {
		called.Store(true)
		return &protocol.DaemonHeartbeatAckPayload{Status: "ok"}, nil
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r, ClientIdentity{RuntimeIDs: []string{"runtime-1"}})
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	hbFrame, err := json.Marshal(protocol.Message{
		Type:    protocol.EventDaemonHeartbeat,
		Payload: mustMarshalRaw(protocol.DaemonHeartbeatRequestPayload{RuntimeID: "runtime-other"}),
	})
	if err != nil {
		t.Fatalf("marshal heartbeat: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, hbFrame); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}

	if err := conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatalf("expected no ack for unauthorized runtime, got message")
	}
	if called.Load() {
		t.Fatalf("HeartbeatHandler invoked for unauthorized runtime")
	}
}

func attachDaemonTestClient(hub *Hub, runtimeID string) *client {
	c := &client{
		send:     make(chan []byte, 2),
		runtimes: map[string]struct{}{runtimeID: {}},
	}

	hub.mu.Lock()
	hub.clients[c] = true
	hub.byRuntime[runtimeID] = map[*client]bool{c: true}
	hub.mu.Unlock()

	return c
}

func attachDaemonWorkspaceTestClient(hub *Hub, workspaceID string) *client {
	c := &client{
		send:     make(chan []byte, 2),
		identity: ClientIdentity{WorkspaceIDs: []string{workspaceID}},
		runtimes: map[string]struct{}{},
	}

	hub.mu.Lock()
	hub.clients[c] = true
	hub.byWorkspace[workspaceID] = map[*client]bool{c: true}
	hub.mu.Unlock()

	return c
}

func attachDaemonUserTestClient(hub *Hub, userID string) *client {
	c := &client{
		send:     make(chan []byte, 2),
		identity: ClientIdentity{UserID: userID},
		runtimes: map[string]struct{}{},
	}

	hub.mu.Lock()
	hub.clients[c] = true
	hub.byUser[userID] = map[*client]bool{c: true}
	hub.mu.Unlock()

	return c
}

// registerDaemonTestClient indexes a connection through the hub's own register,
// so several connections of one user can share a hub.
func registerDaemonTestClient(hub *Hub, identity ClientIdentity) *client {
	c := &client{
		send:     make(chan []byte, 2),
		identity: identity,
		runtimes: map[string]struct{}{},
	}
	hub.register(c)
	return c
}

type recordingRelayPublisher struct {
	scopeType string
	scopeID   string
	exclude   string
	frame     []byte
	eventID   string
}

func (r *recordingRelayPublisher) PublishWithID(scopeType, scopeID, exclude string, frame []byte, id string) error {
	r.scopeType = scopeType
	r.scopeID = scopeID
	r.exclude = exclude
	r.frame = append([]byte(nil), frame...)
	r.eventID = id
	return nil
}

type localFirstDaemonRelayPublisher struct {
	t      *testing.T
	client *client

	called     bool
	scopeType  string
	scopeID    string
	exclude    string
	frame      []byte
	eventID    string
	localFrame []byte
}

func (p *localFirstDaemonRelayPublisher) PublishWithID(scopeType, scopeID, exclude string, frame []byte, id string) error {
	p.called = true
	p.scopeType = scopeType
	p.scopeID = scopeID
	p.exclude = exclude
	p.frame = append([]byte(nil), frame...)
	p.eventID = id

	select {
	case p.localFrame = <-p.client.send:
	default:
		p.t.Fatal("expected local fanout to happen before relay publish")
	}
	return nil
}
