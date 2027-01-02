// Package transcript is where the server reads run transcripts from. Every
// reader goes through it, so where the messages are stored can change without
// touching the readers (MUL-10964).
package transcript

import (
	"context"
	"math"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/dbreader"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Reader reads whole messages of a run's transcript.
type Reader struct {
	Primary *db.Queries
	// Replica routes the reads that accept eventual consistency.
	Replica *dbreader.Selector
}

// ListOptions selects the messages List returns. The zero value is the whole
// transcript, read from primary.
type ListOptions struct {
	// AfterSeq, when set, skips messages up to and including this seq.
	AfterSeq *int32
	// Limit, when positive, returns one page of about that many messages. A
	// page never splits messages that share a seq, so it can run slightly
	// over. Continue with AfterSeq set to the last message's seq; a page
	// shorter than Limit is the last one.
	Limit int32
	// Consistency defaults to strong.
	Consistency dbreader.Consistency
}

// List returns a run's messages in seq order.
func (r Reader) List(ctx context.Context, taskID pgtype.UUID, opts ListOptions) ([]db.TaskMessage, error) {
	read := func(ctx context.Context, q *db.Queries) ([]db.TaskMessage, error) {
		switch {
		case opts.Limit > 0:
			after := int32(math.MinInt32)
			if opts.AfterSeq != nil {
				after = *opts.AfterSeq
			}
			return q.ListTaskMessagesPage(ctx, db.ListTaskMessagesPageParams{TaskID: taskID, AfterSeq: after, PageSize: opts.Limit})
		case opts.AfterSeq != nil:
			return q.ListTaskMessagesSince(ctx, db.ListTaskMessagesSinceParams{TaskID: taskID, Seq: *opts.AfterSeq})
		default:
			return q.ListTaskMessages(ctx, taskID)
		}
	}
	if opts.Consistency == dbreader.EventualConsistency {
		return dbreader.Read(ctx, r.Replica, dbreader.BusinessTaskMessages, opts.Consistency, read)
	}
	return read(ctx, r.Primary)
}

// The reads below take the caller's queries: they ask about a run that is
// still going or has just ended, some of them inside a transaction, and select
// only the columns they need.

// ProgressQueries is satisfied by *db.Queries.
type ProgressQueries interface {
	ListTaskProgressSince(ctx context.Context, arg db.ListTaskProgressSinceParams) ([]db.ListTaskProgressSinceRow, error)
}

// ProgressSince returns the tool calls, reasoning and errors after afterSeq.
func ProgressSince(ctx context.Context, q ProgressQueries, taskID pgtype.UUID, afterSeq int32) ([]db.ListTaskProgressSinceRow, error) {
	return q.ListTaskProgressSince(ctx, db.ListTaskProgressSinceParams{TaskID: taskID, AfterSeq: afterSeq})
}

// ReplyQueries is satisfied by *db.Queries.
type ReplyQueries interface {
	ListTaskReplyFragments(ctx context.Context, taskID pgtype.UUID) ([]db.ListTaskReplyFragmentsRow, error)
}

// ReplyFragments returns the run's prose, with the tool calls and errors that
// separate its paragraphs.
func ReplyFragments(ctx context.Context, q ReplyQueries, taskID pgtype.UUID) ([]db.ListTaskReplyFragmentsRow, error) {
	return q.ListTaskReplyFragments(ctx, taskID)
}

// HasMessages reports whether the agent produced anything in the run.
func HasMessages(ctx context.Context, q *db.Queries, taskID pgtype.UUID) (bool, error) {
	return q.HasTaskMessages(ctx, taskID)
}
