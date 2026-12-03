package handler

import (
	"context"

	"github.com/multica-ai/multica/server/internal/dbreader"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Read routing for handler reads that tolerate replica lag. A call site opts in
// only when the result is display data whose staleness by the replication lag
// is harmless, and never for a read that feeds a write. Access checks stay on
// primary, except inside the issue table snapshot, where rows and their checks
// must come from one point in time (beginIssueTableSnapshot). Handlers built as
// struct literals (tests) have no selector and stay on their own primary
// handles.

// replicaRead runs one sqlc read on the replica when one is configured; see
// dbreader.Read for fallback. The primary route uses h.Queries, so a handler
// bound to another primary handle keeps reading through it.
func replicaRead[T any](
	ctx context.Context,
	h *Handler,
	business dbreader.Business,
	query func(context.Context, *db.Queries) (T, error),
) (T, error) {
	if h.ReadSelector == nil {
		return query(ctx, h.Queries)
	}
	return dbreader.ReadWithPrimary(ctx, h.ReadSelector, business, dbreader.EventualConsistency, h.Queries, query)
}

// replicaReadTx is replicaRead for a read that begins its own transaction. The
// primary route uses h.TxStarter, the same starter the read used before it
// opted in.
func replicaReadTx[T any](
	ctx context.Context,
	h *Handler,
	business dbreader.Business,
	query func(context.Context, dbreader.TxStarter) (T, error),
) (T, error) {
	if h.ReadSelector == nil {
		return query(ctx, h.TxStarter)
	}
	return dbreader.ReadTx(ctx, h.ReadSelector, business, dbreader.EventualConsistency, h.TxStarter, query)
}
