package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/cloudclient"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// accountEmailOutbox captures the account deletion emails a test triggers.
type accountEmailOutbox struct {
	mu   sync.Mutex
	sent []service.OutboundEmail
}

func captureAccountEmails(t *testing.T) *accountEmailOutbox {
	t.Helper()
	box := &accountEmailOutbox{}
	testHandler.EmailService.SetAccountEmailSender(func(msg service.OutboundEmail) error {
		box.mu.Lock()
		box.sent = append(box.sent, msg)
		box.mu.Unlock()
		return nil
	})
	t.Cleanup(func() { testHandler.EmailService.SetAccountEmailSender(nil) })
	return box
}

func (b *accountEmailOutbox) last(t *testing.T) service.OutboundEmail {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.sent) == 0 {
		t.Fatal("no account email was sent")
	}
	return b.sent[len(b.sent)-1]
}

// installAccountStates turns on the account state check for the duration
// of a test, backed by the test database.
func installAccountStates(t *testing.T) {
	t.Helper()
	prev := auth.ActiveAccountStates()
	auth.SetAccountStates(auth.NewAccountStates(nil, func(ctx context.Context, userID string) (auth.AccountState, error) {
		id, err := uuid.Parse(userID)
		if err != nil {
			return auth.AccountLive, nil
		}
		row, err := testHandler.Queries.GetUserAccountState(ctx, pgtype.UUID{Bytes: id, Valid: true})
		if isNotFound(err) {
			return auth.AccountLive, nil
		}
		return auth.AccountStateOf(row.DeletedAt.Valid, row.SuspendedAt.Valid), err
	}))
	t.Cleanup(func() { auth.SetAccountStates(prev) })
}

// newDeletionTestUser creates an account and arranges for every row the
// deletion leaves behind to be removed after the test.
func newDeletionTestUser(t *testing.T, language string) (userID, email string) {
	t.Helper()
	email = "account-deletion-" + uuid.NewString()[:8] + "@example.test"
	userID = dbfx.User(t, "Deletion Test", email, testutil.Cols{"language": language})
	dbfx.Cleanup(t, `DELETE FROM account_deletion WHERE user_id = $1`, userID)
	dbfx.Cleanup(t, `DELETE FROM verification_code WHERE email = $1`, email)
	dbfx.Cleanup(t, `DELETE FROM verification_code_send WHERE email = $1`, email)
	dbfx.Cleanup(t, `DELETE FROM verification_code_lockout WHERE email = $1`, email)
	return userID, email
}

func deletionRequest(userID, method, path string, body any) *http.Request {
	return testutil.WithHeaders(testutil.JSONRequest(method, path, body), "X-User-ID", userID, "X-Client-Platform", "web")
}

func waitAccountDeletionCompleted(t *testing.T, userID string) db.AccountDeletion {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		row, err := testHandler.Queries.GetAccountDeletionByUser(context.Background(), parseUUID(userID))
		if err != nil {
			t.Fatalf("load account deletion: %v", err)
		}
		if row.Status == "completed" {
			return row
		}
		if time.Now().After(deadline) {
			t.Fatalf("account deletion did not complete: step=%s last_error=%q", row.Step, row.LastError.String)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestAccountDeletionEndToEnd(t *testing.T) {
	installAccountStates(t)
	outbox := captureAccountEmails(t)
	ctx := context.Background()

	userID, email := newDeletionTestUser(t, "zh-Hans")

	// A workspace only this account belongs to: deleted with it.
	solo := dbfx.Workspace(t, "Solo <b>space</b>", "account-deletion-solo-"+uuid.NewString()[:8])
	dbfx.Member(t, solo, userID, "owner")
	dbfx.Cleanup(t, `DELETE FROM workspace_object_purge WHERE workspace_id = $1`, solo)

	// A shared workspace another owner runs: the account leaves it and what
	// it wrote there stays.
	shared := dbfx.Workspace(t, "Shared", "account-deletion-shared-"+uuid.NewString()[:8])
	otherOwner := dbfx.User(t, "Other Owner", "account-deletion-owner-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, shared, otherOwner, "owner")
	dbfx.Member(t, shared, userID, "member")
	sharedIssue := dbfx.Issue(t, "written by the deleted account", testutil.Cols{
		"workspace_id": shared, "creator_type": "member", "creator_id": userID,
	})
	dbfx.Insert(t, "pinned_item", testutil.Cols{
		"workspace_id": shared, "user_id": userID, "item_type": "issue", "item_id": sharedIssue, "position": 1,
	})
	dbfx.InsertNoID(t, "user_acquisition", testutil.Cols{
		"user_id": userID, "channel": "google", "utm_campaign": "spring", "raw_source": `{"utm_source":"google"}`,
	}, "user_id = $1", userID)
	sharedLink := createTestShareLink(t, shared, "member", 0, 0)
	pat := "mul_" + uuid.NewString()
	dbfx.Insert(t, "personal_access_token", testutil.Cols{
		"user_id": userID, "name": "deletion test", "token_hash": auth.HashToken(pat), "token_prefix": pat[:12],
	})
	session, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": userID, "email": email, "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString(auth.JWTSecret())
	if err != nil {
		t.Fatal(err)
	}

	// Preflight: nothing blocks, the solo workspace goes, the shared one stays.
	var preflight AccountDeletionPreflightResponse
	testutil.Call(t, testHandler.GetAccountDeletionPreflight, deletionRequest(userID, http.MethodGet, "/api/me/deletion/preflight", nil)).
		Want(http.StatusOK).JSON(&preflight)
	if !preflight.CanDelete || len(preflight.Blockers) != 0 {
		t.Fatalf("preflight = %+v, want deletable", preflight)
	}
	if len(preflight.WorkspacesToDelete) != 1 || preflight.WorkspacesToDelete[0].ID != solo {
		t.Fatalf("workspaces_to_delete = %+v, want [%s]", preflight.WorkspacesToDelete, solo)
	}
	if len(preflight.WorkspacesToLeave) != 1 || preflight.WorkspacesToLeave[0].ID != shared {
		t.Fatalf("workspaces_to_leave = %+v, want [%s]", preflight.WorkspacesToLeave, shared)
	}

	// The email has to be typed back in.
	resp := testutil.Call(t, testHandler.SendAccountDeletionCode, deletionRequest(userID, http.MethodPost, "/api/me/deletion/code", map[string]string{"email": "someone-else@example.test"})).
		Want(http.StatusBadRequest).Map()
	if resp["code"] != "email_mismatch" {
		t.Fatalf("mismatched email response = %v", resp)
	}

	testutil.Call(t, testHandler.SendAccountDeletionCode, deletionRequest(userID, http.MethodPost, "/api/me/deletion/code", map[string]string{"email": strings.ToUpper(email)})).
		Want(http.StatusOK)
	codeEmail := outbox.last(t)
	code := codeEmail.Code
	if codeEmail.To != email || len(code) != 6 {
		t.Fatalf("deletion code email = to %q code %q", codeEmail.To, code)
	}
	if codeEmail.Subject != "确认永久删除你的 Multica 账号" {
		t.Fatalf("subject = %q, want the zh-Hans subject", codeEmail.Subject)
	}
	if !strings.Contains(codeEmail.HTML, "Solo &lt;b&gt;space&lt;/b&gt;") {
		t.Fatal("deletion code email should list the solo workspace, escaped")
	}

	// The code is stored as a digest under its own purpose.
	stored, err := testHandler.Queries.GetLatestVerificationCode(ctx, db.GetLatestVerificationCodeParams{
		Email: email, Purpose: auth.VerificationPurposeAccountDeletion,
	})
	if err != nil {
		t.Fatalf("load stored deletion code: %v", err)
	}
	if stored.Code != "" || stored.CodeHash == "" || stored.CodeHash == code || stored.CodeHash == auth.HashVerificationCode(email, code) {
		t.Fatalf("stored deletion code is not a purpose-keyed digest: code=%q hash=%q", stored.Code, stored.CodeHash)
	}

	// A second code inside the interval is refused.
	testutil.Call(t, testHandler.SendAccountDeletionCode, deletionRequest(userID, http.MethodPost, "/api/me/deletion/code", map[string]string{"email": email})).
		Want(http.StatusTooManyRequests)

	// A sign-in code never confirms a deletion.
	testutil.Call(t, testHandler.SendCode, testutil.JSONRequest(http.MethodPost, "/auth/send-code", map[string]string{"email": email})).
		Want(http.StatusOK)
	loginCode := lastSentVerificationCode(t, email)
	if loginCode != code {
		resp = testutil.Call(t, testHandler.DeleteAccount, deletionRequest(userID, http.MethodPost, "/api/me/deletion", map[string]string{"email": email, "code": loginCode})).
			Want(http.StatusBadRequest).Map()
		if resp["code"] != "invalid_code" {
			t.Fatalf("login code response = %v", resp)
		}
	}
	// Nor does a deletion code sign in. (The deletion below then shows that
	// sending the sign-in code left the deletion code redeemable.)
	if loginCode != code {
		testutil.Call(t, testHandler.VerifyCode, testutil.JSONRequest(http.MethodPost, "/auth/verify-code", map[string]string{"email": email, "code": code})).
			Want(http.StatusBadRequest)
	}

	// Without the solo workspace in the confirmed list nothing happens: the
	// answer is the preflight to review again.
	changed := testutil.Call(t, testHandler.DeleteAccount, deletionRequest(userID, http.MethodPost, "/api/me/deletion", map[string]any{"email": email, "code": code})).
		Want(http.StatusConflict).Map()
	if changed["code"] != "account_deletion_changed" || changed["preflight"] == nil {
		t.Fatalf("unconfirmed delete = %v, want account_deletion_changed with the preflight", changed)
	}
	testutil.Call(t, testHandler.DeleteAccount, deletionRequest(userID, http.MethodPost, "/api/me/deletion", map[string]any{
		"email": email, "code": code, "workspace_ids_to_delete": []string{solo},
	})).Want(http.StatusOK)

	// The commit: tombstone, credentials gone, audit row.
	user, err := testHandler.Queries.GetUser(ctx, parseUUID(userID))
	if err != nil {
		t.Fatal(err)
	}
	if !user.DeletedAt.Valid || user.Name != "" || user.Email != "deleted-"+userID+"@deleted.invalid" || user.Language.Valid {
		t.Fatalf("tombstone = %+v", user)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM personal_access_token WHERE user_id = $1`, userID); n != 0 {
		t.Fatalf("personal access tokens left = %d", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM verification_code WHERE email = $1`, email); n != 0 {
		t.Fatalf("verification codes left = %d", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM verification_code_send WHERE email = $1`, email); n != 0 {
		t.Fatalf("verification code sends left = %d", n)
	}
	deletedEmail := outbox.last(t)
	if deletedEmail.To != email || deletedEmail.Subject != "你的 Multica 账号已删除" {
		t.Fatalf("account deleted email = to %q subject %q", deletedEmail.To, deletedEmail.Subject)
	}

	// Every credential minted before the deletion is refused.
	protected := middleware.Auth(testHandler.Queries, nil, nil)(http.HandlerFunc(testHandler.GetMe))
	for _, token := range []string{session, pat} {
		req := testutil.JSONRequest(http.MethodGet, "/api/me", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		testutil.Call(t, protected.ServeHTTP, req).Want(http.StatusUnauthorized)
	}

	// The cleanup the request started finishes the rest.
	row := waitAccountDeletionCompleted(t, userID)
	if row.RequestedVia != "web" || row.Step != accountDeletionStepDone {
		t.Fatalf("deletion row = %+v", row)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace WHERE id = $1`, solo); n != 0 {
		t.Fatal("solo workspace should be deleted with the account")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE user_id = $1`, userID); n != 0 {
		t.Fatalf("memberships left = %d", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM issue WHERE id = $1 AND creator_id = $2`, sharedIssue, userID); n != 1 {
		t.Fatal("content in a shared workspace should stay with the tombstone as author")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM pinned_item WHERE user_id = $1`, userID); n != 0 {
		t.Fatalf("pinned items left = %d", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM user_acquisition WHERE user_id = $1`, userID); n != 0 {
		t.Fatalf("user_acquisition rows left = %d", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2 AND role = 'owner'`, shared, otherOwner); n != 1 {
		t.Fatal("the shared workspace keeps its other owner")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace_share_link WHERE id = $1 AND is_active`, sharedLink.ID); n != 1 {
		t.Fatal("the shared workspace keeps its invite link")
	}

	// Rerunning finds nothing to do.
	if claimed := testHandler.RunAccountDeletionCleanup(ctx, pgtype.UUID{}); claimed != 0 {
		// Other tests may have running deletions of their own; only this
		// account's row matters.
		if again, _ := testHandler.Queries.GetAccountDeletionByUser(ctx, parseUUID(userID)); again.Status != "completed" {
			t.Fatalf("deletion row changed on rerun: %+v", again)
		}
	}

	// The address signs up again as a new, empty account.
	fresh, isNew, err := testHandler.findOrCreateUser(ctx, email)
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, testutil.DeleteUserByID, uuidToString(fresh.ID))
	if !isNew || uuidToString(fresh.ID) == userID {
		t.Fatalf("re-signup returned isNew=%v id=%s, want a new account", isNew, uuidToString(fresh.ID))
	}
}

func TestAccountDeletionBlockedWhileSoleOwnerOfSharedWorkspace(t *testing.T) {
	captureAccountEmails(t)
	userID, email := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Team", "account-deletion-team-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	teammate := dbfx.User(t, "Teammate", "account-deletion-teammate-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, teammate, "member")

	var preflight AccountDeletionPreflightResponse
	testutil.Call(t, testHandler.GetAccountDeletionPreflight, deletionRequest(userID, http.MethodGet, "/api/me/deletion/preflight", nil)).
		Want(http.StatusOK).JSON(&preflight)
	if preflight.CanDelete || len(preflight.Blockers) != 1 || preflight.Blockers[0].Kind != accountDeletionBlockerSoleOwner || preflight.Blockers[0].Workspace.ID != ws {
		t.Fatalf("preflight = %+v, want one sole_owner blocker", preflight)
	}

	resp := testutil.Call(t, testHandler.SendAccountDeletionCode, deletionRequest(userID, http.MethodPost, "/api/me/deletion/code", map[string]string{"email": email})).
		Want(http.StatusConflict).Map()
	if resp["code"] != "account_deletion_blocked" {
		t.Fatalf("blocked code request = %v", resp)
	}
}

// The checks run again when the deletion commits: a co-owner who leaves
// after the code was sent blocks the deletion instead of leaving the
// workspace without an owner.
func TestAccountDeletionRechecksBlockersAtCommit(t *testing.T) {
	outbox := captureAccountEmails(t)
	userID, email := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Co-owned", "account-deletion-coowned-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	coOwner := dbfx.User(t, "Co-owner", "account-deletion-coowner-"+uuid.NewString()[:8]+"@example.test")
	coOwnerMember := dbfx.Member(t, ws, coOwner, "owner")

	testutil.Call(t, testHandler.SendAccountDeletionCode, deletionRequest(userID, http.MethodPost, "/api/me/deletion/code", map[string]string{"email": email})).
		Want(http.StatusOK)
	code := outbox.last(t).Code

	dbfx.Exec(t, `UPDATE member SET role = 'member' WHERE id = $1`, coOwnerMember)

	resp := testutil.Call(t, testHandler.DeleteAccount, deletionRequest(userID, http.MethodPost, "/api/me/deletion", map[string]string{"email": email, "code": code})).
		Want(http.StatusConflict).Map()
	if resp["code"] != "account_deletion_blocked" {
		t.Fatalf("delete response = %v", resp)
	}
	user, err := testHandler.Queries.GetUser(context.Background(), parseUUID(userID))
	if err != nil || user.DeletedAt.Valid {
		t.Fatalf("account should still be live: %+v, %v", user, err)
	}
}

func TestAccountDeletionWrongCodeCountsTowardLockout(t *testing.T) {
	captureAccountEmails(t)
	prevThreshold := testHandler.VerificationLockoutThreshold
	testHandler.VerificationLockoutThreshold = 2
	t.Cleanup(func() { testHandler.VerificationLockoutThreshold = prevThreshold })

	userID, email := newDeletionTestUser(t, "")
	testutil.Call(t, testHandler.SendAccountDeletionCode, deletionRequest(userID, http.MethodPost, "/api/me/deletion/code", map[string]string{"email": email})).
		Want(http.StatusOK)

	for i := 0; i < 2; i++ {
		testutil.Call(t, testHandler.DeleteAccount, deletionRequest(userID, http.MethodPost, "/api/me/deletion", map[string]string{"email": email, "code": "000000"})).
			Want(http.StatusBadRequest)
	}
	testutil.Call(t, testHandler.DeleteAccount, deletionRequest(userID, http.MethodPost, "/api/me/deletion", map[string]string{"email": email, "code": "000000"})).
		Want(http.StatusTooManyRequests)
}

func TestAccountDeletionRequiresASession(t *testing.T) {
	userID, email := newDeletionTestUser(t, "")
	pat := "mul_" + uuid.NewString()
	dbfx.Insert(t, "personal_access_token", testutil.Cols{
		"user_id": userID, "name": "deletion pat", "token_hash": auth.HashToken(pat), "token_prefix": pat[:12],
	})
	serve := middleware.Auth(testHandler.Queries, nil, nil)(http.HandlerFunc(testHandler.SendAccountDeletionCode))
	req := testutil.JSONRequest(http.MethodPost, "/api/me/deletion/code", map[string]string{"email": email})
	req.Header.Set("Authorization", "Bearer "+pat)
	testutil.Call(t, serve.ServeHTTP, req).Want(http.StatusForbidden)

	taskReq := deletionRequest(userID, http.MethodPost, "/api/me/deletion", map[string]string{"email": email, "code": "123456"})
	taskReq.Header.Set("X-Actor-Source", "task_token")
	testutil.Call(t, testHandler.DeleteAccount, taskReq).Want(http.StatusForbidden)
}

// If the account is the only owner by the time the cleanup reaches a shared
// workspace (a co-owner left after the deletion committed), the earliest
// admin, otherwise the earliest member, takes over before the account leaves.
// The account's own chats in that workspace are deleted.
func TestAccountDeletionCleanupPromotesSuccessorAndDeletesChats(t *testing.T) {
	ctx := context.Background()
	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Handed on", "account-deletion-handover-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	member := dbfx.User(t, "Member", "account-deletion-member-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, member, "member")
	admin := dbfx.User(t, "Admin", "account-deletion-admin-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, admin, "admin")

	otherOwner := dbfx.User(t, "Other", "account-deletion-other-"+uuid.NewString()[:8]+"@example.test")
	agent := dbfx.Agent(t, "Chat agent", "", testutil.Cols{"workspace_id": ws, "owner_id": otherOwner})
	label := uuid.NewString()
	dbfx.InsertNoID(t, "agent_to_label", testutil.Cols{"agent_id": agent, "label_id": label}, "agent_id = $1 AND label_id = $2", agent, label)
	chat := dbfx.ChatSession(t, agent, testutil.Cols{"workspace_id": ws, "creator_id": userID})
	dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "role": "user", "content": "private"})
	run := dbfx.Task(t, agent, testutil.Cols{
		"chat_session_id": chat, "status": "completed", "completed_at": testutil.Raw("now()"),
		"work_dir": "/Users/deleted-person/multica_workspaces/run", "durable_work_dir": "/Users/deleted-person/project",
		"result": testutil.Raw(`'{"output":"private reply","work_dir":"/work/private","session_id":"s-1","pr_url":"https://example.test/pr/1","process_cleanup_pending":true}'::jsonb`),
		"error":  "private failure",
	})
	dbfx.Insert(t, "task_message", testutil.Cols{"task_id": run, "seq": 1, "type": "text", "content": "private transcript"})
	dbfx.Cleanup(t, `DELETE FROM task_message WHERE task_id = $1`, run)

	deletion := commitTestDeletion(t, userID, accountDeletionReport{})
	if claimed := testHandler.RunAccountDeletionCleanup(ctx, deletion.ID); claimed != 1 {
		t.Fatalf("claimed = %d, want 1", claimed)
	}
	row, err := testHandler.Queries.GetAccountDeletionByUser(ctx, parseUUID(userID))
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "completed" {
		t.Fatalf("deletion = step %s error %q, want completed", row.Step, row.LastError.String)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2 AND role = 'owner'`, ws, admin); n != 1 {
		t.Fatal("the earliest admin should become owner")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2`, ws, userID); n != 0 {
		t.Fatal("the deleted account should have left the workspace")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM chat_session WHERE id = $1`, chat); n != 0 {
		t.Fatal("the deleted account's chat should be deleted")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id = $1`, chat); n != 0 {
		t.Fatal("the deleted account's chat messages should be deleted")
	}

	// The chat's run stays for workload and usage, without its content: once
	// chat_session_id is cleared nothing else would keep it private.
	var result string
	var errText, purged bool
	dbfx.QueryRow(t, `SELECT COALESCE(result::text, ''), error IS NOT NULL, transcript_purged_at IS NOT NULL FROM agent_task_queue WHERE id = $1`, run).
		Scan(&result, &errText, &purged)
	if result != `{"process_cleanup_pending": true}` || errText || !purged {
		t.Fatalf("chat run kept content: result=%s error=%v purged=%v", result, errText, purged)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_message WHERE task_id = $1`, run); n != 0 {
		t.Fatal("the chat run's log should be deleted")
	}
	// What run lists return for it carries no path from the chat's machine.
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(run))
	if err != nil {
		t.Fatal(err)
	}
	if resp := taskToResponse(task, ws); resp.WorkDir != "" || resp.RelativeWorkDir != "" || resp.DurableWorkDir != "" || resp.RelativeDurableWorkDir != "" {
		t.Fatalf("run response kept work directories: %+v", resp)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_to_label WHERE agent_id = $1`, agent); n != 1 {
		t.Fatal("a shared agent keeps its labels when a chat with it is deleted")
	}
}

// commitTestDeletion tombstones userID and records its deletion with report,
// the state the deletion request leaves for the cleanup.
func commitTestDeletion(t *testing.T, userID string, report accountDeletionReport) db.AccountDeletion {
	t.Helper()
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testHandler.Queries.TombstoneUser(context.Background(), parseUUID(userID)); err != nil {
		t.Fatalf("tombstone: %v", err)
	}
	deletion, err := testHandler.Queries.CreateAccountDeletion(context.Background(), db.CreateAccountDeletionParams{
		UserID: parseUUID(userID), RequestedVia: "web", Report: raw,
	})
	if err != nil {
		t.Fatal(err)
	}
	return deletion
}

// A confirmed workspace that somebody is in by the time the cleanup reaches it
// is not deleted with their work: it is handed over to them instead.
func TestAccountDeletionHandsOverConfirmedWorkspaceSomebodyJoined(t *testing.T) {
	ctx := context.Background()
	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Planned", "account-deletion-planned-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	deletion := commitTestDeletion(t, userID, accountDeletionReport{PlannedWorkspaceDeletes: []string{ws}})

	latecomer := dbfx.User(t, "Latecomer", "account-deletion-late-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, latecomer, "member")
	dbfx.Issue(t, "the latecomer's work", testutil.Cols{"workspace_id": ws, "creator_id": latecomer})

	testHandler.RunAccountDeletionCleanup(ctx, deletion.ID)
	row, _ := testHandler.Queries.GetAccountDeletionByUser(ctx, parseUUID(userID))
	if row.Status != "completed" {
		t.Fatalf("deletion = step %s error %q, want completed", row.Step, row.LastError.String)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM issue WHERE workspace_id = $1 AND creator_id = $2`, ws, latecomer); n != 1 {
		t.Fatal("the latecomer's work should stay")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2 AND role = 'owner'`, ws, latecomer); n != 1 {
		t.Fatal("the latecomer should take the workspace over")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2`, ws, userID); n != 0 {
		t.Fatal("the deleted account should have left the workspace")
	}
}

// The deletion closes the ways into the workspaces it will delete when it
// commits: their share links stop working and their open invitations are
// revoked, so nobody joins one while it waits for the cleanup.
func TestAccountDeletionClosesWaysIntoConfirmedWorkspaces(t *testing.T) {
	ctx := context.Background()
	userID, email := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Closing", "account-deletion-closing-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	dbfx.Cleanup(t, `DELETE FROM workspace_share_link WHERE workspace_id = $1`, ws)
	link := dbfx.Insert(t, "workspace_share_link", testutil.Cols{
		"workspace_id": ws, "code": "acct-del-" + uuid.NewString(), "created_by": userID, "role": "member",
	})
	invite := dbfx.Insert(t, "workspace_invitation", testutil.Cols{
		"workspace_id": ws, "inviter_id": userID, "invitee_email": "invitee-" + uuid.NewString()[:8] + "@example.test",
		"role": "member", "status": "pending", "expires_at": testutil.Raw("now() + interval '7 days'"),
	})
	codeID := dbfx.Insert(t, "verification_code", testutil.Cols{
		"email": email, "code_hash": "x", "purpose": auth.VerificationPurposeAccountDeletion,
		"expires_at": testutil.Raw("now() + interval '10 minutes'"),
	})

	if _, err := testHandler.commitAccountDeletion(ctx, parseUUID(userID), email, parseUUID(codeID), "web", map[string]bool{ws: true}); err != nil {
		t.Fatalf("commit: %v", err)
	}
	var active bool
	dbfx.QueryRow(t, `SELECT is_active FROM workspace_share_link WHERE id = $1`, link).Scan(&active)
	if active {
		t.Fatal("the share link should be deactivated")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace_invitation WHERE id = $1`, invite); n != 0 {
		t.Fatal("the invitation should be revoked")
	}
}

// A share-link join under way when the deletion commits holds the link, so
// the deletion waits for it, sees the new member, and goes back to the
// person instead of deleting the workspace under them.
func TestAccountDeletionWaitsForAJoinUnderWay(t *testing.T) {
	ctx := context.Background()
	userID, email := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Joining", "account-deletion-joining-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	dbfx.Cleanup(t, `DELETE FROM workspace_share_link WHERE workspace_id = $1`, ws)
	link := dbfx.Insert(t, "workspace_share_link", testutil.Cols{
		"workspace_id": ws, "code": "acct-del-" + uuid.NewString(), "created_by": userID, "role": "member",
	})
	joiner := dbfx.User(t, "Joiner", "account-deletion-joiner-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, ws, joiner)
	codeID := dbfx.Insert(t, "verification_code", testutil.Cols{
		"email": email, "code_hash": "x", "purpose": auth.VerificationPurposeAccountDeletion,
		"expires_at": testutil.Raw("now() + interval '10 minutes'"),
	})

	join, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer join.Rollback(ctx)
	if _, err := testHandler.Queries.WithTx(join).ClaimShareLinkByID(ctx, parseUUID(link)); err != nil {
		t.Fatal(err)
	}
	if _, err := join.Exec(ctx, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')`, ws, joiner); err != nil {
		t.Fatal(err)
	}

	result := make(chan error, 1)
	go func() {
		_, err := testHandler.commitAccountDeletion(ctx, parseUUID(userID), email, parseUUID(codeID), "web", map[string]bool{ws: true})
		result <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if err := join.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, errAccountDeletionPlanChanged) {
		t.Fatalf("commit = %v, want errAccountDeletionPlanChanged", err)
	}
	user, err := testHandler.Queries.GetUser(ctx, parseUUID(userID))
	if err != nil || user.DeletedAt.Valid {
		t.Fatalf("account should still be live: %+v, %v", user, err)
	}
}

// When only guests are left to take a workspace over, the rest of the
// deletion still runs and the workspace is reported for an operator; the
// deletion stays open and looks at it again later.
func TestAccountDeletionReportsWorkspaceNobodyCanTakeOver(t *testing.T) {
	ctx := context.Background()
	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Guests only", "account-deletion-guests-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	guest := dbfx.User(t, "Guest", "account-deletion-guest-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, guest, "guest")
	dbfx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id": ws, "recipient_type": "member", "recipient_id": userID, "type": "mentioned",
		"severity": "info", "title": "personal",
	})
	deletion := commitTestDeletion(t, userID, accountDeletionReport{})

	testHandler.RunAccountDeletionCleanup(ctx, deletion.ID)
	row := assertAccountDeletionParked(t, userID, ws)
	_ = row
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE recipient_id = $1`, userID); n != 0 {
		t.Fatal("personal data should still be removed")
	}
}

// A profile write that was already in flight when the deletion committed
// must not put personal data back on the tombstone.
func TestTombstoneRefusesProfileWrites(t *testing.T) {
	ctx := context.Background()
	userID, _ := newDeletionTestUser(t, "")
	commitTestDeletion(t, userID, accountDeletionReport{})

	_, err := testHandler.Queries.UpdateUser(ctx, db.UpdateUserParams{
		ID:   parseUUID(userID),
		Name: "Restored Name",
	})
	if !isNotFound(err) {
		t.Fatalf("UpdateUser on a tombstone = %v, want no rows", err)
	}
	_, err = testHandler.Queries.JoinCloudWaitlist(ctx, db.JoinCloudWaitlistParams{
		ID:                 parseUUID(userID),
		CloudWaitlistEmail: pgtype.Text{String: "restored@example.test", Valid: true},
	})
	if !isNotFound(err) {
		t.Fatalf("JoinCloudWaitlist on a tombstone = %v, want no rows", err)
	}
}

// The avatar the account uploaded inside a workspace is removed with the
// account; a picture hosted elsewhere is not touched.
func TestAccountDeletionRemovesUploadedAvatar(t *testing.T) {
	ctx := context.Background()
	store := &recordingStorage{}
	h := *testHandler
	h.Storage = store

	userID, _ := newDeletionTestUser(t, "")
	attID := uuid.Must(uuid.NewV7()).String()
	avatarURL := "https://cdn.example.com/workspaces/" + testWorkspaceID + "/" + attID + ".png"
	dbfx.Insert(t, "attachment", testutil.Cols{
		"id": attID, "workspace_id": testWorkspaceID, "uploader_type": "member", "uploader_id": userID,
		"filename": "me.png", "url": avatarURL, "content_type": "image/png", "size_bytes": 10,
	})
	deletion := commitTestDeletion(t, userID, accountDeletionReport{PendingAvatarURL: avatarURL})

	h.RunAccountDeletionCleanup(ctx, deletion.ID)
	row, _ := h.Queries.GetAccountDeletionByUser(ctx, parseUUID(userID))
	if row.Status != "completed" {
		t.Fatalf("deletion = step %s error %q, want completed", row.Step, row.LastError.String)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM attachment WHERE id = $1`, attID); n != 0 {
		t.Fatal("the avatar upload row should be deleted")
	}
	store.mu.Lock()
	deleted := strings.Join(store.deleted, ",")
	store.mu.Unlock()
	if !strings.Contains(deleted, "workspaces/"+testWorkspaceID+"/"+attID+".png") {
		t.Fatalf("deleted objects = %q, want the avatar", deleted)
	}
	if strings.Contains(string(row.Report), "pending_avatar_url") {
		t.Fatal("the avatar URL should not stay in the report")
	}

	// An external picture is not this deployment's to delete.
	otherID, _ := newDeletionTestUser(t, "")
	other := commitTestDeletion(t, otherID, accountDeletionReport{PendingAvatarURL: "https://lh3.googleusercontent.com/a/photo.png"})
	store.mu.Lock()
	store.deleted = nil
	store.mu.Unlock()
	h.RunAccountDeletionCleanup(ctx, other.ID)
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.deleted) != 0 {
		t.Fatalf("deleted %v for an external avatar", store.deleted)
	}
}

// Personal rows in a workspace the account left before deleting itself are
// found too: leaving keeps pins, unread markers and preferences.
func TestAccountDeletionRemovesPersonalDataFromWorkspacesLeftEarlier(t *testing.T) {
	ctx := context.Background()
	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Left earlier", "account-deletion-left-"+uuid.NewString()[:8])
	issue := dbfx.Issue(t, "pinned", testutil.Cols{"workspace_id": ws})
	dbfx.Insert(t, "pinned_item", testutil.Cols{
		"workspace_id": ws, "user_id": userID, "item_type": "issue", "item_id": issue, "position": 1,
	})
	otherUser := dbfx.User(t, "Other", "account-kept-pref-"+uuid.NewString()+"@example.test")
	for _, uid := range []string{userID, otherUser} {
		dbfx.Exec(t, `INSERT INTO user_runtime_preference (workspace_id, user_id, model) VALUES ($1, $2, 'pref-model')`, ws, uid)
	}
	dbfx.Cleanup(t, `DELETE FROM user_runtime_preference WHERE workspace_id = $1`, ws)
	deletion := commitTestDeletion(t, userID, accountDeletionReport{})

	testHandler.RunAccountDeletionCleanup(ctx, deletion.ID)
	if n := dbfx.Count(t, `SELECT count(*) FROM pinned_item WHERE user_id = $1`, userID); n != 0 {
		t.Fatalf("pins left = %d", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM user_runtime_preference WHERE user_id = $1`, userID); n != 0 {
		t.Fatalf("user_runtime_preference left = %d", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM user_runtime_preference WHERE user_id = $1`, otherUser); n != 1 {
		t.Fatalf("other user's preference affected: count = %d", n)
	}
}

// flakyObjectStorage fails the first object deletes it is asked for.
type flakyObjectStorage struct {
	mockStorage
	mu       sync.Mutex
	failures int
	deleted  []string
}

func (s *flakyObjectStorage) ListObjects(context.Context, string, func([]storage.ObjectInfo) error) error {
	return nil
}

func (s *flakyObjectStorage) DeleteObjects(_ context.Context, keys []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failures > 0 {
		s.failures--
		return errors.New("storage unavailable")
	}
	s.deleted = append(s.deleted, keys...)
	return nil
}

// The files of a deleted chat are recorded with the rows' deletion, so a
// storage failure leaves the deletion unfinished and retried instead of
// losing track of the objects.
func TestAccountDeletionRetriesChatFilesUntilStorageConfirms(t *testing.T) {
	ctx := context.Background()
	store := &flakyObjectStorage{failures: 1}
	h := *testHandler
	h.Storage = store

	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Chat files", "account-deletion-files-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "member")
	owner := dbfx.User(t, "Owner", "account-deletion-files-owner-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, owner, "owner")
	agent := dbfx.Agent(t, "Chat agent", "", testutil.Cols{"workspace_id": ws, "owner_id": owner})
	chat := dbfx.ChatSession(t, agent, testutil.Cols{"workspace_id": ws, "creator_id": userID})
	// A file still in the composer, and one sent with a message: deleting
	// the message deletes its files, so this also checks they are read
	// before the message goes.
	message := dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": chat, "role": "user", "content": "see attached"})
	var fileKeys []string
	for _, messageID := range []any{nil, message} {
		attID := uuid.Must(uuid.NewV7()).String()
		fileKey := "workspaces/" + ws + "/" + attID + ".pdf"
		dbfx.Insert(t, "attachment", testutil.Cols{
			"id": attID, "workspace_id": ws, "uploader_type": "member", "uploader_id": userID, "chat_session_id": chat, "chat_message_id": messageID,
			"filename": "notes.pdf", "url": "https://cdn.example.com/" + fileKey, "content_type": "application/pdf", "size_bytes": 10,
		})
		fileKeys = append(fileKeys, fileKey)
	}
	slices.Sort(fileKeys)
	deletion := commitTestDeletion(t, userID, accountDeletionReport{})

	h.RunAccountDeletionCleanup(ctx, deletion.ID)
	row, _ := h.Queries.GetAccountDeletionByUser(ctx, parseUUID(userID))
	if row.Status == "completed" || row.Step != accountDeletionStepObjects {
		t.Fatalf("deletion = status %s step %s, want running at the objects step", row.Status, row.Step)
	}
	pending, err := h.Queries.GetAccountDeletionPendingObjects(ctx, deletion.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(slices.Sorted(slices.Values(pending)), fileKeys) {
		t.Fatalf("pending objects = %v, want the chat files %v", pending, fileKeys)
	}

	// A run that saw an error from a commit that did land rewrites the report
	// from what it held before; the pending objects are not in the report, so
	// they survive.
	if err := h.Queries.RetryAccountDeletion(ctx, db.RetryAccountDeletionParams{
		ID: deletion.ID, LastError: pgtype.Text{String: "commit acknowledgement lost", Valid: true}, Report: []byte(`{}`), RetrySeconds: 0,
	}); err != nil {
		t.Fatal(err)
	}

	dbfx.Exec(t, `UPDATE account_deletion SET next_attempt_at = now() WHERE id = $1`, uuidToString(deletion.ID))
	h.RunAccountDeletionCleanup(ctx, deletion.ID)
	row, _ = h.Queries.GetAccountDeletionByUser(ctx, parseUUID(userID))
	if row.Status != "completed" {
		t.Fatalf("deletion = step %s error %q, want completed", row.Step, row.LastError.String)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if !slices.Equal(slices.Sorted(slices.Values(store.deleted)), fileKeys) {
		t.Fatalf("deleted objects = %v, want the chat files %v", store.deleted, fileKeys)
	}
	if pending, _ := h.Queries.GetAccountDeletionPendingObjects(ctx, deletion.ID); len(pending) != 0 {
		t.Fatalf("pending objects after a confirmed delete = %v", pending)
	}
}

// A file whose upload commits while the cleanup is deleting its chat is
// deleted too: the cleanup locks the chat before reading its files, so the
// upload either lands first and is read, or is refused.
func TestAccountDeletionCollectsChatFileUploadedDuringCleanup(t *testing.T) {
	ctx := context.Background()
	store := &flakyObjectStorage{}
	h := *testHandler
	h.Storage = store

	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Racing upload", "account-deletion-race-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "member")
	owner := dbfx.User(t, "Owner", "account-deletion-race-owner-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, owner, "owner")
	agent := dbfx.Agent(t, "Chat agent", "", testutil.Cols{"workspace_id": ws, "owner_id": owner})
	chat := dbfx.ChatSession(t, agent, testutil.Cols{"workspace_id": ws, "creator_id": userID})
	deletion := commitTestDeletion(t, userID, accountDeletionReport{})

	// The upload's insert is in flight: it holds the chat row's key-share
	// lock until it commits.
	upload, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer upload.Rollback(ctx)
	attID := uuid.Must(uuid.NewV7()).String()
	fileKey := "workspaces/" + ws + "/" + attID + ".png"
	dbfx.Cleanup(t, `DELETE FROM attachment WHERE id = $1`, attID)
	if _, err := h.Queries.WithTx(upload).CreateAttachment(ctx, db.CreateAttachmentParams{
		ID: parseUUID(attID), WorkspaceID: parseUUID(ws), UploaderType: "member", UploaderID: parseUUID(userID),
		ChatSessionID: parseUUID(chat), Filename: "late.png", Url: "https://cdn.example.com/" + fileKey,
		ContentType: "image/png", SizeBytes: 10,
	}); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		h.RunAccountDeletionCleanup(ctx, deletion.ID)
	}()
	// Let the cleanup reach the chat lock, then let the upload commit.
	time.Sleep(300 * time.Millisecond)
	if err := upload.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("cleanup did not finish")
	}

	row, _ := h.Queries.GetAccountDeletionByUser(ctx, parseUUID(userID))
	if row.Status != "completed" {
		t.Fatalf("deletion = step %s error %q, want completed", row.Step, row.LastError.String)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if !strings.Contains(strings.Join(store.deleted, ","), fileKey) {
		t.Fatalf("deleted objects = %v, want the file uploaded during the cleanup", store.deleted)
	}
}

// A log batch that is being written when a chat is deleted either lands
// before the purge deletes the logs, or finds the run purged: none of it
// survives the purge.
func TestChatRunLogBatchCannotOutliveThePurge(t *testing.T) {
	ctx := context.Background()
	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Log race", "account-deletion-log-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	agent := dbfx.Agent(t, "Chat agent", "", testutil.Cols{"workspace_id": ws, "owner_id": userID})
	chatID := dbfx.ChatSession(t, agent, testutil.Cols{"workspace_id": ws, "creator_id": userID})
	run := dbfx.Task(t, agent, testutil.Cols{"chat_session_id": chatID, "status": "completed", "completed_at": testutil.Raw("now()")})
	dbfx.Cleanup(t, `DELETE FROM task_message WHERE task_id = $1`, run)
	session, err := testHandler.Queries.GetChatSession(ctx, parseUUID(chatID))
	if err != nil {
		t.Fatal(err)
	}

	batch := func(q *db.Queries, seq int32) (int, error) {
		rows, err := q.CreateTaskMessages(ctx, db.CreateTaskMessagesParams{
			TaskID: parseUUID(run), Ids: []pgtype.UUID{parseUUID(uuid.NewString())}, Seqs: []int32{seq},
			Types: []string{"text"}, Tools: []string{""}, CallIds: []string{""}, Contents: []string{"private"},
			Inputs: []string{""}, Outputs: []string{""}, CreatedAts: []string{""}, OutputTruncations: []string{""},
		})
		return len(rows), err
	}

	// A batch that started before the purge holds the run until it commits.
	inflight, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer inflight.Rollback(ctx)
	if n, err := batch(testHandler.Queries.WithTx(inflight), 1); err != nil || n != 1 {
		t.Fatalf("in-flight batch = %d, %v", n, err)
	}

	purged := make(chan error, 1)
	go func() {
		tx, err := testPool.Begin(ctx)
		if err != nil {
			purged <- err
			return
		}
		defer tx.Rollback(ctx)
		if _, err := service.DeleteChatSessionRows(ctx, testHandler.Queries.WithTx(tx), session); err != nil {
			purged <- err
			return
		}
		purged <- tx.Commit(ctx)
	}()
	time.Sleep(300 * time.Millisecond)
	if err := inflight.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-purged; err != nil {
		t.Fatal(err)
	}

	// A batch that arrives after the purge writes nothing.
	if n, err := batch(testHandler.Queries, 2); err != nil || n != 0 {
		t.Fatalf("late batch = %d, %v; want nothing written", n, err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_message WHERE task_id = $1`, run); n != 0 {
		t.Fatalf("log rows left = %d", n)
	}
}

func TestAccountDeletionPayerCheckNeedsAnExplicitList(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"empty list", `{"payer_workspace_ids":[]}`, true},
		{"one workspace", `{"payer_workspace_ids":["` + uuid.NewString() + `"]}`, true},
		{"missing field", `{}`, false},
		{"null field", `{"payer_workspace_ids":null}`, false},
		{"invalid id", `{"payer_workspace_ids":["not-a-uuid"]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := *testHandler
			h.CloudClient = staticCloudProxy{status: http.StatusOK, body: tc.body}
			_, err := h.accountDeletionPayerWorkspaces(context.Background(), uuid.NewString())
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

type staticCloudProxy struct {
	status int
	body   string
}

func (staticCloudProxy) Enabled() bool { return true }

func (p staticCloudProxy) Do(context.Context, cloudclient.Request) (*cloudclient.Response, error) {
	return &cloudclient.Response{StatusCode: p.status, Body: []byte(p.body)}, nil
}

// pathCloudProxy answers Cloud requests by path prefix.
type pathCloudProxy map[string]string

func (pathCloudProxy) Enabled() bool { return true }

func (p pathCloudProxy) Do(_ context.Context, req cloudclient.Request) (*cloudclient.Response, error) {
	for prefix, body := range p {
		if strings.HasPrefix(req.Path, prefix) {
			return &cloudclient.Response{StatusCode: http.StatusOK, Body: []byte(body)}, nil
		}
	}
	return &cloudclient.Response{StatusCode: http.StatusNotFound}, nil
}

// A workspace deleted with the account follows the rule for deleting a
// workspace: a subscription that still renews has to be cancelled first.
func TestAccountDeletionRefusesWorkspaceWithRenewingSubscription(t *testing.T) {
	h := *testHandler
	withFeatureFlag(t, &h, featureflags.BillingWorkspaceSubscriptions, true)
	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Paid solo", "account-deletion-paid-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")

	for _, tc := range []struct {
		name, summary string
		want          []string
	}{
		{"renewing", `{"cancel_at_period_end":false,"available_actions":{"checkout":false}}`, []string{accountDeletionBlockerSubscriptionActive}},
		{"set to cancel", `{"cancel_at_period_end":true,"available_actions":{"checkout":false}}`, nil},
		{"unreadable", `{}`, []string{accountDeletionBlockerBillingCheckFailed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.CloudClient = pathCloudProxy{
				"/api/v1/subscriptions/": tc.summary,
				"/api/v1/users/":         `{"payer_workspace_ids":[]}`,
			}
			var preflight AccountDeletionPreflightResponse
			testutil.Call(t, h.GetAccountDeletionPreflight, deletionRequest(userID, http.MethodGet, "/api/me/deletion/preflight", nil)).
				Want(http.StatusOK).JSON(&preflight)
			var got []string
			for _, b := range preflight.Blockers {
				got = append(got, b.Kind)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("blockers = %v, want %v", got, tc.want)
			}
		})
	}
}

// A self-hosted server has no Multica Cloud URL, so there is no billing to
// check: even with workspace subscriptions turned on, the preflight reports no
// billing blocker for an account whose workspace is deleted with it.
func TestAccountDeletionSkipsBillingWithoutCloud(t *testing.T) {
	h := *testHandler
	withFeatureFlag(t, &h, featureflags.BillingWorkspaceSubscriptions, true)
	h.CloudClient = cloudclient.NewClient(cloudclient.Config{})
	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Self-hosted solo", "account-deletion-self-hosted-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")

	var preflight AccountDeletionPreflightResponse
	testutil.Call(t, h.GetAccountDeletionPreflight, deletionRequest(userID, http.MethodGet, "/api/me/deletion/preflight", nil)).
		Want(http.StatusOK).JSON(&preflight)
	if !preflight.CanDelete || len(preflight.Blockers) != 0 {
		t.Fatalf("preflight = %+v, want deletable without a billing check", preflight)
	}
	if len(preflight.WorkspacesToDelete) != 1 || preflight.WorkspacesToDelete[0].ID != ws {
		t.Fatalf("workspaces_to_delete = %+v, want [%s]", preflight.WorkspacesToDelete, ws)
	}
}

// A workspace that became the account's alone after the checks before the
// transaction ran (a co-owner left) is not deleted unchecked: the
// transaction refuses, and DeleteAccount runs the checks again.
func TestAccountDeletionCommitRefusesWorkspaceItDidNotCheck(t *testing.T) {
	ctx := context.Background()
	userID, email := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Became solo", "account-deletion-solo-late-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	codeID := dbfx.Insert(t, "verification_code", testutil.Cols{
		"email": email, "code_hash": "x", "purpose": auth.VerificationPurposeAccountDeletion,
		"expires_at": testutil.Raw("now() + interval '10 minutes'"),
	})

	_, err := testHandler.commitAccountDeletion(ctx, parseUUID(userID), email, parseUUID(codeID), "web", map[string]bool{})
	if !errors.Is(err, errAccountDeletionPlanChanged) {
		t.Fatalf("commit = %v, want errAccountDeletionPlanChanged", err)
	}
	user, err := testHandler.Queries.GetUser(ctx, parseUUID(userID))
	if err != nil || user.DeletedAt.Valid {
		t.Fatalf("account should still be live: %+v, %v", user, err)
	}
}

// When the co-owner leaves after the code was sent, the workspace the account
// is now alone in is checked like any other before the deletion commits.
func TestAccountDeletionChecksSubscriptionOfWorkspaceLeftToTheAccount(t *testing.T) {
	outbox := captureAccountEmails(t)
	h := *testHandler
	withFeatureFlag(t, &h, featureflags.BillingWorkspaceSubscriptions, true)
	h.CloudClient = pathCloudProxy{
		"/api/v1/subscriptions/": `{"cancel_at_period_end":false,"available_actions":{"checkout":false}}`,
		"/api/v1/users/":         `{"payer_workspace_ids":[]}`,
	}
	userID, email := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Paid team", "account-deletion-paid-team-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	coOwner := dbfx.User(t, "Co-owner", "account-deletion-paid-co-"+uuid.NewString()[:8]+"@example.test")
	coOwnerMember := dbfx.Member(t, ws, coOwner, "owner")

	testutil.Call(t, h.SendAccountDeletionCode, deletionRequest(userID, http.MethodPost, "/api/me/deletion/code", map[string]string{"email": email})).
		Want(http.StatusOK)
	code := outbox.last(t).Code
	dbfx.Exec(t, `DELETE FROM member WHERE id = $1`, coOwnerMember)

	resp := testutil.Call(t, h.DeleteAccount, deletionRequest(userID, http.MethodPost, "/api/me/deletion", map[string]string{"email": email, "code": code})).
		Want(http.StatusConflict).Map()
	blockers, _ := resp["blockers"].([]any)
	if len(blockers) != 1 || blockers[0].(map[string]any)["kind"] != accountDeletionBlockerSubscriptionActive {
		t.Fatalf("delete response = %v, want a subscription_active blocker", resp)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace WHERE id = $1`, ws); n != 1 {
		t.Fatal("the workspace should still exist")
	}
}

// A confirmed workspace is checked again right before the cleanup deletes
// it: with a renewing subscription it is kept and reported; when the check
// cannot run, the deletion retries.
func TestAccountDeletionCleanupChecksSubscriptionBeforeDeletingAWorkspace(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, summary string
		wantKept      bool
	}{
		{"renewing", `{"cancel_at_period_end":false,"available_actions":{"checkout":false}}`, true},
		{"unreadable", `{}`, true},
		{"none in effect", `{"cancel_at_period_end":false,"available_actions":{"checkout":true}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := *testHandler
			withFeatureFlag(t, &h, featureflags.BillingWorkspaceSubscriptions, true)
			h.CloudClient = pathCloudProxy{"/api/v1/subscriptions/": tc.summary, "/api/v1/users/": `{}`}

			userID, _ := newDeletionTestUser(t, "")
			ws := dbfx.Workspace(t, "Confirmed", "account-deletion-confirmed-"+uuid.NewString()[:8])
			dbfx.Member(t, ws, userID, "owner")
			dbfx.Cleanup(t, `DELETE FROM workspace_object_purge WHERE workspace_id = $1`, ws)
			dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1`, ws)
			deletion := commitTestDeletion(t, userID, accountDeletionReport{PlannedWorkspaceDeletes: []string{ws}})

			h.RunAccountDeletionCleanup(ctx, deletion.ID)
			kept := dbfx.Count(t, `SELECT count(*) FROM workspace WHERE id = $1`, ws) == 1
			if kept != tc.wantKept {
				t.Fatalf("workspace kept = %v, want %v", kept, tc.wantKept)
			}
			row, _ := h.Queries.GetAccountDeletionByUser(ctx, parseUUID(userID))
			switch tc.name {
			case "renewing":
				assertAccountDeletionParked(t, userID, ws)
			case "unreadable":
				if row.Status != "running" || row.Step != accountDeletionStepWorkspaces || !strings.Contains(row.LastError.String, "subscription") {
					t.Fatalf("deletion = status %s step %s error %q, want a retry of the workspaces step", row.Status, row.Step, row.LastError.String)
				}
			default:
				if row.Status != "completed" {
					t.Fatalf("deletion = status %s error %q, want completed", row.Status, row.LastError.String)
				}
			}
		})
	}
}

// A workspace the person did not confirm for deletion is never deleted, even
// when everybody else left it after the deletion committed: with nobody to
// take it over, it is reported for an operator.
func TestAccountDeletionCleanupNeverDeletesAnUnconfirmedWorkspace(t *testing.T) {
	ctx := context.Background()
	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Left alone", "account-deletion-left-alone-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1`, ws)
	deletion := commitTestDeletion(t, userID, accountDeletionReport{})

	testHandler.RunAccountDeletionCleanup(ctx, deletion.ID)
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace WHERE id = $1`, ws); n != 1 {
		t.Fatal("an unconfirmed workspace was deleted")
	}
	assertAccountDeletionParked(t, userID, ws)
}

// When a co-owner leaves before the final confirmation, the workspace the
// account is now alone in is not deleted on the strength of the earlier
// confirmation: the request answers with the new list to confirm.
func TestAccountDeletionAsksAgainWhenMoreWorkspacesWouldBeDeleted(t *testing.T) {
	outbox := captureAccountEmails(t)
	ctx := context.Background()
	userID, email := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Team", "account-deletion-team-late-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	coOwner := dbfx.User(t, "Co-owner", "account-deletion-team-co-"+uuid.NewString()[:8]+"@example.test")
	coOwnerMember := dbfx.Member(t, ws, coOwner, "owner")

	var preflight AccountDeletionPreflightResponse
	testutil.Call(t, testHandler.GetAccountDeletionPreflight, deletionRequest(userID, http.MethodGet, "/api/me/deletion/preflight", nil)).
		Want(http.StatusOK).JSON(&preflight)
	if len(preflight.WorkspacesToDelete) != 0 {
		t.Fatalf("preflight = %+v, want nothing to delete", preflight)
	}
	testutil.Call(t, testHandler.SendAccountDeletionCode, deletionRequest(userID, http.MethodPost, "/api/me/deletion/code", map[string]string{"email": email})).
		Want(http.StatusOK)
	code := outbox.last(t).Code
	dbfx.Exec(t, `DELETE FROM member WHERE id = $1`, coOwnerMember)

	resp := testutil.Call(t, testHandler.DeleteAccount, deletionRequest(userID, http.MethodPost, "/api/me/deletion", map[string]any{
		"email": email, "code": code, "workspace_ids_to_delete": []string{},
	})).Want(http.StatusConflict).Map()
	fresh, _ := resp["preflight"].(map[string]any)
	toDelete, _ := fresh["workspaces_to_delete"].([]any)
	if resp["code"] != "account_deletion_changed" || len(toDelete) != 1 || toDelete[0].(map[string]any)["id"] != ws {
		t.Fatalf("delete response = %v, want account_deletion_changed listing the workspace", resp)
	}
	user, err := testHandler.Queries.GetUser(ctx, parseUUID(userID))
	if err != nil || user.DeletedAt.Valid {
		t.Fatalf("account should still be live: %+v, %v", user, err)
	}

	// Confirming the new list goes ahead, with the same code.
	testutil.Call(t, testHandler.DeleteAccount, deletionRequest(userID, http.MethodPost, "/api/me/deletion", map[string]any{
		"email": email, "code": code, "workspace_ids_to_delete": []string{ws},
	})).Want(http.StatusOK)
	dbfx.Cleanup(t, `DELETE FROM workspace_object_purge WHERE workspace_id = $1`, ws)
	waitAccountDeletionCompleted(t, userID)
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace WHERE id = $1`, ws); n != 0 {
		t.Fatal("the confirmed workspace should be deleted")
	}
}

// assertAccountDeletionParked checks that a deletion finished everything but
// the workspace ws, reported it for an operator, and stays open to look at it
// again later.
func assertAccountDeletionParked(t *testing.T, userID, ws string) db.AccountDeletion {
	t.Helper()
	row, err := testHandler.Queries.GetAccountDeletionByUser(context.Background(), parseUUID(userID))
	if err != nil {
		t.Fatal(err)
	}
	var report accountDeletionReport
	if err := json.Unmarshal(row.Report, &report); err != nil {
		t.Fatal(err)
	}
	if row.Status != "running" || row.Step != accountDeletionStepWorkspaces || len(report.WorkspacesUnresolved) != 1 || report.WorkspacesUnresolved[0] != ws {
		t.Fatalf("deletion = status %s step %s report %+v, want it parked on %s", row.Status, row.Step, report, ws)
	}
	if report.Cloud == "" {
		t.Fatalf("report = %+v, want the steps after the workspaces done", report)
	}
	if time.Until(row.NextAttemptAt.Time) < 23*time.Hour {
		t.Fatalf("next attempt at %v, want about a day out", row.NextAttemptAt.Time)
	}
	return row
}

// The cleanup settles who is in a confirmed workspace right before deleting
// anything in it, against joins under way: a join through a share link, or
// any other member insert, that commits while the cleanup is deciding is
// seen, and the workspace is handed over instead of deleted with the work.
func TestAccountDeletionCleanupWaitsForAJoinBeforeDeleting(t *testing.T) {
	for _, viaLink := range []bool{true, false} {
		name := "member insert"
		if viaLink {
			name = "share link"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			userID, _ := newDeletionTestUser(t, "")
			ws := dbfx.Workspace(t, "Joined late", "account-deletion-joined-late-"+uuid.NewString()[:8])
			dbfx.Member(t, ws, userID, "owner")
			dbfx.Cleanup(t, `DELETE FROM workspace_share_link WHERE workspace_id = $1`, ws)
			link := dbfx.Insert(t, "workspace_share_link", testutil.Cols{
				"workspace_id": ws, "code": "acct-del-" + uuid.NewString(), "created_by": userID, "role": "member",
			})
			joiner := dbfx.User(t, "Joiner", "account-deletion-late-joiner-"+uuid.NewString()[:8]+"@example.test")
			dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, ws, joiner)
			deletion := commitTestDeletion(t, userID, accountDeletionReport{PlannedWorkspaceDeletes: []string{ws}})

			join, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer join.Rollback(ctx)
			if viaLink {
				if _, err := testHandler.Queries.WithTx(join).ClaimShareLinkByID(ctx, parseUUID(link)); err != nil {
					t.Fatal(err)
				}
			}
			// CreateMember is every join's way in; its key-share lock on the
			// workspace row is what the cleanup has to wait for.
			if _, err := testHandler.Queries.WithTx(join).CreateMember(ctx, db.CreateMemberParams{
				WorkspaceID: parseUUID(ws), UserID: parseUUID(joiner), Role: "member",
			}); err != nil {
				t.Fatal(err)
			}

			done := make(chan struct{})
			go func() {
				defer close(done)
				testHandler.RunAccountDeletionCleanup(ctx, deletion.ID)
			}()
			time.Sleep(300 * time.Millisecond)
			if err := join.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("cleanup did not finish")
			}

			if n := dbfx.Count(t, `SELECT count(*) FROM workspace WHERE id = $1`, ws); n != 1 {
				t.Fatal("the workspace was deleted with the joiner in it")
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2 AND role = 'owner'`, ws, joiner); n != 1 {
				t.Fatal("the joiner should take the workspace over")
			}
			row, _ := testHandler.Queries.GetAccountDeletionByUser(ctx, parseUUID(userID))
			if row.Status != "completed" {
				t.Fatalf("deletion = step %s error %q, want completed", row.Step, row.LastError.String)
			}
		})
	}
}

// hookCloudProxy answers the subscription summary after running onSummary,
// to act in the window between the cleanup settling a workspace's members and
// deleting it.
type hookCloudProxy struct {
	summary   string
	onSummary func()
}

func (hookCloudProxy) Enabled() bool { return true }

func (p hookCloudProxy) Do(_ context.Context, req cloudclient.Request) (*cloudclient.Response, error) {
	if strings.HasPrefix(req.Path, "/api/v1/subscriptions/") {
		if p.onSummary != nil {
			p.onSummary()
		}
		return &cloudclient.Response{StatusCode: http.StatusOK, Body: []byte(p.summary)}, nil
	}
	return &cloudclient.Response{StatusCode: http.StatusOK, Body: []byte(`{}`)}, nil
}

// Once the cleanup has settled that the account is alone in a confirmed
// workspace, nobody can be added to it until it is deleted, however long the
// steps in between take: here a member insert runs while the subscription is
// being checked and adds nobody.
func TestAccountDeletionKeepsAConfirmedWorkspaceClosedUntilDeleted(t *testing.T) {
	ctx := context.Background()
	h := *testHandler
	withFeatureFlag(t, &h, featureflags.BillingWorkspaceSubscriptions, true)
	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Settled", "account-deletion-settled-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	dbfx.Cleanup(t, `DELETE FROM workspace_object_purge WHERE workspace_id = $1`, ws)
	joiner := dbfx.User(t, "Joiner", "account-deletion-settled-joiner-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, ws, joiner)
	deletion := commitTestDeletion(t, userID, accountDeletionReport{PlannedWorkspaceDeletes: []string{ws}})

	var insertErr error
	h.CloudClient = hookCloudProxy{
		summary: `{"cancel_at_period_end":false,"available_actions":{"checkout":true}}`,
		onSummary: func() {
			_, insertErr = testHandler.Queries.CreateMember(ctx, db.CreateMemberParams{
				WorkspaceID: parseUUID(ws), UserID: parseUUID(joiner), Role: "member",
			})
		},
	}
	h.RunAccountDeletionCleanup(ctx, deletion.ID)

	if !isNotFound(insertErr) {
		t.Fatalf("member insert during the deletion = %v, want nobody added", insertErr)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace WHERE id = $1`, ws); n != 0 {
		t.Fatal("the confirmed workspace should be deleted")
	}
	row, _ := h.Queries.GetAccountDeletionByUser(ctx, parseUUID(userID))
	if row.Status != "completed" {
		t.Fatalf("deletion = step %s error %q, want completed", row.Step, row.LastError.String)
	}
}

// A member insert that waits on the workspace row while the cleanup settles
// its members re-reads the row once the cleanup commits, finds it pending
// deletion, and adds nobody.
func TestMemberInsertWaitingOnTheSettlementAddsNobody(t *testing.T) {
	ctx := context.Background()
	userID, _ := newDeletionTestUser(t, "")
	ws := dbfx.Workspace(t, "Settling", "account-deletion-settling-"+uuid.NewString()[:8])
	dbfx.Member(t, ws, userID, "owner")
	joiner := dbfx.User(t, "Joiner", "account-deletion-settling-joiner-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, ws, joiner)

	settle, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer settle.Rollback(ctx)
	members, _, err := testHandler.closeWorkspaceToJoins(ctx, testHandler.Queries.WithTx(settle), parseUUID(ws), true)
	if err != nil || members != 1 {
		t.Fatalf("settle = %d, %v", members, err)
	}

	inserted := make(chan error, 1)
	go func() {
		_, err := testHandler.Queries.CreateMember(ctx, db.CreateMemberParams{
			WorkspaceID: parseUUID(ws), UserID: parseUUID(joiner), Role: "member",
		})
		inserted <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if err := settle.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-inserted; !isNotFound(err) {
		t.Fatalf("waiting member insert = %v, want nobody added", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2`, ws, joiner); n != 0 {
		t.Fatal("the joiner was added to a workspace pending deletion")
	}
}

// Joining a workspace pending deletion through a share link is refused with
// a code clients can show.
func TestJoinByShareLinkRefusesAWorkspacePendingDeletion(t *testing.T) {
	ws := dbfx.Workspace(t, "Pending", "account-deletion-pending-"+uuid.NewString()[:8], testutil.Cols{"deletion_pending_at": testutil.Raw("now()")})
	owner := dbfx.User(t, "Owner", "account-deletion-pending-owner-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, owner, "owner")
	code := "acct-del-" + uuid.NewString()
	dbfx.Cleanup(t, `DELETE FROM workspace_share_link WHERE workspace_id = $1`, ws)
	dbfx.Insert(t, "workspace_share_link", testutil.Cols{"workspace_id": ws, "code": code, "created_by": owner, "role": "member"})
	joiner := dbfx.User(t, "Joiner", "account-deletion-pending-joiner-"+uuid.NewString()[:8]+"@example.test")

	resp := joinWorkspaceByLink(t, code, joiner).Want(http.StatusConflict).Map()
	if resp["code"] != workspaceDeletionPendingCode {
		t.Fatalf("join = %v, want %s", resp, workspaceDeletionPendingCode)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2`, ws, joiner); n != 0 {
		t.Fatal("the joiner was added")
	}
}
