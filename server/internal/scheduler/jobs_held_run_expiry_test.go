package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"
)

// main only logs a registration error, so an invalid spec would silently leave
// held runs waiting forever.
func TestHeldRunExpiryJobIsValidAndReportsItsRun(t *testing.T) {
	runErr := errors.New("expire failed")
	job := HeldRunExpiryJob(func(context.Context) (int, error) { return 3, runErr })
	if err := job.validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	scopes, err := job.Scopes(context.Background(), time.Now())
	if err != nil || len(scopes) != 1 || scopes[0] != ScopeGlobal {
		t.Fatalf("scopes = %v, %v, want one global scope", scopes, err)
	}
	res, err := job.Handler(context.Background(), HandlerInput{})
	if !errors.Is(err, runErr) || res.RowsAffected != 3 {
		t.Fatalf("handler = %+v, %v", res, err)
	}
}
