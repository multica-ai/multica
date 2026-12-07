package cache

import (
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// HotCaches holds event-invalidated in-memory L1 caches for hot metadata,
// authorization lookups, daemon poll guards, and read-through projections.
type HotCaches struct {
	WorkspaceBySlug      *TTLCache[string, db.Workspace]
	WorkspaceByID        *TTLCache[string, db.Workspace]
	Member               *TTLCache[WorkspaceUserKey, db.Member]
	HiddenProjects       *TTLCache[WorkspaceUserKey, projectaccess.Hidden]
	IssueStatuses        *TTLCache[string, []db.IssueStatus]
	UnreadSummary        *TTLCache[string, []db.CountUnreadInboxByWorkspaceRow]
	RuntimeByID          *TTLCache[string, db.AgentRuntime]
	NoDeferredForRuntime *TTLCache[string, bool]
	// ResponseJSON stores pre-marshaled JSON responses keyed by
	// "<domain>:<workspaceID>:<userID>:<qualifier>".
	ResponseJSON *TTLCache[string, []byte]
}

// NewHotCaches constructs a bounded HotCaches bundle with conservative TTLs
// backed by immediate event-bus invalidation on mutations.
func NewHotCaches() *HotCaches {
	return &HotCaches{
		WorkspaceBySlug:      NewTTLCache[string, db.Workspace](4096, 60*time.Second),
		WorkspaceByID:        NewTTLCache[string, db.Workspace](4096, 60*time.Second),
		Member:               NewTTLCache[WorkspaceUserKey, db.Member](16384, 60*time.Second),
		HiddenProjects:       NewTTLCache[WorkspaceUserKey, projectaccess.Hidden](16384, 30*time.Second),
		IssueStatuses:        NewTTLCache[string, []db.IssueStatus](4096, 5*time.Minute),
		UnreadSummary:        NewTTLCache[string, []db.CountUnreadInboxByWorkspaceRow](8192, 15*time.Second),
		RuntimeByID:          NewTTLCache[string, db.AgentRuntime](8192, 30*time.Second),
		NoDeferredForRuntime: NewTTLCache[string, bool](8192, 30*time.Second),
		ResponseJSON:         NewTTLCache[string, []byte](8192, 15*time.Second),
	}
}

// CacheWorkspace stores a workspace row under both slug and ID keys.
func (c *HotCaches) CacheWorkspace(ws db.Workspace, idStr string) {
	if c == nil || idStr == "" {
		return
	}
	if ws.Slug != "" {
		c.WorkspaceBySlug.Set(ws.Slug, ws)
	}
	c.WorkspaceByID.Set(idStr, ws)
}

// InvalidateWorkspace drops cached workspace metadata for workspaceID.
func (c *HotCaches) InvalidateWorkspace(workspaceID string) {
	if c == nil {
		return
	}
	if ws, ok := c.WorkspaceByID.Get(workspaceID); ok && ws.Slug != "" {
		c.WorkspaceBySlug.Delete(ws.Slug)
	}
	c.WorkspaceByID.Delete(workspaceID)
	c.InvalidateResponsePrefix("bootstrap:" + workspaceID + ":")
}

// InvalidateMember drops cached membership & hidden projects for (workspaceID, userID).
// If userID is empty, drops all entries for workspaceID.
func (c *HotCaches) InvalidateMember(workspaceID, userID string) {
	if c == nil {
		return
	}
	if userID != "" && workspaceID != "" {
		k := WorkspaceUserKey{WorkspaceID: workspaceID, UserID: userID}
		c.Member.Delete(k)
		c.HiddenProjects.Delete(k)
	} else if workspaceID != "" {
		c.Member.DeleteWhere(func(k WorkspaceUserKey) bool { return k.WorkspaceID == workspaceID })
		c.HiddenProjects.DeleteWhere(func(k WorkspaceUserKey) bool { return k.WorkspaceID == workspaceID })
	} else if userID != "" {
		c.Member.DeleteWhere(func(k WorkspaceUserKey) bool { return k.UserID == userID })
		c.HiddenProjects.DeleteWhere(func(k WorkspaceUserKey) bool { return k.UserID == userID })
	}
	if workspaceID != "" {
		c.InvalidateWorkspaceResponses(workspaceID)
	}
}

// InvalidateResponsePrefix evicts cached JSON responses whose key starts with prefix.
func (c *HotCaches) InvalidateResponsePrefix(prefix string) {
	if c == nil || prefix == "" {
		return
	}
	c.ResponseJSON.DeleteWhere(func(k string) bool { return strings.HasPrefix(k, prefix) })
}

// InvalidateWorkspaceResponses evicts all cached JSON responses belonging to workspaceID.
func (c *HotCaches) InvalidateWorkspaceResponses(workspaceID string) {
	if c == nil || workspaceID == "" {
		return
	}
	needle := ":" + workspaceID + ":"
	c.ResponseJSON.DeleteWhere(func(k string) bool { return strings.Contains(k, needle) })
}

// InvalidateForEvent clears the exact cache domains affected by a domain event
// so reads after any write observe fresh state immediately.
func (c *HotCaches) InvalidateForEvent(eventType, workspaceID string) {
	if c == nil {
		return
	}
	switch {
	case strings.HasPrefix(eventType, "workspace:"):
		if workspaceID != "" {
			c.InvalidateWorkspace(workspaceID)
		}
	case strings.HasPrefix(eventType, "member:"):
		c.InvalidateMember(workspaceID, "")
	case strings.HasPrefix(eventType, "project:"):
		if workspaceID != "" {
			c.HiddenProjects.DeleteWhere(func(k WorkspaceUserKey) bool { return k.WorkspaceID == workspaceID })
			c.InvalidateResponsePrefix("projects:" + workspaceID + ":")
			c.InvalidateResponsePrefix("issues:" + workspaceID + ":")
			c.InvalidateResponsePrefix("table_rows:" + workspaceID + ":")
			c.InvalidateResponsePrefix("bootstrap:" + workspaceID + ":")
		}
	case strings.HasPrefix(eventType, "issue_status:"):
		if workspaceID != "" {
			c.IssueStatuses.DeleteWhere(func(k string) bool { return strings.HasPrefix(k, workspaceID+":") })
			c.InvalidateResponsePrefix("bootstrap:" + workspaceID + ":")
		}
	case strings.HasPrefix(eventType, "issue:") || strings.HasPrefix(eventType, "issue_reaction:") || strings.HasPrefix(eventType, "label:"):
		if workspaceID != "" {
			c.InvalidateResponsePrefix("issues:" + workspaceID + ":")
			c.InvalidateResponsePrefix("table_rows:" + workspaceID + ":")
			c.InvalidateResponsePrefix("projects:" + workspaceID + ":")
			c.InvalidateResponsePrefix("timeline:" + workspaceID + ":")
			c.InvalidateResponsePrefix("bootstrap:" + workspaceID + ":")
		}
	case strings.HasPrefix(eventType, "comment:") || strings.HasPrefix(eventType, "reaction:") || strings.HasPrefix(eventType, "activity:"):
		if workspaceID != "" {
			c.InvalidateResponsePrefix("timeline:" + workspaceID + ":")
			c.InvalidateResponsePrefix("issues:" + workspaceID + ":")
			c.InvalidateResponsePrefix("table_rows:" + workspaceID + ":")
		}
	case strings.HasPrefix(eventType, "inbox:"):
		c.UnreadSummary.Clear()
		if workspaceID != "" {
			c.InvalidateResponsePrefix("inbox:" + workspaceID + ":")
			c.InvalidateResponsePrefix("bootstrap:" + workspaceID + ":")
		}
	case strings.HasPrefix(eventType, "agent:") || strings.HasPrefix(eventType, "daemon:"):
		if workspaceID != "" {
			c.InvalidateResponsePrefix("agents:" + workspaceID + ":")
			c.InvalidateResponsePrefix("snapshot:" + workspaceID + ":")
			c.InvalidateResponsePrefix("bootstrap:" + workspaceID + ":")
		}
		if eventType == "daemon:register" || eventType == "daemon:runtime_updated" {
			c.RuntimeByID.Clear()
		}
	case strings.HasPrefix(eventType, "task:"):
		// High-frequency streaming chunks never invalidate read caches.
		if eventType == "task:message" || eventType == "task:progress" {
			return
		}
		c.NoDeferredForRuntime.Clear()
		if workspaceID != "" {
			c.InvalidateResponsePrefix("snapshot:" + workspaceID + ":")
		}
	case strings.HasPrefix(eventType, "chat:"):
		if workspaceID != "" {
			c.InvalidateResponsePrefix("chat_sessions:" + workspaceID + ":")
		}
	}
}
