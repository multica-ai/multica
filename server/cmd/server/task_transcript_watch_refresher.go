package main

import (
	"context"
	"time"

	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
)

// runTaskTranscriptWatchRefresher keeps the runs this replica's clients are
// subscribed to on the live report interval for as long as they stay
// subscribed (MUL-11279).
func runTaskTranscriptWatchRefresher(ctx context.Context, hub *realtime.Hub, h *handler.Handler, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.WatchSubscribedTaskTranscripts(ctx, subscribedTaskIDs(hub))
		}
	}
}

func subscribedTaskIDs(hub *realtime.Hub) []string {
	var ids []string
	for _, scope := range hub.LocalScopes() {
		if scope.Type == realtime.ScopeTask {
			ids = append(ids, scope.ID)
		}
	}
	return ids
}
