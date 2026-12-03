package handler

import (
	"context"

	"github.com/multica-ai/multica/server/internal/dbreader"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Read routing for handler reads that tolerate replica lag. A call site opts in
// only when the result is display data whose staleness by the replication lag
// is harmless, never for an access check or a read that feeds a write.
//
// A read the client refetches because of a write needs more: web and desktop
// cache responses until a mutation or realtime event invalidates them, so the
// refetch lands moments after the commit that caused it, and a replica that has
// not applied that commit would answer with the old state the client then
// keeps. Such reads (the inbox, the issue table, task history) take their
// consistency from readAfterConsistency instead of EventualConsistency.
//
// Handlers built as struct literals (tests) have no selector and stay on their
// own primary handles.

// readAfterConsistency routes a read the client may refetch right after a
// write: the replica serves it only once it holds every write the request's
// watermark covers (dbreader.WatermarkGate). Without a replica, or without a
// watermark, the read stays on primary.
func (h *Handler) readAfterConsistency(ctx context.Context, business dbreader.Business) dbreader.Consistency {
	return h.ReadWatermark.Consistency(business, dbreader.ReadAfter(ctx))
}

// replicaRead runs one sqlc read on the replica when consistency allows and a
// replica is configured; see dbreader.Read for fallback. The primary route uses
// h.Queries, so a handler bound to another primary handle keeps reading through
// it.
func replicaRead[T any](
	ctx context.Context,
	h *Handler,
	business dbreader.Business,
	consistency dbreader.Consistency,
	query func(context.Context, *db.Queries) (T, error),
) (T, error) {
	if h.ReadSelector == nil {
		return query(ctx, h.Queries)
	}
	return dbreader.ReadWithPrimary(ctx, h.ReadSelector, business, consistency, h.Queries, query)
}

// replicaReadTx is replicaRead for a read that begins its own transaction. The
// primary route uses h.TxStarter, the same starter the read used before it
// opted in.
func replicaReadTx[T any](
	ctx context.Context,
	h *Handler,
	business dbreader.Business,
	consistency dbreader.Consistency,
	query func(context.Context, dbreader.TxStarter) (T, error),
) (T, error) {
	if h.ReadSelector == nil {
		return query(ctx, h.TxStarter)
	}
	return dbreader.ReadTx(ctx, h.ReadSelector, business, consistency, h.TxStarter, query)
}
