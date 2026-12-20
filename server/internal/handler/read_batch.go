package handler

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// readBatch sends independent sqlc reads to the database in one round trip
// (a pgx batch) instead of one round trip each.
//
// Each read is a function that calls one generated :one or :many query method
// on the Queries it is given, and nothing else. It runs twice: first against a
// recorder that only captures the statement and its arguments, then, once the
// batch is answered, against that statement's result. Both calls go through
// the same generated method, so the SQL and the row scanning stay sqlc's.
//
// The statements run in one implicit transaction, so they read one snapshot.
// A statement that fails ends the batch: it and every read queued after it
// get an error.
//
// When the Queries' connection cannot send a batch (a test double that wraps
// only db.DBTX), every read runs on its own when the batch is sent.
type readBatch struct {
	q      *db.Queries
	batch  pgx.Batch
	reads  []func(ctx context.Context)
	failed []func(error)
}

func newReadBatch(q *db.Queries) *readBatch {
	return &readBatch{q: q}
}

// queueRead queues read. After send, *out and *errOut hold what read returned.
func queueRead[T any](b *readBatch, out *T, errOut *error, read func(context.Context, *db.Queries) (T, error)) {
	done := false
	b.reads = append(b.reads, func(ctx context.Context) {
		*out, *errOut = read(ctx, b.q)
	})
	b.failed = append(b.failed, func(err error) {
		if !done {
			var zero T
			*out, *errOut = zero, err
		}
	})

	var rec statementRecorder
	_, _ = read(context.Background(), db.New(&rec))
	if rec.calls != 1 {
		panic("readBatch: a read must call exactly one query method that returns rows")
	}
	b.batch.Queue(rec.sql, rec.args...).Query(func(rows pgx.Rows) error {
		done = true
		*out, *errOut = read(context.Background(), db.New(batchResult{rows: rows}))
		// The batch reports the statement's own error, if any.
		return nil
	})
}

// send runs every queued read.
func (b *readBatch) send(ctx context.Context) {
	if len(b.reads) == 0 {
		return
	}
	sender, ok := b.q.Batcher()
	if !ok {
		for _, read := range b.reads {
			read(ctx)
		}
		return
	}
	err := sender.SendBatch(ctx, &b.batch).Close()
	if err == nil {
		err = errBatchIncomplete
	}
	// Reads the batch never answered: the connection could not be acquired,
	// or an earlier statement failed.
	for _, fail := range b.failed {
		fail(err)
	}
}

var (
	errStatementRecorded = errors.New("readBatch: statement recorded, not run")
	errBatchIncomplete   = errors.New("readBatch: batch ended before this read")
	errReadsOnly         = errors.New("readBatch: only reads can be batched")
)

// statementRecorder is the DBTX a read runs against while it is queued.
type statementRecorder struct {
	sql   string
	args  []any
	calls int
}

func (r *statementRecorder) record(sql string, args []any) {
	r.sql, r.args = sql, args
	r.calls++
}

// Exec is not recorded: only statements that return rows can be batched.
func (r *statementRecorder) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errReadsOnly
}

func (r *statementRecorder) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	r.record(sql, args)
	return nil, errStatementRecorded
}

func (r *statementRecorder) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	r.record(sql, args)
	return recordedRow{}
}

type recordedRow struct{}

func (recordedRow) Scan(...any) error { return errStatementRecorded }

// batchResult is the DBTX a read runs against when its statement's result
// arrives: whichever method the generated code calls gets those rows.
type batchResult struct{ rows pgx.Rows }

func (b batchResult) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errReadsOnly
}

func (b batchResult) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return b.rows, nil
}

func (b batchResult) QueryRow(context.Context, string, ...any) pgx.Row {
	return rowsRow{b.rows}
}

// rowsRow reads the first row of rows the way pgx's own QueryRow does.
type rowsRow struct{ rows pgx.Rows }

func (r rowsRow) Scan(dest ...any) error {
	defer r.rows.Close()
	if !r.rows.Next() {
		if err := r.rows.Err(); err != nil {
			return err
		}
		return pgx.ErrNoRows
	}
	if err := r.rows.Scan(dest...); err != nil {
		return err
	}
	r.rows.Close()
	return r.rows.Err()
}
