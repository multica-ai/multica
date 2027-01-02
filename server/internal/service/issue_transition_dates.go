package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// IssueTransitionDates collects the timeline entries from one workspace transaction.
// Publish them only after committing the status, date and activity together.
type IssueTransitionDates struct {
	loaded   bool
	location *time.Location
	entries  []db.ActivityLog
}

func (dates IssueTransitionDates) Publish(bus *events.Bus) {
	for _, row := range dates.entries {
		publishIssueActivity(bus, row, "system", "", row.Details)
	}
}

// Apply runs on the row returned by the status write, while it is still locked.
// Presence in the patch wins even for null and "". Re-entering a status after
// someone clears a date must not fill it a second time.
func (dates *IssueTransitionDates) Apply(ctx context.Context, q *db.Queries, issue *db.Issue, previous string, fields map[string]json.RawMessage) error {
	if previous == issue.Status || (issue.StartDateConsidered && issue.DueDateConsidered) {
		return nil
	}
	if issuestatus.IsBuiltIn(issue.Status) && issue.Status != issuestatus.InProgress && issue.Status != issuestatus.Done {
		return nil
	}
	// A workflow remap can move many issues in the same workspace at once.
	if !dates.loaded {
		zone, err := q.GetIssueTransitionDateTimezone(ctx, issue.WorkspaceID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		dates.loaded = true
		if zone != "" && zone != "Local" {
			// Invalid persisted settings must not opt a workspace in.
			dates.location, _ = time.LoadLocation(zone)
		}
	}
	if dates.location == nil {
		return nil
	}

	field, err := transitionDateField(ctx, q, *issue)
	if err != nil || field == "" {
		return err
	}
	starting := field == "start_date"
	if (starting && issue.StartDateConsidered) || (!starting && issue.DueDateConsidered) {
		return nil
	}
	params := db.ApplyIssueTransitionDateParams{ID: issue.ID, WorkspaceID: issue.WorkspaceID, Starting: starting}
	_, explicit := fields[field]
	empty := (starting && !issue.StartDate.Valid) || (!starting && !issue.DueDate.Valid)
	if empty && !explicit {
		// Use the actual transition instant, not when the request started
		// waiting on the issue lock. Store the resulting calendar day as DATE.
		day := transitionDay(issue.StatusChangedAt.Time, dates.location)
		if starting {
			params.StartDate = day
		} else {
			params.DueDate = day
		}
	}
	updated, err := q.ApplyIssueTransitionDate(ctx, params)
	if err != nil {
		return err
	}
	*issue = updated
	if explicit || !empty {
		return nil
	}
	value := updated.DueDate
	if starting {
		value = updated.StartDate
	}
	details, _ := json.Marshal(map[string]string{"from": "", "to": value.Time.Format(time.DateOnly), "source": "auto"})
	row, err := q.CreateActivity(ctx, db.CreateActivityParams{
		ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, IssueID: issue.ID,
		ActorType: util.StrToText("system"), Action: field + "_changed", Details: details,
	})
	if err != nil {
		return err
	}
	dates.entries = append(dates.entries, row)
	return nil
}

func transitionDay(instant time.Time, location *time.Location) pgtype.Date {
	y, m, d := instant.In(location).Date()
	return pgtype.Date{Time: time.Date(y, m, d, 0, 0, 0, 0, time.UTC), Valid: true}
}

// Review and Blocked belong to Started too, but neither starts work. In
// addition to In Progress, accept the workflow's first working step. A jump
// straight to Done supplies only a deadline.
func transitionDateField(ctx context.Context, q *db.Queries, issue db.Issue) (string, error) {
	if issue.Status == issuestatus.InProgress {
		return "start_date", nil
	}
	catalog := issuestatus.NewResolver(issue.WorkspaceID)
	switch catalog.Category(ctx, q, issue.Status) {
	case issuestatus.CategoryDone:
		return "due_date", nil
	case issuestatus.CategoryStarted:
		def, _, err := issueworkflow.ForProject(ctx, q, issue.WorkspaceID, issue.ProjectID)
		if err == nil && !issue.ProjectID.Valid {
			def, err = issueworkflow.OutsideProject(ctx, q, issue.WorkspaceID)
		}
		if err != nil || def == nil {
			return "", err
		}
		for _, step := range def.Steps {
			key := step.StatusKey
			if key == issuestatus.InReview || key == issuestatus.Blocked || catalog.Category(ctx, q, key) != issuestatus.CategoryStarted {
				continue
			}
			if key == issue.Status {
				return "start_date", nil
			}
			break
		}
	}
	return "", catalog.Err()
}
