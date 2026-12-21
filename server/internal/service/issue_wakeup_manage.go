package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const maxWakeupCheckinRunes = 500

// lockManagedWakeup takes Save's lock order (workspace, issue, rule) and
// checks that member may manage the rule: its creator or a workspace admin.
func lockManagedWakeup(ctx context.Context, tx pgx.Tx, q *db.Queries, issueID, id, member pgtype.UUID) (db.Issue, db.IssueWakeup, error) {
	var workspace pgtype.UUID
	if err := tx.QueryRow(ctx, "SELECT w.id FROM workspace w JOIN issue i ON i.workspace_id=w.id WHERE i.id=$1 FOR KEY SHARE OF w", issueID).Scan(&workspace); err != nil {
		return db.Issue{}, db.IssueWakeup{}, err
	}
	issue, err := q.LockWakeupIssue(ctx, issueID)
	if err != nil {
		return issue, db.IssueWakeup{}, err
	}
	membership, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: member, WorkspaceID: issue.WorkspaceID})
	if err != nil {
		return issue, db.IssueWakeup{}, ErrWakeupForbidden
	}
	w, err := q.LockIssueWakeup(ctx, id)
	if err != nil {
		return issue, w, err
	}
	if w.IssueID != issue.ID || w.WorkspaceID != issue.WorkspaceID {
		return issue, db.IssueWakeup{}, pgx.ErrNoRows
	}
	// System rules are changed on the issue's system rule, not as a person's rule.
	if w.SystemRule.Valid {
		return issue, db.IssueWakeup{}, ErrWakeupForbidden
	}
	if w.CreatedBy != member && membership.Role != "owner" && membership.Role != "admin" {
		return issue, db.IssueWakeup{}, ErrWakeupForbidden
	}
	return issue, w, nil
}

// Trigger ("wake now") queues one run of the rule immediately, as if its
// trigger had happened. It goes through ordinary dispatch, so it merges with
// a queued run and re-checks the creator's permission to invoke the agent. A
// rule someone turned off, or one the platform stopped for a loop or burst,
// must be turned on first.
func (s *IssueWakeupService) Trigger(ctx context.Context, issueID, id, member pgtype.UUID) error {
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	issue, w, err := lockManagedWakeup(ctx, tx, q, issueID, id, member)
	if err != nil {
		return err
	}
	active, err := wakeupIssueActive(ctx, q, issue)
	if err != nil {
		return err
	}
	if !active {
		return fmt.Errorf("%w: issue is closed", ErrWakeupInput)
	}
	if w.DisabledAt.Valid {
		return fmt.Errorf("%w: turn the wakeup on first", ErrWakeupInput)
	}
	agent, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: w.AgentID, WorkspaceID: w.WorkspaceID})
	if err != nil {
		return ErrWakeupForbidden
	}
	if err = s.authorize(ctx, q, w.WorkspaceID, member, agent); err != nil {
		return err
	}
	var now time.Time
	if err = tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
		return err
	}
	key := "manual:" + util.UUIDToString(dbid.NewV7())
	payload, _ := json.Marshal(map[string]any{"event_id": key, "requested_at": now.UTC().Format(time.RFC3339),
		"actor_type": "member", "actor_id": util.UUIDToString(member)})
	if _, err = q.RecordWakeupReceipt(ctx, db.RecordWakeupReceiptParams{ID: dbid.NewV7(), WakeupID: w.ID, Revision: w.Revision, EventKey: key, EventType: wakeupManualEventType, Payload: payload}); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	// Dispatch now rather than on the next tick; the scheduler retries if
	// this attempt loses a lock race.
	_ = s.dispatch(ctx, w)
	return nil
}

// Delete removes a rule and its pending inputs, and withdraws its runs that
// have not started. Started runs keep the ordinary Stop control, and their
// history stays in the run list.
func (s *IssueWakeupService) Delete(ctx context.Context, issueID, id, member pgtype.UUID) error {
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	_, w, err := lockManagedWakeup(ctx, tx, q, issueID, id, member)
	if err != nil {
		return err
	}
	tasks, err := q.CancelUnstartedWakeupTasks(ctx, util.UUIDToString(id))
	if err != nil {
		return err
	}
	if err = q.DeleteIssueWakeupReceipts(ctx, id); err != nil {
		return err
	}
	if err = q.DeleteIssueWakeup(ctx, db.DeleteIssueWakeupParams{ID: id, IssueID: issueID}); err != nil {
		return err
	}
	deletedAct, err := recordWakeupActivity(ctx, q, w, wakeupActivityDeleted, "member", member, nil)
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.publishWakeupActivities(deletedAct)
	for _, task := range tasks {
		s.Tasks.broadcastTaskEvent(ctx, protocol.EventTaskCancelled, task)
	}
	return nil
}

func oneShotWakeupSupportsCheckin(kind, mode string, condition json.RawMessage) bool {
	return mode == "once" && (kind == "at" || (kind == "event" && hasWakeupCondition(condition)))
}

func wakeupOptedIntoCheckin(w db.IssueWakeup) bool {
	return !w.SystemRule.Valid && w.AllowCheckin && oneShotWakeupSupportsCheckin(w.Kind, w.Mode, w.Condition)
}

// A rule may offer check-ins if a one-shot opted in, or if it is a
// scheduled check or a user-created continuous raw-event rule.
func wakeupRuleAllowsCheckin(w db.IssueWakeup) bool {
	if wakeupOptedIntoCheckin(w) {
		return true
	}
	if w.SystemRule.Valid || hasWakeupCondition(w.Condition) {
		return false
	}
	return w.Kind == "every" || w.Kind == "cron" || (w.Kind == "event" && w.Mode == "continuous")
}

// wakeupEvidenceForbidsCheckin reports whether a run's trigger facts include
// an event that requires a comment unless the one-shot rule opted in: a
// deadline timeout wake (--on-timeout wake) or a satisfied condition.
func wakeupEvidenceForbidsCheckin(evidence wakeupEvidence) bool {
	if strings.Contains(evidence.Legacy, wakeupTimeoutEventType) || strings.Contains(evidence.Legacy, wakeupConditionEventType) {
		return true
	}
	for _, fact := range evidence.Facts {
		if fact.EventType == wakeupTimeoutEventType || fact.EventType == wakeupConditionEventType {
			return true
		}
	}
	return false
}

// wakeupAllowsCheckin is the single source of truth shared between the
// [WAKEUP] prompt header and CheckIn: a run may check in only when its rule
// allows it and none of its trigger facts require a report.
func wakeupAllowsCheckin(w db.IssueWakeup, evidence wakeupEvidence) bool {
	return wakeupRuleAllowsCheckin(w) && (wakeupOptedIntoCheckin(w) || !wakeupEvidenceForbidsCheckin(evidence))
}

// CheckIn records a quiet outcome for an eligible wakeup run. The note is
// shown with the rule and the task skips its fallback comment. The rule must
// still be at the run's revision, and joined wakeups and follow-ups require
// a comment.
func (s *IssueWakeupService) CheckIn(ctx context.Context, issueID, id, taskID pgtype.UUID, agentID string, note string) error {
	note = strings.TrimSpace(note)
	if note == "" || utf8.RuneCountInString(note) > maxWakeupCheckinRunes {
		return fmt.Errorf("%w: note must contain 1–%d characters", ErrWakeupInput, maxWakeupCheckinRunes)
	}
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Tasks.Queries.WithTx(tx)
	var status string
	var taskIssue, taskAgent pgtype.UUID
	var rawContext []byte
	err = tx.QueryRow(ctx, "SELECT status,issue_id,agent_id,COALESCE(context,'{}'::jsonb) FROM agent_task_queue WHERE id=$1 FOR UPDATE", taskID).Scan(&status, &taskIssue, &taskAgent, &rawContext)
	if err != nil {
		return ErrWakeupForbidden
	}
	var taskCtx struct {
		WakeupID            string         `json:"wakeup_id"`
		WakeupRevision      int64          `json:"wakeup_revision"`
		Evidence            wakeupEvidence `json:"wakeup_evidence"`
		Joined              []joinedWakeup `json:"wakeup_joined"`
		SupplementInherited bool           `json:"wakeup_supplement_inherited"`
	}
	_ = json.Unmarshal(rawContext, &taskCtx)
	if taskIssue != issueID || taskCtx.WakeupID != util.UUIDToString(id) || util.UUIDToString(taskAgent) != agentID {
		return ErrWakeupForbidden
	}
	if status != "running" {
		return fmt.Errorf("%w: only a running check can check in", ErrWakeupConflict)
	}
	w, err := q.LocklessWakeup(ctx, id)
	if err != nil {
		return err
	}
	if taskCtx.WakeupRevision != w.Revision {
		return fmt.Errorf("%w: wakeup changed after this run started; post a comment instead", ErrWakeupInput)
	}
	if !wakeupAllowsCheckin(w, taskCtx.Evidence) {
		return fmt.Errorf("%w: this run must report its result; post a comment instead", ErrWakeupInput)
	}
	if len(taskCtx.Joined) > 0 {
		return fmt.Errorf("%w: another wakeup joined this run; post a comment instead", ErrWakeupInput)
	}
	if taskCtx.SupplementInherited {
		return fmt.Errorf("%w: a comment was appended to an earlier attempt of this run; post a comment instead", ErrWakeupInput)
	}
	hasSupplement, err := q.TaskHasSupplement(ctx, taskID)
	if err != nil {
		return err
	}
	if hasSupplement {
		return fmt.Errorf("%w: a comment was appended to this run; post a comment instead", ErrWakeupInput)
	}
	var now time.Time
	if err = tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
		return err
	}
	checkin, _ := json.Marshal(map[string]any{
		"note":            note,
		"at":              now.UTC().Format(time.RFC3339),
		"task_id":         util.UUIDToString(taskID),
		"one_shot_opt_in": wakeupOptedIntoCheckin(w),
	})
	if _, err = tx.Exec(ctx, "UPDATE agent_task_queue SET context=COALESCE(context,'{}'::jsonb)||jsonb_build_object('wakeup_checkin',$2::jsonb) WHERE id=$1", taskID, checkin); err != nil {
		return err
	}
	details := map[string]any{"note": note, "task_id": util.UUIDToString(taskID)}
	if actorType, actorID := wakeupManualTriggerActor(taskCtx.Evidence); actorType != "" && actorID != "" {
		details["triggered_by_type"] = actorType
		details["triggered_by_id"] = actorID
	}
	activity, err := recordWakeupActivity(ctx, q, w, wakeupActivityCheckin, "agent", taskAgent, details)
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.publishWakeupActivities(activity)
	return nil
}

// wakeupManualTriggerActor returns the actor who clicked "Wake now" if this
// run's trigger facts include a manual trigger.
func wakeupManualTriggerActor(evidence wakeupEvidence) (string, string) {
	for i := len(evidence.Facts) - 1; i >= 0; i-- {
		if evidence.Facts[i].EventType != wakeupManualEventType {
			continue
		}
		var payload struct {
			ActorType string `json:"actor_type"`
			ActorID   string `json:"actor_id"`
		}
		if json.Unmarshal(evidence.Facts[i].Payload, &payload) == nil && payload.ActorType != "" && payload.ActorID != "" {
			return payload.ActorType, payload.ActorID
		}
	}
	return "", ""
}

// HasWakeupCheckin reports whether a completed run ended with a valid check-in
// recorded for this specific task attempt. A quiet one-shot check-in records
// the permission at acceptance, so completion does not depend on later edits
// to the rule. The run skips its fallback comment only when eligible.
func HasWakeupCheckin(task db.AgentTaskQueue) bool {
	var ctx struct {
		WakeupID string `json:"wakeup_id"`
		Checkin  *struct {
			Note         string `json:"note"`
			TaskID       string `json:"task_id"`
			OneShotOptIn bool   `json:"one_shot_opt_in"`
		} `json:"wakeup_checkin"`
		Evidence            wakeupEvidence `json:"wakeup_evidence"`
		Joined              []joinedWakeup `json:"wakeup_joined"`
		SupplementInherited bool           `json:"wakeup_supplement_inherited"`
	}
	if json.Unmarshal(task.Context, &ctx) != nil || ctx.WakeupID == "" || ctx.Checkin == nil {
		return false
	}
	if len(ctx.Joined) > 0 || ctx.SupplementInherited {
		return false
	}
	if ctx.Checkin.OneShotOptIn {
		return ctx.Checkin.TaskID != "" && ctx.Checkin.TaskID == util.UUIDToString(task.ID)
	}
	if ctx.Checkin.TaskID != "" && ctx.Checkin.TaskID != util.UUIDToString(task.ID) {
		return false
	}
	return !wakeupEvidenceForbidsCheckin(ctx.Evidence)
}
