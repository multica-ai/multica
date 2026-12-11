package scheduler

import (
	"context"
	"testing"
	"time"
)

// main only logs a registration error, so an invalid spec would silently stop
// the sweeper and with it the max-silence fallback.
func TestIssueNotifySweepJobIsValidAndGlobal(t *testing.T) {
	job := IssueNotifySweepJob(func(context.Context) (int, error) { return 0, nil })
	if err := job.validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if job.Cadence != 5*time.Minute {
		t.Fatalf("cadence = %s, want 5m", job.Cadence)
	}
	scopes, err := job.Scopes(context.Background(), time.Now())
	if err != nil {
		t.Fatalf("scopes: %v", err)
	}
	if len(scopes) != 1 || scopes[0] != ScopeGlobal {
		t.Fatalf("scopes = %v, want one global scope so one replica runs each bucket", scopes)
	}
}
