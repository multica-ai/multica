package service

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
)

// processProject runs the scheduler's evaluation of the check-in on the
// project row.
func (s *ProjectCheckinService) processProject(ctx context.Context, projectID pgtype.UUID) error {
	return s.evaluate(ctx, projectID, pgtype.UUID{}, nil)
}
