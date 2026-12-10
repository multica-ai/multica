package publicmcp

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	defaultAuditPageLimit = 50
	maxAuditPageLimit     = 100
)

// AuditLogItem is the JSON shape returned for each entry in GET /api/mcp/audit-logs.
type AuditLogItem struct {
	ID           string  `json:"id"`
	WorkspaceID  string  `json:"workspace_id"`
	UserID       string  `json:"user_id"`
	UserName     string  `json:"user_name"`
	AuthType     string  `json:"auth_type"`
	CredentialID *string `json:"credential_id,omitempty"`
	ClientName   string  `json:"client_name"`
	Method       string  `json:"method"`
	Target       string  `json:"target"`
	Status       string  `json:"status"`
	ErrorCode    string  `json:"error_code,omitempty"`
	ErrorMessage string  `json:"error_message,omitempty"`
	DurationMS   int32   `json:"duration_ms"`
	CreatedAt    string  `json:"created_at"`
}

// AuditLogCursor encodes the keyset pagination anchor for fetching older rows.
type AuditLogCursor struct {
	BeforeCreatedAt string `json:"before_created_at"`
	BeforeID        string `json:"before_id"`
}

// AuditLogListResponse is returned by GET /api/mcp/audit-logs.
type AuditLogListResponse struct {
	Items            []AuditLogItem  `json:"items"`
	Total            int64           `json:"total"`
	HasMore          bool            `json:"has_more"`
	NextCursor       *AuditLogCursor `json:"next_cursor,omitempty"`
	Clients          []string        `json:"clients"`
	CanViewWorkspace bool            `json:"can_view_workspace"`
	RetentionDays    int             `json:"retention_days"`
}

// HandleListAuditLogs serves GET /api/mcp/audit-logs for authenticated human
// workspace members. Default scope is "me" (caller's own invocations); owners
// and admins may request scope=workspace to inspect all workspace invocations.
func (s *Service) HandleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	if s.queries == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "audit log storage unavailable")
		return
	}

	userID := strings.TrimSpace(r.Header.Get("X-User-ID"))
	userUUID, err := util.ParseUUID(userID)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "user not authenticated")
		return
	}

	wsID := middleware.WorkspaceIDFromContext(r.Context())
	wsUUID, err := util.ParseUUID(wsID)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "workspace context is required")
		return
	}

	member, ok := middleware.MemberFromContext(r.Context())
	if !ok {
		writeJSONError(w, http.StatusForbidden, "workspace membership is required")
		return
	}
	canViewWorkspace := member.Role == "owner" || member.Role == "admin"

	q := r.URL.Query()
	scope := strings.TrimSpace(q.Get("scope"))
	if scope == "" {
		scope = "me"
	}
	if scope != "me" && scope != "workspace" {
		writeJSONError(w, http.StatusBadRequest, "scope must be 'me' or 'workspace'")
		return
	}
	if scope == "workspace" && !canViewWorkspace {
		writeJSONError(w, http.StatusForbidden, "only workspace owners and admins can view workspace-wide MCP audit logs")
		return
	}

	var filterUserID pgtype.UUID
	if scope == "me" {
		filterUserID = userUUID
	}

	var filterClient pgtype.Text
	if client := strings.TrimSpace(q.Get("client")); client != "" {
		filterClient = pgtype.Text{String: client, Valid: true}
	}

	var filterStatus pgtype.Text
	if status := strings.TrimSpace(q.Get("status")); status != "" {
		if status != AuditStatusOK && status != AuditStatusError && status != AuditStatusScopeDenied {
			writeJSONError(w, http.StatusBadRequest, "status must be 'ok', 'error', or 'scope_denied'")
			return
		}
		filterStatus = pgtype.Text{String: status, Valid: true}
	}

	limit := defaultAuditPageLimit
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > maxAuditPageLimit {
			writeJSONError(w, http.StatusBadRequest, "limit must be between 1 and 100")
			return
		}
		limit = parsed
	}

	var beforeCreatedAt pgtype.Timestamptz
	var beforeID pgtype.UUID
	rawBeforeTS := strings.TrimSpace(q.Get("before_created_at"))
	rawBeforeID := strings.TrimSpace(q.Get("before_id"))
	if rawBeforeTS != "" || rawBeforeID != "" {
		if rawBeforeTS == "" || rawBeforeID == "" {
			writeJSONError(w, http.StatusBadRequest, "before_created_at and before_id must both be provided")
			return
		}
		parsedTS, err := time.Parse(time.RFC3339Nano, rawBeforeTS)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid before_created_at timestamp")
			return
		}
		parsedID, err := util.ParseUUID(rawBeforeID)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid before_id uuid")
			return
		}
		beforeCreatedAt = pgtype.Timestamptz{Time: parsedTS.UTC(), Valid: true}
		beforeID = parsedID
	}

	since := pgtype.Timestamptz{
		Time:  time.Now().UTC().Add(-AuditRetentionDays * 24 * time.Hour),
		Valid: true,
	}

	rows, err := s.queries.ListMCPAuditLogs(r.Context(), db.ListMCPAuditLogsParams{
		WorkspaceID:     wsUUID,
		Since:           since,
		UserID:          filterUserID,
		ClientName:      filterClient,
		Status:          filterStatus,
		BeforeCreatedAt: beforeCreatedAt,
		BeforeID:        beforeID,
		RowLimit:        int32(limit + 1),
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to load MCP audit logs")
		return
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}

	total, err := s.queries.CountMCPAuditLogs(r.Context(), db.CountMCPAuditLogsParams{
		WorkspaceID: wsUUID,
		Since:       since,
		UserID:      filterUserID,
		ClientName:  filterClient,
		Status:      filterStatus,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to count MCP audit logs")
		return
	}

	clients, err := s.queries.ListMCPAuditLogClients(r.Context(), db.ListMCPAuditLogClientsParams{
		WorkspaceID: wsUUID,
		Since:       since,
		UserID:      filterUserID,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to load MCP audit clients")
		return
	}
	if clients == nil {
		clients = []string{}
	}

	items := make([]AuditLogItem, 0, len(rows))
	for _, row := range rows {
		var credID *string
		if row.CredentialID.Valid {
			v := util.UUIDToString(row.CredentialID)
			credID = &v
		}
		items = append(items, AuditLogItem{
			ID:           util.UUIDToString(row.ID),
			WorkspaceID:  util.UUIDToString(row.WorkspaceID),
			UserID:       util.UUIDToString(row.UserID),
			UserName:     row.UserName,
			AuthType:     row.AuthType,
			CredentialID: credID,
			ClientName:   row.ClientName,
			Method:       row.Method,
			Target:       row.Target,
			Status:       row.Status,
			ErrorCode:    row.ErrorCode,
			ErrorMessage: row.ErrorMessage,
			DurationMS:   row.DurationMs,
			CreatedAt:    row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
		})
	}

	var nextCursor *AuditLogCursor
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		nextCursor = &AuditLogCursor{
			BeforeCreatedAt: last.CreatedAt,
			BeforeID:        last.ID,
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(AuditLogListResponse{
		Items:            items,
		Total:            total,
		HasMore:          hasMore,
		NextCursor:       nextCursor,
		Clients:          clients,
		CanViewWorkspace: canViewWorkspace,
		RetentionDays:    AuditRetentionDays,
	})
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
