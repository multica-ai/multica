package service

import (
	"bytes"
	"context"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dbreader"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ListWorkspaceWaitingSummaries returns one waiting signal per open issue whose
// autonomous work is actively waiting, matching IssueHasActiveWork (MUL-10815,
// MUL-11687). In order of preference, the row describes:
//  1. self: the issue's own active continuation wakeup;
//  2. child_done: the system rule, while an open sub-issue has an active task
//     or an active continuation wakeup;
//  3. blockers_done: the system rule, while an open blocker has one.
//
// These are separate small statements because planning them as one usually cost
// more than running it: every reference to issue, issue_wakeup and
// agent_task_queue makes the planner check all of that table's indexes, and the
// blocker view adds more (MUL-11906). REPEATABLE READ gives them one snapshot,
// so the answer matches a single combined query.
func ListWorkspaceWaitingSummaries(ctx context.Context, starter dbreader.TxStarter, params db.ListWorkspaceSelfWaitingSummaryRowsParams) ([]db.ListWorkspaceSelfWaitingSummaryRowsRow, error) {
	tx, err := starter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY"); err != nil {
		return nil, err
	}
	q := db.New(tx)
	rows, err := q.ListWorkspaceSelfWaitingSummaryRows(ctx, params)
	if err != nil {
		return nil, err
	}
	rules, err := listWaitingSystemRules(ctx, q, params.WorkspaceID, params.HiddenProjectIds)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	byIssue := make(map[pgtype.UUID]int, len(rows)+len(rules))
	for i, row := range rows {
		byIssue[row.IssueID] = i
	}
	for _, rule := range rules {
		if i, ok := byIssue[rule.IssueID]; ok {
			// A system rule has no deadline, so neither has the whole wait.
			rows[i].WaitingUntil = pgtype.Timestamptz{}
			continue
		}
		byIssue[rule.IssueID] = len(rows)
		rows = append(rows, db.ListWorkspaceSelfWaitingSummaryRowsRow{
			IssueID: rule.IssueID, ID: rule.ID, WaitingSource: rule.SystemRule, AgentID: rule.AgentID,
			Kind: rule.Kind, Mode: rule.Mode, EventTypes: rule.EventTypes, Timezone: rule.Timezone,
			Condition: rule.Condition, CreatedAt: rule.CreatedAt,
			IssueTitle: rule.IssueTitle, IssueIdentifier: rule.IssueIdentifier, IssueStatus: rule.IssueStatus,
		})
	}
	slices.SortFunc(rows, func(a, b db.ListWorkspaceSelfWaitingSummaryRowsRow) int {
		return bytes.Compare(a.IssueID.Bytes[:], b.IssueID.Bytes[:])
	})
	return rows, nil
}

// listWaitingSystemRules returns the workspace's system rules that wait on an
// open issue with active work, child_done rules first.
func listWaitingSystemRules(ctx context.Context, q *db.Queries, workspaceID pgtype.UUID, hiddenProjectIDs []pgtype.UUID) ([]db.ListWorkspaceWaitingSystemRulesRow, error) {
	rules, err := q.ListWorkspaceWaitingSystemRules(ctx, db.ListWorkspaceWaitingSystemRulesParams{WorkspaceID: workspaceID, HiddenProjectIds: hiddenProjectIDs})
	if err != nil || len(rules) == 0 {
		return nil, err
	}
	var parents, blocked []pgtype.UUID
	for _, rule := range rules {
		if rule.SystemRule == SystemRuleChildDone {
			parents = append(parents, rule.IssueID)
		} else {
			blocked = append(blocked, rule.IssueID)
		}
	}

	// waiters maps each open sub-issue or blocker to the rules waiting on it.
	type waiter struct {
		systemRule string
		issueID    pgtype.UUID
	}
	waiters := map[pgtype.UUID][]waiter{}
	if len(parents) > 0 {
		children, err := q.ListOpenChildIDsByParents(ctx, db.ListOpenChildIDsByParentsParams{WorkspaceID: workspaceID, ParentIds: parents})
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			waiters[child.ID] = append(waiters[child.ID], waiter{SystemRuleChildDone, child.ParentIssueID})
		}
	}
	if len(blocked) > 0 {
		blockers, err := q.ListIssueBlockers(ctx, db.ListIssueBlockersParams{WorkspaceID: workspaceID, IssueIds: blocked})
		if err != nil {
			return nil, err
		}
		for _, blocker := range blockers {
			if !blocker.Closed.Bool {
				waiters[blocker.ID] = append(waiters[blocker.ID], waiter{SystemRuleBlockersDone, blocker.IssueID})
			}
		}
	}
	if len(waiters) == 0 {
		return nil, nil
	}

	active, err := q.ListIssuesWithActiveWork(ctx, db.ListIssuesWithActiveWorkParams{WorkspaceID: workspaceID, IssueIds: slices.Collect(maps.Keys(waiters))})
	if err != nil {
		return nil, err
	}
	waiting := map[waiter]bool{}
	for _, id := range active {
		for _, w := range waiters[id] {
			waiting[w] = true
		}
	}
	return slices.DeleteFunc(rules, func(rule db.ListWorkspaceWaitingSystemRulesRow) bool {
		return !waiting[waiter{rule.SystemRule, rule.IssueID}]
	}), nil
}
