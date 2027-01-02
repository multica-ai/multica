package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// Two-step verification for runs on a machine (MUL-12583).
//
// The owner of a machine can ask that every run on it is backed by a second
// factor of the person the run acts for. One verification is a grant: that
// person, that machine, for the owner's window. While a grant is valid, what
// the person does themselves in a signed-in session starts right away, and so
// does what agents hand on while working on it. What starts by itself (a
// schedule, a webhook, a wakeup) or does not come from a signed-in session (the
// CLI, a token, a chat app) is held until they release it, and so is what its
// agent hands on. Others can edit an autopilot or a wakeup without it changing
// whose name it runs in.
//
// To tell the two apart several handoffs later, a run the person asked for is
// marked when it starts (releaseOwnRun), on any machine. A way to start runs
// that does not mark them is held, not let through.
//
// The claim gate (RunVerificationError) is what protects the machine: no run
// is handed to a daemon without a release. Holding at enqueue only spares the
// daemon a claim and tells the person sooner, so a failure there is logged and
// left to the gate.

const (
	inboxTypeRunVerificationRequired = "run_verification_required"
	inboxTypeRunVerificationExpired  = "run_verification_expired"

	verificationReleased = "released"
	verificationHeld     = "held"

	expiredHoldBatch = 100
)

func (s *TaskService) runVerificationEnabled(ctx context.Context) bool {
	return s != nil && s.Queries != nil && featureflags.TwoFactorRunsEnabled(ctx, s.FeatureFlags)
}

// SessionUserIs reports whether userID is signed in on this request with a
// login session. A personal access token, a run's own token and the session
// `multica login --remote` redeems are not: they sit on the very machines this
// protects.
func SessionUserIs(ctx context.Context, userID pgtype.UUID) bool {
	p, ok := middleware.PrincipalFromContext(ctx)
	if !ok || !userID.Valid || p.UserID != util.UUIDToString(userID) || p.Client == auth.SessionClientCLICode {
		return false
	}
	return p.CredentialType == middleware.CredentialSessionCookie || p.CredentialType == middleware.CredentialSessionBearer
}

// runClearance says whether something userID does now may reach a runtime.
type runClearance struct {
	protected bool
	// grantID is the person's grant for the machine, when it covers what
	// happens now.
	grantID pgtype.UUID
}

func (c runClearance) cleared() bool { return !c.protected || c.grantID.Valid }

// clearanceFor says whether the person attr names has a grant that covers what
// attr describes on a runtime.
func (s *TaskService) clearanceFor(ctx context.Context, q *db.Queries, attr attribution.Result, runtimeID pgtype.UUID) (runClearance, error) {
	if !s.runVerificationEnabled(ctx) {
		return runClearance{}, nil
	}
	policy, err := q.GetMachinePolicyForRuntime(ctx, runtimeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return runClearance{}, nil
	}
	if err != nil {
		return runClearance{protected: true}, fmt.Errorf("load machine policy: %w", err)
	}
	if asked, err := personAsked(ctx, q, attr); err != nil || !asked {
		return runClearance{protected: true}, err
	}
	grants, err := q.ListActiveMachineGrants(ctx, db.ListActiveMachineGrantsParams{
		UserID: attr.UserID, OwnerID: policy.OwnerID, TargetID: pgtype.Text{String: policy.TargetID, Valid: true},
	})
	if err != nil {
		return runClearance{protected: true}, fmt.Errorf("list machine grants: %w", err)
	}
	if len(grants) == 0 {
		return runClearance{protected: true}, nil
	}
	return runClearance{protected: true, grantID: grants[0].ID}, nil
}

// personAsked reports whether the person attr names asked for what it
// describes: themselves in a signed-in session, or through an agent working on
// something they asked for.
func personAsked(ctx context.Context, q *db.Queries, attr attribution.Result) (bool, error) {
	if attr.HumanAction {
		return SessionUserIs(ctx, attr.UserID), nil
	}
	from := attr.ActingTaskID
	if !from.Valid && (attr.Source == attribution.SourceDelegation || attr.Source == attribution.SourceCommentSource) {
		from = attr.DelegatedFromTaskID
	}
	if !from.Valid || !attr.UserID.Valid {
		return false, nil
	}
	asked, err := q.RunWasRequestedBy(ctx, db.RunWasRequestedByParams{TaskID: from, UserID: attr.UserID})
	if err != nil {
		return false, fmt.Errorf("check who asked for the run that handed on: %w", err)
	}
	return asked, nil
}

// MayReachMachine reports whether what userID does now may reach a runtime
// that is already working: a message added to a run going on, a command. It is
// new input for the machine, so on a protected one it needs their own
// signed-in session and a valid grant.
func (s *TaskService) MayReachMachine(ctx context.Context, userID, runtimeID pgtype.UUID) bool {
	return s.mayReachMachine(ctx, s.Queries, userID, runtimeID)
}

func (s *TaskService) mayReachMachine(ctx context.Context, q *db.Queries, userID, runtimeID pgtype.UUID) bool {
	c, err := s.clearanceFor(ctx, q, attribution.Result{UserID: userID, HumanAction: true}, runtimeID)
	if err != nil {
		slog.Warn("run verification: clearance check failed; treating as not verified",
			"runtime_id", util.UUIDToString(runtimeID), "error", err)
	}
	return c.cleared()
}

// MayReachTask is MayReachMachine for the machine a run is on.
func (s *TaskService) MayReachTask(ctx context.Context, userID, taskID pgtype.UUID) bool {
	if !s.runVerificationEnabled(ctx) {
		return true
	}
	task, err := s.Queries.GetAgentTask(ctx, taskID)
	return err == nil && s.MayReachMachine(ctx, userID, task.RuntimeID)
}

// MergeVerification is the guard for folding new input into a run that has not
// started: NULL on a machine that does not ask for verification, otherwise
// which of the person's runs the input may join. See
// MergeCommentIntoPendingTask.
func (s *TaskService) MergeVerification(ctx context.Context, attr attribution.Result, runtimeID pgtype.UUID) pgtype.Text {
	c, err := s.clearanceFor(ctx, s.Queries, attr, runtimeID)
	if err != nil {
		slog.Warn("run verification: clearance check failed; treating as not verified",
			"runtime_id", util.UUIDToString(runtimeID), "error", err)
	}
	switch {
	case !c.protected:
		return pgtype.Text{}
	case c.cleared():
		return pgtype.Text{String: verificationReleased, Valid: true}
	default:
		return pgtype.Text{String: verificationHeld, Valid: true}
	}
}

// TaskAwaitsVerification reports whether a run is held, or will be once it has
// the media of its channel message.
func (s *TaskService) TaskAwaitsVerification(ctx context.Context, taskID pgtype.UUID) (bool, error) {
	if !s.runVerificationEnabled(ctx) {
		return false, nil
	}
	state, err := s.Queries.GetTaskVerification(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load task verification: %w", err)
	}
	return state.Status == "deferred" && state.OriginatorUserID.Valid && !state.Released, nil
}

// TaskHeldForVerification reads the marker HoldQueuedTaskForVerification sets.
func TaskHeldForVerification(task db.AgentTaskQueue) bool {
	if task.Status != "deferred" || !bytes.Contains(task.Context, []byte(`"two_factor_hold"`)) {
		return false
	}
	var c struct {
		Hold *string `json:"two_factor_hold"`
	}
	return json.Unmarshal(task.Context, &c) == nil && c.Hold != nil
}

// HasHeldRunInThread reports whether userID already has a held run in the
// comment's thread that another comment can join.
func (s *TaskService) HasHeldRunInThread(ctx context.Context, issueID, agentID, threadCommentID, userID pgtype.UUID) bool {
	if !s.runVerificationEnabled(ctx) || !userID.Valid {
		return false
	}
	held, err := s.Queries.HasHeldTaskInThread(ctx, db.HasHeldTaskInThreadParams{
		AgentID: agentID, IssueID: issueID, UserID: userID, ThreadCommentID: threadCommentID,
	})
	if err != nil {
		slog.Warn("run verification: held run lookup failed", "issue_id", util.UUIDToString(issueID), "error", err)
	}
	return err == nil && held
}

// releaseOwnRun records on a run that was just started that its person asked for
// it, with their grant on a machine that needs one. Call it before
// NotifyTaskEnqueued, which holds a run without a grant there.
func (s *TaskService) releaseOwnRun(ctx context.Context, attr attribution.Result, task db.AgentTaskQueue) {
	if s == nil {
		return
	}
	if err := s.releaseOwnRunWithQueries(ctx, s.Queries, attr, task); err != nil {
		slog.Warn("run verification: recording who asked for a run failed; it, or what it hands on, will be held",
			"task_id", util.UUIDToString(task.ID), "error", err)
	}
}

// A run created inside an issue transaction must carry the same request
// evidence when a daemon first sees it as it does after notification.
func (s *TaskService) releaseOwnRunWithQueries(ctx context.Context, q *db.Queries, attr attribution.Result, task db.AgentTaskQueue) error {
	if !s.runVerificationEnabled(ctx) {
		return nil
	}
	c, err := s.clearanceFor(ctx, q, attr, task.RuntimeID)
	switch {
	case err != nil:
	case c.grantID.Valid:
		_, err = q.ReleaseTasksWithGrant(ctx, db.ReleaseTasksWithGrantParams{
			TaskIds: []pgtype.UUID{task.ID}, GrantID: c.grantID,
		})
	case !c.protected:
		var asked bool
		if asked, err = personAsked(ctx, q, attr); asked {
			err = q.MarkRunRequested(ctx, db.MarkRunRequestedParams{TaskID: task.ID, UserID: attr.UserID})
		}
	}
	return err
}

// holdUnverifiedRun holds a run that was just queued and was not released. It
// reports false when the run may go on to the daemon, including a run no
// person is behind: the claim gate rejects that one.
func (s *TaskService) holdUnverifiedRun(ctx context.Context, task db.AgentTaskQueue) bool {
	if !s.runVerificationEnabled(ctx) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	state, err := s.Queries.GetTaskVerification(ctx, task.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err == nil {
		if state.Released || !state.OriginatorUserID.Valid || state.Status != "queued" {
			return false
		}
		var held db.AgentTaskQueue
		held, err = s.Queries.HoldQueuedTaskForVerification(ctx, db.HoldQueuedTaskForVerificationParams{
			ID: task.ID, ReleaseMarker: state.ReleaseMarker,
		})
		if err == nil {
			s.runHeld(ctx, held)
			return true
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return false
		}
	}
	slog.Warn("run verification: holding a queued run failed; the claim gate decides",
		"task_id", util.UUIDToString(task.ID), "error", err)
	return false
}

// RunVerificationError is the claim gate: nil lets the run be handed to the
// daemon. releaseMarker is what the decision was based on, for HoldClaimedRun.
// Any other error leaves the decision open, and the run undelivered.
func (s *TaskService) RunVerificationError(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (releaseMarker string, err error) {
	if !s.runVerificationEnabled(ctx) {
		return "", nil
	}
	state, err := q.GetTaskVerification(ctx, task.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("check run verification for delivery: %w", err)
	}
	if !state.OriginatorUserID.Valid {
		return "", &ClaimDeliveryAuthzError{
			Reason: ClaimDeliveryVerificationUnattributed,
			Detail: "the machine asks for two-step verification and no person is behind this run",
		}
	}
	if !state.Released {
		return state.ReleaseMarker, &ClaimDeliveryAuthzError{
			Reason: ClaimDeliveryVerificationRequired,
			Detail: "the run waits for two-step verification",
		}
	}
	return "", nil
}

const (
	ClaimDeliveryVerificationRequired     = "error_verification_required"
	ClaimDeliveryVerificationUnattributed = "error_verification_unattributed"
)

// HoldClaimedRun holds a run the claim gate refused. It reports false when the
// claim was superseded or a release arrived since; the caller requeues then.
func (s *TaskService) HoldClaimedRun(ctx context.Context, task db.AgentTaskQueue, releaseMarker string) (bool, error) {
	held, err := s.Queries.HoldClaimedTaskForVerification(ctx, db.HoldClaimedTaskForVerificationParams{
		ID: task.ID, DispatchedAt: task.DispatchedAt, ReleaseMarker: releaseMarker,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("hold claimed run: %w", err)
	}
	ctx = context.WithoutCancel(ctx)
	s.runHeld(ctx, held)
	// The claim took a slot that work behind this run can use now.
	s.notifyRuntimeMayHaveWork(held.RuntimeID, "")
	return true, nil
}

// runHeld does what follows from a run starting to wait.
func (s *TaskService) runHeld(ctx context.Context, task db.AgentTaskQueue) {
	slog.Info("run held for two-step verification",
		"task_id", util.UUIDToString(task.ID),
		"agent_id", util.UUIDToString(task.AgentID),
		"runtime_id", util.UUIDToString(task.RuntimeID),
	)
	s.forgetTaskReclaim(task)
	s.cancelReplacedAutopilotRuns(ctx, task)
	s.ReconcileAgentStatus(ctx, task.AgentID)
	s.broadcastTaskEvent(ctx, protocol.EventTaskQueued, task)

	workspaceID, err := util.ParseUUID(s.ResolveTaskWorkspaceID(ctx, task))
	if err != nil {
		return
	}
	// One notice per issue, which is where the inbox opens it. Runs without an
	// issue share one: it leads to the list of every held run.
	told, err := s.Queries.HasRunVerificationNotice(ctx, db.HasRunVerificationNoticeParams{
		WorkspaceID: workspaceID, TaskID: task.ID, IssueID: task.IssueID, UserID: task.OriginatorUserID,
	})
	if err != nil || told {
		return
	}
	s.notifyRunVerification(ctx, workspaceID, task, inboxTypeRunVerificationRequired, 1)
}

func (s *TaskService) notifyRunVerification(ctx context.Context, workspaceID pgtype.UUID, task db.AgentTaskQueue, notifType string, count int) {
	title := "Two-step verification needed"
	if notifType == inboxTypeRunVerificationExpired {
		title = "Run cancelled: not verified in time"
	}
	var issueStatus string
	if task.IssueID.Valid {
		if issue, err := s.Queries.GetIssue(ctx, task.IssueID); err == nil {
			title, issueStatus = issue.Title, issue.Status
		}
	}
	details, _ := json.Marshal(map[string]any{
		"task_id":         util.UUIDToString(task.ID),
		"agent_id":        util.UUIDToString(task.AgentID),
		"runtime_id":      util.UUIDToString(task.RuntimeID),
		"chat_session_id": util.UUIDToPtr(task.ChatSessionID),
		"count":           count,
	})
	if _, _, err := inbox.Deliver(ctx, s.Queries, s.Bus, inbox.Notification{
		Params: db.CreateInboxItemParams{
			ID:            dbid.NewV7(),
			WorkspaceID:   workspaceID,
			RecipientType: "member",
			RecipientID:   task.OriginatorUserID,
			Type:          notifType,
			Severity:      "action_required",
			IssueID:       task.IssueID,
			Title:         title,
			ActorType:     pgtype.Text{String: "agent", Valid: true},
			ActorID:       task.AgentID,
			Details:       details,
		},
		IssueStatus: &issueStatus,
	}); err != nil {
		slog.Warn("run verification: inbox write failed", "task_id", util.UUIDToString(task.ID), "error", err)
	}
}

// ReleaseRuns records grantID on the person's own runs among taskIDs and
// queues the ones that were held. Runs that are not theirs, are on another
// machine or already started are left out of the result.
func (s *TaskService) ReleaseRuns(ctx context.Context, grantID pgtype.UUID, taskIDs []pgtype.UUID) ([]db.AgentTaskQueue, error) {
	released, err := s.Queries.ReleaseTasksWithGrant(ctx, db.ReleaseTasksWithGrantParams{TaskIds: taskIDs, GrantID: grantID})
	if err != nil {
		return nil, fmt.Errorf("release held runs: %w", err)
	}
	s.queueReleased(context.WithoutCancel(ctx), released)
	return released, nil
}

// RecheckHeldRuns queues held runs again so that the rules as they are now
// decide about them: after protection was turned off, or after their agent
// moved to another machine.
func (s *TaskService) RecheckHeldRuns(ctx context.Context, taskIDs []pgtype.UUID) error {
	if len(taskIDs) == 0 {
		return nil
	}
	tasks, err := s.Queries.UnholdTasks(ctx, taskIDs)
	if err != nil {
		return fmt.Errorf("recheck held runs: %w", err)
	}
	s.queueReleased(context.WithoutCancel(ctx), tasks)
	return nil
}

func (s *TaskService) queueReleased(ctx context.Context, tasks []db.AgentTaskQueue) {
	ids := make([]pgtype.UUID, 0, len(tasks))
	for _, task := range tasks {
		if task.Status == "deferred" {
			ids = append(ids, task.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	queued, err := s.Queries.QueueReleasedTasks(ctx, ids)
	if err != nil {
		// Released runs are due, so the daemon's next claim promotes them.
		slog.Warn("run verification: queuing released runs failed; the next claim promotes them", "error", err)
	}
	for _, task := range queued {
		s.broadcastTaskEvent(ctx, protocol.EventTaskQueued, task)
		s.NotifyTaskEnqueued(ctx, task)
	}
	for _, task := range tasks {
		s.ReconcileAgentStatus(ctx, task.AgentID)
	}
}

// ExpireHeldRuns cancels runs that waited a day for their person and tells
// them. It returns how many it cancelled.
func (s *TaskService) ExpireHeldRuns(ctx context.Context) (int, error) {
	tasks, err := s.Queries.ListExpiredHeldTasks(ctx, expiredHoldBatch)
	if err != nil {
		return 0, fmt.Errorf("list expired held runs: %w", err)
	}
	type recipient struct{ workspaceID, userID pgtype.UUID }
	first := map[recipient]db.AgentTaskQueue{}
	counts := map[recipient]int{}
	cancelled := 0
	for _, task := range tasks {
		workspaceID, wsErr := util.ParseUUID(s.ResolveTaskWorkspaceID(ctx, task))
		if err := s.cancelHeldRun(ctx, task,
			"This run waited 24 hours for two-step verification and was cancelled.",
			taskfailure.ReasonVerificationExpired); err != nil {
			slog.Warn("run verification: cancelling an expired run failed", "task_id", util.UUIDToString(task.ID), "error", err)
			continue
		}
		cancelled++
		if wsErr != nil {
			continue
		}
		to := recipient{workspaceID, task.OriginatorUserID}
		if counts[to] == 0 {
			first[to] = task
		}
		counts[to]++
	}
	for to, task := range first {
		s.notifyRunVerification(ctx, to.workspaceID, task, inboxTypeRunVerificationExpired, counts[to])
	}
	return cancelled, nil
}

// cancelReplacedAutopilotRuns keeps an autopilot whose runs are held from
// piling them up: only the newest one waits.
func (s *TaskService) cancelReplacedAutopilotRuns(ctx context.Context, task db.AgentTaskQueue) {
	run, ok := s.autopilotRunOf(ctx, task)
	if !ok {
		return
	}
	older, err := s.Queries.ListOlderHeldAutopilotTasks(ctx, db.ListOlderHeldAutopilotTasksParams{
		AgentID: task.AgentID, TaskID: task.ID, UserID: task.OriginatorUserID,
		AutopilotID: run.AutopilotID, AutopilotRunID: run.ID,
	})
	if err != nil {
		slog.Warn("run verification: older autopilot run lookup failed", "task_id", util.UUIDToString(task.ID), "error", err)
		return
	}
	for _, old := range older {
		if err := s.cancelHeldRun(ctx, old,
			"A newer run of the same autopilot replaced this one while it waited for two-step verification.",
			taskfailure.ReasonVerificationExpired); err != nil {
			slog.Warn("run verification: cancelling a replaced autopilot run failed", "task_id", util.UUIDToString(old.ID), "error", err)
		}
	}
}

// autopilotRunOf finds the autopilot run a task is, not one it merely shares an
// issue with.
func (s *TaskService) autopilotRunOf(ctx context.Context, task db.AgentTaskQueue) (db.AutopilotRun, bool) {
	var run db.AutopilotRun
	err := pgx.ErrNoRows
	switch {
	case task.AutopilotRunID.Valid:
		run, err = s.Queries.GetAutopilotRun(ctx, task.AutopilotRunID)
	case task.IssueID.Valid && !task.TriggerCommentID.Valid && !taskHasWakeupID(task.Context):
		run, err = s.Queries.GetAutopilotRunByIssue(ctx, task.IssueID)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("run verification: autopilot run lookup failed", "task_id", util.UUIDToString(task.ID), "error", err)
	}
	return run, err == nil
}

// cancelHeldRun cancels a run that never started. Its autopilot run is marked
// skipped first: nothing failed, so it must not count toward the failure rate
// that pauses an autopilot.
func (s *TaskService) cancelHeldRun(ctx context.Context, task db.AgentTaskQueue, message string, reason taskfailure.Reason) error {
	if run, ok := s.autopilotRunOf(ctx, task); ok && (run.Status == "issue_created" || run.Status == "running") {
		if _, err := s.Queries.UpdateAutopilotRunTerminalWithQuota(ctx, db.UpdateAutopilotRunTerminalWithQuotaParams{
			TerminalStatus: "skipped",
			FailureReason:  pgtype.Text{String: message, Valid: true},
			RunID:          run.ID,
		}); err != nil {
			return fmt.Errorf("skip autopilot run: %w", err)
		}
	}
	_, err := s.CancelTaskWithReason(ctx, task.ID, message, reason.String())
	return err
}
