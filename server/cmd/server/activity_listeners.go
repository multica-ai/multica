package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// registerActivityListeners wires up event bus listeners that record activity
// entries in the activity_log table. Each listener creates one or more activity
// records depending on what changed, then publishes an activity:created event
// for WS broadcasting.
func registerActivityListeners(bus *events.Bus, queries *db.Queries) {
	ctx := context.Background()

	// issue:created — record "created" activity
	bus.Subscribe(protocol.EventIssueCreated, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		// HTTP creates carry IssueResponse; autopilot creates carry IssueToMapResolved.
		issue, ok := extractIssueFields(payload["issue"])
		if !ok {
			return
		}

		activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
			ID:          dbid.NewV7(),
			WorkspaceID: parseUUID(issue.WorkspaceID),
			IssueID:     parseUUID(issue.ID),
			ActorType:   util.StrToText(e.ActorType),
			ActorID:     optionalUUID(e.ActorID),
			Action:      "created",
			Details:     []byte("{}"),
		})
		if err != nil {
			slog.Error("activity: failed to record issue created",
				"issue_id", issue.ID, "error", err)
			return
		}

		publishActivityEvent(bus, e, activity)
	})

	// issue:updated — record specific changes as separate activities
	bus.Subscribe(protocol.EventIssueUpdated, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		issue, ok := payload["issue"].(handler.IssueResponse)
		if !ok {
			return
		}

		statusChanged, _ := payload["status_changed"].(bool)
		// A duplicate mark change is a status change with a better name: the
		// duplicate row names the other issue and where the status went, so
		// the generic status row would only repeat it (MUL-7349). Only a row
		// that was actually written stands in for it; when the original is
		// gone there is no duplicate row and the status row still records
		// the move.
		if recordDuplicateMarkActivities(ctx, bus, queries, e, issue, payload) {
			statusChanged = false
		}
		priorityChanged, _ := payload["priority_changed"].(bool)
		assigneeChanged, _ := payload["assignee_changed"].(bool)
		descriptionChanged, _ := payload["description_changed"].(bool)

		// A workflow handoff (MUL-7420) rides on the status row: entering the
		// step is what moved the issue to its handler, so the timeline shows
		// one entry and the separate assignee row would only repeat it.
		handoff, _ := payload["workflow_handoff"].(map[string]string)
		if statusChanged && handoff != nil {
			assigneeChanged = false
		}

		if statusChanged {
			prevStatus, _ := payload["prev_status"].(string)
			detailsMap := map[string]string{
				"from": prevStatus,
				"to":   issue.Status,
			}
			for k, v := range handoff {
				detailsMap["handoff_"+k] = v
			}
			// PR auto-complete (MUL-7429): say why the status moved, so the
			// timeline explains the change without a hidden rule.
			if source, _ := payload["source"].(string); source == "pr_automation" {
				detailsMap["source"] = source
				if prs, _ := payload["pull_requests"].(string); prs != "" {
					detailsMap["pull_requests"] = prs
				}
			}
			details, _ := json.Marshal(detailsMap)
			activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
				ID:          dbid.NewV7(),
				WorkspaceID: parseUUID(issue.WorkspaceID),
				IssueID:     parseUUID(issue.ID),
				ActorType:   util.StrToText(e.ActorType),
				ActorID:     optionalUUID(e.ActorID),
				Action:      "status_changed",
				Details:     details,
			})
			if err != nil {
				slog.Error("activity: failed to record status change",
					"issue_id", issue.ID, "error", err)
			} else {
				publishActivityEvent(bus, e, activity)
			}
		}

		if priorityChanged {
			prevPriority, _ := payload["prev_priority"].(string)
			details, _ := json.Marshal(map[string]string{
				"from": prevPriority,
				"to":   issue.Priority,
			})
			activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
				ID:          dbid.NewV7(),
				WorkspaceID: parseUUID(issue.WorkspaceID),
				IssueID:     parseUUID(issue.ID),
				ActorType:   util.StrToText(e.ActorType),
				ActorID:     optionalUUID(e.ActorID),
				Action:      "priority_changed",
				Details:     details,
			})
			if err != nil {
				slog.Error("activity: failed to record priority change",
					"issue_id", issue.ID, "error", err)
			} else {
				publishActivityEvent(bus, e, activity)
			}
		}

		if assigneeChanged {
			prevAssigneeType, _ := payload["prev_assignee_type"].(*string)
			prevAssigneeID, _ := payload["prev_assignee_id"].(*string)

			detailsMap := map[string]string{}
			if prevAssigneeType != nil {
				detailsMap["from_type"] = *prevAssigneeType
			}
			if prevAssigneeID != nil {
				detailsMap["from_id"] = *prevAssigneeID
			}
			if issue.AssigneeType != nil {
				detailsMap["to_type"] = *issue.AssigneeType
			}
			if issue.AssigneeID != nil {
				detailsMap["to_id"] = *issue.AssigneeID
			}

			details, _ := json.Marshal(detailsMap)
			activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
				ID:          dbid.NewV7(),
				WorkspaceID: parseUUID(issue.WorkspaceID),
				IssueID:     parseUUID(issue.ID),
				ActorType:   util.StrToText(e.ActorType),
				ActorID:     optionalUUID(e.ActorID),
				Action:      "assignee_changed",
				Details:     details,
			})
			if err != nil {
				slog.Error("activity: failed to record assignee change",
					"issue_id", issue.ID, "error", err)
			} else {
				publishActivityEvent(bus, e, activity)
			}
		}

		if startDateChanged, _ := payload["start_date_changed"].(bool); startDateChanged {
			prevStartDate := ""
			if v, ok := payload["prev_start_date"].(*string); ok && v != nil {
				prevStartDate = *v
			}
			newStartDate := ""
			if issue.StartDate != nil {
				newStartDate = *issue.StartDate
			}
			details, _ := json.Marshal(map[string]string{
				"from": prevStartDate,
				"to":   newStartDate,
			})
			activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
				ID:          dbid.NewV7(),
				WorkspaceID: parseUUID(issue.WorkspaceID),
				IssueID:     parseUUID(issue.ID),
				ActorType:   util.StrToText(e.ActorType),
				ActorID:     optionalUUID(e.ActorID),
				Action:      "start_date_changed",
				Details:     details,
			})
			if err != nil {
				slog.Error("activity: failed to record start date change",
					"issue_id", issue.ID, "error", err)
			} else {
				publishActivityEvent(bus, e, activity)
			}
		}

		if dueDateChanged, _ := payload["due_date_changed"].(bool); dueDateChanged {
			prevDueDate := ""
			if v, ok := payload["prev_due_date"].(*string); ok && v != nil {
				prevDueDate = *v
			}
			newDueDate := ""
			if issue.DueDate != nil {
				newDueDate = *issue.DueDate
			}
			details, _ := json.Marshal(map[string]string{
				"from": prevDueDate,
				"to":   newDueDate,
			})
			activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
				ID:          dbid.NewV7(),
				WorkspaceID: parseUUID(issue.WorkspaceID),
				IssueID:     parseUUID(issue.ID),
				ActorType:   util.StrToText(e.ActorType),
				ActorID:     optionalUUID(e.ActorID),
				Action:      "due_date_changed",
				Details:     details,
			})
			if err != nil {
				slog.Error("activity: failed to record due date change",
					"issue_id", issue.ID, "error", err)
			} else {
				publishActivityEvent(bus, e, activity)
			}
		}

		if titleChanged, _ := payload["title_changed"].(bool); titleChanged {
			prevTitle, _ := payload["prev_title"].(string)
			details, _ := json.Marshal(map[string]string{
				"from": prevTitle,
				"to":   issue.Title,
			})
			activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
				ID:          dbid.NewV7(),
				WorkspaceID: parseUUID(issue.WorkspaceID),
				IssueID:     parseUUID(issue.ID),
				ActorType:   util.StrToText(e.ActorType),
				ActorID:     optionalUUID(e.ActorID),
				Action:      "title_changed",
				Details:     details,
			})
			if err != nil {
				slog.Error("activity: failed to record title change",
					"issue_id", issue.ID, "error", err)
			} else {
				publishActivityEvent(bus, e, activity)
			}
		}

		if liveEditors, live := payload["description_live_editors"].([]handler.DocContributor); descriptionChanged && live {
			recordLiveDescriptionActivities(ctx, bus, queries, e, issue, liveEditors)
		} else if descriptionChanged {
			activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
				ID:          dbid.NewV7(),
				WorkspaceID: parseUUID(issue.WorkspaceID),
				IssueID:     parseUUID(issue.ID),
				ActorType:   util.StrToText(e.ActorType),
				ActorID:     optionalUUID(e.ActorID),
				Action:      "description_updated",
				Details:     []byte("{}"),
			})
			if err != nil {
				slog.Error("activity: failed to record description change",
					"issue_id", issue.ID, "error", err)
			} else {
				publishActivityEvent(bus, e, activity)
			}
		}

		if projectChanged, _ := payload["project_changed"].(bool); projectChanged {
			prevProjectID := derefPayloadString(payload["prev_project_id"])
			newProjectID := ""
			if issue.ProjectID != nil {
				newProjectID = *issue.ProjectID
			}
			detailsMap := map[string]string{}
			if prevProjectID != "" {
				detailsMap["from_id"] = prevProjectID
				if name, ok := lookupProjectName(ctx, queries, issue.WorkspaceID, prevProjectID); ok {
					detailsMap["from_name"] = name
				}
			}
			if newProjectID != "" {
				detailsMap["to_id"] = newProjectID
				if name, ok := lookupProjectName(ctx, queries, issue.WorkspaceID, newProjectID); ok {
					detailsMap["to_name"] = name
				}
			}
			details, _ := json.Marshal(detailsMap)
			activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
				ID:          dbid.NewV7(),
				WorkspaceID: parseUUID(issue.WorkspaceID),
				IssueID:     parseUUID(issue.ID),
				ActorType:   util.StrToText(e.ActorType),
				ActorID:     optionalUUID(e.ActorID),
				Action:      "project_changed",
				Details:     details,
			})
			if err != nil {
				slog.Error("activity: failed to record project change",
					"issue_id", issue.ID, "error", err)
			} else {
				publishActivityEvent(bus, e, activity)
			}
		}

		if parentChanged, _ := payload["parent_changed"].(bool); parentChanged {
			prevParentID := derefPayloadString(payload["prev_parent_issue_id"])
			newParentID := ""
			if issue.ParentIssueID != nil {
				newParentID = *issue.ParentIssueID
			}
			detailsMap := map[string]string{}
			if prevParentID != "" {
				detailsMap["from_id"] = prevParentID
				if identifier, ok := lookupIssueIdentifier(ctx, queries, issue.WorkspaceID, prevParentID); ok {
					detailsMap["from_identifier"] = identifier
				}
			}
			if newParentID != "" {
				detailsMap["to_id"] = newParentID
				if identifier, ok := lookupIssueIdentifier(ctx, queries, issue.WorkspaceID, newParentID); ok {
					detailsMap["to_identifier"] = identifier
				}
			}
			details, _ := json.Marshal(detailsMap)
			activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
				ID:          dbid.NewV7(),
				WorkspaceID: parseUUID(issue.WorkspaceID),
				IssueID:     parseUUID(issue.ID),
				ActorType:   util.StrToText(e.ActorType),
				ActorID:     optionalUUID(e.ActorID),
				Action:      "parent_changed",
				Details:     details,
			})
			if err != nil {
				slog.Error("activity: failed to record parent change",
					"issue_id", issue.ID, "error", err)
			} else {
				publishActivityEvent(bus, e, activity)
			}
		}

		if stageChanged, _ := payload["stage_changed"].(bool); stageChanged {
			prevStage := ""
			if v, ok := payload["prev_stage"].(*int32); ok && v != nil {
				prevStage = strconv.Itoa(int(*v))
			}
			newStage := ""
			if issue.Stage != nil {
				newStage = strconv.Itoa(int(*issue.Stage))
			}
			details, _ := json.Marshal(map[string]string{
				"from": prevStage,
				"to":   newStage,
			})
			activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
				ID:          dbid.NewV7(),
				WorkspaceID: parseUUID(issue.WorkspaceID),
				IssueID:     parseUUID(issue.ID),
				ActorType:   util.StrToText(e.ActorType),
				ActorID:     optionalUUID(e.ActorID),
				Action:      "stage_changed",
				Details:     details,
			})
			if err != nil {
				slog.Error("activity: failed to record stage change",
					"issue_id", issue.ID, "error", err)
			} else {
				publishActivityEvent(bus, e, activity)
			}
		}

		for _, blockerAction := range []struct {
			key    string
			action string
		}{
			{key: "blockers_added", action: "blocker_added"},
			{key: "blockers_removed", action: "blocker_removed"},
		} {
			ids, _ := payload[blockerAction.key].([]string)
			for _, blockerID := range ids {
				if blockerID == "" {
					continue
				}
				detailsMap := map[string]string{"blocker_id": blockerID}
				if identifier, ok := lookupIssueIdentifier(ctx, queries, issue.WorkspaceID, blockerID); ok {
					detailsMap["blocker_identifier"] = identifier
				}
				details, _ := json.Marshal(detailsMap)
				activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
					ID:          dbid.NewV7(),
					WorkspaceID: parseUUID(issue.WorkspaceID),
					IssueID:     parseUUID(issue.ID),
					ActorType:   util.StrToText(e.ActorType),
					ActorID:     optionalUUID(e.ActorID),
					Action:      blockerAction.action,
					Details:     details,
				})
				if err != nil {
					slog.Error("activity: failed to record blocker change",
						"issue_id", issue.ID, "action", blockerAction.action, "error", err)
				} else {
					publishActivityEvent(bus, e, activity)
				}
			}
		}
	})

	// task:completed — record "task_completed" activity
	bus.Subscribe(protocol.EventTaskCompleted, func(e events.Event) {
		handleTaskActivity(ctx, bus, queries, e, "task_completed")
	})

	// task:failed — record "task_failed" activity
	bus.Subscribe(protocol.EventTaskFailed, func(e events.Event) {
		handleTaskActivity(ctx, bus, queries, e, "task_failed")
	})
}

// handleTaskActivity records an activity for task:completed or task:failed events.
func handleTaskActivity(ctx context.Context, bus *events.Bus, queries *db.Queries, e events.Event, action string) {
	payload, ok := e.Payload.(map[string]any)
	if !ok {
		return
	}
	agentID, _ := payload["agent_id"].(string)
	issueID, _ := payload["issue_id"].(string)
	if issueID == "" {
		return
	}

	// Look up issue to get workspace_id
	issue, err := queries.GetIssue(ctx, parseUUID(issueID))
	if err != nil {
		slog.Error("activity: failed to get issue for task event",
			"issue_id", issueID, "action", action, "error", err)
		return
	}

	activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
		ID:          dbid.NewV7(),
		WorkspaceID: issue.WorkspaceID,
		IssueID:     parseUUID(issueID),
		ActorType:   util.StrToText("agent"),
		ActorID:     parseUUID(agentID),
		Action:      action,
		Details:     []byte("{}"),
	})
	if err != nil {
		slog.Error("activity: failed to record task activity",
			"issue_id", issueID, "action", action, "error", err)
		return
	}

	publishActivityEvent(bus, e, activity)
}

// publishActivityEvent sends an activity:created event for WS broadcasting.
// Payload matches frontend ActivityCreatedPayload: { issue_id, entry: TimelineEntry }
// recordLiveDescriptionActivities records a live editing session as one
// description_updated entry per editor rather than one per autosave: an editor
// who already has a live entry from the last half hour gets no new one.
func recordLiveDescriptionActivities(ctx context.Context, bus *events.Bus, queries *db.Queries, e events.Event, issue handler.IssueResponse, editors []handler.DocContributor) {
	for _, editor := range editors {
		recent, err := queries.HasRecentLiveDescriptionActivity(ctx, db.HasRecentLiveDescriptionActivityParams{
			IssueID:   parseUUID(issue.ID),
			ActorType: util.StrToText(editor.Type),
			ActorID:   parseUUID(editor.ID),
		})
		if err != nil {
			slog.Error("activity: failed to check live description activity",
				"issue_id", issue.ID, "error", err)
			continue
		}
		if recent {
			continue
		}
		activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
			ID:          dbid.NewV7(),
			WorkspaceID: parseUUID(issue.WorkspaceID),
			IssueID:     parseUUID(issue.ID),
			ActorType:   util.StrToText(editor.Type),
			ActorID:     parseUUID(editor.ID),
			Action:      "description_updated",
			Details:     []byte(`{"live":"true"}`),
		})
		if err != nil {
			slog.Error("activity: failed to record live description change",
				"issue_id", issue.ID, "error", err)
			continue
		}
		publishActivityEvent(bus, e, activity)
	}
}

func publishActivityEvent(bus *events.Bus, original events.Event, activity db.ActivityLog) {
	actorType := ""
	if activity.ActorType.Valid {
		actorType = activity.ActorType.String
	}
	action := activity.Action
	bus.Publish(events.Event{
		Type:        protocol.EventActivityCreated,
		WorkspaceID: original.WorkspaceID,
		ActorType:   original.ActorType,
		ActorID:     original.ActorID,
		Payload: map[string]any{
			"issue_id": util.UUIDToString(activity.IssueID),
			"entry": map[string]any{
				"type":       "activity",
				"id":         util.UUIDToString(activity.ID),
				"actor_type": actorType,
				"actor_id":   util.UUIDToString(activity.ActorID),
				"action":     action,
				"details":    json.RawMessage(activity.Details),
				"created_at": util.TimestampToString(activity.CreatedAt),
			},
		},
	})
}

// recordDuplicateMarkActivities logs a duplicate mark change on both issues
// (MUL-7349): duplicate_marked / duplicate_unmarked on the duplicate and
// duplicate_added / duplicate_removed on its original. Every publisher of a
// mark change carries both ends as duplicate_of_issue_id and
// prev_duplicate_of_issue_id. Details name the other issue by id, for
// linking, and by identifier, so the row still reads once that issue is gone.
// It reports whether it wrote a row on the duplicate itself.
func recordDuplicateMarkActivities(ctx context.Context, bus *events.Bus, queries *db.Queries, e events.Event, issue handler.IssueResponse, payload map[string]any) bool {
	if !duplicateMarkChanged(payload) {
		return false
	}
	next := derefPayloadString(payload["duplicate_of_issue_id"])
	prev := derefPayloadString(payload["prev_duplicate_of_issue_id"])
	statusChanged, _ := payload["status_changed"].(bool)
	record := func(issueID, action string, details map[string]string) bool {
		body, _ := json.Marshal(details)
		activity, err := queries.CreateActivity(ctx, db.CreateActivityParams{
			ID:          dbid.NewV7(),
			WorkspaceID: parseUUID(issue.WorkspaceID),
			IssueID:     parseUUID(issueID),
			ActorType:   util.StrToText(e.ActorType),
			ActorID:     optionalUUID(e.ActorID),
			Action:      action,
			Details:     body,
		})
		if err != nil {
			slog.Error("activity: failed to record duplicate mark change",
				"issue_id", issueID, "action", action, "error", err)
			return false
		}
		publishActivityEvent(bus, e, activity)
		return true
	}
	self := map[string]string{"duplicate_id": issue.ID, "duplicate_identifier": issue.Identifier}
	wroteOwnRow := false

	if prev != "" {
		if identifier, ok := lookupIssueIdentifier(ctx, queries, issue.WorkspaceID, prev); ok {
			details := map[string]string{"original_id": prev, "original_identifier": identifier}
			if statusChanged {
				// Removing a mark by reopening moved the status too; this row
				// stands in for the status row, so it says where.
				details["to"] = issue.Status
			}
			wroteOwnRow = record(issue.ID, "duplicate_unmarked", details) || wroteOwnRow
			record(prev, "duplicate_removed", self)
		} else if identifier, _ := payload["prev_duplicate_of_identifier"].(string); identifier != "" {
			// The original was deleted and took its own log with it; the delete
			// path passes the identifier it can no longer be looked up by.
			wroteOwnRow = record(issue.ID, "duplicate_unmarked", map[string]string{
				"original_id": prev, "original_identifier": identifier, "reason": "original_deleted",
			}) || wroteOwnRow
		}
	}
	if next != "" {
		if identifier, ok := lookupIssueIdentifier(ctx, queries, issue.WorkspaceID, next); ok {
			wroteOwnRow = record(issue.ID, "duplicate_marked", map[string]string{"original_id": next, "original_identifier": identifier}) || wroteOwnRow
			record(next, "duplicate_added", self)
		}
	}
	return wroteOwnRow
}

// duplicateMarkChanged reports whether an issue:updated payload carries a
// duplicate mark change: both ends ride as *string fields.
func duplicateMarkChanged(payload map[string]any) bool {
	return derefPayloadString(payload["duplicate_of_issue_id"]) != derefPayloadString(payload["prev_duplicate_of_issue_id"])
}

// derefPayloadString reads a *string payload field; nil and absent read as "".
func derefPayloadString(v any) string {
	if s, ok := v.(*string); ok && s != nil {
		return *s
	}
	return ""
}

// lookupIssueIdentifier renders the identifier of an issue in the workspace;
// ok is false when the issue no longer exists.
func lookupIssueIdentifier(ctx context.Context, queries *db.Queries, workspaceID, issueID string) (string, bool) {
	row, err := queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{
		ID:          parseUUID(issueID),
		WorkspaceID: parseUUID(workspaceID),
	})
	if err != nil {
		return "", false
	}
	ws, err := queries.GetWorkspace(ctx, row.WorkspaceID)
	if err != nil {
		return "", false
	}
	return service.IssueIdentifier(ws.IssuePrefix, row.Number), true
}

func lookupProjectName(ctx context.Context, queries *db.Queries, workspaceID, projectID string) (string, bool) {
	row, err := queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
		ID:          parseUUID(projectID),
		WorkspaceID: parseUUID(workspaceID),
	})
	if err != nil {
		return "", false
	}
	return row.Title, true
}
