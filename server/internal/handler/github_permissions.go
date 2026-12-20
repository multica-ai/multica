package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const githubInstallOAuthStatePrefix = "install-oauth:"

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
