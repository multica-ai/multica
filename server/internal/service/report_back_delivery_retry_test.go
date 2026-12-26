package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// A transient enqueue failure must not consume the watchdog's only notice.
// Closed-without-report is a terminal-outcome control for the same retry path.
func TestReportBackChatRetriesUndeliveredNotice(t *testing.T) {
	for _, outcome := range []string{reportOutcomeStalled, reportOutcomeWatchdogCap, reportOutcomeClosed} {
		for _, failOn := range []int{0, 1, 2} {
			name := outcome + "/" + []string{"ordinary", "transient_evaluation_failure", "transient_enqueue_failure"}[failOn]
			t.Run(name, func(t *testing.T) {
				ctx := t.Context()
				c := newChatWakeupFixture(t)
				runtime := c.fx.Runtime(t, "Delegate runtime")
				delegate := c.fx.Agent(t, "Delegate", runtime)
				issue := c.fx.Issue(t, "Delegated work", testutil.Cols{"assignee_type": "agent", "assignee_id": delegate})
				t.Cleanup(func() {
					c.fx.Exec(t, "DELETE FROM report_back WHERE issue_id=$1", issue)
					c.fx.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue)
				})
				condition, err := json.Marshal(map[string]any{"type": "report", "issue_id": issue, "watchdog_seconds": 3600})
				if err != nil {
					t.Fatal(err)
				}
				w := c.create(t, ChatWakeupInput{Condition: condition})
				c.fx.Exec(t, "UPDATE report_back SET watchdog_at=now()-interval '1 second' WHERE wakeup_id=$1", w.ID)
				switch outcome {
				case reportOutcomeWatchdogCap:
					c.fx.Task(t, delegate, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "status": "running"})
					c.fx.Exec(t, "UPDATE report_back SET watchdog_started_at=now()-interval '15 days' WHERE wakeup_id=$1", w.ID)
				case reportOutcomeClosed:
					c.fx.Exec(t, "UPDATE issue SET status='cancelled' WHERE id=$1", issue)
				}
				c.fx.Exec(t, "UPDATE chat_wakeup SET next_eval_at=now()-interval '1 second' WHERE id=$1", w.ID)
				c.at(time.Now())
				if failOn != 0 {
					// Fail either evaluation or the separate enqueue transaction.
					// The next attempt uses the ordinary database pool.
					starter := c.svc.Tasks.TxStarter
					c.svc.Tasks.TxStarter = &failNthBeginTxStarter{inner: starter, failOn: failOn}
					_, err := c.svc.process(ctx, w.ID)
					c.svc.Tasks.TxStarter = starter
					if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("injected begin failure #%d", failOn)) {
						t.Fatalf("enqueue failure = %v", err)
					}
					undelivered, err := c.q.GetChatWakeup(ctx, w.ID)
					if err != nil || undelivered.LastTaskID.Valid || undelivered.Status != "active" {
						t.Fatalf("undelivered notice = %+v (%v)", undelivered, err)
					}
					var watchdogArmed bool
					var recordedWakes int
					if err := sharedTestPool(t).QueryRow(ctx, "SELECT watchdog_at IS NOT NULL,watchdog_wakes FROM report_back WHERE wakeup_id=$1", w.ID).Scan(&watchdogArmed, &recordedWakes); err != nil {
						t.Fatal(err)
					}
					t.Logf("undelivered: watchdog armed=%v, recorded wakes=%d, condition state=%q", watchdogArmed, recordedWakes, undelivered.ConditionState)
					c.fx.Exec(t, "UPDATE chat_wakeup SET next_eval_at=now()-interval '1 second' WHERE id=$1", w.ID)
					c.at(time.Now())
				}
				got := c.process(t, w.ID)
				if !got.LastTaskID.Valid {
					t.Fatalf("%s notice lost: no turn after successful retry; condition_state=%q", outcome, got.ConditionState)
				}
				_, input := c.turn(t, got)
				if !strings.Contains(input.Content, outcome) {
					t.Fatalf("notice lacks outcome %q: %s", outcome, input.Content)
				}
				wantStatus := "active"
				if outcome == reportOutcomeClosed {
					wantStatus = "fired"
				}
				if got.Status != wantStatus {
					t.Fatalf("status = %q, want %q", got.Status, wantStatus)
				}
				c.fx.Exec(t, "UPDATE chat_wakeup SET next_eval_at=now()-interval '1 second' WHERE id=$1", w.ID)
				c.at(time.Now())
				if again := c.process(t, w.ID); again.LastTaskID != got.LastTaskID {
					t.Fatal("the same notice started another turn")
				}
				var n int
				if err := sharedTestPool(t).QueryRow(ctx, "SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1 AND id<>$2", c.session, c.source.ID).Scan(&n); err != nil {
					t.Fatal(err)
				}
				if n != 1 {
					t.Fatalf("notice queued %d turns, want 1", n)
				}
			})
		}
	}
}

// Waking a chat now ends its report wait. The turn passes on a report that
// already came in, and never a stall notice saying the wait stays open.
func TestReportBackChatWakeNow(t *testing.T) {
	for _, reported := range []bool{false, true} {
		t.Run(fmt.Sprintf("reported=%v", reported), func(t *testing.T) {
			ctx := t.Context()
			c := newChatWakeupFixture(t)
			runtime := c.fx.Runtime(t, "Delegate runtime")
			delegate := c.fx.Agent(t, "Delegate", runtime)
			issue := c.fx.Issue(t, "Delegated work", testutil.Cols{"assignee_type": "agent", "assignee_id": delegate})
			t.Cleanup(func() { c.fx.Exec(t, "DELETE FROM report_back WHERE issue_id=$1", issue) })
			condition, err := json.Marshal(map[string]any{"type": "report", "issue_id": issue, "watchdog_seconds": 3600})
			if err != nil {
				t.Fatal(err)
			}
			w := c.create(t, ChatWakeupInput{Condition: condition})
			c.fx.Exec(t, "UPDATE report_back SET watchdog_at=now()-interval '1 second' WHERE wakeup_id=$1", w.ID)
			if reported {
				c.fx.Exec(t, "UPDATE report_back SET final_status='done',final_summary='All green',final_at=now() WHERE wakeup_id=$1", w.ID)
			}
			c.at(time.Now())
			got, err := c.svc.WakeNow(ctx, w.ChatSessionID, w.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != "fired" || got.EndReason.String != ChatWakeupReasonManual {
				t.Fatalf("woken wait = %s (%s)", got.Status, got.EndReason.String)
			}
			_, input := c.turn(t, got)
			if strings.Contains(input.Content, "stays open") {
				t.Fatalf("the turn says an ended wait stays open:\n%s", input.Content)
			}
			if has := strings.Contains(input.Content, "All green"); has != reported {
				t.Fatalf("report in the turn = %v, want %v:\n%s", has, reported, input.Content)
			}
		})
	}
}
