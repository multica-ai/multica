package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/util"
)

const (
	// maxDiskUsageEntriesPerTask caps filesystem entries walked inside a single
	// task directory so a pathological tree cannot stall disk-usage scans.
	maxDiskUsageEntriesPerTask = 200_000

	// diskUsageTaskScanTimeout caps wall-clock scan time per task directory.
	diskUsageTaskScanTimeout = 10 * time.Second

	// diskUsageScanWorkers bounds concurrent directory walks across task dirs.
	diskUsageScanWorkers = 6

	// diskUsageRepoCacheWorkers bounds concurrent walks across bare repo caches.
	diskUsageRepoCacheWorkers = 4
)

// TaskDiskUsage describes one task workdir's footprint on disk.
//
// ParentID is the id of the record that governs this directory's lifecycle,
// discriminated by Kind (issue id, chat session id, autopilot run id, or task
// id). ParentStatus is that record's current status; it stays empty until
// ResolveParentStatuses fills it in, because ScanDiskUsage itself is purely
// local and .gc_meta.json does not persist a status.
type TaskDiskUsage struct {
	WorkspaceID              string `json:"workspace_id"`
	WorkspaceShort           string `json:"workspace_short"`
	TaskShort                string `json:"task_short"`
	DisplayLabel             string `json:"display_label,omitempty"`
	Path                     string `json:"path"`
	Kind                     string `json:"kind"`
	ParentID                 string `json:"parent_id,omitempty"`
	ParentStatus             string `json:"parent_status"`
	LocalDirectory           bool   `json:"local_directory,omitempty"`
	AgeSeconds               int64  `json:"age_seconds"`
	SizeBytes                int64  `json:"size_bytes"`
	ArtifactSizeBytes        int64  `json:"artifact_size_bytes"`
	PhysicalBytes            int64  `json:"physical_bytes"`
	ReclaimableBytes         int64  `json:"reclaimable_bytes"`
	ArtifactReclaimableBytes int64  `json:"artifact_reclaimable_bytes"`
	DedupSavedBytes          int64  `json:"dedup_saved_bytes,omitempty"`
	HasPnpmVirtualStore      bool   `json:"has_pnpm_virtual_store,omitempty"`
	ScanTruncated            bool   `json:"scan_truncated,omitempty"`
	GitState                 string `json:"git_state,omitempty"`
	IsActive                 bool   `json:"is_active,omitempty"`
	ProtectionReason         string `json:"protection_reason,omitempty"`
	SafeToDelete             bool   `json:"safe_to_delete,omitempty"`
}

// RepoCacheDiskUsage describes one bare repository cache under `.repos/`.
type RepoCacheDiskUsage struct {
	WorkspaceID   string    `json:"workspace_id"`
	Name          string    `json:"name"`
	Path          string    `json:"path"`
	SizeBytes     int64     `json:"size_bytes"`
	PhysicalBytes int64     `json:"physical_bytes"`
	WorktreeCount int       `json:"worktree_count"`
	LastModified  time.Time `json:"last_modified,omitempty"`
	SafeToRemove  bool      `json:"safe_to_remove"`
}

// WorkspaceDiskUsage aggregates per-workspace footprint across all tasks.
// ArtifactRatio is the fraction (0..1) of SizeBytes that the GC artifact
// cleanup could reclaim — kept here so the JSON consumer doesn't have to
// re-derive it (and so the table view can render the column without dividing
// by zero on empty workspaces).
type WorkspaceDiskUsage struct {
	WorkspaceID              string  `json:"workspace_id"`
	WorkspaceShort           string  `json:"workspace_short"`
	TaskCount                int     `json:"task_count"`
	SizeBytes                int64   `json:"size_bytes"`
	ArtifactSizeBytes        int64   `json:"artifact_size_bytes"`
	PhysicalBytes            int64   `json:"physical_bytes"`
	ReclaimableBytes         int64   `json:"reclaimable_bytes"`
	ArtifactReclaimableBytes int64   `json:"artifact_reclaimable_bytes"`
	ArtifactRatio            float64 `json:"artifact_ratio"`
	OldestAgeSeconds         int64   `json:"oldest_age_seconds"`
}

// DiskUsageReport is the full result of a single ScanDiskUsage call. Total*
// fields always reflect the entire scan, never the post-`--top` truncated
// view — consumers that need the displayed subtotals can sum the slice.
type DiskUsageReport struct {
	WorkspacesRoot                string               `json:"workspaces_root"`
	GeneratedAt                   time.Time            `json:"generated_at"`
	ArtifactPatterns              []string             `json:"artifact_patterns"`
	ManagedArtifactSubpaths       []string             `json:"managed_artifact_subpaths"`
	Tasks                         []TaskDiskUsage      `json:"tasks"`
	Workspaces                    []WorkspaceDiskUsage `json:"workspaces"`
	RepoCaches                    []RepoCacheDiskUsage `json:"repo_caches,omitempty"`
	TotalTaskCount                int                  `json:"total_task_count"`
	TotalWorkspaceCount           int                  `json:"total_workspace_count"`
	TotalSizeBytes                int64                `json:"total_size_bytes"`
	TotalArtifactSizeBytes        int64                `json:"total_artifact_size_bytes"`
	TotalPhysicalBytes            int64                `json:"total_physical_bytes"`
	TotalReclaimableBytes         int64                `json:"total_reclaimable_bytes"`
	TotalArtifactReclaimableBytes int64                `json:"total_artifact_reclaimable_bytes"`
	TotalArtifactRatio            float64              `json:"total_artifact_ratio"`
	// RepoCacheSizeBytes is the bare-repo cache (.repos) footprint. It is a
	// sibling of the task directories, not one of them, so it is reported
	// separately and deliberately excluded from Total*: those totals describe
	// task dirs, and folding a shared cache into them would double-count it
	// against per-task numbers that do not contain it.
	RepoCacheSizeBytes     int64 `json:"repo_cache_size_bytes"`
	RepoCachePhysicalBytes int64 `json:"repo_cache_physical_bytes"`
	RepoCacheCount         int   `json:"repo_cache_count"`
	TrashSizeBytes         int64 `json:"trash_size_bytes,omitempty"`
	TrashEntryCount        int   `json:"trash_entry_count,omitempty"`
	OrphanSessionBytes     int64 `json:"orphan_session_bytes,omitempty"`
	OrphanSessionCount     int   `json:"orphan_session_count,omitempty"`
	MaxBytes               int64 `json:"max_bytes,omitempty"`
	SafeReclaimableBytes   int64 `json:"safe_reclaimable_bytes,omitempty"`
	// Async snapshot metadata (populated only by GET /disk-usage?async=true).
	Scanning      bool   `json:"scanning,omitempty"`
	HasSnapshot   *bool  `json:"has_snapshot,omitempty"`
	WithGit       *bool  `json:"with_git,omitempty"`
	ScannedTasks  int    `json:"scanned_tasks,omitempty"`
	TotalTasks    int    `json:"total_tasks,omitempty"`
	ScanPhase     string `json:"scan_phase,omitempty"`
	ScanError     string `json:"scan_error,omitempty"`
	ScanErrorCode string `json:"scan_error_code,omitempty"`
}

// DiskUsageRoot pairs a workspaces root with the profile it was derived from
// ("" = the default root). ScanDiskUsageRoots scans each one and labels its
// report with the profile so the cross-root view can attribute footprint back
// to a profile (e.g. the Desktop app's `desktop-<host>` root).
type DiskUsageRoot struct {
	Profile string
	Root    string
}

// RootDiskUsage is one root's report inside an AggregateDiskUsageReport.
type RootDiskUsage struct {
	Profile string          `json:"profile"`
	Report  DiskUsageReport `json:"report"`
}

// AggregateDiskUsageReport is the result of scanning several workspace roots in
// one pass. Total* fields are the grand totals across every root's full scan
// (never the post-`--top` truncated view) so the combined footprint stays
// accurate even when each root's table is trimmed for display.
type AggregateDiskUsageReport struct {
	GeneratedAt             time.Time       `json:"generated_at"`
	ArtifactPatterns        []string        `json:"artifact_patterns"`
	ManagedArtifactSubpaths []string        `json:"managed_artifact_subpaths"`
	Roots                   []RootDiskUsage `json:"roots"`
	TotalTaskCount          int             `json:"total_task_count"`
	TotalWorkspaceCount     int             `json:"total_workspace_count"`
	TotalSizeBytes          int64           `json:"total_size_bytes"`
	TotalArtifactSizeBytes  int64           `json:"total_artifact_size_bytes"`
	TotalPhysicalBytes      int64           `json:"total_physical_bytes"`
	TotalReclaimableBytes   int64           `json:"total_reclaimable_bytes"`
	TotalArtifactRatio      float64         `json:"total_artifact_ratio"`
	TotalRepoCacheSizeBytes int64           `json:"total_repo_cache_size_bytes"`
	TotalRepoCacheCount     int             `json:"total_repo_cache_count"`
}

// ScanDiskUsageRoots scans every root in order and returns the combined report.
func ScanDiskUsageRoots(roots []DiskUsageRoot, artifactPatterns []string) (AggregateDiskUsageReport, error) {
	return ScanDiskUsageRootsContext(context.Background(), roots, artifactPatterns)
}

// ScanDiskUsageRootsContext scans every root in order, honoring ctx cancellation.
func ScanDiskUsageRootsContext(ctx context.Context, roots []DiskUsageRoot, artifactPatterns []string) (AggregateDiskUsageReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	agg := AggregateDiskUsageReport{GeneratedAt: time.Now().UTC()}
	matcher := newArtifactMatcher(artifactPatterns, execenv.ManagedReclaimableArtifactSubpaths())
	agg.ArtifactPatterns = sortedKeys(matcher.basenames)
	agg.ManagedArtifactSubpaths = matcher.managedSubpaths()

	// Compare roots as absolute paths: the walkers below see absolute paths,
	// so a relative root would otherwise never match an excluded subtree.
	absRoots := make([]string, len(roots))
	for i, r := range roots {
		absRoots[i] = r.Root
		if abs, err := filepath.Abs(r.Root); err == nil {
			absRoots[i] = abs
		}
	}
	for i, r := range roots {
		if err := ctx.Err(); err != nil {
			return agg, err
		}
		// A nested profile can have its workspace root inside another
		// profile's root. Count that subtree only in its own report.
		var excluded []string
		for j, candidate := range absRoots {
			if j == i || candidate == absRoots[i] {
				continue
			}
			if rel, err := filepath.Rel(absRoots[i], candidate); err == nil && rel != "." && filepath.IsLocal(rel) {
				excluded = append(excluded, candidate)
			}
		}
		report, err := scanDiskUsage(ctx, r.Root, artifactPatterns, excluded, nil)
		if err != nil {
			return agg, err
		}
		agg.Roots = append(agg.Roots, RootDiskUsage{Profile: r.Profile, Report: report})
		agg.TotalTaskCount += report.TotalTaskCount
		agg.TotalWorkspaceCount += report.TotalWorkspaceCount
		agg.TotalSizeBytes += report.TotalSizeBytes
		agg.TotalArtifactSizeBytes += report.TotalArtifactSizeBytes
		agg.TotalPhysicalBytes += report.TotalPhysicalBytes
		agg.TotalReclaimableBytes += report.TotalReclaimableBytes
		agg.TotalRepoCacheSizeBytes += report.RepoCacheSizeBytes
		agg.TotalRepoCacheCount += report.RepoCacheCount
	}
	agg.TotalArtifactRatio = ratio(agg.TotalArtifactSizeBytes, agg.TotalSizeBytes)
	return agg, nil
}

// DiskUsageKindUnknown is the kind reported for task directories whose
// .gc_meta.json is missing or unreadable.
const DiskUsageKindUnknown = "unknown"

// ScanDiskUsage walks workspacesRoot and returns the disk-usage report. The
// walk is read-only, never follows symlinks or Windows junctions, deduplicates
// hardlinks per (dev, ino), excludes pnpm virtual stores from reclaimable
// bytes, and reports both apparent logical size and true reclaimable physical
// bytes.
func ScanDiskUsage(workspacesRoot string, artifactPatterns []string) (DiskUsageReport, error) {
	return ScanDiskUsageContext(context.Background(), workspacesRoot, artifactPatterns)
}

// ScanDiskUsageContext walks workspacesRoot concurrently with bounded workers
// and stops promptly when ctx is cancelled.
func ScanDiskUsageContext(ctx context.Context, workspacesRoot string, artifactPatterns []string) (DiskUsageReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return scanDiskUsage(ctx, workspacesRoot, artifactPatterns, nil, nil)
}

type taskScanJob struct {
	taskDir           string
	physicalWorkspace string
	taskShort         string
}

// scanDiskUsage is ScanDiskUsageContext with a set of absolute directories that
// belong to other, separately scanned workspace roots and must be skipped, plus
// an optional progress callback invoked as tasks complete.
func scanDiskUsage(
	ctx context.Context,
	workspacesRoot string,
	artifactPatterns, excludedRoots []string,
	onProgress func(scanned, total int),
) (DiskUsageReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	report := DiskUsageReport{
		WorkspacesRoot:   workspacesRoot,
		GeneratedAt:      time.Now().UTC(),
		ArtifactPatterns: nil,
	}
	if workspacesRoot == "" {
		return report, fmt.Errorf("disk-usage: workspaces root is required")
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}

	matcher := newArtifactMatcher(artifactPatterns, execenv.ManagedReclaimableArtifactSubpaths())
	report.ArtifactPatterns = sortedKeys(matcher.basenames)
	report.ManagedArtifactSubpaths = matcher.managedSubpaths()

	wsEntries, err := os.ReadDir(workspacesRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return report, nil
		}
		return report, fmt.Errorf("disk-usage: read workspaces root: %w", err)
	}

	var reposDir string
	var trashDir string
	var jobs []taskScanJob

	for _, wsEntry := range wsEntries {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if !wsEntry.IsDir() {
			continue
		}
		wsDir := filepath.Join(workspacesRoot, wsEntry.Name())
		if isExcludedDiskUsageRoot(wsDir, excludedRoots) {
			continue
		}
		if wsEntry.Name() == reposDirName {
			reposDir = wsDir
			continue
		}
		if wsEntry.Name() == gcTrashDirName {
			trashDir = wsDir
			continue
		}
		if strings.HasPrefix(wsEntry.Name(), ".") {
			continue
		}
		physicalWorkspace := wsEntry.Name()
		taskEntries, err := os.ReadDir(wsDir)
		if err != nil {
			continue
		}
		for _, t := range taskEntries {
			if !t.IsDir() {
				continue
			}
			taskDir := filepath.Join(wsDir, t.Name())
			if isExcludedDiskUsageRoot(taskDir, excludedRoots) {
				continue
			}
			jobs = append(jobs, taskScanJob{
				taskDir:           taskDir,
				physicalWorkspace: physicalWorkspace,
				taskShort:         t.Name(),
			})
		}
	}

	totalTasks := len(jobs)
	if onProgress != nil {
		onProgress(0, totalTasks)
	}

	if reposDir != "" {
		caches, totalSize, totalPhysical, repoErr := scanRepoCachesContext(ctx, reposDir, excludedRoots)
		if repoErr != nil {
			return report, repoErr
		}
		report.RepoCaches = caches
		report.RepoCacheSizeBytes = totalSize
		report.RepoCachePhysicalBytes = totalPhysical
		report.RepoCacheCount = len(caches)
	}

	if trashDir != "" {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		report.TrashEntryCount, report.TrashSizeBytes = measureTrashDirContext(ctx, trashDir)
		if err := ctx.Err(); err != nil {
			return report, err
		}
	}

	results := make([]TaskDiskUsage, totalTasks)
	skip := make([]bool, totalTasks)

	if totalTasks > 0 {
		workers := diskUsageScanWorkers
		if totalTasks < workers {
			workers = totalTasks
		}
		jobCh := make(chan int, totalTasks)
		for i := range jobs {
			jobCh <- i
		}
		close(jobCh)

		var scanned atomic.Int32
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for idx := range jobCh {
					if ctx.Err() != nil {
						return
					}
					job := jobs[idx]
					usage, cancelled := buildTaskUsageContext(ctx, job.taskDir, job.physicalWorkspace, job.taskShort, matcher, excludedRoots)
					if cancelled || ctx.Err() != nil {
						return
					}
					if usage.Kind == DiskUsageKindUnknown && usage.SizeBytes == 0 && containsNestedDiskUsageRoot(job.taskDir, excludedRoots) {
						// This directory only leads to a separately scanned profile;
						// it is not a run in the parent profile.
						skip[idx] = true
					} else {
						results[idx] = usage
					}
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

	wsAgg := map[string]*WorkspaceDiskUsage{}
	for idx, usage := range results {
		if skip[idx] {
			continue
		}
		report.Tasks = append(report.Tasks, usage)
		report.TotalSizeBytes += usage.SizeBytes
		report.TotalArtifactSizeBytes += usage.ArtifactSizeBytes
		report.TotalPhysicalBytes += usage.PhysicalBytes
		report.TotalReclaimableBytes += usage.ReclaimableBytes
		report.TotalArtifactReclaimableBytes += usage.ArtifactReclaimableBytes

		workspaceID := usage.WorkspaceID
		ws, ok := wsAgg[workspaceID]
		if !ok {
			ws = &WorkspaceDiskUsage{
				WorkspaceID:    workspaceID,
				WorkspaceShort: usage.WorkspaceShort,
			}
			wsAgg[workspaceID] = ws
		}
		ws.TaskCount++
		ws.SizeBytes += usage.SizeBytes
		ws.ArtifactSizeBytes += usage.ArtifactSizeBytes
		ws.PhysicalBytes += usage.PhysicalBytes
		ws.ReclaimableBytes += usage.ReclaimableBytes
		ws.ArtifactReclaimableBytes += usage.ArtifactReclaimableBytes
		if usage.AgeSeconds > ws.OldestAgeSeconds {
			ws.OldestAgeSeconds = usage.AgeSeconds
		}
	}

	sort.Slice(report.Tasks, func(i, j int) bool {
		if report.Tasks[i].SizeBytes != report.Tasks[j].SizeBytes {
			return report.Tasks[i].SizeBytes > report.Tasks[j].SizeBytes
		}
		return report.Tasks[i].Path < report.Tasks[j].Path
	})

	report.Workspaces = make([]WorkspaceDiskUsage, 0, len(wsAgg))
	for _, ws := range wsAgg {
		ws.ArtifactRatio = ratio(ws.ArtifactSizeBytes, ws.SizeBytes)
		report.Workspaces = append(report.Workspaces, *ws)
	}
	sort.Slice(report.Workspaces, func(i, j int) bool {
		if report.Workspaces[i].SizeBytes != report.Workspaces[j].SizeBytes {
			return report.Workspaces[i].SizeBytes > report.Workspaces[j].SizeBytes
		}
		return report.Workspaces[i].WorkspaceID < report.Workspaces[j].WorkspaceID
	})

	report.TotalTaskCount = len(report.Tasks)
	report.TotalWorkspaceCount = len(report.Workspaces)
	report.TotalArtifactRatio = ratio(report.TotalArtifactSizeBytes, report.TotalSizeBytes)

	return report, nil
}

type repoCacheScanJob struct {
	workspaceID string
	name        string
	path        string
}

// scanRepoCachesContext inspects `.repos/<workspace-id>/<repo-dir>` concurrently
// with bounded workers and honors ctx cancellation.
func scanRepoCachesContext(ctx context.Context, reposRoot string, excludedRoots []string) (caches []RepoCacheDiskUsage, totalSize int64, totalPhysical int64, err error) {
	if err = ctx.Err(); err != nil {
		return nil, 0, 0, err
	}
	wsEntries, err := os.ReadDir(reposRoot)
	if err != nil {
		return nil, 0, 0, nil
	}
	var jobs []repoCacheScanJob
	for _, wsEntry := range wsEntries {
		if err := ctx.Err(); err != nil {
			return nil, 0, 0, err
		}
		if !wsEntry.IsDir() || strings.HasPrefix(wsEntry.Name(), ".") {
			continue
		}
		wsDir := filepath.Join(reposRoot, wsEntry.Name())
		if isExcludedDiskUsageRoot(wsDir, excludedRoots) {
			continue
		}
		repoEntries, err := os.ReadDir(wsDir)
		if err != nil {
			continue
		}
		for _, repoEntry := range repoEntries {
			if !repoEntry.IsDir() || strings.HasSuffix(repoEntry.Name(), ".shared") {
				continue
			}
			repoPath := filepath.Join(wsDir, repoEntry.Name())
			if isExcludedDiskUsageRoot(repoPath, excludedRoots) {
				continue
			}
			jobs = append(jobs, repoCacheScanJob{
				workspaceID: wsEntry.Name(),
				name:        strings.TrimSuffix(repoEntry.Name(), ".git"),
				path:        repoPath,
			})
		}
	}
	if len(jobs) == 0 {
		return nil, 0, 0, nil
	}

	results := make([]RepoCacheDiskUsage, len(jobs))
	workers := diskUsageRepoCacheWorkers
	if len(jobs) < workers {
		workers = len(jobs)
	}
	jobCh := make(chan int, len(jobs))
	for i := range jobs {
		jobCh <- i
	}
	close(jobCh)

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobCh {
				if ctx.Err() != nil {
					return
				}
				job := jobs[idx]
				m, walkErr := measureDirFootprintContext(ctx, job.path, time.Now().Add(diskUsageTaskScanTimeout), excludedRoots)
				if walkErr != nil {
					return
				}
				wtCount := countLinkedWorktreesInBareRepo(job.path)
				var modTime time.Time
				if info, statErr := os.Stat(job.path); statErr == nil {
					modTime = info.ModTime().UTC()
				}
				results[idx] = RepoCacheDiskUsage{
					WorkspaceID:   job.workspaceID,
					Name:          job.name,
					Path:          job.path,
					SizeBytes:     m.logicalBytes,
					PhysicalBytes: m.reclaimableBytes,
					WorktreeCount: wtCount,
					LastModified:  modTime,
					SafeToRemove:  wtCount == 0,
				}
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, 0, 0, err
	}

	caches = results
	for _, item := range caches {
		totalSize += item.SizeBytes
		totalPhysical += item.PhysicalBytes
	}
	sort.Slice(caches, func(i, j int) bool {
		if caches[i].PhysicalBytes != caches[j].PhysicalBytes {
			return caches[i].PhysicalBytes > caches[j].PhysicalBytes
		}
		return caches[i].Path < caches[j].Path
	})
	return caches, totalSize, totalPhysical, nil
}

func countLinkedWorktreesInBareRepo(barePath string) int {
	wtDir := filepath.Join(barePath, "worktrees")
	entries, err := os.ReadDir(wtDir)
	if err != nil {
		return 0
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		// Only count worktrees whose target working directory still exists on disk.
		gitdirFile := filepath.Join(wtDir, e.Name(), "gitdir")
		if raw, readErr := os.ReadFile(gitdirFile); readErr == nil {
			target := strings.TrimSpace(string(raw))
			if target != "" {
				if !filepath.IsAbs(target) {
					// Git computes relative links from the real registration directory.
					// Resolve it before Join cleans ".." across a symlinked workspaces root.
					dir := filepath.Dir(gitdirFile)
					if resolved, err := util.ResolveSymlinks(dir); err == nil {
						dir = resolved
					}
					target = filepath.Join(dir, target)
				}
				if _, statErr := os.Lstat(target); statErr == nil {
					count++
				}
			}
		}
	}
	return count
}

// ratio returns numerator / denominator, mapping 0/0 (and any 0 denominator)
// to 0 instead of NaN.
func ratio(numerator, denominator int64) float64 {
	if denominator <= 0 {
		return 0
	}
	return float64(numerator) / float64(denominator)
}

func buildPatternSet(patterns []string) map[string]struct{} {
	set := make(map[string]struct{}, len(patterns))
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" || strings.ContainsAny(p, "/\\") {
			continue
		}
		set[p] = struct{}{}
	}
	return set
}

func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func buildTaskUsageContext(ctx context.Context, taskDir, wsID, taskShort string, matcher artifactMatcher, excludedRoots []string) (TaskDiskUsage, bool) {
	if ctx.Err() != nil {
		return TaskDiskUsage{}, true
	}
	usage := TaskDiskUsage{
		WorkspaceID:    wsID,
		WorkspaceShort: ShortID(wsID),
		TaskShort:      taskShort,
		DisplayLabel:   deriveDisplayLabel(taskShort),
		Path:           taskDir,
		Kind:           DiskUsageKindUnknown,
	}

	metaPresent := false
	if provenance, err := execenv.ReadManagedEnvProvenance(taskDir); err == nil && provenance != nil {
		if workspaceID := strings.TrimSpace(provenance.WorkspaceID); workspaceID != "" {
			usage.WorkspaceID = workspaceID
			usage.WorkspaceShort = ShortID(workspaceID)
		}
	}
	if owner, err := execenv.ReadEnvRootOwner(taskDir); err == nil && owner != nil {
		if workspaceID := strings.TrimSpace(owner.WorkspaceID); workspaceID != "" {
			usage.WorkspaceID = workspaceID
			usage.WorkspaceShort = ShortID(workspaceID)
		}
	}
	if meta, err := execenv.ReadGCMeta(taskDir); err == nil && meta != nil {
		metaPresent = true
		if workspaceID := strings.TrimSpace(meta.WorkspaceID); workspaceID != "" {
			usage.WorkspaceID = workspaceID
			usage.WorkspaceShort = ShortID(workspaceID)
		}
		usage.Kind = string(meta.Kind)
		usage.ParentID = parentIDForMeta(meta)
		usage.LocalDirectory = meta.LocalDirectory
		if !meta.CompletedAt.IsZero() {
			usage.AgeSeconds = int64(time.Since(meta.CompletedAt).Seconds())
		} else if age, ok := gcMetaFileAge(taskDir); ok {
			usage.AgeSeconds = int64(age.Seconds())
		}
	}
	if usage.AgeSeconds <= 0 && !metaPresent {
		if info, err := os.Stat(taskDir); err == nil {
			usage.AgeSeconds = int64(time.Since(info.ModTime()).Seconds())
		}
	}

	m, err := measureTaskFootprintExcludingContext(ctx, taskDir, matcher, excludedRoots)
	if err != nil {
		return usage, true
	}
	usage.SizeBytes = m.logicalBytes
	usage.ArtifactSizeBytes = m.artifactLogicalBytes
	usage.PhysicalBytes = m.physicalBytes
	usage.ReclaimableBytes = m.reclaimableBytes
	usage.ArtifactReclaimableBytes = m.artifactReclaimableBytes
	usage.HasPnpmVirtualStore = m.hasPnpmVirtualStore
	usage.ScanTruncated = m.truncated
	if usage.SizeBytes > usage.ReclaimableBytes {
		usage.DedupSavedBytes = usage.SizeBytes - usage.ReclaimableBytes
	}
	return usage, false
}

func deriveDisplayLabel(taskShort string) string {
	// Readable task directories follow `<identifier>-<shortid>` (e.g. "mul-10884-171e7f31e129").
	parts := strings.Split(taskShort, "-")
	if len(parts) >= 3 && len(parts[len(parts)-1]) >= 8 {
		prefix := strings.Join(parts[:len(parts)-1], "-")
		if prefix != "" {
			return strings.ToUpper(prefix)
		}
	}
	return taskShort
}

func parentIDForMeta(meta *execenv.GCMeta) string {
	switch meta.Kind {
	case execenv.GCKindIssue:
		return strings.TrimSpace(meta.IssueID)
	case execenv.GCKindChat:
		return strings.TrimSpace(meta.ChatSessionID)
	case execenv.GCKindAutopilotRun:
		return strings.TrimSpace(meta.AutopilotRunID)
	case execenv.GCKindQuickCreate:
		return strings.TrimSpace(meta.TaskID)
	case execenv.GCKindDoc:
		return strings.TrimSpace(meta.DocID)
	default:
		return ""
	}
}

// ParentStatusFetcher resolves a batch of issue ids in one workspace to their
// current status.
type ParentStatusFetcher func(ctx context.Context, workspaceID string, issueIDs []string) (map[string]string, error)

// ResolveParentStatuses fills in ParentStatus on every issue-kind task in the
// report.
func ResolveParentStatuses(ctx context.Context, report *DiskUsageReport, fetch ParentStatusFetcher) error {
	if report == nil || fetch == nil {
		return nil
	}

	idsByWorkspace := map[string][]string{}
	seen := map[string]map[string]bool{}
	for _, task := range report.Tasks {
		if task.Kind != string(execenv.GCKindIssue) || task.ParentID == "" {
			continue
		}
		if seen[task.WorkspaceID] == nil {
			seen[task.WorkspaceID] = map[string]bool{}
		}
		if seen[task.WorkspaceID][task.ParentID] {
			continue
		}
		seen[task.WorkspaceID][task.ParentID] = true
		idsByWorkspace[task.WorkspaceID] = append(idsByWorkspace[task.WorkspaceID], task.ParentID)
	}
	if len(idsByWorkspace) == 0 {
		return nil
	}

	var firstErr error
	statuses := make(map[string]map[string]string, len(idsByWorkspace))
	for workspaceID, ids := range idsByWorkspace {
		resolved := make(map[string]string, len(ids))
		for start := 0; start < len(ids); start += issueGCBatchSize {
			end := min(start+issueGCBatchSize, len(ids))
			chunk, err := fetch(ctx, workspaceID, ids[start:end])
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			for id, status := range chunk {
				resolved[id] = status
			}
		}
		statuses[workspaceID] = resolved
	}

	for i := range report.Tasks {
		task := &report.Tasks[i]
		if task.Kind != string(execenv.GCKindIssue) || task.ParentID == "" {
			continue
		}
		if status, ok := statuses[task.WorkspaceID][task.ParentID]; ok {
			task.ParentStatus = status
		}
	}
	return firstErr
}

type inodeKey struct {
	dev uint64
	ino uint64
}

type hardlinkRecord struct {
	nlink         uint64
	seenTotal     uint64
	seenArtifacts uint64
	allocated     int64
}

type dirFootprint struct {
	logicalBytes             int64
	artifactLogicalBytes     int64
	physicalBytes            int64
	reclaimableBytes         int64
	artifactReclaimableBytes int64
	hasPnpmVirtualStore      bool
	truncated                bool
}

// measureTaskFootprint walks taskDir with hardlink deduplication, pnpm virtual
// store APFS CoW exclusion, and bounded entry/time caps.
func measureTaskFootprint(taskDir string, matcher artifactMatcher) dirFootprint {
	return measureTaskFootprintExcluding(taskDir, matcher, nil)
}

// measureTaskFootprintExcluding is measureTaskFootprint that also skips any
// directory in excludedRoots (absolute paths of other profiles' roots).
func measureTaskFootprintExcluding(taskDir string, matcher artifactMatcher, excludedRoots []string) dirFootprint {
	out, _ := measureTaskFootprintExcludingContext(context.Background(), taskDir, matcher, excludedRoots)
	return out
}

func measureTaskFootprintExcludingContext(ctx context.Context, taskDir string, matcher artifactMatcher, excludedRoots []string) (dirFootprint, error) {
	var out dirFootprint
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if taskDir == "" {
		return out, nil
	}
	absRoot, err := filepath.Abs(taskDir)
	if err != nil {
		return out, nil
	}

	deadline := time.Now().Add(diskUsageTaskScanTimeout)
	linked := map[inodeKey]*hardlinkRecord{}
	entries := 0
	var artifactRoot string
	var gitRoot string
	var pnpmNodeModulesRoot string
	var pnpmExcludedRoot string

	isUnder := func(parent, child string) bool {
		if parent == "" {
			return false
		}
		return child == parent || strings.HasPrefix(child, parent+string(filepath.Separator))
	}

	walkErr := filepath.WalkDir(absRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if path == absRoot {
			return nil
		}
		entries++
		if entries&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			if time.Now().After(deadline) {
				out.truncated = true
				return filepath.SkipAll
			}
		}
		if entries > maxDiskUsageEntriesPerTask {
			out.truncated = true
			return filepath.SkipAll
		}

		// Reset scoped subtree markers once the walk leaves their owning root.
		if artifactRoot != "" && !isUnder(artifactRoot, path) {
			artifactRoot = ""
		}
		if gitRoot != "" && !isUnder(gitRoot, path) {
			gitRoot = ""
		}
		if pnpmNodeModulesRoot != "" && !isUnder(pnpmNodeModulesRoot, path) {
			pnpmNodeModulesRoot = ""
			pnpmExcludedRoot = ""
		}

		if entry.Type()&linkedDirModes != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if entry.IsDir() {
			if isExcludedDiskUsageRoot(path, excludedRoots) {
				return filepath.SkipDir
			}
			name := entry.Name()
			if name == ".git" && gitRoot == "" && artifactRoot == "" {
				gitRoot = path
				return nil
			}
			if gitRoot == "" && artifactRoot == "" {
				if _, ok := matcher.matchDirectory(absRoot, path, entry); ok {
					artifactRoot = path
				}
			}
			// Detect pnpm virtual store: when `node_modules/.modules.yaml` is
			// present, `node_modules/.pnpm` frequently holds APFS CoW-cloned
			// blocks whose files have nlink == 1. Excluding `.pnpm` from
			// ReclaimableBytes prevents inflating reclaimable estimates while
			// still counting it in apparent SizeBytes.
			if strings.EqualFold(name, "node_modules") {
				if _, markerErr := os.Lstat(filepath.Join(path, ".modules.yaml")); markerErr == nil {
					out.hasPnpmVirtualStore = true
					pnpmNodeModulesRoot = path
					pnpmExcludedRoot = filepath.Join(path, ".pnpm")
				}
			}
			return nil
		}

		info, infoErr := entry.Info()
		if infoErr != nil || !info.Mode().IsRegular() {
			return nil
		}

		logical := info.Size()
		inArtifact := artifactRoot != "" && gitRoot == ""
		inPnpmVirtual := pnpmExcludedRoot != "" && isUnder(pnpmExcludedRoot, path)

		out.logicalBytes += logical
		if inArtifact {
			out.artifactLogicalBytes += logical
		}

		meta := readFilePhysicalMeta(info, path)
		if !meta.valid || meta.ino == 0 || meta.nlink <= 1 {
			out.physicalBytes += meta.allocatedBytes
			if !inPnpmVirtual {
				out.reclaimableBytes += meta.allocatedBytes
				if inArtifact {
					out.artifactReclaimableBytes += meta.allocatedBytes
				}
			}
			return nil
		}

		key := inodeKey{dev: meta.dev, ino: meta.ino}
		rec, exists := linked[key]
		if !exists {
			rec = &hardlinkRecord{
				nlink:     meta.nlink,
				allocated: meta.allocatedBytes,
			}
			linked[key] = rec
			// Count unique inode once in PhysicalBytes.
			out.physicalBytes += meta.allocatedBytes
		}
		if !inPnpmVirtual {
			rec.seenTotal++
			if inArtifact {
				rec.seenArtifacts++
			}
		}
		return nil
	})
	if walkErr != nil {
		return out, walkErr
	}

	// Hardlink deduplication: an inode with nlink > 1 is truly reclaimed when
	// deleting this directory ONLY if every link to that inode lives inside
	// this directory (seenTotal >= nlink). Same rule for artifact-only cleanup
	// (seenArtifacts >= nlink).
	for _, rec := range linked {
		if rec.seenTotal >= rec.nlink {
			out.reclaimableBytes += rec.allocated
		}
		if rec.seenArtifacts >= rec.nlink {
			out.artifactReclaimableBytes += rec.allocated
		}
	}

	return out, nil
}

func measureDirFootprint(dir string, deadline time.Time, excludedRoots []string) dirFootprint {
	out, _ := measureDirFootprintContext(context.Background(), dir, deadline, excludedRoots)
	return out
}

func measureDirFootprintContext(ctx context.Context, dir string, deadline time.Time, excludedRoots []string) (dirFootprint, error) {
	var out dirFootprint
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if dir == "" {
		return out, nil
	}
	absRoot, err := filepath.Abs(dir)
	if err != nil {
		return out, nil
	}
	linked := map[inodeKey]*hardlinkRecord{}
	entries := 0
	var pnpmNodeModulesRoot string
	var pnpmExcludedRoot string
	isUnder := func(parent, child string) bool {
		return parent != "" && (child == parent || strings.HasPrefix(child, parent+string(filepath.Separator)))
	}

	walkErr := filepath.WalkDir(absRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || path == absRoot {
			return nil
		}
		entries++
		if entries&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			if time.Now().After(deadline) {
				out.truncated = true
				return filepath.SkipAll
			}
		}
		if entries > maxDiskUsageEntriesPerTask {
			out.truncated = true
			return filepath.SkipAll
		}
		if pnpmNodeModulesRoot != "" && !isUnder(pnpmNodeModulesRoot, path) {
			pnpmNodeModulesRoot = ""
			pnpmExcludedRoot = ""
		}
		if entry.Type()&linkedDirModes != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if isExcludedDiskUsageRoot(path, excludedRoots) {
				return filepath.SkipDir
			}
			if strings.EqualFold(entry.Name(), "node_modules") {
				if _, markerErr := os.Lstat(filepath.Join(path, ".modules.yaml")); markerErr == nil {
					out.hasPnpmVirtualStore = true
					pnpmNodeModulesRoot = path
					pnpmExcludedRoot = filepath.Join(path, ".pnpm")
				}
			}
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil || !info.Mode().IsRegular() {
			return nil
		}
		out.logicalBytes += info.Size()
		inPnpmVirtual := pnpmExcludedRoot != "" && isUnder(pnpmExcludedRoot, path)
		meta := readFilePhysicalMeta(info, path)
		if !meta.valid || meta.ino == 0 || meta.nlink <= 1 {
			out.physicalBytes += meta.allocatedBytes
			if !inPnpmVirtual {
				out.reclaimableBytes += meta.allocatedBytes
			}
			return nil
		}
		key := inodeKey{dev: meta.dev, ino: meta.ino}
		rec, exists := linked[key]
		if !exists {
			rec = &hardlinkRecord{nlink: meta.nlink, allocated: meta.allocatedBytes}
			linked[key] = rec
			out.physicalBytes += meta.allocatedBytes
		}
		if !inPnpmVirtual {
			rec.seenTotal++
		}
		return nil
	})
	if walkErr != nil {
		return out, walkErr
	}
	for _, rec := range linked {
		if rec.seenTotal >= rec.nlink {
			out.reclaimableBytes += rec.allocated
		}
	}
	return out, nil
}

func physicalReclaimableDirBytes(dir string) int64 {
	return physicalReclaimableDirBytesContext(context.Background(), dir)
}

func physicalReclaimableDirBytesContext(ctx context.Context, dir string) int64 {
	out, err := measureDirFootprintContext(ctx, dir, time.Now().Add(diskUsageTaskScanTimeout), nil)
	if err != nil {
		return 0
	}
	return out.reclaimableBytes
}

// containsNestedDiskUsageRoot reports whether any of roots lives strictly
// below path.
func containsNestedDiskUsageRoot(path string, roots []string) bool {
	if len(roots) == 0 {
		return false
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	for _, root := range roots {
		if rel, err := filepath.Rel(path, root); err == nil && rel != "." && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

// isExcludedDiskUsageRoot reports whether path is one of excludedRoots. It
// compares lexical absolute paths without following symlinks.
func isExcludedDiskUsageRoot(path string, excludedRoots []string) bool {
	if len(excludedRoots) == 0 {
		return false
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	for _, root := range excludedRoots {
		if rel, err := filepath.Rel(root, path); err == nil && rel == "." {
			return true
		}
	}
	return false
}

// taskSize preserves the existing helper signature for internal tests and callers.
func taskSize(taskDir string, matcher artifactMatcher) (totalBytes int64, artifactBytes int64) {
	m := measureTaskFootprint(taskDir, matcher)
	return m.logicalBytes, m.artifactLogicalBytes
}

// ShortID returns the first 8 chars (dashes stripped) of a UUID, falling back
// to the raw input when shorter.
func ShortID(id string) string {
	s := strings.ReplaceAll(id, "-", "")
	if len(s) > 8 {
		return s[:8]
	}
	return s
}
