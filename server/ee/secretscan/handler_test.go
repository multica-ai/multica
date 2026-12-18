package secretscan

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/entitlement/entitlementtest"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var (
	testPool    *pgxpool.Pool
	testHandler *handler.Handler
	testService *Service
)

func TestMain(m *testing.M) {
	ctx := context.Background()
	dbURL := os.Getenv("DATABASE_URL")
	dbConfigured := dbURL != ""
	if !dbConfigured {
		dbURL = "postgres://multica:multica@localhost:5432/multica?sslmode=disable"
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err == nil {
		err = pool.Ping(ctx)
	}
	if err != nil {
		if dbConfigured {
			fmt.Fprintln(os.Stderr, "secret scan tests: database from DATABASE_URL not reachable:", err)
			os.Exit(1)
		}
		fmt.Printf("Skipping tests: database not reachable: %v\n", err)
		os.Exit(0)
	}
	hub := realtime.NewHub()
	go hub.Run()
	testPool = pool
	testHandler = handler.New(db.New(pool), pool, hub, events.New(), service.NewEmailService(), nil, nil, analytics.NoopClient{}, handler.Config{})
	testService = New(testHandler)
	testHandler.SetCommentScanner(testService)
	testService.subscribe(testHandler.Bus)
	code := m.Run()
	pool.Close()
	os.Exit(code)
}

// asm keeps fake secrets out of the source as whole strings, so push
// protection and secret scanners do not flag the fixtures.
func asm(parts ...string) string { return strings.Join(parts, "") }

var githubToken = asm("ghp_", "7Hq2LmZx9VbR4tKp1sWcY8nDf3GjU6aE0oQi")

// env is a workspace of its own with an owner, the author of the comments
// under test, and a member who did not write them.
type env struct {
	fx          *testutil.Fixture
	workspaceID string
	ownerID     string
	authorID    string
	otherID     string
	issueID     string
}

func newEnv(t *testing.T) env {
	t.Helper()
	fx := testutil.New(testPool, "", "")
	suffix := uuid.NewString()[:8]
	ownerID := fx.User(t, "Scan Owner", "scan-owner-"+suffix+"@multica.ai")
	authorID := fx.User(t, "Scan Author", "scan-author-"+suffix+"@multica.ai")
	otherID := fx.User(t, "Scan Other", "scan-other-"+suffix+"@multica.ai")
	workspaceID := fx.Workspace(t, "Scan Tests", "scan-tests-"+suffix)
	fx.Member(t, workspaceID, ownerID, "owner")
	fx.Member(t, workspaceID, authorID, "member")
	fx.Member(t, workspaceID, otherID, "member")
	fx = testutil.New(testPool, workspaceID, ownerID)
	fx.Cleanup(t, `DELETE FROM entitlement_feature_attempt WHERE workspace_id = $1`, workspaceID)
	fx.Cleanup(t, `DELETE FROM secret_scan_setting WHERE workspace_id = $1`, workspaceID)
	fx.Cleanup(t, `DELETE FROM secret_finding WHERE workspace_id = $1`, workspaceID)
	fx.Cleanup(t, `DELETE FROM inbox_item WHERE workspace_id = $1`, workspaceID)
	fx.Cleanup(t, `DELETE FROM comment WHERE workspace_id = $1`, workspaceID)
	issueID := fx.Issue(t, "Payments webhook 502")
	return env{fx: fx, workspaceID: workspaceID, ownerID: ownerID, authorID: authorID, otherID: otherID, issueID: issueID}
}

func (e env) withFeature(t *testing.T, decision entitlement.FeatureDecision) {
	t.Helper()
	prev := testHandler.Features
	stub := entitlementtest.New()
	stub.SetFeature(uuid.MustParse(e.workspaceID), entitlement.FeatureSecretScanning, decision)
	testHandler.Features = stub
	t.Cleanup(func() { testHandler.Features = prev })
}

func (e env) request(userID, method, path string, body any, params ...string) *http.Request {
	req := testutil.WithHeaders(testutil.JSONRequest(method, path, body), "X-User-ID", userID, "X-Workspace-ID", e.workspaceID)
	return testutil.WithURLParams(req, params...)
}

func (e env) comment(t *testing.T, userID, content string) handler.CommentResponse {
	t.Helper()
	return e.commentOn(t, userID, e.issueID, content)
}

func (e env) commentOn(t *testing.T, userID, issueID, content string) handler.CommentResponse {
	t.Helper()
	var c handler.CommentResponse
	testutil.Call(t, testHandler.CreateComment, e.request(userID, http.MethodPost, "/api/issues/"+issueID+"/comments",
		map[string]any{"content": content}, "id", issueID)).Want(http.StatusCreated).JSON(&c)
	return c
}

func (e env) edit(t *testing.T, userID, commentID, content string) {
	t.Helper()
	testutil.Call(t, testHandler.UpdateComment, e.request(userID, http.MethodPut, "/api/comments/"+commentID,
		map[string]any{"content": content}, "commentId", commentID)).Want(http.StatusOK)
}

func (e env) content(t *testing.T, commentID string) string {
	t.Helper()
	var content string
	e.fx.QueryRow(t, `SELECT content FROM comment WHERE id = $1`, commentID).Scan(&content)
	return content
}

func (e env) issueFindings(t *testing.T, userID string) []FindingResponse {
	t.Helper()
	var resp struct {
		Findings []FindingResponse `json:"findings"`
	}
	testutil.Call(t, testService.ListIssueFindings, e.request(userID, http.MethodGet, "/api/secret-scan/issues/"+e.issueID+"/findings", nil, "issueId", e.issueID)).
		Want(http.StatusOK).JSON(&resp)
	return resp.Findings
}

func (e env) statusOf(t *testing.T, commentID string) string {
	t.Helper()
	var status string
	e.fx.QueryRow(t, `SELECT status FROM secret_finding WHERE comment_id = $1`, commentID).Scan(&status)
	return status
}

func (e env) setMode(t *testing.T, mode string) {
	t.Helper()
	testutil.Call(t, testService.UpdateSettings, e.request(e.ownerID, http.MethodPut, "/api/secret-scan/settings", map[string]any{"mode": mode})).Want(http.StatusOK)
}

func TestCommentWithSecretIsReportedToAuthorAndAdmins(t *testing.T) {
	e := newEnv(t)
	c := e.comment(t, e.authorID, "use this:\n\n```\nexport GITHUB_TOKEN="+githubToken+"\n```")

	if got := e.content(t, c.ID); !strings.Contains(got, githubToken) {
		t.Fatalf("notify mode changed the comment: %q", got)
	}
	author := e.issueFindings(t, e.authorID)
	if len(author) != 1 || author[0].Rule != "github_token" || author[0].Masked != "ghp_••••••••0oQi" || author[0].CommentID != c.ID {
		t.Fatalf("author findings = %+v", author)
	}
	if got := e.issueFindings(t, e.ownerID); len(got) != 1 {
		t.Fatalf("admin findings = %+v", got)
	}
	if got := e.issueFindings(t, e.otherID); len(got) != 0 {
		t.Fatalf("another member sees findings: %+v", got)
	}
	if n := e.fx.Count(t, `SELECT count(*) FROM secret_finding WHERE comment_id = $1 AND (masked LIKE '%' || $2 || '%' OR fingerprint = $2)`, c.ID, githubToken); n != 0 {
		t.Fatal("a finding stores the secret")
	}
}

func TestCommentWithoutSecretRecordsNothing(t *testing.T) {
	e := newEnv(t)
	e.comment(t, e.authorID, "set GITHUB_TOKEN in your shell, then run pnpm install")
	if n := e.fx.Count(t, `SELECT count(*) FROM secret_finding WHERE workspace_id = $1`, e.workspaceID); n != 0 {
		t.Fatalf("findings = %d, want 0", n)
	}
}

func TestRedactModeStoresPlaceholder(t *testing.T) {
	e := newEnv(t)
	e.setMode(t, ModeRedact)
	c := e.comment(t, e.authorID, "token "+githubToken)

	if want := "token [REDACTED GITHUB TOKEN]"; c.Content != want || e.content(t, c.ID) != want {
		t.Fatalf("content = %q / %q, want %q", c.Content, e.content(t, c.ID), want)
	}
	if got := e.statusOf(t, c.ID); got != StatusRedacted {
		t.Fatalf("status = %q, want redacted", got)
	}
	if got := e.issueFindings(t, e.authorID); len(got) != 0 {
		t.Fatalf("a redacted finding is still open: %+v", got)
	}
}

func TestRedactRewritesCommentAndNotificationCopies(t *testing.T) {
	e := newEnv(t)
	c := e.comment(t, e.authorID, "token "+githubToken+" for payments-sdk")
	e.fx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id": e.workspaceID, "recipient_type": "member", "recipient_id": e.ownerID,
		"type": "new_comment", "issue_id": e.issueID, "title": "New comment",
		"body": "token " + githubToken + " for payments-sdk", "details": fmt.Sprintf(`{"comment_id":"%s"}`, c.ID),
	})
	findings := e.issueFindings(t, e.authorID)
	ids := []string{findings[0].ID}

	testutil.Call(t, testService.Redact, e.request(e.otherID, http.MethodPost, "/api/secret-scan/findings/redact", map[string]any{"finding_ids": ids})).
		Want(http.StatusNotFound)
	testutil.Call(t, testService.Redact, e.request(e.authorID, http.MethodPost, "/api/secret-scan/findings/redact", map[string]any{"finding_ids": ids})).
		Want(http.StatusOK)

	want := "token [REDACTED GITHUB TOKEN] for payments-sdk"
	if got := e.content(t, c.ID); got != want {
		t.Fatalf("comment = %q, want %q", got, want)
	}
	var body string
	e.fx.QueryRow(t, `SELECT body FROM inbox_item WHERE issue_id = $1`, e.issueID).Scan(&body)
	if body != want {
		t.Fatalf("inbox body = %q, want %q", body, want)
	}
	if got := e.statusOf(t, c.ID); got != StatusRedacted {
		t.Fatalf("status = %q, want redacted", got)
	}
}

func TestEditingSecretOutResolvesFinding(t *testing.T) {
	e := newEnv(t)
	c := e.comment(t, e.authorID, "token "+githubToken)
	e.edit(t, e.authorID, c.ID, "token rotated, ask me in DM")
	if got := e.statusOf(t, c.ID); got != StatusResolved {
		t.Fatalf("status = %q, want resolved", got)
	}
}

func TestDismissedFindingStaysDismissedAcrossEdits(t *testing.T) {
	e := newEnv(t)
	c := e.comment(t, e.authorID, "token "+githubToken)
	findings := e.issueFindings(t, e.authorID)
	testutil.Call(t, testService.Dismiss, e.request(e.authorID, http.MethodPost, "/api/secret-scan/findings/dismiss",
		map[string]any{"finding_ids": []string{findings[0].ID}})).Want(http.StatusOK)

	e.edit(t, e.authorID, c.ID, "token "+githubToken+" (test fixture, not a real key)")
	if got := e.statusOf(t, c.ID); got != StatusDismissed {
		t.Fatalf("status = %q, want dismissed", got)
	}
}

func TestDeletingCommentDropsFindings(t *testing.T) {
	e := newEnv(t)
	c := e.comment(t, e.authorID, "token "+githubToken)
	testutil.Call(t, testHandler.DeleteComment, e.request(e.authorID, http.MethodDelete, "/api/comments/"+c.ID, nil, "commentId", c.ID)).
		Want(http.StatusNoContent)
	if n := e.fx.Count(t, `SELECT count(*) FROM secret_finding WHERE comment_id = $1`, c.ID); n != 0 {
		t.Fatalf("findings = %d after delete, want 0", n)
	}
}

func TestDeletingCommentIntoTombstoneDropsFindings(t *testing.T) {
	e := newEnv(t)
	parent := e.comment(t, e.authorID, "token "+githubToken)
	testutil.Call(t, testHandler.CreateComment, e.request(e.otherID, http.MethodPost, "/api/issues/"+e.issueID+"/comments",
		map[string]any{"content": "reply keeping thread alive", "parent_id": parent.ID}, "id", e.issueID)).Want(http.StatusCreated)
	testutil.Call(t, testHandler.DeleteComment, e.request(e.authorID, http.MethodDelete, "/api/comments/"+parent.ID, nil, "commentId", parent.ID)).
		Want(http.StatusNoContent)
	if n := e.fx.Count(t, `SELECT count(*) FROM secret_finding WHERE comment_id = $1`, parent.ID); n != 0 {
		t.Fatalf("findings = %d after tombstone delete, want 0", n)
	}
}

func TestSettingsAreForAdmins(t *testing.T) {
	e := newEnv(t)
	testutil.Call(t, testService.GetSettings, e.request(e.authorID, http.MethodGet, "/api/secret-scan/settings", nil)).Want(http.StatusForbidden)
	testutil.Call(t, testService.ListFindings, e.request(e.authorID, http.MethodGet, "/api/secret-scan/findings", nil)).Want(http.StatusForbidden)
	testutil.Call(t, testService.UpdateSettings, e.request(e.ownerID, http.MethodPut, "/api/secret-scan/settings", map[string]any{"mode": "delete"})).
		Want(http.StatusBadRequest)

	var s SettingsResponse
	testutil.Call(t, testService.GetSettings, e.request(e.ownerID, http.MethodGet, "/api/secret-scan/settings", nil)).Want(http.StatusOK).JSON(&s)
	if s.Mode != ModeNotify {
		t.Fatalf("default settings = %+v", s)
	}
}

func TestAdminListCountsSecretsOnceAndHidesPrivateProjects(t *testing.T) {
	e := newEnv(t)
	billing := e.fx.Issue(t, "Billing export", testutil.Cols{"project_id": e.fx.Project(t, "Billing")})
	private := e.fx.Project(t, "Private", testutil.Cols{"visibility": "private"})
	e.fx.InsertNoID(t, "project_member", testutil.Cols{"workspace_id": e.workspaceID, "project_id": private, "user_id": e.authorID},
		`project_id = $1`, private)
	hidden := e.fx.Issue(t, "Private rollout", testutil.Cols{"project_id": private})

	e.comment(t, e.authorID, "token "+githubToken)
	e.commentOn(t, e.authorID, billing, "same token "+githubToken)
	e.commentOn(t, e.authorID, hidden, "another "+asm("ghp_", "Zr8Kd2Qw5Lx1Vn7Bt4Hy9Pm3Cf6Js0Ga2Ue"))

	var list ListFindingsResponse
	testutil.Call(t, testService.ListFindings, e.request(e.ownerID, http.MethodGet, "/api/secret-scan/findings", nil)).Want(http.StatusOK).JSON(&list)
	if list.Counts.Open != 1 || len(list.Findings) != 2 {
		t.Fatalf("counts = %+v, findings = %d; want one secret in two comments", list.Counts, len(list.Findings))
	}
	for _, f := range list.Findings {
		if f.IssueID == hidden {
			t.Fatalf("admin outside the private project sees %+v", f)
		}
	}
}

func TestBusinessFeatureGateRestrictsNewScansAndAutoRedactButKeepsExistingManageable(t *testing.T) {
	e := newEnv(t)
	// First record one finding while the workspace has Business (no restriction).
	e.setMode(t, ModeRedact)
	e.setMode(t, ModeNotify)
	existing := e.comment(t, e.authorID, "existing "+githubToken)
	if len(e.issueFindings(t, e.authorID)) != 1 {
		t.Fatal("expected initial finding before downgrade")
	}

	// Simulate downgrade below Business (enforce).
	e.withFeature(t, entitlement.FeatureDecision{Action: entitlement.ActionEnforce, Reason: entitlement.ReasonRefreshed})

	// New comments are not scanned or redacted when restricted.
	after := e.comment(t, e.authorID, "new "+asm("ghp_", "Zr8Kd2Qw5Lx1Vn7Bt4Hy9Pm3Cf6Js0Ga2Ue"))
	if n := e.fx.Count(t, `SELECT count(*) FROM secret_finding WHERE comment_id = $1`, after.ID); n != 0 {
		t.Fatalf("restricted workspace scanned new comment: %d findings", n)
	}

	// Enabling auto-redact is rejected with 403 feature_locked.
	var locked struct {
		Code    string `json:"code"`
		Feature string `json:"feature"`
	}
	testutil.Call(t, testService.UpdateSettings, e.request(e.ownerID, http.MethodPut, "/api/secret-scan/settings", map[string]any{"mode": ModeRedact})).
		Want(http.StatusForbidden).JSON(&locked)
	if locked.Code != "feature_locked" || locked.Feature != string(entitlement.FeatureSecretScanning) {
		t.Fatalf("locked response = %+v", locked)
	}
	if n := e.fx.Count(t, `SELECT count(*) FROM entitlement_feature_attempt WHERE workspace_id = $1 AND feature = 'secret_scanning' AND enforced_count > 0`, e.workspaceID); n != 1 {
		t.Fatalf("expected enforced attempt row, got %d", n)
	}

	// Same-value write-back stays allowed.
	testutil.Call(t, testService.UpdateSettings, e.request(e.ownerID, http.MethodPut, "/api/secret-scan/settings", map[string]any{"mode": ModeNotify})).
		Want(http.StatusOK)

	// Existing findings remain readable and redactable after downgrade.
	findings := e.issueFindings(t, e.authorID)
	if len(findings) != 1 || findings[0].CommentID != existing.ID {
		t.Fatalf("existing findings after downgrade = %+v", findings)
	}
	testutil.Call(t, testService.Redact, e.request(e.authorID, http.MethodPost, "/api/secret-scan/findings/redact",
		map[string]any{"finding_ids": []string{findings[0].ID}})).Want(http.StatusOK)
	if got := e.statusOf(t, existing.ID); got != StatusRedacted {
		t.Fatalf("existing finding status after redact = %q, want redacted", got)
	}
}

func TestBusinessFeatureObserveRecordsAttemptAndAllowsUsage(t *testing.T) {
	e := newEnv(t)
	e.withFeature(t, entitlement.FeatureDecision{Action: entitlement.ActionObserve, Reason: entitlement.ReasonRefreshed})

	e.setMode(t, ModeRedact)
	if n := e.fx.Count(t, `SELECT count(*) FROM entitlement_feature_attempt WHERE workspace_id = $1 AND feature = 'secret_scanning' AND observed_count > 0`, e.workspaceID); n != 1 {
		t.Fatalf("expected observed attempt row, got %d", n)
	}
	c := e.comment(t, e.authorID, "token "+githubToken)
	if got := e.content(t, c.ID); got != "token [REDACTED GITHUB TOKEN]" {
		t.Fatalf("observe mode did not run redact mode: %q", got)
	}

	// Switching redact -> notify stays allowed even under enforce.
	e.withFeature(t, entitlement.FeatureDecision{Action: entitlement.ActionEnforce, Reason: entitlement.ReasonRefreshed})
	testutil.Call(t, testService.UpdateSettings, e.request(e.ownerID, http.MethodPut, "/api/secret-scan/settings", map[string]any{"mode": ModeNotify})).
		Want(http.StatusOK)
}
