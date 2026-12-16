package service

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// TestRetryBackoffLadder pins the shape of retryDelayForAttempt: the first
// retry is immediate, every later one doubles from retryBackoffBase, and the
// doubling stops at retryBackoffCap.
//
// Table-driven over attempts rather than over reasons because the ladder is ONE
// policy — what a reason buys is attempts (retryAttemptCeiling), not a different
// curve — with runtime_offline as the single documented exception, since its
// fire_at is a state marker for the heartbeat gate rather than a backoff.
func TestRetryBackoffLadder(t *testing.T) {
	const (
		rateLimit = string(taskfailure.ReasonAgentProviderCapacityOrRateLimit)
		provNet   = string(taskfailure.ReasonAgentProviderNetwork)
		offline   = string(taskfailure.ReasonRuntimeOffline)
	)

	cases := []struct {
		name          string
		reason        string
		failedAttempt int32
		want          time.Duration
	}{
		{"generic transient: first retry is immediate", rateLimit, 1, 0},
		{"generic transient: second retry waits the base", rateLimit, 2, retryBackoffBase},
		{"generic transient: third retry doubles", rateLimit, 3, 2 * retryBackoffBase},
		{"generic transient: fourth retry doubles again", rateLimit, 4, 4 * retryBackoffBase},
		{"generic transient: fifth retry is the last on the curve", rateLimit, 5, 8 * retryBackoffBase},
		{"generic transient: sixth retry hits the cap", rateLimit, 6, retryBackoffCap},
		{"generic transient: the cap holds however long the chain", rateLimit, 40, retryBackoffCap},
		{"every other retryable reason shares the ladder (timeout)", "timeout", 3, 2 * retryBackoffBase},
		{"every other retryable reason shares the ladder (runtime_recovery)", "runtime_recovery", 2, retryBackoffBase},
		{"provider_network shares the ladder", provNet, 2, retryBackoffBase},
		// runtime_offline: deferred from the first failure and never grows — the
		// heartbeat gate, not the clock, decides when it may run.
		{"runtime_offline is a fixed marker", offline, 1, runtimeOfflineRetryDeferral},
		{"runtime_offline marker does not grow", offline, 3, runtimeOfflineRetryDeferral},
		{"runtime_offline marker does not grow at the end of a long chain", offline, 12, runtimeOfflineRetryDeferral},
	}
	for _, tc := range cases {
		if got := retryDelayForAttempt(tc.reason, tc.failedAttempt); got != tc.want {
			t.Errorf("%s: retryDelayForAttempt(%q, %d) = %s, want %s",
				tc.name, tc.reason, tc.failedAttempt, got, tc.want)
		}
	}
}

// TestRetryBackoffLadderIsMonotonicCappedAndDeterministic guards the properties
// a future edit is most likely to break while every individual row above still
// passes. The wait must never shrink as attempts accumulate (a shrinking ladder
// hammers the provider harder the longer it misbehaves), must never exceed the
// cap (past that the retry is no longer a retry, it is a stalled task), and must
// depend on nothing but its two arguments so two servers schedule the same
// failure identically.
func TestRetryBackoffLadderIsMonotonicCappedAndDeterministic(t *testing.T) {
	ladderReasons := []string{
		string(taskfailure.ReasonTimeout),
		string(taskfailure.ReasonRuntimeRecovery),
		"codex_semantic_inactivity",
		string(taskfailure.ReasonSkillBundleUnavailable),
		string(taskfailure.ReasonAgentProviderNetwork),
		string(taskfailure.ReasonAgentProviderCapacityOrRateLimit),
		string(taskfailure.ReasonAgentProviderServerError),
	}
	for _, reason := range ladderReasons {
		previous := time.Duration(-1)
		for attempt := int32(1); attempt <= 20; attempt++ {
			delay := retryDelayForAttempt(reason, attempt)
			if delay < 0 {
				t.Fatalf("%q attempt %d: negative delay %s", reason, attempt, delay)
			}
			if delay > retryBackoffCap {
				t.Fatalf("%q attempt %d: %s exceeds the %s cap", reason, attempt, delay, retryBackoffCap)
			}
			if delay < previous {
				t.Fatalf("%q attempt %d: %s is shorter than attempt %d's %s", reason, attempt, delay, attempt-1, previous)
			}
			previous = delay
			if again := retryDelayForAttempt(reason, attempt); again != delay {
				t.Fatalf("%q attempt %d is not deterministic: %s then %s", reason, attempt, delay, again)
			}
		}
	}

	// runtime_offline sits outside the ladder, but it must still be positive at
	// every attempt: a zero delay would create a 'queued' child that an offline
	// runtime is allowed to try to claim, which is the state marker's whole job.
	for attempt := int32(1); attempt <= 5; attempt++ {
		got := retryDelayForAttempt(string(taskfailure.ReasonRuntimeOffline), attempt)
		if got <= 0 || got > retryBackoffCap {
			t.Errorf("runtime_offline attempt %d: %s, want a positive delay within the cap", attempt, got)
		}
	}
}

// TestRetryEligibleCoversTransientProviderRejections pins the widened allowlist
// at the gate both retry paths share (FailTask's in-transaction retry and the
// orphan sweeper's MaybeRetryFailedTask). A rate limit is worth four attempts
// because it clears on its own; a 5xx gets three, per the taxonomy's "short
// backoff", because one that survives two attempts means the provider is down.
func TestRetryEligibleCoversTransientProviderRejections(t *testing.T) {
	rateLimit := string(taskfailure.ReasonAgentProviderCapacityOrRateLimit)
	serverErr := string(taskfailure.ReasonAgentProviderServerError)

	withIssue := func(attempt, max int32) db.AgentTaskQueue {
		return db.AgentTaskQueue{
			Attempt:     attempt,
			MaxAttempts: max,
			IssueID:     pgtype.UUID{Bytes: [16]byte{1}, Valid: true},
		}
	}

	cases := []struct {
		name    string
		reason  string
		task    db.AgentTaskQueue
		want    bool
		because string
	}{
		{"rate limit first failure retries", rateLimit, withIssue(1, 2), true,
			"a transient rejection with budget left"},
		{"rate limit third failure still retries", rateLimit, withIssue(3, 2), true,
			"the ceiling is 4, not the column's 2"},
		{"rate limit stops at its ceiling", rateLimit, withIssue(providerCapacityOrRateLimitMaxAttempts, 2), false,
			"attempt == ceiling"},
		{"rate limit with retry disabled never retries", rateLimit, withIssue(1, 1), false,
			"max_attempts=1 disables auto-retry"},
		{"server error first failure retries", serverErr, withIssue(1, 2), true,
			"a 5xx is transient too"},
		{"server error second failure still retries", serverErr, withIssue(2, 2), true,
			"the ceiling is 3"},
		{"server error stops at its ceiling", serverErr, withIssue(providerServerErrorMaxAttempts, 2), false,
			"attempt == ceiling"},
		{"server error honours a larger configured budget", serverErr, withIssue(3, 5), true,
			"the ceiling only widens; it never truncates the column"},
		{"server error with retry disabled never retries", serverErr, withIssue(1, 1), false,
			"max_attempts=1 disables auto-retry"},
	}
	for _, tc := range cases {
		if got := retryEligible(tc.reason, tc.task); got != tc.want {
			t.Errorf("retryEligible(%q, attempt=%d/max=%d) = %v, want %v (%s)",
				tc.reason, tc.task.Attempt, tc.task.MaxAttempts, got, tc.want, tc.because)
		}
	}

	// The guards the widening must not have loosened: no context to report the
	// retry into, or an autopilot run that owns its own cadence.
	t.Run("no issue, chat or doc context", func(t *testing.T) {
		task := db.AgentTaskQueue{Attempt: 1, MaxAttempts: 2}
		if retryEligible(rateLimit, task) {
			t.Error("a task with nowhere to report its retry must not be retried")
		}
	})
	t.Run("autopilot run", func(t *testing.T) {
		task := withIssue(1, 2)
		task.AutopilotRunID = pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
		if retryEligible(rateLimit, task) {
			t.Error("autopilot owns its own retry cadence")
		}
	})
}

// TestNonTransientReasonsStayOffTheAllowlist is the regression guard for the
// widening. Every reason here is one pkg/taskfailure/failure.go marks as needing
// a human, a top-up, a fresh session or a different request; each is checked
// with an ample budget and a real issue link so the only thing that can keep it
// out is the allowlist itself.
func TestNonTransientReasonsStayOffTheAllowlist(t *testing.T) {
	for _, tc := range []struct {
		reason  taskfailure.Reason
		because string
	}{
		{taskfailure.ReasonAgentProviderQuotaLimit, "the account has to be topped up"},
		{taskfailure.ReasonAgentContextOverflow, "not retryable on the same session"},
		{taskfailure.ReasonAgentProviderAuthOrAccess, "the user has to re-authenticate"},
		{taskfailure.ReasonAgentProviderContentFilter, "the same request gets the same verdict"},
		{taskfailure.ReasonEnvironmentPrepareFailed, "the host reproduces the failure"},
		{taskfailure.ReasonLocalDirectoryMissing, "the user has to restore the folder"},
		{taskfailure.ReasonRuntimeCLITimeout, "the local stall reproduces identically"},
	} {
		reason := string(tc.reason)
		if retryableReasons[reason] {
			t.Errorf("retryableReasons[%q] = true, want false: %s", reason, tc.because)
		}
		task := db.AgentTaskQueue{
			Attempt:     1,
			MaxAttempts: 10,
			IssueID:     pgtype.UUID{Bytes: [16]byte{1}, Valid: true},
		}
		if retryEligible(reason, task) {
			t.Errorf("retryEligible(%q) = true, want false: %s", reason, tc.because)
		}
	}
}

// TestFailTaskRateLimitRetryBacksOffThenPromotes is the end-to-end half of the
// widening: a provider rejection the taxonomy calls transient now produces a
// retry child at all, that child records the widened budget, and its fire_at
// makes it a 'deferred' row that promotion (not the fail) releases.
//
// Every assertion is scoped to this test's own parent row: this package shares
// one database, so counting retry children globally would read other tests'
// fixtures as this one's.
func TestFailTaskRateLimitRetryBacksOffThenPromotes(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	workspaceID, userID, agentID, issueID := seedAttributionFixture(t, pool)
	fx := testutil.New(pool, workspaceID, userID)
	svc := NewTaskService(q, pool, nil, events.New())

	var runtimeID string
	fx.QueryRow(t, `SELECT runtime_id::text FROM agent WHERE id = $1`, agentID).Scan(&runtimeID)

	// Failing on the second attempt is where a reason's backoff first applies:
	// the first retry is immediate, every later one is spaced out.
	parentID := fx.Task(t, agentID, testutil.Cols{
		"runtime_id":   runtimeID,
		"issue_id":     issueID,
		"status":       "running",
		"attempt":      2,
		"max_attempts": 2,
	})
	fx.Cleanup(t, `DELETE FROM agent_task_queue WHERE parent_task_id = $1`, parentID)

	if _, err := svc.FailTask(ctx, util.MustParseUUID(parentID), "API Error: 429 rate limited",
		"src-session", "/tmp/src-workdir", "",
		string(taskfailure.ReasonAgentProviderCapacityOrRateLimit), false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}

	var (
		childID                string
		childStatus            string
		childAttempt, childMax int32
		childSession           pgtype.Text
		fireAtSecondsFromNow   float64
	)
	fx.QueryRow(t, `
		SELECT id::text, status, attempt, max_attempts, session_id,
		       EXTRACT(epoch FROM (fire_at - now()))
		FROM agent_task_queue WHERE parent_task_id = $1`, parentID).
		Scan(&childID, &childStatus, &childAttempt, &childMax, &childSession, &fireAtSecondsFromNow)

	if n := fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE parent_task_id = $1`, parentID); n != 1 {
		t.Fatalf("retry children = %d, want exactly one", n)
	}
	if childStatus != "deferred" {
		t.Fatalf("child status = %q, want deferred: a second retry is backed off, not immediate", childStatus)
	}
	if childAttempt != 3 || childMax != providerCapacityOrRateLimitMaxAttempts {
		t.Errorf("child = attempt %d / max_attempts %d, want 3/%d (self-consistent widened budget)",
			childAttempt, childMax, providerCapacityOrRateLimitMaxAttempts)
	}
	// Resume-safe: the retry continues the rate-limited turn instead of redoing
	// the work that already landed.
	if !childSession.Valid || childSession.String != "src-session" {
		t.Errorf("child session_id = %+v, want src-session", childSession)
	}
	// retryBackoffBase ± slack for the two clocks involved (the app stamps
	// fire_at, Postgres reports the delta).
	if fireAtSecondsFromNow < retryBackoffBase.Seconds()-5 ||
		fireAtSecondsFromNow > retryBackoffBase.Seconds()+5 {
		t.Errorf("fire_at is %.1fs out, want about %.0fs (retryBackoffBase)", fireAtSecondsFromNow, retryBackoffBase.Seconds())
	}

	// A deferred row is not claimable until promotion releases it, and promotion
	// is what turns the backoff into a run.
	fx.Exec(t, `UPDATE agent_task_queue SET fire_at = now() - interval '1 second' WHERE id = $1`, childID)
	if err := svc.PromoteDueDeferredTasksForRuntime(ctx, util.MustParseUUID(runtimeID)); err != nil {
		t.Fatalf("PromoteDueDeferredTasksForRuntime: %v", err)
	}
	var promotedStatus string
	fx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id = $1`, childID).Scan(&promotedStatus)
	if promotedStatus != "queued" {
		t.Errorf("child status after promotion = %q, want queued", promotedStatus)
	}
}
