package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// ManualGCOptions configures an explicit GC invocation (`multica daemon gc` or
// POST /gc on the local daemon health server).
type ManualGCOptions struct {
	DryRun        bool  `json:"dry_run,omitempty"`
	ArtifactsOnly bool  `json:"artifacts_only,omitempty"`
	MaxBytes      int64 `json:"max_bytes,omitempty"`
	HasMaxBytes   bool  `json:"has_max_bytes,omitempty"`
}

// ManualGCItem describes one reclaimed (or previewed, when DryRun is true)
// target produced by RunManualGC.
type ManualGCItem struct {
	Path          string         `json:"path"`
	Action        string         `json:"action"`
	Reason        string         `json:"reason"`
	Bytes         int64          `json:"bytes"`
	PatternCounts map[string]int `json:"pattern_counts,omitempty"`
}

// ManualGCReport summarizes an explicit GC run or dry-run preview.
type ManualGCReport struct {
	WorkspacesRoot      string         `json:"workspaces_root"`
	DryRun              bool           `json:"dry_run"`
	ArtifactsOnly       bool           `json:"artifacts_only"`
	ViaDaemon           bool           `json:"via_daemon"`
	Items               []ManualGCItem `json:"items"`
	TotalItems          int            `json:"total_items"`
	TotalBytesReclaimed int64          `json:"total_bytes_reclaimed"`
	SkippedActive       int            `json:"skipped_active,omitempty"`
	Errors              []string       `json:"errors,omitempty"`
}

func (r *ManualGCReport) record(item ManualGCItem) {
	if r == nil {
		return
	}
	r.Items = append(r.Items, item)
	r.TotalItems = len(r.Items)
	r.TotalBytesReclaimed += item.Bytes
}

type gcRunContext struct {
	dryRun   bool
	maxBytes int64
	// diskShortfall is how far the volume is below its low watermark when a
	// cycle runs for disk pressure; 0 on every other cycle.
	diskShortfall      int64
	report             *ManualGCReport
	terminalTaskDirs   map[string]bool
	plannedRemovedDirs map[string]bool
	plannedCheckouts   map[string]bool
	dryRunRemovedBytes map[string]int64 // taskDir -> bytes already counted as dry-run artifact removals
	dryRunArtifactByte map[string]int64 // path -> bytes counted as dry-run artifact removals
}

func newGCRunContext(dryRun bool, maxBytes int64, report *ManualGCReport) *gcRunContext {
	return &gcRunContext{
		dryRun:             dryRun,
		maxBytes:           maxBytes,
		report:             report,
		terminalTaskDirs:   make(map[string]bool),
		plannedRemovedDirs: make(map[string]bool),
		plannedCheckouts:   make(map[string]bool),
		dryRunRemovedBytes: make(map[string]int64),
		dryRunArtifactByte: make(map[string]int64),
	}
}

func (rc *gcRunContext) dryRunBytesUnder(prefix string) int64 {
	if rc == nil || !rc.dryRun {
		return 0
	}
	var sum int64
	for p, b := range rc.dryRunArtifactByte {
		if isPathWithin(prefix, p) {
			sum += b
		}
	}
	return sum
}

// RunManualGC executes an on-demand GC cycle (or dry-run preview) against this
// daemon's WorkspacesRoot, honoring all active-task, localenv, ownership, and
// Git safety boundaries.
func (d *Daemon) RunManualGC(ctx context.Context, opts ManualGCOptions) ManualGCReport {
	d.gcMu.Lock()
	defer d.gcMu.Unlock()

	report := ManualGCReport{
		WorkspacesRoot: d.cfg.WorkspacesRoot,
		DryRun:         opts.DryRun,
		ArtifactsOnly:  opts.ArtifactsOnly,
		Items:          []ManualGCItem{},
	}

	if opts.ArtifactsOnly {
		d.runArtifactsOnlyGC(ctx, opts.DryRun, &report)
		if !opts.DryRun && len(report.Items) > 0 {
			d.invalidateStorageCache()
		}
		return report
	}

	maxBytes := d.cfg.GCMaxBytes
	if opts.HasMaxBytes {
		maxBytes = opts.MaxBytes
	}
	d.runGCWithContext(ctx, newGCRunContext(opts.DryRun, maxBytes, &report))
	return report
}

func (d *Daemon) runArtifactsOnlyGC(ctx context.Context, dryRun bool, report *ManualGCReport) {
	root := d.cfg.WorkspacesRoot
	entries, err := os.ReadDir(root)
	if err != nil {
		if !os.IsNotExist(err) {
			report.Errors = append(report.Errors, err.Error())
		}
		return
	}
	matcher := newArtifactMatcher(d.cfg.GCArtifactPatterns, execenv.ManagedReclaimableArtifactSubpaths())
	managedOnlyMatcher := newArtifactMatcher(nil, execenv.ManagedReclaimableArtifactSubpaths())
	for _, wsEntry := range entries {
		if ctx.Err() != nil {
			return
		}
		if !wsEntry.IsDir() || strings.HasPrefix(wsEntry.Name(), ".") {
			continue
		}
		wsDir := filepath.Join(root, wsEntry.Name())
		taskEntries, err := os.ReadDir(wsDir)
		if err != nil {
			continue
		}
		for _, entry := range taskEntries {
			if ctx.Err() != nil {
				return
			}
			if !entry.IsDir() {
				continue
			}
			taskDir := filepath.Join(wsDir, entry.Name())
			if d.isActiveEnvRoot(taskDir) || d.environments.servesFrom(taskDir) {
				report.SkippedActive++
				continue
			}
			if _, ownerErr := d.gcTaskDirOwner(taskDir); ownerErr != nil {
				continue
			}
			var release func()
			if !dryRun {
				var ok bool
				release, ok = d.reserveEnvRootForGC(taskDir)
				if !ok {
					report.SkippedActive++
					continue
				}
				if d.environments.servesFrom(taskDir) {
					release()
					report.SkippedActive++
					continue
				}
				if _, ownerErr := d.gcTaskDirOwner(taskDir); ownerErr != nil {
					release()
					continue
				}
			}
			activeMatcher := matcher
			if meta, metaErr := execenv.ReadGCMeta(taskDir); metaErr == nil && meta.LocalDirectory {
				activeMatcher = managedOnlyMatcher
			}
			removed, bytes, perPattern, _, _ := d.sweepTaskArtifactsWithMode(ctx, taskDir, activeMatcher, dryRun)
			if release != nil {
				release()
			}
			if removed > 0 {
				report.record(ManualGCItem{
					Path:          taskDir,
					Action:        "remove_artifacts",
					Reason:        "manual artifacts-only cleanup",
					Bytes:         bytes,
					PatternCounts: perPattern,
				})
			}
		}
	}
}

type quotaCandidate struct {
	taskDir    string
	meta       *execenv.GCMeta
	idleAt     time.Time
	isTerminal bool
}

// enforceDiskQuota runs the 4-tier LRU eviction cascade when total disk usage
// under WorkspacesRoot exceeds maxBytes:
//  1. Terminal task directories (even within GCTTL)
//  2. Regenerable build/dependency artifacts of all inactive tasks
//  3. Clean unchanged or merged worktrees (preserving logs/ and output/)
//  4. Oldest-idle inactive clean worktrees with no unpushed commits
//
// Running tasks, active local environments, unowned directories, local_directory
// env roots, and checkouts with uncommitted/unpushed/unknown Git state are
// strictly protected across all tiers.
func (d *Daemon) enforceDiskQuota(ctx context.Context, root string, rc *gcRunContext, stats *gcStats) {
	if rc == nil || rc.maxBytes <= 0 || ctx.Err() != nil {
		return
	}

	totalBytes, err := dirSizeContext(ctx, root)
	if err != nil {
		return
	}
	// In dry-run mode, subtract bytes already planned for removal during the
	// regular TTL pass so quota evaluation sees the post-GC footprint.
	currentBytes := totalBytes
	if rc.dryRun {
		if rc.report != nil {
			currentBytes -= rc.report.TotalBytesReclaimed
			if currentBytes < 0 {
				currentBytes = 0
			}
		}
	}
	// A low disk tightens the ceiling by what this cycle has yet to free, so
	// the same tiers reclaim inactive task state before the disk fills rather
	// than only once the root outgrows its quota. A disabled quota (handled
	// above) stays disabled.
	if rc.diskShortfall > 0 {
		need := rc.diskShortfall
		if stats != nil {
			need -= stats.bytesReclaimed
		}
		if need > 0 {
			rc.maxBytes = max(min(rc.maxBytes, currentBytes-need), 1)
		}
	}
	if currentBytes <= rc.maxBytes {
		return
	}

	candidates := d.collectQuotaCandidates(ctx, root, rc)
	if len(candidates) == 0 {
		return
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].idleAt.Equal(candidates[j].idleAt) {
			return candidates[i].idleAt.Before(candidates[j].idleAt)
		}
		return candidates[i].taskDir < candidates[j].taskDir
	})

	d.logger.Info("gc: workspaces root exceeds disk quota, starting LRU eviction",
		"current_bytes", currentBytes,
		"max_bytes", rc.maxBytes,
		"candidates", len(candidates),
		"dry_run", rc.dryRun,
	)

	// Tier 1: terminal task directories.
	for _, c := range candidates {
		if ctx.Err() != nil || currentBytes <= rc.maxBytes {
			return
		}
		if rc.plannedRemovedDirs[c.taskDir] || !c.isTerminal {
			continue
		}
		if c.meta != nil && c.meta.LocalDirectory {
			continue
		}
		bytes, ok := d.evictQuotaTaskDir(ctx, c.taskDir, rc, "disk quota LRU tier 1: terminal task directory")
		if ok {
			rc.plannedRemovedDirs[c.taskDir] = true
			currentBytes -= bytes
			if stats != nil && !rc.dryRun {
				stats.cleaned++
				stats.bytesReclaimed += bytes
			}
		}
	}

	// Tier 2: regenerable artifacts across all remaining inactive tasks.
	matcher := newArtifactMatcher(d.cfg.GCArtifactPatterns, execenv.ManagedReclaimableArtifactSubpaths())
	managedOnlyMatcher := newArtifactMatcher(nil, execenv.ManagedReclaimableArtifactSubpaths())
	for _, c := range candidates {
		if ctx.Err() != nil || currentBytes <= rc.maxBytes {
			return
		}
		if rc.plannedRemovedDirs[c.taskDir] {
			continue
		}
		tierMatcher := matcher
		if c.meta != nil && c.meta.LocalDirectory {
			tierMatcher = managedOnlyMatcher
		}
		bytes := d.evictQuotaArtifacts(ctx, c.taskDir, tierMatcher, rc, stats)
		if bytes > 0 {
			currentBytes -= bytes
		}
	}

	// Tier 3: clean unchanged or merged worktrees.
	for _, c := range candidates {
		if ctx.Err() != nil || currentBytes <= rc.maxBytes {
			return
		}
		if rc.plannedRemovedDirs[c.taskDir] || (c.meta != nil && c.meta.LocalDirectory) {
			continue
		}
		freed := d.evictQuotaCheckouts(ctx, c.taskDir, rc, stats, func(s checkoutGitState) bool {
			return s == checkoutStateUnchanged || s == checkoutStateMerged
		}, "disk quota LRU tier 3", &currentBytes)
		_ = freed
	}

	// Tier 4: oldest-idle inactive clean worktrees with no unpushed commits.
	for _, c := range candidates {
		if ctx.Err() != nil || currentBytes <= rc.maxBytes {
			return
		}
		if rc.plannedRemovedDirs[c.taskDir] || (c.meta != nil && c.meta.LocalDirectory) {
			continue
		}
		freed := d.evictQuotaCheckouts(ctx, c.taskDir, rc, stats, func(s checkoutGitState) bool {
			return s == checkoutStatePushedUnmerged
		}, "disk quota LRU tier 4", &currentBytes)
		_ = freed
	}
}

func (d *Daemon) collectQuotaCandidates(ctx context.Context, root string, rc *gcRunContext) []quotaCandidate {
	wsEntries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []quotaCandidate
	for _, wsEntry := range wsEntries {
		if ctx.Err() != nil {
			break
		}
		if !wsEntry.IsDir() || strings.HasPrefix(wsEntry.Name(), ".") {
			continue
		}
		wsDir := filepath.Join(root, wsEntry.Name())
		taskEntries, err := os.ReadDir(wsDir)
		if err != nil {
			continue
		}
		for _, entry := range taskEntries {
			if ctx.Err() != nil {
				break
			}
			if !entry.IsDir() {
				continue
			}
			taskDir := filepath.Join(wsDir, entry.Name())
			if rc.plannedRemovedDirs[taskDir] {
				continue
			}
			if d.isActiveEnvRoot(taskDir) || d.environments.servesFrom(taskDir) {
				continue
			}
			if _, ownerErr := d.gcTaskDirOwner(taskDir); ownerErr != nil || execenv.QuotaHoldActive(taskDir) {
				continue
			}
			meta, _ := execenv.ReadGCMeta(taskDir)
			out = append(out, quotaCandidate{
				taskDir:    taskDir,
				meta:       meta,
				idleAt:     taskDirIdleAt(taskDir, meta),
				isTerminal: rc.terminalTaskDirs[taskDir],
			})
		}
	}
	return out
}

func (d *Daemon) evictQuotaTaskDir(ctx context.Context, taskDir string, rc *gcRunContext, reason string) (int64, bool) {
	if ctx.Err() != nil {
		return 0, false
	}
	if !rc.dryRun {
		release, ok := d.reserveEnvRootForGC(taskDir)
		if !ok {
			return 0, false
		}
		defer release()
		if d.environments.servesFrom(taskDir) {
			return 0, false
		}
	}
	ask, known := splitMergedPRHeads(d.mergedPRHeadsFor(taskDir))
	if !inspectTaskWorkdir(ctx, taskDir, ask).allCleanAndPushed() {
		return 0, false
	}
	size, err := dirSizeContext(ctx, taskDir)
	if err != nil || execenv.QuotaHoldActive(taskDir) {
		return 0, false
	}
	if rc.dryRun {
		if prior := rc.dryRunBytesUnder(taskDir); prior > 0 {
			size -= prior
			if size < 0 {
				size = 0
			}
		}
		rc.report.record(ManualGCItem{
			Path:   taskDir,
			Action: "remove_task_dir",
			Reason: reason,
			Bytes:  size,
		})
		return size, true
	}

	bytes, removed := d.cleanMeasuredTaskDirIf(taskDir, size, func() bool {
		return inspectTaskWorkdir(ctx, taskDir, known).allCleanAndPushed() && !execenv.QuotaHoldActive(taskDir)
	})
	if !removed {
		return 0, false
	}
	d.logger.Info("gc: quota evicted task dir", "dir", taskDir, "reason", reason, "bytes_reclaimed", bytes)
	rc.report.record(ManualGCItem{
		Path:   taskDir,
		Action: "remove_task_dir",
		Reason: reason,
		Bytes:  bytes,
	})
	return bytes, true
}

func (d *Daemon) evictQuotaArtifacts(ctx context.Context, taskDir string, matcher artifactMatcher, rc *gcRunContext, stats *gcStats) int64 {
	if ctx.Err() != nil {
		return 0
	}
	var release func()
	if !rc.dryRun {
		var ok bool
		release, ok = d.reserveEnvRootForGC(taskDir)
		if !ok {
			return 0
		}
		defer release()
		if d.environments.servesFrom(taskDir) {
			return 0
		}
		if _, err := d.gcTaskDirOwner(taskDir); err != nil {
			return 0
		}
	}

	if execenv.QuotaHoldActive(taskDir) {
		return 0
	}
	removed, bytes, perPattern, _, removedPaths := d.sweepTaskArtifactsWithMode(ctx, taskDir, matcher, rc.dryRun)
	if removed == 0 {
		return 0
	}
	if rc.dryRun {
		// Deduplicate any artifact paths already counted in the regular dry-run pass.
		var netBytes int64
		for p, sz := range removedPaths {
			if _, seen := rc.dryRunArtifactByte[p]; seen {
				continue
			}
			rc.dryRunArtifactByte[p] = sz
			netBytes += sz
		}
		if netBytes == 0 {
			return 0
		}
		bytes = netBytes
	} else if stats != nil {
		recordArtifactCleanup(stats, removed, bytes, perPattern)
	}
	rc.report.record(ManualGCItem{
		Path:          taskDir,
		Action:        "remove_artifacts",
		Reason:        "disk quota LRU tier 2: regenerable artifacts",
		Bytes:         bytes,
		PatternCounts: perPattern,
	})
	return bytes
}

func (d *Daemon) evictQuotaCheckouts(ctx context.Context, taskDir string, rc *gcRunContext, stats *gcStats, match func(checkoutGitState) bool, tierLabel string, currentBytes *int64) int64 {
	if ctx.Err() != nil || *currentBytes <= rc.maxBytes {
		return 0
	}
	var release func()
	if !rc.dryRun {
		var ok bool
		release, ok = d.reserveEnvRootForGC(taskDir)
		if !ok {
			return 0
		}
		defer release()
		if d.environments.servesFrom(taskDir) {
			return 0
		}
		if _, err := d.gcTaskDirOwner(taskDir); err != nil {
			return 0
		}
	}

	absWorkdir, err := filepath.Abs(filepath.Join(taskDir, "workdir"))
	if err != nil {
		return 0
	}
	ask, known := splitMergedPRHeads(d.mergedPRHeadsFor(taskDir))
	checkouts, _ := inspectTaskWorkdirCheckouts(ctx, taskDir, ask)
	var totalFreed int64
	for _, c := range checkouts {
		if ctx.Err() != nil || *currentBytes <= rc.maxBytes {
			break
		}
		if !match(c.State) {
			continue
		}
		absCheckout, err := filepath.Abs(c.Path)
		if err != nil || !isPathWithin(absWorkdir, absCheckout) || absCheckout == absWorkdir {
			continue
		}
		if rc.plannedCheckouts[absCheckout] {
			continue
		}
		info, statErr := os.Lstat(absCheckout)
		if statErr != nil || info.Mode()&linkedDirModes != 0 || !info.IsDir() {
			continue
		}
		size, sizeErr := dirSizeContext(ctx, absCheckout)
		if sizeErr != nil || execenv.QuotaHoldActive(taskDir) {
			continue
		}
		if rc.dryRun {
			if prior := rc.dryRunBytesUnder(absCheckout); prior > 0 {
				size -= prior
				if size < 0 {
					size = 0
				}
			}
		} else {
			// Measuring can take a while; keep files saved since the inspection.
			if c.State = inspectCheckoutGitState(ctx, absCheckout, known); !match(c.State) {
				continue
			}
			if execenv.QuotaHoldActive(taskDir) || !d.stillOwnsTaskDir(taskDir) {
				break
			}
			if rmErr := d.removeDirAsyncOrSync(absCheckout); rmErr != nil {
				d.logger.Warn("gc: quota remove checkout failed", "path", absCheckout, "state", c.State.String(), "error", rmErr)
				continue
			}
			d.logger.Info("gc: quota evicted checkout", "path", absCheckout, "tier", tierLabel, "state", c.State.String(), "bytes_reclaimed", size)
			if stats != nil {
				stats.checkoutsReclaimed++
				stats.bytesReclaimed += size
			}
		}
		rc.plannedCheckouts[absCheckout] = true
		*currentBytes -= size
		totalFreed += size
		rc.report.record(ManualGCItem{
			Path:   absCheckout,
			Action: "remove_checkout",
			Reason: tierLabel + ": clean " + c.State.String() + " checkout",
			Bytes:  size,
		})
	}
	return totalFreed
}
