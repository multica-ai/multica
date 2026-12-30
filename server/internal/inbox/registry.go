package inbox

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Preference groups a member can mute. The keys are stored in
// notification_preference.preferences and validated by the preferences API.
const (
	GroupAssignments   = "assignments"
	GroupStatusChanges = "status_changes"
	GroupComments      = "comments"
	GroupMentions      = "mentions"
	GroupReactions     = "reactions"
	GroupUpdates       = "updates"
	GroupAgentActivity = "agent_activity"
	GroupNewIssues     = "new_issues"
)

// typeGroups is every inbox type the server writes, mapped to the preference
// group that can mute it. An empty group means the type is always delivered.
// Deliver refuses a type missing here. TestRegistryMatchesFrontendTypes keeps
// InboxItemType in packages/core/types/inbox.ts equal to these types plus
// legacyTypes.
//
// `mentioned` is deliberately apart from `comments`: muting comment volume
// must not silence someone asking for you by name.
var typeGroups = map[string]string{
	"issue_assigned":     GroupAssignments,
	"unassigned":         GroupAssignments,
	"assignee_changed":   GroupAssignments,
	"status_changed":     GroupStatusChanges,
	"new_comment":        GroupComments,
	"mentioned":          GroupMentions,
	"doc_comment":        GroupComments,
	"doc_mentioned":      GroupMentions,
	"reaction_added":     GroupReactions,
	"priority_changed":   GroupUpdates,
	"start_date_changed": GroupUpdates,
	"due_date_changed":   GroupUpdates,
	"task_failed":        GroupAgentActivity,
	"app_action_result":  GroupAgentActivity,
	"issue_created":      GroupNewIssues,

	"issue_subscribed": "",
	// Personal snooze reminder created when snoozing an issue that is not
	// currently in the caller's inbox (MUL-11141). Always delivered; never muted.
	"issue_snoozed":            "",
	"quick_create_done":        "",
	"quick_create_failed":      "",
	"quick_create_unconfirmed": "",
	"autopilot_paused":         "",
	"autopilot_quota_exceeded": "",
	// The workspace used its monthly app calls (MUL-10047); owners and admins.
	"app_tool_calls_quota_exceeded": "",
	// An upload was refused at the storage limit (MUL-12471); owners and admins.
	"storage_quota_exceeded": "",
	"children_done":          "",
	"blockers_done":          "",
	"project_owner_joined":   "",
	// The agent is stopped until the person answers these.
	"app_action_requested": "",
	// An agent asked this person a question on an issue (MUL-7067) and
	// ended its turn waiting for the answer.
	"agent_question": "",
	// A dismissed card's existing row becomes an ordinary personal action.
	"question_follow_up":    "",
	"app_action_reminder":   "",
	"app_connect_requested": "",
	// A run waits for this person's two-step verification (MUL-12583), or
	// waited a day and was cancelled.
	"run_verification_required": "",
	"run_verification_expired":  "",
	// A run changed an agent's instructions on a machine that asks for
	// two-step verification, and this person has to confirm it.
	"instruction_change_requested": "",
}

// legacyTypes are types earlier releases wrote and this server no longer
// does. Their rows remain, so clients keep labels and filter groups for them,
// but Deliver refuses them. Retiring a type moves it here rather than
// deleting it.
var legacyTypes = []string{
	"review_requested",
	"task_completed",
	"agent_blocked",
	"agent_completed",
}

// Types returns every inbox type the server delivers, sorted.
func Types() []string {
	types := make([]string, 0, len(typeGroups))
	for t := range typeGroups {
		types = append(types, t)
	}
	sort.Strings(types)
	return types
}

// Group returns the preference group that can mute notifType; "" means it is
// always delivered. ok is false for an unregistered type.
func Group(notifType string) (group string, ok bool) {
	group, ok = typeGroups[notifType]
	return group, ok
}

// mutedByDefault are the groups/preferences a member hears nothing from until
// they turn them on. Every other group defaults to "all". Preferences are
// stored sparse, so a missing key means its group's default.
//
// Status changes are routine churn on most issues, so they start muted
// (MUL-9449). Intermediate agent/squad handoffs also start muted under the
// turn-settlement model (MUL-10815): the settled final report, explicit
// @mentions and unrecovered failures still arrive by default. An explicit
// "all" is how a member opts back in.
var mutedByDefault = map[string]bool{
	GroupStatusChanges: true,
	SquadHandoffsPref:  true,
}

// WithLegacyDefaults returns prefs with every group that is muted by default
// and absent from prefs set to "all". A full replacement from a client built
// before those defaults changed omits a group to mean "on", so the
// replace-all write path stores that meaning explicitly. prefs is not
// modified.
func WithLegacyDefaults(prefs map[string]string) map[string]string {
	result := make(map[string]string, len(prefs)+len(mutedByDefault))
	for group := range mutedByDefault {
		result[group] = "all"
	}
	for k, v := range prefs {
		result[k] = v
	}
	return result
}

// SquadHandoffsPref controls whether intermediate agent/squad handoff rows
// (new_comment and delegated-recovery task_failed marked with
// SquadHandoffDetail) are delivered live (MUL-10008, MUL-10815). Absent or
// "muted" is the default quiet turn-settlement mode; explicit "all" opts in.
const SquadHandoffsPref = "squad_handoffs"

// SquadHandoffDetail is the details key, set to "true", that marks an
// intermediate agent/squad turn comment or delegated-recovery failure. Details
// values stay strings: clients parse them as a string map and reject the whole
// Inbox list otherwise.
const SquadHandoffDetail = "squad_handoff"

// ClosedByAnswerDetail is the agent_question details key naming the answer
// comment that had already closed the question when its card was written. Such
// a card starts out archived and unannounced. The key tells it apart from one
// its recipient archived, so taking that answer back can deliver it.
const ClosedByAnswerDetail = "closed_by_answer"

// SquadResultDetail is the new_comment details key, set to "true", on the row
// that delivers a request's result (MUL-10054, MUL-10815). A member who opted
// into squad_handoffs may already have the comment as a live handoff row; that
// row then becomes the result instead of a second one (MUL-12028).
const SquadResultDetail = "squad_result"

// RequestWaitingDetail is the new_comment details key, set to "true" next to
// SquadResultDetail, when an agent of the request stopped to wait for something
// that will start the work again, such as CI. The Multica 1.0 Inbox shows such a
// report with the wait instead of announcing it as finished (MUL-12054).
const RequestWaitingDetail = "request_waiting"

// MutedSquadHandoff reports whether a member's parsed preferences drop this
// intermediate handoff row: it is dropped unless the member opted into "all".
func MutedSquadHandoff(prefs map[string]string, notifType string, details []byte) bool {
	if (notifType != "new_comment" && notifType != "task_failed") || len(details) == 0 {
		return false
	}
	var d map[string]any
	if err := json.Unmarshal(details, &d); err != nil {
		return false
	}
	return prefs[SquadHandoffsPref] != "all" && d[SquadHandoffDetail] == "true"
}

// Muted reports whether a member's parsed preferences mute notifType. nil
// prefs, a member without a stored row, applies every group's default.
func Muted(prefs map[string]string, notifType string) bool {
	group := typeGroups[notifType]
	if group == "" {
		return false
	}
	value, ok := prefs[group]
	if !ok {
		return mutedByDefault[group]
	}
	return value == "muted"
}

// WithDefaults returns prefs with every group that is muted by default
// written out. The preferences API answers with it so a client built before a
// group's default changed, which reads a missing key as "all", still shows
// what the server delivers. prefs is not modified.
func WithDefaults(prefs map[string]string) map[string]string {
	result := make(map[string]string, len(prefs)+len(mutedByDefault))
	for group := range mutedByDefault {
		result[group] = "muted"
	}
	for k, v := range prefs {
		result[k] = v
	}
	return result
}

// Preferences holds the parsed notification preferences of a set of members
// in one workspace, keyed by user ID. A member without a row is absent.
type Preferences map[string]map[string]string

// LoadPreferences reads the preferences of userIDs in one query, for a fanout
// that delivers to many members. A read failure is logged and yields no
// preferences, so every recipient gets the defaults. The result is never nil,
// which is how Deliver tells "loaded" from "not loaded".
func LoadPreferences(ctx context.Context, queries *db.Queries, workspaceID pgtype.UUID, userIDs []pgtype.UUID) Preferences {
	result := Preferences{}
	if len(userIDs) == 0 {
		return result
	}
	rows, err := queries.ListNotificationPreferencesByUsers(ctx, db.ListNotificationPreferencesByUsersParams{
		WorkspaceID: workspaceID,
		UserIds:     userIDs,
	})
	if err != nil {
		slog.Error("failed to load notification preferences", "error", err)
		return result
	}
	for _, row := range rows {
		var prefs map[string]string
		if err := json.Unmarshal(row.Preferences, &prefs); err != nil {
			continue
		}
		result[util.UUIDToString(row.UserID)] = prefs
	}
	return result
}
