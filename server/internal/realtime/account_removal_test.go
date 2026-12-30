package realtime

import (
	"context"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// An account:deleted or account:suspended frame in a user's scope closes every
// connection of that user on this node, in every workspace, and nobody else's.
// It arrives here both from the local fast path and from the relay, so the
// check sits in the user fanout.
func TestAccountEndedFrameClosesOnlyThatUsersConnections(t *testing.T) {
	for _, eventType := range []string{EventAccountDeleted, EventAccountSuspended} {
		hub := NewHub()
		newClient := func(userID, workspaceID string) *Client {
			c := &Client{hub: hub, send: make(chan []byte, 4), userID: userID, workspaceID: workspaceID}
			hub.registerClient(c)
			return c
		}
		endedA := newClient("ended-user", "ws-a")
		endedB := newClient("ended-user", "ws-b")
		other := newClient("other-user", "ws-a")

		hub.fanoutUser("ended-user", AccountEndedFrame(eventType, "ended-user"), "", "")

		for _, c := range []*Client{endedA, endedB} {
			if !c.stopped.Load() {
				t.Fatalf("%s: the account's connection is still open", eventType)
			}
		}
		if other.stopped.Load() {
			t.Fatalf("%s: another user's connection was closed", eventType)
		}
		if totalClients(hub) != 1 {
			t.Fatalf("%s: clients left = %d, want 1", eventType, totalClients(hub))
		}
	}
}

func TestAccountEndedFrameMustNameTheScopeUser(t *testing.T) {
	for _, eventType := range []string{EventAccountDeleted, EventAccountSuspended} {
		if isAccountEndedFrame("user-a", AccountEndedFrame(eventType, "user-b")) {
			t.Fatal("a frame for another user must not close this user's connections")
		}
		if isAccountEndedFrame("user-a", []byte(`{"type":"comment:created","payload":{"content":"`+eventType+`"}}`)) {
			t.Fatal("ordinary content mentioning the event name does not end the account's connections")
		}
		if !isAccountEndedFrame("user-a", AccountEndedFrame(eventType, "user-a")) {
			t.Fatalf("the %s frame was not recognized", eventType)
		}
	}
}

func TestAuthenticateTokenRejectsDeletedAndSuspendedAccounts(t *testing.T) {
	const userID = "1b4e28ba-2fa1-41d2-883f-0016d3cca427"
	for state, want := range map[auth.AccountState]struct {
		message string
		status  int
	}{
		auth.AccountDeleted:   {auth.AccountDeletedCode, 401},
		auth.AccountSuspended: {auth.AccountSuspendedError, 403},
	} {
		testutil.SetAccountState(t, userID, state)
		for name, token := range map[string]string{
			"jwt": makeTestTokenForUser(t, userID, "someone@example.com"),
			"pat": "mul_ended",
		} {
			uid, errMsg := authenticateToken(token, "", staticPATResolver{"mul_ended": userID}, context.Background())
			if uid != "" || !strings.Contains(errMsg, want.message) {
				t.Fatalf("%s %s: authenticateToken = %q, %q; want %q", state, name, uid, errMsg, want.message)
			}
			if got := handshakeAuthStatus(errMsg); got != want.status {
				t.Fatalf("%s %s: handshake status = %d, want %d", state, name, got, want.status)
			}
		}
	}
}
