package scheduler

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// main only logs a registration error, so an invalid spec would silently stop
// queued-task expiry on every replica.
func TestQueuedTaskExpiryJobIsValidAndGlobal(t *testing.T) {
	job := QueuedTaskExpiryJob(func(context.Context) (int, error) { return 0, nil })
	if err := job.validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if job.Cadence != time.Minute {
		t.Fatalf("cadence = %s, want 1m", job.Cadence)
	}
	scopes, err := job.Scopes(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("scopes: %v", err)
	}
	if len(scopes) != 1 || scopes[0] != ScopeGlobal {
		t.Fatalf("scopes = %v, want one global scope so one replica runs each bucket", scopes)
	}
}

func TestQueuedTaskExpiryJobReportsRunResult(t *testing.T) {
	runErr := errors.New("expire failed")
	job := QueuedTaskExpiryJob(func(context.Context) (int, error) { return 3, runErr })
	res, err := job.Handler(context.Background(), HandlerInput{})
	if !errors.Is(err, runErr) {
		t.Fatalf("err = %v, want %v so the audit row records the failure", err, runErr)
	}
	if res.RowsAffected != 3 {
		t.Fatalf("rows affected = %d, want 3", res.RowsAffected)
	}
}

// Replicas ticking inside the same minute run the sweep once between them, and
// the next minute runs it again.
func TestQueuedTaskExpiryJobRunsOncePerMinuteAcrossReplicas(t *testing.T) {
	pool := integrationPool(t)
	var runs atomic.Int32
	job := QueuedTaskExpiryJob(func(context.Context) (int, error) {
		runs.Add(1)
		return 0, nil
	})
	job.Name = uniqueJobName(t, job.Name)
	t.Cleanup(func() { cleanupExecutions(t, pool, job.Name) })

	now, err := dbNow(t.Context(), pool)
	if err != nil {
		t.Fatalf("dbNow: %v", err)
	}
	minute := FloorPlan(now, time.Minute)

	// Each replica ticks twice a minute at the default 30-second interval.
	tickReplicas := func(minute time.Time) {
		var wg sync.WaitGroup
		for range 3 {
			m := NewManager(pool, Options{})
			wg.Go(func() {
				for _, offset := range []time.Duration{10 * time.Second, 40 * time.Second} {
					if err := m.runJob(t.Context(), &job, minute.Add(offset)); err != nil {
						t.Errorf("runJob: %v", err)
					}
				}
			})
		}
		wg.Wait()
	}

	tickReplicas(minute)
	if got := runs.Load(); got != 1 {
		t.Fatalf("runs in one minute = %d, want 1", got)
	}
	tickReplicas(minute.Add(time.Minute))
	if got := runs.Load(); got != 2 {
		t.Fatalf("runs after the next minute = %d, want 2", got)
	}
}
