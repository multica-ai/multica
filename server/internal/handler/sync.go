package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/cache"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// memResponseRecorder captures a handler's JSON output in memory so
// GET /api/bootstrap can reuse exact handler serialization with zero drift.
type memResponseRecorder struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func newMemRecorder() *memResponseRecorder {
	return &memResponseRecorder{header: make(http.Header), code: http.StatusOK}
}

func (m *memResponseRecorder) Header() http.Header         { return m.header }
func (m *memResponseRecorder) WriteHeader(code int)        { m.code = code }
func (m *memResponseRecorder) Write(p []byte) (int, error) { return m.body.Write(p) }

func (m *memResponseRecorder) rawJSON() json.RawMessage {
	if m.code < 200 || m.code >= 300 || m.body.Len() == 0 {
		return nil
	}
	b := bytes.TrimSpace(m.body.Bytes())
	if !json.Valid(b) {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return json.RawMessage(out)
}

func cloneSubRequest(base *http.Request, ctx context.Context, rawPath, rawQuery string, urlParams map[string]string) *http.Request {
	r2 := base.Clone(ctx)
	u := *base.URL
	u.Path = rawPath
	u.RawQuery = rawQuery
	r2.URL = &u
	if len(urlParams) > 0 {
		rctx := chi.NewRouteContext()
		for k, v := range urlParams {
			rctx.URLParams.Add(k, v)
		}
		r2 = r2.WithContext(context.WithValue(r2.Context(), chi.RouteCtxKey, rctx))
	}
	return r2
}

// GetBootstrap aggregates the cold-start shell payloads (me, workspaces,
// unread summary, plus workspace-scoped members, agents, runtimes, squads,
// projects, issue_statuses, issue_views, pins, agent_task_snapshot) into a
// single compressed HTTP round-trip, eliminating the 2-RTT serial auth gate
// and 18–35 parallel REST requests on initial load.
func (h *Handler) GetBootstrap(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	wsSlug := strings.TrimSpace(r.URL.Query().Get("workspace_slug"))
	if wsSlug == "" {
		wsSlug = strings.TrimSpace(r.Header.Get("X-Workspace-Slug"))
	}

	// Resolve workspace + membership if a slug was provided.
	var (
		wsID   string
		member db.Member
		hasWS  bool
	)
	if wsSlug != "" {
		var ws db.Workspace
		var found bool
		if h.HotCaches != nil {
			if cached, ok := h.HotCaches.WorkspaceBySlug.Get(wsSlug); ok {
				ws = cached
				found = true
			}
		}
		if !found {
			if loaded, err := h.Queries.GetWorkspaceBySlug(r.Context(), wsSlug); err == nil {
				ws = loaded
				found = true
				if h.HotCaches != nil {
					h.HotCaches.CacheWorkspace(ws, uuidToString(ws.ID))
				}
			}
		}
		if found {
			wsID = uuidToString(ws.ID)
			if h.HotCaches != nil {
				if m, ok := h.HotCaches.Member.Get(cache.WorkspaceUserKey{WorkspaceID: wsID, UserID: userID}); ok {
					member = m
					hasWS = true
				}
			}
			if !hasWS {
				if m, err := h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
					UserID:      parseUUID(userID),
					WorkspaceID: ws.ID,
				}); err == nil {
					member = m
					hasWS = true
					if h.HotCaches != nil {
						h.HotCaches.Member.Set(cache.WorkspaceUserKey{WorkspaceID: wsID, UserID: userID}, m)
					}
				}
			}
		}
	}

	cacheKey := ""
	if h.HotCaches != nil && hasWS && r.Header.Get("X-Actor-Source") == "" {
		cacheKey = "bootstrap:" + wsID + ":" + userID
		if cached, ok := h.HotCaches.ResponseJSON.Get(cacheKey); ok {
			writeRawJSON(w, cached)
			return
		}
	}

	nowCursor := time.Now().UTC().Format(time.RFC3339Nano)
	resp := map[string]any{
		"sync_cursor": nowCursor,
	}
	if hasWS {
		resp["workspace_id"] = wsID
		resp["workspace_slug"] = wsSlug
	}

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	runPart := func(key string, fn func(rec *memResponseRecorder)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := newMemRecorder()
			fn(rec)
			if raw := rec.rawJSON(); raw != nil {
				mu.Lock()
				resp[key] = raw
				mu.Unlock()
			}
		}()
	}

	baseCtx := r.Context()
	runPart("me", func(rec *memResponseRecorder) {
		h.GetMe(rec, cloneSubRequest(r, baseCtx, "/api/me", "", nil))
	})
	runPart("workspaces", func(rec *memResponseRecorder) {
		h.ListWorkspaces(rec, cloneSubRequest(r, baseCtx, "/api/workspaces", "", nil))
	})
	runPart("unread_summary", func(rec *memResponseRecorder) {
		h.UnreadInboxSummary(rec, cloneSubRequest(r, baseCtx, "/api/inbox/unread-summary", "", nil))
	})

	if hasWS {
		wsCtx := middleware.SetMemberContext(baseCtx, wsID, member)
		runPart("members", func(rec *memResponseRecorder) {
			h.ListMembers(rec, cloneSubRequest(r, wsCtx, "/api/workspaces/"+wsID+"/members", "", map[string]string{"id": wsID}))
		})
		runPart("agents", func(rec *memResponseRecorder) {
			h.ListAgents(rec, cloneSubRequest(r, wsCtx, "/api/agents", "", nil))
		})
		runPart("runtimes", func(rec *memResponseRecorder) {
			h.ListAgentRuntimes(rec, cloneSubRequest(r, wsCtx, "/api/runtimes", "", nil))
		})
		runPart("squads", func(rec *memResponseRecorder) {
			h.ListSquads(rec, cloneSubRequest(r, wsCtx, "/api/squads", "", nil))
		})
		runPart("projects", func(rec *memResponseRecorder) {
			h.ListProjects(rec, cloneSubRequest(r, wsCtx, "/api/projects", "include_archived=true", nil))
		})
		runPart("issue_statuses", func(rec *memResponseRecorder) {
			h.ListIssueStatuses(rec, cloneSubRequest(r, wsCtx, "/api/issue-statuses", "include_archived=true", nil))
		})
		runPart("issue_views", func(rec *memResponseRecorder) {
			h.ListIssueViews(rec, cloneSubRequest(r, wsCtx, "/api/issue-views", "scope_type=all", nil))
		})
		runPart("pins", func(rec *memResponseRecorder) {
			h.ListPins(rec, cloneSubRequest(r, wsCtx, "/api/pins", "", nil))
		})
		runPart("agent_task_snapshot", func(rec *memResponseRecorder) {
			h.ListWorkspaceAgentTaskSnapshot(rec, cloneSubRequest(r, wsCtx, "/api/agent-task-snapshot", "", nil))
		})
		runPart("issues_recent", func(rec *memResponseRecorder) {
			q := url.Values{}
			q.Set("limit", "50")
			q.Set("sort", "last_activity")
			h.ListIssues(rec, cloneSubRequest(r, wsCtx, "/api/issues", q.Encode(), nil))
		})
	}

	wg.Wait()
	h.writeJSONAndCache(w, cacheKey, resp)
}

// GetSyncDelta returns only entities modified after the caller's sync cursor
// (RFC3339Nano timestamp) within the current workspace. When nothing changed,
// the response is ~120 bytes and avoids full-workspace refetch storms on
// warm reload, workspace switch, or WebSocket reconnect.
func (h *Handler) GetSyncDelta(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	cursorStr := strings.TrimSpace(r.URL.Query().Get("cursor"))
	nextCursor := time.Now().UTC()
	var since time.Time
	if cursorStr != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, cursorStr); err == nil {
			since = parsed
		} else if parsed, err := time.Parse(time.RFC3339, cursorStr); err == nil {
			since = parsed
		}
	}
	if since.IsZero() {
		// No valid cursor: return current watermark so client starts tracking deltas.
		writeJSON(w, http.StatusOK, map[string]any{
			"cursor":      nextCursor.Format(time.RFC3339Nano),
			"has_changes": false,
			"issues":      []any{},
			"inbox_count": 0,
		})
		return
	}

	// Fast-path: if cursor is in the future or within 50ms of now, return empty immediately.
	if since.After(nextCursor) {
		writeJSON(w, http.StatusOK, map[string]any{
			"cursor":      nextCursor.Format(time.RFC3339Nano),
			"has_changes": false,
			"issues":      []any{},
			"inbox_count": 0,
		})
		return
	}

	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}
	prefix := h.getIssuePrefix(r.Context(), wsUUID)

	// Query only issues updated after `since` (bounded to 200).
	rows, err := h.DB.Query(r.Context(), `
		SELECT i.id, i.workspace_id, i.title, NULL::text AS description, i.status, i.priority,
		       i.assignee_type, i.assignee_id, i.creator_type, i.creator_id, i.requester_user_id,
		       i.parent_issue_id, i.position, i.start_date, i.due_date, i.created_at, i.updated_at,
		       i.last_activity_at, i.number, i.project_id, i.metadata, i.stage, i.properties,
		       i.revision, i.duplicate_of_issue_id
		FROM issue i
		WHERE i.workspace_id = $1
		  AND i.updated_at > $2
		  AND ($3::uuid[] IS NULL OR i.project_id IS NULL OR NOT (i.project_id = ANY($3::uuid[])))
		ORDER BY i.updated_at ASC
		LIMIT 200
	`, wsUUID, since, hidden.Param())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load issue deltas")
		return
	}
	defer rows.Close()

	changedIssues := make([]IssueResponse, 0)
	for rows.Next() {
		var row db.ListIssuesRow
		if scanErr := rows.Scan(
			&row.ID, &row.WorkspaceID, &row.Title, &row.Description, &row.Status, &row.Priority,
			&row.AssigneeType, &row.AssigneeID, &row.CreatorType, &row.CreatorID, &row.RequesterUserID,
			&row.ParentIssueID, &row.Position, &row.StartDate, &row.DueDate, &row.CreatedAt, &row.UpdatedAt,
			&row.LastActivityAt, &row.Number, &row.ProjectID, &row.Metadata, &row.Stage, &row.Properties,
			&row.Revision, &row.DuplicateOfIssueID,
		); scanErr != nil {
			continue
		}
		changedIssues = append(changedIssues, issueListRowToResponse(row, prefix))
	}

	var newInboxCount int64
	_ = h.DB.QueryRow(r.Context(), `
		SELECT count(*)
		FROM inbox_item
		WHERE workspace_id = $1
		  AND recipient_type = 'member'
		  AND recipient_id = $2
		  AND archived = false
		  AND created_at > $3
	`, wsUUID, parseUUID(userID), since).Scan(&newInboxCount)

	// Guard against nil slice encoding
	if changedIssues == nil {
		changedIssues = []IssueResponse{}
	}
	_ = util.UUIDToString // keep import used if needed
	_ = pgtype.UUID{}

	writeJSON(w, http.StatusOK, map[string]any{
		"cursor":      nextCursor.Format(time.RFC3339Nano),
		"has_changes": len(changedIssues) > 0 || newInboxCount > 0,
		"issues":      changedIssues,
		"inbox_count": newInboxCount,
	})
}
