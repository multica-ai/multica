package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The disk pressure guard protects the workspaces root's filesystem from a
// run, or an autopilot's many runs, that writes until the disk is full and
// takes every other task on the machine down with it.
//
//   - Low: free space is below the low threshold. The daemon stops claiming
//     new tasks and runs GC early, with artifact retention ignored, so finished
//     runs give back what they can.
//   - Critical: free space is below the critical threshold. The daemon also
//     stops the running tasks of the single source (one autopilot, issue, chat
//     or doc) using the most disk under its task directories. Autopilot runs
//     count together, whether run-only or through the issues they created,
//     because their combined footprint is what fills the disk.
//
// Claiming resumes only after free space recovers past the low threshold by
// diskRecoveryMargin, so the daemon does not flap at the boundary.
type diskLevel int

const (
	diskLevelOK diskLevel = iota
	diskLevelLow
	diskLevelCritical
)

func (l diskLevel) String() string {
	switch l {
	case diskLevelLow:
		return protocol.DaemonDiskLevelLow
	case diskLevelCritical:
		return protocol.DaemonDiskLevelCritical
	default:
		return protocol.DaemonDiskLevelOK
	}
}

const (
	diskGiB = uint64(1) << 30
	// Each configured threshold is capped at this fraction of the disk so a
	// small disk is not held below it permanently.
	diskLowFreeFraction      = 0.10
	diskCriticalFreeFraction = 0.03
	diskRecoveryMargin       = 1.25
	// Early GC walks every task directory; under sustained pressure, repeat it
	// no more often than this.
	diskEmergencyGCInterval = 10 * time.Minute
	// Give a stopped task time to exit and its directory time to be reclaimed
	// before choosing another source to stop.
	diskTerminationCooldown = time.Minute
	// A source using less than this is not what filled the disk; stopping it
	// would cost work without giving space back.
	diskConsumerMinBytes = int64(1) << 30
	// Bounds the walk of running task directories when choosing what to stop.
	diskMeasureBudget = 2 * time.Minute
)

// diskPressureStop is the cancellation cause of a task stopped by the guard.
type diskPressureStop struct {
	source        diskSource
	sourceBytes   int64
	freeBytes     uint64
	criticalBytes uint64
}

func (e *diskPressureStop) Error() string {
	return fmt.Sprintf("stopped by the daemon: the runtime's disk is nearly full (%s free, below %s); %s was using %s under its task directories",
		formatBytes(int64(e.freeBytes)), formatBytes(int64(e.criticalBytes)), e.source.describe(), formatBytes(e.sourceBytes))
}

// diskFullMessage recognises the OS's disk-full text in an error that lost its
// structure crossing a process boundary.
func diskFullMessage(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "no space left on device") ||
		strings.Contains(lower, "disk quota exceeded") ||
		strings.Contains(lower, "not enough space on the disk")
}

func diskPressureStopFromContext(ctx context.Context) (*diskPressureStop, bool) {
	var stop *diskPressureStop
	if errors.As(context.Cause(ctx), &stop) {
		return stop, true
	}
	return nil, false
}

// diskSource is what a task's disk usage is attributed to.
type diskSource struct {
	kind string // autopilot, issue, chat, doc, task
	id   string
}

func (s diskSource) describe() string {
	return s.kind + " " + s.id
}

func diskSourceForTask(t Task) diskSource {
	switch {
	case t.AutopilotID != "":
		return diskSource{kind: "autopilot", id: t.AutopilotID}
	case t.OriginAutopilotID != "":
		return diskSource{kind: "autopilot", id: t.OriginAutopilotID}
	case t.IssueID != "":
		return diskSource{kind: "issue", id: t.IssueID}
	case t.ChatSessionID != "":
		return diskSource{kind: "chat", id: t.ChatSessionID}
	case t.DocID != "":
		return diskSource{kind: "doc", id: t.DocID}
	default:
		return diskSource{kind: "task", id: t.ID}
	}
}

type diskThresholds struct {
	low, critical uint64
}

func diskThresholdsFor(lowGB, criticalGB int, total uint64) diskThresholds {
	capped := func(gb int, fraction float64) uint64 {
		if gb <= 0 {
			return 0
		}
		return min(uint64(gb)*diskGiB, uint64(float64(total)*fraction))
	}
	return diskThresholds{
		low:      capped(lowGB, diskLowFreeFraction),
		critical: capped(criticalGB, diskCriticalFreeFraction),
	}
}

func classifyDiskLevel(prev diskLevel, free uint64, th diskThresholds) diskLevel {
	if th.critical > 0 && free < th.critical {
		return diskLevelCritical
	}
	if th.low > 0 && free < th.low {
		return diskLevelLow
	}
	if prev != diskLevelOK && th.low > 0 && float64(free) < float64(th.low)*diskRecoveryMargin {
		return diskLevelLow
	}
	return diskLevelOK
}

type diskGuardTask struct {
	source  diskSource
	roots   []string
	cancel  context.CancelCauseFunc
	stopped bool // already cancelled by the guard; excluded from later choices while it exits
}

// diskGuard holds the pressure level and the running tasks it may stop. The
// zero value is ready to use.
type diskGuard struct {
	mu              sync.Mutex
	level           diskLevel
	statFailed      bool
	checked         bool // at least one check has succeeded; free, total and thresholds hold its reading
	free, total     uint64
	thresholds      diskThresholds
	lastEmergencyGC time.Time
	lastStop        time.Time
	tasks           map[string]diskGuardTask
}

func (g *diskGuard) track(taskID string, task diskGuardTask) (untrack func()) {
	g.mu.Lock()
	if g.tasks == nil {
		g.tasks = make(map[string]diskGuardTask)
	}
	g.tasks[taskID] = task
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		delete(g.tasks, taskID)
		g.mu.Unlock()
	}
}

// underPressure reports whether free space is below the low threshold (or has
// not yet recovered past it). The daemon claims no tasks while it is true.
func (g *diskGuard) underPressure() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.level != diskLevelOK
}

func (g *diskGuard) observe(free, total uint64, th diskThresholds) (prev, next diskLevel) {
	g.mu.Lock()
	defer g.mu.Unlock()
	prev = g.level
	g.level = classifyDiskLevel(prev, free, th)
	g.statFailed = false
	g.checked = true
	g.free, g.total, g.thresholds = free, total, th
	return prev, g.level
}

// health reports the last reading for the daemon's health endpoint, or nil
// before the first successful check.
func (g *diskGuard) health() *HealthDisk {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.checked {
		return nil
	}
	return &HealthDisk{
		Level:                  g.level.String(),
		FreeBytes:              g.free,
		TotalBytes:             g.total,
		LowThresholdBytes:      g.thresholds.low,
		CriticalThresholdBytes: g.thresholds.critical,
		StatFailed:             g.statFailed,
	}
}

// heartbeatReport is the disk status sent with each runtime heartbeat, or nil
// before the first successful check. Free and total space are included only
// while the daemon is not claiming, rounded down so the report changes rarely.
func (g *diskGuard) heartbeatReport() *protocol.DaemonDiskStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.checked {
		return nil
	}
	report := &protocol.DaemonDiskStatus{
		Level:                  g.level.String(),
		LowThresholdBytes:      g.thresholds.low,
		CriticalThresholdBytes: g.thresholds.critical,
	}
	if g.level != diskLevelOK {
		step := protocol.DaemonDiskFreeReportGranularity
		report.FreeBytes = g.free / step * step
		report.TotalBytes = g.total
	}
	return report
}

// noteStatFailure reports whether this is the first failure since the last
// successful check, so the caller logs once rather than every tick.
func (g *diskGuard) noteStatFailure() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	first := !g.statFailed
	g.statFailed = true
	return first
}

func (g *diskGuard) takeEmergencyGCSlot(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.lastEmergencyGC.IsZero() && now.Sub(g.lastEmergencyGC) < diskEmergencyGCInterval {
		return false
	}
	g.lastEmergencyGC = now
	return true
}

func (g *diskGuard) stopCoolingDown(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.lastStop.IsZero() && now.Sub(g.lastStop) < diskTerminationCooldown
}

func (g *diskGuard) noteStop(now time.Time) {
	g.mu.Lock()
	g.lastStop = now
	g.mu.Unlock()
}

func (g *diskGuard) snapshot() map[string]diskGuardTask {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make(map[string]diskGuardTask, len(g.tasks))
	for id, task := range g.tasks {
		out[id] = task
	}
	return out
}

func (g *diskGuard) markStopped(ids []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, id := range ids {
		if task, ok := g.tasks[id]; ok {
			task.stopped = true
			g.tasks[id] = task
		}
	}
}

func (d *Daemon) diskGuardEnabled() bool {
	return d.cfg.DiskLowFreeGB > 0 || d.cfg.DiskCriticalFreeGB > 0
}

func (d *Daemon) diskGuardLoop(ctx context.Context) {
	if !d.diskGuardEnabled() || d.cfg.WorkspacesRoot == "" {
		d.logger.Info("disk guard: disabled")
		return
	}
	interval := d.cfg.DiskCheckInterval
	if interval <= 0 {
		interval = DefaultDiskCheckInterval
	}
	d.logger.Info("disk guard: started",
		"interval", interval,
		"low_free_gb", d.cfg.DiskLowFreeGB,
		"critical_free_gb", d.cfg.DiskCriticalFreeGB,
	)
	d.checkDiskPressure(ctx, time.Now())
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			d.checkDiskPressure(ctx, now)
		}
	}
}

func (d *Daemon) checkDiskPressure(ctx context.Context, now time.Time) {
	statPath := nearestExistingDir(d.cfg.WorkspacesRoot)
	free, total, err := d.diskSpaceFn()(statPath)
	if err != nil {
		if d.diskGuard.noteStatFailure() {
			d.logger.Warn("disk guard: cannot read free space; the guard keeps its last state until a check succeeds", "path", statPath, "error", err)
		}
		return
	}
	th := diskThresholdsFor(d.cfg.DiskLowFreeGB, d.cfg.DiskCriticalFreeGB, total)
	prev, level := d.diskGuard.observe(free, total, th)
	if level != prev {
		attrs := []any{
			"from", prev.String(), "to", level.String(), "path", statPath,
			"free", formatBytes(int64(free)), "total", formatBytes(int64(total)),
			"low_threshold", formatBytes(int64(th.low)), "critical_threshold", formatBytes(int64(th.critical)),
		}
		if level == diskLevelOK {
			d.logger.Info("disk guard: free space recovered; claiming tasks again", attrs...)
		} else {
			d.logger.Warn("disk guard: free space is low; not claiming new tasks", attrs...)
		}
	}
	if level == diskLevelOK {
		return
	}
	if d.cfg.GCEnabled && d.diskGuard.takeEmergencyGCSlot(now) {
		d.requestGC()
	}
	if level == diskLevelCritical && !d.diskGuard.stopCoolingDown(now) {
		if d.stopLargestDiskConsumer(ctx, free, th.critical) {
			d.diskGuard.noteStop(now)
		}
	}
}

// stopLargestDiskConsumer cancels every running task of the source whose task
// directories use the most disk. It returns false when no source uses enough
// to be worth stopping.
func (d *Daemon) stopLargestDiskConsumer(ctx context.Context, free, critical uint64) bool {
	tasks := d.diskGuard.snapshot()
	usage := make(map[diskSource]int64)
	members := make(map[diskSource][]string)
	measured := make(map[string]bool)
	// A walk cut short by the budget still yields a usable lower bound.
	measureCtx, cancel := context.WithTimeout(ctx, diskMeasureBudget)
	defer cancel()
	for taskID, task := range tasks {
		if task.stopped {
			continue
		}
		members[task.source] = append(members[task.source], taskID)
		for _, root := range task.roots {
			if root == "" || measured[root] {
				continue
			}
			measured[root] = true
			size, _ := dirSizeContext(measureCtx, root)
			usage[task.source] += size
		}
	}
	if ctx.Err() != nil {
		return false
	}
	if len(members) == 0 {
		return false
	}
	sources := make([]diskSource, 0, len(members))
	for source := range members {
		sources = append(sources, source)
	}
	sort.Slice(sources, func(i, j int) bool {
		if usage[sources[i]] != usage[sources[j]] {
			return usage[sources[i]] > usage[sources[j]]
		}
		return sources[i].describe() < sources[j].describe()
	})
	top := sources[0]
	if usage[top] < diskConsumerMinBytes {
		d.logger.Warn("disk guard: disk is critically low but no running source uses enough of it to stop",
			"free", formatBytes(int64(free)), "largest_source", top.describe(), "largest_source_bytes", formatBytes(usage[top]))
		return false
	}
	cause := &diskPressureStop{source: top, sourceBytes: usage[top], freeBytes: free, criticalBytes: critical}
	ids := members[top]
	sort.Strings(ids)
	d.diskGuard.markStopped(ids)
	for _, id := range ids {
		tasks[id].cancel(cause)
	}
	d.logger.Warn("disk guard: stopped the running tasks of the source using the most disk",
		"source", top.describe(), "source_bytes", formatBytes(usage[top]), "tasks", ids, "free", formatBytes(int64(free)))
	return true
}

func (d *Daemon) diskSpaceFn() func(string) (uint64, uint64, error) {
	if d.diskSpace != nil {
		return d.diskSpace
	}
	return diskSpace
}

// nearestExistingDir walks up from path to the first directory that exists, so
// free space can be read before the workspaces root is created.
func nearestExistingDir(path string) string {
	current := filepath.Clean(path)
	for {
		if info, err := os.Stat(current); err == nil && info.IsDir() {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return current
		}
		current = parent
	}
}
