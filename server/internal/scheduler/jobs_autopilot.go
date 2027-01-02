package scheduler

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// JobNameAutopilotScheduleDispatch is the canonical job name written
// to sys_cron_executions audit rows. Stable across releases — renaming
// it would orphan historic rows.
const JobNameAutopilotScheduleDispatch = "autopilot_schedule_dispatch"

// ScopeKindAutopilotTrigger labels the scope dimension. Each enabled
// schedule trigger is one scope; scope_id is the trigger UUID.
const ScopeKindAutopilotTrigger = "autopilot_trigger"

// DefaultAutopilotScheduleTimezone is the fallback when a trigger's
// timezone column is NULL / empty. Matches
// service.DefaultAutopilotTriggerTimezone.
const DefaultAutopilotScheduleTimezone = "UTC"

// maxAutopilotScheduleLateness is the acceptance window for dispatching a
// cron occurrence after it became due: its plan_time plus the trigger's
// autopilotScheduleOffset. Normal tick lag is tens of seconds; anything beyond
// this is a stale catch-up and should wait for the next configured slot
// instead of firing at an arbitrary activation time.
const maxAutopilotScheduleLateness = 5 * time.Minute

// AutopilotScheduleDispatcher is the narrow contract this job needs
// from service.AutopilotService. Defined here so unit tests in this
// package (and the cmd/server integration tests) can stub it without
// pulling in the rest of the service layer.
type AutopilotScheduleDispatcher interface {
	DispatchAutopilotForPlan(
		ctx context.Context,
		autopilot db.Autopilot,
		triggerID pgtype.UUID,
		source string,
		payload []byte,
		plannedAt time.Time,
	) (*db.AutopilotRun, error)
}

// AutopilotScheduleDispatchJob returns the JobSpec that drives
// scheduled Autopilot dispatch through the existing scheduler +
// sys_cron_executions lease infrastructure. Replaces the legacy
// cmd/server/autopilot_scheduler.go goroutine (MUL-3551).
//
// Design highlights:
//
//   - Each enabled schedule trigger is its own scope
//     (scope_kind = "autopilot_trigger", scope_id = trigger.id).
//   - plan_time is a canonical UTC cron occurrence computed from the
//     trigger's cron expression + timezone against DB time. The
//     PlansForScope hook enumerates occurrences in (lastPlan, dbNow]
//     and returns only the most recent one (collapsing missed fires —
//     same policy as the legacy goroutine).
//   - The handler calls AutopilotService.DispatchAutopilotForPlan, which
//     is itself idempotent on (trigger_id, planned_at) via the partial
//     unique index from migration 124. Together with the
//     sys_cron_executions unique key on (job, scope, plan_time), the
//     same planned occurrence cannot produce duplicate runs even under
//     stale-steal retries.
//
// Restart semantics:
//
//   - Triggers are recovered from the autopilot_trigger table on the
//     next tick — no in-memory timer table is maintained. The
//     scope provider runs every tick and re-derives the eligible set
//     from `kind='schedule' AND enabled AND a.status='active'`.
//   - If the previous incarnation crashed after claiming a plan_time
//     but before writing terminal status, the stale-lease sweep in
//     manager.runJob promotes that row to FAILED with
//     error_code='stale_timeout'. AllowStaleReentry=true +
//     attempts < MaxAttempts lets the next tick steal the lease and
//     re-enter dispatch — DispatchAutopilotForPlan's idempotent lookup
//     then returns the already-created run rather than duplicating it.
//
// jitter spreads triggers that fire at minute 0 or 30: each one is
// dispatched a fixed offset in [0, jitter) after its plan_time (see
// autopilotScheduleOffset). Zero dispatches every trigger at its plan_time.
func AutopilotScheduleDispatchJob(
	pool *pgxpool.Pool,
	queries *db.Queries,
	dispatcher AutopilotScheduleDispatcher,
	jitter time.Duration,
) JobSpec {
	cache := newAutopilotScheduleCache()

	return JobSpec{
		Name:              JobNameAutopilotScheduleDispatch,
		Cadence:           0, // hook-driven; cron expressions are arbitrary
		ScheduleDelay:     0,
		CatchUpMode:       CatchUpLatestOnly, // ignored when hook is set, but documents intent
		CatchUpWindow:     24 * time.Hour,
		RunTimeout:        2 * time.Minute,
		StaleTimeout:      5 * time.Minute,
		HeartbeatInterval: 30 * time.Second,
		AllowStaleReentry: true,
		MaxAttempts:       3,
		RetryBackoff: []time.Duration{
			1 * time.Minute,
			5 * time.Minute,
			15 * time.Minute,
		},
		// Belt-and-suspenders: 5 plan_times is more than CatchUpLatestOnly
		// ever needs; the cap matters only if a future caller flips the
		// hook to every_plan semantics.
		MaxPlansPerTick: 5,

		prefilterIdleScopes: true,
		Scopes:              autopilotScopes(pool, queries, cache),
		PlansForScope:       autopilotPlansForScope(cache, jitter),
		Handler:             autopilotHandler(queries, dispatcher),
	}
}

// autopilotTriggerConfig is the per-tick view of one trigger that the
// planner hook needs (cron + timezone + calendar + bootstrap floor).
type autopilotTriggerConfig struct {
	TriggerID      string
	CronExpression string
	Timezone       string
	// Calendar is autopilot_trigger.calendar ("none", "workday" or
	// "holiday"). With a non-none kind the planner filters candidate
	// occurrences through the holiday arrangement, so a statutory holiday
	// plans no dispatch while an adjusted working weekend plans one even
	// though the stored cron's day-of-week text would never produce it.
	Calendar          string
	Exclusions        service.WeeklyExclusions
	CreatedAt         time.Time
	ScheduleChangedAt time.Time
	// LastFiredAt is autopilot_trigger.last_fired_at; zero if the
	// trigger has never fired (or under no scheduler so far). Used by
	// the planner hook to anchor cold-start enumeration so that
	// occurrences which have already been processed (e.g. by the
	// legacy goroutine pre-migration, or by a prior incarnation of
	// this process pre-restart) are not replayed.
	LastFiredAt time.Time
	// QuietHours is the resolved effective quiet-hours window (per-autopilot
	// override or workspace default). Scheduled occurrences inside quiet hours
	// are deferred to the end of the quiet window instead of dropped.
	QuietHours service.CheckinQuietHours
}

// autopilotScheduleCache holds the per-tick map of trigger configs.
// The scope provider rewrites it at the top of each tick; the planner
// hook reads it once per scope. Reader-writer synchronisation lets us
// safely add parallel per-scope planning in the future.
type autopilotScheduleCache struct {
	mu       sync.RWMutex
	triggers map[string]autopilotTriggerConfig
}

func newAutopilotScheduleCache() *autopilotScheduleCache {
	return &autopilotScheduleCache{triggers: make(map[string]autopilotTriggerConfig)}
}

func (c *autopilotScheduleCache) replace(next map[string]autopilotTriggerConfig) {
	c.mu.Lock()
	c.triggers = next
	c.mu.Unlock()
}

func (c *autopilotScheduleCache) get(id string) (autopilotTriggerConfig, bool) {
	c.mu.RLock()
	v, ok := c.triggers[id]
	c.mu.RUnlock()
	return v, ok
}

// autopilotScopes lists every schedule trigger eligible to fire this
// tick and populates the cache used by the planner hook. Disabled
// triggers and paused/archived autopilots fall out naturally because
// the SQL filter excludes them.
func autopilotScopes(
	pool *pgxpool.Pool,
	queries *db.Queries,
	cache *autopilotScheduleCache,
) ScopeProvider {
	_ = pool // reserved for future tx-bounded reads
	return func(ctx context.Context, now time.Time) ([]Scope, error) {
		rows, err := queries.ListSchedulableAutopilotTriggers(ctx)
		if err != nil {
			return nil, fmt.Errorf("autopilot scope: list schedulable triggers: %w", err)
		}
		next := make(map[string]autopilotTriggerConfig, len(rows))
		scopes := make([]Scope, 0, len(rows))
		for _, r := range rows {
			id := util.UUIDToString(r.ID)
			if id == "" {
				continue
			}
			tz := DefaultAutopilotScheduleTimezone
			if r.Timezone.Valid && r.Timezone.String != "" {
				tz = r.Timezone.String
			}
			// Treat any unknown or empty calendar value as none so a drifted
			// row degrades to the plain cron instead of disappearing.
			calendar := "none"
			if service.IsValidCalendarKind(r.Calendar) && r.Calendar != "none" {
				calendar = r.Calendar
			}
			cron := ""
			if r.CronExpression.Valid {
				cron = r.CronExpression.String
			}
			if cron == "" {
				continue
			}
			createdAt := time.Time{}
			if r.CreatedAt.Valid {
				createdAt = r.CreatedAt.Time.UTC()
			}
			lastFiredAt := time.Time{}
			if r.LastFiredAt.Valid {
				lastFiredAt = r.LastFiredAt.Time.UTC()
			}
			var changedAt time.Time
			if r.ScheduleChangedAt.Valid {
				changedAt = r.ScheduleChangedAt.Time.UTC()
			}
			wsQuiet := service.ParseWorkspaceAutomationSettings(r.WorkspaceSettings).QuietHours
			effQuiet, _ := service.ResolveEffectiveQuietHours(r.QuietHours, wsQuiet)
			next[id] = autopilotTriggerConfig{
				TriggerID:         id,
				CronExpression:    cron,
				Timezone:          tz,
				Calendar:          calendar,
				Exclusions:        service.WeeklyExclusions{ExcludeHolidays: r.ExcludeHolidays, ExcludeSwapWorkdays: r.ExcludeSwapWorkdays},
				CreatedAt:         createdAt,
				ScheduleChangedAt: changedAt,
				LastFiredAt:       lastFiredAt,
				QuietHours:        effQuiet,
			}
			scopes = append(scopes, Scope{Kind: ScopeKindAutopilotTrigger, ID: id})
		}
		cache.replace(next)
		return scopes, nil
	}
}

// autopilotPlansForScope returns the PlansForScope hook that computes
// the cron occurrences in (lastPlan, dbNow] that are still inside the
// dispatch-lateness window, and keeps only the most recent one.
// The latest-only collapse prevents a long outage from replaying every
// missed slot; the lateness guard prevents a paused / newly eligible
// trigger from firing hours after its configured time.
//
// Retry-eligible state is handled specially: when the most recent
// stored plan_time is a FAILED row with attempts remaining and
// next_retry_at <= now, the hook returns THAT plan_time unchanged so
// tryClaim's FAILED-with-retry branch can fire. Without this branch,
// the half-open (latest.PlanTime, now] enumeration below would skip
// past the failed bucket and the occurrence would be lost — the
// canonical bug from the #4444 review where a claim+crash sequence
// could leak a scheduled occurrence (MUL-3551 acceptance ③).
//
// A trigger with a non-zero autopilotScheduleOffset is planned against a
// clock that runs offset behind `now`: an occurrence becomes due offset
// after its plan_time, and the lateness window is measured from then. The
// returned plan_time is still the cron occurrence itself, so the
// sys_cron_executions and autopilot_run idempotency keys do not change.
func autopilotPlansForScope(cache *autopilotScheduleCache, jitter time.Duration) func(
	ctx context.Context, scope Scope, now time.Time, latest LatestPlanInfo,
) ([]time.Time, error) {
	// Embedded calendar updates take effect on restart. Never replay dates
	// predating this scheduler instance when new exclusions depend on that
	// data.
	startedAt := time.Now()
	return func(ctx context.Context, scope Scope, now time.Time, latest LatestPlanInfo) ([]time.Time, error) {
		cfg, ok := cache.get(scope.ID)
		if !ok {
			// Trigger disappeared between scope-list and plan-compute,
			// or was filtered out. Nothing to plan — silent no-op is
			// correct.
			return nil, nil
		}

		// Retry path: the manager's stale-lease sweep has already
		// promoted any abandoned RUNNING row to FAILED. If that
		// FAILED row still has attempts remaining and its
		// next_retry_at has passed, the same plan_time is eligible
		// for another claim. tryClaim's retry-from-FAILED branch only
		// fires when the planner returns that exact plan_time, so we
		// MUST surface it here — moving forward to a newer occurrence
		// would strand the FAILED row at attempt < max_attempts
		// forever and leak the missed dispatch.
		if latest.RetryEligible(now) {
			return []time.Time{latest.PlanTime}, nil
		}

		// Anchor selection — three cases, in order:
		//
		//   1. `latest.Found`: this trigger has at least one
		//      sys_cron_executions row written by the new scheduler.
		//      Resume strictly after the most recent plan_time.
		//
		//   2. `cfg.LastFiredAt` is set: the trigger has been fired
		//      before, either by the legacy goroutine pre-migration
		//      or by a previous incarnation of this process. Resume
		//      strictly after the last successful fire so we do not
		//      replay an already-handled occurrence. This is the case
		//      that produced the post-deploy spurious-fire reported
		//      on MUL-3551 dev: without it, a trigger that fired at
		//      Mon 17:10 under the legacy code would be enumerated
		//      again the moment the new scheduler took over, because
		//      the (created_at, now] half-open interval still
		//      contained Mon 17:10.
		//
		//   3. Brand-new trigger that has never fired: anchor on
		//      created_at so only occurrences after the trigger
		//      existed are enumerated.
		//
		// Each case feeds into a final floor at the lateness window.
		var after time.Time
		switch {
		case latest.Found:
			after = latest.PlanTime
		case !cfg.LastFiredAt.IsZero():
			after = cfg.LastFiredAt
		default:
			after = cfg.CreatedAt
		}
		// The current cron and timezone cannot create new occurrences before
		// they took effect. Already claimed retries are handled above.
		if cfg.ScheduleChangedAt.After(after) {
			after = cfg.ScheduleChangedAt
		}
		dueBy := now.Add(-autopilotScheduleOffset(cfg.TriggerID, cfg.CronExpression, jitter))
		// Enumerate only dispatchable history so the 1024-entry cap cannot
		// hide recent occurrences after a long pause. Subtract 1ns because
		// enumeration excludes `after`, but the lateness bound is inclusive.
		windowFloor := dueBy.Add(-maxAutopilotScheduleLateness)
		rawAfter := after
		if rawAfter.Before(windowFloor) {
			rawAfter = windowFloor.Add(-time.Nanosecond)
		}

		if cfg.Exclusions.Enabled() && after.Before(startedAt) {
			after = startedAt
		}
		if rawAfter.Before(after) {
			rawAfter = after
		}
		occs, err := planOccurrencesForTrigger(cfg, rawAfter, dueBy)
		if err != nil {
			return nil, fmt.Errorf("autopilot plans: cron eval for trigger %s: %w", scope.ID, err)
		}

		var latestDue time.Time
		// CatchUpLatestOnly: pick the newest occurrence whose effective run
		// time (after quiet-hours deferral) is due and strictly after `after`.
		for i := len(occs) - 1; i >= 0; i-- {
			eff := cfg.QuietHours.Next(occs[i])
			if eff.After(dueBy) || !eff.After(after) || isAutopilotSchedulePlanStale(dueBy, eff) {
				continue
			}
			latestDue = eff
			break
		}

		// Quiet-hours deferral: if a quiet window ended within the lateness
		// window [windowFloor, dueBy] and at least one raw cron occurrence fell
		// inside that quiet window strictly after `after`, defer that backlog to
		// a single catch-up run at the quiet window's end timestamp.
		if cfg.QuietHours.Enabled {
			if qStart, qEnd, ok := cfg.QuietHours.WindowEndingIn(windowFloor, dueBy); ok {
				if qEnd.After(after) && !isAutopilotSchedulePlanStale(dueBy, qEnd) && (latestDue.IsZero() || qEnd.After(latestDue)) {
					searchAfter := qStart.Add(-time.Nanosecond)
					if after.After(searchAfter) {
						searchAfter = after
					}
					var firstOcc time.Time
					var err error
					if cfg.Calendar != service.CalendarNone || cfg.Exclusions.Enabled() {
						firstOcc, err = service.NextOccurrenceWithCalendar(cfg.CronExpression, cfg.Timezone, cfg.Calendar, searchAfter, cfg.Exclusions)
					} else {
						firstOcc, err = service.NextOccurrenceAfterUTC(cfg.CronExpression, cfg.Timezone, searchAfter)
					}
					if err != nil {
						return nil, fmt.Errorf("autopilot plans: quiet deferral eval for trigger %s: %w", scope.ID, err)
					}
					if !firstOcc.IsZero() && firstOcc.Before(qEnd) {
						latestDue = qEnd
					}
				}
			}
		}

		if latestDue.IsZero() {
			return nil, nil
		}
		return []time.Time{latestDue}, nil
	}
}

// autopilotScheduleOffset is how long after each cron occurrence a trigger
// is dispatched (MUL-11402). Schedules are commonly written for minute 0 or 30
// ("0 9 * * *", "*/30 * * * *"), so dispatching them exactly on time starts
// all of their runs in the same scheduler tick. A trigger whose cron fires
// at minute 0 or 30 gets an offset in [0, jitter) derived from its ID —
// stable across ticks, restarts, and replicas — and every other trigger
// keeps running on time, which leaves a minute other than 0 or 30 as the way
// to ask for an exact start.
func autopilotScheduleOffset(triggerID, cronExpr string, jitter time.Duration) time.Duration {
	if jitter <= 0 || !service.CronFiresOnHourOrHalfHour(cronExpr) {
		return 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(triggerID))
	return time.Duration(h.Sum64() % uint64(jitter))
}

func isAutopilotSchedulePlanStale(now, planTime time.Time) bool {
	return now.Sub(planTime) > maxAutopilotScheduleLateness
}

// planOccurrencesForTrigger enumerates the occurrences a trigger may plan in
// (after, now]. Triggers without a calendar filter use the plain cron
// enumeration; calendar-filtered ones run the same half-open window through
// the holiday arrangement, so a statutory holiday produces no plan and an
// adjusted working weekend produces one regardless of the stored dow text.
func planOccurrencesForTrigger(
	cfg autopilotTriggerConfig, after, now time.Time,
) ([]time.Time, error) {
	if (cfg.Calendar == "" || cfg.Calendar == service.CalendarNone) && !cfg.Exclusions.Enabled() {
		return service.NextOccurrencesUTC(cfg.CronExpression, cfg.Timezone, after, now)
	}
	occs, err := service.CalendarOccurrencesUntil(
		cfg.CronExpression, cfg.Timezone, normalizeStoredCalendar(cfg.Calendar), after, now, cfg.Exclusions)
	if err != nil {
		return nil, err
	}
	plans := make([]time.Time, 0, len(occs))
	for _, occ := range occs {
		plans = append(plans, occ.At)
	}
	return plans, nil
}

// autopilotHandler dispatches one (trigger, planTime) attempt and
// returns the lease-affecting outcome. It re-loads the trigger +
// autopilot inside the handler so a between-tick state change (e.g.
// trigger disabled, autopilot paused) takes effect immediately
// without waiting for the next scope-list.
func autopilotHandler(
	queries *db.Queries,
	dispatcher AutopilotScheduleDispatcher,
) Handler {
	return func(ctx context.Context, in HandlerInput) (HandlerResult, error) {
		triggerID, err := parseScopeUUID(in.Scope.ID)
		if err != nil {
			return HandlerResult{}, fmt.Errorf("autopilot handler: scope id is not a valid uuid: %w", err)
		}

		trigger, err := queries.GetAutopilotTrigger(ctx, triggerID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				// Trigger was deleted between scope-list and run.
				// A SUCCESS row in sys_cron_executions for a vanished
				// trigger is fine — there is nothing to dispatch and
				// no future tick will return this scope.
				return HandlerResult{RowsAffected: 0, Result: map[string]any{
					"skipped_reason": "trigger_not_found",
				}}, nil
			}
			return HandlerResult{}, fmt.Errorf("load trigger: %w", err)
		}
		if !trigger.Enabled || trigger.Kind != "schedule" {
			return HandlerResult{RowsAffected: 0, Result: map[string]any{
				"skipped_reason": "trigger_disabled",
			}}, nil
		}

		autopilot, err := queries.GetAutopilot(ctx, trigger.AutopilotID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return HandlerResult{RowsAffected: 0, Result: map[string]any{
					"skipped_reason": "autopilot_not_found",
				}}, nil
			}
			return HandlerResult{}, fmt.Errorf("load autopilot: %w", err)
		}
		if autopilot.Status != "active" {
			return HandlerResult{RowsAffected: 0, Result: map[string]any{
				"skipped_reason": "autopilot_inactive",
				"status":         autopilot.Status,
			}}, nil
		}

		// Respect effective quiet hours (per-autopilot override or workspace default)
		// as a race-condition guard when quiet hours are updated between scope-list
		// and handler execution. Manual runs and webhook triggers are unaffected.
		var wsQuiet *service.CheckinQuietHours
		if ws, wsErr := queries.GetWorkspace(ctx, autopilot.WorkspaceID); wsErr == nil {
			wsQuiet = service.ParseWorkspaceAutomationSettings(ws.Settings).QuietHours
		}
		effQuiet, _ := service.ResolveEffectiveQuietHours(autopilot.QuietHours, wsQuiet)
		tz := DefaultAutopilotScheduleTimezone
		if trigger.Timezone.Valid && trigger.Timezone.String != "" {
			tz = trigger.Timezone.String
		}
		if quiet, quietEnd := effQuiet.Boundary(in.PlanTime); quiet {
			_ = queries.SetTriggerNextRunOnly(ctx, db.SetTriggerNextRunOnlyParams{
				ID:        trigger.ID,
				NextRunAt: pgtype.Timestamptz{Time: quietEnd, Valid: !quietEnd.IsZero()},
			})
			return HandlerResult{RowsAffected: 0, Result: map[string]any{
				"skipped_reason": "quiet_hours",
			}}, nil
		}

		run, err := dispatcher.DispatchAutopilotForPlan(
			ctx, autopilot, trigger.ID, "schedule", nil, in.PlanTime,
		)
		if err != nil {
			return HandlerResult{}, fmt.Errorf("dispatch for plan: %w", err)
		}

		if next, ok := advancedNextRunWithCalendarAndQuietHours(trigger.CronExpression.String, tz, normalizeStoredCalendar(trigger.Calendar), in.PlanTime, time.Now(), effQuiet, service.WeeklyExclusions{ExcludeHolidays: trigger.ExcludeHolidays, ExcludeSwapWorkdays: trigger.ExcludeSwapWorkdays}); ok {
			// The zero time means the cron has no further occurrence the
			// library can find; store NULL rather than year 0001.
			_ = queries.AdvanceTriggerNextRun(ctx, db.AdvanceTriggerNextRunParams{
				ID:        trigger.ID,
				NextRunAt: pgtype.Timestamptz{Time: next, Valid: !next.IsZero()},
			})
		} else {
			_ = queries.TouchAutopilotTriggerFiredAt(ctx, trigger.ID)
		}

		return HandlerResult{
			RowsAffected: 1,
			Result: map[string]any{
				"run_id":     util.UUIDToString(run.ID),
				"run_status": run.Status,
			},
		}, nil
	}
}

// advancedNextRun computes the display-only next_run_at value to write
// after a schedule trigger fires at planTime. It evaluates the cron on the
// app local clock (`now`, normally time.Now()) but anchors at
// max(now, planTime), so the result is always strictly after the slot that
// just fired — even when this app instance's clock lags the DB clock that
// judged the plan due. Without that floor a sub-second-late local clock
// could recompute the same slot and the next_run_at staleness bug
// (MUL-3749) would reappear at the top-of-period boundary. Calendar-filtered
// triggers evaluate through the arrangement so the column never points at a
// day the dispatcher would skip. Returns ok=false when the cron/timezone
// fail to parse or nothing runs ahead (the holiday kind past coverage),
// signalling the caller to fall back to a last_fired_at-only bump.
func advancedNextRun(cronExpr, timezone, calendar string, planTime, now time.Time, exclusions ...service.WeeklyExclusions) (time.Time, bool) {
	anchor := now
	if planTime.After(anchor) {
		anchor = planTime
	}
	var next time.Time
	var err error
	if (calendar == "" || calendar == service.CalendarNone) && (len(exclusions) == 0 || !exclusions[0].Enabled()) {
		next, err = service.NextOccurrenceAfterUTC(cronExpr, timezone, anchor)
	} else {
		next, err = service.NextOccurrenceWithCalendar(cronExpr, timezone, normalizeStoredCalendar(calendar), anchor, exclusions...)
	}
	if err != nil {
		return time.Time{}, false
	}
	if next.IsZero() {
		// New exclusion rules must clear the display after their last covered run.
		return time.Time{}, len(exclusions) > 0 && exclusions[0].Enabled()
	}
	return next, true
}

// advancedNextRunWithQuietHours computes the next effective run time after
// max(now, planTime) using the same quiet-hours deferral rule as the scheduler
// (any occurrence inside quiet hours defers to the end of that quiet window).
func advancedNextRunWithQuietHours(cronExpr, timezone string, planTime, now time.Time, quietHours service.CheckinQuietHours) (time.Time, bool) {
	return advancedNextRunWithCalendarAndQuietHours(cronExpr, timezone, service.CalendarNone, planTime, now, quietHours)
}

// advancedNextRunWithCalendarAndQuietHours composes calendar/exclusion filtering
// with quiet-hours deferral when advancing a trigger's display-only next_run_at.
func advancedNextRunWithCalendarAndQuietHours(cronExpr, timezone, calendar string, planTime, now time.Time, quietHours service.CheckinQuietHours, exclusions ...service.WeeklyExclusions) (time.Time, bool) {
	next, ok := advancedNextRun(cronExpr, timezone, calendar, planTime, now, exclusions...)
	if !ok || next.IsZero() || !quietHours.Enabled {
		return next, ok
	}
	return quietHours.Next(next), true
}

// normalizeStoredCalendar maps a stored calendar value onto the known kinds;
// empty or drifted values read as none so the display advance degrades to
// the plain cron instead of stalling.
func normalizeStoredCalendar(calendar string) string {
	if service.IsValidCalendarKind(calendar) && calendar != "none" {
		return calendar
	}
	return service.CalendarNone
}

// parseScopeUUID converts a scope.ID string back into pgtype.UUID.
// We accept both the standard hyphenated form and the unhyphenated
// raw 32-hex form to keep the contract forgiving.
func parseScopeUUID(s string) (pgtype.UUID, error) {
	var u pgtype.UUID
	if err := u.Scan(s); err != nil {
		return pgtype.UUID{}, err
	}
	if !u.Valid {
		return pgtype.UUID{}, errors.New("invalid uuid")
	}
	return u, nil
}
