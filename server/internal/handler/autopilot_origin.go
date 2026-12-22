package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// autopilotOriginResponse carries lightweight detail-only metadata for issues
// created by an autopilot (origin_type = 'autopilot'). List, board, search, and
// realtime payloads omit it.
type autopilotOriginResponse struct {
	AutopilotID    string `json:"autopilot_id,omitempty"`
	AutopilotTitle string `json:"autopilot_title,omitempty"`
	TriggerSource  string `json:"trigger_source,omitempty"`
	TriggeredAt    string `json:"triggered_at,omitempty"`
	WebhookEvent   string `json:"webhook_event,omitempty"`
}

func (h *Handler) issueAutopilotOriginDetail(
	ctx context.Context,
	issue db.Issue,
	hidden projectaccess.Hidden,
) *autopilotOriginResponse {
	if !issue.OriginType.Valid || issue.OriginType.String != "autopilot" {
		return nil
	}

	origin := &autopilotOriginResponse{}

	if issue.OriginID.Valid {
		ap, err := h.Queries.GetAutopilotInWorkspace(ctx, db.GetAutopilotInWorkspaceParams{
			ID:          issue.OriginID,
			WorkspaceID: issue.WorkspaceID,
		})
		if err == nil {
			// Respect private-project visibility: an autopilot moved into a
			// project this viewer cannot see must not leak its title or linkable
			// ID, while the issue itself still folds its autopilot description.
			if hidden.CanSeeProject(ap.ProjectID) {
				origin.AutopilotID = uuidToString(ap.ID)
				origin.AutopilotTitle = ap.Title
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("load issue autopilot origin failed", "issue_id", uuidToString(issue.ID), "error", err)
		}

		run, err := h.Queries.GetLatestAutopilotRunForIssueAttribution(ctx, db.GetLatestAutopilotRunForIssueAttributionParams{
			IssueID:     issue.ID,
			AutopilotID: issue.OriginID,
			WorkspaceID: issue.WorkspaceID,
		})
		if err == nil {
			origin.TriggerSource = run.Source
			if run.TriggeredAt.Valid {
				origin.TriggeredAt = timestampToString(run.TriggeredAt)
			}
			if run.Source == "webhook" && len(run.TriggerPayload) > 0 {
				var env struct {
					Event string `json:"event"`
				}
				if json.Unmarshal(run.TriggerPayload, &env) == nil && env.Event != "" {
					origin.WebhookEvent = env.Event
				}
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("load issue autopilot run origin failed", "issue_id", uuidToString(issue.ID), "error", err)
		}
	}

	if origin.TriggeredAt == "" && issue.CreatedAt.Valid {
		origin.TriggeredAt = timestampToString(issue.CreatedAt)
	}

	return origin
}
