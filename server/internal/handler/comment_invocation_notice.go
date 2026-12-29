package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (h *Handler) noteCommentInvocationDenied(ctx context.Context, issue db.Issue, comment db.Comment, outcomes []CommentTriggerOutcome) {
	h.noteCommentTriggerOutcomes(ctx, issue, comment, outcomes, "These mentions did not start", func(reason DispatchReasonCode) string {
		// invocation_not_allowed hides private/foreign targets;
		// target_unavailable covers malformed mention ids and targets that are
		// gone (archived agent, missing squad). Both leave the mention looking
		// successful on the saved comment, so both need a receipt. Runtime
		// refusals are excluded: noteBlockedRuntimeTargets already leaves their
		// own, more specific notice.
		if reason == ReasonInvocationNotAllowed || reason == ReasonTargetUnavailable {
			return "Target not found or permission not granted."
		}
		return ""
	})
}

func (h *Handler) noteSquadReplyDispatchBlocked(ctx context.Context, issue db.Issue, comment db.Comment, outcomes []CommentTriggerOutcome) {
	h.noteCommentTriggerOutcomes(ctx, issue, comment, outcomes, "Dispatch was blocked or unconfirmed for these mentions", func(reason DispatchReasonCode) string {
		switch reason {
		case ReasonInvocationNotAllowed, ReasonTargetUnavailable:
			return "" // The existing invocation notice covers these reasons.
		case ReasonInternalError:
			return "Dispatch could not be confirmed. Check the issue's runs before retrying."
		default:
			return dispatchBlockedFallbackMessage(reason) + "."
		}
	})
}

func (h *Handler) noteCommentTriggerOutcomes(ctx context.Context, issue db.Issue, comment db.Comment, outcomes []CommentTriggerOutcome, heading string, message func(DispatchReasonCode) string) {
	var content strings.Builder
	var labels map[string]string
	// Labels come only from the submitted text. Resolving a denied target's
	// name or runtime here would reveal information the caller cannot access.
	for _, outcome := range outcomes {
		// Implicit routes have no mention in the text. Report the refusal to
		// the author without posting a public notice on every reply.
		if outcome.Status != DispatchBlocked || outcome.Source != "" {
			continue
		}
		reason := message(outcome.ReasonCode)
		if reason == "" {
			continue
		}
		if labels == nil {
			labels = make(map[string]string)
			for _, match := range util.MentionRe.FindAllStringSubmatch(comment.Content, -1) {
				key := match[2] + ":" + match[3]
				if _, exists := labels[key]; !exists {
					labels[key] = match[1]
				}
			}
			fmt.Fprintf(&content, "%s when the parent comment was submitted on %s:\n", heading, comment.UpdatedAt.Time.UTC().Format("Jan 2, 2006 at 15:04:05 MST"))
		}
		label := labels[outcome.TargetType+":"+outcome.TargetID]
		if label == "" {
			label = outcome.TargetType + " " + outcome.TargetID
		}
		fmt.Fprintf(&content, "\n- **%s**\n  %s", escapeMarkdownInline(label), reason)
	}
	if content.Len() != 0 {
		h.noteTriggerFailure(ctx, issue, content.String(), comment.ID)
	}
}

func (h *Handler) noteSquadReplyDispatchUnconfirmed(ctx context.Context, issue db.Issue, comment db.Comment) {
	if isNoteComment(comment.Content) || !hasAgentOrSquadMention(util.ParseMentions(comment.Content)) {
		return
	}
	// A retry can arrive before the original dispatch finishes. Record the
	// uncertainty once per comment, without saying that no task was started.
	id := pgtype.UUID{Bytes: uuid.NewSHA1(comment.ID.Bytes, []byte("squad-reply-dispatch-unconfirmed")), Valid: true}
	const content = "Dispatch could not be confirmed at the time of the request. Check the issue's runs before retrying."
	h.writeTriggerFailureNotice(ctx, issue, id, content, comment.ID)
}

// noteTriggerFailure extends the existing runtime refusal comments. Notices
// are best-effort and bypass the comment-trigger pipeline to avoid new runs.
func (h *Handler) noteTriggerFailure(ctx context.Context, issue db.Issue, content string, parentID pgtype.UUID, logAttrs ...slog.Attr) {
	h.writeTriggerFailureNotice(ctx, issue, dbid.NewV7(), content, parentID, logAttrs...)
}

func (h *Handler) writeTriggerFailureNotice(ctx context.Context, issue db.Issue, id pgtype.UUID, content string, parentID pgtype.UUID, logAttrs ...slog.Attr) {
	params := db.CreateCommentParams{
		ID: id, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
		AuthorType: "system", AuthorID: pgtype.UUID{Valid: true},
		// A notice is cut to the comment limit rather than lost.
		Content: fieldlimit.TruncateCommentContent(content), Type: "system", ParentID: parentID,
	}
	created, err := h.createTriggerFailureComment(ctx, params)
	if err != nil {
		var pgErr *pgconn.PgError
		duplicate := errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "comment_pkey"
		if !errors.Is(err, pgx.ErrNoRows) && !duplicate {
			logAttrs = append(logAttrs, slog.Any("error", err), slog.String("issue_id", uuidToString(issue.ID)))
			slog.LogAttrs(ctx, slog.LevelWarn, "trigger failure notice: create system comment failed", logAttrs...)
		}
		return
	}
	comment := created.Comment()
	payload := map[string]any{
		"comment":             commentToResponse(comment, nil, nil),
		"issue_title":         issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType),
		"issue_assignee_id":   uuidToPtr(issue.AssigneeID),
		"issue_status":        issue.Status,
		"issue_revision":      created.IssueRevision,
	}
	service.AddCommentIssueTouch(payload, created.IssueUpdatedAt, created.IssueLastActivityAt)
	h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), "system", "", payload)
}

func (h *Handler) createTriggerFailureComment(ctx context.Context, params db.CreateCommentParams) (db.CreateCommentRow, error) {
	if !params.ParentID.Valid {
		return h.Queries.CreateComment(ctx, params)
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.CreateCommentRow{}, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	// Use the existing issue -> comment lock order so a deletion cannot leave
	// an orphan reply or attach a new notice to a tombstone.
	parent, err := qtx.LockLiveComment(ctx, db.LockLiveCommentParams{ID: params.ParentID, WorkspaceID: params.WorkspaceID})
	if err != nil {
		return db.CreateCommentRow{}, err
	}
	if parent.IssueID != params.IssueID {
		return db.CreateCommentRow{}, pgx.ErrNoRows
	}
	created, err := qtx.CreateComment(ctx, params)
	if err != nil {
		return db.CreateCommentRow{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return db.CreateCommentRow{}, err
	}
	return created, nil
}
