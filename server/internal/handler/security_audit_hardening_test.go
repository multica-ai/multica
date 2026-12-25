package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A failed audit write inside a business transaction must not abort it,
// except for fail-closed actions.
func TestRecordIsolatesFailedWritesInTransaction(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := securityAuditCtx(context.Background(), middleware.CredentialSessionCookie, testUserID)
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := testHandler.Queries.WithTx(tx)

	// outcome violates the table's CHECK constraint: the write fails.
	bad := securityaudit.Event{WorkspaceID: testWorkspaceID, Action: "test.isolated", Outcome: "bogus", TargetID: "iso-" + uuid.NewString()}
	if err := securityaudit.Record(ctx, q, bad); err != nil {
		t.Fatalf("a non-fail-closed write returned %v", err)
	}
	good := "iso-ok-" + uuid.NewString()
	if err := securityaudit.Record(ctx, q, securityaudit.Event{WorkspaceID: testWorkspaceID, Action: "test.isolated", TargetID: good}); err != nil {
		t.Fatalf("write after an isolated failure: %v", err)
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM security_audit_event WHERE target_id = $1`, good).Scan(&n); err != nil || n != 1 {
		t.Fatalf("transaction unusable after a failed audit write: n=%d err=%v", n, err)
	}

	failClosed := securityaudit.Event{WorkspaceID: testWorkspaceID, Action: securityaudit.ActionAgentEnvRevealed, Outcome: "bogus"}
	if err := securityaudit.Record(ctx, q, failClosed); err == nil {
		t.Fatal("a fail-closed write must return its error")
	}
}

// Only the owner-run maintenance functions get past the append-only guard,
// and even the owner is held to what retention and anonymization need.
func TestAuditMaintenanceIsLimitedToPruningAndAnonymizing(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	marker := recordTestEvent(t, securityaudit.Event{Action: "test.maintenance", TargetType: "member", TargetLabel: "label@example.test",
		Details: map[string]any{"keys": []string{"A", "B"}, "task_id": "t-1", "invitee_email": "label@example.test"}})
	// 31 days old: past the 30-day floor but inside the default 365-day policy.
	monthOld := "month-old-" + uuid.NewString()
	if _, err := testPool.Exec(ctx, `INSERT INTO security_audit_event (id, occurred_at, actor_type, action, target_id)
		VALUES (gen_random_uuid(), now() - interval '31 days', 'system', 'test.maintenance', $1)`, monthOld); err != nil {
		t.Fatal(err)
	}

	// A role that is not the owner but holds every table privilege.
	role := createAuditTestRole(t)
	if _, err := testPool.Exec(ctx, `GRANT SELECT, INSERT, UPDATE, DELETE, TRUNCATE ON security_audit_event, security_audit_policy TO `+role+`; GRANT SELECT ON "user" TO `+role); err != nil {
		t.Fatal(err)
	}

	run := func(asRole bool, sql string, args ...any) error {
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, `SELECT set_config('multica.audit_maintenance', 'on', true)`); err != nil {
			t.Fatal(err)
		}
		if asRole {
			if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+role); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}

	// A non-owner with full table privileges and the flag set changes nothing.
	for name, sql := range map[string]string{
		"clear details":    `UPDATE security_audit_event SET details = '{}'::jsonb WHERE target_id = $1`,
		"clear email":      `UPDATE security_audit_event SET actor_email = NULL WHERE target_id = $1`,
		"delete month-old": `DELETE FROM security_audit_event WHERE target_id = $1`,
		"lower retention":  `UPDATE security_audit_policy SET retention_days = 30 WHERE $1::text IS NOT NULL`,
		"forget live user": `SELECT security_audit_forget_user($1::text::uuid)`,
		"run prune":        `SELECT security_audit_prune(100) WHERE $1::text IS NOT NULL`,
	} {
		arg := marker
		switch name {
		case "delete month-old":
			arg = monthOld
		case "forget live user":
			arg = testUserID
		}
		if err := run(true, sql, arg); err == nil {
			t.Errorf("non-owner %s: allowed", name)
		}
	}
	if err := run(true, `TRUNCATE security_audit_event`); err == nil {
		t.Fatal("non-owner TRUNCATE allowed")
	}
	// Granted the maintenance functions, as a server on its own role would be,
	// it can run them and still nothing else.
	if _, err := testPool.Exec(ctx, `GRANT EXECUTE ON FUNCTION security_audit_prune(integer), security_audit_forget_user(uuid) TO `+role); err != nil {
		t.Fatal(err)
	}
	if err := run(true, `SELECT security_audit_prune(100)`); err != nil {
		t.Fatalf("granted prune refused: %v", err)
	}
	if err := run(true, `SELECT security_audit_forget_user($1::text::uuid)`, testUserID); err == nil {
		t.Error("anonymized the trail of a live account")
	}
	if err := run(true, `DELETE FROM security_audit_event WHERE target_id = $1`, monthOld); err == nil {
		t.Error("the maintenance grant opened a direct delete")
	}

	// The owner, with the flag, is held to the maintenance shape.
	for name, sql := range map[string]string{
		"rewrite action":     `UPDATE security_audit_event SET action = 'tampered' WHERE target_id = $1`,
		"rewrite severity":   `UPDATE security_audit_event SET severity = 'high' WHERE target_id = $1`,
		"rewrite email":      `UPDATE security_audit_event SET actor_email = 'other@example.test' WHERE target_id = $1`,
		"rewrite details":    `UPDATE security_audit_event SET details = jsonb_set(details, '{keys}', '["A"]') WHERE target_id = $1`,
		"clear details":      `UPDATE security_audit_event SET details = '{}'::jsonb WHERE target_id = $1`,
		"drop a details key": `UPDATE security_audit_event SET details = details - 'task_id' WHERE target_id = $1`,
		"delete recent row":  `DELETE FROM security_audit_event WHERE target_id = $1`,
	} {
		if err := run(false, sql, marker); err == nil {
			t.Errorf("owner %s: allowed under the maintenance flag", name)
		}
	}
	if err := run(false, `DELETE FROM security_audit_event WHERE target_id = $1`, monthOld); err == nil {
		t.Error("owner deleted a row inside the retention policy")
	}
	if err := run(false, `TRUNCATE security_audit_event`); err == nil {
		t.Fatal("TRUNCATE allowed")
	}
	if err := run(false, `UPDATE security_audit_event SET actor_email = NULL, user_agent = NULL, target_label = NULL, details = details - 'invitee_email' WHERE target_id = $1`, marker); err != nil {
		t.Fatalf("anonymizing update refused: %v", err)
	}
}

// createAuditTestRole creates a role with no privileges and drops it, with
// whatever it was granted, after the test.
func createAuditTestRole(t *testing.T) string {
	t.Helper()
	role := "audit_role_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	if _, err := testPool.Exec(context.Background(), `CREATE ROLE `+role+` NOLOGIN`); err != nil {
		t.Skipf("cannot create a test role: %v", err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), `DROP OWNED BY `+role+`; DROP ROLE `+role); err != nil {
			t.Errorf("drop test role: %v", err)
		}
	})
	return role
}

// documentedAuditGrants returns the GRANT statements the audit migrations
// tell operators to run for a server on its own role, so the test below fails
// when that list misses something the server needs.
func documentedAuditGrants(t *testing.T, role string) []string {
	t.Helper()
	var grants []string
	for _, file := range []string{"1055_security_audit_event.up.sql", "1058_security_seen_ip.up.sql"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", file))
		if err != nil {
			t.Fatal(err)
		}
		found := regexp.MustCompile(`(?m)^--   GRANT [^;]*TO <role>;`).FindAllString(string(raw), -1)
		if len(found) == 0 {
			t.Fatalf("%s documents no grants", file)
		}
		for _, g := range found {
			grants = append(grants, strings.ReplaceAll(strings.ReplaceAll(g, "--", ""), "<role>", role))
		}
	}
	return grants
}

// A server that connects as a role other than the owner, with exactly the
// documented grants, can do everything the audit trail needs and still cannot
// change a recorded event.
func TestNonOwnerServerRoleWithDocumentedGrants(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	role := createAuditTestRole(t)
	// "user" stands in for the business privileges the server already has.
	for _, grant := range append(documentedAuditGrants(t, role), `GRANT SELECT, UPDATE ON "user" TO `+role) {
		if _, err := testPool.Exec(ctx, grant); err != nil {
			t.Fatalf("%s: %v", grant, err)
		}
	}

	user, workspace := uuid.New(), uuid.New()
	userID, workspaceID := pgtype.UUID{Bytes: user, Valid: true}, pgtype.UUID{Bytes: workspace, Valid: true}
	email := "role-" + uuid.NewString()[:8] + "@example.test"
	if _, err := testPool.Exec(ctx, `INSERT INTO "user" (id, name, email) VALUES ($1, 'Role', $2)`, user, email); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM security_seen_ip WHERE user_id = $1`, user)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, user)
	})
	if _, err := testPool.Exec(ctx, `INSERT INTO security_seen_ip (user_id, workspace_id, ip_key, first_seen_at, last_seen_at)
		SELECT $1, scope, '192.0.2.10', now() - interval '2 days', now() - interval '2 days' FROM unnest($2::uuid[]) scope`,
		user, []string{securityaudit.AccountScope, workspace.String()}); err != nil {
		t.Fatal(err)
	}

	conn, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := conn.Exec(context.Background(), `RESET ROLE`); err != nil {
			_ = conn.Conn().Close(context.Background())
		}
		conn.Release()
	}()
	if _, err := conn.Exec(ctx, `SET ROLE `+role); err != nil {
		t.Fatal(err)
	}
	q := db.New(conn)
	seen := func() (n int) {
		t.Helper()
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM security_seen_ip WHERE user_id = $1`, user).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Sensitive events are recorded, judged against the address history: a
	// best-effort one, and a fail-closed one that must return its error.
	reqCtx := securityAuditCtx(ctx, middleware.CredentialSessionCookie, user.String())
	pat, reveal := "role-pat-"+uuid.NewString(), "role-env-"+uuid.NewString()
	securityaudit.RecordBestEffort(reqCtx, q, securityaudit.Event{Action: securityaudit.ActionPATCreated, TargetType: "test", TargetID: pat})
	if err := securityaudit.Record(reqCtx, q, securityaudit.Event{WorkspaceID: workspace.String(), Action: securityaudit.ActionAgentEnvRevealed, TargetType: "test", TargetID: reveal}); err != nil {
		t.Errorf("env reveal: %v", err)
	}
	for _, target := range []string{pat, reveal} {
		var severity, actorEmail string
		if err := conn.QueryRow(ctx, `SELECT severity, actor_email FROM security_audit_event WHERE target_id = $1`, target).Scan(&severity, &actorEmail); err != nil {
			t.Errorf("%s was not recorded: %v", target, err)
		} else if severity != securityaudit.SeverityHigh || actorEmail != email {
			t.Errorf("%s: severity %s, actor %s", target, severity, actorEmail)
		}
	}

	// A first sighting is inserted and flagged; a repeat refreshes it.
	fresh := netip.MustParseAddr("198.51.100.77")
	if s, err := securityaudit.NewObserver(q).Observe(ctx, user.String(), workspace.String(), fresh); err != nil || !s.New {
		t.Errorf("new address: %+v, %v", s, err)
	}
	if s, err := securityaudit.NewObserver(q).Observe(ctx, user.String(), workspace.String(), netip.MustParseAddr("192.0.2.10")); err != nil || s.First {
		t.Errorf("known address: %+v, %v", s, err)
	}
	var refreshed bool
	if err := conn.QueryRow(ctx, `SELECT last_seen_at > now() - interval '1 hour' FROM security_seen_ip
		WHERE user_id = $1 AND workspace_id = $2 AND ip_key = '192.0.2.10'`, user, workspace).Scan(&refreshed); err != nil || !refreshed {
		t.Errorf("known address not refreshed: %v", err)
	}

	// Recorded events stay out of the role's reach.
	for _, sql := range []string{
		`UPDATE security_audit_event SET actor_email = NULL WHERE target_id = $1`,
		`DELETE FROM security_audit_event WHERE target_id = $1`,
	} {
		_, err := conn.Exec(ctx, sql, pat)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" { // insufficient_privilege
			t.Errorf("%s: %v, want permission denied", sql, err)
		}
	}

	// Workspace teardown, retention and account deletion.
	if before := seen(); before != 3 {
		t.Errorf("%d addresses recorded, want 3", before)
	}
	if err := q.DeleteSecuritySeenIPsByWorkspace(ctx, workspaceID); err != nil {
		t.Errorf("workspace cleanup: %v", err)
	}
	if after := seen(); after != 1 {
		t.Errorf("%d addresses after workspace cleanup, want 1", after)
	}
	if _, err := securityaudit.PruneBatch(ctx, q, 100); err != nil {
		t.Errorf("prune: %v", err)
	}
	if _, err := q.TombstoneUser(ctx, userID); err != nil {
		t.Fatalf("tombstone: %v", err)
	}
	if err := securityaudit.AnonymizeActor(ctx, conn, userID); err != nil {
		t.Errorf("anonymize: %v", err)
	}
	if left := seen(); left != 0 {
		t.Errorf("%d addresses left after account deletion", left)
	}
	var kept, cleared int
	if err := conn.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE actor_email IS NULL AND user_agent IS NULL)
		FROM security_audit_event WHERE target_id = ANY($1)`, []string{pat, reveal}).Scan(&kept, &cleared); err != nil || kept != 2 || cleared != 2 {
		t.Errorf("after account deletion: %d kept, %d cleared, want 2 and 2 (%v)", kept, cleared, err)
	}
}

func TestAccountDeletionClearsEmailsAboutTheAccount(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	gone := uuid.New()
	email := "gone-" + uuid.NewString()[:8] + "@example.test"
	roleChange := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionMemberRoleChanged, ActorType: securityaudit.ActorMember, ActorID: testUserID,
		TargetType: "member", TargetID: gone.String(), TargetLabel: email})
	accepted := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionInvitationAccepted, ActorType: securityaudit.ActorMember, ActorID: gone.String(),
		TargetType: "invitation", TargetLabel: email, Details: map[string]any{"user_id": gone.String(), "invitee_email": email}})
	invited := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionInvitationCreated, ActorType: securityaudit.ActorMember, ActorID: testUserID,
		TargetType: "invitation", TargetLabel: strings.ToUpper(email)})
	// A failed sign-in made before the account existed: anonymous, with the
	// attempted address and the browser's user agent.
	failedLogin := "login-" + uuid.NewString()
	anonCtx := middleware.WithRequestMeta(context.Background(), &middleware.RequestMeta{
		ClientIP: netip.MustParseAddr("198.51.100.30"), UserAgent: "pre-signup-browser"})
	securityaudit.RecordBestEffort(anonCtx, testHandler.Queries, securityaudit.Event{Action: securityaudit.ActionLoginFailed,
		ActorType: securityaudit.ActorAnonymous, ActorEmail: email, Outcome: securityaudit.OutcomeFailure, TargetType: "test", TargetID: failedLogin})
	untouched := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionMemberRoleChanged, TargetType: "member", TargetID: uuid.NewString(), TargetLabel: "keep@example.test"})
	// The account's own row naming someone else keeps the other address.
	invitedOther := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionInvitationCreated, ActorType: securityaudit.ActorMember, ActorID: gone.String(),
		TargetType: "invitation", TargetLabel: "keep@example.test", Details: map[string]any{"invitee_email": "keep@example.test"}})

	if _, err := testPool.Exec(ctx, `INSERT INTO "user" (id, name, email) VALUES ($1, 'Gone', $2)`, gone, email); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = testPool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, gone) })
	goneID := pgtype.UUID{Bytes: gone, Valid: true}
	// Tombstoning the account clears its own address, with nothing passing
	// one in.
	if _, err := testHandler.Queries.TombstoneUser(ctx, goneID); err != nil {
		t.Fatal(err)
	}
	// Touching deleted_at again clears nothing: the address on the row is no
	// longer the account's.
	if _, err := testPool.Exec(ctx, `UPDATE "user" SET deleted_at = now(), email = 'keep@example.test' WHERE id = $1`, gone); err != nil {
		t.Fatal(err)
	}
	if err := securityaudit.AnonymizeActor(ctx, testPool, goneID); err != nil {
		t.Fatal(err)
	}

	for _, marker := range []string{roleChange, accepted, invited, failedLogin} {
		var row string
		if err := testPool.QueryRow(ctx, `SELECT concat_ws('|', actor_email, target_label, details::text) FROM security_audit_event WHERE target_id = $1`, marker).Scan(&row); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(row), strings.ToLower(email)) {
			t.Errorf("row %s still holds the deleted address: %s", marker, row)
		}
	}
	var ua *string
	testPool.QueryRow(ctx, `SELECT user_agent FROM security_audit_event WHERE target_id = $1`, failedLogin).Scan(&ua)
	if ua != nil {
		t.Errorf("pre-signup failed sign-in kept its user agent %q", *ua)
	}
	// The inviter's own user agent is not the deleted account's.
	testPool.QueryRow(ctx, `SELECT user_agent FROM security_audit_event WHERE target_id = $1`, invited).Scan(&ua)
	if ua == nil || *ua != "audit-test" {
		t.Errorf("the inviter's user agent was cleared: %v", ua)
	}
	var label string
	testPool.QueryRow(ctx, `SELECT target_label FROM security_audit_event WHERE target_id = $1`, untouched).Scan(&label)
	if label != "keep@example.test" {
		t.Fatalf("an unrelated row lost its label: %q", label)
	}
	var invitee string
	testPool.QueryRow(ctx, `SELECT target_label, details->>'invitee_email' FROM security_audit_event WHERE target_id = $1`, invitedOther).Scan(&label, &invitee)
	if label != "keep@example.test" || invitee != "keep@example.test" {
		t.Fatalf("the deleted account's invitation lost the invitee's address: %q %q", label, invitee)
	}
}

// An account-level action from a new address is escalated against the
// account's own address history.
func TestAccountLevelSensitiveActionFromNewAddressIsHigh(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	user := uuid.New()
	if _, err := testPool.Exec(ctx, `INSERT INTO security_seen_ip (user_id, workspace_id, ip_key, first_seen_at, last_seen_at)
		VALUES ($1, $2, '192.0.2.10', now() - interval '2 days', now() - interval '2 days')`, user, securityaudit.AccountScope); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM security_seen_ip WHERE user_id = $1`, user) })

	reqCtx := securityAuditCtx(context.Background(), middleware.CredentialSessionCookie, user.String())
	marker := "pat-" + uuid.NewString()
	securityaudit.RecordBestEffort(reqCtx, testHandler.Queries, securityaudit.Event{Action: securityaudit.ActionPATCreated, TargetType: "test", TargetID: marker})
	var severity string
	if err := testPool.QueryRow(ctx, `SELECT severity FROM security_audit_event WHERE target_id = $1`, marker).Scan(&severity); err != nil {
		t.Fatal(err)
	}
	if severity != securityaudit.SeverityHigh {
		t.Fatalf("account-level PAT from a new address: severity %s, want high", severity)
	}
}

func TestListMySecurityEventsIncludesOwnWorkspaceCredentialEvents(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	pat := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionPATCreated, TargetType: "test"})
	grant := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionMCPOAuthGranted, TargetType: "test"})
	other := recordTestEvent(t, securityaudit.Event{Action: securityaudit.ActionMemberRoleChanged, TargetType: "test"})

	w := httptest.NewRecorder()
	testHandler.ListMySecurityEvents(w, securityAuditRequest(t, middleware.CredentialSessionCookie, "/api/me/security-events"))
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, pat) || !strings.Contains(body, grant) {
		t.Fatalf("own workspace credential events missing (status %d)", w.Code)
	}
	if strings.Contains(body, other) {
		t.Fatal("a non-credential workspace event leaked into the personal list")
	}
}
