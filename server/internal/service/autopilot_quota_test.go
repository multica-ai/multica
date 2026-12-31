package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/entitlement/entitlementtest"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type autopilotQuotaFixture struct {
	pool          *pgxpool.Pool
	queries       *db.Queries
	service       *AutopilotService
	stub          *entitlementtest.Stub
	workspace     uuid.UUID
	workspaceID   pgtype.UUID
	autopilotID   pgtype.UUID
	agentID       pgtype.UUID
	publisherID   pgtype.UUID
	issueID       pgtype.UUID
	periodStart   time.Time
	periodEnd     time.Time
	resetAt       time.Time
	policyLimit   int
	createRunArgs db.CreateAutopilotRunParams
}

type autopilotQuotaMetricsRecorder struct {
	mu        sync.Mutex
	decisions map[string]int
}

func (m *autopilotQuotaMetricsRecorder) RecordAutopilotQuotaDecision(action, source, result string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.decisions == nil {
		m.decisions = make(map[string]int)
	}
	m.decisions[action+"\x00"+source+"\x00"+result]++
}

func (m *autopilotQuotaMetricsRecorder) count(action, source, result string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.decisions[action+"\x00"+source+"\x00"+result]
}

func newAutopilotQuotaFixture(t *testing.T, action entitlement.Action, limit int) *autopilotQuotaFixture {
	t.Helper()
	pool := newResolveOriginatorPool(t)
	q := db.New(pool)
	workspaceIDString, publisherID, agentID, issueIDString := seedAttributionFixture(t, pool)
	autopilotIDString, _ := seedRunOnlyAutopilot(t, pool, workspaceIDString, agentID, publisherID)
	workspaceID := util.MustParseUUID(workspaceIDString)
	workspace := uuid.UUID(workspaceID.Bytes)
	periodStart := time.Now().UTC().Truncate(time.Second)
	periodEnd := periodStart.Add(37 * time.Hour)
	stub := entitlementtest.New()
	fixture := &autopilotQuotaFixture{
		pool: pool, queries: q, stub: stub, workspace: workspace,
		workspaceID: workspaceID, autopilotID: util.MustParseUUID(autopilotIDString),
		agentID: util.MustParseUUID(agentID), publisherID: util.MustParseUUID(publisherID),
		issueID:     util.MustParseUUID(issueIDString),
		periodStart: periodStart, periodEnd: periodEnd, resetAt: periodEnd,
		policyLimit: limit,
		createRunArgs: db.CreateAutopilotRunParams{
			AutopilotID: util.MustParseUUID(autopilotIDString), Source: "api", Status: "running",
		},
	}
	fixture.service = &AutopilotService{
		Queries: q, TxStarter: pool, Bus: events.New(), Entitlements: stub,
	}
	fixture.setPolicy(action, periodStart, periodEnd, limit)
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM autopilot_quota_reservation WHERE workspace_id = $1`, workspaceID)
		pool.Exec(context.Background(), `DELETE FROM autopilot_quota_period WHERE workspace_id = $1`, workspaceID)
		pool.Exec(context.Background(), `DELETE FROM entitlement_limit_overage WHERE workspace_id = $1`, workspaceID)
	})
	return fixture
}

func (f *autopilotQuotaFixture) setPolicy(action entitlement.Action, start, end time.Time, limit int) {
	f.stub.Set(f.workspace, entitlement.GateAutopilotRuns, entitlement.Decision{
		Gate: entitlement.Gate{
			Action: action, Limit: &limit,
			PeriodStart: &start, PeriodEnd: &end, ResetAt: &end,
		},
		PolicyRevision: 7, SubscriptionVersion: 11,
	})
}

func (f *autopilotQuotaFixture) setNotificationPolicy(limit int) {
	f.stub.Set(f.workspace, entitlement.GateAutopilotRuns, entitlement.Decision{
		Gate: entitlement.Gate{
			Action: entitlement.ActionEnforce, Limit: &limit,
			PeriodStart: &f.periodStart, PeriodEnd: &f.periodEnd, ResetAt: &f.resetAt,
			Notifications: &entitlement.NotificationPolicy{
				OnRejection: entitlement.NotificationFirstRejectionPerPeriod,
			},
		},
		PolicyRevision: 8, SubscriptionVersion: 11,
	})
}

func addAutopilotQuotaMember(t *testing.T, f *autopilotQuotaFixture, role string) pgtype.UUID {
	t.Helper()
	ctx := context.Background()
	var userID pgtype.UUID
	email := fmt.Sprintf("quota-notice-%s-%d@multica.test", role, time.Now().UnixNano())
	if err := f.pool.QueryRow(ctx, `INSERT INTO "user" (name, email) VALUES ('Quota Notice Member', $1) RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert quota notice user: %v", err)
	}
	if _, err := f.pool.Exec(ctx, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, $3)`, f.workspaceID, userID, role); err != nil {
		t.Fatalf("insert quota notice member: %v", err)
	}
	t.Cleanup(func() {
		f.pool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, f.workspaceID, userID)
		f.pool.Exec(context.Background(), testutil.DeleteUserByID, userID)
	})
	return userID
}

func TestAutopilotQuotaDisabledDoesNotReadQuotaTables(t *testing.T) {
	ctx := context.Background()
	workspace := uuid.New()
	workspaceID := pgtype.UUID{Bytes: workspace, Valid: true}

	t.Run("off", func(t *testing.T) {
		stub := entitlementtest.New()
		stub.Set(workspace, entitlement.GateAutopilotRuns, entitlement.Decision{
			Gate: entitlement.Gate{Action: entitlement.ActionOff},
		})
		svc := &AutopilotService{Entitlements: stub} // Queries intentionally nil
		usage, err := svc.AutopilotQuotaUsage(ctx, workspaceID)
		if err != nil || usage.Enabled {
			t.Fatalf("off usage = %+v, %v; want disabled", usage, err)
		}
	})

	t.Run("malformed", func(t *testing.T) {
		stub := entitlementtest.New()
		limit := 2
		stub.Set(workspace, entitlement.GateAutopilotRuns, entitlement.Decision{
			Gate: entitlement.Gate{Action: entitlement.ActionEnforce, Limit: &limit},
		})
		svc := &AutopilotService{Entitlements: stub} // missing interval; Queries intentionally nil
		usage, err := svc.AutopilotQuotaUsage(ctx, workspaceID)
		if err != nil || usage.Enabled {
			t.Fatalf("malformed usage = %+v, %v; want fail-open disabled", usage, err)
		}
	})
}

func TestAutopilotQuotaRejectsUnknownExecutionSource(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 1)
	_, _, err := fixture.service.createAutopilotRunWithQuota(
		context.Background(), fixture.workspaceID, "manul", "invalid-source", fixture.createRunArgs,
	)
	if err == nil || !strings.Contains(err.Error(), "invalid autopilot execution source") {
		t.Fatalf("unknown source error = %v, want application validation", err)
	}
}

func TestAutopilotQuotaUnmeteredRunIgnoresFullQuota(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 0)
	metrics := &autopilotQuotaMetricsRecorder{}
	fixture.service.QuotaMetrics = metrics
	ctx := context.Background()
	params := fixture.createRunArgs
	params.Source = "manual"

	run, reused, err := fixture.service.createUnmeteredAutopilotRun(ctx, fixture.workspaceID, "manual", "member-run-now", params)
	if err != nil || reused {
		t.Fatalf("unmetered admission = reused %v, %v; want a fresh run", reused, err)
	}
	if run.QuotaReservationID.Valid {
		t.Fatal("unmetered run reserved quota")
	}
	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || *usage.Used != 0 || *usage.Reserved != 0 || len(usage.BlockedCounts) != 0 {
		t.Fatalf("usage after unmetered run = %+v, %v; want nothing counted or blocked", usage, err)
	}
	if got := metrics.count("enforce", "manual", "unmetered"); got != 1 {
		t.Fatalf("unmetered decisions = %d, want 1", got)
	}

	// A retried request reuses its run; a new request gets a new one.
	again, reused, err := fixture.service.createUnmeteredAutopilotRun(ctx, fixture.workspaceID, "manual", "member-run-now", params)
	if err != nil || !reused || again.ID != run.ID {
		t.Fatalf("retried unmetered admission = %s reused %v, %v; want %s reused", util.UUIDToString(again.ID), reused, err, util.UUIDToString(run.ID))
	}
	other, reused, err := fixture.service.createUnmeteredAutopilotRun(ctx, fixture.workspaceID, "manual", "member-run-now-2", params)
	if err != nil || reused || other.ID == run.ID {
		t.Fatalf("second unmetered admission = %s reused %v, %v; want a new run", util.UUIDToString(other.ID), reused, err)
	}

	// The same source stays metered when it is not a member's own press.
	if _, _, err := fixture.service.createAutopilotRunWithQuota(ctx, fixture.workspaceID, "manual", "agent-run-now", params); !errors.As(err, new(*AutopilotQuotaExceededError)) {
		t.Fatalf("metered manual admission error = %v, want quota exceeded", err)
	}

	if _, _, err := fixture.service.createUnmeteredAutopilotRun(ctx, fixture.workspaceID, "manul", "invalid-source", params); err == nil ||
		!strings.Contains(err.Error(), "invalid autopilot execution source") {
		t.Fatalf("unknown source error = %v, want application validation", err)
	}
}

func TestAutopilotQuotaUnmeteredConcurrentRetriesShareOneRun(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 0)
	ctx := context.Background()
	params := fixture.createRunArgs
	params.Source = "manual"

	const attempts = 8
	ids := make([]pgtype.UUID, attempts)
	errs := make([]error, attempts)
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run, _, err := fixture.service.createUnmeteredAutopilotRun(ctx, fixture.workspaceID, "manual", "concurrent-run-now", params)
			ids[i], errs[i] = run.ID, err
		}()
	}
	wg.Wait()
	for i := range attempts {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("attempt %d = %s, %v; want every attempt to share %s", i, util.UUIDToString(ids[i]), errs[i], util.UUIDToString(ids[0]))
		}
	}
}

// A request can be tried again only when its own dispatch refused or failed it
// before it created anything. What becomes of a run afterwards, such as losing
// its issue and tasks to a deletion, never frees its key.
func TestUnmeteredRunKeyIsFreedOnlyWhenItsRunStartedNothing(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 0)
	ctx := context.Background()
	params := fixture.createRunArgs
	params.Source = "manual"
	press := func(key string) (db.AutopilotRun, bool) {
		t.Helper()
		run, reused, err := fixture.service.createUnmeteredAutopilotRun(ctx, fixture.workspaceID, "manual", key, params)
		if err != nil {
			t.Fatalf("press %s: %v", key, err)
		}
		return run, reused
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := fixture.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	task := func(run db.AutopilotRun) pgtype.UUID {
		t.Helper()
		agent, err := fixture.queries.GetAgent(ctx, fixture.agentID)
		if err != nil {
			t.Fatalf("load agent: %v", err)
		}
		created, err := fixture.queries.CreateAutopilotTask(ctx, db.CreateAutopilotTaskParams{
			AgentID: fixture.agentID, RuntimeID: agent.RuntimeID, AutopilotRunID: run.ID,
			OriginatorUserID: fixture.publisherID, AccountableUserID: fixture.publisherID,
			OriginatorSource:     pgtype.Text{String: "direct_human", Valid: true},
			TriggerEvidenceKind:  pgtype.Text{String: "autopilot_run", Valid: true},
			TriggerEvidenceRefID: run.ID,
		})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		return created.ID
	}
	refuse := func(run db.AutopilotRun) {
		t.Helper()
		if _, err := fixture.service.skipAutopilotRun(ctx, db.UpdateAutopilotRunSkippedParams{
			ID: run.ID, FailureReason: pgtype.Text{String: "refused", Valid: true},
		}); err != nil {
			t.Fatalf("refuse run: %v", err)
		}
	}
	failDispatch := func(run db.AutopilotRun) { fixture.service.failRun(ctx, &run, "dispatch failed") }
	const (
		link       = `UPDATE autopilot_run SET issue_id = $2 WHERE id = $1`
		unlink     = `UPDATE autopilot_run SET issue_id = NULL, task_id = NULL WHERE id = $1`
		deleteTask = `DELETE FROM agent_task_queue WHERE id = $1`
	)

	for _, tc := range []struct {
		name  string
		after func(run db.AutopilotRun)
		freed bool
	}{
		{"still starting", func(db.AutopilotRun) {}, false},
		{"refused", refuse, true},
		{"failed before it started", failDispatch, true},
		{"issue deleted", func(run db.AutopilotRun) {
			exec(link, run.ID, fixture.issueID)
			if err := fixture.service.FailAutopilotRunsByIssue(ctx, fixture.issueID); err != nil {
				t.Fatalf("fail runs of the issue: %v", err)
			}
			exec(unlink, run.ID)
		}, false},
		{"dispatch failed after creating an issue, since deleted", func(run db.AutopilotRun) {
			exec(link, run.ID, fixture.issueID)
			failDispatch(run)
			exec(unlink, run.ID)
		}, false},
		{"dispatch failed after creating an issue already deleted", func(run db.AutopilotRun) {
			run.IssueID = fixture.issueID
			failDispatch(run)
		}, false},
		{"dispatch failed with an unlinked task, since deleted", func(run db.AutopilotRun) {
			id := task(run)
			failDispatch(run)
			exec(deleteTask, id)
		}, false},
		{"task failed, since deleted", func(run db.AutopilotRun) {
			id := task(run)
			if _, err := fixture.service.failAutopilotRun(ctx, autopilotRunFailure{ID: run.ID}); err != nil {
				t.Fatalf("fail run: %v", err)
			}
			exec(deleteTask, id)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, _ := press(tc.name)
			tc.after(first)
			again, reused := press(tc.name)
			if freed := !reused && again.ID != first.ID; freed != tc.freed {
				t.Fatalf("second press = %s reused %v after %s; want freed %v",
					util.UUIDToString(again.ID), reused, util.UUIDToString(first.ID), tc.freed)
			}
		})
	}

	t.Run("another manual run failing changes nothing", func(t *testing.T) {
		caughtUp, _ := press("missed-run")
		other, _ := press("someone else's run now")
		failDispatch(other)
		if again, reused := press("missed-run"); !reused || again.ID != caughtUp.ID {
			t.Fatalf("catch-up = %s reused %v, want %s", util.UUIDToString(again.ID), reused, util.UUIDToString(caughtUp.ID))
		}
	})

	t.Run("concurrent retries share the new run", func(t *testing.T) {
		refused, _ := press("refused-then-raced")
		refuse(refused)
		const attempts = 8
		ids := make([]pgtype.UUID, attempts)
		errs := make([]error, attempts)
		var wg sync.WaitGroup
		for i := range attempts {
			wg.Go(func() {
				run, _, err := fixture.service.createUnmeteredAutopilotRun(ctx, fixture.workspaceID, "manual", "refused-then-raced", params)
				ids[i], errs[i] = run.ID, err
			})
		}
		wg.Wait()
		for i := range attempts {
			if errs[i] != nil || ids[i] != ids[0] || ids[i] == refused.ID {
				t.Fatalf("attempt %d = %s, %v; want one new run for all", i, util.UUIDToString(ids[i]), errs[i])
			}
		}
	})
}

func TestAutopilotQuotaEnforcesBoundaryAndFinalizesIdempotently(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	workspaceIDString, publisherID, agentID, _ := seedAttributionFixture(t, pool)
	autopilotIDString, _ := seedRunOnlyAutopilot(t, pool, workspaceIDString, agentID, publisherID)
	workspaceID := util.MustParseUUID(workspaceIDString)
	autopilotID := util.MustParseUUID(autopilotIDString)
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM autopilot_quota_reservation WHERE workspace_id = $1`, workspaceID)
		pool.Exec(context.Background(), `DELETE FROM autopilot_quota_period WHERE workspace_id = $1`, workspaceID)
	})

	periodStart := time.Now().UTC().Truncate(time.Second)
	periodEnd := periodStart.Add(37 * time.Hour) // opaque Cloud interval, deliberately not a calendar month
	resetAt := periodEnd
	limit := 2
	stub := entitlementtest.New()
	stub.Set(uuid.UUID(workspaceID.Bytes), entitlement.GateAutopilotRuns, entitlement.Decision{
		Gate: entitlement.Gate{
			Action: entitlement.ActionEnforce, Limit: &limit,
			PeriodStart: &periodStart, PeriodEnd: &periodEnd, ResetAt: &resetAt,
		},
		PolicyRevision: 7, SubscriptionVersion: 11,
	})
	svc := &AutopilotService{Queries: q, TxStarter: pool, Bus: events.New(), Entitlements: stub}
	params := db.CreateAutopilotRunParams{
		AutopilotID: autopilotID, Source: "api", Status: "running",
	}

	runs := make([]db.AutopilotRun, 0, limit)
	for i, key := range []string{"boundary-1", "boundary-2"} {
		run, _, err := svc.createAutopilotRunWithQuota(ctx, workspaceID, "api", key, params)
		if err != nil {
			t.Fatalf("admission %d: %v", i+1, err)
		}
		runs = append(runs, run)
	}
	reused, wasReused, err := svc.createAutopilotRunWithQuota(ctx, workspaceID, "api", "boundary-1", params)
	if err != nil || !wasReused || reused.ID.Bytes != runs[0].ID.Bytes {
		t.Fatalf("idempotent reuse = %s, %v; want %s", util.UUIDToString(reused.ID), err, util.UUIDToString(runs[0].ID))
	}
	_, _, err = svc.createAutopilotRunWithQuota(ctx, workspaceID, "api", "boundary-3", params)
	var quotaErr *AutopilotQuotaExceededError
	if !errors.As(err, &quotaErr) {
		t.Fatalf("N+1 admission error = %v, want quota exceeded", err)
	}

	usage, err := svc.AutopilotQuotaUsage(ctx, workspaceID)
	if err != nil || usage.Used == nil || usage.Reserved == nil || *usage.Used != 0 || *usage.Reserved != int64(limit) {
		t.Fatalf("reserved usage = %+v, %v", usage, err)
	}
	if got := usage.BlockedCounts["api"]; got != 1 {
		t.Fatalf("blocked API count = %d, want 1", got)
	}
	if _, err := settleAutopilotQuota(ctx, q, runs[0].QuotaReservationID, true); err != nil {
		t.Fatalf("consume: %v", err)
	}
	if _, err := settleAutopilotQuota(ctx, q, runs[0].QuotaReservationID, true); err != nil {
		t.Fatalf("duplicate consume: %v", err)
	}
	if _, err := settleAutopilotQuota(ctx, q, runs[1].QuotaReservationID, false); err != nil {
		t.Fatalf("release: %v", err)
	}
	// Consumed usage is monotonic: later issue cancellation/deletion cannot
	// turn a successfully created issue back into quota.
	if _, err := settleAutopilotQuota(ctx, q, runs[0].QuotaReservationID, false); err != nil {
		t.Fatalf("release consumed reservation: %v", err)
	}
	usage, err = svc.AutopilotQuotaUsage(ctx, workspaceID)
	if err != nil || *usage.Used != 1 || *usage.Reserved != 0 {
		t.Fatalf("final usage = %+v, %v; want one immutable consumed unit", usage, err)
	}
}

func TestAutopilotQuotaFirstRejectionNotifiesBillingManagersOncePerWorkspacePeriod(t *testing.T) {
	const attempts = 10
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 2)
	fixture.setNotificationPolicy(2)
	adminID := addAutopilotQuotaMember(t, fixture, "admin")
	ordinaryMemberID := addAutopilotQuotaMember(t, fixture, "member")
	ctx := context.Background()

	for i := 1; i <= 2; i++ {
		if _, _, err := fixture.service.createAutopilotRunWithQuota(
			ctx, fixture.workspaceID, "api", fmt.Sprintf("fill-quota-%d", i), fixture.createRunArgs,
		); err != nil {
			t.Fatalf("fill quota %d: %v", i, err)
		}
	}

	start := make(chan struct{})
	errs := make(chan error, attempts)
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			params := fixture.createRunArgs
			params.Source = "schedule"
			_, _, err := fixture.service.createAutopilotRunWithQuota(
				ctx, fixture.workspaceID, "schedule", fmt.Sprintf("rejection-%d", i), params,
			)
			var quotaErr *AutopilotQuotaExceededError
			if !errors.As(err, &quotaErr) {
				errs <- fmt.Errorf("rejection %d = %v, want quota error", i, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	// A different autopilot rejected later in the same billing period must not
	// select a second set of recipients or create duplicate notices.
	secondAutopilotID, _ := seedRunOnlyAutopilot(
		t,
		fixture.pool,
		util.UUIDToString(fixture.workspaceID),
		util.UUIDToString(fixture.agentID),
		util.UUIDToString(ordinaryMemberID),
	)
	secondParams := fixture.createRunArgs
	secondParams.AutopilotID = util.MustParseUUID(secondAutopilotID)
	secondParams.Source = "schedule"
	_, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "schedule", "second-autopilot-rejection", secondParams,
	)
	var quotaErr *AutopilotQuotaExceededError
	if !errors.As(err, &quotaErr) {
		t.Fatalf("second autopilot rejection = %v, want quota error", err)
	}

	rows, err := fixture.pool.Query(ctx, `
		SELECT recipient_id FROM inbox_item
		WHERE workspace_id = $1 AND type = 'autopilot_quota_exceeded'`, fixture.workspaceID)
	if err != nil {
		t.Fatalf("list quota rejection recipients: %v", err)
	}
	defer rows.Close()
	recipients := make(map[string]int)
	for rows.Next() {
		var recipientID pgtype.UUID
		if err := rows.Scan(&recipientID); err != nil {
			t.Fatalf("scan quota rejection recipient: %v", err)
		}
		recipients[util.UUIDToString(recipientID)]++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate quota rejection recipients: %v", err)
	}
	wantRecipients := []pgtype.UUID{fixture.publisherID, adminID}
	if len(recipients) != len(wantRecipients) {
		t.Fatalf("quota rejection recipients = %v, want owner and admin", recipients)
	}
	for _, recipientID := range wantRecipients {
		if got := recipients[util.UUIDToString(recipientID)]; got != 1 {
			t.Fatalf("quota rejection recipient %s notices = %d, want one", util.UUIDToString(recipientID), got)
		}
	}
	if got := recipients[util.UUIDToString(ordinaryMemberID)]; got != 0 {
		t.Fatalf("ordinary member received %d quota rejection notices, want none", got)
	}

	period, err := fixture.queries.GetAutopilotQuotaPeriod(ctx, db.GetAutopilotQuotaPeriodParams{
		WorkspaceID: fixture.workspaceID,
		PeriodStart: pgtype.Timestamptz{Time: fixture.periodStart, Valid: true},
		PeriodEnd:   pgtype.Timestamptz{Time: fixture.periodEnd, Valid: true},
	})
	if err != nil {
		t.Fatalf("load quota period: %v", err)
	}
	if !period.RejectionNotifiedAt.Valid {
		t.Fatal("first rejection notification marker was not persisted")
	}

	var title, noticeKey, severity, body string
	var hasThresholdPercent bool
	if err := fixture.pool.QueryRow(ctx, `
		SELECT details->>'autopilot_title', details->>'notice_key',
		       details ? 'threshold_percent', severity, body
		FROM inbox_item
		WHERE workspace_id = $1 AND type = 'autopilot_quota_exceeded'
		LIMIT 1`, fixture.workspaceID,
	).Scan(&title, &noticeKey, &hasThresholdPercent, &severity, &body); err != nil {
		t.Fatalf("load first rejection details: %v", err)
	}
	if title == "" || noticeKey != autopilotQuotaFirstRejectionNoticeKey || hasThresholdPercent {
		t.Fatalf("first rejection details = title %q, key %q, threshold field %v", title, noticeKey, hasThresholdPercent)
	}
	if severity != "attention" {
		t.Fatalf("quota rejection severity = %q, want attention", severity)
	}
	if strings.Contains(body, title) {
		t.Fatalf("workspace-level quota rejection body names one autopilot: %q", body)
	}
	if strings.Contains(body, fixture.resetAt.UTC().Format(time.RFC3339)) ||
		!strings.Contains(body, fixture.resetAt.UTC().Format("January 2, 2006 at 15:04 UTC")) {
		t.Fatalf("quota rejection body reset time is not human-readable: %q", body)
	}

	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil {
		t.Fatalf("quota usage: %v", err)
	}
	if got := usage.BlockedCounts["schedule"]; got != attempts+1 {
		t.Fatalf("blocked schedule count = %d, want %d", got, attempts+1)
	}
}

func TestAutopilotQuotaInboxFailurePreservesQuotaRejection(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 1)
	fixture.setNotificationPolicy(1)
	adminID := addAutopilotQuotaMember(t, fixture, "admin")
	ctx := context.Background()
	if _, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "api", "inbox-failure-fill", fixture.createRunArgs,
	); err != nil {
		t.Fatalf("fill quota: %v", err)
	}

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	functionName := pgx.Identifier{"test_fail_quota_notice_" + suffix}.Sanitize()
	triggerName := pgx.Identifier{"test_fail_quota_notice_trigger_" + suffix}.Sanitize()
	if err := testutil.ExecDDL(ctx, fixture.pool, fmt.Sprintf(`
		CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.workspace_id = '%s'::uuid
				AND NEW.type = 'autopilot_quota_exceeded'
				AND NEW.recipient_id = '%s'::uuid THEN
				RAISE EXCEPTION 'injected quota notice failure';
			END IF;
			RETURN NEW;
		END;
		$$;
		CREATE TRIGGER %s BEFORE INSERT ON inbox_item
		FOR EACH ROW EXECUTE FUNCTION %s();`,
		functionName, fixture.workspace.String(), util.UUIDToString(adminID), triggerName, functionName)); err != nil {
		t.Fatalf("install inbox failure trigger: %v", err)
	}
	t.Cleanup(func() {
		if err := testutil.ExecDDL(context.Background(), fixture.pool, fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON inbox_item", triggerName)); err != nil {
			t.Errorf("drop inbox failure trigger: %v", err)
		}
		fixture.pool.Exec(context.Background(), fmt.Sprintf("DROP FUNCTION IF EXISTS %s()", functionName))
	})

	params := fixture.createRunArgs
	params.Source = "schedule"
	_, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "schedule", "inbox-failure-rejection", params,
	)
	var quotaErr *AutopilotQuotaExceededError
	if !errors.As(err, &quotaErr) {
		t.Fatalf("rejection error = %v, want quota exceeded despite inbox failure", err)
	}
	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil {
		t.Fatalf("quota usage: %v", err)
	}
	if got := usage.BlockedCounts["schedule"]; got != 1 {
		t.Fatalf("blocked schedule count = %d, want committed count 1", got)
	}
	period, err := fixture.queries.GetAutopilotQuotaPeriod(ctx, db.GetAutopilotQuotaPeriodParams{
		WorkspaceID: fixture.workspaceID,
		PeriodStart: pgtype.Timestamptz{Time: fixture.periodStart, Valid: true},
		PeriodEnd:   pgtype.Timestamptz{Time: fixture.periodEnd, Valid: true},
	})
	if err != nil {
		t.Fatalf("load quota period after notice failure: %v", err)
	}
	if period.RejectionNotifiedAt.Valid {
		t.Fatal("failed Inbox transaction must not persist the notification marker")
	}
	var failedTransactionNotices int
	if err := fixture.pool.QueryRow(ctx, `
		SELECT count(*) FROM inbox_item
		WHERE workspace_id = $1 AND type = 'autopilot_quota_exceeded'`,
		fixture.workspaceID,
	).Scan(&failedTransactionNotices); err != nil {
		t.Fatalf("count rolled-back quota notices: %v", err)
	}
	if failedTransactionNotices != 0 {
		t.Fatalf("failed multi-recipient transaction persisted %d notices, want zero", failedTransactionNotices)
	}

	if err := testutil.ExecDDL(ctx, fixture.pool, fmt.Sprintf("DROP TRIGGER %s ON inbox_item", triggerName)); err != nil {
		t.Fatalf("remove inbox failure trigger: %v", err)
	}
	_, _, err = fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "schedule", "inbox-failure-retry", params,
	)
	if !errors.As(err, &quotaErr) {
		t.Fatalf("retry rejection error = %v, want quota exceeded", err)
	}
	var notices int
	if err := fixture.pool.QueryRow(ctx, `
		SELECT count(*) FROM inbox_item
		WHERE workspace_id = $1 AND type = 'autopilot_quota_exceeded'`,
		fixture.workspaceID,
	).Scan(&notices); err != nil {
		t.Fatalf("count retried quota notices: %v", err)
	}
	if notices != 2 {
		t.Fatalf("retried quota notices = %d, want owner and admin", notices)
	}
}

func TestAutopilotQuotaNoticeSurvivesDeletedAutopilot(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 1)
	ctx := context.Background()
	if _, err := fixture.pool.Exec(ctx, testutil.DeleteAutopilotByID, fixture.autopilotID); err != nil {
		t.Fatalf("delete autopilot before quota notice: %v", err)
	}

	items, err := fixture.service.createAutopilotQuotaRejectionNotice(
		ctx,
		autopilotQuotaPolicy{
			action:      entitlement.ActionEnforce,
			limit:       1,
			periodStart: fixture.periodStart,
			periodEnd:   fixture.periodEnd,
			resetAt:     fixture.resetAt,
			notifications: &entitlement.NotificationPolicy{
				OnRejection: entitlement.NotificationFirstRejectionPerPeriod,
			},
		},
		fixture.workspaceID,
		"schedule",
		fixture.createRunArgs,
	)
	if err != nil {
		t.Fatalf("create quota notice after autopilot deletion: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("quota notices after autopilot deletion = %d, want workspace owner", len(items))
	}
	if items[0].Body.String == "" || strings.Contains(items[0].Body.String, "run-only ap") {
		t.Fatalf("deleted-autopilot notice body = %q, want generic fallback", items[0].Body.String)
	}
}

func TestAutopilotQuotaNoticeDoesNotDependOnCreatorAgentOwner(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 0)
	fixture.setNotificationPolicy(0)
	ctx := context.Background()
	if _, err := fixture.pool.Exec(ctx, `UPDATE agent SET owner_id = NULL WHERE id = $1`, fixture.agentID); err != nil {
		t.Fatalf("remove autopilot creator agent owner: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE autopilot SET created_by_type = 'agent', created_by_id = $2 WHERE id = $1`,
		fixture.autopilotID, fixture.agentID,
	); err != nil {
		t.Fatalf("make autopilot agent-created: %v", err)
	}

	_, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "schedule", "ownerless-agent-rejection", fixture.createRunArgs,
	)
	var quotaErr *AutopilotQuotaExceededError
	if !errors.As(err, &quotaErr) {
		t.Fatalf("ownerless-agent rejection = %v, want quota error", err)
	}
	var recipientID pgtype.UUID
	if err := fixture.pool.QueryRow(ctx, `
		SELECT recipient_id FROM inbox_item
		WHERE workspace_id = $1 AND type = 'autopilot_quota_exceeded'`,
		fixture.workspaceID,
	).Scan(&recipientID); err != nil {
		t.Fatalf("load ownerless-agent quota notice: %v", err)
	}
	if recipientID.Bytes != fixture.publisherID.Bytes {
		t.Fatalf("ownerless-agent notice recipient = %s, want workspace owner %s",
			util.UUIDToString(recipientID), util.UUIDToString(fixture.publisherID))
	}
}

func TestAutopilotQuotaNoticeRetriesAfterWorkspaceManagerIsRestored(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 0)
	fixture.setNotificationPolicy(0)
	ctx := context.Background()
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE member SET role = 'member' WHERE workspace_id = $1 AND user_id = $2`,
		fixture.workspaceID, fixture.publisherID,
	); err != nil {
		t.Fatalf("remove final workspace manager role: %v", err)
	}
	// The demoted owner also created the autopilot, and an autopilot's creator
	// is notified too. Point the autopilot at a creator who is no longer a
	// member so the rejection has no recipient at all.
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE autopilot SET created_by_type = 'member', created_by_id = $2 WHERE id = $1`,
		fixture.autopilotID, uuid.New(),
	); err != nil {
		t.Fatalf("point autopilot at a departed creator: %v", err)
	}

	assertRejected := func(key string) {
		t.Helper()
		_, _, err := fixture.service.createAutopilotRunWithQuota(
			ctx, fixture.workspaceID, "schedule", key, fixture.createRunArgs,
		)
		var quotaErr *AutopilotQuotaExceededError
		if !errors.As(err, &quotaErr) {
			t.Fatalf("quota rejection %q = %v, want quota error", key, err)
		}
	}
	loadPeriod := func() db.AutopilotQuotaPeriod {
		t.Helper()
		period, err := fixture.queries.GetAutopilotQuotaPeriod(ctx, db.GetAutopilotQuotaPeriodParams{
			WorkspaceID: fixture.workspaceID,
			PeriodStart: pgtype.Timestamptz{Time: fixture.periodStart, Valid: true},
			PeriodEnd:   pgtype.Timestamptz{Time: fixture.periodEnd, Valid: true},
		})
		if err != nil {
			t.Fatalf("load quota period: %v", err)
		}
		return period
	}
	countNotices := func() int {
		t.Helper()
		var count int
		if err := fixture.pool.QueryRow(ctx, `
			SELECT count(*) FROM inbox_item
			WHERE workspace_id = $1 AND type = 'autopilot_quota_exceeded'`,
			fixture.workspaceID,
		).Scan(&count); err != nil {
			t.Fatalf("count quota notices: %v", err)
		}
		return count
	}

	assertRejected("no-workspace-manager")
	if period := loadPeriod(); period.RejectionNotifiedAt.Valid {
		t.Fatal("quota notice marker was consumed without a workspace manager")
	}
	if got := countNotices(); got != 0 {
		t.Fatalf("quota notices without a workspace manager = %d, want zero", got)
	}

	if _, err := fixture.pool.Exec(ctx, `
		UPDATE member SET role = 'owner' WHERE workspace_id = $1 AND user_id = $2`,
		fixture.workspaceID, fixture.publisherID,
	); err != nil {
		t.Fatalf("restore workspace owner: %v", err)
	}
	assertRejected("restored-workspace-manager")
	if period := loadPeriod(); !period.RejectionNotifiedAt.Valid {
		t.Fatal("quota notice marker was not persisted after manager recovery")
	}
	if got := countNotices(); got != 1 {
		t.Fatalf("quota notices after manager recovery = %d, want one", got)
	}
}

func TestAutopilotQuotaConcurrentAdmissionNeverExceedsLimit(t *testing.T) {
	const attempts = 25
	const limit = 5
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, limit)
	ctx := context.Background()
	start := make(chan struct{})
	unexpected := make(chan error, attempts)
	var admitted atomic.Int64
	var blocked atomic.Int64
	var wg sync.WaitGroup

	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, _, err := fixture.service.createAutopilotRunWithQuota(
				ctx, fixture.workspaceID, "api", fmt.Sprintf("concurrent-%d", i), fixture.createRunArgs,
			)
			if err == nil {
				admitted.Add(1)
				return
			}
			var quotaErr *AutopilotQuotaExceededError
			if errors.As(err, &quotaErr) {
				blocked.Add(1)
				return
			}
			unexpected <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(unexpected)
	for err := range unexpected {
		t.Errorf("unexpected concurrent admission error: %v", err)
	}
	if got := admitted.Load(); got != limit {
		t.Fatalf("admitted = %d, want %d", got, limit)
	}
	if got := blocked.Load(); got != attempts-limit {
		t.Fatalf("blocked = %d, want %d", got, attempts-limit)
	}
	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || usage.Reserved == nil || *usage.Reserved != limit || *usage.Used != 0 {
		t.Fatalf("concurrent usage = %+v, %v; want %d reserved", usage, err, limit)
	}
}

func TestAutopilotQuotaObserveToEnforceAndOffFinalization(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionObserve, 1)
	metrics := &autopilotQuotaMetricsRecorder{}
	fixture.service.QuotaMetrics = metrics
	ctx := context.Background()
	runs := make([]db.AutopilotRun, 0, 2)
	for i := 0; i < 2; i++ {
		run, _, err := fixture.service.createAutopilotRunWithQuota(
			ctx, fixture.workspaceID, "api", fmt.Sprintf("observe-%d", i), fixture.createRunArgs,
		)
		if err != nil {
			t.Fatalf("observe admission %d: %v", i, err)
		}
		runs = append(runs, run)
	}
	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || usage.Action != string(entitlement.ActionObserve) || *usage.Reserved != 2 || usage.Reached != nil {
		t.Fatalf("observe usage = %+v, %v; want two reservations", usage, err)
	}
	if got := metrics.count("observe", "api", "would_block"); got != 1 {
		t.Fatalf("observed would-block metric = %d, want 1", got)
	}

	fixture.setPolicy(entitlement.ActionEnforce, fixture.periodStart, fixture.periodEnd, 1)
	_, _, err = fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "api", "enforce-after-observe", fixture.createRunArgs,
	)
	var quotaErr *AutopilotQuotaExceededError
	if !errors.As(err, &quotaErr) {
		t.Fatalf("enforce after observe error = %v, want quota exceeded", err)
	}

	// Switching the current policy off must not strand reservations created
	// under observe/enforce. Terminal finalization relies on the persisted slot.
	fixture.setPolicy(entitlement.ActionOff, fixture.periodStart, fixture.periodEnd, 1)
	for _, run := range runs {
		if _, err := fixture.service.failAutopilotRun(ctx, autopilotRunFailure{
			ID: run.ID, FailureReason: pgtype.Text{String: "test cleanup", Valid: true},
		}); err != nil {
			t.Fatalf("finalize while policy off: %v", err)
		}
	}
	fixture.setPolicy(entitlement.ActionEnforce, fixture.periodStart, fixture.periodEnd, 1)
	usage, err = fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || *usage.Used != 0 || *usage.Reserved != 0 {
		t.Fatalf("usage after off finalization = %+v, %v; want zero", usage, err)
	}
	if _, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "api", "reopened-after-off", fixture.createRunArgs,
	); err != nil {
		t.Fatalf("admission after reopening policy: %v", err)
	}
}

// The same limit under off, observe and enforce: off neither blocks nor
// records, observe admits every run but records each would-block for the
// workspace, enforce rejects and records.
func TestAutopilotQuotaRecordsOverLimitAttemptsPerWorkspace(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionOff, 1)
	ctx := context.Background()
	overages := EntitlementOverages{Queries: fixture.queries}
	create := func(key string) error {
		_, _, err := fixture.service.createAutopilotRunWithQuota(ctx, fixture.workspaceID, "schedule", key, fixture.createRunArgs)
		return err
	}
	workspaceOverages := func() []LimitOverage {
		t.Helper()
		rows, err := overages.ForWorkspace(ctx, fixture.workspaceID)
		if err != nil {
			t.Fatalf("ForWorkspace: %v", err)
		}
		return rows
	}

	for i := 0; i < 3; i++ {
		if err := create(fmt.Sprintf("off-%d", i)); err != nil {
			t.Fatalf("off admission %d: %v", i, err)
		}
	}
	if rows := workspaceOverages(); len(rows) != 0 {
		t.Fatalf("off recorded overages: %+v", rows)
	}

	fixture.setPolicy(entitlement.ActionObserve, fixture.periodStart, fixture.periodEnd, 1)
	for i := 0; i < 3; i++ {
		if err := create(fmt.Sprintf("observe-%d", i)); err != nil {
			t.Fatalf("observe admission %d must not be blocked: %v", i, err)
		}
	}
	rows := workspaceOverages()
	if len(rows) != 1 {
		t.Fatalf("observe overages = %+v, want one period row", rows)
	}
	got := rows[0]
	if got.Gate != entitlement.GateAutopilotRuns || got.Limit != 1 || got.PeakUsage != 3 || got.Over != 2 ||
		got.ObservedCount != 2 || got.EnforcedCount != 0 ||
		!got.PeriodStart.Equal(fixture.periodStart) || !got.PeriodEnd.Equal(fixture.periodEnd) ||
		got.FirstExceededAt.IsZero() || got.LastExceededAt.Before(got.FirstExceededAt) {
		t.Fatalf("observe overage = %+v", got)
	}
	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || len(usage.BlockedCounts) != 0 || usage.Reached != nil {
		t.Fatalf("observe usage = %+v, %v; observe must not count as blocked", usage, err)
	}

	fixture.setPolicy(entitlement.ActionEnforce, fixture.periodStart, fixture.periodEnd, 1)
	var quotaErr *AutopilotQuotaExceededError
	if err := create("enforce-0"); !errors.As(err, &quotaErr) {
		t.Fatalf("enforce admission error = %v, want quota exceeded", err)
	}
	got = workspaceOverages()[0]
	if got.ObservedCount != 2 || got.EnforcedCount != 1 || got.PeakUsage != 4 || got.Over != 3 {
		t.Fatalf("enforce overage = %+v", got)
	}

	byPeriod, err := overages.ForPeriod(ctx, entitlement.GateAutopilotRuns, fixture.periodStart, fixture.periodEnd)
	if err != nil {
		t.Fatalf("ForPeriod: %v", err)
	}
	found := false
	for _, row := range byPeriod {
		if row.WorkspaceID == fixture.workspace {
			found = true
		}
	}
	if !found {
		t.Fatalf("ForPeriod = %+v, missing workspace %s", byPeriod, fixture.workspace)
	}

	// A mid-period upgrade that raises the limit above the peak clears Over
	// while keeping the history of attempts.
	fixture.setPolicy(entitlement.ActionObserve, fixture.periodStart, fixture.periodEnd, 3)
	if err := create("observe-after-upgrade"); err != nil {
		t.Fatalf("observe after upgrade: %v", err)
	}
	got = workspaceOverages()[0]
	if got.Limit != 3 || got.PeakUsage != 4 || got.Over != 1 || got.ObservedCount != 3 {
		t.Fatalf("overage after upgrade = %+v", got)
	}

	// An upgrade above the peak followed by a run inside the new limit must
	// clear Over even though that run is not itself over the limit. History
	// (counts, peak, times) stays.
	before := got
	fixture.setPolicy(entitlement.ActionObserve, fixture.periodStart, fixture.periodEnd, 10)
	if err := create("observe-within-raised-limit"); err != nil {
		t.Fatalf("observe within raised limit: %v", err)
	}
	got = workspaceOverages()[0]
	if got.Limit != 10 || got.Over != 0 || got.PeakUsage != before.PeakUsage ||
		got.ObservedCount != before.ObservedCount || got.EnforcedCount != before.EnforcedCount ||
		!got.LastExceededAt.Equal(before.LastExceededAt) {
		t.Fatalf("overage after upgrade above peak = %+v, before = %+v", got, before)
	}
	byPeriod, err = overages.ForPeriod(ctx, entitlement.GateAutopilotRuns, fixture.periodStart, fixture.periodEnd)
	if err != nil {
		t.Fatalf("ForPeriod after upgrade: %v", err)
	}
	for _, row := range byPeriod {
		if row.WorkspaceID == fixture.workspace && (row.Limit != 10 || row.Over != 0) {
			t.Fatalf("ForPeriod after upgrade = %+v", row)
		}
	}
}

func TestLimitOverageNeverReportsNegativeOver(t *testing.T) {
	rows := limitOveragesFromRows([]db.EntitlementLimitOverage{{LimitValue: 10, PeakUsage: 4}})
	if len(rows) != 1 || rows[0].Over != 0 {
		t.Fatalf("rows = %+v, want Over clamped to zero", rows)
	}
}

func TestAutopilotQuotaConsumedCreateIssueCannotBeRefunded(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 2)
	ctx := context.Background()

	cancelled, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "api", "consumed-then-cancelled", fixture.createRunArgs,
	)
	if err != nil {
		t.Fatalf("admit cancelled run: %v", err)
	}
	if _, err := settleAutopilotQuota(ctx, fixture.queries, cancelled.QuotaReservationID, true); err != nil {
		t.Fatalf("consume cancelled run: %v", err)
	}
	if _, err := fixture.service.failAutopilotRun(ctx, autopilotRunFailure{
		ID: cancelled.ID, FailureReason: pgtype.Text{String: "issue cancelled", Valid: true},
	}); err != nil {
		t.Fatalf("fail consumed run: %v", err)
	}

	deleted, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "api", "consumed-then-deleted", fixture.createRunArgs,
	)
	if err != nil {
		t.Fatalf("admit deleted run: %v", err)
	}
	deleted, err = fixture.queries.UpdateAutopilotRunIssueCreated(ctx, db.UpdateAutopilotRunIssueCreatedParams{
		ID: deleted.ID, IssueID: fixture.issueID,
	})
	if err != nil {
		t.Fatalf("link issue-created run: %v", err)
	}
	if _, err := settleAutopilotQuota(ctx, fixture.queries, deleted.QuotaReservationID, true); err != nil {
		t.Fatalf("consume deleted run: %v", err)
	}
	if err := fixture.service.FailAutopilotRunsByIssue(ctx, fixture.issueID); err != nil {
		t.Fatalf("fail runs before issue deletion: %v", err)
	}

	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || *usage.Used != 2 || *usage.Reserved != 0 {
		t.Fatalf("usage after cancellation/deletion = %+v, %v; want two consumed units", usage, err)
	}
}

func TestAutopilotQuotaTerminalUpdateNeedsNoTransactionStarter(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionOff, 1)
	ctx := context.Background()
	run, err := fixture.queries.CreateAutopilotRun(ctx, fixture.createRunArgs)
	if err != nil {
		t.Fatalf("create off-path run: %v", err)
	}
	serviceWithoutTx := &AutopilotService{Queries: fixture.queries}
	updated, err := serviceWithoutTx.completeAutopilotRun(ctx, autopilotRunCompletion{ID: run.ID})
	if err != nil {
		t.Fatalf("complete off-path run: %v", err)
	}
	if updated.Status != "completed" || updated.QuotaReservationID.Valid {
		t.Fatalf("completed off-path run = %+v", updated)
	}
}

func TestAutopilotQuotaSettlementStaysInOriginalPeriod(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 1)
	ctx := context.Background()
	run, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "api", "cross-period", fixture.createRunArgs,
	)
	if err != nil {
		t.Fatalf("admit first-period run: %v", err)
	}
	secondStart := fixture.periodEnd
	secondEnd := secondStart.Add(19 * time.Hour)
	fixture.setPolicy(entitlement.ActionEnforce, secondStart, secondEnd, 1)
	if _, err := fixture.service.completeAutopilotRun(ctx, autopilotRunCompletion{ID: run.ID}); err != nil {
		t.Fatalf("complete after period rollover: %v", err)
	}

	first, err := fixture.queries.GetAutopilotQuotaPeriod(ctx, db.GetAutopilotQuotaPeriodParams{
		WorkspaceID: fixture.workspaceID,
		PeriodStart: pgtype.Timestamptz{Time: fixture.periodStart, Valid: true},
		PeriodEnd:   pgtype.Timestamptz{Time: fixture.periodEnd, Valid: true},
	})
	if err != nil || first.UsedCount != 1 || first.ReservedCount != 0 {
		t.Fatalf("first period = %+v, %v; want one consumed", first, err)
	}
	second, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || *second.Used != 0 || *second.Reserved != 0 {
		t.Fatalf("second period usage = %+v, %v; want zero", second, err)
	}
	if _, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "api", "second-period", fixture.createRunArgs,
	); err != nil {
		t.Fatalf("admit second-period run: %v", err)
	}
}

func TestAutopilotQuotaWorkspaceIsolation(t *testing.T) {
	first := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 1)
	second := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 1)
	ctx := context.Background()
	if _, _, err := first.service.createAutopilotRunWithQuota(
		ctx, first.workspaceID, "api", "isolated", first.createRunArgs,
	); err != nil {
		t.Fatalf("first workspace admission: %v", err)
	}
	_, _, err := first.service.createAutopilotRunWithQuota(
		ctx, first.workspaceID, "api", "isolated-over-limit", first.createRunArgs,
	)
	var quotaErr *AutopilotQuotaExceededError
	if !errors.As(err, &quotaErr) {
		t.Fatalf("first workspace over-limit error = %v", err)
	}
	if _, _, err := second.service.createAutopilotRunWithQuota(
		ctx, second.workspaceID, "api", "isolated", second.createRunArgs,
	); err != nil {
		t.Fatalf("second workspace admission leaked first usage: %v", err)
	}
}

func TestAutopilotQuotaReconcilerSettlesTerminalOnlyOnce(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 2)
	ctx := context.Background()
	terminal, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "api", "reconcile-terminal", fixture.createRunArgs,
	)
	if err != nil {
		t.Fatalf("admit terminal run: %v", err)
	}
	active, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "api", "reconcile-active", fixture.createRunArgs,
	)
	if err != nil {
		t.Fatalf("admit active run: %v", err)
	}
	// Simulate a crash after the run reached terminal state but before the old
	// two-step finalizer settled its reservation.
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE autopilot_run SET status = 'completed', completed_at = now() WHERE id = $1
	`, terminal.ID); err != nil {
		t.Fatalf("seed terminal crash window: %v", err)
	}

	type reconcileResult struct {
		settled int
		err     error
	}
	results := make(chan reconcileResult, 2)
	for i := 0; i < 2; i++ {
		go func() {
			settled, err := fixture.service.ReconcileAutopilotQuotaReservations(
				ctx, time.Now().Add(time.Minute), time.Now().Add(-6*time.Hour), 10,
			)
			results <- reconcileResult{settled: settled, err: err}
		}()
	}
	total := 0
	for i := 0; i < 2; i++ {
		result := <-results
		if result.err != nil {
			t.Fatalf("reconcile replica %d: %v", i, result.err)
		}
		total += result.settled
	}
	if total != 1 {
		t.Fatalf("replicas reported %d settlements, want exactly 1", total)
	}
	activeAfter, err := fixture.queries.GetAutopilotRun(ctx, active.ID)
	if err != nil || activeAfter.Status != "running" {
		t.Fatalf("active run after reconcile = %+v, %v; want running", activeAfter, err)
	}
	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || *usage.Used != 1 || *usage.Reserved != 1 {
		t.Fatalf("reconciled usage = %+v, %v; want one used/one reserved", usage, err)
	}
}

func TestAutopilotQuotaReconcilerReleasesOnlyAbandonedManualOrAPIRuns(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 4)
	ctx := context.Background()
	create := func(source, key string) db.AutopilotRun {
		t.Helper()
		params := fixture.createRunArgs
		params.Source = source
		run, _, err := fixture.service.createAutopilotRunWithQuota(
			ctx, fixture.workspaceID, source, key, params,
		)
		if err != nil {
			t.Fatalf("admit %s partial run: %v", source, err)
		}
		return run
	}

	staleManual := create("manual", "stale-manual")
	taskBackedAPI := create("api", "task-backed-api")
	staleWebhook := create("webhook", "stale-webhook")
	freshAPI := create("api", "fresh-api")
	agent, err := fixture.queries.GetAgent(ctx, fixture.agentID)
	if err != nil {
		t.Fatalf("load task-backed run agent: %v", err)
	}
	if _, err := fixture.queries.CreateAutopilotTask(ctx, db.CreateAutopilotTaskParams{
		AgentID:              fixture.agentID,
		RuntimeID:            agent.RuntimeID,
		AutopilotRunID:       taskBackedAPI.ID,
		OriginatorUserID:     fixture.publisherID,
		AccountableUserID:    fixture.publisherID,
		OriginatorSource:     pgtype.Text{String: "direct_human", Valid: true},
		TriggerEvidenceKind:  pgtype.Text{String: "autopilot_run", Valid: true},
		TriggerEvidenceRefID: taskBackedAPI.ID,
	}); err != nil {
		t.Fatalf("create unlinked task evidence: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE autopilot_quota_reservation
		SET created_at = now() - interval '24 hours'
		WHERE id = ANY($1::uuid[])`, []uuid.UUID{
		uuid.UUID(staleManual.QuotaReservationID.Bytes),
		uuid.UUID(taskBackedAPI.QuotaReservationID.Bytes),
		uuid.UUID(staleWebhook.QuotaReservationID.Bytes),
	}); err != nil {
		t.Fatalf("age partial reservations: %v", err)
	}

	now := time.Now()
	settled, err := fixture.service.ReconcileAutopilotQuotaReservations(
		ctx, now.Add(-10*time.Minute), now.Add(-6*time.Hour), 10,
	)
	if err != nil || settled != 1 {
		t.Fatalf("reconcile abandoned partial runs = %d, %v; want one", settled, err)
	}

	manualAfter, err := fixture.queries.GetAutopilotRun(ctx, staleManual.ID)
	if err != nil || manualAfter.Status != "failed" {
		t.Fatalf("stale manual run = %+v, %v; want failed", manualAfter, err)
	}
	for name, run := range map[string]db.AutopilotRun{
		"durable webhook": staleWebhook,
		"task-backed api": taskBackedAPI,
		"fresh api":       freshAPI,
	} {
		after, err := fixture.queries.GetAutopilotRun(ctx, run.ID)
		if err != nil || after.Status != "running" {
			t.Fatalf("%s run = %+v, %v; want running", name, after, err)
		}
	}
	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || usage.Reserved == nil || *usage.Reserved != 3 || *usage.Used != 0 {
		t.Fatalf("usage after partial recovery = %+v, %v; want three reservations", usage, err)
	}
}

func TestAutopilotQuotaIdempotencyRecoversOrphanedReservation(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 1)
	ctx := context.Background()
	first, _, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "api", "orphaned-key", fixture.createRunArgs,
	)
	if err != nil {
		t.Fatalf("first admission: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `DELETE FROM autopilot_run WHERE id = $1`, first.ID); err != nil {
		t.Fatalf("remove quota-linked run: %v", err)
	}
	recovered, reused, err := fixture.service.createAutopilotRunWithQuota(
		ctx, fixture.workspaceID, "api", "orphaned-key", fixture.createRunArgs,
	)
	if err != nil || reused || recovered.ID.Bytes == first.ID.Bytes {
		t.Fatalf("orphan recovery = run %s reused=%v err=%v", util.UUIDToString(recovered.ID), reused, err)
	}
	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || *usage.Used != 0 || *usage.Reserved != 1 {
		t.Fatalf("orphan-recovered usage = %+v, %v; want one reservation", usage, err)
	}
}

func TestAutopilotQuotaSchedulePersistsSkippedRun(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	workspaceIDString, publisherID, agentID, _ := seedAttributionFixture(t, pool)
	autopilotIDString, _ := seedRunOnlyAutopilot(t, pool, workspaceIDString, agentID, publisherID)
	workspaceID := util.MustParseUUID(workspaceIDString)
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM autopilot_quota_reservation WHERE workspace_id = $1`, workspaceID)
		pool.Exec(context.Background(), `DELETE FROM autopilot_quota_period WHERE workspace_id = $1`, workspaceID)
	})

	start := time.Now().UTC().Truncate(time.Second)
	end := start.Add(13 * time.Hour)
	limit := 0
	stub := entitlementtest.New()
	stub.Set(uuid.UUID(workspaceID.Bytes), entitlement.GateAutopilotRuns, entitlement.Decision{
		Gate: entitlement.Gate{
			Action: entitlement.ActionEnforce, Limit: &limit,
			PeriodStart: &start, PeriodEnd: &end, ResetAt: &end,
		},
	})
	autopilot, err := q.GetAutopilot(ctx, util.MustParseUUID(autopilotIDString))
	if err != nil {
		t.Fatalf("load autopilot: %v", err)
	}
	var triggerID pgtype.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO autopilot_trigger (autopilot_id, kind, enabled, cron_expression, timezone, created_by_type, created_by_id)
		VALUES ($1, 'schedule', true, '0 * * * *', 'UTC', 'member', $2) RETURNING id`, autopilot.ID, publisherID).Scan(&triggerID); err != nil {
		t.Fatalf("create schedule trigger: %v", err)
	}
	svc := &AutopilotService{
		Queries: q, TxStarter: pool, Bus: events.New(),
		TaskSvc:      &TaskService{Queries: q, TxStarter: pool, Bus: events.New()},
		Entitlements: stub,
	}
	run, err := svc.DispatchAutopilotForPlan(ctx, autopilot, triggerID, "schedule", nil, start.Add(time.Minute))
	if err != nil {
		t.Fatalf("scheduled dispatch: %v", err)
	}
	if run.Status != "skipped" || !run.ReasonCode.Valid || run.ReasonCode.String != "quota_exceeded" {
		t.Fatalf("scheduled run = status %q reason %q, want skipped/quota_exceeded", run.Status, run.ReasonCode.String)
	}
}

func seedMeteredRunOnlyTask(
	t *testing.T,
	fixture *autopilotQuotaFixture,
	source, key string,
	agentID, runtimeID pgtype.UUID,
	linkRunTaskID bool,
) (db.AutopilotRun, db.AgentTaskQueue) {
	t.Helper()
	ctx := context.Background()
	params := fixture.createRunArgs
	params.Source = source
	run, _, err := fixture.service.createAutopilotRunWithQuota(ctx, fixture.workspaceID, source, key, params)
	if err != nil {
		t.Fatalf("admit %s run (%s): %v", source, key, err)
	}
	task, err := fixture.queries.CreateAutopilotTask(ctx, db.CreateAutopilotTaskParams{
		AgentID:              agentID,
		RuntimeID:            runtimeID,
		AutopilotRunID:       run.ID,
		OriginatorUserID:     fixture.publisherID,
		AccountableUserID:    fixture.publisherID,
		OriginatorSource:     pgtype.Text{String: "direct_human", Valid: true},
		TriggerEvidenceKind:  pgtype.Text{String: "autopilot_run", Valid: true},
		TriggerEvidenceRefID: run.ID,
	})
	if err != nil {
		t.Fatalf("create autopilot task (%s): %v", key, err)
	}
	if linkRunTaskID {
		run, err = fixture.queries.UpdateAutopilotRunRunning(ctx, db.UpdateAutopilotRunRunningParams{
			ID:     run.ID,
			TaskID: task.ID,
		})
		if err != nil {
			t.Fatalf("link run task_id (%s): %v", key, err)
		}
	}
	return run, task
}

// TestSettleTerminalTaskStateSettlesAutopilotRunsAndQuota verifies that
// CompleteTask, FailTask, and CancelTask settle linked run_only autopilot runs
// and their quota reservations atomically inside the task's own transaction —
// without any event listener subscribed to Bus.
func TestSettleTerminalTaskStateSettlesAutopilotRunsAndQuota(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 10)
	ctx := context.Background()
	agent, err := fixture.queries.GetAgent(ctx, fixture.agentID)
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	t.Cleanup(func() {
		fixture.pool.Exec(context.Background(), testutil.DeleteTasksWhere(`agent_id = $1`), fixture.agentID)
	})

	// Deliberately register zero autopilot listeners on this Bus.
	bus := events.New()
	fixture.service.Bus = bus
	taskSvc := NewTaskService(fixture.queries, fixture.pool, nil, bus)

	runDoneEvents := 0
	bus.Subscribe(protocol.EventAutopilotRunDone, func(events.Event) {
		runDoneEvents++
	})

	runCompleted, taskCompleted := seedMeteredRunOnlyTask(t, fixture, "schedule", "tx-complete", fixture.agentID, agent.RuntimeID, true)
	runFailed, taskFailed := seedMeteredRunOnlyTask(t, fixture, "webhook", "tx-fail", fixture.agentID, agent.RuntimeID, true)
	runCancelled, taskCancelled := seedMeteredRunOnlyTask(t, fixture, "webhook", "tx-cancel", fixture.agentID, agent.RuntimeID, false)

	// Mark the first two running so CompleteTask / FailTask CAS predicates match.
	if _, err := fixture.pool.Exec(ctx, `UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = ANY($1::uuid[])`,
		[]uuid.UUID{uuid.UUID(taskCompleted.ID.Bytes), uuid.UUID(taskFailed.ID.Bytes)}); err != nil {
		t.Fatalf("mark tasks running: %v", err)
	}

	resultPayload, _ := json.Marshal(map[string]any{"output": "all clear"})
	completedTask, err := taskSvc.CompleteTask(ctx, taskCompleted.ID, resultPayload, "", "", "", false, "", "")
	if err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}
	failedTask, err := taskSvc.FailTask(ctx, taskFailed.ID, "provider crashed", "agent_error", "", "", "", false, "", "")
	if err != nil {
		t.Fatalf("FailTask: %v", err)
	}
	cancelledTask, err := taskSvc.CancelTask(ctx, taskCancelled.ID)
	if err != nil {
		t.Fatalf("CancelTask: %v", err)
	}

	// Verify DB state before SyncRunFromTask ever runs.
	gotCompleted, err := fixture.queries.GetAutopilotRun(ctx, runCompleted.ID)
	var gotResult map[string]string
	if err != nil || gotCompleted.Status != "completed" || !gotCompleted.CompletedAt.Valid || json.Unmarshal(gotCompleted.Result, &gotResult) != nil || gotResult["output"] != "all clear" {
		t.Fatalf("completed run = %+v, %v; want status=completed with output='all clear'", gotCompleted, err)
	}
	gotFailed, err := fixture.queries.GetAutopilotRun(ctx, runFailed.ID)
	if err != nil || gotFailed.Status != "failed" || !gotFailed.CompletedAt.Valid || gotFailed.FailureReason.String != "provider crashed" {
		t.Fatalf("failed run = %+v, %v; want status=failed with error text", gotFailed, err)
	}
	gotCancelled, err := fixture.queries.GetAutopilotRun(ctx, runCancelled.ID)
	if err != nil || gotCancelled.Status != "failed" || !gotCancelled.CompletedAt.Valid || gotCancelled.FailureReason.String != "task failed" || gotCancelled.TaskID != taskCancelled.ID {
		t.Fatalf("cancelled run = %+v, %v; want status=failed, task_id linked, reason='task failed'", gotCancelled, err)
	}

	// A late UpdateAutopilotRunRunning racing after cancellation must keep the
	// terminal status rather than resurrecting the run back to 'running'.
	afterLateLink, err := fixture.queries.UpdateAutopilotRunRunning(ctx, db.UpdateAutopilotRunRunningParams{
		ID:     runCancelled.ID,
		TaskID: taskCancelled.ID,
	})
	if err != nil || afterLateLink.Status != "failed" {
		t.Fatalf("late UpdateAutopilotRunRunning = %+v, %v; want status to stay failed", afterLateLink, err)
	}

	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || *usage.Used != 1 || *usage.Reserved != 0 {
		t.Fatalf("usage after transactional settlements = %+v, %v; want used=1 reserved=0", usage, err)
	}

	// Post-commit SyncRunFromTask stays idempotent (preserves completed_at and
	// quota counters) while still publishing autopilot:run_done for live UI.
	completedAtBefore := gotCompleted.CompletedAt.Time
	fixture.service.SyncRunFromTask(ctx, *completedTask)
	fixture.service.SyncRunFromTask(ctx, *failedTask)
	fixture.service.SyncRunFromTask(ctx, *cancelledTask)

	gotCompletedAfterSync, err := fixture.queries.GetAutopilotRun(ctx, runCompleted.ID)
	if err != nil || !gotCompletedAfterSync.CompletedAt.Time.Equal(completedAtBefore) {
		t.Fatalf("SyncRunFromTask mutated completed_at: before=%v after=%v err=%v", completedAtBefore, gotCompletedAfterSync.CompletedAt.Time, err)
	}
	if runDoneEvents != 3 {
		t.Fatalf("autopilot:run_done count = %d, want 3", runDoneEvents)
	}
	usageAfterSync, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || *usageAfterSync.Used != 1 || *usageAfterSync.Reserved != 0 {
		t.Fatalf("usage after SyncRunFromTask = %+v, %v; want used=1 reserved=0", usageAfterSync, err)
	}
}

// TestCancelTasksForAgentBulkDisconnectSettlesAllAutopilotRunsAndQuota
// reproduces MUL-11774: cancelling >1,000 run_only autopilot tasks for an agent
// and disconnecting the request context mid-broadcast must still leave every
// linked autopilot_run failed and reserved_count at 0.
func TestCancelTasksForAgentBulkDisconnectSettlesAllAutopilotRunsAndQuota(t *testing.T) {
	const totalTasks = 1200
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, totalTasks+100)
	ctx := context.Background()
	agent, err := fixture.queries.GetAgent(ctx, fixture.agentID)
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	t.Cleanup(func() {
		fixture.pool.Exec(context.Background(), testutil.DeleteTasksWhere(`agent_id = $1`), fixture.agentID)
	})

	// Bulk-seed 1,200 reserved quota rows, running autopilot runs, and active tasks
	// in a single SQL transaction so the test runs in milliseconds while matching
	// the exact production schema and reserved_count state.
	if _, err := fixture.pool.Exec(ctx, `
		WITH period AS (
			INSERT INTO autopilot_quota_period (workspace_id, period_start, period_end, reserved_count)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (workspace_id, period_start, period_end)
			DO UPDATE SET reserved_count = autopilot_quota_period.reserved_count + $4
		),
		seq AS (
			SELECT g, gen_random_uuid() AS res_id, gen_random_uuid() AS run_id, gen_random_uuid() AS task_id
			FROM generate_series(1, $4) AS g
		),
		ins_res AS (
			INSERT INTO autopilot_quota_reservation (
				id, workspace_id, period_start, period_end, policy_revision,
				subscription_version, source, idempotency_key, state
			)
			SELECT res_id, $1, $2, $3, 7, 11, 'webhook', 'bulk-' || g::text, 'reserved'
			FROM seq
		),
		ins_run AS (
			INSERT INTO autopilot_run (
				id, autopilot_id, source, status, task_id, quota_reservation_id
			)
			SELECT run_id, $5, 'webhook', 'running', task_id, res_id
			FROM seq
		)
		INSERT INTO agent_task_queue (
			id, agent_id, runtime_id, status, priority, autopilot_run_id,
			originator_user_id, accountable_user_id, originator_source,
			trigger_evidence_kind, trigger_evidence_ref_id
		)
		SELECT task_id, $6, $7,
		       CASE WHEN g <= 10 THEN 'running' ELSE 'queued' END,
		       0, run_id, $8, $8, 'direct_human', 'autopilot_run', run_id
		FROM seq
	`, fixture.workspaceID, fixture.periodStart, fixture.periodEnd, totalTasks,
		fixture.autopilotID, fixture.agentID, agent.RuntimeID, fixture.publisherID); err != nil {
		t.Fatalf("bulk seed %d tasks: %v", totalTasks, err)
	}

	bus := events.New()
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var broadcastCount atomic.Int64
	bus.Subscribe(protocol.EventTaskCancelled, func(events.Event) {
		if broadcastCount.Add(1) == 10 {
			// Simulate the HTTP client disconnecting right after commit while
			// post-commit broadcasts are still iterating.
			cancel()
		}
	})

	taskSvc := NewTaskService(fixture.queries, fixture.pool, nil, bus)
	cancelled, err := taskSvc.CancelTasksForAgent(cancelCtx, fixture.agentID)
	if err != nil {
		t.Fatalf("CancelTasksForAgent: %v", err)
	}
	if len(cancelled) != totalTasks {
		t.Fatalf("cancelled task count = %d, want %d", len(cancelled), totalTasks)
	}
	if got := broadcastCount.Load(); got >= totalTasks {
		t.Fatalf("expected broadcast loop to stop early after client disconnect, got %d broadcasts", got)
	}

	var failedRuns, nonFailedRuns, releasedReservations, nonReleasedReservations int64
	if err := fixture.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status = 'failed' AND completed_at IS NOT NULL),
		       count(*) FILTER (WHERE status <> 'failed' OR completed_at IS NULL)
		FROM autopilot_run WHERE autopilot_id = $1 AND quota_reservation_id IS NOT NULL
	`, fixture.autopilotID).Scan(&failedRuns, &nonFailedRuns); err != nil {
		t.Fatalf("check autopilot_run statuses: %v", err)
	}
	if failedRuns != totalTasks || nonFailedRuns != 0 {
		t.Fatalf("runs: failed=%d non_failed=%d, want %d/0", failedRuns, nonFailedRuns, totalTasks)
	}
	if err := fixture.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE state = 'released' AND finalized_at IS NOT NULL),
		       count(*) FILTER (WHERE state <> 'released' OR finalized_at IS NULL)
		FROM autopilot_quota_reservation WHERE workspace_id = $1
	`, fixture.workspaceID).Scan(&releasedReservations, &nonReleasedReservations); err != nil {
		t.Fatalf("check reservation states: %v", err)
	}
	if releasedReservations != totalTasks || nonReleasedReservations != 0 {
		t.Fatalf("reservations: released=%d non_released=%d, want %d/0", releasedReservations, nonReleasedReservations, totalTasks)
	}

	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || usage.Reserved == nil || *usage.Reserved != 0 || *usage.Used != 0 {
		t.Fatalf("usage after bulk disconnect = %+v, %v; want reserved=0 used=0", usage, err)
	}
}

// TestBulkCancellationPathsSettleAutopilotRunsAndQuota verifies that archiving
// an agent, tearing down a runtime, and retiring a departing member's assets
// all settle linked run_only autopilot runs and release quota reservations
// inside their cancellation transactions.
func TestBulkCancellationPathsSettleAutopilotRunsAndQuota(t *testing.T) {
	t.Run("CancelTasksForArchivedAgent", func(t *testing.T) {
		fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 5)
		ctx := context.Background()
		agent, err := fixture.queries.GetAgent(ctx, fixture.agentID)
		if err != nil {
			t.Fatalf("load agent: %v", err)
		}
		t.Cleanup(func() {
			fixture.pool.Exec(context.Background(), testutil.DeleteTasksWhere(`agent_id = $1`), fixture.agentID)
		})

		run, _ := seedMeteredRunOnlyTask(t, fixture, "schedule", "archive-agent-run", fixture.agentID, agent.RuntimeID, true)
		taskSvc := NewTaskService(fixture.queries, fixture.pool, nil, events.New())
		cancelled, err := taskSvc.CancelTasksForArchivedAgent(ctx, fixture.agentID)
		if err != nil || len(cancelled) != 1 {
			t.Fatalf("CancelTasksForArchivedAgent = %d, %v; want 1", len(cancelled), err)
		}

		gotRun, err := fixture.queries.GetAutopilotRun(ctx, run.ID)
		if err != nil || gotRun.Status != "failed" || !gotRun.CompletedAt.Valid {
			t.Fatalf("run after agent archive = %+v, %v; want failed", gotRun, err)
		}
		usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
		if err != nil || *usage.Reserved != 0 || *usage.Used != 0 {
			t.Fatalf("usage after agent archive = %+v, %v; want reserved=0 used=0", usage, err)
		}
	})

	t.Run("TeardownRuntime", func(t *testing.T) {
		fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 5)
		ctx := context.Background()
		agent, err := fixture.queries.GetAgent(ctx, fixture.agentID)
		if err != nil {
			t.Fatalf("load agent: %v", err)
		}
		t.Cleanup(func() {
			fixture.pool.Exec(context.Background(), testutil.DeleteTasksWhere(`agent_id = $1`), fixture.agentID)
		})

		run, _ := seedMeteredRunOnlyTask(t, fixture, "webhook", "teardown-runtime-run", fixture.agentID, agent.RuntimeID, true)
		tx, err := fixture.pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer tx.Rollback(ctx)
		qtx := fixture.queries.WithTx(tx)
		target, err := LockRuntimeTeardown(ctx, qtx, agent.RuntimeID)
		if err != nil {
			t.Fatalf("lock runtime teardown: %v", err)
		}
		res, err := TeardownRuntime(ctx, qtx, target, RuntimeTeardownOptions{
			CancelNonTerminalTasks: true,
		})
		if err != nil || len(res.CancelledTasks) != 1 {
			t.Fatalf("TeardownRuntime = %d cancelled, %v; want 1", len(res.CancelledTasks), err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit teardown: %v", err)
		}

		gotRun, err := fixture.queries.GetAutopilotRun(ctx, run.ID)
		if err != nil || gotRun.Status != "failed" || !gotRun.CompletedAt.Valid {
			t.Fatalf("run after runtime teardown = %+v, %v; want failed", gotRun, err)
		}
		usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
		if err != nil || *usage.Reserved != 0 || *usage.Used != 0 {
			t.Fatalf("usage after runtime teardown = %+v, %v; want reserved=0 used=0", usage, err)
		}
	})

	t.Run("RetireMemberAssets", func(t *testing.T) {
		fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 5)
		ctx := context.Background()
		agent, err := fixture.queries.GetAgent(ctx, fixture.agentID)
		if err != nil {
			t.Fatalf("load agent: %v", err)
		}
		t.Cleanup(func() {
			fixture.pool.Exec(context.Background(), testutil.DeleteTasksWhere(`agent_id = $1`), fixture.agentID)
		})

		run, _ := seedMeteredRunOnlyTask(t, fixture, "schedule", "retire-member-run", fixture.agentID, agent.RuntimeID, true)
		tx, err := fixture.pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer tx.Rollback(ctx)
		retired, err := RetireMemberAssets(ctx, fixture.queries.WithTx(tx), fixture.workspaceID, fixture.publisherID, fixture.publisherID, pgtype.UUID{})
		if err != nil || len(retired.CancelledTasks) != 1 {
			t.Fatalf("RetireMemberAssets = %d cancelled, %v; want 1", len(retired.CancelledTasks), err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit retire: %v", err)
		}

		gotRun, err := fixture.queries.GetAutopilotRun(ctx, run.ID)
		if err != nil || gotRun.Status != "failed" || !gotRun.CompletedAt.Valid {
			t.Fatalf("run after RetireMemberAssets = %+v, %v; want failed", gotRun, err)
		}
		usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
		if err != nil || *usage.Reserved != 0 || *usage.Used != 0 {
			t.Fatalf("usage after RetireMemberAssets = %+v, %v; want reserved=0 used=0", usage, err)
		}
	})
}

// TestAutopilotQuotaReconcilerSettlesRunningRunWithTerminalTask verifies the
// reconciler safety net for non-terminal task-backed runs whose task already
// ended past the grace window, while leaving fresh tasks, unlaunched webhook
// runs, and create_issue runs untouched — and settling only once across
// concurrent reconciler replicas.
func TestAutopilotQuotaReconcilerSettlesRunningRunWithTerminalTask(t *testing.T) {
	fixture := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 10)
	ctx := context.Background()
	agent, err := fixture.queries.GetAgent(ctx, fixture.agentID)
	if err != nil {
		t.Fatalf("load agent: %v", err)
	}
	t.Cleanup(func() {
		fixture.pool.Exec(context.Background(), testutil.DeleteTasksWhere(`agent_id = $1`), fixture.agentID)
	})

	// Seed a recoverable orphan reservation in a completely unrelated workspace
	// (older than this fixture's rows) to prove the test asserts per-run
	// outcomes and workspace usage rather than brittle global database totals.
	otherWorkspace := newAutopilotQuotaFixture(t, entitlement.ActionEnforce, 5)
	otherOrphan, _, err := otherWorkspace.service.createAutopilotRunWithQuota(
		ctx, otherWorkspace.workspaceID, "api", "other-ws-orphan", otherWorkspace.createRunArgs,
	)
	if err != nil {
		t.Fatalf("admit other workspace orphan run: %v", err)
	}
	if _, err := otherWorkspace.pool.Exec(ctx, `DELETE FROM autopilot_run WHERE id = $1`, otherOrphan.ID); err != nil {
		t.Fatalf("delete other workspace run to create orphan reservation: %v", err)
	}
	if _, err := otherWorkspace.pool.Exec(ctx, `
		UPDATE autopilot_quota_reservation SET created_at = now() - interval '2 hours' WHERE id = $1
	`, otherOrphan.QuotaReservationID); err != nil {
		t.Fatalf("age other workspace orphan reservation: %v", err)
	}

	var doneMu sync.Mutex
	doneByRun := make(map[string]int)
	fixture.service.Bus.Subscribe(protocol.EventAutopilotRunDone, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		runID, _ := payload["run_id"].(string)
		if runID == "" {
			return
		}
		doneMu.Lock()
		doneByRun[runID]++
		doneMu.Unlock()
	})

	// 1. Schedule run stuck running, linked task cancelled 15m ago -> failed + released.
	runCancelled, taskCancelled := seedMeteredRunOnlyTask(t, fixture, "schedule", "rec-cancelled", fixture.agentID, agent.RuntimeID, true)
	// 2. Webhook run stuck running, linked task completed 15m ago -> completed + consumed.
	runCompleted, taskCompleted := seedMeteredRunOnlyTask(t, fixture, "webhook", "rec-completed", fixture.agentID, agent.RuntimeID, true)
	// 3. Crash-window run (task_id NULL on run, autopilot_run_id set on task), failed 15m ago -> failed + released + task_id linked.
	runUnlinked, taskUnlinked := seedMeteredRunOnlyTask(t, fixture, "schedule", "rec-unlinked-failed", fixture.agentID, agent.RuntimeID, false)
	// 4. Recently cancelled task (2m ago, within 10m grace) -> stays running/reserved.
	runRecent, taskRecent := seedMeteredRunOnlyTask(t, fixture, "webhook", "rec-recent", fixture.agentID, agent.RuntimeID, true)
	// 5. Unlaunched webhook run (no task yet, 24h old) -> stays running/reserved.
	webhookParams := fixture.createRunArgs
	webhookParams.Source = "webhook"
	runQueuedWebhook, _, err := fixture.service.createAutopilotRunWithQuota(ctx, fixture.workspaceID, "webhook", "rec-queued-webhook", webhookParams)
	if err != nil {
		t.Fatalf("admit unlaunched webhook run: %v", err)
	}
	// 6. create_issue run with issue_id set and a cancelled dispatch task -> stays untouched.
	createIssueParams := fixture.createRunArgs
	createIssueParams.Source = "schedule"
	createIssueParams.Status = "issue_created"
	runCreateIssue, _, err := fixture.service.createAutopilotRunWithQuota(ctx, fixture.workspaceID, "schedule", "rec-create-issue", createIssueParams)
	if err != nil {
		t.Fatalf("admit create_issue run: %v", err)
	}
	if _, err := fixture.queries.UpdateAutopilotRunIssueCreated(ctx, db.UpdateAutopilotRunIssueCreatedParams{
		ID:      runCreateIssue.ID,
		IssueID: fixture.issueID,
	}); err != nil {
		t.Fatalf("link create_issue run: %v", err)
	}
	var issueTaskID pgtype.UUID
	if err := fixture.pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, completed_at,
			originator_user_id, accountable_user_id, originator_source,
			trigger_evidence_kind, trigger_evidence_ref_id
		)
		VALUES ($1, $2, $3, 'cancelled', 0, now() - interval '20 minutes', $4, $4, 'direct_human', 'autopilot_run', $5)
		RETURNING id
	`, fixture.agentID, agent.RuntimeID, fixture.issueID, fixture.publisherID, runCreateIssue.ID).Scan(&issueTaskID); err != nil {
		t.Fatalf("seed create_issue task: %v", err)
	}
	if _, err := fixture.queries.SetAutopilotRunDispatchTask(ctx, db.SetAutopilotRunDispatchTaskParams{
		ID:     runCreateIssue.ID,
		TaskID: issueTaskID,
	}); err != nil {
		t.Fatalf("set create_issue dispatch task: %v", err)
	}

	// Directly flip the tasks in SQL (bypassing SettleTerminalTaskState) to
	// simulate pre-fix / missed-sync rows where the run stayed 'running'.
	completedResult := `{"output":"reconciled ok"}`
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE agent_task_queue SET status = 'cancelled', completed_at = now() - interval '15 minutes' WHERE id = $1
	`, taskCancelled.ID); err != nil {
		t.Fatalf("mark taskCancelled: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE agent_task_queue SET status = 'completed', result = $2::jsonb, completed_at = now() - interval '15 minutes' WHERE id = $1
	`, taskCompleted.ID, completedResult); err != nil {
		t.Fatalf("mark taskCompleted: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE agent_task_queue SET status = 'failed', error = 'runtime vanished', completed_at = now() - interval '15 minutes' WHERE id = $1
	`, taskUnlinked.ID); err != nil {
		t.Fatalf("mark taskUnlinked: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE agent_task_queue SET status = 'cancelled', completed_at = now() - interval '2 minutes' WHERE id = $1
	`, taskRecent.ID); err != nil {
		t.Fatalf("mark taskRecent: %v", err)
	}
	if _, err := fixture.pool.Exec(ctx, `
		UPDATE autopilot_quota_reservation SET created_at = now() - interval '24 hours' WHERE id = $1
	`, runQueuedWebhook.QuotaReservationID); err != nil {
		t.Fatalf("age queued webhook reservation: %v", err)
	}

	// Run two reconciler replicas concurrently to confirm CAS idempotency.
	// Use a generous batch limit so unrelated workspaces' recoverable rows in
	// a shared DB cannot starve this fixture's runs.
	now := time.Now()
	type recOut struct {
		settled int
		err     error
	}
	ch := make(chan recOut, 2)
	for i := 0; i < 2; i++ {
		go func() {
			n, rerr := fixture.service.ReconcileAutopilotQuotaReservations(
				ctx, now.Add(-10*time.Minute), now.Add(-6*time.Hour), 100,
			)
			ch <- recOut{settled: n, err: rerr}
		}()
	}
	for i := 0; i < 2; i++ {
		out := <-ch
		if out.err != nil {
			t.Fatalf("reconcile replica %d: %v", i, out.err)
		}
	}

	reservationState := func(t *testing.T, id pgtype.UUID) string {
		t.Helper()
		var state string
		if err := fixture.pool.QueryRow(ctx, `SELECT state FROM autopilot_quota_reservation WHERE id = $1`, id).Scan(&state); err != nil {
			t.Fatalf("load reservation %s state: %v", util.UUIDToString(id), err)
		}
		return state
	}
	doneCount := func(id pgtype.UUID) int {
		doneMu.Lock()
		defer doneMu.Unlock()
		return doneByRun[util.UUIDToString(id)]
	}

	gotCancelled, err := fixture.queries.GetAutopilotRun(ctx, runCancelled.ID)
	if err != nil || gotCancelled.Status != "failed" || gotCancelled.FailureReason.String != "task failed" {
		t.Fatalf("reconciled cancelled run = %+v, %v; want failed", gotCancelled, err)
	}
	if state := reservationState(t, runCancelled.QuotaReservationID); state != "released" {
		t.Fatalf("cancelled run reservation state = %q, want released", state)
	}
	if got := doneCount(runCancelled.ID); got != 1 {
		t.Fatalf("cancelled run autopilot:run_done count = %d, want 1", got)
	}

	gotCompleted, err := fixture.queries.GetAutopilotRun(ctx, runCompleted.ID)
	var recResult map[string]string
	if err != nil || gotCompleted.Status != "completed" || json.Unmarshal(gotCompleted.Result, &recResult) != nil || recResult["output"] != "reconciled ok" {
		t.Fatalf("reconciled completed run = %+v, %v; want completed with output='reconciled ok'", gotCompleted, err)
	}
	if state := reservationState(t, runCompleted.QuotaReservationID); state != "consumed" {
		t.Fatalf("completed run reservation state = %q, want consumed", state)
	}
	if got := doneCount(runCompleted.ID); got != 1 {
		t.Fatalf("completed run autopilot:run_done count = %d, want 1", got)
	}

	gotUnlinked, err := fixture.queries.GetAutopilotRun(ctx, runUnlinked.ID)
	if err != nil || gotUnlinked.Status != "failed" || gotUnlinked.FailureReason.String != "runtime vanished" || gotUnlinked.TaskID != taskUnlinked.ID {
		t.Fatalf("reconciled unlinked run = %+v, %v; want failed with linked task_id and error", gotUnlinked, err)
	}
	if state := reservationState(t, runUnlinked.QuotaReservationID); state != "released" {
		t.Fatalf("unlinked run reservation state = %q, want released", state)
	}
	if got := doneCount(runUnlinked.ID); got != 1 {
		t.Fatalf("unlinked run autopilot:run_done count = %d, want 1", got)
	}

	for name, run := range map[string]db.AutopilotRun{
		"recent cancelled": runRecent,
		"queued webhook":   runQueuedWebhook,
	} {
		got, err := fixture.queries.GetAutopilotRun(ctx, run.ID)
		if err != nil || got.Status != "running" {
			t.Fatalf("%s run = %+v, %v; want running", name, got, err)
		}
		if state := reservationState(t, run.QuotaReservationID); state != "reserved" {
			t.Fatalf("%s run reservation state = %q, want reserved", name, state)
		}
		if got := doneCount(run.ID); got != 0 {
			t.Fatalf("%s run autopilot:run_done count = %d, want 0", name, got)
		}
	}
	gotCreateIssue, err := fixture.queries.GetAutopilotRun(ctx, runCreateIssue.ID)
	if err != nil || gotCreateIssue.Status != "issue_created" {
		t.Fatalf("create_issue run = %+v, %v; want issue_created", gotCreateIssue, err)
	}
	if state := reservationState(t, runCreateIssue.QuotaReservationID); state != "reserved" {
		t.Fatalf("create_issue run reservation state = %q, want reserved", state)
	}
	if got := doneCount(runCreateIssue.ID); got != 0 {
		t.Fatalf("create_issue run autopilot:run_done count = %d, want 0", got)
	}

	// Out of 6 reservations in this workspace: 1 consumed (taskCompleted),
	// 2 released (taskCancelled + taskUnlinked), 3 still reserved.
	usage, err := fixture.service.AutopilotQuotaUsage(ctx, fixture.workspaceID)
	if err != nil || *usage.Used != 1 || *usage.Reserved != 3 {
		t.Fatalf("usage after reconcile = %+v, %v; want used=1 reserved=3", usage, err)
	}
}
