package main

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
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
