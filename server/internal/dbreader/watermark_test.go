package dbreader

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type positionRow struct {
	at  pgtype.Timestamptz
	err error
}

func (r positionRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*(dest[0].(*pgtype.Timestamptz)) = r.at
	return nil
}

// positionDB answers the progress probes; queries records what it was asked.
type positionDB struct {
	mu      sync.Mutex
	rows    map[string]positionRow
	queries []string
}

func (d *positionDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected Exec")
}

func (d *positionDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected Query")
}

func (d *positionDB) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queries = append(d.queries, sql)
	row, ok := d.rows[sql]
	if !ok {
		return positionRow{err: errors.New("unexpected query")}
	}
	return row
}

func (d *positionDB) set(sql string, row positionRow) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rows[sql] = row
}

func at(t time.Time) positionRow {
	return positionRow{at: pgtype.Timestamptz{Time: t, Valid: true}}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func testProgress(replica *positionDB) (*ReplicaProgress, *clock) {
	c := &clock{t: time.Unix(1_000_000, 0)}
	p := NewReplicaProgress(replica, nil)
	p.now = c.now
	return p, c
}

func TestReplicaProgressUnknownUntilSampled(t *testing.T) {
	p, _ := testProgress(&positionDB{rows: map[string]positionRow{}})
	if _, ok := p.CaughtUpTo(); ok {
		t.Fatal("CaughtUpTo ok before any sample")
	}
	p.sample(context.Background())
	if _, ok := p.CaughtUpTo(); ok {
		t.Fatal("CaughtUpTo ok after a failed sample")
	}
}

func TestReplicaProgressUsesTheReportedPositionLessMargin(t *testing.T) {
	replica := &positionDB{rows: map[string]positionRow{}}
	p, c := testProgress(replica)
	reported := c.t.Add(-30 * time.Millisecond)
	replica.set(auroraCaughtUpSQL, at(reported))

	p.sample(context.Background())

	got, ok := p.CaughtUpTo()
	if !ok || !got.Equal(reported.Add(-p.margin)) {
		t.Fatalf("CaughtUpTo = %v, %v; want %v", got, ok, reported.Add(-p.margin))
	}
}

// Without a new sample the position must not move: a replica that stopped
// applying is never assumed to have kept up with the clock.
func TestReplicaProgressDoesNotAdvanceWithoutASample(t *testing.T) {
	replica := &positionDB{rows: map[string]positionRow{}}
	p, c := testProgress(replica)
	replica.set(auroraCaughtUpSQL, at(c.t))
	p.sample(context.Background())
	first, _ := p.CaughtUpTo()

	c.t = c.t.Add(500 * time.Millisecond)
	if got, ok := p.CaughtUpTo(); !ok || !got.Equal(first) {
		t.Fatalf("CaughtUpTo after 500ms without a sample = %v, %v; want unchanged %v", got, ok, first)
	}
}

func TestReplicaProgressDoesNotVouchForTheFuture(t *testing.T) {
	replica := &positionDB{rows: map[string]positionRow{}}
	p, c := testProgress(replica)
	replica.set(auroraCaughtUpSQL, at(c.t.Add(time.Second)))

	p.sample(context.Background())

	if got, _ := p.CaughtUpTo(); got.After(c.t.Add(-p.margin)) {
		t.Fatalf("CaughtUpTo = %v, want no later than the sample time less margin %v", got, c.t.Add(-p.margin))
	}
}

func TestReplicaProgressGoesUnknownWhenSamplesStop(t *testing.T) {
	replica := &positionDB{rows: map[string]positionRow{}}
	p, c := testProgress(replica)
	replica.set(auroraCaughtUpSQL, at(c.t))
	p.sample(context.Background())

	c.t = c.t.Add(p.staleAfter + time.Millisecond)
	if _, ok := p.CaughtUpTo(); ok {
		t.Fatal("CaughtUpTo ok with only a stale sample")
	}
}

func TestReplicaProgressNullPositionIsUnknown(t *testing.T) {
	replica := &positionDB{rows: map[string]positionRow{auroraCaughtUpSQL: {}}}
	p, _ := testProgress(replica)
	p.sample(context.Background())
	if _, ok := p.CaughtUpTo(); ok {
		t.Fatal("CaughtUpTo ok after a NULL position")
	}
}

// Without Aurora's status function the probe switches to the standby
// function once, and keeps using it.
func TestReplicaProgressFallsBackToStandbyFunction(t *testing.T) {
	replica := &positionDB{rows: map[string]positionRow{
		auroraCaughtUpSQL: {err: &pgconn.PgError{Code: "42883", Message: "function aurora_replica_status() does not exist"}},
	}}
	p, c := testProgress(replica)
	replica.set(standbyCaughtUpSQL, at(c.t))

	p.sample(context.Background())
	p.sample(context.Background())

	if _, ok := p.CaughtUpTo(); !ok {
		t.Fatal("CaughtUpTo not ok on a standby")
	}
	want := []string{auroraCaughtUpSQL, standbyCaughtUpSQL, standbyCaughtUpSQL}
	if len(replica.queries) != len(want) {
		t.Fatalf("queries = %q, want %q", replica.queries, want)
	}
	for i := range want {
		if replica.queries[i] != want[i] {
			t.Fatalf("queries = %q, want %q", replica.queries, want)
		}
	}
}

type fixedProgress struct {
	at time.Time
	ok bool
}

func (p fixedProgress) CaughtUpTo() (time.Time, bool) { return p.at, p.ok }

type decisionRecorder struct{ decisions []string }

func (r *decisionRecorder) RecordWatermarkDecision(_, decision string) {
	r.decisions = append(r.decisions, decision)
}

func TestWatermarkGate(t *testing.T) {
	caughtUp := time.UnixMilli(1_000_000)
	before := strconv.FormatInt(caughtUp.Add(-time.Millisecond).UnixMilli(), 10)
	after := strconv.FormatInt(caughtUp.Add(time.Millisecond).UnixMilli(), 10)

	for _, tc := range []struct {
		name      string
		progress  ProgressSource
		readAfter string
		want      Consistency
		decision  WatermarkDecision
	}{
		{"replica holds the watermark", fixedProgress{caughtUp, true}, before, EventualConsistency, DecisionReplicaFresh},
		{"a fresh client has seen nothing", fixedProgress{caughtUp, true}, "0", EventualConsistency, DecisionReplicaFresh},
		{"replica behind the watermark", fixedProgress{caughtUp, true}, after, StrongConsistency, DecisionReplicaBehind},
		{"replica progress unknown", fixedProgress{}, before, StrongConsistency, DecisionProgressUnknown},
		{"client sent no watermark", fixedProgress{caughtUp, true}, "", StrongConsistency, DecisionNoWatermark},
		{"malformed watermark", fixedProgress{caughtUp, true}, "soon", StrongConsistency, DecisionNoWatermark},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &decisionRecorder{}
			gate := NewWatermarkGate(tc.progress, recorder)
			if got := gate.Consistency(BusinessInbox, tc.readAfter); got != tc.want {
				t.Fatalf("Consistency = %q, want %q", got, tc.want)
			}
			if len(recorder.decisions) != 1 || recorder.decisions[0] != string(tc.decision) {
				t.Fatalf("decisions = %q, want [%q]", recorder.decisions, tc.decision)
			}
		})
	}
}

func TestNilWatermarkGateKeepsReadsOnPrimary(t *testing.T) {
	var gate *WatermarkGate
	if got := gate.Consistency(BusinessInbox, "0"); got != StrongConsistency {
		t.Fatalf("nil gate Consistency = %q, want strong", got)
	}
}

func TestReadAfterContext(t *testing.T) {
	ctx := WithReadAfter(context.Background(), "42")
	if got := ReadAfter(ctx); got != "42" {
		t.Fatalf("ReadAfter = %q, want 42", got)
	}
	if got := ReadAfter(WithoutReadAfter(ctx)); got != "" {
		t.Fatalf("ReadAfter after WithoutReadAfter = %q, want empty", got)
	}
}

// Run samples in the background while requests read CaughtUpTo.
func TestReplicaProgressRunIsSafeAlongsideReads(t *testing.T) {
	p := NewReplicaProgress(&positionDB{rows: map[string]positionRow{auroraCaughtUpSQL: at(time.Now())}}, nil)
	p.interval = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		p.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := p.CaughtUpTo(); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("CaughtUpTo never became known while Run sampled")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
}
