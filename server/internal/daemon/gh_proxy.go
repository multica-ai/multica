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
	// ghTokenCacheTTL keeps per-task, per-repository GitHub App installation
	// tokens warm for 45 minutes (GitHub issues 60-minute tokens), so repeated
	// `gh` calls stay fast while long tasks (>1h) rotate before expiration and
	// every new task starts fresh after disconnects or permission updates.
	ghTokenCacheTTL = 45 * time.Minute

	ghShimDirName        = ".multica-shims"
	emptyGHConfigDirName = "empty-gh-config"
)

type cachedGHToken struct {
	taskID    string
	token     string
	expiresAt time.Time
}

type ghAuthRequest struct {
	MergeDigest   string `json:"merge_digest,omitempty"`
	Target        string `json:"target,omitempty"`
	RepoURL       string `json:"repo_url,omitempty"`
	OperationKind string `json:"operation_kind,omitempty"` // "repo" (default) | "host_only"
}

type ghAuthResponse struct {
	Mode   string `json:"mode"` // "bot" | "host" | "host_fallback" | "blocked"
	Token  string `json:"token,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func ghTokenCacheKey(taskID, repoURL string) string {
	return taskID + "|" + repoIdentity(repoURL)
}

func (d *Daemon) cachedGHRepoToken(taskID, repoURL string) (string, bool) {
	if taskID == "" {
		return "", false
	}
	key := ghTokenCacheKey(taskID, repoURL)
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

func (d *Daemon) storeGHRepoToken(taskID, repoURL, token string) {
	if taskID == "" || token == "" {
		return
	}
	key := ghTokenCacheKey(taskID, repoURL)
	now := time.Now()
	d.ghTokenCacheMu.Lock()
	defer d.ghTokenCacheMu.Unlock()
	if d.ghTokenCache == nil {
		d.ghTokenCache = make(map[string]cachedGHToken)
	}
	if len(d.ghTokenCache) >= 64 {
		for k, v := range d.ghTokenCache {
			if now.After(v.expiresAt) {
				delete(d.ghTokenCache, k)
			}
		}
	}
	d.ghTokenCache[key] = cachedGHToken{
		taskID:    taskID,
		token:     token,
		expiresAt: now.Add(ghTokenCacheTTL),
	}
}

// clearGHRepoTokensForTask evicts every cached GitHub App token belonging to
// a finished task so revocations, disconnects, and permission updates take
// effect immediately on the next task.
func (d *Daemon) clearGHRepoTokensForTask(taskID string) {
	if taskID == "" {
		return
	}
	d.ghTokenCacheMu.Lock()
	defer d.ghTokenCacheMu.Unlock()
	for k, v := range d.ghTokenCache {
		if v.taskID == taskID {
			delete(d.ghTokenCache, k)
		}
	}
}

// canUsePersonalLocalFallback reports whether a Managed Bot task is permitted
// to fall back to the host user's personal local `gh` credentials for
// operations outside the connected GitHub App scope. It fails closed unless
// the server explicitly confirmed ALL FOUR invariants:
//  1. the runtime is local (never cloud or unknown);
//  2. the runtime has a confirmed owner;
//  3. the run has a direct human initiator (never unattended autopilot);
//  4. the initiator IS the runtime owner.
func canUsePersonalLocalFallback(task activeRepoCheckoutTask) bool {
	if !strings.EqualFold(strings.TrimSpace(task.RuntimeMode), "local") {
		return false
	}
	owner := strings.TrimSpace(task.RuntimeOwnerID)
	initiator := strings.TrimSpace(task.InitiatorID)
	if owner == "" || initiator == "" {
		return false
	}
	return initiator == owner
}

// isActiveRepoCheckoutTask reports whether bearerToken still belongs to an
// active taskID whose turn context has not been cancelled.
func (d *Daemon) isActiveRepoCheckoutTask(bearerToken, taskID string) bool {
	if bearerToken == "" {
		return true
	}
	d.repoCheckoutTasksMu.RLock()
	defer d.repoCheckoutTasksMu.RUnlock()
	cur, ok := d.repoCheckoutTasks[bearerToken]
	return ok && cur.TaskID == taskID && (cur.TaskCtx == nil || cur.TaskCtx.Err() == nil)
}

// cachedGHRepoTokenIfTaskActive returns a cached repository token only while
// bearerToken still refers to an active, uncancelled taskID.
func (d *Daemon) cachedGHRepoTokenIfTaskActive(bearerToken, taskID, repoURL string) (string, bool, bool) {
	if bearerToken != "" {
		d.repoCheckoutTasksMu.RLock()
		defer d.repoCheckoutTasksMu.RUnlock()
		cur, ok := d.repoCheckoutTasks[bearerToken]
		if !ok || cur.TaskID != taskID || (cur.TaskCtx != nil && cur.TaskCtx.Err() != nil) {
			return "", false, false
		}
	}
	tok, ok := d.cachedGHRepoToken(taskID, repoURL)
	return tok, ok, true
}

// storeGHRepoTokenIfTaskActive atomically verifies under repoCheckoutTasksMu
// that bearerToken still belongs to an active, uncancelled taskID and stores
// the minted token while holding that read lock so a concurrent
// clearActiveRepoCheckoutTask (which holds repoCheckoutTasksMu.Lock across
// task removal, turn cancellation, and cache eviction) cannot race past
// eviction and leave a finished task's token cached.
func (d *Daemon) storeGHRepoTokenIfTaskActive(bearerToken, taskID, repoURL, token string) bool {
	if bearerToken != "" {
		d.repoCheckoutTasksMu.RLock()
		defer d.repoCheckoutTasksMu.RUnlock()
		cur, ok := d.repoCheckoutTasks[bearerToken]
		if !ok || cur.TaskID != taskID || (cur.TaskCtx != nil && cur.TaskCtx.Err() != nil) {
			return false
		}
	}
	d.storeGHRepoToken(taskID, repoURL, token)
	return true
}

// ghAuthHandler serves POST /repo/gh-auth for the task `gh` proxy shim.
// It resolves on-demand GitHub App credentials scoped to the target repository
// in Managed Bot mode, routes admin/unconnected operations to local `gh` ONLY
// on confirmed personal local runtimes, and blocks credential borrowing on
// cloud, ownerless, unattended, or cross-user runs.
func (d *Daemon) ghAuthHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		activeTask, bearerToken, authResult := d.activeRepoCheckoutTaskWithToken(r)
		if authResult != repoCheckoutAuthOK {
			d.writeRepoCheckoutAuthError(w, authResult)
			return
		}
		var req ghAuthRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}

		resp, stillActive := d.resolveGHAuthForBearer(r.Context(), bearerToken, activeTask, req)
		if !stillActive {
			d.writeRepoCheckoutAuthError(w, repoCheckoutAuthUnknownCredential)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func (d *Daemon) resolveGHAuth(ctx context.Context, task activeRepoCheckoutTask, req ghAuthRequest) ghAuthResponse {
	resp, _ := d.resolveGHAuthForBearer(ctx, "", task, req)
	return resp
}

func (d *Daemon) resolveGHAuthForBearer(ctx context.Context, bearerToken string, task activeRepoCheckoutTask, req ghAuthRequest) (ghAuthResponse, bool) {
	checkActive := func() bool {
		if task.TaskCtx != nil && task.TaskCtx.Err() != nil {
			return false
		}
		return d.isActiveRepoCheckoutTask(bearerToken, task.TaskID)
	}
	if !checkActive() {
		return ghAuthResponse{Mode: "blocked", Reason: "task is no longer active"}, false
	}

	if req.MergeDigest != "" {
		var decision struct{ Allowed bool }
		err := d.client.postJSON(ctx, "/api/daemon/check-merge", map[string]string{"task": task.TaskID, "digest": req.MergeDigest, "target": req.Target}, &decision)
		if err != nil || !decision.Allowed {
			return ghAuthResponse{Mode: "blocked", Reason: "Merge requires approval. Ask the requester to check Autonomy, then retry unchanged."}, true
		}
		if !checkActive() {
			return ghAuthResponse{Mode: "blocked", Reason: "inactive task"}, false
		}
	}
	// Respect explicit host compatibility mode, but never let pausing GitHub
	// downgrade a Managed Bot workspace into unrestricted host mode.
	if d.checkoutConfiguredGitIdentityMode(task) != "bot" {
		if !checkActive() {
			return ghAuthResponse{Mode: "blocked", Reason: "task is no longer active"}, false
		}
		return ghAuthResponse{Mode: "host"}, true
	}
	allowPersonalFallback := canUsePersonalLocalFallback(task)

	if strings.EqualFold(strings.TrimSpace(req.OperationKind), "host_only") {
		if !allowPersonalFallback {
			return ghAuthResponse{
				Mode:   "blocked",
				Reason: "this GitHub operation requires account or repository administration permissions outside the workspace GitHub App, and only direct personal local runs can fall back to local gh credentials",
			}, true
		}
		if !checkActive() {
			return ghAuthResponse{Mode: "blocked", Reason: "task is no longer active"}, false
		}
		return ghAuthResponse{
			Mode:   "host_fallback",
			Reason: "operation requires account or repository administration access beyond GitHub App scope",
		}, true
	}

	if !d.workspaceGitHubEnabled(task.WorkspaceID) {
		if !allowPersonalFallback {
			return ghAuthResponse{
				Mode:   "blocked",
				Reason: "GitHub features are paused for this workspace, and only direct personal local runs can fall back to local gh credentials",
			}, true
		}
		if !checkActive() {
			return ghAuthResponse{Mode: "blocked", Reason: "task is no longer active"}, false
		}
		return ghAuthResponse{
			Mode:   "host_fallback",
			Reason: "GitHub features are paused for this workspace",
		}, true
	}

	repoURL := strings.TrimSpace(req.RepoURL)
	if repoURL != "" && d.client != nil && strings.Contains(strings.ToLower(repoURL), "github.com") {
		if tok, ok, active := d.cachedGHRepoTokenIfTaskActive(bearerToken, task.TaskID, repoURL); !active {
			return ghAuthResponse{Mode: "blocked", Reason: "task is no longer active"}, false
		} else if ok {
			return ghAuthResponse{Mode: "bot", Token: tok}, true
		}

		// Bind the upstream repo-token call to both the HTTP request context
		// and the turn's lifetime context so clearActiveRepoCheckoutTask
		// immediately aborts any in-flight minting call.
		parentCtx := ctx
		if task.TaskCtx != nil {
			parentCtx = task.TaskCtx
		}
		tokCtx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
		var stopReqCancel func() bool
		if task.TaskCtx != nil && ctx != nil {
			stopReqCancel = context.AfterFunc(ctx, cancel)
		}
		tokenResp, err := d.client.IssueGitHubRepoToken(tokCtx, task.WorkspaceID, repoURL)
		if stopReqCancel != nil {
			stopReqCancel()
		}
		cancel()

		if !checkActive() {
			return ghAuthResponse{Mode: "blocked", Reason: "task is no longer active"}, false
		}
		if err != nil {
			d.logger.Warn("gh auth proxy: failed to mint repository token",
				"workspace_id", task.WorkspaceID,
				"task_id", task.TaskID,
				"error", err,
			)
			// Fail closed on server/auth errors instead of silently borrowing
			// personal credentials when authorization could not be verified.
			return ghAuthResponse{
				Mode:   "blocked",
				Reason: "failed to verify workspace GitHub App access for this repository: " + err.Error(),
			}, true
		}
		if tokenResp != nil && tokenResp.Managed && tokenResp.Token != "" {
			if !d.storeGHRepoTokenIfTaskActive(bearerToken, task.TaskID, repoURL, tokenResp.Token) {
				return ghAuthResponse{Mode: "blocked", Reason: "task is no longer active"}, false
			}
			return ghAuthResponse{Mode: "bot", Token: tokenResp.Token}, true
		}
		if tokenResp != nil && tokenResp.PermissionsMissing {
			if !allowPersonalFallback {
				return ghAuthResponse{
					Mode:   "blocked",
					Reason: "workspace GitHub App installation is missing required write permissions (Contents / Pull requests); update permissions in Workspace Settings -> Code",
				}, true
			}
			if !checkActive() {
				return ghAuthResponse{Mode: "blocked", Reason: "task is no longer active"}, false
			}
			return ghAuthResponse{
				Mode:   "host_fallback",
				Reason: "workspace GitHub App installation is missing required permissions for this repository",
			}, true
		}
	}

	if !allowPersonalFallback {
		return ghAuthResponse{
			Mode:   "blocked",
			Reason: "repository is outside the connected workspace GitHub App scope, and only direct personal local runs can fall back to local gh credentials",
		}, true
	}
	if !checkActive() {
		return ghAuthResponse{Mode: "blocked", Reason: "task is no longer active"}, false
	}
	return ghAuthResponse{
		Mode:   "host_fallback",
		Reason: "target is outside the connected workspace GitHub App scope",
	}, true
}

// ensureGHShim writes the stable `gh` proxy wrapper inside the daemon's shared
// shim directory (keeping PATH and MULTICA_GH_PATH constant across tasks so
// warm-pooled sessions remain reusable) and returns the shim directory, full
// shim executable path, and resolved real `gh` executable path.
func (d *Daemon) ensureGHShim() (shimDir, shimPath, realGH string, err error) {
	baseDir := strings.TrimSpace(d.cfg.WorkspacesRoot)
	if baseDir == "" {
		return "", "", "", nil
	}
	shimDir = filepath.Join(baseDir, ghShimDirName)
	realGH = findRealGHPath(shimDir)
	if realGH == "" {
		return "", "", "", nil
	}
	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		return "", "", "", fmt.Errorf("create gh shim directory: %w", err)
	}
	var content string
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
		return shimDir, shimPath, realGH, nil
	}
	tmpPath := shimPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(content), perm); err != nil {
		return "", "", "", fmt.Errorf("write gh shim: %w", err)
	}
	if err := os.Rename(tmpPath, shimPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", "", fmt.Errorf("publish gh shim: %w", err)
	}
	return shimDir, shimPath, realGH, nil
}

// ensureEmptyGHConfigDir prepares a constant, read-only empty directory for
// GH_CONFIG_DIR isolation. Using a stable daemon-wide path instead of a
// per-task temp directory preserves warm-pool session reuse across tasks while
// ensuring a bare `gh` invocation (for example in a macOS login shell whose
// path_helper reorders PATH) can never silently borrow ~/.config/gh.
func (d *Daemon) ensureEmptyGHConfigDir(fallbackTempDir string) string {
	baseDir := strings.TrimSpace(d.cfg.WorkspacesRoot)
	if baseDir != "" {
		dir := filepath.Join(baseDir, ghShimDirName, emptyGHConfigDirName)
		if err := os.MkdirAll(dir, 0o700); err == nil {
			// Ensure no stray files exist and lock read-only on Unix so tasks
			// cannot persist credentials into the shared isolation directory.
			if entries, readErr := os.ReadDir(dir); readErr == nil {
				for _, e := range entries {
					_ = os.RemoveAll(filepath.Join(dir, e.Name()))
				}
			}
			if runtime.GOOS != "windows" {
				_ = os.Chmod(dir, 0o500)
			}
			return dir
		}
	}
	if fallbackTempDir == "" {
		return ""
	}
	dir := filepath.Join(fallbackTempDir, "gh-config")
	if err := os.MkdirAll(dir, 0o700); err == nil {
		return dir
	}
	return ""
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
	if p, err := exec.LookPath("gh"); err == nil {
		if absP, err := filepath.Abs(filepath.Dir(p)); err != nil || filepath.Clean(absP) != cleanShim {
			return p
		}
	}
	return ""
}
