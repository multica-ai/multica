package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// GitHub's user OAuth endpoints live on the web host, separate from its API.
var githubOAuthBase = "https://github.com"

func githubAppClientID() string     { return strings.TrimSpace(os.Getenv("GITHUB_APP_CLIENT_ID")) }
func githubAppClientSecret() string { return strings.TrimSpace(os.Getenv("GITHUB_APP_CLIENT_SECRET")) }

var (
	// errGitHubUserAuthorizationMissing means the setup redirect carried no
	// user-authorization `code`. Almost always operator-actionable: the App
	// needs "Request user authorization (OAuth) during installation" enabled.
	errGitHubUserAuthorizationMissing  = errors.New("github: setup callback carried no user authorization code")
	errGitHubInstallationNotAuthorized = errors.New("github: installing user does not control the installation")
)

const (
	githubUserInstallationsPageSize = 100
	// githubUserInstallationsMaxPages caps the walk at 2000 installations so a
	// hostile or pathological account cannot hold the callback open forever.
	githubUserInstallationsMaxPages = 20
)

// githubControlledInstallations returns the installations GitHub confirms the
// authorizing user controls; visibility through a read-only repository
// collaboration is insufficient. With an installationID it checks only that one
// and fails when control is not proven. With 0 it returns every controlled
// installation that is not in exclude, which may be none.
func githubControlledInstallations(ctx context.Context, code string, installationID int64, exclude map[int64]bool) ([]githubGrantInstallation, error) {
	clientID, clientSecret := githubAppClientID(), githubAppClientSecret()
	if clientID == "" || clientSecret == "" {
		return nil, errors.New("github: user authorization credentials are not configured")
	}
	if strings.TrimSpace(code) == "" {
		return nil, errGitHubUserAuthorizationMissing
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 15 * time.Second}
	userToken, err := exchangeGitHubUserCode(ctx, client, clientID, clientSecret, code)
	if err != nil {
		return nil, err
	}
	// The token never leaves this function and is never stored; revoking it
	// mirrors how installation tokens are handled elsewhere in this file.
	defer revokeGitHubUserToken(client, clientID, clientSecret, userToken)
	return listControlledInstallations(ctx, client, userToken, installationID, exclude)
}

// githubOwnershipErrorCode maps a verification failure to the `github_error`
// code carried back to Settings, where known codes receive specific recovery
// instructions and unknown codes fall back to a generic connection error.
func githubOwnershipErrorCode(err error) string {
	switch {
	case errors.Is(err, errGitHubInstallationNotAuthorized):
		return "installation_not_authorized"
	case errors.Is(err, errGitHubUserAuthorizationMissing):
		return "missing_authorization"
	default:
		return "verification_failed"
	}
}

// exchangeGitHubUserCode trades the setup redirect's `code` for a
// user-to-server access token. GitHub answers 200 with an `error` field for a
// bad or replayed code, so the body is checked as well as the status.
func exchangeGitHubUserCode(
	ctx context.Context,
	client *http.Client,
	clientID, clientSecret, code string,
) (string, error) {
	form := url.Values{}
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("code", code)
	endpoint := strings.TrimRight(githubOAuthBase, "/") + "/login/oauth/access_token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("exchange github user code: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, githubAPIResponseLimit))
		return "", fmt.Errorf("exchange github user code: github status %d", resp.StatusCode)
	}
	var body struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, githubAPIResponseLimit)).Decode(&body); err != nil {
		return "", fmt.Errorf("decode github user token: %w", err)
	}
	if body.Error != "" {
		return "", errors.New("github refused the user authorization code")
	}
	if body.AccessToken == "" {
		return "", errors.New("github returned an empty user access token")
	}
	return body.AccessToken, nil
}

// GitHub includes collaborator installations in this list, so finding an ID
// must be followed by account ownership or full repository administration proof.
func listControlledInstallations(
	ctx context.Context,
	client *http.Client,
	userToken string,
	installationID int64,
	exclude map[int64]bool,
) ([]githubGrantInstallation, error) {
	var controlled []githubGrantInstallation
	for page := 1; page <= githubUserInstallationsMaxPages; page++ {
		var body struct {
			Installations []struct {
				ID      int64                 `json:"id"`
				Account githubAccountIdentity `json:"account"`
			} `json:"installations"`
		}
		path := fmt.Sprintf("/user/installations?per_page=%d&page=%d", githubUserInstallationsPageSize, page)
		if err := getGitHubOwnershipJSON(ctx, client, path, userToken, &body); err != nil {
			return nil, err
		}
		for _, installation := range body.Installations {
			if installation.ID <= 0 || exclude[installation.ID] || (installationID != 0 && installation.ID != installationID) {
				continue
			}
			err := assertUserControlsInstallation(ctx, client, userToken, installation.ID, installation.Account)
			if err != nil {
				if installationID != 0 {
					return nil, err
				}
				// One unverifiable account must not hide the others.
				if !errors.Is(err, errGitHubInstallationNotAuthorized) {
					slog.Warn("github: skipped an installation that could not be verified", "err", err, "installation_id", installation.ID)
				}
				continue
			}
			controlled = append(controlled, githubGrantInstallation{
				ID: installation.ID, Login: installation.Account.Login, Type: installation.Account.Type,
			})
			if installationID != 0 || len(controlled) == githubInstallGrantMaxInstallations {
				return controlled, nil
			}
		}
		if len(body.Installations) < githubUserInstallationsPageSize {
			break
		}
	}
	if installationID != 0 {
		return nil, errGitHubInstallationNotAuthorized
	}
	return controlled, nil
}

type githubAccountIdentity struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type"`
}

func assertUserControlsInstallation(ctx context.Context, client *http.Client, userToken string, installationID int64, account githubAccountIdentity) error {
	switch account.Type {
	case "User":
		var user struct {
			ID int64 `json:"id"`
		}
		if err := getGitHubOwnershipJSON(ctx, client, "/user", userToken, &user); err != nil {
			return err
		}
		if user.ID > 0 && user.ID == account.ID {
			return nil
		}
	case "Organization":
		return assertUserAdministersInstallationRepositories(ctx, client, userToken, installationID)
	}
	return errGitHubInstallationNotAuthorized
}

func getGitHubOwnershipJSON(ctx context.Context, client *http.Client, path, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(githubAPIBase, "/")+path, nil)
	if err != nil {
		return err
	}
	setGitHubAPIHeaders(req, token)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("github ownership request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("github ownership request: status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, githubAPIResponseLimit)).Decode(out); err != nil {
		return fmt.Errorf("decode github ownership response: %w", err)
	}
	return nil
}

func assertUserAdministersInstallationRepositories(ctx context.Context, client *http.Client, userToken string, installationID int64) error {
	userRepos, err := githubOwnershipRepositoryIDs(ctx, client,
		fmt.Sprintf("/user/installations/%d/repositories", installationID), userToken, true)
	if err != nil {
		return err
	}
	token, err := createGitHubInstallationReadToken(ctx, client, installationID)
	if err != nil {
		return err
	}
	defer revokeGitHubInstallationToken(client, token.Token)
	appRepos, err := githubOwnershipRepositoryIDs(ctx, client, "/installation/repositories", token.Token, false)
	if err != nil {
		return err
	}
	if len(userRepos) != len(appRepos) {
		return errGitHubInstallationNotAuthorized
	}
	for id := range appRepos {
		if _, ok := userRepos[id]; !ok {
			return errGitHubInstallationNotAuthorized
		}
	}
	return nil
}

// A complete, nonempty repository set is required. Reject partial pages,
// missing permissions/counts, and changing pagination rather than proving
// control over only the subset a collaborator can see.
func githubOwnershipRepositoryIDs(ctx context.Context, client *http.Client, path, token string, requireAdmin bool) (map[int64]struct{}, error) {
	ids := make(map[int64]struct{})
	total := int64(-1)
	for page := 1; page <= githubUserInstallationsMaxPages; page++ {
		var body struct {
			TotalCount   *int64 `json:"total_count"`
			Repositories []struct {
				ID          int64 `json:"id"`
				Permissions struct {
					Admin bool `json:"admin"`
				} `json:"permissions"`
			} `json:"repositories"`
		}
		endpoint := fmt.Sprintf("%s?per_page=%d&page=%d", path, githubUserInstallationsPageSize, page)
		if err := getGitHubOwnershipJSON(ctx, client, endpoint, token, &body); err != nil {
			return nil, err
		}
		if body.TotalCount == nil || *body.TotalCount <= 0 || (total >= 0 && total != *body.TotalCount) {
			return nil, errGitHubInstallationNotAuthorized
		}
		total = *body.TotalCount
		for _, repo := range body.Repositories {
			if repo.ID <= 0 || (requireAdmin && !repo.Permissions.Admin) {
				return nil, errGitHubInstallationNotAuthorized
			}
			if _, duplicate := ids[repo.ID]; duplicate {
				return nil, errGitHubInstallationNotAuthorized
			}
			ids[repo.ID] = struct{}{}
		}
		if int64(len(ids)) == total {
			return ids, nil
		}
		if int64(len(ids)) > total || len(body.Repositories) == 0 {
			return nil, errGitHubInstallationNotAuthorized
		}
	}
	return nil, errGitHubInstallationNotAuthorized
}

// revokeGitHubUserToken drops the short-lived user token as soon as the
// ownership check is done, even if the caller cancelled. Revocation is best-effort.
func revokeGitHubUserToken(client *http.Client, clientID, clientSecret, token string) {
	if token == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf(
		"%s/applications/%s/token",
		strings.TrimRight(githubAPIBase, "/"),
		url.PathEscape(clientID),
	)
	payload, err := json.Marshal(map[string]string{"access_token": token})
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(clientID, clientSecret)
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, githubAPIResponseLimit))
}
