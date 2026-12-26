package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"
)

// main only logs a registration error, so an invalid spec would silently stop
// delegated-failure recovery on every replica.
func TestDelegatedFailureRecoveryJobIsValidAndGlobal(t *testing.T) {
	job := DelegatedFailureRecoveryJob(func(context.Context) (int, error) { return 0, nil })
	if err := job.validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if job.Cadence != 5*time.Minute {
		t.Fatalf("cadence = %s, want 5m", job.Cadence)
	}
	if job.RunTimeout >= job.Cadence {
		t.Fatalf("run timeout = %s, want shorter than the %s cadence", job.RunTimeout, job.Cadence)
	}
	scopes, err := job.Scopes(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("scopes: %v", err)
	}
	if len(scopes) != 1 || scopes[0] != ScopeGlobal {
		t.Fatalf("scopes = %v, want one global scope so one replica runs each bucket", scopes)
	}
}

func TestDelegatedFailureRecoveryJobReportsRunResult(t *testing.T) {
	runErr := errors.New("dispatch failed")
	job := DelegatedFailureRecoveryJob(func(context.Context) (int, error) { return 3, runErr })
	res, err := job.Handler(context.Background(), HandlerInput{})
	if !errors.Is(err, runErr) {
		t.Fatalf("err = %v, want %v so the audit row records the failure", err, runErr)
	}
	if res.RowsAffected != 3 {
		t.Fatalf("rows affected = %d, want 3", res.RowsAffected)
	}
}
