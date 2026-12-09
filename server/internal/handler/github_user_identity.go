package handler

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/qoderruntime"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	// AgentGitIdentityModeBot executes managed-repo remote operations via the
	// workspace GitHub App bot, authors commits as "<AgentName> (Multica)", and
	// attributes human triggerers via Co-authored-by trailers.
	AgentGitIdentityModeBot = "bot"
	// AgentGitIdentityModeHost preserves the legacy host-machine Git identity
	// and credentials for backward compatibility on existing workspaces.
	AgentGitIdentityModeHost = "host"

	agentGitIdentityModeKey = "agent_git_identity_mode"
	maxGitIdentityFieldLen  = 255
)

// workspaceAgentGitIdentityMode extracts the workspace's agent Git identity mode.
// Absent or unknown values default to AgentGitIdentityModeHost so existing
// workspaces upgrade without unexpected identity or credential changes.
func workspaceAgentGitIdentityMode(settings json.RawMessage) string {
	if len(settings) == 0 {
		return AgentGitIdentityModeHost
	}
	var parsed struct {
		Mode string `json:"agent_git_identity_mode"`
	}
	if err := json.Unmarshal(settings, &parsed); err != nil {
		return AgentGitIdentityModeHost
	}
	if parsed.Mode == AgentGitIdentityModeBot {
		return AgentGitIdentityModeBot
	}
	return AgentGitIdentityModeHost
}

func validateAgentGitIdentityModeSetting(incoming map[string]any) error {
	raw, exists := incoming[agentGitIdentityModeKey]
	if !exists || raw == nil {
		return nil
	}
	mode, ok := raw.(string)
	if !ok || (mode != AgentGitIdentityModeBot && mode != AgentGitIdentityModeHost) {
		return fmt.Errorf("%s must be %q or %q", agentGitIdentityModeKey, AgentGitIdentityModeBot, AgentGitIdentityModeHost)
	}
	return nil
}

// githubBotIdentity returns the display login and noreply email for the
// configured Multica GitHub App bot.
func githubBotIdentity() (botLogin, botEmail string) {
	slug := strings.TrimSpace(os.Getenv("GITHUB_APP_SLUG"))
	if slug == "" {
		slug = "multica"
	}
	botLogin = slug + "[bot]"
	appID := strings.TrimSpace(os.Getenv("GITHUB_APP_ID"))
	if appID != "" {
		if _, err := strconv.ParseInt(appID, 10, 64); err == nil {
			botEmail = fmt.Sprintf("%s+%s@users.noreply.github.com", appID, botLogin)
			return botLogin, botEmail
		}
	}
	return botLogin, "github@multica.ai"
}

func githubNoreplyEmail(userID pgtype.Int8, login pgtype.Text) *string {
	if !userID.Valid || userID.Int64 <= 0 || !login.Valid {
		return nil
	}
	trimmed := strings.TrimSpace(login.String)
	if trimmed == "" {
		return nil
	}
	v := fmt.Sprintf("%d+%s@users.noreply.github.com", userID.Int64, trimmed)
	return &v
}

// effectiveUserGitIdentity returns the user's confirmed Git co-author name and
// email. It never falls back to the Multica login email so private or mismatched
// login emails are never written into Git commits.
func effectiveUserGitIdentity(displayName string, ghUserID pgtype.Int8, ghLogin, gitName, gitEmail pgtype.Text) (name, email string) {
	if gitEmail.Valid && strings.TrimSpace(gitEmail.String) != "" {
		email = strings.TrimSpace(gitEmail.String)
	} else if noreply := githubNoreplyEmail(ghUserID, ghLogin); noreply != nil {
		email = *noreply
	}
	if email == "" {
		return "", ""
	}
	if gitName.Valid && strings.TrimSpace(gitName.String) != "" {
		name = strings.TrimSpace(gitName.String)
	} else {
		name = strings.TrimSpace(displayName)
	}
	if name == "" && ghLogin.Valid {
		name = strings.TrimSpace(ghLogin.String)
	}
	return name, email
}

func validateGitIdentityName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if utf8.RuneCountInString(trimmed) > maxGitIdentityFieldLen {
		return "", fmt.Errorf("git_name exceeds %d characters", maxGitIdentityFieldLen)
	}
	if strings.ContainsAny(trimmed, "\r\n\x00<>") {
		return "", errors.New("git_name contains disallowed characters")
	}
	return trimmed, nil
}

func validateGitIdentityEmail(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if utf8.RuneCountInString(trimmed) > maxGitIdentityFieldLen {
		return "", fmt.Errorf("git_email exceeds %d characters", maxGitIdentityFieldLen)
	}
	if strings.ContainsAny(trimmed, "\r\n\x00<> \t") {
		return "", errors.New("invalid git_email")
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr == nil || addr.Address != trimmed || !strings.Contains(trimmed, "@") {
		return "", errors.New("invalid git_email")
	}
	return trimmed, nil
}

func isGitHubUserIdentityOAuthConfigured() bool {
	return githubAppClientID() != "" && githubAppClientSecret() != "" && githubWebhookSecret() != ""
}

const githubUserIdentityStatePrefix = "user:"

// signGitHubUserIdentityState binds a user ID to a personal GitHub OAuth flow
// using the existing App callback route (/api/github/setup). The "user:" prefix
// keeps it disjoint from workspace installation states.
func signGitHubUserIdentityState(userID string, desktop bool) (string, error) {
	secret := githubWebhookSecret()
	if secret == "" {
		return "", errors.New("github integration is not configured")
	}
	nonceBytes := make([]byte, 12)
	if _, err := rand.Read(nonceBytes); err != nil {
		return "", err
	}
	nonce := strconv.FormatInt(time.Now().Unix(), 10) + "-" + hex.EncodeToString(nonceBytes)
	if desktop {
		nonce = "desktop-" + nonce
	}
	payload := githubUserIdentityStatePrefix + userID + "." + nonce
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil)), nil
}

func verifyGitHubUserIdentityState(token string) (userID, connectionID string, desktop bool, ok bool) {
	secret := githubWebhookSecret()
	if secret == "" || !strings.HasPrefix(token, githubUserIdentityStatePrefix) {
		return "", "", false, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", "", false, false
	}
	payload := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	if !hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(parts[2])) {
		return "", "", false, false
	}
	connectionID = parts[1]
	desktop = strings.HasPrefix(connectionID, "desktop-")
	timestamp, _, found := strings.Cut(strings.TrimPrefix(connectionID, "desktop-"), "-")
	issuedAt, err := strconv.ParseInt(timestamp, 10, 64)
	if !found || err != nil {
		return "", "", false, false
	}
	age := time.Since(time.Unix(issuedAt, 0))
	if age > 15*time.Minute || age < -time.Minute {
		return "", "", false, false
	}
	userID = strings.TrimPrefix(parts[0], githubUserIdentityStatePrefix)
	if userID == "" {
		return "", "", false, false
	}
	return userID, connectionID, desktop, true
}

func profileGitIdentitySettingsURL(frontend string) string {
	return strings.TrimRight(frontend, "/") + "/settings?tab=profile&section=git-identity"
}

// MyGitHubConnect (GET /api/me/github/connect) returns the GitHub OAuth URL
// for linking the caller's personal GitHub identity (login + noreply email).
// Uses the existing GitHub App callback URL so operators do not need to add a
// second OAuth callback URL to their GitHub App configuration.
func (h *Handler) MyGitHubConnect(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	if !isGitHubUserIdentityOAuthConfigured() {
		writeJSON(w, http.StatusOK, GitHubConnectResponse{Configured: false})
		return
	}
	state, err := signGitHubUserIdentityState(userID, r.URL.Query().Get("desktop") == "1")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to sign state")
		return
	}
	authURL := fmt.Sprintf(
		"%s/login/oauth/authorize?client_id=%s&state=%s",
		strings.TrimRight(githubOAuthBase, "/"),
		url.QueryEscape(githubAppClientID()),
		url.QueryEscape(state),
	)
	parts := strings.Split(state, ".")
	writeJSON(w, http.StatusOK, GitHubConnectResponse{
		URL:          authURL,
		Configured:   true,
		ConnectionID: parts[1],
	})
}

// DisconnectMyGitHub (DELETE /api/me/github) unlinks the caller's personal
// GitHub login and noreply email while preserving any explicit manual git_name
// or git_email override.
func (h *Handler) DisconnectMyGitHub(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	updated, err := h.Queries.ClearUserGitHubIdentity(r.Context(), parseUUID(userID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to disconnect GitHub identity")
		return
	}
	writeJSON(w, http.StatusOK, h.userToResponse(updated))
}

// handleGitHubUserIdentityCallback completes personal GitHub identity linking
// when /api/github/setup receives a signed "user:..." state. The temporary
// user OAuth token is only used to read GET /user and is revoked immediately.
func (h *Handler) handleGitHubUserIdentityCallback(w http.ResponseWriter, r *http.Request, frontend, userID, code string) {
	targetURL := profileGitIdentitySettingsURL(frontend)
	if strings.TrimSpace(code) == "" {
		http.Redirect(w, r, targetURL+"&github_error=missing_authorization", http.StatusFound)
		return
	}
	uUUID, err := parseStrictUUID(userID)
	if err != nil {
		http.Redirect(w, r, targetURL+"&github_error=invalid_state", http.StatusFound)
		return
	}
	clientID, clientSecret := githubAppClientID(), githubAppClientSecret()
	if clientID == "" || clientSecret == "" {
		http.Redirect(w, r, targetURL+"&github_error=verification_failed", http.StatusFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 15 * time.Second}
	userToken, err := exchangeGitHubUserCode(ctx, client, clientID, clientSecret, code)
	if err != nil {
		slog.WarnContext(r.Context(), "github user identity: code exchange failed", "error", err)
		http.Redirect(w, r, targetURL+"&github_error=verification_failed", http.StatusFound)
		return
	}
	defer revokeGitHubUserToken(client, clientID, clientSecret, userToken)

	var ghUser struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	if err := getGitHubOwnershipJSON(ctx, client, userToken, strings.TrimRight(githubAPIBase, "/")+"/user", &ghUser); err != nil || ghUser.ID <= 0 || strings.TrimSpace(ghUser.Login) == "" {
		slog.WarnContext(r.Context(), "github user identity: fetch /user failed", "error", err)
		http.Redirect(w, r, targetURL+"&github_error=verification_failed", http.StatusFound)
		return
	}
	if _, err := h.Queries.UpdateUserGitHubIdentity(r.Context(), db.UpdateUserGitHubIdentityParams{
		ID:           uUUID,
		GithubUserID: pgtype.Int8{Int64: ghUser.ID, Valid: true},
		GithubLogin:  pgtype.Text{String: strings.TrimSpace(ghUser.Login), Valid: true},
	}); err != nil {
		slog.WarnContext(r.Context(), "github user identity: persist failed", "user_id", userID, "error", err)
		http.Redirect(w, r, targetURL+"&github_error=persist_failed", http.StatusFound)
		return
	}
	http.Redirect(w, r, targetURL+"&github_linked=1", http.StatusFound)
}

type daemonGitHubRepoTokenRequest struct {
	RepoURL string `json:"repo_url"`
}

type daemonGitHubRepoTokenResponse struct {
	Managed            bool   `json:"managed"`
	PermissionsMissing bool   `json:"permissions_missing,omitempty"`
	Token              string `json:"token,omitempty"`
	BotLogin           string `json:"bot_login,omitempty"`
	BotEmail           string `json:"bot_email,omitempty"`
	Owner              string `json:"owner,omitempty"`
	Repo               string `json:"repo,omitempty"`
}

// parseGitHubOwnerRepo parses a GitHub HTTPS or SSH remote URL into lowercase
// owner and repository names. Non-GitHub hosts return ok=false.
func parseGitHubOwnerRepo(rawURL string) (owner, repo string, ok bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", "", false
	}
	var pathPart string
	if strings.HasPrefix(trimmed, "git@github.com:") {
		pathPart = strings.TrimPrefix(trimmed, "git@github.com:")
	} else {
		parsed, err := url.Parse(trimmed)
		if err != nil {
			return "", "", false
		}
		if !strings.EqualFold(parsed.Hostname(), "github.com") {
			return "", "", false
		}
		pathPart = strings.TrimPrefix(parsed.Path, "/")
	}
	pathPart = strings.TrimSuffix(strings.TrimSuffix(pathPart, "/"), ".git")
	segments := strings.Split(pathPart, "/")
	if len(segments) != 2 || segments[0] == "" || segments[1] == "" {
		return "", "", false
	}
	if strings.ContainsAny(segments[0]+segments[1], " \t\r\n@:") {
		return "", "", false
	}
	return strings.ToLower(segments[0]), strings.ToLower(segments[1]), true
}

// IssueDaemonGitHubRepoToken (POST /api/daemon/workspaces/{workspaceId}/github/repo-token)
// mints a short-lived single-repository GitHub App installation token for a
// daemon executing a task in a workspace with Managed Bot Git identity enabled.
func (h *Handler) IssueDaemonGitHubRepoToken(w http.ResponseWriter, r *http.Request) {
	workspaceID := strings.TrimSpace(chi.URLParam(r, "workspaceId"))
	if !h.requireDaemonWorkspaceAccess(w, r, workspaceID) {
		return
	}
	if !h.daemonCredentialSeesWorkspaceConfig(r, workspaceID) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var req daemonGitHubRepoTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ws, err := h.Queries.GetWorkspace(r.Context(), parseUUID(workspaceID))
	if err != nil {
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}
	if !githubFeaturesEnabled(ws) || workspaceAgentGitIdentityMode(ws.Settings) != AgentGitIdentityModeBot {
		writeJSON(w, http.StatusOK, daemonGitHubRepoTokenResponse{Managed: false})
		return
	}
	owner, repo, ok := parseGitHubOwnerRepo(req.RepoURL)
	if !ok {
		writeJSON(w, http.StatusOK, daemonGitHubRepoTokenResponse{Managed: false})
		return
	}
	token, _, err := h.issueQoderRepositoryToken(r.Context(), workspaceID, owner, repo)
	if err != nil {
		if errors.Is(err, qoderruntime.ErrGitHubAppNotCovered) {
			writeJSON(w, http.StatusOK, daemonGitHubRepoTokenResponse{Managed: false})
			return
		}
		if errors.Is(err, qoderruntime.ErrGitHubAppPermissions) {
			writeJSON(w, http.StatusOK, daemonGitHubRepoTokenResponse{Managed: false, PermissionsMissing: true})
			return
		}
		slog.WarnContext(r.Context(), "daemon github repo token failed", "workspace_id", workspaceID, "owner", owner, "repo", repo, "error", err)
		writeError(w, http.StatusBadGateway, "failed to mint GitHub repository token")
		return
	}
	botLogin, botEmail := githubBotIdentity()
	writeJSON(w, http.StatusOK, daemonGitHubRepoTokenResponse{
		Managed:  true,
		Token:    token,
		BotLogin: botLogin,
		BotEmail: botEmail,
		Owner:    owner,
		Repo:     repo,
	})
}
