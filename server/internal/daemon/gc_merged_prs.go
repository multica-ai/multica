package daemon

import (
	"context"
	"sync"
	"time"
)

// mergedPRHeadsTTL is how long one answer about a workspace's merged pull
// requests is reused. A merged pull request stays merged, so an older answer
// can only delay an early cleanup, never cause a wrong one.
const mergedPRHeadsTTL = 30 * time.Minute

// mergedPRHeadsCache shares one lookup per workspace between a GC cycle, its
// quota pass, and storage reports.
type mergedPRHeadsCache struct {
	mu          sync.Mutex
	byWorkspace map[string]mergedPRHeadsEntry
}

type mergedPRHeadsEntry struct {
	heads   []string
	checked time.Time
}

// mergedPRHeadsFor binds the merged pull request lookup to the workspace that
// owns taskDir. The server is asked only if inspection needs the answer.
func (d *Daemon) mergedPRHeadsFor(taskDir string) mergedPRHeads {
	return func(ctx context.Context) []string {
		owner, err := d.gcTaskDirOwner(taskDir)
		if err != nil || d.client == nil {
			return nil
		}
		cache := &d.mergedPRHeads
		cache.mu.Lock()
		defer cache.mu.Unlock()
		entry, ok := cache.byWorkspace[owner.WorkspaceID]
		if ok && time.Since(entry.checked) < mergedPRHeadsTTL {
			return entry.heads
		}
		heads, err := d.client.GetMergedPRHeads(ctx, owner.WorkspaceID)
		if ctx.Err() != nil {
			return entry.heads
		}
		if err != nil {
			// Keep what is already known and wait out the TTL before asking
			// again, so an unreachable server costs one request and not one
			// per checkout.
			d.logger.Warn("gc: merged pull request lookup failed", "workspace", owner.WorkspaceID, "error", err)
		} else {
			entry.heads = heads
		}
		entry.checked = time.Now()
		if cache.byWorkspace == nil {
			cache.byWorkspace = make(map[string]mergedPRHeadsEntry)
		}
		cache.byWorkspace[owner.WorkspaceID] = entry
		return entry.heads
	}
}
