package metrics

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

type queryStartKey struct{}

// DBQueryStats tracks aggregate PostgreSQL query execution counters observed
// through pgx.QueryTracer. All fields are safe for concurrent reads/writes.
type DBQueryStats struct {
	QueriesTotal     atomic.Int64
	ErrorsTotal      atomic.Int64
	SlowQueriesTotal atomic.Int64
	TotalDurationNs  atomic.Int64
	SlowThreshold    time.Duration
}

// DBQueryStatsSnapshot is the JSON-serializable view of DBQueryStats.
type DBQueryStatsSnapshot struct {
	QueriesTotal     int64   `json:"queries_total"`
	ErrorsTotal      int64   `json:"errors_total"`
	SlowQueriesTotal int64   `json:"slow_queries_total"`
	TotalDurationMs  float64 `json:"total_duration_ms"`
}

// NewDBQueryStats creates a query stats tracker with a default 50ms slow-query threshold.
func NewDBQueryStats(slowThreshold time.Duration) *DBQueryStats {
	if slowThreshold <= 0 {
		slowThreshold = 50 * time.Millisecond
	}
	return &DBQueryStats{SlowThreshold: slowThreshold}
}

// Snapshot returns a point-in-time copy of the counters.
func (s *DBQueryStats) Snapshot() DBQueryStatsSnapshot {
	if s == nil {
		return DBQueryStatsSnapshot{}
	}
	return DBQueryStatsSnapshot{
		QueriesTotal:     s.QueriesTotal.Load(),
		ErrorsTotal:      s.ErrorsTotal.Load(),
		SlowQueriesTotal: s.SlowQueriesTotal.Load(),
		TotalDurationMs:  float64(s.TotalDurationNs.Load()) / float64(time.Millisecond),
	}
}

// TraceQueryStart implements pgx.QueryTracer.
func (s *DBQueryStats) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if s == nil {
		return ctx
	}
	return context.WithValue(ctx, queryStartKey{}, time.Now())
}

// TraceQueryEnd implements pgx.QueryTracer.
func (s *DBQueryStats) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if s == nil {
		return
	}
	s.QueriesTotal.Add(1)
	if data.Err != nil {
		s.ErrorsTotal.Add(1)
	}
	if start, ok := ctx.Value(queryStartKey{}).(time.Time); ok {
		d := time.Since(start)
		s.TotalDurationNs.Add(d.Nanoseconds())
		if d >= s.SlowThreshold {
			s.SlowQueriesTotal.Add(1)
		}
	}
}
