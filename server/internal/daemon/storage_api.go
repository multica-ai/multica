package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/util"
)

const (
	storageReportCacheTTL     = 2 * time.Minute
	storageBgScanTimeout      = 5 * time.Minute
	storageSyncRequestTimeout = storageBgScanTimeout
	storageLastErrorTTL       = 5 * time.Second
	storageStopWaitTimeout    = 3 * time.Second
	diskUsageGitWorkers       = 4
)

type storageScanJob struct {
	gen                 uint64
	done                chan struct{}
	baseDone            chan struct{}
	baseDoneOnce        sync.Once
	cancel              context.CancelFunc
	async               bool
	includeGit          bool
	isRefresh           bool
	fromPrecomputedBase bool
	superseded          bool
	revoked             bool
	waiters             int
	phase               string
	scanned             int
	total               int
	baseReport          DiskUsageReport
	baseSeq             uint64
	hasBase             bool
	baseErr             error
	fullReport          DiskUsageReport
	fullSeq             uint64
	hasFull             bool
	err                 error
}

type storageReportCache struct {
	mu              sync.Mutex
	generation      uint64
	seq             uint64
	baseReport      DiskUsageReport
	baseSeq         uint64
	baseGeneratedAt time.Time
	fullReport      DiskUsageReport
	fullSeq         uint64
	fullGeneratedAt time.Time
	inFlight        *storageScanJob
	lastError       string
	lastErrorCode   string
	lastErrorAt     time.Time
	bgCtx           context.Context
	// syncRequestTimeout overrides storageSyncRequestTimeout in unit tests; zero uses default.
	syncRequestTimeout time.Duration
	// scanDiskUsageFn overrides scanDiskUsage in unit tests for deterministic
	// concurrency/cancellation testing; nil uses scanDiskUsage.
	scanDiskUsageFn func(ctx context.Context, workspacesRoot string, artifactPatterns, excludedRoots []string, onProgress func(scanned, total int)) (DiskUsageReport, error)
	// enrichGitFn overrides enrichStorageReportGitAndOrphans in unit tests for
	// deterministic Stage 2 coordination testing; nil uses the default enricher.
	enrichGitFn func(ctx context.Context, base DiskUsageReport, onProgress func(scanned, total int)) (DiskUsageReport, error)
}

// StorageReportOptions controls how BuildStorageReport computes the report.
type StorageReportOptions struct {
	IncludeGit bool
	Refresh    bool
}

// StorageCleanRequest defines a targeted or batch storage cleanup action
// invoked by the Desktop Storage management panel over localhost.
type StorageCleanRequest struct {
	// Mode selects the cleanup operation:
	//   - "safe_gc": run safe GC (reuses RunManualGC; supports dry_run preview)
	//   - "artifacts": remove regenerable build artifacts inside TargetPaths
	//   - "delete": remove whole task directories in TargetPaths (refuses active
	//     or dirty/unpushed dirs unless Force is true for dirty/unpushed)
	//   - "repo_cache": remove unreferenced bare repo caches in TargetPaths
	//   - "trash": drain `.gc-trash/` and prune eligible orphan Claude sessions
	Mode        string   `json:"mode"`
	TargetPaths []string `json:"target_paths,omitempty"`
	Force       bool     `json:"force,omitempty"`
	DryRun      bool     `json:"dry_run,omitempty"`
}

// StorageCleanItemResult reports the outcome for a single targeted path.
type StorageCleanItemResult struct {
	Path           string `json:"path"`
	Action         string `json:"action"`
	Reason         string `json:"reason,omitempty"`
	BytesReclaimed int64  `json:"bytes_reclaimed"`
	Removed        bool   `json:"removed"`
	Error          string `json:"error,omitempty"`
}

// StorageCleanResponse is returned by POST /storage/clean.
type StorageCleanResponse struct {
	Mode                string                   `json:"mode"`
	DryRun              bool                     `json:"dry_run"`
	Items               []StorageCleanItemResult `json:"items"`
	TotalItems          int                      `json:"total_items"`
	TotalBytesReclaimed int64                    `json:"total_bytes_reclaimed"`
	Skipped             int                      `json:"skipped"`
	Errors              []string                 `json:"errors,omitempty"`
}

// setStorageBackgroundContext binds background async storage scans to the
// daemon lifecycle context so shutdown cancels them promptly.
func (d *Daemon) setStorageBackgroundContext(ctx context.Context) {
	d.storageCache.mu.Lock()
	d.storageCache.bgCtx = ctx
	d.storageCache.mu.Unlock()
}

func (d *Daemon) storageBgContextLocked() context.Context {
	if d.storageCache.bgCtx == nil {
		return context.Background()
	}
	return d.storageCache.bgCtx
}

// stopStorageScan cancels any in-flight storage scan and waits briefly for it to exit.
func (d *Daemon) stopStorageScan() {
	d.stopStorageScanWithTimeout(storageStopWaitTimeout)
}

func (d *Daemon) revokeStorageScanJobLocked(job *storageScanJob, superseded bool) {
	d.storageCache.generation++
	if job != nil {
		job.revoked = true
		if superseded {
			job.superseded = true
		}
		if d.storageCache.inFlight == job {
			d.storageCache.inFlight = nil
		}
	}
}

func (d *Daemon) stopStorageScanWithTimeout(timeout time.Duration) {
	d.storageCache.mu.Lock()
	job := d.storageCache.inFlight
	d.revokeStorageScanJobLocked(job, false)
	d.storageCache.mu.Unlock()
	if job == nil {
		return
	}
	job.cancel()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-job.done:
	case <-timer.C:
		d.logger.Warn("storage scan did not exit before shutdown timeout", "timeout", timeout)
	}
}

func boolPtr(v bool) *bool {
	return &v
}

func cloneDiskUsageReport(r DiskUsageReport) DiskUsageReport {
	out := r
	if r.ArtifactPatterns != nil {
		out.ArtifactPatterns = append([]string(nil), r.ArtifactPatterns...)
	}
	if r.ManagedArtifactSubpaths != nil {
		out.ManagedArtifactSubpaths = append([]string(nil), r.ManagedArtifactSubpaths...)
	}
	if r.Tasks != nil {
		out.Tasks = append([]TaskDiskUsage(nil), r.Tasks...)
	}
	if r.Workspaces != nil {
		out.Workspaces = append([]WorkspaceDiskUsage(nil), r.Workspaces...)
	}
	if r.RepoCaches != nil {
		out.RepoCaches = append([]RepoCacheDiskUsage(nil), r.RepoCaches...)
	}
	return out
}

func (d *Daemon) applyActiveTaskFlags(report *DiskUsageReport) {
	var safeReclaimable int64
	for i := range report.Tasks {
		t := &report.Tasks[i]
		if d.isActiveEnvRoot(t.Path) {
			t.IsActive = true
			t.GitState = "running"
			t.ProtectionReason = "running_task"
			t.SafeToDelete = false
			continue
		}
		if d.environments != nil && d.environments.servesFrom(t.Path) {
			t.IsActive = true
			t.GitState = "running"
			t.ProtectionReason = "active_env"
			t.SafeToDelete = false
			continue
		}
		t.IsActive = false
		t.GitState = "unknown"
		t.ProtectionReason = ""
		t.SafeToDelete = false
		safeReclaimable += t.ArtifactReclaimableBytes
	}
	for _, rc := range report.RepoCaches {
		if rc.SafeToRemove {
			safeReclaimable += rc.PhysicalBytes
		}
	}
	report.SafeReclaimableBytes = safeReclaimable + report.TrashSizeBytes
}

func (d *Daemon) enrichStorageReportGitAndOrphans(
	ctx context.Context,
	base DiskUsageReport,
	onProgress func(scanned, total int),
) (DiskUsageReport, error) {
	if err := ctx.Err(); err != nil {
		return base, err
	}
	report := cloneDiskUsageReport(base)
	activeRoots := d.activeEnvRootsSnapshot()
	totalTasks := len(report.Tasks)
	if onProgress != nil {
		onProgress(0, totalTasks)
	}

	var toCheck []int
	for i := range report.Tasks {
		t := &report.Tasks[i]
		if d.isActiveEnvRoot(t.Path) {
			t.IsActive = true
			t.GitState = "running"
			t.ProtectionReason = "running_task"
			t.SafeToDelete = false
			continue
		}
		if d.environments != nil && d.environments.servesFrom(t.Path) {
			t.IsActive = true
			t.GitState = "running"
			t.ProtectionReason = "active_env"
			t.SafeToDelete = false
			continue
		}
		t.IsActive = false
		toCheck = append(toCheck, i)
	}

	if len(toCheck) > 0 {
		workers := diskUsageGitWorkers
		if len(toCheck) < workers {
			workers = len(toCheck)
		}
		idxCh := make(chan int, len(toCheck))
		for _, idx := range toCheck {
			idxCh <- idx
		}
		close(idxCh)

		var scanned atomic.Int32
		if onProgress != nil && totalTasks > len(toCheck) {
			onProgress(int(scanned.Add(int32(totalTasks-len(toCheck)))), totalTasks)
		}

		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for idx := range idxCh {
					if ctx.Err() != nil {
						return
					}
					t := &report.Tasks[idx]
					gitState, protReason, safe := classifyTaskStorageSafety(ctx, t.Path, d.mergedPRHeadsFor(t.Path))
					if ctx.Err() != nil {
						return
					}
					t.GitState = gitState
					t.ProtectionReason = protReason
					t.SafeToDelete = safe
					if onProgress != nil {
						onProgress(int(scanned.Add(1)), totalTasks)
					}
				}
			}()
		}
		wg.Wait()
	}

	if err := ctx.Err(); err != nil {
		return report, err
	}

	var safeReclaimable int64
	for i := range report.Tasks {
		t := &report.Tasks[i]
		if t.IsActive {
			continue
		}
		if t.SafeToDelete {
			safeReclaimable += t.ReclaimableBytes
		} else {
			safeReclaimable += t.ArtifactReclaimableBytes
		}
	}
	for _, rc := range report.RepoCaches {
		if rc.SafeToRemove {
			safeReclaimable += rc.PhysicalBytes
		}
	}
	claudeDir := resolveDefaultClaudeConfigDir()
	if claudeDir != "" && d.cfg.GCClaudeSessionTTL > 0 {
		report.OrphanSessionCount, report.OrphanSessionBytes = MeasureClaudeOrphanSessions(
			ctx,
			claudeDir,
			d.cfg.WorkspacesRoot,
			activeRoots,
			d.cfg.GCClaudeSessionTTL,
			DefaultGCClaudeSessionGrace,
			time.Now(),
		)
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	report.SafeReclaimableBytes = safeReclaimable + report.TrashSizeBytes + report.OrphanSessionBytes
	return report, nil
}

func (d *Daemon) storageCacheStateLocked(now time.Time) (hasBase, baseFresh, hasFull, fullFresh bool) {
	hasBase = !d.storageCache.baseGeneratedAt.IsZero()
	hasFull = !d.storageCache.fullGeneratedAt.IsZero()
	baseFresh = hasBase && now.Sub(d.storageCache.baseGeneratedAt) < storageReportCacheTTL
	fullFresh = hasFull &&
		now.Sub(d.storageCache.fullGeneratedAt) < storageReportCacheTTL &&
		(!hasBase || d.storageCache.fullSeq >= d.storageCache.baseSeq)
	return hasBase, baseFresh, hasFull, fullFresh
}

func (d *Daemon) storageSnapshotLocked(now time.Time) (DiskUsageReport, bool, bool) {
	hasBase := !d.storageCache.baseGeneratedAt.IsZero()
	hasFull := !d.storageCache.fullGeneratedAt.IsZero()
	if hasBase && (!hasFull || d.storageCache.baseSeq > d.storageCache.fullSeq) {
		return cloneDiskUsageReport(d.storageCache.baseReport), true, false
	}
	if hasFull {
		return cloneDiskUsageReport(d.storageCache.fullReport), true, true
	}
	return DiskUsageReport{
		WorkspacesRoot: d.cfg.WorkspacesRoot,
		GeneratedAt:    now.UTC(),
		MaxBytes:       d.cfg.GCMaxBytes,
	}, false, false
}

func (d *Daemon) pickCachedStorageReportLocked(now time.Time, includeGit, wantFresh bool, minSeq uint64) (DiskUsageReport, bool) {
	_, baseFresh, _, fullFresh := d.storageCacheStateLocked(now)
	if fullFresh && (!wantFresh || d.storageCache.fullSeq > minSeq) {
		return cloneDiskUsageReport(d.storageCache.fullReport), true
	}
	if !includeGit && baseFresh && (!wantFresh || d.storageCache.baseSeq > minSeq) {
		return cloneDiskUsageReport(d.storageCache.baseReport), true
	}
	return DiskUsageReport{}, false
}

func (d *Daemon) startStorageScanJobLocked(
	gen uint64,
	parentCtx context.Context,
	async bool,
	includeGit bool,
	isRefresh bool,
	precomputedBase *DiskUsageReport,
	precomputedBaseSeq uint64,
) *storageScanJob {
	jobCtx, cancel := context.WithTimeout(parentCtx, storageBgScanTimeout)
	phase := "disk"
	total := 0
	hasBase := false
	fromPrecomputed := false
	var initialBase DiskUsageReport
	var baseSeq uint64
	baseDone := make(chan struct{})
	if precomputedBase != nil {
		phase = "git"
		total = len(precomputedBase.Tasks)
		hasBase = true
		fromPrecomputed = true
		baseSeq = precomputedBaseSeq
		initialBase = cloneDiskUsageReport(*precomputedBase)
		close(baseDone)
	}
	job := &storageScanJob{
		gen:                 gen,
		done:                make(chan struct{}),
		baseDone:            baseDone,
		cancel:              cancel,
		async:               async,
		includeGit:          includeGit,
		isRefresh:           isRefresh,
		fromPrecomputedBase: fromPrecomputed,
		phase:               phase,
		total:               total,
		baseReport:          initialBase,
		baseSeq:             baseSeq,
		hasBase:             hasBase,
	}
	if fromPrecomputed {
		// Mark baseDoneOnce consumed so defer never attempts to close baseDone twice.
		job.baseDoneOnce.Do(func() {})
	}
	d.storageCache.inFlight = job

	go d.runStorageScanJob(jobCtx, job)
	return job
}

func (d *Daemon) ensureStorageScanLocked(now time.Time, async, includeGit, refresh, wantFresh bool, minSeq uint64) *storageScanJob {
	_, baseFresh, _, _ := d.storageCacheStateLocked(now)
	if refresh {
		d.storageCache.lastError = ""
		d.storageCache.lastErrorCode = ""
		d.storageCache.lastErrorAt = time.Time{}
		if job := d.storageCache.inFlight; job != nil &&
			job.gen == d.storageCache.generation &&
			job.isRefresh &&
			!job.fromPrecomputedBase &&
			!job.hasBase {
			// Concurrent refreshes share a fresh Stage 1 scan rather than cancelling each other.
			job.async = job.async || async
			job.includeGit = job.includeGit || includeGit
			return job
		}
		if old := d.storageCache.inFlight; old != nil {
			d.revokeStorageScanJobLocked(old, true)
			old.cancel()
		}
		return d.startStorageScanJobLocked(d.storageCache.generation, d.storageBgContextLocked(), async, includeGit, true, nil, 0)
	}

	if job := d.storageCache.inFlight; job != nil {
		if !wantFresh || (job.gen == d.storageCache.generation && (!job.hasBase || job.baseSeq > minSeq)) {
			job.async = job.async || async
			job.includeGit = job.includeGit || includeGit
			return job
		}
		d.revokeStorageScanJobLocked(job, true)
		job.cancel()
		return d.startStorageScanJobLocked(d.storageCache.generation, d.storageBgContextLocked(), async, includeGit, true, nil, 0)
	}

	var preBase *DiskUsageReport
	var preBaseSeq uint64
	if includeGit && baseFresh && (!wantFresh || d.storageCache.baseSeq > minSeq) {
		copied := cloneDiskUsageReport(d.storageCache.baseReport)
		preBase = &copied
		preBaseSeq = d.storageCache.baseSeq
	}
	return d.startStorageScanJobLocked(d.storageCache.generation, d.storageBgContextLocked(), async, includeGit, wantFresh, preBase, preBaseSeq)
}

func (d *Daemon) runStorageScanJob(jobCtx context.Context, job *storageScanJob) {
	closeBaseDone := func() {
		job.baseDoneOnce.Do(func() {
			close(job.baseDone)
		})
	}
	defer func() {
		job.cancel()
		d.storageCache.mu.Lock()
		if d.storageCache.inFlight == job {
			d.storageCache.inFlight = nil
		}
		if !job.revoked && d.storageCache.generation == job.gen && job.err != nil && !errors.Is(job.err, context.Canceled) {
			d.storageCache.lastError = job.err.Error()
			if errors.Is(job.err, context.DeadlineExceeded) {
				d.storageCache.lastErrorCode = "scan_timeout"
			} else {
				d.storageCache.lastErrorCode = ""
			}
			d.storageCache.lastErrorAt = time.Now()
		}
		d.storageCache.mu.Unlock()
		closeBaseDone()
		close(job.done)
	}()

	var base DiskUsageReport
	if job.hasBase {
		base = cloneDiskUsageReport(job.baseReport)
	} else {
		d.storageCache.mu.Lock()
		scanFn := d.storageCache.scanDiskUsageFn
		d.storageCache.mu.Unlock()
		if scanFn == nil {
			scanFn = scanDiskUsage
		}
		scannedReport, err := scanFn(jobCtx, d.cfg.WorkspacesRoot, d.cfg.GCArtifactPatterns, nil, func(scanned, total int) {
			d.storageCache.mu.Lock()
			if job.phase == "disk" {
				job.scanned = scanned
				job.total = total
			}
			d.storageCache.mu.Unlock()
		})
		if err != nil {
			d.storageCache.mu.Lock()
			job.baseErr = err
			job.err = err
			d.storageCache.mu.Unlock()
			return
		}
		scannedReport.MaxBytes = d.cfg.GCMaxBytes
		d.applyActiveTaskFlags(&scannedReport)
		base = scannedReport

		d.storageCache.mu.Lock()
		if job.revoked || d.storageCache.generation != job.gen {
			job.baseErr = context.Canceled
			job.err = context.Canceled
			if d.storageCache.inFlight == job {
				d.storageCache.inFlight = nil
			}
			d.storageCache.mu.Unlock()
			closeBaseDone()
			return
		}
		job.baseReport = cloneDiskUsageReport(base)
		job.hasBase = true
		d.storageCache.seq++
		job.baseSeq = d.storageCache.seq
		d.storageCache.baseSeq = job.baseSeq
		d.storageCache.baseReport = cloneDiskUsageReport(base)
		d.storageCache.baseGeneratedAt = time.Now()
		d.storageCache.lastError = ""
		d.storageCache.lastErrorCode = ""
		d.storageCache.lastErrorAt = time.Time{}
		needGit := job.includeGit
		if needGit {
			job.phase = "git"
			job.scanned = 0
			job.total = len(base.Tasks)
		} else if d.storageCache.inFlight == job {
			// Prevent a concurrent include_git=true caller from attaching after
			// Stage 1 decided to stop.
			d.storageCache.inFlight = nil
		}
		d.storageCache.mu.Unlock()

		// Wake disk-only callers immediately without waiting for Stage 2.
		closeBaseDone()
		if !needGit {
			return
		}
	}

	d.storageCache.mu.Lock()
	enrichFn := d.storageCache.enrichGitFn
	d.storageCache.mu.Unlock()
	if enrichFn == nil {
		enrichFn = d.enrichStorageReportGitAndOrphans
	}
	fullReport, err := enrichFn(jobCtx, base, func(scanned, total int) {
		d.storageCache.mu.Lock()
		job.scanned = scanned
		job.total = total
		d.storageCache.mu.Unlock()
	})
	if err != nil {
		d.storageCache.mu.Lock()
		job.err = err
		d.storageCache.mu.Unlock()
		return
	}

	d.storageCache.mu.Lock()
	if job.revoked || d.storageCache.generation != job.gen {
		job.err = context.Canceled
		if d.storageCache.inFlight == job {
			d.storageCache.inFlight = nil
		}
		d.storageCache.mu.Unlock()
		return
	}
	job.fullReport = cloneDiskUsageReport(fullReport)
	job.fullSeq = job.baseSeq
	job.hasFull = true
	d.storageCache.fullSeq = job.baseSeq
	d.storageCache.fullReport = cloneDiskUsageReport(fullReport)
	d.storageCache.fullGeneratedAt = time.Now()
	d.storageCache.lastError = ""
	d.storageCache.lastErrorCode = ""
	d.storageCache.lastErrorAt = time.Time{}
	d.storageCache.mu.Unlock()
}

// BuildStorageReport scans local workspace storage and enriches each task with
// active-task protection and (optionally) Git working-tree state. Concurrent
// callers share the in-flight scan (singleflight), disk-only callers wake as
// soon as Stage 1 publishes a base report, and include_git=true reuses a fresh
// base disk snapshot instead of re-walking the filesystem. If a job is
// superseded by Refresh or cache invalidation while a caller with a live ctx is
// waiting, the caller keeps retrying until a scan newer than its request
// completes instead of returning context.Canceled or a pre-refresh snapshot.
func (d *Daemon) BuildStorageReport(ctx context.Context, opts StorageReportOptions) (DiskUsageReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return DiskUsageReport{}, err
	}

	d.storageCache.mu.Lock()
	overallTimeout := d.storageCache.syncRequestTimeout
	if overallTimeout <= 0 {
		overallTimeout = storageSyncRequestTimeout
	}
	wantFresh := opts.Refresh
	refresh := opts.Refresh
	var minSeq uint64
	if wantFresh {
		minSeq = d.storageCache.seq
	}
	d.storageCache.mu.Unlock()

	callCtx, callCancel := context.WithTimeout(ctx, overallTimeout)
	defer callCancel()

	for {
		if err := callCtx.Err(); err != nil {
			return DiskUsageReport{}, err
		}

		now := time.Now()
		d.storageCache.mu.Lock()
		if err := d.storageBgContextLocked().Err(); err != nil {
			d.storageCache.mu.Unlock()
			return DiskUsageReport{}, err
		}
		if !refresh {
			if cached, ok := d.pickCachedStorageReportLocked(now, opts.IncludeGit, wantFresh, minSeq); ok {
				d.storageCache.mu.Unlock()
				return cached, nil
			}
		}

		job := d.ensureStorageScanLocked(now, false, opts.IncludeGit, refresh, wantFresh, minSeq)
		job.waiters++
		waitCh := job.done
		if !opts.IncludeGit {
			waitCh = job.baseDone
		}
		d.storageCache.mu.Unlock()

		select {
		case <-waitCh:
			d.storageCache.mu.Lock()
			job.waiters--
			superseded := job.superseded
			stale := job.revoked || d.storageCache.generation != job.gen
			if !opts.IncludeGit {
				err := job.baseErr
				hasBase := job.hasBase
				baseSeq := job.baseSeq
				var result DiskUsageReport
				if !stale && hasBase {
					result = cloneDiskUsageReport(job.baseReport)
				}
				d.storageCache.mu.Unlock()
				if callErr := callCtx.Err(); callErr != nil {
					return DiskUsageReport{}, callErr
				}
				if stale {
					if superseded {
						refresh = false
						continue
					}
					return DiskUsageReport{}, context.Canceled
				}
				if err != nil {
					if superseded && errors.Is(err, context.Canceled) {
						refresh = false
						continue
					}
					return result, err
				}
				if hasBase && (!wantFresh || baseSeq > minSeq) {
					return result, nil
				}
				refresh = false
				continue
			}

			err := job.err
			hasFull := job.hasFull
			fullSeq := job.fullSeq
			var result DiskUsageReport
			if !stale && hasFull {
				result = cloneDiskUsageReport(job.fullReport)
			}
			d.storageCache.mu.Unlock()
			if callErr := callCtx.Err(); callErr != nil {
				return DiskUsageReport{}, callErr
			}
			if stale {
				if superseded {
					refresh = false
					continue
				}
				return DiskUsageReport{}, context.Canceled
			}
			if err != nil {
				if superseded && errors.Is(err, context.Canceled) {
					refresh = false
					continue
				}
				return result, err
			}
			if hasFull && (!wantFresh || fullSeq > minSeq) {
				return result, nil
			}
			refresh = false
			continue
		case <-callCtx.Done():
			d.storageCache.mu.Lock()
			job.waiters--
			shouldCancel := !job.async && job.waiters <= 0 && d.storageCache.inFlight == job
			if shouldCancel {
				d.revokeStorageScanJobLocked(job, false)
			}
			d.storageCache.mu.Unlock()
			if shouldCancel {
				job.cancel()
			}
			return DiskUsageReport{}, callCtx.Err()
		}
	}
}

// GetStorageReportAsync returns immediately with the best available snapshot
// (or an empty scanning shell) and triggers a background two-phase scan when
// needed. This decouples Desktop UI requests from long filesystem walks.
//
// In async mode the daemon always runs the full two-phase scan (base disk
// snapshot followed by Git state and orphan-session enrichment), so
// opts.IncludeGit is intentionally ignored.
func (d *Daemon) GetStorageReportAsync(opts StorageReportOptions) DiskUsageReport {
	now := time.Now()
	d.storageCache.mu.Lock()
	defer d.storageCache.mu.Unlock()

	if opts.Refresh {
		job := d.ensureStorageScanLocked(now, true, true, true, true, 0)
		out, hasSnap, withGit := d.storageSnapshotLocked(now)
		out.Scanning = true
		out.HasSnapshot = boolPtr(hasSnap)
		out.WithGit = boolPtr(withGit)
		out.ScanPhase = job.phase
		out.ScannedTasks = job.scanned
		out.TotalTasks = job.total
		return out
	}

	if job := d.storageCache.inFlight; job != nil {
		job.async = true
		job.includeGit = true
		out, hasSnap, withGit := d.storageSnapshotLocked(now)
		out.Scanning = true
		out.HasSnapshot = boolPtr(hasSnap)
		out.WithGit = boolPtr(withGit)
		out.ScanPhase = job.phase
		out.ScannedTasks = job.scanned
		out.TotalTasks = job.total
		return out
	}

	// Keep recent scan errors visible to every poller until TTL expiry or an
	// explicit refresh / cache invalidation / subsequent successful scan clears it.
	if d.storageCache.lastError != "" && now.Sub(d.storageCache.lastErrorAt) < storageLastErrorTTL {
		out, hasSnap, withGit := d.storageSnapshotLocked(now)
		out.Scanning = false
		out.HasSnapshot = boolPtr(hasSnap)
		out.WithGit = boolPtr(withGit)
		out.ScanError = d.storageCache.lastError
		out.ScanErrorCode = d.storageCache.lastErrorCode
		return out
	}

	_, _, _, fullFresh := d.storageCacheStateLocked(now)
	if fullFresh {
		out := cloneDiskUsageReport(d.storageCache.fullReport)
		out.Scanning = false
		out.HasSnapshot = boolPtr(true)
		out.WithGit = boolPtr(true)
		return out
	}

	out, hasSnap, withGit := d.storageSnapshotLocked(now)
	job := d.ensureStorageScanLocked(now, true, true, false, false, 0)
	out.Scanning = true
	out.HasSnapshot = boolPtr(hasSnap)
	out.WithGit = boolPtr(withGit)
	out.ScanPhase = job.phase
	out.ScannedTasks = job.scanned
	out.TotalTasks = job.total
	return out
}

func (d *Daemon) invalidateStorageCache() {
	d.storageCache.mu.Lock()
	old := d.storageCache.inFlight
	d.revokeStorageScanJobLocked(old, true)
	d.storageCache.seq++
	d.storageCache.baseGeneratedAt = time.Time{}
	d.storageCache.baseSeq = 0
	d.storageCache.fullGeneratedAt = time.Time{}
	d.storageCache.fullSeq = 0
	d.storageCache.lastError = ""
	d.storageCache.lastErrorCode = ""
	d.storageCache.lastErrorAt = time.Time{}
	d.storageCache.mu.Unlock()
	if old != nil {
		old.cancel()
	}
}

func classifyTaskStorageSafety(ctx context.Context, taskDir string, merged mergedPRHeads) (gitState string, protectionReason string, safeToDelete bool) {
	repos := inspectTaskWorkdir(ctx, taskDir, merged)
	checkouts := append(repos.checkouts, repos.others...)
	if repos.incomplete {
		checkouts = append(checkouts, workdirCheckoutInfo{State: checkoutStateUnknown})
	}

	if len(checkouts) == 0 {
		return "no_repo", "", true
	}

	worst := checkoutStateUnchanged
	for _, c := range checkouts {
		switch c.State {
		case checkoutStateDirty:
			return "dirty", "uncommitted_changes", false
		case checkoutStateUnpushed:
			if worst != checkoutStateDirty {
				worst = checkoutStateUnpushed
			}
		case checkoutStateUnknown:
			if worst != checkoutStateDirty && worst != checkoutStateUnpushed {
				worst = checkoutStateUnknown
			}
		case checkoutStatePushedUnmerged:
			if worst == checkoutStateUnchanged || worst == checkoutStateMerged {
				worst = checkoutStatePushedUnmerged
			}
		case checkoutStateMerged:
			if worst == checkoutStateUnchanged {
				worst = checkoutStateMerged
			}
		}
	}

	switch worst {
	case checkoutStateUnpushed:
		return "unpushed", "unpushed_commits", false
	case checkoutStateUnknown:
		return "unknown", "git_state_unknown", false
	case checkoutStatePushedUnmerged:
		return "pushed_unmerged", "", true
	case checkoutStateMerged:
		return "merged", "", true
	default:
		return "unchanged", "", true
	}
}

// CleanStorage executes targeted or batch storage cleanup requests safely.
func (d *Daemon) CleanStorage(ctx context.Context, req StorageCleanRequest) (StorageCleanResponse, error) {
	resp := StorageCleanResponse{
		Mode:   req.Mode,
		DryRun: req.DryRun,
		Items:  []StorageCleanItemResult{},
	}

	switch req.Mode {
	case "safe_gc":
		gcReport := d.RunManualGC(ctx, ManualGCOptions{DryRun: req.DryRun})
		resp.TotalItems = gcReport.TotalItems
		resp.TotalBytesReclaimed = gcReport.TotalBytesReclaimed
		resp.Skipped = gcReport.SkippedActive
		resp.Errors = gcReport.Errors
		for _, item := range gcReport.Items {
			resp.Items = append(resp.Items, StorageCleanItemResult{
				Path:           item.Path,
				Action:         item.Action,
				Reason:         item.Reason,
				BytesReclaimed: item.Bytes,
				Removed:        !req.DryRun,
			})
		}
		if !req.DryRun {
			d.invalidateStorageCache()
		}
		return resp, nil

	case "artifacts", "delete":
		d.gcMu.Lock()
		defer d.gcMu.Unlock()
		for _, rawPath := range req.TargetPaths {
			item := d.cleanSingleTaskPath(ctx, rawPath, req.Mode, req.Force, req.DryRun)
			resp.Items = append(resp.Items, item)
			if item.Error != "" {
				resp.Errors = append(resp.Errors, item.Error)
				resp.Skipped++
				continue
			}
			if item.Removed || req.DryRun {
				resp.TotalItems++
				resp.TotalBytesReclaimed += item.BytesReclaimed
			} else {
				resp.Skipped++
			}
		}
		if !req.DryRun {
			d.invalidateStorageCache()
		}
		return resp, nil

	case "repo_cache":
		d.gcMu.Lock()
		defer d.gcMu.Unlock()
		reposRoot := filepath.Join(d.cfg.WorkspacesRoot, reposDirName)
		for _, rawPath := range req.TargetPaths {
			item := d.cleanSingleRepoCache(reposRoot, rawPath, req.DryRun)
			resp.Items = append(resp.Items, item)
			if item.Error != "" {
				resp.Errors = append(resp.Errors, item.Error)
				resp.Skipped++
				continue
			}
			if item.Removed || req.DryRun {
				resp.TotalItems++
				resp.TotalBytesReclaimed += item.BytesReclaimed
			} else {
				resp.Skipped++
			}
		}
		if !req.DryRun {
			d.invalidateStorageCache()
		}
		return resp, nil

	case "trash":
		d.gcMu.Lock()
		defer d.gcMu.Unlock()
		if d.trash != nil {
			trashCount, trashBytes := d.trash.Stats()
			if !req.DryRun && trashCount > 0 {
				removed, _ := d.trash.DrainOnce(ctx)
				if removed > 0 {
					resp.Items = append(resp.Items, StorageCleanItemResult{
						Path:           d.trash.trashDir(),
						Action:         "drain_trash",
						BytesReclaimed: trashBytes,
						Removed:        true,
					})
					resp.TotalItems += removed
					resp.TotalBytesReclaimed += trashBytes
				}
			} else if req.DryRun && trashCount > 0 {
				resp.Items = append(resp.Items, StorageCleanItemResult{
					Path:           d.trash.trashDir(),
					Action:         "drain_trash",
					BytesReclaimed: trashBytes,
				})
				resp.TotalItems += trashCount
				resp.TotalBytesReclaimed += trashBytes
			}
		}
		claudeDir := resolveDefaultClaudeConfigDir()
		if claudeDir != "" && d.cfg.GCClaudeSessionTTL > 0 {
			if req.DryRun {
				c, b := MeasureClaudeOrphanSessions(ctx, claudeDir, d.cfg.WorkspacesRoot, d.activeEnvRootsSnapshot(), d.cfg.GCClaudeSessionTTL, DefaultGCClaudeSessionGrace, time.Now())
				if c > 0 {
					resp.Items = append(resp.Items, StorageCleanItemResult{
						Path:           filepath.Join(claudeDir, "projects"),
						Action:         "prune_claude_sessions",
						BytesReclaimed: b,
					})
					resp.TotalItems += c
					resp.TotalBytesReclaimed += b
				}
			} else {
				c, b := PruneClaudeOrphanSessions(ctx, claudeDir, d.cfg.WorkspacesRoot, d.activeEnvRootsSnapshot(), d.cfg.GCClaudeSessionTTL, DefaultGCClaudeSessionGrace, time.Now(), claudeOrphanSweepMaxPerCycle, d.logger)
				if c > 0 {
					resp.Items = append(resp.Items, StorageCleanItemResult{
						Path:           filepath.Join(claudeDir, "projects"),
						Action:         "prune_claude_sessions",
						BytesReclaimed: b,
						Removed:        true,
					})
					resp.TotalItems += c
					resp.TotalBytesReclaimed += b
				}
			}
		}
		if !req.DryRun {
			d.invalidateStorageCache()
		}
		return resp, nil

	default:
		return resp, fmt.Errorf("unsupported clean mode %q", req.Mode)
	}
}

func (d *Daemon) cleanSingleTaskPath(ctx context.Context, rawPath, mode string, force, dryRun bool) StorageCleanItemResult {
	res := StorageCleanItemResult{Path: rawPath, Action: mode}
	taskDir, err := validateContainedDir(d.cfg.WorkspacesRoot, rawPath, 2)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Path = taskDir

	if d.isActiveEnvRoot(taskDir) || (d.environments != nil && d.environments.servesFrom(taskDir)) {
		res.Reason = "active_task_protected"
		res.Error = "refusing to clean an active task or running local environment"
		return res
	}

	if _, ownerErr := d.gcTaskDirOwner(taskDir); ownerErr != nil {
		res.Reason = "unowned_directory"
		res.Error = "refusing to clean directory without valid task ownership: " + ownerErr.Error()
		return res
	}

	if mode == "artifacts" {
		if dryRun {
			matcher := newArtifactMatcher(d.cfg.GCArtifactPatterns, nil)
			m := measureTaskFootprint(taskDir, matcher)
			res.BytesReclaimed = m.artifactReclaimableBytes
			return res
		}
		release, reserved := d.reserveEnvRootForGC(taskDir)
		if !reserved {
			res.Reason = "active_task_protected"
			res.Error = "task became active before artifact cleanup"
			return res
		}
		defer release()

		if d.environments != nil && d.environments.servesFrom(taskDir) {
			res.Reason = "active_task_protected"
			res.Error = "local environment started serving from directory before artifact cleanup"
			return res
		}
		if _, ownerErr := d.gcTaskDirOwner(taskDir); ownerErr != nil {
			res.Reason = "unowned_directory"
			res.Error = "refusing to clean directory without valid task ownership: " + ownerErr.Error()
			return res
		}

		removed, bytesReclaimed, _ := d.cleanTaskArtifacts(ctx, taskDir, d.cfg.GCArtifactPatterns)
		res.BytesReclaimed = bytesReclaimed
		res.Removed = removed > 0
		return res
	}

	// mode == "delete"
	refuseUnsafe := func(gitState, protReason string) StorageCleanItemResult {
		res.Reason = protReason
		res.Error = fmt.Sprintf("refusing to delete task directory with git state %q without force=true", gitState)
		return res
	}
	if dryRun {
		gitState, protReason, safe := classifyTaskStorageSafety(ctx, taskDir, d.mergedPRHeadsFor(taskDir))
		if !safe && !force {
			return refuseUnsafe(gitState, protReason)
		}
		res.BytesReclaimed = physicalReclaimableDirBytes(taskDir)
		res.Reason = gitState
		return res
	}

	release, reserved := d.reserveEnvRootForGC(taskDir)
	if !reserved {
		res.Reason = "active_task_protected"
		res.Error = "task became active before deletion"
		return res
	}
	defer release()

	if d.environments != nil && d.environments.servesFrom(taskDir) {
		res.Reason = "active_task_protected"
		res.Error = "local environment started serving from directory before deletion"
		return res
	}
	if _, ownerErr := d.gcTaskDirOwner(taskDir); ownerErr != nil {
		res.Reason = "unowned_directory"
		res.Error = "refusing to clean directory without valid task ownership: " + ownerErr.Error()
		return res
	}
	// The reservation keeps tasks from writing here between this decision and
	// the removal. Files a person saves meanwhile are caught by the second look
	// after measuring, unless they asked to delete whatever is there.
	ask, known := splitMergedPRHeads(d.mergedPRHeadsFor(taskDir))
	gitState, protReason, safe := classifyTaskStorageSafety(ctx, taskDir, ask)
	if !safe && !force {
		return refuseUnsafe(gitState, protReason)
	}

	bytesReclaimed, removed := d.cleanTaskDirIf(taskDir, func() bool {
		if force {
			return true
		}
		gitState, protReason, safe = classifyTaskStorageSafety(ctx, taskDir, known)
		return safe
	})
	if !safe && !force {
		return refuseUnsafe(gitState, protReason)
	}
	res.BytesReclaimed = bytesReclaimed
	res.Removed = removed
	res.Reason = gitState
	if !removed {
		res.Error = "failed to remove task directory"
	}
	return res
}

func (d *Daemon) cleanSingleRepoCache(reposRoot, rawPath string, dryRun bool) StorageCleanItemResult {
	res := StorageCleanItemResult{Path: rawPath, Action: "repo_cache"}
	repoPath, err := validateContainedDir(reposRoot, rawPath, 2)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.Path = repoPath

	if strings.HasSuffix(filepath.Base(repoPath), ".shared") || !isBareRepo(repoPath) {
		res.Reason = "not_bare_repo"
		res.Error = "target is not a bare repository cache"
		return res
	}

	if dryRun {
		if wtCount := countLinkedWorktreesInBareRepo(repoPath); wtCount > 0 {
			res.Reason = "active_worktrees"
			res.Error = fmt.Sprintf("cannot remove repo cache with %d active linked worktree(s)", wtCount)
			return res
		}
		res.BytesReclaimed = physicalReclaimableDirBytes(repoPath)
		return res
	}

	runRemoval := func() error {
		if strings.HasSuffix(filepath.Base(repoPath), ".shared") || !isBareRepo(repoPath) {
			res.Reason = "not_bare_repo"
			res.Error = "target is not a bare repository cache"
			return nil
		}
		if wtCount := countLinkedWorktreesInBareRepo(repoPath); wtCount > 0 {
			res.Reason = "active_worktrees"
			res.Error = fmt.Sprintf("cannot remove repo cache with %d active linked worktree(s)", wtCount)
			return nil
		}
		res.BytesReclaimed = physicalReclaimableDirBytes(repoPath)
		if err := d.removeDirAsyncOrSync(repoPath); err != nil {
			res.Error = err.Error()
			return nil
		}
		res.Removed = true
		return nil
	}

	if d.repoCache != nil {
		if lockErr := d.repoCache.WithRepoLock(repoPath, runRemoval); lockErr != nil {
			res.Error = "acquire repo cache lock: " + lockErr.Error()
			res.Removed = false
		}
		return res
	}
	_ = runRemoval()
	return res
}

// validateContainedDir resolves root and target and verifies target sits at the
// exact expected depth strictly inside root without symlink escape.
func validateContainedDir(root, rawTarget string, expectedDepth int) (string, error) {
	if root == "" || strings.TrimSpace(rawTarget) == "" {
		return "", errors.New("target path is required")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	resolvedRoot := filepath.Clean(absRoot)
	if r, err := util.ResolveSymlinks(absRoot); err == nil && r != "" {
		resolvedRoot = filepath.Clean(r)
	}

	absTarget, err := filepath.Abs(rawTarget)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(absTarget)
	if err != nil {
		return "", err
	}
	if info.Mode()&linkedDirModes != 0 || !info.IsDir() {
		return "", errors.New("target must be a real directory")
	}
	resolvedTarget := filepath.Clean(absTarget)
	if r, err := util.ResolveSymlinks(absTarget); err == nil && r != "" {
		resolvedTarget = filepath.Clean(r)
	}

	rel, err := filepath.Rel(resolvedRoot, resolvedTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", errors.New("target path escapes workspaces root")
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if expectedDepth > 0 && len(parts) != expectedDepth {
		return "", fmt.Errorf("unexpected target path depth %d (want %d)", len(parts), expectedDepth)
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", errors.New("invalid path segment in target")
		}
	}
	return absTarget, nil
}

// diskUsageHandler handles GET /disk-usage on the localhost daemon health server.
func (d *Daemon) diskUsageHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		q := r.URL.Query()
		includeGit := q.Get("include_git") != "false"
		refresh := q.Get("refresh") == "true" || q.Get("refresh") == "1"
		async := q.Get("async") == "true" || q.Get("async") == "1"

		if async {
			report := d.GetStorageReportAsync(StorageReportOptions{
				IncludeGit: includeGit,
				Refresh:    refresh,
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(report)
			return
		}

		report, err := d.BuildStorageReport(r.Context(), StorageReportOptions{
			IncludeGit: includeGit,
			Refresh:    refresh,
		})
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			if errors.Is(err, context.DeadlineExceeded) {
				http.Error(w, err.Error(), http.StatusGatewayTimeout)
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(report)
	}
}

// storageCleanHandler handles POST /storage/clean on the localhost daemon health server.
func (d *Daemon) storageCleanHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req StorageCleanRequest
		if r.Body != nil {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Mode == "" {
			req.Mode = "safe_gc"
		}
		resp, err := d.CleanStorage(r.Context(), req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}
