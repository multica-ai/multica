package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/eventcontract"
)

// ErrContinuationReviewArm identifies an issue write rolled back because its review pair could not be armed.
var ErrContinuationReviewArm = errors.New("failed to arm continuation review")

// A card whose assignee is an agent is watched by a pair of rules the server
// writes itself: 'forward' wakes the reviewer when the assignee's run ends,
// 'mirror' wakes the assignee when the reviewer comments. Only the pair closes
// the loop — a forward watcher alone reviews a card nobody then acts on, and a
// mirror alone has nothing to mirror.
//
// They are ordinary event rules, so capture, dispatch, runaway protection and
// the timeline all apply unchanged. review_watch marks them as platform-owned,
// bounds an issue to one rule of each kind, and exempts them from the capacity
// budget people and agents share.
const (
	ReviewWatchForward = "forward"
	ReviewWatchMirror  = "mirror"

	// WorkspaceSettingContinuationReview turns the pair off; only an explicit
	// false does. Reviewer names the reviewing agent; Excluded lists assignees
	// the platform must never watch (an agent whose runs are request-only, or an
	// assignee a reviewer must not chase).
	WorkspaceSettingContinuationReview         = "continuation_review"
	WorkspaceSettingContinuationReviewReviewer = "continuation_review_reviewer_agent_id"
	WorkspaceSettingContinuationReviewExcluded = "continuation_review_excluded_agent_ids"

	// reviewForwardMaxFires bounds one review loop on a card; reviewMirrorMaxFires
	// bounds the return half, which fires once per reviewer comment.
	reviewForwardMaxFires = 10
	reviewMirrorMaxFires  = 200
)

// ContinuationReviewArmInput is one arm request: the issue as the write left it,
// plus the assignee that write replaced.
//
// The previous assignee is what makes the hand-armed-half lookup safe. A canonical
// half written before tagging is invisible to the pair's unique indexes, so it can
// only be found by shape, and shape alone is not enough to tell it from an unrelated
// wakeup on the same card. Restricting candidates to rules that already track this
// card's current or previous assignee is what keeps a rule somebody else armed for a
// different agent out of reach.
type ContinuationReviewArmInput struct {
	Issue          db.Issue
	PrevAssigneeID pgtype.UUID
}

// ContinuationReviewDefault reports whether a workspace wants the pair and which
// agent reviews it. No reviewer named means nothing is armed: the platform has
// no sensible default reviewer, and arming a watcher that cannot run would burn
// a rule slot on every card for nothing.
func ContinuationReviewDefault(settings []byte) (bool, pgtype.UUID) {
	var values map[string]json.RawMessage
	if len(settings) == 0 || json.Unmarshal(settings, &values) != nil {
		return false, pgtype.UUID{}
	}
	var reviewer string
	_ = json.Unmarshal(values[WorkspaceSettingContinuationReviewReviewer], &reviewer)
	reviewerID, err := util.ParseUUID(strings.TrimSpace(reviewer))
	if err != nil {
		return false, pgtype.UUID{}
	}
	return string(values[WorkspaceSettingContinuationReview]) != "false", reviewerID
}

// continuationReviewExcluded is the workspace's do-not-watch list. An
// unparseable entry is skipped rather than dropping the whole list, so one bad
// id cannot silently disable coverage for every other assignee.
func continuationReviewExcluded(settings []byte) map[string]struct{} {
	var values map[string]json.RawMessage
	if len(settings) == 0 || json.Unmarshal(settings, &values) != nil {
		return nil
	}
	var ids []string
	if err := json.Unmarshal(values[WorkspaceSettingContinuationReviewExcluded], &ids); err != nil {
		return nil
	}
	out := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id, err := util.ParseUUID(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		out[agentKey(id)] = struct{}{}
	}
	return out
}

// agentKey is the comparable form of an agent id: a pgtype.UUID parsed from text
// and one read back from the driver hold the same address but are not ==.
func agentKey(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return util.UUIDToString(id)
}

// forwardReviewInstruction is what the reviewer reads when the assignee's run
// ends. It is the brief the manually-armed watchers on this board already carry,
// kept word for word: the reviewer classifies the stopped run and hands it back
// or re-routes it, and never takes the card, merges, deploys or writes code.
func forwardReviewInstruction(assigneeName string) string {
	return fmt.Sprintf("Continuation review of this card: the %s run terminated. Classify it and dispatch the assignee or re-route; "+
		"never take the card, never merge, never deploy, never write code.", assigneeName)
}

// mirrorReviewInstruction is the return half, and the reason a forward watcher
// alone is not coverage: the reviewer's comment has to reach the assignee. A
// reviewer comment that asks for nothing must not start a run that comments back,
// or the pair feeds itself, so the brief ends it silently instead.
func mirrorReviewInstruction(reviewerName string) string {
	return fmt.Sprintf("%s commented on this card. If their comment says no action is needed, end silently with no comment and no change. "+
		"Only act when they name a finding, a missing decision, or a blocked next step.", reviewerName)
}

// ArmContinuationReview registers the pair for one issue, or re-points the existing
// pair when the assignee changed. It runs on a query surface the caller already has
// open — the create write and the assign write each arm inside their own transaction
// — and it is called by those two writes and by nothing else: the pair has to exist
// before the assignee's first run ends, and a cadence that notices missing pairs later
// is the failure this change removes.
//
// Arming inside the card's own transaction is what makes the pair all-or-nothing. A
// half-armed pair is worse than no pair: the forward half alone dispatches a reviewer
// who has no route back to the assignee, and the caller already has a success response
// in hand. So a failure here rolls the card write back with it, the caller surfaces the
// error, and the retry re-arms through the same endpoint.
//
// It is idempotent: the partial unique indexes make a second row of the same kind
// impossible for tagged rules, so a racing writer loses the insert and re-points the
// row that won; an untagged canonical half is adopted by shape instead of duplicated
// next to itself. An issue whose assignee is not an armable agent (member, squad,
// unassigned, archived, no runtime, excluded, or the reviewer itself) keeps no pair, so
// a card moved off the coder pool does not leave a watcher dispatching a reviewer nobody
// asked for.
//
// It reports whether a watcher is in force afterwards. Nothing retries a miss on a
// schedule — the caller that gets an error is the one that has to report it.
func (s *IssueWakeupService) ArmContinuationReview(ctx context.Context, q *db.Queries, in ContinuationReviewArmInput) (bool, error) {
	issue := in.Issue
	// A status write can close and reassign an issue in the same transaction.
	// Keep the wakeups stopped when the resulting status is terminal.
	active, err := wakeupIssueActive(ctx, q, issue)
	if err != nil || !active {
		return false, err
	}
	ws, err := q.GetWorkspace(ctx, issue.WorkspaceID)
	if err != nil {
		return false, err
	}
	enabled, reviewerID := ContinuationReviewDefault(ws.Settings)
	if !enabled {
		return false, nil
	}
	if !issue.AssigneeType.Valid || issue.AssigneeType.String != "agent" || !issue.AssigneeID.Valid {
		return false, s.retireContinuationReview(ctx, q, issue.ID)
	}
	assignee, err := q.GetAgent(ctx, issue.AssigneeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, s.retireContinuationReview(ctx, q, issue.ID)
	}
	if err != nil {
		return false, err
	}
	excluded := continuationReviewExcluded(ws.Settings)
	_, isExcluded := excluded[agentKey(assignee.ID)]
	if assignee.ArchivedAt.Valid || !assignee.RuntimeID.Valid || isExcluded || agentKey(assignee.ID) == agentKey(reviewerID) {
		return false, s.retireContinuationReview(ctx, q, issue.ID)
	}
	reviewer, err := q.GetAgent(ctx, reviewerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if reviewer.ArchivedAt.Valid || !reviewer.RuntimeID.Valid {
		return false, nil
	}

	forwardText := forwardReviewInstruction(assignee.Name)
	mirrorText := mirrorReviewInstruction(reviewer.Name)

	// Each half needs a creator who may invoke the agent it wakes: dispatch
	// authorizes a rule through its creator and disables one whose creator cannot,
	// so arming without one would arm a rule that switches itself off on its first
	// dispatch. The agent's owner is the accountable human for what that agent runs.
	forwardCreator, reviewerUsable, err := s.reviewWatchCreator(ctx, q, issue.WorkspaceID, reviewer)
	if err != nil {
		return false, err
	}
	mirrorCreator, assigneeUsable, err := s.reviewWatchCreator(ctx, q, issue.WorkspaceID, assignee)
	if err != nil {
		return false, err
	}
	if !reviewerUsable || !assigneeUsable {
		return false, s.retireContinuationReview(ctx, q, issue.ID)
	}

	forward, err := s.armCanonicalHalf(ctx, q, issue, in.PrevAssigneeID, half{
		watch: ReviewWatchForward, wake: reviewer.ID, target: assignee.ID,
		creator: forwardCreator, instruction: forwardText, maxFires: reviewForwardMaxFires,
	})
	if err != nil {
		return false, err
	}
	mirror, err := s.armCanonicalHalf(ctx, q, issue, in.PrevAssigneeID, half{
		watch: ReviewWatchMirror, wake: assignee.ID, target: reviewer.ID,
		creator: mirrorCreator, instruction: mirrorText, maxFires: reviewMirrorMaxFires,
	})
	if err != nil {
		return false, err
	}
	slog.Debug("continuation review armed",
		"issue_id", util.UUIDToString(issue.ID),
		"forward_wakeup_id", util.UUIDToString(forward.ID),
		"mirror_wakeup_id", util.UUIDToString(mirror.ID))
	return true, nil
}

// half is one side of the pair: which agent it wakes, which assignee it tracks, and
// what it reads. The two halves differ only in which of those two columns is the
// filter, so one path writes both and the shape lookup stays readable.
type half struct {
	watch       string
	wake        pgtype.UUID // the agent the rule dispatches
	target      pgtype.UUID // the assignee the rule is filtered to
	creator     pgtype.UUID
	instruction string
	maxFires    int32
}

// armCanonicalHalf writes one half. It first looks for a canonical half that is
// already on the card but untagged — the shape the pre-tagging arming wave wrote —
// and adopts it, because the pair's unique indexes only cover tagged rows and would
// otherwise let this write add a second rule of the same kind next to the one that
// already exists. Only a rule that already tracks this card's current or previous
// assignee is a candidate, so an unrelated wakeup on the same card is never touched.
func (s *IssueWakeupService) armCanonicalHalf(ctx context.Context, q *db.Queries, issue db.Issue, prevAssigneeID pgtype.UUID, h half) (db.IssueWakeup, error) {
	if ids := assigneeCandidates(issue.AssigneeID, prevAssigneeID); len(ids) > 0 {
		var existing db.IssueWakeup
		var err error
		if h.watch == ReviewWatchForward {
			existing, err = q.FindCanonicalForwardRule(ctx, db.FindCanonicalForwardRuleParams{
				IssueID: issue.ID, AgentID: h.wake, AssigneeIds: ids,
			})
		} else {
			existing, err = q.FindCanonicalMirrorRule(ctx, db.FindCanonicalMirrorRuleParams{
				IssueID: issue.ID, FilterActorID: h.target, AgentIds: ids,
			})
		}
		if err == nil {
			if h.watch == ReviewWatchForward {
				return q.AdoptCanonicalForwardRule(ctx, db.AdoptCanonicalForwardRuleParams{
					ID: existing.ID, CreatedBy: h.creator, FilterAgentID: h.target,
					Instruction: h.instruction, MaxFires: int4(h.maxFires),
				})
			}
			return q.AdoptCanonicalMirrorRule(ctx, db.AdoptCanonicalMirrorRuleParams{
				ID: existing.ID, CreatedBy: h.creator, AgentID: h.wake,
				Instruction: h.instruction, MaxFires: int4(h.maxFires),
			})
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return db.IssueWakeup{}, err
		}
	}

	// Nothing to adopt: insert, and if a racing writer already inserted the tagged
	// half, re-point the row that won rather than the one this call lost.
	var created db.IssueWakeup
	var err error
	if h.watch == ReviewWatchForward {
		created, err = q.CreateReviewForwardRule(ctx, db.CreateReviewForwardRuleParams{
			ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, IssueID: issue.ID,
			AgentID: h.wake, CreatedBy: h.creator, Instruction: h.instruction,
			EventTypes:    []string{eventcontract.EventTaskCompleted, eventcontract.EventTaskFailed},
			FilterAgentID: h.target, MaxFires: int4(h.maxFires), Enabled: true,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return q.UpdateReviewForwardRule(ctx, db.UpdateReviewForwardRuleParams{
				AgentID: h.wake, CreatedBy: h.creator, FilterAgentID: h.target,
				Instruction: h.instruction, IssueID: issue.ID,
			})
		}
	} else {
		created, err = q.CreateReviewMirrorRule(ctx, db.CreateReviewMirrorRuleParams{
			ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, IssueID: issue.ID,
			AgentID: h.wake, CreatedBy: h.creator, Instruction: h.instruction,
			EventTypes:    []string{eventcontract.EventCommentCreated},
			FilterActorID: h.target, MaxFires: int4(h.maxFires), Enabled: true,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return q.UpdateReviewMirrorRule(ctx, db.UpdateReviewMirrorRuleParams{
				AgentID: h.wake, CreatedBy: h.creator, FilterActorID: h.target,
				Instruction: h.instruction, IssueID: issue.ID,
			})
		}
	}
	return created, err
}

// assigneeCandidates are the only rules an arm may adopt: the assignee being armed
// and the assignee this write replaced. A canonical half still pointed at the old
// assignee is the stale mirror this path has to reconcile; a half filtered to the
// reviewer for a third agent belongs to somebody else and is left alone.
func assigneeCandidates(current, prev pgtype.UUID) []pgtype.UUID {
	out := make([]pgtype.UUID, 0, 2)
	for _, id := range []pgtype.UUID{current, prev} {
		if !id.Valid {
			continue
		}
		seen := false
		for _, other := range out {
			if agentKey(other) == agentKey(id) {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, id)
		}
	}
	return out
}

func int4(v int32) pgtype.Int4 {
	return pgtype.Int4{Int32: v, Valid: true}
}

// retireContinuationReview deletes the pair when an issue no longer has an
// armable assignee. A forward rule left behind would wake the reviewer for a card
// they were never asked to review.
func (s *IssueWakeupService) retireContinuationReview(ctx context.Context, q *db.Queries, issueID pgtype.UUID) error {
	rows, err := q.DeleteReviewWatchPair(ctx, issueID)
	if err != nil {
		return err
	}
	if rows > 0 {
		slog.Debug("continuation review retired", "issue_id", util.UUIDToString(issueID), "rules_removed", rows)
	}
	return nil
}

// reviewWatchCreator is the human a review watcher is armed under: the agent's
// owner, who must still be a workspace member able to invoke that agent. A rule
// whose creator cannot invoke its agent is disabled by dispatch's authorization,
// so an agent with no invocable owner gets no watcher rather than a dead one.
func (s *IssueWakeupService) reviewWatchCreator(ctx context.Context, q *db.Queries, workspaceID pgtype.UUID, a db.Agent) (pgtype.UUID, bool, error) {
	if !a.OwnerID.Valid {
		return pgtype.UUID{}, false, nil
	}
	if _, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: a.OwnerID, WorkspaceID: workspaceID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return pgtype.UUID{}, false, nil
		}
		return pgtype.UUID{}, false, err
	}
	if !CanMemberInvokeAgent(ctx, q, a, a.OwnerID, workspaceID) {
		return pgtype.UUID{}, false, nil
	}
	return a.OwnerID, true, nil
}
