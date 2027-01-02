package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func postSignedGitHubEventForTest(t *testing.T, secret, event string, payload map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s payload: %v", event, err)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(raw)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/github", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("X-Hub-Signature-256", sig)
	testutil.Call(t, testHandler.HandleGitHubWebhook, req).Want(http.StatusAccepted)
}

type prReviewFixture struct {
	secret         string
	installationID int64
	repoOwner      string
	repoName       string
	repoPrivate    bool
	prNumber       int
	prID           string
	headSHA        string
}

func setupPRReviewFixture(t *testing.T, installationID int64, prNumber int, prAuthor string) prReviewFixture {
	t.Helper()
	ctx := context.Background()
	secret := fmt.Sprintf("pr-review-secret-%d", installationID)
	t.Setenv("GITHUB_WEBHOOK_SECRET", secret)

	if _, err := testHandler.Queries.CreateGitHubInstallation(ctx, db.CreateGitHubInstallationParams{
		WorkspaceID:    parseUUID(testWorkspaceID),
		InstallationID: installationID,
		AccountLogin:   "acme",
		AccountType:    "Organization",
	}); err != nil {
		t.Fatalf("CreateGitHubInstallation: %v", err)
	}

	now := pgtype.Timestamptz{Time: time.Now(), Valid: true}
	headSHA := "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"
	pr, err := testHandler.Queries.UpsertGitHubPullRequest(ctx, db.UpsertGitHubPullRequestParams{
		WorkspaceID:    parseUUID(testWorkspaceID),
		InstallationID: installationID,
		RepoOwner:      "Acme",
		RepoName:       "Web-App",
		PrNumber:       int32(prNumber),
		Title:          fmt.Sprintf("feat: PR #%d", prNumber),
		State:          "open",
		HtmlUrl:        fmt.Sprintf("https://github.com/Acme/Web-App/pull/%d", prNumber),
		Branch:         pgtype.Text{String: "feat/demo-28", Valid: true},
		AuthorLogin:    pgtype.Text{String: prAuthor, Valid: prAuthor != ""},
		PrCreatedAt:    now,
		PrUpdatedAt:    now,
		HeadSha:        headSHA,
	})
	if err != nil {
		t.Fatalf("UpsertGitHubPullRequest: %v", err)
	}

	prID := uuidToString(pr.ID)
	t.Cleanup(func() {
		bg := context.Background()
		testPool.Exec(bg, `DELETE FROM github_pr_review_delivery WHERE pull_request_id = $1`, prID)
		testPool.Exec(bg, `DELETE FROM issue_pull_request WHERE pull_request_id = $1`, prID)
		testPool.Exec(bg, `DELETE FROM github_pull_request WHERE id = $1`, prID)
		testPool.Exec(bg, `DELETE FROM github_installation WHERE workspace_id = $1 AND installation_id = $2`, testWorkspaceID, installationID)
	})

	return prReviewFixture{
		secret:         secret,
		installationID: installationID,
		repoOwner:      "Acme",
		repoName:       "Web-App",
		repoPrivate:    true,
		prNumber:       prNumber,
		prID:           prID,
		headSHA:        headSHA,
	}
}

func createPRReviewTestIssue(t *testing.T, title, status string) IssueResponse {
	t.Helper()
	req := newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title":  title,
		"status": status,
	})
	w := testutil.Call(t, testHandler.CreateIssue, req).Want(http.StatusCreated)
	var created IssueResponse
	if err := json.NewDecoder(w.Body).Decode(&created); err != nil {
		t.Fatalf("decode created issue: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		testPool.Exec(bg, `DELETE FROM github_pr_review_delivery WHERE issue_id = $1`, created.ID)
		testPool.Exec(bg, `DELETE FROM issue_pull_request WHERE issue_id = $1`, created.ID)
		testPool.Exec(bg, `DELETE FROM comment WHERE issue_id = $1`, created.ID)
		testPool.Exec(bg, `DELETE FROM activity_log WHERE issue_id = $1`, created.ID)
		testPool.Exec(bg, `DELETE FROM issue_unread WHERE issue_id = $1`, created.ID)
		testPool.Exec(bg, `DELETE FROM issue_subscriber WHERE issue_id = $1`, created.ID)
		testPool.Exec(bg, `DELETE FROM issue WHERE id = $1`, created.ID)
	})
	return created
}

func makeReviewSubmittedPayload(fx prReviewFixture, reviewID int64, reviewerLogin, reviewerType, prAuthor, state, body string) map[string]any {
	return makeReviewSubmittedPayloadWithAssociation(fx, reviewID, reviewerLogin, reviewerType, "MEMBER", prAuthor, state, body)
}

func makeReviewSubmittedPayloadWithAssociation(fx prReviewFixture, reviewID int64, reviewerLogin, reviewerType, authorAssociation, prAuthor, state, body string) map[string]any {
	return map[string]any{
		"action": "submitted",
		"installation": map[string]any{
			"id": fx.installationID,
		},
		"repository": map[string]any{
			"name":    fx.repoName,
			"private": fx.repoPrivate,
			"owner": map[string]any{
				"login": fx.repoOwner,
				"type":  "Organization",
			},
		},
		"pull_request": map[string]any{
			"number":   fx.prNumber,
			"state":    "open",
			"draft":    false,
			"merged":   false,
			"html_url": fmt.Sprintf("https://github.com/%s/%s/pull/%d", fx.repoOwner, fx.repoName, fx.prNumber),
			"user": map[string]any{
				"login": prAuthor,
				"type":  "User",
			},
		},
		"review": map[string]any{
			"id":                 reviewID,
			"state":              state,
			"body":               body,
			"commit_id":          fx.headSHA,
			"author_association": authorAssociation,
			"html_url":           fmt.Sprintf("https://github.com/%s/%s/pull/%d#pullrequestreview-%d", fx.repoOwner, fx.repoName, fx.prNumber, reviewID),
			"user": map[string]any{
				"login": reviewerLogin,
				"type":  reviewerType,
			},
		},
	}
}

func makeReviewCommentPayload(fx prReviewFixture, action string, commentID int64, commenterLogin, commenterType, prAuthor, path string, startLine, line int, body string) map[string]any {
	return makeReviewCommentPayloadWithAssociation(fx, action, commentID, commenterLogin, commenterType, "MEMBER", prAuthor, path, startLine, line, body)
}

func makeReviewCommentPayloadWithAssociation(fx prReviewFixture, action string, commentID int64, commenterLogin, commenterType, authorAssociation, prAuthor, path string, startLine, line int, body string) map[string]any {
	commentObj := map[string]any{
		"id":                 commentID,
		"path":               path,
		"line":               line,
		"diff_hunk":          "@@ -40,6 +40,8 @@ func HandleOrder() {\n+\tif order == nil {\n+\t\treturn nil\n+\t}",
		"commit_id":          fx.headSHA,
		"body":               body,
		"author_association": authorAssociation,
		"html_url":           fmt.Sprintf("https://github.com/%s/%s/pull/%d#discussion_r%d", fx.repoOwner, fx.repoName, fx.prNumber, commentID),
		"user": map[string]any{
			"login": commenterLogin,
			"type":  commenterType,
		},
	}
	if startLine > 0 {
		commentObj["start_line"] = startLine
	}
	return map[string]any{
		"action": action,
		"installation": map[string]any{
			"id": fx.installationID,
		},
		"repository": map[string]any{
			"name":    fx.repoName,
			"private": fx.repoPrivate,
			"owner": map[string]any{
				"login": fx.repoOwner,
				"type":  "Organization",
			},
		},
		"pull_request": map[string]any{
			"number":   fx.prNumber,
			"state":    "open",
			"draft":    false,
			"merged":   false,
			"html_url": fmt.Sprintf("https://github.com/%s/%s/pull/%d", fx.repoOwner, fx.repoName, fx.prNumber),
			"user": map[string]any{
				"login": prAuthor,
				"type":  "User",
			},
		},
		"comment": commentObj,
	}
}

func TestGitHubPRReview_UnlinkedBotSelfOutsiderAndNonActionableIgnored(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001001, 1955, "pr-author")
	issue := createPRReviewTestIssue(t, "Unlinked and filter checks", "in_progress")

	// 1. PR is mirrored in github_pull_request, NOT linked in issue_pull_request -> ignored.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 1001, "alice-reviewer", "User", "pr-author", "changes_requested", "Please add nil guard"))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(fx, "created", 2001, "alice-reviewer", "User", "pr-author", "internal/order.go", 40, 42, "Missing check"))

	var commentCount int
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentCount)
	if commentCount != 0 {
		t.Fatalf("unlinked PR should produce 0 comments, got %d", commentCount)
	}

	if _, err := testHandler.Queries.LinkIssueToPullRequest(ctx, db.LinkIssueToPullRequestParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	// 2. Bot reviewer (type=Bot and [bot] login suffix) -> ignored.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 1002, "coderabbitai", "Bot", "pr-author", "changes_requested", "Automated bot review"))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(fx, "created", 2002, "github-actions[bot]", "User", "pr-author", "internal/order.go", 0, 42, "Lint hint"))

	// 3. Self-review / self-comment by PR author (case-insensitive) -> ignored.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 1003, "PR-Author", "User", "pr-author", "commented", "Self note on my PR"))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(fx, "created", 2003, "pr-author", "User", "pr-author", "internal/order.go", 0, 42, "Self inline note"))

	// 4. Approved review, empty-body commented review, and edited comment -> ignored.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 1004, "alice-reviewer", "User", "pr-author", "approved", "LGTM!"))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 1005, "alice-reviewer", "User", "pr-author", "commented", "   "))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(fx, "edited", 2004, "alice-reviewer", "User", "pr-author", "internal/order.go", 0, 42, "Edited text"))

	// 5. Public repository drive-by reviews (NONE / CONTRIBUTOR) -> ignored.
	publicFx := fx
	publicFx.repoPrivate = false
	postSignedGitHubEventForTest(t, publicFx.secret, "pull_request_review",
		makeReviewSubmittedPayloadWithAssociation(publicFx, 1007, "stranger-user", "User", "NONE", "pr-author", "changes_requested", "Drive-by review"))
	postSignedGitHubEventForTest(t, publicFx.secret, "pull_request_review_comment",
		makeReviewCommentPayloadWithAssociation(publicFx, "created", 2005, "outside-contributor", "User", "CONTRIBUTOR", "pr-author", "internal/order.go", 0, 42, "Drive-by comment"))

	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentCount)
	if commentCount != 0 {
		t.Fatalf("filtered events must produce 0 comments, got %d", commentCount)
	}

	// 6. Public repository COLLABORATOR review -> trusted, mirrored once even on redelivery,
	// and never auto-enqueues an agent task.
	payload := makeReviewSubmittedPayloadWithAssociation(publicFx, 1008, "alice-maintainer", "User", "COLLABORATOR", "pr-author", "commented", "Can we extract this query to avoid N+1?")
	for range 3 {
		postSignedGitHubEventForTest(t, publicFx.secret, "pull_request_review", payload)
	}

	var taskCount int
	var authorType, content string
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentCount)
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&taskCount)
	if commentCount != 1 || taskCount != 0 {
		t.Fatalf("idempotent trusted review: want comments=1 tasks=0, got comments=%d tasks=%d", commentCount, taskCount)
	}
	if err := testPool.QueryRow(ctx, `SELECT author_type, content FROM comment WHERE issue_id = $1`, issue.ID).Scan(&authorType, &content); err != nil {
		t.Fatalf("load synced comment: %v", err)
	}
	if authorType != "system" {
		t.Fatalf("want system author_type, got %q", authorType)
	}
	if !strings.Contains(content, "**GitHub PR Review — Commented**") || !strings.Contains(content, "Can we extract this query to avoid N+1?") {
		t.Fatalf("unexpected mirrored comment content:\n%s", content)
	}
}

func TestGitHubPRReview_SyncsFormattedFeedbackAndSkipsTerminalOrTriageIssues(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001002, 1956, "dev-bot")
	openIssue := createPRReviewTestIssue(t, "Open linked issue", "in_review")
	doneIssue := createPRReviewTestIssue(t, "Done linked issue", "done")
	triageIssue := createPRReviewTestIssue(t, "Triage linked issue", "todo")
	if _, err := testPool.Exec(ctx, `UPDATE issue SET triage_state = 'pending' WHERE id = $1`, triageIssue.ID); err != nil {
		t.Fatalf("mark issue as triage: %v", err)
	}

	for _, id := range []string{openIssue.ID, doneIssue.ID, triageIssue.ID} {
		if _, err := testHandler.Queries.LinkIssueToPullRequest(ctx, db.LinkIssueToPullRequestParams{
			IssueID:       parseUUID(id),
			PullRequestID: parseUUID(fx.prID),
		}); err != nil {
			t.Fatalf("link PR to %s: %v", id, err)
		}
	}

	// Send lowercase repo owner/name against mixed-case DB row ("Acme"/"Web-App").
	lowerFx := fx
	lowerFx.repoOwner = "acme"
	lowerFx.repoName = "web-app"
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(lowerFx, 3001, "bob-reviewer", "User", "dev-bot", "changes_requested", ""))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(lowerFx, "created", 3002, "bob-reviewer", "User", "dev-bot", "internal/order.go", 40, 42, "Guard nil order before dereferencing."))

	var openCount, doneCount, triageCount int
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, openIssue.ID).Scan(&openCount)
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, doneIssue.ID).Scan(&doneCount)
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, triageIssue.ID).Scan(&triageCount)
	if openCount != 2 || doneCount != 0 || triageCount != 0 {
		t.Fatalf("want open=2 done=0 triage=0 comments, got open=%d done=%d triage=%d", openCount, doneCount, triageCount)
	}

	rows, err := testPool.Query(ctx, `SELECT content FROM comment WHERE issue_id = $1 ORDER BY created_at ASC`, openIssue.ID)
	if err != nil {
		t.Fatalf("query synced comments: %v", err)
	}
	defer rows.Close()
	var contents []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatalf("scan comment: %v", err)
		}
		contents = append(contents, c)
	}
	if len(contents) != 2 {
		t.Fatalf("expected 2 comments, got %d", len(contents))
	}
	if !strings.Contains(contents[0], "Changes requested") || !strings.Contains(contents[0], "without a top-level summary comment") {
		t.Fatalf("unexpected changes_requested comment:\n%s", contents[0])
	}
	if !strings.Contains(contents[1], "`internal/order.go` (lines 40-42)") || !strings.Contains(contents[1], "Guard nil order before dereferencing.") {
		t.Fatalf("unexpected inline review comment:\n%s", contents[1])
	}
}

func TestGitHubPRReview_ConcurrentDeliveryIdempotencyAndTeardown(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001006, 1960, "dev-bot")
	issue := createPRReviewTestIssue(t, "Concurrent inline review burst", "in_review")

	if _, err := testHandler.Queries.LinkIssueToPullRequest(ctx, db.LinkIssueToPullRequestParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	// Concurrent redelivery of the exact same comment ID must create only 1 comment.
	dupPayload := makeReviewCommentPayload(fx, "created", 7000, "reviewer-concurrent", "User", "dev-bot", "internal/file_0.go", 0, 10, "Duplicate delivery check")
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment", dupPayload)
		}()
	}
	wg.Wait()

	// Concurrent distinct comments must all mirror cleanly.
	const distinctBurst = 4
	for i := 1; i <= distinctBurst; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := makeReviewCommentPayload(
				fx,
				"created",
				int64(7000+idx),
				"reviewer-concurrent",
				"User",
				"dev-bot",
				fmt.Sprintf("internal/file_%d.go", idx),
				0,
				10+idx,
				fmt.Sprintf("Concurrent inline comment #%d", idx),
			)
			postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment", payload)
		}(i)
	}
	wg.Wait()

	var commentCount, deliveryCount int
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentCount)
	testPool.QueryRow(ctx, `SELECT count(*) FROM github_pr_review_delivery WHERE issue_id = $1`, issue.ID).Scan(&deliveryCount)
	if commentCount != 1+distinctBurst || deliveryCount != 1+distinctBurst {
		t.Fatalf("want %d comments and deliveries, got comments=%d deliveries=%d", 1+distinctBurst, commentCount, deliveryCount)
	}

	// DeleteIssue must sweep github_pr_review_delivery rows for the issue.
	delIssueReq := withURLParam(newRequest("DELETE", "/api/issues/"+issue.ID, nil), "id", issue.ID)
	testutil.Call(t, testHandler.DeleteIssue, delIssueReq).Want(http.StatusNoContent)

	var leftIssueDeliveries int
	testPool.QueryRow(ctx, `SELECT count(*) FROM github_pr_review_delivery WHERE issue_id = $1`, issue.ID).Scan(&leftIssueDeliveries)
	if leftIssueDeliveries != 0 {
		t.Fatalf("DeleteIssue leaked delivery rows: %d", leftIssueDeliveries)
	}

	// DeleteWorkspace must sweep github_pr_review_delivery rows for the workspace.
	var tempWSID string
	slug := fmt.Sprintf("gh-pr-review-del-%d", time.Now().UnixNano())
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ('Temp Delete WS', $1, 'Teardown test', 'TDW')
		RETURNING id
	`, slug).Scan(&tempWSID); err != nil {
		t.Fatalf("insert temp workspace: %v", err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, tempWSID, testUserID); err != nil {
		t.Fatalf("insert temp member: %v", err)
	}
	var dummyID string
	testPool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&dummyID)
	if _, err := testPool.Exec(ctx, `
		INSERT INTO github_pr_review_delivery (workspace_id, issue_id, pull_request_id, event_type, github_event_id, comment_id)
		VALUES ($1, $2, $2, 'pull_request_review', 8801, $2)
	`, tempWSID, dummyID); err != nil {
		t.Fatalf("seed delivery in temp ws: %v", err)
	}

	delWSReq := withURLParam(newRequest("DELETE", "/api/workspaces/"+tempWSID, nil), "id", tempWSID)
	testutil.Call(t, testHandler.DeleteWorkspace, delWSReq).Want(http.StatusNoContent)

	var leftWSDeliveries int
	testPool.QueryRow(ctx, `SELECT count(*) FROM github_pr_review_delivery WHERE workspace_id = $1`, tempWSID).Scan(&leftWSDeliveries)
	if leftWSDeliveries != 0 {
		t.Fatalf("DeleteWorkspace leaked delivery rows: %d", leftWSDeliveries)
	}
}

func TestFormatGitHubPRReviewComment_TruncationAndDynamicFence(t *testing.T) {
	sig := ghPRReviewSignal{
		eventType:  ghEventPullRequestReviewComment,
		repoOwner:  "Acme",
		repoName:   "Docs",
		prNumber:   42,
		actorLogin: "reviewer",
		filePath:   "apps/docs/guide.mdx",
		endLine:    15,
		diffHunk:   "@@ -1,3 +1,5 @@\n+```go\n+fmt.Println(\"hi\")\n+```",
		body:       strings.Repeat("x", fieldlimit.CommentContentMaxChars+4096),
	}
	out := formatGitHubPRReviewComment(sig, "https://github.com/Acme/Docs/pull/42")
	if n := utf8.RuneCountInString(out); n > fieldlimit.CommentContentMaxChars {
		t.Fatalf("formatted comment exceeded CommentContentMaxChars: len=%d max=%d", n, fieldlimit.CommentContentMaxChars)
	}
	if err := fieldlimit.CheckCommentContent(out, ""); err != nil {
		t.Fatalf("formatted comment rejected by comment limit: %v", err)
	}
	if !strings.Contains(out, "````diff\n") || !strings.Contains(out, "\n````\n") {
		t.Fatalf("expected 4-backtick dynamic diff fence around triple-backtick hunk, got prefix:\n%s", out[:min(len(out), 400)])
	}
	if !strings.HasSuffix(out, prReviewTruncatedMarker) {
		t.Fatalf("expected truncation marker at end of oversized review comment")
	}

	wide := formatGitHubPRReviewComment(ghPRReviewSignal{
		eventType:  ghEventPullRequestReviewComment,
		repoOwner:  "Acme",
		repoName:   "Docs",
		prNumber:   42,
		actorLogin: "reviewer",
		body:       strings.Repeat("界", fieldlimit.CommentContentMaxChars+10),
	}, "https://github.com/Acme/Docs/pull/42")
	if err := fieldlimit.CheckCommentContent(wide, ""); err != nil {
		t.Fatalf("CJK review comment rejected by comment limit: %v", err)
	}
	if !utf8.ValidString(wide) || !strings.HasSuffix(wide, prReviewTruncatedMarker) {
		t.Fatalf("CJK review comment must stay valid UTF-8 and mark the cut")
	}
}
