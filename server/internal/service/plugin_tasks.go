package service

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// PluginTaskSummary is the minimal task shape exposed to plugins under
// tasks:read. It carries no transcript, credentials, or internal layout.
type PluginTaskSummary struct {
	ID        string `json:"id"`
	IssueID   string `json:"issue_id"`
	AgentID   string `json:"agent_id"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
}

// ListPluginTasks returns tasks for one issue in the caller's installation
// workspace. Only core tasks linked to an existing issue in that workspace are
// visible; no cross-workspace task id can be confirmed.
func (s *PluginService) ListPluginTasks(ctx context.Context, caller PluginActionCaller, issueID string) ([]PluginTaskSummary, error) {
	dbtx := pluginDBTX(s)
	if dbtx == nil {
		return nil, pluginErrf(PluginErrorUnavailable, "database access is not configured")
	}
	query := `SELECT t.id, t.issue_id, t.agent_id, t.status, t.created_at
		FROM agent_task_queue t JOIN issue i ON i.id = t.issue_id
		WHERE i.workspace_id = $1`
	args := []any{caller.WorkspaceID}
	if issueID != "" {
		parsed, err := utilParsePluginUUID(issueID)
		if err != nil {
			return nil, pluginErrf(PluginErrorInvalid, "issue_id must be a UUID")
		}
		args = append(args, parsed)
		query += ` AND t.issue_id = $2`
	}
	query += ` ORDER BY t.created_at DESC LIMIT 100`
	rows, err := dbtx.Query(ctx, query, args...)
	if err != nil {
		return nil, &PluginError{Kind: PluginErrorUnavailable, Message: "list plugin tasks", Err: err}
	}
	defer rows.Close()
	result := make([]PluginTaskSummary, 0)
	for rows.Next() {
		var id, issueUUID, agentUUID pgtype.UUID
		var status string
		var createdAt time.Time
		if err := rows.Scan(&id, &issueUUID, &agentUUID, &status, &createdAt); err != nil {
			return nil, &PluginError{Kind: PluginErrorUnavailable, Message: "scan plugin task", Err: err}
		}
		result = append(result, PluginTaskSummary{
			ID:        id.String(),
			IssueID:   issueUUID.String(),
			AgentID:   agentUUID.String(),
			Status:    status,
			CreatedAt: createdAt.UTC().Format(time.RFC3339),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, &PluginError{Kind: PluginErrorUnavailable, Message: "read plugin tasks", Err: err}
	}
	return result, nil
}

// PluginTaskCreateRequest is the minimal payload for creating a task linked to
// an existing issue. Status transitions and comments stay in the native UI.
type PluginTaskCreateRequest struct {
	IssueID string `json:"issue_id"`
	AgentID string `json:"agent_id,omitempty"`
}
