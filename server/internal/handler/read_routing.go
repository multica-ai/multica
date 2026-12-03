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
// Nor for a read the client refetches because of a write. Web and desktop
// cache responses until a mutation or realtime event invalidates them, so the
// refetch lands moments after the commit that caused it; a replica that has
// not replayed that commit yet answers with the old state, and the client keeps
// it until the next event. Lists such as the inbox, the issue table and task
// history are refetched this way and stay on primary.
//
// Handlers built as struct literals (tests) have no selector and stay on their
// own primary handles.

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
