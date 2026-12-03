package dbreader

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var testBusiness = BusinessDashboard

type recorderStub struct {
	routes []selection
	labels []string
}

func (r *recorderStub) RecordReadRoute(business, role, reason string) {
	r.routes = append(r.routes, selection{role: Role(role), reason: Reason(reason)})
	r.labels = append(r.labels, business)
}

func testSelector() (*Selector, *db.Queries, *db.Queries, *recorderStub) {
	primary := &db.Queries{}
	replica := &db.Queries{}
	recorder := &recorderStub{}
	selector := newSelector(
		primary,
		replica,
		recorder,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	return selector, primary, replica, recorder
}

func TestNewKeepsProvidedQueryHandles(t *testing.T) {
	primary := &db.Queries{}
	replica := &db.Queries{}
	selector := New(primary, replica, nil)

	if selector.primary != primary || selector.replica != replica {
		t.Fatal("New replaced the provided query handles")
	}
}

func TestPrimaryOnlySelectorPreservesExistingRouting(t *testing.T) {
	primary := &db.Queries{}
	selector := NewPrimaryOnly(primary)

	got, err := Read(context.Background(), selector, testBusiness, EventualConsistency,
		func(_ context.Context, queries *db.Queries) (*db.Queries, error) {
			return queries, nil
		})
	if err != nil || got != primary {
		t.Fatalf("Read = %#v, %v; want primary", got, err)
	}
}

func TestStrongConsistencyAlwaysUsesPrimary(t *testing.T) {
	selector, primary, _, _ := testSelector()

	got, err := Read(context.Background(), selector, testBusiness, StrongConsistency,
		func(_ context.Context, queries *db.Queries) (*db.Queries, error) {
			return queries, nil
		})
	if err != nil || got != primary {
		t.Fatalf("Read = %#v, %v; want primary", got, err)
	}
}

func TestEventualConsistencyUsesConfiguredReplica(t *testing.T) {
	selector, _, replica, recorder := testSelector()

	got, err := Read(context.Background(), selector, testBusiness, EventualConsistency,
		func(_ context.Context, queries *db.Queries) (*db.Queries, error) {
			return queries, nil
		})
	if err != nil || got != replica {
		t.Fatalf("Read = %#v, %v; want replica", got, err)
	}
	if len(recorder.routes) != 1 || recorder.routes[0].role != RoleReplica {
		t.Fatalf("routes = %#v, want one replica route", recorder.routes)
	}
}

func TestUnknownBusinessUsesBoundedMetricLabel(t *testing.T) {
	selector, _, _, recorder := testSelector()

	_, err := Read(context.Background(), selector, Business{}, EventualConsistency,
		func(_ context.Context, _ *db.Queries) (string, error) {
			return "replica result", nil
		})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(recorder.labels) != 1 || recorder.labels[0] != businessUnknown.label {
		t.Fatalf("business labels = %#v, want bounded unknown label", recorder.labels)
	}
}

func TestReadFallsBackOnceForServerConnectionError(t *testing.T) {
	selector, primary, replica, recorder := testSelector()
	var calls []*db.Queries

	got, err := Read(context.Background(), selector, testBusiness, EventualConsistency,
		func(_ context.Context, queries *db.Queries) (string, error) {
			calls = append(calls, queries)
			if queries == replica {
				return "", &pgconn.PgError{Code: "08006", Message: "connection failure"}
			}
			return "primary result", nil
		})
	if err != nil || got != "primary result" {
		t.Fatalf("Read = %q, %v; want primary result", got, err)
	}
	if len(calls) != 2 || calls[0] != replica || calls[1] != primary {
		t.Fatalf("calls = %#v, want replica then primary", calls)
	}
	if len(recorder.routes) != 2 || recorder.routes[1].role != RolePrimary || recorder.routes[1].reason != ReasonConnectionFailed {
		t.Fatalf("routes = %#v, want replica then connection-failed primary", recorder.routes)
	}
}

func TestConnectErrorFallsBackToPrimary(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://multica:multica@127.0.0.1:1/multica?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("create unreachable pool: %v", err)
	}
	defer pool.Close()
	connectErr := pool.Ping(context.Background())
	if connectErr == nil {
		t.Fatal("unreachable pool unexpectedly connected")
	}
	var typedConnectErr *pgconn.ConnectError
	if !errors.As(connectErr, &typedConnectErr) {
		t.Fatalf("Ping error = %T, want *pgconn.ConnectError", connectErr)
	}
	if !shouldFallback(context.Background(), connectErr) {
		t.Fatalf("shouldFallback(%T) = false, want true", connectErr)
	}

	selector, primary, replica, _ := testSelector()
	got, err := Read(context.Background(), selector, testBusiness, EventualConsistency,
		func(_ context.Context, queries *db.Queries) (string, error) {
			if queries == replica {
				return "", connectErr
			}
			if queries != primary {
				t.Fatalf("unexpected queries handle: %#v", queries)
			}
			return "primary result", nil
		})
	if err != nil || got != "primary result" {
		t.Fatalf("Read = %q, %v; want primary result", got, err)
	}
}

func TestCircuitSkipsReplicaThenClosesAfterHalfOpenSuccess(t *testing.T) {
	selector, primary, replica, recorder := testSelector()
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	selector.now = func() time.Time { return now }
	replicaFailures := 1
	var calls []*db.Queries
	query := func(_ context.Context, queries *db.Queries) (string, error) {
		calls = append(calls, queries)
		if queries == replica && replicaFailures > 0 {
			replicaFailures--
			return "", &pgconn.PgError{Code: "08006", Message: "connection failure"}
		}
		if queries == replica {
			return "replica result", nil
		}
		return "primary result", nil
	}

	got, err := Read(context.Background(), selector, testBusiness, EventualConsistency, query)
	if err != nil || got != "primary result" {
		t.Fatalf("failed replica read = %q, %v", got, err)
	}
	calls = nil
	got, err = Read(context.Background(), selector, testBusiness, EventualConsistency, query)
	if err != nil || got != "primary result" || len(calls) != 1 || calls[0] != primary {
		t.Fatalf("open-circuit read = %q, %v, calls=%#v; want direct primary", got, err, calls)
	}

	now = now.Add(defaultReplicaCircuitCooldown)
	calls = nil
	got, err = Read(context.Background(), selector, testBusiness, EventualConsistency, query)
	if err != nil || got != "replica result" || len(calls) != 1 || calls[0] != replica {
		t.Fatalf("half-open read = %q, %v, calls=%#v; want replica", got, err, calls)
	}
	calls = nil
	got, err = Read(context.Background(), selector, testBusiness, EventualConsistency, query)
	if err != nil || got != "replica result" || len(calls) != 1 || calls[0] != replica {
		t.Fatalf("closed-circuit read = %q, %v, calls=%#v; want replica", got, err, calls)
	}

	foundCircuitRoute := false
	for _, route := range recorder.routes {
		if route.role == RolePrimary && route.reason == ReasonCircuitOpen {
			foundCircuitRoute = true
		}
	}
	if !foundCircuitRoute {
		t.Fatalf("routes = %#v, want circuit-open primary route", recorder.routes)
	}
}

func TestCircuitAllowsOnlyOneHalfOpenTrial(t *testing.T) {
	var circuit replicaCircuit
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	allowed, generation, halfOpen := circuit.allow(now)
	if !allowed || halfOpen {
		t.Fatalf("initial allow = %v, halfOpen=%v; want normal replica read", allowed, halfOpen)
	}
	if !circuit.fail(generation, now, defaultReplicaCircuitCooldown) {
		t.Fatal("first availability failure did not open circuit")
	}
	if allowed, _, _ := circuit.allow(now); allowed {
		t.Fatal("open circuit allowed replica before cooldown")
	}

	now = now.Add(defaultReplicaCircuitCooldown)
	allowed, _, halfOpen = circuit.allow(now)
	if !allowed || !halfOpen {
		t.Fatalf("first post-cooldown allow = %v, halfOpen=%v; want one trial", allowed, halfOpen)
	}
	if allowed, _, _ := circuit.allow(now); allowed {
		t.Fatal("circuit allowed a second concurrent half-open trial")
	}
}

func TestPanicReleasesHalfOpenTrial(t *testing.T) {
	selector, _, replica, _ := testSelector()
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	selector.now = func() time.Time { return now }

	_, err := Read(context.Background(), selector, testBusiness, EventualConsistency,
		func(_ context.Context, queries *db.Queries) (string, error) {
			if queries == replica {
				return "", &pgconn.PgError{Code: "08006", Message: "connection failure"}
			}
			return "primary result", nil
		})
	if err != nil {
		t.Fatalf("open circuit: %v", err)
	}
	now = now.Add(defaultReplicaCircuitCooldown)

	func() {
		defer func() {
			if recovered := recover(); recovered != "boom" {
				t.Fatalf("recovered = %#v, want boom", recovered)
			}
		}()
		_, _ = Read(context.Background(), selector, testBusiness, EventualConsistency,
			func(_ context.Context, queries *db.Queries) (string, error) {
				if queries != replica {
					t.Fatalf("half-open trial used %#v, want replica", queries)
				}
				panic("boom")
			})
	}()

	got, err := Read(context.Background(), selector, testBusiness, EventualConsistency,
		func(_ context.Context, queries *db.Queries) (*db.Queries, error) {
			return queries, nil
		})
	if err != nil || got != replica {
		t.Fatalf("read after panic = %#v, %v; want a new replica trial", got, err)
	}
}

func TestRecoveryConflictFallsBackWithoutOpeningCircuit(t *testing.T) {
	selector, primary, replica, _ := testSelector()
	replicaCalls := 0
	query := func(_ context.Context, queries *db.Queries) (string, error) {
		if queries == replica {
			replicaCalls++
			if replicaCalls == 1 {
				return "", &pgconn.PgError{Code: "40001", Message: "conflict with recovery"}
			}
			return "replica result", nil
		}
		if queries != primary {
			t.Fatalf("unexpected queries handle: %#v", queries)
		}
		return "primary result", nil
	}

	got, err := Read(context.Background(), selector, testBusiness, EventualConsistency, query)
	if err != nil || got != "primary result" {
		t.Fatalf("conflicted read = %q, %v; want primary result", got, err)
	}
	got, err = Read(context.Background(), selector, testBusiness, EventualConsistency, query)
	if err != nil || got != "replica result" || replicaCalls != 2 {
		t.Fatalf("next read = %q, %v, replicaCalls=%d; want replica", got, err, replicaCalls)
	}
}

func TestReadDoesNotHideApplicationOrCancellationErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		ctx  func() (context.Context, context.CancelFunc)
		err  error
	}{
		{
			name: "application error",
			ctx: func() (context.Context, context.CancelFunc) {
				return context.WithCancel(context.Background())
			},
			err: &pgconn.PgError{Code: "42703", Message: "undefined column"},
		},
		{
			name: "caller cancellation",
			ctx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, func() {}
			},
			err: context.Canceled,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			selector, _, _, recorder := testSelector()
			ctx, cancel := tt.ctx()
			defer cancel()
			calls := 0
			_, err := Read(ctx, selector, testBusiness, EventualConsistency,
				func(context.Context, *db.Queries) (string, error) {
					calls++
					return "", tt.err
				})
			if !errors.Is(err, tt.err) || calls != 1 || len(recorder.routes) != 1 {
				t.Fatalf("err=%v calls=%d routes=%#v", err, calls, recorder.routes)
			}
		})
	}
}

func TestBareContextDeadlineDoesNotFallback(t *testing.T) {
	if shouldFallback(context.Background(), context.DeadlineExceeded) {
		t.Fatal("bare operation deadline should not fall back")
	}
}

type starterStub struct{ name string }

func (*starterStub) Begin(context.Context) (pgx.Tx, error) { return nil, nil }

func testTxSelector() (*Selector, *starterStub, *recorderStub) {
	selector, _, _, recorder := testSelector()
	replica := &starterStub{name: "replica"}
	selector.replicaTx = replica
	return selector, replica, recorder
}

// unwrapStarter returns the starter ReadTx wrapped for its replica route.
func unwrapStarter(starter TxStarter) TxStarter {
	if replica, ok := starter.(replicaStarter); ok {
		return replica.TxStarter
	}
	return starter
}

func readTxStarter(t *testing.T, selector *Selector, consistency Consistency, primary TxStarter) TxStarter {
	t.Helper()
	got, err := ReadTx(context.Background(), selector, testBusiness, consistency, primary,
		func(_ context.Context, starter TxStarter) (TxStarter, error) {
			return unwrapStarter(starter), nil
		})
	if err != nil {
		t.Fatalf("ReadTx: %v", err)
	}
	return got
}

func TestReadTxUsesReplicaPool(t *testing.T) {
	selector, replica, recorder := testTxSelector()
	primary := &starterStub{name: "primary"}

	if got := readTxStarter(t, selector, EventualConsistency, primary); got != replica {
		t.Fatalf("ReadTx starter = %#v, want replica", got)
	}
	if len(recorder.routes) != 1 || recorder.routes[0].role != RoleReplica {
		t.Fatalf("routes = %#v, want one replica route", recorder.routes)
	}
}

func TestReadTxStrongConsistencyUsesCallerPrimary(t *testing.T) {
	selector, _, _ := testTxSelector()
	primary := &starterStub{name: "primary"}

	if got := readTxStarter(t, selector, StrongConsistency, primary); got != primary {
		t.Fatalf("ReadTx starter = %#v, want caller primary", got)
	}
}

// A selector built from query handles alone has no replica pool, so ReadTx
// must stay on the caller's primary even though Read may use a replica.
func TestReadTxWithoutReplicaPoolUsesCallerPrimary(t *testing.T) {
	selector, _, _, recorder := testSelector()
	primary := &starterStub{name: "primary"}

	if got := readTxStarter(t, selector, EventualConsistency, primary); got != primary {
		t.Fatalf("ReadTx starter = %#v, want caller primary", got)
	}
	if len(recorder.routes) != 1 || recorder.routes[0].reason != ReasonReplicaDisabled {
		t.Fatalf("routes = %#v, want one replica-disabled route", recorder.routes)
	}
}

func TestReadTxFallsBackToCallerPrimaryOnConnectionError(t *testing.T) {
	selector, replica, recorder := testTxSelector()
	primary := &starterStub{name: "primary"}
	var calls []TxStarter

	got, err := ReadTx(context.Background(), selector, testBusiness, EventualConsistency, primary,
		func(_ context.Context, starter TxStarter) (string, error) {
			starter = unwrapStarter(starter)
			calls = append(calls, starter)
			if starter == replica {
				return "", &pgconn.PgError{Code: "08006", Message: "connection failure"}
			}
			return "primary result", nil
		})
	if err != nil || got != "primary result" {
		t.Fatalf("ReadTx = %q, %v; want primary result", got, err)
	}
	if len(calls) != 2 || calls[0] != replica || calls[1] != primary {
		t.Fatalf("calls = %#v, want replica then caller primary", calls)
	}
	if len(recorder.routes) != 2 || recorder.routes[1].reason != ReasonConnectionFailed {
		t.Fatalf("routes = %#v, want replica then connection-failed primary", recorder.routes)
	}
	// The failure opened the shared circuit, so the next sqlc read stays on
	// primary too.
	gotQueries, err := Read(context.Background(), selector, testBusiness, EventualConsistency,
		func(_ context.Context, queries *db.Queries) (*db.Queries, error) { return queries, nil })
	if err != nil || gotQueries != selector.primary {
		t.Fatalf("Read after ReadTx failure = %#v, %v; want primary", gotQueries, err)
	}
}

func TestNewWithReplicaPoolNilKeepsReadsOnPrimary(t *testing.T) {
	primaryQueries := &db.Queries{}
	selector := NewWithReplicaPool(primaryQueries, nil, nil)
	primary := &starterStub{name: "primary"}

	if got := readTxStarter(t, selector, EventualConsistency, primary); got != primary {
		t.Fatalf("ReadTx starter = %#v, want caller primary", got)
	}
	gotQueries, err := Read(context.Background(), selector, testBusiness, EventualConsistency,
		func(_ context.Context, queries *db.Queries) (*db.Queries, error) { return queries, nil })
	if err != nil || gotQueries != primaryQueries {
		t.Fatalf("Read = %#v, %v; want primary", gotQueries, err)
	}
}

func TestReadWithPrimaryUsesCallerPrimaryOffReplica(t *testing.T) {
	selector, _, replica, _ := testSelector()
	callerPrimary := &db.Queries{}
	read := func(consistency Consistency) *db.Queries {
		t.Helper()
		got, err := ReadWithPrimary(context.Background(), selector, testBusiness, consistency, callerPrimary,
			func(_ context.Context, queries *db.Queries) (*db.Queries, error) { return queries, nil })
		if err != nil {
			t.Fatalf("ReadWithPrimary: %v", err)
		}
		return got
	}

	if got := read(StrongConsistency); got != callerPrimary {
		t.Fatalf("strong read = %#v, want caller primary", got)
	}
	if got := read(EventualConsistency); got != replica {
		t.Fatalf("eventual read = %#v, want replica", got)
	}
	primaryOnly := NewPrimaryOnly(&db.Queries{})
	got, err := ReadWithPrimary(context.Background(), primaryOnly, testBusiness, EventualConsistency, callerPrimary,
		func(_ context.Context, queries *db.Queries) (*db.Queries, error) { return queries, nil })
	if err != nil || got != callerPrimary {
		t.Fatalf("primary-only read = %#v, %v; want caller primary", got, err)
	}
}

type blockingStarter struct{}

func (blockingStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A replica pool that cannot hand out a connection within the begin's own
// deadline sends the read to primary, and leaves the replica in rotation.
func TestReadTxFallsBackToPrimaryWhenReplicaPoolIsBusy(t *testing.T) {
	selector, _, _, recorder := testSelector()
	selector.replicaTx = blockingStarter{}
	primary := &starterStub{name: "primary"}

	got, err := ReadTx(context.Background(), selector, testBusiness, EventualConsistency, primary,
		func(ctx context.Context, starter TxStarter) (string, error) {
			beginCtx, cancel := context.WithTimeout(ctx, time.Millisecond)
			defer cancel()
			if _, err := starter.Begin(beginCtx); err != nil {
				return "", err
			}
			return "primary result", nil
		})
	if err != nil || got != "primary result" {
		t.Fatalf("ReadTx = %q, %v; want primary result", got, err)
	}
	if len(recorder.routes) != 2 || recorder.routes[1].reason != ReasonReplicaBusy {
		t.Fatalf("routes = %#v, want replica then replica-busy primary", recorder.routes)
	}
	if starter := readTxStarter(t, selector, EventualConsistency, primary); starter != selector.replicaTx {
		t.Fatalf("next read starter = %#v, want replica (circuit must stay closed)", starter)
	}
}

// When the read's own deadline is what ran out, there is no time left for
// primary either.
func TestReadTxDoesNotRetryWhenTheReadItselfTimedOut(t *testing.T) {
	selector, _, _, _ := testSelector()
	selector.replicaTx = blockingStarter{}
	primaryCalls := 0
	primary := &countingStarter{calls: &primaryCalls}

	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	_, err := ReadTx(ctx, selector, testBusiness, EventualConsistency, primary,
		func(ctx context.Context, starter TxStarter) (struct{}, error) {
			_, err := starter.Begin(ctx)
			return struct{}{}, err
		})
	if err == nil || primaryCalls != 0 {
		t.Fatalf("err = %v, primary begins = %d; want an error and no primary attempt", err, primaryCalls)
	}
}

type countingStarter struct{ calls *int }

func (s *countingStarter) Begin(context.Context) (pgx.Tx, error) {
	*s.calls++
	return nil, nil
}
