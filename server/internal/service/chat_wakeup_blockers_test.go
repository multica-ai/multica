package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

func TestChatWakeupProjectLeadReportsBlockersThenReviews(t *testing.T) {
	f := newChatWakeupFixture(t)
	f.svc.Tasks.FeatureFlags = projectWorkbenchFlags(f.fx.WorkspaceID)
	f.fx.Insert(t, "issue_status", testutil.Cols{
		"workspace_id": f.fx.WorkspaceID, "key": "awaiting_decision", "name": "Awaiting decision",
		"category": "started", "color": "#e0ae13",
	})
	project := f.fx.Project(t, "Release QA")
	f.fx.Exec(t, "UPDATE project SET lead_agent_id=$1, chat_session_id=$2 WHERE id=$3", f.source.AgentID, f.session, project)
	f.fx.Exec(t, "UPDATE chat_session SET is_project_main=true, project_id=$2 WHERE id=$1", f.session, project)
	a := f.fx.Issue(t, "Windows", testutil.Cols{"project_id": project, "status": "in_progress"})
	b := f.fx.Issue(t, "macOS", testutil.Cols{"project_id": project, "status": "in_progress"})
	cond := fmt.Sprintf(`{"type":"issues","issue_ids":[%q,%q],"state":"ready","wake_on_blocked":true,"continue_on_blocked":true}`, a, b)
	w := f.create(t, ChatWakeupInput{Condition: json.RawMessage(cond), Instruction: "Summarize both QA results"})
	var watched ChatWakeupCondition
	if err := json.Unmarshal(w.Condition, &watched); err != nil || len(watched.Identifiers) != 2 {
		t.Fatalf("unexpected watch: %s (%v)", w.Condition, err)
	}
	identifiers := map[string]string{a: watched.Identifiers[0], b: watched.Identifiers[1]}
	deadline := w.ExpiresAt
	poll := func(issue, status, want string) {
		t.Helper()
		f.fx.Exec(t, "UPDATE issue SET status=$1 WHERE id=$2", status, issue)
		f.at(w.NextEvalAt.Time)
		prev := w.LastTaskID
		w = f.process(t, w.ID)
		if w.ExpiresAt != deadline || w.NextEvalAt.Time.After(deadline.Time) {
			t.Fatal("poll moved the deadline")
		}
		if want == "" {
			if w.Status != "active" || w.LastTaskID != prev {
				t.Fatalf("unexpected turn after %s: %+v", status, w)
			}
			return
		}
		if w.LastTaskID == prev {
			t.Fatalf("missing %s turn after %s", want, status)
		}
		task, msg := f.turn(t, w)
		if !strings.Contains(msg.Content, `"trigger":"`+want+`"`) || !strings.Contains(msg.Content, w.Instruction) {
			t.Fatalf("wrong %s input: %s", want, msg.Content)
		}
		if want == "blocked" {
			if !strings.Contains(msg.Content, fmt.Sprintf(`"newly_blocked":[%q]`, identifiers[issue])) {
				t.Fatalf("expected only %s in the new blockers: %s", identifiers[issue], msg.Content)
			}
			if w.Status != "active" || w.EndedAt.Valid || w.EndReason.Valid || !strings.Contains(msg.Content, "still active") ||
				strings.Contains(msg.Content, "condition now holds") || strings.Contains(msg.Content, "finish ") {
				t.Fatalf("blocker ended the watch or asked the Lead to end it: %s\n%s", w.Status, msg.Content)
			}
		} else if w.Status != "fired" || w.EndReason.String != "condition" {
			t.Fatalf("final turn did not end the watch: %+v", w)
		}
		f.fx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", task.ID)
	}
	poll(a, "in_progress", "")
	poll(a, "blocked", "blocked")
	poll(a, "blocked", "")
	poll(b, "awaiting_decision", "blocked")
	poll(b, "blocked", "")
	poll(a, "in_progress", "") // Only the second blocker remains.
	poll(a, "blocked", "blocked")
	poll(a, "in_review", "")
	poll(b, "in_progress", "")
	poll(b, "in_review", "all_ready")
	if again := f.process(t, w.ID); again.LastTaskID != w.LastTaskID {
		t.Fatal("repeated the final turn")
	}
}

func TestChatWakeupBlockerDispatchRollback(t *testing.T) {
	f := newChatWakeupFixture(t)
	a := f.fx.Issue(t, "First review", testutil.Cols{"status": "blocked"})
	b := f.fx.Issue(t, "Second review", testutil.Cols{"status": "in_progress"})
	cond := fmt.Sprintf(`{"type":"issues","issue_ids":[%q,%q],"wake_on_blocked":true,"continue_on_blocked":true}`, a, b)
	w := f.create(t, ChatWakeupInput{Condition: json.RawMessage(cond)})
	f.at(w.NextEvalAt.Time)
	w = f.process(t, w.ID)
	first, _ := f.turn(t, w)
	f.fx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", first.ID)

	// The poll sees A recover just as B gets blocked. Only the dispatch of
	// B's alert fails, so the observation that A recovered must survive.
	f.fx.Exec(t, "UPDATE issue SET status='in_progress' WHERE id=$1", a)
	f.fx.Exec(t, "UPDATE issue SET status='blocked' WHERE id=$1", b)
	f.at(w.NextEvalAt.Time)
	commitErr := errors.New("dispatch commit failed")
	f.svc.Tasks.TxStarter = &afterCommitTxStarter{pool: f.fx.Pool, afterCommit: func() {
		f.svc.Tasks.TxStarter = wakeupCommitFailureStarter{TxStarter: f.fx.Pool, err: commitErr}
	}}
	if _, err := f.svc.process(t.Context(), w.ID); !errors.Is(err, commitErr) {
		t.Fatalf("dispatch error = %v", err)
	}
	f.svc.Tasks.TxStarter = f.fx.Pool
	f.fx.Exec(t, "UPDATE issue SET status='blocked' WHERE id=$1", a)
	f.at(f.clock.Add(time.Minute))
	retry := f.process(t, w.ID)
	task, msg := f.turn(t, retry)
	var watched ChatWakeupCondition
	if err := json.Unmarshal(w.Condition, &watched); err != nil || len(watched.Identifiers) != 2 {
		t.Fatalf("unexpected watch: %s (%v)", w.Condition, err)
	}
	want := fmt.Sprintf(`"newly_blocked":[%q,%q]`, watched.Identifiers[0], watched.Identifiers[1])
	if !strings.Contains(msg.Content, want) {
		t.Fatalf("expected both blockers on retry: %s", msg.Content)
	}
	if n := f.fx.Count(t, "SELECT count(*) FROM chat_message WHERE wakeup_id=$1", w.ID); n != 2 || retry.Status != "active" {
		t.Fatalf("got %d blocker turns, status %s", n, retry.Status)
	}
	f.fx.Exec(t, "UPDATE issue SET status='in_review' WHERE id IN ($1,$2)", a, b)
	f.at(retry.NextEvalAt.Time)
	busy := f.process(t, w.ID)
	if busy.LastTaskID != task.ID || busy.Status != "active" {
		t.Fatal("started another turn while the blocker turn was pending")
	}
	f.fx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", task.ID)
	f.at(busy.NextEvalAt.Time)
	if final := f.process(t, w.ID); final.Status != "fired" || final.LastTaskID == task.ID {
		t.Fatal("lost the review after the blocker turn completed")
	}
}

func TestChatWakeupBlockerOptIn(t *testing.T) {
	f := newChatWakeupFixture(t)
	id := f.fx.Issue(t, "Review", testutil.Cols{"status": "blocked"})
	for _, raw := range []string{
		fmt.Sprintf(`{"type":"issues","issue_ids":[%q],"continue_on_blocked":true}`, id),
		fmt.Sprintf(`{"type":"issue","issue_id":%q,"state":"ready","wake_on_blocked":true,"continue_on_blocked":true}`, id),
	} {
		_, err := f.svc.Create(t.Context(), f.source, ChatWakeupInput{Title: "QA", Instruction: "Review", Condition: json.RawMessage(raw)})
		if !errors.Is(err, ErrChatWakeupInput) {
			t.Fatalf("invalid condition %s: %v", raw, err)
		}
	}
	cond := fmt.Sprintf(`{"type":"issues","issue_ids":[%q],"wake_on_blocked":true}`, id)
	w := f.create(t, ChatWakeupInput{Condition: json.RawMessage(cond)})
	f.at(w.NextEvalAt.Time)
	if got := f.process(t, w.ID); got.Status != "fired" || !got.LastTaskID.Valid {
		t.Fatal("one-shot blocker behavior changed")
	}
}

func TestChatWakeupBlockerWatchStops(t *testing.T) {
	for _, stop := range []string{"cancel", "replace", "private", "deadline"} {
		t.Run(stop, func(t *testing.T) {
			f := newChatWakeupFixture(t)
			ctx := t.Context()
			project := f.fx.Project(t, "QA")
			if stop == "private" {
				member := f.fx.User(t, "QA member", fmt.Sprintf("qa-%d@example.test", time.Now().UnixNano()))
				f.fx.Member(t, f.fx.WorkspaceID, member, "member")
				f.source.InitiatorUserID = util.MustParseUUID(member)
				f.fx.Exec(t, "UPDATE agent SET owner_id=$1 WHERE id=$2", member, f.source.AgentID)
			}
			id := f.fx.Issue(t, "Upgrade", testutil.Cols{"project_id": project, "status": "blocked"})
			cond := fmt.Sprintf(`{"type":"issues","issue_ids":[%q],"wake_on_blocked":true,"continue_on_blocked":true}`, id)
			w := f.create(t, ChatWakeupInput{Condition: json.RawMessage(cond), ExpiresInSeconds: 45})
			f.at(w.NextEvalAt.Time)
			blocked := f.process(t, w.ID)
			task, _ := f.turn(t, blocked)
			if err := f.svc.CheckClaim(ctx, task); err != nil {
				t.Fatal(err)
			}
			switch stop {
			case "cancel":
				if _, err := f.svc.Cancel(ctx, w.ChatSessionID, w.ID, "user"); err != nil {
					t.Fatal(err)
				}
			case "replace":
				other := f.fx.Issue(t, "Different work")
				raw := fmt.Sprintf(`{"type":"issue","issue_id":%q,"state":"ready"}`, other)
				if _, err := f.svc.Update(ctx, f.source, w.ID, ChatWakeupInput{Title: "New watch", Instruction: "Review", Condition: json.RawMessage(raw)}); err != nil {
					t.Fatal(err)
				}
			case "private":
				f.fx.Exec(t, "UPDATE project SET visibility='private' WHERE id=$1", project)
			case "deadline":
				f.fx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", task.ID)
				f.at(w.ExpiresAt.Time)
				end := f.process(t, w.ID)
				if end.Status != "expired" || end.LastTaskID == task.ID || f.process(t, w.ID).LastTaskID != end.LastTaskID {
					t.Fatal("expected exactly one deadline report")
				}
				return
			}
			if err := f.svc.CheckClaim(ctx, task); !errors.Is(err, ErrChatWakeupClaimForbidden) {
				t.Fatalf("stale blocker claim: %v", err)
			}
			f.fx.Exec(t, "UPDATE issue SET status='in_review' WHERE id=$1", id)
			f.at(w.ExpiresAt.Time)
			if got := f.process(t, w.ID); got.LastTaskID != task.ID || (stop == "private" && got.EndReason.String != "access_lost") {
				t.Fatalf("unexpected follow-up: %s (%s)", got.Status, got.EndReason.String)
			}
		})
	}
}
