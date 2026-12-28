package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

type openPullRequestsError struct {
	projectID pgtype.UUID
	prs       string
}

func (e *openPullRequestsError) Error() string {
	return fmt.Sprintf("Open pull requests prevent marking this issue done (%s). Merge or close them, or explain why they are unnecessary with pr_not_needed_reason (--pr-not-needed-reason).", e.prs)
}

func writeOpenPullRequestsError(w http.ResponseWriter, err error) bool {
	var conflict *openPullRequestsError
	if !errors.As(err, &conflict) {
		return false
	}
	writeErrorCode(w, http.StatusConflict, "open_pull_requests", conflict.Error())
	return true
}

// Check the actual transition under the issue lock. The override activity and
// the status write commit or roll back together, including on revision conflicts.
func (h *Handler) guardIssueDone(ctx context.Context, q *db.Queries, issue db.Issue, from, to, reason string, dryRun bool) error {
	if !h.cfg.IssueDonePRGuard || to == "" || from == to {
		return nil
	}
	category, err := issuestatus.CategoryWithError(ctx, q, issue.WorkspaceID, to)
	if err != nil || category != issuestatus.CategoryDone {
		return err
	}
	prs, err := q.ListIssueLinkedPullRequestStates(ctx, issue.ID)
	if err != nil {
		return fmt.Errorf("load linked pull requests: %w", err)
	}
	var open []string
	for _, pr := range prs {
		if pr.State == "open" || pr.State == "draft" {
			open = append(open, fmt.Sprintf("%s #%d", pr.Provider, pr.PrNumber))
		}
	}
	if len(open) == 0 {
		return nil
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return &openPullRequestsError{projectID: issue.ProjectID, prs: strings.Join(open, ", ")}
	}
	if dryRun {
		return nil
	}
	actor, ok := ctx.Value(wakeupActorKey{}).(wakeupActor)
	if !ok {
		return errors.New("missing actor for PR override")
	}
	details, _ := json.Marshal(map[string]any{
		"from": from, "to": to, "pull_requests": open, "pr_not_needed_reason": reason,
	})
	_, err = q.CreateActivity(ctx, db.CreateActivityParams{
		ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, IssueID: issue.ID,
		ActorType: strToText(actor.kind), ActorID: optionalActorUUID(actor.id),
		Action: "pr_not_needed", Details: details,
	})
	return err
}
