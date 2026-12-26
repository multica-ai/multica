package secretscan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yuin/goldmark"

	"github.com/multica-ai/multica/server/ee/secretscan/scandb"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/entitlement/entitlementtest"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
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

func renderMarkdown(t *testing.T, src string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := goldmark.Convert([]byte(src), &buf); err != nil {
		t.Fatalf("goldmark.Convert: %v", err)
	}
	return buf.String()
}

func TestQuestionCardAutoAndManualRedactCleanStructuredFields(t *testing.T) {
	e := newEnv(t)
	e.fx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), e.issueID)
	e.fx.Cleanup(t, testutil.DeleteAgentsWhere("workspace_id = $1"), e.workspaceID)
	e.fx.Cleanup(t, testutil.DeleteRuntimesWhere(`workspace_id = $1`), e.workspaceID)

	rtID := e.fx.Runtime(t, "rt-q")
	agentID := e.fx.Agent(t, "Asker", rtID, testutil.Cols{"visibility": "workspace", "permission_mode": "public_to"})
	taskID := e.fx.Task(t, agentID, testutil.Cols{"runtime_id": rtID, "issue_id": e.issueID, "status": "running"})

	// Place the secret ONLY in an option description (which RenderQuestion
	// backslash-escapes with ghp\_...) to verify Markdown escaping cannot hide
	// secrets from either manual or automatic redaction.
	tok1 := asm("ghp_", "Ab1Cd2Ef3Gh4Ij5Kl6Mn7Op8Qr9St0Uv1Wx2")
	tok2 := asm("ghp_", "Yz9Xw8Vu7Ts6Rq5Po4Nm3Lk2Ji1Hg0Fe9Dc8")
	body := func(tok string) map[string]any {
		return map[string]any{
			"content": "Choose an environment.",
			"question": map[string]any{
				"questions": []map[string]any{{
					"id":    "env",
					"title": "Which environment?",
					"options": []map[string]any{
						{"id": "yes", "label": "Yes", "description": "Token " + tok},
						{"id": "no", "label": "No"},
					},
				}},
			},
		}
	}
	agentPost := func(tok string) *http.Request {
		req := e.request(e.ownerID, http.MethodPost, "/api/issues/"+e.issueID+"/comments", body(tok), "id", e.issueID)
		req.Header.Set("X-Agent-ID", agentID)
		req.Header.Set("X-Task-ID", taskID)
		return req
	}

	// Notify mode + manual redact rewrites both structured JSON and regenerated Markdown content (plus inbox copy and broadcast).
	var broadcastMu sync.Mutex
	broadcastByID := map[string]handler.CommentResponse{}
	testHandler.Bus.Subscribe(protocol.EventCommentUpdated, func(ev events.Event) {
		if m, ok := ev.Payload.(map[string]any); ok {
			if resp, ok := m["comment"].(handler.CommentResponse); ok {
				broadcastMu.Lock()
				broadcastByID[resp.ID] = resp
				broadcastMu.Unlock()
			}
		}
	})

	// An agent's card is masked as it is saved even in notify mode, and the
	// finding says so.
	var masked handler.CommentResponse
	testutil.Call(t, testHandler.CreateComment, agentPost(tok1)).Want(http.StatusCreated).JSON(&masked)
	if strings.Contains(renderMarkdown(t, masked.Content), tok1) || strings.Contains(string(masked.Question), tok1) {
		t.Fatalf("agent question kept the secret: content=%q question=%s", masked.Content, masked.Question)
	}
	if status := e.statusOf(t, masked.ID); status != StatusRedacted {
		t.Fatalf("agent question finding = %q, want %q", status, StatusRedacted)
	}

	// A card stored before agent comments were masked still holds its secret.
	card, err := agentquestion.Normalize(agentquestion.Payload{Text: "Choose an environment.", Questions: []agentquestion.Question{{
		ID: "env", Title: "Which environment?",
		Options: []agentquestion.Option{{ID: "yes", Label: "Yes", Description: "Token " + tok1}, {ID: "no", Label: "No"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	cardJSON, _ := json.Marshal(card)
	write := handler.CommentWrite{Content: agentquestion.RenderQuestion(card), Question: cardJSON}
	storedID := e.fx.Comment(t, e.issueID, write.Content, testutil.Cols{"author_type": "agent", "author_id": agentID, "question": string(cardJSON)})
	qComment, err := testHandler.Queries.GetComment(context.Background(), util.MustParseUUID(storedID))
	if err != nil {
		t.Fatal(err)
	}
	_, saved := testService.ScanComment(context.Background(), qComment.WorkspaceID, write, false)
	saved(context.Background(), qComment)
	// Seed an inbox notification copy carrying the escaped Markdown body.
	e.fx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id": e.workspaceID, "recipient_type": "member", "recipient_id": e.ownerID,
		"type": "new_comment", "issue_id": e.issueID, "title": "New comment",
		"body": qComment.Content, "details": fmt.Sprintf(`{"comment_id":"%s"}`, storedID),
	})
	findings := e.issueFindings(t, e.ownerID)
	if len(findings) != 1 {
		t.Fatalf("question findings = %+v, want 1", findings)
	}
	testutil.Call(t, testService.Redact, e.request(e.ownerID, http.MethodPost, "/api/secret-scan/findings/redact",
		map[string]any{"finding_ids": []string{findings[0].ID}})).Want(http.StatusOK)

	var storedContent string
	var storedQuestion []byte
	e.fx.QueryRow(t, `SELECT content, question FROM comment WHERE id = $1`, storedID).Scan(&storedContent, &storedQuestion)
	renderedManual := renderMarkdown(t, storedContent)
	if strings.Contains(storedContent, tok1) || strings.Contains(renderedManual, tok1) || strings.Contains(string(storedQuestion), tok1) {
		t.Fatalf("manual redact left secret in question card: content=%q rendered=%q question=%s", storedContent, renderedManual, storedQuestion)
	}
	var inboxBody string
	e.fx.QueryRow(t, `SELECT body FROM inbox_item WHERE details->>'comment_id' = $1`, storedID).Scan(&inboxBody)
	if strings.Contains(renderMarkdown(t, inboxBody), tok1) {
		t.Fatalf("manual redact left escaped secret in inbox copy: %q", inboxBody)
	}
	broadcastMu.Lock()
	broadcast := broadcastByID[storedID]
	broadcastMu.Unlock()
	if strings.Contains(renderMarkdown(t, broadcast.Content), tok1) || strings.Contains(string(broadcast.Question), tok1) || !strings.Contains(string(broadcast.Question), "[REDACTED GITHUB TOKEN]") {
		t.Fatalf("broadcast question not redacted: content=%q question=%s", broadcast.Content, broadcast.Question)
	}

	// Auto-redact mode cleans structured question JSON first and regenerates content before save.
	e.setMode(t, ModeRedact)
	var autoComment handler.CommentResponse
	testutil.Call(t, testHandler.CreateComment, agentPost(tok2)).Want(http.StatusCreated).JSON(&autoComment)
	if strings.Contains(renderMarkdown(t, autoComment.Content), tok2) || strings.Contains(string(autoComment.Question), tok2) {
		t.Fatalf("auto-redact response leaked secret: content=%q question=%s", autoComment.Content, autoComment.Question)
	}
	e.fx.QueryRow(t, `SELECT content, question FROM comment WHERE id = $1`, autoComment.ID).Scan(&storedContent, &storedQuestion)
	if renderedAuto := renderMarkdown(t, storedContent); strings.Contains(renderedAuto, tok2) || strings.Contains(string(storedQuestion), tok2) {
		t.Fatalf("auto-redact DB leaked secret: content=%q rendered=%q question=%s", storedContent, renderedAuto, storedQuestion)
	}
}

func TestQuestionAnswerAndQuickActionCommentsAreScanned(t *testing.T) {
	e := newEnv(t)
	e.fx.Cleanup(t, `DELETE FROM quick_action WHERE workspace_id = $1`, e.workspaceID)
	e.fx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id = $1`), e.issueID)
	e.fx.Cleanup(t, testutil.DeleteAgentsWhere("workspace_id = $1"), e.workspaceID)
	e.fx.Cleanup(t, testutil.DeleteRuntimesWhere(`workspace_id = $1`), e.workspaceID)

	rtID := e.fx.Runtime(t, "rt")
	agentID := e.fx.Agent(t, "Helper", rtID, testutil.Cols{"visibility": "workspace", "permission_mode": "public_to"})
	e.fx.Exec(t, `INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, 'workspace', $2) ON CONFLICT DO NOTHING`, agentID, e.workspaceID)

	// Quick action comment holding a secret is scanned (notify + redact).
	qaTok := asm("ghp_", "Qa1Wb2Ec3Rd4Tf5Yg6Uh7Ij8Ok9Pl0Mn1Bv2")
	qaID := e.fx.Insert(t, "quick_action", testutil.Cols{
		"workspace_id": e.workspaceID, "name": "Deploy", "description": "", "assignee_type": "agent", "assignee_id": agentID,
		"prompt": "deploy with " + qaTok, "visibility": "public", "created_by_type": "member", "created_by_id": e.ownerID,
	})
	var qaComment handler.CommentResponse
	testutil.Call(t, testHandler.RunQuickAction, e.request(e.authorID, http.MethodPost, "/api/issues/"+e.issueID+"/quick-actions/"+qaID+"/run", nil, "id", e.issueID, "quickActionId", qaID)).
		Want(http.StatusCreated).JSON(&qaComment)
	if n := e.fx.Count(t, `SELECT count(*) FROM secret_finding WHERE comment_id = $1 AND status = 'open'`, qaComment.ID); n != 1 {
		t.Fatalf("quick action findings = %d, want 1", n)
	}

	// 1) Question answer with secret ONLY in free-text Other (notify + manual redact):
	//    both question_answer JSON and Goldmark-rendered Markdown content must be clean.
	makeQuestion := func(qType, title, devLabel string) string {
		qPayload, _ := json.Marshal(agentquestion.Payload{
			Questions: []agentquestion.Question{{
				ID: "tok", Type: qType, Title: title,
				Options: []agentquestion.Option{{ID: "dev", Label: devLabel}, {ID: "prod", Label: "Prod"}},
			}},
		})
		return e.fx.Comment(t, e.issueID, title, testutil.Cols{
			"author_type": "agent", "author_id": agentID, "question": string(qPayload),
		})
	}
	qManualOther := makeQuestion(agentquestion.TypeSingle, "Which env?", "Dev")
	ansTokManual := asm("ghp_", "An1Sw2Er3To4Ke5N6Xy7Za8Bc9De0Fg1Hi2J")
	var ansResp handler.AnswerCommentQuestionResponse
	testutil.Call(t, testHandler.AnswerCommentQuestion, e.request(e.authorID, http.MethodPost, "/api/comments/"+qManualOther+"/answer", map[string]any{
		"answers": []map[string]any{{"question_id": "tok", "other": "use " + ansTokManual}},
	}, "commentId", qManualOther)).Want(http.StatusCreated).JSON(&ansResp)
	if n := e.fx.Count(t, `SELECT count(*) FROM secret_finding WHERE comment_id = $1 AND status = 'open'`, ansResp.Answer.ID); n != 1 {
		t.Fatalf("question answer findings = %d, want 1", n)
	}
	var ansFindingID string
	for _, f := range e.issueFindings(t, e.authorID) {
		if f.CommentID == ansResp.Answer.ID {
			ansFindingID = f.ID
		}
	}
	testutil.Call(t, testService.Redact, e.request(e.authorID, http.MethodPost, "/api/secret-scan/findings/redact",
		map[string]any{"finding_ids": []string{ansFindingID}})).Want(http.StatusOK)
	var ansContent string
	var ansJSON []byte
	e.fx.QueryRow(t, `SELECT content, question_answer FROM comment WHERE id = $1`, ansResp.Answer.ID).Scan(&ansContent, &ansJSON)
	if rendered := renderMarkdown(t, ansContent); strings.Contains(rendered, ansTokManual) || strings.Contains(string(ansJSON), ansTokManual) {
		t.Fatalf("manual answer redact left secret: content=%q rendered=%q json=%s", ansContent, rendered, ansJSON)
	}

	// 2) Question answer quoting a secret from the parent question's title & chosen option label (notify + manual redact).
	titleTok := asm("ghp_", "Ti1Tl2E3Se4Cr5Et6Qw7Er8Ty9Ui0Op1As2D")
	optTok := asm("ghp_", "Op1Ti2On3La4Be5L6Zx7Cv8Bn9Mq0We1Rt2Y")
	qQuotedManual := makeQuestion(agentquestion.TypeSingle, "Deploy "+titleTok+"?", "Use "+optTok)
	var quotedManualResp handler.AnswerCommentQuestionResponse
	testutil.Call(t, testHandler.AnswerCommentQuestion, e.request(e.authorID, http.MethodPost, "/api/comments/"+qQuotedManual+"/answer", map[string]any{
		"answers": []map[string]any{{"question_id": "tok", "option_ids": []string{"dev"}}},
	}, "commentId", qQuotedManual)).Want(http.StatusCreated).JSON(&quotedManualResp)
	var quotedIDs []string
	for _, f := range e.issueFindings(t, e.authorID) {
		if f.CommentID == quotedManualResp.Answer.ID {
			quotedIDs = append(quotedIDs, f.ID)
		}
	}
	if len(quotedIDs) != 2 {
		t.Fatalf("quoted answer findings = %d, want 2 (title + option label)", len(quotedIDs))
	}
	testutil.Call(t, testService.Redact, e.request(e.authorID, http.MethodPost, "/api/secret-scan/findings/redact",
		map[string]any{"finding_ids": quotedIDs})).Want(http.StatusOK)
	e.fx.QueryRow(t, `SELECT content FROM comment WHERE id = $1`, quotedManualResp.Answer.ID).Scan(&ansContent)
	if rendered := renderMarkdown(t, ansContent); strings.Contains(rendered, titleTok) || strings.Contains(rendered, optTok) {
		t.Fatalf("manual redact left quoted secret in answer: content=%q rendered=%q", ansContent, rendered)
	}

	// 3) Under auto-redact mode, answer free-text Other + quoted title/option AND quick action are all clean on save.
	e.setMode(t, ModeRedact)
	qAutoAns := makeQuestion(agentquestion.TypeMultiple, "Rotate "+titleTok+"?", "Pick "+optTok)
	ansTokAuto := asm("ghp_", "Au1To2An3Sw4Er5To6Ke7N8Hj9Kl0Zx1Cv2B")
	var autoAnsResp handler.AnswerCommentQuestionResponse
	testutil.Call(t, testHandler.AnswerCommentQuestion, e.request(e.authorID, http.MethodPost, "/api/comments/"+qAutoAns+"/answer", map[string]any{
		"answers": []map[string]any{{"question_id": "tok", "option_ids": []string{"dev"}, "other": "or " + ansTokAuto}},
	}, "commentId", qAutoAns)).Want(http.StatusCreated).JSON(&autoAnsResp)
	e.fx.QueryRow(t, `SELECT content, question_answer FROM comment WHERE id = $1`, autoAnsResp.Answer.ID).Scan(&ansContent, &ansJSON)
	for _, tok := range []string{titleTok, optTok, ansTokAuto} {
		if rendered := renderMarkdown(t, ansContent); strings.Contains(rendered, tok) || strings.Contains(renderMarkdown(t, autoAnsResp.Answer.Content), tok) || strings.Contains(string(ansJSON), tok) {
			t.Fatalf("auto-redact answer leaked %s: content=%q rendered=%q json=%s", tok[:8], ansContent, rendered, ansJSON)
		}
	}

	var qaAuto handler.CommentResponse
	testutil.Call(t, testHandler.RunQuickAction, e.request(e.authorID, http.MethodPost, "/api/issues/"+e.issueID+"/quick-actions/"+qaID+"/run", nil, "id", e.issueID, "quickActionId", qaID)).
		Want(http.StatusCreated).JSON(&qaAuto)
	if strings.Contains(qaAuto.Content, qaTok) || !strings.Contains(qaAuto.Content, "[REDACTED GITHUB TOKEN]") {
		t.Fatalf("quick action auto-redact = %q", qaAuto.Content)
	}
}

func TestAutoRedactOnEditCleansInboxAndFailureIsRetryable(t *testing.T) {
	e := newEnv(t)
	// Post in notify mode and seed an inbox notification copy.
	c := e.comment(t, e.authorID, "token "+githubToken)
	e.fx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id": e.workspaceID, "recipient_type": "member", "recipient_id": e.ownerID,
		"type": "new_comment", "issue_id": e.issueID, "title": "New comment",
		"body": "token " + githubToken, "details": fmt.Sprintf(`{"comment_id":"%s"}`, c.ID),
	})

	// Switch to redact mode and edit the comment: inbox copy must be cleaned too.
	e.setMode(t, ModeRedact)
	e.edit(t, e.authorID, c.ID, "token "+githubToken+" (edited)")
	var inboxBody string
	e.fx.QueryRow(t, `SELECT body FROM inbox_item WHERE issue_id = $1`, e.issueID).Scan(&inboxBody)
	if strings.Contains(inboxBody, githubToken) {
		t.Fatalf("auto-redact edit left secret in inbox_item: %q", inboxBody)
	}
	if got := e.statusOf(t, c.ID); got != StatusRedacted {
		t.Fatalf("status = %q, want redacted", got)
	}

	// Manual redact: if inbox cleanup fails, request returns 500, finding stays open, and retry succeeds as redacted.
	e.setMode(t, ModeNotify)
	tok2 := asm("ghp_", "Rt1Yu2Io3Pa4Sd5Fg6Hj7Kl8Zx9Cv0Bn1Mq2")
	c2 := e.comment(t, e.authorID, "retry "+tok2)
	e.fx.Insert(t, "inbox_item", testutil.Cols{
		"workspace_id": e.workspaceID, "recipient_type": "member", "recipient_id": e.ownerID,
		"type": "new_comment", "issue_id": e.issueID, "title": "New comment",
		"body": "retry " + tok2, "details": fmt.Sprintf(`{"comment_id":"%s"}`, c2.ID),
	})
	f2 := e.issueFindings(t, e.authorID)
	if len(f2) != 1 {
		t.Fatalf("findings = %+v, want 1", f2)
	}
	prevCleaner := testService.cleanInbox
	testService.cleanInbox = func(context.Context, pgtype.UUID, pgtype.UUID, func(string, int) string) (bool, error) {
		return false, errors.New("simulated inbox db failure")
	}
	t.Cleanup(func() { testService.cleanInbox = prevCleaner })

	testutil.Call(t, testService.Redact, e.request(e.authorID, http.MethodPost, "/api/secret-scan/findings/redact",
		map[string]any{"finding_ids": []string{f2[0].ID}})).Want(http.StatusInternalServerError)
	if got := e.statusOf(t, c2.ID); got != StatusOpen {
		t.Fatalf("finding settled despite inbox failure: status=%q", got)
	}

	// Author makes a harmless follow-up edit while inbox cleanup is still failing:
	// finding MUST remain open (not resolved) so the retry entry is not lost while
	// inbox_item still holds the plaintext secret.
	e.edit(t, e.authorID, c2.ID, "retry [REDACTED GITHUB TOKEN] (added note)")
	if got := e.statusOf(t, c2.ID); got != StatusOpen {
		t.Fatalf("follow-up edit closed finding while inbox still uncleaned: status=%q", got)
	}
	e.fx.QueryRow(t, `SELECT body FROM inbox_item WHERE details->>'comment_id' = $1`, c2.ID).Scan(&inboxBody)
	if !strings.Contains(inboxBody, tok2) {
		t.Fatalf("expected inbox to still contain secret before retry, got %q", inboxBody)
	}

	// Restore cleaner and retry: inbox copy is cleaned and status becomes redacted (not resolved).
	testService.cleanInbox = prevCleaner
	testutil.Call(t, testService.Redact, e.request(e.authorID, http.MethodPost, "/api/secret-scan/findings/redact",
		map[string]any{"finding_ids": []string{f2[0].ID}})).Want(http.StatusOK)
	if got := e.statusOf(t, c2.ID); got != StatusRedacted {
		t.Fatalf("status after retry = %q, want redacted", got)
	}
	e.fx.QueryRow(t, `SELECT body FROM inbox_item WHERE details->>'comment_id' = $1`, c2.ID).Scan(&inboxBody)
	if strings.Contains(inboxBody, tok2) {
		t.Fatalf("inbox still has secret after retry: %q", inboxBody)
	}
}

func TestStaleManualRedactCannotCloseNewerRevisionFinding(t *testing.T) {
	e := newEnv(t)
	tok := asm("ghp_", "Ra1Ce2Co3Nd4It5Io6N7Te8St9Ab0Cd1Ef2G")
	c := e.comment(t, e.authorID, "v1 "+tok)
	findings := e.issueFindings(t, e.authorID)
	if len(findings) != 1 {
		t.Fatalf("findings = %+v, want 1", findings)
	}

	// Simulate an author edit re-introducing the same secret right after
	// RewriteComment (rev 2) + inbox cleanup and right before SettleCommentFindings.
	prevHook := testService.beforeSettle
	testService.beforeSettle = func(pgtype.UUID) {
		e.edit(t, e.authorID, c.ID, "v3 re-pasted "+tok)
	}
	t.Cleanup(func() { testService.beforeSettle = prevHook })

	testutil.Call(t, testService.Redact, e.request(e.authorID, http.MethodPost, "/api/secret-scan/findings/redact",
		map[string]any{"finding_ids": []string{findings[0].ID}})).Want(http.StatusConflict)

	var storedContent string
	var rev int64
	e.fx.QueryRow(t, `SELECT content, revision FROM comment WHERE id = $1`, c.ID).Scan(&storedContent, &rev)
	if !strings.Contains(storedContent, tok) || rev < 3 {
		t.Fatalf("expected rev >= 3 with secret intact, got rev=%d content=%q", rev, storedContent)
	}
	if got := e.statusOf(t, c.ID); got != StatusOpen {
		t.Fatalf("stale redact closed newer revision finding: status=%q, want open", got)
	}
}

func TestStaleEditCallbackCannotCloseNewerFindingOrResurrectOld(t *testing.T) {
	e := newEnv(t)
	c := e.comment(t, e.authorID, "initial "+githubToken)
	// Edit to clean (rev 2), then edit back to secret (rev 3).
	e.edit(t, e.authorID, c.ID, "clean rev 2")
	e.edit(t, e.authorID, c.ID, "secret rev 3 "+githubToken)

	var rev3 db.Comment
	e.fx.QueryRow(t, `SELECT id, workspace_id, issue_id, author_type, author_id, revision FROM comment WHERE id = $1`, c.ID).
		Scan(&rev3.ID, &rev3.WorkspaceID, &rev3.IssueID, &rev3.AuthorType, &rev3.AuthorID, &rev3.Revision)
	if got := e.statusOf(t, c.ID); got != StatusOpen {
		t.Fatalf("rev 3 status = %q, want open", got)
	}

	// Replay a delayed clean callback carrying stale revision = rev3.Revision - 1.
	staleClean := rev3
	staleClean.Revision = rev3.Revision - 1
	_, staleSaved := testService.ScanComment(context.Background(), rev3.WorkspaceID, handler.CommentWrite{Content: "clean rev 2"}, true)
	if staleSaved == nil {
		t.Fatal("expected edit callback")
	}
	staleSaved(context.Background(), staleClean)
	if got := e.statusOf(t, c.ID); got != StatusOpen {
		t.Fatalf("stale clean callback closed newer finding: status=%q", got)
	}

	// Now edit to clean (rev 4) and replay a delayed secret callback from rev 3: must not reopen.
	e.edit(t, e.authorID, c.ID, "clean rev 4")
	if got := e.statusOf(t, c.ID); got != StatusResolved {
		t.Fatalf("rev 4 status = %q, want resolved", got)
	}
	_, staleSecretSaved := testService.ScanComment(context.Background(), rev3.WorkspaceID, handler.CommentWrite{Content: "secret rev 3 " + githubToken}, true)
	staleSecretSaved(context.Background(), rev3)
	if got := e.statusOf(t, c.ID); got != StatusResolved {
		t.Fatalf("stale secret callback reopened resolved finding: status=%q", got)
	}
}

func TestPaginationByFingerprintCoversOver200DistinctFindingsWithCompleteGroups(t *testing.T) {
	e := newEnv(t)
	// Put 205 distinct tokens across a few comments, plus repeat token 0 across 3 comments.
	var firstTok string
	var chunks []string
	for i := 0; i < 205; i++ {
		tok := asm("ghp_", fmt.Sprintf("%036d", i+1))
		if i == 0 {
			firstTok = tok
		}
		chunks = append(chunks, tok)
		if len(chunks) == 50 || i == 204 {
			e.comment(t, e.authorID, strings.Join(chunks, " "))
			chunks = nil
		}
	}
	// Paste firstTok in two more comments (3 comments total for that fingerprint).
	e.comment(t, e.authorID, "dup1 "+firstTok)
	e.comment(t, e.authorID, "dup2 "+firstTok)

	seenFP := map[string]int{}
	cursor := ""
	pages := 0
	for {
		path := "/api/secret-scan/findings?status=open&limit=50"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		var page ListFindingsResponse
		testutil.Call(t, testService.ListFindings, e.request(e.ownerID, http.MethodGet, path, nil)).Want(http.StatusOK).JSON(&page)
		if page.Counts.Open != 205 {
			t.Fatalf("counts.open = %d, want 205", page.Counts.Open)
		}
		// Every fingerprint on this page must appear with all its comments together (never split across pages).
		pageFPs := map[string]int{}
		for _, f := range page.Findings {
			pageFPs[f.Fingerprint]++
		}
		for fp, cnt := range pageFPs {
			if _, already := seenFP[fp]; already {
				t.Fatalf("fingerprint %s split across pages", fp)
			}
			seenFP[fp] = cnt
		}
		pages++
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		cursor = *page.NextCursor
	}
	if len(seenFP) != 205 || pages != 5 {
		t.Fatalf("paginated %d distinct fingerprints across %d pages, want 205 across 5", len(seenFP), pages)
	}
	foundTriple := false
	for _, cnt := range seenFP {
		if cnt == 3 {
			foundTriple = true
		}
	}
	if !foundTriple {
		t.Fatal("expected the 3-comment fingerprint group to stay complete")
	}
}

func TestShortSecretAtMaxCommentLengthDoesNotOverflow(t *testing.T) {
	e := newEnv(t)
	e.setMode(t, ModeRedact)
	url := "postgres://u:" + asm("p", "w") + "@h"
	pad := strings.Repeat("x", fieldlimit.CommentContentMaxChars-utf8.RuneCountInString(url))
	c := e.comment(t, e.authorID, pad+url)
	if got := utf8.RuneCountInString(c.Content); got > fieldlimit.CommentContentMaxChars {
		t.Fatalf("stored comment grew to %d runes (max %d)", got, fieldlimit.CommentContentMaxChars)
	}
	if !strings.HasPrefix(c.Content, pad+"postgres://u:") || !strings.HasSuffix(c.Content, "@h") || strings.Contains(c.Content, asm("p", "w")) {
		t.Fatalf("redacted content corrupted or leaked secret")
	}
}

func TestIssueFindingsReturnsManualAndAutomaticRedactions(t *testing.T) {
	e := newEnv(t)
	c1 := e.comment(t, e.authorID, "manual "+githubToken)
	f1 := e.issueFindings(t, e.authorID)
	testutil.Call(t, testService.Redact, e.request(e.ownerID, http.MethodPost, "/api/secret-scan/findings/redact",
		map[string]any{"finding_ids": []string{f1[0].ID}})).Want(http.StatusOK)

	e.setMode(t, ModeRedact)
	c2 := e.comment(t, e.authorID, "auto "+githubToken)

	var resp struct {
		Findings   []FindingResponse   `json:"findings"`
		Redactions []RedactionResponse `json:"redactions"`
	}
	testutil.Call(t, testService.ListIssueFindings, e.request(e.otherID, http.MethodGet, "/api/secret-scan/issues/"+e.issueID+"/findings", nil, "issueId", e.issueID)).
		Want(http.StatusOK).JSON(&resp)
	byComment := map[string]RedactionResponse{}
	for _, r := range resp.Redactions {
		byComment[r.CommentID] = r
	}
	m, ok := byComment[c1.ID]
	if !ok || m.ResolvedByType == nil || *m.ResolvedByType != "member" || m.ResolvedByID == nil || *m.ResolvedByID != e.ownerID {
		t.Fatalf("manual redaction marker = %+v", m)
	}
	a, ok := byComment[c2.ID]
	if !ok || a.ResolvedByType != nil || a.ResolvedByID != nil {
		t.Fatalf("automatic redaction marker = %+v", a)
	}
}

// runningTurn starts a turn on the env's issue that takes steering messages,
// run by an agent the owner may steer.
func (e env) runningTurn(t *testing.T) string {
	t.Helper()
	e.fx.Cleanup(t, `DELETE FROM task_supplement WHERE workspace_id = $1`, e.workspaceID)
	e.fx.Cleanup(t, `DELETE FROM task_supplement_capability WHERE workspace_id = $1`, e.workspaceID)
	rtID := e.fx.Runtime(t, "rt", testutil.Cols{"provider": "claude"})
	agentID := e.fx.Agent(t, "Helper", rtID)
	triggerID := e.fx.Comment(t, e.issueID, "look into the 502s")
	taskID := e.fx.Task(t, agentID, testutil.Cols{
		"issue_id": e.issueID, "runtime_id": rtID, "trigger_comment_id": triggerID,
		"status": "running", "started_at": testutil.Raw("now()"),
	})
	e.fx.Exec(t, `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, $4)`,
		taskID, e.workspaceID, e.issueID, protocol.DaemonCapabilityTaskSupplementV1)
	return taskID
}

func (e env) steer(t *testing.T, taskID, content string) handler.CommentResponse {
	t.Helper()
	var c handler.CommentResponse
	testutil.Call(t, testHandler.CreateTaskSupplement, e.request(e.ownerID, http.MethodPost, "/api/issues/"+e.issueID+"/tasks/"+taskID+"/supplements",
		map[string]any{"content": content, "client_request_id": uuid.NewString()}, "id", e.issueID, "taskId", taskID)).
		Want(http.StatusCreated).JSON(&c)
	return c
}

// publishedComments records the content of every comment:created event of
// the env's workspace, by comment ID.
func (e env) publishedComments() func(commentID string) (string, bool) {
	var mu sync.Mutex
	seen := map[string]string{}
	testHandler.Bus.Subscribe(protocol.EventCommentCreated, func(ev events.Event) {
		if ev.WorkspaceID != e.workspaceID {
			return
		}
		m, ok := ev.Payload.(map[string]any)
		if !ok {
			return
		}
		c, ok := m["comment"].(handler.CommentResponse)
		if !ok {
			return
		}
		mu.Lock()
		seen[c.ID] = c.Content
		mu.Unlock()
	})
	return func(commentID string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		content, ok := seen[commentID]
		return content, ok
	}
}

func TestSteeringMessageIsScannedBeforeItIsStoredBroadcastOrDelivered(t *testing.T) {
	e := newEnv(t)
	taskID := e.runningTurn(t)
	published := e.publishedComments()

	e.setMode(t, ModeRedact)
	c := e.steer(t, taskID, "rotate "+githubToken+" before retrying")
	want := "rotate [REDACTED GITHUB TOKEN] before retrying"
	if c.Content != want || e.content(t, c.ID) != want {
		t.Fatalf("content = %q / %q, want %q", c.Content, e.content(t, c.ID), want)
	}
	if got, ok := published(c.ID); !ok || got != want {
		t.Fatalf("comment:created content = %q (published %v), want %q", got, ok, want)
	}
	claimed, err := testHandler.Queries.ClaimNextTaskSupplement(t.Context(), db.ClaimNextTaskSupplementParams{
		TaskID: pgtype.UUID{Bytes: uuid.MustParse(taskID), Valid: true}, IncludeAgentAuthored: true,
	})
	if err != nil {
		t.Fatalf("claim steering message: %v", err)
	}
	if claimed.Content != want {
		t.Fatalf("turn receives %q, want %q", claimed.Content, want)
	}
	if got := e.statusOf(t, c.ID); got != StatusRedacted {
		t.Fatalf("status = %q, want redacted", got)
	}

	// In notify mode the message keeps its text and is reported like any comment.
	e.setMode(t, ModeNotify)
	tok := asm("ghp_", "St1Ee2Ri3Ng4Me5Ss6Ag7E8Kl9Zx0Cv1Bn2M")
	c = e.steer(t, taskID, "use "+tok)
	if got := e.content(t, c.ID); got != "use "+tok {
		t.Fatalf("notify mode changed the steering message: %q", got)
	}
	if got := e.statusOf(t, c.ID); got != StatusOpen {
		t.Fatalf("status = %q, want open", got)
	}
}

func TestUnreadableSettingRedactsInsteadOfStoringSecret(t *testing.T) {
	e := newEnv(t)
	prev := testService.scanSetting
	testService.scanSetting = func(ctx context.Context, workspaceID pgtype.UUID) (scandb.SecretScanSetting, error) {
		if uuid.UUID(workspaceID.Bytes).String() == e.workspaceID {
			return scandb.SecretScanSetting{}, errors.New("simulated setting read failure")
		}
		return prev(ctx, workspaceID)
	}
	t.Cleanup(func() { testService.scanSetting = prev })

	c := e.comment(t, e.authorID, "token "+githubToken)
	want := "token [REDACTED GITHUB TOKEN]"
	if c.Content != want || e.content(t, c.ID) != want {
		t.Fatalf("content = %q / %q, want %q", c.Content, e.content(t, c.ID), want)
	}

	edited := e.comment(t, e.authorID, "nothing secret yet")
	e.edit(t, e.authorID, edited.ID, "now "+githubToken)
	if got, want := e.content(t, edited.ID), "now [REDACTED GITHUB TOKEN]"; got != want {
		t.Fatalf("edited content = %q, want %q", got, want)
	}

	if n := e.fx.Count(t, `SELECT count(*) FROM secret_finding WHERE workspace_id = $1`, e.workspaceID); n != 0 {
		t.Fatalf("findings = %d, want 0: a finding cannot be fingerprinted without the setting", n)
	}
}
