package service

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Every run a wakeup starts can carry trigger_owner with issue_wakeup evidence:
// one a member set, one an autopilot's run set, and the platform's own rule on
// an issue an autopilot created. Only the first was asked for by a person
// (MUL-11905). The runs here are written by the real dispatch paths, so the
// lineage read cannot drift from what they store.
func TestWakeupRunRequester(t *testing.T) {
	ctx := context.Background()
	facts := func(t *testing.T, f principalFixture, task pgtype.UUID, throughWakeups bool) db.GetDelegatedSubscriptionFactsRow {
		t.Helper()
		row, err := f.q.GetDelegatedSubscriptionFacts(ctx, db.GetDelegatedSubscriptionFactsParams{
			OriginTaskID: task, WorkspaceID: parseTestUUID(t, f.WorkspaceID), ThroughWakeups: throughWakeups,
		})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	check := func(t *testing.T, f principalFixture, task pgtype.UUID, want bool) {
		t.Helper()
		row := facts(t, f, task, true)
		if util.UUIDToString(row.OriginatorUserID) != f.UserID {
			t.Fatalf("originator = %s, want %s", util.UUIDToString(row.OriginatorUserID), f.UserID)
		}
		if _, got := attribution.HumanRequester(attribution.RequesterFacts{
			Originator: row.OriginatorUserID, RootSource: attribution.Source(row.RootSource.String), RootMemberWakeup: row.RootMemberWakeup,
		}); got != want {
			t.Fatalf("asked for by a person = %t, want %t (facts %+v)", got, want, row)
		}
		// Auto-subscription does not look past a wakeup.
		if row = facts(t, f, task, false); row.RootSource.String != string(attribution.SourceTriggerOwner) {
			t.Fatalf("root without through_wakeups = %q, want trigger_owner", row.RootSource.String)
		}
	}

	for _, tc := range []struct {
		name string
		// source is the originator_source of the run that set the wakeup;
		// empty when the member set it themselves.
		source string
		want   bool
	}{
		{"set by a member", "", true},
		{"set by a run a member started", "direct_human", true},
		{"set by an autopilot's run", "trigger_owner", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s, issue, agent := conditionFixture(t)
			var source pgtype.UUID
			if tc.source != "" {
				source = parseTestUUID(t, f.Task(t, agent, testutil.Cols{
					"issue_id": issue, "status": "completed", "runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id = '" + agent + "')"),
					"originator_user_id": f.UserID, "accountable_user_id": f.UserID, "originator_source": tc.source,
				}))
			}
			w, err := s.Create(ctx, issue, parseTestUUID(t, f.UserID), source, WakeupInput{
				AgentID: agent, Kind: "event", EventTypes: []string{"comment.created"}, Instruction: "Continue",
			})
			if err != nil {
				t.Fatal(err)
			}
			if err = s.Trigger(ctx, issue, w.ID, parseTestUUID(t, f.UserID)); err != nil {
				t.Fatal(err)
			}
			if w, err = f.q.LocklessWakeup(ctx, w.ID); err != nil || !w.LastTaskID.Valid {
				t.Fatalf("the wakeup started no run: %+v %v", w, err)
			}
			check(t, f, w.LastTaskID, tc.want)
		})
	}

	t.Run("platform rule on an autopilot's issue", func(t *testing.T) {
		f, s, issue, agent := conditionFixture(t)
		autopilotID, triggerID := f.autopilotWithTrigger(t, agent, f.UserID, f.UserID)
		f.Exec(t, `UPDATE issue SET status='in_progress', assignee_type='agent', assignee_id=$2,
			creator_type='agent', creator_id=$2, origin_type='autopilot', origin_id=$3 WHERE id=$1`, issue, agent, autopilotID)
		f.Insert(t, "autopilot_run", testutil.Cols{
			"autopilot_id": autopilotID, "trigger_id": triggerID, "issue_id": issue, "source": "schedule", "status": "completed",
		})
		child := f.Issue(t, "child", testutil.Cols{"parent_issue_id": issue, "status": "in_progress", "creator_type": "agent", "creator_id": agent})
		f.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id=$1", issue)
		if err := s.ProcessChildEvents(ctx, issue); err != nil {
			t.Fatal(err)
		}
		run := f.Task(t, agent, testutil.Cols{
			"issue_id": child, "status": "completed", "runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id = '" + agent + "')"),
			"originator_user_id": f.UserID, "accountable_user_id": f.UserID, "originator_source": "trigger_owner",
		})
		f.execAs(t, "agent", agent, run, "UPDATE issue SET status='done' WHERE id=$1", child)
		if err := s.ProcessChildEvents(ctx, issue); err != nil {
			t.Fatal(err)
		}
		var task pgtype.UUID
		if err := f.Pool.QueryRow(ctx, "SELECT id FROM agent_task_queue WHERE issue_id=$1 AND trigger_evidence_kind='issue_wakeup'", issue).Scan(&task); err != nil {
			t.Fatalf("child_done run was not created: %v", err)
		}
		check(t, f, task, false)
	})
}
