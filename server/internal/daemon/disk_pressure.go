package daemon

import (
	"context"
	"fmt"
	"time"
)

const (
	// diskPressureCheckInterval is how often free space is read. One statfs
	// call, so it can be far more frequent than a GC cycle.
	diskPressureCheckInterval = time.Minute
	// diskPressureGCMinInterval spaces out the cycles a low disk triggers: a
	// cycle walks every task directory, and the space it frees can lag while
	// removed directories are still being deleted.
	diskPressureGCMinInterval = 10 * time.Minute
	// diskLowWatermarkMaxPercent bounds the low watermark by the volume's
	// size, so a small disk is not treated as permanently low.
	diskLowWatermarkMaxPercent = 15
)

// effectiveDiskLowWatermark returns the free-space level that counts as low
// on a volume of totalBytes.
func effectiveDiskLowWatermark(configured, totalBytes int64) int64 {
	if configured <= 0 {
		return 0
	}
	if totalBytes > 0 {
		if share := totalBytes / 100 * diskLowWatermarkMaxPercent; configured > share {
			return share
		}
	}
	return configured
}

// diskPressureLoop watches free space on the volume holding WorkspacesRoot.
// The periodic GC only measures what the daemon stores under that root and
// only every GCInterval, so on its own it cannot see a disk filling up from
// anywhere else, or between two cycles (MUL-12136).
func (d *Daemon) diskPressureLoop(ctx context.Context) {
	if !d.cfg.GCEnabled || (d.cfg.GCDiskLowWatermark <= 0 && d.cfg.GCDiskCriticalWatermark <= 0) {
		return
	}
	// Read once before the first tick, so a daemon started on a full disk does
	// not spend its first minute claiming tasks. Reclaiming waits for the tick:
	// the startup GC cycle is about to run anyway.
	if free, _, ok := d.diskSpace(); ok {
		d.updateDiskClaimPause(free)
	}
	ticker := time.NewTicker(diskPressureCheckInterval)
	defer ticker.Stop()
	var nextPressureGC time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			nextPressureGC = d.checkDiskPressure(ctx, now, nextPressureGC)
		}
	}
}

// checkDiskPressure reads free space once, updates the claim pause, and runs a
// GC cycle when space is low and now has reached notBefore. It returns the
// earliest time the next such cycle may run.
func (d *Daemon) checkDiskPressure(ctx context.Context, now, notBefore time.Time) time.Time {
	free, total, ok := d.diskSpace()
	if !ok {
		// Unreadable is not the same as full: leave everything as it is.
		return notBefore
	}
	d.updateDiskClaimPause(free)

	low := effectiveDiskLowWatermark(d.cfg.GCDiskLowWatermark, total)
	if low <= 0 || free >= low || now.Before(notBefore) {
		return notBefore
	}
	d.logger.Warn("gc: disk space low, reclaiming now",
		"free_bytes", free,
		"low_watermark_bytes", low,
	)
	d.gcMu.Lock()
	rc := newGCRunContext(false, d.cfg.GCMaxBytes, nil)
	rc.diskShortfall = low - free
	reclaimed := d.runGCWithContext(ctx, rc)
	d.gcMu.Unlock()

	if free, _, ok := d.diskSpace(); ok {
		d.updateDiskClaimPause(free)
	}
	if reclaimed == 0 {
		// Nothing the daemon owns is left to give back, so repeating the walk
		// every few minutes would only cost I/O. The regular cycle still runs.
		return now.Add(max(d.cfg.GCInterval, diskPressureGCMinInterval))
	}
	return now.Add(diskPressureGCMinInterval)
}

func (d *Daemon) diskSpace() (free, total int64, ok bool) {
	probe := d.diskSpaceProbe
	if probe == nil {
		probe = volumeSpace
	}
	free, total, err := probe(d.cfg.WorkspacesRoot)
	if err != nil {
		return 0, 0, false
	}
	return free, total, true
}

// updateDiskClaimPause pauses or resumes claiming for the given free space.
func (d *Daemon) updateDiskClaimPause(free int64) {
	critical := d.cfg.GCDiskCriticalWatermark
	paused := d.diskClaimPause.Load() != nil
	if critical <= 0 || free >= critical {
		if paused {
			d.diskClaimPause.Store(nil)
			d.logger.Info("disk space recovered, claiming tasks again", "free_bytes", free)
		}
		return
	}
	reason := fmt.Sprintf("%s free on the workspaces volume, below the %s minimum; free up disk space to resume",
		formatGiB(free), formatGiB(critical))
	d.diskClaimPause.Store(&reason)
	if !paused {
		d.logger.Warn("disk space critically low, not claiming new tasks",
			"free_bytes", free,
			"critical_watermark_bytes", critical,
		)
	}
}

// claimsPausedForDisk returns why the daemon is not claiming tasks for lack of
// disk space, or "" while claiming is not paused.
func (d *Daemon) claimsPausedForDisk() string {
	if reason := d.diskClaimPause.Load(); reason != nil {
		return *reason
	}
	return ""
}

func formatGiB(n int64) string {
	return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
}
