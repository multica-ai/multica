package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/dispatch"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// ErrPullRequestReviewBusy keeps the delivery queued until lifecycle sync
// has settled the previous run. It resolves active runs by issue ID.
var ErrPullRequestReviewBusy = errors.New("pull request review still active")

var pullRequestHead = regexp.MustCompile("^[0-9a-fA-F]{40}$")

// dispatchPullRequestUpdate runs under the PR advisory lock and issue row
// lock. Commit the task alongside its run: recovery cannot infer that this
// run was dispatched from the presence of an older task on the same issue.
func (s *AutopilotService) dispatchPullRequestUpdate(ctx context.Context, tx pgx.Tx, q *db.Queries, ap db.Autopilot, run *db.AutopilotRun, id pgtype.UUID, agent db.Agent) error {
	issue, err := q.GetIssue(ctx, id)
	if err != nil {
		return err
	}
	if issue.ProjectID != ap.ProjectID || issue.AssigneeType.String != ap.AssigneeType || issue.AssigneeID != ap.AssigneeID || (ap.AssigneeType == "agent" && agent.ID != ap.AssigneeID) {
		return &errDispatchSkipped{reason: "linked PR issue changed project or assignee", code: dispatch.ReasonTargetUnavailable}
	}
	if _, err := q.GetAutopilotRunByIssue(ctx, id); err == nil {
		return ErrPullRequestReviewBusy
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	active, err := q.HasActiveTaskForIssue(ctx, id)
	if err != nil {
		return err
	}
	if active {
		return ErrPullRequestReviewBusy
	}
	if err := guardIssueNotInTriage(ctx, q, id, OriginDerived); err != nil {
		return err
	}
	if !s.autopilotAdmitInvoke(ctx, ap, agent, pgtype.UUID{}, run.TriggerID) {
		return &errDispatchSkipped{reason: "agent invocation denied", code: dispatch.ReasonInvocationNotAllowed}
	}
	var env struct {
		Payload struct {
			PR struct {
				Head struct {
					SHA string `json:"sha"`
				} `json:"head"`
			} `json:"pull_request"`
		} `json:"eventPayload"`
	}
	if err := json.Unmarshal(run.TriggerPayload, &env); err != nil {
		return err
	}
	sha := env.Payload.PR.Head.SHA
	if !pullRequestHead.MatchString(sha) {
		return errors.New("invalid pull request head SHA")
	}
	attr := triggerOwnerAttribution(ctx, q, run.TriggerID, ap.WorkspaceID, ap.ID, attribution.EvidenceAutopilotRun, run.ID)
	attr, err = applyAttributionFallbackWithQueries(ctx, q, attr, agent)
	if err != nil {
		return err
	}
	overlay, err := s.TaskSvc.buildRuntimeMCPOverlayWithQueries(ctx, q, attr.UserID, agent)
	if err != nil {
		return err
	}
	source, _, kind, ref := attributionCreateParams(attr)
	params := db.CreateAgentTaskParams{
		ID:                   dbid.NewV7(),
		AgentID:              agent.ID,
		RuntimeID:            agent.RuntimeID,
		IssueID:              id,
		Priority:             priorityToInt(issue.Priority),
		HeadSha:              headShaText(sha),
		HandoffNote:          pgtype.Text{String: fmt.Sprintf("The linked pull request was updated. Review commit %s. The issue description contains the original webhook payload.", sha), Valid: true},
		OriginatorUserID:     attr.UserID,
		AccountableUserID:    attr.AccountableUserID,
		RuleVersionID:        attr.RuleVersionID,
		OriginatorSource:     source,
		TriggerEvidenceKind:  kind,
		TriggerEvidenceRefID: ref,
		RuntimeMcpOverlay:    overlay.Overlay,
		RuntimeConnectedApps: overlay.ConnectedApps,
	}
	if ap.AssigneeType == "squad" {
		params.IsLeaderTask = pgtype.Bool{Bool: true, Valid: true}
		params.SquadID = ap.AssigneeID
		params.UsageSquadID = ap.AssigneeID
	}
	task, err := q.CreateAgentTask(ctx, params)
	if isDuplicatePendingTaskErr(err) {
		return ErrPullRequestReviewBusy
	}
	if err != nil {
		return fmt.Errorf("enqueue PR update: %w", err)
	}
	updated, err := q.UpdateAutopilotRunIssueCreated(ctx, db.UpdateAutopilotRunIssueCreatedParams{ID: run.ID, IssueID: id})
	if err != nil {
		return err
	}
	count, err := q.SetAutopilotRunDispatchTask(ctx, db.SetAutopilotRunDispatchTaskParams{ID: run.ID, TaskID: task.ID})
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("failed to link PR review task")
	}
	if _, err := settleAutopilotQuota(ctx, q, run.QuotaReservationID, true); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	updated.TaskID = task.ID
	*run = updated
	s.TaskSvc.releaseOwnRun(ctx, attr, task)
	s.TaskSvc.broadcastTaskEvent(ctx, protocol.EventTaskQueued, task)
	s.TaskSvc.NotifyTaskEnqueued(ctx, task)
	return nil
}
