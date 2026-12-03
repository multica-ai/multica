package dbreader

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A two-second cooldown caps failed replica connection attempts at one per API
// process per interval while restoring replica traffic quickly. One
// availability failure opens the circuit because it already proves that the
// replica cannot serve the request. Recovery is driven by one half-open
// business read, not a background database query.
const defaultReplicaCircuitCooldown = 2 * time.Second

// Business is opaque so callers cannot create unbounded metric labels. Add a
// package value for each opted-in business; the value itself is the only
// registry that needs updating.
type Business struct {
	label string
}

var (
	BusinessDashboard         = Business{label: "dashboard"}
	BusinessDaemonWorkspaces  = Business{label: "daemon_workspaces"}
	BusinessGitHubPRRefresh   = Business{label: "github_pr_refresh"}
	BusinessIssueSearch       = Business{label: "issue_search"}
	BusinessIssueTable        = Business{label: "issue_table"}
	BusinessAgentTasks        = Business{label: "agent_tasks"}
	BusinessIssueTaskRuns     = Business{label: "issue_task_runs"}
	BusinessInbox             = Business{label: "inbox"}
	BusinessAgentTaskSnapshot = Business{label: "agent_task_snapshot"}
	BusinessChatSessions      = Business{label: "chat_sessions"}
	businessUnknown           = Business{label: "unknown"}
)

type Consistency string

const (
	StrongConsistency   Consistency = "strong"
	EventualConsistency Consistency = "eventual"
)

type Role string

const (
	RolePrimary Role = "primary"
	RoleReplica Role = "replica"
)

type Reason string

const (
	ReasonStrongConsistency Reason = "strong_consistency"
	ReasonReplicaDisabled   Reason = "replica_disabled"
	ReasonReplicaSelected   Reason = "replica_selected"
	ReasonCircuitOpen       Reason = "circuit_open"
	ReasonConnectionFailed  Reason = "connection_failed"
	ReasonRecoveryConflict  Reason = "recovery_conflict"
	ReasonReplicaBusy       Reason = "replica_busy"
)

// Recorder is implemented by the optional Prometheus metrics sink. The
// selector stays usable when metrics are disabled by accepting nil.
type Recorder interface {
	RecordReadRoute(business, role, reason string)
}

// TxStarter begins a transaction. Reads that set transaction-local options or
// hold a snapshot route through ReadTx with one of these.
type TxStarter interface {
	Begin(context.Context) (pgx.Tx, error)
}

// Pool is a replica connection pool: sqlc reads run on it directly and ReadTx
// reads begin their transactions on it. *pgxpool.Pool satisfies it.
type Pool interface {
	db.DBTX
	TxStarter
}

// Selector keeps primary as the safe default. Existing handlers continue to
// use their primary *db.Queries directly; an eventual-consistency read must
// explicitly use Read or ReadTx, which own replica selection, fallback, and
// recovery.
type Selector struct {
	primary *db.Queries
	replica *db.Queries
	// replicaTx is the replica for ReadTx. It is nil when the selector was
	// built from query handles alone, which keeps ReadTx on primary.
	replicaTx TxStarter
	recorder  Recorder
	logger    *slog.Logger
	now       func() time.Time
	circuit   replicaCircuit
}

type replicaCircuit struct {
	mu               sync.Mutex
	generation       uint64
	openUntil        time.Time
	halfOpenInFlight bool
}

type selection struct {
	role       Role
	reason     Reason
	generation uint64
	halfOpen   bool
}

type fallbackDecision struct {
	retry       bool
	openCircuit bool
	reason      Reason
}

func New(primary, replica *db.Queries, recorder Recorder) *Selector {
	return newSelector(primary, replica, recorder, slog.Default())
}

func NewPrimaryOnly(primary *db.Queries) *Selector {
	return newSelector(primary, nil, nil, slog.Default())
}

// NewWithReplicaPool routes both Read and ReadTx to replica. A nil replica
// keeps every read on primary.
func NewWithReplicaPool(primary *db.Queries, replica Pool, recorder Recorder) *Selector {
	if replica == nil {
		return newSelector(primary, nil, recorder, slog.Default())
	}
	selector := newSelector(primary, db.New(replica), recorder, slog.Default())
	selector.replicaTx = replica
	return selector
}

func newSelector(primary, replica *db.Queries, recorder Recorder, logger *slog.Logger) *Selector {
	if logger == nil {
		logger = slog.Default()
	}
	return &Selector{
		primary:  primary,
		replica:  replica,
		recorder: recorder,
		logger:   logger,
		now:      time.Now,
	}
}

// Read executes one explicitly idempotent read. Strong-consistency and
// unconfigured reads use primary. Eventual-consistency reads use replica when
// its passive circuit permits, then retry once on primary for connection,
// transport, server-availability, or standby recovery-conflict errors. SQL,
// permission, and caller-cancellation errors are returned unchanged.
func Read[T any](
	ctx context.Context,
	selector *Selector,
	business Business,
	consistency Consistency,
	query func(context.Context, *db.Queries) (T, error),
) (T, error) {
	return ReadWithPrimary(ctx, selector, business, consistency, selector.primary, query)
}

// ReadWithPrimary is Read for a caller that holds its own primary handle, such
// as a handler whose Queries can be replaced: a route that stays on primary
// uses that handle instead of the one the selector was built with.
func ReadWithPrimary[T any](
	ctx context.Context,
	selector *Selector,
	business Business,
	consistency Consistency,
	primary *db.Queries,
	query func(context.Context, *db.Queries) (T, error),
) (T, error) {
	return route(ctx, selector, business, consistency, selector.replica != nil,
		func(ctx context.Context, role Role) (T, error) {
			if role == RoleReplica {
				return query(ctx, selector.replica)
			}
			return query(ctx, primary)
		})
}

// ReadTx is Read for a read that begins its own transaction. A route that
// stays on primary gets the caller's own primary starter, so the read is
// exactly the caller's existing path; a replica route gets the replica pool.
// query owns the transaction it begins and must roll it back on error. When
// query returns an open transaction, failures after it returns are the
// caller's: they neither retry on primary nor move the circuit.
func ReadTx[T any](
	ctx context.Context,
	selector *Selector,
	business Business,
	consistency Consistency,
	primary TxStarter,
	query func(context.Context, TxStarter) (T, error),
) (T, error) {
	return route(ctx, selector, business, consistency, selector.replicaTx != nil,
		func(ctx context.Context, role Role) (T, error) {
			if role == RoleReplica {
				return query(ctx, replicaStarter{selector.replicaTx})
			}
			return query(ctx, primary)
		})
}

// replicaStarter marks a replica begin that ran out of its own deadline, such
// as a short acquire budget, while the read itself still has time: the replica
// pool had no connection to hand out. The read then retries on primary, as it
// would on primary alone, without ejecting a replica that is only busy.
type replicaStarter struct{ TxStarter }

func (s replicaStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil && ctx.Err() != nil {
		return nil, ReplicaBusy(err)
	}
	return tx, err
}

// ReplicaBusy marks err as the database having had no capacity for the read
// in time, before any of the read's queries ran. On a replica route the read
// is retried once on primary, without ejecting the replica; on primary the
// error is returned unchanged in meaning.
func ReplicaBusy(err error) error {
	return &replicaBusyError{err: err}
}

type replicaBusyError struct{ err error }

func (e *replicaBusyError) Error() string { return "database replica busy: " + e.err.Error() }
func (e *replicaBusyError) Unwrap() error { return e.err }

func route[T any](
	ctx context.Context,
	selector *Selector,
	business Business,
	consistency Consistency,
	replicaConfigured bool,
	run func(context.Context, Role) (T, error),
) (T, error) {
	selected := selector.selectForRead(business, consistency, replicaConfigured)
	if selected.halfOpen {
		// Normal returns finish the trial through succeed, fail, or
		// abandonTrial. This defer is the panic-safe liveness backstop.
		defer selector.circuit.releaseTrial(selected.generation)
	}
	result, err := run(ctx, selected.role)
	if selected.role != RoleReplica {
		return result, err
	}
	if err == nil {
		selector.replicaSucceeded(selected)
		return result, nil
	}

	decision := fallbackFor(ctx, err)
	if !decision.retry {
		selector.replicaDidNotProveAvailability(selected, err)
		return result, err
	}
	switch {
	case decision.openCircuit:
		selector.replicaFailed(selected, decision.reason, err)
	case decision.reason == ReasonReplicaBusy:
		// A busy pool proves nothing either way about the replica.
		selector.replicaDidNotProveAvailability(selected, err)
	default:
		// A structured server response proves the connection is usable. A
		// recovery conflict affects only this query and must not eject the
		// replica globally.
		selector.replicaSucceeded(selected)
	}

	selector.recordRoute(business, RolePrimary, decision.reason)
	return run(ctx, RolePrimary)
}

func (s *Selector) selectForRead(business Business, consistency Consistency, replicaConfigured bool) selection {
	if consistency != EventualConsistency {
		return s.choose(business, RolePrimary, ReasonStrongConsistency, 0, false)
	}
	if !replicaConfigured {
		return s.choose(business, RolePrimary, ReasonReplicaDisabled, 0, false)
	}

	allowed, generation, halfOpen := s.circuit.allow(s.now())
	if !allowed {
		return s.choose(business, RolePrimary, ReasonCircuitOpen, generation, false)
	}
	return s.choose(business, RoleReplica, ReasonReplicaSelected, generation, halfOpen)
}

func (s *Selector) choose(
	business Business,
	role Role,
	reason Reason,
	generation uint64,
	halfOpen bool,
) selection {
	s.recordRoute(business, role, reason)
	return selection{
		role:       role,
		reason:     reason,
		generation: generation,
		halfOpen:   halfOpen,
	}
}

func (s *Selector) recordRoute(business Business, role Role, reason Reason) {
	if s.recorder != nil {
		s.recorder.RecordReadRoute(business.metricLabel(), string(role), string(reason))
	}
}

func (b Business) metricLabel() string {
	if b.label == "" {
		return businessUnknown.label
	}
	return b.label
}

func fallbackFor(ctx context.Context, err error) fallbackDecision {
	if err == nil || ctx.Err() != nil {
		return fallbackDecision{}
	}

	// ConnectError covers the failures that happen before PostgreSQL can emit
	// a SQLSTATE: refused connections, DNS, authentication, and TLS errors.
	// The query cannot have executed, so retrying an idempotent read is safe.
	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) {
		return fallbackDecision{retry: true, openCircuit: true, reason: ReasonConnectionFailed}
	}
	// ReadTx's replica begin ran out of its own deadline: the pool was busy.
	var busy *replicaBusyError
	if errors.As(err, &busy) {
		return fallbackDecision{retry: true, reason: ReasonReplicaBusy}
	}
	// A bare context error belongs to a narrower operation inside the callback,
	// not the replica connection. ConnectError is checked first because pgx may
	// wrap its own connection timeout with context.DeadlineExceeded.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fallbackDecision{}
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return fallbackDecision{retry: true, openCircuit: true, reason: ReasonConnectionFailed}
	}
	if pgconn.SafeToRetry(err) {
		return fallbackDecision{retry: true, openCircuit: true, reason: ReasonConnectionFailed}
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return fallbackDecision{}
	}
	if strings.HasPrefix(pgErr.Code, "08") {
		return fallbackDecision{retry: true, openCircuit: true, reason: ReasonConnectionFailed}
	}
	switch pgErr.Code {
	case "40001":
		return fallbackDecision{retry: true, reason: ReasonRecoveryConflict}
	case "57P01", "57P02", "57P03":
		return fallbackDecision{retry: true, openCircuit: true, reason: ReasonConnectionFailed}
	default:
		return fallbackDecision{}
	}
}

func shouldFallback(ctx context.Context, err error) bool {
	return fallbackFor(ctx, err).retry
}

func (s *Selector) replicaSucceeded(selected selection) {
	if s.circuit.succeed(selected.generation, selected.halfOpen) {
		s.logger.Info("database replica circuit closed after successful read")
	}
}

func (s *Selector) replicaFailed(selected selection, reason Reason, err error) {
	if s.circuit.fail(
		selected.generation,
		s.now(),
		defaultReplicaCircuitCooldown,
	) {
		s.logger.Warn("database replica circuit opened; using primary",
			"reason", reason,
			"cooldown", defaultReplicaCircuitCooldown.String(),
			"error", err,
		)
	}
}

func (s *Selector) replicaDidNotProveAvailability(selected selection, err error) {
	if !selected.halfOpen {
		return
	}
	if isPostgresResponse(err) {
		s.replicaSucceeded(selected)
		return
	}
	s.circuit.abandonTrial(selected.generation, s.now(), defaultReplicaCircuitCooldown)
}

func isPostgresResponse(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr)
}

func (c *replicaCircuit) allow(now time.Time) (allowed bool, generation uint64, halfOpen bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.openUntil.IsZero() {
		return true, c.generation, false
	}
	if now.Before(c.openUntil) || c.halfOpenInFlight {
		return false, c.generation, false
	}
	c.halfOpenInFlight = true
	return true, c.generation, true
}

func (c *replicaCircuit) succeed(generation uint64, halfOpen bool) (closed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if generation != c.generation {
		return false
	}
	if c.openUntil.IsZero() {
		return false
	}
	if !halfOpen || !c.halfOpenInFlight {
		return false
	}
	c.generation++
	c.openUntil = time.Time{}
	c.halfOpenInFlight = false
	return true
}

func (c *replicaCircuit) fail(generation uint64, now time.Time, cooldown time.Duration) (opened bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if generation != c.generation {
		return false
	}
	wasOpen := !c.openUntil.IsZero()
	c.generation++
	c.openUntil = now.Add(cooldown)
	c.halfOpenInFlight = false
	return !wasOpen
}

func (c *replicaCircuit) releaseTrial(generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if generation == c.generation {
		c.halfOpenInFlight = false
	}
}

func (c *replicaCircuit) abandonTrial(generation uint64, now time.Time, cooldown time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if generation != c.generation || !c.halfOpenInFlight {
		return
	}
	c.generation++
	c.openUntil = now.Add(cooldown)
	c.halfOpenInFlight = false
}
