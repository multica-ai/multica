package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestClaimTaskAgentLookupError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cause   error
		message string
	}{
		{name: "missing agent", cause: pgx.ErrNoRows, message: "agent not found"},
		{name: "agent lock timeout", cause: context.DeadlineExceeded, message: "lock agent for task claim"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readErr := fmt.Errorf("get agent: %w", tt.cause)
			svc := TaskService{Queries: db.New(scanErrDBTX{err: readErr})}
			_, err := svc.ClaimTask(t.Context(), pgtype.UUID{})
			if !errors.Is(err, tt.cause) || !errors.Is(err, readErr) {
				t.Fatalf("ClaimTask error = %v, want wrapped %v", err, readErr)
			}
			if want := tt.message + ": " + readErr.Error(); err.Error() != want {
				t.Errorf("ClaimTask error = %q, want %q", err, want)
			}
		})
	}
}
