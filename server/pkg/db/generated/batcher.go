package db

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// BatchSender sends a pgx batch in one round trip. *pgxpool.Pool, *pgx.Conn
// and pgx.Tx all implement it.
type BatchSender interface {
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}

// Batcher returns the connection q runs on when it can send a pgx batch. Test
// doubles that wrap only DBTX cannot, and callers then run each statement on
// its own. Hand-written: sqlc does not generate this file.
func (q *Queries) Batcher() (BatchSender, bool) {
	sender, ok := q.db.(BatchSender)
	return sender, ok
}
