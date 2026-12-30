package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/maintenance"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// suspensionFixture is an account holding one of each kind of credential.
type suspensionFixture struct {
	userID, email, workspaceID   string
	session, pat, daemonTokenRaw string
}

func newSuspensionFixture(t *testing.T) suspensionFixture {
	t.Helper()
	f := suspensionFixture{
		email:          "account-suspension-" + uuid.NewString()[:8] + "@example.test",
		pat:            "mul_" + uuid.NewString(),
		daemonTokenRaw: "mdt_" + uuid.NewString(),
	}
	f.userID = dbfx.User(t, "Suspension Test", f.email)
	dbfx.Cleanup(t, `DELETE FROM verification_code WHERE email = $1`, f.email)
	f.workspaceID = dbfx.Workspace(t, "Suspension", "account-suspension-"+uuid.NewString()[:8])
	dbfx.Member(t, f.workspaceID, f.userID, "owner")
	dbfx.Insert(t, "personal_access_token", testutil.Cols{
		"user_id": f.userID, "name": "suspension test", "token_hash": auth.HashToken(f.pat), "token_prefix": f.pat[:12],
	})
	dbfx.Insert(t, "daemon_token", testutil.Cols{
		"workspace_id": f.workspaceID, "daemon_id": "suspension-daemon", "owner_id": f.userID,
		"token_hash": auth.HashToken(f.daemonTokenRaw), "expires_at": time.Now().Add(time.Hour),
	})
	user, err := testHandler.Queries.GetUser(t.Context(), parseUUID(f.userID))
	if err != nil {
		t.Fatal(err)
	}
	if f.session, err = testHandler.issueJWT(user, auth.SessionClientLogin); err != nil {
		t.Fatal(err)
	}
	return f
}

// statuses authenticates with each credential through the real middleware.
func (f suspensionFixture) statuses() map[string]int {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	api := middleware.Auth(testHandler.Queries, nil, nil)(ok)
	daemon := middleware.DaemonAuth(testHandler.Queries, nil, nil)(ok)
	out := map[string]int{}
	for name, c := range map[string]struct {
		handler http.Handler
		token   string
	}{"session": {api, f.session}, "pat": {api, f.pat}, "daemon token": {daemon, f.daemonTokenRaw}} {
		w := httptest.NewRecorder()
		c.handler.ServeHTTP(w, testutil.WithHeaders(httptest.NewRequest(http.MethodGet, "/", nil), "Authorization", "Bearer "+c.token))
		out[name] = w.Code
	}
	return out
}

func (f suspensionFixture) want(t *testing.T, when string, session, pat, daemon int) {
	t.Helper()
	got := f.statuses()
	if got["session"] != session || got["pat"] != pat || got["daemon token"] != daemon {
		t.Fatalf("%s: statuses = %v, want session %d, pat %d, daemon token %d", when, got, session, pat, daemon)
	}
}

func TestSuspendAndUnsuspendAccount(t *testing.T) {
	installAccountStates(t)
	ctx := t.Context()
	f := newSuspensionFixture(t)
	var ended []events.Event
	testHandler.Bus.Subscribe(protocol.EventAccountSuspended, func(e events.Event) {
		if e.ActorID == f.userID {
			ended = append(ended, e)
		}
	})
	f.want(t, "before", 200, 200, 200)

	account, err := testHandler.SuspendAccount(ctx, maintenance.AccountRequest{Email: " " + f.email + " ", Actor: "operator", Reason: "abuse"})
	if err != nil {
		t.Fatal(err)
	}
	if account.UserID != f.userID || account.State != "suspended" || account.SuspendedAt == nil || account.SuspendedBy != "operator" || account.SuspendedReason != "abuse" || account.CredentialsRevoked {
		t.Fatalf("account = %+v", account)
	}
	f.want(t, "suspended", 403, 403, 403)
	if len(ended) != 1 || !slices.Equal(ended[0].Payload.(map[string]any)["workspace_ids"].([]string), []string{f.workspaceID}) {
		t.Fatalf("account:suspended events = %+v, want one naming the account's workspace", ended)
	}

	// No way back in: neither a new sign-in nor a second account on the address.
	testutil.Call(t, testHandler.SendCode, testutil.JSONRequest(http.MethodPost, "/auth/send-code", map[string]string{"email": f.email})).Want(http.StatusForbidden)
	if _, _, err := testHandler.findOrCreateUser(ctx, f.email); !errors.Is(err, auth.ErrAccountSuspended) {
		t.Fatalf("sign-in err = %v, want ErrAccountSuspended", err)
	}
	user, err := testHandler.Queries.GetUser(ctx, parseUUID(f.userID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testHandler.issueJWT(user, auth.SessionClientCLICode); !errors.Is(err, auth.ErrAccountSuspended) {
		t.Fatalf("issue session err = %v, want ErrAccountSuspended", err)
	}

	// Repeating it keeps the first record.
	again, err := testHandler.SuspendAccount(ctx, maintenance.AccountRequest{UserID: f.userID, Actor: "someone else", Reason: "again"})
	if err != nil || again.SuspendedBy != "operator" || again.SuspendedReason != "abuse" || !again.SuspendedAt.Equal(*account.SuspendedAt) {
		t.Fatalf("repeated suspension = %+v, %v; want the first record", again, err)
	}

	// Nothing was revoked, so lifting the suspension restores everything.
	account, err = testHandler.UnsuspendAccount(ctx, maintenance.AccountRequest{UserID: f.userID, Actor: "operator", Reason: "resolved"})
	if err != nil || account.State != "live" || account.SuspendedAt != nil || account.SuspendedBy != "" || account.SuspendedReason != "" {
		t.Fatalf("unsuspended account = %+v, %v", account, err)
	}
	f.want(t, "unsuspended", 200, 200, 200)

	// Revoking works on an account that is already suspended, and lasts.
	if _, err := testHandler.SuspendAccount(ctx, maintenance.AccountRequest{UserID: f.userID, Actor: "operator", Reason: "stolen"}); err != nil {
		t.Fatal(err)
	}
	account, err = testHandler.SuspendAccount(ctx, maintenance.AccountRequest{UserID: f.userID, Actor: "operator", Reason: "stolen", RevokeCredentials: true})
	if err != nil || !account.CredentialsRevoked {
		t.Fatalf("suspend and revoke = %+v, %v", account, err)
	}
	if _, err := testHandler.UnsuspendAccount(ctx, maintenance.AccountRequest{UserID: f.userID, Actor: "operator", Reason: "recovered"}); err != nil {
		t.Fatal(err)
	}
	f.want(t, "unsuspended after revoking", 200, 401, 401)
}

func TestAccountSuspensionRequests(t *testing.T) {
	f := newSuspensionFixture(t)
	ctx := t.Context()
	for name, tc := range map[string]struct {
		call func(context.Context, maintenance.AccountRequest) (maintenance.Account, error)
		req  maintenance.AccountRequest
		want error
	}{
		"no account":        {testHandler.GetAccount, maintenance.AccountRequest{}, maintenance.ErrInvalid},
		"both identifiers":  {testHandler.GetAccount, maintenance.AccountRequest{UserID: f.userID, Email: f.email}, maintenance.ErrInvalid},
		"malformed id":      {testHandler.GetAccount, maintenance.AccountRequest{UserID: "nope"}, maintenance.ErrInvalid},
		"unknown email":     {testHandler.GetAccount, maintenance.AccountRequest{Email: "nobody-" + f.email}, maintenance.ErrAccountNotFound},
		"no actor":          {testHandler.SuspendAccount, maintenance.AccountRequest{UserID: f.userID, Reason: "abuse"}, maintenance.ErrInvalid},
		"no reason":         {testHandler.UnsuspendAccount, maintenance.AccountRequest{UserID: f.userID, Actor: "operator", Reason: " "}, maintenance.ErrInvalid},
		"revoke on restore": {testHandler.UnsuspendAccount, maintenance.AccountRequest{UserID: f.userID, Actor: "operator", Reason: "x", RevokeCredentials: true}, maintenance.ErrInvalid},
	} {
		if _, err := tc.call(ctx, tc.req); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
	if account, err := testHandler.GetAccount(ctx, maintenance.AccountRequest{UserID: f.userID}); err != nil || account.State != "live" {
		t.Fatalf("after refused requests account = %+v, %v; want live", account, err)
	}
}

// A daemon's WebSocket authenticates once. Its claims and heartbeats must stop
// with the account, not with the connection.
func TestSuspendedAccountStopsAnOpenDaemonConnection(t *testing.T) {
	ctx := t.Context()
	runtimeID := createClaimReclaimRuntime(t, ctx, "Suspended owner rt")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Suspended owner agent")
	taskID := seedQueuedIssueTask(t, ctx, agentID, runtimeID, issueID)
	claimBody, _ := json.Marshal(map[string]any{"daemon_id": batchClaimTestDaemonID, "runtime_ids": []string{runtimeID}, "max_tasks": 1})

	// The account behind the connection is not the one the task runs for, so
	// only the connection's own check can refuse the claim.
	owner := dbfx.User(t, "Suspended owner", "suspended-owner-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, testWorkspaceID, owner, "member")
	dbfx.Exec(t, `UPDATE agent_runtime SET owner_id = $1, visibility = 'public' WHERE id = $2`, owner, runtimeID)
	for name, identity := range map[string]daemonws.ClientIdentity{
		"user credential": {UserID: owner},
		"daemon token":    {DaemonID: batchClaimTestDaemonID, DaemonTokenOwnerID: owner, WorkspaceID: testWorkspaceID},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.SetAccountState(t, owner, auth.AccountSuspended)
			status, _, err := testHandler.DaemonRPCHandler(ctx, identity, "tasks.claim", claimBody)
			if status != http.StatusForbidden || !errors.Is(err, auth.ErrAccountSuspended) {
				t.Fatalf("claim = %d, %v; want 403", status, err)
			}
			assertTaskStatus(t, ctx, taskID, "queued")

			lease := daemonws.NewRuntimeLease(testWorkspaceID, "online", time.Now(), true)
			lease.MarkMembershipVerified(time.Now().Add(-2 * daemonWSMembershipRecheckInterval))
			identity.RuntimeLeases = map[string]*daemonws.RuntimeLease{runtimeID: lease}
			identity.WorkspaceID = testWorkspaceID
			ack, err := testHandler.HandleDaemonWSHeartbeat(ctx, identity, runtimeID, protocol.DaemonHeartbeatRequestPayload{RuntimeID: runtimeID})
			if ack != nil || !errors.Is(err, auth.ErrAccountSuspended) {
				t.Fatalf("heartbeat = %+v, %v; want no acknowledgement", ack, err)
			}
		})
	}

	status, _, err := testHandler.DaemonRPCHandler(ctx, daemonws.ClientIdentity{UserID: owner}, "tasks.claim", claimBody)
	if err != nil || status != http.StatusOK {
		t.Fatalf("claim by the live account = %d, %v", status, err)
	}
	assertTaskStatus(t, ctx, taskID, "dispatched")
}
