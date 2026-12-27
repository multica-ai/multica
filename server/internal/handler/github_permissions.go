package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	githubInstallOAuthStatePrefix  = "install-oauth:"
	githubBindExistingStatePrefix  = "bind-existing:"
	githubBindPickProofStatePrefix = "bind-pick:"
)

func signGitHubBindExistingState(workspaceID string, desktop bool) (string, string, error) {
	wsState, err := signGitHubState(workspaceID, desktop)
	if err != nil {
		return "", "", err
	}
	parts := strings.Split(wsState, ".")
	if len(parts) < 3 {
		return "", "", errors.New("invalid signed workspace state")
	}
	connectionID := parts[1]
	payload := fmt.Sprintf("%s%s.%s", githubBindExistingStatePrefix, workspaceID, connectionID)
	mac := hmac.New(sha256.New, []byte(githubWebhookSecret()))
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil)), connectionID, nil
}

func verifyGitHubBindExistingState(token string) (workspaceID, connectionID string, ok bool) {
	secret := githubWebhookSecret()
	if secret == "" || !strings.HasPrefix(token, githubBindExistingStatePrefix) {
		return "", "", false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", "", false
	}
	payload := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	if !hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(parts[2])) {
		return "", "", false
	}
	workspaceID = strings.TrimPrefix(parts[0], githubBindExistingStatePrefix)
	connectionID = parts[1]
	if workspaceID == "" || connectionID == "" {
		return "", "", false
	}
	timestamp, _, found := strings.Cut(strings.TrimPrefix(connectionID, "desktop-"), "-")
	issuedAt, err := strconv.ParseInt(timestamp, 10, 64)
	if !found || err != nil {
		return "", "", false
	}
	age := time.Since(time.Unix(issuedAt, 0))
	if age > 15*time.Minute || age < -time.Minute {
		return "", "", false
	}
	return workspaceID, connectionID, true
}

func signGitHubBindPickProof(workspaceID string, installationID int64, connectionID string, now time.Time) (string, error) {
	secret := githubWebhookSecret()
	if secret == "" || workspaceID == "" || installationID <= 0 || connectionID == "" || strings.Contains(connectionID, ".") {
		return "", errors.New("invalid bind pick proof inputs")
	}
	exp := now.Add(10 * time.Minute).Unix()
	payload := fmt.Sprintf("%s%s.%d.%s.%d", githubBindPickProofStatePrefix, workspaceID, installationID, connectionID, exp)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil)), nil
}

func verifyGitHubBindPickProof(token string, now time.Time) (workspaceID string, installationID int64, connectionID string, ok bool) {
	secret := githubWebhookSecret()
	if secret == "" || !strings.HasPrefix(token, githubBindPickProofStatePrefix) {
		return "", 0, "", false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 5 {
		return "", 0, "", false
	}
	payload := strings.Join(parts[:4], ".")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	if !hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(parts[4])) {
		return "", 0, "", false
	}
	workspaceID = strings.TrimPrefix(parts[0], githubBindPickProofStatePrefix)
	instID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || instID <= 0 || workspaceID == "" {
		return "", 0, "", false
	}
	connectionID = parts[2]
	exp, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || now.Unix() > exp || exp-now.Unix() > int64((15*time.Minute).Seconds()) {
		return "", 0, "", false
	}
	return workspaceID, instID, connectionID, true
}

// handleGitHubBindExistingCallback completes the pre-installed GitHub App
// connect flow (#6280, #12695) using GitHub User OAuth so it works even when
// GitHub's install/configure page never redirects back to /api/github/setup.
func (h *Handler) handleGitHubBindExistingCallback(w http.ResponseWriter, r *http.Request, frontend, workspaceID, connectionID, code string) {
	settingsURL := githubSettingsURL(frontend)
	wsUUID, err := parseStrictUUID(workspaceID)
	if err != nil {
		http.Redirect(w, r, settingsURL+"&github_error=bad_workspace", http.StatusFound)
		return
	}
	workspace, err := h.Queries.GetWorkspace(r.Context(), wsUUID)
	if err != nil {
		http.Redirect(w, r, settingsURL+"&github_error=bad_workspace", http.StatusFound)
		return
	}
	settingsURL = strings.TrimRight(frontend, "/") + "/" + url.PathEscape(workspace.Slug) + "/settings?tab=code"
	if strings.TrimSpace(code) == "" {
		http.Redirect(w, r, settingsURL+"&github_error=missing_authorization", http.StatusFound)
		return
	}
	clientID, clientSecret := githubAppClientID(), githubAppClientSecret()
	if clientID == "" || clientSecret == "" {
		http.Redirect(w, r, settingsURL+"&github_error=verification_failed", http.StatusFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 15 * time.Second}
	userToken, err := exchangeGitHubUserCode(ctx, client, clientID, clientSecret, code)
	if err != nil {
		slog.WarnContext(r.Context(), "github bind existing: code exchange failed", "error", err)
		http.Redirect(w, r, settingsURL+"&github_error=verification_failed", http.StatusFound)
		return
	}
	defer revokeGitHubUserToken(client, clientID, clientSecret, userToken)

	manageable, err := listUserManageableInstallations(ctx, client, userToken)
	if err != nil {
		slog.WarnContext(r.Context(), "github bind existing: list manageable installations failed", "error", err)
		http.Redirect(w, r, settingsURL+"&github_error=verification_failed", http.StatusFound)
		return
	}
	existingRows, err := h.Queries.ListGitHubInstallationsByWorkspace(r.Context(), wsUUID)
	if err != nil {
		http.Redirect(w, r, settingsURL+"&github_error=verification_failed", http.StatusFound)
		return
	}
	alreadyBound := make(map[int64]struct{}, len(existingRows))
	for _, row := range existingRows {
		alreadyBound[row.InstallationID] = struct{}{}
	}
	var unbound []githubManageableInstallation
	for _, m := range manageable {
		if _, ok := alreadyBound[m.InstallationID]; !ok {
			unbound = append(unbound, m)
		}
	}

	if len(unbound) == 0 {
		// Nothing new to bind: if the workspace already has an installation,
		// return cleanly; otherwise send the user straight to GitHub's install
		// page so they can install the App without hitting a dead end.
		if len(existingRows) > 0 {
			h.finishGitHubBindRedirect(w, r, settingsURL, connectionID, existingRows[0])
			return
		}
		if slug := effectiveGitHubAppSlug(r.Context()); slug != "" {
			if installState, signErr := signGitHubStateWithConnectionID(workspaceID, connectionID); signErr == nil {
				installURL := fmt.Sprintf("https://github.com/apps/%s/installations/new?state=%s", url.PathEscape(slug), url.QueryEscape(installState))
				http.Redirect(w, r, installURL, http.StatusFound)
				return
			}
		}
		http.Redirect(w, r, settingsURL+"&github_error=installation_not_authorized", http.StatusFound)
		return
	}

	if len(unbound) == 1 {
		inst, ok := h.persistVerifiedGitHubInstallation(w, r, settingsURL, wsUUID, workspaceID, unbound[0].InstallationID, unbound[0].AccountLogin, unbound[0].AccountType, unbound[0].AvatarURL)
		if !ok {
			return
		}
		h.publish(protocol.EventGitHubInstallationCreated, workspaceID, "system", "", map[string]any{
			"installation":  githubInstallationToBroadcast(inst),
			"connection_id": connectionID,
		})
		h.finishGitHubBindRedirect(w, r, settingsURL, connectionID, inst)
		return
	}

	// Multiple unbound installations controlled by this user: render a minimal
	// picker backed by short-lived HMAC-signed proofs so the user explicitly
	// chooses which organization/account to bind to this workspace.
	var listItems strings.Builder
	now := time.Now()
	for _, cand := range unbound {
		proof, signErr := signGitHubBindPickProof(workspaceID, cand.InstallationID, connectionID, now)
		if signErr != nil {
			continue
		}
		label := coalesce(cand.AccountLogin, fmt.Sprintf("Installation %d", cand.InstallationID))
		fmt.Fprintf(&listItems,
			`<form method="POST" action="/api/github/setup/bind" style="margin:8px 0"><input type="hidden" name="proof" value="%s"><button type="submit" style="padding:8px 14px;font-size:14px;cursor:pointer">%s (%s)</button></form>`,
			html.EscapeString(proof),
			html.EscapeString(label),
			html.EscapeString(coalesce(cand.AccountType, "Account")),
		)
	}
	var installAnother string
	if slug := effectiveGitHubAppSlug(r.Context()); slug != "" {
		if installState, signErr := signGitHubStateWithConnectionID(workspaceID, connectionID); signErr == nil {
			installURL := fmt.Sprintf("https://github.com/apps/%s/installations/new?state=%s", url.PathEscape(slug), url.QueryEscape(installState))
			installAnother = fmt.Sprintf(`<p style="margin-top:20px"><a href="%s">Install on another account or organization</a></p>`, html.EscapeString(installURL))
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="en"><meta charset="utf-8"><title>Select GitHub installation</title><body style="font-family:system-ui,sans-serif;max-width:480px;margin:48px auto;padding:0 16px"><h2>Select a GitHub account or organization</h2><p>Choose which existing GitHub App installation to connect to <strong>%s</strong>:</p>%s%s</body></html>`,
		html.EscapeString(workspace.Name),
		listItems.String(),
		installAnother,
	)
}

// GitHubBindExistingConfirm (POST /api/github/setup/bind) completes binding a
// user-selected pre-installed GitHub App installation verified via a 10-minute
// HMAC-signed proof token minted during the OAuth callback.
func (h *Handler) GitHubBindExistingConfirm(w http.ResponseWriter, r *http.Request) {
	frontend := strings.TrimSpace(os.Getenv("FRONTEND_ORIGIN"))
	if frontend == "" {
		frontend = "http://localhost:3000"
	}
	settingsURL := githubSettingsURL(frontend)
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, settingsURL+"&github_error=invalid_state", http.StatusFound)
		return
	}
	workspaceID, installationID, connectionID, ok := verifyGitHubBindPickProof(strings.TrimSpace(r.FormValue("proof")), time.Now())
	if !ok {
		http.Redirect(w, r, settingsURL+"&github_error=invalid_state", http.StatusFound)
		return
	}
	wsUUID, err := parseStrictUUID(workspaceID)
	if err != nil {
		http.Redirect(w, r, settingsURL+"&github_error=bad_workspace", http.StatusFound)
		return
	}
	workspace, err := h.Queries.GetWorkspace(r.Context(), wsUUID)
	if err != nil {
		http.Redirect(w, r, settingsURL+"&github_error=bad_workspace", http.StatusFound)
		return
	}
	settingsURL = strings.TrimRight(frontend, "/") + "/" + url.PathEscape(workspace.Slug) + "/settings?tab=code"
	inst, ok := h.persistVerifiedGitHubInstallation(w, r, settingsURL, wsUUID, workspaceID, installationID, "", "", "")
	if !ok {
		return
	}
	h.publish(protocol.EventGitHubInstallationCreated, workspaceID, "system", "", map[string]any{
		"installation":  githubInstallationToBroadcast(inst),
		"connection_id": connectionID,
	})
	h.finishGitHubBindRedirect(w, r, settingsURL, connectionID, inst)
}

func (h *Handler) persistVerifiedGitHubInstallation(
	w http.ResponseWriter,
	r *http.Request,
	settingsURL string,
	wsUUID pgtype.UUID,
	workspaceID string,
	installationID int64,
	fallbackLogin, fallbackAccountType, fallbackAvatar string,
) (db.GithubInstallation, bool) {
	login, accountType, avatar := fetchInstallationAccount(r.Context(), installationID)
	if login == "unknown" && strings.TrimSpace(fallbackLogin) != "" {
		login = strings.TrimSpace(fallbackLogin)
	}
	if strings.TrimSpace(fallbackAccountType) != "" && accountType == "User" {
		accountType = strings.TrimSpace(fallbackAccountType)
	}
	if avatar == nil && strings.TrimSpace(fallbackAvatar) != "" {
		v := strings.TrimSpace(fallbackAvatar)
		avatar = &v
	}
	connectedBy := pgtype.UUID{}
	if userID := requestUserID(r); userID != "" {
		if u, err := parseStrictUUID(userID); err == nil {
			connectedBy = u
		}
	}
	inst, err := h.Queries.CreateGitHubInstallation(r.Context(), db.CreateGitHubInstallationParams{
		WorkspaceID:      wsUUID,
		InstallationID:   installationID,
		AccountLogin:     login,
		AccountType:      coalesce(accountType, "User"),
		AccountAvatarUrl: ptrToText(avatar),
		ConnectedByID:    connectedBy,
	})
	if err != nil {
		slog.Error("github: failed to persist installation", "err", err, "workspace_id", workspaceID, "installation_id", installationID)
		http.Redirect(w, r, settingsURL+"&github_error=persist_failed", http.StatusFound)
		return db.GithubInstallation{}, false
	}
	inst, err = h.consumePendingGitHubInstallation(r.Context(), inst)
	if err != nil {
		slog.Error("github: failed to apply pending installation metadata", "err", err, "workspace_id", workspaceID, "installation_id", installationID)
		http.Redirect(w, r, settingsURL+"&github_error=persist_failed", http.StatusFound)
		return db.GithubInstallation{}, false
	}
	return inst, true
}

func (h *Handler) finishGitHubBindRedirect(w http.ResponseWriter, r *http.Request, settingsURL, connectionID string, inst db.GithubInstallation) {
	if strings.HasPrefix(connectionID, "desktop-") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><html lang="en"><meta charset="utf-8"><title>GitHub connected</title><body><h1>GitHub connected</h1><p>Return to Multica to confirm your repositories. You can close this tab.</p></body></html>`)
		return
	}
	http.Redirect(w, r, settingsURL+"&github_connected=1&github_installation="+url.QueryEscape(uuidToString(inst.ID)), http.StatusFound)
}

// signGitHubInstallOAuthState binds a workspace, installation ID, and original
// connection ID for the automatic user-OAuth fallback when GitHub redirects a
// second workspace (or pre-installed App) back to /api/github/setup without an
// OAuth `code` (#12695, #6280).
func signGitHubInstallOAuthState(workspaceID string, installationID int64, connectionID string) (string, error) {
	secret := githubWebhookSecret()
	if secret == "" {
		return "", errors.New("github integration is not configured")
	}
	if workspaceID == "" || installationID <= 0 || connectionID == "" || strings.Contains(connectionID, ".") {
		return "", errors.New("invalid install oauth state inputs")
	}
	payload := fmt.Sprintf("%s%s.%d.%s", githubInstallOAuthStatePrefix, workspaceID, installationID, connectionID)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil)), nil
}

func verifyGitHubInstallOAuthState(token string) (workspaceID string, installationID int64, connectionID string, ok bool) {
	secret := githubWebhookSecret()
	if secret == "" || !strings.HasPrefix(token, githubInstallOAuthStatePrefix) {
		return "", 0, "", false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 4 {
		return "", 0, "", false
	}
	payload := strings.Join(parts[:3], ".")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	if !hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(parts[3])) {
		return "", 0, "", false
	}
	workspaceID = strings.TrimPrefix(parts[0], githubInstallOAuthStatePrefix)
	if workspaceID == "" {
		return "", 0, "", false
	}
	instID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || instID <= 0 {
		return "", 0, "", false
	}
	connectionID = parts[2]
	timestamp, _, found := strings.Cut(strings.TrimPrefix(connectionID, "desktop-"), "-")
	issuedAt, err := strconv.ParseInt(timestamp, 10, 64)
	if !found || err != nil {
		return "", 0, "", false
	}
	age := time.Since(time.Unix(issuedAt, 0))
	if age > 15*time.Minute || age < -time.Minute {
		return "", 0, "", false
	}
	return workspaceID, instID, connectionID, true
}

// ── Installation permission health inspection ──────────────────────────────

type githubInstallationMeta struct {
	Permissions map[string]string
	HTMLURL     string
	fetchedAt   time.Time
}

var (
	installationMetaCacheMu  sync.RWMutex
	installationMetaCache    = make(map[string]githubInstallationMeta)
	installationMetaCacheTTL = 60 * time.Second
)

func installationMetaCacheKey(installationID int64) string {
	return strings.TrimRight(githubAPIBase, "/") + "|" + strconv.FormatInt(installationID, 10)
}

func invalidateInstallationMetaCache(installationID int64) {
	if installationID <= 0 {
		return
	}
	installationMetaCacheMu.Lock()
	delete(installationMetaCache, installationMetaCacheKey(installationID))
	installationMetaCacheMu.Unlock()
}

func clearInstallationMetaCacheForTest() {
	installationMetaCacheMu.Lock()
	clear(installationMetaCache)
	installationMetaCacheMu.Unlock()
}

type requiredGitHubPermission struct {
	Name  string
	Level string
}

var (
	botModeExpectedPermissions = []requiredGitHubPermission{
		{Name: "contents", Level: "write"},
		{Name: "pull_requests", Level: "write"},
		{Name: "workflows", Level: "write"},
		{Name: "actions", Level: "write"},
		{Name: "issues", Level: "write"},
		{Name: "checks", Level: "read"},
		{Name: "statuses", Level: "read"},
	}
	hostModeExpectedPermissions = []requiredGitHubPermission{
		{Name: "pull_requests", Level: "read"},
		{Name: "checks", Level: "read"},
		{Name: "statuses", Level: "read"},
	}
)

// missingPermissionsForMode returns the canonical permission names that an
// installation has not granted at the recommended level for the workspace's
// agent Git identity mode, in a deterministic order.
func missingPermissionsForMode(mode string, granted map[string]string) []string {
	expected := hostModeExpectedPermissions
	if mode == AgentGitIdentityModeBot {
		expected = botModeExpectedPermissions
	}
	var missing []string
	for _, req := range expected {
		if githubPermissionRank(granted[req.Name]) < githubPermissionRank(req.Level) {
			missing = append(missing, req.Name)
		}
	}
	return missing
}

func fetchInstallationMeta(ctx context.Context, appJWT string, installationID int64) (githubInstallationMeta, error) {
	key := installationMetaCacheKey(installationID)
	installationMetaCacheMu.RLock()
	cached, ok := installationMetaCache[key]
	installationMetaCacheMu.RUnlock()
	if ok && time.Since(cached.fetchedAt) < installationMetaCacheTTL {
		return cached, nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, installationPermissionsTimeout)
	defer cancel()
	endpoint := fmt.Sprintf("%s/app/installations/%d", strings.TrimRight(githubAPIBase, "/"), installationID)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return githubInstallationMeta{}, err
	}
	setGitHubAPIHeaders(req, appJWT)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return githubInstallationMeta{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
		return githubInstallationMeta{}, fmt.Errorf("read installation: github status %d", res.StatusCode)
	}
	var payload struct {
		Permissions map[string]string `json:"permissions"`
		HTMLURL     string            `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, githubAPIResponseLimit)).Decode(&payload); err != nil {
		return githubInstallationMeta{}, fmt.Errorf("decode installation: %w", err)
	}
	if payload.Permissions == nil {
		payload.Permissions = map[string]string{}
	}
	meta := githubInstallationMeta{
		Permissions: payload.Permissions,
		HTMLURL:     strings.TrimSpace(payload.HTMLURL),
		fetchedAt:   time.Now(),
	}
	installationMetaCacheMu.Lock()
	installationMetaCache[key] = meta
	installationMetaCacheMu.Unlock()
	return meta, nil
}

func safeGitHubPermissionsURL(rawHTMLURL, accountType, accountLogin string, installationID int64) string {
	trimmed := strings.TrimSpace(rawHTMLURL)
	if trimmed != "" {
		if parsed, err := url.Parse(trimmed); err == nil &&
			strings.EqualFold(parsed.Scheme, "https") &&
			strings.EqualFold(parsed.Hostname(), "github.com") {
			return trimmed
		}
	}
	if installationID <= 0 {
		return ""
	}
	if strings.EqualFold(accountType, "Organization") && strings.TrimSpace(accountLogin) != "" {
		return fmt.Sprintf("https://github.com/organizations/%s/settings/installations/%d", url.PathEscape(accountLogin), installationID)
	}
	return fmt.Sprintf("https://github.com/settings/installations/%d", installationID)
}

func (h *Handler) enrichInstallationsPermissions(ctx context.Context, mode string, items []GitHubInstallationResponse) {
	appJWT, err := signGitHubAppJWT(time.Now())
	if err != nil || appJWT == "" {
		return
	}
	var wg sync.WaitGroup
	for i := range items {
		if items[i].InstallationID == nil || *items[i].InstallationID <= 0 {
			continue
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			instID := *items[idx].InstallationID
			meta, fetchErr := fetchInstallationMeta(ctx, appJWT, instID)
			if fetchErr != nil {
				return
			}
			missing := missingPermissionsForMode(mode, meta.Permissions)
			if len(missing) == 0 {
				return
			}
			items[idx].MissingPermissions = missing
			items[idx].PermissionsURL = safeGitHubPermissionsURL(meta.HTMLURL, items[idx].AccountType, items[idx].AccountLogin, instID)
		}(i)
	}
	wg.Wait()
}
