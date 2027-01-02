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
	// diskCriticalWatermarkMaxPercent does the same for the default critical
	// watermark. Without it a volume no larger than the default never claims
	// anything.
	diskCriticalWatermarkMaxPercent = 10
)

// effectiveDiskCriticalWatermark returns the free-space level below which
// claiming stops on a volume of totalBytes. Only the default is bounded by the
// volume's size: a level the user set is how much room they want kept free.
func effectiveDiskCriticalWatermark(configured int64, explicit bool, totalBytes int64) int64 {
	if explicit || configured <= 0 || totalBytes <= 0 {
		return configured
	}
	return min(configured, totalBytes/100*diskCriticalWatermarkMaxPercent)
}

// effectiveDiskLowWatermark returns the free-space level that counts as low
// on a volume of totalBytes. It is never below the critical watermark: a daemon
// that stopped claiming for lack of space must also be trying to free some, or
// it could stay stopped while holding plenty it is allowed to remove.
func effectiveDiskLowWatermark(configured, critical, totalBytes int64) int64 {
	if configured <= 0 {
		return 0
	}
	low := configured
	if totalBytes > 0 {
		low = min(low, totalBytes/100*diskLowWatermarkMaxPercent)
	}
	return max(low, critical)
}

// diskPressureLoop watches free space on the volume holding WorkspacesRoot.
// The periodic GC only measures what the daemon stores under that root and
// only every GCInterval, so on its own it cannot see a disk filling up from
// anywhere else, or between two cycles (MUL-12136).
func (d *Daemon) diskPressureLoop(ctx context.Context) {
	if !d.cfg.GCEnabled || (d.cfg.GCDiskLowWatermark <= 0 && d.cfg.GCDiskCriticalWatermark <= 0) {
		return
	}
	ticker := time.NewTicker(diskPressureCheckInterval)
	defer ticker.Stop()
	d.monitorDiskPressure(ctx, ticker.C)
}

func (d *Daemon) monitorDiskPressure(ctx context.Context, ticks <-chan time.Time) {
	// Read once before the first tick, so a daemon started on a full disk does
	// not spend its first minute claiming tasks. Reclaiming waits for the tick:
	// the startup GC cycle is about to run anyway.
	if free, total, ok := d.diskSpace(); ok {
		d.updateDiskClaimPause(free, total)
	}
	var nextPressureGC, gcStartedAt time.Time
	var gcDone <-chan int64
	for {
		select {
		case <-ctx.Done():
			return
		case reclaimed, ran := <-gcDone:
			gcDone = nil
			if ran {
				nextPressureGC = d.finishDiskPressureGC(gcStartedAt, reclaimed)
			}
		case now := <-ticks:
			free, low := d.checkDiskPressure(now, &nextPressureGC)
			if low == 0 || gcDone != nil {
				continue
			}
			gcStartedAt = now
			done := make(chan int64, 1)
			gcDone = done
			go func() {
				defer close(done)
				if reclaimed, ran := d.runDiskPressureGC(ctx, free, low); ran {
					done <- reclaimed
				}
			}()
		}
	}
}

// checkDiskPressure updates the claim pause and reports the sampled free space
// and cleanup watermark when a pressure cycle is due. A zero low watermark
// means no cycle is due.
func (d *Daemon) checkDiskPressure(now time.Time, notBefore *time.Time) (free, low int64) {
	free, total, ok := d.diskSpace()
	if !ok {
		// Unreadable is not the same as full: leave everything as it is.
		return 0, 0
	}
	wasPaused := d.claimsPausedForDisk() != ""
	d.updateDiskClaimPause(free, total)
	if !wasPaused && d.claimsPausedForDisk() != "" {
		// Claiming just stopped, so a wait set while the disk was merely low no
		// longer applies.
		*notBefore = time.Time{}
	}

	critical := effectiveDiskCriticalWatermark(d.cfg.GCDiskCriticalWatermark, d.cfg.GCDiskCriticalWatermarkSet, total)
	low = effectiveDiskLowWatermark(d.cfg.GCDiskLowWatermark, critical, total)
	if low <= 0 || free >= low || now.Before(*notBefore) {
		return 0, 0
	}
	return free, low
}

func (d *Daemon) runDiskPressureGC(ctx context.Context, free, low int64) (reclaimed int64, ran bool) {
	// If another cycle is already reclaiming, let a later tick retry with a
	// fresh sample. Queuing would reclaim based on space that may have recovered.
	if !d.gcMu.TryLock() {
		return 0, false
	}
	defer d.gcMu.Unlock()
	if ctx.Err() != nil {
		return 0, false
	}
	d.logger.Warn("gc: disk space low, reclaiming now",
		"free_bytes", free,
		"low_watermark_bytes", low,
	)
	rc := newGCRunContext(false, d.cfg.GCMaxBytes, nil)
	rc.diskShortfall = low - free
	return d.runGCWithContext(ctx, rc), true
}

func (d *Daemon) finishDiskPressureGC(startedAt time.Time, reclaimed int64) time.Time {
	if free, total, ok := d.diskSpace(); ok {
		d.updateDiskClaimPause(free, total)
	}
	if reclaimed == 0 && d.claimsPausedForDisk() == "" {
		// Nothing the daemon owns can be given back yet, so repeating the walk
		// every few minutes would only cost I/O. While claiming is paused it is
		// worth repeating: tasks finish and cache entries become idle.
		return startedAt.Add(max(d.cfg.GCInterval, diskPressureGCMinInterval))
	}
	return startedAt.Add(diskPressureGCMinInterval)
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

// updateDiskClaimPause pauses or resumes claiming for the given free space on a
// volume of total bytes.
func (d *Daemon) updateDiskClaimPause(free, total int64) {
	critical := effectiveDiskCriticalWatermark(d.cfg.GCDiskCriticalWatermark, d.cfg.GCDiskCriticalWatermarkSet, total)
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
