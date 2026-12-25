// Package querycancel records, per HTTP request, whether a database call
// failed because the client abandoned the request.
//
// Handlers map most database errors straight to 404 or 500. When the error
// was caused by the client disconnecting, that status is misleading: the
// request logger and HTTP metrics read the marker kept here and record such
// requests as 499 instead, without each handler opting in.
package querycancel

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type markerKey struct{}

type marker struct {
	// request is the context of the tracked request. A database call counts
	// only when this context is cancelled, so a cancelled child context
	// (errgroup sibling failure, handler-owned timeout) is not mistaken for
	// the client going away.
	request  context.Context
	observed atomic.Bool
}

// Track returns ctx carrying a marker bound to ctx's own cancellation. A ctx
// that already carries a marker is returned unchanged.
func Track(ctx context.Context) context.Context {
	if _, ok := ctx.Value(markerKey{}).(*marker); ok {
		return ctx
	}
	return context.WithValue(ctx, markerKey{}, &marker{request: ctx})
}

// Observed reports whether a database call made under ctx failed because the
// tracked request was cancelled by its client.
func Observed(ctx context.Context) bool {
	m, _ := ctx.Value(markerKey{}).(*marker)
	return m != nil && m.observed.Load()
}

// record marks the request only when both the request and the call's own
// context were cancelled. A call on a context detached from the request
// (context.WithoutCancel) or on an expired child timeout can still fail with
// a real statement timeout (57014) after the client left; that stays a server
// error.
func record(ctx context.Context, err error) {
	if err == nil {
		return
	}
	m, _ := ctx.Value(markerKey{}).(*marker)
	if m == nil ||
		!errors.Is(m.request.Err(), context.Canceled) ||
		!errors.Is(ctx.Err(), context.Canceled) ||
		!isCancellation(err) {
		return
	}
	m.observed.Store(true)
}

// isCancellation matches both forms an abandoned query takes: pgx returns
// context.Canceled when it notices the cancelled context first, and
// SQLSTATE 57014 (query_canceled) when the server-side cancel lands first.
func isCancellation(err error) bool {
	if errors.Is(err, context.Canceled) {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "57014"
}

// Tracer is a pgx tracer that marks the tracked request when a database call
// fails because the request was cancelled. Install it as
// pgxpool.Config.ConnConfig.Tracer; it also covers pool acquisition.
type Tracer struct{}

var (
	_ pgx.QueryTracer       = Tracer{}
	_ pgx.BatchTracer       = Tracer{}
	_ pgx.CopyFromTracer    = Tracer{}
	_ pgx.PrepareTracer     = Tracer{}
	_ pgxpool.AcquireTracer = Tracer{}
)

func (Tracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (Tracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	record(ctx, data.Err)
}

func (Tracer) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}

func (Tracer) TraceBatchQuery(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchQueryData) {
	record(ctx, data.Err)
}

func (Tracer) TraceBatchEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchEndData) {
	record(ctx, data.Err)
}

func (Tracer) TraceCopyFromStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceCopyFromStartData) context.Context {
	return ctx
}

func (Tracer) TraceCopyFromEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceCopyFromEndData) {
	record(ctx, data.Err)
}

func (Tracer) TracePrepareStart(ctx context.Context, _ *pgx.Conn, _ pgx.TracePrepareStartData) context.Context {
	return ctx
}

func (Tracer) TracePrepareEnd(ctx context.Context, _ *pgx.Conn, data pgx.TracePrepareEndData) {
	record(ctx, data.Err)
}

func (Tracer) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	return ctx
}

func (Tracer) TraceAcquireEnd(ctx context.Context, _ *pgxpool.Pool, data pgxpool.TraceAcquireEndData) {
	record(ctx, data.Err)
}
