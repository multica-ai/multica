package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	localGHPRPollInterval = 90 * time.Second
	// localGHPRIdleMaxTicks caps the idle backoff at 10 ticks (15 minutes).
	localGHPRIdleMaxTicks = 10
	// localGHPRHintedIdleMaxTicks is the cap (2 hours) for an empty list while
	// the server pushes daemon:local_prs_changed.
	localGHPRHintedIdleMaxTicks = 80
	localGHPRPollPerTick        = 15
	localGHPRViewTimeout        = 8 * time.Second
	localGHPRJSONFields         = "number,title,body,state,isDraft,url,headRefName,headRefOid,author,createdAt,updatedAt,mergedAt,closedAt,additions,deletions,changedFiles,mergeable,mergeStateStatus,statusCheckRollup"
)

type localPRCursor struct {
	Owner  string
	Repo   string
	Number int32
}

// localPRIdleBackoff spaces out local-prs calls for a workspace whose list
// keeps coming back empty or failing. A workspace without an entry is polled
// every tick.
type localPRIdleBackoff struct {
	every int // poll every N ticks: 2, 4, 8, ... up to the cap
	wait  int // ticks left to skip before the next poll
}

// ghSyncPRHandler serves localhost POST /repo/gh-sync-pr for the task `gh`
// proxy shim. After `gh pr create|edit|merge|close|reopen|ready` succeeds in a
// non-App context, the shim posts the freshly viewed PR metadata here so
// non-App repositories appear in the Multica issue PR sidebar immediately
// (#8111). Linking follows the server's normal auto-link rules (title, branch,
// closing keyword); task context never forces an unrelated manual link.
func (d *Daemon) ghSyncPRHandler() http.HandlerFunc {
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
		if d.client == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var item SyncGitHubPRItem
		if err := json.NewDecoder(io.LimitReader(r.Body, 512<<10)).Decode(&item); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if item.RepoOwner == "" || item.RepoName == "" || item.Number <= 0 {
			http.Error(w, "repo_owner, repo_name, and number are required", http.StatusBadRequest)
			return
		}
		// Enforce the exact same authorization invariants as /repo/gh-auth and
		// owner-scoped polling: GitHub must not be paused, the run must be a
		// confirmed personal local run (never cross-user, unattended autopilot,
		// ownerless, or cloud), and the target repo must be authorized for local
		// gh (not a GitHub App Bot-managed repo and not blocked).
		if !d.workspaceGitHubEnabled(activeTask.WorkspaceID) || !canUsePersonalLocalFallback(activeTask) {
			http.Error(w, "local pull request sync is only permitted on direct personal local runs while GitHub features are enabled", http.StatusForbidden)
			return
		}
		repoURL := fmt.Sprintf("https://github.com/%s/%s", item.RepoOwner, item.RepoName)
		authResp := d.resolveGHAuth(r.Context(), activeTask, ghAuthRequest{
			RepoURL:       repoURL,
			OperationKind: "repo",
		})
		if authResp.Mode != "host" && authResp.Mode != "host_fallback" {
			http.Error(w, "local pull request sync is not authorized for this repository", http.StatusForbidden)
			return
		}

		syncCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		if err := d.client.SyncDaemonGitHubPRs(syncCtx, activeTask.WorkspaceID, []SyncGitHubPRItem{item}); err != nil {
			d.logger.Debug("gh-sync-pr: push to server failed",
				"workspace_id", activeTask.WorkspaceID,
				"repo", item.RepoOwner+"/"+item.RepoName,
				"number", item.Number,
				"error", err,
			)
			http.Error(w, "failed to sync pull request", http.StatusBadGateway)
			return
		}
		// The workspace now has a local PR to refresh: drop any idle backoff
		// so the next tick polls it.
		d.resetLocalPRBackoff(activeTask.WorkspaceID)
		w.WriteHeader(http.StatusNoContent)
	}
}

// runLocalGHPRSyncLoop periodically refreshes open/draft local-gh-synced PRs
// (installation_id = 0) across hosted workspaces using the host's `gh` CLI so
// PR sidebar cards, CI status, and merge→Done automation stay current even
// without a GitHub App installation (#8111). Workspaces with zero local PRs
// incur no `gh` invocations, and their local-prs calls back off while the list
// stays empty (MUL-11804): to every 2 hours when the server hints that the list
// may have changed (MUL-12420), to every 15 minutes when it does not.
func (d *Daemon) runLocalGHPRSyncLoop(ctx context.Context) {
	ticker := time.NewTicker(localGHPRPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.pollLocalGitHubPRsOnce(ctx)
		}
	}
}

func (d *Daemon) localPRCursorFor(wsID string) localPRCursor {
	d.localPRPollMu.Lock()
	defer d.localPRPollMu.Unlock()
	return d.localPRPollCursor[wsID]
}

func (d *Daemon) advanceLocalPRCursor(wsID string, next localPRCursor) {
	d.localPRPollMu.Lock()
	defer d.localPRPollMu.Unlock()
	if d.localPRPollCursor == nil {
		d.localPRPollCursor = make(map[string]localPRCursor)
	}
	d.localPRPollCursor[wsID] = next
}

// localPRIdleMaxTicks is the backoff cap for an empty local-prs list. It
// follows the live connection: without hints, polling is the only way to learn
// that another machine or a teammate linked a PR.
func (d *Daemon) localPRIdleMaxTicks() int {
	if d.wsRPC.supportsLocalPRHints() {
		return localGHPRHintedIdleMaxTicks
	}
	return localGHPRIdleMaxTicks
}

// localPRPollDue reports whether this tick should call local-prs for wsID,
// consuming one skipped tick when the workspace is backing off. A wait chosen
// while hints were live is cut to the current cap once they are not.
func (d *Daemon) localPRPollDue(wsID string) bool {
	maxTicks := d.localPRIdleMaxTicks()
	d.localPRPollMu.Lock()
	defer d.localPRPollMu.Unlock()
	b, ok := d.localPRPollIdle[wsID]
	if !ok || b.wait <= 0 {
		return true
	}
	b.wait = min(b.wait, maxTicks-1) - 1
	d.localPRPollIdle[wsID] = b
	return false
}

// backOffLocalPRPoll doubles the polling interval for wsID after an empty or
// failed local-prs call, up to maxTicks.
func (d *Daemon) backOffLocalPRPoll(wsID string, maxTicks int) {
	d.localPRPollMu.Lock()
	defer d.localPRPollMu.Unlock()
	if d.localPRPollIdle == nil {
		d.localPRPollIdle = make(map[string]localPRIdleBackoff)
	}
	every := min(max(d.localPRPollIdle[wsID].every*2, 2), maxTicks)
	d.localPRPollIdle[wsID] = localPRIdleBackoff{every: every, wait: every - 1}
}

// resetLocalPRBackoff polls wsID on the next tick, and on every tick for as
// long as it has local PRs to refresh.
func (d *Daemon) resetLocalPRBackoff(wsID string) {
	d.localPRPollMu.Lock()
	defer d.localPRPollMu.Unlock()
	delete(d.localPRPollIdle, wsID)
}

func (d *Daemon) pollLocalGitHubPRsOnce(ctx context.Context) {
	if d.client == nil {
		return
	}
	shimDir := ""
	if root := strings.TrimSpace(d.cfg.WorkspacesRoot); root != "" {
		shimDir = filepath.Join(root, ghShimDirName)
	}
	realGH := findRealGHPath(shimDir)
	if realGH == "" {
		return
	}

	d.mu.Lock()
	wsIDs := make([]string, 0, len(d.workspaces))
	for id := range d.workspaces {
		wsIDs = append(wsIDs, id)
	}
	d.mu.Unlock()

	for _, wsID := range wsIDs {
		if ctx.Err() != nil {
			return
		}
		if !d.workspaceGitHubEnabled(wsID) || !d.localPRPollDue(wsID) {
			continue
		}
		cursor := d.localPRCursorFor(wsID)
		listCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		prs, err := d.client.ListDaemonLocalGitHubPRs(listCtx, wsID, cursor.Owner, cursor.Repo, cursor.Number, localGHPRPollPerTick)
		cancel()
		if err != nil {
			// The list may well have PRs, and no hint announces a recovery.
			d.backOffLocalPRPoll(wsID, localGHPRIdleMaxTicks)
			continue
		}
		if len(prs) == 0 {
			d.backOffLocalPRPoll(wsID, d.localPRIdleMaxTicks())
			continue
		}
		d.resetLocalPRBackoff(wsID)
		batch := make([]SyncGitHubPRItem, 0, len(prs))
		var lastAttempted localPRCursor
		for _, pr := range prs {
			if ctx.Err() != nil {
				break
			}
			lastAttempted = localPRCursor{Owner: pr.RepoOwner, Repo: pr.RepoName, Number: pr.Number}
			item, ok := fetchLocalGHPRSnapshot(ctx, realGH, pr.RepoOwner, pr.RepoName, pr.Number)
			if !ok {
				continue
			}
			batch = append(batch, item)
		}
		// Always advance the cursor past the last attempted PR (even when
		// fetches fail) so persistently failing PRs yield to the rest of the
		// queue on the next tick.
		if lastAttempted.Number > 0 {
			d.advanceLocalPRCursor(wsID, lastAttempted)
		}
		if len(batch) == 0 {
			continue
		}
		syncCtx, syncCancel := context.WithTimeout(ctx, 10*time.Second)
		if err := d.client.SyncDaemonGitHubPRs(syncCtx, wsID, batch); err != nil {
			d.logger.Debug("local gh PR poll: sync failed", "workspace_id", wsID, "count", len(batch), "error", err)
		}
		syncCancel()
	}
}

func fetchLocalGHPRSnapshot(ctx context.Context, realGH, owner, repo string, number int32) (SyncGitHubPRItem, bool) {
	if owner == "" || repo == "" || number <= 0 {
		return SyncGitHubPRItem{}, false
	}
	cmdCtx, cancel := context.WithTimeout(ctx, localGHPRViewTimeout)
	defer cancel()
	cmd := exec.CommandContext(
		cmdCtx,
		realGH,
		"pr", "view", strconv.Itoa(int(number)),
		"-R", owner+"/"+repo,
		"--json", localGHPRJSONFields,
	)
	out, err := cmd.Output()
	if err != nil {
		return SyncGitHubPRItem{}, false
	}
	return ParseGHPRViewJSON(out, owner, repo)
}

// ParseGHPRViewJSON decodes `gh pr view --json ...` output into a normalized
// SyncGitHubPRItem ready for POST /api/daemon/workspaces/{id}/github/sync-prs.
// Check run normalization and rollup classification mirror ghsnapshot/snapshot.go
// so unknown or incomplete check conclusions never falsely report SUCCESS.
func ParseGHPRViewJSON(raw []byte, fallbackOwner, fallbackRepo string) (SyncGitHubPRItem, bool) {
	var payload struct {
		Number           int32  `json:"number"`
		Title            string `json:"title"`
		Body             string `json:"body"`
		State            string `json:"state"`
		IsDraft          bool   `json:"isDraft"`
		URL              string `json:"url"`
		HeadRefName      string `json:"headRefName"`
		HeadRefOid       string `json:"headRefOid"`
		CreatedAt        string `json:"createdAt"`
		UpdatedAt        string `json:"updatedAt"`
		MergedAt         string `json:"mergedAt"`
		ClosedAt         string `json:"closedAt"`
		Additions        int32  `json:"additions"`
		Deletions        int32  `json:"deletions"`
		ChangedFiles     int32  `json:"changedFiles"`
		Mergeable        string `json:"mergeable"`
		MergeStateStatus string `json:"mergeStateStatus"`
		Author           struct {
			Login string `json:"login"`
		} `json:"author"`
		StatusCheckRollup []struct {
			TypeName   string `json:"__typename"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			DetailsURL string `json:"detailsUrl"`
			Context    string `json:"context"`
			State      string `json:"state"`
			TargetURL  string `json:"targetUrl"`
		} `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Number <= 0 {
		return SyncGitHubPRItem{}, false
	}

	owner, repo := fallbackOwner, fallbackRepo
	if parsedOwner, parsedRepo, ok := parseOwnerRepoFromPRURL(payload.URL); ok {
		owner, repo = parsedOwner, parsedRepo
	}
	if owner == "" || repo == "" {
		return SyncGitHubPRItem{}, false
	}

	stateLower := strings.ToLower(strings.TrimSpace(payload.State))
	merged := stateLower == "merged" || strings.TrimSpace(payload.MergedAt) != ""
	normState := "open"
	switch {
	case merged:
		normState = "merged"
	case stateLower == "closed":
		normState = "closed"
	case payload.IsDraft:
		normState = "draft"
	}

	var checkRuns []SyncGitHubPRCheckRun
	for _, entry := range payload.StatusCheckRollup {
		isStatus := strings.EqualFold(entry.TypeName, "StatusContext") || (entry.Name == "" && entry.Context != "")
		if isStatus {
			name := strings.TrimSpace(entry.Context)
			if name == "" {
				continue
			}
			status, conclusion := normalizeLocalStatusContextState(entry.State)
			checkRuns = append(checkRuns, SyncGitHubPRCheckRun{
				Name:            name,
				Status:          status,
				Conclusion:      conclusion,
				DetailsURL:      strings.TrimSpace(entry.TargetURL),
				IsStatusContext: true,
			})
			continue
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			continue
		}
		checkRuns = append(checkRuns, SyncGitHubPRCheckRun{
			Name:       name,
			Status:     normalizeLocalCheckRunStatus(entry.Status),
			Conclusion: strings.ToLower(strings.TrimSpace(entry.Conclusion)),
			DetailsURL: strings.TrimSpace(entry.DetailsURL),
		})
	}

	rollupState := deriveLocalChecksRollup(checkRuns)

	htmlURL := strings.TrimSpace(payload.URL)
	if htmlURL == "" {
		htmlURL = fmt.Sprintf("https://github.com/%s/%s/pull/%d", owner, repo, payload.Number)
	}

	return SyncGitHubPRItem{
		RepoOwner:         owner,
		RepoName:          repo,
		Number:            payload.Number,
		Title:             payload.Title,
		Body:              payload.Body,
		State:             normState,
		Draft:             payload.IsDraft,
		Merged:            merged,
		HTMLURL:           htmlURL,
		Branch:            payload.HeadRefName,
		AuthorLogin:       payload.Author.Login,
		CreatedAt:         payload.CreatedAt,
		UpdatedAt:         payload.UpdatedAt,
		MergedAt:          payload.MergedAt,
		ClosedAt:          payload.ClosedAt,
		HeadSHA:           payload.HeadRefOid,
		Additions:         payload.Additions,
		Deletions:         payload.Deletions,
		ChangedFiles:      payload.ChangedFiles,
		Mergeable:         strings.ToUpper(strings.TrimSpace(payload.Mergeable)),
		MergeStateStatus:  strings.ToUpper(strings.TrimSpace(payload.MergeStateStatus)),
		ChecksRollupState: rollupState,
		CheckRuns:         checkRuns,
	}, true
}

// normalizeLocalCheckRunStatus mirrors ghsnapshot.normalizeRunStatus.
func normalizeLocalCheckRunStatus(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "COMPLETED":
		return "completed"
	case "IN_PROGRESS":
		return "in_progress"
	default:
		return "queued"
	}
}

// normalizeLocalStatusContextState mirrors ghsnapshot.normalizeStatusState.
func normalizeLocalStatusContextState(s string) (status, conclusion string) {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "SUCCESS":
		return "completed", "success"
	case "FAILURE":
		return "completed", "failure"
	case "ERROR":
		return "completed", "error"
	case "PENDING":
		return "in_progress", ""
	default: // EXPECTED and any unknown state stay non-terminal
		return "queued", ""
	}
}

// deriveLocalChecksRollup mirrors ghsnapshot's rollupConclusion semantics:
// only explicit passing conclusions (success, neutral, skipped) allow SUCCESS;
// any failure/cancelled/error wins FAILURE; any non-completed or unknown
// conclusion keeps the rollup PENDING.
func deriveLocalChecksRollup(runs []SyncGitHubPRCheckRun) string {
	if len(runs) == 0 {
		return ""
	}
	pending := false
	for _, r := range runs {
		if r.Status != "completed" {
			pending = true
			continue
		}
		switch r.Conclusion {
		case "failure", "cancelled", "timed_out", "action_required", "startup_failure", "stale", "error":
			return "FAILURE"
		case "success", "neutral", "skipped":
		default:
			pending = true
		}
	}
	if pending {
		return "PENDING"
	}
	return "SUCCESS"
}

func parseOwnerRepoFromPRURL(raw string) (owner, repo string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Hostname(), "github.com") {
		return "", "", false
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(parts) < 4 || parts[2] != "pull" || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}
