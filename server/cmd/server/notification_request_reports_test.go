package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// requestFixture is one issue on which members ask agents for separate things
// (MUL-12028).
type requestFixture struct {
	turnSettlementFixture
	bus     *events.Bus
	issueID string
}

func newRequestFixture(t *testing.T, issue testutil.Cols) *requestFixture {
	t.Helper()
	fx := &requestFixture{turnSettlementFixture: newTurnSettlementFixture(t), bus: newTurnTestBus(t)}
	fx.issueID = fx.f.Issue(t, t.Name(), issue)
	for _, table := range []string{"inbox_item", "issue_subscriber", "issue_unread", "issue_notify_cursor", "issue_wakeup"} {
		fx.f.Cleanup(t, `DELETE FROM `+table+` WHERE issue_id = $1`, fx.issueID)
	}
	return fx
}

func (fx *requestFixture) member(t *testing.T, name, reason string) string {
	t.Helper()
	email := "request-report-" + name + "@multica.ai"
	id := createNotificationMember(t, email)
	t.Cleanup(func() { cleanupTestUser(t, email) })
	addTestSubscriber(t, fx.issueID, "member", id, reason)
	return id
}

// shareLeader lets the member invoke the leader, which it needs to take a failed
// run over for them.
func (fx *requestFixture) shareLeader(t *testing.T, memberID string) {
	t.Helper()
	fx.f.Exec(t, `UPDATE agent SET permission_mode = 'public_to' WHERE id = $1`, fx.leaderID)
	fx.f.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": fx.leaderID, "target_type": "member", "target_id": memberID})
}

// ask posts a member's comment, in the thread of parent unless it is empty, and
// starts one run for each agent it addresses.
func (fx *requestFixture) ask(t *testing.T, memberID, parent string, agents ...string) (comment string, runs []string) {
	t.Helper()
	cols := testutil.Cols{"author_id": memberID}
	if parent != "" {
		cols["parent_id"] = parent
	}
	comment = fx.f.Comment(t, fx.issueID, "please look at this", cols)
	for _, agent := range agents {
		runs = append(runs, fx.run(t, agent, testutil.Cols{
			"trigger_comment_id": comment,
			"originator_user_id": memberID, "accountable_user_id": memberID, "originator_source": "direct_human",
		}))
	}
	return comment, runs
}

func (fx *requestFixture) run(t *testing.T, agent string, over testutil.Cols) string {
	t.Helper()
	cols := testutil.Cols{"runtime_id": fx.onlineRuntime, "issue_id": fx.issueID, "status": "running"}
	for k, v := range over {
		cols[k] = v
	}
	return fx.f.Task(t, agent, cols)
}

func (fx *requestFixture) say(t *testing.T, agent, run, parent, body string) string {
	t.Helper()
	cols := testutil.Cols{"author_type": "agent", "author_id": agent, "source_task_id": run}
	if parent != "" {
		cols["parent_id"] = parent
	}
	id := fx.f.Comment(t, fx.issueID, body, cols)
	publishAgentCommentEvent(fx.bus, fx.issueID, id, agent, body, "comment", &run)
	return id
}

func (fx *requestFixture) end(t *testing.T, run, status string) {
	t.Helper()
	fx.f.Exec(t, `UPDATE agent_task_queue SET status = $2, completed_at = now() WHERE id = $1`, run, status)
}

func (fx *requestFixture) complete(t *testing.T, agent, run string) {
	t.Helper()
	fx.end(t, run, "completed")
	publishTaskCompletedEvent(fx.bus, fx.issueID, agent, run)
}

func (fx *requestFixture) wantResults(t *testing.T, when, memberID string, want ...string) {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT details->>'comment_id' FROM inbox_item
		WHERE recipient_id = $1 AND issue_id = $2 AND type = 'new_comment'
	`, memberID, fx.issueID)
	if err != nil {
		t.Fatalf("list results: %v", err)
	}
	defer rows.Close()
	got := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan result: %v", err)
		}
		got = append(got, id)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("%s: results = %v, want %v", when, got, want)
	}
}

// wantUnread checks whose sidebar dot the issue has.
func (fx *requestFixture) wantUnread(t *testing.T, when string, want ...string) {
	t.Helper()
	got := slices.Sorted(maps.Keys(issueUnreadRows(t, fx.issueID)))
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("%s: unread for %v, want %v", when, got, want)
	}
}

// failInbox makes every inbox row for the member on this issue fail until the
// returned func is called.
func (fx *requestFixture) failInbox(t *testing.T, memberID string) (restore func()) {
	t.Helper()
	return fx.failWrites(t, "inbox_item", "NEW.recipient_id = '"+memberID+"'::uuid")
}

// failWrites makes the matching inserts on this issue fail until the returned
// func is called.
func (fx *requestFixture) failWrites(t *testing.T, table, when string) (restore func()) {
	t.Helper()
	name := "fail_" + table + "_" + strings.ReplaceAll(fx.issueID, "-", "")
	if err := testutil.ExecDDL(t.Context(), testPool, `
		CREATE FUNCTION `+name+`() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected'; END $$;
		CREATE TRIGGER `+name+` BEFORE INSERT ON `+table+` FOR EACH ROW
		WHEN (NEW.issue_id = '`+fx.issueID+`'::uuid AND `+when+`)
		EXECUTE FUNCTION `+name+`();
	`); err != nil {
		t.Fatalf("make %s writes fail: %v", table, err)
	}
	restore = sync.OnceFunc(func() {
		if err := testutil.ExecDDL(context.Background(), testPool, `
			DROP TRIGGER IF EXISTS `+name+` ON `+table+`;
			DROP FUNCTION IF EXISTS `+name+`();
		`); err != nil {
			t.Errorf("let %s writes succeed again: %v", table, err)
		}
	})
	t.Cleanup(restore)
	return restore
}

// age moves everything on the issue back in time, keeping its order.
func (fx *requestFixture) age(t *testing.T, by string) {
	t.Helper()
	fx.f.Exec(t, `
		UPDATE agent_task_queue
		SET created_at = created_at - $2::interval, started_at = started_at - $2::interval, completed_at = completed_at - $2::interval
		WHERE issue_id = $1`, fx.issueID, by)
	fx.f.Exec(t, `UPDATE comment SET created_at = created_at - $2::interval WHERE issue_id = $1`, fx.issueID, by)
	fx.f.Exec(t, `UPDATE issue_pending_report SET created_at = created_at - $2::interval WHERE issue_id = $1`, fx.issueID, by)
}

// Two requests on one issue deliver their own result when each is done,
// whichever finishes first and wherever they were asked.
func TestRequestReports_IndependentRequests(t *testing.T) {
	for _, place := range []string{"two threads", "one thread"} {
		for _, order := range []string{"first asked ends first", "last asked ends first", "both end together"} {
			t.Run(place+"/"+order, func(t *testing.T) {
				fx := newRequestFixture(t, nil)
				me := fx.member(t, "me", "manual")
				askA, runA := fx.ask(t, me, "", fx.workerA)
				parent := ""
				if place == "one thread" {
					parent = askA
				}
				askB, runB := fx.ask(t, me, parent, fx.workerB)
				a := fx.say(t, fx.workerA, runA[0], askA, "A is done")
				b := fx.say(t, fx.workerB, runB[0], askB, "B is done")
				fx.wantResults(t, "while both run", me)

				switch order {
				case "first asked ends first":
					fx.complete(t, fx.workerA, runA[0])
					fx.wantResults(t, "while B runs", me, a)
					fx.complete(t, fx.workerB, runB[0])
				case "last asked ends first":
					fx.complete(t, fx.workerB, runB[0])
					fx.wantResults(t, "while A runs", me, b)
					fx.complete(t, fx.workerA, runA[0])
				default:
					fx.end(t, runA[0], "completed")
					fx.end(t, runB[0], "completed")
					var wg sync.WaitGroup
					wg.Go(func() { publishTaskCompletedEvent(fx.bus, fx.issueID, fx.workerA, runA[0]) })
					wg.Go(func() { publishTaskCompletedEvent(fx.bus, fx.issueID, fx.workerB, runB[0]) })
					wg.Go(func() { sweepReports(t, fx.bus) })
					wg.Wait()
				}
				sweepReports(t, fx.bus)
				fx.wantResults(t, "at the end", me, a, b)
			})
		}
	}
}

// One agent asked twice, and one comment that asks two agents, are two requests
// each.
func TestRequestReports_SeparateRuns(t *testing.T) {
	t.Run("one agent asked twice", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		ask1, run1 := fx.ask(t, me, "", fx.workerA)
		ask2, run2 := fx.ask(t, me, "", fx.workerA)
		fx.f.Exec(t, `UPDATE agent_task_queue SET status = 'queued' WHERE id = $1`, run2[0])

		first := fx.say(t, fx.workerA, run1[0], ask1, "first answer")
		fx.complete(t, fx.workerA, run1[0])
		fx.wantResults(t, "second still queued", me, first)

		second := fx.say(t, fx.workerA, run2[0], ask2, "second answer")
		fx.complete(t, fx.workerA, run2[0])
		fx.wantResults(t, "at the end", me, first, second)
	})

	t.Run("one comment asks two agents", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		ask, runs := fx.ask(t, me, "", fx.workerA, fx.workerB)
		a := fx.say(t, fx.workerA, runs[0], ask, "A's view")
		fx.complete(t, fx.workerA, runs[0])
		fx.wantResults(t, "while B runs", me, a)
		b := fx.say(t, fx.workerB, runs[1], ask, "B's view")
		fx.complete(t, fx.workerB, runs[1])
		fx.wantResults(t, "at the end", me, a, b)
	})
}

// Two members each ask for something: both hear about both, on the issue and
// however strangers' issues are filtered, their own always.
func TestRequestReports_TwoMembers(t *testing.T) {
	t.Run("shared issue", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		ann, ben := fx.member(t, "ann", "manual"), fx.member(t, "ben", "manual")
		askA, runA := fx.ask(t, ann, "", fx.workerA)
		askB, runB := fx.ask(t, ben, "", fx.workerB)
		a := fx.say(t, fx.workerA, runA[0], askA, "for Ann")
		fx.complete(t, fx.workerA, runA[0])
		fx.wantResults(t, "Ann while Ben waits", ann, a)
		b := fx.say(t, fx.workerB, runB[0], askB, "for Ben")
		fx.complete(t, fx.workerB, runB[0])
		fx.wantResults(t, "Ann at the end", ann, a, b)
		fx.wantResults(t, "Ben at the end", ben, a, b)
	})

	t.Run("someone else's issue, answered outside the thread", func(t *testing.T) {
		fx := newRequestFixture(t, testutil.Cols{"assignee_type": "member", "assignee_id": testUserID})
		ann, ben := fx.member(t, "ann", "commenter"), fx.member(t, "ben", "commenter")
		_, runA := fx.ask(t, ann, "", fx.workerA)
		_, runB := fx.ask(t, ben, "", fx.workerB)
		a := fx.say(t, fx.workerA, runA[0], "", "for Ann")
		b := fx.say(t, fx.workerB, runB[0], "", "for Ben")
		fx.complete(t, fx.workerA, runA[0])
		fx.complete(t, fx.workerB, runB[0])
		fx.wantResults(t, "Ann", ann, a)
		fx.wantResults(t, "Ben", ben, b)
	})

	t.Run("one run answers both", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		ann, ben := fx.member(t, "ann", "manual"), fx.member(t, "ben", "manual")
		root, runs := fx.ask(t, ann, "", fx.workerA)
		more, _ := fx.ask(t, ben, root)
		progress := fx.say(t, fx.workerA, runs[0], root, "looking")
		a := fx.say(t, fx.workerA, runs[0], root, "for Ann")
		b := fx.say(t, fx.workerA, runs[0], more, "for Ben")
		fx.complete(t, fx.workerA, runs[0])
		fx.wantResults(t, "Ann", ann, a, b)
		fx.wantResults(t, "Ben", ben, a, b)
		_ = progress // replaced by the answer in the same place
	})
}

// A run that fails or is cancelled takes back only its own request's progress.
func TestRequestReports_AbortedRequest(t *testing.T) {
	for _, order := range []string{"after", "before"} {
		t.Run("another request fails "+order, func(t *testing.T) {
			fx := newRequestFixture(t, nil)
			me := fx.member(t, "me", "manual")
			root, runA := fx.ask(t, me, "", fx.workerA)
			more, runB := fx.ask(t, me, root, fx.workerB)
			a := fx.say(t, fx.workerA, runA[0], root, "A is done")
			fx.say(t, fx.workerB, runB[0], more, "B is halfway")
			fail := func() {
				fx.end(t, runB[0], "failed")
				publishTaskFailedEvent(fx.bus, fx.issueID, fx.workerB, runB[0], false)
			}
			if order == "before" {
				fail()
				fx.wantResults(t, "while A runs", me)
			}
			fx.complete(t, fx.workerA, runA[0])
			if order == "after" {
				fail()
			}
			sweepReports(t, fx.bus)
			fx.wantResults(t, "at the end", me, a)
			if got := countInboxRowsByType(t, me, fx.issueID, "task_failed"); got != 1 {
				t.Fatalf("task_failed = %d, want 1", got)
			}
		})
	}

	// Cancelling one of the agents a report was handed to does not take back
	// what the others finished afterwards.
	t.Run("cancelled before the last run finished", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		_, runs := fx.ask(t, me, "", fx.leaderID)
		helperA := fx.run(t, fx.workerA, testutil.Cols{"delegated_from_task_id": runs[0]})
		helperB := fx.run(t, fx.workerB, testutil.Cols{"delegated_from_task_id": runs[0]})
		fx.complete(t, fx.leaderID, runs[0])
		done := fx.say(t, fx.workerA, helperA, "", "done")
		fx.end(t, helperB, "cancelled")
		publishTaskCancelledEvent(fx.bus, fx.issueID, fx.workerB, helperB)
		fx.wantResults(t, "while the other helper runs", me)
		fx.complete(t, fx.workerA, helperA)
		fx.wantResults(t, "at the end", me, done)
	})
}

// An agent that stops to wait for something has finished for now. Its report is
// delivered, and the run that wakes up later delivers only what it adds.
func TestRequestReports_WaitsDoNotHoldAReport(t *testing.T) {
	wakeup := func(cols testutil.Cols) func(*testing.T, *requestFixture, string) {
		return func(t *testing.T, fx *requestFixture, run string) {
			all := testutil.Cols{
				"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": fx.issueID,
				"agent_id": fx.workerA, "created_by": testUserID, "source_task_id": run,
				"instruction": "check again", "kind": "event", "mode": "once", "enabled": true,
			}
			for k, v := range cols {
				all[k] = v
			}
			fx.f.Insert(t, "issue_wakeup", all)
		}
	}
	systemRule := testutil.Cols{"mode": "continuous", "source_task_id": nil}
	for name, wait := range map[string]func(*testing.T, *requestFixture, string){
		"next week":     wakeup(testutil.Cols{"kind": "at", "next_fire_at": time.Now().Add(7 * 24 * time.Hour)}),
		"pull request":  wakeup(testutil.Cols{"condition": `{"type":"pull_request","event":"checks_finished"}`, "next_fire_at": time.Now().Add(20 * time.Second)}),
		"until expired": wakeup(testutil.Cols{"expires_at": time.Now().Add(time.Hour)}),
		"sub-issue": func(t *testing.T, fx *requestFixture, run string) {
			child := fx.f.Issue(t, "running child", testutil.Cols{"parent_issue_id": fx.issueID, "status": "in_progress"})
			fx.f.Task(t, fx.workerB, testutil.Cols{"runtime_id": fx.onlineRuntime, "issue_id": child, "status": "running", "delegated_from_task_id": run})
			systemRule["system_rule"] = "child_done"
			wakeup(systemRule)(t, fx, run)
		},
		"blocker": func(t *testing.T, fx *requestFixture, _ string) {
			blocker := fx.f.Issue(t, "running blocker", testutil.Cols{"status": "in_progress"})
			fx.f.Task(t, fx.workerB, testutil.Cols{"runtime_id": fx.onlineRuntime, "issue_id": blocker, "status": "running"})
			// Adding a blocker creates the blockers_done rule.
			fx.f.InsertNoID(t, "issue_blocker", testutil.Cols{
				"workspace_id": testWorkspaceID, "issue_id": fx.issueID, "blocker_issue_id": blocker,
				"created_by_type": "member", "created_by_id": testUserID,
			}, "issue_id = $1 AND blocker_issue_id = $2", fx.issueID, blocker)
		},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newRequestFixture(t, nil)
			me := fx.member(t, "me", "manual")
			ask, runs := fx.ask(t, me, "", fx.workerA)
			report := fx.say(t, fx.workerA, runs[0], ask, "PR is up, waiting for checks")
			wait(t, fx, runs[0])
			fx.complete(t, fx.workerA, runs[0])
			fx.wantResults(t, "agent stopped to wait", me, report)
			if row := issueUnreadRows(t, fx.issueID)[me]; row != [2]string{"completed", runs[0]} {
				t.Fatalf("unread = %v, want [completed %s]", row, runs[0])
			}

			quiet := fx.run(t, fx.workerA, testutil.Cols{"delegated_from_task_id": runs[0]})
			fx.complete(t, fx.workerA, quiet)
			sweepReports(t, fx.bus)
			fx.wantResults(t, "woke up with nothing to say", me, report)

			woken := fx.run(t, fx.workerA, testutil.Cols{"delegated_from_task_id": quiet})
			update := fx.say(t, fx.workerA, woken, ask, "checks passed")
			fx.complete(t, fx.workerA, woken)
			fx.wantResults(t, "woke up with news", me, report, update)
		})
	}
}

// wakeup leaves a one-shot wait on the issue, created by run.
func (fx *requestFixture) wakeup(t *testing.T, run string, over testutil.Cols) {
	t.Helper()
	cols := testutil.Cols{
		"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": fx.issueID,
		"agent_id": fx.workerA, "created_by": testUserID, "source_task_id": run,
		"instruction": "check again", "kind": "event", "mode": "once", "enabled": true,
		"condition": `{"type":"pull_request","event":"checks_finished"}`,
	}
	maps.Copy(cols, over)
	fx.f.Insert(t, "issue_wakeup", cols)
}

// wantWaiting checks which of the member's results say that their request still
// waits for something.
func (fx *requestFixture) wantWaiting(t *testing.T, when, memberID string, want ...string) {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT details->>'comment_id' FROM inbox_item
		WHERE recipient_id = $1 AND issue_id = $2 AND type = 'new_comment' AND details->>$3 = 'true'
	`, memberID, fx.issueID, inbox.RequestWaitingDetail)
	if err != nil {
		t.Fatalf("list waiting results: %v", err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("scan waiting results: %v", err)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("%s: waiting results = %v, want %v", when, got, want)
	}
}

// A report says whether its own request still waits for something that will
// start it again, such as CI. The Inbox then tells "approved, waiting for CI"
// from a finished answer (MUL-12054).
func TestRequestReports_MarksItsOwnWait(t *testing.T) {
	for name, tc := range map[string]struct {
		wait testutil.Cols
		want bool
	}{
		"pull request":            {nil, true},
		"set time":                {testutil.Cols{"kind": "at", "condition": nil, "next_fire_at": time.Now().Add(time.Hour)}, true},
		"with a deadline":         {testutil.Cols{"expires_at": time.Now().Add(time.Hour)}, true},
		"past its deadline":       {testutil.Cols{"expires_at": time.Now().Add(-time.Hour)}, false},
		"turned off":              {testutil.Cols{"enabled": false}, false},
		"a rule that keeps going": {testutil.Cols{"mode": "continuous"}, false},
		"set by a person":         {testutil.Cols{"source_task_id": nil, "expires_at": time.Now().Add(time.Hour)}, false},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newRequestFixture(t, nil)
			me := fx.member(t, "me", "manual")
			ask, runs := fx.ask(t, me, "", fx.workerA)
			report := fx.say(t, fx.workerA, runs[0], ask, "PR is up")
			fx.wakeup(t, runs[0], tc.wait)
			fx.complete(t, fx.workerA, runs[0])
			fx.wantResults(t, "agent stopped", me, report)
			if tc.want {
				fx.wantWaiting(t, "agent stopped", me, report)
			} else {
				fx.wantWaiting(t, "agent stopped", me)
			}
		})
	}

	// "Approved, waiting for CI": the reviewer writes the report, and the leader
	// it goes back to sets the wait without a word.
	t.Run("set by another agent of the request", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		_, runs := fx.ask(t, me, "", fx.leaderID)
		fx.complete(t, fx.leaderID, runs[0])
		reviewer := fx.run(t, fx.workerA, testutil.Cols{"delegated_from_task_id": runs[0]})
		report := fx.say(t, fx.workerA, reviewer, "", "Approved. CI is still running.")
		leader := fx.run(t, fx.leaderID, testutil.Cols{"delegated_from_task_id": reviewer})
		fx.complete(t, fx.workerA, reviewer)
		fx.wantResults(t, "leader still runs", me)
		fx.wakeup(t, leader, testutil.Cols{"agent_id": fx.leaderID})
		fx.complete(t, fx.leaderID, leader)
		fx.wantWaiting(t, "leader waits for CI", me, report)

		fx.f.Exec(t, `UPDATE issue_wakeup SET enabled = false WHERE issue_id = $1`, fx.issueID)
		woken := fx.run(t, fx.leaderID, testutil.Cols{"delegated_from_task_id": leader})
		final := fx.say(t, fx.leaderID, woken, "", "CI is green, ready to merge")
		fx.complete(t, fx.leaderID, woken)
		fx.wantResults(t, "CI finished", me, report, final)
		fx.wantWaiting(t, "CI finished", me, report)
	})

	// One request waiting says nothing about the answer to another.
	t.Run("another request waits", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		askA, runA := fx.ask(t, me, "", fx.workerA)
		askB, runB := fx.ask(t, me, "", fx.workerB)
		a := fx.say(t, fx.workerA, runA[0], askA, "PR is up")
		fx.wakeup(t, runA[0], nil)
		fx.complete(t, fx.workerA, runA[0])
		b := fx.say(t, fx.workerB, runB[0], askB, "Here is the answer")
		fx.complete(t, fx.workerB, runB[0])
		fx.wantResults(t, "at the end", me, a, b)
		fx.wantWaiting(t, "at the end", me, a)
	})

	// Someone who followed the work live has the comment already; that row
	// becomes the result and says the same.
	t.Run("followed live", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		setNotificationPref(t, me, inbox.SquadHandoffsPref, "all")
		ask, runs := fx.ask(t, me, "", fx.workerA)
		report := fx.say(t, fx.workerA, runs[0], ask, "PR is up")
		fx.wantResults(t, "while it runs", me, report)
		fx.wakeup(t, runs[0], nil)
		fx.complete(t, fx.workerA, runs[0])
		fx.wantResults(t, "agent stopped", me, report)
		fx.wantWaiting(t, "agent stopped", me, report)
	})
}

// A report addressed to someone else reaches them when it is posted, and the
// person who asked once the request is done. Nobody else hears about it.
func TestRequestReports_DirectedAtSomeoneElse(t *testing.T) {
	fx := newRequestFixture(t, nil)
	asker := fx.member(t, "asker", "manual")
	named := fx.member(t, "named", "manual")
	bystander := fx.member(t, "bystander", "manual")
	ask, runs := fx.ask(t, asker, "", fx.workerA)
	report := fx.say(t, fx.workerA, runs[0], ask, "Done. "+memberMention(named)+" please merge")
	fx.wantResults(t, "while the run goes on", asker)
	fx.complete(t, fx.workerA, runs[0])

	fx.wantResults(t, "asker", asker, report)
	fx.wantResults(t, "named", named)
	fx.wantResults(t, "bystander", bystander)
	if got := countInboxRowsByType(t, named, fx.issueID, "mentioned"); got != 1 {
		t.Fatalf("mentioned = %d, want 1", got)
	}
	unread := issueUnreadRows(t, fx.issueID)
	if _, ok := unread[bystander]; len(unread) != 2 || ok {
		t.Fatalf("unread = %v, want the asker and the named member", unread)
	}
}

// A server from before issue_pending_report keeps one pending comment on the
// issue's cursor. Its report survives the switch, delivered exactly once.
func TestRequestReports_AdoptsPendingCursor(t *testing.T) {
	for _, running := range []bool{false, true} {
		t.Run(fmt.Sprintf("request running %t", running), func(t *testing.T) {
			fx := newRequestFixture(t, nil)
			me := fx.member(t, "me", "manual")
			ask, runs := fx.ask(t, me, "", fx.workerA)
			report := fx.f.Comment(t, fx.issueID, "waiting for CI", testutil.Cols{
				"author_type": "agent", "author_id": fx.workerA, "source_task_id": runs[0], "parent_id": ask,
			})
			fx.f.Exec(t, `
				INSERT INTO issue_notify_cursor (issue_id, workspace_id, pending_since, pending_comment_id, updated_at)
				VALUES ($1, $2, now() - interval '2 days', $3, now())
			`, fx.issueID, testWorkspaceID, report)
			if !running {
				fx.end(t, runs[0], "completed")
			}
			sweepReports(t, fx.bus)
			if running {
				fx.wantResults(t, "while the run goes on", me)
				if got := pendingReports(t, fx.issueID); !slices.Equal(got, []string{report}) {
					t.Fatalf("pending = %v, want %s", got, report)
				}
				fx.complete(t, fx.workerA, runs[0])
			}
			sweepReports(t, fx.bus)
			fx.wantResults(t, "at the end", me, report)
			cur, err := db.New(testPool).GetIssueNotifyCursor(context.Background(), parseUUID(fx.issueID))
			if err != nil || cur.PendingSince.Valid || cur.LastSettledCommentID != parseUUID(report) {
				t.Fatalf("cursor = %+v, err %v; want nothing pending and %s settled", cur, err, report)
			}
		})
	}
}

// A server from before issue_pending_report settles on the cursor and leaves
// the report's row here. Whoever it told does not hear about the comment again.
func TestRequestReports_DeliveredByOldServer(t *testing.T) {
	settle := func(t *testing.T, fx *requestFixture, comment, settledAt string) {
		t.Helper()
		fx.f.Exec(t, `
			INSERT INTO issue_notify_cursor (issue_id, workspace_id, last_settled_comment_id, settled_at, updated_at)
			VALUES ($1, $2, $3, now() - $4::interval, now())
			ON CONFLICT (issue_id) DO UPDATE
			SET last_settled_comment_id = EXCLUDED.last_settled_comment_id, settled_at = EXCLUDED.settled_at
		`, fx.issueID, testWorkspaceID, comment, settledAt)
	}
	tell := func(t *testing.T, fx *requestFixture, memberID, comment string) {
		t.Helper()
		fx.f.Exec(t, `
			INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, issue_id, type, title, details, archived)
			VALUES ($1, 'member', $2, $3, 'new_comment', 'report', jsonb_build_object('comment_id', $4::text, 'squad_result', 'true'), true)
		`, testWorkspaceID, memberID, fx.issueID, comment)
	}

	t.Run("one of two people told", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		ann, ben := fx.member(t, "ann", "manual"), fx.member(t, "ben", "manual")
		ask, runs := fx.ask(t, ann, "", fx.workerA)
		report := fx.say(t, fx.workerA, runs[0], ask, "done")
		fx.end(t, runs[0], "completed")
		tell(t, fx, ann, report)
		sweepReports(t, fx.bus)
		fx.wantResults(t, "told by the old server", ann, report)
		fx.wantResults(t, "not told yet", ben, report)
		// Ann may have read it since, so only Ben's sidebar dot is new.
		fx.wantUnread(t, "after the sweep", ben)
	})

	t.Run("everyone told and done reading", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me, muted, live := fx.member(t, "me", "manual"), fx.member(t, "muted", "manual"), fx.member(t, "live", "manual")
		setNotificationPref(t, muted, "comments", "muted")
		setNotificationPref(t, live, inbox.SquadHandoffsPref, "all")
		ask, runs := fx.ask(t, me, "", fx.workerA)
		report := fx.say(t, fx.workerA, runs[0], ask, "done")
		fx.end(t, runs[0], "completed")
		settle(t, fx, report, "5 minutes")
		tell(t, fx, me, report)
		sweepReports(t, fx.bus)
		fx.wantResults(t, "after the sweep", me, report)
		fx.wantUnread(t, "after the sweep")
	})

	t.Run("still writing the inbox rows", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		ask, runs := fx.ask(t, me, "", fx.workerA)
		report := fx.say(t, fx.workerA, runs[0], ask, "done")
		fx.end(t, runs[0], "completed")
		settle(t, fx, report, "1 second")
		sweepReports(t, fx.bus)
		fx.wantResults(t, "before the old server is done", me)
		tell(t, fx, me, report)
		settle(t, fx, report, "5 minutes")
		sweepReports(t, fx.bus)
		fx.wantResults(t, "after it", me, report)
		if got := pendingReports(t, fx.issueID); len(got) != 0 {
			t.Fatalf("pending = %v, want none", got)
		}
	})

	t.Run("a later comment of the same request", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		ask, runs := fx.ask(t, me, "", fx.workerA)
		fx.say(t, fx.workerA, runs[0], ask, "halfway")
		report := fx.f.Comment(t, fx.issueID, "done", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": runs[0], "parent_id": ask,
		})
		fx.end(t, runs[0], "completed")
		settle(t, fx, report, "5 minutes")
		tell(t, fx, me, report)
		sweepReports(t, fx.bus)
		fx.wantResults(t, "at the end", me, report)
	})

	t.Run("only one of a run's answers in two threads", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		ann, ben := fx.member(t, "ann", "manual"), fx.member(t, "ben", "manual")
		annAsks, runs := fx.ask(t, ann, "", fx.workerA)
		benAsks, _ := fx.ask(t, ben, "")
		forAnn := fx.say(t, fx.workerA, runs[0], annAsks, "yes")
		forBen := fx.say(t, fx.workerA, runs[0], benAsks, "no")
		fx.end(t, runs[0], "completed")
		settle(t, fx, forBen, "5 minutes")
		tell(t, fx, ann, forBen)
		tell(t, fx, ben, forBen)
		sweepReports(t, fx.bus)
		fx.wantResults(t, "at the end", ann, forAnn, forBen)
		fx.wantResults(t, "at the end", ben, forAnn, forBen)
	})
}

// During a deploy each comment of a run is handled by whichever server took the
// request. Asking the person a question leaves no result, wherever the progress
// comment before it was recorded.
func TestRequestReports_QuestionReplacesProgress(t *testing.T) {
	for _, tc := range []struct {
		name string
		// Which of the two comments a server from before issue_pending_report
		// handled. It keeps the progress on the cursor and clears only that.
		oldProgress, oldQuestion bool
	}{
		{"this server", false, false},
		{"progress on an older server", true, false},
		{"question on an older server", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newRequestFixture(t, nil)
			me, other := fx.member(t, "me", "manual"), fx.member(t, "other", "manual")
			ask, runs := fx.ask(t, me, "", fx.workerA)
			reply := testutil.Cols{"author_type": "agent", "author_id": fx.workerA, "source_task_id": runs[0], "parent_id": ask}
			if tc.oldProgress {
				halfway := fx.f.Comment(t, fx.issueID, "halfway", reply)
				fx.f.Exec(t, `
					INSERT INTO issue_notify_cursor (issue_id, workspace_id, pending_since, pending_comment_id, updated_at)
					VALUES ($1, $2, now(), $3, now())`, fx.issueID, testWorkspaceID, halfway)
			} else {
				fx.say(t, fx.workerA, runs[0], ask, "halfway")
			}
			question := json.RawMessage(`{"questions":[{"id":"q1","type":"single","title":"Which one?","options":[{"id":"a","label":"A"},{"id":"b","label":"B"}]}]}`)
			reply["question"] = string(question)
			id := fx.f.Comment(t, fx.issueID, "Which one?", reply)
			if !tc.oldQuestion {
				fx.bus.Publish(events.Event{
					Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: "agent", ActorID: fx.workerA,
					Payload: map[string]any{
						"comment": handler.CommentResponse{
							ID: id, IssueID: fx.issueID, AuthorType: "agent", AuthorID: fx.workerA, Content: "Which one?",
							Type: "comment", ParentID: &ask, SourceTaskID: &runs[0], Question: question,
						},
						"issue_title": "question", "issue_status": "in_progress",
					},
				})
			}
			fx.complete(t, fx.workerA, runs[0])
			sweepReports(t, fx.bus)
			fx.wantResults(t, "for the person asked", me)
			fx.wantResults(t, "for someone else", other)
			fx.wantUnread(t, "at the end", me)
			if got := pendingReports(t, fx.issueID); len(got) != 0 {
				t.Fatalf("pending = %v, want none", got)
			}
		})
	}
}

// A report stays pending until its notifications are stored, so a failed write
// is made up for by the next sweep, and nobody hears about it twice.
func TestRequestReports_RetriesFailedDelivery(t *testing.T) {
	fx := newRequestFixture(t, nil)
	ann, ben := fx.member(t, "ann", "manual"), fx.member(t, "ben", "manual")
	announced := map[string]int{}
	fx.bus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
		item := e.Payload.(map[string]any)["item"].(map[string]any)
		announced[item["recipient_id"].(string)]++
	})
	ask, runs := fx.ask(t, ann, "", fx.workerA)
	report := fx.say(t, fx.workerA, runs[0], ask, "done")

	restore := fx.failInbox(t, ben)
	fx.complete(t, fx.workerA, runs[0])
	if len(announced) != 0 {
		t.Fatalf("announced %v for rows that were rolled back", announced)
	}
	if got := pendingReports(t, fx.issueID); !slices.Equal(got, []string{report}) {
		t.Fatalf("pending = %v, want %s", got, report)
	}

	fx.wantUnread(t, "while nobody is told")

	restore()
	sweepReports(t, fx.bus)
	sweepReports(t, fx.bus)
	fx.wantResults(t, "Ann after recovery", ann, report)
	fx.wantResults(t, "Ben after recovery", ben, report)
	fx.wantUnread(t, "after recovery", ann, ben)
	if announced[ann] != 1 || announced[ben] != 1 {
		t.Fatalf("announced %v, want once each", announced)
	}
}

// A retry marks the same people unread the first attempt would have.
func TestRequestReports_RetryKeepsAudience(t *testing.T) {
	fx := newRequestFixture(t, nil)
	me, named, bystander := fx.member(t, "me", "manual"), fx.member(t, "named", "manual"), fx.member(t, "bystander", "manual")
	ask, runs := fx.ask(t, me, "", fx.workerA)
	report := fx.say(t, fx.workerA, runs[0], ask, "done "+memberMention(named))

	restore := fx.failInbox(t, me)
	fx.complete(t, fx.workerA, runs[0])
	fx.wantUnread(t, "while the result is not stored")

	restore()
	sweepReports(t, fx.bus)
	fx.wantResults(t, "after recovery", me, report)
	fx.wantResults(t, "after recovery", bystander)
	fx.wantUnread(t, "after recovery", me, named)
}

// The run that ended last decides, not the one whose event arrives last.
func TestRequestReports_EventsOutOfOrder(t *testing.T) {
	for _, lastStatus := range []string{"failed", "completed"} {
		t.Run("helper "+lastStatus, func(t *testing.T) {
			fx := newRequestFixture(t, nil)
			me := fx.member(t, "me", "manual")
			ask, runs := fx.ask(t, me, "", fx.leaderID)
			helper := fx.run(t, fx.workerA, testutil.Cols{"delegated_from_task_id": runs[0]})
			report := fx.say(t, fx.workerA, helper, ask, "halfway")
			fx.end(t, runs[0], "completed")
			fx.end(t, helper, lastStatus)

			publishTaskCompletedEvent(fx.bus, fx.issueID, fx.leaderID, runs[0])
			if lastStatus == "failed" {
				fx.wantResults(t, "after the leader's event", me)
				publishTaskFailedEvent(fx.bus, fx.issueID, fx.workerA, helper, false)
				sweepReports(t, fx.bus)
				fx.wantResults(t, "at the end", me)
				return
			}
			publishTaskCompletedEvent(fx.bus, fx.issueID, fx.workerA, helper)
			fx.wantResults(t, "at the end", me, report)
		})
	}
}

// A member who follows handoffs live gets the result too, once: the live row
// becomes the result, and a comment the live fan-out left out is delivered.
func TestRequestReports_FollowingHandoffsLive(t *testing.T) {
	follow := func(t *testing.T, fx *requestFixture, reason string) string {
		me := fx.member(t, "me", reason)
		setNotificationPref(t, me, inbox.SquadHandoffsPref, "all")
		return me
	}

	t.Run("already shown live", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := follow(t, fx, "manual")
		var refreshed, announced int
		fx.bus.Subscribe(protocol.EventInboxBatchRead, func(e events.Event) {
			if e.Payload.(map[string]any)["recipient_id"] == me {
				refreshed++
			}
		})
		fx.bus.Subscribe(protocol.EventInboxNew, func(events.Event) { announced++ })
		ask, runs := fx.ask(t, me, "", fx.workerA)
		_, other := fx.ask(t, me, "", fx.workerB)
		step := fx.say(t, fx.workerA, runs[0], ask, "looking")
		report := fx.say(t, fx.workerA, runs[0], ask, "done")
		fx.f.Exec(t, `UPDATE inbox_item SET read = true, settled_at = now() WHERE recipient_id = $1 AND issue_id = $2`, me, fx.issueID)
		fx.complete(t, fx.workerA, runs[0])
		fx.wantResults(t, "while the other request runs", me, step, report)
		if n := fx.f.Count(t, `SELECT count(*) FROM inbox_item WHERE recipient_id = $1 AND issue_id = $2
			AND settled_at IS NOT NULL AND details->>'comment_id' = $3`, me, fx.issueID, report); n != 0 {
			t.Error("the result is still settled by what was asked before it arrived")
		}

		handoff := map[string]bool{}
		rows, err := testPool.Query(t.Context(), `
			SELECT details->>'comment_id', COALESCE(details->>'squad_handoff' = 'true', false), read
			FROM inbox_item WHERE recipient_id = $1 AND issue_id = $2 AND type = 'new_comment'`, me, fx.issueID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var isHandoff, read bool
			if err := rows.Scan(&id, &isHandoff, &read); err != nil {
				t.Fatal(err)
			}
			if !read {
				t.Errorf("comment %s became unread again", id)
			}
			handoff[id] = isHandoff
		}
		if !handoff[step] || handoff[report] {
			t.Fatalf("marked as handoff: progress %t, result %t; want only the progress", handoff[step], handoff[report])
		}
		if announced != 2 || refreshed != 1 {
			t.Fatalf("announced %d, refreshed %d; want 2 live rows and one quiet refresh", announced, refreshed)
		}
		fx.complete(t, fx.workerB, other[0])
	})

	// The platform posts a missing reply after the run has completed. Once it is
	// there, any other event on the issue can settle the request.
	t.Run("another request finishes during the live delivery", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		ann, ben := fx.member(t, "ann", "manual"), fx.member(t, "ben", "manual")
		for _, m := range []string{ann, ben} {
			setNotificationPref(t, m, inbox.SquadHandoffsPref, "all")
		}
		ask, runs := fx.ask(t, ann, "", fx.leaderID)
		helper := fx.run(t, fx.workerA, testutil.Cols{"delegated_from_task_id": runs[0]})
		step := fx.say(t, fx.workerA, helper, ask, "halfway")
		_, other := fx.ask(t, ben, "", fx.workerB)
		fx.end(t, helper, "completed")
		fx.end(t, runs[0], "completed")

		interleaved := false
		fx.bus.Subscribe(protocol.EventInboxNew, func(events.Event) {
			if !interleaved {
				interleaved = true
				fx.complete(t, fx.workerB, other[0])
			}
		})
		report := fx.say(t, fx.leaderID, runs[0], ask, "done")
		publishTaskCompletedEvent(fx.bus, fx.issueID, fx.leaderID, runs[0])
		if !interleaved {
			t.Fatal("nothing was delivered live")
		}
		for name, m := range map[string]string{"Ann": ann, "Ben": ben} {
			fx.wantResults(t, name, m, step, report)
			var handoffs []string
			if err := testPool.QueryRow(t.Context(), `
				SELECT array_agg(details->>'comment_id') FROM inbox_item
				WHERE recipient_id = $1 AND issue_id = $2 AND details->>'squad_handoff' = 'true'`, m, fx.issueID).Scan(&handoffs); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(handoffs, []string{step}) {
				t.Errorf("%s: handoffs = %v, want only the progress %s", name, handoffs, step)
			}
		}
	})

	t.Run("a live row that cannot be stored", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		ann, ben := fx.member(t, "ann", "manual"), fx.member(t, "ben", "manual")
		for _, m := range []string{ann, ben} {
			setNotificationPref(t, m, inbox.SquadHandoffsPref, "all")
		}
		ask, runs := fx.ask(t, ann, "", fx.workerA)
		restore := fx.failInbox(t, ben)
		report := fx.say(t, fx.workerA, runs[0], ask, "done")
		restore()
		fx.wantResults(t, "Ann live", ann, report)
		fx.wantResults(t, "Ben live", ben)
		fx.complete(t, fx.workerA, runs[0])
		fx.wantResults(t, "Ann at the end", ann, report)
		fx.wantResults(t, "Ben at the end", ben, report)
	})

	t.Run("a mention that cannot be stored", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		ask, runs := fx.ask(t, me, "", fx.workerA)
		restore := fx.failInbox(t, me)
		report := fx.say(t, fx.workerA, runs[0], ask, memberMention(me)+" done")
		restore()
		fx.complete(t, fx.workerA, runs[0])
		fx.wantResults(t, "at the end", me, report)
	})

	t.Run("left out live on someone else's issue", func(t *testing.T) {
		fx := newRequestFixture(t, testutil.Cols{"assignee_type": "member", "assignee_id": testUserID})
		me := follow(t, fx, "commenter")
		_, runs := fx.ask(t, me, "", fx.workerA)
		report := fx.say(t, fx.workerA, runs[0], "", "done")
		fx.wantResults(t, "while the run goes on", me)
		fx.complete(t, fx.workerA, runs[0])
		fx.wantResults(t, "at the end", me, report)
	})
}

// commitHook runs once CompleteTask has committed the run's completion, before
// it posts the final reply.
type commitHook struct{ after func() }

func (h commitHook) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := testPool.Begin(ctx)
	return &hookedTx{Tx: tx, query: "-- name: CompleteAgentTask ", after: h.after}, err
}

// replyHook runs once the final reply is committed, before anything is done
// with it.
type replyHook struct{ after func() }

func (h replyHook) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := testPool.Begin(ctx)
	return &hookedTx{Tx: tx, query: "-- name: MarkOwedReplyPosted ", after: h.after}, err
}

type hookedTx struct {
	pgx.Tx
	query string // The hook runs after the transaction with this query.
	after func()
	found bool
}

func (tx *hookedTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	tx.found = tx.found || strings.Contains(sql, tx.query)
	return tx.Tx.QueryRow(ctx, sql, args...)
}

func (tx *hookedTx) Commit(ctx context.Context) error {
	err := tx.Tx.Commit(ctx)
	if err == nil && tx.found {
		tx.after()
	}
	return err
}

// The platform posts a silent run's final output as its reply once the run is
// marked completed. Whatever settles the issue in between leaves the draft that
// came before the reply alone.
func TestRequestReports_FinalReplyOnItsWay(t *testing.T) {
	// A worker's draft, handed to the leader who is about to finish.
	setup := func(t *testing.T) (fx *requestFixture, me, draft, leader string) {
		fx = newRequestFixture(t, nil)
		me = fx.member(t, "me", "manual")
		ask, runs := fx.ask(t, me, "", fx.workerA)
		draft = fx.say(t, fx.workerA, runs[0], ask, "draft for the leader")
		leader = fx.run(t, fx.leaderID, testutil.Cols{
			"trigger_comment_id": draft, "is_leader_task": true, "squad_id": fx.squadID, "started_at": testutil.Raw("clock_timestamp()"),
		})
		fx.complete(t, fx.workerA, runs[0])
		fx.wantResults(t, "while the leader runs", me)
		return fx, me, draft, leader
	}
	for _, meanwhile := range []string{"another request finishes", "the sweep runs", "a run of the same request finishes"} {
		t.Run(meanwhile, func(t *testing.T) {
			fx, me, _, leader := setup(t)
			var others []string
			finishOther := func() {}
			switch meanwhile {
			case "another request finishes":
				ask, runs := fx.ask(t, me, "", fx.workerB)
				others = append(others, fx.say(t, fx.workerB, runs[0], ask, "B is done"))
				finishOther = func() { fx.complete(t, fx.workerB, runs[0]) }
			case "a run of the same request finishes":
				helper := fx.run(t, fx.workerB, testutil.Cols{"delegated_from_task_id": leader})
				finishOther = func() { fx.complete(t, fx.workerB, helper) }
			}
			interleave := func() {
				finishOther()
				sweepReports(t, fx.bus)
				fx.wantResults(t, "before the final reply is posted", me, others...)
			}
			tasks := service.NewTaskService(db.New(testPool), commitHook{interleave}, nil, fx.bus)
			if _, err := tasks.CompleteTask(t.Context(), parseUUID(leader), []byte(`{"output": "Here is the final verified answer."}`), "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			var reply string
			if err := testPool.QueryRow(t.Context(), `SELECT id FROM comment WHERE issue_id = $1 AND source_task_id = $2`, fx.issueID, leader).Scan(&reply); err != nil {
				t.Fatal(err)
			}
			sweepReports(t, fx.bus)
			fx.wantResults(t, "at the end", me, append(others, reply)...)
		})
	}

	t.Run("a run with nothing to post", func(t *testing.T) {
		fx, me, draft, leader := setup(t)
		tasks := service.NewTaskService(db.New(testPool), testPool, nil, fx.bus)
		if _, err := tasks.CompleteTask(t.Context(), parseUUID(leader), []byte(`{"output": "Done."}`), "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		fx.wantResults(t, "at once", me, draft)
	})
}

// A final reply that could not be posted is still owed. The next sweep posts it
// once and delivers it; the draft before it never becomes the result.
func TestRequestReports_FinalReplyMissing(t *testing.T) {
	const answer = `{"output": "Here is the final verified answer."}`
	complete := func(t *testing.T, fx *requestFixture, starter service.TxStarter, run string) {
		t.Helper()
		if _, err := service.NewTaskService(db.New(testPool), starter, nil, fx.bus).
			CompleteTask(t.Context(), parseUUID(run), []byte(answer), "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	// Each leaves the run completed without its reply.
	lose := map[string]func(*testing.T, *requestFixture, string){
		"writing it failed": func(t *testing.T, fx *requestFixture, run string) {
			restore := fx.failWrites(t, "comment", "NEW.source_task_id = '"+run+"'::uuid")
			complete(t, fx, testPool, run)
			restore()
		},
		"the server stopped": func(t *testing.T, fx *requestFixture, run string) {
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				complete(t, fx, commitHook{runtime.Goexit}, run)
			}()
			<-stopped
		},
		"an older server stopped": func(t *testing.T, fx *requestFixture, run string) {
			fx.f.Exec(t, `UPDATE agent_task_queue SET status = 'completed', result = $2, completed_at = now() WHERE id = $1`, run, answer)
		},
	}
	reply := func(t *testing.T, fx *requestFixture, run string) string {
		t.Helper()
		var id string
		if err := testPool.QueryRow(t.Context(), `SELECT id FROM comment WHERE issue_id = $1 AND source_task_id = $2`, fx.issueID, run).Scan(&id); err != nil {
			t.Fatalf("the final reply: %v", err)
		}
		return id
	}

	for name, lose := range lose {
		t.Run("after a draft/"+name, func(t *testing.T) {
			fx := newRequestFixture(t, nil)
			me := fx.member(t, "me", "manual")
			ask, runs := fx.ask(t, me, "", fx.workerA)
			draft := fx.say(t, fx.workerA, runs[0], ask, "draft for the leader")
			leader := fx.run(t, fx.leaderID, testutil.Cols{"trigger_comment_id": draft, "started_at": testutil.Raw("clock_timestamp()")})
			fx.complete(t, fx.workerA, runs[0])
			otherAsk, other := fx.ask(t, me, "", fx.workerB)

			lose(t, fx, leader)
			b := fx.say(t, fx.workerB, other[0], otherAsk, "B is done")
			fx.complete(t, fx.workerB, other[0])
			sweepReports(t, fx.bus)
			fx.wantResults(t, "while the reply is missing", me, b)

			fx.age(t, "5 minutes")
			sweepReports(t, fx.bus)
			sweepReports(t, fx.bus)
			fx.wantResults(t, "after the sweep", me, b, reply(t, fx, leader))
			if got := pendingReports(t, fx.issueID); len(got) != 0 {
				t.Fatalf("pending = %v, want none", got)
			}
		})
	}

	t.Run("with nothing said before", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		_, runs := fx.ask(t, me, "", fx.workerA)
		lose["the server stopped"](t, fx, runs[0])
		fx.age(t, "5 minutes")
		sweepReports(t, fx.bus)
		fx.wantResults(t, "after the sweep", me, reply(t, fx, runs[0]))
	})

	// Two servers may both try, and the first may stop before telling anyone.
	t.Run("posted already", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		_, runs := fx.ask(t, me, "", fx.workerA)
		lose["the server stopped"](t, fx, runs[0])
		owed, err := db.New(testPool).ListPendingReports(t.Context(), parseUUID(fx.issueID))
		if err != nil || len(owed) != 1 {
			t.Fatalf("owed = %v, err %v; want one reply", owed, err)
		}
		silent := service.NewTaskService(db.New(testPool), testPool, nil, events.New())
		for range 2 {
			if err := silent.RetryFinalReply(t.Context(), owed[0]); err != nil {
				t.Fatal(err)
			}
		}
		fx.age(t, "5 minutes")
		sweepReports(t, fx.bus)
		fx.wantResults(t, "after the sweep", me, reply(t, fx, runs[0]))
	})

	// A run that went on in the meantime has newer results to tell.
	t.Run("another run of the request reported since", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		ask, runs := fx.ask(t, me, "", fx.leaderID)
		helper := fx.run(t, fx.workerA, testutil.Cols{"delegated_from_task_id": runs[0]})
		lose["the server stopped"](t, fx, runs[0])
		newer := fx.say(t, fx.workerA, helper, ask, "the helper's result")
		fx.complete(t, fx.workerA, helper)
		fx.wantResults(t, "while the reply is missing", me)
		fx.age(t, "5 minutes")
		sweepReports(t, fx.bus)
		fx.wantResults(t, "after the sweep", me, newer, reply(t, fx, runs[0]))
	})

	// The same agent answers another request while the reply is made up for. That
	// reply is not this run's answer.
	t.Run("the agent is on another request", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		_, a := fx.ask(t, me, "", fx.workerA)
		lose["the server stopped"](t, fx, a[0])
		fx.age(t, "5 minutes")
		_, b := fx.ask(t, me, "", fx.workerA)
		fx.f.Exec(t, `UPDATE agent_task_queue SET started_at = now() WHERE id = $1`, b[0])
		sweepReports(t, fx.bus)
		fx.wantResults(t, "while B runs", me, reply(t, fx, a[0]))
		complete(t, fx, testPool, b[0])
		fx.wantResults(t, "at the end", me, reply(t, fx, a[0]), reply(t, fx, b[0]))
	})

	// The server stopped after writing the reply, before anything handled it.
	silent := func(t *testing.T, fx *requestFixture, run, output string) {
		t.Helper()
		if _, err := service.NewTaskService(db.New(testPool), testPool, nil, events.New()).
			CompleteTask(t.Context(), parseUUID(run), []byte(output), "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	for name, remove := range map[string]string{
		"deleted":              `DELETE FROM comment WHERE id = $1`,
		"deleted with replies": `UPDATE comment SET content = '', deleted_at = now() WHERE id = $1`,
		"gone with its issue":  `WITH gone AS (DELETE FROM comment WHERE id = $1 RETURNING issue_id) DELETE FROM issue USING gone WHERE issue.id = gone.issue_id`,
	} {
		t.Run("written, then "+name, func(t *testing.T) {
			fx := newRequestFixture(t, nil)
			me := fx.member(t, "me", "manual")
			ask, runs := fx.ask(t, me, "", fx.workerA)
			draft := fx.say(t, fx.workerA, runs[0], ask, "draft for the leader")
			leader := fx.run(t, fx.leaderID, testutil.Cols{"trigger_comment_id": draft, "started_at": testutil.Raw("clock_timestamp()")})
			fx.complete(t, fx.workerA, runs[0])
			silent(t, fx, leader, answer)
			fx.f.Exec(t, remove, reply(t, fx, leader))
			fx.age(t, "5 minutes")
			sweepReports(t, fx.bus)
			sweepReports(t, fx.bus)
			fx.wantResults(t, "after the sweep", me)
			if got := pendingReports(t, fx.issueID); len(got) != 0 {
				t.Fatalf("pending = %v, want none", got)
			}
			if n := fx.f.Count(t, `SELECT count(*) FROM comment WHERE source_task_id = $1 AND deleted_at IS NULL`, leader); n != 0 {
				t.Fatal("posted the deleted reply again")
			}
		})
	}

	// A run completes after a settlement read the reports and before it reads the
	// runs. The settlement sees the reply reserved, and reserves no second one.
	for name, during := range map[string]bool{"before the run": false, "during the run": true} {
		t.Run("completed while settling, draft "+name, func(t *testing.T) {
			fx := newRequestFixture(t, nil)
			me := fx.member(t, "me", "manual")
			ask, runs := fx.ask(t, me, "", fx.workerA)
			var draft, leader string
			startLeader := func() {
				leader = fx.run(t, fx.leaderID, testutil.Cols{"delegated_from_task_id": runs[0], "started_at": testutil.Raw("clock_timestamp()")})
			}
			if during {
				startLeader()
			}
			draft = fx.say(t, fx.workerA, runs[0], ask, "draft for the leader")
			if !during {
				startLeader()
			}
			fx.complete(t, fx.workerA, runs[0])

			q := db.New(testPool)
			issueID := parseUUID(fx.issueID)
			committed, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			err := service.WithIssueNotifyLock(t.Context(), testPool, q, issueID, func(tx *db.Queries) error {
				pending, err := tx.ListPendingReports(t.Context(), issueID)
				if err != nil {
					return err
				}
				if len(pending) != 1 || pending[0].CommentID != parseUUID(draft) {
					t.Errorf("pending = %v, want the draft", pending)
				}
				go func() {
					defer close(done)
					complete(t, fx, commitHook{func() { close(committed); <-resume }}, leader)
				}()
				<-committed
				loaded, err := service.LoadRequestRuns(t.Context(), tx, issueID, pgtype.UUID{}, pending)
				if err != nil {
					return err
				}
				if !loaded.Running(parseUUID(runs[0])) {
					t.Error("the request counts as finished before its reply is posted")
				}
				return loaded.ReserveMissingReplies(t.Context())
			})
			if n := fx.f.Count(t, `SELECT count(*) FROM issue_pending_report WHERE owed_by_task_id = $1`, leader); n != 1 {
				t.Errorf("%d reservations, want 1", n)
			}
			close(resume)
			<-done
			if err != nil {
				t.Fatal(err)
			}
			fx.wantResults(t, "at the end", me, reply(t, fx, leader))
			if got := pendingReports(t, fx.issueID); len(got) != 0 {
				t.Fatalf("pending = %v, want none", got)
			}
		})
	}

	// The comment a run did post is gone because somebody deleted it.
	t.Run("deleted is not missing", func(t *testing.T) {
		fx := newRequestFixture(t, nil)
		me := fx.member(t, "me", "manual")
		ask, runs := fx.ask(t, me, "", fx.leaderID)
		helper := fx.run(t, fx.workerA, testutil.Cols{"delegated_from_task_id": runs[0]})
		complete(t, fx, testPool, runs[0])
		fx.f.Exec(t, `DELETE FROM comment WHERE id = $1`, reply(t, fx, runs[0]))
		result := fx.say(t, fx.workerA, helper, ask, "the helper's result")
		fx.age(t, "5 minutes")
		sweepReports(t, fx.bus)
		fx.complete(t, fx.workerA, helper)
		sweepReports(t, fx.bus)
		fx.wantResults(t, "at the end", me, result)
		if n := fx.f.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND source_task_id = $2`, fx.issueID, runs[0]); n != 0 {
			t.Fatalf("posted the deleted comment again")
		}
	})
}

// Runs lost with their runtime are marked failed together, then handled one by
// one. Handling the first does not take back what another has already reported:
// that one is about to be retried.
type dispatchFunc func(reply db.Comment)

func (f dispatchFunc) DispatchSynthesizedCommentTriggers(_ context.Context, _ db.Issue, reply db.Comment) {
	f(reply)
}

// The server that wrote a final reply is held up before it notifies anyone, and
// the sweep takes over. Whichever of them is first does all of it.
func TestRequestReports_FinalReplyTakenOver(t *testing.T) {
	// A run posts its final reply. listed is its reservation as a sweep saw it
	// before that. announce lets its server go on.
	write := func(t *testing.T, fx *requestFixture, run, output string, pending ...protocol.PendingIssueReply) (reply string, listed db.IssuePendingReport, announce func()) {
		t.Helper()
		var held []events.Event
		bus := events.New()
		bus.SubscribeAll(func(e events.Event) { held = append(held, e) })
		result, err := json.Marshal(map[string]string{"output": output})
		if err != nil {
			t.Fatal(err)
		}
		list := commitHook{func() {
			rows, err := db.New(testPool).ListPendingReports(t.Context(), parseUUID(fx.issueID))
			if err != nil || len(rows) != 1 || rows[0].ReplyPosted {
				t.Errorf("reservations = %v, err %v; want one, not posted", rows, err)
				return
			}
			listed = rows[0]
		}}
		if _, _, err := service.NewTaskService(db.New(testPool), list, nil, bus).
			CompleteTaskWithTransition(t.Context(), parseUUID(run), result, "", "", "", false, "", "", pending...); err != nil {
			t.Fatal(err)
		}
		if err := testPool.QueryRow(t.Context(), `SELECT id FROM comment WHERE source_task_id = $1`, run).Scan(&reply); err != nil {
			t.Fatalf("the final reply: %v", err)
		}
		return reply, listed, func() {
			for _, e := range held {
				fx.bus.Publish(e)
			}
		}
	}
	names := []string{"me", "quiet", "follower", "outsider"}
	wantInbox := func(t *testing.T, fx *requestFixture, when, reply string, want ...string) {
		t.Helper()
		rows, err := testPool.Query(t.Context(), `
			SELECT u.name || ': ' || i.type FROM inbox_item i JOIN "user" u ON u.id = i.recipient_id
			WHERE i.issue_id = $1 AND i.details->>'comment_id' = $2 AND u.name = ANY($3)`, fx.issueID, reply, names)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: inbox = %q, want %q", when, got, want)
		}
	}
	type people struct{ me, quiet, follower, outsider string }
	setup := func(t *testing.T) (*requestFixture, people) {
		t.Helper()
		fx := newRequestFixture(t, nil)
		ids := map[string]string{}
		for _, name := range names {
			ids[name] = fx.member(t, name, "manual")
			fx.f.Exec(t, `UPDATE "user" SET name = $2 WHERE id = $1`, ids[name], name)
		}
		p := people{ids["me"], ids["quiet"], ids["follower"], ids["outsider"]}
		fx.f.Exec(t, `DELETE FROM issue_subscriber WHERE issue_id = $1 AND user_id = $2`, fx.issueID, p.outsider)
		setNotificationPref(t, p.follower, inbox.SquadHandoffsPref, "all")
		return fx, p
	}

	for name, tc := range map[string]struct {
		output func(*requestFixture, people) string
		want   []string
	}{
		"a plain answer": {
			func(*requestFixture, people) string { return "Here is the answer." },
			[]string{"me: new_comment", "quiet: new_comment", "follower: new_comment"},
		},
		"mentions people": {
			func(_ *requestFixture, p people) string {
				return memberMention(p.me) + " " + memberMention(p.outsider) + " here is the answer."
			},
			[]string{"me: mentioned", "outsider: mentioned", "follower: new_comment"},
		},
		"mentions someone else": {
			func(_ *requestFixture, p people) string { return memberMention(p.outsider) + " here is the answer." },
			[]string{"me: new_comment", "outsider: mentioned", "follower: new_comment"},
		},
		"mentions everyone": {
			func(*requestFixture, people) string { return "[@all](mention://all/all) here is the answer." },
			[]string{"me: mentioned", "quiet: mentioned", "follower: mentioned", "outsider: mentioned"},
		},
	} {
		for _, first := range []string{"its server", "the sweep", "the sweep, with an old list", "both at once"} {
			t.Run(name+"/"+first, func(t *testing.T) {
				fx, p := setup(t)
				_, runs := fx.ask(t, p.me, "", fx.workerA)
				reply, listed, announce := write(t, fx, runs[0], tc.output(fx, p))
				fx.age(t, "5 minutes")
				switch first {
				case "its server":
					announce()
					sweepReports(t, fx.bus)
				case "the sweep", "the sweep, with an old list":
					if first != "the sweep" {
						q := db.New(testPool)
						if err := postOverdueReply(t.Context(), testPool, q, service.NewTaskService(q, testPool, nil, fx.bus), listed); err != nil {
							t.Fatal(err)
						}
					}
					sweepReports(t, fx.bus)
					wantInbox(t, fx, "after the sweep", reply, tc.want...)
					if _, ok := issueUnreadRows(t, fx.issueID)[p.me]; !ok {
						t.Fatal("the issue is not marked unread")
					}
					// Another request reports too, and they read both before the
					// server goes on.
					ask, other := fx.ask(t, p.me, "", fx.workerB)
					fx.say(t, fx.workerB, other[0], ask, "the other answer")
					fx.complete(t, fx.workerB, other[0])
					fx.f.Exec(t, `DELETE FROM issue_unread WHERE issue_id = $1`, fx.issueID)
					announce()
					fx.wantUnread(t, "read already")
				case "both at once":
					done := make(chan struct{})
					go func() { defer close(done); announce() }()
					sweepReports(t, fx.bus)
					<-done
				}
				sweepReports(t, fx.bus)
				wantInbox(t, fx, "at the end", reply, tc.want...)
				if got := pendingReports(t, fx.issueID); len(got) != 0 {
					t.Fatalf("pending = %v, want none", got)
				}
			})
		}
	}

	// A recovered CLI reply uses its own comment ID. Hold the original
	// notification until a second replica has seen the posted reservation.
	for _, first := range []string{"the sweep", "both at once", "the task was deleted", "the first notification failed"} {
		t.Run("recovered CLI mention/"+first, func(t *testing.T) {
			fx, p := setup(t)
			fx.f.Cleanup(t, "DELETE FROM task_comment_delivery WHERE issue_id=$1", fx.issueID)
			fx.f.Cleanup(t, "DELETE FROM comment_idempotency_receipt WHERE issue_id=$1", fx.issueID)
			parent, runs := fx.ask(t, p.me, "", fx.workerA)
			reply, _, announce := write(t, fx, runs[0], "done", protocol.PendingIssueReply{
				IssueID: fx.issueID, ParentID: parent, Content: memberMention(p.outsider) + " please review",
				IdempotencyKey: protocol.TaskCommentKeyPrefix + strings.Repeat(strings.ReplaceAll(runs[0], "-", ""), 2),
			})
			if first == "the task was deleted" {
				fx.f.Exec(t, "DELETE FROM agent_task_queue WHERE id=$1", runs[0])
			}
			if first == "the first notification failed" {
				restore := fx.failInbox(t, p.follower)
				announce()
				restore()
				wantInbox(t, fx, "transaction rolled back", reply)
			}
			fx.age(t, "5 minutes")
			if first == "the sweep" {
				wantHiddenFromLegacySweep(t, fx)
			}
			if first != "both at once" {
				sweepReports(t, fx.bus)
				announce()
			} else {
				done := make(chan struct{})
				go func() { defer close(done); announce() }()
				sweepReports(t, fx.bus)
				<-done
			}
			sweepReports(t, fx.bus)
			if first == "the task was deleted" {
				wantInbox(t, fx, "after the run is gone", reply, "outsider: mentioned", "follower: new_comment")
			} else {
				wantInbox(t, fx, "after both replicas", reply, "me: new_comment", "outsider: mentioned", "follower: new_comment")
			}
			if got := pendingReports(t, fx.issueID); len(got) != 0 {
				t.Fatalf("pending = %v, want none", got)
			}
		})
	}

	// A handoff is not the result, unless nobody took over. The agent is started
	// once, by whoever is first.
	for _, first := range []string{"its server", "the sweep", "the sweep, then its server"} {
		for _, taken := range []bool{true, false} {
			t.Run(fmt.Sprintf("hands over/%s/taken %t", first, taken), func(t *testing.T) {
				fx, p := setup(t)
				_, runs := fx.ask(t, p.me, "", fx.workerA)
				output := agentMention(fx.workerB) + " please check"
				reply := util.UUIDToString(service.FinalReplyID(parseUUID(runs[0])))
				var next string
				starts := 0
				server := func(starter service.TxStarter) *service.TaskService {
					tasks := service.NewTaskService(db.New(testPool), starter, nil, fx.bus)
					tasks.CommentTriggers = dispatchFunc(func(db.Comment) {
						starts++
						if taken {
							// Its runtime is away, which does not hold the request.
							next = fx.run(t, fx.workerB, testutil.Cols{
								"trigger_comment_id": reply, "status": "queued", "runtime_id": fx.offlineRuntime,
							})
						}
					})
					return tasks
				}
				sweep := func() {
					fx.age(t, "5 minutes")
					if err := postOverdueReplies(t.Context(), testPool, db.New(testPool), server(testPool)); err != nil {
						t.Error(err)
					}
				}
				complete := func(tasks *service.TaskService) {
					if _, err := tasks.CompleteTask(t.Context(), parseUUID(runs[0]), []byte(`{"output": "`+output+`"}`), "", "", "", false, "", ""); err != nil {
						t.Fatal(err)
					}
				}
				switch first {
				case "its server":
					complete(server(testPool))
				case "the sweep":
					// Its server went no further than writing the reply.
					write(t, fx, runs[0], output)
					sweep()
				case "the sweep, then its server":
					complete(server(replyHook{sweep}))
				}
				if starts != 1 {
					t.Errorf("tried to start the agent %d times, want 1", starts)
				}
				sweepReports(t, fx.bus)
				if !taken {
					wantInbox(t, fx, "nobody took over", reply, "me: new_comment", "quiet: new_comment", "follower: new_comment")
					fx.wantUnread(t, "nobody took over", p.me, p.quiet, p.follower)
					return
				}
				wantInbox(t, fx, "handed over", reply, "follower: new_comment")
				for name, id := range map[string]string{"me": p.me, "quiet": p.quiet} {
					if _, ok := issueUnreadRows(t, fx.issueID)[id]; ok {
						t.Fatalf("handed over: marked unread for %s", name)
					}
				}
				result := fx.say(t, fx.workerB, next, reply, "checked")
				fx.complete(t, fx.workerB, next)
				wantInbox(t, fx, "at the end", reply, "follower: new_comment")
				wantInbox(t, fx, "the result", result, "me: new_comment", "quiet: new_comment", "follower: new_comment")
			})
		}
	}

	for name, remove := range map[string]string{
		"deleted":              `DELETE FROM comment WHERE id = $1`,
		"deleted with replies": `UPDATE comment SET content = '', deleted_at = now() WHERE id = $1`,
	} {
		t.Run(name, func(t *testing.T) {
			fx, p := setup(t)
			_, runs := fx.ask(t, p.me, "", fx.workerA)
			reply, _, announce := write(t, fx, runs[0], memberMention(p.outsider)+" here is the answer.")
			fx.f.Exec(t, remove, reply)
			announce()
			sweepReports(t, fx.bus)
			wantInbox(t, fx, "at the end", reply)
			if got := pendingReports(t, fx.issueID); len(got) != 0 {
				t.Fatalf("pending = %v, want none", got)
			}
		})
	}

	// A later comment replaces the reply as the result, but not its mention.
	for _, first := range []string{"its server", "the sweep"} {
		t.Run("replaced meanwhile/"+first, func(t *testing.T) {
			fx, p := setup(t)
			ask, runs := fx.ask(t, p.me, "", fx.workerA)
			helper := fx.run(t, fx.workerB, testutil.Cols{"delegated_from_task_id": runs[0]})
			reply, _, announce := write(t, fx, runs[0], memberMention(p.outsider)+" please review")
			last := fx.say(t, fx.workerB, helper, ask, "all done")
			fx.complete(t, fx.workerB, helper)
			fx.age(t, "5 minutes")
			if first == "its server" {
				announce()
			}
			sweepReports(t, fx.bus)
			wantInbox(t, fx, "the reply", reply, "outsider: mentioned", "follower: new_comment")
			fx.wantResults(t, "the result", p.me, last)
			if n := fx.f.Count(t, `SELECT count(*) FROM issue_subscriber WHERE issue_id = $1 AND user_id = $2`, fx.issueID, p.outsider); n != 1 {
				t.Fatal("the mentioned member does not follow the issue")
			}
		})
	}

	// Its server notifies nobody rather than some, or the sweep would tell them
	// again.
	t.Run("recording it failed", func(t *testing.T) {
		fx, p := setup(t)
		_, runs := fx.ask(t, p.me, "", fx.workerA)
		reply, _, announce := write(t, fx, runs[0], memberMention(p.me)+" here is the answer.")
		restore := fx.failWrites(t, "issue_pending_report", "TRUE")
		announce()
		restore()
		fx.age(t, "5 minutes")
		sweepReports(t, fx.bus)
		wantInbox(t, fx, "after the sweep", reply, "me: mentioned", "follower: new_comment")
	})
}

func TestRequestReports_FailedTogether(t *testing.T) {
	fx := newRequestFixture(t, nil)
	me := fx.member(t, "me", "manual")
	_, given := fx.ask(t, me, "", fx.workerA)
	ask, retried := fx.ask(t, me, "", fx.workerB)
	report := fx.say(t, fx.workerB, retried[0], ask, "B is done")
	fx.f.Exec(t, `
		UPDATE agent_task_queue
		SET status = 'failed', failure_reason = 'runtime_offline', completed_at = now(),
		    max_attempts = 2, attempt = CASE WHEN id = $1 THEN 2 ELSE 1 END
		WHERE id IN ($1, $2)`, given[0], retried[0])
	q := db.New(testPool)
	var lost []db.AgentTaskQueue
	for _, id := range []string{given[0], retried[0]} {
		task, err := q.GetAgentTask(t.Context(), parseUUID(id))
		if err != nil {
			t.Fatal(err)
		}
		lost = append(lost, task)
	}
	if n := service.NewTaskService(q, testPool, nil, fx.bus).HandleFailedTasks(t.Context(), lost); n != 1 {
		t.Fatalf("retried %d runs, want 1", n)
	}
	var retry string
	if err := testPool.QueryRow(t.Context(), `SELECT id FROM agent_task_queue WHERE retry_of_task_id = $1`, retried[0]).Scan(&retry); err != nil {
		t.Fatal(err)
	}
	fx.wantResults(t, "while the retry waits", me)
	fx.complete(t, fx.workerB, retry)
	fx.wantResults(t, "after a retry with nothing to add", me, report)
}

// While a coordinator takes a failed run over, the request stays open and the
// failure is not announced. When nobody takes it over, for example because the
// issue is closed, the report that was waiting is all there is to deliver.
func TestRequestReports_FailedRunNobodyTakesOver(t *testing.T) {
	// failHelper has the leader hand the work to workerA, whose run reports and
	// then fails for good.
	failHelper := func(t *testing.T, status string) (fx *requestFixture, me, report, signal string) {
		t.Helper()
		fx = newRequestFixture(t, testutil.Cols{"status": status})
		me = fx.member(t, "me", "manual")
		fx.shareLeader(t, me)
		_, runs := fx.ask(t, me, "", fx.leaderID)
		helper := fx.run(t, fx.workerA, testutil.Cols{"delegated_from_task_id": runs[0]})
		fx.complete(t, fx.leaderID, runs[0])
		report = fx.say(t, fx.workerA, helper, "", "fixed and merged")
		fx.end(t, helper, "failed")
		q := db.New(testPool)
		task, err := q.GetAgentTask(t.Context(), parseUUID(helper))
		if err != nil {
			t.Fatal(err)
		}
		service.NewTaskService(q, testPool, nil, fx.bus).HandleFailedTasks(t.Context(), []db.AgentTaskQueue{task})
		if err := testPool.QueryRow(t.Context(), `
			SELECT id FROM comment WHERE source_task_id = $1 AND type = 'progress_update' AND recovery_settled_at IS NULL
		`, helper).Scan(&signal); err != nil {
			t.Fatalf("find the recovery signal: %v", err)
		}
		if got := countInboxRowsByType(t, me, fx.issueID, "task_failed"); got != 0 {
			t.Fatalf("task_failed = %d, want 0 while a recovery is expected", got)
		}
		return fx, me, report, signal
	}
	recoveryRun := func(t *testing.T, fx *requestFixture) (id string) {
		t.Helper()
		if err := testPool.QueryRow(t.Context(), `
			SELECT id FROM agent_task_queue WHERE issue_id = $1 AND trigger_evidence_kind = 'delegated_failure'
		`, fx.issueID).Scan(&id); err != nil {
			t.Fatalf("find the recovery run: %v", err)
		}
		return id
	}

	for _, status := range []string{"done", "cancelled", "backlog"} {
		t.Run(status, func(t *testing.T) {
			fx, me, report, _ := failHelper(t, status)
			sweepReports(t, fx.bus)
			fx.wantResults(t, "right after the failure", me)

			fx.age(t, "20 minutes")
			sweepReports(t, fx.bus)
			fx.wantResults(t, "when nobody took over", me, report)
			fx.wantUnread(t, "when nobody took over", me)
			if got := pendingReports(t, fx.issueID); len(got) != 0 {
				t.Fatalf("pending = %v, want none", got)
			}
			sweepReports(t, fx.bus)
			fx.wantResults(t, "after another sweep", me, report)
		})
	}

	t.Run("the coordinator is on it", func(t *testing.T) {
		fx, me, _, _ := failHelper(t, "in_progress")
		recovery := recoveryRun(t, fx)
		// Its runtime goes away for a while. The run still has the signal.
		fx.f.Exec(t, `UPDATE agent_task_queue SET runtime_id = $2 WHERE id = $1`, recovery, fx.offlineRuntime)
		fx.age(t, "20 minutes")
		sweepReports(t, fx.bus)
		fx.wantResults(t, "while the recovery is queued", me)

		fx.f.Exec(t, `UPDATE agent_task_queue SET runtime_id = $2, status = 'running', started_at = now() WHERE id = $1`, recovery, fx.onlineRuntime)
		result := fx.say(t, fx.leaderID, recovery, "", "took it over, all done")
		fx.complete(t, fx.leaderID, recovery)
		fx.wantResults(t, "after the recovery", me, result)
	})

	// A coordinator that was already due to run on another request picks the
	// signal up there, so the failed run's own request has nothing running.
	t.Run("the coordinator is on it in another request", func(t *testing.T) {
		fx, me, _, signal := failHelper(t, "done")
		_, other := fx.ask(t, me, "", fx.leaderID)
		fx.f.Exec(t, `UPDATE agent_task_queue SET coalesced_comment_ids = ARRAY[$2::uuid] WHERE id = $1`, other[0], signal)
		fx.age(t, "20 minutes")
		sweepReports(t, fx.bus)
		fx.wantResults(t, "while the coordinator runs", me)

		fx.f.Exec(t, `UPDATE comment SET recovery_settled_at = now() WHERE id = $1`, signal)
		result := fx.say(t, fx.leaderID, other[0], "", "handled the failure too")
		fx.complete(t, fx.leaderID, other[0])
		sweepReports(t, fx.bus)
		fx.wantResults(t, "after the coordinator", me, result)
	})

	// Recovery stops at once when the requester may not invoke the coordinator,
	// so the failure is announced and the request ends like any other failed one.
	t.Run("the requester may not invoke the coordinator", func(t *testing.T) {
		fx := newRequestFixture(t, testutil.Cols{"status": "in_progress"})
		me := fx.member(t, "me", "manual")
		_, runs := fx.ask(t, me, "", fx.leaderID)
		helper := fx.run(t, fx.workerA, testutil.Cols{
			"delegated_from_task_id": runs[0],
			"originator_user_id":     me, "accountable_user_id": me, "originator_source": "delegation",
		})
		fx.complete(t, fx.leaderID, runs[0])
		fx.say(t, fx.workerA, helper, "", "halfway there")
		// The leader is private to someone else, as fixture agents are.

		fx.end(t, helper, "failed")
		q := db.New(testPool)
		task, err := q.GetAgentTask(t.Context(), parseUUID(helper))
		if err != nil {
			t.Fatal(err)
		}
		service.NewTaskService(q, testPool, nil, fx.bus).HandleFailedTasks(t.Context(), []db.AgentTaskQueue{task})

		var alerts, handoffs int
		if err := testPool.QueryRow(t.Context(), `
			SELECT count(*), count(*) FILTER (WHERE details ? $3) FROM inbox_item
			WHERE recipient_id = $1 AND issue_id = $2 AND type = 'task_failed'
		`, me, fx.issueID, inbox.SquadHandoffDetail).Scan(&alerts, &handoffs); err != nil {
			t.Fatal(err)
		}
		if alerts != 1 || handoffs != 0 {
			t.Fatalf("task_failed = %d (%d as a muted handoff), want one plain alert", alerts, handoffs)
		}
		fx.wantUnread(t, "after the failure", me)
		if got := pendingReports(t, fx.issueID); len(got) != 0 {
			t.Fatalf("pending = %v, want the request ended", got)
		}
	})
}

// A report can outlive its issue: a server from before issue_pending_report
// deletes the issue without it.
func TestRequestReports_IssueGone(t *testing.T) {
	fx := newRequestFixture(t, nil)
	me := fx.member(t, "me", "manual")
	ask, runs := fx.ask(t, me, "", fx.workerA)
	kept := fx.say(t, fx.workerA, runs[0], ask, "still working")
	gone := util.UUIDToString(dbid.NewV7())
	for range 2 {
		fx.f.Exec(t, `
			INSERT INTO issue_pending_report (issue_id, comment_id, workspace_id, request_task_id)
			VALUES ($1, $2, $3, $4)`,
			gone, util.UUIDToString(dbid.NewV7()), testWorkspaceID, util.UUIDToString(dbid.NewV7()))
	}

	sweepReports(t, fx.bus)
	if got := pendingReports(t, gone); len(got) != 0 {
		t.Fatalf("pending on the deleted issue = %v, want none", got)
	}
	if got := pendingReports(t, fx.issueID); !slices.Equal(got, []string{kept}) {
		t.Fatalf("pending on the live issue = %v, want [%s]", got, kept)
	}
}

// Two agents work on one request, and nobody takes over the one that failed last.
// The request stays open while the coordinator still works on the other. After
// that, a report is delivered unless the run that wrote it has been dealt with.
func TestRequestReports_LastFailureNobodyTakesOver(t *testing.T) {
	type failures struct {
		*requestFixture
		me, root, leader, a, b string
	}
	setup := func(t *testing.T) *failures {
		t.Helper()
		fx := &failures{requestFixture: newRequestFixture(t, testutil.Cols{"status": "in_progress"})}
		fx.me = fx.member(t, "me", "manual")
		fx.shareLeader(t, fx.me)
		root, runs := fx.ask(t, fx.me, "", fx.leaderID)
		fx.root, fx.leader = root, runs[0]
		fx.a = fx.run(t, fx.workerA, testutil.Cols{"delegated_from_task_id": fx.leader})
		fx.b = fx.run(t, fx.workerB, testutil.Cols{"delegated_from_task_id": fx.leader})
		fx.complete(t, fx.leaderID, fx.leader)
		return fx
	}
	fail := func(t *testing.T, fx *failures, run string) {
		t.Helper()
		fx.end(t, run, "failed")
		q := db.New(testPool)
		task, err := q.GetAgentTask(t.Context(), parseUUID(run))
		if err != nil {
			t.Fatal(err)
		}
		service.NewTaskService(q, testPool, nil, fx.bus).HandleFailedTasks(t.Context(), []db.AgentTaskQueue{task})
	}
	// carrier is the unfinished run that has the recovery signal of A.
	carrier := func(t *testing.T, fx *failures) (id string) {
		t.Helper()
		if err := testPool.QueryRow(t.Context(), `
			SELECT t.id FROM agent_task_queue t JOIN comment c ON c.id = t.trigger_comment_id
			WHERE c.source_task_id = $1 AND c.type = 'progress_update' AND t.status = 'queued'
		`, fx.a).Scan(&id); err != nil {
			t.Fatalf("find the run that takes over: %v", err)
		}
		return id
	}
	// otherRequest has another agent hand the leader a second request, whose
	// queued run then also takes the recovery signals.
	otherRequest := func(t *testing.T, fx *failures) string {
		t.Helper()
		question, asked := fx.ask(t, fx.me, fx.root, fx.outsideID)
		handoff := fx.say(t, fx.outsideID, asked[0], question, agentMention(fx.leaderID))
		run := fx.run(t, fx.leaderID, testutil.Cols{
			"status": "queued", "trigger_comment_id": handoff, "delegated_from_task_id": asked[0],
		})
		fx.complete(t, fx.outsideID, asked[0])
		return run
	}
	closeIssue := func(t *testing.T, fx *failures) {
		t.Helper()
		fx.f.Exec(t, `UPDATE issue SET status = 'done' WHERE id = $1`, fx.issueID)
	}

	for _, tc := range []struct {
		name string
		// Who left a comment. A run that failed before the oldest waiting report
		// is not among the runs that settlement loads.
		aReports, bReports bool
		// A's first attempt left the comment, and its automatic retry failed.
		retried bool
	}{
		{name: "A reported", aReports: true},
		{name: "A reported and was retried", aReports: true, retried: true},
		{name: "B reported", bReports: true},
	} {
		t.Run("in another request/"+tc.name, func(t *testing.T) {
			fx := setup(t)
			other := otherRequest(t, fx)
			if tc.aReports {
				fx.say(t, fx.workerA, fx.a, fx.root, "A is still checking")
			}
			if tc.retried {
				fx.end(t, fx.a, "failed")
				fx.a = fx.run(t, fx.workerA, testutil.Cols{
					"retry_of_task_id": fx.a, "parent_task_id": fx.a, "delegated_from_task_id": fx.leader,
				})
			}
			fail(t, fx, fx.a)
			run := carrier(t, fx)
			if run != other {
				t.Fatalf("taken over by %s, want the run of the other request %s", run, other)
			}
			fx.f.Exec(t, `
				UPDATE agent_task_queue SET status = 'running', started_at = now(), delivered_comment_ids = ARRAY[trigger_comment_id]
				WHERE id = $1`, run)
			var want []string
			if tc.bReports {
				want = append(want, fx.say(t, fx.workerB, fx.b, fx.root, "B is still checking"))
			}
			closeIssue(t, fx)
			fail(t, fx, fx.b)
			fx.age(t, "20 minutes")
			sweepReports(t, fx.bus)
			fx.wantResults(t, "while the leader works on A", fx.me)

			// What A had written is the leader's to report on now. What B had
			// written is not: nobody takes B over.
			want = append(want, fx.say(t, fx.leaderID, run, fx.root, "A is taken care of"))
			fx.end(t, run, "completed")
			settleRecoveries(t, run)
			publishTaskCompletedEvent(fx.bus, fx.issueID, fx.leaderID, run)
			sweepReports(t, fx.bus)
			fx.wantResults(t, "after the leader", fx.me, want...)
			if got := pendingReports(t, fx.issueID); len(got) != 0 {
				t.Fatalf("pending = %v, want none", got)
			}
		})
	}

	// Nobody takes B over, which left nothing. The report that A left stands or
	// falls with A's own run.
	for _, tc := range []struct {
		name  string
		end   func(t *testing.T, fx *failures)
		stays bool
	}{
		{name: "completed", stays: true, end: func(t *testing.T, fx *failures) {
			fx.complete(t, fx.workerA, fx.a)
		}},
		{name: "completed by a retry", stays: true, end: func(t *testing.T, fx *failures) {
			fx.end(t, fx.a, "failed")
			fx.complete(t, fx.workerA, fx.run(t, fx.workerA, testutil.Cols{
				"retry_of_task_id": fx.a, "parent_task_id": fx.a, "delegated_from_task_id": fx.leader,
			}))
		}},
		{name: "cancelled", end: func(t *testing.T, fx *failures) {
			fx.end(t, fx.a, "cancelled")
			publishTaskCancelledEvent(fx.bus, fx.issueID, fx.workerA, fx.a)
		}},
	} {
		t.Run("A was "+tc.name, func(t *testing.T) {
			fx := setup(t)
			var want []string
			report := fx.say(t, fx.workerA, fx.a, fx.root, "A has something to say")
			if tc.stays {
				want = append(want, report)
			}
			tc.end(t, fx)
			closeIssue(t, fx)
			fail(t, fx, fx.b)
			sweepReports(t, fx.bus)
			fx.wantResults(t, "right after the failure", fx.me)
			fx.age(t, "20 minutes")
			sweepReports(t, fx.bus)
			fx.wantResults(t, "when nobody took over", fx.me, want...)
			if got := pendingReports(t, fx.issueID); len(got) != 0 {
				t.Fatalf("pending = %v, want none", got)
			}
		})
	}

	t.Run("by a run whose runtime is offline", func(t *testing.T) {
		fx := setup(t)
		fx.say(t, fx.workerA, fx.a, fx.root, "A is still checking")
		fail(t, fx, fx.a)
		run := carrier(t, fx)
		fx.f.Exec(t, `UPDATE agent_task_queue SET runtime_id = $2 WHERE id = $1`, run, fx.offlineRuntime)
		closeIssue(t, fx)
		fail(t, fx, fx.b)
		fx.age(t, "20 minutes")
		sweepReports(t, fx.bus)
		fx.wantResults(t, "while the recovery is queued", fx.me)

		fx.f.Exec(t, `
			UPDATE agent_task_queue SET runtime_id = $2, status = 'running', started_at = now(), delivered_comment_ids = ARRAY[trigger_comment_id]
			WHERE id = $1`, run, fx.onlineRuntime)
		result := fx.say(t, fx.leaderID, run, fx.root, "all taken care of")
		fx.end(t, run, "completed")
		settleRecoveries(t, run)
		publishTaskCompletedEvent(fx.bus, fx.issueID, fx.leaderID, run)
		sweepReports(t, fx.bus)
		fx.wantResults(t, "after the recovery", fx.me, result)
	})
}

// settleRecoveries does what ending a run does to the recovery signals it got.
func settleRecoveries(t *testing.T, run string) {
	t.Helper()
	if _, err := db.New(testPool).SettleDelegatedFailureRecoveriesForTask(t.Context(), parseUUID(run)); err != nil {
		t.Fatalf("settle recovery signals: %v", err)
	}
}

// A legacy sweeper that has already listed a CLI reply cannot recheck its
// reservation under the issue lock. It must never see it in the first place.
func wantHiddenFromLegacySweep(t *testing.T, fx *requestFixture) {
	t.Helper()
	if n := fx.f.Count(t, `SELECT count(*) FROM issue_pending_report
		WHERE issue_id=$1 AND owed_by_task_id IS NOT NULL
		AND created_at < now() - interval '1 minute'`, fx.issueID); n != 0 {
		t.Fatalf("legacy sweep can take over %d recovered replies", n)
	}
}

// During an upgrade an old server can retire the notification reservations.
// A full batch of drafts that cannot post must still let the next one through.
func TestRequestReports_UnreservedDraftsYieldToReadyReply(t *testing.T) {
	fx := newRequestFixture(t, nil)
	fx.f.Cleanup(t, "DELETE FROM task_comment_delivery WHERE issue_id=$1", fx.issueID)
	fx.f.Cleanup(t, "DELETE FROM issue_pending_report WHERE issue_id=$1", fx.issueID)
	reserve := func(agent, body, due string) string {
		run := fx.run(t, agent, testutil.Cols{"status": "completed", "completed_at": testutil.Raw("now()")})
		fx.f.Exec(t, `INSERT INTO task_comment_delivery
			(comment_id, workspace_id, issue_id, task_id, draft, confirmed, next_attempt_at)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, TRUE, $5::timestamptz)`,
			fx.f.WorkspaceID, fx.issueID, run, body, due)
		return run
	}
	for range issueNotifySweepBatch {
		reserve(fx.workerA, "Blocked", "-infinity")
	}
	ready := reserve(fx.workerB, "Ready", "2000-01-01")
	fx.failWrites(t, "comment", "NEW.author_id = '"+fx.workerA+"'::uuid")
	for range 2 {
		sweepReports(t, fx.bus)
	}
	if n := fx.f.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1 AND content='Ready'", ready); n != 1 {
		t.Fatalf("ready replies = %d, want 1 after two sweeps", n)
	}
	if n := fx.f.Count(t, "SELECT count(*) FROM task_comment_delivery WHERE issue_id=$1 AND draft='Blocked'", fx.issueID); n != issueNotifySweepBatch {
		t.Fatalf("kept %d failed drafts, want %d", n, issueNotifySweepBatch)
	}
}

// A progress update is not the final review. If the server stops after it
// commits the completion, the sweep must deliver the CLI reply it reserved.
func TestRequestReports_InterruptedCLIReplyAfterProgress(t *testing.T) {
	t.Run("restart", func(t *testing.T) { interruptedCLIReply(t, false) })
	t.Run("rolling upgrade", func(t *testing.T) { interruptedCLIReply(t, true) })
}

func interruptedCLIReply(t *testing.T, legacySweep bool) {
	fx := newRequestFixture(t, nil)
	fx.f.Cleanup(t, "DELETE FROM task_comment_delivery WHERE issue_id = $1", fx.issueID)
	me := fx.member(t, "requester", "manual")
	parent, runs := fx.ask(t, me, "", fx.workerA)
	run := runs[0]
	fx.say(t, fx.workerA, run, parent, "Review started")
	key := protocol.TaskCommentKeyPrefix + strings.Repeat(strings.ReplaceAll(run, "-", ""), 2)
	fx.f.Cleanup(t, "DELETE FROM comment_idempotency_receipt WHERE issue_id = $1", fx.issueID)
	draft := protocol.PendingIssueReply{IssueID: fx.issueID, ParentID: parent, IdempotencyKey: key, Content: "Changes requested"}
	restore := fx.failWrites(t, "comment", "NEW.source_task_id = '"+run+"'::uuid")
	svc := service.NewTaskService(db.New(testPool), testPool, nil, fx.bus)
	if _, _, err := svc.CompleteTaskWithTransition(t.Context(), parseUUID(run), []byte(`{"output":"done"}`), "", "", "", false, "", "", draft); err != nil {
		t.Fatal(err)
	}
	restore()
	fx.age(t, "5 minutes")
	wantHiddenFromLegacySweep(t, fx)
	if legacySweep {
		// A missing reservation still must not strand a saved draft.
		fx.f.Exec(t, "DELETE FROM issue_pending_report WHERE owed_by_task_id=$1", run)
	}
	sweepReports(t, fx.bus)
	sweepReports(t, fx.bus)
	var id string
	fx.f.QueryRow(t, `SELECT id FROM comment WHERE source_task_id=$1 AND parent_id=$2 AND content='Changes requested'`, run, parent).Scan(&id)
	fx.wantResults(t, "after restart", me, id)
}
