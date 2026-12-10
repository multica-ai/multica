package realtime

import (
	"context"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
)

// An account:deleted frame in a user's scope closes every connection of that
// user on this node, in every workspace, and nobody else's. It arrives here
// both from the local fast path and from the relay, so the check sits in the
// user fanout.
func TestAccountDeletedFrameClosesOnlyThatUsersConnections(t *testing.T) {
	hub := NewHub()
	newClient := func(userID, workspaceID string) *Client {
		c := &Client{hub: hub, send: make(chan []byte, 4), userID: userID, workspaceID: workspaceID}
		hub.registerClient(c)
		return c
	}
	deletedA := newClient("deleted-user", "ws-a")
	deletedB := newClient("deleted-user", "ws-b")
	other := newClient("other-user", "ws-a")

	hub.fanoutUser("deleted-user", AccountDeletedFrame("deleted-user"), "", "")

	for _, c := range []*Client{deletedA, deletedB} {
		if !c.stopped.Load() {
			t.Fatal("deleted user's connection is still open")
		}
	}
	if other.stopped.Load() {
		t.Fatal("another user's connection was closed")
	}
	if totalClients(hub) != 1 {
		t.Fatalf("clients left = %d, want 1", totalClients(hub))
	}
}

func TestAccountDeletedFrameMustNameTheScopeUser(t *testing.T) {
	if isAccountDeletedFrame("user-a", AccountDeletedFrame("user-b")) {
		t.Fatal("a frame for another user must not close this user's connections")
	}
	if isAccountDeletedFrame("user-a", []byte(`{"type":"comment:created","payload":{"content":"account:deleted"}}`)) {
		t.Fatal("ordinary content mentioning the event name is not a deletion frame")
	}
	if !isAccountDeletedFrame("user-a", AccountDeletedFrame("user-a")) {
		t.Fatal("the deletion frame was not recognized")
	}
}

func TestAuthenticateTokenRejectsDeletedAccount(t *testing.T) {
	const userID = "1b4e28ba-2fa1-41d2-883f-0016d3cca427"
	prev := auth.ActiveAccountStates()
	auth.SetAccountStates(auth.NewAccountStates(nil, func(context.Context, string) (bool, error) { return true, nil }))
	t.Cleanup(func() { auth.SetAccountStates(prev) })

	for name, token := range map[string]string{
		"jwt": makeTestTokenForUser(t, userID, "deleted@example.com"),
		"pat": "mul_deleted",
	} {
		uid, errMsg := authenticateToken(token, "", staticPATResolver{"mul_deleted": userID}, context.Background())
		if uid != "" || !strings.Contains(errMsg, auth.AccountDeletedCode) {
			t.Fatalf("%s: authenticateToken = %q, %q; want the account_deleted error", name, uid, errMsg)
		}
		if got := handshakeAuthStatus(errMsg); got != 401 {
			t.Fatalf("%s: handshake status = %d, want 401", name, got)
		}
	}
}
