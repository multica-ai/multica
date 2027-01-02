package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type commentDeliverySource struct {
	Comment          db.Comment
	PostRevision     pgtype.Int8 // Set only for a task's durable POST handoff.
	ActorType        string
	ActorID          string
	OriginatorUserID string
}

func (h *Handler) releaseCommentDeliveryObligation(ctx context.Context, obligation db.CommentDeliveryObligation) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := h.Queries.ReleaseCommentDeliveryObligation(ctx, db.ReleaseCommentDeliveryObligationParams{
		WorkspaceID: obligation.WorkspaceID, CommentID: obligation.CommentID,
		AgentID: obligation.AgentID, CommentRevision: obligation.CommentRevision, LeaseUntil: obligation.LeaseUntil,
	}); err != nil {
		slog.Warn("release comment input lease failed", "comment_id", uuidToString(obligation.CommentID), "error", err)
	}
}

// commentDeliveryCoverage judges a claimed obligation by the revision it was
// claimed at, not by one admitted since.
func (h *Handler) commentDeliveryCoverage(ctx context.Context, claimed db.CommentDeliveryObligation) (db.CommentDeliveryObligationCoverageRow, error) {
	return h.Queries.CommentDeliveryObligationCoverage(ctx, db.CommentDeliveryObligationCoverageParams{
		WorkspaceID: claimed.WorkspaceID, IssueID: claimed.IssueID, CommentID: claimed.CommentID, AgentID: claimed.AgentID,
		CommentRevision: claimed.CommentRevision, InputUpdatedAt: claimed.InputUpdatedAt,
	})
}

// DrainCommentDeliveryObligations retries accepted input independently of the
// task that originally blocked it. Planned input remains pending until a receipt
// or an explicit cancellation settles it.
func (h *Handler) DrainCommentDeliveryObligations(ctx context.Context, maxPerTick int32) error {
	if maxPerTick <= 0 {
		return nil
	}
	// ClaimCommentDeliveryObligations caps its locking scan at the same 50.
	if maxPerTick > 50 {
		maxPerTick = 50
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	pending, err := h.Queries.ClaimCommentDeliveryObligations(ctx, maxPerTick)
	if err != nil {
		return fmt.Errorf("claim comment obligations: %w", err)
	}
	var failures []error
	for _, obligation := range pending {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		attempt, stop := context.WithTimeout(ctx, 5*time.Second)
		err := h.drainCommentDeliveryObligation(attempt, obligation)
		stop()
		if err != nil {
			failures = append(failures, fmt.Errorf("replay comment %s for agent %s: %w", uuidToString(obligation.CommentID), uuidToString(obligation.AgentID), err))
		}
	}
	return errors.Join(failures...)
}

// DrainTaskCommentHandoffs resumes a saved comment interrupted before
// admission of the first recipient or between two recipients.
func (h *Handler) DrainTaskCommentHandoffs(ctx context.Context, maxPerTick int32) error {
	if maxPerTick <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var failures []error
	for range min(maxPerTick, 50) {
		item, err := h.Queries.ClaimTaskCommentHandoff(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return errors.Join(append(failures, fmt.Errorf("claim task comment handoff: %w", err))...)
		}
		attempt, stop := context.WithTimeout(ctx, 5*time.Second)
		err = h.retryTaskCommentHandoff(attempt, item)
		stop()
		if err != nil {
			failures = append(failures, fmt.Errorf("handoff comment %s: %w", uuidToString(item.CommentID), err))
		}
	}
	return errors.Join(failures...)
}

func (h *Handler) drainCommentDeliveryObligation(ctx context.Context, obligation db.CommentDeliveryObligation) error {
	defer h.releaseCommentDeliveryObligation(ctx, obligation)
	settle := func() error {
		if err := h.Queries.DeleteCommentDeliveryObligation(ctx, db.DeleteCommentDeliveryObligationParams{
			WorkspaceID: obligation.WorkspaceID, CommentID: obligation.CommentID,
			AgentID: obligation.AgentID, CommentRevision: obligation.CommentRevision,
		}); err != nil {
			return err
		}
		h.TaskService.NotifySubIssueInputSettled(ctx, obligation.IssueID)
		return nil
	}
	refuse := func() error {
		if err := settle(); err != nil {
			return err
		}
		h.revealMissedSteer(ctx, obligation)
		return nil
	}
	comment, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
		ID: obligation.CommentID, WorkspaceID: obligation.WorkspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return settle()
	}
	if err != nil {
		return err
	}
	if !commentDeliveryInputMatches(obligation, comment) {
		return refuse()
	}
	issue, err := h.Queries.GetIssue(ctx, obligation.IssueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return settle()
	}
	if err != nil {
		return err
	}
	if issue.WorkspaceID != obligation.WorkspaceID {
		return settle()
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
		ID: obligation.AgentID, WorkspaceID: obligation.WorkspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return settle()
	}
	if err != nil {
		return err
	}
	if agent.ArchivedAt.Valid {
		return refuse()
	}
	coverage, err := h.commentDeliveryCoverage(ctx, obligation)
	if err != nil {
		return err
	}
	if coverage.Settled.Valid && coverage.Settled.Bool {
		return settle()
	}
	if coverage.Planned {
		// The release backs off the next check; the task's terminal event
		// wakes this input when the task ends (registerCommentDeliveryWakeups).
		return nil
	}
	// Coverage and routing reads can wait while the author withdraws or edits
	// the input. Revalidate the accepted version before resolving its recipient.
	comment, err = h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
		ID: obligation.CommentID, WorkspaceID: obligation.WorkspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return settle()
	}
	if err != nil {
		return err
	}
	if !commentDeliveryInputMatches(obligation, comment) {
		return refuse()
	}
	var parent *db.Comment
	if comment.ParentID.Valid {
		row, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID: comment.ParentID, WorkspaceID: obligation.WorkspaceID,
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			parent = &row
		}
	}
	// Request routing deliberately fails closed on read errors. A durable
	// replay must also distinguish those errors from a permanently lost route.
	reader, reads := h.commentDeliveryReader()
	actorID := uuidToString(obligation.ActorID)
	opts := commentTriggerComputeOptions{
		ExcludeTriggerCommentID: comment.ID, AuthoringTaskID: obligation.AuthoringTaskID, OriginatorUserID: uuidToString(obligation.OriginatorUserID),
	}
	// Route like the other replays of accepted input: an answer keeps its
	// asker, and an agent hand-off accepted through the fallback route keeps
	// that route.
	triggers, _ := reader.computeCommentAgentTriggers(ctx, issue, comment.Content, parent, obligation.ActorType, actorID, opts)
	if reads.err != nil {
		return reads.err
	}
	for _, trigger := range triggers {
		if trigger.Agent.ID == obligation.AgentID {
			h.dispatchClaimedCommentDelivery(ctx, obligation, issue, trigger)
			return nil
		}
	}
	fallback := reader.replayAcceptedAgentFallback(ctx, issue, comment.Content, parent, obligation.ActorType, actorID, opts, uuidToString(obligation.AgentID))
	if reads.err != nil {
		return reads.err
	}
	if len(fallback) > 0 {
		h.dispatchClaimedCommentDelivery(ctx, obligation, issue, fallback[0])
		return nil
	}
	return refuse()
}

// revealMissedSteer announces the receipt that listCommentSupplements hid
// while a missed steer was accepted input. The hand-off was refused, so the
// member has to see the failure and may send the comment again.
func (h *Handler) revealMissedSteer(ctx context.Context, obligation db.CommentDeliveryObligation) {
	if obligation.ActorType != "member" {
		return
	}
	id := uuidToString(obligation.CommentID)
	if len(h.listCommentSupplements(ctx, obligation.WorkspaceID, []pgtype.UUID{obligation.CommentID})[id]) > 0 {
		h.publishCommentSupplementUpdate(ctx, obligation.WorkspaceID, obligation.CommentID)
	}
}

// Capture errors even when an existing routing/permission helper returns only
// a boolean. Keep this observer local to the replay's read phase.
type commentDeliveryReads struct {
	dbExecutor
	err error
}

func (r *commentDeliveryReads) record(err error) {
	if err != nil && !errors.Is(err, pgx.ErrNoRows) && r.err == nil {
		r.err = err
	}
}

func (r *commentDeliveryReads) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return commentDeliveryReadRow{Row: r.dbExecutor.QueryRow(ctx, sql, args...), reads: r}
}

type commentDeliveryReadRow struct {
	pgx.Row
	reads *commentDeliveryReads
}

func (r commentDeliveryReadRow) Scan(dest ...any) error {
	err := r.Row.Scan(dest...)
	r.reads.record(err)
	return err
}

func (r *commentDeliveryReads) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	rows, err := r.dbExecutor.Query(ctx, sql, args...)
	r.record(err)
	if err != nil {
		return nil, err
	}
	return commentDeliveryReadRows{Rows: rows, reads: r}, nil
}

type commentDeliveryReadRows struct {
	pgx.Rows
	reads *commentDeliveryReads
}

func (r commentDeliveryReadRows) Scan(dest ...any) error {
	err := r.Rows.Scan(dest...)
	r.reads.record(err)
	return err
}

func (r commentDeliveryReadRows) Err() error {
	err := r.Rows.Err()
	r.reads.record(err)
	return err
}

func (h *Handler) commentDeliveryReader() (*Handler, *commentDeliveryReads) {
	reads := &commentDeliveryReads{dbExecutor: h.DB}
	q := db.New(reads)
	return &Handler{Queries: q, TaskService: &service.TaskService{Queries: q}, Metrics: h.Metrics}, reads
}

func commentDeliveryInputMatches(obligation db.CommentDeliveryObligation, comment db.Comment) bool {
	return comment.IssueID == obligation.IssueID && comment.Revision >= obligation.CommentRevision && comment.Content == obligation.CommentContent &&
		!comment.DeletedAt.Valid && !isNoteComment(comment.Content) && !slices.Contains(comment.SuppressedAgentIds, obligation.AgentID)
}

func (h *Handler) commentDeliveryActorAllowed(ctx context.Context, obligation db.CommentDeliveryObligation, target db.Agent) (bool, error) {
	effectiveUser := obligation.OriginatorUserID
	switch obligation.ActorType {
	case "member":
		effectiveUser = obligation.ActorID
	case "agent":
		actor, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: obligation.ActorID, WorkspaceID: obligation.WorkspaceID})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && actor.ArchivedAt.Valid) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if obligation.AuthoringTaskID.Valid {
			parent, err := h.Queries.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{
				ID: obligation.AuthoringTaskID, WorkspaceID: obligation.WorkspaceID,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			if parent.Status == "cancelled" || parent.AgentID != obligation.ActorID || parent.OriginatorUserID != obligation.OriginatorUserID {
				return false, nil
			}
		}
	case "system":
	default:
		return false, nil
	}
	if effectiveUser.Valid {
		if _, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: effectiveUser, WorkspaceID: obligation.WorkspaceID}); errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		} else if err != nil {
			return false, err
		}
	}
	return h.canInvokeAgent(ctx, target, obligation.ActorType, uuidToString(obligation.ActorID), uuidToString(obligation.OriginatorUserID), uuidToString(obligation.WorkspaceID)), nil
}

func (h *Handler) dispatchClaimedCommentDelivery(ctx context.Context, obligation db.CommentDeliveryObligation, issue db.Issue, trigger commentAgentTrigger) (DispatchStatus, DispatchReasonCode) {
	current, err := h.Queries.GetCommentDeliveryObligation(ctx, db.GetCommentDeliveryObligationParams{
		WorkspaceID: obligation.WorkspaceID, CommentID: obligation.CommentID, AgentID: obligation.AgentID,
	})
	if err != nil || current.CommentRevision != obligation.CommentRevision || !current.LeaseUntil.Time.Equal(obligation.LeaseUntil.Time) {
		// Cancellation removes the record; a new admission can replace its
		// revision or claim. Neither permits this older attempt to dispatch.
		return DispatchBlocked, ReasonInternalError
	}
	target, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: obligation.AgentID, WorkspaceID: obligation.WorkspaceID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return DispatchDeferred, ReasonDeferred
	}
	status, reason, retry := DispatchBlocked, ReasonInvocationNotAllowed, false
	switch {
	case err != nil || target.ArchivedAt.Valid:
		// A removed or archived target cannot run this input later either.
		reason = ReasonTargetUnavailable
	case !target.RuntimeID.Valid:
		reason = ReasonAgentRuntimeRequired
	default:
		reader, reads := h.commentDeliveryReader()
		allowed, err := reader.commentDeliveryActorAllowed(ctx, obligation, target)
		if err != nil || reads.err != nil {
			return DispatchDeferred, ReasonDeferred
		}
		if allowed {
			trigger.Agent = target
			status, reason, retry = h.resolveCommentTriggerEnqueueNow(ctx, issue, trigger, obligation)
		}
	}
	if status != DispatchBlocked {
		return status, reason
	}
	if retry {
		// The accepted record remains available for retry after transient failure.
		return DispatchDeferred, ReasonDeferred
	}
	if err := h.Queries.DeleteCommentDeliveryObligation(ctx, db.DeleteCommentDeliveryObligationParams{
		WorkspaceID: obligation.WorkspaceID, CommentID: obligation.CommentID,
		AgentID: obligation.AgentID, CommentRevision: obligation.CommentRevision,
	}); err != nil {
		return DispatchBlocked, ReasonInternalError
	}
	h.revealMissedSteer(ctx, obligation)
	return status, reason
}
