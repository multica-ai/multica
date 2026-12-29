package vcs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// RepositoryLister is optional. A connection that receives webhooks need not
// support browsing the repositories visible to its access token.
type RepositoryLister interface {
	ListRepositories(ctx context.Context, instanceURL, token string, page int) (RepositoryPage, error)
}

// Repository contains only the fields used by the workspace repository picker.
type Repository struct {
	ID          int64  `json:"id"`
	FullName    string `json:"full_name"`
	CloneURL    string `json:"clone_url"`
	Description string `json:"description"`
	Private     bool   `json:"private"`
	Archived    bool   `json:"archived"`
}

type RepositoryPage struct {
	Repositories     []Repository `json:"repositories"`
	NextPage         *int         `json:"next_page"`
	URLMismatchCount int          `json:"url_mismatch_count"`
}

const forgePageSize = 50

// ListRepositories uses the authenticated user's list, not an instance-wide
// search. Build every page URL from the stored instance, never from Link.
func (p forgejoProvider) ListRepositories(ctx context.Context, instanceURL, token string, page int) (RepositoryPage, error) {
	endpoint := NormalizeInstanceURL(instanceURL) + "/api/v1/user/repos"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return RepositoryPage{}, fmt.Errorf("forgejo: build repository request: %w", err)
	}
	req.URL.RawQuery = fmt.Sprintf("page=%d&limit=%d", page, forgePageSize)
	req.Header.Set("Authorization", "token "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return RepositoryPage{}, fmt.Errorf("forgejo: list repositories: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return RepositoryPage{}, ErrUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		return RepositoryPage{}, fmt.Errorf("forgejo: GET /user/repos: status %d", resp.StatusCode)
	}

	var repos []Repository
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&repos); err != nil {
		return RepositoryPage{}, fmt.Errorf("forgejo: decode repositories: %w", err)
	}
	out := RepositoryPage{Repositories: make([]Repository, 0, len(repos))}
	if forgeHasNextPage(resp.Header, page, len(repos)) {
		next := page + 1
		out.NextPage = &next
	}
	for _, repo := range repos {
		// These URLs are saved in the workspace and used by daemons. Do not
		// import credentials or point them at another host under this name.
		u, err := url.Parse(repo.CloneURL)
		if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			u.Hostname() == "" || u.Path == "" || repo.ID <= 0 || repo.FullName == "" {
			continue
		}
		if !sameRepositoryOrigin(req.URL, u) {
			out.URLMismatchCount++
			continue
		}
		out.Repositories = append(out.Repositories, repo)
	}
	return out, nil
}

func sameRepositoryOrigin(instance, clone *url.URL) bool {
	if instance.Scheme != clone.Scheme || !strings.EqualFold(instance.Hostname(), clone.Hostname()) {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return port(instance) == port(clone)
}

func forgeHasNextPage(h http.Header, page, count int) bool {
	if count == 0 {
		return false
	}
	// A provider may enforce a smaller page size than requested. Its Link
	// relations take precedence over any estimate from our requested limit.
	if link := strings.Join(h.Values("Link"), ","); link != "" {
		return strings.Contains(link, `rel="next"`)
	}
	if total, err := strconv.Atoi(h.Get("X-Total-Count")); err == nil {
		// A short page may be the provider's cap. Prefer one extra empty
		// request to dropping results by assuming prior pages held 50 rows.
		return page*count < total
	}
	return count == forgePageSize
}
