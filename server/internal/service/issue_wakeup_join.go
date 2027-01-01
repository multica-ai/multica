package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Runs are serialized per issue and agent, so a wakeup never runs alongside
// another run of its agent; it runs after it. Four cases would make that later
// run a repeat, and a firing that hits one of them starts no run of its own:
//
//   - acknowledged: every input came from the agent itself, so it already
//     knows. An issue, comment, reaction or attachment event the agent
//     produced never wakes it. A satisfied condition its own unfinished run on
//     the issue brought about does not wake it either, when the rule is the
//     platform's or the agent set it up itself; a person's condition rule
//     carries an instruction the running agent does not have, so it still
//     runs afterwards.
//   - merged: a run of the agent that runs as the same person the rule's own
//     run would is waiting to start on the issue. The rule keeps its inputs,
//     and when a daemon that renders them claims that run it takes them along
//     (JoinWaitingWakeups): the instruction and facts ride in its prompt. The
//     inputs stay the rule's until that run starts; then the firing counts
//     like one that started a run (takenReceipts). If the run ends without
//     starting, or goes to an older daemon, the rule has its inputs back and
//     starts its own run.
//   - duplicate: the fact already reached a run of this agent on this card,
//     whichever rule received it (answeredWakeupFactKeys).
//   - review_settled: the fact is this agent's own review round ending on a
//     card that is still In Review, so the card waits on that review rather
//     than on another round of it (reviewRoundAlreadyDelivered).
const (
	wakeupOutcomeMerged        = "merged"
	wakeupOutcomeAcknowledged  = "acknowledged"
	wakeupOutcomeDuplicate     = "duplicate"
	wakeupOutcomeReviewSettled = "review_settled"
	maxJoinedWakeupNote        = 12000
)

// receiptActor reads who produced an event receipt. Coalesced receipts keep
// only the latest actor, so they never count as the agent's own.
func receiptActor(r db.IssueWakeupReceipt) (actorType, actorID string, single bool) {
	var p struct {
		ActorType string `json:"actor_type"`
		ActorID   string `json:"actor_id"`
		AgentID   string `json:"agent_id"`
		Count     int64  `json:"coalesced_count"`
	}
	_ = json.Unmarshal(r.Payload, &p)
	if p.ActorType == "" && p.AgentID != "" {
		p.ActorType, p.ActorID = "agent", p.AgentID
	}
	return p.ActorType, p.ActorID, p.Count <= 1
}

// acknowledgedBySelf reports whether every input of this firing came from the
// target agent itself (see the rules above).
func acknowledgedBySelf(ctx context.Context, q *db.Queries, w db.IssueWakeup, agentID, issueID pgtype.UUID, receipts []db.IssueWakeupReceipt) (bool, error) {
	if len(receipts) == 0 {
		return false, nil
	}
	agent := util.UUIDToString(agentID)
	ownRule := w.SystemRule.Valid
	if !ownRule && w.SourceTaskID.Valid {
		source, err := q.GetAgentTask(ctx, w.SourceTaskID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
		ownRule = err == nil && source.AgentID == agentID
	}
	var causes []string
	for _, r := range receipts {
		switch {
		case r.EventType == wakeupConditionEventType:
			if !ownRule {
				return false, nil
			}
			var p struct {
				SourceTaskIDs []string `json:"source_task_ids"`
			}
			_ = json.Unmarshal(r.Payload, &p)
			if len(p.SourceTaskIDs) == 0 {
				return false, nil
			}
			causes = append(causes, p.SourceTaskIDs...)
		case strings.HasPrefix(r.EventType, "task."), r.EventType == "time.due", r.EventType == wakeupManualEventType, r.EventType == wakeupTimeoutEventType:
			// A run ending, a time, a person's "wake now" and a deadline are
			// never the agent's own action.
			return false, nil
		default:
			// A rule that names the agent itself as the actor asked for this.
			if w.FilterActorType.String == "agent" && w.FilterActorID == agentID {
				return false, nil
			}
			actorType, actorID, single := receiptActor(r)
			if !single || actorType != "agent" || actorID != agent {
				return false, nil
			}
		}
	}
	if len(causes) == 0 {
		return true, nil
	}
	return allActiveRunsOf(ctx, q, agentID, issueID, causes)
}

// allActiveRunsOf reports whether these are all the agent's own unfinished runs
// on the issue. Without any it does not hold.
func allActiveRunsOf(ctx context.Context, q *db.Queries, agentID, issueID pgtype.UUID, runs []string) (bool, error) {
	var ids []pgtype.UUID
	for _, raw := range runs {
		id, err := util.ParseUUID(raw)
		if err != nil {
			return false, nil
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	active, err := q.CountActiveIssueRunsOfAgent(ctx, db.CountActiveIssueRunsOfAgentParams{Ids: ids, AgentID: agentID, IssueID: issueID})
	return err == nil && int(active) == len(ids), err
}

// hasWaitingRun reports whether a run of the agent that runs as this person
// is waiting to start on the issue. A firing then keeps its inputs for it.
func hasWaitingRun(ctx context.Context, q *db.Queries, issueID, agentID, runAs pgtype.UUID) (bool, error) {
	if !runAs.Valid {
		return false, nil
	}
	_, err := q.FindWaitingIssueRun(ctx, db.FindWaitingIssueRunParams{IssueID: issueID, AgentID: agentID, OriginatorUserID: runAs})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// answeredWakeupFactKeys returns which facts of this firing a run of this agent
// on this card already covers. Two rules that watch the same fact each receive
// it, so a firing whose facts are all covered is a replay of a run that exists.
// The answer is per fact, not per firing: a batch can mix a covered fact with a
// fresh one, and only the covered inputs may be dropped.
func answeredWakeupFactKeys(ctx context.Context, q *db.Queries, w db.IssueWakeup, receipts []db.IssueWakeupReceipt) (map[string]bool, error) {
	keys := make([]string, 0, len(receipts))
	seen := map[string]bool{}
	for _, r := range receipts {
		for _, key := range wakeupReceiptFactKeys(r) {
			if !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := q.ListAnsweredWakeupEventKeys(ctx, db.ListAnsweredWakeupEventKeysParams{IssueID: w.IssueID, AgentID: w.AgentID, EventKeys: keys})
	if err != nil {
		return nil, err
	}
	answered := make(map[string]bool, len(rows))
	for _, key := range rows {
		answered[key] = true
	}
	return answered, nil
}

// wakeupReceiptFactKeys is every fact one pending input stands for. The capture
// trigger keeps the first fact's key on the row for duplicate suppression while
// its payload carries the latest fact it coalesced behind it, so a single input
// can hold both an answered fact and a fresh one.
func wakeupReceiptFactKeys(r db.IssueWakeupReceipt) []string {
	var payload struct {
		EventID string `json:"event_id"`
	}
	_ = json.Unmarshal(r.Payload, &payload)
	keys := []string{r.EventKey}
	if payload.EventID != "" && payload.EventID != r.EventKey {
		keys = append(keys, payload.EventID)
	}
	return keys
}

// armedByItsOwnRun reports whether a rule was created by a run of the agent it
// wakes. That is the self-re-arming shape: each generation mints a rule the
// loop detector has never seen, so it needs the same protection as an event
// rule even though its input is a time rather than a fact.
func armedByItsOwnRun(ctx context.Context, q *db.Queries, w db.IssueWakeup) (bool, error) {
	if !w.SourceTaskID.Valid {
		return false, nil
	}
	source, err := q.GetAgentTask(ctx, w.SourceTaskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return source.AgentID == w.AgentID, nil
}

// reviewRoundAlreadyDelivered reports whether a run-ending input is the target
// agent closing the review round it just delivered. A card that is still In
// Review is waiting on that review, not on another round of it, so the end of
// the reviewer's own run starts no further run of the same agent on the same
// card. The two shapes review still needs stay actionable: a run of another
// agent ending is the handoff the review is waiting for, and a round that
// failed or was cancelled delivered nothing. A receipt that coalesced several
// run endings names only the latest one, so it is never read as this agent's
// own closed round.
func reviewRoundAlreadyDelivered(ctx context.Context, q *db.Queries, w db.IssueWakeup, issue db.Issue, r db.IssueWakeupReceipt) bool {
	if r.EventType != "task.completed" {
		return false
	}
	if issuestatus.Effective(ctx, q, issue.WorkspaceID, issue.Status) != issuestatus.InReview {
		return false
	}
	actorType, actorID, single := receiptActor(r)
	return single && actorType == "agent" && actorID == util.UUIDToString(w.AgentID)
}

// childDoneRunAs is who a child_done run for this agent runs as: whoever
// caused the parent to exist, as a run the parent's own assignment would
// start.
func childDoneRunAs(ctx context.Context, q *db.Queries, issue db.Issue, agent db.Agent) (attribution.Result, error) {
	attr := attributionForIssueTaskWithQueries(ctx, q, issue, pgtype.UUID{}, attribution.SourceDelegation, pgtype.UUID{})
	return applyAttributionFallbackWithQueries(ctx, q, attr, agent)
}

// joinedWakeupNote is what the run is told about a rule that joined it.
func joinedWakeupNote(w db.IssueWakeup, instruction string, receipts []db.IssueWakeupReceipt) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Wakeup %s fired while this run was waiting to start, so it did not start a run of its own; handle it in this run. Instruction:\n%s\nTrigger facts (read current state before deciding what to do):\n", util.UUIDToString(w.ID), instruction)
	for _, r := range receipts {
		line := r.EventType + " " + string(canonicalWakeupPayload(r.Payload)) + "\n"
		if b.Len()+len(line) > maxJoinedWakeupNote {
			b.WriteString(wakeupOmittedEvidence)
			break
		}
		b.WriteString(line)
	}
	return b.String()
}

type joinedWakeup struct {
	WakeupID string `json:"wakeup_id"`
	Revision int64  `json:"wakeup_revision"`
	Note     string `json:"note"`
	// TaskID identifies the attempt that reserved this joined wakeup. On a
	// reclaim of the same attempt or a retry whose reserving attempt never
	// started (releasing its reservation), the entry is re-validated against
	// pending receipts; once the reserving attempt started, takenReceipts
	// treats those receipts as consumed, so later retries preserve the entry.
	TaskID string `json:"task_id,omitempty"`
	// Chain records this joined rule's own causal chain contribution so
	// wakeup_chain can be recomputed from wakeup_base_chain + active joined
	// entries on reclaims and retries without duplicating rule IDs.
	Chain []string `json:"chain,omitempty"`
}

func joinedWakeupEqual(a, b joinedWakeup) bool {
	return a.WakeupID == b.WakeupID &&
		a.Revision == b.Revision &&
		a.Note == b.Note &&
		a.TaskID == b.TaskID &&
		slices.Equal(a.Chain, b.Chain)
}

type wakeupRuleRev struct {
	id  pgtype.UUID
	rev int64
}

type receiptHolderState uint8

const (
	receiptHolderActive receiptHolderState = iota
	receiptHolderStarted
	receiptHolderEndedUnstarted
)

func contextHasJoinedEntry(raw []byte, wakeupID string, revision int64) bool {
	if len(raw) == 0 {
		return false
	}
	var stored struct {
		Joined []joinedWakeup `json:"wakeup_joined"`
	}
	if json.Unmarshal(raw, &stored) != nil {
		return false
	}
	for _, e := range stored.Joined {
		if e.WakeupID == wakeupID && e.Revision == revision {
			return true
		}
	}
	return false
}

// joinedEntryStarted reports whether the attempt that reserved entry actually
// started. Once a reserving attempt starts, takenReceipts treats its reserved
// receipts as consumed rather than releasing them back to the rule, so retries
// must keep the entry. An attempt that ended without starting released its
// reservation, so the entry must be re-validated instead.
func joinedEntryStarted(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, entry joinedWakeup, taskCache map[pgtype.UUID]*db.AgentTaskQueue) (bool, error) {
	loadTask := func(id pgtype.UUID) (*db.AgentTaskQueue, error) {
		if cached, ok := taskCache[id]; ok {
			return cached, nil
		}
		row, err := q.GetAgentTask(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			taskCache[id] = nil
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		taskCache[id] = &row
		return &row, nil
	}
	taskIDStr := util.UUIDToString(task.ID)
	if entry.TaskID != "" {
		if entry.TaskID == taskIDStr {
			return false, nil
		}
		prevID, err := util.ParseUUID(entry.TaskID)
		if err != nil {
			return false, nil
		}
		prev, err := loadTask(prevID)
		if err != nil || prev == nil {
			return false, err
		}
		return prev.StartedAt.Valid || prev.Status == "running", nil
	}
	// Legacy entry written before TaskID was stamped: inherit only if a
	// started ancestor in this retry chain actually held this (wakeup_id,
	// wakeup_revision) entry or its receipt — not merely because some earlier
	// attempt started before this rule ever joined.
	wakeupUUID, validWakeupID := util.ParseUUID(entry.WakeupID)
	cur := task
	for range 16 {
		parentID := cur.RetryOfTaskID
		if !parentID.Valid {
			parentID = cur.ParentTaskID
		}
		if !parentID.Valid {
			return false, nil
		}
		parent, err := loadTask(parentID)
		if err != nil || parent == nil {
			return false, err
		}
		if parent.StartedAt.Valid || parent.Status == "running" {
			if contextHasJoinedEntry(parent.Context, entry.WakeupID, entry.Revision) {
				return true, nil
			}
			if validWakeupID == nil {
				hasReceipt, err := q.TaskHasWakeupReceipt(ctx, db.TaskHasWakeupReceiptParams{
					WakeupID: wakeupUUID,
					Revision: entry.Revision,
					TaskID:   parent.ID,
				})
				if err != nil {
					return false, err
				}
				if hasReceipt {
					return true, nil
				}
			}
		}
		cur = *parent
	}
	return false, nil
}

// classifyReceiptHolder mirrors takenReceipts' three branches so reserveForRun
// knows whether a receipt held by another task is still live, already taken by
// a started run, or released by a terminal run that never started.
func classifyReceiptHolder(ctx context.Context, q *db.Queries, taskID pgtype.UUID, cache map[pgtype.UUID]receiptHolderState) (receiptHolderState, error) {
	if state, ok := cache[taskID]; ok {
		return state, nil
	}
	holder, err := q.GetAgentTask(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		cache[taskID] = receiptHolderEndedUnstarted
		return receiptHolderEndedUnstarted, nil
	}
	if err != nil {
		return receiptHolderActive, err
	}
	var state receiptHolderState
	switch {
	case holder.StartedAt.Valid || holder.Status == "running":
		state = receiptHolderStarted
	case holder.Status == "completed" || holder.Status == "failed" || holder.Status == "cancelled":
		state = receiptHolderEndedUnstarted
	default:
		state = receiptHolderActive
	}
	cache[taskID] = state
	return state, nil
}

// removeRightmostSubsequence removes the rightmost contiguous occurrence of
// sub from chain, returning the updated slice. Used during rolling upgrades to
// clean up upstream IDs left behind in a legacy wakeup_chain when an unstarted
// legacy joined entry (which had no saved chain/base_chain) is re-reserved.
func removeRightmostSubsequence(chain, sub []string) []string {
	if len(sub) == 0 || len(sub) > len(chain) {
		return chain
	}
	for i := len(chain) - len(sub); i >= 0; i-- {
		if slices.Equal(chain[i:i+len(sub)], sub) {
			out := make([]string, 0, len(chain)-len(sub))
			out = append(out, chain[:i]...)
			out = append(out, chain[i+len(sub):]...)
			return out
		}
	}
	return chain
}

// JoinWaitingWakeups hands a run being claimed the inputs of the wakeup rules
// that waited for it and returns the run's context as the claim should render
// it. Call it only for a daemon that renders wakeup_joined. The inputs are
// reserved for the run, not consumed (see takenReceipts). What an earlier
// claim of the same run reserved — or an unstarted parent attempt reserved —
// is checked again, so a rule turned off, changed or no longer allowed since
// then drops out and gets its inputs back. A rule another writer holds keeps
// what this run itself reserved.
func (s *IssueWakeupService) JoinWaitingWakeups(ctx context.Context, task db.AgentTaskQueue) ([]byte, error) {
	if !task.IssueID.Valid || !task.OriginatorUserID.Valid || task.Status != "dispatched" {
		return task.Context, nil
	}
	var stored struct {
		Joined              []joinedWakeup `json:"wakeup_joined"`
		Chain               []string       `json:"wakeup_chain"`
		BaseChain           *[]string      `json:"wakeup_base_chain"`
		LegacyStrippedJoins []string       `json:"wakeup_legacy_stripped_joins"`
		Release             *struct{}      `json:"two_factor_release"`
	}
	_ = json.Unmarshal(task.Context, &stored)
	candidates, err := s.Tasks.Queries.ListWaitingWakeups(ctx, db.ListWaitingWakeupsParams{IssueID: task.IssueID, AgentID: task.AgentID})
	if stored.Release != nil {
		// Two-step verification released this run as the person saw it, so
		// nothing else rides along.
		candidates = nil
	}
	if err != nil || (len(candidates) == 0 && len(stored.Joined) == 0) {
		return task.Context, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	taskIDStr := util.UUIDToString(task.ID)
	taskCache := map[pgtype.UUID]*db.AgentTaskQueue{}
	inherited := make([]joinedWakeup, 0, len(stored.Joined))
	inheritedRevs := map[wakeupRuleRev]bool{}
	previous := map[pgtype.UUID]joinedWakeup{}
	var rules []pgtype.UUID
	for _, entry := range stored.Joined {
		started, err := joinedEntryStarted(ctx, s.Tasks.Queries, task, entry, taskCache)
		if err != nil {
			return task.Context, err
		}
		if started {
			// Already consumed by a started ancestor attempt: preserve across
			// retry claims even if the once rule is now disabled or deleted.
			inherited = append(inherited, entry)
			if id, err := util.ParseUUID(entry.WakeupID); err == nil {
				inheritedRevs[wakeupRuleRev{id: id, rev: entry.Revision}] = true
			}
			continue
		}
		if id, err := util.ParseUUID(entry.WakeupID); err == nil {
			if _, dup := previous[id]; !dup {
				rules = append(rules, id)
			}
			previous[id] = entry
		}
	}
	for _, id := range candidates {
		if _, ok := previous[id]; !ok {
			rules = append(rules, id)
		}
	}
	if len(rules) == 0 {
		return task.Context, nil
	}
	tx, err := s.Tasks.TxStarter.Begin(ctx)
	if err != nil {
		return task.Context, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SET LOCAL lock_timeout = '50ms'"); err != nil {
		return task.Context, err
	}
	q := s.Tasks.Queries.WithTx(tx)
	issue, err := q.GetIssue(ctx, task.IssueID)
	if err != nil {
		return task.Context, err
	}
	active, err := wakeupIssueActive(ctx, q, issue)
	if err != nil {
		return task.Context, err
	}
	hasBaseChain := stored.BaseChain != nil || len(stored.Joined) == 0
	var baseChain []string
	if stored.BaseChain != nil {
		baseChain = append([]string{}, (*stored.BaseChain)...)
	} else if len(stored.Joined) == 0 {
		baseChain = append([]string{}, stored.Chain...)
	}
	legacyStripped := map[string]int{}
	for _, id := range stored.LegacyStrippedJoins {
		legacyStripped[id]++
	}
	changed := len(inherited)+len(previous) != len(stored.Joined)
	joined := make([]joinedWakeup, 0, len(inherited)+len(rules))
	joined = append(joined, inherited...)
	legacyChain := append([]string{}, stored.Chain...)
	holderCache := map[pgtype.UUID]receiptHolderState{}
	for _, id := range rules {
		prev, had := previous[id]
		w, err := q.TryLockIssueWakeup(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			// Busy: keep only what THIS run itself reserved (it still holds the
			// live receipt lock). An unstarted ancestor's reservation was already
			// released and may be dispatching under the busy writer right now.
			// Deleted: nothing left.
			if _, err = q.LocklessWakeup(ctx, id); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return task.Context, err
			}
			if had && err == nil {
				ownsReservation := prev.TaskID == taskIDStr
				if !ownsReservation && prev.TaskID == "" {
					ownsReservation, err = q.TaskHoldsPendingWakeupReceipt(ctx, db.TaskHoldsPendingWakeupReceiptParams{
						WakeupID: id,
						Revision: prev.Revision,
						TaskID:   task.ID,
					})
					if err != nil {
						return task.Context, err
					}
				}
				if ownsReservation {
					joined = append(joined, prev)
				} else {
					changed = true
					if !hasBaseChain {
						legacyChain = removeRightmostSubsequence(legacyChain, []string{prev.WakeupID})
					}
				}
			} else if had {
				changed = true
				if !hasBaseChain {
					legacyChain = removeRightmostSubsequence(legacyChain, []string{prev.WakeupID})
				}
			}
			continue
		}
		if err != nil {
			return task.Context, err
		}
		entry, ruleChain, err := s.reserveForRun(ctx, q, issue, active, task, w, inheritedRevs, holderCache)
		if err != nil {
			return task.Context, err
		}
		if entry == nil {
			if had {
				changed = true
				if !hasBaseChain {
					legacyChain = removeRightmostSubsequence(legacyChain, []string{prev.WakeupID})
				}
			}
			continue
		}
		if hasBaseChain && legacyStripped[entry.WakeupID] > 0 {
			legacyStripped[entry.WakeupID]--
			if len(ruleChain) > 1 {
				// CreateRetryTask already removed the rightmost rule ID itself
				// from the legacy wakeup_chain; also remove any matching
				// upstream prefix left behind by the old claim before re-adding
				// the full ruleChain.
				baseChain = removeRightmostSubsequence(baseChain, ruleChain[:len(ruleChain)-1])
			}
		}
		joined = append(joined, *entry)
		if !had || !joinedWakeupEqual(prev, *entry) {
			changed = true
			if !hasBaseChain && !had {
				legacyChain = append(legacyChain, ruleChain...)
			}
		}
	}
	if !changed {
		return task.Context, nil
	}
	var chain []string
	if hasBaseChain {
		chain = append([]string{}, baseChain...)
		for _, e := range joined {
			chain = append(chain, e.Chain...)
		}
	} else {
		chain = legacyChain
	}
	if len(chain) > wakeupChainLimit {
		chain = chain[len(chain)-wakeupChainLimit:]
	}
	values := map[string]json.RawMessage{}
	_ = json.Unmarshal(task.Context, &values)
	values["wakeup_joined"], _ = json.Marshal(joined)
	delete(values, "wakeup_legacy_stripped_joins")
	if hasBaseChain {
		if baseChain == nil {
			baseChain = []string{}
		}
		values["wakeup_base_chain"], _ = json.Marshal(baseChain)
	}
	if len(chain) > 0 {
		values["wakeup_chain"], _ = json.Marshal(chain)
	} else if hasBaseChain {
		delete(values, "wakeup_chain")
	}
	next, _ := json.Marshal(values)
	updated, err := q.SetClaimedTaskContext(ctx, db.SetClaimedTaskContextParams{Context: next, ID: task.ID, DispatchedAt: task.DispatchedAt})
	if errors.Is(err, pgx.ErrNoRows) {
		// A newer claim of this run answers instead.
		return task.Context, nil
	}
	if err != nil {
		return task.Context, err
	}
	if err = tx.Commit(ctx); err != nil {
		return task.Context, err
	}
	return updated.Context, nil
}

// reserveForRun reserves one locked rule's pending inputs for the run and
// returns its entry, or releases what the run held and returns nil when the
// rule must not reach this run (or, for its own dispatch to decide, the inputs
// are the agent's own or close a loop).
func (s *IssueWakeupService) reserveForRun(ctx context.Context, q *db.Queries, issue db.Issue, active bool, task db.AgentTaskQueue, w db.IssueWakeup, inheritedRevs map[wakeupRuleRev]bool, holderCache map[pgtype.UUID]receiptHolderState) (*joinedWakeup, []string, error) {
	pending, err := q.ListPendingWakeupReceipts(ctx, db.ListPendingWakeupReceiptsParams{WakeupID: w.ID, Revision: w.Revision})
	if err != nil {
		return nil, nil, err
	}
	var receipts []db.IssueWakeupReceipt
	var held, free []pgtype.UUID
	onceAlreadyStarted := w.Mode == "once" && inheritedRevs[wakeupRuleRev{id: w.ID, rev: w.Revision}]
	for _, r := range pending {
		if len(w.Condition) > 0 && r.EventType != wakeupConditionEventType && r.EventType != wakeupTimeoutEventType && r.EventType != wakeupManualEventType {
			continue
		}
		switch r.TaskID {
		case task.ID:
			held = append(held, r.ID)
		case pgtype.UUID{}:
			free = append(free, r.ID)
		default:
			state, err := classifyReceiptHolder(ctx, q, r.TaskID, holderCache)
			if err != nil {
				return nil, nil, err
			}
			switch state {
			case receiptHolderStarted:
				if w.Mode == "once" {
					onceAlreadyStarted = true
				}
				continue
			case receiptHolderEndedUnstarted:
				free = append(free, r.ID)
			default:
				continue
			}
		}
		receipts = append(receipts, r)
	}
	release := func() (*joinedWakeup, []string, error) {
		if len(held) == 0 {
			return nil, nil, nil
		}
		return nil, nil, q.ReleaseWakeupReceipts(ctx, held)
	}
	if onceAlreadyStarted || len(receipts) == 0 || !active || w.DisabledAt.Valid || w.IssueID != task.IssueID {
		return release()
	}
	if _, err := q.FindPendingWakeupTask(ctx, util.UUIDToString(w.ID)); err == nil || !errors.Is(err, pgx.ErrNoRows) {
		// The rule's own run takes its inputs.
		if err != nil {
			return nil, nil, err
		}
		return release()
	}
	instruction, ok, err := s.mayJoin(ctx, q, issue, task, w)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return release()
	}
	if self, err := acknowledgedBySelf(ctx, q, w, task.AgentID, issue.ID, receipts); err != nil || self {
		if err != nil {
			return nil, nil, err
		}
		return release()
	}
	chain, loop, err := wakeupChain(ctx, q, w, receipts)
	if err != nil {
		return nil, nil, err
	}
	if loop {
		return release()
	}
	if len(free) > 0 {
		if err = q.ReserveWakeupReceipts(ctx, db.ReserveWakeupReceiptsParams{TaskID: task.ID, Ids: free}); err != nil {
			return nil, nil, err
		}
	}
	return &joinedWakeup{
		WakeupID: util.UUIDToString(w.ID),
		Revision: w.Revision,
		Note:     joinedWakeupNote(w, instruction, receipts),
		TaskID:   util.UUIDToString(task.ID),
		Chain:    chain,
	}, chain, nil
}

// mayJoin reports whether the run is one the rule's own run would be: the
// same agent, run as the same person, who may still use the agent. It returns
// the instruction the run gets.
func (s *IssueWakeupService) mayJoin(ctx context.Context, q *db.Queries, issue db.Issue, task db.AgentTaskQueue, w db.IssueWakeup) (string, bool, error) {
	agent, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: task.AgentID, WorkspaceID: w.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !w.SystemRule.Valid {
		if w.AgentID != task.AgentID || w.CreatedBy != task.OriginatorUserID || (w.Mode == "once" && w.LastTaskID.Valid) {
			return "", false, nil
		}
		if err := s.authorize(ctx, q, w.WorkspaceID, w.CreatedBy, agent); err != nil {
			if errors.Is(err, ErrWakeupForbidden) {
				err = nil
			}
			return "", false, err
		}
		return w.Instruction, true, nil
	}
	if !w.Enabled || issuestatus.IsParked(ctx, q, issue.WorkspaceID, issue.Status) {
		return "", false, nil
	}
	target, err := resolveWakeTarget(ctx, q, issue)
	if err != nil || target.Agent.ID != task.AgentID {
		return "", false, err
	}
	runAs, err := childDoneRunAs(ctx, q, issue, agent)
	if err != nil || runAs.UserID != task.OriginatorUserID {
		return "", false, err
	}
	var settings []byte
	if ws, err := q.GetWorkspace(ctx, issue.WorkspaceID); err == nil {
		settings = ws.Settings
	}
	return systemWakeupInstruction(withPermittedInstruction(ctx, q, w, agent), settings), true, nil
}

// takenRun is a run that took some of a rule's inputs along and has started.
type takenRun struct {
	task     db.AgentTaskQueue
	receipts []db.IssueWakeupReceipt
}

// takenReceipts sorts a rule's pending inputs by the run a claim reserved them
// for. It returns the free ones (including those of a run that ended without
// starting, which go back to the rule), whether a run that has not started
// yet still holds some, and the runs that started with some, whose inputs
// the caller consumes as a merged firing.
func takenReceipts(ctx context.Context, q *db.Queries, receipts []db.IssueWakeupReceipt) ([]db.IssueWakeupReceipt, bool, []takenRun, error) {
	byRun := map[pgtype.UUID][]db.IssueWakeupReceipt{}
	var runs []pgtype.UUID
	for _, r := range receipts {
		if r.TaskID.Valid {
			if _, ok := byRun[r.TaskID]; !ok {
				runs = append(runs, r.TaskID)
			}
			byRun[r.TaskID] = append(byRun[r.TaskID], r)
		}
	}
	if len(runs) == 0 {
		return receipts, false, nil, nil
	}
	released := map[pgtype.UUID]bool{}
	holding := false
	var taken []takenRun
	for _, id := range runs {
		task, err := q.GetAgentTask(ctx, id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, false, nil, err
		}
		switch {
		case err == nil && (task.StartedAt.Valid || task.Status == "running"):
			taken = append(taken, takenRun{task: task, receipts: byRun[id]})
		case err == nil && task.Status != "completed" && task.Status != "failed" && task.Status != "cancelled":
			holding = true
		default:
			ids := make([]pgtype.UUID, 0, len(byRun[id]))
			for _, r := range byRun[id] {
				ids = append(ids, r.ID)
				released[r.ID] = true
			}
			if err = q.ReleaseWakeupReceipts(ctx, ids); err != nil {
				return nil, false, nil, err
			}
		}
	}
	free := make([]db.IssueWakeupReceipt, 0, len(receipts))
	for _, r := range receipts {
		if released[r.ID] {
			r.TaskID = pgtype.UUID{}
		}
		if !r.TaskID.Valid {
			free = append(free, r)
		}
	}
	return free, holding, taken, nil
}

func receiptIDs(receipts []db.IssueWakeupReceipt) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(receipts))
	for _, r := range receipts {
		ids = append(ids, r.ID)
	}
	return ids
}

// JoinedWakeupNotes renders the wakeups that joined a run, for its prompt.
func JoinedWakeupNotes(context []byte) string {
	var stored struct {
		WakeupID string         `json:"wakeup_id"`
		Joined   []joinedWakeup `json:"wakeup_joined"`
	}
	if json.Unmarshal(context, &stored) != nil {
		return ""
	}
	notes := make([]string, 0, len(stored.Joined)+1)
	for _, j := range stored.Joined {
		if strings.TrimSpace(j.Note) != "" {
			notes = append(notes, strings.TrimSpace(j.Note))
		}
	}
	if len(notes) > 0 && stored.WakeupID != "" {
		notes = append(notes, "Because another wakeup joined this run, post a comment covering every wakeup rather than ending with a check-in.")
	}
	return strings.Join(notes, "\n\n")
}
