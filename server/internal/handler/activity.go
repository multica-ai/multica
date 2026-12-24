package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issueproperty"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TimelineEntry represents a single entry in the issue timeline, which can be
// either an activity log record or a comment.
type TimelineEntry struct {
	Type string `json:"type"` // "activity" or "comment"
	ID   string `json:"id"`

	ActorType string `json:"actor_type"`
	ActorID   string `json:"actor_id"`
	CreatedAt string `json:"created_at"`
	// Display-only identity is hydrated from the global user row for member
	// actors. It remains available after the member leaves this workspace;
	// actor_type + actor_id stay the durable attribution keys.
	ActorName      string `json:"actor_name,omitempty"`
	ActorAvatarURL string `json:"actor_avatar_url,omitempty"`

	// Activity-only fields
	Action  *string         `json:"action,omitempty"`
	Details json.RawMessage `json:"details,omitempty"`

	// Comment-only fields
	Content     *string `json:"content,omitempty"`
	ParentID    *string `json:"parent_id,omitempty"`
	UpdatedAt   *string `json:"updated_at,omitempty"`
	Revision    int64   `json:"revision,omitempty"`
	CommentType *string `json:"comment_type,omitempty"`
	// Set only on comments produced by a quick action run. Unforgeable: there
	// is no request field for it on the generic comment endpoint.
	QuickActionID *string `json:"quick_action_id,omitempty"`
	// Agent question card fields (MUL-7067); see CommentResponse.
	Question                json.RawMessage `json:"question,omitempty"`
	QuestionAnswer          json.RawMessage `json:"question_answer,omitempty"`
	QuestionAnsweredAt      *string         `json:"question_answered_at,omitempty"`
	QuestionAnswerCommentID *string         `json:"question_answer_comment_id,omitempty"`
	QuestionDismissed       bool            `json:"question_dismissed,omitempty"`
	// Built-in one-click platform actions attached by an agent run (MUL-11939).
	ReplyActions     json.RawMessage `json:"reply_actions,omitempty"`
	ReplyActionsText *string         `json:"reply_actions_text,omitempty"`
	// Server-stamped external write source (e.g. "mcp") and client label snapshot.
	ActorSource      *string              `json:"actor_source,omitempty"`
	ActorSourceLabel *string              `json:"actor_source_label,omitempty"`
	Reactions        []ReactionResponse   `json:"reactions,omitempty"`
	Attachments    []AttachmentResponse `json:"attachments,omitempty"`
	ResolvedAt     *string              `json:"resolved_at,omitempty"`
	ResolvedByType *string              `json:"resolved_by_type,omitempty"`
	ResolvedByID   *string              `json:"resolved_by_id,omitempty"`
	PinnedAt       *string              `json:"pinned_at,omitempty"`
	PinnedByType   *string              `json:"pinned_by_type,omitempty"`
	PinnedByID     *string              `json:"pinned_by_id,omitempty"`
	SourceTaskID   *string              `json:"source_task_id,omitempty"`
	// Set only on a tombstone: a comment deleted while it still had replies.
	DeletedAt *string `json:"deleted_at,omitempty"`
	// Supplements lists every running turn this comment steered; the single
	// supplement_* fields mirror the first receipt for older clients.
	Supplements             []CommentSupplementResponse `json:"supplements,omitempty"`
	SupplementTaskID        string                      `json:"supplement_task_id,omitempty"`
	SupplementStatus        string                      `json:"supplement_status,omitempty"`
	SupplementFailureReason *string                     `json:"supplement_failure_reason,omitempty"`
	SupplementDeliveredAt   *string                     `json:"supplement_delivered_at,omitempty"`
	// Server-authoritative classification of whether this comment is a
	// carried-forward intermediate agent-to-agent handoff eligible for default
	// timeline folding (MUL-11552). Populated on comment rows; omitted on
	// activity rows.
	HandoffFoldable *bool `json:"handoff_foldable,omitempty"`
}

// timelineHardCap bounds the per-issue timeline payload. Sized as a defensive
// safety net, not a UX page window: see commentHardCap in comment.go for the
// data-shape rationale (#1929). A variable only so the cap tests can shrink it,
// like commentHardCap; nothing outside tests assigns it.
var timelineHardCap = 2000

// timelineProbeLimit reads one row past the cap so "we hit the cap" can be
// distinguished from "the issue happens to have exactly timelineHardCap rows".
// Without the probe row an issue sitting exactly on the boundary would report a
// complete timeline as truncated and pay a needless ancestor-backfill query.
func timelineProbeLimit() int32 { return int32(timelineHardCap) + 1 }

// Truncation is signalled with a response header rather than a body field
// because the unpaginated response is a bare JSON array (TimelineEntriesSchema =
// z.array(TimelineEntrySchema) in packages/core/api/schemas.ts) with nowhere to
// put a flag. The header is additive: existing clients keep validating.
//
// The value names which kinds were truncated ("activity", "comment", or
// "activity,comment") because the two caps are independent — in practice it is
// almost always activity alone.
//
// There is deliberately no companion "window from" header. An earlier revision
// emitted one, but TimestampToString is second-precision RFC3339 while the real
// ordering key is (created_at, id) at full precision, so it could not be used to
// resume a read without skipping or repeating rows inside a shared second. A
// resumable cursor needs to be opaque and carry both halves; that is worth
// designing when there is a consumer, not shipping as a lossy approximation.
//
// Exported so the CORS layer can reference the same identifier
// (corsExposedHeaders in server/cmd/server/router.go). A custom response header
// is invisible to browser JS unless explicitly exposed, so a rename here that
// did not reach the CORS list would silently switch the signal back off.
const HeaderTimelineTruncated = "X-Timeline-Truncated"

// truncatedKinds renders the X-Timeline-Truncated value, "" when nothing was
// truncated.
func truncatedKinds(comments, activities bool) string {
	switch {
	case comments && activities:
		return "activity,comment"
	case comments:
		return "comment"
	case activities:
		return "activity"
	default:
		return ""
	}
}

// takeNewest trims a timelineProbeLimit read down to timelineHardCap and reports
// whether the probe row proved older rows exist. rows must be ascending, so the
// newest timelineHardCap entries are the tail.
func takeNewest[T any](rows []T) ([]T, bool) {
	if len(rows) <= timelineHardCap {
		return rows, false
	}
	return rows[len(rows)-timelineHardCap:], true
}

// timelinePaginatedResponse mirrors the wrapper shape produced by the prior
// cursor-paginated ListTimeline (#2128). It is preserved as a backward-compat
// surface for installed Desktop builds and stale Web bundles between #2128 and
// #1929 that send `?limit=`/`?before=`/`?after=`/`?around=` and parse the
// response with the old TimelinePageSchema (entries + cursors). Cursors are
// always nil and `has_more_after` is always false: the new server returns the
// whole timeline in one shot. `has_more_before` is now truthful — it reports the
// hard-cap clamp — instead of being hardcoded false.
type timelinePaginatedResponse struct {
	Entries       []TimelineEntry `json:"entries"`
	NextCursor    *string         `json:"next_cursor"`
	PrevCursor    *string         `json:"prev_cursor"`
	HasMoreBefore bool            `json:"has_more_before"`
	HasMoreAfter  bool            `json:"has_more_after"`
	TargetIndex   *int            `json:"target_index,omitempty"`
}

// ListTimeline returns the full issue timeline (comments + activities merged).
// Two response shapes coexist for boundary compatibility (#1929):
//
//   - No pagination params → flat ASC `TimelineEntry[]`. Matches the legacy
//     desktop contract (Multica.app ≤ v0.2.25) and the new client.
//   - Any of `limit` / `before` / `after` / `around` present → wrapped object
//     with DESC entries + null cursors + has_more_after=false. Matches what a
//     stale v0.2.26+ build expects when it parses the response with
//     TimelinePageSchema; cursor-walking is now a no-op so the client just
//     sees a single full page.
//
// Both shapes carry the same set of entries — paging and ordering differ.
// Time-based pagination was removed because it split reply threads at page
// boundaries, and at observed data sizes (p99 ~30 comments per issue) the
// cursor machinery was pure overhead.
//
// When the hard cap fires each list is independently reduced to its newest
// entries and X-Timeline-Truncated names which kinds were affected. Comment
// threads cut by the window are completed afterwards within a bounded context
// budget; a thread that cannot be completed is omitted as one unit (MUL-5492).
func (h *Handler) ListTimeline(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	issue, ok := h.loadIssueForUser(w, r, id)
	if !ok {
		return
	}
	ctx := r.Context()

	comments, err := h.Queries.ListCommentsForIssue(ctx, db.ListCommentsForIssueParams{
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
		Limit:       timelineProbeLimit(),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list comments")
		return
	}
	activities, err := h.Queries.ListActivitiesForIssue(ctx, db.ListActivitiesForIssueParams{
		IssueID: issue.ID,
		Limit:   timelineProbeLimit(),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list activities")
		return
	}

	q := r.URL.Query()
	wantWrapped := q.Get("limit") != "" || q.Get("before") != "" ||
		q.Get("after") != "" || q.Get("around") != ""

	// Each list is capped independently and reports its own truncation. The two
	// are deliberately NOT clamped to a shared floor.
	//
	// An earlier revision did clamp them, to guarantee the returned window was a
	// contiguous correctly-interleaved slice with no region holding only one of
	// the two kinds. That traded the wrong way round. Comments are human-paced
	// (p99 ~30, max ever observed ~1.1k) so they essentially never reach the cap,
	// while activity is machine-paced and reaches it routinely — so the shared
	// floor was almost always the ACTIVITY floor cutting away comments that had
	// been fetched successfully and would have rendered fine. It deleted real
	// content to buy a cosmetic property, and on a busy issue with thirty
	// comments it was pure loss.
	//
	// Not clamping costs only activity density in the older part of the range,
	// which is metadata, not content — and it is reported rather than hidden.
	// It also keeps the comment set from being cut at an arbitrary row, which is
	// why completeCommentThreads repairs any affected thread below.
	comments, commentsTruncated := takeNewest(comments)
	activities, activitiesTruncated := takeNewest(activities)

	// Timeline clients derive resolution bars, author lists, and folded counts
	// from the comments in this response. A parent-only repair would therefore
	// make a partial thread look complete. Restore all missing siblings and
	// descendants for affected roots within the shared context budget; if the
	// walk cannot prove a thread complete, omit that thread as one unit.
	if commentsTruncated {
		var err error
		comments, err = completeCommentThreads(ctx, h.Queries, issue.ID, issue.WorkspaceID, comments)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to complete comment threads")
			return
		}
	}

	if kinds := truncatedKinds(commentsTruncated, activitiesTruncated); kinds != "" {
		w.Header().Set(HeaderTimelineTruncated, kinds)
	}

	// Reading this issue does not mean reading every issue its activity names:
	// a duplicate mark points at an issue that may sit in a private project.
	hidden, ok := h.requestHiddenProjects(w, r, uuidToString(issue.WorkspaceID))
	if !ok {
		return
	}
	actions := make([]string, len(activities))
	details := make([][]byte, len(activities))
	for i, a := range activities {
		actions[i], details[i] = a.Action, a.Details
	}
	if err := h.redactHiddenActivityRefs(r, hidden, actions, details); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list activities")
		return
	}
	for i := range activities {
		activities[i].Details = details[i]
	}

	entries := h.mergeTimeline(r, comments, activities, !wantWrapped)
	tasks, err := h.Queries.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		slog.Warn("list timeline: failed to list tasks for handoff classification", "issue_id", uuidToString(issue.ID), "error", err)
	}
	var settledCommentID string
	if cursor, cursorErr := h.Queries.GetIssueNotifyCursor(ctx, issue.ID); cursorErr == nil && cursor.LastSettledCommentID.Valid {
		settledCommentID = uuidToString(cursor.LastSettledCommentID)
	}
	annotateTimelineHandoffFoldable(entries, tasks, settledCommentID)
	// The current-member directory deliberately excludes departed members, but
	// timeline attribution must remain readable after they leave. Hydrate only
	// the member ids already present in this authorised issue response; lookup
	// failure is display-only and must not make the timeline unavailable.
	h.hydrateTimelineMemberActors(ctx, entries)
	h.hydrateTimelineAgentActors(ctx, issue.WorkspaceID, entries)
	if entries == nil {
		entries = []TimelineEntry{}
	}

	if wantWrapped {
		resp := timelinePaginatedResponse{
			Entries:       entries,
			HasMoreBefore: commentsTruncated || activitiesTruncated,
		}
		// `around=<id>`: locate the anchor in the DESC slice so the legacy
		// client can scroll-to-highlight without a follow-up request.
		if anchor := q.Get("around"); anchor != "" {
			for i, e := range entries {
				if e.ID == anchor {
					idx := i
					resp.TargetIndex = &idx
					break
				}
			}
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	writeJSON(w, http.StatusOK, entries)
}

// mergeTimeline merges comments and activities and returns them sorted by
// (created_at, id). When ascending=true, oldest first (the new flat-array
// contract); otherwise newest first (the wrapped legacy contract).
func (h *Handler) mergeTimeline(r *http.Request, comments []db.Comment, activities []db.ActivityLog, ascending bool) []TimelineEntry {
	out := make([]TimelineEntry, 0, len(comments)+len(activities))
	out = append(out, h.commentsToEntries(r, comments)...)
	for _, a := range activities {
		out = append(out, activityToEntry(a))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			if ascending {
				return out[i].CreatedAt < out[j].CreatedAt
			}
			return out[i].CreatedAt > out[j].CreatedAt
		}
		if ascending {
			return out[i].ID < out[j].ID
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// commentsToEntries fetches reactions + attachments for the given comments in
// one batch each and returns enriched TimelineEntry slices preserving order.
func (h *Handler) commentsToEntries(r *http.Request, comments []db.Comment) []TimelineEntry {
	if len(comments) == 0 {
		return nil
	}
	ids := make([]pgtype.UUID, len(comments))
	for i, c := range comments {
		ids[i] = c.ID
	}
	reactions := h.groupReactions(r, ids)
	attachments := h.groupAttachments(r, ids)
	supplements := h.listCommentSupplements(r.Context(), comments[0].WorkspaceID, ids)

	out := make([]TimelineEntry, len(comments))
	for i, c := range comments {
		content := c.Content
		commentType := c.Type
		updatedAt := timestampToString(c.UpdatedAt)
		cid := uuidToString(c.ID)
		out[i] = TimelineEntry{
			Type:           "comment",
			ID:             cid,
			ActorType:      c.AuthorType,
			ActorID:        uuidToString(c.AuthorID),
			Content:        &content,
			CommentType:      &commentType,
			QuickActionID:    uuidToPtr(c.QuickActionID),
			Question:                jsonOrNil(c.Question),
			QuestionAnswer:          jsonOrNil(c.QuestionAnswer),
			QuestionAnsweredAt:      timestampToPtr(c.QuestionAnsweredAt),
			QuestionAnswerCommentID: uuidToPtr(c.QuestionAnswerCommentID),
			QuestionDismissed:       questionDismissed(c),
			ReplyActions:            jsonOrNil(c.ReplyActions),
			ActorSource:      textToPtr(c.ActorSource),
			ActorSourceLabel: textToPtr(c.ActorSourceLabel),
			ParentID:         uuidToPtr(c.ParentID),
			CreatedAt:      timestampToString(c.CreatedAt),
			UpdatedAt:      &updatedAt,
			Revision:       c.Revision,
			Reactions:      reactions[cid],
			Attachments:    attachments[cid],
			ResolvedAt:     timestampToPtr(c.ResolvedAt),
			ResolvedByType: textToPtr(c.ResolvedByType),
			ResolvedByID:   uuidToPtr(c.ResolvedByID),
			PinnedAt:       timestampToPtr(c.PinnedAt),
			PinnedByType:   textToPtr(c.PinnedByType),
			PinnedByID:     uuidToPtr(c.PinnedByID),
			SourceTaskID:   uuidToPtr(c.SourceTaskID),
			DeletedAt:      timestampToPtr(c.DeletedAt),
		}
		if receipts := supplements[cid]; len(receipts) > 0 {
			out[i].Supplements = receipts
			out[i].SupplementTaskID = receipts[0].TaskID
			out[i].SupplementStatus = receipts[0].Status
			out[i].SupplementFailureReason = receipts[0].FailureReason
			out[i].SupplementDeliveredAt = receipts[0].DeliveredAt
		}
	}
	h.decorateTimelineReplyActions(r, uuidToString(comments[0].WorkspaceID), out)
	return out
}

func activityToEntry(a db.ActivityLog) TimelineEntry {
	action := a.Action
	actorType := ""
	if a.ActorType.Valid {
		actorType = a.ActorType.String
	}
	return TimelineEntry{
		Type:      "activity",
		ID:        uuidToString(a.ID),
		ActorType: actorType,
		ActorID:   uuidToString(a.ActorID),
		Action:    &action,
		Details:   a.Details,
		CreatedAt: timestampToString(a.CreatedAt),
	}
}

// hydrateTimelineMemberActors adds display identity for member-authored rows
// without changing the active-member directory's semantics. The ids came from
// comments/activity rows on an issue loadIssueForUser already authorised, so
// this creates no arbitrary user lookup surface. The query is bounded by the
// timeline hard caps and runs once for the whole response, never once per row.
func (h *Handler) hydrateTimelineMemberActors(ctx context.Context, entries []TimelineEntry) {
	seen := make(map[string]struct{})
	ids := make([]pgtype.UUID, 0)
	for i := range entries {
		entry := &entries[i]
		if entry.ActorType != "member" || entry.ActorID == "" {
			continue
		}
		if _, ok := seen[entry.ActorID]; ok {
			continue
		}
		id, err := util.ParseUUID(entry.ActorID)
		if err != nil {
			continue
		}
		seen[entry.ActorID] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return
	}

	users, err := h.Queries.GetUsersByIDs(ctx, ids)
	if err != nil {
		return
	}
	byID := make(map[string]db.GetUsersByIDsRow, len(users))
	for _, user := range users {
		byID[uuidToString(user.ID)] = user
	}
	for i := range entries {
		entry := &entries[i]
		if entry.ActorType != "member" {
			continue
		}
		user, ok := byID[entry.ActorID]
		if !ok {
			continue
		}
		entry.ActorName = user.Name
		if user.AvatarUrl.Valid {
			entry.ActorAvatarURL = h.resolveAvatarURL(user.AvatarUrl.String)
		}
	}
}

// hydrateTimelineAgentActors adds the display name and avatar of each agent
// that authored a row of this already-authorised timeline. A plain member
// cannot list another member's private agents, so the page otherwise named
// their comments "Unknown Agent". Only the name and avatar leave the server;
// the agent's settings stay behind the agent endpoints. Lookup failure is
// display-only and never fails the timeline.
func (h *Handler) hydrateTimelineAgentActors(ctx context.Context, workspaceID pgtype.UUID, entries []TimelineEntry) {
	seen := make(map[string]struct{})
	ids := make([]pgtype.UUID, 0)
	for i := range entries {
		entry := &entries[i]
		if entry.ActorType != "agent" || entry.ActorID == "" || entry.ActorName != "" {
			continue
		}
		if _, ok := seen[entry.ActorID]; ok {
			continue
		}
		id, err := util.ParseUUID(entry.ActorID)
		if err != nil {
			continue
		}
		seen[entry.ActorID] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return
	}
	agents, err := h.Queries.ListTimelineAgentNames(ctx, db.ListTimelineAgentNamesParams{
		WorkspaceID: workspaceID,
		Ids:         ids,
	})
	if err != nil {
		slog.Warn("timeline agent names lookup failed", "error", err)
		return
	}
	byID := make(map[string]db.ListTimelineAgentNamesRow, len(agents))
	for _, a := range agents {
		byID[uuidToString(a.ID)] = a
	}
	for i := range entries {
		entry := &entries[i]
		if entry.ActorType != "agent" || entry.ActorName != "" {
			continue
		}
		a, ok := byID[entry.ActorID]
		if !ok {
			continue
		}
		entry.ActorName = a.Name
		if a.AvatarUrl.Valid && entry.ActorAvatarURL == "" {
			entry.ActorAvatarURL = h.resolveAvatarURL(a.AvatarUrl.String)
		}
	}
}

// AssigneeFrequencyEntry represents how often a user assigns to a specific target.
type AssigneeFrequencyEntry struct {
	AssigneeType string `json:"assignee_type"`
	AssigneeID   string `json:"assignee_id"`
	Frequency    int64  `json:"frequency"`
}

// GetAssigneeFrequency always returns an empty list (MUL-9724).
//
// Current clients rank the assignee picker from a local FIFO history and no
// longer call this endpoint. Only clients from before that change still do;
// they parse an empty list fine and fall back to their default ordering. The
// route, auth and response shape stay so those clients keep working, but the
// handler no longer runs the per-user frequency queries, which were expensive
// on activity_log. Drop the route once no old client calls it.
func (h *Handler) GetAssigneeFrequency(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireUserID(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, []AssigneeFrequencyEntry{})
}

// recordIssueActivity writes one activity_log row for an issue and broadcasts
// activity:created on the event bus. Errors are logged and ignored so auxiliary
// audit writes never fail the already-committed user mutation.
func (h *Handler) recordIssueActivity(ctx context.Context, workspaceID, issueID pgtype.UUID, actorType, actorID, action string, details any) {
	raw := []byte("{}")
	if details != nil {
		if encoded, err := json.Marshal(details); err == nil {
			raw = encoded
		}
	}
	var actorUUID pgtype.UUID
	if actorID != "" {
		if parsed, err := util.ParseUUID(actorID); err == nil {
			actorUUID = parsed
		}
	}
	activity, err := h.Queries.CreateActivity(ctx, db.CreateActivityParams{
		ID:          dbid.NewV7(),
		WorkspaceID: workspaceID,
		IssueID:     issueID,
		ActorType:   strToText(actorType),
		ActorID:     actorUUID,
		Action:      action,
		Details:     raw,
	})
	if err != nil {
		slog.Warn("record issue activity failed",
			"issue_id", uuidToString(issueID), "action", action, "error", err)
		return
	}
	h.publish(protocol.EventActivityCreated, uuidToString(workspaceID), actorType, actorID, map[string]any{
		"issue_id": uuidToString(issueID),
		"entry": map[string]any{
			"type":       "activity",
			"id":         uuidToString(activity.ID),
			"actor_type": actorType,
			"actor_id":   actorID,
			"action":     activity.Action,
			"details":    json.RawMessage(raw),
			"created_at": timestampToString(activity.CreatedAt),
		},
	})
}

const maxPropertyActivityValueRunes = 120

func truncateActivityRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max]) + "…"
}

// propertyActivityDetails formats a custom property mutation into a compact
// activity_log details object (never persisting raw 16KB blobs).
func propertyActivityDetails(def db.IssueProperty, op string, rawValue []byte) map[string]any {
	details := map[string]any{
		"property_id":   uuidToString(def.ID),
		"property_name": def.Name,
		"property_type": def.Type,
		"op":            op,
	}
	if op != "set" || len(rawValue) == 0 {
		return details
	}
	switch def.Type {
	case "text", "url", "date":
		var s string
		if json.Unmarshal(rawValue, &s) == nil {
			details["value"] = truncateActivityRunes(s, maxPropertyActivityValueRunes)
		}
	case "multi_text", "multi_url":
		var items []string
		if json.Unmarshal(rawValue, &items) == nil {
			details["value"] = truncateActivityRunes(strings.Join(items, ", "), maxPropertyActivityValueRunes)
		}
	case "number":
		var n float64
		if json.Unmarshal(rawValue, &n) == nil {
			details["value"] = strconv.FormatFloat(n, 'f', -1, 64)
		}
	case "checkbox":
		var b bool
		if json.Unmarshal(rawValue, &b) == nil {
			if b {
				details["value"] = "true"
			} else {
				details["value"] = "false"
			}
		}
	case "select":
		var optID string
		if json.Unmarshal(rawValue, &optID) == nil {
			name := optID
			for _, opt := range parsePropertyConfig(def.Config).Options {
				if opt.ID == optID {
					name = opt.Name
					break
				}
			}
			details["value"] = truncateActivityRunes(name, maxPropertyActivityValueRunes)
		}
	case "multi_select":
		var optIDs []string
		if json.Unmarshal(rawValue, &optIDs) == nil {
			namesByID := make(map[string]string)
			for _, opt := range parsePropertyConfig(def.Config).Options {
				namesByID[opt.ID] = opt.Name
			}
			names := make([]string, 0, len(optIDs))
			for _, id := range optIDs {
				if name, ok := namesByID[id]; ok {
					names = append(names, name)
				} else {
					names = append(names, id)
				}
			}
			details["value"] = truncateActivityRunes(strings.Join(names, ", "), maxPropertyActivityValueRunes)
		}
	case "actor", "multi_actor":
		if refs, err := issueproperty.ActorRefsInValue(def.Type, rawValue); err == nil && len(refs) > 0 {
			encoded := make([]map[string]string, 0, len(refs))
			for _, ref := range refs {
				encoded = append(encoded, map[string]string{"type": ref.Kind, "id": ref.ID})
			}
			details["actor_refs"] = encoded
		}
	}
	return details
}
