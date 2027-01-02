package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/dispatch"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/logger"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/replyaction"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
)

type CommentResponse struct {
	// Only bounded root lists need the exact key for a page cut by the caller.
	RootCursorAt   string  `json:"root_cursor_at,omitempty"`
	ID             string  `json:"id"`
	IssueID        string  `json:"issue_id"`
	AuthorType     string  `json:"author_type"`
	AuthorID       string  `json:"author_id"`
	Content        string  `json:"content"`
	Type           string  `json:"type"`
	ParentID       *string `json:"parent_id"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
	Revision       int64   `json:"revision"`
	IssueRevision  int64   `json:"issue_revision,omitempty"`
	ResolvedAt     *string `json:"resolved_at"`
	ResolvedByType *string `json:"resolved_by_type"`
	ResolvedByID   *string `json:"resolved_by_id"`
	PinnedAt       *string `json:"pinned_at"`
	PinnedByType   *string `json:"pinned_by_type"`
	PinnedByID     *string `json:"pinned_by_id"`
	SourceTaskID      *string                    `json:"source_task_id,omitempty"`
	SourceTaskRuntime *CommentSourceTaskRuntime  `json:"source_task_runtime,omitempty"`
	// DeletedAt marks a tombstone: a comment deleted while it still had
	// replies (#8296). Its content is empty and it carries no attachments or
	// reactions; it stays only so the replies keep their direct parent.
	// Omitted for every live comment.
	DeletedAt *string `json:"deleted_at,omitempty"`
	// QuickActionID marks a comment produced by a quick action run (MUL-5465).
	// The timeline renders those as a collapsed one-line card instead of the
	// raw prompt body. It is NOT settable through this endpoint — there is no
	// request field for it — which is exactly why the card keys off this id
	// rather than a `type` value the client controls.
	QuickActionID *string `json:"quick_action_id,omitempty"`
	// Question is the structured question an agent posted with this comment
	// (MUL-7067); Content holds its Markdown rendering for clients that do not
	// draw the card. QuestionAnswer is set on a member's answer to one.
	// QuestionAnsweredAt / QuestionAnswerCommentID record the accepted answer
	// on the question; QuestionDismissed marks a question a member closed
	// without answering (MUL-11760), when QuestionAnsweredAt is when it was
	// closed. QuestionOpen marks one still waiting for either, so a reader that
	// asked for compact comments, which leave Question out, can tell an open
	// card from an ordinary comment. Like QuickActionID, none of them is
	// settable through a request field a member controls.
	Question                json.RawMessage `json:"question,omitempty"`
	QuestionAnswer          json.RawMessage `json:"question_answer,omitempty"`
	QuestionAnsweredAt      *string         `json:"question_answered_at,omitempty"`
	QuestionAnswerCommentID *string         `json:"question_answer_comment_id,omitempty"`
	QuestionDismissed       bool            `json:"question_dismissed,omitempty"`
	QuestionOpen            bool            `json:"question_open,omitempty"`
	// ReplyActions are 1..3 deterministic built-in issue actions attached by an
	// agent run (MUL-11939). Unforgeable by regular members.
	ReplyActions json.RawMessage `json:"reply_actions,omitempty"`
	// ReplyActionsText carries the agent's original prose before the Markdown
	// fallback summary is appended to Content, so clients that render the
	// interactive action bar avoid showing the fallback twice.
	ReplyActionsText *string `json:"reply_actions_text,omitempty"`
	// ActorSource records an unforgeable server-stamped write origin (e.g.
	// "mcp" for external Multica MCP writes). ActorSourceLabel snapshots the
	// external client name at write time (e.g. "Claude Code", "Codex").
	ActorSource      *string              `json:"actor_source,omitempty"`
	ActorSourceLabel *string              `json:"actor_source_label,omitempty"`
	Reactions        []ReactionResponse   `json:"reactions"`
	Attachments      []AttachmentResponse `json:"attachments"`
	// Orientation stats — populated only on the roots_only path and omitted in
	// every other mode, so the default response shape stays byte-identical for
	// existing callers. ReplyCount is the number of descendants in the thread;
	// LastActivityAt is the MAX(created_at) across the whole subtree. Together
	// they let an agent triage which thread to drill into without fetching any
	// replies.
	ReplyCount     *int    `json:"reply_count,omitempty"`
	LastActivityAt *string `json:"last_activity_at,omitempty"`
	// Populated on roots_only for reply-resolved threads.
	ResolutionID               *string `json:"resolution_id,omitempty"`
	ResolutionContent          *string `json:"resolution_content,omitempty"`
	ResolutionContentTruncated *bool   `json:"resolution_content_truncated,omitempty"`
	// ContentTruncated is set only under summary=true: true when Content was
	// clipped to the summary budget, false when it fit. nil (omitted) means the
	// caller did not request a summary projection, so Content is verbatim.
	ContentTruncated *bool `json:"content_truncated,omitempty"`
	// Fold projection fields — populated only under fold=true, and only on the
	// thread ROOT of a resolved thread (mirrors the human timeline fold; see
	// foldResolvedThreads). Both are nil/omitted everywhere else: every comment
	// under an unresolved thread, and every non-root comment. ThreadResolved
	// marks a thread whose discussion was collapsed to its conclusion;
	// FoldedCount is how many comments in that thread were dropped from the
	// response (0 when the thread was already at root + conclusion). The reader
	// pulls the folded comments back with `comment list --full`.
	ThreadResolved *bool `json:"thread_resolved,omitempty"`
	FoldedCount    *int  `json:"folded_count,omitempty"`
	// TriggerOutcomes is the per-target result of every EXPLICIT @agent / @squad
	// mention in this comment (MUL-4525 §2). It is additive and populated only on
	// create/edit responses: old clients ignore it. A saved comment whose mention
	// was blocked (no invoke permission, target unavailable, runtime offline) now
	// reports that here instead of silently dropping the trigger, so the client
	// can show "comment posted, but N targets were not triggered". A member's
	// comment that names no agent gets one entry, with Source set, when the agent
	// it would have started on its own may not be invoked by them.
	TriggerOutcomes []CommentTriggerOutcome `json:"trigger_outcomes,omitempty"`
	// NoAgentRoute is a create-time diagnostic: this comment reached no agent
	// although one had a stake in it (see commentMissedAgent). Absence says
	// nothing about delivery (including on an idempotent replay).
	NoAgentRoute bool `json:"no_agent_route,omitempty"`
	// Supplements lists every running turn this comment steered, one receipt
	// per run. The single supplement_* fields mirror the first receipt for
	// clients that predate multi-run steering.
	Supplements             []CommentSupplementResponse `json:"supplements,omitempty"`
	SupplementTaskID        string                      `json:"supplement_task_id,omitempty"`
	SupplementStatus        string                      `json:"supplement_status,omitempty"`
	SupplementFailureReason *string                     `json:"supplement_failure_reason,omitempty"`
	SupplementDeliveredAt   *string                     `json:"supplement_delivered_at,omitempty"`
}

// CommentTriggerOutcome is the per-target result of an explicit @agent / @squad
// mention (MUL-4525 §2). target_id is the id the user mentioned — the agent id,
// or the SQUAD id for a squad mention — so the client correlates it back to the
// mention it rendered without the server echoing a private target's name/owner.
// reason_code is the stable, enumeration-safe admission reason.
type CommentTriggerOutcome struct {
	TargetType string             `json:"target_type"` // "agent" | "squad"
	TargetID   string             `json:"target_id"`
	Status     DispatchStatus     `json:"status"` // queued | coalesced | deferred | blocked
	ReasonCode DispatchReasonCode `json:"reason_code"`
	// Source is set only when the author named no one and the agent the comment
	// would have started on its own refused them: the issue's assignee, or the
	// agent whose comment is being answered. Its name is not sent; a client that
	// may see the agent already has it in its directory.
	Source commentAgentTriggerSource `json:"source,omitempty"` // issue_assignee | thread_parent
}

// CommentSourceTaskRuntime is a workspace-scoped display snapshot of the run
// that authored a comment, hydrated even when source_task_id belongs to a
// different issue, chat session, doc thread, or autopilot run. It exposes only
// runtime display fields — never the source entity ID, prompt, or output.
type CommentSourceTaskRuntime struct {
	RuntimeID              string                     `json:"runtime_id,omitempty"`
	RuntimeName            string                     `json:"runtime_name,omitempty"`
	RuntimeCustomName      string                     `json:"runtime_custom_name,omitempty"`
	RuntimeProvider        string                     `json:"runtime_provider,omitempty"`
	RuntimeMode            string                     `json:"runtime_mode,omitempty"`
	RuntimeOwnerID         *string                    `json:"runtime_owner_id,omitempty"`
	RuntimeStatus          string                     `json:"runtime_status,omitempty"`
	RuntimeLastSeenAt      *string                    `json:"runtime_last_seen_at,omitempty"`
	EffectiveModel         string                     `json:"effective_model,omitempty"`
	EffectiveThinkingLevel string                     `json:"effective_thinking_level,omitempty"`
	RuntimeConfigHint      *service.RuntimeConfigHint `json:"runtime_config_hint,omitempty"`
}

func (h *Handler) loadCommentSourceTaskRuntimes(ctx context.Context, workspaceID pgtype.UUID, comments []db.Comment) map[string]*CommentSourceTaskRuntime {
	seen := make(map[string]struct{})
	taskIDs := make([]pgtype.UUID, 0)
	for _, c := range comments {
		if c.DeletedAt.Valid || !c.SourceTaskID.Valid {
			continue
		}
		tid := uuidToString(c.SourceTaskID)
		if _, ok := seen[tid]; ok {
			continue
		}
		seen[tid] = struct{}{}
		taskIDs = append(taskIDs, c.SourceTaskID)
	}
	if len(taskIDs) == 0 {
		return nil
	}
	rows, err := h.Queries.ListTaskRuntimeIdentitiesByIDs(ctx, db.ListTaskRuntimeIdentitiesByIDsParams{
		WorkspaceID: workspaceID,
		TaskIds:     taskIDs,
	})
	if err != nil {
		slog.Warn("failed to load comment source task runtimes", "workspace_id", uuidToString(workspaceID), "error", err)
		return nil
	}
	out := make(map[string]*CommentSourceTaskRuntime, len(rows))
	for _, row := range rows {
		snap := &CommentSourceTaskRuntime{
			RuntimeName:            textString(row.RuntimeName),
			RuntimeCustomName:      textString(row.RuntimeCustomName),
			RuntimeProvider:        textString(row.RuntimeProvider),
			RuntimeMode:            textString(row.RuntimeMode),
			RuntimeOwnerID:         uuidToPtr(row.RuntimeOwnerID),
			RuntimeStatus:          textString(row.RuntimeStatus),
			RuntimeLastSeenAt:      timestampToPtr(row.RuntimeLastSeenAt),
			EffectiveModel:         textString(row.EffectiveModel),
			EffectiveThinkingLevel: textString(row.EffectiveThinkingLevel),
			RuntimeConfigHint:      service.DecodeRuntimeConfigHint(row.RuntimeConfigHint),
		}
		if row.RuntimeID.Valid {
			snap.RuntimeID = uuidToString(row.RuntimeID)
		}
		if snap.RuntimeID == "" &&
			snap.RuntimeName == "" &&
			snap.RuntimeCustomName == "" &&
			snap.RuntimeProvider == "" &&
			snap.RuntimeMode == "" &&
			snap.RuntimeOwnerID == nil &&
			snap.EffectiveModel == "" &&
			snap.EffectiveThinkingLevel == "" &&
			snap.RuntimeConfigHint == nil {
			continue
		}
		out[uuidToString(row.ID)] = snap
	}
	return out
}

func commentToResponse(c db.Comment, reactions []ReactionResponse, attachments []AttachmentResponse) CommentResponse {
	if reactions == nil {
		reactions = []ReactionResponse{}
	}
	if attachments == nil {
		attachments = []AttachmentResponse{}
	}
	return CommentResponse{
		ID:                      uuidToString(c.ID),
		IssueID:                 uuidToString(c.IssueID),
		AuthorType:              c.AuthorType,
		AuthorID:                uuidToString(c.AuthorID),
		Content:                 c.Content,
		Type:                    c.Type,
		ParentID:                uuidToPtr(c.ParentID),
		CreatedAt:               timestampToString(c.CreatedAt),
		UpdatedAt:               timestampToString(c.UpdatedAt),
		Revision:                c.Revision,
		ResolvedAt:              timestampToPtr(c.ResolvedAt),
		ResolvedByType:          textToPtr(c.ResolvedByType),
		ResolvedByID:            uuidToPtr(c.ResolvedByID),
		PinnedAt:                timestampToPtr(c.PinnedAt),
		PinnedByType:            textToPtr(c.PinnedByType),
		PinnedByID:              uuidToPtr(c.PinnedByID),
		SourceTaskID:            uuidToPtr(c.SourceTaskID),
		DeletedAt:               timestampToPtr(c.DeletedAt),
		QuickActionID:           uuidToPtr(c.QuickActionID),
		Question:                jsonOrNil(c.Question),
		QuestionAnswer:          jsonOrNil(c.QuestionAnswer),
		QuestionAnsweredAt:      timestampToPtr(c.QuestionAnsweredAt),
		QuestionAnswerCommentID: uuidToPtr(c.QuestionAnswerCommentID),
		QuestionDismissed:       questionDismissed(c),
		QuestionOpen:            c.Question != nil && !c.QuestionAnsweredAt.Valid,
		ReplyActions:            jsonOrNil(c.ReplyActions),
		ActorSource:             textToPtr(c.ActorSource),
		ActorSourceLabel:        textToPtr(c.ActorSourceLabel),
		Reactions:               reactions,
		Attachments:             attachments,
	}
}

// commentBodyMaxBytes bounds a comment request before it is decoded, so an
// oversized one is refused instead of read into memory. JSON can spell one code
// point as a \uXXXX surrogate pair, 12 bytes, so a body at
// fieldlimit.CommentContentMaxChars fits in three times its storage bound; the
// rest is room for the other fields.
const commentBodyMaxBytes = 3*fieldlimit.CommentContentMaxBytes + 64<<10

// decodeCommentRequest decodes a comment request body of at most
// commentBodyMaxBytes into dst. On failure it writes the response, 413 for an
// oversized body, and returns false.
func decodeCommentRequest(w http.ResponseWriter, r *http.Request, dst any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, commentBodyMaxBytes)).Decode(dst)
	if err == nil {
		return true
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large; put long content in an attachment")
		return false
	}
	writeError(w, http.StatusBadRequest, "invalid request body")
	return false
}

// summaryContentRunes bounds comment content under summary=true. 200 runes is
// enough to tell what a comment is about (its opening) while cutting the bulk
// of a long body out of an agent's context budget. Counted in runes, not bytes,
// so multi-byte (e.g. CJK) content is clipped on a character boundary.
const summaryContentRunes = 200

// summarizeContent clips content to summaryContentRunes for the summary
// projection. Returns the (possibly clipped) content and whether it was
// truncated. An ellipsis marks a clip so the reader knows more text exists.
//
// It scans by rune and stops at the (budget+1)th rune rather than allocating a
// full []rune for the whole body — so a pathologically long comment costs only
// the budget, not its full length, under summary mode.
func summarizeContent(content string) (string, bool) {
	count := 0
	for byteOffset := range content { // range over a string yields rune start offsets
		if count == summaryContentRunes {
			return content[:byteOffset] + "…", true
		}
		count++
	}
	return content, false
}

// foldStat is the per-thread fold annotation attached to a resolved thread's
// root under fold=true. FoldedCount is how many comments in the thread were
// dropped from the response. See CommentResponse.ThreadResolved / FoldedCount.
type foldStat struct {
	FoldedCount int
}

// foldResolvedThreads collapses every resolved thread in a COMPLETE-thread
// comment set down to the comments a reader actually needs, mirroring the human
// timeline fold (deriveThreadResolution in
// packages/views/issues/components/thread-utils.ts) so agents see what humans
// see:
//
//   - unresolved thread     → every comment kept, unchanged, no annotation.
//   - reply-resolved thread → keep the thread root + the resolution reply (the
//     conclusion), drop every other reply. Root + conclusion, never conclusion
//     alone: a conclusion is often referential ("go with what we said above")
//     and unreadable without the root question.
//   - root-resolved thread  → keep only the root, drop every reply (the whole
//     discussion was a settled dead-end; the root states the topic).
//
// The thread root of each resolved thread is annotated (foldStat keyed by the
// root's id string) so the response can mark it thread_resolved and report how
// many comments were folded; a reader that needs the dropped discussion pulls
// it back with `comment list --full`.
//
// Resolution is derived exactly as the UI does: the root wins if resolved;
// otherwise the reply with the latest resolved_at is THE resolution. The single
// resolved-per-thread invariant (ClearOtherThreadResolutions) normally makes
// this unambiguous; the latest-wins tiebreak keeps the projection total if an
// older/concurrent write ever left two.
//
// Callers MUST invoke this only on a set containing COMPLETE threads (the
// default list, --recent, and untailed --thread reads). Partial-thread reads
// (--since, --tail) are rejected upstream because a fold computed over a partial
// thread could drop a resolution that was never fetched. As defense in depth,
// any comment whose thread root is absent from the set is treated as its own
// root and kept verbatim, so a partial thread degrades to "unchanged" rather
// than to silent data loss.
func foldResolvedThreads(comments []db.Comment) ([]db.Comment, map[string]foldStat) {
	return foldResolvedThreadsExcept(comments, nil)
}

func foldResolvedThreadsExcept(comments []db.Comment, skipRoots map[string]struct{}) ([]db.Comment, map[string]foldStat) {
	if len(comments) == 0 {
		return comments, nil
	}

	byID := make(map[string]db.Comment, len(comments))
	for _, c := range comments {
		byID[uuidToString(c.ID)] = c
	}

	// rootOf walks parent_id up to the thread root within this set. It stops at
	// the first comment whose parent is absent (in a complete-thread set that is
	// the real root; in a partial set it is the highest ancestor we hold). The
	// loop is bounded by len(comments) so an unexpected cycle cannot hang it —
	// the PK forbids real cycles, but never trust a graph walk over stored data.
	rootOf := func(c db.Comment) db.Comment {
		cur := c
		for i := 0; i < len(comments); i++ {
			if !cur.ParentID.Valid {
				return cur
			}
			parent, ok := byID[uuidToString(cur.ParentID)]
			if !ok {
				return cur
			}
			cur = parent
		}
		return cur
	}

	type thread struct {
		root    db.Comment
		replies []db.Comment // non-root, in input (chronological) order
	}
	threads := map[string]*thread{}
	for _, c := range comments {
		root := rootOf(c)
		rid := uuidToString(root.ID)
		th := threads[rid]
		if th == nil {
			th = &thread{root: root}
			threads[rid] = th
		}
		if uuidToString(c.ID) != rid {
			th.replies = append(th.replies, c)
		}
	}

	keep := make(map[string]bool, len(comments))
	stats := map[string]foldStat{}
	for rid, th := range threads {
		// Known-partial threads (for example an oversized thread cut by the
		// default list window whose root chain was preserved) keep their
		// returned comments unfolded rather than inventing resolution state.
		if _, partial := skipRoots[rid]; partial {
			keep[rid] = true
			for _, r := range th.replies {
				keep[uuidToString(r.ID)] = true
			}
			continue
		}
		// Root-resolved: keep only the root.
		if th.root.ResolvedAt.Valid {
			keep[rid] = true
			stats[rid] = foldStat{FoldedCount: len(th.replies)}
			continue
		}
		// Reply-resolved: the latest-resolved reply is the conclusion.
		var resolution *db.Comment
		for i := range th.replies {
			r := &th.replies[i]
			if !r.ResolvedAt.Valid {
				continue
			}
			if resolution == nil || r.ResolvedAt.Time.After(resolution.ResolvedAt.Time) {
				resolution = r
			}
		}
		if resolution == nil {
			// Unresolved thread: keep everything, no annotation.
			keep[rid] = true
			for _, r := range th.replies {
				keep[uuidToString(r.ID)] = true
			}
			continue
		}
		keep[rid] = true
		keep[uuidToString(resolution.ID)] = true
		// Every reply except the conclusion is folded away.
		stats[rid] = foldStat{FoldedCount: len(th.replies) - 1}
	}

	out := make([]db.Comment, 0, len(comments))
	for _, c := range comments {
		if keep[uuidToString(c.ID)] {
			out = append(out, c)
		}
	}
	return out, stats
}

// commentHardCap bounds the maximum comments returned per issue in one request.
// Unscoped default reads use commentDefaultListLimit unless the caller asks for
// a larger window with ?limit= (up to commentHardCap).
//
// This and the thread-completion budgets below are variables only so the cap
// tests can run the same windowing without seeding thousands of rows per
// scenario; nothing outside tests assigns them.
var (
	commentHardCap                    = 2000
	commentDefaultListLimit           = 200
	commentDefaultThreadSiblingBudget = 50
)

// HeaderCommentsTruncated tells browser and CLI callers that a defensive
// comment-list cap omitted rows. It is deliberately separate from the timeline
// header: /comments has several projections (roots, one thread, since) whose
// truncation cannot be described as a timeline activity kind.
const HeaderCommentsTruncated = "X-Comments-Truncated"

// HeaderCommentsContextIncomplete signals that an ancestor chain exceeded the
// per-request parent-closure depth/row budget: the window's verified
// same-tenant replies are retained so pagination never skips comments, while
// older ancestors reside on earlier cursor pages.
const HeaderCommentsContextIncomplete = "X-Comments-Context-Incomplete"

// HeaderNextBefore and HeaderNextBeforeID carry the composite keyset cursor
// for scrolling older comments, threads, roots, or replies.
const (
	HeaderNextBefore   = "X-Multica-Next-Before"
	HeaderNextBeforeID = "X-Multica-Next-Before-Id"
)

// commentProbeLimit reads one row past the cap so a truncated read can be told
// apart from an issue holding exactly commentHardCap comments. The difference
// matters: exact-cap reads are complete and must not advertise data loss.
func commentProbeLimit() int32 { return int32(commentHardCap) + 1 }

// Budgets for thread completion (completeCommentThreads).
//
// commentThreadContextBudget caps ALL context added outside the newest window:
// ancestors first, then missing siblings/descendants for any thread whose root
// had to be restored. A response is therefore bounded by commentHardCap +
// commentThreadContextBudget comments regardless of thread shape.
// commentThreadMaxDepth bounds each direction of the walk.
//
// Both are needed because reply depth is genuinely unbounded in stored data: the
// general write path saves the exact comment being replied to, so chains can run
// far deeper than the two levels the UI usually renders. Without a budget the
// completion pass would defeat the row cap it is meant to preserve.
var (
	commentThreadContextBudget = 2000
	commentThreadMaxDepth      = 64
)

// ListComments returns chronological comments with bounded thread-aware reads.
// The default newest-comment cap restores complete threads within a context budget
// or drops each incomplete thread as a unit and sets HeaderCommentsTruncated.
//
// roots_only provides activity metadata; summary clips bodies. thread accepts a
// root or descendant anchor; tail limits replies while retaining the root. recent
// limits whole active threads, not individual comments. Resolved-thread folding
// requires complete threads and cannot combine with partial-thread projections.
//
// Cursors pair a timestamp with an ID for tie-breaking: recent pages by thread
// activity, while thread+tail pages by reply creation. Since filtering follows
// the thread window. The validation below enforces supported combinations.
func (h *Handler) ListComments(w http.ResponseWriter, r *http.Request) {
	issueID := chi.URLParam(r, "id")
	issue, ok := h.loadIssueForUserWithDescription(w, r, issueID, false)
	if !ok {
		return
	}

	q := r.URL.Query()

	var sinceTime pgtype.Timestamptz
	if v := q.Get("since"); v != "" {
		// RFC3339Nano parsing also accepts timestamps without fractional seconds.
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid since parameter; expected RFC3339 format")
			return
		}
		sinceTime = pgtype.Timestamptz{Time: t, Valid: true}
	}

	threadStr := q.Get("thread")
	recentStr := q.Get("recent")
	tailStr := q.Get("tail")
	limitStr := q.Get("limit")
	beforeTimeStr := q.Get("before")
	beforeIDStr := q.Get("before_id")
	if beforeIDStr == "" {
		// Accept hyphenated alias to match CLI flag convention.
		beforeIDStr = q.Get("before-id")
	}

	rootsOnlyStr := q.Get("roots_only")
	if rootsOnlyStr == "" {
		// Accept hyphenated alias to match CLI flag convention.
		rootsOnlyStr = q.Get("roots-only")
	}

	rootsOnly := false
	if rootsOnlyStr != "" {
		switch rootsOnlyStr {
		case "true":
			rootsOnly = true
		case "false":
		default:
			writeError(w, http.StatusBadRequest, "invalid roots_only parameter; expected boolean")
			return
		}
	}

	rootLimit := 0
	if raw := q.Get("root_limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || !rootsOnly || sinceTime.Valid {
			writeError(w, http.StatusBadRequest, "root_limit requires a positive integer and roots_only without since")
			return
		}
		rootLimit = min(n, commentHardCap)
	}

	// summary=true is an orthogonal content projection: it clips each comment's
	// content to a fixed budget so an agent can scan a list without pulling full
	// bodies into context. It is intentionally NOT mutually exclusive with any
	// mode — it composes with the default list, since, thread, recent, and
	// roots_only alike.
	summary := false
	if summaryStr := q.Get("summary"); summaryStr != "" {
		switch summaryStr {
		case "true":
			summary = true
		case "false":
		default:
			writeError(w, http.StatusBadRequest, "invalid summary parameter; expected boolean")
			return
		}
	}

	// compact=true leaves out the structured copy of question cards. It composes
	// with every mode, like summary.
	compact := parseBoolQuery(r, "compact")

	// fold=true is a thread-level projection: it collapses every resolved thread
	// in the result to root + conclusion (reply-resolved) or root only
	// (root-resolved), reusing the human timeline's fold semantics so an agent
	// reading a long issue doesn't pay tokens for settled discussion. Unlike
	// summary (a per-comment content clip that composes with everything), fold
	// needs WHOLE threads to compute a resolution, so it is rejected on the
	// partial-thread reads (since / tail) and on roots_only (which carries no
	// replies to fold). It composes with summary, the default list, recent, and
	// untailed thread reads.
	fold := false
	if foldStr := q.Get("fold"); foldStr != "" {
		switch foldStr {
		case "true":
			fold = true
		case "false":
		default:
			writeError(w, http.StatusBadRequest, "invalid fold parameter; expected boolean")
			return
		}
	}

	// --- combination validation ----------------------------------------
	if fold && sinceTime.Valid {
		writeError(w, http.StatusBadRequest, "fold and since are mutually exclusive: since returns a partial thread, and a fold over a partial thread could hide a resolution that was not fetched")
		return
	}
	if fold && tailStr != "" {
		writeError(w, http.StatusBadRequest, "fold and tail are mutually exclusive: tail returns a partial thread, which cannot be folded safely")
		return
	}
	if fold && rootsOnly {
		writeError(w, http.StatusBadRequest, "fold and roots_only are mutually exclusive: roots_only returns no replies to fold")
		return
	}
	if rootsOnly && threadStr != "" {
		writeError(w, http.StatusBadRequest, "roots_only and thread are mutually exclusive")
		return
	}
	if rootsOnly && recentStr != "" {
		writeError(w, http.StatusBadRequest, "roots_only and recent are mutually exclusive")
		return
	}
	if rootsOnly && tailStr != "" {
		writeError(w, http.StatusBadRequest, "roots_only and tail are mutually exclusive")
		return
	}
	if rootsOnly && sinceTime.Valid && (beforeTimeStr != "" || beforeIDStr != "") {
		writeError(w, http.StatusBadRequest, "roots_only with since does not support before / before_id")
		return
	}
	if threadStr != "" && recentStr != "" {
		writeError(w, http.StatusBadRequest, "thread and recent are mutually exclusive")
		return
	}
	if tailStr != "" && threadStr == "" {
		writeError(w, http.StatusBadRequest, "tail requires thread (it is a thread-scoped limit)")
		return
	}
	if (beforeTimeStr == "") != (beforeIDStr == "") {
		writeError(w, http.StatusBadRequest, "before and before_id must be set together (composite cursor)")
		return
	}
	if beforeTimeStr != "" && threadStr != "" && tailStr == "" {
		writeError(w, http.StatusBadRequest, "before / before_id with thread require tail (reply cursor)")
		return
	}
	if beforeTimeStr != "" && sinceTime.Valid && !rootsOnly && recentStr == "" && threadStr == "" {
		writeError(w, http.StatusBadRequest, "since without recent or thread + tail does not support before / before_id")
		return
	}

	listLimit := 0
	if limitStr != "" {
		n, err := strconv.Atoi(limitStr)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid limit parameter; expected positive integer")
			return
		}
		if rootsOnly || threadStr != "" || recentStr != "" || sinceTime.Valid {
			writeError(w, http.StatusBadRequest, "limit cannot be combined with since, roots_only, thread, or recent")
			return
		}
		listLimit = min(n, commentHardCap)
	}

	// --- parse cursor / recent ----------------------------------------
	var beforeCursor pgtype.Timestamptz
	var beforeUUID pgtype.UUID
	hasCursor := false
	if beforeTimeStr != "" {
		t, err := time.Parse(time.RFC3339Nano, beforeTimeStr)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid before parameter; expected RFC3339 format")
			return
		}
		beforeCursor = pgtype.Timestamptz{Time: t, Valid: true}
		uuid, perr := util.ParseUUID(beforeIDStr)
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid before_id parameter; expected UUID")
			return
		}
		beforeUUID = uuid
		hasCursor = true
	}

	recentN := 0
	if recentStr != "" {
		n, err := strconv.Atoi(recentStr)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "invalid recent parameter; expected positive integer")
			return
		}
		if n > commentHardCap {
			n = commentHardCap
		}
		recentN = n
	}

	// tail=0 is allowed (returns root only — useful for "what is this thread
	// about" lookups without dragging any replies into context). Negative
	// values are rejected because they'd round-trip to LIMIT -N which
	// PostgreSQL flags as a syntax error.
	threadTail := -1
	threadTailSet := false
	if tailStr != "" {
		n, err := strconv.Atoi(tailStr)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "invalid tail parameter; expected non-negative integer")
			return
		}
		if n > commentHardCap {
			n = commentHardCap
		}
		threadTail = n
		threadTailSet = true
	}

	if !middleware.AdmitCommentListFetch(w, r, uuidToString(issue.ID)) {
		return
	}

	result, err := h.fetchCommentsForList(r.Context(), fetchCommentsArgs{
		Issue:         issue,
		Since:         sinceTime,
		ListLimit:     listLimit,
		Fold:          fold,
		ThreadAnchor:  threadStr,
		ThreadTail:    threadTail,
		ThreadTailSet: threadTailSet,
		RecentN:       recentN,
		HasCursor:     hasCursor,
		BeforeAt:      beforeCursor,
		BeforeID:      beforeUUID,
		RootsOnly:     rootsOnly,
		RootLimit:     rootLimit,
	})
	if err != nil {
		switch err {
		case errCommentThreadNotFound:
			writeError(w, http.StatusNotFound, "thread anchor not found in this issue")
			return
		case errCommentThreadBadID:
			writeError(w, http.StatusBadRequest, "invalid thread parameter; expected UUID")
			return
		default:
			writeError(w, http.StatusInternalServerError, "failed to list comments")
			return
		}
	}

	result.Comments = filterHiddenDelegatedFailureComments(result.Comments, result.RootStats, threadStr, rootsOnly)

	// Apply the resolve-aware fold before anything keys off the comment set
	// (reaction/attachment grouping, the response array): folding drops comments,
	// and the dropped ones should not pay a reactions/attachments round-trip or
	// appear in the response.
	//
	// fetchCommentsForList marks FoldUnsafe only when a returned thread is known
	// to be partial. The default capped path is safe: completeCommentThreads
	// either restores every affected thread or removes it as one unit. An
	// oversized untailed --thread read, however, intentionally keeps only the
	// newest replies, so folding that partial thread would invent resolution
	// state and folded_count.
	var foldInfo map[string]foldStat
	if fold && !result.FoldUnsafe {
		result.Comments, foldInfo = foldResolvedThreadsExcept(result.Comments, result.PartialRoots)
	}

	commentIDs := make([]pgtype.UUID, len(result.Comments))
	for i, c := range result.Comments {
		commentIDs[i] = c.ID
	}
	grouped := h.groupReactions(r, commentIDs)
	groupedAtt := h.groupAttachments(r, commentIDs)
	var sourceTaskRuntimes map[string]*CommentSourceTaskRuntime
	if !compact {
		sourceTaskRuntimes = h.loadCommentSourceTaskRuntimes(r.Context(), issue.WorkspaceID, result.Comments)
	}

	resp := make([]CommentResponse, len(result.Comments))
	for i, c := range result.Comments {
		cid := uuidToString(c.ID)
		resp[i] = commentToResponse(c, grouped[cid], groupedAtt[cid])
		if c.SourceTaskID.Valid && !c.DeletedAt.Valid && sourceTaskRuntimes != nil {
			resp[i].SourceTaskRuntime = sourceTaskRuntimes[uuidToString(c.SourceTaskID)]
		}
		if rootLimit > 0 {
			resp[i].RootCursorAt = c.CreatedAt.Time.UTC().Format(time.RFC3339Nano)
		}
		// Attach roots_only orientation stats when present (nil map elsewhere).
		if st, ok := result.RootStats[cid]; ok {
			rc := st.ReplyCount
			resp[i].ReplyCount = &rc
			if st.LastActivityAt.Valid {
				la := timestampToString(st.LastActivityAt)
				resp[i].LastActivityAt = &la
			}
			if c.ResolvedAt.Valid || st.ResolutionID.Valid {
				resolved := true
				resp[i].ThreadResolved = &resolved
			}
			if !c.ResolvedAt.Valid && st.ResolutionID.Valid {
				resp[i].ResolutionID = uuidToPtr(st.ResolutionID)
				content := st.ResolutionContent.String
				if summary {
					clipped, truncated := summarizeContent(content)
					content = clipped
					resp[i].ResolutionContentTruncated = &truncated
				}
				resp[i].ResolutionContent = &content
			}
		}
		// Attach fold annotations on a resolved thread's root (nil map elsewhere;
		// keyed by root id, so only root comments match).
		if st, ok := foldInfo[cid]; ok {
			resolved := true
			resp[i].ThreadResolved = &resolved
			fc := st.FoldedCount
			resp[i].FoldedCount = &fc
		}
	}

	h.decorateCommentReplyActions(r, uuidToString(issue.WorkspaceID), resp)

	// Content already spells out a question card and its answer, so a reader
	// that asks for compact comments gets their state without the structured
	// second copy. summary keeps it: that projection clips Content, which makes
	// the card the only whole copy of the options and the answer.
	if compact {
		for i := range resp {
			resp[i].Question, resp[i].QuestionAnswer = nil, nil
		}
	}

	// Apply the summary projection last so it clips whatever content the
	// chosen read mode produced, uniformly across every mode.
	if summary {
		for i := range resp {
			clipped, truncated := summarizeContent(resp[i].Content)
			resp[i].Content = clipped
			resp[i].ContentTruncated = &truncated
			// Summary mode bounds the response to 200 runes; omit the full
			// unclipped prose copy so long bodies never bypass the budget.
			resp[i].ReplyActionsText = nil
		}
	}

	// Emit the next cursor as response headers when the page is likely not
	// the last one. The cursor's meaning is context-dependent: under recent
	// it points at the oldest thread in the page (next page = older threads);
	// under thread + tail it points at the oldest reply in the page (next
	// page = older replies in the same thread). Headers stay out of the JSON
	// body so the default flat-array response shape — which the desktop UI
	// and existing callers depend on — is unchanged.
	if result.NextBefore != "" && result.NextBeforeID != "" {
		w.Header().Set(HeaderNextBefore, result.NextBefore)
		w.Header().Set(HeaderNextBeforeID, result.NextBeforeID)
	}
	if result.CommentsTruncated {
		w.Header().Set(HeaderCommentsTruncated, "true")
	}
	if result.ContextIncomplete {
		w.Header().Set(HeaderCommentsContextIncomplete, "true")
	}

	writeJSON(w, http.StatusOK, resp)
}

// GetIssueComment returns one comment of an issue with its full content. The
// public MCP gateway reads a comment too long for one tool result through it,
// in parts. Access follows the issue, exactly as for ListComments.
func (h *Handler) GetIssueComment(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	commentUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "commentId"), "comment id")
	if !ok {
		return
	}
	c, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
		ID:          commentUUID,
		WorkspaceID: issue.WorkspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && c.IssueID != issue.ID) {
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load comment")
		return
	}
	writeJSON(w, http.StatusOK, h.commentResponseWithExtras(r, c))
}

// fetchCommentsArgs bundles the parsed query params so fetchCommentsForList
// stays readable. Sentinel errors below let the caller turn DB-layer outcomes
// into the right HTTP status without leaking SQL details.
//
// ThreadTail is split into a value + a "set" flag because tail=0 is a
// meaningful caller intent (return just the root). A bare int would collapse
// "user did not pass --tail" and "user passed --tail 0" into the same state,
// which would silently downgrade the latter to the full-thread path.
type fetchCommentsArgs struct {
	Issue         db.Issue
	Since         pgtype.Timestamptz
	ListLimit     int
	Fold          bool
	RootsOnly     bool
	RootLimit     int
	ThreadAnchor  string
	ThreadTail    int
	ThreadTailSet bool
	RecentN       int
	HasCursor     bool
	BeforeAt      pgtype.Timestamptz
	BeforeID      pgtype.UUID
}

// fetchCommentsResult carries both the materialised comments and (for the
// recent/thread-grouped path) the cursor to use for the next page. Cursor
// fields are empty strings when there is no next page or the path does not
// support cursors.
type fetchCommentsResult struct {
	Comments     []db.Comment
	NextBefore   string
	NextBeforeID string
	// RootStats carries per-root orientation stats keyed by comment id string.
	// Populated only on the roots_only path; nil for every other mode.
	RootStats map[string]rootStat
	// CommentsTruncated reports that a defensive cap omitted comments. Derived
	// from a probe read, never from the final response length.
	CommentsTruncated bool
	// ContextIncomplete reports that a deep same-tenant reply chain stopped
	// climbing at the ancestor depth/row budget; the window's replies are kept
	// rather than dropped so cursor pagination never loses rows.
	ContextIncomplete bool
	// FoldUnsafe reports that the response contains a known-partial thread.
	// Truncation alone does not imply this: completeCommentThreadsForList
	// restores small cut threads and records oversized partial threads in
	// PartialRoots so they remain unfolded without suppressing folding on other
	// complete threads in the response.
	FoldUnsafe bool
	// PartialRoots marks thread root IDs whose full sibling set was not loaded
	// (oversized cut threads, budget-stopped ancestor heads, or cursor-paged
	// historical slices). Those threads keep their returned rows verbatim and
	// skip folding.
	PartialRoots map[string]struct{}
}

// rootStat is the per-thread orientation metadata attached to each root comment
// on the roots_only path. See CommentResponse.ReplyCount / LastActivityAt.
type rootStat struct {
	ReplyCount        int
	LastActivityAt    pgtype.Timestamptz
	ResolutionID      pgtype.UUID
	ResolutionContent pgtype.Text
}

var (
	errCommentThreadNotFound = &commentFetchError{"thread anchor not found"}
	errCommentThreadBadID    = &commentFetchError{"invalid thread anchor id"}
)

type commentFetchError struct{ msg string }

func (e *commentFetchError) Error() string { return e.msg }

func (h *Handler) fetchCommentsForList(ctx context.Context, args fetchCommentsArgs) (fetchCommentsResult, error) {
	issue := args.Issue

	// Thread-scoped read. Server resolves the anchor → root via recursive
	// CTE, so we don't have to assume two-layer flat threads here. It stays
	// on primary: `multica issue comment update` takes its expected revision
	// from this read, and a lagging replica would hand it a stale one.
	if args.ThreadAnchor != "" {
		anchor, err := util.ParseUUID(args.ThreadAnchor)
		if err != nil {
			return fetchCommentsResult{}, errCommentThreadBadID
		}
		// Tailed path: paged query that returns root + the @reply_limit
		// most recent replies (per (created_at, id)). The thread root is
		// always returned, so a reader can land on a long thread without
		// dragging hundreds of replies into context. The reply-internal
		// cursor (--before / --before-id under --thread + --tail) scrolls
		// to older replies inside the same thread.
		if args.ThreadTailSet {
			// Probe for has-more by asking the SQL for one extra reply
			// beyond what the caller wants. If we get back >tail replies
			// there is at least one older reply still on disk; if we get
			// back ≤tail the page is the tail of the thread and there is
			// nothing older to scroll to (so we must NOT emit a cursor —
			// otherwise the next page is wasted round-trip that returns
			// just the root). This is the exact-boundary fix called out
			// in the MUL-2421 review.
			rows, err := h.Queries.ListThreadCommentsForIssuePaged(ctx, db.ListThreadCommentsForIssuePagedParams{
				AnchorID:    anchor,
				IssueID:     issue.ID,
				WorkspaceID: issue.WorkspaceID,
				HasCursor:   args.HasCursor,
				BeforeAt:    args.BeforeAt,
				BeforeID:    args.BeforeID,
				ReplyLimit:  int32(args.ThreadTail) + 1,
			})
			if err != nil {
				return fetchCommentsResult{}, err
			}
			if len(rows) == 0 {
				return fetchCommentsResult{}, errCommentThreadNotFound
			}
			root, replies := splitThreadRoot(rows)
			// Trim the probe overflow back to the caller's tail. The SQL
			// emits ASC, so the extra row is the oldest reply — dropping
			// it from the head is what aligns "newest N" with the user's
			// request.
			hasMore := len(replies) > args.ThreadTail
			if hasMore {
				replies = replies[1:]
			}
			out := make([]db.Comment, 0, len(replies)+1)
			if root != nil {
				out = append(out, *root)
			}
			for _, r := range replies {
				// since drops stale rows AFTER the tail / cursor cut.
				// The root is exempt (already appended above): a reader
				// who set --since to skip already-seen replies still
				// needs the root context if the page only contained
				// the root.
				if args.Since.Valid && !r.CreatedAt.Time.After(args.Since.Time) {
					continue
				}
				out = append(out, r)
			}
			// Emit a reply cursor only when we proved an older reply
			// exists (hasMore). On an exact-boundary page (replyCount
			// == tail with no overflow) hasMore is false and the cursor
			// stays empty.
			//
			// Additionally suppress the cursor when `since` is set and
			// the oldest retained reply on this page is already <= since.
			// The next page walks replies strictly older than that one,
			// so every older reply has created_at strictly less — if the
			// cursor target itself can't satisfy `> since`, no older
			// reply can either, and continuing to paginate would only
			// return root-only pages until the agent walks the entire
			// pre-`since` history. This mirrors the head-thread guard on
			// the recent + since path. Flagged by Elon's second review on
			// MUL-2421.
			res := fetchCommentsResult{Comments: out}
			emitCursor := hasMore && len(replies) > 0
			if emitCursor && args.Since.Valid && !replies[0].CreatedAt.Time.After(args.Since.Time) {
				emitCursor = false
			}
			if emitCursor {
				oldest := replies[0]
				res.NextBefore = oldest.CreatedAt.Time.UTC().Format(time.RFC3339Nano)
				res.NextBeforeID = uuidToString(oldest.ID)
			}
			return res, nil
		}
		// Untailed reads use the same newest-reply query as the paged path.
		// Probe with commentHardCap replies: because the root is unconditional,
		// 2000 replies proves the total thread exceeds the 2000-row response cap.
		// We then drop the oldest reply and retain root + newest 1999 replies.
		rows, err := h.Queries.ListThreadCommentsForIssuePaged(ctx, db.ListThreadCommentsForIssuePagedParams{
			AnchorID:    anchor,
			IssueID:     issue.ID,
			WorkspaceID: issue.WorkspaceID,
			ReplyLimit:  int32(commentHardCap),
		})
		if err != nil {
			return fetchCommentsResult{}, err
		}
		if len(rows) == 0 {
			return fetchCommentsResult{}, errCommentThreadNotFound
		}
		root, replies := splitThreadRoot(rows)
		truncated := len(replies) >= commentHardCap
		if truncated {
			if args.Since.Valid && !replies[0].CreatedAt.Time.After(args.Since.Time) {
				// Even the oldest probed reply in the newest-2000 window is
				// already <= since, so no matching post-since reply was omitted.
				truncated = false
			}
			replies = replies[1:]
		}
		out := make([]db.Comment, 0, len(replies)+1)
		if root != nil && (!args.Since.Valid || root.CreatedAt.Time.After(args.Since.Time)) {
			out = append(out, *root)
		}
		for _, reply := range replies {
			if args.Since.Valid && !reply.CreatedAt.Time.After(args.Since.Time) {
				continue
			}
			out = append(out, reply)
		}
		return fetchCommentsResult{
			Comments:          out,
			CommentsTruncated: truncated,
			FoldUnsafe:        truncated,
		}, nil
	}

	// Thread-grouped recent read: N most recently active threads.
	if args.RecentN > 0 {
		rows, err := h.Queries.ListRecentThreadCommentsForIssue(ctx, db.ListRecentThreadCommentsForIssueParams{
			IssueID:     issue.ID,
			WorkspaceID: issue.WorkspaceID,
			HasCursor:   args.HasCursor,
			BeforeAt:    args.BeforeAt,
			BeforeID:    args.BeforeID,
			ThreadLimit: int32(args.RecentN),
		})
		if err != nil {
			return fetchCommentsResult{}, err
		}

		// The SQL already orders rows by (last_activity_at ASC, root_id ASC,
		// created_at ASC, id ASC), so the OLDEST-active thread sits at the
		// head and the FRESHEST thread at the tail. Walk the rows once to:
		//   1. Collect the comments for the caller.
		//   2. Count distinct threads in the page so we know whether a "next
		//      older page" is likely to exist.
		//   3. Capture the head thread's (last_activity_at, root_id) — that
		//      is the cursor for the next page (next page = threads strictly
		//      less recent than this one).
		comments := make([]db.Comment, 0, len(rows))
		var headRoot pgtype.UUID
		var headLast pgtype.Timestamptz
		seenRoot := map[string]struct{}{}
		for _, r := range rows {
			if !headRoot.Valid {
				headRoot = r.ThreadRootID
				headLast = r.ThreadLastActivityAt
			}
			seenRoot[uuidToString(r.ThreadRootID)] = struct{}{}
			// Since filter on the recent path: drop comments older than
			// `since`. Done in-memory so we keep the thread-grouped
			// semantics from the query (don't pre-filter rows before the
			// MAX(created_at) ranking — that would silently downgrade a
			// thread whose most recent activity falls inside the window).
			if args.Since.Valid && !r.Comment.CreatedAt.Time.After(args.Since.Time) {
				continue
			}
			comments = append(comments, r.Comment)
		}

		// Only emit a cursor when the page is full. Fewer threads than
		// requested ⇒ the SELECT exhausted matching threads, so there is
		// no older page to scroll to.
		//
		// Additionally suppress the cursor when `since` is set and the head
		// thread's last_activity_at is already <= since. The pagination
		// walks threads in strictly decreasing last_activity_at, so every
		// older page has last_activity_at strictly less than the head's —
		// if the head itself can't satisfy `> since`, no older thread can
		// either. Predicating on the head (not on whether `comments` is
		// empty) also catches the mixed case where this page keeps rows
		// from fresher threads but the head thread is already past `since`.
		// Flagged by Elon in #2787's second review (MUL-2340 nit).
		out := fetchCommentsResult{Comments: comments}
		emitCursor := len(seenRoot) >= args.RecentN && headRoot.Valid && headLast.Valid
		if emitCursor && args.Since.Valid && !headLast.Time.After(args.Since.Time) {
			emitCursor = false
		}
		if emitCursor {
			out.NextBefore = headLast.Time.UTC().Format(time.RFC3339Nano)
			out.NextBeforeID = uuidToString(headRoot)
		}
		return out, nil
	}

	if args.RootsOnly {
		// Root-only read for issue-level orientation. This intentionally
		// stays separate from thread/recent modes: callers get the global
		// top-level discussion first, then fetch a specific thread only when
		// they need reply context. Each root carries reply_count +
		// last_activity_at so the reader can triage which thread to drill into.
		stats := map[string]rootStat{}
		if args.Since.Valid {
			rows, err := h.Queries.ListRootCommentsSinceForIssue(ctx, db.ListRootCommentsSinceForIssueParams{
				IssueID:     issue.ID,
				WorkspaceID: issue.WorkspaceID,
				Since:       args.Since,
				RowLimit:    commentProbeLimit(),
			})
			if err != nil {
				return fetchCommentsResult{}, err
			}
			truncated := len(rows) > commentHardCap
			if truncated {
				// Since is an incremental stream: keep the first page after the
				// cursor so callers can advance without skipping a gap.
				rows = rows[:commentHardCap]
			}
			comments := make([]db.Comment, len(rows))
			for i, r := range rows {
				comments[i] = r.Comment
				stats[uuidToString(r.Comment.ID)] = rootStat{
					ReplyCount:        int(r.ReplyCount),
					LastActivityAt:    r.LastActivityAt,
					ResolutionID:      r.ResolutionID,
					ResolutionContent: r.ResolutionContent,
				}
			}
			return fetchCommentsResult{
				Comments: comments, RootStats: stats, CommentsTruncated: truncated,
			}, nil
		}

		// A display read, so it may lag primary: the caller has already loaded
		// and access-checked the issue on primary.
		limit := commentHardCap
		if args.RootLimit > 0 {
			limit = min(limit, args.RootLimit)
		}
		rows, err := dbreader.Read(ctx, h.ReadSelector, dbreader.BusinessIssueCommentRoots, dbreader.EventualConsistency,
			func(ctx context.Context, q *db.Queries) ([]db.ListRootCommentsForIssueRow, error) {
				return q.ListRootCommentsForIssue(ctx, db.ListRootCommentsForIssueParams{
					IssueID:     issue.ID,
					WorkspaceID: issue.WorkspaceID,
					HasCursor:   args.HasCursor,
					BeforeAt:    args.BeforeAt,
					BeforeID:    args.BeforeID,
					RowLimit:    int32(limit) + 1,
				})
			})
		if err != nil {
			return fetchCommentsResult{}, err
		}
		truncated := len(rows) > limit
		if truncated {
			// The SQL returns selected roots chronologically after taking the
			// newest probe window, so the overflow row is the oldest.
			rows = rows[1:]
		}
		comments := make([]db.Comment, len(rows))
		for i, r := range rows {
			comments[i] = r.Comment
			stats[uuidToString(r.Comment.ID)] = rootStat{
				ReplyCount:        int(r.ReplyCount),
				LastActivityAt:    r.LastActivityAt,
				ResolutionID:      r.ResolutionID,
				ResolutionContent: r.ResolutionContent,
			}
		}
		res := fetchCommentsResult{
			Comments: comments, RootStats: stats, CommentsTruncated: truncated,
		}
		if truncated {
			// The root cursor reads the roots older than this window.
			oldest := comments[0]
			res.NextBefore = oldest.CreatedAt.Time.UTC().Format(time.RFC3339Nano)
			res.NextBeforeID = uuidToString(oldest.ID)
		}
		return res, nil
	}

	// Since reads keep their chronological page shape. A probe makes the cap
	// visible without skipping the next page of the incremental stream.
	if args.Since.Valid {
		comments, err := h.Queries.ListCommentsSinceForIssue(ctx, db.ListCommentsSinceForIssueParams{
			IssueID:     issue.ID,
			WorkspaceID: issue.WorkspaceID,
			CreatedAt:   args.Since,
			Limit:       commentProbeLimit(),
		})
		if err != nil {
			return fetchCommentsResult{}, err
		}
		truncated := len(comments) > commentHardCap
		if truncated {
			comments = comments[:commentHardCap]
		}
		return fetchCommentsResult{Comments: comments, CommentsTruncated: truncated}, nil
	}
	// A display read, so it may lag primary: the caller has already loaded and
	// access-checked the issue on primary. The window and its thread completion
	// read the same database, so a capped response is never stitched together
	// from two.
	windowLimit := commentDefaultListLimit
	if args.ListLimit > 0 {
		windowLimit = min(args.ListLimit, commentHardCap)
	}
	return dbreader.Read(ctx, h.ReadSelector, dbreader.BusinessIssueCommentList, dbreader.EventualConsistency,
		func(ctx context.Context, q *db.Queries) (fetchCommentsResult, error) {
			var (
				comments []db.Comment
				err      error
			)
			if args.HasCursor {
				comments, err = q.ListCommentsForIssueBefore(ctx, db.ListCommentsForIssueBeforeParams{
					IssueID:     issue.ID,
					WorkspaceID: issue.WorkspaceID,
					BeforeAt:    args.BeforeAt,
					BeforeID:    args.BeforeID,
					RowLimit:    int32(windowLimit) + 1,
				})
			} else {
				comments, err = q.ListCommentsForIssue(ctx, db.ListCommentsForIssueParams{
					IssueID:     issue.ID,
					WorkspaceID: issue.WorkspaceID,
					Limit:       int32(windowLimit) + 1,
				})
			}
			if err != nil {
				return fetchCommentsResult{}, err
			}
			// Probe read: an issue holding exactly windowLimit comments is
			// complete, and calling that truncated would needlessly suppress
			// thread folding or emit a wasted empty next-page cursor.
			truncated := len(comments) > windowLimit
			var nextBefore, nextBeforeID string
			if truncated {
				comments = comments[len(comments)-windowLimit:]
				oldest := comments[0]
				nextBefore = oldest.CreatedAt.Time.UTC().Format(time.RFC3339Nano)
				nextBeforeID = uuidToString(oldest.ID)
			}
			var partialRoots map[string]struct{}
			contextIncomplete := false
			if truncated || args.HasCursor {
				comments, partialRoots, contextIncomplete, err = completeCommentThreadsForList(
					ctx, q, issue.ID, issue.WorkspaceID, comments, args.HasCursor, args.Fold,
				)
				if err != nil {
					return fetchCommentsResult{}, err
				}
			}
			return fetchCommentsResult{
				Comments:          comments,
				NextBefore:        nextBefore,
				NextBeforeID:      nextBeforeID,
				CommentsTruncated: truncated,
				ContextIncomplete: contextIncomplete,
				PartialRoots:      partialRoots,
			}, nil
		})
}

// splitThreadRoot separates the root ListThreadCommentsForIssuePaged always
// returns from its replies, keeping their order, so cursors and tail trimming
// only ever see replies.
func splitThreadRoot(rows []db.Comment) (*db.Comment, []db.Comment) {
	var root *db.Comment
	replies := make([]db.Comment, 0, len(rows))
	for i := range rows {
		if !rows[i].ParentID.Valid {
			root = &rows[i]
			continue
		}
		replies = append(replies, rows[i])
	}
	return root, replies
}

// completeCommentThreads restores complete renderable threads around a newest-N
// comment window.
//
// Why this is needed at all: capping with the OLDEST n comments could never
// orphan a reply, because a reply is always newer than its parent and so a
// prefix of the timeline is closed under "parent of". A newest-n window is a
// suffix and has no such property — an old thread root falls outside while a
// fresh reply to it stays inside (MUL-5492).
//
// Parent closure comes first because an orphaned reply is not merely mis-nested,
// it is invisible.
// The timeline builds its top level from "activities + comments with no
// parent_id" and renders replies by looking them up under their parent, so an
// orphan sits in the map with no card to render it — the exact shape of MUL-1847
// (1 root + 29 replies, root dropped, all 29 vanished from the UI while the API
// returned them).
//
// Parent closure alone is insufficient for the human timeline. Web and Desktop
// derive resolution bars and folded counts from the comments they receive, so a
// backfilled root plus only its newest replies would make a partial thread look
// complete. After reaching roots, this function walks DOWN from every restored
// root and adds all missing siblings/descendants. If the shared budget or depth
// bound cannot prove a whole affected thread complete, that thread is removed
// as one unit; old installed clients can therefore never fold partial data.
//
// Both walks share commentThreadContextBudget, so the returned set remains
// provably bounded by commentHardCap + commentThreadContextBudget. Descendants
// are fetched one level at a time for every affected root in one query, avoiding
// an N+1 query per thread. Each query carries issue + workspace predicates and a
// probe limit.
//
// When a budget is exhausted, a parent row is missing, or a parent belongs to
// another issue or workspace, keepRootConnected drops the affected replies. A
// descendant overflow drops every affected thread rather than guessing which
// root is complete. Returning fewer new replies is a conservative degradation
// that the caller already signals as truncated; leaking another tenant's
// comments, returning an unbounded response, or emitting partial threads are all
// worse.
func completeCommentThreads(ctx context.Context, q *db.Queries, issueID, workspaceID pgtype.UUID, window []db.Comment) ([]db.Comment, error) {
	if len(window) == 0 {
		return window, nil
	}

	initialIDs := make(map[string]struct{}, len(window))
	byID := make(map[string]db.Comment, len(window)+commentThreadContextBudget/8)
	through := window[0]
	for _, c := range window {
		id := uuidToString(c.ID)
		initialIDs[id] = struct{}{}
		byID[id] = c
		if c.CreatedAt.Time.After(through.CreatedAt.Time) ||
			(c.CreatedAt.Time.Equal(through.CreatedAt.Time) &&
				bytes.Compare(c.ID.Bytes[:], through.ID.Bytes[:]) > 0) {
			through = c
		}
	}

	added := 0
	for depth := 0; depth < commentThreadMaxDepth; depth++ {
		// Distinct parents referenced by the current set but not in it. Dedup is
		// what keeps many replies sharing one ancestor from fetching it twice.
		var missing []pgtype.UUID
		seen := make(map[string]struct{})
		for _, c := range byID {
			if !c.ParentID.Valid {
				continue
			}
			pid := uuidToString(c.ParentID)
			if _, have := byID[pid]; have {
				continue
			}
			if _, dup := seen[pid]; dup {
				continue
			}
			seen[pid] = struct{}{}
			missing = append(missing, c.ParentID)
		}
		if len(missing) == 0 {
			break
		}
		if added+len(missing) > commentThreadContextBudget {
			break
		}

		// Tenant-scoped: a parent in another issue or workspace simply does not
		// come back, and keepRootConnected then prunes the reply that pointed at
		// it. The filter is on every level, not just the first.
		rows, err := q.ListCommentsByIDsForIssue(ctx, db.ListCommentsByIDsForIssueParams{
			Ids:         missing,
			IssueID:     issueID,
			WorkspaceID: workspaceID,
		})
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			break
		}
		for _, r := range rows {
			id := uuidToString(r.ID)
			if _, have := byID[id]; have {
				continue
			}
			byID[id] = r
			added++
		}
	}

	// Remove every chain that did not reach a same-tenant root within the
	// ancestor budget/depth. Rebuild the map so the descendant phase cannot
	// accidentally revive a disconnected chain.
	connected := keepRootConnected(byID)
	byID = make(map[string]db.Comment, len(connected)+commentThreadContextBudget-added)
	for _, c := range connected {
		byID[uuidToString(c.ID)] = c
	}

	// A restored root identifies a thread that the newest window cut. Threads
	// whose roots were already in the suffix are complete under the normal
	// parent-before-reply timestamp contract and need no extra query.
	affectedRoots := make(map[string]struct{})
	for id, c := range byID {
		if c.ParentID.Valid {
			continue
		}
		if _, wasInWindow := initialIDs[id]; !wasInWindow {
			affectedRoots[id] = struct{}{}
		}
	}

	if len(affectedRoots) > 0 {
		complete, err := addMissingCommentDescendants(
			ctx,
			q,
			issueID,
			workspaceID,
			byID,
			affectedRoots,
			through,
			&added,
		)
		if err != nil {
			return nil, err
		}
		if !complete {
			dropCommentThreads(byID, affectedRoots)
		}
	}

	out := make([]db.Comment, 0, len(byID))
	for _, c := range byID {
		out = append(out, c)
	}
	sortCommentsChronologically(out)
	return out, nil
}

// completeCommentThreadsForList closes parent chains up to same-tenant roots for
// a bounded ListComments window, and completes cut threads only when their
// missing siblings fit within commentDefaultThreadSiblingBudget.
//
// Unlike completeCommentThreads (used by ListTimeline, where the human timeline
// omits an uncompletable thread rather than rendering partial resolution bars),
// ListComments never drops an oversized thread to an empty list: when a cut
// thread exceeds the sibling budget — or when paging backward with a cursor —
// it keeps the restored root + parent chain + window replies intact and returns
// those root IDs in partialRoots so foldResolvedThreadsExcept skips folding them.
func completeCommentThreadsForList(
	ctx context.Context,
	q *db.Queries,
	issueID, workspaceID pgtype.UUID,
	window []db.Comment,
	hasCursor bool,
	fold bool,
) ([]db.Comment, map[string]struct{}, bool, error) {
	if len(window) == 0 {
		return window, nil, false, nil
	}

	initialIDs := make(map[string]struct{}, len(window))
	knownIDs := make([]pgtype.UUID, 0, len(window))
	byID := make(map[string]db.Comment, len(window)+16)
	through := window[0]
	for _, c := range window {
		id := uuidToString(c.ID)
		initialIDs[id] = struct{}{}
		knownIDs = append(knownIDs, c.ID)
		byID[id] = c
		if c.CreatedAt.Time.After(through.CreatedAt.Time) ||
			(c.CreatedAt.Time.Equal(through.CreatedAt.Time) &&
				bytes.Compare(c.ID.Bytes[:], through.ID.Bytes[:]) > 0) {
			through = c
		}
	}

	ancestorBudget := max(commentThreadContextBudget, len(window))
	brokenParents := make(map[string]struct{})
	collectMissingParents := func() ([]pgtype.UUID, map[string]struct{}) {
		var missing []pgtype.UUID
		seen := make(map[string]struct{})
		for _, c := range byID {
			if !c.ParentID.Valid {
				continue
			}
			pid := uuidToString(c.ParentID)
			if _, have := byID[pid]; have {
				continue
			}
			if _, broken := brokenParents[pid]; broken {
				continue
			}
			if _, dup := seen[pid]; dup {
				continue
			}
			seen[pid] = struct{}{}
			missing = append(missing, c.ParentID)
		}
		return missing, seen
	}

	if seedMissing, _ := collectMissingParents(); len(seedMissing) > 0 && len(seedMissing) <= ancestorBudget && commentThreadMaxDepth > 0 {
		rows, err := q.ListCommentAncestorsForIssue(ctx, db.ListCommentAncestorsForIssueParams{
			IssueID:       issueID,
			WorkspaceID:   workspaceID,
			SeedParentIds: seedMissing,
			MaxDepth:      int32(commentThreadMaxDepth),
			KnownIds:      knownIDs,
			RowLimit:      int32(ancestorBudget),
		})
		if err != nil {
			return nil, nil, false, err
		}
		for _, r := range rows {
			id := uuidToString(r.ID)
			if _, have := byID[id]; !have {
				byID[id] = r
			}
		}
	}

	// If any parent reference remains unvisited — either because the chain hit
	// commentThreadMaxDepth / ancestorBudget or because a parent row is missing
	// or lives in another issue/workspace — verify those frontier IDs in one
	// tenant-scoped query: cross-tenant/missing references are pruned, while
	// genuinely deep same-tenant chains keep their window comments and report
	// X-Comments-Context-Incomplete instead of dropping the page to [].
	if frontierMissing, frontierSeen := collectMissingParents(); len(frontierMissing) > 0 {
		rows, err := q.ListCommentsByIDsForIssue(ctx, db.ListCommentsByIDsForIssueParams{
			Ids:         frontierMissing,
			IssueID:     issueID,
			WorkspaceID: workspaceID,
		})
		if err != nil {
			return nil, nil, false, err
		}
		valid := make(map[string]struct{}, len(rows))
		for _, r := range rows {
			valid[uuidToString(r.ID)] = struct{}{}
		}
		for pid := range frontierSeen {
			if _, ok := valid[pid]; !ok {
				brokenParents[pid] = struct{}{}
			}
		}
	}

	connected, budgetHeads := keepValidListCommentChains(byID, brokenParents)
	contextIncomplete := len(budgetHeads) > 0
	partialRoots := make(map[string]struct{}, len(budgetHeads))
	for id := range budgetHeads {
		partialRoots[id] = struct{}{}
	}

	// Skip descendant queries altogether on cursor-paged historical slices and
	// whenever resolved-thread folding is off: out-of-window siblings are only
	// ever fetched to compute fold metadata for cut resolved threads.
	if hasCursor || !fold {
		for _, c := range connected {
			if c.ParentID.Valid {
				continue
			}
			id := uuidToString(c.ID)
			if hasCursor {
				partialRoots[id] = struct{}{}
			} else if _, wasInWindow := initialIDs[id]; !wasInWindow {
				partialRoots[id] = struct{}{}
			}
		}
		sortCommentsChronologically(connected)
		if len(partialRoots) == 0 {
			partialRoots = nil
		}
		return connected, partialRoots, contextIncomplete, nil
	}

	connectedIDs := make(map[string]struct{}, len(connected))
	expandedByID := make(map[string]db.Comment, len(connected)+commentDefaultThreadSiblingBudget)
	for _, c := range connected {
		id := uuidToString(c.ID)
		connectedIDs[id] = struct{}{}
		expandedByID[id] = c
	}

	affectedRoots := make(map[string]struct{})
	var affectedRootUUIDs []pgtype.UUID
	for id, c := range expandedByID {
		if c.ParentID.Valid {
			continue
		}
		if _, wasInWindow := initialIDs[id]; !wasInWindow {
			affectedRoots[id] = struct{}{}
			affectedRootUUIDs = append(affectedRootUUIDs, c.ID)
		}
	}

	if len(affectedRootUUIDs) > 0 {
		scanBudget := len(expandedByID) + commentDefaultThreadSiblingBudget
		descRows, err := q.ListCommentDescendantsForRoots(ctx, db.ListCommentDescendantsForRootsParams{
			IssueID:     issueID,
			WorkspaceID: workspaceID,
			RootIds:     affectedRootUUIDs,
			ThroughAt:   through.CreatedAt,
			ThroughID:   through.ID,
			MaxDepth:    int32(commentThreadMaxDepth),
			RowLimit:    int32(scanBudget + 1),
		})
		if err != nil {
			return nil, nil, false, err
		}
		complete := len(descRows) <= scanBudget
		siblingAdded := 0
		if complete {
			for _, row := range descRows {
				if int(row.Depth) > commentThreadMaxDepth {
					complete = false
					break
				}
				id := uuidToString(row.Comment.ID)
				if _, exists := expandedByID[id]; exists {
					continue
				}
				if siblingAdded >= commentDefaultThreadSiblingBudget {
					complete = false
					break
				}
				expandedByID[id] = row.Comment
				siblingAdded++
			}
		}
		if !complete {
			for id := range affectedRoots {
				partialRoots[id] = struct{}{}
			}
			sortCommentsChronologically(connected)
			return connected, partialRoots, contextIncomplete, nil
		}

		// Only keep out-of-window backfilled siblings for threads that actually
		// carry a resolution under fold=true (where foldResolvedThreadsExcept
		// immediately collapses them to root or root+conclusion and records
		// folded_count). Unresolved threads keep only `connected` so a small
		// --limit page is not inflated with unrequested sibling replies.
		resolvedAffected := make(map[string]struct{})
		for id, c := range expandedByID {
			if !c.ResolvedAt.Valid {
				continue
			}
			if rootID, ok := commentRootID(id, expandedByID); ok {
				if _, affected := affectedRoots[rootID]; affected {
					resolvedAffected[rootID] = struct{}{}
				}
			}
		}
		out := make([]db.Comment, 0, len(expandedByID))
		for id, c := range expandedByID {
			if _, inConnected := connectedIDs[id]; inConnected {
				out = append(out, c)
				continue
			}
			if rootID, ok := commentRootID(id, expandedByID); ok {
				if _, keepForFold := resolvedAffected[rootID]; keepForFold {
					out = append(out, c)
				}
			}
		}
		sortCommentsChronologically(out)
		if len(partialRoots) == 0 {
			partialRoots = nil
		}
		return out, partialRoots, contextIncomplete, nil
	}

	sortCommentsChronologically(connected)
	if len(partialRoots) == 0 {
		partialRoots = nil
	}
	return connected, partialRoots, contextIncomplete, nil
}

// keepValidListCommentChains retains comments whose parent chain either reaches
// a true root (parent_id IS NULL) inside byID or stops at a verified same-tenant
// comment where the ancestor depth/row budget halted expansion (returned in
// budgetHeads). Chains that loop or reference a missing/cross-tenant parent in
// brokenParents are pruned.
func keepValidListCommentChains(byID map[string]db.Comment, brokenParents map[string]struct{}) ([]db.Comment, map[string]struct{}) {
	verdictByID := make(map[string]bool, len(byID))
	budgetHeads := make(map[string]struct{})

	for id := range byID {
		if _, decided := verdictByID[id]; decided {
			continue
		}
		var path []string
		visited := make(map[string]struct{})
		verdict := false
		for cur := id; ; {
			if v, decided := verdictByID[cur]; decided {
				verdict = v
				break
			}
			if _, loop := visited[cur]; loop {
				break
			}
			c, present := byID[cur]
			if !present {
				break
			}
			visited[cur] = struct{}{}
			path = append(path, cur)
			if !c.ParentID.Valid {
				verdict = true
				break
			}
			pid := uuidToString(c.ParentID)
			if _, haveParent := byID[pid]; !haveParent {
				if _, broken := brokenParents[pid]; !broken {
					verdict = true
					budgetHeads[cur] = struct{}{}
				}
				break
			}
			cur = pid
		}
		for _, p := range path {
			verdictByID[p] = verdict
		}
	}

	out := make([]db.Comment, 0, len(byID))
	for id, c := range byID {
		if verdictByID[id] {
			out = append(out, c)
		}
	}
	return out, budgetHeads
}

// addMissingCommentDescendants walks every affected thread breadth-first. It
// returns false when the remaining context budget or depth bound cannot prove
// all affected threads complete; callers then drop those threads as one unit.
func addMissingCommentDescendants(
	ctx context.Context,
	q *db.Queries,
	issueID, workspaceID pgtype.UUID,
	byID map[string]db.Comment,
	affectedRoots map[string]struct{},
	through db.Comment,
	added *int,
) (bool, error) {
	return addMissingCommentDescendantsWithBudget(ctx, q, issueID, workspaceID, byID, affectedRoots, through, added, commentThreadContextBudget)
}

func addMissingCommentDescendantsWithBudget(
	ctx context.Context,
	q *db.Queries,
	issueID, workspaceID pgtype.UUID,
	byID map[string]db.Comment,
	affectedRoots map[string]struct{},
	through db.Comment,
	added *int,
	budget int,
) (bool, error) {
	frontier := make(map[string]string, len(affectedRoots)) // comment id -> root id
	for rootID := range affectedRoots {
		frontier[rootID] = rootID
	}

	// Every returned child is unique in a tree walk. The scan budget includes
	// rows already present in the window plus the remaining add budget, so all
	// descendant queries together inspect at most the response bound (+1 probe).
	scanBudget := len(byID) + budget - *added
	for depth := 0; depth <= commentThreadMaxDepth; depth++ {
		parentKeys := make([]string, 0, len(frontier))
		for id := range frontier {
			parentKeys = append(parentKeys, id)
		}
		sort.Strings(parentKeys)

		parentIDs := make([]pgtype.UUID, len(parentKeys))
		for i, id := range parentKeys {
			parentIDs[i] = byID[id].ID
		}

		rows, err := q.ListChildCommentsForParents(ctx, db.ListChildCommentsForParentsParams{
			ParentIds:   parentIDs,
			IssueID:     issueID,
			WorkspaceID: workspaceID,
			ThroughAt:   through.CreatedAt,
			ThroughID:   through.ID,
			RowLimit:    int32(scanBudget + 1),
		})
		if err != nil {
			return false, err
		}
		if len(rows) == 0 {
			return true, nil
		}
		if len(rows) > scanBudget || depth == commentThreadMaxDepth {
			return false, nil
		}
		scanBudget -= len(rows)

		next := make(map[string]string, len(rows))
		for _, row := range rows {
			parentID := uuidToString(row.ParentID)
			rootID, ok := frontier[parentID]
			if !ok {
				// The query is constrained to frontier parent ids, so this is
				// defensive fail-closed handling for malformed query output.
				return false, nil
			}
			id := uuidToString(row.ID)
			next[id] = rootID
			if _, exists := byID[id]; exists {
				continue
			}
			if *added >= budget {
				return false, nil
			}
			byID[id] = row
			*added = *added + 1
		}
		frontier = next
	}
	return false, nil
}

// dropCommentThreads removes every comment whose root is in roots. It is used
// only after a bounded descendant walk could not prove the affected threads
// complete.
func dropCommentThreads(byID map[string]db.Comment, roots map[string]struct{}) {
	for id := range byID {
		rootID, ok := commentRootID(id, byID)
		if !ok {
			delete(byID, id)
			continue
		}
		if _, drop := roots[rootID]; drop {
			delete(byID, id)
		}
	}
}

func commentRootID(id string, byID map[string]db.Comment) (string, bool) {
	seen := make(map[string]struct{})
	for current := id; ; {
		if _, loop := seen[current]; loop {
			return "", false
		}
		seen[current] = struct{}{}

		comment, ok := byID[current]
		if !ok {
			return "", false
		}
		if !comment.ParentID.Valid {
			return current, true
		}
		current = uuidToString(comment.ParentID)
	}
}

func sortCommentsChronologically(comments []db.Comment) {
	sort.Slice(comments, func(i, j int) bool {
		if !comments[i].CreatedAt.Time.Equal(comments[j].CreatedAt.Time) {
			return comments[i].CreatedAt.Time.Before(comments[j].CreatedAt.Time)
		}
		return bytes.Compare(comments[i].ID.Bytes[:], comments[j].ID.Bytes[:]) < 0
	})
}

// keepRootConnected returns only the comments whose parent chain terminates at a
// root (parent_id IS NULL) inside the set.
//
// A comment whose chain leaves the set, loops, or dead-ends is unrenderable: the
// UI needs a top-level card to hang the thread from. Dropping such a comment also
// drops its descendants, because their chains run through it and therefore fail
// the same test — no separate descendant pass is needed.
//
// The walk is bounded by the visited set, so a cycle in stored data terminates
// instead of hanging. Real cycles are impossible via the write path, but a graph
// walk over stored data should never assume that.
func keepRootConnected(byID map[string]db.Comment) []db.Comment {
	connected := make(map[string]bool, len(byID))

	for id := range byID {
		if _, decided := connected[id]; decided {
			continue
		}
		var path []string
		visited := make(map[string]struct{})
		verdict := false
		for cur := id; ; {
			if v, decided := connected[cur]; decided {
				verdict = v
				break
			}
			if _, loop := visited[cur]; loop {
				break // cycle: nothing on this path reaches a root
			}
			c, present := byID[cur]
			if !present {
				break // chain leaves the set
			}
			visited[cur] = struct{}{}
			path = append(path, cur)
			if !c.ParentID.Valid {
				verdict = true // a real root, inside the set
				break
			}
			cur = uuidToString(c.ParentID)
		}
		for _, p := range path {
			connected[p] = verdict
		}
	}

	out := make([]db.Comment, 0, len(byID))
	for id, c := range byID {
		if connected[id] {
			out = append(out, c)
		}
	}
	return out
}

type CreateCommentRequest struct {
	RuntimeOriginatorMode     string   `json:"runtime_originator_mode"`
	RuntimeOriginatorAgentIDs []string `json:"runtime_originator_agent_ids"`
	// RuntimeSourceTaskIDs pins a sticky "current task" continuation to the
	// run the member picked in the popover (agent id → that run's task id).
	// Sticky-only: an explicit requester override ignores it.
	RuntimeSourceTaskIDs map[string]string `json:"runtime_source_task_ids"`
	// Content is the comment body. With Question it is the optional text shown
	// above the card; the server appends the question's Markdown rendering.
	Content          string   `json:"content"`
	Type             string   `json:"type"`
	ParentID         *string  `json:"parent_id"`
	AttachmentIDs    []string `json:"attachment_ids"`
	SuppressAgentIDs []string `json:"suppress_agent_ids"`
	// SteerTaskIDs are the running turns the author chose to add this comment
	// to, instead of starting a follow-up run for their agents. A turn that
	// has ended, or cannot take additional input, is never swapped for another
	// one: its agent keeps the normal trigger.
	SteerTaskIDs []string `json:"steer_task_ids"`
	// Steer adds the comment to the current running turn of every recipient
	// that has no turn in SteerTaskIDs, with the same fallback.
	Steer bool `json:"steer"`
	// Question makes the comment an agent question card (MUL-7067). Only an
	// agent posting from its task token may set it.
	Question *agentquestion.Payload `json:"question,omitempty"`
	// ReplyActions attaches 1..3 built-in one-click issue actions below an
	// agent's reply (MUL-11939). Only an agent run may set it.
	ReplyActions []replyaction.Action `json:"reply_actions,omitempty"`
}

type CommentTriggerPreviewRequest struct {
	Content          string  `json:"content"`
	ParentID         *string `json:"parent_id"`
	EditingCommentID *string `json:"editing_comment_id"`
}

type CommentTriggerPreviewResponse struct {
	Agents []CommentTriggerAgentResponse `json:"agents"`
	// Blocked lists explicit @agent / @squad mentions that will NOT trigger if
	// this comment is posted as-is (MUL-4525 §2). Additive: old clients ignore
	// it. It lets the composer warn before sending instead of the user only
	// discovering the silent no-op afterwards. Like trigger_outcomes, it also
	// carries a refused implicit route, with Source set.
	Blocked []CommentTriggerOutcome `json:"blocked,omitempty"`
}

type CommentTriggerAgentResponse struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	AvatarURL *string `json:"avatar_url,omitempty"`
	Source    string  `json:"source"`
	Reason    string  `json:"reason"`
}

type commentAgentTriggerSource string

const (
	commentTriggerSourceIssueAssignee      commentAgentTriggerSource = "issue_assignee"
	commentTriggerSourceMentionAgent       commentAgentTriggerSource = "mention_agent"
	commentTriggerSourceMentionSquadLeader commentAgentTriggerSource = "mention_squad_leader"
	commentTriggerSourceThreadParent       commentAgentTriggerSource = "thread_parent"
	commentTriggerSourceConversation       commentAgentTriggerSource = "conversation_continuation"
)

type commentAgentTrigger struct {
	RuntimeRequester    pgtype.UUID
	RuntimeSourceTaskID pgtype.UUID
	Agent               db.Agent
	Source              commentAgentTriggerSource
	Squad               *db.Squad
	AlreadyPending      bool
	// NonLeaderAgentReply marks an agent comment routed back to a squad leader
	// from worker context. The worker need not be a squad member. Completion may
	// replay it only if creation recorded it as a planned input.
	NonLeaderAgentReply bool
}

type commentTriggerComputeOptions struct {
	ThreadCommentID         pgtype.UUID
	ExcludeTriggerCommentID pgtype.UUID
	// AuthoringTaskID is the server-trusted task that wrote an agent comment.
	// It lets a worker result continue the exact guest squad-leader delegation
	// without guessing from squad membership or the issue assignee.
	AuthoringTaskID pgtype.UUID
	// OriginatorUserID is the top-of-chain human user id for this trigger
	// (MUL-3963). Only consulted for AGENT actors — canInvokeAgent judges A2A
	// by the originator, not the immediate agent principal. Members are their
	// own originator so this may be empty for member-authored triggers.
	OriginatorUserID string
	// handoffPlan collects the squad handoffs this comment records once its
	// routing is enqueued. Nil for previews, which must not record anything.
	handoffPlan *squadHandoffPlan
}

func commentAgentTriggerReason(trigger commentAgentTrigger) string {
	switch trigger.Source {
	case commentTriggerSourceIssueAssignee:
		return "Current issue assignment will trigger this agent."
	case commentTriggerSourceMentionAgent:
		return "This agent was mentioned in the comment."
	case commentTriggerSourceMentionSquadLeader:
		return "A mentioned squad will trigger its leader."
	case commentTriggerSourceThreadParent:
		return "This reply will trigger the parent comment's author."
	case commentTriggerSourceConversation:
		return "This follow-up will continue the recent agent conversation."
	default:
		return "This comment will trigger this agent."
	}
}

func (h *Handler) commentAgentTriggerToResponse(trigger commentAgentTrigger) CommentTriggerAgentResponse {
	return CommentTriggerAgentResponse{
		ID:        uuidToString(trigger.Agent.ID),
		Name:      trigger.Agent.Name,
		AvatarURL: h.resolveAvatarURLPtr(textToPtr(trigger.Agent.AvatarUrl)),
		Source:    string(trigger.Source),
		Reason:    commentAgentTriggerReason(trigger),
	}
}

func (h *Handler) PreviewCommentTriggers(w http.ResponseWriter, r *http.Request) {
	issueID := chi.URLParam(r, "id")
	issue, ok := h.loadIssueForUser(w, r, issueID)
	if !ok {
		return
	}

	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	var req CommentTriggerPreviewRequest
	if !decodeCommentRequest(w, r, &req) {
		return
	}

	var editingComment *db.Comment
	var opts commentTriggerComputeOptions
	if req.EditingCommentID != nil {
		editingID, ok := parseUUIDOrBadRequest(w, *req.EditingCommentID, "editing_comment_id")
		if !ok {
			return
		}
		comment, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
			ID:          editingID,
			WorkspaceID: issue.WorkspaceID,
		})
		if err != nil || uuidToString(comment.IssueID) != uuidToString(issue.ID) {
			writeError(w, http.StatusBadRequest, "invalid editing comment")
			return
		}
		editingComment = &comment
		opts.ExcludeTriggerCommentID = editingID
	}

	var parentID pgtype.UUID
	if req.ParentID != nil {
		parentID, ok = parseUUIDOrBadRequest(w, *req.ParentID, "parent_id")
		if !ok {
			return
		}

		if editingComment != nil && uuidToString(parentID) != uuidToString(editingComment.ParentID) {
			writeError(w, http.StatusBadRequest, "parent_id does not match editing comment")
			return
		}
	} else if editingComment != nil && editingComment.ParentID.Valid {
		parentID = editingComment.ParentID
	}

	var parentComment *db.Comment
	if parentID.Valid {
		parent, err := h.Queries.GetComment(r.Context(), parentID)
		if err != nil || uuidToString(parent.IssueID) != uuidToString(issue.ID) {
			writeError(w, http.StatusBadRequest, "invalid parent comment")
			return
		}
		parentComment = &parent
	}

	// Normalize with the SAME entry point CreateComment/UpdateComment apply
	// before persisting (sanitizeNullBytes), so the preview computes triggers on
	// the exact content that will be stored and enqueued on submit. Otherwise a
	// mention hidden behind a byte the DB strips (e.g. a NUL inside
	// mention://agent/<uuid>) reads as inert in preview but enqueues the agent on
	// submit — a preview/side-effect divergence (GH #5388 review).
	content := sanitizeNullBytes(req.Content)
	if content == "" {
		writeJSON(w, http.StatusOK, CommentTriggerPreviewResponse{Agents: []CommentTriggerAgentResponse{}})
		return
	}

	actorType, actorID := h.resolveActor(r, userID, uuidToString(issue.WorkspaceID))
	opts.OriginatorUserID = h.invokeOriginatorFromRequest(r, actorType, actorID)
	if actorType == "agent" {
		opts.AuthoringTaskID = h.commentSourceTaskID(r)
	}
	triggers, targets := h.computeCommentAgentTriggers(r.Context(), issue, content, parentComment, actorType, actorID, opts)
	// Mirrors the submit path's fallback for mentions already refused here.
	// A refusal that only enqueue can find (project access) is not previewed.
	if len(triggers) == 0 && mentionTargetsAllRefused(targets) {
		triggers = h.agentCommentFallbackTriggers(r.Context(), issue, content, parentComment, actorType, actorID, opts)
	}
	resp := CommentTriggerPreviewResponse{
		Agents:  make([]CommentTriggerAgentResponse, 0, len(triggers)),
		Blocked: commentBlockedTargetOutcomes(targets),
	}
	for _, trigger := range triggers {
		resp.Agents = append(resp.Agents, h.commentAgentTriggerToResponse(trigger))
	}
	writeJSON(w, http.StatusOK, resp)
}

// taskCoversReplyParent reports whether parentID is a comment this task is
// authorized to reply under. A comment-triggered task may reply to its trigger
// comment OR to any earlier comment that was folded into the same run while it
// was still queued (coalesced_comment_ids). A coalesced run answers each root
// thread it covered inside that thread, so its replies legitimately target
// those threads' comments — not just the trigger (MUL-4348 per-thread fan-out).
//
// Every other parent on the task's own issue is still rejected: this is the
// defense against resumed-session --parent drift and cross-thread misplacement.
// The allow-list is exactly the set the run was given to answer, so it cannot
// reach arbitrary comments.
func taskCoversReplyParent(task db.AgentTaskQueue, parentID pgtype.UUID) bool {
	if !parentID.Valid {
		return false
	}
	target := uuidToString(parentID)
	if task.TriggerCommentID.Valid && uuidToString(task.TriggerCommentID) == target {
		return true
	}
	for _, id := range task.CoalescedCommentIds {
		if id.Valid && uuidToString(id) == target {
			return true
		}
	}
	return false
}

func (h *Handler) CreateComment(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	issueID := chi.URLParam(r, "id")
	issue, ok := h.loadIssueForUser(w, r, issueID)
	if !ok {
		return
	}

	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	var req CreateCommentRequest
	if !decodeCommentRequest(w, r, &req) {
		return
	}

	// Strip bytes PostgreSQL's TEXT column rejects before the empty check. The
	// case reachable over the JSON API is an embedded NUL (0x00, SQLSTATE
	// 22021) that survives a JSON round trip; sanitizeNullBytes also drops
	// invalid UTF-8 as defense-in-depth. A stray such byte in agent-written
	// content (notably via --content-file) otherwise fails the INSERT with an
	// opaque 500 the CLI renders as "server unavailable" and retries forever —
	// the plausible cause of GH #5388. Mirrors the skill-import sanitization;
	// normalizing first means all-NUL content is correctly treated as empty.
	req.Content = sanitizeNullBytes(req.Content)
	var questionJSON []byte
	if req.Question != nil {
		question, encoded, ok := normalizeCommentQuestion(w, req.Question, req.Content)
		if !ok {
			return
		}
		questionJSON = encoded
		req.Content = agentquestion.RenderQuestion(question)
		if req.Type != "" && req.Type != "comment" {
			writeError(w, http.StatusBadRequest, "a question must be a comment")
			return
		}
	}
	if req.Content == "" {
		writeError(w, http.StatusBadRequest, "content is required")
		return
	}
	if writeIfFieldTooLong(w, fieldlimit.CheckCommentContent(req.Content, "")) {
		return
	}
	if req.Type == "" {
		req.Type = "comment"
	}
	// Validate rather than letting the DB CHECK reject it: an unknown type
	// previously surfaced as a 500 on a constraint violation, which reads as a
	// server fault for what is plainly bad input. This is also the explicit
	// refusal of a client trying to author a machine-written kind (MUL-5465
	// review): a member must not be able to post a comment that renders as
	// something the system generated.
	if !isClientAuthorableCommentType(req.Type) {
		writeError(w, http.StatusBadRequest, "invalid comment type")
		return
	}

	var parentID pgtype.UUID
	var parentComment *db.Comment
	if req.ParentID != nil {
		var parsed pgtype.UUID
		parsed, ok = parseUUIDOrBadRequest(w, *req.ParentID, "parent_id")
		if !ok {
			return
		}
		parentID = parsed
		parent, err := h.Queries.GetComment(r.Context(), parentID)
		if err != nil || uuidToString(parent.IssueID) != uuidToString(issue.ID) {
			writeError(w, http.StatusBadRequest, "invalid parent comment")
			return
		}
		parentComment = &parent
	}

	attachmentIDs, ok := parseUUIDSliceOrBadRequest(w, req.AttachmentIDs, "attachment_ids")
	if !ok {
		return
	}
	suppressAgentIDs, ok := parseUUIDSliceOrBadRequest(w, req.SuppressAgentIDs, "suppress_agent_ids")
	if !ok {
		return
	}
	steerTaskIDs, ok := parseUUIDSliceOrBadRequest(w, req.SteerTaskIDs, "steer_task_ids")
	if !ok {
		return
	}
	// Determine author identity: agent (via X-Agent-ID header) or member.
	authorType, authorID := h.resolveActor(r, userID, uuidToString(issue.WorkspaceID))
	if questionJSON != nil && authorType != "agent" {
		writeError(w, http.StatusForbidden, "only an agent run can ask a question")
		return
	}
	var replyActionsJSON []byte
	if len(req.ReplyActions) > 0 {
		if authorType != "agent" {
			writeError(w, http.StatusForbidden, "only an agent run can attach reply actions")
			return
		}
		if req.Type != "comment" {
			writeError(w, http.StatusBadRequest, "reply actions can only be attached to a comment")
			return
		}
		encoded, ok := h.normalizeAndValidateReplyActions(w, r, issue, req.ReplyActions)
		if !ok {
			return
		}
		replyActionsJSON = encoded
	}
	if h.refuseGuestMention(w, r, uuidToString(issue.WorkspaceID), userID, authorType, req.Content) {
		return
	}

	routing, ok := parseCommentRuntimeRouting(w, r, req.RuntimeOriginatorMode, req.RuntimeOriginatorAgentIDs, authorType, authorID)
	if !ok {
		return
	}
	sourceTasks, ok := parseRuntimeSourceTaskIDs(w, r, req.RuntimeSourceTaskIDs, authorType)
	if !ok {
		return
	}
	if !h.validateCommentRuntimeSourceTasks(w, r, issue, sourceTasks) {
		return
	}
	// Picks are per-agent: a comment may pin one agent's continuation to its
	// current task while routing another agent through the member's own
	// runtime. Each map applies only to the agents it names.
	if len(sourceTasks) > 0 {
		routing.sourceTasks = sourceTasks
	}

	// A member's explicit skill selection cannot ride the running-turn channel:
	// the text-only injection cannot invoke a skill, so the comment needs a
	// turn of its own. Attachments ride fine: the composer inlines each one's
	// `/api/attachments/<id>/download` markdown into the content — the same
	// reference shape the channel ingest uses — and the claim response carries
	// structured metadata, so the running turn receives the references plus
	// download instructions instead of silently losing files.
	steer := commentSteerRequest{TaskIDs: steerTaskIDs, All: req.Steer}
	if authorType == "member" && util.HasActiveSkillRef(req.Content) {
		steer = commentSteerRequest{}
	}

	// sourceTaskID captures the agent's currently-executing task when it posts
	// via the CLI (X-Task-ID header). Stamping it on the comment row keeps the
	// originator inheritance chain (resolveOriginatorFromTriggerComment →
	// comment.source_task_id → parent task's originator_user_id) intact across
	// an agent→agent hop. Without this stamp, a private squad leader's
	// worker-agent whose completion wakes the leader via
	// routeAssignedSquadLeaderFallback can't pass canInvokeAgent — the worker's
	// task originator is unattributed, effectiveUser resolves to "", and the
	// private-agent gate denies the wake (MUL-4015).
	//
	// The header is NOT client-chosen: the auth middleware deletes any
	// client-supplied X-Agent-ID / X-Task-ID and re-stamps both from the mat_
	// token's own row (MUL-3428). So the stamp always records the authoring
	// agent's own run.
	//
	// It is deliberately NOT scoped to that run's own issue (MUL-6490 / GH
	// #7328). A run that legitimately comments on ANOTHER issue — the ordinary
	// "agent creates issue Y, then coordinates there" flow — used to persist a
	// NULL lineage, so the run that comment woke resolved as unattributed and
	// every @mention / assign / sub-issue inside it hit invocation_not_allowed,
	// even though the SAME delegation had just succeeded on the originating
	// issue. Propagating the chain is monotonic: it can only carry the human
	// this run ALREADY acts for, and every hop still re-runs canInvokeAgent
	// against that same human, so the admissible set stays a subset of what that
	// human could trigger directly. What must never happen is SUBSTITUTING a
	// human — an owner fallback, or adopting the target issue's own originator —
	// because that borrows a different person's authority; those stay rejected.
	//
	// Consumers that genuinely need "the authoring run is working on THIS issue"
	// keep that check next to their own rule instead: the reply-parent /
	// no_action guards below, and autopilotDelegationAuthority's lineage
	// verification (MUL-4857).
	var sourceTaskID pgtype.UUID
	if authorType == "agent" {
		if task, ok := taskFromRequestHeader(r, h.Queries); ok {
			// Defense against resumed-session drift: when an agent posts from
			// inside a comment-triggered task AND the comment is being posted on
			// that same issue, the parent_id must exactly match the task's
			// trigger comment. Resumed Claude sessions otherwise carry forward a
			// previous turn's --parent UUID and silently misplace the reply.
			//
			// The task.IssueID scope is important: the CLI stamps X-Task-ID on
			// every request, so an agent legitimately commenting on a different
			// issue must not be blocked by its current task's trigger.
			// Assignment-triggered tasks (no TriggerCommentID) are also
			// unaffected.
			if task.IssueID.Valid && uuidToString(task.IssueID) == uuidToString(issue.ID) {
				if task.TriggerCommentID.Valid {
					if !taskCoversReplyParent(task, parentID) {
						// Keep this error actionable for agents (MUL-4417 / GH #5266).
						// The two rejections need different copy. A resumed
						// session carrying a previous turn's --parent forward
						// (GH #6264) did NOT ask for a top-level comment, and
						// telling it that it did sends it looking for a
						// new-thread opt-in instead of simply correcting the
						// parent it already passed.
						fix := "set parent_id (--parent) to " + uuidToString(task.TriggerCommentID) + " or a coalesced comment id"
						msg := "comment-triggered tasks cannot create top-level comments; " + fix
						if parentID.Valid {
							msg = "parent_id " + uuidToString(parentID) + " is not a comment this task may reply under; " + fix
						}
						writeError(w, http.StatusConflict, msg)
						return
					}
				}
				noAction, checkErr := service.HasSquadLeaderNoActionEvaluationForTask(r.Context(), h.Queries, task)
				if checkErr != nil {
					slog.Warn("checking squad leader no_action evaluation failed", append(logger.RequestAttrs(r),
						"error", checkErr,
						"task_id", uuidToString(task.ID),
						"issue_id", issueID,
					)...)
				} else if noAction {
					writeError(w, http.StatusConflict, "squad leader recorded no_action; comments are not allowed for this task")
					return
				}
			}
			sourceTaskID = task.ID
		}
	}

	// NOTE: Comment content is stored as Markdown source. XSS is handled at the
	// rendering layer (rehype-sanitize) and at the editor layer
	// (@tiptap/markdown with html:false). Running an HTML sanitizer here would
	// entity-encode Markdown syntax characters (>, ", &, <) and corrupt the
	// source. See issue #1303 / discussion in MUL-1119, MUL-1125.

	// parent_id stores the exact comment being replied to. Thread-level behavior
	// (for example auto-unresolving a resolved thread) resolves the root
	// separately so storing a reply-to-reply does not destroy the direct-parent
	// signal used by trigger decisions.
	var rootComment *db.Comment
	if parentID.Valid {
		if root, err := h.Queries.GetThreadRoot(r.Context(), db.GetThreadRootParams{
			CommentID:   parentID,
			WorkspaceID: issue.WorkspaceID,
		}); err == nil {
			rootComment = &root
		}
	}

	// Idempotency is checked after every guard above, so a replay is only
	// served to a request that would itself be allowed to post the comment.
	idem, ok := commentIdempotencyFromRequest(w, r, issue, parentID, req.Type, authorType, authorID)
	if !ok {
		return
	}
	if h.replayIdempotentComment(w, r, idem) {
		return
	}

	var actorSource, actorSourceLabel pgtype.Text
	if r.Header.Get("X-Actor-Source") == "mcp" {
		actorSource = pgtype.Text{String: "mcp", Valid: true}
		if label := strings.TrimSpace(middleware.MCPClientLabelFromContext(r.Context())); label != "" {
			actorSourceLabel = pgtype.Text{String: label, Valid: true}
		}
	}

	scanned, commentSaved := h.scanCommentWrite(r.Context(), issue.WorkspaceID, CommentWrite{
		Content:      req.Content,
		Question:     questionJSON,
		MaxRunes:     fieldlimit.CommentContentMaxChars,
		AgentWritten: authorType == "agent",
	}, false)
	createParams := db.CreateCommentParams{
		ID:               dbid.NewV7(),
		IssueID:          issue.ID,
		WorkspaceID:      issue.WorkspaceID,
		AuthorType:       authorType,
		AuthorID:         parseUUID(authorID),
		Content:          scanned.Content,
		Type:             req.Type,
		ParentID:         parentID,
		SourceTaskID:     sourceTaskID,
		ActorSource:      actorSource,
		ActorSourceLabel: actorSourceLabel,
		// The author's "don't start" choices outlive this call: completion
		// replay skips the agents it names.
		SuppressedAgentIds: suppressAgentIDs,
		Question:           scanned.Question,
		ReplyActions:       replyActionsJSON,
	}
	var created db.CreateCommentRow
	var err error
	if len(attachmentIDs) > 0 {
		// A comment and the attachments it was posted with are one visible
		// change, and one database outcome. Committing the comment first leaves
		// a window in which it can gain a reply and be deleted into a
		// tombstone, and the link would then bind uploaded objects to that
		// placeholder — invisible, and missed by the prune's storage cleanup
		// (#8296 review). Inside this transaction the row is not yet visible to
		// a delete, so there is no window at all. Mirrors the attachment-set
		// edit in UpdateComment.
		//
		// Ownerless uploads are locked before the issue, matching issue updates.
		// Existing issue attachments are locked only after CreateComment takes
		// the issue: the issue -> comment -> child order shared with deletion.
		// Keeping those two sets separate avoids inverting either lock order.
		// Both sets stay pinned until the comment and its bindings commit.
		tx, beginErr := h.beginWakeupWrite(r.Context())
		if beginErr != nil {
			slog.Warn("create comment failed", append(logger.RequestAttrs(r), "error", beginErr, "issue_id", issueID)...)
			writeError(w, http.StatusInternalServerError, "failed to create comment")
			return
		}
		defer tx.Rollback(r.Context())
		qtx := h.Queries.WithTx(tx)
		// The receipt is claimed before anything else is locked, so a
		// same-key retry waits here holding nothing.
		err = idem.claim(r.Context(), qtx, createParams.ID)
		var unboundIDs []pgtype.UUID
		if err == nil {
			unboundIDs, err = qtx.LockUnboundAttachmentsForCommentLink(r.Context(), db.LockUnboundAttachmentsForCommentLinkParams{
				WorkspaceID:   issue.WorkspaceID,
				AttachmentIds: attachmentIDs,
				UploaderType:  authorType,
				UploaderID:    parseUUID(authorID),
			})
		}
		if err == nil {
			created, err = qtx.CreateComment(r.Context(), createParams)
		}
		if err == nil {
			var missing pgtype.UUID
			missing, err = lockCommentAttachments(r.Context(), qtx, issue.WorkspaceID, issue.ID, attachmentIDs, unboundIDs)
			if err == nil && missing.Valid {
				writeError(w, http.StatusConflict, "attachment "+uuidToString(missing)+" is no longer available")
				return
			}
		}
		if err == nil {
			err = qtx.LinkAttachmentsToComment(r.Context(), db.LinkAttachmentsToCommentParams{
				CommentID:     created.ID,
				IssueID:       issue.ID,
				WorkspaceID:   issue.WorkspaceID,
				AttachmentIds: attachmentIDs,
				UploaderType:  authorType,
				UploaderID:    parseUUID(authorID),
			})
		}
		if err == nil {
			err = tx.Commit(r.Context())
		}
		if err != nil {
			// The answers below read again on a connection of their own.
			_ = tx.Rollback(r.Context())
		}
	} else {
		created, err = wakeupWrite(h, r, func(q *db.Queries) (db.CreateCommentRow, error) {
			if err := idem.claim(r.Context(), q, createParams.ID); err != nil {
				return db.CreateCommentRow{}, err
			}
			return q.CreateComment(r.Context(), createParams)
		})
	}
	if errors.Is(err, errCommentIdempotencyClaimed) {
		// A concurrent request with the same key committed first. Its
		// transaction has finished, so its receipt is readable now.
		if !h.replayIdempotentComment(w, r, idem) {
			writeError(w, http.StatusConflict, "a request with this Idempotency-Key is still being processed; retry")
		}
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		// The issue was deleted, possibly while this waited for its row lock,
		// or the comment replied to was (CreateComment then writes nothing).
		if parentID.Valid {
			if _, getErr := h.Queries.GetComment(r.Context(), parentID); errors.Is(getErr, pgx.ErrNoRows) {
				if _, issueErr := h.Queries.GetIssue(r.Context(), issue.ID); issueErr == nil {
					writeError(w, http.StatusBadRequest, "invalid parent comment")
					return
				}
			}
		}
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	if err != nil {
		slog.Warn("create comment failed", append(logger.RequestAttrs(r), "error", err, "issue_id", issueID)...)
		writeError(w, http.StatusInternalServerError, "failed to create comment")
		return
	}
	comment := created.Comment()
	if commentSaved != nil {
		commentSaved(r.Context(), comment)
	}

	// Fetch linked attachments so the response includes them.
	groupedAtt := h.groupAttachments(r, []pgtype.UUID{comment.ID})
	resp := commentToResponse(comment, nil, groupedAtt[uuidToString(comment.ID)])
	if comment.SourceTaskID.Valid && !comment.DeletedAt.Valid {
		resp.SourceTaskRuntime = h.loadCommentSourceTaskRuntimes(r.Context(), issue.WorkspaceID, []db.Comment{comment})[uuidToString(comment.SourceTaskID)]
	}
	h.decorateCommentReplyAction(r, uuidToString(issue.WorkspaceID), &resp)
	resp.IssueRevision = created.IssueRevision
	slog.Info("comment created", append(logger.RequestAttrs(r), "comment_id", uuidToString(comment.ID), "issue_id", issueID)...)
	createdPayload := map[string]any{
		"comment":             resp,
		"issue_title":         issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType),
		"issue_assignee_id":   uuidToPtr(issue.AssigneeID),
		"issue_status":        issue.Status,
		"issue_revision":      created.IssueRevision,
	}
	service.AddCommentIssueTouch(createdPayload, created.IssueUpdatedAt, created.IssueLastActivityAt)
	h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), authorType, authorID, createdPayload)

	// A reply in a resolved thread re-opens it. Done after CreateComment commits
	// so the reply is visible regardless of the unresolve outcome. Shared with
	// the agent task path (TaskService.createAgentComment) — both reply paths
	// must keep the resolved root in sync.
	h.TaskService.AutoUnresolveThreadOnReply(r.Context(), rootComment, uuidToString(issue.WorkspaceID), authorType, authorID, h.wakeupSourceTaskID(r))

	originatorUserID := h.invokeOriginatorFromRequest(r, authorType, authorID)
	// The comment is already saved; a blocked mention must not fail the whole
	// request. Surface the per-target outcomes so the client can show partial
	// success instead of a silent no-op (MUL-4525 §2).
	outcomes, unrouted := h.triggerTasksForComment(r.Context(), issue, comment, parentComment, authorType, authorID, originatorUserID, suppressAgentIDs, steer, routing)
	resp.TriggerOutcomes = outcomes
	resp.NoAgentRoute = unrouted && h.commentMissedAgent(r.Context(), issue, parentComment, authorType, authorID)
	if !steer.empty() {
		applyCommentSupplements(&resp, h.listCommentSupplements(r.Context(), issue.WorkspaceID, []pgtype.UUID{comment.ID})[uuidToString(comment.ID)])
	}

	writeJSON(w, http.StatusCreated, resp)
}

// clientAuthorableCommentTypes is what POST /comments accepts. `status_change`
// and `system` are platform-generated narration, so a client claiming them
// would be forging system output; they are deliberately absent.
var clientAuthorableCommentTypes = map[string]struct{}{
	"comment":         {},
	"progress_update": {},
}

func isClientAuthorableCommentType(t string) bool {
	_, ok := clientAuthorableCommentTypes[t]
	return ok
}

// noteCommentPrefix marks a comment as a human-only note. A comment whose first
// whitespace-delimited token is this prefix (case-insensitive) is stored like
// any other comment but never triggers an agent.
const noteCommentPrefix = "/note"

// isNoteComment reports whether content opts out of agent triggering via the
// reserved /note prefix. The prefix must be the comment's first token, so
// "/note check expiry", "  /NOTE", and "/note" all match, while "/notes",
// "/ note", and "see foo/note" do not.
func isNoteComment(content string) bool {
	trimmed := strings.TrimLeft(content, " \t\r\n")
	firstToken := trimmed
	if i := strings.IndexFunc(trimmed, unicode.IsSpace); i >= 0 {
		firstToken = trimmed[:i]
	}
	return strings.EqualFold(firstToken, noteCommentPrefix)
}

// triggerTasksForComment resolves and enqueues the comment's agent triggers and
// returns the per-target outcomes for explicit @agent / @squad mentions
// (MUL-4525 §2): blocked mentions from resolution plus queued / coalesced /
// deferred / blocked from enqueue. UI-suppressed triggers (the user unchecked
// them) are removed before enqueue and produce no outcome.
//
// The second result flags a comment with no route. An empty outcome list alone
// cannot establish that, since implicit squad routes have no entry.
//
// steer names the running turns the author chose: a recipient whose chosen
// turn is still running receives this comment there instead of a follow-up run.
func (h *Handler) triggerTasksForComment(ctx context.Context, issue db.Issue, comment db.Comment, parentComment *db.Comment, actorType, actorID, originatorUserID string, suppressAgentIDs []pgtype.UUID, steer commentSteerRequest, routing ...commentRuntimeRouting) ([]CommentTriggerOutcome, bool) {
	if isNoteComment(comment.Content) {
		return nil, false
	}
	handoffPlan := &squadHandoffPlan{}
	triggers, targets := h.computeCommentAgentTriggers(ctx, issue, comment.Content, parentComment, actorType, actorID, commentTriggerComputeOptions{
		ExcludeTriggerCommentID: comment.ID,
		AuthoringTaskID:         comment.SourceTaskID,
		OriginatorUserID:        originatorUserID,
		handoffPlan:             handoffPlan,
	})
	triggers = filterSuppressedCommentAgentTriggers(triggers, suppressAgentIDs)
	if len(routing) > 0 {
		for i := range triggers {
			id := triggers[i].Agent.ID
			if !triggers[i].Agent.ShareRuntime && (len(routing[0].agents) == 0 || routing[0].agents[id]) {
				triggers[i].RuntimeRequester = routing[0].user
			}
			if sourceTaskID, ok := routing[0].sourceTasks[id]; ok && !triggers[i].Agent.ShareRuntime {
				triggers[i].RuntimeSourceTaskID = sourceTaskID
			}
		}
	}
	h.noteBlockedRuntimeTargets(ctx, issue, targets)
	triggers, steered := h.steerCommentAgentTriggers(ctx, issue, comment, actorType, actorID, originatorUserID, triggers, steer)
	enqueued := h.enqueueCommentAgentTriggers(ctx, issue, commentDeliverySource{Comment: comment, ActorType: actorType, ActorID: actorID, OriginatorUserID: originatorUserID}, triggers)
	for agentID, result := range steered {
		enqueued[agentID] = result
	}
	outcomes := commentTriggerOutcomes(targets, enqueued)
	if len(triggers) > 0 {
		coveredAgents := make(map[string]struct{}, len(targets))
		for _, t := range targets {
			if t.ExecAgentID != "" {
				coveredAgents[t.ExecAgentID] = struct{}{}
			}
		}
		for _, trigger := range triggers {
			agentID := uuidToString(trigger.Agent.ID)
			if _, ok := coveredAgents[agentID]; ok {
				continue
			}
			res, ok := enqueued[agentID]
			if !ok || res.status != DispatchBlocked {
				continue
			}
			switch res.reason {
			case ReasonAgentRuntimeRequired, ReasonRuntimeUnusable, ReasonRuntimeProfileMissing, ReasonRuntimeAccessDenied, ReasonProjectAccessBlocked:
				coveredAgents[agentID] = struct{}{}
				outcomes = append(outcomes, CommentTriggerOutcome{
					TargetType: "agent",
					TargetID:   agentID,
					Status:     res.status,
					ReasonCode: res.reason,
					Source:     trigger.Source,
				})
			}
		}
	}
	// An agent has nobody watching the blocked-mention response, so a hand-off
	// whose every named target was refused — at resolution (a mistyped id, an
	// archived agent) or at enqueue (no project access) — would otherwise wake
	// no one. Route it the way the same comment without those mentions would
	// go; the mention outcomes stay as they were. An agent already tried for a
	// mention is not tried again.
	if commentMentionsAllRefused(targets, outcomes, enqueued) {
		var fallback []commentAgentTrigger
		for _, trigger := range h.agentCommentFallbackTriggers(ctx, issue, comment.Content, parentComment, actorType, actorID, commentTriggerComputeOptions{
			ExcludeTriggerCommentID: comment.ID,
			AuthoringTaskID:         comment.SourceTaskID,
			OriginatorUserID:        originatorUserID,
			handoffPlan:             handoffPlan,
		}) {
			if _, tried := enqueued[uuidToString(trigger.Agent.ID)]; !tried {
				fallback = append(fallback, trigger)
			}
		}
		fallback = filterSuppressedCommentAgentTriggers(fallback, suppressAgentIDs)
		fallback, fallbackSteered := h.steerCommentAgentTriggers(ctx, issue, comment, actorType, actorID, originatorUserID, fallback, steer)
		for agentID, result := range h.enqueueCommentAgentTriggers(ctx, issue, commentDeliverySource{Comment: comment, ActorType: actorType, ActorID: actorID, OriginatorUserID: originatorUserID}, fallback) {
			enqueued[agentID] = result
		}
		for agentID, result := range fallbackSteered {
			enqueued[agentID] = result
		}
	}
	h.recordSquadHandoffs(ctx, issue, comment, handoffPlan, enqueued)
	if commentResultsTriggeredAgent(enqueued) {
		// An edit triggers again, so it is the edit that counts.
		h.archiveActorInboxOnAgentComment(ctx, uuidToString(issue.WorkspaceID), uuidToString(issue.ID), actorType, actorID, comment.UpdatedAt)
	}
	h.noteCommentInvocationDenied(ctx, issue, comment, outcomes)
	// Blocked mentions have their own diagnostic. Suppression, a question card,
	// direct handoffs to a person and a member talking to people intentionally
	// leave the agent queue empty.
	mentions := util.ParseMentions(comment.Content)
	toPeople := actorType == "member" && (util.HasMentionAll(mentions) || hasMemberMention(mentions))
	named := slices.ContainsFunc(targets, func(t commentMentionTarget) bool { return t.Source == "" })
	noAgentRoute := comment.Type == "comment" && len(comment.Question) == 0 && !toPeople &&
		!named && len(enqueued) == 0 && len(suppressAgentIDs) == 0 &&
		len(handoffPlan.records) == 0 && !handoffPlan.guestToPerson
	return outcomes, noAgentRoute
}

// commentMissedAgent reports whether an agent other than the author had a stake
// in a comment that reached no agent: the comment replies to that agent, or the
// issue is assigned to it (or to a squad it leads). Anything else, such as an
// agent's note on its own issue, was never going to reach one.
func (h *Handler) commentMissedAgent(ctx context.Context, issue db.Issue, parent *db.Comment, authorType, authorID string) bool {
	isAuthor := func(agentID pgtype.UUID) bool {
		return authorType == "agent" && uuidToString(agentID) == authorID
	}
	if parent != nil && parent.AuthorType == "agent" && !isAuthor(parent.AuthorID) {
		return true
	}
	switch issue.AssigneeType.String {
	case "agent":
		return !isAuthor(issue.AssigneeID)
	case "squad":
		squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
			ID: issue.AssigneeID, WorkspaceID: issue.WorkspaceID,
		})
		return err == nil && !isAuthor(squad.LeaderID)
	}
	return false
}

// noteBlockedRuntimeTargets leaves one system comment per agent refused for an
// unusable runtime, whoever authored the trigger — see noteRuntimeUnusable for
// why a human author gets one too. Deduped by agent so a comment naming both
// @Agent and the squad it leads produces a single notice.
//
// Called from the trigger path only. The resolver that produced these targets
// also runs for the composer preview, where writing a comment would be a side
// effect of typing.
func (h *Handler) noteBlockedRuntimeTargets(ctx context.Context, issue db.Issue, targets []commentMentionTarget) {
	var noted map[string]struct{}
	for _, t := range targets {
		if t.unusable == nil {
			continue
		}
		id := uuidToString(t.unusable.agent.ID)
		if _, done := noted[id]; done {
			continue
		}
		if noted == nil {
			noted = make(map[string]struct{}, 1)
		}
		noted[id] = struct{}{}
		h.noteRuntimeUnusable(ctx, issue, t.unusable.agent, t.unusable.verdict)
	}
}

func filterSuppressedCommentAgentTriggers(triggers []commentAgentTrigger, suppressAgentIDs []pgtype.UUID) []commentAgentTrigger {
	if len(triggers) == 0 || len(suppressAgentIDs) == 0 {
		return triggers
	}
	suppressed := make(map[string]struct{}, len(suppressAgentIDs))
	for _, id := range suppressAgentIDs {
		if id.Valid {
			suppressed[uuidToString(id)] = struct{}{}
		}
	}
	if len(suppressed) == 0 {
		return triggers
	}
	filtered := make([]commentAgentTrigger, 0, len(triggers))
	for _, trigger := range triggers {
		if _, ok := suppressed[uuidToString(trigger.Agent.ID)]; ok {
			continue
		}
		filtered = append(filtered, trigger)
	}
	return filtered
}

// commentEnqueueResult is the domain outcome of enqueuing ONE executing agent.
// execSquadID is the squad whose leader context the run actually carries (set
// only for a squad-leader execution), so a DIFFERENT squad that shares this
// leader can be reported honestly as coalesced rather than as if its own leader
// context ran.
type commentEnqueueResult struct {
	status          DispatchStatus
	reason          DispatchReasonCode
	execSquadID     string
	explicitRouting bool
}

// ReasonStaleRuntimePick mirrors dispatch.ReasonStaleRuntimePick: the picked
// run is stale, and the client asks for a re-selection.
const ReasonStaleRuntimePick = dispatch.ReasonStaleRuntimePick

// enqueueCommentAgentTriggers enqueues each resolved trigger (already deduped by
// executing agent) and returns the result keyed by executing agent id
// (MUL-4525 §2). Outcomes are later fanned from these to every explicit mention
// target that resolved to the agent, so coalescing a run never drops a named
// target's outcome. queued / coalesced / deferred are success-shaped (the run
// was handled, no duplicate task); only a real enqueue failure is blocked.
func (h *Handler) enqueueCommentAgentTriggers(ctx context.Context, issue db.Issue, source commentDeliverySource, triggers []commentAgentTrigger) map[string]commentEnqueueResult {
	results := make(map[string]commentEnqueueResult, len(triggers))
	record := func(trigger commentAgentTrigger, status DispatchStatus, reason DispatchReasonCode, explicitRouting bool) {
		execSquadID := ""
		if trigger.Squad != nil {
			execSquadID = uuidToString(trigger.Squad.ID)
		}
		results[uuidToString(trigger.Agent.ID)] = commentEnqueueResult{status: status, reason: reason, execSquadID: execSquadID, explicitRouting: explicitRouting}
	}
	for _, trigger := range triggers {
		status, reason, explicitRouting := h.resolveCommentTriggerEnqueue(ctx, issue, trigger, source)
		record(trigger, status, reason, explicitRouting)
	}
	return results
}

// resolveCommentTriggerEnqueue persists accepted input before attempting dispatch.
// Producers and background replay share a claim for the same comment revision.
// A queued task may merge input only at the same reviewed head; otherwise the
// durable record retains responsibility until delivery or withdrawal.
func (h *Handler) resolveCommentTriggerEnqueue(ctx context.Context, issue db.Issue, trigger commentAgentTrigger, source commentDeliverySource) (DispatchStatus, DispatchReasonCode, bool) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	comment := source.Comment
	triggerCommentID := comment.ID
	var actorID, originatorID pgtype.UUID
	if source.ActorID != "" {
		actorID = parseUUID(source.ActorID)
	}
	if source.OriginatorUserID != "" {
		originatorID = parseUUID(source.OriginatorUserID)
	}
	var runtimeRequesterID, runtimeSourceTaskID pgtype.UUID
	if !trigger.Agent.ShareRuntime {
		runtimeRequesterID = trigger.RuntimeRequester
		if !runtimeRequesterID.Valid {
			runtimeSourceTaskID = trigger.RuntimeSourceTaskID
		}
	}
	obligation, err := h.Queries.UpsertCommentDeliveryObligation(ctx, db.UpsertCommentDeliveryObligationParams{
		WorkspaceID: issue.WorkspaceID, CommentID: triggerCommentID, AgentID: trigger.Agent.ID,
		SourceRevision: comment.Revision, SourceContent: comment.Content,
		ActorType: source.ActorType, ActorID: actorID, OriginatorUserID: originatorID, AuthoringTaskID: comment.SourceTaskID,
		RuntimeRequesterUserID: runtimeRequesterID, RuntimeSourceTaskID: runtimeSourceTaskID,
	})
	if err != nil {
		slog.Error("persist comment input failed", "issue_id", uuidToString(issue.ID), "error", err)
		return DispatchBlocked, ReasonInternalError, false
	}
	obligation, err = h.Queries.TryClaimCommentDeliveryObligation(ctx, db.TryClaimCommentDeliveryObligationParams{
		WorkspaceID: issue.WorkspaceID, CommentID: triggerCommentID, AgentID: trigger.Agent.ID,
		CommentRevision: obligation.CommentRevision,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := h.Queries.GetCommentDeliveryObligation(ctx, db.GetCommentDeliveryObligationParams{
			WorkspaceID: issue.WorkspaceID, CommentID: triggerCommentID, AgentID: trigger.Agent.ID,
		}); err != nil {
			return DispatchBlocked, ReasonInternalError, false
		}
		return DispatchDeferred, ReasonDeferred, false
	}
	if err != nil {
		return DispatchBlocked, ReasonInternalError, false
	}
	defer h.releaseCommentDeliveryObligation(ctx, obligation)
	explicitRouting := obligation.RuntimeRequesterUserID.Valid || obligation.RuntimeSourceTaskID.Valid
	coverage, err := h.commentDeliveryCoverage(ctx, obligation)
	if err != nil {
		return DispatchDeferred, ReasonDeferred, explicitRouting
	}
	if coverage.Settled.Valid && coverage.Settled.Bool {
		if err := h.Queries.DeleteCommentDeliveryObligation(ctx, db.DeleteCommentDeliveryObligationParams{
			WorkspaceID: issue.WorkspaceID, CommentID: triggerCommentID, AgentID: trigger.Agent.ID, CommentRevision: obligation.CommentRevision,
		}); err != nil {
			return DispatchDeferred, ReasonDeferred, explicitRouting
		}
		return DispatchCoalesced, ReasonCoalesced, explicitRouting
	}
	if coverage.Planned {
		return DispatchDeferred, ReasonDeferred, explicitRouting
	}
	status, reason := h.dispatchClaimedCommentDelivery(ctx, obligation, issue, trigger)
	return status, reason, explicitRouting
}

func (h *Handler) resolveCommentTriggerEnqueueNow(ctx context.Context, issue db.Issue, trigger commentAgentTrigger, obligation db.CommentDeliveryObligation) (status DispatchStatus, reason DispatchReasonCode, retry bool) {
	triggerCommentID := obligation.CommentID
	// A run held for two-step verification is outside the pending slot, but a
	// further comment of the same person joins it rather than waiting twice.
	pending := trigger.AlreadyPending ||
		h.TaskService.HasHeldRunInThread(ctx, issue.ID, trigger.Agent.ID, triggerCommentID, obligation.OriginatorUserID)
	lostRace := false
	// A failed lookup must not turn a head-scoped merge into a wildcard.
	// No linked PR is the only lookup failure that permits an empty head.
	var headSha pgtype.Text
	headShaLoaded := false
	// Retry a merge/enqueue when the slot changes underneath it. If it remains
	// occupied, the caller's durable obligation carries the next attempt.
	const maxAttempts = 4
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if pending {
			if !headShaLoaded {
				sha, err := h.Queries.GetIssueReviewHeadSha(ctx, issue.ID)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return DispatchBlocked, ReasonInternalError, true
				}
				headSha = pgtype.Text{String: sha, Valid: sha != ""}
				headShaLoaded = true
			}
			// (a) Fold into a same-head QUEUED task. This is the ONLY path that
			// ATOMICALLY re-attributes the run (trigger / originator / accountable
			// / overlay / connected apps) to the folded comment, so a queued
			// winner must always come through here, never a bare planned append
			// (MUL-4302). HEAD-scoped so a DIFFERENT-head task is never folded
			// (TEN-356) — the merge misses and this falls through. The merge
			// reports HOW it resolved: coalesced on success; blocked on a
			// fail-closed / failed merge — never mislabeled as success (MUL-4525 §2).
			if status, reason, terminal := commentMergeTerminalOutcome(
				h.mergeCommentIntoPendingTask(ctx, issue, trigger, obligation, headSha),
			); terminal {
				return status, reason, reason == ReasonInternalError
			}
			// No same-head QUEUED row to fold into (merge missed). The two paths
			// resolve differently.
			if !lostRace && !trigger.NonLeaderAgentReply && !trigger.RuntimeRequester.Valid && !trigger.RuntimeSourceTaskID.Valid {
				// (b) AlreadyPending path: this comment arrived AFTER its task, so
				// it is newer than the task and completion reconcile covers it by
				// timestamp; MUL-4195 leaves the claimed task untouched. Defer to
				// the active task, or enqueue fresh if it has since finished.
				active, activeErr := h.hasActiveTaskForIssueAndAgent(ctx, issue.ID, trigger.Agent.ID, triggerCommentID)
				if status, reason, enqueueFresh := decidePostMergeMiss(active, activeErr); !enqueueFresh {
					return status, reason, reason == ReasonInternalError
				}
				// enqueueFresh → fall through to the enqueue below.
			} else {
				// (c) A worker reply needs a recorded obligation: unlike explicit
				// mentions, timestamp-only agent replies are not replayed (loop
				// safety). The same registration also covers a lost INSERT race,
				// where the losing comment can PREDATE the winner,
				// which completion reconcile's `created_at > since` window cannot
				// see. Register it as a planned (undelivered) input on a same-head
				// CLAIM-RECEIPT task (dispatched/running/waiting; queued is excluded
				// — it must fold through the atomic merge above), turning the drop
				// into a bounded follow-up (#5914, Elon round 2).
				registered, err := h.registerPlannedCommentForActiveTask(ctx, issue, trigger, obligation, headSha)
				if err != nil {
					slog.Warn("register planned comment failed",
						"issue_id", uuidToString(issue.ID), "agent_id", uuidToString(trigger.Agent.ID), "error", err)
					reason, retry := commentDeliveryEnqueueFailure(err)
					return DispatchBlocked, reason, retry
				}
				if registered {
					return DispatchDeferred, ReasonDeferred, false
				}
				// A different-head task cannot accept this input. Try a fresh
				// enqueue; a duplicate rechecks the slot before durable deferral.
			}
		}
		if err := h.enqueueSingleCommentTrigger(ctx, issue, obligation, trigger); err != nil {
			// Lost the enqueue race: a sibling task for this (issue, agent) now
			// exists. Re-resolve as pending so the next attempt folds this
			// comment into that sibling (queued) or durably registers it
			// (dispatched) instead of dropping it (#5914).
			if errors.Is(err, service.ErrDuplicatePendingTask) {
				pending = true
				lostRace = true
				continue
			}
			reason, retry := commentDeliveryEnqueueFailure(err)
			return DispatchBlocked, reason, retry
		}
		return DispatchQueued, ReasonQueued, false
	}
	// The caller persists deferred input before acknowledging it. This also
	// covers a queued blocker at another head without folding into that run.
	return DispatchDeferred, ReasonDeferred, false
}

// commentTriggerOutcomes maps each explicit mention target to its final outcome
// (MUL-4525 §2): a target that resolved to an executing agent takes that agent's
// enqueue status, so several mentions coalescing into one run each still get
// their own outcome; a terminal target (blocked / self-suppressed) carries its
// own status. A target whose executing agent has no enqueue result — because the
// composer suppressed (unchecked) it — yields no outcome, since the user opted
// out deliberately.
func commentTriggerOutcomes(targets []commentMentionTarget, enqueued map[string]commentEnqueueResult) []CommentTriggerOutcome {
	if len(targets) == 0 {
		return nil
	}
	outcomes := make([]CommentTriggerOutcome, 0, len(targets))
	for _, t := range targets {
		if t.ExecAgentID != "" {
			res, ok := enqueued[t.ExecAgentID]
			if !ok {
				continue
			}
			status, reason := res.status, res.reason
			// A @squad whose shared leader ran, but under a DIFFERENT squad's
			// context, did not get its own leader briefing injected — the single
			// leader run (one task per issue+agent) merely folds it in. Report
			// coalesced, not queued, so we never claim this squad's leader
			// context executed (MUL-4525, Elon round 3).
			if t.TargetType == "squad" && res.execSquadID != "" && res.execSquadID != t.TargetID && status == DispatchQueued {
				status, reason = DispatchCoalesced, ReasonCoalesced
			}
			outcomes = append(outcomes, CommentTriggerOutcome{TargetType: t.TargetType, TargetID: t.TargetID, Status: status, ReasonCode: reason})
			continue
		}
		outcomes = append(outcomes, CommentTriggerOutcome{TargetType: t.TargetType, TargetID: t.TargetID, Status: t.Status, ReasonCode: t.ReasonCode, Source: t.Source})
	}
	return outcomes
}

// commentBlockedTargetOutcomes is the composer-preview projection: the explicit
// mentions that will NOT trigger if the comment is posted as-is (MUL-4525 §2). A
// resolvable/executing target instead appears in the preview `agents` list, so
// only terminal blocked targets surface here.
func commentBlockedTargetOutcomes(targets []commentMentionTarget) []CommentTriggerOutcome {
	var blocked []CommentTriggerOutcome
	for _, t := range targets {
		if t.Status == DispatchBlocked {
			blocked = append(blocked, CommentTriggerOutcome{TargetType: t.TargetType, TargetID: t.TargetID, Status: t.Status, ReasonCode: t.ReasonCode, Source: t.Source})
		}
	}
	return blocked
}

// commentEnqueueFailureReason types an enqueue error that reached the response
// (MUL-4525 §2). The admission gate (canInvokeAgent / archived / runtime) already
// ran during resolution, so a failure here is either a fail-closed attribution
// refusal (attribution_blocked, typed via errors.Is) or a rare race /
// infrastructure error that stays an unclassified internal error rather than
// leaking the raw message.
func commentEnqueueFailureReason(err error) DispatchReasonCode {
	if errors.Is(err, service.ErrAttributionPolicyRead) {
		return ReasonInternalError
	}
	if errors.Is(err, service.ErrStickySourceUnavailable) {
		return ReasonStaleRuntimePick
	}
	if reason, ok := service.RuntimeConfigDispatchReason(err); ok {
		return reason
	}
	if errors.Is(err, service.ErrAttributionFailClosed) {
		return ReasonAttributionBlocked
	}
	if errors.Is(err, service.ErrProjectAccessDenied) {
		return ReasonProjectAccessBlocked
	}
	return ReasonInternalError
}

// commentDeliveryEnqueueFailure classifies an enqueue refusal of accepted
// input. Only a transient failure keeps the record for replay. A deterministic
// refusal (open blockers, Triage, an archived or unbound agent) is final, so the
// comment is dropped as it was before durable delivery and never replays once
// the refusal clears.
func commentDeliveryEnqueueFailure(err error) (reason DispatchReasonCode, retry bool) {
	switch {
	case errors.Is(err, service.ErrIssueInTriage):
		return ReasonIssueInTriage, false
	case errors.Is(err, service.ErrIssueHasBlockers):
		// No reason code names blockers; keep the code the request path has
		// always reported for this refusal.
		return ReasonInternalError, false
	case errors.Is(err, service.ErrAgentArchived):
		return ReasonTargetUnavailable, false
	case errors.Is(err, service.ErrAgentNoRuntime):
		return ReasonAgentRuntimeRequired, false
	case errors.Is(err, service.ErrStickySourceUnavailable):
		return ReasonStaleRuntimePick, false
	}
	if reason, ok := service.RuntimeConfigDispatchReason(err); ok {
		return reason, reason == ReasonInternalError
	}
	reason = commentEnqueueFailureReason(err)
	return reason, reason == ReasonInternalError
}

// hasActiveTaskForIssueAndAgent reports whether the (issue, agent) pair has any
// non-terminal task whose completion will drive completion reconciliation. It
// returns the query error rather than swallowing it (MUL-4525, Elon round 4):
// callers must fail closed on error (never enqueue a possibly-colliding
// duplicate) AND must not report a success — "cannot confirm whether a run is
// active" is never the same as "a run is active". See decidePostMergeMiss /
// decideSuppressedLeaderOutcome for the two decisions.
func (h *Handler) hasActiveTaskForIssueAndAgent(ctx context.Context, issueID, agentID, threadCommentID pgtype.UUID) (bool, error) {
	active, err := h.Queries.HasActiveTaskForIssueAndAgentInThread(ctx, db.HasActiveTaskForIssueAndAgentInThreadParams{
		ThreadCommentID: threadCommentID,
		IssueID:         issueID,
		AgentID:         agentID,
	})
	if err != nil {
		slog.Warn("has active task for issue+agent check failed",
			"issue_id", uuidToString(issueID), "agent_id", uuidToString(agentID), "error", err)
		return false, err
	}
	return active, nil
}

// decidePostMergeMiss decides what to do after a comment merge missed on a
// target that had a pending task (MUL-4525, Elon round 4). On a query failure
// (activeErr != nil) it FAILS CLOSED: never enqueue a fresh task — a duplicate
// concurrent run risk — and report a non-success internal_error, since we cannot
// confirm a run is active. A confirmed active task defers to that run's
// reconcile; only a confirmed-none enqueues a fresh follow-up.
func decidePostMergeMiss(active bool, activeErr error) (status DispatchStatus, reason DispatchReasonCode, enqueueFresh bool) {
	switch {
	case activeErr != nil:
		return DispatchBlocked, ReasonInternalError, false
	case active:
		return DispatchDeferred, ReasonDeferred, false
	default:
		return "", "", true
	}
}

// decideSuppressedLeaderOutcome maps the self-trigger-suppressed squad leader's
// active-task check to an honest outcome (MUL-4525, Elon round 4). A query
// failure is never success — it is internal_error, not a fabricated deferred.
// A confirmed active run defers (its reconcile covers the comment); otherwise
// nothing runs and the outcome is self_trigger_suppressed.
func decideSuppressedLeaderOutcome(active bool, activeErr error) (DispatchStatus, DispatchReasonCode) {
	switch {
	case activeErr != nil:
		return DispatchBlocked, ReasonInternalError
	case active:
		return DispatchDeferred, ReasonAlreadyActive
	default:
		return DispatchBlocked, ReasonSelfTriggerSuppressed
	}
}

// commentMergeResult distinguishes how a pending-task merge attempt resolved so
// the caller can report an HONEST outcome (MUL-4525, Elon round 5). A real merge
// is coalesced, but a REFUSED or FAILED merge — even when we correctly fail
// closed by keeping the original task and not enqueuing a duplicate — must NOT
// be reported as a success-shaped coalesced.
type commentMergeResult int

const (
	// commentMergeSucceeded: the comment folded into the queued task → coalesced.
	commentMergeSucceeded commentMergeResult = iota
	// commentMergeNoPendingTask: no queued task to merge into anymore (it was
	// claimed/started between the dedup check and now). The caller runs the
	// active-task decision (defer vs fresh enqueue).
	commentMergeNoPendingTask
	// commentMergeAttributionBlocked: fail-closed attribution refused re-stamping
	// the merge. The original task is kept and no fresh task is enqueued, but the
	// re-attribution did NOT happen → outcome attribution_blocked, not success.
	commentMergeAttributionBlocked
	// commentMergeProjectAccessBlocked: project access was explicitly denied.
	commentMergeProjectAccessBlocked
	// commentMergeAgentRuntimeRequired: no usable runtime for this target.
	commentMergeAgentRuntimeRequired
	// commentMergeTargetUnavailable: target agent/model unavailable.
	commentMergeTargetUnavailable
	// commentMergeRuntimeOffline: resolved runtime is offline without fallback.
	commentMergeRuntimeOffline
	// commentMergeStaleRuntimePick: explicitly selected continuation source task
	// is missing, never dispatched, or no longer eligible.
	commentMergeStaleRuntimePick
	// commentMergeError: an unknown attribution/DB error. Fail closed (keep the
	// task, no duplicate enqueue), but the merge did not complete → outcome
	// internal_error, not success.
	commentMergeError
)

// commentMergeTerminalOutcome maps a merge result that carries its own final
// outcome (everything except commentMergeNoPendingTask, which needs the
// active-task decision) to the reported (status, reason). terminal=false only
// for commentMergeNoPendingTask.
func commentMergeTerminalOutcome(result commentMergeResult) (status DispatchStatus, reason DispatchReasonCode, terminal bool) {
	switch result {
	case commentMergeSucceeded:
		return DispatchCoalesced, ReasonCoalesced, true
	case commentMergeAttributionBlocked:
		return DispatchBlocked, ReasonAttributionBlocked, true
	case commentMergeProjectAccessBlocked:
		return DispatchBlocked, ReasonProjectAccessBlocked, true
	case commentMergeAgentRuntimeRequired:
		return DispatchBlocked, ReasonAgentRuntimeRequired, true
	case commentMergeTargetUnavailable:
		return DispatchBlocked, ReasonTargetUnavailable, true
	case commentMergeRuntimeOffline:
		return DispatchBlocked, ReasonRuntimeOffline, true
	case commentMergeStaleRuntimePick:
		return DispatchBlocked, ReasonStaleRuntimePick, true
	case commentMergeError:
		return DispatchBlocked, ReasonInternalError, true
	default: // commentMergeNoPendingTask
		return "", "", false
	}
}

func commentMergeFailureResult(err error) commentMergeResult {
	switch {
	case errors.Is(err, service.ErrAgentArchived):
		return commentMergeTargetUnavailable
	case errors.Is(err, service.ErrAgentNoRuntime):
		return commentMergeAgentRuntimeRequired
	}
	switch commentEnqueueFailureReason(err) {
	case ReasonAttributionBlocked:
		return commentMergeAttributionBlocked
	case ReasonProjectAccessBlocked:
		return commentMergeProjectAccessBlocked
	case ReasonAgentRuntimeRequired:
		return commentMergeAgentRuntimeRequired
	case ReasonTargetUnavailable:
		return commentMergeTargetUnavailable
	case ReasonRuntimeOffline:
		return commentMergeRuntimeOffline
	case ReasonStaleRuntimePick:
		return commentMergeStaleRuntimePick
	default:
		return commentMergeError
	}
}

// mergeCommentIntoPendingTask folds a newly-arrived comment into the existing
// pre-claim task for (issue, agent) instead of dropping it
// (MUL-4195). It reports HOW it resolved via commentMergeResult so the caller
// never mislabels a refused/failed merge as success (MUL-4525 §2). No path here
// enqueues a duplicate: on any failure the original task is kept intact, so the
// comment is still read by that run and its instruction is not lost — only the
// re-attribution / merge bookkeeping is declined, and that is surfaced honestly.
//
// Recompute-on-merge (MUL-4195 review must-fix #1): on success the run's
// originator_user_id, runtime_mcp_overlay and runtime_connected_apps are
// re-stamped to the NEW trigger comment's originator, and trigger_summary is
// refreshed — so a different member's comment safely folds into a task another
// member created, the coalescing run carrying the latest instruction's
// originator and matching connected-app overlay.
func (h *Handler) mergeCommentIntoPendingTask(ctx context.Context, issue db.Issue, trigger commentAgentTrigger, obligation db.CommentDeliveryObligation, headSha pgtype.Text) commentMergeResult {
	newTriggerCommentID := obligation.CommentID
	// Re-attribute the coalescing run to the new comment's human atomically: the
	// whole attribution snapshot moves, not just the person columns (MUL-4302). An
	// issue-assignee reaction is comment_source; a mention / thread-parent /
	// conversation hop is delegation.
	isMention := trigger.Source != commentTriggerSourceIssueAssignee
	attr, err := h.TaskService.AttributionForMergedComment(ctx, issue, obligation, isMention, trigger.Agent)
	if err != nil {
		// The new comment cannot be re-attributed. REFUSE the merge — keep the
		// existing queued task on its original (precise) snapshot rather than
		// re-stamp it to a degraded owner_fallback, and never spawn a duplicate.
		// A fail-closed refusal is a distinct, honest outcome (attribution_blocked);
		// any other error is unclassified (internal_error) — neither is success.
		slog.Warn("refused comment merge: attribution failed, keeping original task snapshot",
			"issue_id", uuidToString(issue.ID),
			"agent_id", uuidToString(trigger.Agent.ID),
			"new_trigger_comment_id", uuidToString(newTriggerCommentID),
			"error", err)
		return commentMergeFailureResult(err)
	}
	overlay, connectedApps, err := h.TaskService.BuildRuntimeMCPOverlayForMerge(ctx, attr.UserID, trigger.Agent)
	if err != nil {
		// The new originator's overlay cannot be sealed in this process.
		// Merging would replace the task's stored overlay with nothing, so the
		// merge is not performed.
		slog.Warn("comment merge: runtime overlay cannot be sealed",
			"issue_id", uuidToString(issue.ID),
			"agent_id", uuidToString(trigger.Agent.ID),
			"error", err)
		return commentMergeError
	}
	var leaderSquadID pgtype.UUID
	if trigger.Squad != nil {
		leaderSquadID = trigger.Squad.ID
	}
	params := db.MergeCommentIntoPendingTaskParams{
		NewLeaderSquadID:        leaderSquadID,
		IssueID:                 issue.ID,
		AgentID:                 trigger.Agent.ID,
		NewTriggerCommentID:     newTriggerCommentID,
		NewOriginatorUserID:     attr.UserID,
		NewAccountableUserID:    attr.AccountableUserID,
		NewOriginatorSource:     pgtype.Text{String: attr.Source.String(), Valid: true},
		NewDelegatedFromTaskID:  attr.DelegatedFromTaskID,
		NewRuleVersionID:        attr.RuleVersionID,
		NewTriggerEvidenceKind:  pgtype.Text{String: string(attr.EvidenceKind), Valid: attr.EvidenceKind != ""},
		NewTriggerEvidenceRefID: attr.EvidenceRefID,
		NewTriggerSummary:       h.TaskService.BuildCommentTriggerSummary(ctx, issue.WorkspaceID, newTriggerCommentID),
		NewRuntimeMcpOverlay:    overlay,
		NewRuntimeConnectedApps: connectedApps,
		HeadSha:                 headSha,
		Verification:            h.TaskService.MergeVerification(ctx, attr, trigger.Agent.RuntimeID),
	}
	var row db.AgentTaskQueue
	if !trigger.Agent.ShareRuntime {
		requester := trigger.RuntimeRequester
		if !requester.Valid {
			requester = obligation.RuntimeRequesterUserID
		}
		if !requester.Valid {
			sourceTaskID := trigger.RuntimeSourceTaskID
			if !sourceTaskID.Valid {
				sourceTaskID = obligation.RuntimeSourceTaskID
			}
			var requiredRuntimeID pgtype.UUID
			if sourceTaskID.Valid {
				src, srcErr := service.StickyRuntimeForExplicitSource(ctx, h.Queries, issue.ID, trigger.Agent.ID, sourceTaskID)
				if srcErr != nil {
					return commentMergeFailureResult(srcErr)
				}
				requiredRuntimeID = src.RuntimeID
				params.RequiredRuntimeID = requiredRuntimeID
			}
			var defaultOwner pgtype.UUID
			if !sourceTaskID.Valid && h.TaskService != nil {
				defaultOwner = h.TaskService.ResolveIssueDefaultRuntimeOwner(ctx, issue)
			}
			// Continuing an authorized task keeps its machine, catalog snapshot,
			// and execution attribution. An explicit personal selection may move it,
			// while an explicit source-task continuation only folds into a non-shared
			// task already targeting that same machine.
			params.KeepExecutionSnapshot = true
			err = h.TaskService.WithAcceptedCommentWrite(ctx, issue, trigger.Agent, obligation, requiredRuntimeID, attr.UserID, attr.AccountableUserID, func(q *db.Queries, currentHead pgtype.Text) error {
				if sourceTaskID.Valid {
					fresh, srcErr := service.StickyRuntimeForExplicitSource(ctx, q, issue.ID, trigger.Agent.ID, sourceTaskID)
					if srcErr != nil {
						return srcErr
					}
					if _, ownerErr := service.ValidateStickyContinuationSourceOwner(ctx, q, issue, fresh); ownerErr != nil {
						return ownerErr
					}
					if fresh.RuntimeID != requiredRuntimeID {
						return service.ErrCommentDeliveryChanged
					}
				} else if defaultOwner.Valid {
					if ownerErr := service.ValidateIssueSmartRuntimeOwner(ctx, q, issue, defaultOwner); ownerErr != nil {
						return ownerErr
					}
				}
				params.HeadSha = currentHead
				var writeErr error
				row, writeErr = q.MergeCommentIntoPendingTask(ctx, params)
				if writeErr != nil {
					return writeErr
				}
				execOwner := service.TaskContextExecutionMember(row)
				if !execOwner.Valid {
					execOwner = row.OriginatorUserID
				}
				if execOwner.Valid {
					if ownerErr := service.ValidateIssueSmartRuntimeOwner(ctx, q, issue, execOwner); ownerErr != nil {
						return ownerErr
					}
				}
				return nil
			})
			if err != nil {
				if isNotFound(err) {
					return commentMergeNoPendingTask
				}
				slog.Warn("merge comment into pending task failed",
					"issue_id", uuidToString(issue.ID),
					"agent_id", uuidToString(trigger.Agent.ID),
					"error", err)
				return commentMergeFailureResult(err)
			}
			h.TaskService.BroadcastTaskCoalesced(ctx, row)
			return commentMergeSucceeded
		}
		if obligation.ActorType != "member" || requester != obligation.ActorID || attr.UserID != requester {
			return commentMergeAttributionBlocked
		}
		resolveRequesterRuntime := func(q *db.Queries) (service.EffectiveRuntimeConfig, error) {
			effective, resolveErr := service.ResolveEffectiveRuntimeConfig(ctx, q, trigger.Agent, requester, h.liveRuntimeModels())
			if resolveErr != nil {
				if status, _, ok := service.RuntimeConfigResolutionFromError(resolveErr); !ok || status != service.RuntimeConfigResolutionRuntimeOffline || !effective.RuntimeID.Valid {
					return service.EffectiveRuntimeConfig{}, resolveErr
				}
			}
			return effective, nil
		}
		effective, resolveErr := resolveRequesterRuntime(h.Queries)
		if resolveErr != nil {
			return commentMergeFailureResult(resolveErr)
		}
		var defaultOwner pgtype.UUID
		if h.TaskService != nil {
			defaultOwner = h.TaskService.ResolveIssueDefaultRuntimeOwner(ctx, issue)
		}
		if !defaultOwner.Valid || requester != defaultOwner {
			params.NewRuntimeOverrideUserID = requester
		}
		params.NewRuntimeID = effective.RuntimeID
		params.EffectiveModel = service.TaskEffectiveModel(effective)
		params.EffectiveThinkingLevel = service.TaskEffectiveThinkingLevel(effective)
		params.EffectiveServiceTier = service.TaskEffectiveServiceTier(effective)
		params.EffectiveRuntimeConfig = effective.RuntimeConfig
		params.EffectiveMaxConcurrentTasks = service.TaskEffectiveMaxConcurrentTasks(effective)
		params.RuntimeConfigSource = service.TaskRuntimeConfigSource(effective)
		params.RuntimeConfigHint = service.RuntimeConfigHintJSON(effective.Hint)
		err = h.TaskService.WithAcceptedCommentWrite(ctx, issue, trigger.Agent, obligation, effective.RuntimeID, attr.UserID, attr.AccountableUserID, func(q *db.Queries, currentHead pgtype.Text) error {
			fresh, rerr := resolveRequesterRuntime(q)
			if rerr != nil {
				return rerr
			}
			if fresh.RuntimeID != effective.RuntimeID {
				return service.ErrCommentDeliveryChanged
			}
			params.HeadSha = currentHead
			var writeErr error
			row, writeErr = q.MergeCommentIntoPendingTask(ctx, params)
			return writeErr
		})
		if err != nil {
			if isNotFound(err) {
				return commentMergeNoPendingTask
			}
			slog.Warn("merge comment into pending task failed",
				"issue_id", uuidToString(issue.ID),
				"agent_id", uuidToString(trigger.Agent.ID),
				"error", err)
			return commentMergeFailureResult(err)
		}
		h.TaskService.RecordHumanDelegation(ctx, attr)
		h.TaskService.BroadcastTaskCoalesced(ctx, row)
		h.TaskService.NotifyRuntimeMayHaveWork(effective.RuntimeID)
		return commentMergeSucceeded
	}
	err = h.TaskService.WithAcceptedCommentWrite(ctx, issue, trigger.Agent, obligation, trigger.Agent.RuntimeID, attr.UserID, attr.AccountableUserID, func(q *db.Queries, currentHead pgtype.Text) error {
		params.HeadSha = currentHead
		var writeErr error
		row, writeErr = q.MergeCommentIntoPendingTask(ctx, params)
		return writeErr
	})
	if err != nil {
		if isNotFound(err) {
			// No pre-claim (queued/deferred) task to merge into. The caller
			// defers to completion reconcile when an active task exists, or
			// enqueues fresh when none does.
			return commentMergeNoPendingTask
		}
		// Unknown error: the pending task most likely still exists, so do NOT
		// risk enqueuing a duplicate — but the merge did not happen, so this is
		// not a success.
		slog.Warn("merge comment into pending task failed",
			"issue_id", uuidToString(issue.ID),
			"agent_id", uuidToString(trigger.Agent.ID),
			"error", err)
		return commentMergeFailureResult(err)
	}
	slog.Info("merged comment into pending task",
		"task_id", uuidToString(row.ID),
		"issue_id", uuidToString(issue.ID),
		"agent_id", uuidToString(trigger.Agent.ID),
		"new_trigger_comment_id", uuidToString(newTriggerCommentID),
		"coalesced_count", len(row.CoalescedCommentIds))
	// The fold re-attributes the queued run to this comment's author; record that
	// human's action now, since the run row keeps no history of who acted.
	h.TaskService.RecordHumanDelegation(ctx, attr)
	// The run's status is unchanged, so no lifecycle event tells clients that it
	// now answers this comment.
	h.TaskService.BroadcastTaskCoalesced(ctx, row)
	return commentMergeSucceeded
}

// registerPlannedCommentForActiveTask durably folds an accepted comment into the
// same-head active task's planned (coalesced) set when the queued merge could no
// longer target it (the winner was already claimed → dispatched/running). It
// returns true when a same-head active task absorbed the comment; (false, nil)
// means no same-head active task exists (a DIFFERENT-head task holds the slot, or
// the task just terminated), so the caller falls back to the active-task
// decision. Delivered ids are untouched, so completion reconcile replays the
// comment as a single bounded follow-up (#5914). See the query doc.
func (h *Handler) registerPlannedCommentForActiveTask(ctx context.Context, issue db.Issue, trigger commentAgentTrigger, obligation db.CommentDeliveryObligation, headSha pgtype.Text) (bool, error) {
	attr, err := h.TaskService.AttributionForMergedComment(ctx, issue, obligation, trigger.Source != commentTriggerSourceIssueAssignee, trigger.Agent)
	if err != nil {
		return false, err
	}
	var runtimeOriginatorOverride, runtimeSourceTaskID pgtype.UUID
	if !trigger.Agent.ShareRuntime {
		runtimeOriginatorOverride = trigger.RuntimeRequester
		if !runtimeOriginatorOverride.Valid {
			runtimeOriginatorOverride = obligation.RuntimeRequesterUserID
		}
		if !runtimeOriginatorOverride.Valid {
			runtimeSourceTaskID = trigger.RuntimeSourceTaskID
			if !runtimeSourceTaskID.Valid {
				runtimeSourceTaskID = obligation.RuntimeSourceTaskID
			}
		}
	}
	params := db.RegisterPlannedCommentForActiveTaskParams{
		CommentID:               obligation.CommentID,
		IssueID:                 issue.ID,
		AgentID:                 trigger.Agent.ID,
		RuntimeOriginatorUserID: runtimeOriginatorOverride,
		RuntimeSourceTaskID:     runtimeSourceTaskID,
		HeadSha:                 headSha,
	}
	var targetRuntimeID pgtype.UUID
	if trigger.Agent.ShareRuntime {
		targetRuntimeID = trigger.Agent.RuntimeID
	}
	var defaultOwner pgtype.UUID
	if !trigger.Agent.ShareRuntime && !runtimeOriginatorOverride.Valid && !runtimeSourceTaskID.Valid && h.TaskService != nil {
		defaultOwner = h.TaskService.ResolveIssueDefaultRuntimeOwner(ctx, issue)
	}
	var row db.RegisterPlannedCommentForActiveTaskRow
	err = h.TaskService.WithAcceptedCommentWrite(ctx, issue, trigger.Agent, obligation, targetRuntimeID, attr.UserID, attr.AccountableUserID, func(q *db.Queries, currentHead pgtype.Text) error {
		if defaultOwner.Valid {
			if ownerErr := service.ValidateIssueSmartRuntimeOwner(ctx, q, issue, defaultOwner); ownerErr != nil {
				return ownerErr
			}
		}
		params.HeadSha = currentHead
		var writeErr error
		row, writeErr = q.RegisterPlannedCommentForActiveTask(ctx, params)
		return writeErr
	})
	if err != nil {
		if isNotFound(err) {
			return false, nil
		}
		return false, err
	}
	slog.Info("registered comment as planned follow-up input", "task_id", uuidToString(row.ID), "issue_id", uuidToString(issue.ID), "agent_id", uuidToString(trigger.Agent.ID), "comment_id", uuidToString(obligation.CommentID), "coalesced_count", len(row.CoalescedCommentIds))
	return true, nil
}

// logCommentEnqueueFailure logs a failed comment-trigger enqueue. A benign
// duplicate-pending-task race (service.ErrDuplicatePendingTask) is not a fault —
// resolveCommentTriggerEnqueue folds the comment into the winning task — so it
// is logged at debug and never surfaces as a warning, keeping the raw Postgres
// constraint name out of warn/error logs (#5914, Elon review). Any other error
// stays a warning with the error attached.
func logCommentEnqueueFailure(msg string, err error, attrs ...any) {
	if errors.Is(err, service.ErrDuplicatePendingTask) {
		slog.Debug(msg+": duplicate pending task, coalescing into the sibling run", attrs...)
		return
	}
	slog.Warn(msg, append(attrs, "error", err)...)
}

// enqueueSingleCommentTrigger enqueues one resolved trigger and returns the
// enqueue error (nil on success) so the caller can surface a
// trigger_outcome (MUL-4525 §2).
func (h *Handler) enqueueSingleCommentTrigger(ctx context.Context, issue db.Issue, obligation db.CommentDeliveryObligation, trigger commentAgentTrigger) error {
	origin := service.OriginNamed
	switch trigger.Source {
	case commentTriggerSourceIssueAssignee:
		origin = service.OriginCommentAssignee
	case commentTriggerSourceMentionSquadLeader, commentTriggerSourceMentionAgent, commentTriggerSourceThreadParent, commentTriggerSourceConversation:
	default:
		return errors.New("unsupported comment trigger source")
	}
	var squadID pgtype.UUID
	if trigger.Squad != nil {
		squadID = trigger.Squad.ID
	}
	_, err := h.TaskService.EnqueueAcceptedComment(ctx, issue, obligation, trigger.Source == commentTriggerSourceIssueAssignee, squadID, origin)
	if err != nil {
		logCommentEnqueueFailure("enqueue accepted comment failed", err, "issue_id", uuidToString(issue.ID), "agent_id", uuidToString(trigger.Agent.ID), "source", trigger.Source)
	}
	return err
}

// computeCommentAgentTriggers resolves which agents a comment triggers (deduped
// by executing agent), plus the per-target list for every EXPLICIT @agent /
// @squad mention (MUL-4525 §2). The implicit fallbacks were never named by the
// user, so a no-route there adds no target, with one exception: a member whose
// comment would have started the replied-to agent or the assignee agent, but who
// may not invoke it, gets that agent as one target with Source set.
func (h *Handler) computeCommentAgentTriggers(ctx context.Context, issue db.Issue, content string, parentComment *db.Comment, actorType, actorID string, opts commentTriggerComputeOptions) ([]commentAgentTrigger, []commentMentionTarget) {
	// A persisted comment determines its thread; previews use the parent.
	// A new top-level preview has no thread yet and cannot merge with a queue.
	opts.ThreadCommentID = opts.ExcludeTriggerCommentID
	if !opts.ThreadCommentID.Valid && parentComment != nil {
		opts.ThreadCommentID = parentComment.ID
	}

	if isNoteComment(content) {
		return nil, nil
	}

	// Autopilot delegation authority (MUL-4857) is applied by the gate via
	// opts.OriginatorUserID: when a run carried no human originator, the gate
	// falls back to opts.AutopilotDelegationAuthorityUserID, which the caller has
	// already resolved from a server-trusted, lineage-verified speaking task (see
	// autopilotDelegationAuthority). Nothing is re-derived from issue provenance
	// here, so an unrelated unattributed run cannot borrow a stranger autopilot
	// creator's authority by commenting on that autopilot's issue.

	mentions := util.ParseMentions(content)
	handoffAuthor := h.directSquadHandoffAuthor(ctx, issue, actorType, actorID, opts.AuthoringTaskID)
	if opts.handoffPlan != nil {
		opts.handoffPlan.author = handoffAuthor
	}
	memberHandoff := handoffAuthor != nil && !handoffAuthor.isLeader

	// EXPLICIT @agent / @squad mentions are a direct request and win over the
	// @all broadcast (MUL-5411). @all only suppresses the IMPLICIT routing
	// fallbacks (assignee / thread parent / conversation) below — it must not
	// swallow a target the author named by hand. Before this ordering, a
	// comment carrying both `@all` and `@Preflight` enqueued nothing at all.
	// `all` is neither "agent" nor "squad", so it is skipped inside
	// resolveMentionedAgentCommentTriggers and never enqueues a run of its own.
	if hasAgentOrSquadMention(mentions) {
		triggers, targets := h.resolveMentionedAgentCommentTriggers(ctx, issue, mentions, actorType, actorID, opts)
		if handoffAuthor != nil {
			triggers, targets = h.applyDirectSquadHandoff(ctx, issue, handoffAuthor, triggers, targets, opts)
		}
		return triggers, targets
	}
	// A member who @mentions people (a member or @all) and no agent/squad is
	// talking to humans, so the implicit fallbacks stay quiet. An agent's
	// member mention or @all only notifies humans: a worker result that pings
	// a reviewer still has to reach its squad leader, or the
	// leader→worker→leader loop stalls.
	if actorType == "member" && (util.HasMentionAll(mentions) || hasMemberMention(mentions)) {
		return nil, nil
	}

	if actorType != "member" {
		return h.routeAgentCommentFallback(ctx, issue, parentComment, mentions, actorType, actorID, memberHandoff, opts), nil
	}

	// A deleted parent no longer speaks for its agent author (#8296).
	if parentComment != nil && parentComment.AuthorType == "agent" && !parentComment.DeletedAt.Valid {
		trigger, ok, refused := h.routeReplyToParentAuthor(ctx, issue, parentComment, actorType, actorID, opts)
		if refused {
			return nil, h.implicitRefusalTargets(ctx, issue, parentComment.AuthorID, commentTriggerSourceThreadParent, actorID)
		}
		if !ok {
			return nil, nil
		}
		return []commentAgentTrigger{trigger}, nil
	}

	if parentComment != nil {
		triggers, handled := h.routeThreadRootOwners(ctx, issue, parentComment, actorID, opts)
		if handled {
			if len(triggers) == 0 {
				return nil, nil
			}
			return triggers, nil
		}
		// A plain member-to-member reply must not start the issue assignee just
		// because the thread has no agent owner. Explicit mentions and existing
		// conversation owners were already resolved above. The same holds for a
		// reply under a deleted comment: it is still a reply, not a new request.
		if parentComment.AuthorType == "member" || parentComment.DeletedAt.Valid {
			return nil, nil
		}
	}

	trigger, ok, refused := h.routeAssigneeFallback(ctx, issue, actorType, actorID, opts)
	if refused {
		return nil, h.implicitRefusalTargets(ctx, issue, issue.AssigneeID, commentTriggerSourceIssueAssignee, actorID)
	}
	if !ok {
		return nil, nil
	}
	return []commentAgentTrigger{trigger}, nil
}

// implicitRefusalTargets reports the agent a member's comment would have
// started without naming it, had the member been allowed to invoke it. A guest
// gets nothing: no comment of theirs ever starts an agent, so this would warn
// on every one of them.
func (h *Handler) implicitRefusalTargets(ctx context.Context, issue db.Issue, agentID pgtype.UUID, source commentAgentTriggerSource, memberID string) []commentMentionTarget {
	member, err := h.getWorkspaceMember(ctx, memberID, uuidToString(issue.WorkspaceID))
	if err != nil || projectaccess.IsGuestRole(member.Role) {
		return nil
	}
	return []commentMentionTarget{{
		TargetType: "agent",
		TargetID:   uuidToString(agentID),
		Status:     DispatchBlocked,
		ReasonCode: ReasonInvocationNotAllowed,
		Source:     source,
	}}
}

// routeAgentCommentFallback is the implicit routing of an agent-authored
// comment that names no runnable agent or squad. Agent comments do not
// participate in the member-driven conversation routing (parent-author /
// thread-root continuation) or the member assignee fallback. Worker-result
// comments retain the leader→worker→leader loop: the assigned squad is
// resolved from the issue (MUL-3879), while a guest squad is resolved from the
// exact covered leader delegation (GH-8301). It runs only when no explicit
// mention produced a run, so neither fallback double-enqueues a named target.
func (h *Handler) routeAgentCommentFallback(ctx context.Context, issue db.Issue, parentComment *db.Comment, mentions []util.Mention, actorType, actorID string, memberHandoff bool, opts commentTriggerComputeOptions) []commentAgentTrigger {
	if actorType == "agent" {
		if triggers, handled := h.routeGuestSquadLeaderFallback(ctx, issue, parentComment, actorID, opts); handled {
			if len(triggers) == 1 && h.guestMemberHandsToPerson(ctx, triggers[0].Squad, parseUUID(actorID), mentions) {
				if opts.handoffPlan != nil {
					opts.handoffPlan.guestToPerson = true
				}
				return nil
			}
			return triggers
		}
	}
	// In direct handoff mode a member that hands the issue to a person is
	// waiting on that person, not on the leader. The guest route above follows
	// the same rule.
	if memberHandoff {
		if userID, ok := firstMemberMention(mentions); ok {
			opts.handoffPlan.add(squadHandoffRecord{kind: squadHandoffKindHuman, toType: "member", toID: userID})
			return nil
		}
	}
	if issue.AssigneeType.Valid && issue.AssigneeType.String == "squad" {
		if trigger, ok := h.routeAssignedSquadLeaderFallback(ctx, issue, actorType, actorID, opts); ok {
			trigger.NonLeaderAgentReply = actorType == "agent" && actorID != uuidToString(trigger.Agent.ID)
			if memberHandoff {
				opts.handoffPlan.add(squadHandoffRecord{kind: squadHandoffKindLeader, toType: "agent", toID: trigger.Agent.ID, agentID: trigger.Agent.ID})
			}
			return []commentAgentTrigger{trigger}
		}
	}
	return nil
}

// agentCommentFallbackTriggers is routeAgentCommentFallback for a comment
// whose explicit mentions all failed to start: the route the same comment
// would take without them. Nil for a member author, whose mentions are a
// deliberate choice they see the outcome of.
func (h *Handler) agentCommentFallbackTriggers(ctx context.Context, issue db.Issue, content string, parentComment *db.Comment, actorType, actorID string, opts commentTriggerComputeOptions) []commentAgentTrigger {
	if actorType == "member" || isNoteComment(content) {
		return nil
	}
	if !opts.ThreadCommentID.Valid {
		opts.ThreadCommentID = opts.ExcludeTriggerCommentID
	}
	if !opts.ThreadCommentID.Valid && parentComment != nil {
		opts.ThreadCommentID = parentComment.ID
	}
	handoffAuthor := h.directSquadHandoffAuthor(ctx, issue, actorType, actorID, opts.AuthoringTaskID)
	memberHandoff := handoffAuthor != nil && !handoffAuthor.isLeader
	return h.routeAgentCommentFallback(ctx, issue, parentComment, util.ParseMentions(content), actorType, actorID, memberHandoff, opts)
}

// mentionTargetsAllRefused reports whether every explicit mention was refused
// while resolving it. A deferred target (a self-suppressed leader whose active
// run will pick the comment up) still covers the comment. An author naming only
// itself handed the work to nobody, so that is not a refused hand-off.
func mentionTargetsAllRefused(targets []commentMentionTarget) bool {
	refused := false
	for _, t := range targets {
		if t.ExecAgentID != "" || t.Status != DispatchBlocked {
			return false
		}
		refused = refused || t.ReasonCode != ReasonSelfTriggerSuppressed
	}
	return refused
}

// commentMentionsAllRefused reports whether every explicit mention of a
// submitted comment ended with a refusal and nothing else ran: no run queued,
// coalesced, deferred or steered, for a named target or for a guard redirect
// to the leader. A target the author suppressed has no outcome; it is a
// choice, not a refusal, so it keeps the comment from falling back. Mentions of
// the author itself do not count as refusals either (mentionTargetsAllRefused).
func commentMentionsAllRefused(targets []commentMentionTarget, outcomes []CommentTriggerOutcome, enqueued map[string]commentEnqueueResult) bool {
	if len(targets) == 0 || len(outcomes) != len(targets) {
		return false
	}
	for _, res := range enqueued {
		if res.status != DispatchBlocked {
			return false
		}
	}
	refused := false
	for _, o := range outcomes {
		if o.Status != DispatchBlocked {
			return false
		}
		refused = refused || o.ReasonCode != ReasonSelfTriggerSuppressed
	}
	return refused
}

// replayAcceptedAgentFallback keeps a replayed agent comment with the agent
// that accepted it through the implicit squad-leader route, when the comment's
// explicit mentions now resolve elsewhere (a refused target was restored).
// The route re-checks that the agent may still be invoked.
func (h *Handler) replayAcceptedAgentFallback(ctx context.Context, issue db.Issue, content string, parentComment *db.Comment, actorType, actorID string, opts commentTriggerComputeOptions, agentID string) []commentAgentTrigger {
	if actorType == "member" || !hasAgentOrSquadMention(util.ParseMentions(content)) {
		return nil
	}
	for _, trigger := range h.agentCommentFallbackTriggers(ctx, issue, content, parentComment, actorType, actorID, opts) {
		if uuidToString(trigger.Agent.ID) == agentID && trigger.NonLeaderAgentReply {
			return []commentAgentTrigger{trigger}
		}
	}
	return nil
}

func hasAgentOrSquadMention(mentions []util.Mention) bool {
	for _, m := range mentions {
		if m.Type == "agent" || m.Type == "squad" {
			return true
		}
	}
	return false
}

func hasMemberMention(mentions []util.Mention) bool {
	for _, m := range mentions {
		if m.Type == "member" {
			return true
		}
	}
	return false
}

// routeReplyToParentAuthor routes a reply to the agent it answers. refused means
// the author's missing invoke permission is what stopped it.
func (h *Handler) routeReplyToParentAuthor(ctx context.Context, issue db.Issue, parent *db.Comment, authorType, authorID string, opts commentTriggerComputeOptions) (trigger commentAgentTrigger, ok, refused bool) {
	if parent == nil || parent.AuthorType != "agent" || !parent.AuthorID.Valid {
		return commentAgentTrigger{}, false, false
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
		ID:          parent.AuthorID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil || !service.AgentHasRuntimeBinding(agent) || agent.ArchivedAt.Valid {
		return commentAgentTrigger{}, false, false
	}
	if !h.canInvokeAgent(ctx, agent, authorType, authorID, opts.OriginatorUserID, uuidToString(issue.WorkspaceID)) {
		return commentAgentTrigger{}, false, true
	}
	hasPending, err := h.hasPendingTaskForIssueAndAgent(ctx, issue.ID, parent.AuthorID, opts)
	if err != nil {
		return commentAgentTrigger{}, false, false
	}
	trigger = commentAgentTrigger{Agent: agent, Source: commentTriggerSourceThreadParent, AlreadyPending: hasPending}
	if squad, ok := h.squadLeaderRoleOfAuthoringTask(ctx, issue, *parent, agent); ok {
		trigger.Squad = squad
	}
	return trigger, true, false
}

// squadLeaderRoleOfAuthoringTask reports the squad a reply should continue
// under, when the comment being replied to was itself written by a run of that
// squad's leader acting IN the leader role.
//
// Without it, replying directly to a leader's comment demoted the next run to
// a generic direct-agent task (MUL-4024's thread-parent gap): no squad
// briefing at claim time, `multica squad activity` rejected, and — on a
// project with a local_directory resource — the coordinator dragged into the
// user's own directory, queued behind its path mutex and stripped of the
// prior session it was still holding a workdir for (MUL-7006). Replying to a
// MEMBER comment in the same thread already restores the role this way
// (routeConversationOwnersForRoot); this closes the asymmetry.
//
// The role is read from the replied-to comment's OWN authoring run
// (source_task_id), not from the agent's latest task on the issue. An agent
// that is both leader and worker of the same squad posts in both roles, and a
// reply continues the role of the comment it answers — the latest-task read
// would hand a reply to a worker comment the leader's coordinator role.
//
// Fails closed to today's direct-agent routing on every uncertainty: a comment
// with no recorded authoring run (pre-migration-120 rows, or an agent write
// without the X-Task-ID header), a task that did not run as leader, a squad
// since deleted, or leadership that has moved to another agent. The claim
// handler downgrades the wire role again if the briefing cannot be injected,
// so an is_leader_task row whose squad went missing later still cannot deliver
// a leader run.
//
// Deleting a squad ARCHIVES it (DeleteSquad soft-archives after transferring
// its issues to the leader agent), so its rows and the leader's old comments
// both outlive the deletion. GetSquadInWorkspace does not filter archived_at —
// reviving a deleted squad from a stale comment would be a role this issue no
// longer has any assignment for — so the archived check belongs here.
func (h *Handler) squadLeaderRoleOfAuthoringTask(ctx context.Context, issue db.Issue, parent db.Comment, agent db.Agent) (*db.Squad, bool) {
	if !parent.SourceTaskID.Valid {
		return nil, false
	}
	task, err := h.Queries.GetAgentTask(ctx, parent.SourceTaskID)
	if err != nil || !task.IsLeaderTask || !task.SquadID.Valid {
		return nil, false
	}
	squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
		ID:          task.SquadID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil || squad.ArchivedAt.Valid || uuidToString(squad.LeaderID) != uuidToString(agent.ID) {
		return nil, false
	}
	return &squad, true
}

// routeGuestSquadLeaderFallback closes the leader→worker→leader loop when the
// squad was @mentioned as a guest instead of assigned to the issue. The
// authoring worker task must cover the replied-to delegation comment; that
// comment's own task then proves the exact squad and current leader role. Once
// that historical leader role is identified, a now-invalid squad or leader
// fails closed instead of falling through to an unrelated assigned squad.
func (h *Handler) routeGuestSquadLeaderFallback(ctx context.Context, issue db.Issue, parent *db.Comment, authorID string, opts commentTriggerComputeOptions) ([]commentAgentTrigger, bool) {
	if parent == nil || !parent.ID.Valid {
		return nil, false
	}
	// A tombstone preserves only the reply tree, not the guest delegation's
	// routing authority (#8323). The issue's assignment remains an independent
	// source of authority for the assigned-squad fallback.
	if parent.DeletedAt.Valid {
		return nil, false
	}
	if !opts.AuthoringTaskID.Valid {
		return nil, false
	}
	workerTask, err := h.Queries.GetAgentTask(ctx, opts.AuthoringTaskID)
	if err != nil || workerTask.IsLeaderTask || !workerTask.AgentID.Valid ||
		uuidToString(workerTask.AgentID) != authorID || !workerTask.IssueID.Valid ||
		uuidToString(workerTask.IssueID) != uuidToString(issue.ID) || !taskCoversReplyParent(workerTask, parent.ID) {
		return nil, false
	}
	if !parent.SourceTaskID.Valid {
		return nil, false
	}
	leaderTask, err := h.Queries.GetAgentTask(ctx, parent.SourceTaskID)
	if err != nil || !leaderTask.IsLeaderTask || !leaderTask.SquadID.Valid ||
		!leaderTask.AgentID.Valid || leaderTask.AgentID != parent.AuthorID {
		return nil, false
	}
	// Preserve the established assigned-squad path when this delegation came
	// from that same squad. This fallback is only for a distinct guest squad.
	if issue.AssigneeType.Valid && issue.AssigneeType.String == "squad" &&
		issue.AssigneeID.Valid && issue.AssigneeID == leaderTask.SquadID {
		return nil, false
	}
	trigger, ok, _ := h.routeReplyToParentAuthor(ctx, issue, parent, "agent", authorID, opts)
	if !ok || trigger.Squad == nil {
		return nil, true
	}
	trigger.NonLeaderAgentReply = true
	return []commentAgentTrigger{trigger}, true
}

func (h *Handler) routeThreadRootOwners(ctx context.Context, issue db.Issue, parent *db.Comment, memberID string, opts commentTriggerComputeOptions) ([]commentAgentTrigger, bool) {
	if parent == nil || !parent.ID.Valid {
		return nil, false
	}
	root, err := h.Queries.GetThreadRoot(ctx, db.GetThreadRootParams{
		CommentID:   parent.ID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil || !root.ID.Valid || root.AuthorType != "member" {
		return nil, false
	}
	return h.routeConversationOwnersForRoot(ctx, issue, root, memberID, opts)
}

func (h *Handler) routeConversationOwnersForRoot(ctx context.Context, issue db.Issue, root db.Comment, memberID string, opts commentTriggerComputeOptions) ([]commentAgentTrigger, bool) {
	if !root.ID.Valid || root.AuthorType != "member" {
		return nil, false
	}
	if trigger, hasExplicitOwner, ok := h.routeFirstExplicitRootMentionOwner(ctx, issue, root, memberID, opts); hasExplicitOwner {
		if !ok {
			return nil, true
		}
		return []commentAgentTrigger{trigger}, true
	}

	if opts.ExcludeTriggerCommentID == root.ID {
		return nil, false
	}
	owners, err := h.Queries.ListConversationRootOwners(ctx, db.ListConversationRootOwnersParams{
		IssueID: issue.ID, TriggerCommentID: root.ID,
	})
	if err != nil {
		return nil, false
	}
	if len(owners) == 0 {
		return nil, false
	}

	triggers := make([]commentAgentTrigger, 0, len(owners))
	for _, owner := range owners {
		trigger, ok := h.routeConversationContinuationToAgent(ctx, issue, owner.AgentID, owner.SquadID, memberID, opts)
		if ok {
			triggers = append(triggers, trigger)
		}
	}
	return triggers, true
}

func (h *Handler) routeFirstExplicitRootMentionOwner(ctx context.Context, issue db.Issue, root db.Comment, memberID string, opts commentTriggerComputeOptions) (commentAgentTrigger, bool, bool) {
	for _, mention := range util.ParseMentions(root.Content) {
		switch mention.Type {
		case "agent":
			agentID, err := util.ParseUUID(mention.ID)
			if err != nil {
				return commentAgentTrigger{}, true, false
			}
			trigger, ok := h.routeConversationContinuationToAgent(ctx, issue, agentID, pgtype.UUID{}, memberID, opts)
			return trigger, true, ok
		case "squad":
			squadID, err := util.ParseUUID(mention.ID)
			if err != nil {
				return commentAgentTrigger{}, true, false
			}
			squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
				ID:          squadID,
				WorkspaceID: issue.WorkspaceID,
			})
			if err != nil {
				return commentAgentTrigger{}, true, false
			}
			trigger, ok := h.routeConversationContinuationToAgent(ctx, issue, squad.LeaderID, squadID, memberID, opts)
			return trigger, true, ok
		}
	}
	return commentAgentTrigger{}, false, false
}

func (h *Handler) routeConversationContinuationToAgent(ctx context.Context, issue db.Issue, agentID, squadID pgtype.UUID, memberID string, opts commentTriggerComputeOptions) (commentAgentTrigger, bool) {
	if !agentID.Valid {
		return commentAgentTrigger{}, false
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
		ID:          agentID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil || !service.AgentHasRuntimeBinding(agent) || agent.ArchivedAt.Valid {
		return commentAgentTrigger{}, false
	}
	if !h.canInvokeAgent(ctx, agent, "member", memberID, memberID, uuidToString(issue.WorkspaceID)) {
		return commentAgentTrigger{}, false
	}
	hasPending, err := h.hasPendingTaskForIssueAndAgent(ctx, issue.ID, agentID, opts)
	if err != nil {
		return commentAgentTrigger{}, false
	}
	trigger := commentAgentTrigger{Agent: agent, Source: commentTriggerSourceConversation, AlreadyPending: hasPending}
	if squadID.Valid {
		if squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
			ID:          squadID,
			WorkspaceID: issue.WorkspaceID,
		}); err == nil {
			trigger.Squad = &squad
		}
	}
	return trigger, true
}

// routeAssigneeFallback routes a comment to the issue's assignee. refused is set
// for an agent assignee only, when the author may not invoke it.
func (h *Handler) routeAssigneeFallback(ctx context.Context, issue db.Issue, authorType, authorID string, opts commentTriggerComputeOptions) (trigger commentAgentTrigger, ok, refused bool) {
	if !issue.AssigneeType.Valid || !issue.AssigneeID.Valid {
		return commentAgentTrigger{}, false, false
	}
	// In Triage the assignee is a proposal the triager is still making, not an
	// owner, so there is nobody to fall back TO (MUL-7189 §2.3). This route and
	// the squad-leader one below are the two that derive an executor from the
	// issue; a comment naming an agent by hand is routed above and still runs.
	//
	// The queue door refuses these anyway. Stopping here is what keeps the
	// server from attempting an enqueue it already knows will be refused, and
	// logging a failure for every comment on a Triage entry.
	if issue.TriageState.Valid {
		return commentAgentTrigger{}, false, false
	}
	switch issue.AssigneeType.String {
	case "agent":
		agent, hasPending, ok, refused := h.assigneeFallbackAgent(ctx, issue, authorType, authorID, opts)
		if !ok {
			return commentAgentTrigger{}, false, refused
		}
		return commentAgentTrigger{Agent: agent, Source: commentTriggerSourceIssueAssignee, AlreadyPending: hasPending}, true, false
	case "squad":
		trigger, ok = h.routeAssignedSquadLeaderFallback(ctx, issue, authorType, authorID, opts)
		return trigger, ok, false
	default:
		return commentAgentTrigger{}, false, false
	}
}

// assignedSquadLedBy returns the squad the issue is assigned to when agentID
// leads it, else nil. An explicit @agent mention of that leader then runs in
// the leader role, as the implicit squad-assignee wake does; a plain mention
// task carries no is_leader_task / squad_id, so the leader could not record
// `multica squad activity` for the turn (#8875).
func (h *Handler) assignedSquadLedBy(ctx context.Context, issue db.Issue, agentID pgtype.UUID) *db.Squad {
	if !issue.AssigneeType.Valid || issue.AssigneeType.String != "squad" {
		return nil
	}
	squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
		ID:          issue.AssigneeID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil || squad.LeaderID != agentID {
		return nil
	}
	return &squad
}

func (h *Handler) routeAssignedSquadLeaderFallback(ctx context.Context, issue db.Issue, authorType, authorID string, opts commentTriggerComputeOptions) (commentAgentTrigger, bool) {
	// Checked here as well as in routeAssigneeFallback: an agent-authored
	// comment reaches this one directly, without passing through that caller.
	if issue.TriageState.Valid {
		return commentAgentTrigger{}, false
	}
	squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
		ID:          issue.AssigneeID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		return commentAgentTrigger{}, false
	}
	if authorType == "agent" && authorID == uuidToString(squad.LeaderID) &&
		h.shouldSuppressSquadLeaderSelfTrigger(ctx, issue.ID, squad.LeaderID, squad.ID) {
		return commentAgentTrigger{}, false
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
		ID:          squad.LeaderID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil || !service.AgentHasRuntimeBinding(agent) || agent.ArchivedAt.Valid {
		return commentAgentTrigger{}, false
	}
	if !h.canInvokeAgent(ctx, agent, authorType, authorID, opts.OriginatorUserID, uuidToString(issue.WorkspaceID)) {
		return commentAgentTrigger{}, false
	}
	hasPending, err := h.hasPendingTaskForIssueAndAgent(ctx, issue.ID, squad.LeaderID, opts)
	if err != nil {
		return commentAgentTrigger{}, false
	}
	return commentAgentTrigger{Agent: agent, Source: commentTriggerSourceIssueAssignee, Squad: &squad, AlreadyPending: hasPending}, true
}

func (h *Handler) hasPendingTaskForIssueAndAgent(ctx context.Context, issueID, agentID pgtype.UUID, opts commentTriggerComputeOptions) (bool, error) {
	if !opts.ThreadCommentID.Valid {
		return false, nil
	}
	// Key dedup on the reviewed head so re-pushing to the PR mid-review
	// invalidates dedup and a fresh run enqueues against the new HEAD (TEN-356).
	headSha := h.TaskService.ResolveIssueReviewSHAParam(ctx, issueID)
	if opts.ExcludeTriggerCommentID.Valid {
		return h.Queries.HasPendingTaskForIssueAndAgentExcludingTriggerCommentInThread(ctx, db.HasPendingTaskForIssueAndAgentExcludingTriggerCommentInThreadParams{
			ThreadCommentID:         opts.ThreadCommentID,
			IssueID:                 issueID,
			AgentID:                 agentID,
			ExcludeTriggerCommentID: opts.ExcludeTriggerCommentID,
			HeadSha:                 headSha,
		})
	}
	return h.Queries.HasPendingTaskForIssueAndAgentInThread(ctx, db.HasPendingTaskForIssueAndAgentInThreadParams{
		ThreadCommentID: opts.ThreadCommentID,
		IssueID:         issueID,
		AgentID:         agentID,
		HeadSha:         headSha,
	})
}

// resolveMentionedAgentCommentTriggers parses explicit @agent and @squad
// mentions from the current comment and returns the runnable agent recipients.
// Skips agents with on_mention trigger disabled, and private agents mentioned
// by non-owner members (only the agent owner or workspace admin/owner can
// mention a private agent). A self-mention from a trusted authoring task on
// this issue is suppressed, including during completion replay. Cross-issue
// self-mentions remain explicit handoffs (e.g. a child-issue run notifying the
// parent issue whose assignee is the same agent).
// Note: no issue status gate here — @mention is an explicit action and should
// work even on done/cancelled issues (the agent can reopen the issue if needed).
// commentMentionTarget is one EXPLICIT @agent / @squad mention and how it
// resolved (MUL-4525 §2), or, with Source set, an implicit route that refused
// the author (see implicitRefusalTargets). This is tracked separately from the execution
// triggers: several mentions can resolve to the same executing agent (e.g.
// @Agent A and @Squad S whose leader is A), and each still needs its own
// outcome even though the run is coalesced. Exactly one of the resolution
// fields is set:
//   - ExecAgentID non-empty → the mention runs via that executing agent; its
//     outcome mirrors the agent's enqueue status (queued/coalesced/deferred).
//   - Status set (with ReasonCode) → a terminal, non-executing outcome
//     (blocked, or an A2A self-suppressed squad leader that is deferred).
type commentMentionTarget struct {
	TargetType  string // "agent" | "squad"
	TargetID    string
	ExecAgentID string
	Status      DispatchStatus
	ReasonCode  DispatchReasonCode
	Source      commentAgentTriggerSource
	// unusable carries the refused agent and its verdict for the reasons that
	// need a durable trace (runtime_unusable or runtime_access_denied). Internal
	// to the handler:
	// the resolver runs for the composer PREVIEW as well, so it only records
	// what happened — writing the notice is the trigger path's job.
	unusable *blockedRuntimeNotice
}

// blockedRuntimeNotice is a refusal worth leaving on the issue: which agent, and
// the verdict that names the repair.
type blockedRuntimeNotice struct {
	agent   db.Agent
	verdict service.AgentVerdict
}

func (h *Handler) resolveMentionedAgentCommentTriggers(ctx context.Context, issue db.Issue, mentions []util.Mention, authorType, authorID string, opts commentTriggerComputeOptions) ([]commentAgentTrigger, []commentMentionTarget) {
	wsID := uuidToString(issue.WorkspaceID)
	triggers := make([]commentAgentTrigger, 0, len(mentions))
	// seen dedups EXECUTION by resolved agent id: two mentions resolving to the
	// same agent enqueue only one task. Mapping to the trigger's index lets a
	// squad-leader mention UPGRADE an already-added plain @agent trigger for the
	// same agent — the leader task is a strict superset (it sets is_leader_task
	// and squad_id so the daemon injects the squad briefing), so the merged run
	// must carry that role regardless of mention order.
	seen := make(map[string]int, len(mentions))
	add := func(trigger commentAgentTrigger) {
		id := uuidToString(trigger.Agent.ID)
		if idx, ok := seen[id]; ok {
			if triggers[idx].Source != commentTriggerSourceMentionSquadLeader &&
				trigger.Source == commentTriggerSourceMentionSquadLeader {
				triggers[idx] = trigger
			}
			return
		}
		seen[id] = len(triggers)
		triggers = append(triggers, trigger)
	}
	// targets record one outcome per EXPLICIT mention — deduped by the target
	// the user named (type:id), NOT by executing agent — so no explicitly-named
	// target is silently dropped even when its run coalesces with another's.
	var targets []commentMentionTarget
	targetSeen := make(map[string]struct{}, len(mentions))
	addTarget := func(t commentMentionTarget) {
		key := t.TargetType + ":" + t.TargetID
		if _, ok := targetSeen[key]; ok {
			return
		}
		targetSeen[key] = struct{}{}
		targets = append(targets, t)
	}
	// blockTarget records a mention that will not fire. The invoke gate is
	// evaluated BEFORE any archived/runtime state is read, so a caller who
	// cannot invoke a private target learns only the generic
	// invocation_not_allowed and can never enumerate the target's existence or
	// state from the reason code.
	blockTarget := func(targetType, targetID string, reason DispatchReasonCode) {
		addTarget(commentMentionTarget{TargetType: targetType, TargetID: targetID, Status: DispatchBlocked, ReasonCode: reason})
	}
	// blockUnusableTarget is blockTarget for the verdicts that also need a
	// durable trace. Every author gets it, including a human: the chip and toast
	// carry the reason code but not the repair command, and an agent-authored
	// mention has nobody watching a response at all.
	blockUnusableTarget := func(targetType, targetID string, agent db.Agent, verdict service.AgentVerdict) {
		notice := &blockedRuntimeNotice{agent: agent, verdict: verdict}
		if !service.RuntimeBlockedNeedsNotice(verdict.Reason) {
			notice = nil
		}
		addTarget(commentMentionTarget{
			TargetType: targetType, TargetID: targetID,
			Status: DispatchBlocked, ReasonCode: verdict.Reason, unusable: notice,
		})
	}
	for _, m := range mentions {
		if m.Type == "squad" {
			// @squad mention → trigger the squad's leader agent.
			// The mention id comes from untrusted comment text and MentionRe
			// accepts any hex/dash run (`mention://squad/-`), so it is parsed
			// with the error-returning ParseUUID — the Must* variant would
			// panic the request, and on the create path the comment row is
			// already committed by then. A malformed id is indistinguishable
			// from a well-formed id that owns no squad: same target_unavailable
			// outcome, no run.
			squadUUID, err := util.ParseUUID(m.ID)
			if err != nil {
				blockTarget("squad", m.ID, ReasonTargetUnavailable)
				continue
			}
			squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{
				ID:          squadUUID,
				WorkspaceID: issue.WorkspaceID,
			})
			if err != nil {
				blockTarget("squad", m.ID, ReasonTargetUnavailable)
				continue
			}
			leaderID := squad.LeaderID
			// A2A self-suppression: the author IS this squad's leader and its
			// most recent task on this issue was a leader/generic role (NOT a
			// fresh same-squad worker→leader handoff), so we do not re-fire the
			// leader from its own @mention. The outcome must reflect reality, not
			// assume success (MUL-4525): `deferred` only when a real non-terminal
			// task is still active (its reconcile covers this comment); a query
			// failure is a non-success internal_error, never a fabricated
			// deferred; otherwise nothing runs → self_trigger_suppressed.
			if authorType == "agent" && authorID == uuidToString(leaderID) &&
				h.shouldSuppressSquadLeaderSelfTrigger(ctx, issue.ID, leaderID, squad.ID) {
				active, activeErr := h.hasActiveTaskForIssueAndAgent(ctx, issue.ID, leaderID, opts.ThreadCommentID)
				status, reason := decideSuppressedLeaderOutcome(active, activeErr)
				addTarget(commentMentionTarget{TargetType: "squad", TargetID: m.ID, Status: status, ReasonCode: reason})
				continue
			}
			agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
				ID:          leaderID,
				WorkspaceID: issue.WorkspaceID,
			})
			if err != nil {
				blockTarget("squad", m.ID, ReasonTargetUnavailable)
				continue
			}
			// Private-leader gate first (enumeration-safe: a caller who cannot
			// invoke the leader never learns its archived/runtime state).
			if !h.canInvokeAgent(ctx, agent, authorType, authorID, opts.OriginatorUserID, wsID) {
				blockTarget("squad", m.ID, ReasonInvocationNotAllowed)
				continue
			}
			if agent.ArchivedAt.Valid {
				blockTarget("squad", m.ID, ReasonTargetUnavailable)
				continue
			}
			// Same shared verdict as the direct-agent branch below.
			if verdict, err := service.AgentReadiness(ctx, h.runtimeLookup(obsmetrics.RuntimeLookupSourceComment), agent); err == nil && verdict.Blocked() {
				blockUnusableTarget("squad", m.ID, agent, verdict)
				continue
			}
			hasPending, err := h.hasPendingTaskForIssueAndAgent(ctx, issue.ID, leaderID, opts)
			if err != nil {
				blockTarget("squad", m.ID, ReasonInternalError)
				continue
			}
			add(commentAgentTrigger{Agent: agent, Source: commentTriggerSourceMentionSquadLeader, Squad: &squad, AlreadyPending: hasPending})
			addTarget(commentMentionTarget{TargetType: "squad", TargetID: m.ID, ExecAgentID: uuidToString(leaderID)})
			continue
		}
		if m.Type != "agent" {
			continue
		}
		agentUUID, err := util.ParseUUID(m.ID)
		if err != nil {
			// Untrusted comment text: MentionRe matches any hex/dash run, so a
			// malformed id must not reach the panicking Must* parser. A string
			// that is not a UUID at all cannot name an entity in ANY workspace,
			// so there is no existence to conceal here and the invoke-permission
			// code would be a false cause (MUL-5548): report the same
			// target_unavailable the squad path above already uses. Only the
			// well-formed-but-unresolved case below stays enumeration-safe.
			blockTarget("agent", m.ID, ReasonTargetUnavailable)
			continue
		}
		// Load the agent scoped to the current issue's workspace. Using the
		// bare GetAgent here would let a mention resolve to an agent in a
		// different workspace, and the visibility check below would then be
		// applied against the wrong workspace's roles (a workspace owner in
		// THIS workspace would pass the gate for a private agent that lives
		// in someone else's workspace).
		agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
			ID:          agentUUID,
			WorkspaceID: issue.WorkspaceID,
		})
		if err != nil {
			// Do not reveal whether the id exists (it may be a private agent in
			// another workspace): the generic invocation_not_allowed is returned.
			blockTarget("agent", m.ID, ReasonInvocationNotAllowed)
			continue
		}
		// Private-agent gate first, before any archived/runtime state is read.
		if !h.canInvokeAgent(ctx, agent, authorType, authorID, opts.OriginatorUserID, wsID) {
			blockTarget("agent", m.ID, ReasonInvocationNotAllowed)
			continue
		}
		if agent.ArchivedAt.Valid {
			blockTarget("agent", m.ID, ReasonTargetUnavailable)
			continue
		}
		// One readiness verdict for every admission path (service.AgentReadiness).
		// Only a BLOCKED verdict refuses the mention: an unbound agent has no
		// machine to bring back (MUL-5559), and a machine whose CLI cannot run
		// will not start doing so on its own (MUL-6164). A merely offline
		// runtime keeps queueing — that wait ends by itself when the machine
		// returns, and taking it away would remove a behaviour people rely on.
		if verdict, err := service.AgentReadiness(ctx, h.runtimeLookup(obsmetrics.RuntimeLookupSourceComment), agent); err == nil && verdict.Blocked() {
			blockUnusableTarget("agent", m.ID, agent, verdict)
			continue
		}
		if authorType == "agent" && authorID == uuidToString(agent.ID) && opts.AuthoringTaskID.Valid {
			sourceTask, err := h.Queries.GetAgentTask(ctx, opts.AuthoringTaskID)
			if err != nil {
				blockTarget("agent", m.ID, ReasonInternalError)
				continue
			}
			// Compare the exact authoring task, never the assignee or latest
			// run: the same agent may be notifying this issue from another.
			// Terminal source tasks still match when completion replays a comment.
			if sourceTask.AgentID == agent.ID && sourceTask.IssueID == issue.ID {
				active, activeErr := h.hasActiveTaskForIssueAndAgent(ctx, issue.ID, agent.ID, opts.ThreadCommentID)
				status, reason := decideSuppressedLeaderOutcome(active, activeErr)
				addTarget(commentMentionTarget{TargetType: "agent", TargetID: m.ID, Status: status, ReasonCode: reason})
				continue
			}
		}
		hasPending, err := h.hasPendingTaskForIssueAndAgent(ctx, issue.ID, agentUUID, opts)
		if err != nil {
			blockTarget("agent", m.ID, ReasonInternalError)
			continue
		}
		squad := h.assignedSquadLedBy(ctx, issue, agentUUID)
		if squad != nil && authorType == "agent" && authorID == uuidToString(agentUUID) {
			suppress := h.shouldSuppressSquadLeaderSelfTrigger(ctx, issue.ID, agentUUID, squad.ID)
			if opts.AuthoringTaskID.Valid {
				task, err := h.Queries.GetAgentTask(ctx, opts.AuthoringTaskID)
				if err != nil || task.AgentID != agentUUID {
					blockTarget("agent", m.ID, ReasonInternalError)
					continue
				}
				// Trusted same-issue self-mentions are suppressed above.
				// Cross-issue handoffs remain eligible for the leader role.
				suppress = task.IssueID == issue.ID && (task.IsLeaderTask || task.SquadID != squad.ID)
			}
			if suppress {
				active, activeErr := h.hasActiveTaskForIssueAndAgent(ctx, issue.ID, agentUUID, opts.ThreadCommentID)
				status, reason := decideSuppressedLeaderOutcome(active, activeErr)
				addTarget(commentMentionTarget{TargetType: "agent", TargetID: m.ID, Status: status, ReasonCode: reason})
				continue
			}
		}
		add(commentAgentTrigger{Agent: agent, Source: commentTriggerSourceMentionAgent, Squad: squad, AlreadyPending: hasPending})
		addTarget(commentMentionTarget{TargetType: "agent", TargetID: m.ID, ExecAgentID: uuidToString(agentUUID)})
	}
	return triggers, targets
}

func (h *Handler) UpdateComment(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	commentId := chi.URLParam(r, "commentId")

	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	commentUUID, ok := parseUUIDOrBadRequest(w, commentId, "comment id")
	if !ok {
		return
	}

	// Load comment scoped to current workspace.
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	existing, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
		ID:          commentUUID,
		WorkspaceID: wsUUID,
	})
	// A deleted comment's tombstone has nothing left to edit.
	if err != nil || existing.DeletedAt.Valid {
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}
	if !h.requireIssueIDVisible(w, r, workspaceID, existing.IssueID, http.StatusNotFound, "comment not found") {
		return
	}
	if bound, err := h.Queries.CommentHasTaskSupplement(r.Context(), db.CommentHasTaskSupplementParams{
		CommentID: existing.ID, WorkspaceID: wsUUID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to verify additional message")
		return
	} else if bound {
		writeError(w, http.StatusConflict, "additional messages cannot be edited")
		return
	}
	// A question and its answer are a recorded exchange: the card, the
	// answer an agent acted on, and the Markdown copy other clients show must
	// keep saying the same thing. Delete and ask again instead.
	if existing.Question != nil || existing.QuestionAnswer != nil {
		writeError(w, http.StatusConflict, "questions and answers cannot be edited")
		return
	}

	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}

	// Only the author may edit (MUL-11708). The edited text stays under the
	// author's name and re-runs its mentions, so an edit by anyone else would
	// put words in the author's mouth and dispatch agents on them. Owners and
	// admins moderate by deleting instead.
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	if existing.AuthorType != actorType || uuidToString(existing.AuthorID) != actorID {
		msg := "only the comment author can edit"
		// Older clients show Edit to moderators on other members' comments
		// and display the error text verbatim when the save fails.
		if actorType == "member" && existing.AuthorType == "member" && roleAllowed(member.Role, "owner", "admin") {
			msg = "Only the author can edit this comment. You can still delete it. Refresh the page or update the app to see the current menu."
		}
		writeErrorCode(w, http.StatusForbidden, "comment_author_required", msg)
		return
	}

	var req struct {
		RuntimeOriginatorMode     string            `json:"runtime_originator_mode"`
		RuntimeOriginatorAgentIDs []string          `json:"runtime_originator_agent_ids"`
		RuntimeSourceTaskIDs      map[string]string `json:"runtime_source_task_ids"`
		Content                   string            `json:"content"`
		ContentBase               *string           `json:"content_base,omitempty"`
		AttachmentIDs             *[]string         `json:"attachment_ids"`
		SuppressAgentIDs          []string          `json:"suppress_agent_ids"`
		ExpectedRevision          *int64            `json:"expected_revision,omitempty"`
	}
	if !decodeCommentRequest(w, r, &req) {
		return
	}
	routing, ok := parseCommentRuntimeRouting(w, r, req.RuntimeOriginatorMode, req.RuntimeOriginatorAgentIDs, actorType, actorID)
	if !ok {
		return
	}
	sourceTasks, ok := parseRuntimeSourceTaskIDs(w, r, req.RuntimeSourceTaskIDs, actorType)
	if !ok {
		return
	}
	if len(sourceTasks) > 0 {
		issue, err := h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{
			ID:          existing.IssueID,
			WorkspaceID: wsUUID,
		})
		if err != nil {
			writeError(w, http.StatusNotFound, "issue not found")
			return
		}
		if !h.validateCommentRuntimeSourceTasks(w, r, issue, sourceTasks) {
			return
		}
	}
	// Picks are per-agent: a comment may pin one agent's continuation to its
	// current task while routing another agent through the member's own
	// runtime. Each map applies only to the agents it names.
	if len(sourceTasks) > 0 {
		routing.sourceTasks = sourceTasks
	}

	// See CreateComment: strip NUL / invalid-UTF-8 bytes PostgreSQL's TEXT column
	// rejects before the empty check, so an edit that introduces such a byte
	// can't 500 (GH #5388).
	req.Content = sanitizeNullBytes(req.Content)
	if req.ContentBase != nil {
		sanitized := sanitizeNullBytes(*req.ContentBase)
		req.ContentBase = &sanitized
	}
	if req.Content == "" {
		writeError(w, http.StatusBadRequest, "content is required")
		return
	}
	// A comment stored before the limit existed can still be cut down.
	if writeIfFieldTooLong(w, fieldlimit.CheckCommentContent(req.Content, existing.Content)) {
		return
	}
	// The same mention rule as CreateComment: an edit must not add what a
	// new comment could not carry.
	if h.refuseGuestMention(w, r, workspaceID, userID, actorType, req.Content) {
		return
	}
	if req.ExpectedRevision != nil {
		if *req.ExpectedRevision < 1 {
			writeError(w, http.StatusBadRequest, "expected_revision must be a positive integer")
			return
		}
		if existing.Revision != *req.ExpectedRevision {
			writeRevisionConflict(w, "comment", existing.ID, *req.ExpectedRevision, existing.Revision)
			return
		}
	}
	strictContentEdit := req.ContentBase != nil || req.ExpectedRevision != nil

	var attachmentIDs []pgtype.UUID
	replaceAttachments := req.AttachmentIDs != nil
	if replaceAttachments {
		var ok bool
		attachmentIDs, ok = parseUUIDSliceOrBadRequest(w, *req.AttachmentIDs, "attachment_ids")
		if !ok {
			return
		}
	}
	suppressAgentIDs, ok := parseUUIDSliceOrBadRequest(w, req.SuppressAgentIDs, "suppress_agent_ids")
	if !ok {
		return
	}

	// NOTE: See CreateComment — Markdown is sanitized at render/edit time, not here.
	maxEditRunes := max(fieldlimit.CommentContentMaxChars, utf8.RuneCountInString(existing.Content))
	scannedEdit, commentSaved := h.scanCommentWrite(r.Context(), wsUUID, CommentWrite{
		Content:      req.Content,
		MaxRunes:     maxEditRunes,
		AgentWritten: actorType == "agent",
	}, true)
	req.Content = scannedEdit.Content

	oldContent := existing.Content
	// Preserve the existing authority lineage by default — this path is taken only
	// for an UNCHANGED edit (no re-trigger). When the content changes below, the
	// lineage is re-derived from the EDIT action itself (MUL-4857), never carried
	// over from the comment's original authoring run.
	sourceTaskID := existing.SourceTaskID
	var triggerIssue *db.Issue
	var cancelled []db.AgentTaskQueue
	if oldContent != req.Content {
		issue, err := h.Queries.GetIssue(r.Context(), existing.IssueID)
		if err != nil {
			slog.Warn("load issue for edit post-processing failed", "issue_id", uuidToString(existing.IssueID), "error", err)
			writeError(w, http.StatusInternalServerError, "failed to load issue")
			return
		}
		triggerIssue = &issue
		// A content edit is a NEW action, so its delegation lineage must key on THIS
		// edit. An agent author re-editing its own comment carries the lineage
		// forward (commentSourceTaskID re-stamps the current editing task) — so
		// preview, save, and the deferred completion-reconcile all resolve the
		// authority from this one action. A member editing their own comment
		// CLEARS the lineage so the deferred reconcile fails closed instead of
		// resurrecting an earlier run's authority.
		if actorType == "agent" {
			sourceTaskID = h.commentSourceTaskID(r)
		} else {
			sourceTaskID = pgtype.UUID{}
		}
	}

	updateParams := db.UpdateCommentParams{
		ID:           commentUUID,
		Content:      req.Content,
		SourceTaskID: sourceTaskID,
		// New text replaces the "don't start" choices completion replay keeps.
		SuppressedAgentIds: suppressAgentIDs,
	}
	if req.ContentBase != nil {
		updateParams.ContentBase = pgtype.Text{String: *req.ContentBase, Valid: true}
	}
	if req.ExpectedRevision != nil {
		updateParams.ExpectedRevision = pgtype.Int8{Int64: *req.ExpectedRevision, Valid: true}
	}
	var comment db.Comment
	var issueRevision int64
	var issueUpdatedAt, issueLastActivityAt pgtype.Timestamptz
	transactionalEdit := replaceAttachments || oldContent != req.Content
	if transactionalEdit {
		// Body edits, attachment-set edits, and cancellation of tasks built
		// from the old body are one database outcome. UpdateComment takes the row
		// lock before the attachment replacement, so two modern editors cannot
		// interleave their CAS check and attachment selection. A body + attachment
		// edit is one visible mutation and therefore bumps revision exactly once.
		tx, beginErr := h.beginWakeupWrite(r.Context())
		if beginErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to prepare comment edit")
			return
		}
		defer tx.Rollback(r.Context())
		qtx := h.Queries.WithTx(tx)
		// Unbound drafts this edit may adopt are locked before UpdateComment
		// takes the issue, the order CreateComment uses. The reverse order
		// deadlocks against a comment created with the same draft.
		if replaceAttachments && len(attachmentIDs) > 0 {
			_, err = qtx.LockUnboundAttachmentsForCommentLink(r.Context(), db.LockUnboundAttachmentsForCommentLinkParams{
				WorkspaceID:   existing.WorkspaceID,
				AttachmentIds: attachmentIDs,
				UploaderType:  actorType,
				UploaderID:    parseUUID(actorID),
			})
		}
		var updated db.UpdateCommentRow
		if err == nil {
			updated, err = qtx.UpdateComment(r.Context(), updateParams)
		}
		if err == nil {
			comment = updated.Comment()
			issueRevision = updated.IssueRevision
			issueUpdatedAt, issueLastActivityAt = updated.IssueUpdatedAt, updated.IssueLastActivityAt
		}
		if err == nil && replaceAttachments && len(attachmentIDs) > 0 {
			_, err = qtx.BindUploaderDraftAttachmentsToIssue(r.Context(), db.BindUploaderDraftAttachmentsToIssueParams{
				IssueID:       existing.IssueID,
				WorkspaceID:   existing.WorkspaceID,
				AttachmentIds: attachmentIDs,
				UploaderType:  actorType,
				UploaderID:    parseUUID(actorID),
			})
		}
		if err == nil && replaceAttachments {
			var changed int64
			changed, err = qtx.ReplaceCommentAttachments(r.Context(), db.ReplaceCommentAttachmentsParams{
				CommentID:     comment.ID,
				IssueID:       existing.IssueID,
				AttachmentIds: attachmentIDs,
			})
			// Every requested file must have ended up on the comment. One a
			// concurrent request took first (a comment published with the
			// same draft) refuses the whole edit instead of saving the text
			// without it.
			if err == nil && len(attachmentIDs) > 0 {
				var got []pgtype.UUID
				got, err = qtx.ListCommentAttachmentIDsAmong(r.Context(), db.ListCommentAttachmentIDsAmongParams{
					CommentID:     comment.ID,
					WorkspaceID:   existing.WorkspaceID,
					AttachmentIds: attachmentIDs,
				})
				if err == nil {
					if missing := firstMissingID(attachmentIDs, got); missing.Valid {
						err = commentAttachmentUnavailableError{id: missing}
					}
				}
			}
			if err == nil && changed > 0 && oldContent == req.Content {
				comment, err = qtx.BumpCommentRevision(r.Context(), db.BumpCommentRevisionParams{
					ID:          comment.ID,
					WorkspaceID: existing.WorkspaceID,
				})
			}
		}
		// Last, after the attachments checked out: the runs built from the old
		// body are cancelled in the same transaction, so any failure above
		// rolls back with them still queued.
		if err == nil && oldContent != req.Content {
			cancelled, err = qtx.CancelAgentTasksByTriggerComment(r.Context(), db.CancelAgentTasksByTriggerCommentParams{
				IssueID:   existing.IssueID,
				CommentID: existing.ID,
			})
			if err == nil {
				err = service.SettleTerminalTaskState(r.Context(), qtx, cancelled...)
			}
		}
		if err == nil {
			err = tx.Commit(r.Context())
		}
		if err != nil {
			// Release the issue and comment locks before the error handling
			// below reads them on other connections.
			_ = tx.Rollback(r.Context())
			cancelled = nil
		}
		if err == nil {
			h.TaskService.BroadcastCancelledTasks(r.Context(), uuidToString(existing.WorkspaceID), cancelled)
		}
	} else {
		var updated db.UpdateCommentRow
		updated, err = wakeupWrite(h, r, func(q *db.Queries) (db.UpdateCommentRow, error) {
			return q.UpdateComment(r.Context(), updateParams)
		})
		if err == nil {
			comment = updated.Comment()
			issueRevision = updated.IssueRevision
			issueUpdatedAt, issueLastActivityAt = updated.IssueUpdatedAt, updated.IssueLastActivityAt
		}
	}
	if err != nil {
		slog.Warn("update comment failed", append(logger.RequestAttrs(r), "error", err, "comment_id", commentId)...)
		var unavailable commentAttachmentUnavailableError
		if errors.As(err, &unavailable) {
			writeError(w, http.StatusConflict, "attachment "+uuidToString(unavailable.id)+" is no longer available")
			return
		}
		if errors.Is(err, pgx.ErrNoRows) {
			current, reloadErr := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{ID: commentUUID, WorkspaceID: wsUUID})
			if errors.Is(reloadErr, pgx.ErrNoRows) || (reloadErr == nil && current.DeletedAt.Valid) {
				// Deleted while the edit waited for it.
				writeError(w, http.StatusNotFound, "comment not found")
				return
			}
			if reloadErr == nil && strictContentEdit {
				if req.ExpectedRevision != nil {
					writeRevisionConflict(w, "comment", current.ID, *req.ExpectedRevision, current.Revision)
				} else {
					writeEditConflict(w, "comment", current.ID)
				}
				return
			}
		}
		writeError(w, http.StatusInternalServerError, "failed to update comment")
		return
	}
	if commentSaved != nil {
		commentSaved(r.Context(), comment)
	}
	retriggerEditedComment := func() []CommentTriggerOutcome {
		if oldContent == comment.Content {
			return nil
		}
		issue := *triggerIssue
		var parentComment *db.Comment
		if existing.ParentID.Valid {
			parent, err := h.Queries.GetComment(r.Context(), existing.ParentID)
			if err == nil {
				parentComment = &parent
			}
		}

		h.retriggerCancelledTaskSurvivors(r.Context(), issue, cancelled, existing.ID)
		outcomes, _ := h.triggerTasksForComment(r.Context(), issue, comment, parentComment, actorType, actorID, h.invokeOriginatorFromRequest(r, actorType, actorID), suppressAgentIDs, commentSteerRequest{}, routing)
		return outcomes
	}

	// Fetch reactions and attachments for the updated comment.
	grouped := h.groupReactions(r, []pgtype.UUID{comment.ID})
	groupedAtt := h.groupAttachments(r, []pgtype.UUID{comment.ID})
	cid := uuidToString(comment.ID)
	resp := commentToResponse(comment, grouped[cid], groupedAtt[cid])
	if comment.SourceTaskID.Valid && !comment.DeletedAt.Valid {
		resp.SourceTaskRuntime = h.loadCommentSourceTaskRuntimes(r.Context(), wsUUID, []db.Comment{comment})[uuidToString(comment.SourceTaskID)]
	}
	h.decorateCommentReplyAction(r, workspaceID, &resp)
	resp.IssueRevision = issueRevision
	slog.Info("comment updated", append(logger.RequestAttrs(r), "comment_id", commentId)...)
	eventPayload := map[string]any{"comment": resp}
	if issueRevision > 0 {
		eventPayload["issue_revision"] = issueRevision
		service.AddCommentIssueTouch(eventPayload, issueUpdatedAt, issueLastActivityAt)
	}
	h.publish(protocol.EventCommentUpdated, workspaceID, actorType, actorID, eventPayload)

	// The broadcast above intentionally omits trigger_outcomes — it is the
	// editor's private feedback, not shared timeline state (MUL-4525 §2).
	resp.TriggerOutcomes = retriggerEditedComment()

	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) scanCommentWrite(ctx context.Context, workspaceID pgtype.UUID, write CommentWrite, edit bool) (CommentWrite, func(context.Context, db.Comment)) {
	var saved func(context.Context, db.Comment)
	if h.commentScanner != nil {
		write, saved = h.commentScanner.ScanComment(ctx, workspaceID, write, edit)
	}
	if write.AgentWritten {
		// After the scan, which has to see a credential to record it.
		write = redactAgentWrite(write)
	}
	return write, saved
}

// redactAgentWrite masks credentials in a comment an agent writes: it can paste
// its own task token into one. A question card's fields are masked too and its
// Markdown copy rendered from them, so an answer quoting the card is clean.
func redactAgentWrite(write CommentWrite) CommentWrite {
	mask := func(text string, _ int) string { return redact.Comment(text) }
	content, question, _, isQuestion := agentquestion.RewriteQuestionComment(write.Content, write.Question, mask, write.MaxRunes)
	if !isQuestion {
		content = redact.Comment(write.Content)
	}
	write.Content, write.Question = content, question
	return write
}

// RewriteComment replaces a comment's text and any structured question/answer
// JSON using rewrite(text, maxRunes) on the actor's behalf and broadcasts the
// edit. Unlike an edit through UpdateComment it neither cancels nor starts
// agent runs: the text is being cleaned, not changed. It reports false when
// rewrite left every field as is, and pgx.ErrNoRows when the comment is gone
// or changed underneath it.
func (h *Handler) RewriteComment(r *http.Request, workspaceID, commentID pgtype.UUID, rewrite func(text string, maxRunes int) string, actorType, actorID string) (db.Comment, bool, error) {
	existing, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{ID: commentID, WorkspaceID: workspaceID})
	if err != nil {
		return db.Comment{}, false, err
	}
	if existing.DeletedAt.Valid {
		return db.Comment{}, false, pgx.ErrNoRows
	}
	maxRunes := max(fieldlimit.CommentContentMaxChars, utf8.RuneCountInString(existing.Content))
	content := existing.Content
	questionJSON := existing.Question
	answerJSON := existing.QuestionAnswer
	changed := false
	switch {
	case len(existing.Question) > 0:
		var ok bool
		content, questionJSON, changed, ok = agentquestion.RewriteQuestionComment(existing.Content, existing.Question, rewrite, maxRunes)
		if !ok {
			content = rewrite(existing.Content, maxRunes)
			changed = content != existing.Content
		}
	case len(existing.QuestionAnswer) > 0:
		var parentQuestion []byte
		parentID := existing.ParentID
		if !parentID.Valid {
			var ap agentquestion.AnswerPayload
			if json.Unmarshal(existing.QuestionAnswer, &ap) == nil && ap.QuestionCommentID != "" {
				parentID = parseUUID(ap.QuestionCommentID)
			}
		}
		if parentID.Valid {
			if parent, getErr := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
				ID:          parentID,
				WorkspaceID: workspaceID,
			}); getErr == nil && !parent.DeletedAt.Valid {
				parentQuestion = parent.Question
			}
		}
		var renderedOK bool
		content, answerJSON, changed, renderedOK = agentquestion.RewriteAnswerComment(existing.Content, parentQuestion, existing.QuestionAnswer, rewrite, maxRunes)
		if !renderedOK {
			content = rewrite(existing.Content, maxRunes)
			changed = changed || content != existing.Content
		}
	default:
		content = rewrite(existing.Content, maxRunes)
		changed = content != existing.Content
	}
	if !changed {
		return existing, false, nil
	}
	updated, err := wakeupWrite(h, r, func(q *db.Queries) (db.RewriteCommentRow, error) {
		return q.RewriteComment(r.Context(), db.RewriteCommentParams{
			ID:               commentID,
			Content:          content,
			Question:         questionJSON,
			QuestionAnswer:   answerJSON,
			ExpectedRevision: existing.Revision,
		})
	})
	if err != nil {
		return db.Comment{}, false, err
	}
	comment := updated.Comment()
	cid := uuidToString(comment.ID)
	resp := commentToResponse(comment, h.groupReactions(r, []pgtype.UUID{comment.ID})[cid], h.groupAttachments(r, []pgtype.UUID{comment.ID})[cid])
	if comment.SourceTaskID.Valid && !comment.DeletedAt.Valid {
		resp.SourceTaskRuntime = h.loadCommentSourceTaskRuntimes(r.Context(), workspaceID, []db.Comment{comment})[uuidToString(comment.SourceTaskID)]
	}
	h.decorateCommentReplyAction(r, uuidToString(workspaceID), &resp)
	resp.IssueRevision = updated.IssueRevision
	payload := map[string]any{"comment": resp}
	if updated.IssueRevision > 0 {
		payload["issue_revision"] = updated.IssueRevision
		service.AddCommentIssueTouch(payload, updated.IssueUpdatedAt, updated.IssueLastActivityAt)
	}
	h.publish(protocol.EventCommentUpdated, uuidToString(workspaceID), actorType, actorID, payload)
	return comment, true, nil
}

func (h *Handler) DeleteComment(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	commentId := chi.URLParam(r, "commentId")

	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	commentUUID, ok := parseUUIDOrBadRequest(w, commentId, "comment id")
	if !ok {
		return
	}

	// Load comment scoped to current workspace.
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	comment, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
		ID:          commentUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}
	if !h.requireIssueIDVisible(w, r, workspaceID, comment.IssueID, http.StatusNotFound, "comment not found") {
		return
	}

	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}

	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	isAuthor := comment.AuthorType == actorType && uuidToString(comment.AuthorID) == actorID
	isAdmin := roleAllowed(member.Role, "owner", "admin")
	if !isAuthor && !isAdmin {
		writeError(w, http.StatusForbidden, "only comment author or admin can delete")
		return
	}
	issue, err := h.Queries.GetIssue(r.Context(), comment.IssueID)
	hasIssue := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("load issue for delete post-processing failed", "issue_id", uuidToString(comment.IssueID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to load issue")
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		// The issue delete may have won the race after GetCommentInWorkspace.
		// Continue so DeleteComment can report whether the comment itself still
		// existed; touching issue activity is intentionally best effort.
		slog.Info("comment parent issue no longer exists", "issue_id", uuidToString(comment.IssueID), "comment_id", commentId)
	}

	if comment.DeletedAt.Valid {
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}

	opCtx := r.Context()
	if comment.QuestionAnswer != nil {
		// Cancelling an answer's run, deleting the answer and reopening its
		// question must finish together: a client that disconnects halfway
		// would otherwise leave the question closed with its run cancelled.
		var cancelOp context.CancelFunc
		opCtx, cancelOp = context.WithTimeout(context.WithoutCancel(r.Context()), questionFollowUpTimeout)
		defer cancelOp()
	}
	deleted, err := h.deleteComment(opCtx, comment.ID, comment.WorkspaceID)
	if err != nil {
		slog.Warn("delete comment failed", append(logger.RequestAttrs(r), "error", err, "comment_id", commentId)...)
		if errors.Is(err, errTaskSupplementInFlight) {
			writeError(w, http.StatusConflict, "additional message is still being delivered")
		} else if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "comment not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to delete comment")
		}
		return
	}

	h.TaskService.BroadcastCancelledTasks(opCtx, workspaceID, deleted.CancelledTasks)
	h.deleteS3Objects(r.Context(), deleted.AttachmentURLs)
	slog.Info("comment deleted", append(logger.RequestAttrs(r),
		"comment_id", commentId,
		"issue_id", uuidToString(comment.IssueID),
		"tombstoned", deleted.Tombstone != nil,
		"removed_count", len(deleted.RemovedIDs),
	)...)
	// A tombstone is still part of the thread, so clients replace it in place
	// through the ordinary update event; removed rows get one delete event each.
	if deleted.Tombstone != nil {
		resp := commentToResponse(*deleted.Tombstone, nil, nil)
		resp.IssueRevision = deleted.IssueRevision
		eventPayload := map[string]any{"comment": resp}
		if deleted.IssueRevision > 0 {
			eventPayload["issue_revision"] = deleted.IssueRevision
			service.AddCommentIssueTouch(eventPayload, deleted.IssueUpdatedAt, deleted.IssueLastActivityAt)
		}
		h.publish(protocol.EventCommentUpdated, workspaceID, actorType, actorID, eventPayload)
	}
	for _, removedID := range deleted.RemovedIDs {
		eventPayload := map[string]any{
			"comment_id": uuidToString(removedID),
			"issue_id":   uuidToString(comment.IssueID),
		}
		if deleted.IssueRevision > 0 {
			eventPayload["issue_revision"] = deleted.IssueRevision
			service.AddCommentIssueTouch(eventPayload, deleted.IssueUpdatedAt, deleted.IssueLastActivityAt)
		}
		h.publish(protocol.EventCommentDeleted, workspaceID, actorType, actorID, eventPayload)
	}
	if hasIssue {
		h.retriggerCancelledTaskSurvivors(opCtx, issue, deleted.CancelledTasks, comment.ID)
	}
	h.announceReopenedQuestions(r, deleted, actorType, actorID)
	w.WriteHeader(http.StatusNoContent)
}

// commentDeletion is the committed outcome of deleteComment.
type commentDeletion struct {
	CancelledTasks []db.AgentTaskQueue
	// Tombstone is the cleared row when the comment still had replies.
	Tombstone *db.Comment
	// RemovedIDs lists every row removed outright: the comment itself when it
	// had no replies, followed by each tombstone ancestor that lost its last
	// reply as a result, nearest first.
	RemovedIDs []pgtype.UUID
	// AttachmentURLs are the deleted comment's storage objects, for cleanup
	// after commit.
	AttachmentURLs []string
	IssueRevision  int64
	// IssueUpdatedAt and IssueLastActivityAt are the issue's timestamps after
	// the delete touched it, broadcast with IssueRevision.
	IssueUpdatedAt      pgtype.Timestamptz
	IssueLastActivityAt pgtype.Timestamptz
	// ReopenedQuestions holds the agent question the deleted comment had
	// answered, opened again in the same transaction.
	ReopenedQuestions []db.Comment
	// RestoredReminders are the reopened questions' "Waiting for your answer"
	// inbox items, brought back in the same transaction.
	RestoredReminders []restoredQuestionReminder
	// UndeliveredReminders are those of an unannounced answer, brought back in
	// the same transaction. Their recipients have not heard of them yet.
	UndeliveredReminders []db.InboxItem
}

// lockCommentAttachments validates and pins the full requested set, including
// existing issue attachments. The caller must already hold the issue's row
// lock and have locked ownerless uploads before it; see CreateComment.
// commentAttachmentUnavailableError reports a requested attachment that a
// comment edit could not take, so the edit is rolled back.
type commentAttachmentUnavailableError struct{ id pgtype.UUID }

func (e commentAttachmentUnavailableError) Error() string {
	return "attachment " + uuidToString(e.id) + " is no longer available"
}

// firstMissingID returns the first id in want that is not in have.
func firstMissingID(want, have []pgtype.UUID) pgtype.UUID {
	seen := make(map[pgtype.UUID]struct{}, len(have))
	for _, id := range have {
		seen[id] = struct{}{}
	}
	for _, id := range want {
		if _, ok := seen[id]; !ok {
			return id
		}
	}
	return pgtype.UUID{}
}

func lockCommentAttachments(ctx context.Context, qtx *db.Queries, workspaceID, issueID pgtype.UUID, ids, unboundIDs []pgtype.UUID) (missing pgtype.UUID, err error) {
	locked, err := qtx.LockAttachmentsForCommentLink(ctx, db.LockAttachmentsForCommentLinkParams{
		WorkspaceID:   workspaceID,
		IssueID:       issueID,
		AttachmentIds: ids,
	})
	if err != nil {
		return pgtype.UUID{}, err
	}
	have := make(map[pgtype.UUID]struct{}, len(locked)+len(unboundIDs))
	for _, id := range unboundIDs {
		have[id] = struct{}{}
	}
	for _, id := range locked {
		have[id] = struct{}{}
	}
	for _, id := range ids {
		if _, ok := have[id]; !ok {
			return id, nil
		}
	}
	return pgtype.UUID{}, nil
}

// withLiveCommentLock runs write in a transaction that first locks the
// comment's issue and then the comment — the order every comment mutation
// takes — and only while the comment is live. Writes to a comment's children
// (reactions, attachments) go through it so none can land on a tombstone, even
// when the delete commits while this waits. Returns pgx.ErrNoRows when the
// comment is gone or deleted.
func (h *Handler) withLiveCommentLock(ctx context.Context, commentID, workspaceID pgtype.UUID, write func(*db.Queries) error) error {
	tx, err := h.beginWakeupWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if _, err := qtx.LockLiveComment(ctx, db.LockLiveCommentParams{ID: commentID, WorkspaceID: workspaceID}); err != nil {
		return err
	}
	if err := write(qtx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// commentTombstonePruneDepth bounds the upward walk over tombstone ancestors,
// matching the depth bound of the ancestor path queries.
const commentTombstonePruneDepth = 256

var errTaskSupplementInFlight = errors.New("additional message is still being delivered")

// deleteComment deletes exactly one comment (#8296). A comment that still has
// replies becomes a tombstone — content, attachments, reactions and resolution
// cleared, row kept — so each reply stays attached to its direct parent. A
// comment without replies is removed, along with every tombstone ancestor
// that is left without replies. Nothing here relies on a foreign key action
// (MUL-11572): the removed comments' attachments, reactions and task
// references are cleared explicitly.
//
// Returns pgx.ErrNoRows when the comment is already gone or already deleted.
// commentDeleteGuard runs inside the delete transaction right after the
// comment row is locked; an error aborts the delete. With the row locked, no
// task can start referencing the comment until the delete commits, so a guard
// that reads the task queue sees the final word.
type commentDeleteGuard func(qtx *db.Queries, target db.Comment) error

func (h *Handler) deleteComment(ctx context.Context, commentID, workspaceID pgtype.UUID, guards ...commentDeleteGuard) (commentDeletion, error) {
	return h.deleteCommentWith(ctx, commentID, workspaceID, commentDeleteOptions{guards: guards})
}

// commentDeleteOptions tunes deleteCommentWith for callers other than a
// member deleting a comment.
type commentDeleteOptions struct {
	guards []commentDeleteGuard
	// unannouncedAnswer marks the comment as an answer nobody was told about
	// (withdrawQuestionAnswer). It never retired the question's reminders, so
	// one its recipient archived stays archived. The only reminders to bring
	// back are those written while this answer held the question closed.
	unannouncedAnswer bool
}

func (h *Handler) deleteCommentWith(ctx context.Context, commentID, workspaceID pgtype.UUID, opts commentDeleteOptions) (commentDeletion, error) {
	var out commentDeletion
	tx, err := h.beginWakeupWrite(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	target, err := qtx.LockCommentForDelete(ctx, db.LockCommentForDeleteParams{
		ID:          commentID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return out, err
	}
	for _, guard := range opts.guards {
		if err := guard(qtx, target); err != nil {
			return out, err
		}
	}
	if err := qtx.DeleteCommentDeliveryObligationsForComment(ctx, target.ID); err != nil {
		return out, err
	}
	// Keep receipt admission locked through deletion so a concurrent retry
	// cannot resurrect or deliver the content being removed.
	receipts, receiptErr := qtx.LockTaskSupplementsByComment(ctx, db.LockTaskSupplementsByCommentParams{
		CommentID: commentID, WorkspaceID: workspaceID,
	})
	if receiptErr != nil {
		return out, receiptErr
	}
	for _, receipt := range receipts {
		if receipt.Status == "pending" || receipt.Status == "delivering" {
			return out, errTaskSupplementInFlight
		}
	}
	if len(receipts) > 0 {
		if err := qtx.DeleteTaskSupplementByComment(ctx, db.DeleteTaskSupplementByCommentParams{
			CommentID: commentID, WorkspaceID: workspaceID,
		}); err != nil {
			return out, err
		}
	}
	out.CancelledTasks, err = qtx.CancelAgentTasksByTriggerComment(ctx, db.CancelAgentTasksByTriggerCommentParams{
		IssueID:   target.IssueID,
		CommentID: target.ID,
	})
	if err != nil {
		return out, err
	}
	if err := service.SettleTerminalTaskState(ctx, qtx, out.CancelledTasks...); err != nil {
		return out, err
	}
	// Separate statement on purpose: its snapshot postdates the locks above,
	// so it sees every committed reply, and none can be added while they are
	// held.
	hasReplies, err := qtx.CommentHasReplies(ctx, db.CommentHasRepliesParams{
		ID:          target.ID,
		WorkspaceID: target.WorkspaceID,
	})
	if err != nil {
		return out, err
	}

	// The target's files and reactions go whether it is removed or
	// tombstoned (no foreign key cascades them any more, MUL-11572). The
	// target is locked, so nothing can add one.
	out.AttachmentURLs, err = deleteCommentChildren(ctx, qtx, target.WorkspaceID, []pgtype.UUID{target.ID})
	if err != nil {
		return out, err
	}

	if hasReplies {
		tombstone, err := qtx.TombstoneComment(ctx, db.TombstoneCommentParams{
			ID:          target.ID,
			WorkspaceID: target.WorkspaceID,
		})
		if err != nil {
			return out, err
		}
		// A deleted delegated-failure recovery signal is withdrawn: settle it so
		// the recovery sweeper stops scanning its row. A no-op for every other
		// comment.
		if _, err := qtx.SettleDelegatedFailureRecoveryComment(ctx, target.ID); err != nil {
			return out, err
		}
		out.Tombstone = &tombstone
	} else {
		removed, err := qtx.DeleteLeafComment(ctx, db.DeleteLeafCommentParams{
			ID:          target.ID,
			WorkspaceID: target.WorkspaceID,
		})
		if err != nil {
			return out, err
		}
		out.RemovedIDs = append(out.RemovedIDs, removed.ID)
		parentID := removed.ParentID
		for depth := 0; parentID.Valid && depth < commentTombstonePruneDepth; depth++ {
			pruned, err := qtx.DeleteReplylessCommentTombstone(ctx, db.DeleteReplylessCommentTombstoneParams{
				ID:          parentID,
				WorkspaceID: target.WorkspaceID,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				// A live comment, or a tombstone other replies still hold.
				break
			}
			if err != nil {
				return out, err
			}
			out.RemovedIDs = append(out.RemovedIDs, pruned.ID)
			parentID = pruned.ParentID
		}
	}

	// A pruned tombstone has no files or reactions left: its own delete
	// cleared them, and withLiveCommentLock keeps new ones off it. Clear them
	// anyway, as its foreign keys did.
	if len(out.RemovedIDs) > 1 {
		urls, err := deleteCommentChildren(ctx, qtx, target.WorkspaceID, out.RemovedIDs[1:])
		if err != nil {
			return out, err
		}
		out.AttachmentURLs = append(out.AttachmentURLs, urls...)
	}
	// Runs that named a removed comment as their trigger stay as history.
	if len(out.RemovedIDs) > 0 {
		if err := qtx.DetachTasksFromComments(ctx, out.RemovedIDs); err != nil {
			return out, err
		}
	}

	// Deleting an agent question's accepted answer opens the question again,
	// in this transaction: the answer's run is cancelled with it, and a
	// question left closed would have nothing acting on it (MUL-7067).
	if target.QuestionAnswer != nil {
		reopened, err := qtx.ReopenCommentQuestion(ctx, db.ReopenCommentQuestionParams{
			WorkspaceID:     target.WorkspaceID,
			AnswerCommentID: target.ID,
		})
		if err != nil {
			return out, err
		}
		out.ReopenedQuestions = reopened
		// The reminder comes back in the same commit, under the question
		// row's lock, so a dismissal that follows this delete retires it
		// again instead of being undone by a late restore (MUL-11760).
		for _, question := range reopened {
			if opts.unannouncedAnswer {
				items, err := qtx.RestoreQuestionCardsClosedByAnswer(ctx, db.RestoreQuestionCardsClosedByAnswerParams{
					WorkspaceID:     question.WorkspaceID,
					IssueID:         question.IssueID,
					CommentID:       uuidToString(question.ID),
					AnswerCommentID: uuidToString(target.ID),
				})
				if err != nil {
					return out, err
				}
				out.UndeliveredReminders = append(out.UndeliveredReminders, items...)
				continue
			}
			rows, err := qtx.UnarchiveInboxByIssueTypeAndComment(ctx, db.UnarchiveInboxByIssueTypeAndCommentParams{
				WorkspaceID: question.WorkspaceID,
				IssueID:     question.IssueID,
				Type:        agentQuestionInboxType,
				CommentID:   uuidToString(question.ID),
			})
			if err != nil {
				return out, err
			}
			for _, row := range rows {
				out.RestoredReminders = append(out.RestoredReminders, restoredQuestionReminder{Question: question, Row: row})
			}
		}
	}

	// The comment's content is gone whether it was removed or tombstoned, so a
	// wakeup scheduled from it no longer points at it.
	if err := qtx.DetachWakeupsFromComments(ctx, db.DetachWakeupsFromCommentsParams{
		WorkspaceID: target.WorkspaceID,
		CommentIds:  append([]pgtype.UUID{target.ID}, out.RemovedIDs...),
	}); err != nil {
		return out, err
	}

	touched, err := qtx.TouchIssueForCommentDelete(ctx, db.TouchIssueForCommentDeleteParams{
		IssueID:     target.IssueID,
		WorkspaceID: target.WorkspaceID,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	out.IssueRevision = touched.Revision
	out.IssueUpdatedAt, out.IssueLastActivityAt = touched.UpdatedAt, touched.LastActivityAt
	if err := tx.Commit(ctx); err != nil {
		return out, err
	}
	return out, nil
}

// deleteCommentChildren deletes the files and reactions of comments the caller
// has locked, returning the files' storage URLs for cleanup after commit.
func deleteCommentChildren(ctx context.Context, qtx *db.Queries, workspaceID pgtype.UUID, commentIDs []pgtype.UUID) ([]string, error) {
	urls, err := qtx.DeleteCommentAttachments(ctx, db.DeleteCommentAttachmentsParams{
		CommentIds:  commentIDs,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return nil, err
	}
	if err := qtx.DeleteCommentReactions(ctx, db.DeleteCommentReactionsParams{
		CommentIds:  commentIDs,
		WorkspaceID: workspaceID,
	}); err != nil {
		return nil, err
	}
	return urls, nil
}

// retriggerCancelledTaskSurvivors repairs the surviving inputs from a
// batch containing a comment that was edited or deleted. Cancellation releases
// the one-pending-task constraint; every other comment is replayed through the
// normal authorization/routing path, scoped to the agent whose task carried
// it. Chronological replay makes those survivors coalesce back into one batch
// and lets the latest real comment restamp originator + connected-app context.
func (h *Handler) retriggerCancelledTaskSurvivors(ctx context.Context, issue db.Issue, cancelled []db.AgentTaskQueue, excludedCommentID pgtype.UUID) {
	if len(cancelled) == 0 {
		return
	}
	targetsByComment := make(map[string]map[string]pgtype.UUID)
	for _, task := range cancelled {
		if !task.AgentID.Valid {
			continue
		}
		plannedCommentIDs := append([]pgtype.UUID{}, task.CoalescedCommentIds...)
		if task.TriggerCommentID.Valid {
			plannedCommentIDs = append(plannedCommentIDs, task.TriggerCommentID)
		}
		for _, commentID := range plannedCommentIDs {
			if !commentID.Valid || (excludedCommentID.Valid && commentID == excludedCommentID) {
				continue
			}
			commentKey := uuidToString(commentID)
			if targetsByComment[commentKey] == nil {
				targetsByComment[commentKey] = make(map[string]pgtype.UUID)
			}
			targetsByComment[commentKey][uuidToString(task.AgentID)] = task.AgentID
		}
	}

	comments := make([]db.Comment, 0, len(targetsByComment))
	for commentID := range targetsByComment {
		comment, err := h.Queries.GetComment(ctx, parseUUID(commentID))
		if err != nil {
			slog.Warn("retrigger cancelled comment batch: load survivor failed",
				"issue_id", uuidToString(issue.ID), "comment_id", commentID, "error", err)
			continue
		}
		// A tombstone is a deleted input, not a survivor.
		if comment.IssueID != issue.ID || comment.DeletedAt.Valid {
			continue
		}
		comments = append(comments, comment)
	}
	sort.Slice(comments, func(i, j int) bool {
		if !comments[i].CreatedAt.Time.Equal(comments[j].CreatedAt.Time) {
			return comments[i].CreatedAt.Time.Before(comments[j].CreatedAt.Time)
		}
		return uuidToString(comments[i].ID) < uuidToString(comments[j].ID)
	})

	for i := range comments {
		comment := comments[i]
		if isNoteComment(comment.Content) {
			continue
		}
		// Platform recovery comments bypass generic member/agent routing. If
		// editing or deleting another comment cancelled the queued batch that
		// carried one, replay it through the durable delegated-failure path so
		// the cancelled, undelivered task cannot swallow the obligation.
		if service.IsDelegatedFailureRecoveryComment(comment) {
			if err := h.TaskService.DispatchDelegatedFailureRecoveryComment(ctx, comment, pgtype.UUID{}); err != nil {
				slog.Warn("retrigger cancelled comment batch: delegated failure recovery replay failed",
					"issue_id", uuidToString(issue.ID),
					"comment_id", uuidToString(comment.ID),
					"error", err,
				)
			}
			continue
		}
		var parentComment *db.Comment
		if comment.ParentID.Valid {
			if parent, err := h.Queries.GetComment(ctx, comment.ParentID); err == nil {
				parentComment = &parent
			}
		}
		actorType := comment.AuthorType
		actorID := uuidToString(comment.AuthorID)
		originatorUserID := actorID
		if actorType != "member" {
			originatorUserID = uuidToString(h.TaskService.ResolveOriginatorFromTriggerComment(ctx, issue.WorkspaceID, comment.ID))
		}
		triggers, _ := h.computeCommentAgentTriggers(ctx, issue, comment.Content, parentComment, actorType, actorID, commentTriggerComputeOptions{
			ExcludeTriggerCommentID: comment.ID,
			AuthoringTaskID:         comment.SourceTaskID,
			OriginatorUserID:        originatorUserID,
		})
		targets := targetsByComment[uuidToString(comment.ID)]
		scoped := make([]commentAgentTrigger, 0, len(targets))
		for _, trigger := range triggers {
			if _, ok := targets[uuidToString(trigger.Agent.ID)]; ok {
				scoped = append(scoped, trigger)
			}
		}
		if len(scoped) == 0 {
			for agentID := range targets {
				scoped = append(scoped, h.replayAcceptedAgentFallback(ctx, issue, comment.Content, parentComment, actorType, actorID, commentTriggerComputeOptions{
					ExcludeTriggerCommentID: comment.ID,
					AuthoringTaskID:         comment.SourceTaskID,
					OriginatorUserID:        originatorUserID,
				}, agentID)...)
			}
		}
		scoped = filterSuppressedCommentAgentTriggers(scoped, comment.SuppressedAgentIds)
		if len(scoped) > 0 {
			h.enqueueCommentAgentTriggers(ctx, issue, commentDeliverySource{Comment: comment, ActorType: actorType, ActorID: actorID, OriginatorUserID: originatorUserID}, scoped)
		}
	}
}

// loadCommentForActor resolves a {commentId} URL param to a comment in the
// caller's workspace. Returns the comment, the workspace UUID, the actor
// identity, and ok. Resolve / unresolve handlers share this scaffolding so the
// workspace membership + tenant guard stay identical. Any comment (root or
// reply) may be resolved: resolving a root collapses the whole thread; resolving
// a reply marks it as the thread's resolution. Which one is the thread's
// resolution is a pure frontend derivation, so the backend stays a plain setter.
func (h *Handler) loadCommentForActor(w http.ResponseWriter, r *http.Request) (db.Comment, string, string, string, bool) {
	commentId := chi.URLParam(r, "commentId")
	userID, ok := requireUserID(w, r)
	if !ok {
		return db.Comment{}, "", "", "", false
	}
	commentUUID, ok := parseUUIDOrBadRequest(w, commentId, "comment id")
	if !ok {
		return db.Comment{}, "", "", "", false
	}
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return db.Comment{}, "", "", "", false
	}
	if _, ok := h.workspaceMember(w, r, workspaceID); !ok {
		return db.Comment{}, "", "", "", false
	}
	comment, err := h.Queries.GetCommentInWorkspace(r.Context(), db.GetCommentInWorkspaceParams{
		ID:          commentUUID,
		WorkspaceID: wsUUID,
	})
	// A deleted comment's tombstone cannot be a thread's resolution.
	if err != nil || comment.DeletedAt.Valid {
		writeError(w, http.StatusNotFound, "comment not found")
		return db.Comment{}, "", "", "", false
	}
	if !h.requireIssueIDVisible(w, r, workspaceID, comment.IssueID, http.StatusNotFound, "comment not found") {
		return db.Comment{}, "", "", "", false
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	return comment, workspaceID, actorType, actorID, true
}

func (h *Handler) ResolveComment(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	comment, workspaceID, actorType, actorID, ok := h.loadCommentForActor(w, r)
	if !ok {
		return
	}
	wasResolved := comment.ResolvedAt.Valid

	actorUUID, err := util.ParseUUID(actorID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid actor id")
		return
	}

	// Single-resolution invariant: a thread has at most one resolved comment, so
	// resolving this one must clear any other resolution in the same thread. Both
	// writes run in one tx — clearing the old resolution and setting the new one
	// is atomic, so a crash can never leave two resolutions (or none) visible.
	tx, err := h.beginWakeupWrite(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve comment")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	cleared, err := qtx.ClearOtherThreadResolutions(r.Context(), db.ClearOtherThreadResolutionsParams{
		TargetID:    comment.ID,
		IssueID:     comment.IssueID,
		WorkspaceID: comment.WorkspaceID,
	})
	if err != nil {
		slog.Warn("clear other thread resolutions failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(comment.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to resolve comment")
		return
	}

	updated, err := qtx.ResolveComment(r.Context(), db.ResolveCommentParams{
		ID:             comment.ID,
		ResolvedByType: pgtype.Text{String: actorType, Valid: true},
		ResolvedByID:   actorUUID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// Deleted after it was loaded.
		writeError(w, http.StatusNotFound, "comment not found")
		return
	}
	if err != nil {
		slog.Warn("resolve comment failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(comment.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to resolve comment")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		slog.Warn("resolve comment commit failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(comment.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to resolve comment")
		return
	}

	// Emit a comment:unresolved per cleared sibling so granular realtime
	// consumers (which patch a single comment in place) drop the stale
	// resolution instead of showing two. Published after commit so no event ever
	// describes an uncommitted state.
	for _, c := range cleared {
		clearedID := uuidToString(c.ID)
		clearedReactions := h.groupReactions(r, []pgtype.UUID{c.ID})
		clearedAtt := h.groupAttachments(r, []pgtype.UUID{c.ID})
		clearedResp := commentToResponse(c, clearedReactions[clearedID], clearedAtt[clearedID])
		h.decorateCommentReplyAction(r, workspaceID, &clearedResp)
		slog.Info("comment unresolved (replaced)", append(logger.RequestAttrs(r), "comment_id", clearedID)...)
		h.publish(protocol.EventCommentUnresolved, workspaceID, actorType, actorID, map[string]any{"comment": clearedResp})
	}

	grouped := h.groupReactions(r, []pgtype.UUID{updated.ID})
	groupedAtt := h.groupAttachments(r, []pgtype.UUID{updated.ID})
	cid := uuidToString(updated.ID)
	resp := commentToResponse(updated, grouped[cid], groupedAtt[cid])
	h.decorateCommentReplyAction(r, workspaceID, &resp)

	// Suppress the target event on a re-resolve no-op so consumers do not
	// re-process an unchanged thread (notifications, log spam). Cleared siblings
	// still get their own events above — those rows did change.
	if !wasResolved {
		slog.Info("comment resolved", append(logger.RequestAttrs(r), "comment_id", cid)...)
		h.publish(protocol.EventCommentResolved, workspaceID, actorType, actorID, map[string]any{"comment": resp})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) UnresolveComment(w http.ResponseWriter, r *http.Request) {
	r = h.withWakeupActor(r)
	comment, workspaceID, actorType, actorID, ok := h.loadCommentForActor(w, r)
	if !ok {
		return
	}
	wasResolved := comment.ResolvedAt.Valid

	updated, err := wakeupWrite(h, r, func(q *db.Queries) (db.Comment, error) {
		return q.UnresolveComment(r.Context(), comment.ID)
	})
	if err != nil {
		slog.Warn("unresolve comment failed", append(logger.RequestAttrs(r), "error", err, "comment_id", uuidToString(comment.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to unresolve comment")
		return
	}

	grouped := h.groupReactions(r, []pgtype.UUID{updated.ID})
	groupedAtt := h.groupAttachments(r, []pgtype.UUID{updated.ID})
	cid := uuidToString(updated.ID)
	resp := commentToResponse(updated, grouped[cid], groupedAtt[cid])
	h.decorateCommentReplyAction(r, workspaceID, &resp)

	if wasResolved {
		slog.Info("comment unresolved", append(logger.RequestAttrs(r), "comment_id", cid)...)
		h.publish(protocol.EventCommentUnresolved, workspaceID, actorType, actorID, map[string]any{"comment": resp})
	}
	writeJSON(w, http.StatusOK, resp)
}

// filterHiddenDelegatedFailureComments omits childless platform recovery
// outbox rows from comment list endpoints (such as `multica issue comment list`)
// unless the caller explicitly anchored `--thread` on that row or the row has
// legacy replies attached to it (MUL-10854).
func filterHiddenDelegatedFailureComments(
	comments []db.Comment,
	rootStats map[string]rootStat,
	threadAnchor string,
	rootsOnly bool,
) []db.Comment {
	if len(comments) == 0 {
		return comments
	}
	hasRecovery := false
	for _, c := range comments {
		if service.IsDelegatedFailureRecoveryComment(c) {
			hasRecovery = true
			break
		}
	}
	if !hasRecovery {
		return comments
	}

	hasChild := make(map[string]bool)
	for _, c := range comments {
		if c.ParentID.Valid {
			hasChild[uuidToString(c.ParentID)] = true
		}
	}

	filtered := make([]db.Comment, 0, len(comments))
	for _, c := range comments {
		if !service.IsDelegatedFailureRecoveryComment(c) {
			filtered = append(filtered, c)
			continue
		}
		cid := uuidToString(c.ID)
		if (threadAnchor != "" && cid == threadAnchor) || hasChild[cid] {
			filtered = append(filtered, c)
			continue
		}
		if rootsOnly {
			if st, ok := rootStats[cid]; ok && st.ReplyCount > 0 {
				filtered = append(filtered, c)
			}
		}
	}
	return filtered
}

// A requester override can only name the authenticated human. Agent IDs scope
// which of the already authorized triggers use that override.
type commentRuntimeRouting struct {
	user   pgtype.UUID
	agents map[pgtype.UUID]bool
	// sourceTasks pins a sticky continuation to the run the member picked
	// (agent id → that run's task id). Only consulted in sticky mode.
	sourceTasks map[pgtype.UUID]pgtype.UUID
}

// parseRuntimeSourceTaskIDs validates the pick map: every key and value must
// be a UUID, and human members only — machine credentials have no popover.
func parseRuntimeSourceTaskIDs(w http.ResponseWriter, r *http.Request, raw map[string]string, actorType string) (map[pgtype.UUID]pgtype.UUID, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if actorType != "member" || isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "runtime_source_task_ids requires a human member")
		return nil, false
	}
	out := make(map[pgtype.UUID]pgtype.UUID, len(raw))
	for agentRaw, taskRaw := range raw {
		agentID, ok := parseUUIDOrBadRequest(w, agentRaw, "runtime_source_task_ids agent id")
		if !ok {
			return nil, false
		}
		taskID, ok := parseUUIDOrBadRequest(w, taskRaw, "runtime_source_task_ids task id")
		if !ok {
			return nil, false
		}
		out[agentID] = taskID
	}
	return out, true
}

// validateCommentRuntimeSourceTasks checks that the owner behind each picked
// source task (when the task still exists) remains an active non-guest member
// who can see the issue's project. Missing/stale tasks pass through so the
// existing stale-pick outcome handles them consistently.
func (h *Handler) validateCommentRuntimeSourceTasks(w http.ResponseWriter, r *http.Request, issue db.Issue, sourceTasks map[pgtype.UUID]pgtype.UUID) bool {
	for agentID, taskID := range sourceTasks {
		src, err := service.StickyRuntimeForExplicitSource(r.Context(), h.Queries, issue.ID, agentID, taskID)
		if err != nil {
			if errors.Is(err, service.ErrStickySourceUnavailable) {
				continue
			}
			slog.Warn("validate runtime_source_task_ids failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to validate runtime source task")
			return false
		}
		if _, err := service.ValidateStickyContinuationSourceOwner(r.Context(), h.Queries, issue, src); err != nil {
			if errors.Is(err, service.ErrProjectAccessDenied) {
				writeError(w, http.StatusForbidden, "selected runtime owner cannot access this issue's project")
				return false
			}
			if reason, ok := service.RuntimeConfigDispatchReason(err); ok {
				h.writeDispatchBlocked(w, http.StatusConflict, reason)
				return false
			}
			slog.Warn("validate runtime_source_task_ids owner failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to validate runtime source owner")
			return false
		}
	}
	return true
}

func parseCommentRuntimeRouting(w http.ResponseWriter, r *http.Request, mode string, rawIDs []string, actorType, actorID string) (commentRuntimeRouting, bool) {
	ids, ok := parseUUIDSliceOrBadRequest(w, rawIDs, "runtime_originator_agent_ids")
	if !ok {
		return commentRuntimeRouting{}, false
	}
	switch strings.TrimSpace(mode) {
	case "", "sticky":
		return commentRuntimeRouting{}, true
	case "requester":
		if actorType != "member" || isMachineCredentialActor(r) {
			writeError(w, http.StatusForbidden, "requester runtime routing requires a human member")
			return commentRuntimeRouting{}, false
		}
		user, ok := parseUUIDOrBadRequest(w, actorID, "requester")
		if !ok {
			return commentRuntimeRouting{}, false
		}
		routing := commentRuntimeRouting{user: user, agents: make(map[pgtype.UUID]bool, len(ids))}
		for _, id := range ids {
			routing.agents[id] = true
		}
		return routing, true
	default:
		writeError(w, http.StatusBadRequest, "runtime_originator_mode must be sticky or requester")
		return commentRuntimeRouting{}, false
	}
}
