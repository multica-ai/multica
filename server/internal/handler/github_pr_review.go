package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	ghEventPullRequestReview        = "pull_request_review"
	ghEventPullRequestReviewComment = "pull_request_review_comment"

	maxInlineDiffHunkLines  = 12
	prReviewTruncatedMarker = "\n\n_(truncated)_"
)

type ghWebhookActor struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

type ghPullRequestReviewPayload struct {
	Action       string `json:"action"`
	Installation struct {
		ID int64 `json:"id"`
	} `json:"installation"`
	Repository struct {
		Name    string         `json:"name"`
		Private bool           `json:"private"`
		Owner   ghWebhookActor `json:"owner"`
	} `json:"repository"`
	PullRequest struct {
		Number  int            `json:"number"`
		State   string         `json:"state"`
		Draft   bool           `json:"draft"`
		Merged  bool           `json:"merged"`
		HTMLURL string         `json:"html_url"`
		User    ghWebhookActor `json:"user"`
	} `json:"pull_request"`
	Review struct {
		ID                int64          `json:"id"`
		State             string         `json:"state"`
		Body              string         `json:"body"`
		HTMLURL           string         `json:"html_url"`
		CommitID          string         `json:"commit_id"`
		AuthorAssociation string         `json:"author_association"`
		User              ghWebhookActor `json:"user"`
	} `json:"review"`
}

type ghPullRequestReviewCommentPayload struct {
	Action       string `json:"action"`
	Installation struct {
		ID int64 `json:"id"`
	} `json:"installation"`
	Repository struct {
		Name    string         `json:"name"`
		Private bool           `json:"private"`
		Owner   ghWebhookActor `json:"owner"`
	} `json:"repository"`
	PullRequest struct {
		Number  int            `json:"number"`
		State   string         `json:"state"`
		Draft   bool           `json:"draft"`
		Merged  bool           `json:"merged"`
		HTMLURL string         `json:"html_url"`
		User    ghWebhookActor `json:"user"`
	} `json:"pull_request"`
	Comment struct {
		ID                int64          `json:"id"`
		InReplyToID       int64          `json:"in_reply_to_id"`
		Path              string         `json:"path"`
		Line              *int           `json:"line"`
		StartLine         *int           `json:"start_line"`
		OriginalLine      *int           `json:"original_line"`
		OriginalStartLine *int           `json:"original_start_line"`
		DiffHunk          string         `json:"diff_hunk"`
		CommitID          string         `json:"commit_id"`
		Body              string         `json:"body"`
		HTMLURL           string         `json:"html_url"`
		AuthorAssociation string         `json:"author_association"`
		User              ghWebhookActor `json:"user"`
	} `json:"comment"`
}

type ghPRReviewSignal struct {
	eventType      string
	githubEventID  int64
	installationID int64
	repoOwner      string
	repoName       string
	prNumber       int32
	prState        string
	prHTMLURL      string
	prAuthorLogin  string
	actorLogin     string
	reviewState    string
	commitSHA      string
	filePath       string
	startLine      int
	endLine        int
	inReplyToID    int64
	diffHunk       string
	body           string
	htmlURL        string
}

func (h *Handler) handlePullRequestReviewEvent(ctx context.Context, body []byte) {
	var p ghPullRequestReviewPayload
	if err := json.Unmarshal(body, &p); err != nil {
		slog.Warn("github webhook: decode pull_request_review payload failed", "err", err)
		return
	}
	if !strings.EqualFold(p.Action, "submitted") {
		return
	}
	state := strings.ToLower(strings.TrimSpace(p.Review.State))
	trimmedBody := strings.TrimSpace(p.Review.Body)
	switch state {
	case "changes_requested":
		// Actionable even without a top-level summary body.
	case "commented":
		// GitHub emits an empty-body "commented" review alongside inline review
		// comments; those inline comments arrive via pull_request_review_comment.
		if trimmedBody == "" {
			return
		}
	default:
		return
	}
	sig, ok := buildPRReviewSignalBase(
		ghEventPullRequestReview,
		p.Review.ID,
		p.Installation.ID,
		p.Repository.Owner.Login,
		p.Repository.Name,
		p.Repository.Private,
		p.PullRequest.Number,
		derivePRState(p.PullRequest.State, p.PullRequest.Draft, p.PullRequest.Merged),
		p.PullRequest.HTMLURL,
		p.PullRequest.User.Login,
		p.Review.User,
		p.Review.AuthorAssociation,
	)
	if !ok {
		return
	}
	sig.reviewState = state
	sig.commitSHA = strings.TrimSpace(p.Review.CommitID)
	sig.body = trimmedBody
	sig.htmlURL = strings.TrimSpace(p.Review.HTMLURL)
	h.processGitHubPRReviewSignal(ctx, sig)
}

func (h *Handler) handlePullRequestReviewCommentEvent(ctx context.Context, body []byte) {
	var p ghPullRequestReviewCommentPayload
	if err := json.Unmarshal(body, &p); err != nil {
		slog.Warn("github webhook: decode pull_request_review_comment payload failed", "err", err)
		return
	}
	if !strings.EqualFold(p.Action, "created") {
		return
	}
	trimmedBody := strings.TrimSpace(p.Comment.Body)
	if trimmedBody == "" {
		return
	}
	sig, ok := buildPRReviewSignalBase(
		ghEventPullRequestReviewComment,
		p.Comment.ID,
		p.Installation.ID,
		p.Repository.Owner.Login,
		p.Repository.Name,
		p.Repository.Private,
		p.PullRequest.Number,
		derivePRState(p.PullRequest.State, p.PullRequest.Draft, p.PullRequest.Merged),
		p.PullRequest.HTMLURL,
		p.PullRequest.User.Login,
		p.Comment.User,
		p.Comment.AuthorAssociation,
	)
	if !ok {
		return
	}
	startLine, endLine := resolveReviewCommentLines(p.Comment.StartLine, p.Comment.Line, p.Comment.OriginalStartLine, p.Comment.OriginalLine)
	sig.commitSHA = strings.TrimSpace(p.Comment.CommitID)
	sig.filePath = strings.TrimSpace(p.Comment.Path)
	sig.startLine = startLine
	sig.endLine = endLine
	sig.inReplyToID = p.Comment.InReplyToID
	sig.diffHunk = p.Comment.DiffHunk
	sig.body = trimmedBody
	sig.htmlURL = strings.TrimSpace(p.Comment.HTMLURL)
	h.processGitHubPRReviewSignal(ctx, sig)
}

func buildPRReviewSignalBase(
	eventType string,
	githubEventID int64,
	installationID int64,
	repoOwner string,
	repoName string,
	repoPrivate bool,
	prNumber int,
	prState string,
	prHTMLURL string,
	prAuthorLogin string,
	actor ghWebhookActor,
	authorAssociation string,
) (ghPRReviewSignal, bool) {
	repoOwner = strings.TrimSpace(repoOwner)
	repoName = strings.TrimSpace(repoName)
	actorLogin := strings.TrimSpace(actor.Login)
	prAuthorLogin = strings.TrimSpace(prAuthorLogin)
	if githubEventID <= 0 || installationID <= 0 || repoOwner == "" || repoName == "" || prNumber <= 0 || prNumber > math.MaxInt32 {
		return ghPRReviewSignal{}, false
	}
	if prState == "merged" || prState == "closed" {
		return ghPRReviewSignal{}, false
	}
	if isBotGitHubActor(actorLogin, actor.Type) {
		return ghPRReviewSignal{}, false
	}
	if prAuthorLogin != "" && strings.EqualFold(actorLogin, prAuthorLogin) {
		return ghPRReviewSignal{}, false
	}
	if !isTrustedGitHubReviewAuthor(repoPrivate, authorAssociation) {
		return ghPRReviewSignal{}, false
	}
	return ghPRReviewSignal{
		eventType:      eventType,
		githubEventID:  githubEventID,
		installationID: installationID,
		repoOwner:      repoOwner,
		repoName:       repoName,
		prNumber:       int32(prNumber),
		prState:        prState,
		prHTMLURL:      strings.TrimSpace(prHTMLURL),
		prAuthorLogin:  prAuthorLogin,
		actorLogin:     actorLogin,
	}, true
}

// isTrustedGitHubReviewAuthor rejects drive-by reviews on public repositories
// from outsiders so arbitrary GitHub accounts cannot inject noise onto linked
// issues. On private repositories every user who can submit a review already
// holds explicit repository access.
func isTrustedGitHubReviewAuthor(repoPrivate bool, authorAssociation string) bool {
	if repoPrivate {
		return true
	}
	switch strings.ToUpper(strings.TrimSpace(authorAssociation)) {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	default:
		return false
	}
}

func isBotGitHubActor(login, actorType string) bool {
	login = strings.TrimSpace(login)
	actorType = strings.TrimSpace(actorType)
	if login == "" {
		return true
	}
	if actorType != "" && !strings.EqualFold(actorType, "User") {
		return true
	}
	lower := strings.ToLower(login)
	return strings.HasSuffix(lower, "[bot]")
}

func resolveReviewCommentLines(startLine, line, origStartLine, origLine *int) (start, end int) {
	if line != nil && *line > 0 {
		end = *line
		if startLine != nil && *startLine > 0 {
			start = *startLine
		} else {
			start = end
		}
		return start, end
	}
	if origLine != nil && *origLine > 0 {
		end = *origLine
		if origStartLine != nil && *origStartLine > 0 {
			start = *origStartLine
		} else {
			start = end
		}
		return start, end
	}
	return 0, 0
}

func (h *Handler) processGitHubPRReviewSignal(ctx context.Context, sig ghPRReviewSignal) {
	linked, err := h.Queries.ListLinkedIssuesForGitHubPR(ctx, db.ListLinkedIssuesForGitHubPRParams{
		RepoOwner:      sig.repoOwner,
		RepoName:       sig.repoName,
		PrNumber:       sig.prNumber,
		InstallationID: sig.installationID,
	})
	if err != nil {
		slog.Warn("github pr review: lookup linked issues failed",
			"installation_id", sig.installationID,
			"repo", sig.repoOwner+"/"+sig.repoName,
			"pr", sig.prNumber,
			"err", err,
		)
		return
	}
	if len(linked) == 0 {
		return
	}
	for _, row := range linked {
		if !githubFeaturesEnabled(row.Workspace) {
			continue
		}
		if row.PrState == "merged" || row.PrState == "closed" {
			continue
		}
		if row.PrAuthorLogin != "" && strings.EqualFold(sig.actorLogin, row.PrAuthorLogin) {
			continue
		}
		h.syncGitHubPRReviewToIssue(ctx, sig, row)
	}
}

func (h *Handler) syncGitHubPRReviewToIssue(ctx context.Context, sig ghPRReviewSignal, row db.ListLinkedIssuesForGitHubPRRow) {
	prURL := sig.prHTMLURL
	if prURL == "" {
		prURL = row.PrHtmlUrl
	}

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Warn("github pr review: begin tx failed",
			"issue_id", uuidToString(row.Issue.ID),
			"pr_id", uuidToString(row.PullRequestID),
			"err", err,
		)
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	issue, err := qtx.GetIssue(ctx, row.Issue.ID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("github pr review: load issue failed",
				"issue_id", uuidToString(row.Issue.ID),
				"err", err,
			)
		}
		return
	}
	if issue.TriageState.Valid {
		return
	}
	cat := issuestatus.Category(ctx, qtx, issue.WorkspaceID, issue.Status)
	if cat == issuestatus.CategoryDone || cat == issuestatus.CategoryClosed {
		return
	}

	commentID := dbid.NewV7()
	if _, err := qtx.CreateGitHubPRReviewDelivery(ctx, db.CreateGitHubPRReviewDeliveryParams{
		ID:            dbid.NewV7(),
		WorkspaceID:   issue.WorkspaceID,
		IssueID:       issue.ID,
		PullRequestID: row.PullRequestID,
		EventType:     sig.eventType,
		GithubEventID: sig.githubEventID,
		CommentID:     commentID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return
		}
		slog.Warn("github pr review: record delivery failed",
			"issue_id", uuidToString(issue.ID),
			"pr_id", uuidToString(row.PullRequestID),
			"event_type", sig.eventType,
			"github_event_id", sig.githubEventID,
			"err", err,
		)
		return
	}

	created, err := qtx.CreateComment(ctx, db.CreateCommentParams{
		ID:          commentID,
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
		AuthorType:  "system",
		AuthorID:    pgtype.UUID{Valid: true},
		Content:     formatGitHubPRReviewComment(sig, prURL),
		Type:        "comment",
	})
	if err != nil {
		slog.Warn("github pr review: create mirrored comment failed",
			"issue_id", uuidToString(issue.ID),
			"pr_id", uuidToString(row.PullRequestID),
			"err", err,
		)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		slog.Warn("github pr review: commit mirrored comment failed",
			"issue_id", uuidToString(issue.ID),
			"pr_id", uuidToString(row.PullRequestID),
			"err", err,
		)
		return
	}

	h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), "system", "", map[string]any{
		"comment":             commentToResponse(created.Comment(), nil, nil),
		"issue_title":         issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType),
		"issue_assignee_id":   uuidToPtr(issue.AssigneeID),
		"issue_status":        issue.Status,
		"issue_revision":      created.IssueRevision,
	})
}

func formatGitHubPRReviewComment(sig ghPRReviewSignal, prURL string) string {
	var b strings.Builder
	prRef := fmt.Sprintf("%s/%s#%d", sig.repoOwner, sig.repoName, sig.prNumber)
	if prURL != "" {
		prRef = fmt.Sprintf("[%s](%s)", prRef, prURL)
	}
	actor := escapeMarkdownInline(sig.actorLogin)

	switch sig.eventType {
	case ghEventPullRequestReview:
		label := "Commented"
		if sig.reviewState == "changes_requested" {
			label = "Changes requested"
		}
		fmt.Fprintf(&b, "**GitHub PR Review — %s** on %s by **@%s**", label, prRef, actor)
		if sig.htmlURL != "" {
			fmt.Fprintf(&b, " ([view review](%s))", sig.htmlURL)
		}
		b.WriteString("\n")
		if short := shortCommitSHA(sig.commitSHA); short != "" {
			fmt.Fprintf(&b, "- Commit: `%s`\n", short)
		}
		b.WriteString("\n")
		if sig.body != "" {
			b.WriteString(sig.body)
		} else {
			b.WriteString("_Reviewer requested changes without a top-level summary comment._")
		}

	case ghEventPullRequestReviewComment:
		fmt.Fprintf(&b, "**GitHub PR Review Comment** on %s by **@%s**", prRef, actor)
		if sig.htmlURL != "" {
			fmt.Fprintf(&b, " ([view comment](%s))", sig.htmlURL)
		}
		b.WriteString("\n")
		if sig.filePath != "" {
			lineLabel := ""
			if sig.endLine > 0 {
				if sig.startLine > 0 && sig.startLine != sig.endLine {
					lineLabel = fmt.Sprintf(" (lines %d-%d)", sig.startLine, sig.endLine)
				} else {
					lineLabel = fmt.Sprintf(" (line %d)", sig.endLine)
				}
			}
			fmt.Fprintf(&b, "- File: `%s`%s\n", strings.ReplaceAll(sig.filePath, "`", "'"), lineLabel)
		}
		if short := shortCommitSHA(sig.commitSHA); short != "" {
			fmt.Fprintf(&b, "- Commit: `%s`\n", short)
		}
		if sig.inReplyToID > 0 {
			fmt.Fprintf(&b, "- Reply in thread: `#discussion_r%d`\n", sig.inReplyToID)
		}
		if hunk := trimDiffHunk(sig.diffHunk, maxInlineDiffHunkLines); hunk != "" {
			fence := markdownCodeFence(hunk)
			b.WriteString("\n")
			b.WriteString(fence)
			b.WriteString("diff\n")
			b.WriteString(hunk)
			b.WriteString("\n")
			b.WriteString(fence)
			b.WriteString("\n")
		}
		b.WriteString("\n")
		b.WriteString(sig.body)
	}

	return fitGitHubPRReviewComment(sanitizeNullBytes(b.String()))
}

// fitGitHubPRReviewComment keeps a system-written review comment inside
// fieldlimit.CommentContentMaxChars.
func fitGitHubPRReviewComment(body string) string {
	budget := fieldlimit.CommentContentMaxChars
	if len(body) <= budget || utf8.RuneCountInString(body) <= budget {
		return body
	}
	keep := budget - utf8.RuneCountInString(prReviewTruncatedMarker)
	if keep < 0 {
		keep = 0
	}
	return truncateUTF8Runes(body, keep) + prReviewTruncatedMarker
}

func markdownCodeFence(body string) string {
	maxRun := 0
	run := 0
	for i := 0; i < len(body); i++ {
		if body[i] == '`' {
			run++
			if run > maxRun {
				maxRun = run
			}
		} else {
			run = 0
		}
	}
	if maxRun < 3 {
		return "```"
	}
	return strings.Repeat("`", maxRun+1)
}

func shortCommitSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func trimDiffHunk(hunk string, maxLines int) string {
	hunk = strings.TrimRight(hunk, "\r\n")
	if strings.TrimSpace(hunk) == "" || maxLines <= 0 {
		return ""
	}
	lines := strings.Split(hunk, "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

func truncateUTF8Runes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i]
		}
		n++
	}
	return s
}
