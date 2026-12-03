package db

import "context"

// ListPendingDelegatedFailureRecoveries reads the first page in outbox order.
func (q *Queries) ListPendingDelegatedFailureRecoveries(ctx context.Context, maxPerTick int32) ([]Comment, error) {
	return q.ListPendingDelegatedFailureRecoveriesInRange(ctx, ListPendingDelegatedFailureRecoveriesInRangeParams{MaxPerTick: maxPerTick})
}
