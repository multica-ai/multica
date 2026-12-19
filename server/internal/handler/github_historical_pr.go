package handler

// On-demand GitHub PR hydration for manual links. A PR created before an App
// installation has no webhook delivery to mirror it. When a member pastes the
// PR URL, fetch the current PR through a workspace-bound installation and feed
// the result through the same mirror/link pipeline as a webhook.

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

	"github.com/jackc/pgx/v5/pgtype"
)

type githubHistoricalPRAddress struct {
	Owner  string
	Repo   string
	Number int32
}

type githubHistoricalPRHTTPError struct {
	operation string
	status    int
}

func (e *githubHistoricalPRHTTPError) Error() string {
	return fmt.Sprintf("%s: github status %d", e.operation, e.status)
}

func isGitHubHistoricalPRUnavailable(err error) bool {
	var httpErr *githubHistoricalPRHTTPError
	return errors.As(err, &httpErr) && (httpErr.status == http.StatusForbidden || httpErr.status == http.StatusNotFound)
}

func parseGitHubHistoricalPRURL(raw string) (githubHistoricalPRAddress, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return githubHistoricalPRAddress{}, false
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Host, "github.com") {
		return githubHistoricalPRAddress{}, false
	}
	parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	if len(parts) != 4 || !strings.EqualFold(parts[2], "pull") && !strings.EqualFold(parts[2], "pulls") {
		return githubHistoricalPRAddress{}, false
	}
	n, err := strconv.ParseInt(parts[3], 10, 32)
	if err != nil || n <= 0 || parts[0] == "" || parts[1] == "" {
		return githubHistoricalPRAddress{}, false
	}
	return githubHistoricalPRAddress{Owner: parts[0], Repo: parts[1], Number: int32(n)}, true
}

type githubHistoricalPRResponse struct {
	Number         int32   `json:"number"`
	HTMLURL        string  `json:"html_url"`
	Title          string  `json:"title"`
	Body           string  `json:"body"`
	State          string  `json:"state"`
	Draft          bool    `json:"draft"`
	MergedAt       *string `json:"merged_at"`
	ClosedAt       *string `json:"closed_at"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
	MergeableState string  `json:"mergeable_state"`
	Additions      int32   `json:"additions"`
	Deletions      int32   `json:"deletions"`
	ChangedFiles   int32   `json:"changed_files"`
	Head           struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	User struct {
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
	} `json:"user"`
}

func githubHistoricalPRPayload(addr githubHistoricalPRAddress, body githubHistoricalPRResponse, installationID int64) ghPullRequestPayload {
	var p ghPullRequestPayload
	p.Action = "synchronize"
	p.PullRequest.Number = body.Number
	p.PullRequest.HTMLURL = body.HTMLURL
	p.PullRequest.Title = body.Title
	p.PullRequest.Body = body.Body
	p.PullRequest.State = body.State
	p.PullRequest.Draft = body.Draft
	p.PullRequest.Merged = body.MergedAt != nil && strings.TrimSpace(*body.MergedAt) != ""
	if body.MergedAt != nil {
		p.PullRequest.MergedAt = *body.MergedAt
	}
	if body.ClosedAt != nil {
		p.PullRequest.ClosedAt = *body.ClosedAt
	}
	p.PullRequest.CreatedAt = body.CreatedAt
	p.PullRequest.UpdatedAt = body.UpdatedAt
	p.PullRequest.MergeableState = body.MergeableState
	p.PullRequest.Additions = body.Additions
	p.PullRequest.Deletions = body.Deletions
	p.PullRequest.ChangedFiles = body.ChangedFiles
	p.PullRequest.Head.Ref = body.Head.Ref
	p.PullRequest.Head.SHA = body.Head.SHA
	p.PullRequest.User.Login = body.User.Login
	p.PullRequest.User.AvatarURL = body.User.AvatarURL
	p.Repository.Name = addr.Repo
	p.Repository.Owner.Login = addr.Owner
	p.Installation.ID = installationID
	return p
}

func createGitHubHistoricalPRToken(ctx context.Context, client *http.Client, installationID int64) (string, error) {
	appJWT, err := signGitHubAppJWT(time.Now())
	if err != nil {
		return "", err
	}
	if appJWT == "" {
		return "", errors.New("github App JWT credentials unavailable")
	}
	endpoint := fmt.Sprintf("%s/app/installations/%d/access_tokens", strings.TrimRight(githubAPIBase, "/"), installationID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(`{"permissions":{"metadata":"read","pull_requests":"read"}}`))
	if err != nil {
		return "", err
	}
	setGitHubAPIHeaders(req, appJWT)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, githubAPIResponseLimit))
		return "", &githubHistoricalPRHTTPError{operation: "github installation token", status: resp.StatusCode}
	}
	var payload struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, githubAPIResponseLimit)).Decode(&payload); err != nil {
		return "", err
	}
	if payload.Token == "" {
		return "", errors.New("github returned an empty installation token")
	}
	return payload.Token, nil
}

func fetchGitHubHistoricalPR(ctx context.Context, addr githubHistoricalPRAddress, installationID int64) (ghPullRequestPayload, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	token, err := createGitHubHistoricalPRToken(ctx, client, installationID)
	if err != nil {
		return ghPullRequestPayload{}, err
	}
	defer revokeGitHubInstallationToken(client, token)
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", strings.TrimRight(githubAPIBase, "/"), url.PathEscape(addr.Owner), url.PathEscape(addr.Repo), addr.Number)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ghPullRequestPayload{}, err
	}
	setGitHubAPIHeaders(req, token)
	resp, err := client.Do(req)
	if err != nil {
		return ghPullRequestPayload{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, githubAPIResponseLimit))
		return ghPullRequestPayload{}, &githubHistoricalPRHTTPError{operation: "github pull request lookup", status: resp.StatusCode}
	}
	var body githubHistoricalPRResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, githubAPIResponseLimit)).Decode(&body); err != nil {
		return ghPullRequestPayload{}, err
	}
	if body.Number == 0 {
		return ghPullRequestPayload{}, errors.New("github pull request lookup: missing number")
	}
	return githubHistoricalPRPayload(addr, body, installationID), nil
}

// hydrateGitHubHistoricalPR mirrors a PR into the workspace when a member
// links a URL that predates the installation. A 404 from a GitHub installation
// is treated as "this installation cannot see that repository" and the next
// bound installation is tried.
func (h *Handler) hydrateGitHubHistoricalPR(ctx context.Context, workspaceID pgtype.UUID, rawURL string) error {
	addr, ok := parseGitHubHistoricalPRURL(rawURL)
	if !ok {
		return nil
	}
	hydrateCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	installations, err := h.Queries.ListGitHubInstallationsByWorkspace(hydrateCtx, workspaceID)
	if err != nil {
		return err
	}
	for _, installation := range installations {
		p, err := fetchGitHubHistoricalPR(hydrateCtx, addr, installation.InstallationID)
		if err != nil {
			if !isGitHubHistoricalPRUnavailable(err) {
				slog.Warn("github: historical pull request hydration failed",
					"error", err, "installation_id", installation.InstallationID,
					"repo", addr.Owner+"/"+addr.Repo, "pr_number", addr.Number)
				return err
			}
			continue
		}
		policy := h.resolvePRLinkPolicy(hydrateCtx, installations, &p)
		h.mirrorPullRequestForWorkspaceWithOptions(hydrateCtx, workspaceID, installation.InstallationID, &p, policy, false)
		if h.PRRefresh != nil && h.PRRefresh.Enabled() {
			h.PRRefresh.Enqueue(installation.InstallationID, addr.Owner, addr.Repo, addr.Number)
		}
		return nil
	}
	return nil
}
