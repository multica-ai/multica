package dbreader

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	defaultProgressInterval = 50 * time.Millisecond
	// A probe that has not succeeded for this long says nothing current about
	// the replica; reads that need fresh data go to primary.
	defaultProgressStaleAfter = time.Second
	// Covers clock skew between API processes and database instances.
	defaultProgressMargin = 20 * time.Millisecond
	progressProbeTimeout  = 500 * time.Millisecond
)

// Each Aurora reader reports how far its page cache trailed the writer
// (replica_lag_in_msec) as of last_update_timestamp, so it had applied every
// commit up to their difference. The row of the instance this connection is
// on has a NULL last_update_timestamp (Aurora PostgreSQL 13.9 and later): its
// lag is current, so it is taken as of now(). The writer's own row carries
// MASTER_SESSION_ID. The earliest reader counts because a reader endpoint may
// route a connection to any of them, and a reader without a lag leaves the
// position unknown.
const auroraCaughtUpSQL = `SELECT CASE WHEN count(*) > 0 AND count(replica_lag_in_msec) = count(*) ` +
	`THEN min(COALESCE(last_update_timestamp::timestamptz, now()) - replica_lag_in_msec * interval '1 millisecond') END ` +
	`FROM aurora_replica_status() WHERE session_id <> 'MASTER_SESSION_ID'`

// A PostgreSQL streaming standby reports the commit time of the last
// transaction it replayed. With an idle primary that trails the true position,
// which only keeps more reads on primary.
const standbyCaughtUpSQL = `SELECT pg_last_xact_replay_timestamp()`

// ProgressRecorder receives the sampled replica lag. The metrics sink
// implements it; nil disables it.
type ProgressRecorder interface {
	SetReplicaLag(lag time.Duration)
}

// ReplicaProgress samples the time up to which the replica has applied every
// commit, as the database reports it, so a read can tell whether the replica
// already holds a write the client has seen.
type ReplicaProgress struct {
	replica    db.DBTX
	recorder   ProgressRecorder
	logger     *slog.Logger
	now        func() time.Time
	interval   time.Duration
	staleAfter time.Duration
	margin     time.Duration

	mu         sync.Mutex
	caughtUpTo time.Time
	sampledAt  time.Time
	query      string
}

func NewReplicaProgress(replica db.DBTX, recorder ProgressRecorder) *ReplicaProgress {
	return &ReplicaProgress{
		replica:    replica,
		recorder:   recorder,
		logger:     slog.Default(),
		now:        time.Now,
		interval:   defaultProgressInterval,
		staleAfter: defaultProgressStaleAfter,
		margin:     defaultProgressMargin,
		query:      auroraCaughtUpSQL,
	}
}

// Run samples until ctx ends.
func (p *ReplicaProgress) Run(ctx context.Context) {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		p.sample(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// CaughtUpTo reports a time before which the replica has applied every commit:
// the latest position the database reported, less a margin for clock skew. It
// moves only with a new sample, so a replica that stops applying is never
// assumed to have kept up. ok is false while no recent sample exists.
func (p *ReplicaProgress) CaughtUpTo() (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sampledAt.IsZero() || p.now().Sub(p.sampledAt) > p.staleAfter {
		return time.Time{}, false
	}
	return p.caughtUpTo.Add(-p.margin), true
}

func (p *ReplicaProgress) sample(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, progressProbeTimeout)
	defer cancel()
	caughtUpTo, err := p.probe(ctx)
	if err != nil {
		if ctx.Err() == nil {
			p.logger.Debug("database replica progress probe failed", "error", err)
		}
		return
	}
	p.record(caughtUpTo)
}

func (p *ReplicaProgress) probe(ctx context.Context) (time.Time, error) {
	p.mu.Lock()
	query := p.query
	p.mu.Unlock()
	caughtUpTo, err := p.queryCaughtUpTo(ctx, query)
	var pgErr *pgconn.PgError
	if query == auroraCaughtUpSQL && errors.As(err, &pgErr) && pgErr.Code == "42883" {
		// undefined_function: not Aurora. Use the standby function from now on.
		p.mu.Lock()
		p.query = standbyCaughtUpSQL
		p.mu.Unlock()
		return p.queryCaughtUpTo(ctx, standbyCaughtUpSQL)
	}
	return caughtUpTo, err
}

var errProgressUnknown = errors.New("replica position unavailable")

func (p *ReplicaProgress) queryCaughtUpTo(ctx context.Context, query string) (time.Time, error) {
	var at pgtype.Timestamptz
	if err := p.replica.QueryRow(ctx, query).Scan(&at); err != nil {
		return time.Time{}, err
	}
	if !at.Valid || at.InfinityModifier != pgtype.Finite {
		return time.Time{}, errProgressUnknown
	}
	return at.Time, nil
}

func (p *ReplicaProgress) record(caughtUpTo time.Time) {
	p.mu.Lock()
	now := p.now()
	// A database clock ahead of this process must not vouch for the future.
	if caughtUpTo.After(now) {
		caughtUpTo = now
	}
	p.caughtUpTo = caughtUpTo
	p.sampledAt = now
	p.mu.Unlock()
	if p.recorder != nil {
		p.recorder.SetReplicaLag(now.Sub(caughtUpTo))
	}
}
