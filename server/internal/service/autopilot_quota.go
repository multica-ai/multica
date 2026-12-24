package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// AutopilotQuotaMetrics deliberately accepts only bounded labels. Workspace
// identifiers and policy values must never be metric labels.
type AutopilotQuotaMetrics interface {
	RecordAutopilotQuotaDecision(action, source, result string)
}

// AutopilotQuotaExceededError is returned only for an enforce decision whose
// Cloud-provided interval is full. HTTP callers can serialize the facts without
// embedding commercial copy or plan names in OSS.
type AutopilotQuotaExceededError struct {
	Used     int64
	Reserved int64
	Limit    int64
	ResetAt  time.Time
}

func (e *AutopilotQuotaExceededError) Error() string {
	return "autopilot run quota exceeded"
}

// AutopilotQuotaUsage is the workspace-scoped, policy-neutral API model.
// A disabled/malformed decision returns Enabled=false and leaves all facts nil.
type AutopilotQuotaUsage struct {
	Enabled  bool
	Action   string
	Used     *int64
	Reserved *int64
	Total    *int64
	Limit    *int64
	// Reached is nil while observing because observe never rejects a run.
	Reached       *bool
	PeriodStart   *time.Time
	PeriodEnd     *time.Time
	ResetAt       *time.Time
	BlockedCounts map[string]int64
}

type autopilotQuotaPolicy struct {
	action              entitlement.Action
	limit               int64
	periodStart         time.Time
	periodEnd           time.Time
	resetAt             time.Time
	policyRevision      int64
	subscriptionVersion int64
	notifications       *entitlement.NotificationPolicy
}

// errAutopilotQuotaWouldReject leaves the admission transaction before a
// rejection so the caller can fetch the policy from Cloud again (outside the
// period lock) and run the admission once more on it.
var errAutopilotQuotaWouldReject = errors.New("autopilot quota would reject on the cached policy")

func newAutopilotIdempotencyKey() string { return uuid.NewString() }

// NewRequestIdempotencyKey is used only when an HTTP caller omitted its key;
// the generated value scopes idempotency to that single request.
func NewRequestIdempotencyKey() string { return newAutopilotIdempotencyKey() }

func validAutopilotExecutionSource(source string) bool {
	switch source {
	case "schedule", "manual", "webhook", "api":
		return true
	default:
		return false
	}
}

func (s *AutopilotService) quotaPolicy(ctx context.Context, workspaceID pgtype.UUID) (autopilotQuotaPolicy, bool) {
	if s.Entitlements == nil || !workspaceID.Valid {
		return autopilotQuotaPolicy{}, false
	}
	return autopilotQuotaPolicyFromDecision(
		s.Entitlements.Gate(ctx, uuid.UUID(workspaceID.Bytes), entitlement.GateAutopilotRuns),
	)
}

// refreshedQuotaPolicy fetches the policy from Cloud right before a
// rejection, skipping any reuse window, so a limit raised moments ago — an
// add-on Stripe's webhook confirmed while the buyer has not returned to the
// app yet — admits the run whichever instance cached the old one.
func (s *AutopilotService) refreshedQuotaPolicy(ctx context.Context, workspaceID pgtype.UUID) (autopilotQuotaPolicy, bool) {
	if s.Entitlements == nil || !workspaceID.Valid {
		return autopilotQuotaPolicy{}, false
	}
	workspace := uuid.UUID(workspaceID.Bytes)
	var decision entitlement.Decision
	if fresh, ok := s.Entitlements.(entitlement.FreshRefresher); ok {
		decision = fresh.RefreshGateNow(ctx, workspace, entitlement.GateAutopilotRuns)
	} else if refresher, ok := s.Entitlements.(entitlement.Refresher); ok {
		decision = refresher.RefreshGate(ctx, workspace, entitlement.GateAutopilotRuns)
	} else {
		decision = s.Entitlements.Gate(ctx, workspace, entitlement.GateAutopilotRuns)
	}
	return autopilotQuotaPolicyFromDecision(decision)
}

func autopilotQuotaPolicyFromDecision(decision entitlement.Decision) (autopilotQuotaPolicy, bool) {
	gate := decision.Gate
	if gate.Action == entitlement.ActionOff {
		return autopilotQuotaPolicy{}, false
	}
	if (gate.Action != entitlement.ActionObserve && gate.Action != entitlement.ActionEnforce) ||
		gate.Limit == nil || *gate.Limit < 0 || gate.PeriodStart == nil || gate.PeriodEnd == nil ||
		gate.ResetAt == nil || !gate.PeriodStart.Before(*gate.PeriodEnd) {
		// A malformed policy is fail-open and, critically, performs no quota-table
		// access. Cloud remains the sole authority over interval construction.
		return autopilotQuotaPolicy{}, false
	}
	return autopilotQuotaPolicy{
		action:              gate.Action,
		limit:               int64(*gate.Limit),
		periodStart:         gate.PeriodStart.UTC(),
		periodEnd:           gate.PeriodEnd.UTC(),
		resetAt:             gate.ResetAt.UTC(),
		policyRevision:      decision.PolicyRevision,
		subscriptionVersion: decision.SubscriptionVersion,
		notifications:       gate.Notifications,
	}, true
}

// autopilotRunMetering says whether a run counts toward the workspace's
// autopilot run quota. Runs a person starts are not metered.
type autopilotRunMetering bool

const (
	meteredRun   autopilotRunMetering = true
	unmeteredRun autopilotRunMetering = false
)

// createUnmeteredAutopilotRun inserts a run that never counts toward the quota,
// whatever the policy, and never writes the quota tables. Request dedupe stays:
// the idempotency key is stored on the run, so a retried request reuses its run
// instead of executing twice. A run that dispatch ended before it created
// anything has given its key up (UpdateAutopilotRunTerminalWithQuota), so that
// request is tried again. A key the metered path already admitted, such as one
// a server from before unmetered runs reserved, lives only on its quota
// reservation, so that is checked too. It shares createAutopilotRunWithQuota's
// signature so dispatch can pick either one.
func (s *AutopilotService) createUnmeteredAutopilotRun(
	ctx context.Context,
	workspaceID pgtype.UUID,
	source, idempotencyKey string,
	params db.CreateAutopilotRunParams,
) (db.AutopilotRun, bool, error) {
	if !validAutopilotExecutionSource(source) {
		return db.AutopilotRun{}, false, fmt.Errorf("invalid autopilot execution source %q", source)
	}
	key := db.GetAutopilotRunByIdempotencyKeyParams{
		AutopilotID:    params.AutopilotID,
		IdempotencyKey: pgtype.Text{String: idempotencyKey, Valid: idempotencyKey != ""},
	}
	policy, quotaEnabled := s.quotaPolicy(ctx, workspaceID)
	if key.IdempotencyKey.Valid {
		existing, err := s.Queries.GetAutopilotRunByIdempotencyKey(ctx, key)
		if err == nil {
			return existing, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return db.AutopilotRun{}, false, fmt.Errorf("lookup idempotent run: %w", err)
		}
		if quotaEnabled {
			existing, found, err := s.meteredRunForRequestKey(ctx, workspaceID, policy, idempotencyKey)
			if err != nil {
				return db.AutopilotRun{}, false, err
			}
			if found {
				s.recordAutopilotQuotaDecision(policy.action, source, "reused")
				return existing, true, nil
			}
		}
	}
	params.IdempotencyKey = key.IdempotencyKey
	run, err := s.Queries.CreateAutopilotRun(ctx, params)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_autopilot_run_idempotency_key" {
		// A concurrent request with the same key inserted first.
		existing, lookupErr := s.Queries.GetAutopilotRunByIdempotencyKey(ctx, key)
		if lookupErr != nil {
			return db.AutopilotRun{}, false, fmt.Errorf("load concurrent idempotent run: %w", lookupErr)
		}
		return existing, true, nil
	}
	if err != nil {
		return db.AutopilotRun{}, false, err
	}
	if quotaEnabled {
		s.recordAutopilotQuotaDecision(policy.action, source, "unmetered")
	}
	return run, false, nil
}

// meteredRunForRequestKey finds the run the metered path admitted for a request
// key in the current quota period. Like that path's own retry lookup, it ignores
// released reservations and reads without taking the period lock.
func (s *AutopilotService) meteredRunForRequestKey(
	ctx context.Context,
	workspaceID pgtype.UUID,
	policy autopilotQuotaPolicy,
	idempotencyKey string,
) (db.AutopilotRun, bool, error) {
	reservation, err := s.Queries.GetAutopilotQuotaReservationByKey(ctx, db.GetAutopilotQuotaReservationByKeyParams{
		WorkspaceID:    workspaceID,
		PeriodStart:    pgtype.Timestamptz{Time: policy.periodStart, Valid: true},
		PeriodEnd:      pgtype.Timestamptz{Time: policy.periodEnd, Valid: true},
		IdempotencyKey: idempotencyKey,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.AutopilotRun{}, false, nil
	}
	if err != nil {
		return db.AutopilotRun{}, false, fmt.Errorf("lookup metered request key: %w", err)
	}
	run, err := s.Queries.GetAutopilotRunByQuotaReservation(ctx, reservation.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		// An orphaned reservation has no run to reuse; the metered path releases it.
		return db.AutopilotRun{}, false, nil
	}
	if err != nil {
		return db.AutopilotRun{}, false, fmt.Errorf("load metered request run: %w", err)
	}
	return run, true, nil
}

// createAutopilotRunWithQuota reserves and links a run in one transaction.
// When policy is off, it intentionally uses the legacy direct INSERT so a
// self-hosted deployment never touches the quota tables.
func (s *AutopilotService) createAutopilotRunWithQuota(
	ctx context.Context,
	workspaceID pgtype.UUID,
	source, idempotencyKey string,
	params db.CreateAutopilotRunParams,
) (db.AutopilotRun, bool, error) {
	if !validAutopilotExecutionSource(source) {
		return db.AutopilotRun{}, false, fmt.Errorf("invalid autopilot execution source %q", source)
	}
	policy, enabled := s.quotaPolicy(ctx, workspaceID)
	if !enabled {
		run, err := s.Queries.CreateAutopilotRun(ctx, params)
		return run, false, err
	}
	run, reused, err := s.admitAutopilotRunWithQuota(ctx, policy, true, workspaceID, source, idempotencyKey, params)
	if !errors.Is(err, errAutopilotQuotaWouldReject) {
		return run, reused, err
	}
	// The run was about to be rejected on the cached policy. Decide once more
	// on Cloud's current one, so an add-on paid moments ago admits it.
	policy, enabled = s.refreshedQuotaPolicy(ctx, workspaceID)
	if !enabled {
		run, err := s.Queries.CreateAutopilotRun(ctx, params)
		return run, false, err
	}
	return s.admitAutopilotRunWithQuota(ctx, policy, false, workspaceID, source, idempotencyKey, params)
}

// admitAutopilotRunWithQuota is one admission attempt under policy. With
// refreshBeforeReject set, a rejection returns errAutopilotQuotaWouldReject
// instead, before anything is written.
func (s *AutopilotService) admitAutopilotRunWithQuota(
	ctx context.Context,
	policy autopilotQuotaPolicy,
	refreshBeforeReject bool,
	workspaceID pgtype.UUID,
	source, idempotencyKey string,
	params db.CreateAutopilotRunParams,
) (db.AutopilotRun, bool, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return db.AutopilotRun{}, false, fmt.Errorf("begin quota admission: %w", err)
	}
	defer tx.Rollback(ctx)
	qtx := s.Queries.WithTx(tx)
	periodArgs := db.EnsureAutopilotQuotaPeriodParams{
		WorkspaceID: workspaceID,
		PeriodStart: pgtype.Timestamptz{Time: policy.periodStart, Valid: true},
		PeriodEnd:   pgtype.Timestamptz{Time: policy.periodEnd, Valid: true},
	}
	period, err := qtx.EnsureAutopilotQuotaPeriod(ctx, periodArgs)
	if err != nil {
		return db.AutopilotRun{}, false, fmt.Errorf("lock quota period: %w", err)
	}

	if source == "manual" {
		// A member's unmetered run keeps its request key on the run, not on a
		// reservation. Reuse it so the same request is not admitted twice.
		run, err := qtx.GetAutopilotRunByIdempotencyKey(ctx, db.GetAutopilotRunByIdempotencyKeyParams{
			AutopilotID:    params.AutopilotID,
			IdempotencyKey: pgtype.Text{String: idempotencyKey, Valid: idempotencyKey != ""},
		})
		if err == nil {
			if err := tx.Commit(ctx); err != nil {
				return db.AutopilotRun{}, false, fmt.Errorf("commit idempotent unmetered reuse: %w", err)
			}
			s.recordAutopilotQuotaDecision(policy.action, source, "reused")
			return run, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return db.AutopilotRun{}, false, fmt.Errorf("lookup unmetered request key: %w", err)
		}
	}

	existing, err := qtx.GetAutopilotQuotaReservationByKey(ctx, db.GetAutopilotQuotaReservationByKeyParams{
		WorkspaceID:    workspaceID,
		PeriodStart:    periodArgs.PeriodStart,
		PeriodEnd:      periodArgs.PeriodEnd,
		IdempotencyKey: idempotencyKey,
	})
	if err == nil {
		run, runErr := qtx.GetAutopilotRunByQuotaReservation(ctx, existing.ID)
		if errors.Is(runErr, pgx.ErrNoRows) && existing.State == "reserved" {
			// The reservation/run insert normally commits atomically. Recover a
			// manually removed or otherwise orphaned reserved row so the stable
			// idempotency key does not wedge every retry for the whole period.
			if _, releaseErr := settleAutopilotQuota(ctx, qtx, existing.ID, false); releaseErr != nil {
				return db.AutopilotRun{}, false, fmt.Errorf("release orphaned idempotency reservation: %w", releaseErr)
			}
			period.ReservedCount--
			err = pgx.ErrNoRows // continue through the normal fresh-reservation path
		} else if runErr != nil {
			return db.AutopilotRun{}, false, fmt.Errorf("load idempotent quota run: %w", runErr)
		} else {
			if err := tx.Commit(ctx); err != nil {
				return db.AutopilotRun{}, false, fmt.Errorf("commit idempotent quota admission: %w", err)
			}
			s.recordAutopilotQuotaDecision(policy.action, source, "reused")
			return run, true, nil
		}
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return db.AutopilotRun{}, false, fmt.Errorf("lookup quota reservation: %w", err)
	}

	wouldBlock := period.UsedCount+period.ReservedCount >= policy.limit
	if wouldBlock && policy.action == entitlement.ActionEnforce && refreshBeforeReject {
		// Nothing was written yet; the deferred rollback releases the period
		// lock before the caller calls Cloud.
		return db.AutopilotRun{}, false, errAutopilotQuotaWouldReject
	}
	if wouldBlock && policy.action == entitlement.ActionEnforce {
		period, err = qtx.IncrementAutopilotQuotaBlocked(ctx, db.IncrementAutopilotQuotaBlockedParams{
			Source: source, WorkspaceID: workspaceID,
			PeriodStart: periodArgs.PeriodStart, PeriodEnd: periodArgs.PeriodEnd,
		})
		if err != nil {
			return db.AutopilotRun{}, false, fmt.Errorf("record blocked quota admission: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return db.AutopilotRun{}, false, fmt.Errorf("commit blocked quota admission: %w", err)
		}
		// Overage recording and Inbox delivery are presentation-only. They run
		// after the admission transaction commits so a failed write can never turn
		// the quota response into a 500 or roll back blocked counts.
		s.recordAutopilotQuotaExceeded(ctx, policy, workspaceID, period)
		s.deliverAutopilotQuotaRejectionNotice(ctx, policy, workspaceID, source, params)
		s.recordAutopilotQuotaDecision(policy.action, source, "blocked")
		return db.AutopilotRun{}, false, &AutopilotQuotaExceededError{
			Used: period.UsedCount, Reserved: period.ReservedCount,
			Limit: policy.limit, ResetAt: policy.resetAt,
		}
	}
	// Observe admits the run. The would-block is recorded per workspace after
	// commit; blocked_counts stay reserved for decisions that reject work.
	reservation, err := qtx.CreateAutopilotQuotaReservation(ctx, db.CreateAutopilotQuotaReservationParams{
		WorkspaceID: workspaceID, PeriodStart: periodArgs.PeriodStart, PeriodEnd: periodArgs.PeriodEnd,
		PolicyRevision: policy.policyRevision, SubscriptionVersion: policy.subscriptionVersion,
		Source: source, IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		return db.AutopilotRun{}, false, fmt.Errorf("create quota reservation: %w", err)
	}
	if _, err := qtx.IncrementAutopilotQuotaReserved(ctx, db.IncrementAutopilotQuotaReservedParams{
		WorkspaceID: periodArgs.WorkspaceID, PeriodStart: periodArgs.PeriodStart, PeriodEnd: periodArgs.PeriodEnd,
	}); err != nil {
		return db.AutopilotRun{}, false, fmt.Errorf("increment reserved quota: %w", err)
	}
	params.QuotaReservationID = reservation.ID
	run, err := qtx.CreateAutopilotRun(ctx, params)
	if err != nil {
		return db.AutopilotRun{}, false, fmt.Errorf("create quota-linked run: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return db.AutopilotRun{}, false, fmt.Errorf("commit quota admission: %w", err)
	}
	result := "admitted"
	if wouldBlock {
		result = "would_block"
		s.recordAutopilotQuotaExceeded(ctx, policy, workspaceID, period)
	} else {
		EntitlementOverages{Queries: s.Queries}.SyncLimit(
			ctx, workspaceID, entitlement.GateAutopilotRuns, policy.periodStart, policy.periodEnd, policy.limit,
		)
	}
	s.recordAutopilotQuotaDecision(policy.action, source, result)
	return run, false, nil
}

// recordAutopilotQuotaExceeded stores an over-limit attempt. period holds the
// counts seen before the attempt, so the attempt itself is the +1.
func (s *AutopilotService) recordAutopilotQuotaExceeded(
	ctx context.Context,
	policy autopilotQuotaPolicy,
	workspaceID pgtype.UUID,
	period db.AutopilotQuotaPeriod,
) {
	EntitlementOverages{Queries: s.Queries}.Record(ctx, LimitExceededAttempt{
		WorkspaceID:    workspaceID,
		Gate:           entitlement.GateAutopilotRuns,
		Action:         policy.action,
		PeriodStart:    policy.periodStart,
		PeriodEnd:      policy.periodEnd,
		Limit:          policy.limit,
		AttemptedUsage: period.UsedCount + period.ReservedCount + 1,
	})
}

func (s *AutopilotService) recordAutopilotQuotaDecision(action entitlement.Action, source, result string) {
	if s.QuotaMetrics != nil {
		s.QuotaMetrics.RecordAutopilotQuotaDecision(string(action), source, result)
	}
}

func settleAutopilotQuota(ctx context.Context, q *db.Queries, reservationID pgtype.UUID, consume bool) (bool, error) {
	if !reservationID.Valid {
		return false, nil
	}
	var err error
	if consume {
		_, err = q.ConsumeAutopilotQuotaReservation(ctx, reservationID)
	} else {
		_, err = q.ReleaseAutopilotQuotaReservation(ctx, reservationID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // terminal replay: reservation already finalized
	}
	return err == nil, err
}

// autopilotRunCompletion and autopilotRunFailure carry the terminal inputs
// that UpdateAutopilotRunTerminalWithQuota settles atomically with the run's
// quota reservation.
type autopilotRunCompletion struct {
	ID     pgtype.UUID
	Result []byte
}

type autopilotRunFailure struct {
	ID            pgtype.UUID
	FailureReason pgtype.Text
	ReasonCode    pgtype.Text
	// FreeRequestKey lets the same request be tried again if the run created
	// nothing. Only the dispatch ending its own run may set it.
	FreeRequestKey bool
}

func (s *AutopilotService) completeAutopilotRun(ctx context.Context, params autopilotRunCompletion) (db.AutopilotRun, error) {
	row, err := s.Queries.UpdateAutopilotRunTerminalWithQuota(ctx, db.UpdateAutopilotRunTerminalWithQuotaParams{
		TerminalStatus: "completed",
		Result:         params.Result,
		RunID:          params.ID,
		Consume:        true,
	})
	return autopilotRunFromTerminalRow(row), err
}

func (s *AutopilotService) failAutopilotRun(ctx context.Context, params autopilotRunFailure) (db.AutopilotRun, error) {
	row, err := s.Queries.UpdateAutopilotRunTerminalWithQuota(ctx, db.UpdateAutopilotRunTerminalWithQuotaParams{
		TerminalStatus: "failed",
		FailureReason:  params.FailureReason,
		ReasonCode:     params.ReasonCode,
		RunID:          params.ID,
		FreeRequestKey: params.FreeRequestKey,
	})
	return autopilotRunFromTerminalRow(row), err
}

// skipAutopilotRun records that dispatch refused its run, which it only does
// before creating anything, so the same request may be tried again.
func (s *AutopilotService) skipAutopilotRun(ctx context.Context, params db.UpdateAutopilotRunSkippedParams) (db.AutopilotRun, error) {
	row, err := s.Queries.UpdateAutopilotRunTerminalWithQuota(ctx, db.UpdateAutopilotRunTerminalWithQuotaParams{
		TerminalStatus: "skipped",
		FailureReason:  params.FailureReason,
		ReasonCode:     params.ReasonCode,
		RunID:          params.ID,
		FreeRequestKey: true,
	})
	return autopilotRunFromTerminalRow(row), err
}

func autopilotRunFromTerminalRow(row db.UpdateAutopilotRunTerminalWithQuotaRow) db.AutopilotRun {
	return db.AutopilotRun{
		ID: row.ID, AutopilotID: row.AutopilotID, TriggerID: row.TriggerID,
		Source: row.Source, Status: row.Status, IssueID: row.IssueID, TaskID: row.TaskID,
		TriggeredAt: row.TriggeredAt, CompletedAt: row.CompletedAt,
		FailureReason: row.FailureReason, TriggerPayload: row.TriggerPayload,
		Result: row.Result, CreatedAt: row.CreatedAt, SquadID: row.SquadID,
		PlannedAt: row.PlannedAt, WebhookDeliveryID: row.WebhookDeliveryID,
		QuotaReservationID: row.QuotaReservationID, ReasonCode: row.ReasonCode,
		IdempotencyKey: row.IdempotencyKey,
	}
}

func autopilotRunFromSettleRow(row db.SettleAutopilotRunFromTaskRow) db.AutopilotRun {
	return db.AutopilotRun{
		ID: row.ID, AutopilotID: row.AutopilotID, TriggerID: row.TriggerID,
		Source: row.Source, Status: row.Status, IssueID: row.IssueID, TaskID: row.TaskID,
		TriggeredAt: row.TriggeredAt, CompletedAt: row.CompletedAt,
		FailureReason: row.FailureReason, TriggerPayload: row.TriggerPayload,
		Result: row.Result, CreatedAt: row.CreatedAt, SquadID: row.SquadID,
		PlannedAt: row.PlannedAt, WebhookDeliveryID: row.WebhookDeliveryID,
		QuotaReservationID: row.QuotaReservationID, ReasonCode: row.ReasonCode,
		IdempotencyKey: row.IdempotencyKey,
	}
}

func (s *AutopilotService) recoverPartialAutopilotRun(ctx context.Context, run db.AutopilotRun) (bool, error) {
	rows, err := s.Queries.RecoverPartialAutopilotRun(ctx, run.ID)
	return rows > 0, err
}

// FailAutopilotRunsByIssue keeps create_issue consumption immutable while
// releasing any still-reserved run_only slots before deletion clears issue_id.
func (s *AutopilotService) FailAutopilotRunsByIssue(ctx context.Context, issueID pgtype.UUID) error {
	_, err := s.Queries.FailAutopilotRunsByIssue(ctx, issueID)
	return err
}

func (s *AutopilotService) AutopilotQuotaUsage(ctx context.Context, workspaceID pgtype.UUID) (AutopilotQuotaUsage, error) {
	policy, enabled := s.quotaPolicy(ctx, workspaceID)
	if !enabled {
		return AutopilotQuotaUsage{Enabled: false}, nil
	}
	period, err := s.Queries.GetAutopilotQuotaPeriod(ctx, db.GetAutopilotQuotaPeriodParams{
		WorkspaceID: workspaceID,
		PeriodStart: pgtype.Timestamptz{Time: policy.periodStart, Valid: true},
		PeriodEnd:   pgtype.Timestamptz{Time: policy.periodEnd, Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		period.UsedCount = 0
		period.ReservedCount = 0
	} else if err != nil {
		return AutopilotQuotaUsage{}, fmt.Errorf("load autopilot quota usage: %w", err)
	}
	blockedCounts := make(map[string]int64)
	if len(period.BlockedCounts) > 0 {
		if err := json.Unmarshal(period.BlockedCounts, &blockedCounts); err != nil {
			return AutopilotQuotaUsage{}, fmt.Errorf("decode autopilot quota blocked counts: %w", err)
		}
		if blockedCounts == nil {
			blockedCounts = make(map[string]int64)
		}
	}
	total := period.UsedCount + period.ReservedCount
	var reached *bool
	if policy.action == entitlement.ActionEnforce {
		value := total >= policy.limit
		reached = &value
	}
	return AutopilotQuotaUsage{
		Enabled: true, Action: string(policy.action),
		Used: &period.UsedCount, Reserved: &period.ReservedCount, Total: &total,
		Limit: &policy.limit, Reached: reached,
		PeriodStart: &policy.periodStart, PeriodEnd: &policy.periodEnd, ResetAt: &policy.resetAt,
		BlockedCounts: blockedCounts,
	}, nil
}

func (s *AutopilotService) QuotaEnabled() bool { return s.Entitlements != nil }

// ReconcileAutopilotQuotaReservations repairs crash windows left after a
// reservation/run transaction but before the downstream side effect or normal
// finalizer. The reservation transition remains CAS-based, so replicas may run
// this concurrently without double-adjusting counters.
func (s *AutopilotService) ReconcileAutopilotQuotaReservations(
	ctx context.Context,
	terminalCreatedBefore time.Time,
	partialCreatedBefore time.Time,
	limit int32,
) (int, error) {
	if !s.QuotaEnabled() || limit <= 0 {
		return 0, nil
	}
	reservations, err := s.Queries.ListRecoverableAutopilotQuotaReservations(ctx, db.ListRecoverableAutopilotQuotaReservationsParams{
		TerminalCreatedBefore: pgtype.Timestamptz{Time: terminalCreatedBefore.UTC(), Valid: true},
		PartialCreatedBefore:  pgtype.Timestamptz{Time: partialCreatedBefore.UTC(), Valid: true},
		RowLimit:              limit,
	})
	if err != nil {
		return 0, fmt.Errorf("list recoverable quota reservations: %w", err)
	}
	settled := 0
	for _, reservation := range reservations {
		run, runErr := s.Queries.GetAutopilotRunByQuotaReservation(ctx, reservation.ID)
		switch {
		case errors.Is(runErr, pgx.ErrNoRows):
			changed, err := settleAutopilotQuota(ctx, s.Queries, reservation.ID, false)
			if err != nil {
				return settled, fmt.Errorf("release orphan quota reservation: %w", err)
			}
			if !changed {
				continue
			}
		case runErr != nil:
			return settled, fmt.Errorf("load quota-linked run: %w", runErr)
		case run.Status == "completed":
			changed, err := settleAutopilotQuota(ctx, s.Queries, reservation.ID, true)
			if err != nil {
				return settled, fmt.Errorf("consume completed quota reservation: %w", err)
			}
			if !changed {
				continue
			}
		case run.Status == "failed" || run.Status == "skipped":
			changed, err := settleAutopilotQuota(ctx, s.Queries, reservation.ID, false)
			if err != nil {
				return settled, fmt.Errorf("release terminal quota reservation: %w", err)
			}
			if !changed {
				continue
			}
		case !run.IssueID.Valid && run.Status != "completed" && run.Status != "failed" && run.Status != "skipped":
			changed, hasTask, err := s.reconcileRunFromTerminalTask(ctx, run, reservation, terminalCreatedBefore)
			if err != nil {
				return settled, fmt.Errorf("reconcile run from terminal task: %w", err)
			}
			if hasTask {
				if !changed {
					continue
				}
				break
			}
			if (run.Source == "manual" || run.Source == "api") &&
				!run.TaskID.Valid &&
				(run.Status == "pending" || run.Status == "issue_created" || run.Status == "running") &&
				reservation.CreatedAt.Valid && reservation.CreatedAt.Time.Before(partialCreatedBefore) {
				changed, err := s.recoverPartialAutopilotRun(ctx, run)
				if err != nil {
					return settled, fmt.Errorf("recover abandoned quota run: %w", err)
				}
				if !changed {
					continue
				}
				break
			}
			// Schedule and webhook retries own their partial-state recovery. The
			// query excludes them so this branch is only a defensive guard.
			continue
		default:
			// create_issue runs with an active issue or other states outside
			// recovery scope.
			continue
		}
		settled++
	}
	return settled, nil
}

// reconcileRunFromTerminalTask settles a non-terminal task-backed run
// (run_only / chat_turn) whose linked task already reached a terminal state
// past terminalCreatedBefore. Returns (settled, hasTask, err): hasTask=true
// tells the caller not to fall through to partial-dispatch recovery even when
// the task is still active or within the grace window.
func (s *AutopilotService) reconcileRunFromTerminalTask(
	ctx context.Context,
	run db.AutopilotRun,
	reservation db.AutopilotQuotaReservation,
	terminalCreatedBefore time.Time,
) (bool, bool, error) {
	task, err := s.Queries.GetLatestAutopilotTaskByRun(ctx, run.ID)
	if errors.Is(err, pgx.ErrNoRows) && run.TaskID.Valid {
		task, err = s.Queries.GetAgentTask(ctx, run.TaskID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("load linked task for run: %w", err)
	}
	if task.Status != "completed" && task.Status != "failed" && task.Status != "cancelled" {
		return false, true, nil
	}
	completedAt := reservation.CreatedAt.Time
	if task.CompletedAt.Valid {
		completedAt = task.CompletedAt.Time
	}
	if !completedAt.Before(terminalCreatedBefore) {
		return false, true, nil
	}

	row, err := s.Queries.SettleAutopilotRunFromTask(ctx, db.SettleAutopilotRunFromTaskParams{
		RunID:  run.ID,
		TaskID: task.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, true, nil
	}
	if err != nil {
		return false, true, fmt.Errorf("settle run from terminal task: %w", err)
	}

	updatedRun := autopilotRunFromSettleRow(row)
	if ap, apErr := s.Queries.GetAutopilot(ctx, updatedRun.AutopilotID); apErr == nil {
		if updatedRun.Status == "completed" {
			s.captureAutopilotRunCompleted(ap, updatedRun)
		} else {
			reason := updatedRun.FailureReason.String
			if reason == "" {
				reason = taskFailureReasonForAutopilotRun(task)
			}
			s.captureAutopilotRunFailed(ap, updatedRun, updatedRun.Source, reason)
		}
		s.publishRunDone(util.UUIDToString(ap.WorkspaceID), updatedRun, updatedRun.Status)
	}
	return true, true, nil
}
