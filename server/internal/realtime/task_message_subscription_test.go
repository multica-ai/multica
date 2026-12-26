package realtime

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// MUL-11279: a client that connects with task_messages=subscribed receives an
// issue run's task:message frames only while it is subscribed to that run.
// Every other frame, and every other client, is unchanged.

func taskMessageFrame(taskID, issueID string) []byte {
	frame, _ := json.Marshal(map[string]any{
		"type": "task:message",
		"payload": map[string]any{
			"task_id": taskID, "issue_id": issueID, "seq": 1, "type": "tool_use",
			// A nested object can carry the same bytes; only the top level counts.
			"input": map[string]any{"type": "task:message"},
		},
	})
	return frame
}

func TestIssueTaskMessageTask(t *testing.T) {
	for name, tc := range map[string]struct {
		frame []byte
		want  string
	}{
		"issue run":         {taskMessageFrame("task-1", "issue-1"), "task-1"},
		"chat run":          {taskMessageFrame("task-1", ""), ""},
		"other event":       {[]byte(`{"type":"issue:updated","payload":{"input":{"type":"task:message"},"task_id":"task-1","issue_id":"issue-1"}}`), ""},
		"not json":          {[]byte(`"type":"task:message"`), ""},
		"no marker at all":  {[]byte(`{"type":"task:progress","payload":{"task_id":"task-1"}}`), ""},
		"escaped in string": {[]byte(`{"type":"comment:created","payload":{"content":"\"type\":\"task:message\""}}`), ""},
	} {
		if got := issueTaskMessageTask(tc.frame); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestSubscribedClientsReceiveOnlyTheirRunsMessages(t *testing.T) {
	hub := NewHub()
	newClient := func(subscribed bool) *Client {
		c := &Client{hub: hub, send: make(chan []byte, 8), userID: testUserID, workspaceID: testWorkspaceID, subscribedTaskMessages: subscribed}
		hub.registerClient(c)
		return c
	}
	legacy, watching, elsewhere := newClient(false), newClient(true), newClient(true)
	watching.handleSubscribe(ScopeTask, "task-1") // no authorizer: allowed
	<-watching.send                               // subscribe_ack

	drain := func(c *Client) int {
		n := len(c.send)
		for range n {
			<-c.send
		}
		return n
	}
	for name, tc := range map[string]struct {
		frame                          []byte
		legacy, watching, elsewhereGot int
	}{
		"the watched run":   {taskMessageFrame("task-1", "issue-1"), 1, 1, 0},
		"another issue run": {taskMessageFrame("task-2", "issue-1"), 1, 0, 0},
		"a chat run":        {taskMessageFrame("task-3", ""), 1, 1, 1},
		"any other event":   {[]byte(`{"type":"issue:updated","payload":{}}`), 1, 1, 1},
	} {
		hub.BroadcastToWorkspace(testWorkspaceID, tc.frame)
		if got := drain(legacy); got != tc.legacy {
			t.Errorf("%s: legacy client got %d frames, want %d", name, got, tc.legacy)
		}
		if got := drain(watching); got != tc.watching {
			t.Errorf("%s: subscribed client got %d frames, want %d", name, got, tc.watching)
		}
		if got := drain(elsewhere); got != tc.elsewhereGot {
			t.Errorf("%s: unsubscribed client got %d frames, want %d", name, got, tc.elsewhereGot)
		}
	}

	// Unsubscribing stops the run's frames.
	watching.handleUnsubscribe(ScopeTask, "task-1")
	<-watching.send // unsubscribe_ack
	hub.BroadcastToWorkspace(testWorkspaceID, taskMessageFrame("task-1", "issue-1"))
	if got := drain(watching); got != 0 {
		t.Errorf("after unsubscribing the client got %d frames, want 0", got)
	}
}

// The connect-time flag, and a subscribe sent right after the handshake, both
// take effect: the client is registered before its first frame is read.
func TestHandleWebSocket_SubscribedTaskMessagesFromQuery(t *testing.T) {
	hub, server := newTestHub(t)
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws?workspace_id=" + testWorkspaceID + "&task_messages=subscribed"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	send := func(v any) {
		raw, _ := json.Marshal(v)
		if err := conn.WriteMessage(websocket.TextMessage, raw); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	send(map[string]any{"type": "auth", "payload": map[string]string{"token": makeTestToken(t)}})
	send(map[string]any{"type": "subscribe", "payload": map[string]string{"scope": ScopeTask, "id": "task-1"}})
	read := func() string {
		t.Helper()
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		return string(raw)
	}
	if got := read(); !strings.Contains(got, "auth_ack") {
		t.Fatalf("first frame = %s, want auth_ack", got)
	}
	if got := read(); !strings.Contains(got, "subscribe_ack") {
		t.Fatalf("second frame = %s, want subscribe_ack", got)
	}

	hub.BroadcastToWorkspace(testWorkspaceID, taskMessageFrame("task-2", "issue-1"))
	hub.BroadcastToWorkspace(testWorkspaceID, taskMessageFrame("task-1", "issue-1"))
	if got := read(); !strings.Contains(got, `"task_id":"task-1"`) {
		t.Fatalf("next frame = %s, want only the subscribed run's message", got)
	}
}
