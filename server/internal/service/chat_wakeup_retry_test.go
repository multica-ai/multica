package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestChatWakeupRetryPreservesTrigger(t *testing.T) {
	for _, trigger := range []string{"manual condition", "manual reminder", "manual check", "scheduled reminder"} {
		t.Run(trigger, func(t *testing.T) {
			ctx := t.Context()
			f := newChatWakeupFixture(t)
			var in ChatWakeupInput
			switch trigger {
			case "manual condition":
				issue := f.fx.Issue(t, "Ship the release")
				in.Condition, _ = json.Marshal(map[string]any{"type": "issue", "issue_id": issue, "state": "done"})
			case "manual check":
				in.IntervalSeconds = 600
				in.ExpiresInSeconds = 3600
			default:
				in.AfterSeconds = 3600
			}
			w := f.create(t, in)
			want := "the user manually triggered this wakeup early"
			if trigger == "scheduled reminder" {
				f.at(w.FireAt.Time)
				w = f.process(t, w.ID)
				want = "the time you set has come"
			} else {
				var err error
				w, err = f.svc.WakeNow(ctx, w.ChatSessionID, w.ID, w.RequesterID)
				if err != nil {
					t.Fatal(err)
				}
			}

			for _, status := range []string{"failed", "cancelled"} {
				f.fx.Exec(t, "UPDATE agent_task_queue SET status = $2, completed_at = now() WHERE id = $1", w.LastTaskID, status)
				var err error
				w, err = f.svc.Retry(ctx, w.ChatSessionID, w.ID)
				if err != nil {
					t.Fatalf("retry after %s: %v", status, err)
				}
				_, input := f.turn(t, w)
				if !strings.Contains(input.Content, "Why you are awake: "+want) || !strings.Contains(input.Content, "retries that report") {
					t.Fatalf("retry after %s: want %q and a retry notice, got:\n%s", status, want, input.Content)
				}
			}
		})
	}
}

func TestChatWakeupAutoRetryAfterCheckIn(t *testing.T) {
	const report = "The release shipped."
	for _, tc := range []struct {
		name     string
		checkIn  bool
		finish   bool
		output   string
		wantRows int
	}{
		{name: "finished", finish: true, output: report, wantRows: 1},
		{name: "still waiting", output: "Nothing new yet."},
		{name: "retry checked in before finishing", checkIn: true, finish: true, output: report},
		{name: "finished without output", finish: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f := newChatWakeupFixture(t)
			w := f.create(t, ChatWakeupInput{IntervalSeconds: 600, ExpiresInSeconds: 3600})
			f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1", f.source.ID)
			f.at(f.clock.Add(11 * time.Minute))
			first, _ := f.turn(t, f.process(t, w.ID))
			f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1", first.ID)
			if _, err := f.svc.CheckIn(ctx, first, w.ID, "Still building"); err != nil {
				t.Fatal(err)
			}
			if _, err := f.svc.Tasks.FailTask(ctx, first.ID, "provider connection closed mid-response", "", "", "", "agent_error.provider_network", false, "", ""); err != nil {
				t.Fatal(err)
			}

			var retryID pgtype.UUID
			f.fx.QueryRow(t, `UPDATE agent_task_queue SET status = 'running', started_at = now()
				WHERE parent_task_id = $1 AND chat_input_task_id = $1 RETURNING id`, first.ID).Scan(&retryID)
			retry, err := f.q.GetAgentTask(ctx, retryID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.checkIn {
				if _, err := f.svc.CheckIn(ctx, retry, w.ID, "Checking again"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.finish {
				if _, err := f.svc.Finish(ctx, retry, w.ID); err != nil {
					t.Fatal(err)
				}
			}

			result, _ := json.Marshal(protocol.TaskCompletedPayload{Output: tc.output})
			for range 2 { // Replay the completion to check that the report is saved only once.
				if _, err := f.svc.Tasks.CompleteTask(ctx, retry.ID, result, "", "", "", false, "", ""); err != nil {
					t.Fatal(err)
				}
			}
			if got := f.fx.Count(t, "SELECT count(*) FROM chat_message WHERE chat_session_id = $1 AND role = 'assistant'", w.ChatSessionID); got != tc.wantRows {
				t.Fatalf("assistant messages = %d, want %d", got, tc.wantRows)
			}
			if tc.wantRows == 1 {
				msg, err := f.q.GetChatMessageByTaskAssistant(ctx, retry.ID)
				if err != nil || msg.Content != report {
					t.Fatalf("retry report = %q, err = %v, want %q", msg.Content, err, report)
				}
			}
		})
	}
}
