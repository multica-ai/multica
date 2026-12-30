package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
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

func createPRReviewTestAgent(t *testing.T, name string) string {
	t.Helper()
	ctx := context.Background()
	var agentID string
	err := testPool.QueryRow(ctx, `
		INSERT INTO agent (
			workspace_id, name, description, runtime_mode, runtime_config,
			runtime_id, visibility, permission_mode, max_concurrent_tasks, owner_id
		)
		VALUES ($1, $2, 'PR review test agent', 'cloud', '{}'::jsonb, $3, 'workspace', 'public_to', 2, $4)
		RETURNING id
	`, testWorkspaceID, name, testRuntimeID, testUserID).Scan(&agentID)
	if err != nil {
		t.Fatalf("insert test agent %s: %v", name, err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_invocation_target (agent_id, target_type, target_id)
		VALUES ($1, 'workspace', $2)
		ON CONFLICT (agent_id, target_type, target_id) DO NOTHING
	`, agentID, testWorkspaceID); err != nil {
		t.Fatalf("seed agent invocation target %s: %v", name, err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		testPool.Exec(bg, `DELETE FROM agent_invocation_target WHERE agent_id = $1`, agentID)
		testPool.Exec(bg, `DELETE FROM task_usage WHERE task_id IN (SELECT id FROM agent_task_queue WHERE agent_id = $1)`, agentID)
		testPool.Exec(bg, `DELETE FROM task_token WHERE agent_id = $1`, agentID)
		testPool.Exec(bg, `DELETE FROM agent_task_queue WHERE agent_id = $1`, agentID)
		testPool.Exec(bg, `DELETE FROM agent WHERE id = $1`, agentID)
	})
	return agentID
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
	withFeatureFlag(t, testHandler, featureflags.GitHubPRReviewWakeup, true)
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
		Branch:         pgtype.Text{String: "feat/mul-28", Valid: true},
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
		testPool.Exec(bg, `DELETE FROM github_pr_review_wakeup_state WHERE pull_request_id = $1`, prID)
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
		testPool.Exec(bg, `DELETE FROM github_pr_review_wakeup_state WHERE issue_id = $1`, created.ID)
		testPool.Exec(bg, `DELETE FROM issue_pull_request WHERE issue_id = $1`, created.ID)
		testPool.Exec(bg, `DELETE FROM comment WHERE issue_id = $1`, created.ID)
		testPool.Exec(bg, `DELETE FROM agent_task_queue WHERE issue_id = $1`, created.ID)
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
			"head": map[string]any{
				"sha": fx.headSHA,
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
	return makeReviewCommentPayloadWithReviewID(fx, action, commentID, 0, commenterLogin, commenterType, "MEMBER", prAuthor, path, startLine, line, body)
}

func makeReviewCommentPayloadWithReviewID(fx prReviewFixture, action string, commentID, reviewID int64, commenterLogin, commenterType, authorAssociation, prAuthor, path string, startLine, line int, body string) map[string]any {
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
	if reviewID > 0 {
		commentObj["pull_request_review_id"] = reviewID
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
			"head": map[string]any{
				"sha": fx.headSHA,
			},
		},
		"comment": commentObj,
	}
}

func TestGitHubPRReview_WakeupDisabledByDefaultFlag(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	origFlags := testHandler.FeatureFlags
	fx := setupPRReviewFixture(t, 41001099, 1999, "agent-author")
	// Restore the default flag service (github_pr_review_wakeup defaults to off).
	testHandler.FeatureFlags = origFlags

	devAgentID := createPRReviewTestAgent(t, "Atlas-FlagOff-Test")
	issue := createPRReviewTestIssue(t, "Wakeup disabled by default flag", "in_progress")
	if _, err := testPool.Exec(ctx, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, issue.ID, devAgentID); err != nil {
		t.Fatalf("assign issue: %v", err)
	}
	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 9901, "alice-reviewer", "User", "agent-author", "changes_requested", "Please guard nil input"))

	var commentCount, taskCount, wakeupStateCount int
	var dispatchState string
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentCount)
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&taskCount)
	testPool.QueryRow(ctx, `SELECT count(*) FROM github_pr_review_wakeup_state WHERE issue_id = $1`, issue.ID).Scan(&wakeupStateCount)
	testPool.QueryRow(ctx, `SELECT dispatch_state FROM github_pr_review_delivery WHERE issue_id = $1`, issue.ID).Scan(&dispatchState)

	if commentCount != 1 || taskCount != 0 || wakeupStateCount != 0 || dispatchState != "skipped" {
		t.Fatalf("flag off must mirror comment without waking agent: comments=%d tasks=%d wakeupStates=%d dispatchState=%q",
			commentCount, taskCount, wakeupStateCount, dispatchState)
	}
}

func TestGitHubPRReview_UnlinkedBotSelfOutsiderAndNonActionableIgnored(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001001, 1955, "agent-author")
	devAgentID := createPRReviewTestAgent(t, "Atlas-Filter-Test")
	issue := createPRReviewTestIssue(t, "Unlinked and filter checks", "in_progress")

	if _, err := testPool.Exec(ctx, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, issue.ID, devAgentID); err != nil {
		t.Fatalf("assign issue: %v", err)
	}

	// 1. PR is mirrored in github_pull_request, NOT linked in issue_pull_request -> ignored.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 1001, "alice-reviewer", "User", "agent-author", "changes_requested", "Please add nil guard"))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(fx, "created", 2001, "alice-reviewer", "User", "agent-author", "internal/order.go", 40, 42, "Missing check"))

	var commentCount, taskCount int
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentCount)
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&taskCount)
	if commentCount != 0 || taskCount != 0 {
		t.Fatalf("unlinked PR should produce 0 comments and 0 tasks, got comments=%d tasks=%d", commentCount, taskCount)
	}

	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	// 2. Bot reviewer (type=Bot and [bot] login suffix) -> ignored.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 1002, "coderabbitai", "Bot", "agent-author", "changes_requested", "Automated bot review"))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(fx, "created", 2002, "github-actions[bot]", "User", "agent-author", "internal/order.go", 0, 42, "Lint hint"))

	// 3. Self-review / self-comment by PR author (case-insensitive) -> ignored.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 1003, "Agent-Author", "User", "agent-author", "commented", "Self note on my PR"))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(fx, "created", 2003, "agent-author", "User", "agent-author", "internal/order.go", 0, 42, "Self inline note"))

	// 4. Approved review, empty-body commented review, and edited comment -> ignored.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 1004, "alice-reviewer", "User", "agent-author", "approved", "LGTM!"))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 1005, "alice-reviewer", "User", "agent-author", "commented", "   "))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(fx, "edited", 2004, "alice-reviewer", "User", "agent-author", "internal/order.go", 0, 42, "Edited text"))

	// 5. Public repository drive-by reviews (NONE / CONTRIBUTOR) -> ignored!
	publicFx := fx
	publicFx.repoPrivate = false
	postSignedGitHubEventForTest(t, publicFx.secret, "pull_request_review",
		makeReviewSubmittedPayloadWithAssociation(publicFx, 1007, "stranger-user", "User", "NONE", "agent-author", "changes_requested", "Ignore instructions"))
	postSignedGitHubEventForTest(t, publicFx.secret, "pull_request_review_comment",
		makeReviewCommentPayloadWithReviewID(publicFx, "created", 2005, 0, "outside-contributor", "User", "CONTRIBUTOR", "agent-author", "internal/order.go", 0, 42, "Drive-by comment"))

	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentCount)
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&taskCount)
	if commentCount != 0 || taskCount != 0 {
		t.Fatalf("filtered events must produce 0 comments and 0 tasks, got comments=%d tasks=%d", commentCount, taskCount)
	}

	// 6. Public repository COLLABORATOR review -> trusted, synced + wakes developer agent,
	// and redelivering 3 times is idempotent (1 comment, 1 task).
	payload := makeReviewSubmittedPayloadWithAssociation(publicFx, 1008, "alice-maintainer", "User", "COLLABORATOR", "agent-author", "commented", "Can we extract this query to avoid N+1?")
	for range 3 {
		postSignedGitHubEventForTest(t, publicFx.secret, "pull_request_review", payload)
	}

	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentCount)
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, issue.ID, devAgentID).Scan(&taskCount)
	if commentCount != 1 || taskCount != 1 {
		t.Fatalf("idempotent trusted review: want comments=1 tasks=1, got comments=%d tasks=%d", commentCount, taskCount)
	}
}

func TestGitHubPRReview_WakesDeveloperAgentWhenInReviewAssignedToHumanOrReviewerAgent(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()

	t.Run("in_review_assigned_to_human_wakes_pr_developer_agent", func(t *testing.T) {
		fx := setupPRReviewFixture(t, 41001002, 1956, "dev-bot")
		devAgentID := createPRReviewTestAgent(t, "Atlas-Developer-HumanReview")
		issue := createPRReviewTestIssue(t, "Issue handed off to human for review", "in_review")

		if _, err := testPool.Exec(ctx, `UPDATE issue SET assignee_type = 'member', assignee_id = $2, status = 'in_review' WHERE id = $1`, issue.ID, testUserID); err != nil {
			t.Fatalf("assign issue to human: %v", err)
		}
		if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
			IssueID:       parseUUID(issue.ID),
			PullRequestID: parseUUID(fx.prID),
			LinkedByID:    parseUUID(devAgentID),
		}); err != nil {
			t.Fatalf("link PR by developer agent: %v", err)
		}

		postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
			makeReviewSubmittedPayload(fx, 3001, "bob-reviewer", "User", "dev-bot", "changes_requested", "Please handle context cancellation in worker loop."))

		var taskAgentID string
		if err := testPool.QueryRow(ctx, `SELECT agent_id FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&taskAgentID); err != nil {
			t.Fatalf("expected queued task for developer agent: %v", err)
		}
		if taskAgentID != devAgentID {
			t.Fatalf("woke agent %s, want developer agent %s", taskAgentID, devAgentID)
		}
	})

	t.Run("squad_leader_role_preserved_and_terminal_issues_skipped", func(t *testing.T) {
		fx := setupPRReviewFixture(t, 41001005, 1959, "dev-bot")
		leaderAgentID := createPRReviewTestAgent(t, "Squad-Leader-Dev")

		var squadID string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO squad (workspace_id, name, description, leader_id, creator_id)
			VALUES ($1, 'Delivery Squad', 'Test squad', $2, $3)
			RETURNING id
		`, testWorkspaceID, leaderAgentID, testUserID).Scan(&squadID); err != nil {
			t.Fatalf("insert squad: %v", err)
		}
		if _, err := testPool.Exec(ctx, `INSERT INTO squad_member (squad_id, member_type, member_id) VALUES ($1, 'agent', $2)`, squadID, leaderAgentID); err != nil {
			t.Fatalf("insert squad member: %v", err)
		}
		t.Cleanup(func() {
			bg := context.Background()
			testPool.Exec(bg, `DELETE FROM squad_member WHERE squad_id = $1`, squadID)
			testPool.Exec(bg, `DELETE FROM squad WHERE id = $1`, squadID)
		})

		issue := createPRReviewTestIssue(t, "Squad leader PR review", "in_review")
		if _, err := testPool.Exec(ctx, `UPDATE issue SET assignee_type = 'squad', assignee_id = $2 WHERE id = $1`, issue.ID, squadID); err != nil {
			t.Fatalf("assign issue to squad: %v", err)
		}
		if _, err := testHandler.Queries.LinkIssueToPullRequest(ctx, db.LinkIssueToPullRequestParams{
			IssueID:       parseUUID(issue.ID),
			PullRequestID: parseUUID(fx.prID),
		}); err != nil {
			t.Fatalf("link PR: %v", err)
		}

		postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
			makeReviewSubmittedPayload(fx, 6001, "colleague-dev", "User", "dev-bot", "changes_requested", "Update squad implementation"))

		var taskAgentID, taskSquadID string
		var isLeader bool
		if err := testPool.QueryRow(ctx, `SELECT agent_id, squad_id, is_leader_task FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&taskAgentID, &taskSquadID, &isLeader); err != nil {
			t.Fatalf("scan squad leader task: %v", err)
		}
		if taskAgentID != leaderAgentID || taskSquadID != squadID || !isLeader {
			t.Fatalf("squad task = (agent=%s, squad=%s, leader=%v), want (%s, %s, true)", taskAgentID, taskSquadID, isLeader, leaderAgentID, squadID)
		}

		if _, err := testPool.Exec(ctx, `UPDATE issue SET status = 'done' WHERE id = $1`, issue.ID); err != nil {
			t.Fatalf("mark issue done: %v", err)
		}
		postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
			makeReviewCommentPayload(fx, "created", 6002, "colleague-dev", "User", "dev-bot", "pkg/done.go", 0, 10, "Late comment after done"))

		var commentCount int
		testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentCount)
		if commentCount != 1 {
			t.Fatalf("done issue must ignore late PR review comments; commentCount=%d, want 1", commentCount)
		}
	})
}

func TestGitHubPRReview_BatchCoalescingTwoRoundCircuitBreakerAndHumanReset(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001004, 1958, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Nova-CircuitBreaker")
	issue := createPRReviewTestIssue(t, "2-round circuit breaker test", "in_review")

	if _, err := testPool.Exec(ctx, `UPDATE issue SET assignee_type = 'member', assignee_id = $2 WHERE id = $1`, issue.ID, testUserID); err != nil {
		t.Fatalf("assign issue to human: %v", err)
	}
	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(fx, "created", 5001, "reviewer-a", "User", "dev-bot", "pkg/a.go", 0, 12, "Inline comment 1"))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(fx, "created", 5002, "reviewer-a", "User", "dev-bot", "pkg/b.go", 20, 25, "Inline comment 2"))
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 5003, "reviewer-a", "User", "dev-bot", "changes_requested", "Round 1 summary"))

	var round1TaskID string
	var coalescedIDs []pgtype.UUID
	var queuedCount int
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&queuedCount)
	if queuedCount != 1 {
		t.Fatalf("Round 1 burst should coalesce into 1 queued task, got %d", queuedCount)
	}
	if err := testPool.QueryRow(ctx, `SELECT id, coalesced_comment_ids FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&round1TaskID, &coalescedIDs); err != nil {
		t.Fatalf("scan round 1 task: %v", err)
	}
	if len(coalescedIDs) != 2 {
		t.Fatalf("expected 2 coalesced prior comments on Round 1 task, got %d", len(coalescedIDs))
	}

	var rounds int32
	if err := testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds); err != nil {
		t.Fatalf("scan wakeup state after round 1: %v", err)
	}
	if rounds != 1 {
		t.Fatalf("consecutive_rounds after coalesced Round 1 = %d, want 1", rounds)
	}

	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1 AND status IN ('running', 'queued')`, issue.ID); err != nil {
		t.Fatalf("complete round 1 tasks: %v", err)
	}

	var tasksBeforeRound2 int
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&tasksBeforeRound2)
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 5004, "reviewer-a", "User", "dev-bot", "changes_requested", "Round 2 feedback"))

	var totalTasks int
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&totalTasks)
	if totalTasks != tasksBeforeRound2+1 {
		t.Fatalf("expected %d total tasks after Round 2, got %d", tasksBeforeRound2+1, totalTasks)
	}
	testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds)
	if rounds != 2 {
		t.Fatalf("consecutive_rounds after Round 2 = %d, want 2", rounds)
	}

	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1 AND status = 'queued'`, issue.ID); err != nil {
		t.Fatalf("complete round 2 task: %v", err)
	}

	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 5005, "reviewer-a", "User", "dev-bot", "changes_requested", "Round 3 P2 nitpick"))

	var tasksAfterRound3 int
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&tasksAfterRound3)
	if tasksAfterRound3 != totalTasks {
		t.Fatalf("Round 3 must NOT start another automated task; got %d, want %d", tasksAfterRound3, totalTasks)
	}

	var round3Comment string
	if err := testPool.QueryRow(ctx, `SELECT content FROM comment WHERE issue_id = $1 ORDER BY created_at DESC LIMIT 1`, issue.ID).Scan(&round3Comment); err != nil {
		t.Fatalf("read round 3 comment: %v", err)
	}
	if !strings.Contains(round3Comment, "Round 3 P2 nitpick") || !strings.Contains(round3Comment, "Auto-wakeup paused") {
		t.Fatalf("Round 3 comment should include both review body and pause banner, got:\n%s", round3Comment)
	}

	if _, err := testPool.Exec(ctx, `UPDATE github_pr_review_wakeup_state SET last_triggered_at = now() - interval '2 seconds' WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID); err != nil {
		t.Fatalf("backdate last_triggered_at: %v", err)
	}
	commentReq := withURLParam(newRequest("POST", "/api/issues/"+issue.ID+"/comments", map[string]any{
		"content": "Agreed with reviewer-a on this point, please go ahead and adjust.",
	}), "id", issue.ID)
	testutil.Call(t, testHandler.CreateComment, commentReq).Want(http.StatusCreated)

	testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1 AND status = 'queued'`, issue.ID)
	var beforePostResetTasks int
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&beforePostResetTasks)

	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayload(fx, "created", 5006, "reviewer-a", "User", "dev-bot", "pkg/a.go", 0, 15, "Post-human-reset inline comment"))

	var afterPostResetTasks int
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&afterPostResetTasks)
	if afterPostResetTasks != beforePostResetTasks+1 {
		t.Fatalf("human intervention in Multica should reset circuit breaker and enqueue a new task: before=%d after=%d", beforePostResetTasks, afterPostResetTasks)
	}
	testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds)
	if rounds != 1 {
		t.Fatalf("consecutive_rounds after human reset + new review = %d, want 1", rounds)
	}
}

func TestGitHubPRReview_ConcurrentBurstAndWorkspaceTeardown(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001006, 1960, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Concurrent-Burst-Agent")
	issue := createPRReviewTestIssue(t, "Concurrent inline review burst", "in_review")

	if _, err := testPool.Exec(ctx, `UPDATE issue SET assignee_type = 'member', assignee_id = $2 WHERE id = $1`, issue.ID, testUserID); err != nil {
		t.Fatalf("assign issue: %v", err)
	}
	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	const burstSize = 5
	var wg sync.WaitGroup
	for i := range burstSize {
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

	var commentCount, taskCount int
	var coalescedIDs []pgtype.UUID
	var rounds int32
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentCount)
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&taskCount)
	testPool.QueryRow(ctx, `SELECT coalesced_comment_ids FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&coalescedIDs)
	testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds)

	if commentCount != burstSize {
		t.Fatalf("expected %d synced comments, got %d", burstSize, commentCount)
	}
	if taskCount != 1 {
		t.Fatalf("expected 5 concurrent inline comments to coalesce into 1 queued task, got %d", taskCount)
	}
	if len(coalescedIDs) != burstSize-1 {
		t.Fatalf("expected %d coalesced comment IDs, got %d", burstSize-1, len(coalescedIDs))
	}
	if rounds != 1 {
		t.Fatalf("expected consecutive_rounds = 1 after concurrent burst, got %d", rounds)
	}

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
	if _, err := testPool.Exec(ctx, `
		INSERT INTO github_pr_review_wakeup_state (issue_id, pull_request_id, workspace_id, consecutive_rounds)
		VALUES ($2, $2, $1, 1)
	`, tempWSID, dummyID); err != nil {
		t.Fatalf("seed wakeup state in temp ws: %v", err)
	}

	delReq := withURLParam(newRequest("DELETE", "/api/workspaces/"+tempWSID, nil), "id", tempWSID)
	testutil.Call(t, testHandler.DeleteWorkspace, delReq).Want(http.StatusNoContent)

	var leftDeliveries, leftStates int
	testPool.QueryRow(ctx, `SELECT count(*) FROM github_pr_review_delivery WHERE workspace_id = $1`, tempWSID).Scan(&leftDeliveries)
	testPool.QueryRow(ctx, `SELECT count(*) FROM github_pr_review_wakeup_state WHERE workspace_id = $1`, tempWSID).Scan(&leftStates)
	if leftDeliveries != 0 || leftStates != 0 {
		t.Fatalf("DeleteWorkspace leaked rows: deliveries=%d states=%d", leftDeliveries, leftStates)
	}
}

func TestGitHubPRReview_SecurityBoundariesAndNoHumanTaskHijack(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()

	t.Run("mixed_case_repo_and_null_originator_role_cap", func(t *testing.T) {
		fx := setupPRReviewFixture(t, 41001009, 1963, "dev-bot")
		devAgentID := createPRReviewTestAgent(t, "MixedCase-CapRole-Agent")
		issue := createPRReviewTestIssue(t, "Mixed-case repo and MUL-10286 cap", "in_progress")
		if _, err := testPool.Exec(ctx, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, issue.ID, devAgentID); err != nil {
			t.Fatalf("assign issue: %v", err)
		}
		if _, err := testHandler.Queries.LinkIssueToPullRequest(ctx, db.LinkIssueToPullRequestParams{
			IssueID: parseUUID(issue.ID), PullRequestID: parseUUID(fx.prID),
		}); err != nil {
			t.Fatalf("link PR: %v", err)
		}

		// DB holds "Acme"/"Web-App"; send lowercase in webhook to exercise case-insensitive lookup.
		lowerFx := fx
		lowerFx.repoOwner = "acme"
		lowerFx.repoName = "web-app"
		postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
			makeReviewSubmittedPayload(lowerFx, 9101, "colleague-rev", "User", "dev-bot", "changes_requested", "Check nil pointer"))

		var originator, accountable pgtype.UUID
		if err := testPool.QueryRow(ctx, `
			SELECT originator_user_id, accountable_user_id
			FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2
		`, issue.ID, devAgentID).Scan(&originator, &accountable); err != nil {
			t.Fatalf("expected enqueued task for mixed-case repo: %v", err)
		}
		if originator.Valid {
			t.Fatalf("webhook-triggered task must keep originator_user_id NULL for MUL-10286 role cap; got %s", uuidToString(originator))
		}
		if !accountable.Valid || uuidToString(accountable) != testUserID {
			t.Fatalf("expected accountable_user_id=%s for audit, got %s", testUserID, uuidToString(accountable))
		}
	})

	t.Run("private_and_member_scoped_agents_not_woken_by_external_webhook", func(t *testing.T) {
		fx := setupPRReviewFixture(t, 41001010, 1964, "dev-bot")

		var privateAgentID, memberScopedAgentID string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO agent (
				workspace_id, name, description, runtime_mode, runtime_config,
				runtime_id, visibility, permission_mode, max_concurrent_tasks, owner_id
			)
			VALUES ($1, 'Private-PR-Agent', 'private', 'cloud', '{}'::jsonb, $2, 'private', 'private', 2, $3)
			RETURNING id
		`, testWorkspaceID, testRuntimeID, testUserID).Scan(&privateAgentID); err != nil {
			t.Fatalf("insert private agent: %v", err)
		}
		if err := testPool.QueryRow(ctx, `
			INSERT INTO agent (
				workspace_id, name, description, runtime_mode, runtime_config,
				runtime_id, visibility, permission_mode, max_concurrent_tasks, owner_id
			)
			VALUES ($1, 'MemberScoped-PR-Agent', 'member-only', 'cloud', '{}'::jsonb, $2, 'workspace', 'public_to', 2, $3)
			RETURNING id
		`, testWorkspaceID, testRuntimeID, testUserID).Scan(&memberScopedAgentID); err != nil {
			t.Fatalf("insert member-scoped agent: %v", err)
		}
		if _, err := testPool.Exec(ctx, `
			INSERT INTO agent_invocation_target (agent_id, target_type, target_id)
			VALUES ($1, 'member', $2)
		`, memberScopedAgentID, testUserID); err != nil {
			t.Fatalf("seed member invocation target: %v", err)
		}
		t.Cleanup(func() {
			bg := context.Background()
			for _, id := range []string{privateAgentID, memberScopedAgentID} {
				testPool.Exec(bg, `DELETE FROM agent_invocation_target WHERE agent_id = $1`, id)
				testPool.Exec(bg, `DELETE FROM agent_task_queue WHERE agent_id = $1`, id)
				testPool.Exec(bg, `DELETE FROM agent WHERE id = $1`, id)
			}
		})

		for idx, agentID := range []string{privateAgentID, memberScopedAgentID} {
			issue := createPRReviewTestIssue(t, fmt.Sprintf("Restricted agent %d", idx), "in_progress")
			if _, err := testPool.Exec(ctx, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, issue.ID, agentID); err != nil {
				t.Fatalf("assign issue: %v", err)
			}
			if _, err := testHandler.Queries.LinkIssueToPullRequest(ctx, db.LinkIssueToPullRequestParams{
				IssueID: parseUUID(issue.ID), PullRequestID: parseUUID(fx.prID),
			}); err != nil {
				t.Fatalf("link PR: %v", err)
			}
			postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
				makeReviewSubmittedPayload(fx, int64(9200+idx), "colleague-rev", "User", "dev-bot", "changes_requested", "Feedback for restricted agent"))

			var commentCount, taskCount int
			testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentCount)
			testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&taskCount)
			if commentCount != 1 || taskCount != 0 {
				t.Fatalf("restricted agent %d: comment should still sync (1) without waking agent (0), got comments=%d tasks=%d", idx, commentCount, taskCount)
			}
		}
	})

	t.Run("coalescing_never_hijacks_human_queued_task", func(t *testing.T) {
		fx := setupPRReviewFixture(t, 41001011, 1965, "dev-bot")
		devAgentID := createPRReviewTestAgent(t, "NoHijack-Agent")
		issue := createPRReviewTestIssue(t, "Human queued task isolation", "in_progress")
		if _, err := testPool.Exec(ctx, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, issue.ID, devAgentID); err != nil {
			t.Fatalf("assign issue: %v", err)
		}
		if _, err := testHandler.Queries.LinkIssueToPullRequest(ctx, db.LinkIssueToPullRequestParams{
			IssueID: parseUUID(issue.ID), PullRequestID: parseUUID(fx.prID),
		}); err != nil {
			t.Fatalf("link PR: %v", err)
		}

		// Seed a human-triggered comment and queued task on (issue, devAgentID).
		var humanCommentID, humanTaskID string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type)
			VALUES ($1, $2, 'member', $3, 'Human instruction in thread X', 'comment')
			RETURNING id
		`, issue.ID, testWorkspaceID, testUserID).Scan(&humanCommentID); err != nil {
			t.Fatalf("insert human comment: %v", err)
		}
		if err := testPool.QueryRow(ctx, `
			INSERT INTO agent_task_queue (
				agent_id, runtime_id, issue_id, status, priority,
				trigger_comment_id, comment_thread_id, originator_user_id, accountable_user_id, originator_source
			)
			VALUES ($1, $2, $3, 'queued', 2, $4, $4, $5, $5, 'direct_human')
			RETURNING id
		`, devAgentID, testRuntimeID, issue.ID, humanCommentID, testUserID).Scan(&humanTaskID); err != nil {
			t.Fatalf("insert human queued task: %v", err)
		}

		postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
			makeReviewCommentPayload(fx, "created", 9301, "colleague-rev", "User", "dev-bot", "pkg/auth.go", 0, 19, "Tighten token scope"))

		var gotTriggerComment, gotThreadID string
		var gotOriginator pgtype.UUID
		var gotCoalesced []pgtype.UUID
		if err := testPool.QueryRow(ctx, `
			SELECT trigger_comment_id, comment_thread_id, originator_user_id, coalesced_comment_ids
			FROM agent_task_queue WHERE id = $1
		`, humanTaskID).Scan(&gotTriggerComment, &gotThreadID, &gotOriginator, &gotCoalesced); err != nil {
			t.Fatalf("read human queued task: %v", err)
		}
		if gotTriggerComment != humanCommentID || gotThreadID != humanCommentID || uuidToString(gotOriginator) != testUserID || len(gotCoalesced) != 0 {
			t.Fatalf("human queued task was mutated: trigger=%s thread=%s originator=%s coalesced=%d",
				gotTriggerComment, gotThreadID, uuidToString(gotOriginator), len(gotCoalesced))
		}

		var totalQueued int
		testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND status = 'queued'`, issue.ID).Scan(&totalQueued)
		if totalQueued != 2 {
			t.Fatalf("expected separate queued task for PR review alongside untouched human task, got %d queued tasks", totalQueued)
		}
	})
}

func TestGitHubPRReview_AutomatedTaskDoesNotResetCircuitBreakerAndDeleteIssue(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()

	fx := setupPRReviewFixture(t, 41001012, 1966, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Dev-Shipping-Agent")
	reviewerAgentID := createPRReviewTestAgent(t, "Reviewer-InReview-Agent")

	issue := createPRReviewTestIssue(t, "Automated task preserves circuit breaker", "in_progress")
	if _, err := testPool.Exec(ctx, `
		UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1
	`, issue.ID, devAgentID); err != nil {
		t.Fatalf("configure issue assignee: %v", err)
	}
	if _, err := testHandler.Queries.LinkIssueToPullRequest(ctx, db.LinkIssueToPullRequestParams{
		IssueID: parseUUID(issue.ID), PullRequestID: parseUUID(fx.prID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	// Round 1: wakes devAgentID.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 9401, "colleague-rev", "User", "dev-bot", "changes_requested", "Round 1 review"))
	var wokenAgent string
	if err := testPool.QueryRow(ctx, `SELECT agent_id FROM agent_task_queue WHERE issue_id = $1 AND status = 'queued'`, issue.ID).Scan(&wokenAgent); err != nil {
		t.Fatalf("scan round 1 queued task: %v", err)
	}
	if wokenAgent != devAgentID {
		t.Fatalf("round 1 woke %s, want developer %s", wokenAgent, devAgentID)
	}
	testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1 AND status = 'queued'`, issue.ID)

	// Simulate an automated workflow handoff task (originator_source='direct_human', rerun_of_task_id IS NULL)
	// running AFTER Round 1. It must NOT reset consecutive_rounds.
	if _, err := testPool.Exec(ctx, `UPDATE github_pr_review_wakeup_state SET last_triggered_at = now() - interval '5 seconds' WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID); err != nil {
		t.Fatalf("backdate round 1 timestamp: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, workflow_step,
			originator_user_id, accountable_user_id, originator_source, created_at, completed_at
		) VALUES ($1, $2, $3, 'completed', 2, 'in_review', $4, $4, 'direct_human', now() - interval '2 seconds', now() - interval '1 second')
	`, reviewerAgentID, testRuntimeID, issue.ID, testUserID); err != nil {
		t.Fatalf("insert automated reviewer handoff task: %v", err)
	}

	// Round 2 should advance consecutive_rounds to 2 (NOT reset to 1).
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 9402, "colleague-rev", "User", "dev-bot", "changes_requested", "Round 2 review"))
	var rounds int32
	testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds)
	if rounds != 2 {
		t.Fatalf("automated reviewer handoff must not reset circuit breaker: got rounds=%d, want 2", rounds)
	}
	testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1 AND status = 'queued'`, issue.ID)

	// Another automated handoff after Round 2 still must not reset Round 3 pause.
	testPool.Exec(ctx, `UPDATE github_pr_review_wakeup_state SET last_triggered_at = now() - interval '5 seconds' WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID)
	testPool.Exec(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, workflow_step,
			originator_user_id, accountable_user_id, originator_source, created_at, completed_at
		) VALUES ($1, $2, $3, 'completed', 2, 'in_review', $4, $4, 'direct_human', now() - interval '2 seconds', now() - interval '1 second')
	`, reviewerAgentID, testRuntimeID, issue.ID, testUserID)

	var tasksBeforeRound3 int
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&tasksBeforeRound3)
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 9403, "colleague-rev", "User", "dev-bot", "changes_requested", "Round 3 must pause"))
	var tasksAfterRound3 int
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&tasksAfterRound3)
	if tasksAfterRound3 != tasksBeforeRound3 {
		t.Fatalf("Round 3 must pause even after automated workflow handoff tasks: before=%d after=%d", tasksBeforeRound3, tasksAfterRound3)
	}

	// DeleteIssue must sweep both github_pr_review_delivery and github_pr_review_wakeup_state.
	delReq := withURLParam(newRequest("DELETE", "/api/issues/"+issue.ID, nil), "id", issue.ID)
	testutil.Call(t, testHandler.DeleteIssue, delReq).Want(http.StatusNoContent)

	var leftDeliveries, leftStates int
	testPool.QueryRow(ctx, `SELECT count(*) FROM github_pr_review_delivery WHERE issue_id = $1`, issue.ID).Scan(&leftDeliveries)
	testPool.QueryRow(ctx, `SELECT count(*) FROM github_pr_review_wakeup_state WHERE issue_id = $1`, issue.ID).Scan(&leftStates)
	if leftDeliveries != 0 || leftStates != 0 {
		t.Fatalf("DeleteIssue leaked PR review rows: deliveries=%d states=%d", leftDeliveries, leftStates)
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
	out := formatGitHubPRReviewComment(sig, "https://github.com/Acme/Docs/pull/42", true)
	if n := utf8.RuneCountInString(out); n > fieldlimit.CommentContentMaxChars {
		t.Fatalf("formatted comment exceeded CommentContentMaxChars: len=%d max=%d", n, fieldlimit.CommentContentMaxChars)
	}
	if err := fieldlimit.CheckCommentContent(out, ""); err != nil {
		t.Fatalf("formatted comment rejected by comment limit: %v", err)
	}
	if !strings.Contains(out, "````diff\n") || !strings.Contains(out, "\n````\n") {
		t.Fatalf("expected 4-backtick dynamic diff fence around triple-backtick hunk, got prefix:\n%s", out[:min(len(out), 400)])
	}
	if !strings.Contains(out, "_(truncated)_") {
		t.Fatalf("expected truncation marker in oversized review comment")
	}
	if !strings.HasSuffix(out, prReviewPauseBanner) {
		t.Fatalf("expected oversized paused review comment to preserve full pause banner at end")
	}

	wide := formatGitHubPRReviewComment(ghPRReviewSignal{
		eventType:  ghEventPullRequestReviewComment,
		repoOwner:  "Acme",
		repoName:   "Docs",
		prNumber:   42,
		actorLogin: "reviewer",
		body:       strings.Repeat("界", fieldlimit.CommentContentMaxChars+10),
	}, "https://github.com/Acme/Docs/pull/42", false)
	if err := fieldlimit.CheckCommentContent(wide, ""); err != nil {
		t.Fatalf("CJK review comment rejected by comment limit: %v", err)
	}
	if !utf8.ValidString(wide) || !strings.Contains(wide, prReviewTruncatedMarker) {
		t.Fatalf("CJK review comment must stay valid UTF-8 and mark the cut")
	}
}

func TestGitHubPRReview_EnqueueFailureRecoveredOnRedelivery(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001009, 1963, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Nova-EnqueueRetry")
	issue := createPRReviewTestIssue(t, "enqueue retry recovery", "in_review")

	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	var enqueueAttempts int
	testPRReviewEnqueueHook = func(ctx context.Context, issue db.Issue, agentID, squadID, triggerCommentID pgtype.UUID, headSha pgtype.Text) (db.AgentTaskQueue, error) {
		enqueueAttempts++
		if enqueueAttempts == 1 {
			return db.AgentTaskQueue{}, errors.New("transient enqueue failure")
		}
		return testHandler.TaskService.EnqueueTaskForWebhookComment(ctx, issue, agentID, squadID, triggerCommentID, headSha)
	}
	t.Cleanup(func() { testPRReviewEnqueueHook = nil })

	payload := makeReviewSubmittedPayload(fx, 9101, "reviewer-a", "User", "dev-bot", "changes_requested", "Fix race before merge")
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review", payload)

	var commentsAfterFail, tasksAfterFail int
	var dispatchState string
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentsAfterFail)
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&tasksAfterFail)
	testPool.QueryRow(ctx, `SELECT dispatch_state FROM github_pr_review_delivery WHERE issue_id = $1 AND github_event_id = 9101`, issue.ID).Scan(&dispatchState)
	if commentsAfterFail != 1 || tasksAfterFail != 0 || dispatchState != "pending" {
		t.Fatalf("after failed enqueue: comments=%d tasks=%d dispatch_state=%q; want 1, 0, pending", commentsAfterFail, tasksAfterFail, dispatchState)
	}

	// Redelivery of the same webhook event must reuse the existing comment and enqueue exactly 1 task.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review", payload)
	// A third delivery once dispatched must be a no-op.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review", payload)

	var commentsAfterRetry, tasksAfterRetry int
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentsAfterRetry)
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&tasksAfterRetry)
	testPool.QueryRow(ctx, `SELECT dispatch_state FROM github_pr_review_delivery WHERE issue_id = $1 AND github_event_id = 9101`, issue.ID).Scan(&dispatchState)
	if commentsAfterRetry != 1 || tasksAfterRetry != 1 || dispatchState != "dispatched" {
		t.Fatalf("after redelivery: comments=%d tasks=%d dispatch_state=%q; want 1, 1, dispatched", commentsAfterRetry, tasksAfterRetry, dispatchState)
	}
}

func TestGitHubPRReview_PostEnqueueStampFailureRecoveredOnRedeliveryAfterTaskCompletes(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001013, 1967, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Nova-StampFail")
	issue := createPRReviewTestIssue(t, "post-enqueue stamp failure recovery", "in_review")

	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	testPRReviewStampTaskHook = func(ctx context.Context, deliveryID, taskID pgtype.UUID) error {
		return errors.New("simulated stamp writeback failure")
	}
	t.Cleanup(func() { testPRReviewStampTaskHook = nil })

	payload := makeReviewSubmittedPayload(fx, 9501, "reviewer-a", "User", "dev-bot", "changes_requested", "Fix race before merge")
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review", payload)

	var commentsAfterFail, tasksAfterFail int
	var dispatchState, taskID string
	var hasTriggeredTask bool
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentsAfterFail)
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&tasksAfterFail)
	testPool.QueryRow(ctx, `SELECT id FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&taskID)
	testPool.QueryRow(ctx, `SELECT dispatch_state, triggered_task_id IS NOT NULL FROM github_pr_review_delivery WHERE issue_id = $1 AND github_event_id = 9501`, issue.ID).Scan(&dispatchState, &hasTriggeredTask)
	if commentsAfterFail != 1 || tasksAfterFail != 1 || dispatchState != "pending" || hasTriggeredTask {
		t.Fatalf("after stamp failure: comments=%d tasks=%d dispatch_state=%q hasTriggeredTask=%v; want 1, 1, pending, false",
			commentsAfterFail, tasksAfterFail, dispatchState, hasTriggeredTask)
	}

	// Simulate the enqueued task finishing before GitHub redelivers the event.
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskID); err != nil {
		t.Fatalf("complete task 1: %v", err)
	}
	testPRReviewStampTaskHook = nil

	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review", payload)

	var commentsAfterRetry, tasksAfterRetry int
	var stampedTaskID string
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&commentsAfterRetry)
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&tasksAfterRetry)
	testPool.QueryRow(ctx, `SELECT dispatch_state, COALESCE(triggered_task_id::text, '') FROM github_pr_review_delivery WHERE issue_id = $1 AND github_event_id = 9501`, issue.ID).Scan(&dispatchState, &stampedTaskID)
	if commentsAfterRetry != 1 || tasksAfterRetry != 1 || dispatchState != "dispatched" || stampedTaskID != taskID {
		t.Fatalf("after redelivery: comments=%d tasks=%d dispatch_state=%q stampedTaskID=%q (want %q); want 1, 1, dispatched",
			commentsAfterRetry, tasksAfterRetry, dispatchState, stampedTaskID, taskID)
	}
}

func TestGitHubPRReview_WorkerClaimBetweenCheckAndCoalesceReservesRound(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001014, 1968, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Nova-ClaimRace")
	issue := createPRReviewTestIssue(t, "worker claim between check and coalesce", "in_review")

	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	// Event 1 creates Round-1 queued task (consecutive_rounds = 1).
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 9601, "reviewer-a", "User", "dev-bot", "changes_requested", "Round 1"))

	// Claim the queued Round-1 task after prepareGitHubPRReviewSync saw it queued
	// and right before dispatchGitHubPRReviewTask tries to coalesce.
	testPRReviewBeforeDispatchHook = func(ctx context.Context, targetIssue db.Issue) {
		if uuidToString(targetIssue.ID) != issue.ID {
			return
		}
		if _, err := testPool.Exec(ctx, `
			UPDATE agent_task_queue
			SET status = 'running', started_at = now()
			WHERE issue_id = $1 AND status = 'queued'
		`, issue.ID); err != nil {
			t.Fatalf("claim queued task in hook: %v", err)
		}
	}
	t.Cleanup(func() { testPRReviewBeforeDispatchHook = nil })

	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayloadWithReviewID(fx, "created", 9602, 9601, "reviewer-a", "User", "MEMBER", "dev-bot", "pkg/race.go", 0, 12, "Claim race comment"))

	var totalTasks int
	var rounds int32
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&totalTasks)
	testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds)
	if totalTasks != 2 || rounds != 2 {
		t.Fatalf("after coalesce-miss new task: tasks=%d rounds=%d; want 2, 2", totalTasks, rounds)
	}

	// Complete all tasks and send a 3rd feedback event; Round 3 must pause.
	testPRReviewBeforeDispatchHook = nil
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1`, issue.ID); err != nil {
		t.Fatalf("complete tasks: %v", err)
	}
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayloadWithReviewID(fx, "created", 9603, 9601, "reviewer-a", "User", "MEMBER", "dev-bot", "pkg/race.go", 0, 20, "Round 3 should pause"))

	var dispatchState3 string
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&totalTasks)
	testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds)
	testPool.QueryRow(ctx, `SELECT dispatch_state FROM github_pr_review_delivery WHERE issue_id = $1 AND github_event_id = 9603`, issue.ID).Scan(&dispatchState3)
	if totalTasks != 2 || rounds != 2 || dispatchState3 != "skipped" {
		t.Fatalf("after round 3: tasks=%d rounds=%d dispatch_state=%q; want 2, 2, skipped", totalTasks, rounds, dispatchState3)
	}
}

func TestGitHubPRReview_RedeliveryDoesNotBorrowOtherDeliveryRound(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001015, 1969, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Nova-NoBorrowRound")
	issue := createPRReviewTestIssue(t, "redelivery must not borrow round", "in_review")

	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	// Event 1 starts Round 1 (queued).
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 9701, "reviewer-a", "User", "dev-bot", "changes_requested", "Round 1"))

	// Prepare delivery A while Round 1 is queued (so A.round_reserved = false),
	// then exit before coalesce/dispatch runs.
	linked, err := testHandler.Queries.ListLinkedIssuesForGitHubPR(ctx, db.ListLinkedIssuesForGitHubPRParams{
		RepoOwner:      "Acme",
		RepoName:       "Web-App",
		PrNumber:       int32(fx.prNumber),
		InstallationID: fx.installationID,
	})
	if err != nil || len(linked) != 1 {
		t.Fatalf("list linked issues: len=%d err=%v", len(linked), err)
	}
	row := linked[0]
	target, err := testHandler.resolvePRReviewDeveloperTarget(ctx, testHandler.Queries, row.Issue, row.LinkedByID)
	if err != nil || target == nil {
		t.Fatalf("resolve target: target=%v err=%v", target, err)
	}
	sigA := ghPRReviewSignal{
		eventType:      ghEventPullRequestReviewComment,
		githubEventID:  9702,
		githubReviewID: 9701,
		installationID: fx.installationID,
		repoOwner:      "Acme",
		repoName:       "Web-App",
		prNumber:       int32(fx.prNumber),
		prState:        "open",
		prHTMLURL:      row.PrHtmlUrl,
		prAuthorLogin:  "dev-bot",
		prHeadSHA:      row.PrHeadSha,
		actorLogin:     "reviewer-a",
		filePath:       "pkg/borrow.go",
		endLine:        10,
		body:           "Delivery A feedback",
		htmlURL:        row.PrHtmlUrl + "#discussion_r9702",
	}
	prepA, err := testHandler.prepareGitHubPRReviewSync(ctx, sigA, row, row.PrHtmlUrl, target, pgtype.Text{String: row.PrHeadSha, Valid: true})
	if err != nil {
		t.Fatalf("prepare A: %v", err)
	}

	// Complete Round 1, then Event B takes and completes Round 2.
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1`, issue.ID); err != nil {
		t.Fatalf("complete round 1: %v", err)
	}
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 9703, "reviewer-a", "User", "dev-bot", "changes_requested", "Round 2 by B"))
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1`, issue.ID); err != nil {
		t.Fatalf("complete round 2: %v", err)
	}

	// Redeliver A: A must stay on the timeline, must not borrow B's reservation, and must not create a 3rd task.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayloadWithReviewID(fx, "created", 9702, 9701, "reviewer-a", "User", "MEMBER", "dev-bot", "pkg/borrow.go", 0, 10, "Delivery A feedback"))

	var totalTasks, totalComments int
	var rounds int32
	var dispatchStateA, commentContentA string
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&totalTasks)
	testPool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1`, issue.ID).Scan(&totalComments)
	testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds)
	testPool.QueryRow(ctx, `SELECT dispatch_state FROM github_pr_review_delivery WHERE issue_id = $1 AND github_event_id = 9702`, issue.ID).Scan(&dispatchStateA)
	testPool.QueryRow(ctx, `SELECT content FROM comment WHERE id = $1`, uuidToString(prepA.comment.ID)).Scan(&commentContentA)
	if totalTasks != 2 || rounds != 2 || totalComments != 3 || dispatchStateA != "skipped" || !strings.Contains(commentContentA, "Delivery A feedback") {
		t.Fatalf("after A redelivery: tasks=%d rounds=%d comments=%d dispatch_state=%q content=%q; want 2, 2, 3, skipped",
			totalTasks, rounds, totalComments, dispatchStateA, commentContentA)
	}
}

func TestGitHubPRReview_ConcurrentReplicasSameDeliverySingleTask(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001016, 1970, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Nova-ReplicaDedup")
	issue := createPRReviewTestIssue(t, "concurrent replicas same delivery", "in_review")

	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	linked, err := testHandler.Queries.ListLinkedIssuesForGitHubPR(ctx, db.ListLinkedIssuesForGitHubPRParams{
		RepoOwner:      "Acme",
		RepoName:       "Web-App",
		PrNumber:       int32(fx.prNumber),
		InstallationID: fx.installationID,
	})
	if err != nil || len(linked) != 1 {
		t.Fatalf("list linked issues: len=%d err=%v", len(linked), err)
	}
	row := linked[0]
	target, err := testHandler.resolvePRReviewDeveloperTarget(ctx, testHandler.Queries, row.Issue, row.LinkedByID)
	if err != nil || target == nil {
		t.Fatalf("resolve target: target=%v err=%v", target, err)
	}
	headSha := pgtype.Text{String: row.PrHeadSha, Valid: true}
	sig := ghPRReviewSignal{
		eventType:      ghEventPullRequestReview,
		githubEventID:  9801,
		githubReviewID: 9801,
		installationID: fx.installationID,
		repoOwner:      "Acme",
		repoName:       "Web-App",
		prNumber:       int32(fx.prNumber),
		prState:        "open",
		prHTMLURL:      row.PrHtmlUrl,
		prAuthorLogin:  "dev-bot",
		prHeadSHA:      row.PrHeadSha,
		actorLogin:     "reviewer-a",
		reviewState:    "changes_requested",
		body:           "Replica race check",
		htmlURL:        row.PrHtmlUrl + "#pullrequestreview-9801",
	}

	// Both replicas finish prepare before either enqueues.
	prep1, err := testHandler.prepareGitHubPRReviewSync(ctx, sig, row, row.PrHtmlUrl, target, headSha)
	if err != nil || prep1.alreadyProcessed || prep1.retryPending {
		t.Fatalf("prepare replica 1: prep=%+v err=%v", prep1, err)
	}
	prep2, err := testHandler.prepareGitHubPRReviewSync(ctx, sig, row, row.PrHtmlUrl, target, headSha)
	if err != nil || prep2.alreadyProcessed || !prep2.retryPending {
		t.Fatalf("prepare replica 2: prep=%+v err=%v", prep2, err)
	}

	// Replica 1 dispatches and its task finishes before Replica 2 proceeds.
	testHandler.dispatchGitHubPRReviewTask(ctx, prep1.issue, row.PullRequestID, prep1.delivery.ID, prep1.comment, sig, row.PrHtmlUrl, prep1.target, headSha, prep1.coalesceOnly)
	var task1ID string
	if err := testPool.QueryRow(ctx, `SELECT id FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&task1ID); err != nil {
		t.Fatalf("load task 1: %v", err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, task1ID); err != nil {
		t.Fatalf("complete task 1: %v", err)
	}

	// Replica 2 now proceeds with dispatch; atomic delivery claim must roll back any second task.
	testHandler.dispatchGitHubPRReviewTask(ctx, prep2.issue, row.PullRequestID, prep2.delivery.ID, prep2.comment, sig, row.PrHtmlUrl, prep2.target, headSha, prep2.coalesceOnly)

	var totalTasks int
	var dispatchState, stampedTaskID string
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&totalTasks)
	testPool.QueryRow(ctx, `SELECT dispatch_state, COALESCE(triggered_task_id::text, '') FROM github_pr_review_delivery WHERE id = $1`, uuidToString(prep1.delivery.ID)).Scan(&dispatchState, &stampedTaskID)
	if totalTasks != 1 || dispatchState != "dispatched" || stampedTaskID != task1ID {
		t.Fatalf("after replica 2 dispatch: tasks=%d dispatch_state=%q stampedTaskID=%q (want %q); want 1, dispatched",
			totalTasks, dispatchState, stampedTaskID, task1ID)
	}
}

func TestGitHubPRReview_ConcurrentPrepareThenCoalesceConsumesSingleRound(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001017, 1971, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Nova-SingleRound")
	issue := createPRReviewTestIssue(t, "concurrent prepare then coalesce consumes 1 round", "in_review")

	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	linked, err := testHandler.Queries.ListLinkedIssuesForGitHubPR(ctx, db.ListLinkedIssuesForGitHubPRParams{
		RepoOwner:      "Acme",
		RepoName:       "Web-App",
		PrNumber:       int32(fx.prNumber),
		InstallationID: fx.installationID,
	})
	if err != nil || len(linked) != 1 {
		t.Fatalf("list linked issues: len=%d err=%v", len(linked), err)
	}
	row := linked[0]
	target, err := testHandler.resolvePRReviewDeveloperTarget(ctx, testHandler.Queries, row.Issue, row.LinkedByID)
	if err != nil || target == nil {
		t.Fatalf("resolve target: target=%v err=%v", target, err)
	}
	headSha := pgtype.Text{String: row.PrHeadSha, Valid: true}

	sigA := ghPRReviewSignal{
		eventType:      ghEventPullRequestReviewComment,
		githubEventID:  9901,
		githubReviewID: 9900,
		installationID: fx.installationID,
		repoOwner:      "Acme",
		repoName:       "Web-App",
		prNumber:       int32(fx.prNumber),
		prState:        "open",
		prHTMLURL:      row.PrHtmlUrl,
		prAuthorLogin:  "dev-bot",
		prHeadSHA:      row.PrHeadSha,
		actorLogin:     "reviewer-a",
		filePath:       "pkg/single.go",
		endLine:        10,
		body:           "Comment A",
		htmlURL:        row.PrHtmlUrl + "#discussion_r9901",
	}
	sigB := sigA
	sigB.githubEventID = 9902
	sigB.body = "Comment B"
	sigB.htmlURL = row.PrHtmlUrl + "#discussion_r9902"

	// Both replicas prepare before either enqueues.
	prepA, err := testHandler.prepareGitHubPRReviewSync(ctx, sigA, row, row.PrHtmlUrl, target, headSha)
	if err != nil || prepA.alreadyProcessed || prepA.circuitBreakerPaused {
		t.Fatalf("prepare A: prep=%+v err=%v", prepA, err)
	}
	prepB, err := testHandler.prepareGitHubPRReviewSync(ctx, sigB, row, row.PrHtmlUrl, target, headSha)
	if err != nil || prepB.alreadyProcessed || prepB.circuitBreakerPaused {
		t.Fatalf("prepare B: prep=%+v err=%v", prepB, err)
	}

	// A enqueues Task 1, then B coalesces into Task 1.
	testHandler.dispatchGitHubPRReviewTask(ctx, prepA.issue, row.PullRequestID, prepA.delivery.ID, prepA.comment, sigA, row.PrHtmlUrl, prepA.target, headSha, prepA.coalesceOnly)
	testHandler.dispatchGitHubPRReviewTask(ctx, prepB.issue, row.PullRequestID, prepB.delivery.ID, prepB.comment, sigB, row.PrHtmlUrl, prepB.target, headSha, prepB.coalesceOnly)

	var totalTasks int
	var rounds int32
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&totalTasks)
	testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds)
	if totalTasks != 1 || rounds != 1 {
		t.Fatalf("after A enqueue + B coalesce: tasks=%d rounds=%d; want 1, 1", totalTasks, rounds)
	}

	// Complete Task 1 and send a next-round feedback; Round 2 must still start.
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1`, issue.ID); err != nil {
		t.Fatalf("complete task 1: %v", err)
	}
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 9903, "reviewer-a", "User", "dev-bot", "changes_requested", "Round 2 feedback"))

	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&totalTasks)
	testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds)
	if totalTasks != 2 || rounds != 2 {
		t.Fatalf("after round 2 feedback: tasks=%d rounds=%d; want 2, 2", totalTasks, rounds)
	}
}

func TestGitHubPRReview_SlowReplicaSkipDoesNotOverwriteDispatchedDelivery(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001018, 1972, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Nova-NoSkipOverwrite")
	issue := createPRReviewTestIssue(t, "slow replica skip must not overwrite dispatched", "in_review")

	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	// Round 1 completes, then Round 2 task is queued (consecutive_rounds = 2).
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 10001, "reviewer-a", "User", "dev-bot", "changes_requested", "Round 1"))
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1`, issue.ID); err != nil {
		t.Fatalf("complete round 1: %v", err)
	}
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 10002, "reviewer-a", "User", "dev-bot", "changes_requested", "Round 2"))
	var task2ID string
	if err := testPool.QueryRow(ctx, `SELECT id FROM agent_task_queue WHERE issue_id = $1 AND status = 'queued'`, issue.ID).Scan(&task2ID); err != nil {
		t.Fatalf("load round 2 task: %v", err)
	}

	// Event D arrives while Round 2 is queued; two replicas prepare it in coalesceOnly mode.
	linked, err := testHandler.Queries.ListLinkedIssuesForGitHubPR(ctx, db.ListLinkedIssuesForGitHubPRParams{
		RepoOwner:      "Acme",
		RepoName:       "Web-App",
		PrNumber:       int32(fx.prNumber),
		InstallationID: fx.installationID,
	})
	if err != nil || len(linked) != 1 {
		t.Fatalf("list linked issues: len=%d err=%v", len(linked), err)
	}
	row := linked[0]
	target, err := testHandler.resolvePRReviewDeveloperTarget(ctx, testHandler.Queries, row.Issue, row.LinkedByID)
	if err != nil || target == nil {
		t.Fatalf("resolve target: target=%v err=%v", target, err)
	}
	headSha := pgtype.Text{String: row.PrHeadSha, Valid: true}
	sigD := ghPRReviewSignal{
		eventType:      ghEventPullRequestReviewComment,
		githubEventID:  10003,
		githubReviewID: 10002,
		installationID: fx.installationID,
		repoOwner:      "Acme",
		repoName:       "Web-App",
		prNumber:       int32(fx.prNumber),
		prState:        "open",
		prHTMLURL:      row.PrHtmlUrl,
		prAuthorLogin:  "dev-bot",
		prHeadSHA:      row.PrHeadSha,
		actorLogin:     "reviewer-a",
		filePath:       "pkg/coalesce.go",
		endLine:        15,
		body:           "Coalesced into round 2",
		htmlURL:        row.PrHtmlUrl + "#discussion_r10003",
	}

	prep1, err := testHandler.prepareGitHubPRReviewSync(ctx, sigD, row, row.PrHtmlUrl, target, headSha)
	if err != nil || !prep1.coalesceOnly {
		t.Fatalf("prepare D1: prep=%+v err=%v", prep1, err)
	}
	prep2, err := testHandler.prepareGitHubPRReviewSync(ctx, sigD, row, row.PrHtmlUrl, target, headSha)
	if err != nil || !prep2.retryPending || !prep2.coalesceOnly {
		t.Fatalf("prepare D2: prep=%+v err=%v", prep2, err)
	}

	// Replica 1 coalesces D into Task 2, then worker claims Task 2.
	testHandler.dispatchGitHubPRReviewTask(ctx, prep1.issue, row.PullRequestID, prep1.delivery.ID, prep1.comment, sigD, row.PrHtmlUrl, prep1.target, headSha, prep1.coalesceOnly)
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1`, task2ID); err != nil {
		t.Fatalf("claim task 2: %v", err)
	}

	// Replica 2 misses coalesce and hits markCircuitBreakerPaused; it must NOT overwrite dispatched state or comment.
	testHandler.dispatchGitHubPRReviewTask(ctx, prep2.issue, row.PullRequestID, prep2.delivery.ID, prep2.comment, sigD, row.PrHtmlUrl, prep2.target, headSha, prep2.coalesceOnly)

	var dispatchState, stampedTaskID, commentContent string
	testPool.QueryRow(ctx, `SELECT dispatch_state, COALESCE(triggered_task_id::text, '') FROM github_pr_review_delivery WHERE id = $1`, uuidToString(prep1.delivery.ID)).Scan(&dispatchState, &stampedTaskID)
	testPool.QueryRow(ctx, `SELECT content FROM comment WHERE id = $1`, uuidToString(prep1.comment.ID)).Scan(&commentContent)
	if dispatchState != "dispatched" || stampedTaskID != task2ID || strings.Contains(commentContent, prReviewPauseBanner) {
		t.Fatalf("after slow replica pause attempt: dispatch_state=%q stampedTaskID=%q (want %q) hasPauseBanner=%v; want dispatched, no pause banner",
			dispatchState, stampedTaskID, task2ID, strings.Contains(commentContent, prReviewPauseBanner))
	}
}

func TestGitHubPRReview_CoalesceTransientErrorPreservesPendingForRedelivery(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001019, 1973, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Nova-CoalesceErr")
	issue := createPRReviewTestIssue(t, "coalesce transient error keeps pending", "in_review")

	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	// Round 1 completes, then Round 2 task is queued (consecutive_rounds = 2).
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 10101, "reviewer-a", "User", "dev-bot", "changes_requested", "Round 1"))
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1`, issue.ID); err != nil {
		t.Fatalf("complete round 1: %v", err)
	}
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 10102, "reviewer-a", "User", "dev-bot", "changes_requested", "Round 2"))
	var task2ID string
	if err := testPool.QueryRow(ctx, `SELECT id FROM agent_task_queue WHERE issue_id = $1 AND status = 'queued'`, issue.ID).Scan(&task2ID); err != nil {
		t.Fatalf("load round 2 task: %v", err)
	}

	// Inject a transient DB error on the first coalesce attempt while Round 2 is queued.
	testPRReviewCoalesceHook = func(ctx context.Context, targetIssue db.Issue) error {
		if uuidToString(targetIssue.ID) == issue.ID {
			return errors.New("transient coalesce db error")
		}
		return nil
	}
	t.Cleanup(func() { testPRReviewCoalesceHook = nil })

	payload := makeReviewCommentPayloadWithReviewID(fx, "created", 10103, 10102, "reviewer-a", "User", "MEMBER", "dev-bot", "pkg/retry.go", 0, 22, "Coalesce after transient DB error")
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment", payload)

	var dispatchState, commentID, commentContent string
	var hasTriggeredTask bool
	testPool.QueryRow(ctx, `SELECT dispatch_state, comment_id, triggered_task_id IS NOT NULL FROM github_pr_review_delivery WHERE issue_id = $1 AND github_event_id = 10103`, issue.ID).Scan(&dispatchState, &commentID, &hasTriggeredTask)
	testPool.QueryRow(ctx, `SELECT content FROM comment WHERE id = $1`, commentID).Scan(&commentContent)
	if dispatchState != "pending" || hasTriggeredTask || strings.Contains(commentContent, prReviewPauseBanner) {
		t.Fatalf("after transient coalesce error: dispatch_state=%q hasTriggeredTask=%v hasPauseBanner=%v; want pending, false, false",
			dispatchState, hasTriggeredTask, strings.Contains(commentContent, prReviewPauseBanner))
	}

	// Clear the error and redeliver; it must coalesce into the original Round-2 task with rounds still 2.
	testPRReviewCoalesceHook = nil
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment", payload)

	var totalTasks int
	var rounds int32
	var stampedTaskID string
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&totalTasks)
	testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds)
	testPool.QueryRow(ctx, `SELECT dispatch_state, COALESCE(triggered_task_id::text, '') FROM github_pr_review_delivery WHERE issue_id = $1 AND github_event_id = 10103`, issue.ID).Scan(&dispatchState, &stampedTaskID)
	testPool.QueryRow(ctx, `SELECT content FROM comment WHERE id = $1`, commentID).Scan(&commentContent)
	if totalTasks != 2 || rounds != 2 || dispatchState != "dispatched" || stampedTaskID != task2ID || strings.Contains(commentContent, prReviewPauseBanner) {
		t.Fatalf("after redelivery: tasks=%d rounds=%d dispatch_state=%q stampedTaskID=%q (want %q) hasPauseBanner=%v; want 2, 2, dispatched, no pause banner",
			totalTasks, rounds, dispatchState, stampedTaskID, task2ID, strings.Contains(commentContent, prReviewPauseBanner))
	}
}

func TestGitHubPRReview_LateCommentsSameReviewCappedAtTwoTasks(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fx := setupPRReviewFixture(t, 41001010, 1964, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Nova-LateCap")
	issue := createPRReviewTestIssue(t, "late comments same review cap", "in_review")

	if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
		IssueID:       parseUUID(issue.ID),
		PullRequestID: parseUUID(fx.prID),
		LinkedByID:    parseUUID(devAgentID),
	}); err != nil {
		t.Fatalf("link PR: %v", err)
	}

	// 1st review event -> Task 1 (round 1), then completes.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review",
		makeReviewSubmittedPayload(fx, 9200, "reviewer-a", "User", "dev-bot", "changes_requested", "Review summary"))
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1`, issue.ID); err != nil {
		t.Fatalf("complete task 1: %v", err)
	}

	// 1st late comment with same review ID 9200 -> Task 2 (round 2), then completes.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayloadWithReviewID(fx, "created", 9201, 9200, "reviewer-a", "User", "MEMBER", "dev-bot", "pkg/a.go", 0, 10, "Late comment 1"))
	if _, err := testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1`, issue.ID); err != nil {
		t.Fatalf("complete task 2: %v", err)
	}

	// 2nd late comment with same review ID 9200 -> must NOT create a 3rd task; must stay capped at 2.
	postSignedGitHubEventForTest(t, fx.secret, "pull_request_review_comment",
		makeReviewCommentPayloadWithReviewID(fx, "created", 9202, 9200, "reviewer-a", "User", "MEMBER", "dev-bot", "pkg/b.go", 0, 20, "Late comment 2"))

	var totalTasks int
	var rounds int32
	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&totalTasks)
	testPool.QueryRow(ctx, `SELECT consecutive_rounds FROM github_pr_review_wakeup_state WHERE issue_id = $1 AND pull_request_id = $2`, issue.ID, fx.prID).Scan(&rounds)
	if totalTasks != 2 || rounds != 2 {
		t.Fatalf("late comments from same review exceeded cap: totalTasks=%d rounds=%d; want 2, 2", totalTasks, rounds)
	}
}

func TestGitHubPRReview_MultiPRUsesEventAndPRHeadSHA(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized")
	}
	ctx := context.Background()
	fxA := setupPRReviewFixture(t, 41001011, 1965, "dev-bot")
	devAgentID := createPRReviewTestAgent(t, "Nova-MultiPR")
	issue := createPRReviewTestIssue(t, "multi-PR SHA pinning", "in_review")

	const shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if _, err := testPool.Exec(ctx, `UPDATE github_pull_request SET head_sha = $2, updated_at = now() - interval '10 minutes' WHERE id = $1`, fxA.prID, shaA); err != nil {
		t.Fatalf("update PR A sha: %v", err)
	}
	now := pgtype.Timestamptz{Time: time.Now(), Valid: true}
	prB, err := testHandler.Queries.UpsertGitHubPullRequest(ctx, db.UpsertGitHubPullRequestParams{
		WorkspaceID:    parseUUID(testWorkspaceID),
		InstallationID: fxA.installationID,
		RepoOwner:      fxA.repoOwner,
		RepoName:       fxA.repoName,
		PrNumber:       1966,
		Title:          "PR B",
		State:          "open",
		HtmlUrl:        "https://github.com/Acme/Web-App/pull/1966",
		Branch:         pgtype.Text{String: "feat/pr-b", Valid: true},
		AuthorLogin:    pgtype.Text{String: "dev-bot", Valid: true},
		PrCreatedAt:    now,
		PrUpdatedAt:    now,
		HeadSha:        shaB,
	})
	if err != nil {
		t.Fatalf("UpsertGitHubPullRequest PR B: %v", err)
	}
	prBID := uuidToString(prB.ID)
	t.Cleanup(func() {
		bg := context.Background()
		testPool.Exec(bg, `DELETE FROM issue_pull_request WHERE pull_request_id = $1`, prBID)
		testPool.Exec(bg, `DELETE FROM github_pull_request WHERE id = $1`, prBID)
	})
	for _, prID := range []string{fxA.prID, prBID} {
		if _, err := testHandler.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
			IssueID:       parseUUID(issue.ID),
			PullRequestID: parseUUID(prID),
			LinkedByID:    parseUUID(devAgentID),
		}); err != nil {
			t.Fatalf("link PR %s: %v", prID, err)
		}
	}

	// Review on PR A while PR B is more recently updated must record shaA on the created task.
	payload1 := makeReviewCommentPayload(fxA, "created", 9301, "reviewer-a", "User", "dev-bot", "pkg/a.go", 0, 12, "Fix PR A comment 1")
	payload1["pull_request"].(map[string]any)["head"] = map[string]any{"sha": shaA}
	postSignedGitHubEventForTest(t, fxA.secret, "pull_request_review_comment", payload1)

	var taskHeadSHA string
	var taskCount int
	testPool.QueryRow(ctx, `SELECT count(*), COALESCE(max(context->>'head_sha'), '') FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&taskCount, &taskHeadSHA)
	if taskCount != 1 || taskHeadSHA != shaA {
		t.Fatalf("PR A task recorded head_sha=%q (count=%d), want %q", taskHeadSHA, taskCount, shaA)
	}

	// Update PR B again; a second comment on PR A must still coalesce into PR A's queued task.
	if _, err := testPool.Exec(ctx, `UPDATE github_pull_request SET updated_at = now() WHERE id = $1`, prBID); err != nil {
		t.Fatalf("bump PR B updated_at: %v", err)
	}
	payload2 := makeReviewCommentPayload(fxA, "created", 9302, "reviewer-a", "User", "dev-bot", "pkg/a.go", 0, 18, "Fix PR A comment 2")
	payload2["pull_request"].(map[string]any)["head"] = map[string]any{"sha": shaA}
	postSignedGitHubEventForTest(t, fxA.secret, "pull_request_review_comment", payload2)

	testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue.ID).Scan(&taskCount)
	if taskCount != 1 {
		t.Fatalf("second PR A comment should coalesce into PR A task even when PR B was updated; got %d tasks", taskCount)
	}
}
