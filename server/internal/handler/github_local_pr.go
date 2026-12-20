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
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	maxDaemonSyncPRBatch    = 50
	maxDaemonLocalPRsResult = 50
	maxLocalPRCheckRuns     = 200
)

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
	IssueID           string                       `json:"issue_id,omitempty"`
	LinkedByID        string                       `json:"linked_by_id,omitempty"`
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

// ListDaemonLocalGitHubPRs (GET /api/daemon/workspaces/{workspaceId}/github/local-prs)
// returns open/draft local-gh-synced GitHub PRs (installation_id = 0) linked
// to issues in this workspace that the calling daemon is authorized to poll
// with its host's local `gh` CLI (either belonging to a workspace-configured
// repository or linked by the daemon's owner).
func (h *Handler) ListDaemonLocalGitHubPRs(w http.ResponseWriter, r *http.Request) {
	workspaceID := strings.TrimSpace(chi.URLParam(r, "workspaceId"))
	if !h.requireDaemonWorkspaceAccess(w, r, workspaceID) {
		return
	}
	if !h.daemonCredentialSeesWorkspaceConfig(r, workspaceID) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	wsUUID, err := parseStrictUUID(workspaceID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid workspace id")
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

	rows, err := h.Queries.ListLocalSyncedOpenGitHubPRs(r.Context(), db.ListLocalSyncedOpenGitHubPRsParams{
		WorkspaceID: wsUUID,
		Limit:       maxDaemonLocalPRsResult,
	})
	if err != nil {
		slog.WarnContext(r.Context(), "daemon local github prs: query failed", "workspace_id", workspaceID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to list local pull requests")
		return
	}

	callerUserID := strings.TrimSpace(requestUserID(r))
	allowedRepos := workspaceGitHubRepoSet(ws.Repos)

	out := make([]daemonLocalGitHubPRItem, 0, len(rows))
	for _, row := range rows {
		repoKey := strings.ToLower(row.RepoOwner + "/" + row.RepoName)
		authorized := allowedRepos[repoKey]
		if !authorized && callerUserID != "" {
			for _, id := range row.LinkedByIds {
				if strings.EqualFold(uuidToString(id), callerUserID) {
					authorized = true
					break
				}
			}
		}
		if !authorized {
			continue
		}
		out = append(out, daemonLocalGitHubPRItem{
			RepoOwner: row.RepoOwner,
			RepoName:  row.RepoName,
			Number:    row.PrNumber,
			HeadSHA:   row.HeadSha,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"pull_requests": out})
}

func workspaceGitHubRepoSet(rawRepos json.RawMessage) map[string]bool {
	out := make(map[string]bool)
	if len(rawRepos) == 0 {
		return out
	}
	var repos []struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(rawRepos, &repos); err != nil {
		return out
	}
	for _, repo := range repos {
		if owner, name, ok := parseGitHubOwnerRepo(repo.URL); ok {
			out[owner+"/"+name] = true
		}
	}
	return out
}

// SyncDaemonGitHubPRs (POST /api/daemon/workspaces/{workspaceId}/github/sync-prs)
// ingests pull request metadata and CI/mergeability snapshots observed by a
// local daemon via `gh` CLI for repositories not backed by a GitHub App
// installation (#8111). Existing GitHub App-managed PRs (installation_id > 0)
// are never overwritten so webhooks remain authoritative.
func (h *Handler) SyncDaemonGitHubPRs(w http.ResponseWriter, r *http.Request) {
	workspaceID := strings.TrimSpace(chi.URLParam(r, "workspaceId"))
	if !h.requireDaemonWorkspaceAccess(w, r, workspaceID) {
		return
	}
	if !h.daemonCredentialSeesWorkspaceConfig(r, workspaceID) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	wsUUID, err := parseStrictUUID(workspaceID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid workspace id")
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

	callerUserID := strings.TrimSpace(requestUserID(r))
	autoLink, _ := autoLinkPRsEnabledForWorkspace(ws)
	resolver := issuestatus.NewResolver(wsUUID)
	synced := 0

	for _, item := range req.PullRequests {
		if h.syncOneDaemonLocalGitHubPR(r.Context(), ws, callerUserID, autoLink, resolver, item) {
			synced++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"synced": synced})
}

func (h *Handler) syncOneDaemonLocalGitHubPR(
	ctx context.Context,
	ws db.Workspace,
	callerUserID string,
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

	prevState := ""
	if existing, err := h.Queries.GetGitHubPullRequest(ctx, db.GetGitHubPullRequestParams{
		WorkspaceID: ws.ID,
		RepoOwner:   owner,
		RepoName:    repo,
		PrNumber:    item.Number,
	}); err == nil {
		if existing.InstallationID > 0 {
			// Connected GitHub App webhooks remain authoritative for this PR.
			return false
		}
		prevState = existing.State
	}

	state := normalizeLocalPRState(item.State, item.Draft, item.Merged)
	pr, err := h.Queries.UpsertGitHubPullRequest(ctx, db.UpsertGitHubPullRequestParams{
		WorkspaceID:         ws.ID,
		InstallationID:      0,
		RepoOwner:           owner,
		RepoName:            repo,
		PrNumber:            item.Number,
		Title:               coalesce(item.Title, fmt.Sprintf("#%d", item.Number)),
		State:               state,
		HtmlUrl:             htmlURL,
		Branch:              ptrToText(strPtrOrNil(item.Branch)),
		AuthorLogin:         ptrToText(strPtrOrNil(item.AuthorLogin)),
		AuthorAvatarUrl:     ptrToText(strPtrOrNil(item.AuthorAvatarURL)),
		MergedAt:            parseGHTime(item.MergedAt),
		ClosedAt:            parseGHTime(item.ClosedAt),
		PrCreatedAt:         parseGHTimeRequired(item.CreatedAt),
		PrUpdatedAt:         parseGHTimeRequired(item.UpdatedAt),
		HeadSha:             strings.TrimSpace(item.HeadSHA),
		MergeableState:      pgtype.Text{},
		ClearMergeableState: pgtype.Bool{Bool: false, Valid: true},
		Additions:           item.Additions,
		Deletions:           item.Deletions,
		ChangedFiles:        item.ChangedFiles,
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.WarnContext(ctx, "daemon local github pr: upsert failed", "owner", owner, "repo", repo, "number", item.Number, "error", err)
		}
		return false
	}

	// Persist CI and mergeability snapshot atomically when available.
	if pr.HeadSha != "" && (item.Mergeable != "" || item.MergeStateStatus != "" || item.ChecksRollupState != "" || len(item.CheckRuns) > 0) {
		h.writeLocalGitHubPRSnapshot(ctx, pr.ID, pr.HeadSha, item)
	}

	touched := map[pgtype.UUID]struct{}{}
	linkedIssueIDs := make([]string, 0)

	if autoLink {
		idents := prClaimedIdentifiers(item.Title, item.Body, item.Branch)
		if len(idents) > 0 {
			autoLinked, autoTouched := h.reconcileAutoLinks(ctx, ws, pr.ID, state, prAutoLinkInput{
				idents:    idents,
				permits:   func(string) bool { return true },
				ambiguous: func(string) bool { return false },
				link: func(issueID pgtype.UUID) (int64, error) {
					return h.Queries.LinkIssueToPullRequest(ctx, db.LinkIssueToPullRequestParams{IssueID: issueID, PullRequestID: pr.ID})
				},
				unlink: func(issueID pgtype.UUID) (int64, error) {
					return h.Queries.UnlinkIssueFromPullRequest(ctx, db.UnlinkIssueFromPullRequestParams{IssueID: issueID, PullRequestID: pr.ID})
				},
				listAuto: func() ([]pgtype.UUID, error) {
					return h.Queries.ListAutoLinkedIssueIDsForPullRequest(ctx, pr.ID)
				},
			})
			linkedIssueIDs = append(linkedIssueIDs, autoLinked...)
			for id := range autoTouched {
				touched[id] = struct{}{}
			}
		}
	}

	// Explicit issue link from an active task (`gh pr create` inside an issue run).
	if rawIssueID := strings.TrimSpace(item.IssueID); rawIssueID != "" {
		if issueUUID, parseErr := util.ParseUUID(rawIssueID); parseErr == nil {
			if issue, getErr := h.Queries.GetIssue(ctx, issueUUID); getErr == nil && issue.WorkspaceID == ws.ID {
				excluded, exErr := h.Queries.IsPullRequestExcludedFromIssue(ctx, db.IsPullRequestExcludedFromIssueParams{
					IssueID:       issue.ID,
					PullRequestID: pr.ID,
				})
				if exErr == nil && !excluded {
					linkedByUUID := pgtype.UUID{}
					if parsed, uErr := util.ParseUUID(coalesce(item.LinkedByID, callerUserID)); uErr == nil {
						linkedByUUID = parsed
					}
					if rows, linkErr := h.Queries.LinkIssueToPullRequestManually(ctx, db.LinkIssueToPullRequestManuallyParams{
						IssueID:       issue.ID,
						PullRequestID: pr.ID,
						LinkedByID:    linkedByUUID,
					}); linkErr == nil {
						linkedIssueIDs = append(linkedIssueIDs, uuidToString(issue.ID))
						if rows > 0 {
							touched[issue.ID] = struct{}{}
						}
					}
				}
			}
		}
	}

	if state == "merged" && prevState != "merged" {
		if issueIDs, listErr := h.Queries.ListIssueIDsForPullRequest(ctx, pr.ID); listErr == nil {
			for _, id := range issueIDs {
				touched[id] = struct{}{}
			}
		}
	}
	for issueID := range touched {
		h.maybeAutoCompleteIssue(ctx, ws.ID, issueID, resolver)
	}

	// Reload to broadcast with fresh snapshot fields.
	if fresh, getErr := h.Queries.GetGitHubPullRequestByID(ctx, pr.ID); getErr == nil {
		pr = fresh
	}
	h.publish(protocol.EventPullRequestUpdated, uuidToString(ws.ID), "system", "", map[string]any{
		"pull_request":     githubPullRequestToResponse(pr, true),
		"linked_issue_ids": linkedIssueIDs,
	})
	return true
}

func (h *Handler) writeLocalGitHubPRSnapshot(ctx context.Context, prID pgtype.UUID, headSHA string, item daemonSyncGitHubPRItem) {
	if h.TxStarter == nil {
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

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

	rows, err := qtx.UpdateGitHubPRSnapshot(ctx, db.UpdateGitHubPRSnapshotParams{
		PrID:                prID,
		HeadSha:             headSHA,
		ApiMergeable:        mergeable,
		ApiMergeStateStatus: mergeState,
		ChecksRollupState:   rollup,
		FetchedAt:           pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil || rows == 0 {
		return
	}
	if err := qtx.DeleteGitHubPRCheckRuns(ctx, prID); err != nil {
		return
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
			status = "completed"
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
			return
		}
	}
	_ = tx.Commit(ctx)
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
func (h *Handler) hydrateExternalGitHubPRForLink(ctx context.Context, workspaceID pgtype.UUID, rawURL string) (linkedPR, bool) {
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

	pr, err := h.Queries.UpsertGitHubPullRequest(ctx, db.UpsertGitHubPullRequestParams{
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
	if err != nil {
		return linkedPR{}, false
	}
	if installationID > 0 && (state == "open" || state == "draft") {
		h.PRRefresh.Enqueue(installationID, repoOwner, repoName, payload.Number)
	}
	return linkedPR{
		ID:        pr.ID,
		Provider:  "github",
		Number:    pr.PrNumber,
		RepoOwner: pr.RepoOwner,
		RepoName:  pr.RepoName,
		URL:       pr.HtmlUrl,
		github:    true,
	}, true
}
