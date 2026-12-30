package db

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// BeginSavepoint starts a nested transaction on the transaction q belongs to,
// for work whose failure must not end that transaction. It is an error on
// Queries that are not bound to a transaction.
func (q *Queries) BeginSavepoint(ctx context.Context) (pgx.Tx, error) {
	tx, ok := q.db.(pgx.Tx)
	if !ok {
		return nil, errors.New("db: savepoint outside a transaction")
	}
	return tx.Begin(ctx)
}
