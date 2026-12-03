package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// runtimeDiskStatusRewriteAfter bounds how long this server instance skips a
// heartbeat's disk report as already stored. Registration overwrites the
// runtime's metadata, so a report this instance wrote earlier can be gone from
// the row while it still looks unchanged here.
const runtimeDiskStatusRewriteAfter = 10 * time.Minute

// runtimeDiskStatusCache remembers the last disk report this instance stored
// per runtime, so steady heartbeats cost no database round trip. A nil cache
// stores every report.
type runtimeDiskStatusCache struct {
	mu        sync.Mutex
	entries   map[string]runtimeDiskStatusEntry
	lastPrune time.Time
}

type runtimeDiskStatusEntry struct {
	report  string
	written time.Time
}

func newRuntimeDiskStatusCache() *runtimeDiskStatusCache {
	return &runtimeDiskStatusCache{entries: make(map[string]runtimeDiskStatusEntry)}
}

func (c *runtimeDiskStatusCache) stored(runtimeID, report string, now time.Time) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[runtimeID]
	return ok && entry.report == report && now.Sub(entry.written) < runtimeDiskStatusRewriteAfter
}

func (c *runtimeDiskStatusCache) remember(runtimeID, report string, now time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[runtimeID] = runtimeDiskStatusEntry{report: report, written: now}
	// Entries past the rewrite window are never consulted again; dropping them
	// keeps deleted runtimes from accumulating.
	if now.Sub(c.lastPrune) >= runtimeDiskStatusRewriteAfter {
		for id, entry := range c.entries {
			if now.Sub(entry.written) >= runtimeDiskStatusRewriteAfter {
				delete(c.entries, id)
			}
		}
		c.lastPrune = now
	}
}

// recordRuntimeDiskStatus stores a heartbeat's disk pressure report in the
// runtime's metadata and announces a level change to the workspace. It never
// fails the heartbeat: the report is diagnostic.
func (h *Handler) recordRuntimeDiskStatus(ctx context.Context, runtimeID string, status *protocol.DaemonDiskStatus) {
	if status == nil {
		return
	}
	switch status.Level {
	case protocol.DaemonDiskLevelOK, protocol.DaemonDiskLevelLow, protocol.DaemonDiskLevelCritical:
	default:
		slog.Debug("heartbeat: ignoring disk status with unknown level", "runtime_id", runtimeID, "level", status.Level)
		return
	}
	report, err := json.Marshal(status)
	if err != nil {
		return
	}
	now := time.Now()
	if h.runtimeDiskStatus.stored(runtimeID, string(report), now) {
		return
	}
	runtimeUUID, err := util.ParseUUID(runtimeID)
	if err != nil {
		return
	}
	row, err := h.Queries.SetAgentRuntimeDiskStatus(ctx, db.SetAgentRuntimeDiskStatusParams{ID: runtimeUUID, Disk: report})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// The row already holds this report (or the runtime is gone, which
		// the heartbeat itself handles).
	case err != nil:
		slog.Warn("heartbeat: store disk status failed", "runtime_id", runtimeID, "error", err)
		return
	default:
		if diskLevelOrOK(row.PreviousLevel) != status.Level {
			h.PublishRuntimeRefresh(uuidToString(row.WorkspaceID), "system", "", "disk_status")
		}
	}
	h.runtimeDiskStatus.remember(runtimeID, string(report), now)
}

// diskLevelOrOK treats a runtime that never reported disk status as ok, so the
// first ok report is not announced as a change.
func diskLevelOrOK(level string) string {
	if level == "" {
		return protocol.DaemonDiskLevelOK
	}
	return level
}
