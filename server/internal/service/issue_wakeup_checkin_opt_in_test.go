package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestOneShotWakeupCheckInCompletion(t *testing.T) {
	for _, kind := range []string{"at", "condition.met", "wakeup.timeout"} {
		for _, scenario := range []string{"default", "checkin", "no checkin", "edited after checkin", "member follow-up"} {
			t.Run(kind+"/"+scenario, func(t *testing.T) {
				f, s, issue, agent := conditionFixture(t)
				f.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)
				ctx := t.Context()
				optedIn := scenario != "default"
				in := WakeupInput{AgentID: agent, Instruction: "Check the current status", AllowCheckin: &optedIn}
				if kind == "at" {
					in.Kind, in.AfterSeconds = "at", 600
				} else {
					in.Kind = "event"
					in.Condition = condition(t, map[string]any{"type": "issue_field", "field": "status", "value": "in_review"})
					if kind == "wakeup.timeout" {
						in.ExpiresInSeconds, in.OnTimeout = 3600, "wake"
					}
				}
				f.Exec(t, "UPDATE agent_runtime SET provider='claude' WHERE id=(SELECT runtime_id FROM agent WHERE id=$1)", agent)
				w := wakeCreate(t, f, s, issue, in)
				if w.AllowCheckin != optedIn {
					t.Fatalf("allow_checkin = %v, want %v", w.AllowCheckin, optedIn)
				}
				switch kind {
				case "condition.met":
					wakeSetStatus(t, f, issue, "in_review")
				case "wakeup.timeout":
					f.Exec(t, "UPDATE issue_wakeup SET expires_at=now()-interval '1 second' WHERE id=$1", w.ID)
				}
				w = wakeTick(t, f, s, w.ID)
				if wakeRuns(t, f, w.ID) != 1 || !w.LastTaskID.Valid {
					t.Fatal("expected a single dispatched run")
				}
				taskID := w.LastTaskID
				f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", taskID)
				task, err := f.q.GetAgentTask(ctx, taskID)
				if err != nil {
					t.Fatal(err)
				}
				if kind != "at" && !strings.Contains(task.HandoffNote.String, kind) {
					t.Fatalf("expected trigger fact %s in handoff note %q", kind, task.HandoffNote.String)
				}
				if offered := strings.Contains(task.HandoffNote.String, "multica issue wakeup checkin "); offered != optedIn {
					t.Fatalf("check-in offered = %v, want %v", offered, optedIn)
				}
				wantNotes, wantComments := 0, 1
				if scenario != "no checkin" {
					err := s.CheckIn(ctx, issue, w.ID, taskID, agent, "Nothing needs a reply")
					if optedIn {
						if err != nil {
							t.Fatal(err)
						}
						wantNotes, wantComments = 1, 0
					} else if !errors.Is(err, ErrWakeupInput) {
						t.Fatalf("check-in error = %v, want %v", err, ErrWakeupInput)
					}
				}
				switch scenario {
				case "edited after checkin":
					member := parseTestUUID(t, f.UserID)
					disabled := false
					in.AllowCheckin = &disabled
					if _, err := s.Save(ctx, issue, member, pgtype.UUID{}, w.ID, in); err != nil {
						t.Fatal(err)
					}
					if err := s.CheckIn(ctx, issue, w.ID, taskID, agent, "Changed afterwards"); !errors.Is(err, ErrWakeupInput) {
						t.Fatalf("stale revision accepted: %v", err)
					}
				case "member follow-up":
					ws := parseTestUUID(t, f.WorkspaceID)
					f.Exec(t, "INSERT INTO task_supplement_capability (task_id,workspace_id,issue_id,capability) VALUES ($1,$2,$3,'task-supplement-v1')", taskID, ws, issue)
					comment := parseTestUUID(t, f.Comment(t, util.UUIDToString(issue), "Please reply to this update"))
					if _, err := f.q.BindCommentTaskSupplement(ctx, db.BindCommentTaskSupplementParams{
						TaskID: taskID, IssueID: issue, AgentID: parseTestUUID(t, agent), WorkspaceID: ws,
						AuthorType: "member", CommentID: comment, AuthorID: parseTestUUID(t, f.UserID),
						ClientRequestID: comment, MaxAgentBindings: 3, MaxBindingsPerAgent: 2,
					}); err != nil {
						t.Fatal(err)
					}
					f.Exec(t, "UPDATE task_supplement SET status='delivered',delivered_at=now() WHERE task_id=$1", taskID)
					wantComments = 1
				}
				output, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "I checked the current status."})
				if _, err := s.Tasks.CompleteTask(ctx, taskID, output, "", "", "", false, "", ""); err != nil {
					t.Fatal(err)
				}
				notes := f.Count(t, "SELECT count(*) FROM activity_log WHERE issue_id=$1 AND action='wakeup_checkin' AND details->>'task_id'=$2", issue, util.UUIDToString(taskID))
				comments := f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND author_type='agent' AND source_task_id=$2", issue, taskID)
				if notes != wantNotes || comments != wantComments {
					t.Errorf("check-in notes = %d, comments = %d; want %d and %d", notes, comments, wantNotes, wantComments)
				}
			})
		}
	}
}

func TestWakeupCheckInOptInSurvivesCompatibleUpdates(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	ctx := t.Context()
	member := parseTestUUID(t, f.UserID)
	on := true
	in := WakeupInput{AgentID: agent, Instruction: "Check for updates", Kind: "at", AfterSeconds: 600, AllowCheckin: &on}
	rule := wakeCreate(t, f, s, issue, in)

	in.AllowCheckin = nil
	edited, err := s.Save(ctx, issue, member, pgtype.UUID{}, rule.ID, in)
	if err != nil || !edited.AllowCheckin {
		t.Fatalf("edit without allow_checkin dropped the opt-in: value=%v err=%v", edited.AllowCheckin, err)
	}
	if edited, err = s.Disable(ctx, issue, rule.ID, member); err != nil {
		t.Fatal(err)
	}
	edited, err = s.Enable(ctx, issue, member, pgtype.UUID{}, rule.ID, WakeupEnableInput{Revision: edited.Revision})
	if err != nil || !edited.AllowCheckin {
		t.Fatalf("enable dropped the opt-in: value=%v err=%v", edited.AllowCheckin, err)
	}

	off := false
	in.AllowCheckin = &off
	edited, err = s.Save(ctx, issue, member, pgtype.UUID{}, rule.ID, in)
	if err != nil || edited.AllowCheckin {
		t.Fatalf("explicit false did not clear the opt-in: value=%v err=%v", edited.AllowCheckin, err)
	}

	in.AllowCheckin = &on
	in.Kind, in.AfterSeconds, in.IntervalSeconds = "every", 0, 900
	if _, err := s.Save(ctx, issue, member, pgtype.UUID{}, rule.ID, in); !errors.Is(err, ErrWakeupInput) {
		t.Fatalf("opt-in on repeating rule: error=%v, want %v", err, ErrWakeupInput)
	}
}
