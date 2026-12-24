package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/securityaudit"
)

func securityAuditCtx(ctx context.Context, cred middleware.CredentialType, userID string) context.Context {
	meta := &middleware.RequestMeta{ClientIP: netip.MustParseAddr("198.51.100.20"), PeerIP: netip.MustParseAddr("10.1.2.3"), UserAgent: "audit-test"}
	ctx = middleware.WithRequestMeta(ctx, meta)
	p := middleware.Principal{CredentialType: cred, CredentialRef: "ref-" + string(cred), UserID: userID}
	if cred == middleware.CredentialSessionCookie || cred == middleware.CredentialSessionBearer {
		p.Client = auth.SessionClientLogin
	}
	return middleware.WithPrincipal(ctx, p)
}

func securityAuditRequest(t *testing.T, cred middleware.CredentialType, path string, params ...string) *http.Request {
	t.Helper()
	req := newRequest(http.MethodGet, path, nil)
	if len(params) > 0 {
		req = withURLParams(req, params...)
	}
	return req.WithContext(securityAuditCtx(req.Context(), cred, testUserID))
}

// recordTestEvent writes one row for the handler fixture workspace and returns
// its target_id, a unique marker the test can filter on.
func recordTestEvent(t *testing.T, ev securityaudit.Event) string {
	t.Helper()
	if ev.TargetID == "" {
		ev.TargetID = "test-" + uuid.NewString()
	}
	if ev.WorkspaceID == "" {
		ev.WorkspaceID = testWorkspaceID
	}
	ctx := securityAuditCtx(context.Background(), middleware.CredentialSessionCookie, testUserID)
	if err := securityaudit.Record(ctx, testHandler.Queries, ev); err != nil {
		t.Fatalf("record: %v", err)
	}
	return ev.TargetID
}

func TestSecurityAuditTrailIsAppendOnly(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	marker := recordTestEvent(t, securityaudit.Event{Action: "test.append_only", TargetType: "test"})

	if _, err := testPool.Exec(ctx, `UPDATE security_audit_event SET action = 'tampered' WHERE target_id = $1`, marker); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("UPDATE was not rejected: %v", err)
	}
	if _, err := testPool.Exec(ctx, `DELETE FROM security_audit_event WHERE target_id = $1`, marker); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("DELETE was not rejected: %v", err)
	}

	var actorID, email, ip, ua, cred string
	if err := testPool.QueryRow(ctx, `
		SELECT actor_id::text, actor_email, host(client_ip), user_agent, credential_type
		FROM security_audit_event WHERE target_id = $1`, marker).Scan(&actorID, &email, &ip, &ua, &cred); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if actorID != testUserID || email != handlerTestEmail || ip != "198.51.100.20" || ua != "audit-test" || cred != "session_cookie" {
		t.Fatalf("row = %s %s %s %s %s", actorID, email, ip, ua, cred)
	}
}

func TestSecurityAuditRetentionAndAnonymization(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	actor := uuid.New()
	oldMarker, newMarker := "old-"+uuid.NewString(), "new-"+uuid.NewString()
	oldAt := time.Now().Add(-400 * 24 * time.Hour)
	oldID, err := uuid.NewV7FromReader(strings.NewReader(strings.Repeat("x", 64)))
	if err != nil {
		t.Fatal(err)
	}
	// Give the old row a v7 id from its own time, as the writer would have.
	ms := uint64(oldAt.UnixMilli())
	for i := 5; i >= 0; i-- {
		oldID[i] = byte(ms)
		ms >>= 8
	}
	for _, row := range []struct {
		id     uuid.UUID
		at     time.Time
		marker string
	}{{oldID, oldAt, oldMarker}, {uuid.Must(uuid.NewV7()), time.Now(), newMarker}} {
		if _, err := testPool.Exec(ctx, `
			INSERT INTO security_audit_event (id, occurred_at, actor_type, actor_id, actor_email, user_agent, action, target_id)
			VALUES ($1, $2, 'member', $3, 'gone@example.test', 'ua', 'test.retention', $4)`,
			row.id, row.at, actor, row.marker); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}

	deleted, err := securityaudit.PruneBatch(ctx, testHandler.Queries, 5000)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if deleted < 1 {
		t.Fatalf("prune deleted %d rows", deleted)
	}
	var n int
	testPool.QueryRow(ctx, `SELECT count(*) FROM security_audit_event WHERE target_id = $1`, oldMarker).Scan(&n)
	if n != 0 {
		t.Fatal("row past retention survived pruning")
	}
	testPool.QueryRow(ctx, `SELECT count(*) FROM security_audit_event WHERE target_id = $1`, newMarker).Scan(&n)
	if n != 1 {
		t.Fatal("row inside retention was pruned")
	}

	if _, err := testPool.Exec(ctx, `INSERT INTO security_seen_ip (user_id, workspace_id, ip_key) VALUES ($1, $2, '192.0.2.1')`, actor, uuid.New()); err != nil {
		t.Fatal(err)
	}
	// Only a deleted account can be anonymized.
	if err := securityaudit.AnonymizeActor(ctx, testPool, pgtype.UUID{Bytes: actor, Valid: true}); err == nil {
		t.Fatal("anonymized the trail of an account that does not exist as deleted")
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO "user" (id, name, email, deleted_at) VALUES ($1, '', $2, now())`, actor, "deleted-"+actor.String()+"@deleted.invalid"); err != nil {
		t.Fatalf("tombstone: %v", err)
	}
	t.Cleanup(func() { _, _ = testPool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, actor) })
	if err := securityaudit.AnonymizeActor(ctx, testPool, pgtype.UUID{Bytes: actor, Valid: true}); err != nil {
		t.Fatalf("anonymize: %v", err)
	}
	var email, ua *string
	var actorID string
	if err := testPool.QueryRow(ctx, `SELECT actor_id::text, actor_email, user_agent FROM security_audit_event WHERE target_id = $1`, newMarker).Scan(&actorID, &email, &ua); err != nil {
		t.Fatal(err)
	}
	if actorID != actor.String() || email != nil || ua != nil {
		t.Fatalf("after anonymize: actor=%s email=%v ua=%v", actorID, email, ua)
	}
	testPool.QueryRow(ctx, `SELECT count(*) FROM security_seen_ip WHERE user_id = $1`, actor).Scan(&n)
	if n != 0 {
		t.Fatal("address history survived account anonymization")
	}
}

func TestSecurityObserverColdStartAndIPv6Prefix(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	obs := securityaudit.NewObserver(testHandler.Queries)
	user, ws := uuid.NewString(), uuid.NewString()

	s, err := obs.Observe(ctx, user, ws, netip.MustParseAddr("192.0.2.10"))
	if err != nil || !s.First || s.New {
		t.Fatalf("first address = %+v, %v (want First, not New)", s, err)
	}
	s, _ = obs.Observe(ctx, user, ws, netip.MustParseAddr("192.0.2.11"))
	if !s.First || s.New {
		t.Fatalf("second address on day one = %+v (cold start must not flag it)", s)
	}

	if _, err := testPool.Exec(ctx, `UPDATE security_seen_ip SET first_seen_at = now() - interval '3 days' WHERE user_id = $1`, user); err != nil {
		t.Fatal(err)
	}
	s, _ = obs.Observe(ctx, user, ws, netip.MustParseAddr("2001:db8:5:6::1"))
	if !s.First || !s.New {
		t.Fatalf("new address after the cold start = %+v, want New", s)
	}
	fresh := securityaudit.NewObserver(testHandler.Queries) // bypass the in-process cache
	s, _ = fresh.Observe(ctx, user, ws, netip.MustParseAddr("2001:db8:5:6:aaaa::9"))
	if s.First {
		t.Fatal("another address in the same IPv6 /64 must not count as new")
	}
}

func TestSecurityAuditSeverityEscalatesOnNewAddress(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM security_seen_ip WHERE user_id = $1 AND workspace_id = $2`, testUserID, testWorkspaceID)
	})
	testPool.Exec(ctx, `DELETE FROM security_seen_ip WHERE user_id = $1 AND workspace_id = $2`, testUserID, testWorkspaceID)

	// Known address only: a sensitive action keeps its base severity.
	if _, err := testPool.Exec(ctx, `INSERT INTO security_seen_ip (user_id, workspace_id, ip_key, first_seen_at) VALUES ($1, $2, '198.51.100.20', now() - interval '3 days')`, testUserID, testWorkspaceID); err != nil {
		t.Fatal(err)
	}
	known := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionAgentEnvRevealed, TargetType: "agent"})

	// The request address becomes new: same user, another address older than 24h.
	testPool.Exec(ctx, `UPDATE security_seen_ip SET ip_key = '203.0.113.99' WHERE user_id = $1 AND workspace_id = $2`, testUserID, testWorkspaceID)
	fresh := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionAgentEnvRevealed, TargetType: "agent"})
	plain := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionAgentArchived, TargetType: "agent"})

	for marker, want := range map[string]string{known: "medium", fresh: "high", plain: "info"} {
		var got string
		testPool.QueryRow(ctx, `SELECT severity FROM security_audit_event WHERE target_id = $1`, marker).Scan(&got)
		if got != want {
			t.Errorf("severity of %s = %s, want %s", marker, got, want)
		}
	}
}

func TestMySecurityEventsRequireABrowserSignInSession(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	const path = "/api/me/security-events"
	for _, cred := range []middleware.CredentialType{middleware.CredentialSessionBearer, middleware.CredentialPAT, middleware.CredentialMCPOAuth, middleware.CredentialTaskToken, middleware.CredentialDaemonToken} {
		w := httptest.NewRecorder()
		testHandler.ListMySecurityEvents(w, securityAuditRequest(t, cred, path))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", cred, w.Code)
		}
	}
	for client, want := range map[string]int{
		auth.SessionClientLogin:      http.StatusOK,
		auth.SessionClientLoginToken: http.StatusForbidden,
		auth.SessionClientCLICode:    http.StatusForbidden,
		auth.SessionClientHandoff:    http.StatusForbidden,
		"":                           http.StatusForbidden,
	} {
		req := securityAuditRequest(t, middleware.CredentialSessionCookie, path)
		p, _ := middleware.PrincipalFromContext(req.Context())
		p.Client = client
		w := httptest.NewRecorder()
		testHandler.ListMySecurityEvents(w, req.WithContext(middleware.WithPrincipal(req.Context(), p)))
		if w.Code != want {
			t.Errorf("cookie session issued as %q: status %d, want %d", client, w.Code, want)
		}
	}
}

func TestListMySecurityEventsReturnsOnlyOwnAccountEvents(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	mine := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionLoginSucceeded, WorkspaceID: "", TargetType: "test"})
	// recordTestEvent defaults the workspace; write the account-level row directly.
	ctx := securityAuditCtx(context.Background(), middleware.CredentialSessionCookie, testUserID)
	accountMarker := "acct-" + uuid.NewString()
	if err := securityaudit.Record(ctx, testHandler.Queries, securityaudit.Event{Action: securityaudit.ActionLoginSucceeded, TargetType: "test", TargetID: accountMarker}); err != nil {
		t.Fatal(err)
	}
	other := "other-" + uuid.NewString()
	if err := securityaudit.Record(context.Background(), testHandler.Queries, securityaudit.Event{
		Action: securityaudit.ActionLoginSucceeded, ActorType: securityaudit.ActorMember, ActorID: uuid.NewString(), TargetType: "test", TargetID: other,
	}); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	testHandler.ListMySecurityEvents(w, securityAuditRequest(t, middleware.CredentialSessionCookie, "/api/me/security-events"))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, accountMarker) {
		t.Fatal("own account-level event missing")
	}
	if strings.Contains(body, other) || strings.Contains(body, mine) {
		t.Fatal("response includes another user's event or a workspace event")
	}
}
