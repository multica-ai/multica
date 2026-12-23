package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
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

	// Only Ben's row on this issue fails.
	name := "fail_report_" + strings.ReplaceAll(fx.issueID, "-", "")
	fx.f.Exec(t, `CREATE FUNCTION `+name+`() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected'; END $$`)
	t.Cleanup(func() { testPool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+name+`() CASCADE`) })
	fx.f.Exec(t, `CREATE TRIGGER `+name+` BEFORE INSERT ON inbox_item FOR EACH ROW
		WHEN (NEW.recipient_id = '`+ben+`'::uuid AND NEW.issue_id = '`+fx.issueID+`'::uuid) EXECUTE FUNCTION `+name+`()`)
	fx.complete(t, fx.workerA, runs[0])
	if len(announced) != 0 {
		t.Fatalf("announced %v for rows that were rolled back", announced)
	}
	if got := pendingReports(t, fx.issueID); !slices.Equal(got, []string{report}) {
		t.Fatalf("pending = %v, want %s", got, report)
	}

	fx.f.Exec(t, `DROP FUNCTION `+name+`() CASCADE`)
	sweepReports(t, fx.bus)
	sweepReports(t, fx.bus)
	fx.wantResults(t, "Ann after recovery", ann, report)
	fx.wantResults(t, "Ben after recovery", ben, report)
	if announced[ann] != 1 || announced[ben] != 1 {
		t.Fatalf("announced %v, want once each", announced)
	}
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
		fx.f.Exec(t, `UPDATE inbox_item SET read = true WHERE recipient_id = $1 AND issue_id = $2`, me, fx.issueID)
		fx.complete(t, fx.workerA, runs[0])
		fx.wantResults(t, "while the other request runs", me, step, report)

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
