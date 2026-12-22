package main

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// mention represents a parsed @mention from markdown content (local alias).
type mention struct {
	Type string // "member", "agent", "issue", or "all"
	ID   string // user_id, agent_id, issue_id, or "all"
}

var emptyDetails = []byte("{}")

// parseMentions extracts mentions from markdown content.
// Delegates to the shared util.ParseMentions and converts to the local type.
func parseMentions(content string) []mention {
	parsed := util.ParseMentions(content)
	result := make([]mention, len(parsed))
	for i, m := range parsed {
		result[i] = mention{Type: m.Type, ID: m.ID}
	}
	return result
}

// previousDescriptionMentions keys the mentions an issue:updated description
// change does not newly introduce: those of the previous description, plus
// those a live editing session already stored. A mention typed live is saved
// by autosave while half written, and an editor may delete and retype it;
// either way it notifies once per session.
func previousDescriptionMentions(payload map[string]any) map[string]bool {
	prev := map[string]bool{}
	if prevDescription, _ := payload["prev_description"].(*string); prevDescription != nil {
		for _, m := range parseMentions(*prevDescription) {
			prev[m.Type+":"+m.ID] = true
		}
	}
	if seen, _ := payload["description_seen_mentions"].([]string); seen != nil {
		for _, key := range seen {
			prev[key] = true
		}
	}
	return prev
}

// parentBubbleNotifTypes is the allowlist of inbox notification types that
// bubble up from a sub-issue to subscribers of its parent. Other event types
// only notify subscribers of the sub-issue itself, to keep parent watchers'
// inboxes focused on the signal that matters most: status transitions.
var parentBubbleNotifTypes = map[string]bool{
	"status_changed": true,
}

// delegatedAlwaysNotifTypes are the events a DELEGATED subscriber (reason=
// 'delegated' — an agent created this issue on their behalf, MUL-5483) receives
// unconditionally: they are addressed at the human directly, carry the agent's
// result, or are exceptions that stall the work until a human looks.
//
// new_comment is here because an agent posts its result as a comment: muting
// status changes must not leave the human with no signal that the work they
// started was answered (MUL-9314). The inbox keeps one row per issue, so a
// comment lands on the row a handoff would light anyway.
//
// An agent that cannot proceed reaches the human as a blocked status change,
// which the handoff rule in deliverDelegated delivers to a member who turned
// status changes on, and as the comment explaining the blocker, which always
// arrives.
var delegatedAlwaysNotifTypes = map[string]bool{
	"mentioned":   true,
	"new_comment": true,
	"task_failed": true,
}

// issueStatusIsHandoff reports whether ARRIVING on this status hands the issue
// back to a human. It is the one predicate behind both the delegated-subscriber
// tier and the stale task_failed dismissal, which used to be two hand-kept
// allowlists that drifted apart (MUL-7379).
//
// It decides on LIFECYCLE plus one exact key, the split MUL-7364 established:
//
//   - done / closed are terminal, so arriving there always ends someone's wait;
//   - started is a handoff EXCEPT on the fixed in_progress key. in_progress is
//     the one status the platform itself writes to mean "an agent is working"
//     — the brief tells agents to write it, and failure recovery, the sweeper
//     and the webhook repair all key off it — so arriving there is routine
//     forward progress, not a handoff;
//   - unstarted is never a handoff: nobody is waiting on queued or parked work.
//
// That makes a CUSTOM started status a handoff. This is deliberate. A workspace
// does not mint "Awaiting Response" or "Code Review" to describe an agent
// typing; it mints one to mark the point where a person has to look. Before
// MUL-7240 those statuses carried the in_review/blocked category and notified
// for that reason; collapsing to four categories silently stopped them, which
// is the regression this restores. A custom status that really is an
// in_progress synonym now notifies where it did not — an accepted cost, since a
// missed handoff strands the issue while a spare inbox row costs one dismissal.
//
// Triage never reaches this predicate: it is not a status but a column of its
// own (MUL-7213), so an entry waiting in Triage carries whatever status the
// triager has proposed and is answered on that. Suppressing notifications for
// Triage entries is a separate rule and belongs to MUL-7219.
//
// The error is preserved rather than swallowed so each caller can choose its
// own failure direction; built-ins answer without touching the catalog, so only
// custom statuses can fail here at all.
func issueStatusIsHandoff(
	ctx context.Context,
	queries *db.Queries,
	workspaceID pgtype.UUID,
	status string,
) (bool, error) {
	category, err := issuestatus.CategoryWithError(ctx, queries, workspaceID, status)
	if err != nil {
		return false, err
	}
	switch category {
	case issuestatus.CategoryDone, issuestatus.CategoryClosed:
		return true, nil
	case issuestatus.CategoryStarted:
		return status != issuestatus.InProgress, nil
	default:
		return false, nil
	}
}

// deliverDelegated reports whether a subscription in the delegated tier
// (inbox.DeliveryDelegated) receives this notification type. The tier only
// drops churn.
//
// A child finishing is NOT churn: "sub-issue X is ready for review" is exactly
// the signal a delegated watcher needs, and there is one per piece of real work.
// An earlier cut suppressed those and synthesized a single "the whole batch
// finished" roll-up from sibling state instead. That was both the wrong shape
// (see the MUL-5483 thread) and redundant: the human is subscribed to the PARENT
// as well, so when the agent moves the parent to in_review/done that transition
// delivers here — which is the natural "the tree is done" signal. Deriving it
// from children was reinventing a notification the platform already sends.
//
// statusIsHandoff is the resolved issueStatusIsHandoff answer for the issue's
// current status, so the catalog is read once per notification rather than once
// per subscriber row.
func deliverDelegated(notifType string, statusIsHandoff bool) bool {
	if delegatedAlwaysNotifTypes[notifType] {
		return true
	}
	if notifType != "status_changed" {
		return false
	}
	return statusIsHandoff
}

// deliverToBystander reports whether a bystander — a subscription in the
// key-updates tier (inbox.DeliveryKeyUpdates) — receives this notification
// type. They hear what is addressed at them or needs them: a mention, a reply
// in a comment thread they took part in, and a status that hands the issue
// back to a human (statusIsHandoff, as in deliverDelegated). The rest of the
// issue's back-and-forth stays on the issue page.
func deliverToBystander(notifType string, statusIsHandoff, threadParticipant bool) bool {
	switch notifType {
	case "mentioned":
		return true
	case "status_changed":
		return statusIsHandoff
	case "new_comment":
		return threadParticipant
	default:
		return false
	}
}

// loadThreadParticipants returns the members who wrote another comment in the
// thread the notified comment belongs to, read from the new_comment details.
func loadThreadParticipants(ctx context.Context, queries *db.Queries, workspaceID string, details []byte) (map[string]bool, error) {
	var d struct {
		CommentID string `json:"comment_id"`
	}
	if err := json.Unmarshal(details, &d); err != nil || d.CommentID == "" {
		return map[string]bool{}, nil
	}
	authors, err := queries.ListThreadMemberAuthors(ctx, db.ListThreadMemberAuthorsParams{
		CommentID:   parseUUID(d.CommentID),
		WorkspaceID: parseUUID(workspaceID),
	})
	if err != nil {
		return nil, err
	}
	participants := make(map[string]bool, len(authors))
	for _, id := range authors {
		participants[util.UUIDToString(id)] = true
	}
	return participants, nil
}

func loadIssueOwner(ctx context.Context, queries *db.Queries, issueID string) (inbox.IssueOwner, error) {
	issue, err := queries.GetIssue(ctx, parseUUID(issueID))
	if err != nil {
		return inbox.IssueOwner{}, err
	}
	return inbox.LoadIssueOwner(ctx, queries, issue)
}

// bystanderTier applies deliverToBystander across one subscriber list. It
// reads the issue's owner, and for a comment its thread, at most once and only
// when a passive subscriber reaches it.
//
// FAIL OPEN, for the reason notifyIssueSubscribers resolves handoffs that way:
// a spare inbox row costs a dismissal, a dropped one can strand a reply.
type bystanderTier struct {
	ctx         context.Context
	queries     *db.Queries
	workspaceID string
	issueID     string
	details     []byte

	ownerLoaded  bool
	owner        inbox.IssueOwner
	ownerErr     error
	threadLoaded bool
	thread       map[string]bool
	threadErr    error
}

// isSomeoneElses answers inbox.SubscriptionDelivery's owner question for
// userID. An unreadable owner reads as the member's own issue: every event.
func (b *bystanderTier) isSomeoneElses(userID string) bool {
	if !b.ownerLoaded {
		b.ownerLoaded = true
		b.owner, b.ownerErr = loadIssueOwner(b.ctx, b.queries, b.issueID)
		if b.ownerErr != nil {
			slog.Warn("resolve issue owner for bystander delivery; delivering",
				"issue_id", b.issueID, "error", b.ownerErr)
		}
	}
	return b.ownerErr == nil && b.owner.IsSomeoneElses(userID)
}

func (b *bystanderTier) isSquadIssue() bool {
	return b.ownerLoaded && b.ownerErr == nil && b.owner.IsSquad()
}

func (b *bystanderTier) deliver(userID, notifType string, statusIsHandoff bool) bool {
	participant := false
	if notifType == "new_comment" {
		if !b.threadLoaded {
			b.threadLoaded = true
			b.thread, b.threadErr = loadThreadParticipants(b.ctx, b.queries, b.workspaceID, b.details)
			if b.threadErr != nil {
				slog.Warn("resolve comment thread for bystander delivery; delivering",
					"issue_id", b.issueID, "error", b.threadErr)
			}
		}
		participant = b.threadErr != nil || b.thread[userID]
	}
	return deliverToBystander(notifType, statusIsHandoff, participant)
}

// loadUserPrefs loads the notification preferences of a fanout's recipients
// in one query.
func loadUserPrefs(
	ctx context.Context,
	queries *db.Queries,
	workspaceID string,
	userIDs []string,
) inbox.Preferences {
	if len(userIDs) == 0 {
		return inbox.Preferences{}
	}
	uuids := make([]pgtype.UUID, len(userIDs))
	for i, id := range userIDs {
		uuids[i] = parseUUID(id)
	}
	return inbox.LoadPreferences(ctx, queries, parseUUID(workspaceID), uuids)
}

// issueNotification is the inbox row an issue event writes for one recipient.
func issueNotification(
	e events.Event,
	recipientType string,
	recipientID string,
	workspaceID string,
	issueID string,
	issueStatus string,
	notifType string,
	severity string,
	title string,
	body string,
	details []byte,
	prefs inbox.Preferences,
) inbox.Notification {
	return inbox.Notification{
		Params: db.CreateInboxItemParams{
			ID:            dbid.NewV7(),
			WorkspaceID:   parseUUID(workspaceID),
			RecipientType: recipientType,
			RecipientID:   parseUUID(recipientID),
			Type:          notifType,
			Severity:      severity,
			IssueID:       parseUUID(issueID),
			Title:         title,
			Body:          util.StrToText(body),
			ActorType:     util.StrToText(e.ActorType),
			ActorID:       optionalUUID(e.ActorID),
			Details:       details,
		},
		IssueStatus: &issueStatus,
		Preferences: prefs,
	}
}

// archiveStaleTaskFailedInbox archives all task_failed inbox rows for the
// given issue and notifies each affected member recipient via
// inbox:batch-archived so connected clients self-heal.
func archiveStaleTaskFailedInbox(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	workspaceID string,
	issueID string,
) {
	rows, err := queries.ArchiveInboxByIssueAndType(ctx, db.ArchiveInboxByIssueAndTypeParams{
		WorkspaceID: parseUUID(workspaceID),
		IssueID:     parseUUID(issueID),
		Type:        "task_failed",
	})
	if err != nil {
		slog.Error("auto-archive task_failed inbox: query failed",
			"workspace_id", workspaceID, "issue_id", issueID, "error", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	recipients := make([]inboxArchivedRecipient, len(rows))
	for i, row := range rows {
		recipients[i] = inboxArchivedRecipient{Type: row.RecipientType, ID: row.RecipientID}
	}
	count := publishInboxBatchArchived(bus, workspaceID, issueID, "issue_status_terminal", recipients)

	slog.Info("auto-archive task_failed inbox: archived stale rows",
		"workspace_id", workspaceID, "issue_id", issueID,
		"row_count", len(rows), "recipient_count", count)
}

// issueFieldActions lists the auto-archive actions an issue:updated payload
// took on fields other than status, which depends on the status category.
// Title, description and parent edits archive nothing.
func issueFieldActions(payload map[string]any) []string {
	var actions []string
	for _, field := range []struct{ changed, action string }{
		{"assignee_changed", inbox.AutoArchiveAssigneePref},
		{"priority_changed", inbox.AutoArchivePriorityPref},
		{"project_changed", inbox.AutoArchiveProjectPref},
		{"start_date_changed", inbox.AutoArchiveDatesPref},
		{"due_date_changed", inbox.AutoArchiveDatesPref},
	} {
		if changed, _ := payload[field.changed].(bool); changed {
			actions = append(actions, field.action)
		}
	}
	return actions
}

type inboxArchivedRecipient struct {
	Type string
	ID   pgtype.UUID
}

// publishInboxBatchArchived sends one inbox:batch-archived per member
// recipient, so connected clients drop the archived rows. reason tells the
// client why (see packages/core/inbox/auto-archive.ts). Returns the number of
// recipients notified.
func publishInboxBatchArchived(
	bus *events.Bus,
	workspaceID string,
	issueID string,
	reason string,
	rows []inboxArchivedRecipient,
) int {
	// A recipient can hold several rows for one issue.
	counts := map[string]int{}
	for _, row := range rows {
		// Only members get a personal feed.
		if row.Type != "member" {
			continue
		}
		counts[util.UUIDToString(row.ID)]++
	}

	for recipientID, count := range counts {
		bus.Publish(events.Event{
			Type:        protocol.EventInboxBatchArchived,
			WorkspaceID: workspaceID,
			Payload: map[string]any{
				"recipient_id": recipientID,
				"count":        int64(count),
				"issue_id":     issueID,
				"reason":       reason,
			},
		})
	}
	return len(counts)
}

// notifySubscribers queries the subscriber table for an issue, excludes the
// actor and any extra IDs, and creates inbox items for each remaining member
// subscriber. Publishes an inbox:new event for each notification.
// If the issue has a parent and the notification type is in the bubble
// allowlist, parent issue subscribers are also notified (deduplicated
// against direct subscribers).
func notifySubscribers(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	issueID string,
	issueStatus string,
	workspaceID string,
	e events.Event,
	exclude map[string]bool,
	notifType string,
	severity string,
	title string,
	body string,
	details []byte,
) {
	notifySubscribersWithDetailsOverride(ctx, queries, bus, issueID, issueStatus, workspaceID, e,
		exclude, notifType, severity, title, body, details, nil, nil)
}

// notifySubscribersWithDetailsOverride behaves like notifySubscribers, except
// recipients present in overrideRecipients receive overrideDetails instead of
// details (used when a specifically @mentioned member muted mentions so they
// still receive new_comment without dropping squad_handoff tagging for other
// quiet-mode subscribers, MUL-11687).
func notifySubscribersWithDetailsOverride(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	issueID string,
	issueStatus string,
	workspaceID string,
	e events.Event,
	exclude map[string]bool,
	notifType string,
	severity string,
	title string,
	body string,
	details []byte,
	overrideRecipients map[string]bool,
	overrideDetails []byte,
) {
	notified := notifyIssueAndParentSubscribers(ctx, queries, bus, issueID, issueStatus,
		workspaceID, e, exclude, notifType, severity, title, body, details, overrideRecipients, overrideDetails)

	// Project watchers hear about every issue in the project, after the
	// issue-level fanout so nobody receives the same event twice.
	projectExclude := make(map[string]bool, len(exclude)+len(notified))
	for id := range exclude {
		projectExclude[id] = true
	}
	for id := range notified {
		projectExclude[id] = true
	}
	notifyProjectSubscribersWithDetailsOverride(ctx, queries, bus, issueID, issueStatus, workspaceID, e,
		projectExclude, notifType, severity, title, body, details, overrideRecipients, overrideDetails)
}

// notifyIssueAndParentSubscribers is the issue-level half of notifySubscribers:
// the issue's own subscribers, then — for bubbling types — its parent's.
// Returns every member it notified.
func notifyIssueAndParentSubscribers(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	issueID string,
	issueStatus string,
	workspaceID string,
	e events.Event,
	exclude map[string]bool,
	notifType string,
	severity string,
	title string,
	body string,
	details []byte,
	overrideRecipients map[string]bool,
	overrideDetails []byte,
) map[string]bool {
	notified, tierSuppressed := notifyIssueSubscribers(ctx, queries, bus,
		issueID, issueID, issueStatus, workspaceID, e, exclude,
		notifType, severity, title, body, details, overrideRecipients, overrideDetails)

	// Only a small allowlist of event types bubbles to parent subscribers.
	if !parentBubbleNotifTypes[notifType] {
		return notified
	}

	// Also notify parent issue subscribers if this is a sub-issue.
	issue, err := queries.GetIssue(ctx, parseUUID(issueID))
	if err != nil {
		slog.Error("failed to get issue for parent notification",
			"issue_id", issueID, "error", err)
		return notified
	}
	if !issue.ParentIssueID.Valid {
		return notified
	}

	// Merge already-notified IDs into exclude set for parent subscribers.
	parentExclude := make(map[string]bool, len(exclude)+len(notified)+len(tierSuppressed))
	for id := range exclude {
		parentExclude[id] = true
	}
	for id := range notified {
		parentExclude[id] = true
	}
	// Recipients the delegated tier just filtered out for THIS child must not
	// get the same event smuggled back in through the parent's subscriber list.
	// The common shape is exactly that: the human directly created the parent
	// (reason='creator', full delivery) while their agent filed the children
	// (reason='delegated', reduced). Without this the tier suppresses nothing
	// in the one case it exists for — an agent-built tree under a parent the
	// human is watching (MUL-5483).
	for id := range tierSuppressed {
		parentExclude[id] = true
	}

	// Query subscribers from the parent issue, but the inbox item still
	// points to the sub-issue so the user navigates to the actual change.
	parentID := util.UUIDToString(issue.ParentIssueID)
	parentNotified, _ := notifyIssueSubscribers(ctx, queries, bus,
		parentID, issueID, issueStatus, workspaceID, e, parentExclude,
		notifType, severity, title, body, details, overrideRecipients, overrideDetails)
	for id := range parentNotified {
		notified[id] = true
	}
	return notified
}

// notifyProjectSubscribers delivers an issue event to the members watching the
// issue's project. A project subscription is an explicit request to hear about
// every issue in it, so the delegated delivery tier does not narrow it; the
// actor, the exclude set, muted preference groups and per-issue opt-outs
// (ListProjectSubscribersForIssue) still apply.
func notifyProjectSubscribers(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	issueID string,
	issueStatus string,
	workspaceID string,
	e events.Event,
	exclude map[string]bool,
	notifType string,
	severity string,
	title string,
	body string,
	details []byte,
) {
	notifyProjectSubscribersWithDetailsOverride(ctx, queries, bus, issueID, issueStatus, workspaceID, e,
		exclude, notifType, severity, title, body, details, nil, nil)
}

func notifyProjectSubscribersWithDetailsOverride(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	issueID string,
	issueStatus string,
	workspaceID string,
	e events.Event,
	exclude map[string]bool,
	notifType string,
	severity string,
	title string,
	body string,
	details []byte,
	overrideRecipients map[string]bool,
	overrideDetails []byte,
) {
	subscribers, err := queries.ListProjectSubscribersForIssue(ctx, parseUUID(issueID))
	if err != nil {
		slog.Error("failed to list project subscribers for notification",
			"issue_id", issueID, "error", err)
		return
	}
	if len(subscribers) == 0 {
		return
	}

	recipients := make([]string, 0, len(subscribers))
	for _, sub := range subscribers {
		subID := util.UUIDToString(sub.UserID)
		if subID == e.ActorID || exclude[subID] {
			continue
		}
		recipients = append(recipients, subID)
	}
	userPrefs := loadUserPrefs(ctx, queries, workspaceID, recipients)

	for _, subID := range recipients {
		rowDetails := details
		if overrideRecipients[subID] && len(overrideDetails) > 0 {
			rowDetails = overrideDetails
		}
		createMemberInboxItem(ctx, queries, bus, subID, workspaceID, e, issueID, issueStatus,
			notifType, severity, title, body, rowDetails, userPrefs)
	}
}

// createMemberInboxItem delivers one member inbox row. Reports whether a row
// was actually inserted.
func createMemberInboxItem(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	recipientID string,
	workspaceID string,
	e events.Event,
	issueID string,
	issueStatus string,
	notifType string,
	severity string,
	title string,
	body string,
	details []byte,
	prefs inbox.Preferences,
) bool {
	_, inserted, err := inbox.Deliver(ctx, queries, bus, issueNotification(e, "member", recipientID,
		workspaceID, issueID, issueStatus, notifType, severity, title, body, details, prefs))
	if err != nil {
		slog.Error("member notification creation failed",
			"recipient_id", recipientID, "type", notifType, "error", err)
		return false
	}
	return inserted
}

// notifyIssueSubscribers sends inbox notifications to subscribers of
// subscriberIssueID, but creates inbox items pointing to targetIssueID.
// This allows querying subscribers from a parent issue while the notification
// links to the sub-issue where the change actually occurred.
//
// Returns two sets of member IDs: those that were notified, and those the
// delegated delivery tier deliberately filtered out. The caller propagates the
// second set into the parent bubble so a suppressed event cannot be
// re-delivered through an ancestor subscription (see notifySubscribers).
func notifyIssueSubscribers(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	subscriberIssueID string,
	targetIssueID string,
	issueStatus string,
	workspaceID string,
	e events.Event,
	exclude map[string]bool,
	notifType string,
	severity string,
	title string,
	body string,
	details []byte,
	overrideRecipients map[string]bool,
	overrideDetails []byte,
) (map[string]bool, map[string]bool) {
	notified := map[string]bool{}
	tierSuppressed := map[string]bool{}

	// Resolve the handoff question once for the whole subscriber list, rather
	// than per row. A built-in key answers without a query, so the common path
	// still performs no I/O. (MUL-7379)
	//
	// FAIL OPEN. A catalog read can only fail for a CUSTOM status, and the two
	// outcomes are not symmetric: a spare inbox row costs one dismissal, while
	// a dropped one silently strands the issue on a status whose whole purpose
	// is to be waited on, with no other signal to the delegated subscriber.
	statusIsHandoff, err := issueStatusIsHandoff(ctx, queries, parseUUID(workspaceID), issueStatus)
	if err != nil {
		slog.Warn("resolve issue status handoff for delegated delivery; delivering",
			"issue_id", subscriberIssueID, "status", issueStatus, "error", err)
		statusIsHandoff = true
	}

	subs, err := queries.ListIssueSubscribers(ctx, parseUUID(subscriberIssueID))
	if err != nil {
		slog.Error("failed to list subscribers for notification",
			"issue_id", subscriberIssueID, "error", err)
		return notified, tierSuppressed
	}

	// Batch-load notification preferences for all member subscribers.
	var memberIDs []string
	for _, sub := range subs {
		if sub.UserType == "member" {
			memberIDs = append(memberIDs, util.UUIDToString(sub.UserID))
		}
	}
	userPrefs := loadUserPrefs(ctx, queries, workspaceID, memberIDs)
	bystander := &bystanderTier{
		ctx: ctx, queries: queries, workspaceID: workspaceID,
		issueID: subscriberIssueID, details: details,
	}

	for _, sub := range subs {
		// Only notify member-type subscribers (not agents)
		if sub.UserType != "member" {
			continue
		}

		subID := util.UUIDToString(sub.UserID)

		// Skip the actor
		if subID == e.ActorID {
			continue
		}

		// Skip any extra excluded IDs
		if exclude[subID] {
			continue
		}

		// ListIssueSubscribers reports this same tier, so the issue page
		// shows what the fanout actually delivers.
		delivery := inbox.SubscriptionDelivery(sub.Reason, userPrefs[subID],
			func() bool { return bystander.isSomeoneElses(subID) })
		switch delivery {
		case inbox.DeliveryDelegated:
			if !deliverDelegated(notifType, statusIsHandoff) {
				tierSuppressed[subID] = true
				continue
			}
		case inbox.DeliveryKeyUpdates:
			// Not added to tierSuppressed: the parent bubble judges the
			// parent's own subscription, and the parent may well be this
			// member's issue.
			//
			// A squad issue has no single human owner, so its creator falls
			// into DeliveryKeyUpdates under default others_issues=key_updates.
			// Never drop the settled final report or an unrecovered failure
			// for the person who filed that squad issue (MUL-10815).
			creatorSquadDeliverable := sub.Reason == "creator" &&
				bystander.isSquadIssue() &&
				(isSquadResult(details) || notifType == "task_failed")
			if !creatorSquadDeliverable && !bystander.deliver(subID, notifType, statusIsHandoff) {
				continue
			}
		}

		rowDetails := details
		if overrideRecipients[subID] && len(overrideDetails) > 0 {
			rowDetails = overrideDetails
		}
		if createMemberInboxItem(ctx, queries, bus, subID, workspaceID, e, targetIssueID, issueStatus,
			notifType, severity, title, body, rowDetails, userPrefs) {
			notified[subID] = true
		}
	}

	return notified, tierSuppressed
}

// notifyDirect delivers an inbox item to a specific recipient. Skips if the
// recipient is the actor.
func notifyDirect(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	recipientType string,
	recipientID string,
	workspaceID string,
	e events.Event,
	issueID string,
	issueStatus string,
	notifType string,
	severity string,
	title string,
	body string,
	details []byte,
) {
	// Skip if recipient is the actor
	if recipientID == e.ActorID {
		return
	}

	if _, _, err := inbox.Deliver(ctx, queries, bus, issueNotification(e, recipientType, recipientID,
		workspaceID, issueID, issueStatus, notifType, severity, title, body, details, nil)); err != nil {
		slog.Error("direct notification creation failed",
			"issue_id", issueID, "recipient_id", recipientID, "type", notifType, "error", err)
	}
}

// notifyDelegatedIssueCreated tells the human behind an agent-created issue
// that it exists. The delegated tier otherwise stays silent until a handoff
// status, which left a new top-level issue findable only from the comment of
// the run that filed it (MUL-9314). It reads the delegated subscription the
// subscriber listener wrote for this same event, and adds each recipient to
// skip so the project fanout that follows does not notify them twice.
//
// A sub-issue under a parent the human already watches stays quiet: the parent
// leads there, and an agent splitting work into many children is the noise
// the delegated tier exists to suppress (MUL-5483).
func notifyDelegatedIssueCreated(
	ctx context.Context,
	queries *db.Queries,
	bus *events.Bus,
	issue handler.IssueResponse,
	e events.Event,
	skip map[string]bool,
) {
	if issue.CreatorType != "agent" {
		return
	}
	subs, err := queries.ListIssueSubscribers(ctx, parseUUID(issue.ID))
	if err != nil {
		slog.Error("delegated issue_created: list subscribers failed", "issue_id", issue.ID, "error", err)
		return
	}
	for _, sub := range subs {
		subID := util.UUIDToString(sub.UserID)
		if sub.UserType != "member" || sub.Reason != "delegated" || skip[subID] {
			continue
		}
		if issue.ParentIssueID != nil {
			watchingParent, err := queries.IsIssueSubscriber(ctx, db.IsIssueSubscriberParams{
				IssueID:  parseUUID(*issue.ParentIssueID),
				UserType: "member",
				UserID:   sub.UserID,
			})
			if err != nil {
				slog.Error("delegated issue_created: parent subscription check failed",
					"issue_id", issue.ID, "error", err)
				continue
			}
			if watchingParent {
				continue
			}
		}
		skip[subID] = true
		notifyDirect(ctx, queries, bus, "member", subID, issue.WorkspaceID, e, issue.ID, issue.Status,
			"issue_created", "info", issue.Title, "", emptyDetails)
	}
}

// notifyMentionedMembers creates inbox items for each @mentioned member,
// excluding the actor and any IDs in the skip set. When an @all mention is
// present, all workspace members are notified (excluding agents). An @squad
// mention only triggers the squad leader (handled by the comment-trigger
// path); it does not notify the squad's human members. Returns the members
// that received a row.
func notifyMentionedMembers(
	bus *events.Bus,
	queries *db.Queries,
	e events.Event,
	mentions []mention,
	issueID string,
	issueTitle string,
	issueStatus string,
	title string,
	body string,
	skip map[string]bool,
	details []byte,
) map[string]bool {
	notified := map[string]bool{}
	// Collect the set of member IDs to notify, each with how the mention
	// reached them. Naming someone outranks reaching them through @all.
	recipientIDs := map[string]bool{}
	via := map[string]string{}
	reach := func(id, how string) {
		recipientIDs[id] = true
		if via[id] == inbox.MentionViaMember {
			return
		}
		via[id] = how
	}

	hasAll := false
	for _, m := range mentions {
		if m.Type == "all" {
			hasAll = true
			continue
		}
		if m.Type == "member" {
			if _, err := util.ParseUUID(m.ID); err != nil {
				continue
			}
			reach(m.ID, inbox.MentionViaMember)
		}
	}

	// If @all is present, expand to all workspace members.
	if hasAll {
		members, err := queries.ListMembers(context.Background(), parseUUID(e.WorkspaceID))
		if err != nil {
			slog.Error("failed to list members for @all mention", "workspace_id", e.WorkspaceID, "error", err)
		} else {
			for _, m := range members {
				reach(util.UUIDToString(m.UserID), inbox.MentionViaAll)
			}
		}
	}

	// Batch-load notification preferences for all mention recipients.
	var mentionUserIDs []string
	for id := range recipientIDs {
		if id != e.ActorID && !skip[id] {
			mentionUserIDs = append(mentionUserIDs, id)
		}
	}
	mentionPrefs := loadUserPrefs(context.Background(), queries, e.WorkspaceID, mentionUserIDs)

	for id := range recipientIDs {
		if id == e.ActorID || skip[id] {
			continue
		}
		_, inserted, err := inbox.Deliver(context.Background(), queries, bus, issueNotification(e, "member", id,
			e.WorkspaceID, issueID, issueStatus, "mentioned", "info", title, body,
			withDetail(details, "mention_via", via[id]), mentionPrefs))
		if err != nil {
			slog.Error("mention inbox creation failed", "mentioned_id", id, "error", err)
			continue
		}
		if inserted {
			notified[id] = true
		}
	}
	return notified
}

// registerNotificationListeners wires up event bus listeners that create inbox
// notifications using the subscriber table.
//
// NOTE: uses context.Background() because the event bus dispatches synchronously
// within the HTTP request goroutine. Adding per-handler timeouts is a bus-level
// concern — see events.Bus for future improvements.
func registerNotificationListeners(bus *events.Bus, pool *pgxpool.Pool) {
	ctx := context.Background()
	queries := db.New(pool)

	// issue:created — Direct notification to assignee if assignee != actor
	bus.Subscribe(protocol.EventIssueCreated, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		// Issues created via handler use IssueResponse; autopilot-created issues
		// use map[string]any (see service/autopilot.go → IssueToMap).
		issue, ok := extractIssueFields(payload["issue"])
		if !ok {
			return
		}
		if issue.WorkspaceID == "" {
			issue.WorkspaceID = e.WorkspaceID
		}

		// Track who already got notified to avoid duplicates
		skip := map[string]bool{e.ActorID: true}

		// Direct notification to assignees that own an inbox.
		if issue.AssigneeType != nil && issue.AssigneeID != nil && isAssignmentRecipientType(*issue.AssigneeType) {
			skip[*issue.AssigneeID] = true
			notifyDirect(ctx, queries, bus,
				*issue.AssigneeType, *issue.AssigneeID,
				issue.WorkspaceID, e, issue.ID, issue.Status,
				"issue_assigned", "action_required",
				issue.Title,
				"",
				emptyDetails,
			)
		}

		// Notify @mentions in description
		if issue.Description != nil && *issue.Description != "" {
			mentions := parseMentions(*issue.Description)
			notifyMentionedMembers(bus, queries, e, mentions, issue.ID, issue.Title, issue.Status,
				issue.Title, "", skip, emptyDetails)
		}

		notifyDelegatedIssueCreated(ctx, queries, bus, issue, e, skip)

		// Members watching the project hear about every new issue in it.
		if issue.ProjectID != nil {
			notifyProjectSubscribers(ctx, queries, bus, issue.ID, issue.Status, issue.WorkspaceID, e,
				skip, "issue_created", "info",
				issue.Title, "",
				emptyDetails)
		}
	})

	// issue:updated — handle assignee changes, status changes, priority, due date
	bus.Subscribe(protocol.EventIssueUpdated, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		issue, ok := payload["issue"].(handler.IssueResponse)
		if !ok {
			return
		}
		assigneeChanged, _ := payload["assignee_changed"].(bool)
		statusChanged, _ := payload["status_changed"].(bool)
		descriptionChanged, _ := payload["description_changed"].(bool)
		prevAssigneeType, _ := payload["prev_assignee_type"].(*string)
		prevAssigneeID, _ := payload["prev_assignee_id"].(*string)
		archiveActions := issueFieldActions(payload)

		if assigneeChanged {
			// Build structured details for assignee change.
			//
			// map[string]string, not map[string]any: every client parses inbox
			// `details` as a string->string map, and because the inbox endpoint
			// returns an ARRAY, one non-string value fails the whole parse and
			// blanks the entire list rather than one row. `any` let that be a
			// convention a reviewer had to notice; the concrete type makes it a
			// compile error. This is the only details map in this file that was
			// not already string-typed.
			detailsMap := map[string]string{}
			if prevAssigneeType != nil {
				detailsMap["prev_assignee_type"] = *prevAssigneeType
			}
			if prevAssigneeID != nil {
				detailsMap["prev_assignee_id"] = *prevAssigneeID
			}
			if issue.AssigneeType != nil {
				detailsMap["new_assignee_type"] = *issue.AssigneeType
			}
			if issue.AssigneeID != nil {
				detailsMap["new_assignee_id"] = *issue.AssigneeID
			}
			assigneeDetails, _ := json.Marshal(detailsMap)

			// Direct: notify new assignee about assignment when it owns an inbox.
			if issue.AssigneeType != nil && issue.AssigneeID != nil && isAssignmentRecipientType(*issue.AssigneeType) {
				notifyDirect(ctx, queries, bus,
					*issue.AssigneeType, *issue.AssigneeID,
					e.WorkspaceID, e, issue.ID, issue.Status,
					"issue_assigned", "action_required",
					issue.Title,
					"",
					assigneeDetails,
				)
			}

			// Direct: notify only a previous member assignee about unassignment.
			// This is intentionally narrower than isAssignmentRecipientType: agents
			// do not receive unassigned notifications.
			if prevAssigneeType != nil && prevAssigneeID != nil && *prevAssigneeType == "member" {
				notifyDirect(ctx, queries, bus,
					"member", *prevAssigneeID,
					e.WorkspaceID, e, issue.ID, issue.Status,
					"unassigned", "info",
					issue.Title,
					"",
					assigneeDetails,
				)
			}

			// Subscriber: notify remaining subscribers about assignee change,
			// excluding actor, old assignee, and new assignee
			exclude := map[string]bool{}
			if prevAssigneeID != nil {
				exclude[*prevAssigneeID] = true
			}
			if issue.AssigneeID != nil {
				exclude[*issue.AssigneeID] = true
			}
			notifySubscribers(ctx, queries, bus, issue.ID, issue.Status, e.WorkspaceID, e,
				exclude, "assignee_changed", "info",
				issue.Title, "",
				assigneeDetails)
		}

		if statusChanged {
			prevStatus, _ := payload["prev_status"].(string)
			statusDetails, _ := json.Marshal(map[string]string{
				"from": prevStatus,
				"to":   issue.Status,
			})
			notifySubscribers(ctx, queries, bus, issue.ID, issue.Status, e.WorkspaceID, e,
				nil, "status_changed", "info",
				issue.Title, "",
				statusDetails)

			// When the issue progresses past the failure, retire any stale
			// task_failed inbox rows so the inbox reflects the current state of
			// the work, not its history. The activity log keeps the full
			// failure history for audit.
			//
			// Same handoff predicate as the delegated tier, minus Blocked:
			// blocked hands the issue to a human, but it hands over work that
			// is still stuck, so the past failures remain worth triaging.
			// Blocked is excluded by its exact key — a custom started status is
			// a review gate, not a stall. (MUL-7379)
			//
			// FAIL CLOSED here, unlike delivery: hiding a failure notice on a
			// guess is worse than leaving a stale one the user can dismiss.
			handoff, handoffErr := issueStatusIsHandoff(ctx, queries, parseUUID(e.WorkspaceID), issue.Status)
			switch {
			case handoffErr != nil:
				slog.Warn("resolve issue status handoff for task_failed dismissal; keeping rows",
					"issue_id", issue.ID, "status", issue.Status, "error", handoffErr)
			case handoff && issue.Status != issuestatus.Blocked:
				archiveStaleTaskFailedInbox(ctx, queries, bus, e.WorkspaceID, issue.ID)
			}

			// Archived at the end of this listener, after the status_changed
			// rows above, so "moved to Done" leaves the actor's inbox together
			// with the rest of the issue's notifications.
			category, categoryErr := issuestatus.CategoryWithError(ctx, queries, parseUUID(e.WorkspaceID), issue.Status)
			switch {
			case categoryErr != nil:
				slog.Warn("resolve issue status category for actor issue inbox archive; keeping rows",
					"issue_id", issue.ID, "status", issue.Status, "error", categoryErr)
			case category == issuestatus.CategoryDone, category == issuestatus.CategoryClosed:
				archiveActions = append(archiveActions, inbox.AutoArchiveCompletedPref)
			case category == issuestatus.CategoryStarted:
				archiveActions = append(archiveActions, inbox.AutoArchiveStatusPref)
			}
		}

		if priorityChanged, _ := payload["priority_changed"].(bool); priorityChanged {
			prevPriority, _ := payload["prev_priority"].(string)
			priorityDetails, _ := json.Marshal(map[string]string{
				"from": prevPriority,
				"to":   issue.Priority,
			})
			notifySubscribers(ctx, queries, bus, issue.ID, issue.Status, e.WorkspaceID, e,
				nil, "priority_changed", "info",
				issue.Title, "",
				priorityDetails)
		}

		if startDateChanged, _ := payload["start_date_changed"].(bool); startDateChanged {
			prevStartDateStr := ""
			if prevStartDate, ok := payload["prev_start_date"].(*string); ok && prevStartDate != nil {
				prevStartDateStr = *prevStartDate
			}
			newStartDateStr := ""
			if issue.StartDate != nil {
				newStartDateStr = *issue.StartDate
			}
			startDateDetails, _ := json.Marshal(map[string]string{
				"from": prevStartDateStr,
				"to":   newStartDateStr,
			})
			notifySubscribers(ctx, queries, bus, issue.ID, issue.Status, e.WorkspaceID, e,
				nil, "start_date_changed", "info",
				issue.Title, "",
				startDateDetails)
		}

		if dueDateChanged, _ := payload["due_date_changed"].(bool); dueDateChanged {
			prevDueDateStr := ""
			if prevDueDate, ok := payload["prev_due_date"].(*string); ok && prevDueDate != nil {
				prevDueDateStr = *prevDueDate
			}
			newDueDateStr := ""
			if issue.DueDate != nil {
				newDueDateStr = *issue.DueDate
			}
			dueDateDetails, _ := json.Marshal(map[string]string{
				"from": prevDueDateStr,
				"to":   newDueDateStr,
			})
			notifySubscribers(ctx, queries, bus, issue.ID, issue.Status, e.WorkspaceID, e,
				nil, "due_date_changed", "info",
				issue.Title, "",
				dueDateDetails)
		}

		// Notify NEW @mentions in description
		if descriptionChanged && issue.Description != nil {
			newMentions := parseMentions(*issue.Description)
			if len(newMentions) > 0 {
				prevMentioned := previousDescriptionMentions(payload)
				var added []mention
				for _, m := range newMentions {
					if !prevMentioned[m.Type+":"+m.ID] {
						added = append(added, m)
					}
				}
				skip := map[string]bool{e.ActorID: true}
				if editors, ok := payload["description_live_editors"].([]handler.DocContributor); ok {
					for _, editor := range editors {
						skip[editor.ID] = true
					}
				}
				notifyMentionedMembers(bus, queries, e, added, issue.ID, issue.Title, issue.Status,
					issue.Title, "", skip, emptyDetails)
			}
		}

		inbox.ArchiveActorIssueInbox(ctx, queries, bus, e.WorkspaceID, issue.ID, e.ActorType, e.ActorID, archiveActions...)
	})

	bus.Subscribe(protocol.EventIssueLabelsChanged, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		issueID, _ := payload["issue_id"].(string)
		inbox.ArchiveActorIssueInbox(ctx, queries, bus, e.WorkspaceID, issueID, e.ActorType, e.ActorID, inbox.AutoArchiveLabelsPref)
	})

	// comment:created — notify all subscribers except the commenter
	bus.Subscribe(protocol.EventCommentCreated, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}

		// The comment payload can come as handler.CommentResponse from the
		// HTTP handler, or as map[string]any from the agent comment path in
		// task.go. Handle both.
		var issueID, commentID, commentContent, authorType, authorID, commentType, sourceTaskID string
		var parentID, answeredQuestionID string
		var isQuestion bool
		switch c := payload["comment"].(type) {
		case handler.CommentResponse:
			issueID = c.IssueID
			commentID = c.ID
			commentContent = c.Content
			authorType = c.AuthorType
			authorID = c.AuthorID
			commentType = c.Type
			if c.SourceTaskID != nil {
				sourceTaskID = *c.SourceTaskID
			}
			if c.ParentID != nil {
				parentID = *c.ParentID
			}
			// Questions and answers are only written through the HTTP
			// handler, so only this payload shape carries them.
			isQuestion = len(c.Question) > 0
			if len(c.QuestionAnswer) > 0 && c.ParentID != nil {
				answeredQuestionID = *c.ParentID
			}
		case map[string]any:
			issueID, _ = c["issue_id"].(string)
			commentID, _ = c["id"].(string)
			commentContent, _ = c["content"].(string)
			authorType, _ = c["author_type"].(string)
			authorID, _ = c["author_id"].(string)
			commentType, _ = c["type"].(string)
			switch st := c["source_task_id"].(type) {
			case string:
				sourceTaskID = st
			case *string:
				if st != nil {
					sourceTaskID = *st
				}
			}
		default:
			return
		}

		// Platform-authored system comments (MUL-2538 child-done parent
		// notify) and system-typed diagnostic comments (FailTask's redacted
		// error summary, which pairs with EventTaskFailed) must NOT create
		// new_comment inbox rows or parse mentions from their body.
		// Skip the listener entirely; the WS broadcast still delivers the
		// comment to the issue timeline.
		if authorType == "system" || commentType == "system" {
			return
		}

		// When an agent comment payload omits source_task_id, read it from the
		// stored row so turn-settlement eligibility matches DB truth.
		if authorType == "agent" && sourceTaskID == "" && commentID != "" {
			if cRow, err := queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
				ID:          parseUUID(commentID),
				WorkspaceID: parseUUID(e.WorkspaceID),
			}); err == nil && cRow.SourceTaskID.Valid {
				sourceTaskID = util.UUIDToString(cRow.SourceTaskID)
			}
		}

		issueTitle, _ := payload["issue_title"].(string)
		issueStatus, _ := payload["issue_status"].(string)

		commentDetails := emptyDetails
		if commentID != "" {
			commentDetails, _ = json.Marshal(map[string]string{
				"comment_id": commentID,
			})
		}

		// Mentions first: a member who gets a `mentioned` row for this comment
		// does not also get its `new_comment`, so one comment is one
		// notification. A member who muted mentions still gets the comment.
		mentions := parseMentions(commentContent)
		mentioned := map[string]bool{}
		if len(mentions) > 0 {
			skip := map[string]bool{e.ActorID: true}
			mentioned = notifyMentionedMembers(bus, queries, e, mentions, issueID, issueTitle, issueStatus,
				issueTitle, commentContent, skip, commentDetails)
		}

		// An agent question (MUL-7067) goes to the one person it is for as an
		// action item, like a mention: that person gets agent_question instead
		// of new_comment. Keeping recipient identification separate from
		// delivery success ensures a departed/ineligible recipient does not
		// spill new_comment to quiet bystanders (MUL-11687). An answer retires
		// that item.
		var questionRecipient string
		if isQuestion && authorType == "agent" {
			recipient, delivered := deliverAgentQuestion(ctx, queries, bus, e, issueID, issueTitle, issueStatus,
				commentContent, commentDetails, parentID, sourceTaskID)
			questionRecipient = recipient
			if delivered {
				mentioned[recipient] = true
			}
		}
		if answeredQuestionID != "" {
			archiveAnsweredQuestionInbox(ctx, queries, bus, e.WorkspaceID, issueID, answeredQuestionID)
		}

		// Turn-Boundary delivery (MUL-10815, MUL-11687):
		//   - Agent comments outside any task (source_task_id IS NULL) deliver
		//     immediately because no task completion will ever settle them.
		//   - Task-authored agent comments with @all cross the human boundary
		//     globally.
		//   - Task-authored agent comments with directed @member or an
		//     addressed agent_question cross the human boundary ONLY for the
		//     named recipient(s); other quiet-mode subscribers stay silent
		//     (verbose squad_handoffs="all" subscribers still see them live).
		//     Explicitly @mentioned members who muted mentions still receive
		//     new_comment via bypassHandoff.
		//   - Task-authored explicit @agent/@squad handoffs are never human
		//     final deliverables; they stay tagged squad_handoff and clear any
		//     superseded pending comment in the same turn.
		//   - Task-authored agent reports without explicit mentions stay tagged
		//     squad_handoff live and are held on issue_notify_cursor for
		//     one-shot settlement when autonomous work finishes cleanly.
		newCommentDetails := commentDetails
		var bypassHandoff map[string]bool
		if authorType == "agent" {
			allMention := hasAllMention(mentions)
			targeted := targetedMemberIDs(mentions, e.ActorID)
			agentHandoff := hasAgentMention(mentions)
			directedQuestion := isQuestion && questionRecipient != ""

			switch {
			case sourceTaskID == "":
				if allMention || len(targeted) > 0 || isQuestion {
					updateCursorForBoundaryComment(ctx, pool, queries, e.WorkspaceID, issueID, commentID, "", allMention, !agentHandoff)
				}
			case allMention:
				updateCursorForBoundaryComment(ctx, pool, queries, e.WorkspaceID, issueID, commentID, sourceTaskID, true, !agentHandoff)
			case len(targeted) > 0 || directedQuestion:
				newCommentDetails = withDetail(commentDetails, inbox.SquadHandoffDetail, "true")
				for id := range targeted {
					if !mentioned[id] {
						if bypassHandoff == nil {
							bypassHandoff = map[string]bool{}
						}
						bypassHandoff[id] = true
					}
				}
				updateCursorForBoundaryComment(ctx, pool, queries, e.WorkspaceID, issueID, commentID, sourceTaskID, false, !agentHandoff)
			case isQuestion:
				updateCursorForBoundaryComment(ctx, pool, queries, e.WorkspaceID, issueID, commentID, sourceTaskID, false, !agentHandoff)
			case agentHandoff:
				newCommentDetails = withDetail(commentDetails, inbox.SquadHandoffDetail, "true")
				updateCursorForBoundaryComment(ctx, pool, queries, e.WorkspaceID, issueID, commentID, sourceTaskID, false, false)
			default:
				newCommentDetails = withDetail(commentDetails, inbox.SquadHandoffDetail, "true")
				if commentID != "" {
					recordPendingAgentComment(ctx, pool, queries, e.WorkspaceID, issueID, commentID)
				}
			}
		}

		notifySubscribersWithDetailsOverride(ctx, queries, bus, issueID, issueStatus, e.WorkspaceID, e,
			mentioned, "new_comment", "info",
			issueTitle, commentContent,
			newCommentDetails, bypassHandoff, commentDetails)

		// Auto-subscribe @mentioned members AFTER dispatching notifications for
		// this comment so existing subscriptions (issue, delegated, project)
		// receive this comment's new_comment normally while newly mentioned
		// members who muted mentions start following from subsequent comments.
		if authorID == "" {
			authorID = e.ActorID
		}
		subscribeCommentMentionedMembers(bus, queries, e.WorkspaceID, issueID, authorID, mentions)

		// A quick action posts its prompt as the member's own comment, so
		// running one counts the same as replying.
		if authorType == "member" {
			inbox.ArchiveActorIssueInbox(ctx, queries, bus, e.WorkspaceID, issueID, e.ActorType, e.ActorID, inbox.AutoArchiveCommentPref)
		}
	})

	// issue_reaction:added — notify the issue creator
	bus.Subscribe(protocol.EventIssueReactionAdded, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}

		reaction, ok := payload["reaction"].(handler.IssueReactionResponse)
		if !ok {
			return
		}

		creatorType, _ := payload["creator_type"].(string)
		creatorID, _ := payload["creator_id"].(string)
		issueID, _ := payload["issue_id"].(string)
		issueTitle, _ := payload["issue_title"].(string)
		issueStatus, _ := payload["issue_status"].(string)

		if creatorType == "" || creatorID == "" {
			return
		}

		details, _ := json.Marshal(map[string]string{
			"emoji": reaction.Emoji,
		})

		notifyDirect(ctx, queries, bus,
			creatorType, creatorID,
			e.WorkspaceID, e, issueID, issueStatus,
			"reaction_added", "info",
			issueTitle, "",
			details,
		)
	})

	// reaction:added — notify the comment author
	bus.Subscribe(protocol.EventReactionAdded, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}

		reaction, ok := payload["reaction"].(handler.ReactionResponse)
		if !ok {
			return
		}

		commentAuthorType, _ := payload["comment_author_type"].(string)
		commentAuthorID, _ := payload["comment_author_id"].(string)
		commentID, _ := payload["comment_id"].(string)
		issueID, _ := payload["issue_id"].(string)
		issueTitle, _ := payload["issue_title"].(string)
		issueStatus, _ := payload["issue_status"].(string)

		if commentAuthorType == "" || commentAuthorID == "" {
			return
		}

		detailsMap := map[string]string{
			"emoji": reaction.Emoji,
		}
		if commentID != "" {
			detailsMap["comment_id"] = commentID
		}
		details, _ := json.Marshal(detailsMap)

		notifyDirect(ctx, queries, bus,
			commentAuthorType, commentAuthorID,
			e.WorkspaceID, e, issueID, issueStatus,
			"reaction_added", "info",
			issueTitle, "",
			details,
		)
	})

	// task:completed — settle the issue's agent turn once no autonomous work
	// remains in flight (MUL-10815).
	bus.Subscribe(protocol.EventTaskCompleted, func(e events.Event) {
		settleCompletedTask(ctx, pool, queries, bus, e)
	})

	// task:failed — notify subscribers except the agent.
	// Intermediate failures with an automatic retry pending are skipped;
	// delegated worker failures already handed to a coordinator/squad leader
	// for automatic recovery are marked as handoffs (silent by default until
	// recovery exhausts or the coordinator escalates).
	bus.Subscribe(protocol.EventTaskFailed, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		if retryPending, _ := payload["retry_pending"].(bool); retryPending {
			return
		}
		agentID, _ := payload["agent_id"].(string)
		issueID, _ := payload["issue_id"].(string)
		taskID, _ := payload["task_id"].(string)
		if issueID == "" {
			return
		}

		issue, err := queries.GetIssue(ctx, parseUUID(issueID))
		if err != nil {
			slog.Error("task:failed notification: failed to get issue", "issue_id", issueID, "error", err)
			return
		}

		exclude := map[string]bool{}
		if agentID != "" {
			exclude[agentID] = true
		}

		// The task id lets opening the notification land on the failed run
		// in the issue's timeline.
		details := emptyDetails
		hasRecovery := false
		if taskID != "" {
			detailsMap := map[string]string{"task_id": taskID}
			if taskUUID, parseErr := util.ParseUUID(taskID); parseErr == nil {
				if rec, recErr := queries.TaskHasActiveDelegatedRecovery(ctx, taskUUID); recErr == nil && rec {
					hasRecovery = true
					detailsMap[inbox.SquadHandoffDetail] = "true"
				}
			}
			details, _ = json.Marshal(detailsMap)
		}

		// An unrecovered terminal failure alerts subscribers via task_failed;
		// reconcile the pending cursor for this task's lineage before
		// delivering the alert (in addition to trySettleIssueTurn's
		// lock-internal lineage check) so a concurrent sweep or unrelated
		// parallel completion cannot emit a stale squad_result (MUL-11687).
		if !hasRecovery {
			handleAbortedTaskTurn(ctx, pool, queries, bus, e.WorkspaceID, issueID, taskID, false)
		}

		notifySubscribers(ctx, queries, bus, issueID, issue.Status, e.WorkspaceID,
			events.Event{
				Type:        e.Type,
				WorkspaceID: e.WorkspaceID,
				ActorType:   "agent",
				ActorID:     agentID,
			},
			exclude, "task_failed", "action_required",
			issue.Title, "",
			details)
	})

	// task:cancelled — clear a pending comment if this task belonged to its
	// lineage; preserve (and settle if idle) an unrelated parallel track's
	// pending deliverable (MUL-11687).
	bus.Subscribe(protocol.EventTaskCancelled, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		issueID, _ := payload["issue_id"].(string)
		if issueID == "" {
			return
		}
		taskID, _ := payload["task_id"].(string)
		handleAbortedTaskTurn(ctx, pool, queries, bus, e.WorkspaceID, issueID, taskID, true)
	})
}

// withDetail returns details with one more string field. Details that are not
// a JSON object are returned as they are.
func withDetail(details []byte, key, value string) []byte {
	fields := map[string]any{}
	if len(details) > 0 {
		if err := json.Unmarshal(details, &fields); err != nil || fields == nil {
			return details
		}
	}
	fields[key] = value
	out, err := json.Marshal(fields)
	if err != nil {
		return details
	}
	return out
}
