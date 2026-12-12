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
	BusinessDashboard                = Business{label: "dashboard"}
	BusinessDaemonWorkspaces         = Business{label: "daemon_workspaces"}
	BusinessGitHubPRRefresh          = Business{label: "github_pr_refresh"}
	BusinessInboxList                = Business{label: "inbox_list"}
	BusinessDelegatedFailureRecovery = Business{label: "delegated_failure_recovery"}
	BusinessIssueTaskRuns            = Business{label: "issue_task_runs"}
	BusinessAgentTasks               = Business{label: "agent_tasks"}
	BusinessAgentTaskUsage           = Business{label: "agent_task_usage"}
	BusinessChatSessionList          = Business{label: "chat_session_list"}
	BusinessIssueList                = Business{label: "issue_list"}
	BusinessIssueTableFacets         = Business{label: "issue_table_facets"}
	BusinessIssueSearch              = Business{label: "issue_search"}
	BusinessArchivedInboxPage        = Business{label: "archived_inbox_page"}
	BusinessTaskSupplementMetadata   = Business{label: "task_supplement_metadata"}
	BusinessIssueCommentRoots        = Business{label: "issue_comment_roots"}
	BusinessIssueCommentList         = Business{label: "issue_comment_list"}
	BusinessTaskMessages             = Business{label: "task_messages"}
	BusinessIssueBlockers            = Business{label: "issue_blockers"}
	BusinessInboxUnreadSummary       = Business{label: "inbox_unread_summary"}
	BusinessWorkingAgents            = Business{label: "working_agents"}
	BusinessWakeupDueScan            = Business{label: "wakeup_due_scan"}
	BusinessGitHubPRChecksSweep      = Business{label: "github_pr_checks_sweep"}
	BusinessIssueNotifySweep         = Business{label: "issue_notify_sweep"}
	businessUnknown                  = Business{label: "unknown"}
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
	ReasonNotStarted        Reason = "not_started"
)

// ErrNotStarted marks a read that never reached the selected database, such as
// one whose pooled connection did not arrive within its setup budget. A
// callback wraps it around the cause; Read and ReadTx then retry on primary
// while the caller's context is live, which a bare context error does not get.
var ErrNotStarted = errors.New("database read did not start")

// TxStarter begins a transaction on one database. *pgxpool.Pool implements it.
type TxStarter interface {
	Begin(context.Context) (pgx.Tx, error)
}

// ReplicaPool is the read replica's connection pool: Read runs queries on it
// and ReadTx begins transactions on it. *pgxpool.Pool implements it.
type ReplicaPool interface {
	db.DBTX
	TxStarter
}

// Recorder is implemented by the optional Prometheus metrics sink. The
// selector stays usable when metrics are disabled by accepting nil.
type Recorder interface {
	RecordReadRoute(business, role, reason string)
}

// Selector keeps primary as the safe default. Existing handlers continue to
// use their primary *db.Queries directly; an eventual-consistency read must
// explicitly use Read, ReadTx, or ReadRaw, which own replica selection,
// fallback, and recovery.
type Selector struct {
	primary *db.Queries
	// replica, replicaTx, and replicaDB wrap the same pool; all are nil
	// without one.
	replica   *db.Queries
	replicaTx TxStarter
	replicaDB db.DBTX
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

// New routes eventual-consistency reads to replica. A nil replica keeps every
// read on primary; pass an untyped nil, not a nil *pgxpool.Pool.
func New(primary *db.Queries, replica ReplicaPool, recorder Recorder) *Selector {
	return newSelector(primary, replica, recorder, slog.Default())
}

func NewPrimaryOnly(primary *db.Queries) *Selector {
	return newSelector(primary, nil, nil, slog.Default())
}

func newSelector(primary *db.Queries, replica ReplicaPool, recorder Recorder, logger *slog.Logger) *Selector {
	if logger == nil {
		logger = slog.Default()
	}
	selector := &Selector{
		primary:  primary,
		recorder: recorder,
		logger:   logger,
		now:      time.Now,
	}
	if replica != nil {
		selector.replica = db.New(replica)
		selector.replicaTx = replica
		selector.replicaDB = replica
	}
	return selector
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
	return read(ctx, selector, business, consistency, selector.primary, selector.replica, query)
}

// ReadTx routes like Read for a read that runs in its own transaction, such as
// one that sets a statement timeout. The callback begins that transaction on
// the TxStarter it is handed: the replica pool, or primary. The selector does
// not own the primary pool, so the caller passes it.
func ReadTx[T any](
	ctx context.Context,
	selector *Selector,
	business Business,
	consistency Consistency,
	primary TxStarter,
	query func(context.Context, TxStarter) (T, error),
) (T, error) {
	return read(ctx, selector, business, consistency, primary, selector.replicaTx, query)
}

// ReadRaw routes like Read for hand-written SQL that the generated queries do
// not cover. The callback runs its statements on the handle it is handed: the
// replica pool, or primary. The selector does not own a raw primary handle, so
// the caller passes it.
func ReadRaw[T any](
	ctx context.Context,
	selector *Selector,
	business Business,
	consistency Consistency,
	primary db.DBTX,
	query func(context.Context, db.DBTX) (T, error),
) (T, error) {
	return read(ctx, selector, business, consistency, primary, selector.replicaDB, query)
}

func read[DB, T any](
	ctx context.Context,
	selector *Selector,
	business Business,
	consistency Consistency,
	primary, replica DB,
	query func(context.Context, DB) (T, error),
) (T, error) {
	selected := selector.selectForRead(business, consistency)
	if selected.halfOpen {
		// Normal returns finish the trial through succeed, fail, or
		// abandonTrial. This defer is the panic-safe liveness backstop.
		defer selector.circuit.releaseTrial(selected.generation)
	}
	if selected.role != RoleReplica {
		return query(ctx, primary)
	}
	result, err := query(ctx, replica)
	if err == nil {
		selector.replicaSucceeded(selected)
		return result, nil
	}

	decision := fallbackFor(ctx, err)
	if !decision.retry {
		selector.replicaDidNotProveAvailability(selected, err)
		return result, err
	}
	if decision.openCircuit {
		selector.replicaFailed(selected, decision.reason, err)
	} else {
		// A structured server response proves the connection is usable. A
		// recovery conflict affects only this query and must not eject the
		// replica globally.
		selector.replicaSucceeded(selected)
	}

	selector.recordRoute(business, RolePrimary, decision.reason)
	return query(ctx, primary)
}

func (s *Selector) selectForRead(business Business, consistency Consistency) selection {
	if consistency != EventualConsistency {
		return s.route(business, RolePrimary, ReasonStrongConsistency, 0, false)
	}
	if s.replica == nil {
		return s.route(business, RolePrimary, ReasonReplicaDisabled, 0, false)
	}

	allowed, generation, halfOpen := s.circuit.allow(s.now())
	if !allowed {
		return s.route(business, RolePrimary, ReasonCircuitOpen, generation, false)
	}
	return s.route(business, RoleReplica, ReasonReplicaSelected, generation, halfOpen)
}

func (s *Selector) route(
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
	// Checked before the context errors it usually wraps. The circuit opens so
	// a saturated or slow-to-dial replica costs one setup budget per cooldown,
	// not one per request.
	if errors.Is(err, ErrNotStarted) {
		return fallbackDecision{retry: true, openCircuit: true, reason: ReasonNotStarted}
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
