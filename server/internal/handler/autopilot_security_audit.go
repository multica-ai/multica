package handler

import (
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/securityaudit"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Security audit events for autopilot writes (MUL-10297).
//
// The actor is the request principal. When an agent writes on behalf of its
// run's originator (requireAutopilotActingMember), the principal is the agent
// and acting_user_id names the member whose authority the write spent.
// Details never carry webhook tokens or signing secrets.

func autopilotAuditEvent(action string, ap db.Autopilot, actingUserID pgtype.UUID, details map[string]any) securityaudit.Event {
	out := map[string]any{
		"autopilot_id":   uuidToString(ap.ID),
		"title":          ap.Title,
		"assignee_type":  ap.AssigneeType,
		"assignee_id":    uuidToString(ap.AssigneeID),
		"acting_user_id": uuidToString(actingUserID),
	}
	for k, v := range details {
		out[k] = v
	}
	return securityaudit.Event{
		WorkspaceID: uuidToString(ap.WorkspaceID),
		Action:      action,
		TargetType:  "autopilot",
		TargetID:    uuidToString(ap.ID),
		TargetLabel: ap.Title,
		Details:     out,
	}
}

func autopilotTriggerAuditEvent(action string, ap db.Autopilot, trigger db.AutopilotTrigger, actingUserID pgtype.UUID, details map[string]any) securityaudit.Event {
	out := map[string]any{
		"trigger_id":     uuidToString(trigger.ID),
		"autopilot_id":   uuidToString(ap.ID),
		"kind":           trigger.Kind,
		"provider":       trigger.Provider,
		"acting_user_id": uuidToString(actingUserID),
	}
	for k, v := range details {
		out[k] = v
	}
	return securityaudit.Event{
		WorkspaceID: uuidToString(ap.WorkspaceID),
		Action:      action,
		TargetType:  "autopilot_trigger",
		TargetID:    uuidToString(trigger.ID),
		TargetLabel: ap.Title,
		Details:     out,
	}
}

// autopilotChangedFields names the autopilot columns an update changed. Values
// are deliberately omitted: the description is the run prompt and may be long.
func autopilotChangedFields(prev, next db.Autopilot) []string {
	var changed []string
	if prev.Title != next.Title {
		changed = append(changed, "title")
	}
	if prev.Status != next.Status {
		changed = append(changed, "status")
	}
	if prev.ExecutionMode != next.ExecutionMode {
		changed = append(changed, "execution_mode")
	}
	if prev.Description != next.Description {
		changed = append(changed, "description")
	}
	if prev.IssueTitleTemplate != next.IssueTitleTemplate {
		changed = append(changed, "issue_title_template")
	}
	if prev.ProjectID != next.ProjectID {
		changed = append(changed, "project_id")
	}
	if prev.AssigneeType != next.AssigneeType {
		changed = append(changed, "assignee_type")
	}
	if prev.AssigneeID != next.AssigneeID {
		changed = append(changed, "assignee_id")
	}
	return changed
}

// sameAutopilotSubscribers reports whether the stored subscriber rows match the
// requested member set.
func sameAutopilotSubscribers(prev []db.AutopilotSubscriber, next []autopilotSubscriberCandidate) bool {
	prevSet := make(map[pgtype.UUID]bool, len(prev))
	for _, s := range prev {
		prevSet[s.UserID] = true
	}
	if len(prevSet) != len(next) {
		return false
	}
	for _, s := range next {
		if !prevSet[s.UserID] {
			return false
		}
	}
	return true
}
