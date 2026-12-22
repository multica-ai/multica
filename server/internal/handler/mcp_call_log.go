package handler

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	defaultMCPCallLogLimit = 50
	maxMCPCallLogLimit     = 100
)

type MCPCallLogResponse struct {
	ID              string  `json:"id"`
	WorkspaceID     *string `json:"workspace_id,omitempty"`
	UserID          string  `json:"user_id"`
	UserName        string  `json:"user_name,omitempty"`
	AuthType        string  `json:"auth_type"`
	TokenID         *string `json:"token_id,omitempty"`
	GrantID         *string `json:"grant_id,omitempty"`
	TokenName       string  `json:"token_name"`
	TokenPrefix     string  `json:"token_prefix"`
	ClientName      string  `json:"client_name"`
	ToolName        string  `json:"tool_name"`
	ActionKind      string  `json:"action_kind"`
	Status          string  `json:"status"`
	ErrorMessage    string  `json:"error_message,omitempty"`
	DurationMs      int32   `json:"duration_ms"`
	TargetType      string  `json:"target_type,omitempty"`
	TargetID        string  `json:"target_id,omitempty"`
	IssueID         *string `json:"issue_id,omitempty"`
	IssueIdentifier string  `json:"issue_identifier,omitempty"`
	Summary         string  `json:"summary,omitempty"`
	IdempotencyKey  string  `json:"idempotency_key,omitempty"`
	CreatedAt       string  `json:"created_at"`
}

type ListMCPCallLogsResponse struct {
	Logs             []MCPCallLogResponse `json:"logs"`
	Clients          []string             `json:"clients"`
	HasMore          bool                 `json:"has_more"`
	NextCursor       string               `json:"next_cursor,omitempty"`
	CanViewWorkspace bool                 `json:"can_view_workspace"`
}

func mcpCallLogToResponse(row db.ListMCPCallLogsForUserInWorkspaceRow) MCPCallLogResponse {
	return MCPCallLogResponse{
		ID:              uuidToString(row.ID),
		WorkspaceID:     uuidToPtr(row.WorkspaceID),
		UserID:          uuidToString(row.UserID),
		UserName:        row.UserName,
		AuthType:        row.AuthType,
		TokenID:         uuidToPtr(row.TokenID),
		GrantID:         uuidToPtr(row.GrantID),
		TokenName:       row.TokenName,
		TokenPrefix:     row.TokenPrefix,
		ClientName:      row.ClientName,
		ToolName:        row.ToolName,
		ActionKind:      row.ActionKind,
		Status:          row.Status,
		ErrorMessage:    row.ErrorMessage,
		DurationMs:      row.DurationMs,
		TargetType:      row.TargetType,
		TargetID:        row.TargetID,
		IssueID:         uuidToPtr(row.IssueID),
		IssueIdentifier: row.IssueIdentifier,
		Summary:         row.Summary,
		IdempotencyKey:  row.IdempotencyKey,
		CreatedAt:       timestampToString(row.CreatedAt),
	}
}

func encodeMCPCallLogCursor(row db.ListMCPCallLogsForUserInWorkspaceRow) string {
	return row.CreatedAt.Time.UTC().Format(time.RFC3339Nano) + "|" + uuidToString(row.ID)
}

func parseMCPCallLogCursor(raw string) (pgtype.Timestamptz, pgtype.UUID, bool) {
	parts := strings.SplitN(strings.TrimSpace(raw), "|", 2)
	if len(parts) != 2 {
		return pgtype.Timestamptz{}, pgtype.UUID{}, false
	}
	ts, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return pgtype.Timestamptz{}, pgtype.UUID{}, false
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return pgtype.Timestamptz{}, pgtype.UUID{}, false
	}
	return pgtype.Timestamptz{Time: ts, Valid: true}, pgtype.UUID{Bytes: id, Valid: true}, true
}

// ListMCPCallLogs returns the signed-in member's own external MCP tool call
// logs in the active workspace (newest first, keyset-paginated).
func (h *Handler) ListMCPCallLogs(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsID := h.resolveWorkspaceID(r)
	if wsID == "" {
		writeError(w, http.StatusBadRequest, "workspace context is required")
		return
	}

	q := r.URL.Query()
	member, hasMember := middleware.MemberFromContext(r.Context())
	canViewWorkspace := hasMember && (member.Role == "owner" || member.Role == "admin")
	scope := strings.TrimSpace(q.Get("scope"))
	if scope == "" {
		scope = "me"
	}
	if scope != "me" && scope != "workspace" {
		writeError(w, http.StatusBadRequest, "invalid scope filter (expected me or workspace)")
		return
	}
	if scope == "workspace" && !canViewWorkspace {
		writeError(w, http.StatusForbidden, "only workspace owners and admins can view workspace-wide MCP logs")
		return
	}

	actionKind := strings.TrimSpace(q.Get("action"))
	switch actionKind {
	case "", "all":
		actionKind = ""
	case "read", "write":
	default:
		writeError(w, http.StatusBadRequest, "invalid action filter (expected read or write)")
		return
	}

	statusFilter := strings.TrimSpace(q.Get("status"))
	switch statusFilter {
	case "", "all":
		statusFilter = ""
	case "ok", "error", "denied", "failed":
	default:
		writeError(w, http.StatusBadRequest, "invalid status filter (expected ok, error, denied, or failed)")
		return
	}

	clientFilter := strings.TrimSpace(q.Get("client"))
	commentID := strings.TrimSpace(q.Get("comment_id"))
	if commentID != "" {
		if _, err := uuid.Parse(commentID); err != nil {
			writeError(w, http.StatusBadRequest, "invalid comment_id")
			return
		}
	}

	limit := defaultMCPCallLogLimit
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "invalid limit")
			return
		}
		if parsed > maxMCPCallLogLimit {
			parsed = maxMCPCallLogLimit
		}
		limit = parsed
	}

	var (
		hasCursor bool
		beforeAt  pgtype.Timestamptz
		beforeID  pgtype.UUID
	)
	if rawCursor := strings.TrimSpace(q.Get("before")); rawCursor != "" {
		ts, id, valid := parseMCPCallLogCursor(rawCursor)
		if !valid {
			writeError(w, http.StatusBadRequest, "invalid cursor")
			return
		}
		hasCursor = true
		beforeAt = ts
		beforeID = id
	}

	// A comment_id filter only matches comments the reader can see.
	if commentID != "" {
		visible, ok := h.mcpCallLogCommentVisible(w, r, wsID, commentID)
		if !ok {
			return
		}
		if !visible {
			writeJSON(w, http.StatusOK, ListMCPCallLogsResponse{Logs: []MCPCallLogResponse{}, Clients: []string{}, CanViewWorkspace: canViewWorkspace})
			return
		}
	}

	wsUUID := parseUUID(wsID)
	var filterUserUUID pgtype.UUID
	if scope == "me" {
		filterUserUUID = parseUUID(userID)
	}

	rows, err := h.Queries.ListMCPCallLogsForUserInWorkspace(r.Context(), db.ListMCPCallLogsForUserInWorkspaceParams{
		WorkspaceID:  wsUUID,
		UserID:       filterUserUUID,
		ActionKind:   actionKind,
		StatusFilter: statusFilter,
		ClientFilter: clientFilter,
		CommentID:    commentID,
		HasCursor:    hasCursor,
		BeforeAt:     beforeAt,
		BeforeID:     beforeID,
		RowLimit:     int32(limit + 1),
	})
	if err != nil {
		slog.Warn("list mcp call logs failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load MCP logs")
		return
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}

	logs := make([]MCPCallLogResponse, len(rows))
	for i, row := range rows {
		logs[i] = mcpCallLogToResponse(row)
	}
	// Hide targets the reader cannot see.
	if !h.redactHiddenMCPCallLogTargets(w, r, wsID, rows, logs) {
		return
	}

	var nextCursor string
	if hasMore && len(rows) > 0 {
		nextCursor = encodeMCPCallLogCursor(rows[len(rows)-1])
	}

	// Cursor callers can reuse the first page's scoped filter options.
	var clients []string
	if q.Get("include_clients") != "false" {
		clients, err = h.Queries.ListMCPCallLogClientsForUserInWorkspace(r.Context(), db.ListMCPCallLogClientsForUserInWorkspaceParams{
			WorkspaceID: wsUUID,
			UserID:      filterUserUUID,
		})
		if err != nil {
			slog.Warn("list mcp call log clients failed", append(logger.RequestAttrs(r), "error", err)...)
			clients = nil
		}
	}
	if clients == nil {
		clients = []string{}
	}

	writeJSON(w, http.StatusOK, ListMCPCallLogsResponse{
		Logs:             logs,
		Clients:          clients,
		HasMore:          hasMore,
		NextCursor:       nextCursor,
		CanViewWorkspace: canViewWorkspace,
	})
}
