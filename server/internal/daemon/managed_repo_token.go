package daemon

import (
	"context"
	"net/url"
	"strings"
	"sync"

	"github.com/multica-ai/multica/server/internal/daemon/repocache"
)

// managedGitHubRemoteBase is the only scheme and host the repo cache sends the
// workspace GitHub App token to. Tests point it at a local Git server.
var managedGitHubRemoteBase = "https://github.com"

// managedRepoToken mints the Managed Bot GitHub App token for one checkout at
// most once, so the cache clone or fetch and the worktree identity share it.
type managedRepoToken struct {
	client      *Client
	workspaceID string

	mu      sync.Mutex
	fetched bool
	repoURL string
	resp    *GitHubRepoTokenResponse
	err     error
}

func (t *managedRepoToken) get(ctx context.Context, repoURL string) (*GitHubRepoTokenResponse, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.fetched && t.repoURL == repoURL {
		return t.resp, t.err
	}
	resp, err := t.client.IssueGitHubRepoToken(ctx, t.workspaceID, repoURL)
	t.fetched, t.repoURL, t.resp, t.err = true, repoURL, resp, err
	return resp, err
}

// failure reports the error of a mint that was attempted, if it failed.
func (t *managedRepoToken) failure() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.fetched {
		return nil
	}
	return t.err
}

// managedCacheRemoteAuth lets the repo cache authenticate its clone and fetch
// of the repository a checkout requested with the workspace GitHub App token.
// Other repositories the same sync touches, non-GitHub remotes, and
// repositories the App does not manage keep using host credentials.
func (d *Daemon) managedCacheRemoteAuth(token *managedRepoToken, workspaceID, requestedURL string) repocache.RemoteAuthFunc {
	return func(ctx context.Context, remoteURL string) (string, string, bool) {
		if !isManagedGitHubRemote(remoteURL) {
			return "", "", false
		}
		registeredURL := d.resolveWorkspaceRepoURL(workspaceID, requestedURL)
		if registeredURL == "" || d.resolveWorkspaceRepoURL(workspaceID, remoteURL) != registeredURL {
			return "", "", false
		}
		resp, err := token.get(ctx, registeredURL)
		if err != nil || resp == nil || !resp.Managed || resp.Token == "" {
			return "", "", false
		}
		return "x-access-token", resp.Token, true
	}
}

func isManagedGitHubRemote(remoteURL string) bool {
	base, err := url.Parse(managedGitHubRemoteBase)
	if err != nil {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(remoteURL))
	if err != nil || u.User != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, base.Scheme) && strings.EqualFold(u.Host, base.Host)
}
