package dbreader

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	defaultProgressInterval = 100 * time.Millisecond
	// The largest lag seen over this window is the one applied, so a lag that
	// is climbing is not hidden by one lower sample.
	defaultProgressWindow = time.Second
	// A probe that has not succeeded for this long says nothing about the
	// replica any more; reads that need fresh data go to primary.
	defaultProgressStaleAfter = time.Second
	// Covers clock skew between API processes and error in the reported lag.
	defaultProgressMargin = 50 * time.Millisecond
	progressProbeTimeout  = 500 * time.Millisecond
)

// Aurora readers share storage with the writer and report their lag here; the
// writer's own row carries MASTER_SESSION_ID. The largest reader lag is used
// because a reader endpoint may route a connection to any reader.
const auroraLagSQL = `SELECT max(replica_lag_in_msec)::float8 FROM aurora_replica_status() WHERE session_id <> 'MASTER_SESSION_ID'`

// A PostgreSQL streaming standby reports when it last replayed a commit. With
// an idle primary this overstates the lag, which only keeps more reads on
// primary.
const standbyLagSQL = `SELECT (EXTRACT(EPOCH FROM (now() - pg_last_xact_replay_timestamp())) * 1000)::float8`

// ProgressRecorder receives the sampled replica lag. The metrics sink
// implements it; nil disables it.
type ProgressRecorder interface {
	SetReplicaLag(lag time.Duration)
}

// ReplicaProgress samples how far the replica trails primary, so a read can
// tell whether the replica already holds a write the client has seen.
type ReplicaProgress struct {
	replica    db.DBTX
	recorder   ProgressRecorder
	logger     *slog.Logger
	now        func() time.Time
	interval   time.Duration
	window     time.Duration
	staleAfter time.Duration
	margin     time.Duration

	mu      sync.Mutex
	samples []lagSample
	lastOK  time.Time
	query   string
}

type lagSample struct {
	at  time.Time
	lag time.Duration
}

func NewReplicaProgress(replica db.DBTX, recorder ProgressRecorder) *ReplicaProgress {
	return &ReplicaProgress{
		replica:    replica,
		recorder:   recorder,
		logger:     slog.Default(),
		now:        time.Now,
		interval:   defaultProgressInterval,
		window:     defaultProgressWindow,
		staleAfter: defaultProgressStaleAfter,
		margin:     defaultProgressMargin,
		query:      auroraLagSQL,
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
// now, less the largest lag reported over the window and a margin. A reported
// lag is how far the replica trails at that moment, and a replica that stalls
// reports a growing lag on the next sample. ok is false while no recent sample
// exists.
func (p *ReplicaProgress) CaughtUpTo() (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if p.lastOK.IsZero() || now.Sub(p.lastOK) > p.staleAfter {
		return time.Time{}, false
	}
	var maxLag time.Duration
	for _, s := range p.samples {
		if now.Sub(s.at) <= p.window && s.lag > maxLag {
			maxLag = s.lag
		}
	}
	return now.Add(-maxLag - p.margin), true
}

func (p *ReplicaProgress) sample(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, progressProbeTimeout)
	defer cancel()
	lag, err := p.probe(ctx)
	if err != nil {
		if ctx.Err() == nil {
			p.logger.Debug("database replica progress probe failed", "error", err)
		}
		return
	}
	p.record(lag)
}

func (p *ReplicaProgress) probe(ctx context.Context) (time.Duration, error) {
	p.mu.Lock()
	query := p.query
	p.mu.Unlock()
	lag, err := p.queryLag(ctx, query)
	var pgErr *pgconn.PgError
	if query == auroraLagSQL && errors.As(err, &pgErr) && pgErr.Code == "42883" {
		// undefined_function: not Aurora. Use the standby function from now on.
		p.mu.Lock()
		p.query = standbyLagSQL
		p.mu.Unlock()
		return p.queryLag(ctx, standbyLagSQL)
	}
	return lag, err
}

var errLagUnknown = errors.New("replica lag unavailable")

func (p *ReplicaProgress) queryLag(ctx context.Context, query string) (time.Duration, error) {
	var ms *float64
	if err := p.replica.QueryRow(ctx, query).Scan(&ms); err != nil {
		return 0, err
	}
	if ms == nil || math.IsNaN(*ms) || math.IsInf(*ms, 0) {
		return 0, errLagUnknown
	}
	lag := time.Duration(math.Max(*ms, 0) * float64(time.Millisecond))
	return lag, nil
}

func (p *ReplicaProgress) record(lag time.Duration) {
	p.mu.Lock()
	now := p.now()
	kept := p.samples[:0]
	for _, s := range p.samples {
		if now.Sub(s.at) <= p.window {
			kept = append(kept, s)
		}
	}
	p.samples = append(kept, lagSample{at: now, lag: lag})
	p.lastOK = now
	p.mu.Unlock()
	if p.recorder != nil {
		p.recorder.SetReplicaLag(lag)
	}
}
