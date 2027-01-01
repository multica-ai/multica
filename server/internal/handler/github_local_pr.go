package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	maxDaemonSyncPRBatch       = 50
	defaultDaemonLocalPRsLimit = 20
	maxDaemonLocalPRsLimit     = 50
	maxLocalPRCheckRuns        = 200
)

// localPRSyncBeforeLinkHook is nil in production and used only by concurrency
// regression tests to synchronize a competing GitHub App webhook against an
// in-flight local PR sync transaction.
var localPRSyncBeforeLinkHook func()

type daemonSyncGitHubPRCheckRun struct {
	Name            string `json:"name"`
	Status          string `json:"status"`
	Conclusion      string `json:"conclusion,omitempty"`
	DetailsURL      string `json:"details_url,omitempty"`
	IsStatusContext bool   `json:"is_status_context,omitempty"`
}

type daemonSyncGitHubPRItem struct {
	RepoOwner         string                       `json:"repo_owner"`
	RepoName          string                       `json:"repo_name"`
	Number            int32                        `json:"number"`
	Title             string                       `json:"title"`
	Body              string                       `json:"body,omitempty"`
	State             string                       `json:"state"` // open | closed | merged | draft
	Draft             bool                         `json:"draft,omitempty"`
	Merged            bool                         `json:"merged,omitempty"`
	HTMLURL           string                       `json:"html_url"`
	Branch            string                       `json:"branch,omitempty"`
	AuthorLogin       string                       `json:"author_login,omitempty"`
	AuthorAvatarURL   string                       `json:"author_avatar_url,omitempty"`
	CreatedAt         string                       `json:"created_at,omitempty"`
	UpdatedAt         string                       `json:"updated_at,omitempty"`
	MergedAt          string                       `json:"merged_at,omitempty"`
	ClosedAt          string                       `json:"closed_at,omitempty"`
	HeadSHA           string                       `json:"head_sha,omitempty"`
	Additions         int32                        `json:"additions,omitempty"`
	Deletions         int32                        `json:"deletions,omitempty"`
	ChangedFiles      int32                        `json:"changed_files,omitempty"`
	Mergeable         string                       `json:"mergeable,omitempty"`
	MergeStateStatus  string                       `json:"merge_state_status,omitempty"`
	ChecksRollupState string                       `json:"checks_rollup_state,omitempty"`
	CheckRuns         []daemonSyncGitHubPRCheckRun `json:"check_runs,omitempty"`
}

type daemonSyncGitHubPRsRequest struct {
	PullRequests []daemonSyncGitHubPRItem `json:"pull_requests"`
}

type daemonLocalGitHubPRItem struct {
	RepoOwner string `json:"repo_owner"`
	RepoName  string `json:"repo_name"`
	Number    int32  `json:"number"`
	HeadSHA   string `json:"head_sha,omitempty"`
}

// authenticatedDaemonOwnerID returns the verified user ID of the runtime owner
// behind this daemon request. On the mdt_ daemon-token path, DaemonAuth strips
// X-User-ID and binds the verified owner in context; ownerless tokens (such as
// cloud-managed runtimes) return "". On PAT/JWT paths, it reads the verified
// X-User-ID stamped by DaemonAuth.
func authenticatedDaemonOwnerID(r *http.Request) string {
	if ownerID := strings.TrimSpace(middleware.DaemonTokenOwnerIDFromContext(r.Context())); ownerID != "" {
		return ownerID
	}
	if middleware.DaemonAuthPathFromContext(r.Context()) == middleware.DaemonAuthPathDaemonToken {
		return ""
	}
	return strings.TrimSpace(requestUserID(r))
}

// daemonLocalPROwner gates the local PR routes with a single member lookup.
// visible=false means the credential may not see workspace config (404), the
// same rule as daemonCredentialSeesWorkspaceConfig; hasOwner=false means an
// ownerless credential. An owner-bound credential's config check reads the
// owner's own member row, which also proves the owner is a member, so the
// row is read once instead of twice (MUL-11804).
func (h *Handler) daemonLocalPROwner(r *http.Request, workspaceID string) (owner pgtype.UUID, hasOwner, visible bool) {
	ownerID := authenticatedDaemonOwnerID(r)
	if ownerID == "" {
		return pgtype.UUID{}, false, h.daemonCredentialSeesWorkspaceConfig(r, workspaceID)
	}
	member, err := h.getWorkspaceMember(r.Context(), ownerID, workspaceID)
	if err != nil || projectaccess.IsGuestRole(member.Role) {
		return pgtype.UUID{}, false, false
	}
	ownerUUID, err := parseStrictUUID(ownerID)
	if err != nil {
		return pgtype.UUID{}, false, true
	}
	return ownerUUID, true, true
}

// ListDaemonLocalGitHubPRs (GET /api/daemon/workspaces/{workspaceId}/github/local-prs)
// returns open/draft local-gh-synced GitHub PRs (installation_id = 0) that the
// calling daemon's authenticated owner explicitly linked or synced themselves.
// Filtering happens in SQL before the page limit, and the keyset cursor wraps
// around so one member's PRs or persistently failing PRs cannot starve others.
func (h *Handler) ListDaemonLocalGitHubPRs(w http.ResponseWriter, r *http.Request) {
	workspaceID := strings.TrimSpace(chi.URLParam(r, "workspaceId"))
	if !h.requireDaemonWorkspaceAccess(w, r, workspaceID) {
		return
	}
	ownerUUID, hasOwner, visible := h.daemonLocalPROwner(r, workspaceID)
	if !visible {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	wsUUID, err := parseStrictUUID(workspaceID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid workspace id")
		return
	}
	if !hasOwner {
		writeJSON(w, http.StatusOK, map[string]any{"pull_requests": []daemonLocalGitHubPRItem{}})
		return
	}
	ws, err := h.Queries.GetWorkspace(r.Context(), wsUUID)
	if err != nil {
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}
	if !githubFeaturesEnabled(ws) {
		writeJSON(w, http.StatusOK, map[string]any{"pull_requests": []daemonLocalGitHubPRItem{}})
		return
	}

	q := r.URL.Query()
	afterOwner := strings.TrimSpace(q.Get("after_owner"))
	afterRepo := strings.TrimSpace(q.Get("after_repo"))
	var afterNum int32
	if rawNum := strings.TrimSpace(q.Get("after_number")); rawNum != "" {
		if parsed, parseErr := strconv.ParseInt(rawNum, 10, 32); parseErr == nil && parsed > 0 {
			afterNum = int32(parsed)
		}
	}
	limit := int32(defaultDaemonLocalPRsLimit)
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		if parsed, parseErr := strconv.ParseInt(rawLimit, 10, 32); parseErr == nil && parsed > 0 {
			if parsed > maxDaemonLocalPRsLimit {
				parsed = maxDaemonLocalPRsLimit
			}
			limit = int32(parsed)
		}
	}

	rows, err := h.Queries.ListLocalSyncedOpenGitHubPRsForOwner(r.Context(), db.ListLocalSyncedOpenGitHubPRsForOwnerParams{
		WorkspaceID:    wsUUID,
		OwnerID:        ownerUUID,
		AfterRepoOwner: afterOwner,
		AfterRepoName:  afterRepo,
		AfterPrNumber:  afterNum,
		MaxRows:        limit,
	})
	if err != nil {
		slog.WarnContext(r.Context(), "daemon local github prs: query failed", "workspace_id", workspaceID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to list local pull requests")
		return
	}

	out := make([]daemonLocalGitHubPRItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, daemonLocalGitHubPRItem{
			RepoOwner: row.RepoOwner,
			RepoName:  row.RepoName,
			Number:    row.PrNumber,
			HeadSHA:   row.HeadSha,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"pull_requests": out})
}

// SyncDaemonGitHubPRs (POST /api/daemon/workspaces/{workspaceId}/github/sync-prs)
// ingests pull request metadata and CI/mergeability snapshots observed by an
// owner-bound local daemon via `gh` CLI for repositories not backed by a GitHub
// App installation (#8111). GitHub App rows (installation_id > 0) are protected
// atomically in SQL so webhooks remain authoritative under concurrent writes.
func (h *Handler) SyncDaemonGitHubPRs(w http.ResponseWriter, r *http.Request) {
	workspaceID := strings.TrimSpace(chi.URLParam(r, "workspaceId"))
	if !h.requireDaemonWorkspaceAccess(w, r, workspaceID) {
		return
	}
	ownerUUID, hasOwner, visible := h.daemonLocalPROwner(r, workspaceID)
	if !visible {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	wsUUID, err := parseStrictUUID(workspaceID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid workspace id")
		return
	}
	if !hasOwner {
		writeError(w, http.StatusForbidden, "local pull request sync requires an owner-bound workspace daemon")
		return
	}
	ws, err := h.Queries.GetWorkspace(r.Context(), wsUUID)
	if err != nil {
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}
	if !githubFeaturesEnabled(ws) {
		writeJSON(w, http.StatusOK, map[string]any{"synced": 0})
		return
	}

	var req daemonSyncGitHubPRsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.PullRequests) > maxDaemonSyncPRBatch {
		req.PullRequests = req.PullRequests[:maxDaemonSyncPRBatch]
	}

	autoLink, _ := autoLinkPRsEnabledForWorkspace(ws)
	resolver := issuestatus.NewResolver(wsUUID)
	synced := 0

	for _, item := range req.PullRequests {
		if h.syncOneDaemonLocalGitHubPR(r.Context(), ws, ownerUUID, autoLink, resolver, item) {
			synced++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"synced": synced})
}

func (h *Handler) syncOneDaemonLocalGitHubPR(
	ctx context.Context,
	ws db.Workspace,
	ownerUUID pgtype.UUID,
	autoLink bool,
	resolver *issuestatus.Resolver,
	item daemonSyncGitHubPRItem,
) bool {
	owner := strings.TrimSpace(item.RepoOwner)
	repo := strings.TrimSpace(item.RepoName)
	if owner == "" || repo == "" || item.Number <= 0 {
		return false
	}
	canonicalURL := fmt.Sprintf("https://github.com/%s/%s/pull/%d", owner, repo, item.Number)
	htmlURL := strings.TrimSpace(item.HTMLURL)
	if htmlURL == "" {
		htmlURL = canonicalURL
	} else {
		parsedOwner, parsedRepo, parsedNum, ok := parseGitHubPRURL(htmlURL)
		if !ok || !strings.EqualFold(parsedOwner, owner) || !strings.EqualFold(parsedRepo, repo) || parsedNum != item.Number {
			htmlURL = canonicalURL
		}
	}

	state := normalizeLocalPRState(item.State, item.Draft, item.Merged)
	upsertParams := db.UpsertLocalGitHubPullRequestParams{
		WorkspaceID:     ws.ID,
		RepoOwner:       owner,
		RepoName:        repo,
		PrNumber:        item.Number,
		Title:           coalesce(item.Title, fmt.Sprintf("#%d", item.Number)),
		State:           state,
		HtmlUrl:         htmlURL,
		Branch:          ptrToText(strPtrOrNil(item.Branch)),
		AuthorLogin:     ptrToText(strPtrOrNil(item.AuthorLogin)),
		AuthorAvatarUrl: ptrToText(strPtrOrNil(item.AuthorAvatarURL)),
		MergedAt:        parseGHTime(item.MergedAt),
		ClosedAt:        parseGHTime(item.ClosedAt),
		PrCreatedAt:     parseGHTimeRequired(item.CreatedAt),
		PrUpdatedAt:     parseGHTimeRequired(item.UpdatedAt),
		HeadSha:         strings.TrimSpace(item.HeadSHA),
		Additions:       item.Additions,
		Deletions:       item.Deletions,
		ChangedFiles:    item.ChangedFiles,
		OwnerID:         ownerUUID,
	}

	// Execute PR upsert, CI/mergeability snapshot, and automatic link
	// reconciliation inside a single PostgreSQL transaction so the row-level
	// write lock on github_pull_request atomically serializes ownership,
	// version, check runs, and issue links against concurrent GitHub App
	// webhooks.
	var (
		pr             db.GithubPullRequest
		prevState      string
		newLink        bool
		touched        = map[pgtype.UUID]struct{}{}
		linkedIssueIDs = make([]string, 0)
	)

	runSync := func(q *db.Queries) (bool, error) {
		if existing, err := q.GetGitHubPullRequest(ctx, db.GetGitHubPullRequestParams{
			WorkspaceID: ws.ID,
			RepoOwner:   owner,
			RepoName:    repo,
			PrNumber:    item.Number,
		}); err == nil {
			if existing.InstallationID > 0 {
				// Connected GitHub App webhooks remain authoritative for this PR.
				return false, nil
			}
			prevState = existing.State
		}

		upserted, err := q.UpsertLocalGitHubPullRequest(ctx, upsertParams)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil
			}
			return false, err
		}
		pr = upserted

		if pr.HeadSha != "" && (item.Mergeable != "" || item.MergeStateStatus != "" || item.ChecksRollupState != "" || len(item.CheckRuns) > 0) {
			if _, lostOwnership := applyLocalGitHubPRSnapshotTx(ctx, q, pr.ID, pr.HeadSha, item); lostOwnership {
				return false, nil
			}
		}

		if hook := localPRSyncBeforeLinkHook; hook != nil {
			hook()
		}

		// Reconcile automatic links using the exact same rules as GitHub webhooks,
		// guarded by installation_id = 0 AND pr_updated_at = pr.PrUpdatedAt so
		// stale syncs can never overwrite links written by an App webhook.
		if autoLink {
			idents := prClaimedIdentifiers(item.Title, item.Body, item.Branch)
			autoLinked, autoTouched := reconcileAutoLinks(ctx, q, ws, pr.ID, state, prAutoLinkInput{
				idents:    idents,
				permits:   func(string) bool { return true },
				ambiguous: func(string) bool { return false },
				link: func(issueID pgtype.UUID) (int64, error) {
					rows, err := q.LinkIssueToPullRequestWithOwner(ctx, db.LinkIssueToPullRequestWithOwnerParams{
						IssueID:             issueID,
						PullRequestID:       pr.ID,
						LinkedByID:          ownerUUID,
						ExpectedPrUpdatedAt: pr.PrUpdatedAt,
					})
					newLink = newLink || rows > 0
					return rows, err
				},
				unlink: func(issueID pgtype.UUID) (int64, error) {
					return q.UnlinkLocalIssueFromPullRequest(ctx, db.UnlinkLocalIssueFromPullRequestParams{
						IssueID:             issueID,
						PullRequestID:       pr.ID,
						ExpectedPrUpdatedAt: pr.PrUpdatedAt,
					})
				},
				listAuto: func() ([]pgtype.UUID, error) {
					return q.ListAutoLinkedIssueIDsForPullRequest(ctx, pr.ID)
				},
			})
			linkedIssueIDs = append(linkedIssueIDs, autoLinked...)
			for id := range autoTouched {
				touched[id] = struct{}{}
			}
		}

		if allIssueIDs, listErr := q.ListIssueIDsForPullRequest(ctx, pr.ID); listErr == nil {
			seenLinked := make(map[string]struct{}, len(linkedIssueIDs)+len(allIssueIDs))
			for _, id := range linkedIssueIDs {
				seenLinked[id] = struct{}{}
			}
			for _, id := range allIssueIDs {
				if state == "merged" && prevState != "merged" {
					touched[id] = struct{}{}
				}
				s := uuidToString(id)
				if _, ok := seenLinked[s]; !ok {
					seenLinked[s] = struct{}{}
					linkedIssueIDs = append(linkedIssueIDs, s)
				}
			}
		}
		return true, nil
	}

	if h.TxStarter != nil {
		tx, err := h.TxStarter.Begin(ctx)
		if err != nil {
			slog.WarnContext(ctx, "daemon local github pr: begin tx failed", "owner", owner, "repo", repo, "number", item.Number, "error", err)
			return false
		}
		defer tx.Rollback(ctx)
		ok, err := runSync(h.Queries.WithTx(tx))
		if err != nil {
			slog.WarnContext(ctx, "daemon local github pr: upsert failed", "owner", owner, "repo", repo, "number", item.Number, "error", err)
			return false
		}
		if !ok {
			return false
		}
		if err := tx.Commit(ctx); err != nil {
			slog.WarnContext(ctx, "daemon local github pr: commit tx failed", "owner", owner, "repo", repo, "number", item.Number, "error", err)
			return false
		}
	} else {
		ok, err := runSync(h.Queries)
		if err != nil {
			slog.WarnContext(ctx, "daemon local github pr: upsert failed", "owner", owner, "repo", repo, "number", item.Number, "error", err)
			return false
		}
		if !ok {
			return false
		}
	}

	// A routine re-sync of an open PR changes neither, so it sends no hint.
	// This runs before the re-check below: a newer sync that supersedes this
	// one finds the link and state already in place and would not hint.
	if isOpenPRState(state) && (newLink || !isOpenPRState(prevState)) {
		h.notifyLocalPRLinkers(ctx, ws.ID, pr.ID)
	}

	// Re-check ownership/version after commit before triggering post-commit
	// side effects so a superseding App webhook or newer update owns the
	// issue auto-completion and realtime broadcast.
	fresh, getErr := h.Queries.GetGitHubPullRequestByID(ctx, pr.ID)
	if getErr != nil || fresh.InstallationID > 0 || !fresh.PrUpdatedAt.Time.Equal(pr.PrUpdatedAt.Time) {
		return false
	}
	pr = fresh

	// The merge is known only from this daemon's report, so an issue it
	// completes is completed by the daemon's owner.
	completeCtx := withMemberWakeupActor(ctx, ownerUUID)
	for issueID := range touched {
		h.maybeAutoCompleteIssue(completeCtx, ws.ID, issueID, resolver)
	}
	h.publish(protocol.EventPullRequestUpdated, uuidToString(ws.ID), "system", "", map[string]any{
		"pull_request":     githubPullRequestToResponse(pr, true),
		"linked_issue_ids": linkedIssueIDs,
	})
	return true
}

// isOpenPRState matches the states ListLocalSyncedOpenGitHubPRsForOwner lists.
func isOpenPRState(state string) bool {
	return state == "open" || state == "draft"
}

// notifyLocalPRLinkers tells the daemons of everyone who linked prID that
// their local-prs list may have gained it. Best-effort: a daemon that misses
// the hint finds the PR on its fallback poll.
func (h *Handler) notifyLocalPRLinkers(ctx context.Context, workspaceID, prID pgtype.UUID) {
	if h.DaemonLocalPRs == nil {
		return
	}
	linkerIDs, err := h.Queries.ListGitHubPullRequestLinkerIDs(ctx, prID)
	if err != nil {
		slog.WarnContext(ctx, "local github pr hint: list linkers failed", "pull_request_id", uuidToString(prID), "error", err)
		return
	}
	for _, linkerID := range linkerIDs {
		h.DaemonLocalPRs.NotifyLocalPRsChanged(uuidToString(linkerID), uuidToString(workspaceID))
	}
}

func (h *Handler) writeLocalGitHubPRSnapshot(ctx context.Context, prID pgtype.UUID, headSHA string, item daemonSyncGitHubPRItem) (applied bool, lostOwnership bool) {
	if h.TxStarter == nil {
		return false, false
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return false, false
	}
	defer tx.Rollback(ctx)
	applied, lostOwnership = applyLocalGitHubPRSnapshotTx(ctx, h.Queries.WithTx(tx), prID, headSHA, item)
	if !applied {
		return false, lostOwnership
	}
	if err := tx.Commit(ctx); err != nil {
		return false, false
	}
	return true, false
}

func applyLocalGitHubPRSnapshotTx(ctx context.Context, qtx *db.Queries, prID pgtype.UUID, headSHA string, item daemonSyncGitHubPRItem) (applied bool, lostOwnership bool) {
	mergeable := pgtype.Text{}
	if v := strings.ToUpper(strings.TrimSpace(item.Mergeable)); v != "" {
		mergeable = pgtype.Text{String: v, Valid: true}
	}
	mergeState := pgtype.Text{}
	if v := strings.ToUpper(strings.TrimSpace(item.MergeStateStatus)); v != "" {
		mergeState = pgtype.Text{String: v, Valid: true}
	}
	rollup := pgtype.Text{}
	if v := strings.ToUpper(strings.TrimSpace(item.ChecksRollupState)); v != "" {
		rollup = pgtype.Text{String: v, Valid: true}
	}

	rows, err := qtx.UpdateLocalGitHubPRSnapshot(ctx, db.UpdateLocalGitHubPRSnapshotParams{
		PrID:                prID,
		HeadSha:             headSHA,
		ApiMergeable:        mergeable,
		ApiMergeStateStatus: mergeState,
		ChecksRollupState:   rollup,
		FetchedAt:           pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		return false, false
	}
	if rows == 0 {
		if current, getErr := qtx.GetGitHubPullRequestByID(ctx, prID); getErr == nil && current.InstallationID > 0 {
			return false, true
		}
		return false, false
	}
	if err := qtx.DeleteGitHubPRCheckRuns(ctx, prID); err != nil {
		return false, false
	}
	runs := item.CheckRuns
	if len(runs) > maxLocalPRCheckRuns {
		runs = runs[:maxLocalPRCheckRuns]
	}
	for idx, cr := range runs {
		name := strings.TrimSpace(cr.Name)
		if name == "" {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(cr.Status))
		if status == "" {
			status = "queued"
		}
		conc := pgtype.Text{}
		if c := strings.ToLower(strings.TrimSpace(cr.Conclusion)); c != "" {
			conc = pgtype.Text{String: c, Valid: true}
		}
		details := pgtype.Text{}
		if d := strings.TrimSpace(cr.DetailsURL); d != "" {
			details = pgtype.Text{String: d, Valid: true}
		}
		if err := qtx.InsertGitHubPRCheckRun(ctx, db.InsertGitHubPRCheckRunParams{
			PrID:            prID,
			HeadSha:         headSHA,
			Ordinal:         int32(idx),
			Name:            name,
			Status:          status,
			Conclusion:      conc,
			DetailsUrl:      details,
			IsStatusContext: cr.IsStatusContext,
		}); err != nil {
			return false, false
		}
	}
	return true, false
}

func normalizeLocalPRState(state string, draft, merged bool) string {
	s := strings.ToLower(strings.TrimSpace(state))
	if merged || s == "merged" {
		return "merged"
	}
	if s == "closed" {
		return "closed"
	}
	if draft || s == "draft" {
		return "draft"
	}
	return "open"
}

func parseGitHubPRURL(raw string) (owner, repo string, number int32, ok bool) {
	normalized, valid := normalizePullRequestURL(raw)
	if !valid {
		return "", "", 0, false
	}
	parsed, err := url.Parse(normalized)
	if err != nil || !strings.EqualFold(parsed.Hostname(), "github.com") {
		return "", "", 0, false
	}
	parts := strings.Split(strings.TrimPrefix(parsed.Path, "/"), "/")
	if len(parts) != 4 || parts[2] != "pull" {
		return "", "", 0, false
	}
	n, err := strconv.ParseInt(parts[3], 10, 32)
	if err != nil || n <= 0 {
		return "", "", 0, false
	}
	return parts[0], parts[1], int32(n), true
}

// hydrateExternalGitHubPRForLink resolves a pasted GitHub PR URL that has not
// yet been mirrored via webhooks (for example an external open-source repo
// without the GitHub App installed, #8111, or a historical PR #12381).
func (h *Handler) hydrateExternalGitHubPRForLink(ctx context.Context, workspaceID, actorUUID pgtype.UUID, rawURL string) (linkedPR, bool) {
	owner, repo, number, ok := parseGitHubPRURL(rawURL)
	if !ok {
		return linkedPR{}, false
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Prefer a connected GitHub App installation token if this workspace
	// already covers owner/repo; otherwise fetch publicly via GitHub REST API.
	var token string
	var installationID int64
	if tok, instID, err := h.issueRepositoryToken(reqCtx, uuidToString(workspaceID), owner, repo, nil); err == nil && tok != "" {
		token = tok
		installationID = instID
	}

	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", strings.TrimRight(githubAPIBase, "/"), url.PathEscape(owner), url.PathEscape(repo), number)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return linkedPR{}, false
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "multica")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return linkedPR{}, false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
		return linkedPR{}, false
	}
	var payload struct {
		Number       int32  `json:"number"`
		Title        string `json:"title"`
		State        string `json:"state"`
		Draft        bool   `json:"draft"`
		Merged       bool   `json:"merged"`
		HTMLURL      string `json:"html_url"`
		CreatedAt    string `json:"created_at"`
		UpdatedAt    string `json:"updated_at"`
		MergedAt     string `json:"merged_at"`
		ClosedAt     string `json:"closed_at"`
		Additions    int32  `json:"additions"`
		Deletions    int32  `json:"deletions"`
		ChangedFiles int32  `json:"changed_files"`
		Head         struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		} `json:"head"`
		User struct {
			Login     string `json:"login"`
			AvatarURL string `json:"avatar_url"`
		} `json:"user"`
		Base struct {
			Repo struct {
				Name  string `json:"name"`
				Owner struct {
					Login string `json:"login"`
				} `json:"owner"`
			} `json:"repo"`
		} `json:"base"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 256<<10)).Decode(&payload); err != nil || payload.Number <= 0 {
		return linkedPR{}, false
	}
	repoOwner := coalesce(payload.Base.Repo.Owner.Login, owner)
	repoName := coalesce(payload.Base.Repo.Name, repo)
	htmlURL := coalesce(payload.HTMLURL, fmt.Sprintf("https://github.com/%s/%s/pull/%d", repoOwner, repoName, payload.Number))
	state := derivePRState(payload.State, payload.Draft, payload.Merged)

	var pr db.GithubPullRequest
	if installationID > 0 {
		pr, err = h.Queries.UpsertGitHubPullRequest(ctx, db.UpsertGitHubPullRequestParams{
			WorkspaceID:         workspaceID,
			InstallationID:      installationID,
			RepoOwner:           repoOwner,
			RepoName:            repoName,
			PrNumber:            payload.Number,
			Title:               coalesce(payload.Title, fmt.Sprintf("#%d", payload.Number)),
			State:               state,
			HtmlUrl:             htmlURL,
			Branch:              ptrToText(strPtrOrNil(payload.Head.Ref)),
			AuthorLogin:         ptrToText(strPtrOrNil(payload.User.Login)),
			AuthorAvatarUrl:     ptrToText(strPtrOrNil(payload.User.AvatarURL)),
			MergedAt:            parseGHTime(payload.MergedAt),
			ClosedAt:            parseGHTime(payload.ClosedAt),
			PrCreatedAt:         parseGHTimeRequired(payload.CreatedAt),
			PrUpdatedAt:         parseGHTimeRequired(payload.UpdatedAt),
			HeadSha:             payload.Head.SHA,
			MergeableState:      pgtype.Text{},
			ClearMergeableState: pgtype.Bool{Bool: false, Valid: true},
			Additions:           payload.Additions,
			Deletions:           payload.Deletions,
			ChangedFiles:        payload.ChangedFiles,
		})
	} else {
		pr, err = h.Queries.UpsertLocalGitHubPullRequest(ctx, db.UpsertLocalGitHubPullRequestParams{
			WorkspaceID:     workspaceID,
			RepoOwner:       repoOwner,
			RepoName:        repoName,
			PrNumber:        payload.Number,
			Title:           coalesce(payload.Title, fmt.Sprintf("#%d", payload.Number)),
			State:           state,
			HtmlUrl:         htmlURL,
			Branch:          ptrToText(strPtrOrNil(payload.Head.Ref)),
			AuthorLogin:     ptrToText(strPtrOrNil(payload.User.Login)),
			AuthorAvatarUrl: ptrToText(strPtrOrNil(payload.User.AvatarURL)),
			MergedAt:        parseGHTime(payload.MergedAt),
			ClosedAt:        parseGHTime(payload.ClosedAt),
			PrCreatedAt:     parseGHTimeRequired(payload.CreatedAt),
			PrUpdatedAt:     parseGHTimeRequired(payload.UpdatedAt),
			HeadSha:         payload.Head.SHA,
			Additions:       payload.Additions,
			Deletions:       payload.Deletions,
			ChangedFiles:    payload.ChangedFiles,
			OwnerID:         actorUUID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			// Concurrent App webhook or newer row won — load existing row.
			pr, err = h.Queries.GetGitHubPullRequest(ctx, db.GetGitHubPullRequestParams{
				WorkspaceID: workspaceID,
				RepoOwner:   repoOwner,
				RepoName:    repoName,
				PrNumber:    payload.Number,
			})
		}
	}
	if err != nil {
		return linkedPR{}, false
	}
	if pr.InstallationID > 0 && isOpenPRState(state) {
		h.PRRefresh.Enqueue(pr.InstallationID, repoOwner, repoName, payload.Number)
	}
	return linkedGitHubPR(pr), true
}
