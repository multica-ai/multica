package handler

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A workspace gains a GitHub installation in two steps. The public setup
// callback checks with GitHub which installations the returning person controls
// and hands their browser a signed grant; it never writes a binding. A signed-in
// workspace owner or admin then confirms that grant in Settings, and only
// BindGitHubInstallation writes.
//
// The grant travels only through the browser that finished GitHub's
// authorization. Never publish it in a realtime event or make it retrievable by
// connection ID.

const (
	githubConnectStatePrefix  = "connect:"
	githubInstallGrantContext = "github-install-grant:"
	githubInstallGrantTTL     = 10 * time.Minute
	// githubInstallGrantMaxInstallations keeps the grant short enough for a
	// redirect URL. Accounts beyond it can still be reached one at a time
	// through GitHub's install page.
	githubInstallGrantMaxInstallations = 20
)

type githubGrantInstallation struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type"`
}

type githubInstallGrant struct {
	WorkspaceID   string                    `json:"workspace_id"`
	ConnectionID  string                    `json:"connection_id"`
	ExpiresAt     int64                     `json:"expires_at"`
	Installations []githubGrantInstallation `json:"installations"`
}

// githubConnectAuthorizeURL sends the person through GitHub user authorization
// without reinstalling the App. installationID 0 asks for every installation
// they control instead of a specific one.
func githubConnectAuthorizeURL(workspaceID string, installationID int64, connectionID string) (string, error) {
	state, err := signGitHubStatePayload(fmt.Sprintf("%s%s.%d.%s", githubConnectStatePrefix, workspaceID, installationID, connectionID))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(
		"%s/login/oauth/authorize?client_id=%s&state=%s",
		strings.TrimRight(githubOAuthBase, "/"),
		url.QueryEscape(githubAppClientID()),
		url.QueryEscape(state),
	), nil
}

func verifyGitHubConnectState(token string) (workspaceID string, installationID int64, connectionID string, ok bool) {
	body, found := strings.CutPrefix(token, githubConnectStatePrefix)
	parts := strings.Split(body, ".")
	if !found || len(parts) != 4 {
		return "", 0, "", false
	}
	payload := githubConnectStatePrefix + strings.Join(parts[:3], ".")
	if !verifyGitHubStateSignature(payload, parts[3]) || !githubConnectionIDFresh(parts[2]) {
		return "", 0, "", false
	}
	installationID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || installationID < 0 {
		return "", 0, "", false
	}
	return parts[0], installationID, parts[2], true
}

func signGitHubInstallGrant(grant githubInstallGrant) (string, error) {
	raw, err := json.Marshal(grant)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	signature, err := githubStateSignature(githubInstallGrantContext + payload)
	if err != nil {
		return "", err
	}
	return payload + "." + signature, nil
}

func verifyGitHubInstallGrant(token string, now time.Time) (githubInstallGrant, bool) {
	payload, signature, found := strings.Cut(token, ".")
	if !found || !verifyGitHubStateSignature(githubInstallGrantContext+payload, signature) {
		return githubInstallGrant{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return githubInstallGrant{}, false
	}
	var grant githubInstallGrant
	if err := json.Unmarshal(raw, &grant); err != nil || now.Unix() >= grant.ExpiresAt {
		return githubInstallGrant{}, false
	}
	return grant, true
}

// redirectWithGitHubInstallGrant returns the browser to Settings → Code, where
// an owner or admin confirms. Desktop flows go through the web handoff page,
// which opens the app and also offers the same confirmation in the browser.
func redirectWithGitHubInstallGrant(w http.ResponseWriter, r *http.Request, frontend, workspaceSlug, grant, connectionID string) {
	settingsPath := "/" + url.PathEscape(workspaceSlug) + "/settings?tab=code"
	target := settingsPath + "&github_grant=" + url.QueryEscape(grant)
	if strings.HasPrefix(connectionID, "desktop-") {
		target = "/apps/return?" + url.Values{
			"github_grant": {grant},
			"return_to":    {settingsPath},
		}.Encode()
	}
	http.Redirect(w, r, strings.TrimRight(frontend, "/")+target, http.StatusFound)
}

type bindGitHubInstallationRequest struct {
	Grant          string `json:"grant"`
	InstallationID int64  `json:"installation_id"`
}

// BindGitHubInstallation (POST /api/workspaces/{id}/github/installations)
// connects the installation the caller confirmed. The route admits only human
// workspace owners and admins; the grant proves GitHub control of the
// installation and names the one workspace it may be used for.
func (h *Handler) BindGitHubInstallation(w http.ResponseWriter, r *http.Request) {
	wsUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	var req bindGitHubInstallationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	workspaceID := uuidToString(wsUUID)
	grant, ok := verifyGitHubInstallGrant(req.Grant, time.Now())
	var installation *githubGrantInstallation
	if ok && grant.WorkspaceID == workspaceID {
		for i := range grant.Installations {
			if grant.Installations[i].ID == req.InstallationID {
				installation = &grant.Installations[i]
				break
			}
		}
	}
	if installation == nil {
		writeErrorCode(w, http.StatusBadRequest, "github_grant_invalid", "this GitHub connection request expired or is invalid")
		return
	}

	// The grant already names the account, so a failed lookup only costs the avatar.
	login, accountType, avatar := fetchInstallationAccount(r.Context(), installation.ID)
	if login == "unknown" && installation.Login != "" {
		login, accountType = installation.Login, coalesce(installation.Type, accountType)
	}
	inst, err := h.Queries.CreateGitHubInstallation(r.Context(), db.CreateGitHubInstallationParams{
		WorkspaceID:      wsUUID,
		InstallationID:   installation.ID,
		AccountLogin:     login,
		AccountType:      accountType,
		AccountAvatarUrl: ptrToText(avatar),
		ConnectedByID:    parseUUID(userID),
	})
	if err == nil {
		inst, err = h.consumePendingGitHubInstallation(r.Context(), inst)
	}
	if err != nil {
		slog.Error("github: failed to persist installation", "err", err, "installation_id", installation.ID)
		writeError(w, http.StatusInternalServerError, "failed to connect installation")
		return
	}
	h.publish(protocol.EventGitHubInstallationCreated, workspaceID, "member", userID, map[string]any{
		"installation":  githubInstallationToBroadcast(inst),
		"connection_id": grant.ConnectionID,
	})
	writeJSON(w, http.StatusCreated, githubInstallationToResponse(inst))
}
