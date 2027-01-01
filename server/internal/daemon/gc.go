package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/daemon/processtree"
	"github.com/multica-ai/multica/server/internal/daemon/repocache"
	"github.com/multica-ai/multica/server/internal/issuestatus"
)

// reposDirName is the bare-repo cache directory inside the workspaces root.
// It is a sibling of the per-workspace task directories rather than one of
// them, so every walk over the root has to decide explicitly what to do with it.
const reposDirName = ".repos"

// gcLoop periodically scans local workspace directories and applies the
// configured retention policies.
func (d *Daemon) gcLoop(ctx context.Context) {
	if !d.cfg.GCEnabled {
		d.logger.Info("gc: disabled")
		return
	}
	d.logger.Info("gc: started",
		"interval", d.cfg.GCInterval,
		"ttl", d.cfg.GCTTL,
		"completed_task_ttl", d.cfg.GCCompletedTaskTTL,
		"superseded_task_ttl", d.cfg.GCSupersededTaskTTL,
		"require_pushed", d.cfg.GCRequirePushed,
		"unchanged_checkout_ttl", d.cfg.GCUnchangedCheckoutTTL,
		"idle_chat_checkout_ttl", d.cfg.GCIdleChatCheckoutTTL,
		"orphan_ttl", d.cfg.GCOrphanTTL,
		"artifact_ttl", d.cfg.GCArtifactTTL,
		"max_bytes", d.cfg.GCMaxBytes,
		"go_cache_max_bytes", d.cfg.GCGoCacheMaxBytes,
		"go_cache_dir_managed", d.goCacheDir != "",
		"disk_low_watermark", d.cfg.GCDiskLowWatermark,
		"disk_critical_watermark", d.cfg.GCDiskCriticalWatermark,
		"repo_ttl", d.cfg.GCRepoTTL,
		"repo_maintenance_enabled", d.cfg.GCRepoMaintenanceEnabled,
		"repo_prune_age", d.cfg.GCRepoMaintenancePruneAge,
		"artifact_patterns", d.cfg.GCArtifactPatterns,
		"managed_artifact_subpaths", execenv.ManagedReclaimableArtifactSubpaths(),
	)

	// Run once at startup after a short delay (let the daemon finish initializing).
	if err := sleepWithContext(ctx, 30*time.Second); err != nil {
		return
	}
	d.runGC(ctx)

	ticker := time.NewTicker(d.cfg.GCInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.runGC(ctx)
		}
	}
}

// gcStats accumulates byte counts and per-pattern hit counts for one GC cycle.
type gcStats struct {
	cleaned                  int // whole task dirs removed by a parent-lifecycle or completed-task policy
	orphaned                 int // whole task dirs removed (no meta / unreachable issue)
	skipped                  int // task dirs retained, possibly after partial cleanup
	localDirectoriesRetained int // local-directory task roots preserved for daemon logs and output
	codexHomesReclaimed      int // expired local-directory Codex homes removed without their linked stores
	checkoutsReclaimed       int // clean workdir/<repo> checkouts reclaimed while preserving envRoot logs/output/metadata
	artifactDirs             int // task dirs that had at least one artifact reclaimed
	artifactRemoved          int // count of removed artifact subdirs
	storesReclaimed          int // per-conversation Codex session stores reclaimed past their TTL
	claudeSessionsReclaimed  int // orphan Claude project transcript dirs reclaimed past their TTL
	// hermesMemoryStoresReclaimed is counted separately from storesReclaimed:
	// the two stores hold different things on different TTLs, so folding them
	// into one number would make either figure unreadable for an operator.
	hermesMemoryStoresReclaimed   int            // per-agent Hermes memory stores reclaimed past their TTL
	hermesSessionStoresReclaimed  int            // per-conversation Hermes session stores reclaimed past their TTL
	repoCachesReclaimed           int            // bare repo caches under .repos evicted past their TTL
	taskTempDirsReclaimed         int            // per-task temp dirs under the temp base reclaimed after their owning execution ended
	taskRootIndexEntriesReclaimed int            // abandoned stable-root records and unpublished entries reclaimed past the orphan TTL
	goCacheEntriesReclaimed       int            // least recently used entries evicted from the task Go build cache
	bytesReclaimed                int64          // total bytes freed in this cycle
	byPattern                     map[string]int // configured basename or managed path label -> reclaim count
}

// runGC performs a single GC scan across all workspace directories.
func (d *Daemon) runGC(ctx context.Context) {
	d.gcMu.Lock()
	defer d.gcMu.Unlock()
	d.runGCWithContext(ctx, newGCRunContext(false, d.cfg.GCMaxBytes, nil))
}

// runGCWithContext runs one GC cycle and returns the bytes it reclaimed.
func (d *Daemon) runGCWithContext(ctx context.Context, rc *gcRunContext) int64 {
	dryRun := rc != nil && rc.dryRun
	stats := &gcStats{byPattern: map[string]int{}}
	if !dryRun {
		// Build output is the cheapest thing on the disk to lose, so it goes
		// before anything a task directory holds. It lives outside
		// WorkspacesRoot, which neither the walk nor the quota below sees.
		var extraBytes int64
		if rc != nil {
			extraBytes = rc.diskShortfall
		}
		d.pruneTaskGoCache(ctx, extraBytes, stats)
	}

	root := d.cfg.WorkspacesRoot
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return stats.bytesReclaimed
		}
		if rc != nil && rc.report != nil {
			rc.report.Errors = append(rc.report.Errors, err.Error())
		}
		d.logger.Warn("gc: read workspaces root failed", "error", err)
		return stats.bytesReclaimed
	}

	for _, wsEntry := range entries {
		// Skip every daemon-internal dot directory, not just .repos. A
		// workspace directory is always a UUID, so a dot-prefixed entry is one
		// of our own caches. Walking .skill-cache as if it were a workspace
		// made its `v1` directory look like a task dir with no .gc_meta.json,
		// so the orphan path would delete the entire bundle cache once its
		// mtime went 72h without a new bundle. That reclaimed a few hundred KB
		// and cost a full re-download.
		if !wsEntry.IsDir() || strings.HasPrefix(wsEntry.Name(), ".") {
			continue
		}
		wsDir := filepath.Join(root, wsEntry.Name())
		d.gcWorkspaceWithContext(ctx, wsDir, stats, rc)
	}

	// If WorkspacesRoot still exceeds the configured soft disk ceiling, apply
	// tiered LRU eviction before pruning bare repo worktree refs so any
	// checkouts dropped under quota are pruned in the same cycle.
	d.enforceDiskQuota(ctx, root, rc, stats)

	if !dryRun {
		// Stable-root records are published before the physical env root so a
		// re-dispatch cannot choose a different readable path. If preparation never
		// reaches ClaimEnvRoot, no task directory exists for the normal GC walk to
		// reclaim. Bound those records separately, but only after the orphan grace
		// period and an authoritative terminal/not-found task check.
		rootRecordsRemoved, rootRecordsErr := execenv.PruneTaskRootIndex(root, d.cfg.GCOrphanTTL, time.Now(), func(_ string, taskID string) bool {
			if ctx.Err() != nil || d.client == nil {
				return false
			}
			status, statusErr := d.client.GetTaskGCCheck(ctx, taskID)
			if statusErr != nil {
				return isAccessNotFound(statusErr)
			}
			return isAgentTaskTerminal(status.Status)
		})
		if rootRecordsErr != nil {
			d.logger.Warn("gc: prune task root index failed", "error", rootRecordsErr)
		}
		stats.taskRootIndexEntriesReclaimed += rootRecordsRemoved
	}

	// Prune stale worktree references from all bare repo caches, then evict the
	// caches nothing needs anymore. These live outside any workspace directory
	// and are never reclaimed by the task walk above.
	d.pruneRepoWorktreesWithContext(ctx, root, stats, rc)

	if !dryRun {
		// Reclaim per-issue Codex session stores idle past their TTL. These live
		// under the shared ~/.codex home (outside WorkspacesRoot) so resume survives
		// the task GC, which means they need their own bounded lifecycle (MUL-4424).
		if storesRemoved, storeBytes := execenv.PruneCodexSessionStores(d.cfg.Profile, d.cfg.GCCodexSessionTTL, time.Now(), d.reserveStoreForDeletion, d.logger); storesRemoved > 0 {
			stats.storesReclaimed += storesRemoved
			stats.bytesReclaimed += storeBytes
		}

		// Same for per-agent Hermes memory stores: they outlive the task by design
		// (that is what fixes #6638), so a deleted agent's memory needs its own
		// bounded lifecycle. Retention is much longer than the Codex one — these are
		// a few markdown files, and reclaiming them is user-visible amnesia.
		if storesRemoved, storeBytes := execenv.PruneHermesMemoryStores(d.cfg.Profile, d.cfg.GCHermesMemoryTTL, time.Now(), d.reserveStoreForDeletion, d.logger); storesRemoved > 0 {
			stats.hermesMemoryStoresReclaimed += storesRemoved
			stats.bytesReclaimed += storeBytes
		}

		// And per-conversation Hermes session stores, which outlive the task for the
		// same reason (that is what fixes #6806) but hold transcripts rather than
		// notes — so they get the shorter, Codex-like retention.
		if storesRemoved, storeBytes := execenv.PruneHermesSessionStores(d.cfg.Profile, d.cfg.GCHermesSessionTTL, time.Now(), d.reserveStoreForDeletion, d.logger); storesRemoved > 0 {
			stats.hermesSessionStoresReclaimed += storesRemoved
			stats.bytesReclaimed += storeBytes
		}

		// Reclaim orphan Claude project transcript directories whose Multica
		// task working directory under WorkspacesRoot has already been removed.
		if claudeDir := resolveDefaultClaudeConfigDir(); claudeDir != "" && d.cfg.GCClaudeSessionTTL > 0 {
			if claudeRemoved, claudeBytes := PruneClaudeOrphanSessions(
				ctx,
				claudeDir,
				d.cfg.WorkspacesRoot,
				d.activeEnvRootsSnapshot(),
				d.cfg.GCClaudeSessionTTL,
				DefaultGCClaudeSessionGrace,
				time.Now(),
				claudeOrphanSweepMaxPerCycle,
				d.logger,
			); claudeRemoved > 0 {
				stats.claudeSessionsReclaimed += claudeRemoved
				stats.bytesReclaimed += claudeBytes
			}
		}

		// Reclaim per-task temp dirs whose owning execution is gone. These are the
		// agent process's TMPDIR and live under the system temp base, not under
		// WorkspacesRoot, so the task walk above has never seen them and the only
		// other thing that removes them is the RemoveAll runTask defers — which
		// does not run at all when the daemon is killed, and does not succeed when
		// a file inside is still open (#7364). Unlike every other pruner here this
		// one asks the kernel, not the clock: it removes a directory only once it
		// has acquired the .task_lock the owner would still be holding.
		if base, _, err := taskTempBaseDir(); err == nil {
			if tempRemoved, tempBytes := execenv.PruneTaskTempDirs(base, d.cfg.GCTaskTempLegacyTTL, time.Now(), d.logger); tempRemoved > 0 {
				stats.taskTempDirsReclaimed += tempRemoved
				stats.bytesReclaimed += tempBytes
			}
		}

		if stats.cleaned > 0 || stats.orphaned > 0 || stats.localDirectoriesRetained > 0 || stats.codexHomesReclaimed > 0 || stats.checkoutsReclaimed > 0 || stats.artifactDirs > 0 || stats.storesReclaimed > 0 || stats.claudeSessionsReclaimed > 0 || stats.hermesMemoryStoresReclaimed > 0 || stats.hermesSessionStoresReclaimed > 0 || stats.repoCachesReclaimed > 0 || stats.taskTempDirsReclaimed > 0 || stats.taskRootIndexEntriesReclaimed > 0 || stats.goCacheEntriesReclaimed > 0 {
			d.invalidateStorageCache()
			d.logger.Info("gc: cycle complete",
				"cleaned", stats.cleaned,
				"orphaned", stats.orphaned,
				"skipped", stats.skipped,
				"local_directories_retained", stats.localDirectoriesRetained,
				"codex_homes_reclaimed", stats.codexHomesReclaimed,
				"checkouts_reclaimed", stats.checkoutsReclaimed,
				"artifact_dirs", stats.artifactDirs,
				"artifact_removed", stats.artifactRemoved,
				"codex_session_stores_reclaimed", stats.storesReclaimed,
				"claude_orphan_sessions_reclaimed", stats.claudeSessionsReclaimed,
				"hermes_memory_stores_reclaimed", stats.hermesMemoryStoresReclaimed,
				"hermes_session_stores_reclaimed", stats.hermesSessionStoresReclaimed,
				"repo_caches_reclaimed", stats.repoCachesReclaimed,
				"task_temp_dirs_reclaimed", stats.taskTempDirsReclaimed,
				"task_root_index_entries_reclaimed", stats.taskRootIndexEntriesReclaimed,
				"go_cache_entries_reclaimed", stats.goCacheEntriesReclaimed,
				"bytes_reclaimed", stats.bytesReclaimed,
				"by_pattern", stats.byPattern,
			)
		}
	}
	return stats.bytesReclaimed
}

// gcWorkspace scans task directories inside a single workspace directory.
func (d *Daemon) gcWorkspace(ctx context.Context, wsDir string, stats *gcStats) {
	d.gcWorkspaceWithContext(ctx, wsDir, stats, nil)
}

func (d *Daemon) gcWorkspaceWithContext(ctx context.Context, wsDir string, stats *gcStats, rc *gcRunContext) {
	taskEntries, err := os.ReadDir(wsDir)
	if err != nil {
		d.logger.Warn("gc: read workspace dir failed", "dir", wsDir, "error", err)
		return
	}

	cleanedHere := 0
	issueCandidatesByWorkspace := make(map[string][]gcCandidate)
	parentCandidatesByWorkspace := make(map[string][]gcCandidate)
	for _, entry := range taskEntries {
		if ctx.Err() != nil {
			return
		}
		if !entry.IsDir() {
			continue
		}
		taskDir := filepath.Join(wsDir, entry.Name())
		if d.isActiveEnvRoot(taskDir) || d.environments.servesFrom(taskDir) {
			stats.skipped++
			if rc != nil && rc.report != nil {
				rc.report.SkippedActive++
			}
			continue
		}
		meta, metaErr := execenv.ReadGCMeta(taskDir)
		if metaErr == nil && meta.LocalDirectory {
			stats.localDirectoriesRetained++
		}
		if metaErr == nil {
			if workspaceID := strings.TrimSpace(meta.WorkspaceID); workspaceID != "" {
				candidate := gcCandidate{taskDir: taskDir, meta: meta}
				if meta.Kind == execenv.GCKindIssue && strings.TrimSpace(meta.IssueID) != "" {
					issueCandidatesByWorkspace[workspaceID] = append(issueCandidatesByWorkspace[workspaceID], candidate)
					continue
				}
				if workspaceGCCheckID(meta) != "" {
					parentCandidatesByWorkspace[workspaceID] = append(parentCandidatesByWorkspace[workspaceID], candidate)
					continue
				}
			}
		}
		action, meta, removal := d.taskDirGCDecisionWithContext(ctx, taskDir, rc)
		cleanedHere += d.applyGCActionWithContext(ctx, taskDir, action, stats, meta, removal, rc)
	}
	workspaceIDs := make([]string, 0, len(issueCandidatesByWorkspace))
	for workspaceID := range issueCandidatesByWorkspace {
		workspaceIDs = append(workspaceIDs, workspaceID)
	}
	sort.Strings(workspaceIDs)
	for _, workspaceID := range workspaceIDs {
		cleanedHere += d.gcWorkspaceIssuesWithContext(ctx, workspaceID, issueCandidatesByWorkspace[workspaceID], stats, rc)
	}
	workspaceIDs = workspaceIDs[:0]
	for workspaceID := range parentCandidatesByWorkspace {
		workspaceIDs = append(workspaceIDs, workspaceID)
	}
	sort.Strings(workspaceIDs)
	for _, workspaceID := range workspaceIDs {
		cleanedHere += d.gcWorkspaceParentsWithContext(ctx, workspaceID, parentCandidatesByWorkspace[workspaceID], stats, rc)
	}

	// Remove the workspace directory itself if it's now empty.
	if cleanedHere > 0 && (rc == nil || !rc.dryRun) {
		remaining, _ := os.ReadDir(wsDir)
		if len(remaining) == 0 {
			os.Remove(wsDir)
		}
	}
}

const issueGCBatchSize = 500

type gcCandidate struct {
	taskDir string
	meta    *execenv.GCMeta
}

// gcWorkspaceIssues resolves all issue-backed task dirs with a bounded number
// of workspace-level requests. Multiple task dirs for the same issue share one
// result. The client transparently falls back to the legacy per-issue endpoint
// when it is connected to an older server.
func (d *Daemon) gcWorkspaceIssues(ctx context.Context, workspaceID string, candidates []gcCandidate, stats *gcStats) int {
	return d.gcWorkspaceIssuesWithContext(ctx, workspaceID, candidates, stats, nil)
}

func (d *Daemon) gcWorkspaceIssuesWithContext(ctx context.Context, workspaceID string, candidates []gcCandidate, stats *gcStats, rc *gcRunContext) int {
	if len(candidates) == 0 {
		return 0
	}

	results := make(map[string]IssueGCCheckResult)
	if d.client != nil {
		for _, batch := range issueGCRequestBatches(candidates, d.cfg.GCSupersededTaskTTL > 0) {
			if ctx.Err() != nil {
				break
			}
			chunkResults, err := d.client.GetIssueGCChecks(ctx, workspaceID, batch.issueIDs, batch.taskIDs...)
			if err != nil {
				d.logger.Warn("gc: batch issue check failed",
					"workspace", workspaceID,
					"count", len(batch.issueIDs),
					"error", err,
				)
				continue
			}
			for issueID, result := range chunkResults {
				result.SupersededTaskIDs = append(results[issueID].SupersededTaskIDs, result.SupersededTaskIDs...)
				results[issueID] = result
			}
		}
	}

	cleaned := 0
	for i, candidate := range candidates {
		if ctx.Err() != nil {
			stats.skipped += len(candidates) - i
			break
		}
		issueID := strings.TrimSpace(candidate.meta.IssueID)
		result, ok := results[issueID]
		if !ok || result.Err != nil {
			// No usable parent answer means no whole-directory deletion. Exact
			// caches and expired local Codex homes use task completion instead.
			action := d.applyLocalDirectoryGCOverride(candidate.taskDir, candidate.meta, gcActionSkip)
			action = d.applyManagedArtifactFallback(candidate.taskDir, candidate.meta, action)
			cleaned += d.applyGCActionWithContext(ctx, candidate.taskDir, action, stats, candidate.meta, gcRemovalDetails{}, rc)
			continue
		}
		if rc != nil && result.Found {
			if terminal, recognized := issueGCLifecycle(result); terminal && recognized {
				rc.terminalTaskDirs[candidate.taskDir] = true
			}
		}
		action, removal := d.gcDecisionIssueResultContext(ctx, candidate.taskDir, candidate.meta, result)
		action = d.applyLocalDirectoryGCOverride(candidate.taskDir, candidate.meta, action)
		action = d.applyManagedArtifactFallback(candidate.taskDir, candidate.meta, action)
		cleaned += d.applyGCActionWithContext(ctx, candidate.taskDir, action, stats, candidate.meta, removal, rc)
	}
	return cleaned
}

// workspaceGCBatchSize caps each ID list of one workspace gc-check request.
const workspaceGCBatchSize = 500

// workspaceGCCheckID returns the parent record ID the workspace gc-check batch
// resolves for a chat, autopilot run, or quick-create task dir, and "" for
// every other kind or a dir whose meta lacks the ID.
func workspaceGCCheckID(meta *execenv.GCMeta) string {
	switch meta.Kind {
	case execenv.GCKindChat:
		return strings.TrimSpace(meta.ChatSessionID)
	case execenv.GCKindAutopilotRun:
		return strings.TrimSpace(meta.AutopilotRunID)
	case execenv.GCKindQuickCreate:
		return strings.TrimSpace(meta.TaskID)
	default:
		return ""
	}
}

// gcWorkspaceParentsWithContext resolves a workspace's chat, autopilot run, and
// quick-create task dirs the way gcWorkspaceIssuesWithContext resolves issue
// dirs: one workspace-level request per batch instead of one per dir, then the
// same per-kind decision the per-dir path makes. Dirs sharing a parent share
// one result. A failed batch leaves its dirs without an answer, which skips
// whole-directory removal for this cycle rather than fanning out.
func (d *Daemon) gcWorkspaceParentsWithContext(ctx context.Context, workspaceID string, candidates []gcCandidate, stats *gcStats, rc *gcRunContext) int {
	if len(candidates) == 0 {
		return 0
	}

	idsByKind := make(map[execenv.GCMetaKind][]string, 3)
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		id := workspaceGCCheckID(candidate.meta)
		key := string(candidate.meta.Kind) + "/" + id
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		idsByKind[candidate.meta.Kind] = append(idsByKind[candidate.meta.Kind], id)
	}
	chatIDs := idsByKind[execenv.GCKindChat]
	runIDs := idsByKind[execenv.GCKindAutopilotRun]
	taskIDs := idsByKind[execenv.GCKindQuickCreate]

	results := WorkspaceGCCheckResults{
		ChatSessions:  make(map[string]GCCheckResult, len(chatIDs)),
		AutopilotRuns: make(map[string]GCCheckResult, len(runIDs)),
		Tasks:         make(map[string]GCCheckResult, len(taskIDs)),
	}
	if d.client != nil {
		for start := 0; start < max(len(chatIDs), len(runIDs), len(taskIDs)); start += workspaceGCBatchSize {
			if ctx.Err() != nil {
				break
			}
			req := WorkspaceGCCheckRequest{
				ChatSessionIDs:  workspaceGCBatchChunk(chatIDs, start),
				AutopilotRunIDs: workspaceGCBatchChunk(runIDs, start),
				TaskIDs:         workspaceGCBatchChunk(taskIDs, start),
			}
			chunkResults, err := d.client.GetWorkspaceGCChecks(ctx, workspaceID, req)
			if err != nil {
				d.logger.Warn("gc: batch workspace check failed",
					"workspace", workspaceID,
					"chat_sessions", len(req.ChatSessionIDs),
					"autopilot_runs", len(req.AutopilotRunIDs),
					"tasks", len(req.TaskIDs),
					"error", err,
				)
				continue
			}
			maps.Copy(results.ChatSessions, chunkResults.ChatSessions)
			maps.Copy(results.AutopilotRuns, chunkResults.AutopilotRuns)
			maps.Copy(results.Tasks, chunkResults.Tasks)
		}
	}

	cleaned := 0
	for i, candidate := range candidates {
		if ctx.Err() != nil {
			stats.skipped += len(candidates) - i
			break
		}
		// No usable parent answer means no whole-directory deletion; the
		// overrides below still allow cache cleanup, as on the per-dir path.
		action, removal := gcActionSkip, gcRemovalDetails{}
		id := workspaceGCCheckID(candidate.meta)
		switch candidate.meta.Kind {
		case execenv.GCKindChat:
			if result, ok := results.ChatSessions[id]; ok && result.Err == nil {
				action, removal = d.gcDecisionChatResult(ctx, candidate.taskDir, candidate.meta, result, rc)
			}
		case execenv.GCKindAutopilotRun:
			if result, ok := results.AutopilotRuns[id]; ok && result.Err == nil {
				action, removal = d.gcDecisionAutopilotRunResult(candidate.taskDir, result, rc)
			}
		case execenv.GCKindQuickCreate:
			if result, ok := results.Tasks[id]; ok && result.Err == nil {
				action, removal = d.gcDecisionQuickCreateResult(candidate.taskDir, result, rc)
			}
		}
		action = d.applyLocalDirectoryGCOverride(candidate.taskDir, candidate.meta, action)
		action = d.applyManagedArtifactFallback(candidate.taskDir, candidate.meta, action)
		cleaned += d.applyGCActionWithContext(ctx, candidate.taskDir, action, stats, candidate.meta, removal, rc)
	}
	return cleaned
}

func workspaceGCBatchChunk(ids []string, start int) []string {
	if start >= len(ids) {
		return nil
	}
	return ids[start:min(start+workspaceGCBatchSize, len(ids))]
}

// applyGCAction performs one decision and updates cycle stats. Each mutation
// atomically reserves the env root because a task can start while the server
// reconciliation request is in flight.
func (d *Daemon) applyGCAction(ctx context.Context, taskDir string, action gcAction, stats *gcStats) int {
	return d.applyGCActionWithContext(ctx, taskDir, action, stats, nil, gcRemovalDetails{}, nil)
}

func (d *Daemon) applyGCActionWithChatMeta(ctx context.Context, taskDir string, action gcAction, stats *gcStats, checkedMeta *execenv.GCMeta, removal gcRemovalDetails) int {
	return d.applyGCActionWithContext(ctx, taskDir, action, stats, checkedMeta, removal, nil)
}

func (d *Daemon) applyGCActionWithContext(ctx context.Context, taskDir string, action gcAction, stats *gcStats, checkedMeta *execenv.GCMeta, removal gcRemovalDetails, rc *gcRunContext) int {
	if ctx.Err() != nil {
		stats.skipped++
		return 0
	}
	dryRun := rc != nil && rc.dryRun
	if action != gcActionSkip {
		if _, err := d.gcTaskDirOwner(taskDir); err != nil {
			d.warnUnownedTaskDir(taskDir, err)
			stats.skipped++
			return 0
		}
		if !dryRun {
			release, ok := d.reserveEnvRootForGC(taskDir)
			if !ok {
				stats.skipped++
				if rc != nil && rc.report != nil {
					rc.report.SkippedActive++
				}
				return 0
			}
			defer release()
			if d.environments.servesFrom(taskDir) {
				stats.skipped++
				if rc != nil && rc.report != nil {
					rc.report.SkippedActive++
				}
				return 0
			}
			// Re-read provenance after taking the exclusion lock so a concurrent
			// reset cannot change ownership between validation and mutation.
			if _, err := d.gcTaskDirOwner(taskDir); err != nil {
				d.warnUnownedTaskDir(taskDir, err)
				stats.skipped++
				return 0
			}
		}
	}
	bytesBefore := stats.bytesReclaimed
	removedBefore := stats.artifactRemoved
	if (action == gcActionClean || action == gcActionOrphan) &&
		(d.cfg.GCRequirePushed || removal.requirePushed) && d.retainForGitWork(ctx, taskDir) {
		action = gcActionSkip
		if checkedMeta != nil && d.cfg.GCArtifactTTL > 0 && !checkedMeta.CompletedAt.IsZero() && time.Since(checkedMeta.CompletedAt) > d.cfg.GCArtifactTTL {
			action = gcActionCleanArtifacts
		}
	}
	switch action {
	case gcActionClean, gcActionOrphan:
		if dryRun {
			bytes, err := dirSizeContext(ctx, taskDir)
			if err != nil {
				stats.skipped++
				return 0
			}
			rc.plannedRemovedDirs[taskDir] = true
			reason := removal.reason
			if reason == "" {
				reason = "task directory retention expired"
			}
			rc.report.record(ManualGCItem{
				Path:   taskDir,
				Action: "remove_task_dir",
				Reason: reason,
				Bytes:  bytes,
			})
			return 1
		}
		var stillSafe func() bool
		if action == gcActionClean && removal.verifyMergedBeforeClean {
			ask, known := splitMergedPRHeads(d.mergedPRHeadsFor(taskDir))
			if !d.reverifyMergedTaskDirLocked(ctx, taskDir, checkedMeta, ask) {
				stats.skipped++
				return 0
			}
			stillSafe = func() bool { return d.reverifyMergedTaskDirLocked(ctx, taskDir, checkedMeta, known) }
		}
		bytes, removed := d.cleanTaskDirIf(taskDir, stillSafe)
		if !removed {
			stats.skipped++
			return 0
		}
		if action == gcActionOrphan {
			stats.orphaned++
		} else {
			stats.cleaned++
		}
		stats.bytesReclaimed += bytes
		if rc != nil {
			rc.plannedRemovedDirs[taskDir] = true
			reason := removal.reason
			if reason == "" {
				reason = "task directory retention expired"
			}
			rc.report.record(ManualGCItem{
				Path:   taskDir,
				Action: "remove_task_dir",
				Reason: reason,
				Bytes:  bytes,
			})
		}
		attrs := []any{"dir", taskDir, "bytes_reclaimed", bytes, "reason", removal.reason}
		if removal.retention > 0 {
			attrs = append(attrs, "retention", removal.retention)
		}
		if removal.status != "" {
			attrs = append(attrs, "status", removal.status)
		}
		if checkedMeta != nil {
			attrs = append(attrs, "kind", string(checkedMeta.Kind))
			switch checkedMeta.Kind {
			case execenv.GCKindIssue:
				attrs = append(attrs, "issue", checkedMeta.IssueID)
			case execenv.GCKindChat:
				attrs = append(attrs, "chat_session", checkedMeta.ChatSessionID)
			case execenv.GCKindAutopilotRun:
				attrs = append(attrs, "autopilot_run", checkedMeta.AutopilotRunID)
			case execenv.GCKindQuickCreate:
				attrs = append(attrs, "task", checkedMeta.TaskID)
			case execenv.GCKindDoc:
				attrs = append(attrs, "doc", checkedMeta.DocID)
			}
		}
		d.logger.Info("gc: removed", attrs...)
		return 1
	case gcActionCleanArtifacts:
		matcher := newArtifactMatcher(d.cfg.GCArtifactPatterns, execenv.ManagedReclaimableArtifactSubpaths())
		removed, bytes, perPattern, _, removedPaths := d.sweepTaskArtifactsWithMode(ctx, taskDir, matcher, dryRun)
		if !dryRun {
			recordArtifactCleanup(stats, removed, bytes, perPattern)
		} else if removed > 0 {
			for p, sz := range removedPaths {
				rc.dryRunArtifactByte[p] = sz
			}
		}
		if rc != nil && removed > 0 {
			rc.report.record(ManualGCItem{
				Path:          taskDir,
				Action:        "remove_artifacts",
				Reason:        "artifact retention expired",
				Bytes:         bytes,
				PatternCounts: perPattern,
			})
		}
		stats.skipped++ // task dir itself preserved
	case gcActionCleanChatArtifacts:
		if dryRun {
			matcher := newArtifactMatcher(d.cfg.GCArtifactPatterns, execenv.ManagedReclaimableArtifactSubpaths())
			removed, bytes, perPattern, _, removedPaths := d.sweepTaskArtifactsWithMode(ctx, taskDir, matcher, true)
			if removed > 0 {
				for p, sz := range removedPaths {
					rc.dryRunArtifactByte[p] = sz
				}
				rc.report.record(ManualGCItem{
					Path:          taskDir,
					Action:        "remove_artifacts",
					Reason:        "idle chat artifact cleanup",
					Bytes:         bytes,
					PatternCounts: perPattern,
				})
			}
		} else {
			prevBytes := stats.bytesReclaimed
			prevRemoved := stats.artifactRemoved
			d.cleanIdleChatArtifacts(ctx, taskDir, checkedMeta, stats)
			if rc != nil && stats.artifactRemoved > prevRemoved {
				rc.report.record(ManualGCItem{
					Path:   taskDir,
					Action: "remove_artifacts",
					Reason: "idle chat artifact cleanup",
					Bytes:  stats.bytesReclaimed - prevBytes,
				})
			}
		}
		stats.skipped++ // task dir itself preserved
	case gcActionCleanManagedArtifacts:
		if dryRun {
			matcher := newArtifactMatcher(nil, execenv.ManagedReclaimableArtifactSubpaths())
			removed, bytes, perPattern, _, removedPaths := d.sweepTaskArtifactsWithMode(ctx, taskDir, matcher, true)
			if removed > 0 {
				for p, sz := range removedPaths {
					rc.dryRunArtifactByte[p] = sz
				}
				rc.report.record(ManualGCItem{
					Path:          taskDir,
					Action:        "remove_artifacts",
					Reason:        "managed artifact cache cleanup",
					Bytes:         bytes,
					PatternCounts: perPattern,
				})
			}
		} else {
			removed, bytes, perPattern := d.cleanManagedTaskArtifacts(taskDir)
			recordArtifactCleanup(stats, removed, bytes, perPattern)
			if rc != nil && removed > 0 {
				rc.report.record(ManualGCItem{
					Path:          taskDir,
					Action:        "remove_artifacts",
					Reason:        "managed artifact cache cleanup",
					Bytes:         bytes,
					PatternCounts: perPattern,
				})
			}
		}
		stats.skipped++ // task dir itself preserved
	case gcActionCleanWorkdirCheckouts:
		d.applyCleanWorkdirCheckouts(ctx, taskDir, checkedMeta, removal, stats, rc, dryRun)
		stats.skipped++ // envRoot logs/output/metadata preserved
	case gcActionCleanIdleChatCheckouts:
		d.applyCleanIdleChatCheckouts(ctx, taskDir, checkedMeta, removal, stats, rc, dryRun)
		stats.skipped++ // chat metadata and history preserved
	case gcActionCleanCodexHome:
		if !dryRun {
			d.cleanLocalCodexHome(taskDir, stats)
			// The completed-task TTL can be configured shorter than the artifact
			// TTL. Removing the home must not accelerate other artifact cleanup.
			meta, err := execenv.ReadGCMeta(taskDir)
			if err == nil && d.cfg.GCArtifactTTL > 0 && !meta.CompletedAt.IsZero() && time.Since(meta.CompletedAt) > d.cfg.GCArtifactTTL {
				removed, bytes, perPattern := d.cleanTaskArtifacts(ctx, taskDir, d.cfg.GCArtifactPatterns)
				recordArtifactCleanup(stats, removed, bytes, perPattern)
			}
		}
		stats.skipped++ // daemon logs and output are retained
	default:
		stats.skipped++
	}
	if !dryRun && stats.artifactRemoved > removedBefore {
		if meta, err := execenv.ReadGCMeta(taskDir); err == nil && meta.LocalDirectory {
			d.logger.Info("gc: local task directory retained after cache cleanup", "dir", taskDir,
				"reason", "local directory policy preserves daemon logs and output",
				"bytes_reclaimed", stats.bytesReclaimed-bytesBefore)
		}
	}
	return 0
}

func (d *Daemon) applyCleanWorkdirCheckouts(ctx context.Context, taskDir string, checked *execenv.GCMeta, removal gcRemovalDetails, stats *gcStats, rc *gcRunContext, dryRun bool) {
	meta, err := execenv.ReadGCMeta(taskDir)
	if err != nil || meta.LocalDirectory || meta.CompletedAt.IsZero() {
		return
	}
	if checked != nil && !meta.CompletedAt.Equal(checked.CompletedAt) {
		return
	}
	idle := time.Since(meta.CompletedAt)
	allowMerged := d.cfg.GCTTL > 0 && idle > d.cfg.GCTTL
	allowUnchanged := d.cfg.GCUnchangedCheckoutTTL > 0 && idle > d.cfg.GCUnchangedCheckoutTTL
	if !allowMerged && !allowUnchanged {
		return
	}
	items, bytes := d.cleanWorkdirCheckouts(ctx, taskDir, func(s checkoutGitState) bool {
		return (allowUnchanged && s == checkoutStateUnchanged) || (allowMerged && s == checkoutStateMerged)
	}, dryRun)
	if !dryRun {
		stats.checkoutsReclaimed += len(items)
		stats.bytesReclaimed += bytes
	}
	for _, item := range items {
		if removal.reason != "" {
			item.Reason = removal.reason + " (" + item.Reason + ")"
		}
		if rc != nil {
			rc.plannedCheckouts[item.Path] = true
			rc.report.record(item)
		}
	}
	// Also sweep remaining artifacts (e.g. managed caches or another retained
	// dirty checkout's build outputs) once GCArtifactTTL has elapsed.
	if d.cfg.GCArtifactTTL > 0 && idle > d.cfg.GCArtifactTTL {
		matcher := newArtifactMatcher(d.cfg.GCArtifactPatterns, execenv.ManagedReclaimableArtifactSubpaths())
		removed, artBytes, perPattern, _, removedPaths := d.sweepTaskArtifactsWithMode(ctx, taskDir, matcher, dryRun)
		if !dryRun {
			recordArtifactCleanup(stats, removed, artBytes, perPattern)
		} else if removed > 0 {
			var netBytes int64
			for p, sz := range removedPaths {
				inRemovedCheckout := false
				for _, item := range items {
					if isPathWithin(item.Path, p) {
						inRemovedCheckout = true
						break
					}
				}
				if inRemovedCheckout {
					continue
				}
				rc.dryRunArtifactByte[p] = sz
				netBytes += sz
			}
			artBytes = netBytes
		}
		if rc != nil && removed > 0 && artBytes > 0 {
			rc.report.record(ManualGCItem{
				Path:          taskDir,
				Action:        "remove_artifacts",
				Reason:        "artifact retention expired",
				Bytes:         artBytes,
				PatternCounts: perPattern,
			})
		}
	}
}

func (d *Daemon) applyCleanIdleChatCheckouts(ctx context.Context, taskDir string, checked *execenv.GCMeta, removal gcRemovalDetails, stats *gcStats, rc *gcRunContext, dryRun bool) {
	meta, err := execenv.ReadGCMeta(taskDir)
	if err != nil || meta.Kind != execenv.GCKindChat || meta.LocalDirectory || meta.CompletedAt.IsZero() {
		return
	}
	if checked != nil && (meta.WorkspaceID != checked.WorkspaceID ||
		meta.ChatSessionID != checked.ChatSessionID ||
		meta.TaskID != checked.TaskID ||
		!meta.CompletedAt.Equal(checked.CompletedAt)) {
		return
	}
	if d.cfg.GCIdleChatCheckoutTTL <= 0 || time.Since(meta.CompletedAt) <= d.cfg.GCIdleChatCheckoutTTL {
		return
	}
	items, bytes := d.cleanWorkdirCheckouts(ctx, taskDir, func(s checkoutGitState) bool {
		return s.isCleanAndPushed()
	}, dryRun)
	if !dryRun {
		stats.checkoutsReclaimed += len(items)
		stats.bytesReclaimed += bytes
	}
	for _, item := range items {
		if removal.reason != "" {
			item.Reason = removal.reason + " (" + item.Reason + ")"
		}
		if rc != nil {
			rc.plannedCheckouts[item.Path] = true
			rc.report.record(item)
		}
	}
	if !dryRun && d.idleChatArtifactEligible(meta) {
		d.cleanIdleChatArtifacts(ctx, taskDir, meta, stats)
	}
}

func recordArtifactCleanup(stats *gcStats, removed int, bytes int64, perPattern map[string]int) {
	if removed == 0 {
		return
	}
	stats.artifactDirs++
	stats.artifactRemoved += removed
	stats.bytesReclaimed += bytes
	if stats.byPattern == nil {
		stats.byPattern = map[string]int{}
	}
	for pattern, count := range perPattern {
		stats.byPattern[pattern] += count
	}
}

type gcRemovalDetails struct {
	reason                  string
	status                  string
	retention               time.Duration
	verifyMergedBeforeClean bool
	requirePushed           bool
}

type gcAction int

const (
	gcActionSkip                   gcAction = iota
	gcActionClean                           // a parent-lifecycle or completed-task policy selected full cleanup
	gcActionOrphan                          // no meta or unknown issue and dir is old
	gcActionCleanArtifacts                  // task completed long enough ago; drop regenerable artifacts only
	gcActionCleanManagedArtifacts           // preserve the task and drop exact daemon-managed artifacts only
	gcActionCleanChatArtifacts              // sweep an idle chat once per completed run and artifact policy
	gcActionCleanCodexHome                  // expire a local-directory Codex home, preserving the task logbook
	gcActionCleanWorkdirCheckouts           // drop clean unchanged/merged workdir/<repo> checkouts, keeping logs/output
	gcActionCleanIdleChatCheckouts          // drop clean pushed workdir/<repo> checkouts on an idle active chat
)

// shouldCleanTaskDir decides whether a task directory should be removed.
// Dispatches on meta.Kind so chat / autopilot / quick-create tasks each
// follow the parent record that actually governs their lifecycle.
func (d *Daemon) shouldCleanTaskDir(ctx context.Context, taskDir string) gcAction {
	action, _, _ := d.taskDirGCDecision(ctx, taskDir)
	return action
}

func (d *Daemon) taskDirGCDecision(ctx context.Context, taskDir string) (gcAction, *execenv.GCMeta, gcRemovalDetails) {
	return d.taskDirGCDecisionWithContext(ctx, taskDir, nil)
}

func (d *Daemon) taskDirGCDecisionWithContext(ctx context.Context, taskDir string, rc *gcRunContext) (gcAction, *execenv.GCMeta, gcRemovalDetails) {
	// A task currently running on this env root must never be reclaimed —
	// not even on the done/cancelled or orphan-404 paths. A re-dispatched or
	// still-running task can reuse the prior workdir of an already-done issue
	// whose updated_at is older than the TTL (a task re-claim doesn't advance
	// updated_at), so the regular TTL check alone wouldn't notice the resumed
	// activity. A directory a running environment serves from is in use too.
	if d.isActiveEnvRoot(taskDir) || d.environments.servesFrom(taskDir) {
		return gcActionSkip, nil, gcRemovalDetails{}
	}

	meta, err := execenv.ReadGCMeta(taskDir)
	if err != nil {
		if _, ownerErr := d.gcTaskDirOwner(taskDir); ownerErr != nil {
			d.warnUnownedTaskDir(taskDir, ownerErr)
			return gcActionSkip, nil, gcRemovalDetails{}
		}
		action, removal := d.orphanByMTime(taskDir, "no meta")
		return action, nil, removal
	}

	action, removal := d.shouldCleanTaskDirForKindWithContext(ctx, taskDir, meta, rc)
	action = d.applyLocalDirectoryGCOverride(taskDir, meta, action)
	return d.applyManagedArtifactFallback(taskDir, meta, action), meta, removal
}

// applyManagedArtifactFallback upgrades a skip into managed-artifact cleanup
// once the task's own regenerable Codex cache is past GCArtifactTTL.
//
// Whether a task's *data* may be removed is a per-kind question: it depends on
// the parent record, and shouldCleanTaskDirForKind is what answers it. Whether
// the daemon's *own regenerable cache* may be reclaimed is not a per-kind
// question at all — codex-home/.sandbox-bin is a ~285 MiB copy of the Codex
// binary that the next run re-provisions on demand, whoever the parent is.
// Wiring that reclaim into the issue path alone (#5654) left every other kind
// holding the cache indefinitely; for chat that is genuinely unbounded, since a
// session stays "active" with no time limit and Desktop's chat is the main
// interactive surface (#6782).
//
// Deliberately a one-way upgrade from gcActionSkip. Clean and Orphan already
// remove strictly more than this, and applyLocalDirectoryGCOverride owns the
// demotions in the other direction — so this can only ever widen what a cycle
// reclaims, never narrow it.
//
// Note this also fires when the GC check API call itself failed (a transient
// network error resolves to gcActionSkip). That is intended: the cache is
// regenerable, so it does not need a confirmed parent record the way deleting
// task data does. The isActiveEnvRoot short-circuit above and the env-root
// reservation in applyGCAction still keep a running task's cache intact.
func (d *Daemon) applyManagedArtifactFallback(taskDir string, meta *execenv.GCMeta, action gcAction) gcAction {
	if action != gcActionSkip || d.cfg.GCArtifactTTL <= 0 {
		return action
	}
	// A zero CompletedAt means the task never reported completion through
	// WriteGCMeta. Leave those to the per-kind legacy handling rather than
	// guessing from an unrelated clock.
	if meta.CompletedAt.IsZero() || time.Since(meta.CompletedAt) <= d.cfg.GCArtifactTTL {
		return action
	}
	// completed_at never moves again for a task that stays non-terminal, so
	// without this the decision stays "reclaim" forever and every cycle pays
	// for a reservation and a removal pass that finds nothing. Racing a
	// re-provision here is harmless: the next cycle picks it up.
	if !hasManagedArtifact(taskDir) {
		return action
	}
	return gcActionCleanManagedArtifacts
}

func (d *Daemon) applyLocalDirectoryGCOverride(taskDir string, meta *execenv.GCMeta, action gcAction) gcAction {
	if !meta.LocalDirectory {
		return action
	}
	if d.localCodexHomeEligible(taskDir, meta) {
		return gcActionCleanCodexHome
	}
	// local_directory tasks keep their envRoot indefinitely so the user
	// can inspect output/ and logs/ for forensic context. The WorkDir is
	// the user's own path and lives outside taskDir. The envRoot contains
	// the daemon's durable logbook plus regenerable tool caches, so keep the
	// former while allowing cache cleanup and, after GCCompletedTaskTTL,
	// removal of the Codex home when its session history is stored elsewhere.
	//
	//   gcActionClean   → demote to artifact-pattern cleanup so envRoot
	//                     (and especially the logbook) survives.
	//   gcActionOrphan  → exact managed-artifact cleanup only; we don't ever
	//                     wipe a local_directory envRoot via the mtime path,
	//                     since the parent issue / chat record going away
	//                     should not collateral-delete the user's audit trail.
	//
	// Artifact cleanup remains disabled when GCArtifactTTL is explicitly zero.
	// gcActionCleanArtifacts, gcActionCleanManagedArtifacts, and gcActionSkip obey the
	// "no full envRoot RemoveAll" rule.
	if d.cfg.GCArtifactTTL <= 0 {
		return gcActionSkip
	}
	switch action {
	case gcActionClean:
		return gcActionCleanArtifacts
	case gcActionOrphan:
		return gcActionCleanManagedArtifacts
	case gcActionCleanWorkdirCheckouts:
		return gcActionCleanArtifacts
	case gcActionCleanIdleChatCheckouts:
		return gcActionCleanManagedArtifacts
	default:
		return action
	}
}

// shouldCleanTaskDirForKind runs the per-Kind dispatch without applying the
// local_directory override. Split out so shouldCleanTaskDir can intercept
// the result.
func (d *Daemon) shouldCleanTaskDirForKind(ctx context.Context, taskDir string, meta *execenv.GCMeta) (gcAction, gcRemovalDetails) {
	return d.shouldCleanTaskDirForKindWithContext(ctx, taskDir, meta, nil)
}

func (d *Daemon) shouldCleanTaskDirForKindWithContext(ctx context.Context, taskDir string, meta *execenv.GCMeta, rc *gcRunContext) (gcAction, gcRemovalDetails) {
	switch meta.Kind {
	case execenv.GCKindIssue:
		return d.gcDecisionIssueWithContext(ctx, taskDir, meta, rc)
	case execenv.GCKindChat:
		return d.gcDecisionChatWithContext(ctx, taskDir, meta, rc)
	case execenv.GCKindAutopilotRun:
		return d.gcDecisionAutopilotRunWithContext(ctx, taskDir, meta, rc)
	case execenv.GCKindQuickCreate:
		return d.gcDecisionQuickCreateWithContext(ctx, taskDir, meta, rc)
	case execenv.GCKindDoc:
		return d.gcDecisionDoc(taskDir, meta)
	default:
		// Unknown kind: fall back to mtime-based orphan cleanup so a future
		// daemon writing a kind we don't recognize doesn't get insta-wiped.
		return d.orphanByMTime(taskDir, "unknown kind")
	}
}

// orphanByMTime returns gcActionOrphan if the directory is older than
// GCOrphanTTL, gcActionSkip otherwise. Centralizes the "we have no parent
// record signal so just look at the disk" fallback used by every kind.
func (d *Daemon) orphanByMTime(taskDir, reason string) (gcAction, gcRemovalDetails) {
	info, err := os.Stat(taskDir)
	if err != nil {
		return gcActionSkip, gcRemovalDetails{}
	}
	if time.Since(info.ModTime()) > d.cfg.GCOrphanTTL {
		return gcActionOrphan, gcRemovalDetails{reason: reason, retention: d.cfg.GCOrphanTTL}
	}
	return gcActionSkip, gcRemovalDetails{}
}

// isAccessNotFound detects the 404 returned by gc-check endpoints. The same
// status covers "row deleted" and "daemon token can't see this workspace"
// (the requireDaemonWorkspaceAccess anti-enumeration shape), so callers
// can't tell the two apart from the response alone.
func isAccessNotFound(err error) bool {
	var reqErr *requestError
	return errors.As(err, &reqErr) && reqErr.StatusCode == http.StatusNotFound
}

func (d *Daemon) gcDecisionIssue(ctx context.Context, taskDir string, meta *execenv.GCMeta) (gcAction, gcRemovalDetails) {
	return d.gcDecisionIssueWithContext(ctx, taskDir, meta, nil)
}

func (d *Daemon) gcDecisionIssueWithContext(ctx context.Context, taskDir string, meta *execenv.GCMeta, rc *gcRunContext) (gcAction, gcRemovalDetails) {
	if strings.TrimSpace(meta.IssueID) == "" {
		return d.orphanByMTime(taskDir, "empty issue id")
	}
	if d.client == nil {
		return gcActionSkip, gcRemovalDetails{}
	}

	status, err := d.client.GetIssueGCCheck(ctx, meta.IssueID)
	if err != nil {
		if isAccessNotFound(err) {
			// 404 is ambiguous: server returns it for both "issue deleted"
			// and "daemon token has no access to the workspace". Fall back
			// to the mtime-gated orphan cleanup so a scoped-down token
			// can't instantly wipe dirs whose issues are still live.
			return d.orphanByMTime(taskDir, "issue not accessible")
		}
		return gcActionSkip, gcRemovalDetails{}
	}

	result := IssueGCCheckResult{
		ID:        meta.IssueID,
		Found:     true,
		Status:    status.Status,
		Category:  status.Category,
		UpdatedAt: status.UpdatedAt,
	}
	if rc != nil {
		if terminal, recognized := issueGCLifecycle(result); terminal && recognized {
			rc.terminalTaskDirs[taskDir] = true
		}
	}
	return d.gcDecisionIssueResultContext(ctx, taskDir, meta, result)
}

func (d *Daemon) gcDecisionIssueResult(taskDir string, meta *execenv.GCMeta, result IssueGCCheckResult) (gcAction, gcRemovalDetails) {
	return d.gcDecisionIssueResultContext(context.Background(), taskDir, meta, result)
}

func (d *Daemon) gcDecisionIssueResultContext(ctx context.Context, taskDir string, meta *execenv.GCMeta, result IssueGCCheckResult) (gcAction, gcRemovalDetails) {
	if !result.Found {
		return d.orphanByMTime(taskDir, "issue not accessible")
	}

	terminal, recognized := issueGCLifecycle(result)

	if terminal && time.Since(result.UpdatedAt) > d.cfg.GCTTL {
		return gcActionClean, gcRemovalDetails{reason: "terminal issue retention expired", status: result.Status, retention: d.cfg.GCTTL}
	}

	// Earlier reclamation of a superseded run always requires proof that no
	// checkout contains unpublished work, even when the general gate is off.
	if d.cfg.GCSupersededTaskTTL > 0 && !meta.LocalDirectory && recognized && meta.TaskID != "" &&
		!meta.CompletedAt.IsZero() && time.Since(meta.CompletedAt) > d.cfg.GCSupersededTaskTTL &&
		slices.Contains(result.SupersededTaskIDs, meta.TaskID) {
		return gcActionClean, gcRemovalDetails{reason: "superseded task retention expired", status: result.Status, retention: d.cfg.GCSupersededTaskTTL, requirePushed: true}
	}

	// Operators may opt into a hard retention bound for completed issue-task
	// environments even while the parent issue stays open. A successful parent
	// lookup with a recognized status is intentionally required: transient
	// network/auth failures and response drift keep data rather than turning an
	// unavailable or malformed status into a deletion signal.
	// The active-root guard and reservation protect concurrent reuse. User-owned
	// local_directory envs stay on the existing artifact-only policy so a shorter
	// completed-task TTL cannot make artifact cleanup happen early.
	if d.cfg.GCCompletedTaskTTL > 0 &&
		!meta.LocalDirectory &&
		!meta.CompletedAt.IsZero() &&
		recognized &&
		time.Since(meta.CompletedAt) > d.cfg.GCCompletedTaskTTL {
		return gcActionClean, gcRemovalDetails{reason: "completed task retention expired", status: result.Status, retention: d.cfg.GCCompletedTaskTTL}
	}

	// Git-aware early reclamation for non-terminal issues:
	// - Merged branches (clean working tree + commits merged into origin/<default>):
	//   reclaim after GCTTL (24h) instead of waiting for GCCompletedTaskTTL (14d).
	// - Unchanged read-only checkouts (clean working tree + zero new commits):
	//   reclaim only workdir/<repo> after GCUnchangedCheckoutTTL (24h) while
	//   preserving envRoot logs/ and output/.
	// Any Git error, lockfile, or dirty/unpushed state fails closed and falls
	// through to the existing conservative retention rules.
	if !meta.LocalDirectory && !meta.CompletedAt.IsZero() && recognized {
		idle := time.Since(meta.CompletedAt)
		canReclaimMerged := d.cfg.GCTTL > 0 && idle > d.cfg.GCTTL
		canReclaimUnchanged := d.cfg.GCUnchangedCheckoutTTL > 0 && idle > d.cfg.GCUnchangedCheckoutTTL
		if canReclaimMerged || canReclaimUnchanged {
			// Only the merged rule removes the whole task directory.
			repos := scanTaskWorkdir(ctx, taskDir, canReclaimMerged, d.mergedPRHeadsFor(taskDir))
			checkouts := repos.checkouts
			if len(checkouts) > 0 {
				if canReclaimMerged && !repos.hasNonCheckoutContent &&
					allCheckoutsMatch(checkouts, func(s checkoutGitState) bool {
						return s == checkoutStateMerged || s == checkoutStateUnchanged
					}) &&
					anyCheckoutMatches(checkouts, func(s checkoutGitState) bool {
						return s == checkoutStateMerged
					}) && repos.allCleanAndPushed() {
					return gcActionClean, gcRemovalDetails{
						reason:                  "merged branch retention expired",
						status:                  result.Status,
						retention:               d.cfg.GCTTL,
						verifyMergedBeforeClean: true,
					}
				}
				if anyCheckoutMatches(checkouts, func(s checkoutGitState) bool {
					return (canReclaimUnchanged && s == checkoutStateUnchanged) ||
						(canReclaimMerged && s == checkoutStateMerged)
				}) {
					retention := d.cfg.GCUnchangedCheckoutTTL
					if retention <= 0 {
						retention = d.cfg.GCTTL
					}
					return gcActionCleanWorkdirCheckouts, gcRemovalDetails{
						reason:    "unchanged or merged checkout retention expired",
						status:    result.Status,
						retention: retention,
					}
				}
			}
		}
	}

	if d.cfg.GCArtifactTTL > 0 && !meta.CompletedAt.IsZero() && time.Since(meta.CompletedAt) > d.cfg.GCArtifactTTL {
		return gcActionCleanArtifacts, gcRemovalDetails{}
	}

	// Old metadata may not have completed_at. Keep that case conservative:
	// after the metadata file itself has been idle for the longer orphan TTL,
	// reclaim only the exact daemon-managed cache. WriteGCMeta replaces this
	// file after every completed task, so a recent reuse refreshes the signal
	// even when activity below taskDir leaves the root directory mtime stale.
	if d.cfg.GCArtifactTTL > 0 && meta.CompletedAt.IsZero() {
		if age, ok := gcMetaFileAge(taskDir); ok && age > d.cfg.GCOrphanTTL {
			return gcActionCleanManagedArtifacts, gcRemovalDetails{}
		}
	}

	return gcActionSkip, gcRemovalDetails{}
}

// issueGCLifecycle answers the only two questions GC asks about a parent issue:
// is it terminal, and was the answer well-formed? Everything else about a
// status — parked, in review, blocked — is execution policy the daemon has no
// business reading.
//
// `category` is the real answer and wins whenever it is one of the four: those
// values cover a workspace's custom statuses too, so a `closed`-category custom
// status is terminal here without this binary knowing the key exists.
//
// A missing or unrecognized category — a server predating MUL-7364, a
// malformed response, a lifecycle value newer than this daemon — falls back to
// the legacy seven-value `status` enum, which the server keeps populated for
// exactly this reason and which fails closed on its own. Full cleanup is
// irreversible, so a lookup that did not really answer must not read as one.
func issueGCLifecycle(result IssueGCCheckResult) (terminal, recognized bool) {
	if issuestatus.IsCategory(result.Category) {
		return result.Category == issuestatus.CategoryDone || result.Category == issuestatus.CategoryClosed, true
	}
	return result.Status == issuestatus.Done || result.Status == issuestatus.Cancelled,
		isKnownIssueStatus(result.Status)
}

// isKnownIssueStatus is the pre-MUL-7364 fallback vocabulary: the seven
// built-in status keys, which is all the `status` field of a gc-check response
// may ever contain.
//
// Do not teach it about custom statuses or about the four lifecycle categories.
// An installed daemon has no catalog to resolve a custom key against, so the
// server projects every status back onto these seven for this field
// (issueGCWire in handler/daemon.go) precisely so daemons predating custom
// statuses keep making correct decisions against an upgraded server. A daemon
// that wants the lifecycle reads `category` instead — see issueGCLifecycle.
// Pinned by TestIssueGCChecksReportWireStatusNotRawCustomStatus.
func isKnownIssueStatus(status string) bool {
	switch status {
	case "backlog", "todo", "in_progress", "in_review", "done", "blocked", "cancelled":
		return true
	default:
		return false
	}
}

func gcMetaFileAge(taskDir string) (time.Duration, bool) {
	info, err := os.Stat(filepath.Join(taskDir, ".gc_meta.json"))
	if err != nil {
		return 0, false
	}
	return time.Since(info.ModTime()), true
}

func (d *Daemon) gcDecisionChat(ctx context.Context, taskDir string, meta *execenv.GCMeta) (gcAction, gcRemovalDetails) {
	return d.gcDecisionChatWithContext(ctx, taskDir, meta, nil)
}

func (d *Daemon) gcDecisionChatWithContext(ctx context.Context, taskDir string, meta *execenv.GCMeta, rc *gcRunContext) (gcAction, gcRemovalDetails) {
	if strings.TrimSpace(meta.ChatSessionID) == "" {
		return d.orphanByMTime(taskDir, "empty chat session id")
	}
	if d.client == nil {
		return gcActionSkip, gcRemovalDetails{}
	}

	result := d.client.chatSessionGCCheckResult(ctx, meta.ChatSessionID)
	if result.Err != nil {
		return gcActionSkip, gcRemovalDetails{}
	}
	return d.gcDecisionChatResult(ctx, taskDir, meta, result, rc)
}

func (d *Daemon) gcDecisionChatResult(ctx context.Context, taskDir string, meta *execenv.GCMeta, result GCCheckResult, rc *gcRunContext) (gcAction, gcRemovalDetails) {
	if !result.Found {
		// Not found means the chat_session row is gone — DeleteChatSession
		// is a real DELETE, so a hard delete propagates here as soon as
		// the user clicks the button. This is the strongest reclaim
		// signal we get and it's exactly acceptance criterion #3:
		// reclaim within one GC cycle (≤ GCInterval), not 72h.
		//
		// We don't gate on mtime: every chat_session_id in a meta file
		// was written by this daemon under its current token, together
		// with the workspace_id the batch lookup is scoped to, so there
		// is no cross-workspace probe to defend against.
		return gcActionClean, gcRemovalDetails{reason: "chat session not accessible (hard-deleted)"}
	}

	switch result.Status {
	case "active":
		// Reclaim clean, pushed repo checkouts on long-idle active chats while
		// preserving chat metadata and session history. Later turns re-run
		// `multica repo checkout` on demand.
		if !meta.LocalDirectory &&
			d.cfg.GCIdleChatCheckoutTTL > 0 &&
			!meta.CompletedAt.IsZero() &&
			time.Since(meta.CompletedAt) > d.cfg.GCIdleChatCheckoutTTL {
			checkouts, _ := inspectTaskWorkdirCheckouts(ctx, taskDir, d.mergedPRHeadsFor(taskDir))
			if anyCheckoutMatches(checkouts, func(s checkoutGitState) bool { return s.isCleanAndPushed() }) {
				return gcActionCleanIdleChatCheckouts, gcRemovalDetails{
					reason:    "idle active chat checkout retention expired",
					status:    result.Status,
					retention: d.cfg.GCIdleChatCheckoutTTL,
				}
			}
		}
		// Keep the workdir for the next message. In-place chats keep using
		// the exact daemon-managed cache fallback.
		if d.idleChatArtifactEligible(meta) {
			matcher := newArtifactMatcher(d.cfg.GCArtifactPatterns, execenv.ManagedReclaimableArtifactSubpaths())
			if !chatArtifactSweepRecorded(taskDir, chatArtifactSweepMarker(meta, matcher)) {
				return gcActionCleanChatArtifacts, gcRemovalDetails{}
			}
		}
		return gcActionSkip, gcRemovalDetails{}
	case "archived":
		if rc != nil {
			rc.terminalTaskDirs[taskDir] = true
		}
		if time.Since(result.UpdatedAt) > d.cfg.GCTTL {
			return gcActionClean, gcRemovalDetails{reason: "archived chat retention expired", status: result.Status, retention: d.cfg.GCTTL}
		}
	}
	return gcActionSkip, gcRemovalDetails{}
}

// gcDecisionDoc keeps a doc discussion env for the agent's next run on the
// doc. A doc has no end state, so the env goes once no run has used it for
// GCTTL; every run rewrites the meta, which restarts that clock.
func (d *Daemon) gcDecisionDoc(taskDir string, meta *execenv.GCMeta) (gcAction, gcRemovalDetails) {
	if strings.TrimSpace(meta.DocID) == "" || meta.CompletedAt.IsZero() {
		return d.orphanByMTime(taskDir, "incomplete doc meta")
	}
	idle := time.Since(meta.CompletedAt)
	if idle > d.cfg.GCTTL {
		return gcActionClean, gcRemovalDetails{reason: "idle doc env retention expired", retention: d.cfg.GCTTL}
	}
	if d.cfg.GCArtifactTTL > 0 && idle > d.cfg.GCArtifactTTL {
		return gcActionCleanArtifacts, gcRemovalDetails{}
	}
	return gcActionSkip, gcRemovalDetails{}
}

func (d *Daemon) gcDecisionAutopilotRun(ctx context.Context, taskDir string, meta *execenv.GCMeta) (gcAction, gcRemovalDetails) {
	return d.gcDecisionAutopilotRunWithContext(ctx, taskDir, meta, nil)
}

func (d *Daemon) gcDecisionAutopilotRunWithContext(ctx context.Context, taskDir string, meta *execenv.GCMeta, rc *gcRunContext) (gcAction, gcRemovalDetails) {
	if strings.TrimSpace(meta.AutopilotRunID) == "" {
		return d.orphanByMTime(taskDir, "empty autopilot run id")
	}
	if d.client == nil {
		return gcActionSkip, gcRemovalDetails{}
	}

	result := d.client.autopilotRunGCCheckResult(ctx, meta.AutopilotRunID)
	if result.Err != nil {
		return gcActionSkip, gcRemovalDetails{}
	}
	return d.gcDecisionAutopilotRunResult(taskDir, result, rc)
}

func (d *Daemon) gcDecisionAutopilotRunResult(taskDir string, result GCCheckResult, rc *gcRunContext) (gcAction, gcRemovalDetails) {
	if !result.Found {
		return d.orphanByMTime(taskDir, "autopilot run not accessible")
	}

	// Terminal states per the autopilot_run CHECK constraint:
	//   completed, failed, skipped — the run finished its own work.
	//   issue_created            — the run produced an issue task that owns
	//                              its own workdir; this run's workdir is
	//                              dead weight from here on.
	// Non-terminal: pending, running. Skip until they reach a terminal state
	// rather than trying to bound them by mtime — long autopilots are real.
	//
	// An autopilot run's workdir is never reused: unlike issue/chat tasks there
	// is no PriorWorkDir path that hands a later run the same directory, so every
	// run gets a fresh one. Whatever the run produced already lives server-side
	// (and an issue_created run handed its work to an issue task that owns its own
	// envRoot). So the moment the run reaches a terminal state the directory is
	// dead weight and we reclaim it immediately, without waiting out GCTTL — the
	// same reasoning gcDecisionQuickCreate applies to quick-create dirs. The
	// active-env-root short-circuit in shouldCleanTaskDir still protects a run
	// that is mid-flight, so this can't pull the rug from under live work.
	if isAutopilotRunTerminal(result.Status) {
		if rc != nil {
			rc.terminalTaskDirs[taskDir] = true
		}
		return gcActionClean, gcRemovalDetails{reason: "autopilot run finished", status: result.Status}
	}
	return gcActionSkip, gcRemovalDetails{}
}

// isAutopilotRunTerminal mirrors the run.status CHECK in
// migrations/042_autopilot.up.sql. Non-terminal states are pending/running;
// every other value the schema allows is a final resting state from the
// daemon's POV (the run is no longer producing work in this workdir).
func isAutopilotRunTerminal(status string) bool {
	switch status {
	case "completed", "failed", "skipped", "issue_created":
		return true
	default:
		return false
	}
}

func (d *Daemon) gcDecisionQuickCreate(ctx context.Context, taskDir string, meta *execenv.GCMeta) (gcAction, gcRemovalDetails) {
	return d.gcDecisionQuickCreateWithContext(ctx, taskDir, meta, nil)
}

func (d *Daemon) gcDecisionQuickCreateWithContext(ctx context.Context, taskDir string, meta *execenv.GCMeta, rc *gcRunContext) (gcAction, gcRemovalDetails) {
	if strings.TrimSpace(meta.TaskID) == "" {
		return d.orphanByMTime(taskDir, "empty task id")
	}
	if d.client == nil {
		return gcActionSkip, gcRemovalDetails{}
	}

	result := d.client.taskGCCheckResult(ctx, meta.TaskID)
	if result.Err != nil {
		return gcActionSkip, gcRemovalDetails{}
	}
	return d.gcDecisionQuickCreateResult(taskDir, result, rc)
}

func (d *Daemon) gcDecisionQuickCreateResult(taskDir string, result GCCheckResult, rc *gcRunContext) (gcAction, gcRemovalDetails) {
	if !result.Found {
		// Task row was hard-deleted, or token can't see it. Either way,
		// fall back to mtime-gated orphan to stay safe across scoped
		// tokens — same reasoning as the issue path.
		return d.orphanByMTime(taskDir, "task not accessible")
	}

	// Quick-create workdirs are not reused by the issue task that
	// LinkTaskToIssue eventually attaches — that issue gets its own
	// envRoot. So as soon as the quick-create task itself reaches a
	// terminal state we can reclaim the directory immediately, without
	// waiting for GCTTL. If the user wants to revisit, the linked issue
	// has the agent's output already.
	if isAgentTaskTerminal(result.Status) {
		if rc != nil {
			rc.terminalTaskDirs[taskDir] = true
		}
		return gcActionClean, gcRemovalDetails{reason: "quick-create task finished", status: result.Status}
	}
	return gcActionSkip, gcRemovalDetails{}
}

// isAgentTaskTerminal reports whether a value of agent_task_queue.status
// represents a final state. Mirrors the status enum used across the
// task service — see service/task.go for the canonical list.
func isAgentTaskTerminal(status string) bool {
	switch status {
	case "completed", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func (d *Daemon) warnUnownedTaskDir(taskDir string, err error) {
	if _, warned := d.gcUnownedWarnings.LoadOrStore(taskDir, struct{}{}); !warned {
		d.logger.Warn("gc: skipping directory without valid task ownership", "dir", taskDir, "error", err)
	}
}

// gcTaskDirOwner returns authoritative provenance only when both the marker
// and its position under WorkspacesRoot agree. Missing GC metadata is not
// ownership proof: partially prepared roots have .task_owner, while arbitrary
// user directories do not.
func (d *Daemon) gcTaskDirOwner(taskDir string) (*execenv.EnvRootOwner, error) {
	owner, err := execenv.ReadEnvRootOwner(taskDir)
	if err != nil {
		return nil, fmt.Errorf("read task owner: %w", err)
	}
	if owner == nil {
		return nil, errors.New("task owner is missing")
	}
	validated := *owner
	if validated.WorkspaceID == "" && validated.TaskID != "" {
		// Legacy owner markers contain only the task ID. Completion metadata can
		// supply the missing workspace identity without weakening the hard
		// requirement that a Prepare-time owner marker exists.
		meta, metaErr := execenv.ReadGCMeta(taskDir)
		if metaErr != nil || strings.TrimSpace(meta.WorkspaceID) == "" {
			return nil, errors.New("legacy task owner has no workspace identity or valid GC metadata")
		}
		validated.WorkspaceID = strings.TrimSpace(meta.WorkspaceID)
	}
	if err := execenv.ValidateEnvRootOwnerPath(d.cfg.WorkspacesRoot, taskDir, validated); err != nil {
		return nil, err
	}
	d.gcUnownedWarnings.Delete(taskDir)
	return &validated, nil
}

// stillOwnsTaskDir repeats the ownership proof right before something inside
// taskDir is removed. Measuring and inspecting take long enough for the
// directory to be replaced after an earlier proof, so every removal under a
// task directory calls this last, and stops working on taskDir if it fails.
func (d *Daemon) stillOwnsTaskDir(taskDir string) bool {
	if _, err := d.gcTaskDirOwner(taskDir); err != nil {
		d.warnUnownedTaskDir(taskDir, err)
		return false
	}
	return true
}

// cleanTaskDir removes a proven daemon-owned task directory and returns the
// reclaimed bytes for the removal log and cycle summary. A failed or
// refused removal reports removed=false.
func (d *Daemon) cleanTaskDir(taskDir string) (bytes int64, removed bool) {
	return d.cleanTaskDirIf(taskDir, nil)
}

// cleanTaskDirIf is cleanTaskDir for a removal before the retention ends.
// stillSafe repeats the check of the local work once the directory has been
// measured, so that files saved in the meantime are kept.
func (d *Daemon) cleanTaskDirIf(taskDir string, stillSafe func() bool) (bytes int64, removed bool) {
	// Measure and inspect first, prove ownership last. Both walk the entire
	// tree, which on a large task directory takes long enough for the validated
	// directory to be replaced underneath us — checking before them would hand
	// RemoveAll a path last proven ours tens of seconds earlier. This is the
	// defense-in-depth check, so it sits immediately before the removal.
	bytes = dirSize(taskDir)
	if stillSafe != nil && !stillSafe() {
		return 0, false
	}
	owner, ownerErr := d.gcTaskDirOwner(taskDir)
	if ownerErr != nil {
		d.logger.Warn("gc: refusing to remove unowned task directory", "dir", taskDir, "error", ownerErr)
		return 0, false
	}
	if err := execenv.RemoveCursorMcpAuthLink(taskDir, d.cfg.Profile); err != nil {
		d.logger.Warn("gc: remove cursor mcp auth link failed", "dir", taskDir, "error", err)
	}
	if err := d.removeDirAsyncOrSync(taskDir); err != nil {
		d.logger.Warn("gc: remove task dir failed", "dir", taskDir, "error", err)
		return 0, false
	}
	if err := execenv.RemoveRootDirRecord(d.cfg.WorkspacesRoot, taskDir, *owner); err != nil {
		d.logger.Warn("gc: remove stable task root record failed", "dir", taskDir, "error", err)
	}
	return bytes, true
}

// removeDirAsyncOrSync stages targetPath into `<WorkspacesRoot>/.gc-trash/`
// via atomic same-volume rename when trashManager is initialized, falling back
// to link-safe synchronous removal otherwise.
func (d *Daemon) removeDirAsyncOrSync(targetPath string) error {
	if d != nil && d.trash != nil {
		_, err := d.trash.Enqueue(targetPath)
		return err
	}
	return removeTreeLinkSafe(targetPath)
}

// linkedDirModes are the mode bits that mark a directory entry as a link to
// content the task does not own. Every task-directory walk that deletes or
// measures must refuse to descend through them: the per-task codex-home links
// the user's real skills, Codex session store and plugin cache into itself, so
// descending would put the GC inside the user's home.
//
// ModeSymlink alone is not enough on Windows. createDirLink falls back to a
// directory junction (mklink /J) when os.Symlink is denied — no Developer Mode
// — and since Go 1.23 os.Lstat reports a junction as ModeDir|ModeIrregular
// with no ModeSymlink bit, while its DirEntry still answers IsDir() == true.
// A ModeSymlink-only check therefore lets filepath.WalkDir walk straight into
// the link target.
const linkedDirModes = os.ModeSymlink | os.ModeIrregular

// cleanTaskArtifacts walks taskDir and deletes every directory whose basename
// matches one of patterns, plus exact daemon-managed artifact paths. Returns
// (removedCount, bytesReclaimed, perPattern).
//
// Safety contract:
//   - patterns are basename-only; entries with a path separator are dropped.
//   - .git subtrees are never descended into, so the agent's git history stays
//     intact even if a pattern would otherwise match.
//   - a basename-matched directory containing Git-tracked files is retained. Artifact
//     names are conventions, not proof that the repository treats the content
//     as regenerable; deleting tracked output mutates the agent's checkout.
//   - a basename-matched directory that is or contains a Git checkout is retained, even
//     when its containing repository does not track the nested checkout.
//     Exact daemon-managed cache paths keep their explicit regenerable contract,
//     consistent with cleanManagedTaskArtifacts.
//   - linked directories are skipped entirely — neither the link nor its
//     target is touched, so a malicious or stale link can't redirect the GC
//     outside the workdir. See linkedDirModes for what counts as a link.
//   - every removal target is verified to live inside taskDir, so a tampered
//     .gc_meta.json can't trick the daemon into deleting outside its sandbox.
func (d *Daemon) cleanTaskArtifacts(ctx context.Context, taskDir string, patterns []string) (removed int, bytes int64, perPattern map[string]int) {
	return d.cleanTaskArtifactsMatching(ctx, taskDir, newArtifactMatcher(patterns, execenv.ManagedReclaimableArtifactSubpaths()))
}

// cleanManagedTaskArtifacts removes the exact daemon-managed artifact subpaths
// under taskDir.
//
// The managed set is a list of exact relative paths, so these are addressed
// directly rather than searched for. Walking the whole task tree to find a
// directory whose location is already known costs a full repo checkout's worth
// of stat calls, and a task that stays non-terminal — an active chat session —
// pays it on every GC cycle for as long as it lives, long after the cache is
// gone. cleanTaskArtifacts still walks, because its basename patterns can match
// at any depth; this one has nothing to search for.
func (d *Daemon) cleanManagedTaskArtifacts(taskDir string) (removed int, bytes int64, perPattern map[string]int) {
	perPattern = map[string]int{}
	if taskDir == "" {
		return
	}
	absRoot, err := filepath.Abs(taskDir)
	if err != nil {
		return
	}
	for _, subpath := range execenv.ManagedReclaimableArtifactSubpaths() {
		rel, ok := safeRelativePath(subpath)
		if !ok {
			continue
		}
		target, ok := managedArtifactTarget(absRoot, rel)
		if !ok {
			continue
		}
		size := dirSize(target)
		if !d.stillOwnsTaskDir(taskDir) {
			return
		}
		if rmErr := os.RemoveAll(target); rmErr != nil {
			d.logger.Warn("gc: artifact remove failed", "path", target, "error", rmErr)
			continue
		}
		removed++
		bytes += size
		perPattern[managedArtifactPatternPrefix+filepath.ToSlash(rel)]++
		d.logger.Info("gc: artifact removed", "path", target, "bytes", size)
	}
	return
}

// managedArtifactTarget resolves one managed relative subpath under absRoot to
// an absolute path that is safe to remove, reporting false when there is
// nothing to reclaim.
//
// The tree walk this replaces refused to descend through symlinks and Windows
// junctions: the per-task codex-home links the user's real skills, Codex
// session store and plugin cache into itself, so following one would put
// RemoveAll inside the user's home. Addressing the path directly means every
// component between absRoot and the leaf has to be re-checked, not just the
// leaf. See linkedDirModes.
//
// Containment needs no separate check: safeRelativePath has already rejected
// absolute paths and anything that escapes upward, and filepath.Clean leaves no
// interior "..", so joining the components one at a time cannot leave absRoot.
func managedArtifactTarget(absRoot, rel string) (string, bool) {
	current := absRoot
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			// Already reclaimed, never created, or unreadable — all three mean
			// "nothing for this cycle to do".
			return "", false
		}
		if info.Mode()&linkedDirModes != 0 || !info.IsDir() {
			return "", false
		}
	}
	return current, true
}

// hasManagedArtifact reports whether any managed subpath is actually present.
// Without this the decision layer keeps returning gcActionCleanManagedArtifacts
// for a long-lived task whose completed_at never moves again, so every cycle
// takes an env-root reservation and logs a reclaim that removes nothing.
func hasManagedArtifact(taskDir string) bool {
	absRoot, err := filepath.Abs(taskDir)
	if err != nil {
		return false
	}
	for _, subpath := range execenv.ManagedReclaimableArtifactSubpaths() {
		rel, ok := safeRelativePath(subpath)
		if !ok {
			continue
		}
		if _, ok := managedArtifactTarget(absRoot, rel); ok {
			return true
		}
	}
	return false
}

func (d *Daemon) cleanTaskArtifactsMatching(ctx context.Context, taskDir string, matcher artifactMatcher) (removed int, bytes int64, perPattern map[string]int) {
	removed, bytes, perPattern, _ = d.sweepTaskArtifacts(ctx, taskDir, matcher)
	return
}

func (d *Daemon) sweepTaskArtifacts(ctx context.Context, taskDir string, matcher artifactMatcher) (removed int, bytes int64, perPattern map[string]int, complete bool) {
	removed, bytes, perPattern, complete, _ = d.sweepTaskArtifactsWithMode(ctx, taskDir, matcher, false)
	return
}

func (d *Daemon) sweepTaskArtifactsWithMode(ctx context.Context, taskDir string, matcher artifactMatcher, dryRun bool) (removed int, bytes int64, perPattern map[string]int, complete bool, removedPaths map[string]int64) {
	perPattern = map[string]int{}
	removedPaths = map[string]int64{}
	if taskDir == "" || ctx.Err() != nil {
		return
	}
	if len(matcher.basenames) == 0 && len(matcher.exactPaths) == 0 {
		complete = true
		return
	}

	absRoot, err := filepath.Abs(taskDir)
	if err != nil {
		return
	}

	complete = true
	walkErr := filepath.WalkDir(absRoot, func(path string, entry os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if err != nil {
			complete = false
			return nil // best-effort — keep walking
		}
		if path == absRoot {
			return nil
		}
		if !entry.IsDir() {
			return nil
		}
		// Never descend into .git — preserves agent commits even if a pattern
		// like "objects" would otherwise match.
		if entry.Name() == ".git" {
			return filepath.SkipDir
		}
		// Refuse to follow linked directories. WalkDir reports them as type
		// Dir on some platforms; lstat to be sure.
		info, statErr := os.Lstat(path)
		if statErr != nil {
			complete = false
			return nil
		}
		if info.Mode()&linkedDirModes != 0 {
			return filepath.SkipDir
		}
		pattern, ok := matcher.matchDirectory(absRoot, path, entry)
		if !ok {
			return nil
		}
		rel, relErr := filepath.Rel(absRoot, path)
		if relErr != nil {
			return relErr
		}
		if _, managed := matcher.exactPaths[rel]; !managed {
			preserve, preserveErr := artifactDirectoryNeedsPreservation(ctx, absRoot, path)
			if preserveErr != nil {
				// Fail closed. A malformed or temporarily unreadable checkout is not
				// evidence that a matched directory is safe to remove.
				d.logger.Warn("gc: artifact retained because git tracking could not be determined", "path", path, "error", preserveErr)
				complete = false
				return filepath.SkipDir
			}
			if preserve {
				if d.logger.Enabled(ctx, slog.LevelDebug) {
					retainedBytes, _ := dirSizeContext(ctx, path)
					d.logger.DebugContext(ctx, "gc: artifact directory retained to preserve git content", "path", path, "pattern", pattern, "retained_bytes", retainedBytes)
				}
				return filepath.SkipDir
			}
		}
		size, sizeErr := dirSizeContext(ctx, path)
		if sizeErr != nil {
			return sizeErr
		}
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if !dryRun {
			if !d.stillOwnsTaskDir(taskDir) {
				complete = false
				return filepath.SkipAll
			}
			if rmErr := d.removeDirAsyncOrSync(path); rmErr != nil {
				d.logger.Warn("gc: artifact remove failed", "path", path, "error", rmErr)
				complete = false
				return filepath.SkipDir
			}
			d.logger.Info("gc: artifact removed", "path", path, "bytes", size)
		}
		removed++
		bytes += size
		perPattern[pattern]++
		removedPaths[path] = size
		// Don't descend into the now-deleted (or previewed) subtree.
		return filepath.SkipDir
	})
	if walkErr != nil {
		d.logger.Warn("gc: artifact walk failed", "dir", taskDir, "error", walkErr)
	}
	complete = complete && walkErr == nil && ctx.Err() == nil
	return
}

// ambiguousArtifactPatterns lists generic directory basenames that are
// commonly regenerable build outputs when ignored by Git, but may also hold
// untracked source or release files in repositories that do not ignore them.
// Inside a Git checkout, these names require positive `.gitignore` confirmation
// (`git check-ignore`) before GC will remove them.
var ambiguousArtifactPatterns = map[string]struct{}{
	"dist":     {},
	"build":    {},
	"out":      {},
	"target":   {},
	"venv":     {},
	"coverage": {},
}

// artifactDirectoryNeedsPreservation protects tracked content, unignored
// ambiguous directories, and Git checkout boundaries. The index, not git
// status, decides whether content is tracked: a clean checkout containing a
// committed .next directory must stay. A nested checkout's files need not
// appear in the outer repository's index, so its metadata must also be checked
// before deleting the entire subtree.
func artifactDirectoryNeedsPreservation(ctx context.Context, taskRoot, artifactPath string) (bool, error) {
	if ctx.Err() != nil {
		return false, context.Cause(ctx)
	}
	absRoot, err := filepath.Abs(taskRoot)
	if err != nil {
		return false, err
	}
	absArtifact, err := filepath.Abs(artifactPath)
	if err != nil {
		return false, err
	}
	if !isPathWithin(absRoot, absArtifact) {
		return false, fmt.Errorf("artifact path escapes task root")
	}

	repoRoot, err := containingGitCheckout(absRoot, absArtifact)
	if err != nil {
		return false, err
	}
	if repoRoot == absArtifact {
		return true, nil // the removal target is itself an entire checkout
	}
	if repoRoot == "" {
		// Outside a Git checkout we have no `.gitignore` proof that a generic
		// directory name (`dist`, `build`, `out`, `target`, `venv`, `coverage`)
		// is regenerable rather than user/agent output. Fail closed.
		if _, ambiguous := ambiguousArtifactPatterns[filepath.Base(absArtifact)]; ambiguous {
			return true, nil
		}
	} else {
		rel, err := filepath.Rel(repoRoot, absArtifact)
		if err != nil {
			return false, fmt.Errorf("resolve artifact path relative to git checkout: %w", err)
		}
		if !isPathWithin(repoRoot, absArtifact) {
			return false, fmt.Errorf("artifact path is not below git checkout")
		}
		slashRel := filepath.ToSlash(rel)
		// -- ends option parsing, not pathspec magic. These are filesystem
		// paths, so names such as :(top)fixture must be interpreted literally.
		// NUL output also makes whitespace-only tracked names unambiguous.
		out, err := runGitGCReadOnlyCommandContext(ctx, repoRoot, "--literal-pathspecs", "ls-files", "-z", "--", slashRel)
		if err != nil {
			return false, fmt.Errorf("list tracked files below %s: %w", rel, err)
		}
		if out != "" {
			return true, nil
		}
		if _, ambiguous := ambiguousArtifactPatterns[filepath.Base(absArtifact)]; ambiguous {
			ignored, ignoreErr := gitPathIsIgnoredContext(ctx, repoRoot, slashRel)
			if ignoreErr != nil {
				return false, fmt.Errorf("check gitignore for %s: %w", rel, ignoreErr)
			}
			if !ignored {
				return true, nil
			}
		}
	}

	found := false
	err = filepath.WalkDir(absArtifact, func(path string, entry os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if err != nil {
			return err // an unreadable subtree cannot be proven safe to delete
		}
		if entry.Name() == ".git" {
			found = true // includes linked worktrees and damaged metadata
			return filepath.SkipAll
		}
		if entry.IsDir() {
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			if info.Mode()&linkedDirModes != 0 {
				return filepath.SkipDir
			}
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("inspect artifact subtree for git checkouts: %w", err)
	}
	return found, nil
}

// gitPathIsIgnoredContext reports whether slashRel (a directory relative to
// repoRoot) is matched by Git's ignore rules. `git check-ignore -q` exits 0
// when ignored, 1 when not ignored, and >=128 on fatal errors (which fail
// closed by returning an error).
func gitPathIsIgnoredContext(ctx context.Context, repoRoot, slashRel string) (bool, error) {
	if _, err := runGitGCReadOnlyCommandContext(ctx, repoRoot, "check-ignore", "-q", "--", slashRel+"/"); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// containingGitCheckout returns the nearest ancestor carrying Git worktree
// metadata without walking above taskRoot. Linked worktrees use a .git file;
// ordinary clones use a .git directory, so either shape is authoritative.
func containingGitCheckout(taskRoot, start string) (string, error) {
	current := filepath.Clean(start)
	for isPathWithin(taskRoot, current) {
		if _, err := os.Lstat(filepath.Join(current, ".git")); err == nil {
			return current, nil
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("inspect git metadata: %w", err)
		}
		if current == taskRoot {
			break
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return "", nil
}

func isPathWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// dirSize returns the total size of all regular files under root, in bytes.
// Linked content is not counted: os.RemoveAll would drop the link and leave
// the target, so counting it would overstate what a removal reclaims.
// Non-fatal: errors during the walk are ignored so callers can report a
// best-effort byte count without aborting the whole GC cycle.
func dirSize(root string) int64 {
	total, _ := dirSizeContext(context.Background(), root)
	return total
}

func dirSizeContext(ctx context.Context, root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, entry os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if err != nil {
			return nil
		}
		if entry.Type()&linkedDirModes != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total, err
}

const (
	gitCmdTimeout         = 30 * time.Second
	gitMaintenanceTimeout = 10 * time.Minute
	repoMaintenanceMarker = ".multica-maintenance-pending"
)

// pruneRepoWorktrees runs `git worktree prune` on all bare repos in the cache,
// then evicts the ones nothing needs anymore.
func (d *Daemon) pruneRepoWorktrees(workspacesRoot string, stats *gcStats) {
	d.pruneRepoWorktreesContext(context.Background(), workspacesRoot, stats)
}

func (d *Daemon) pruneRepoWorktreesContext(ctx context.Context, workspacesRoot string, stats *gcStats) {
	d.pruneRepoWorktreesWithContext(ctx, workspacesRoot, stats, nil)
}

func (d *Daemon) pruneRepoWorktreesWithContext(ctx context.Context, workspacesRoot string, stats *gcStats, rc *gcRunContext) {
	reposRoot := filepath.Join(workspacesRoot, reposDirName)
	wsEntries, err := os.ReadDir(reposRoot)
	if err != nil {
		return
	}

	dryRun := rc != nil && rc.dryRun
	for _, wsEntry := range wsEntries {
		if ctx.Err() != nil {
			return
		}
		if !wsEntry.IsDir() {
			continue
		}
		wsRepoDir := filepath.Join(reposRoot, wsEntry.Name())
		repoEntries, err := os.ReadDir(wsRepoDir)
		if err != nil {
			continue
		}
		for _, repoEntry := range repoEntries {
			if ctx.Err() != nil {
				return
			}
			if !repoEntry.IsDir() {
				continue
			}
			barePath := filepath.Join(wsRepoDir, repoEntry.Name())
			if !isBareRepo(barePath) {
				continue
			}
			if dryRun {
				d.previewEvictRepoCache(ctx, barePath, rc)
				continue
			}
			d.maintainRepoCacheWithContext(ctx, barePath, stats, rc)
		}
		// Drop the per-workspace directory once its last repo is gone.
		if !dryRun {
			if remaining, err := os.ReadDir(wsRepoDir); err == nil && len(remaining) == 0 {
				os.Remove(wsRepoDir)
			}
		}
	}
}

func (d *Daemon) maintainRepoCache(ctx context.Context, barePath string, stats *gcStats) {
	d.maintainRepoCacheWithContext(ctx, barePath, stats, nil)
}

func (d *Daemon) maintainRepoCacheWithContext(ctx context.Context, barePath string, stats *gcStats, rc *gcRunContext) {
	d.withRepoMaintenance(ctx, barePath, func(maintenanceCtx context.Context) {
		d.pruneWorktreeLocked(maintenanceCtx, barePath)
		if maintenanceCtx.Err() == nil {
			d.evictRepoCacheLockedWithContext(maintenanceCtx, barePath, stats, rc)
		}
	})
}

func (d *Daemon) previewEvictRepoCache(ctx context.Context, barePath string, rc *gcRunContext) {
	if d.cfg.GCRepoTTL <= 0 || d.repoBarePathIsLive(barePath) {
		return
	}
	paths, err := linkedWorktreePathsContext(ctx, barePath)
	if err != nil {
		return
	}
	// Count only worktrees that still exist on disk and are not already planned
	// for removal in this dry-run preview.
	remaining := 0
	for _, wt := range paths {
		if _, statErr := os.Stat(wt); os.IsNotExist(statErr) {
			continue
		}
		planned := false
		if rc != nil {
			if rc.plannedCheckouts[wt] {
				planned = true
			}
			for removedDir := range rc.plannedRemovedDirs {
				if isPathWithin(removedDir, wt) {
					planned = true
					break
				}
			}
		}
		if !planned {
			remaining++
		}
	}
	if remaining > 0 {
		return
	}
	lastUsed, ok := repocache.LastUsed(barePath)
	if !ok || time.Since(lastUsed) <= d.cfg.GCRepoTTL {
		return
	}
	bytes, err := dirSizeContext(ctx, barePath)
	if err != nil {
		return
	}
	if rc != nil {
		rc.report.record(ManualGCItem{
			Path:   barePath,
			Action: "evict_repo_cache",
			Reason: "detached bare repo cache retention expired",
			Bytes:  bytes,
		})
	}
}

// pruneWorktree runs only the maintenance half — prune stale worktrees and
// agent branches — without considering eviction.
func (d *Daemon) pruneWorktree(barePath string) {
	d.withRepoMaintenance(context.Background(), barePath, func(ctx context.Context) {
		d.pruneWorktreeLocked(ctx, barePath)
	})
}

type repoMaintenanceBackend interface {
	WithRepoMaintenance(context.Context, string, func(context.Context) error) (bool, error)
}

// withRepoMaintenance uses the cache's foreground-priority gate when
// available. The fallback preserves test/degraded backends that predate the
// optional interface without changing the repoCacheBackend contract.
func (d *Daemon) withRepoMaintenance(ctx context.Context, barePath string, fn func(context.Context)) {
	if cache, ok := d.repoCache.(repoMaintenanceBackend); ok {
		ran, err := cache.WithRepoMaintenance(ctx, barePath, func(maintenanceCtx context.Context) error {
			fn(maintenanceCtx)
			return nil
		})
		if err != nil && ctx.Err() == nil {
			d.logger.Warn("gc: repo maintenance lock failed", "repo", barePath, "error", err)
		}
		if !ran {
			d.logger.Debug("gc: repo maintenance skipped for foreground work", "repo", barePath)
		}
		return
	}
	d.withRepoLock(barePath, func() { fn(ctx) })
}

// withRepoLock serializes a mutation against Sync / CreateWorktree on the same
// bare repo. A daemon built without a repo cache (tests, degraded startup) has
// no lock to take and runs the work directly.
func (d *Daemon) withRepoLock(barePath string, fn func()) {
	if d.repoCache == nil {
		fn()
		return
	}
	if err := d.repoCache.WithRepoLock(barePath, func() error {
		fn()
		return nil
	}); err != nil {
		d.logger.Warn("gc: repo lock failed", "repo", barePath, "error", err)
	}
}

// evictRepoCacheLocked removes a bare repo cache that nothing needs anymore.
// The caller must hold the repo lock, so this cannot race a Sync or a
// CreateWorktree on the same repo.
//
// All four conditions are required:
//
//  1. GCRepoTTL > 0 — eviction is opt-out.
//
//  2. No watched workspace still claims the repo. This is a RETAIN predicate,
//     not a delete predicate, and the direction matters: Sync re-clones every
//     listed repo that is missing whenever a workspace registers, which happens
//     on every daemon start. Evicting a still-attached repo therefore just buys
//     a full re-clone on the next restart — that is not reclaiming space, it is
//     moving it. Because the set only ever *prevents* deletion, a stale or
//     empty one cannot widen what we delete; it can only drop a layer of
//     protection that conditions 3 and 4 still enforce.
//
//  3. No worktrees are left, checked after `git worktree prune` has dropped the
//     entries whose task dirs the GC already removed. A live worktree's .git
//     points into this directory, so removing it would break that checkout.
//
//  4. No task has created a worktree from it within GCRepoTTL. An unknown
//     stamp is stamped and skipped, never treated as ancient — see
//     repocache.LastUsed.
//
// Evicting wrongly costs time, not correctness: the next task that needs the
// repo takes the cache-miss path in ensureRepoReady, which re-syncs and
// re-clones on demand.
func (d *Daemon) evictRepoCacheLocked(ctx context.Context, barePath string, stats *gcStats) {
	d.evictRepoCacheLockedWithContext(ctx, barePath, stats, nil)
}

func (d *Daemon) evictRepoCacheLockedWithContext(ctx context.Context, barePath string, stats *gcStats, rc *gcRunContext) {
	if d.cfg.GCRepoTTL <= 0 {
		return
	}
	// Cheap early-out so an attached repo — the common case — never pays for
	// the git and filesystem work below.
	if d.repoBarePathIsLive(barePath) {
		return
	}

	worktrees, err := linkedWorktreeCountContext(ctx, barePath)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		d.logger.Warn("gc: worktree count failed", "repo", barePath, "error", err)
		return
	}
	if worktrees > 0 {
		return
	}

	lastUsed, ok := repocache.LastUsed(barePath)
	if !ok {
		// A cache created before the stamp existed. Start its clock now; the
		// alternative reading of "unknown" would evict every pre-upgrade cache
		// on the machine in the first cycle after an upgrade.
		repocache.MarkUsed(barePath, d.logger)
		return
	}
	idle := time.Since(lastUsed)
	if idle <= d.cfg.GCRepoTTL {
		return
	}

	// Measure before the final check, not after. dirSize walks every file in
	// the repo, which on a multi-GiB cache takes long enough for a workspace to
	// re-attach underneath us — putting it between the check and the delete
	// would reopen most of the window this check exists to close.
	bytes, err := dirSizeContext(ctx, barePath)
	if err != nil {
		return
	}

	// Ask again immediately before deleting. The checks above run git and walk
	// the filesystem, and a workspace can re-attach this repo while they do;
	// re-reading in-memory state costs one mutex and no network, and shrinks
	// the window from "the whole .repos walk" to these two adjacent statements.
	if d.repoBarePathIsLive(barePath) {
		return
	}

	if err := os.RemoveAll(barePath); err != nil {
		d.logger.Warn("gc: repo cache remove failed", "repo", barePath, "error", err)
		return
	}
	stats.repoCachesReclaimed++
	stats.bytesReclaimed += bytes
	if rc != nil {
		rc.report.record(ManualGCItem{
			Path:   barePath,
			Action: "evict_repo_cache",
			Reason: "detached bare repo cache retention expired",
			Bytes:  bytes,
		})
	}
	d.logger.Info("gc: repo cache evicted",
		"repo", filepath.Base(barePath),
		"workspace", filepath.Base(filepath.Dir(barePath)),
		"last_used", lastUsed.UTC().Format(time.RFC3339),
		"idle", idle.Round(time.Hour),
		"bytes_reclaimed", bytes,
	)
}

// linkedWorktreeCount returns how many linked worktrees a bare repo still has.
// `git worktree list --porcelain` emits one blank-line-separated block per
// worktree and marks the bare repo's own block with a `bare` line; only the
// linked blocks represent checkouts that would break if the repo went away.
func linkedWorktreeCount(barePath string) (int, error) {
	return linkedWorktreeCountContext(context.Background(), barePath)
}

func linkedWorktreeCountContext(ctx context.Context, barePath string) (int, error) {
	paths, err := linkedWorktreePathsContext(ctx, barePath)
	if err != nil {
		return 0, err
	}
	return len(paths), nil
}

func linkedWorktreePathsContext(ctx context.Context, barePath string) ([]string, error) {
	out, err := runGitGCReadOnlyCommandContext(ctx, barePath, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}

	var paths []string
	var curPath string
	inBlock := false
	isBare := false
	flush := func() {
		if inBlock && !isBare && curPath != "" {
			paths = append(paths, curPath)
		}
		inBlock = false
		isBare = false
		curPath = ""
	}
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			flush()
		case strings.HasPrefix(line, "worktree "):
			flush()
			inBlock = true
			curPath = strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
		case trimmed == "bare":
			isBare = true
		}
	}
	flush()
	return paths, nil
}

// repoHasActiveTask reports whether any currently running task or active local
// environment is using a linked worktree backed by barePath. Checking at the
// per-repo level avoids blocking maintenance on idle repositories when an
// unrelated task is active elsewhere in the daemon, while failing closed if
// worktree membership cannot be determined.
func (d *Daemon) repoHasActiveTask(ctx context.Context, barePath string) bool {
	// Fail closed while any newly dispatched task is still between
	// CancelMaintenance() and markActiveEnvRoot(), so heavy git gc cannot slip
	// in before the task's env root is registered.
	if d.pendingEnvRootMarks.Load() > 0 {
		return true
	}
	activeRoots := d.snapshotActiveEnvRoots()
	hasActiveEnvs := d.environments != nil && d.environments.hasActive()
	if len(activeRoots) == 0 && !hasActiveEnvs {
		return false
	}
	wtPaths, err := linkedWorktreePathsContext(ctx, barePath)
	if err != nil {
		// Fail closed when worktree ownership cannot be verified.
		return true
	}
	for _, wt := range wtPaths {
		wtKey, keyErr := envRootGuardKey(wt)
		if keyErr != nil || wtKey == "" {
			if abs, absErr := filepath.Abs(wt); absErr == nil {
				wtKey = filepath.Clean(abs)
			} else {
				wtKey = filepath.Clean(wt)
			}
		}
		for _, activeRoot := range activeRoots {
			if isPathWithin(activeRoot, wtKey) {
				return true
			}
		}
		if hasActiveEnvs && d.environments.usesPath(wt) {
			return true
		}
	}
	return false
}

func gitPruneHorizonArg(age time.Duration) string {
	if age <= 0 {
		age = DefaultGCRepoMaintenancePruneAge
	}
	if age >= 24*time.Hour && age%(24*time.Hour) == 0 {
		return fmt.Sprintf("%d.days", int64(age/(24*time.Hour)))
	}
	if age >= time.Hour && age%time.Hour == 0 {
		return fmt.Sprintf("%d.hours", int64(age/time.Hour))
	}
	secs := int64(age.Seconds())
	if secs < 1 {
		secs = 1
	}
	return fmt.Sprintf("%d.seconds", secs)
}

func (d *Daemon) pruneWorktreeLocked(ctx context.Context, barePath string) {
	if out, err := runGitGCCommandContext(ctx, barePath, "worktree", "prune"); err != nil {
		if ctx.Err() != nil {
			return
		}
		d.logger.Warn("gc: worktree prune failed",
			"repo", barePath,
			"output", out,
			"error", err,
		)
	}

	activeBranches, err := agentWorktreeBranchesContext(ctx, barePath)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		d.logger.Warn("gc: worktree branch scan failed", "repo", barePath, "error", err)
		return
	}

	agentBranches, err := listAgentBranchesContext(ctx, barePath)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		d.logger.Warn("gc: agent branch scan failed", "repo", barePath, "error", err)
		return
	}

	deleted := 0
	for _, branch := range agentBranches {
		if _, ok := activeBranches[branch]; ok {
			continue
		}
		if out, err := runGitGCCommandContext(ctx, barePath, "branch", "-D", "--", branch); err != nil {
			if ctx.Err() != nil {
				return
			}
			d.logger.Warn("gc: agent branch delete failed",
				"repo", barePath,
				"branch", branch,
				"output", out,
				"error", err,
			)
			continue
		}
		deleted++
	}
	markerPath := filepath.Join(barePath, repoMaintenanceMarker)
	pending := deleted > 0
	if pending {
		if err := os.WriteFile(markerPath, []byte(time.Now().UTC().Format(time.RFC3339Nano)+"\n"), 0o600); err != nil {
			d.logger.Warn("gc: record pending repo maintenance failed", "repo", barePath, "error", err)
		}
		d.logger.Info("gc: deleted stale agent branches", "repo", barePath, "count", deleted)
	} else if _, err := os.Stat(markerPath); err == nil {
		pending = true
	}
	if !pending {
		return
	}
	if !d.cfg.GCRepoMaintenanceEnabled {
		d.logger.Debug("gc: heavy repo maintenance disabled", "repo", barePath)
		return
	}
	// Agent CLIs can mutate linked-worktree refs directly, outside the daemon's
	// in-process repository gate. Defer heavy maintenance only when an active
	// task or local environment is using a linked worktree of THIS repo; a new
	// checkout or task dispatch that arrives mid-maintenance preempts through
	// WithRepoMaintenance's maintenance context below.
	if d.repoHasActiveTask(ctx, barePath) {
		d.logger.Debug("gc: heavy repo maintenance deferred while repo has an active task", "repo", barePath)
		return
	}

	// Heavier maintenance only runs when we actually removed refs, so we don't
	// turn every GC tick into a full `git gc --prune` on every cached repo. The
	// prune step gets its own longer timeout because it can take minutes on a
	// real bare cache; under the shared 30s budget it would be killed mid-run.
	pruneHorizon := gitPruneHorizonArg(d.cfg.GCRepoMaintenancePruneAge)
	maintenance := []struct {
		args    []string
		timeout time.Duration
	}{
		{args: []string{"reflog", "expire", "--expire=" + pruneHorizon, "--all"}, timeout: gitCmdTimeout},
		// Bare repositories default to repack.writeBitmaps=true. On partial-clone
		// caches (--filter=blob:none), once a linked worktree creates any local
		// commit, repacking non-promisor objects with bitmap generation enabled
		// fails with "Packfile doesn't have full closure" / "fatal: failed to
		// write bitmap index" (exit 128). Local bare caches never serve remote
		// upload-pack clients, so disabling bitmaps avoids the crash without
		// affecting checkout performance.
		{args: []string{"-c", "repack.writeBitmaps=false", "gc", "--prune=" + pruneHorizon}, timeout: gitMaintenanceTimeout},
	}
	completed := true
	for _, step := range maintenance {
		if ctx.Err() != nil || d.repoHasActiveTask(ctx, barePath) {
			return
		}
		before := snapshotRepoMaintenanceArtifacts(barePath)
		if out, err := runGitCommandContext(ctx, barePath, step.timeout, step.args...); err != nil {
			completed = false
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, repocache.ErrMaintenancePreempted) {
				d.cleanupNewRepoMaintenanceArtifacts(barePath, before)
			}
			if errors.Is(context.Cause(ctx), repocache.ErrMaintenancePreempted) {
				d.logger.Info("gc: git maintenance preempted for foreground work",
					"repo", barePath,
					"command", strings.Join(step.args, " "),
				)
				return
			}
			d.logger.Warn("gc: git maintenance failed",
				"repo", barePath,
				"command", strings.Join(step.args, " "),
				"output", out,
				"error", err,
			)
		}
	}
	if completed {
		if err := os.Remove(markerPath); err != nil && !os.IsNotExist(err) {
			d.logger.Warn("gc: clear pending repo maintenance failed", "repo", barePath, "error", err)
		}
	}
}

func runGitGCCommandContext(ctx context.Context, barePath string, args ...string) (string, error) {
	return runGitCommandContext(ctx, barePath, gitCmdTimeout, args...)
}

// gitGCReadOnlyEnv keeps inspection commands from writing index.lock or
// contending with concurrent tasks, from prompting for credentials, and from
// following refs/replace: a local `git replace` can give a commit any parent,
// which would make work that was never pushed look reachable from a remote.
var gitGCReadOnlyEnv = []string{
	"GIT_OPTIONAL_LOCKS=0",
	"GIT_TERMINAL_PROMPT=0",
	"GCM_INTERACTIVE=never",
	"GIT_NO_REPLACE_OBJECTS=1",
}

// runGitGCReadOnlyCommandContext executes a read-only Git inspection command
// with gitGCReadOnlyEnv.
func runGitGCReadOnlyCommandContext(ctx context.Context, repoDir string, args ...string) (string, error) {
	return runGitCommandWithEnvContext(ctx, repoDir, gitCmdTimeout, gitGCReadOnlyEnv, args...)
}

func runGitCommandContext(parent context.Context, barePath string, timeout time.Duration, args ...string) (string, error) {
	return runGitCommandWithEnvContext(parent, barePath, timeout, []string{
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
	}, args...)
}

func runGitCommandWithEnvContext(parent context.Context, dir string, timeout time.Duration, extraEnv []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", cmdArgs...)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	out, err := processtree.CombinedOutput(ctx, cmd, 5*time.Second)
	return strings.TrimSpace(string(out)), err
}

// reverifyMergedTaskDirLocked re-checks GC metadata and local Git state under
// the env-root reservation before deleting a whole task directory selected by
// the merged-branch early reclamation rule, closing any TOCTOU window between
// decision and removal.
func (d *Daemon) reverifyMergedTaskDirLocked(ctx context.Context, taskDir string, checked *execenv.GCMeta, merged mergedPRHeads) bool {
	meta, err := execenv.ReadGCMeta(taskDir)
	if err != nil || meta.LocalDirectory || meta.CompletedAt.IsZero() {
		return false
	}
	if checked != nil && !meta.CompletedAt.Equal(checked.CompletedAt) {
		return false
	}
	if d.cfg.GCTTL <= 0 || time.Since(meta.CompletedAt) <= d.cfg.GCTTL {
		return false
	}
	repos := inspectTaskWorkdir(ctx, taskDir, merged)
	if repos.hasNonCheckoutContent || len(repos.checkouts) == 0 || !repos.allCleanAndPushed() {
		return false
	}
	return allCheckoutsMatch(repos.checkouts, func(s checkoutGitState) bool {
		return s == checkoutStateMerged || s == checkoutStateUnchanged
	}) && anyCheckoutMatches(repos.checkouts, func(s checkoutGitState) bool {
		return s == checkoutStateMerged
	})
}

type repoMaintenanceArtifactSnapshot map[string]struct{}

// snapshotRepoMaintenanceArtifacts records locks and temporary packs Git
// maintenance can leave behind. Cleanup only removes new paths after the
// process tree has exited. Checkout waits on the same repo gate, and task
// dispatch waits for CancelMaintenance's barrier.
func snapshotRepoMaintenanceArtifacts(barePath string) repoMaintenanceArtifactSnapshot {
	artifacts := make(repoMaintenanceArtifactSnapshot)
	for _, path := range repoMaintenanceArtifactPaths(barePath) {
		artifacts[path] = struct{}{}
	}
	return artifacts
}

func repoMaintenanceArtifactPaths(barePath string) []string {
	var artifacts []string
	packDir := filepath.Join(barePath, "objects", "pack")
	for _, name := range []string{"gc.pid", "packed-refs.lock"} {
		path := filepath.Join(barePath, name)
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			artifacts = append(artifacts, path)
		}
	}
	for _, root := range []string{
		filepath.Join(barePath, "refs"),
		filepath.Join(barePath, "logs", "refs"),
		filepath.Join(barePath, "objects", "info"),
		packDir,
	} {
		_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entry.Type()&linkedDirModes != 0 {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			isTempPack := filepath.Dir(path) == packDir && entry.Type().IsRegular() && strings.HasPrefix(entry.Name(), "tmp_pack_")
			if isTempPack || (!entry.IsDir() && strings.HasSuffix(entry.Name(), ".lock")) {
				artifacts = append(artifacts, path)
			}
			return nil
		})
	}
	return artifacts
}

func (d *Daemon) cleanupNewRepoMaintenanceArtifacts(barePath string, before repoMaintenanceArtifactSnapshot) {
	for _, path := range repoMaintenanceArtifactPaths(barePath) {
		if _, existed := before[path]; existed {
			continue
		}
		rel, err := filepath.Rel(barePath, path)
		if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
			d.logger.Warn("gc: refused maintenance artifact cleanup outside repo", "repo", barePath, "path", path)
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			d.logger.Warn("gc: maintenance artifact cleanup failed", "repo", barePath, "artifact", rel, "error", err)
			continue
		}
		d.logger.Info("gc: removed artifact left by interrupted maintenance", "repo", barePath, "artifact", rel)
	}
}

func agentWorktreeBranchesContext(ctx context.Context, barePath string) (map[string]struct{}, error) {
	out, err := runGitGCReadOnlyCommandContext(ctx, barePath, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}

	branches := make(map[string]struct{})
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "branch refs/heads/") {
			continue
		}
		branch := strings.TrimPrefix(line, "branch refs/heads/")
		if strings.HasPrefix(branch, "agent/") {
			branches[branch] = struct{}{}
		}
	}
	return branches, nil
}

func listAgentBranchesContext(ctx context.Context, barePath string) ([]string, error) {
	// Trailing slash narrows the pattern to the `agent/` namespace only. Without
	// it, `for-each-ref` would also return a branch literally named `agent`,
	// which `agentWorktreeBranchesContext` ignores — that branch would then be deleted.
	out, err := runGitGCReadOnlyCommandContext(ctx, barePath, "for-each-ref", "--format=%(refname:short)", "refs/heads/agent/")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}

	var branches []string
	for _, line := range strings.Split(out, "\n") {
		branch := strings.TrimSpace(line)
		if branch == "" {
			continue
		}
		branches = append(branches, branch)
	}
	return branches, nil
}

// isBareRepo checks if a path looks like a bare git repository.
func isBareRepo(path string) bool {
	if _, err := os.Stat(filepath.Join(path, "HEAD")); err != nil {
		return false
	}
	if _, err := os.Stat(filepath.Join(path, "objects")); err != nil {
		return false
	}
	return true
}
