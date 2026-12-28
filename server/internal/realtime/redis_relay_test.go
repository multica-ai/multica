package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	redismock "github.com/go-redis/redismock/v9"
	"github.com/redis/go-redis/v9"
)

func enabledTestRetentionConfig() StreamRetentionConfig {
	cfg := DefaultStreamRetentionConfig()
	cfg.StreamTTLEnabled = true
	return cfg
}

func TestNewRedisRelayWithClientsSeparatesBlockingReadPool(t *testing.T) {
	hub := NewHub()
	writeClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0"})
	readClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0"})
	t.Cleanup(func() {
		writeClient.Close()
		readClient.Close()
	})

	relay := NewRedisRelayWithClients(hub, writeClient, readClient)

	if relay.writeRDB != writeClient {
		t.Fatal("expected relay to use the write client for non-blocking Redis commands")
	}
	if relay.readRDB != readClient {
		t.Fatal("expected relay to reserve the read client for blocking XREADGROUP calls")
	}
}

func TestRedisRelayStopPreventsNewConsumers(t *testing.T) {
	hub := NewHub()
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0"})
	t.Cleanup(func() { client.Close() })

	relay := NewRedisRelay(hub, client)
	relay.Stop()
	relay.startConsumer(context.Background(), ScopeWorkspace, "workspace-1")

	relay.mu.Lock()
	consumerCount := len(relay.consumers)
	relay.mu.Unlock()
	if consumerCount != 0 {
		t.Fatalf("expected no consumers after Stop, got %d", consumerCount)
	}
	relay.Wait()
}

func TestRedisRelayStartsNoConsumerForTaskScope(t *testing.T) {
	hub := NewHub()
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0"})
	t.Cleanup(func() { client.Close() })

	relay := NewRedisRelay(hub, client)
	ctx, cancel := context.WithCancel(context.Background())
	relay.startConsumer(ctx, ScopeTask, "task-1")

	relay.mu.Lock()
	consumerCount := len(relay.consumers)
	relay.mu.Unlock()
	cancel()
	relay.Wait()
	if consumerCount != 0 {
		t.Fatalf("expected no consumer for a task scope, got %d", consumerCount)
	}
}

func TestRedisRelaySweepUsesExactTimeTrimAndRepairsTTL(t *testing.T) {
	M.Reset()
	t.Cleanup(M.Reset)
	hub := NewHub()
	attachRealtimeTestClient(hub, ScopeWorkspace, "workspace-1")
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	retention := enabledTestRetentionConfig()
	retention.StreamMaxLen = 321
	retention.TrimHorizon = 20 * time.Minute
	retention.StreamTTL = 30 * time.Minute
	retention.TTLRefreshInterval = time.Minute
	retention.MaintenanceInterval = 2 * time.Minute
	relay := NewRedisRelayWithClientsAndConfig(hub, rdb, rdb, retention)
	now := time.Date(2026, 8, 19, 10, 0, 0, 0, time.UTC)
	relay.now = func() time.Time { return now }
	relay.ttl.now = relay.now
	stream := StreamKey(ScopeWorkspace, "workspace-1")

	mock.ExpectXTrimMinID(stream, streamMinID(now, retention.TrimHorizon)).SetVal(7)
	mock.ExpectPTTL(stream).SetVal(-1)
	mock.ExpectPExpire(stream, retention.StreamTTL).SetVal(true)
	mock.ExpectZRemRangeByScore(NodesKey(ScopeWorkspace, "workspace-1"), "-inf", fmt.Sprintf("%f", float64(now.Unix()))).SetVal(1)
	mock.ExpectScan(0, "ws:scope:*:stream", legacyStreamScanCount).SetVal(nil, 0)

	relay.sweepLegacyStreams(context.Background())

	if got := M.RedisRelayStreamTrimmedTotal.Load(); got != 7 {
		t.Fatalf("trimmed total = %d, want 7", got)
	}
	if relay.retention.StreamMaxLen != 321 || relay.retention.MaintenanceInterval != 2*time.Minute {
		t.Fatalf("legacy relay did not retain shared config: %+v", relay.retention)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRedisRelaySweepRepairsInactiveLegacyStreamsIncrementally(t *testing.T) {
	M.Reset()
	t.Cleanup(M.Reset)
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	retention := enabledTestRetentionConfig()
	relay := NewRedisRelayWithClientsAndConfig(NewHub(), rdb, rdb, retention)
	now := time.Date(2026, 8, 19, 10, 0, 0, 0, time.UTC)
	relay.now = func() time.Time { return now }
	relay.ttl.now = relay.now
	stream := StreamKey(ScopeWorkspace, "inactive-workspace")

	mock.ExpectScan(0, "ws:scope:*:stream", legacyStreamScanCount).SetVal([]string{stream}, 42)
	mock.ExpectXTrimMinID(stream, streamMinID(now, retention.TrimHorizon)).SetVal(3)
	mock.ExpectPTTL(stream).SetVal(-1)
	mock.ExpectPExpire(stream, retention.StreamTTL).SetVal(true)

	relay.sweepLegacyStreams(context.Background())

	if relay.legacyScanCursor != 42 {
		t.Fatalf("scan cursor = %d, want 42", relay.legacyScanCursor)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRedisRelayCountsTTLRepairFailure(t *testing.T) {
	M.Reset()
	t.Cleanup(M.Reset)
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	retention := enabledTestRetentionConfig()
	relay := NewRedisRelayWithClientsAndConfig(NewHub(), rdb, rdb, retention)
	now := time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)
	relay.now = func() time.Time { return now }
	relay.ttl.now = relay.now
	stream := StreamKey(ScopeWorkspace, "workspace-without-ttl")

	mock.ExpectScan(0, "ws:scope:*:stream", legacyStreamScanCount).SetVal([]string{stream}, 0)
	mock.ExpectXTrimMinID(stream, streamMinID(now, retention.TrimHorizon)).SetVal(0)
	mock.ExpectPTTL(stream).SetVal(-1)
	mock.ExpectPExpire(stream, retention.StreamTTL).SetErr(errors.New("PEXPIRE denied"))

	relay.sweepLegacyStreams(context.Background())

	if got := M.RedisRelayStreamsWithoutTTL.Load(); got != 1 {
		t.Fatalf("streams without TTL = %d, want 1", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRedisRelayCompleteScanPrunesMissingTTLForDeletedStreams(t *testing.T) {
	M.Reset()
	t.Cleanup(M.Reset)
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	retention := enabledTestRetentionConfig()
	relay := NewRedisRelayWithClientsAndConfig(NewHub(), rdb, rdb, retention)
	relay.streamsWithoutTTL[StreamKey(ScopeWorkspace, "deleted")] = struct{}{}
	M.SetRedisStreamsWithoutTTL("legacy", 1)

	mock.ExpectScan(0, "ws:scope:*:stream", legacyStreamScanCount).SetVal(nil, 0)
	relay.sweepLegacyStreams(context.Background())

	if got := M.RedisRelayStreamsWithoutTTL.Load(); got != 0 {
		t.Fatalf("streams without TTL after full scan = %d, want 0", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRedisRelayEnsureConsumerGroupIgnoresBusyGroup(t *testing.T) {
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	relay := NewRedisRelay(NewHub(), rdb)

	mock.ExpectXGroupCreateMkStream("stream", "group", "$").SetErr(errors.New("BUSYGROUP Consumer Group name already exists"))
	if err := relay.ensureConsumerGroup(context.Background(), "stream", "group", "$"); err != nil {
		t.Fatalf("BUSYGROUP should be ignored: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDualWriteBroadcasterFansOutLocallyBeforePublishing(t *testing.T) {
	hub := NewHub()
	client := attachRealtimeTestClient(hub, ScopeWorkspace, "workspace-1")
	publisher := &localFirstPublisher{t: t, client: client}
	broadcaster := newDualWriteBroadcaster(hub, publisher)
	message := []byte(`{"type":"issue:updated"}`)

	broadcaster.BroadcastToScope(ScopeWorkspace, "workspace-1", message)

	if !publisher.called {
		t.Fatal("expected relay publish to be invoked")
	}
	if publisher.scopeType != ScopeWorkspace || publisher.scopeID != "workspace-1" {
		t.Fatalf("unexpected relay scope: %s/%s", publisher.scopeType, publisher.scopeID)
	}
	if string(publisher.frame) != string(message) {
		t.Fatalf("expected relay payload to remain unchanged, got %s", publisher.frame)
	}

	var localFrame map[string]any
	if err := json.Unmarshal(publisher.localFrame, &localFrame); err != nil {
		t.Fatalf("local frame is not JSON: %v", err)
	}
	if localFrame["event_id"] != publisher.eventID {
		t.Fatalf("expected local frame event_id %q, got %v", publisher.eventID, localFrame["event_id"])
	}

	hub.BroadcastToScopeDedup(ScopeWorkspace, "workspace-1", injectEventID(message, publisher.eventID), publisher.eventID)
	select {
	case duplicate := <-client.send:
		t.Fatalf("expected redis loopback to dedup, got duplicate %s", duplicate)
	case <-time.After(20 * time.Millisecond):
	}
}

func attachRealtimeTestClient(hub *Hub, scopeType, scopeID string) *Client {
	client := &Client{
		send:          make(chan []byte, 2),
		workspaceID:   "workspace-1",
		userID:        "user-1",
		subscriptions: map[scopeKey]bool{},
	}
	key := sk(scopeType, scopeID)
	client.subscriptions[key] = true

	hub.mu.Lock()
	hub.clients[client] = true
	hub.rooms[key] = map[*Client]bool{client: true}
	hub.mu.Unlock()

	return client
}

type localFirstPublisher struct {
	t      *testing.T
	client *Client

	called     bool
	scopeType  string
	scopeID    string
	exclude    string
	frame      []byte
	eventID    string
	localFrame []byte
}

func (p *localFirstPublisher) PublishWithID(scopeType, scopeID, exclude string, frame []byte, id string) error {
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

func TestInjectEventIDPreservesExistingKeys(t *testing.T) {
	cases := []struct {
		name    string
		frame   string
		eventID string
		wantID  string
		rawSame bool
	}{
		{
			name:    "normal object",
			frame:   `{"type":"issue:updated","payload":{"id":"1"}}`,
			eventID: "01TESTID",
			wantID:  "01TESTID",
		},
		{
			name:    "empty object",
			frame:   `{}`,
			eventID: "01EMPTY",
			wantID:  "01EMPTY",
		},
		{
			name:    "empty object with whitespace",
			frame:   `{ }`,
			eventID: "01SPACE",
			wantID:  "01SPACE",
		},
		{
			name:    "escaped event_id key",
			frame:   `{"event\u005fid":"existing","type":"issue:updated"}`,
			eventID: "01NEW",
			rawSame: true,
		},
		{
			name:    "existing first event_id",
			frame:   `{"event_id":"existing","type":"issue:updated"}`,
			eventID: "01NEW",
			wantID:  "existing",
			rawSame: true,
		},
		{
			name:    "existing non-first event_id",
			frame:   `{"type":"issue:updated","event_id":"existing"}`,
			eventID: "01NEW",
			wantID:  "existing",
			rawSame: true,
		},
		{
			name:    "payload mentioning event_id still injects top-level event_id",
			frame:   `{"type":"comment:created","payload":{"content":"literal \"event_id\" in body"}}`,
			eventID: "01BODY",
			wantID:  "01BODY",
		},
		{
			name:    "invalid json returned unchanged",
			frame:   `{broken`,
			eventID: "01BAD",
			rawSame: true,
		},
		{
			name:    "empty event id returns unchanged",
			frame:   `{"type":"issue:updated"}`,
			eventID: "",
			rawSame: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := []byte(tc.frame)
			got := injectEventID(in, tc.eventID)
			if tc.rawSame {
				if string(got) != tc.frame {
					t.Fatalf("got %q, want unchanged %q", string(got), tc.frame)
				}
				return
			}
			var decoded map[string]any
			if err := json.Unmarshal(got, &decoded); err != nil {
				t.Fatalf("injected frame is invalid JSON (%s): %v", string(got), err)
			}
			if decoded["event_id"] != tc.wantID {
				t.Fatalf("event_id = %v, want %q (frame: %s)", decoded["event_id"], tc.wantID, string(got))
			}
		})
	}
}

func TestDeliverEnvelopeSkipsUnsubscribedScopes(t *testing.T) {
	hub := NewHub()
	// Empty hub: workspace, user, and global envelopes should short-circuit cleanly.
	deliverEnvelope(hub, nil, nil, envelope{
		EventID:     "ev-1",
		Scope:       ScopeWorkspace,
		ScopeID:     "ws-empty",
		PayloadJSON: `{"type":"issue:updated"}`,
	})
	deliverEnvelope(hub, nil, nil, envelope{
		EventID:     "ev-2",
		Scope:       ScopeUser,
		ScopeID:     "user-empty",
		PayloadJSON: `{"type":"inbox:new"}`,
	})
	deliverEnvelope(hub, nil, nil, envelope{
		EventID:     "ev-3",
		Scope:       "global",
		ScopeID:     "all",
		PayloadJSON: `{"type":"daemon:register"}`,
	})

	// Subscribed client still receives delivered envelope with injected event_id.
	client := attachRealtimeTestClient(hub, ScopeWorkspace, "ws-active")
	deliverEnvelope(hub, nil, nil, envelope{
		EventID:     "ev-4",
		Scope:       ScopeWorkspace,
		ScopeID:     "ws-active",
		PayloadJSON: `{"type":"issue:updated"}`,
	})
	select {
	case msg := <-client.send:
		var decoded map[string]any
		if err := json.Unmarshal(msg, &decoded); err != nil {
			t.Fatalf("delivered frame invalid JSON: %v", err)
		}
		if decoded["event_id"] != "ev-4" {
			t.Fatalf("event_id = %v, want ev-4", decoded["event_id"])
		}
	case <-time.After(time.Second):
		t.Fatal("expected subscribed client to receive delivered envelope")
	}
}

func TestDeliverEnvelopeFiltersSpacedTaskMessage(t *testing.T) {
	hub := NewHub()
	client := attachRealtimeTestClient(hub, ScopeWorkspace, "ws")
	client.subscribedTaskMessages = true
	ev := envelope{EventID: "first", Scope: ScopeWorkspace, ScopeID: "ws",
		PayloadJSON: `{"type": "task:message", "payload": {"task_id":"run","issue_id":"issue"}}`}
	deliverEnvelope(hub, nil, nil, ev)
	if len(client.send) != 0 {
		t.Fatal("received a message without a task subscription")
	}
	client.subscriptions[sk(ScopeTask, "run")] = true
	ev.EventID = "second"
	deliverEnvelope(hub, nil, nil, ev)
	if len(client.send) != 1 {
		t.Fatal("missing message after subscribing")
	}
}

func BenchmarkDeliverEmptyWorkspace(b *testing.B) {
	hub := NewHub()
	ev := envelope{EventID: "event", Scope: ScopeWorkspace, ScopeID: "ws",
		PayloadJSON: `{"type":"task:message","payload":{"content":"` + strings.Repeat("x", 64<<10) + `"}}`}
	b.ReportAllocs()
	for b.Loop() {
		deliverEnvelope(hub, nil, nil, ev)
	}
}

func TestDualWriteEmptyRoomStillPublishes(t *testing.T) {
	hub := NewHub()
	relay := &recordingManagedRelay{}
	message := []byte(`{"type":"issue:updated"}`)
	if hub.needsLocalDelivery(ScopeWorkspace, "empty", frameContains(message)) {
		t.Fatal("ordinary frame should skip the empty local room")
	}
	newDualWriteBroadcaster(hub, relay).BroadcastToWorkspace("empty", message)
	if len(relay.calls) != 1 || relay.calls[0].frame != string(message) || relay.calls[0].eventID == "" {
		t.Fatal("expected one relay publish with the original frame and an event ID")
	}
}

func TestAccountDeletionWithoutUserRoom(t *testing.T) {
	for _, via := range []string{"redis", "dual-write"} {
		t.Run(via, func(t *testing.T) {
			hub := NewHub()
			client := attachRealtimeTestClient(hub, ScopeWorkspace, "workspace-1")
			frame := AccountDeletedFrame(client.userID)
			if via == "redis" {
				deliverEnvelope(hub, nil, nil, envelope{Scope: ScopeUser, ScopeID: client.userID, EventID: "delete", PayloadJSON: string(frame)})
			} else {
				newDualWriteBroadcaster(hub, &recordingManagedRelay{}).SendToUser(client.userID, frame)
			}
			if !client.stopped.Load() {
				t.Fatal("connection remained open after account deletion")
			}
		})
	}
}

func TestRedisRelayStopConsumerSkipsActiveLocalRoom(t *testing.T) {
	hub := NewHub()
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0"})
	t.Cleanup(func() { client.Close() })
	relay := NewRedisRelay(hub, client)

	sub := &Client{hub: hub, workspaceID: "ws-1", userID: "u-1", send: make(chan []byte, 4)}
	hub.mu.Lock()
	hub.clients[sub] = true
	hub.mu.Unlock()
	hub.subscribe(sub, ScopeWorkspace, "ws-1")

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	relay.mu.Lock()
	relay.consumers[sk(ScopeWorkspace, "ws-1")] = &scopeConsumer{cancel: cancel, done: make(chan struct{})}
	relay.mu.Unlock()

	relay.stopConsumer(ScopeWorkspace, "ws-1")

	relay.mu.Lock()
	_, stillPresent := relay.consumers[sk(ScopeWorkspace, "ws-1")]
	relay.mu.Unlock()
	if !stillPresent || ctx.Err() != nil {
		t.Fatalf("stopConsumer canceled active room: stillPresent=%v ctxErr=%v", stillPresent, ctx.Err())
	}
}

type noopAuthorizer struct{}

func (noopAuthorizer) AuthorizeScope(context.Context, string, string, string, string) (bool, error) {
	return true, nil
}

func TestHubSetAuthorizerConcurrentWithHandleSubscribe(t *testing.T) {
	hub := NewHub()
	c := &Client{
		hub:         hub,
		workspaceID: "ws-1",
		userID:      "u-1",
		send:        make(chan []byte, 64),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			hub.SetAuthorizer(noopAuthorizer{})
			hub.SetAuthorizer(nil)
		}
	}()
	for range 50 {
		c.handleSubscribe(ScopeTask, "task-1")
	}
	<-done
}
