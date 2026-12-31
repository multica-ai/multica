package daemon

import (
	"context"
	"sync"
	"time"
)

// mergedPRHeadsTTL is how long one answer about a workspace's merged pull
// requests is reused. After that only a new answer counts: checkouts are
// deleted on this evidence, and the server may no longer vouch for it.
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
			return nil
		}
		if err != nil {
			// Remember the failure as "none known" for the TTL, so an
			// unreachable server costs one request and not one per checkout.
			d.logger.Warn("gc: merged pull request lookup failed", "workspace", owner.WorkspaceID, "error", err)
			heads = nil
		}
		entry = mergedPRHeadsEntry{heads: heads, checked: time.Now()}
		if cache.byWorkspace == nil {
			cache.byWorkspace = make(map[string]mergedPRHeadsEntry)
		}
		cache.byWorkspace[owner.WorkspaceID] = entry
		return entry.heads
	}
}

// splitMergedPRHeads returns two views of merged for an inspection that is
// repeated right before a deletion. ask looks the commits up; known repeats
// ask's answer without contacting the server, so no slow request comes between
// the last look at the files and their removal.
func splitMergedPRHeads(merged mergedPRHeads) (ask, known mergedPRHeads) {
	var answer []string
	ask = func(ctx context.Context) []string {
		answer = merged(ctx)
		return answer
	}
	known = func(context.Context) []string { return answer }
	return ask, known
}
