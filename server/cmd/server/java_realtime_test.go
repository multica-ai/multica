package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/oklog/ulid/v2"
	"github.com/redis/go-redis/v9"
)

// TestJavaBackendPrivateRelay uses a dedicated disposable Redis database, shared
// only with this Java listener. One shard gives a total order across audiences.
func TestJavaBackendPrivateRelay(t *testing.T) {
	direct := nativeJava(t)
	url := os.Getenv("MULTICA_TEST_JAVA_RELAY_REDIS_URL")
	if url == "" {
		t.Skip("requires a local Redis database shared with the Java relay")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal("invalid Redis URL")
	}
	host, _, err := net.SplitHostPort(opts.Addr)
	if err != nil || opts.DB == 0 || (host != "localhost" && host != "127.0.0.1" && host != "::1") {
		t.Fatal("use an isolated nonzero loopback Redis database for relay tests")
	}
	client := redis.NewClient(opts)
	t.Cleanup(func() { client.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	hub := realtime.NewHub()
	go hub.Run()
	bus := events.New()
	relay := realtime.NewShardedStreamRelay(hub, client, nil, realtime.ShardedStreamRelayConfig{
		Shards: 1, ReadBlock: 150 * time.Millisecond,
	})
	registerListeners(bus, relay)
	router, _ := NewRouterWithOptions(testPool, hub, bus, analytics.NoopClient{}, nil, RouterOptions{})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	relay.Start(ctx)
	t.Cleanup(func() {
		cancel()
		relay.Stop()
		relay.Wait()
		if err := client.Del(context.Background(), realtime.HeartbeatKey(relay.NodeID())).Err(); err != nil {
			t.Error(err)
		}
	})

	fx := workspaceFixture(t)
	// Shard startup replays recent writes, including those of the shared router
	// fixture. Use fresh accounts on both sides of the privacy assertion.
	user := fx.User(t, "Reader", uuid.NewString()+"@example.test")
	observer := fx.User(t, "Observer", uuid.NewString()+"@example.test")
	second := fx.Workspace(t, "Second", "second-"+uuid.NewString())
	fx.Member(t, testWorkspaceID, user, "member")
	fx.Member(t, testWorkspaceID, observer, "member")
	fx.Member(t, second, user, "owner")
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), "DELETE FROM issue_view_preference WHERE workspace_id=$1 AND user_id=$2", testWorkspaceID, user); err != nil {
			t.Error(err)
		}
	})
	issue := fx.Issue(t, "Private updates")
	t.Cleanup(func() {
		for _, table := range []string{"issue_unread", "pinned_item"} {
			if _, err := testPool.Exec(context.Background(), "DELETE FROM "+table+" WHERE workspace_id=$1 AND user_id=$2", testWorkspaceID, user); err != nil {
				t.Error(err)
			}
		}
	})
	first, token := realtimeMembershipConn(t, server, user, testWorkspaceID)
	another, _ := realtimeMembershipConn(t, server, user, testWorkspaceID)
	otherUser, _ := realtimeMembershipConn(t, server, observer, testWorkspaceID)
	otherWorkspace, _ := realtimeMembershipConn(t, server, user, second)
	receive := func(conn *websocket.Conn, eventType string) map[string]any {
		t.Helper()
		conn.SetReadDeadline(time.Now().Add(time.Minute))
		var frame map[string]any
		if err := conn.ReadJSON(&frame); err != nil {
			t.Fatal(err)
		}
		if frame["type"] != eventType {
			t.Fatalf("got event %v, want %s", frame["type"], eventType)
		}
		return frame
	}
	// A marker in the same stream makes absence observable without a timing assumption.
	seen := make(map[string]bool)
	expect := func(event string, payload map[string]any, account bool) {
		t.Helper()
		for _, recipient := range []string{
			realtime.WorkspaceMemberScopeID(testWorkspaceID, user),
			realtime.WorkspaceMemberScopeID(testWorkspaceID, observer),
			realtime.WorkspaceMemberScopeID(second, user),
		} {
			if err := relay.PublishWithID(realtime.ScopeWorkspaceMember, recipient, "", []byte(`{"type":"test:barrier"}`), ulid.Make().String()); err != nil {
				t.Fatal(err)
			}
		}
		frame := receive(first, event)
		if !reflect.DeepEqual(frame, receive(another, event)) {
			t.Fatal("the same update must have the same id and payload on both connections")
		}
		if account && !reflect.DeepEqual(frame, receive(otherWorkspace, event)) {
			t.Fatal("account updates must reach the same user's other workspace")
		}
		if event == protocol.EventInboxSnoozed || event == protocol.EventInboxUnsnoozed {
			// Go sends a second invalidation for clients that predate snoozing.
			refresh := receive(first, protocol.EventInboxBatchRead)
			if !reflect.DeepEqual(refresh["payload"], map[string]any{"recipient_id": user, "count": float64(0)}) ||
				!reflect.DeepEqual(refresh, receive(another, protocol.EventInboxBatchRead)) ||
				!reflect.DeepEqual(refresh, receive(otherWorkspace, protocol.EventInboxBatchRead)) {
				t.Fatal("inconsistent snooze refresh")
			}
		}
		for _, conn := range []*websocket.Conn{first, another, otherUser, otherWorkspace} {
			receive(conn, "test:barrier")
		}
		id, _ := frame["event_id"].(string)
		if _, err := ulid.ParseStrict(id); err != nil || seen[id] {
			t.Fatal("each change needs a fresh event id")
		}
		seen[id] = true
		if !reflect.DeepEqual(frame, map[string]any{"event_id": id, "type": event, "actor_id": user, "actor_type": "member", "payload": payload}) {
			t.Fatalf("unexpected %s event", event)
		}
	}
	for _, producer := range []http.Handler{router, direct} {
		write := func(method, path, body string, status int) *httptest.ResponseRecorder {
			t.Helper()
			rec := authenticatedRequest(producer, method, path, token, body)
			if rec.Code != status {
				t.Fatalf("%s %s returned %d, want %d", method, path, rec.Code, status)
			}
			return rec
		}
		write("PUT", "/api/issue-view-preferences", `{"scope_type":"my","prefs":{"sort":"`+uuid.NewString()+`"}}`, 200)
		expect(protocol.EventIssueViewPreferenceChanged, map[string]any{"scope_type": "my", "scope_id": user}, false)
		pin := write("POST", "/api/pins", `{"item_type":"issue","item_id":"`+issue+`"}`, 201)
		var created map[string]any
		if err := json.Unmarshal(pin.Body.Bytes(), &created); err != nil {
			t.Fatal(err)
		}
		expect(protocol.EventPinCreated, map[string]any{"pin": created}, false)
		reorder := map[string]any{"items": []any{map[string]any{"id": created["id"], "position": 0.75}}}
		body, err := json.Marshal(reorder)
		if err != nil {
			t.Fatal(err)
		}
		write("PUT", "/api/pins/reorder", string(body), 204)
		expect(protocol.EventPinReordered, reorder, false)
		write("DELETE", "/api/pins/issue/"+issue, "", 204)
		expect(protocol.EventPinDeleted, map[string]any{"item_type": "issue", "item_id": issue}, false)

		for _, action := range []string{"unread", "read"} {
			write("POST", "/api/issues/"+issue+"/"+action, "{}", 200)
			expect(protocol.EventIssueUnreadChanged, map[string]any{
				"workspace_id": testWorkspaceID, "recipient_id": user, "issue_id": issue, "unread": action == "unread",
			}, true)
		}
		item := fx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id": testWorkspaceID, "recipient_type": "member", "recipient_id": user, "issue_id": issue,
			"type": "new_comment", "title": "Snapshot", "actor_type": "system",
		})
		itemPath := "/api/inbox/" + item
		plain := map[string]any{"item_id": item, "recipient_id": user}
		group := map[string]any{"item_id": item, "recipient_id": user, "issue_id": issue}
		one := map[string]any{"recipient_id": user, "count": float64(1)}
		write("POST", itemPath+"/read", "{}", 200)
		expect(protocol.EventInboxRead, plain, true)
		write("POST", itemPath+"/unread", "{}", 200)
		expect(protocol.EventInboxUnread, plain, true)
		until := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
		write("POST", itemPath+"/snooze", `{"until":"`+until+`"}`, 200)
		expect(protocol.EventInboxSnoozed, map[string]any{
			"item_id": item, "recipient_id": user, "issue_id": issue, "snoozed_until": until,
		}, true)
		write("POST", itemPath+"/unsnooze", "{}", 200)
		expect(protocol.EventInboxUnsnoozed, group, true)
		write("POST", "/api/inbox/mark-all-read", "{}", 200)
		expect(protocol.EventInboxBatchRead, one, true)
		write("POST", itemPath+"/archive", "{}", 200)
		expect(protocol.EventInboxArchived, group, true)
		write("POST", itemPath+"/unarchive", "{}", 200)
		expect(protocol.EventInboxUnarchived, group, true)
		write("POST", "/api/inbox/archive-all", "{}", 200)
		expect(protocol.EventInboxBatchArchived, one, true)
		write("DELETE", itemPath, "", 200)
		expect(protocol.EventInboxDeleted, map[string]any{"item_id": item, "recipient_id": user, "count": float64(1)}, true)
	}
}
