package dbreader

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type lagRow struct {
	ms  *float64
	err error
}

func (r lagRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*(dest[0].(**float64)) = r.ms
	return nil
}

// lagDB answers the lag probes; queries records what it was asked.
type lagDB struct {
	rows    map[string]lagRow
	queries []string
}

func (d *lagDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected Exec")
}

func (d *lagDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected Query")
}

func (d *lagDB) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	d.queries = append(d.queries, sql)
	row, ok := d.rows[sql]
	if !ok {
		return lagRow{err: errors.New("unexpected query")}
	}
	return row
}

func ms(v float64) *float64 { return &v }

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func testProgress(replica *lagDB) (*ReplicaProgress, *clock) {
	c := &clock{t: time.Unix(1_000_000, 0)}
	p := NewReplicaProgress(replica, nil)
	p.now = c.now
	return p, c
}

func TestReplicaProgressUnknownUntilSampled(t *testing.T) {
	p, _ := testProgress(&lagDB{rows: map[string]lagRow{}})
	if _, ok := p.CaughtUpTo(); ok {
		t.Fatal("CaughtUpTo ok before any sample")
	}
	p.sample(context.Background())
	if _, ok := p.CaughtUpTo(); ok {
		t.Fatal("CaughtUpTo ok after a failed sample")
	}
}

func TestReplicaProgressSubtractsLargestRecentLagAndMargin(t *testing.T) {
	replica := &lagDB{rows: map[string]lagRow{auroraLagSQL: {ms: ms(80)}}}
	p, c := testProgress(replica)

	p.sample(context.Background())
	c.t = c.t.Add(200 * time.Millisecond)
	replica.rows[auroraLagSQL] = lagRow{ms: ms(10)}
	p.sample(context.Background())

	got, ok := p.CaughtUpTo()
	if !ok {
		t.Fatal("CaughtUpTo not ok after samples")
	}
	if want := c.t.Add(-80*time.Millisecond - p.margin); !got.Equal(want) {
		t.Fatalf("CaughtUpTo = %v, want %v (largest lag in window)", got, want)
	}

	// Once the 80ms sample leaves the window, the newer, smaller lag applies.
	c.t = c.t.Add(900 * time.Millisecond)
	p.sample(context.Background())
	got, _ = p.CaughtUpTo()
	if want := c.t.Add(-10*time.Millisecond - p.margin); !got.Equal(want) {
		t.Fatalf("CaughtUpTo = %v, want %v after the larger lag aged out", got, want)
	}
}

func TestReplicaProgressGoesUnknownWhenSamplesStop(t *testing.T) {
	replica := &lagDB{rows: map[string]lagRow{auroraLagSQL: {ms: ms(5)}}}
	p, c := testProgress(replica)
	p.sample(context.Background())

	c.t = c.t.Add(p.staleAfter + time.Millisecond)
	if _, ok := p.CaughtUpTo(); ok {
		t.Fatal("CaughtUpTo ok with only a stale sample")
	}
}

func TestReplicaProgressNullLagIsUnknown(t *testing.T) {
	replica := &lagDB{rows: map[string]lagRow{auroraLagSQL: {ms: nil}}}
	p, _ := testProgress(replica)
	p.sample(context.Background())
	if _, ok := p.CaughtUpTo(); ok {
		t.Fatal("CaughtUpTo ok after a NULL lag")
	}
}

// Without Aurora's status function the probe switches to the standby
// function once, and keeps using it.
func TestReplicaProgressFallsBackToStandbyFunction(t *testing.T) {
	replica := &lagDB{rows: map[string]lagRow{
		auroraLagSQL:  {err: &pgconn.PgError{Code: "42883", Message: "function aurora_replica_status() does not exist"}},
		standbyLagSQL: {ms: ms(20)},
	}}
	p, _ := testProgress(replica)

	p.sample(context.Background())
	p.sample(context.Background())

	if _, ok := p.CaughtUpTo(); !ok {
		t.Fatal("CaughtUpTo not ok on a standby")
	}
	want := []string{auroraLagSQL, standbyLagSQL, standbyLagSQL}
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
		mode      WatermarkMode
		readAfter string
		want      Consistency
		decision  WatermarkDecision
	}{
		{"replica holds the watermark", fixedProgress{caughtUp, true}, WatermarkEnforce, before, EventualConsistency, DecisionReplicaFresh},
		{"a fresh client has seen nothing", fixedProgress{caughtUp, true}, WatermarkEnforce, "0", EventualConsistency, DecisionReplicaFresh},
		{"shadow keeps a fresh read on primary", fixedProgress{caughtUp, true}, WatermarkShadow, before, StrongConsistency, DecisionReplicaFresh},
		{"replica behind the watermark", fixedProgress{caughtUp, true}, WatermarkEnforce, after, StrongConsistency, DecisionReplicaBehind},
		{"replica progress unknown", fixedProgress{}, WatermarkEnforce, before, StrongConsistency, DecisionProgressUnknown},
		{"client sent no watermark", fixedProgress{caughtUp, true}, WatermarkEnforce, "", StrongConsistency, DecisionNoWatermark},
		{"malformed watermark", fixedProgress{caughtUp, true}, WatermarkEnforce, "soon", StrongConsistency, DecisionNoWatermark},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &decisionRecorder{}
			gate := NewWatermarkGate(tc.progress, tc.mode, recorder)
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

func TestParseWatermarkMode(t *testing.T) {
	for raw, want := range map[string]WatermarkMode{"": WatermarkShadow, "shadow": WatermarkShadow, " Enforce ": WatermarkEnforce} {
		if got, ok := ParseWatermarkMode(raw); !ok || got != want {
			t.Fatalf("ParseWatermarkMode(%q) = %q, %v; want %q", raw, got, ok, want)
		}
	}
	if got, ok := ParseWatermarkMode("on"); ok || got != WatermarkShadow {
		t.Fatalf("ParseWatermarkMode(on) = %q, %v; want shadow, false", got, ok)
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
	p := NewReplicaProgress(&lagDB{rows: map[string]lagRow{auroraLagSQL: {ms: ms(5)}}}, nil)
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
