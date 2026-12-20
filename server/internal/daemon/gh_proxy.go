package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	// ghTokenCacheTTL keeps per-repository GitHub App installation tokens warm
	// inside the daemon for 45 minutes (GitHub issues 60-minute tokens), so
	// repeated `gh` calls stay fast while long-running tasks (>1h) seamlessly
	// rotate before expiration.
	ghTokenCacheTTL = 45 * time.Minute

	ghShimDirName = ".multica-shims"
)

type cachedGHToken struct {
	token     string
	expiresAt time.Time
}

type ghAuthRequest struct {
	RepoURL       string `json:"repo_url,omitempty"`
	OperationKind string `json:"operation_kind,omitempty"` // "repo" (default) | "host_only"
}

type ghAuthResponse struct {
	Mode   string `json:"mode"` // "bot" | "host" | "host_fallback" | "blocked"
	Token  string `json:"token,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func (d *Daemon) cachedGHRepoToken(workspaceID, repoURL string) (string, bool) {
	key := workspaceID + "|" + repoIdentity(repoURL)
	d.ghTokenCacheMu.Lock()
	defer d.ghTokenCacheMu.Unlock()
	if d.ghTokenCache == nil {
		return "", false
	}
	entry, ok := d.ghTokenCache[key]
	if !ok {
		return "", false
	}
	if time.Now().After(entry.expiresAt) {
		delete(d.ghTokenCache, key)
		return "", false
	}
	return entry.token, true
}

func (d *Daemon) storeGHRepoToken(workspaceID, repoURL, token string) {
	if token == "" {
		return
	}
	key := workspaceID + "|" + repoIdentity(repoURL)
	now := time.Now()
	d.ghTokenCacheMu.Lock()
	defer d.ghTokenCacheMu.Unlock()
	if d.ghTokenCache == nil {
		d.ghTokenCache = make(map[string]cachedGHToken)
	}
	// Evict expired entries opportunistically to keep cache bounded.
	if len(d.ghTokenCache) >= 64 {
		for k, v := range d.ghTokenCache {
			if now.After(v.expiresAt) {
				delete(d.ghTokenCache, k)
			}
		}
	}
	d.ghTokenCache[key] = cachedGHToken{
		token:     token,
		expiresAt: now.Add(ghTokenCacheTTL),
	}
}

// ghAuthHandler serves POST /repo/gh-auth for the task `gh` proxy shim.
// It resolves on-demand GitHub App credentials scoped to the target repository
// in Managed Bot mode, routes admin/unconnected operations to local `gh` on
// personal local runtimes, and blocks credential borrowing on cross-user runs.
func (d *Daemon) ghAuthHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		activeTask, authResult := d.activeRepoCheckoutTask(r)
		if authResult != repoCheckoutAuthOK {
			d.writeRepoCheckoutAuthError(w, authResult)
			return
		}
		var req ghAuthRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}

		resp := d.resolveGHAuth(r.Context(), activeTask, req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func (d *Daemon) resolveGHAuth(ctx context.Context, task activeRepoCheckoutTask, req ghAuthRequest) ghAuthResponse {
	if d.checkoutGitIdentityMode(task) != "bot" {
		return ghAuthResponse{Mode: "host"}
	}
	crossUser := isCrossUserUnconnectedTrigger(task)

	if strings.EqualFold(strings.TrimSpace(req.OperationKind), "host_only") {
		if crossUser {
			return ghAuthResponse{
				Mode:   "blocked",
				Reason: "this GitHub operation requires account or repository administration permissions outside the workspace GitHub App, and cross-user or unattended tasks cannot borrow the runtime owner's local gh credentials",
			}
		}
		return ghAuthResponse{
			Mode:   "host_fallback",
			Reason: "operation requires account or repository administration access beyond GitHub App scope",
		}
	}

	repoURL := strings.TrimSpace(req.RepoURL)
	if repoURL != "" && d.client != nil && strings.Contains(strings.ToLower(repoURL), "github.com") {
		if tok, ok := d.cachedGHRepoToken(task.WorkspaceID, repoURL); ok {
			return ghAuthResponse{Mode: "bot", Token: tok}
		}
		tokCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		tokenResp, err := d.client.IssueGitHubRepoToken(tokCtx, task.WorkspaceID, repoURL)
		if err != nil {
			d.logger.Warn("gh auth proxy: failed to mint repository token",
				"workspace_id", task.WorkspaceID,
				"task_id", task.TaskID,
				"error", err,
			)
			if crossUser {
				return ghAuthResponse{
					Mode:   "blocked",
					Reason: "failed to verify workspace GitHub App access for this repository: " + err.Error(),
				}
			}
			return ghAuthResponse{
				Mode:   "host_fallback",
				Reason: "could not reach workspace GitHub App token service; falling back to local gh",
			}
		}
		if tokenResp != nil && tokenResp.Managed && tokenResp.Token != "" {
			d.storeGHRepoToken(task.WorkspaceID, repoURL, tokenResp.Token)
			return ghAuthResponse{Mode: "bot", Token: tokenResp.Token}
		}
		if tokenResp != nil && tokenResp.PermissionsMissing {
			if crossUser {
				return ghAuthResponse{
					Mode:   "blocked",
					Reason: "workspace GitHub App installation is missing required write permissions (Contents / Pull requests); update permissions in Workspace Settings -> Code",
				}
			}
			return ghAuthResponse{
				Mode:   "host_fallback",
				Reason: "workspace GitHub App installation is missing required permissions for this repository",
			}
		}
	}

	if crossUser {
		return ghAuthResponse{
			Mode:   "blocked",
			Reason: "repository is outside the connected workspace GitHub App scope, and cross-user or unattended tasks cannot borrow the runtime owner's local gh credentials",
		}
	}
	return ghAuthResponse{
		Mode:   "host_fallback",
		Reason: "target is outside the connected workspace GitHub App scope",
	}
}

// ensureGHShim writes the stable `gh` proxy wrapper inside the daemon's shared
// shim directory (keeping PATH constant across tasks so warm-pooled sessions
// remain reusable) and returns the shim directory plus the resolved real `gh`
// executable path.
func (d *Daemon) ensureGHShim() (shimDir, realGH string, err error) {
	baseDir := strings.TrimSpace(d.cfg.WorkspacesRoot)
	if baseDir == "" {
		return "", "", nil
	}
	shimDir = filepath.Join(baseDir, ghShimDirName)
	realGH = findRealGHPath(shimDir)
	if realGH == "" {
		return "", "", nil
	}
	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create gh shim directory: %w", err)
	}
	var shimPath, content string
	var perm os.FileMode
	if runtime.GOOS == "windows" {
		shimPath = filepath.Join(shimDir, "gh.cmd")
		content = "@echo off\r\n\"%MULTICA_CLI_PATH%\" repo gh-proxy -- %*\r\n"
		perm = 0o644
	} else {
		shimPath = filepath.Join(shimDir, "gh")
		content = "#!/bin/sh\nexec \"$MULTICA_CLI_PATH\" repo gh-proxy -- \"$@\"\n"
		perm = 0o755
	}
	if existing, readErr := os.ReadFile(shimPath); readErr == nil && string(existing) == content {
		return shimDir, realGH, nil
	}
	tmpPath := shimPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(content), perm); err != nil {
		return "", "", fmt.Errorf("write gh shim: %w", err)
	}
	if err := os.Rename(tmpPath, shimPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", fmt.Errorf("publish gh shim: %w", err)
	}
	return shimDir, realGH, nil
}

// findRealGHPath locates the host `gh` executable while skipping shimDir so
// the shim can never recurse into itself.
func findRealGHPath(shimDir string) string {
	rawPath := os.Getenv("PATH")
	if rawPath == "" {
		return ""
	}
	absShim, _ := filepath.Abs(shimDir)
	cleanShim := filepath.Clean(absShim)
	var filtered []string
	for _, dir := range filepath.SplitList(rawPath) {
		if dir == "" {
			continue
		}
		absDir, err := filepath.Abs(dir)
		if err == nil {
			cleanDir := filepath.Clean(absDir)
			if cleanShim != "" && (cleanDir == cleanShim || (runtime.GOOS == "windows" && strings.EqualFold(cleanDir, cleanShim))) {
				continue
			}
		}
		filtered = append(filtered, dir)
	}
	if len(filtered) == 0 {
		return ""
	}
	// Temporarily search within the filtered PATH segments without mutating
	// process environment.
	names := []string{"gh"}
	if runtime.GOOS == "windows" {
		names = []string{"gh.exe", "gh.cmd", "gh.bat", "gh"}
	}
	for _, dir := range filtered {
		for _, name := range names {
			candidate := filepath.Join(dir, name)
			info, err := os.Stat(candidate)
			if err != nil || info.IsDir() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			return candidate
		}
	}
	// Fallback to exec.LookPath if PATH used non-standard resolution.
	if p, err := exec.LookPath("gh"); err == nil {
		if absP, err := filepath.Abs(filepath.Dir(p)); err != nil || filepath.Clean(absP) != cleanShim {
			return p
		}
	}
	return ""
}
