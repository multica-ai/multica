package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/integrations/ghsnapshot"
)

// ListPullRequestFiles scopes code reads to an existing issue link and a
// still-connected GitHub installation in that same workspace.
func (h *Handler) ListPullRequestFiles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	userID := requestUserID(r)
	if actor, _ := h.resolveActor(r, userID, uuidToString(issue.WorkspaceID)); actor != "member" {
		writeError(w, http.StatusForbidden, "user access required")
		return
	}
	prID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "prId"), "pull request id")
	if !ok {
		return
	}
	query := r.URL.Query()
	page, err := strconv.Atoi(query.Get("page"))
	if err != nil || page < 1 || page > ghsnapshot.MaxDiffPage || query.Get("head_sha") == "" || (page > 1 && query.Get("base_sha") == "") {
		writeError(w, http.StatusBadRequest, "invalid diff page or revision")
		return
	}
	if !h.PRRefresh.Enabled() {
		writeFeatureDisabled(w, "github_diff_not_configured", "github diff is not configured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	ws, err := h.Queries.GetWorkspace(ctx, issue.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load workspace")
		return
	}
	if !githubFeaturesEnabled(ws) {
		writeError(w, http.StatusForbidden, "github integration disabled")
		return
	}
	rows, err := h.Queries.ListPullRequestsByIssue(ctx, issue.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load pull request")
		return
	}
	var req ghsnapshot.DiffRequest
	for _, row := range rows {
		if row.ID == prID && row.WorkspaceID == issue.WorkspaceID {
			if row.HeadSha != query.Get("head_sha") {
				writeError(w, http.StatusConflict, "pull request changed")
				return
			}
			req = ghsnapshot.DiffRequest{
				InstallationID: row.InstallationID, Owner: row.RepoOwner, Repo: row.RepoName, Number: row.PrNumber,
				HeadSHA: row.HeadSha, BaseSHA: query.Get("base_sha"), Page: page,
			}
			break
		}
	}
	if req.InstallationID <= 0 {
		writeError(w, http.StatusNotFound, "linked pull request not found")
		return
	}
	installations, err := h.Queries.ListGitHubInstallationsByWorkspace(ctx, issue.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load github installation")
		return
	}
	connected := false
	for _, inst := range installations {
		if inst.InstallationID == req.InstallationID {
			connected = true
			break
		}
	}
	if !connected {
		writeError(w, http.StatusForbidden, "github installation disconnected")
		return
	}
	user, err := h.Queries.GetUser(ctx, parseUUID(userID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load viewer")
		return
	}
	if user.GithubUserID.Valid && user.GithubLogin.Valid {
		req.ViewerID, req.ViewerLogin = user.GithubUserID.Int64, user.GithubLogin.String
	}
	result, err := h.PRRefresh.PullRequestFiles(ctx, req)
	var limited *ghsnapshot.RateLimitError
	switch {
	case errors.Is(err, ghsnapshot.ErrDiffAccess):
		writeError(w, http.StatusForbidden, "repository access required")
	case errors.Is(err, ghsnapshot.ErrDiffChanged):
		writeError(w, http.StatusConflict, "pull request changed")
	case errors.As(err, &limited):
		w.Header().Set("Retry-After", strconv.Itoa(int(limited.RetryAfter.Seconds())))
		writeError(w, http.StatusTooManyRequests, "github rate limit reached")
	case err != nil:
		writeError(w, http.StatusBadGateway, "failed to load pull request files")
	default:
		writeJSON(w, http.StatusOK, result)
	}
}
