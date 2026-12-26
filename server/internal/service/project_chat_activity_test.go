package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestProjectChatActivity(t *testing.T) {
	for _, kind := range []string{"reply", "failure", "archived_between_send_and_result", "checkin_silent", "checkin_report"} {
		t.Run(kind, func(t *testing.T) {
			f := newManualCheckin(t)
			q := f.Tasks.Queries
			ctx := t.Context()
			f.fx.Exec(t, "update chat_session set last_read_at=now(),title='Original' where id=$1", f.session)
			signals := 0
			f.Tasks.Bus.Subscribe(protocol.EventProjectChatActivity, func(e events.Event) {
				signals++
				if e.ChatSessionOwnerID != util.UUIDToString(f.owner) || e.ChatSessionID != util.UUIDToString(f.session) {
					t.Error("misrouted notification")
				}
				if p := e.Payload.(protocol.ProjectChatActivityPayload); p.ChatSessionID != e.ChatSessionID || p.WorkspaceID != e.WorkspaceID || p.MessageID == "" {
					t.Errorf("expected identifiers only: %v", p)
				}
			})
			f.Tasks.Bus.Subscribe(protocol.EventChatDone, func(e events.Event) {
				if e.ChatSessionOwnerID != util.UUIDToString(f.owner) {
					t.Error("unexpected delivery")
				}
				p := e.Payload.(protocol.ChatDonePayload)
				if p.Notification != nil {
					t.Error("project reply leaked into ordinary notification")
				}
			})

			if strings.HasPrefix(kind, "checkin") {
				f.check(t, true, "running")
				if kind == "checkin_silent" {
					task, err := q.GetAgentTask(ctx, f.load(t).CheckinLastTaskID)
					if err != nil {
						t.Fatal(err)
					}
					f.fx.Exec(t, "update agent_task_queue set status='running' where id=$1", task.ID)
					if _, err := f.RecordSilentCheckin(ctx, task, f.project, "No change"); err != nil {
						t.Fatal(err)
					}
				}
				f.complete(t, `{"output":"Status update"}`)
			} else {
				session, err := q.GetChatSession(ctx, f.session)
				if err != nil {
					t.Fatal(err)
				}
				agent, err := q.GetAgent(ctx, session.AgentID)
				if err != nil {
					t.Fatal(err)
				}
				res, err := f.Tasks.SendDirectChatMessage(ctx, session, agent, f.owner, "Hello", nil, "member", f.owner)
				if err != nil {
					t.Fatal(err)
				}
				id := res.Task.ID
				f.fx.Exec(t, "update agent_task_queue set status='running',started_at=now() where id=$1", id)
				if kind == "archived_between_send_and_result" {
					f.fx.Exec(t, "update project set archived_at=now() where id=$1", f.project)
				}
				if kind == "failure" {
					if _, err = f.Tasks.FailTask(ctx, id, "fixture error", "", "", "", "agent_error.model", false, "", ""); err != nil {
						t.Fatal(err)
					}
				} else {
					if _, err = f.Tasks.CompleteTask(ctx, id, []byte(`{"output":"Project result"}`), "", "", "", false, "", ""); err != nil {
						t.Fatal(err)
					}
				}
			}
			query := db.ListProjectChatActivityParams{WorkspaceID: f.ws, CreatorID: f.owner}
			rows, err := q.ListProjectChatActivity(ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if kind == "archived_between_send_and_result" || kind == "checkin_silent" {
				want = 0
			}
			if signals != want || len(rows) != want {
				t.Fatalf("signals=%d unread=%d want=%d", signals, len(rows), want)
			}
			if want == 0 {
				return
			}
			row := rows[0]
			failure := kind == "failure"
			if row.Failed != failure || row.UnreadFailure != failure {
				t.Fatalf("failed=%v unread failure=%v", row.Failed, row.UnreadFailure)
			}
			f.fx.Exec(t, "insert into chat_message(chat_session_id,role,content) values ($1,'assistant','newer')", f.session)
			// The newer reply names the banner, but the failure stays on the badge until read.
			if both, err := q.ListProjectChatActivity(ctx, query); err != nil || len(both) != 1 || both[0].Failed || both[0].UnreadFailure != failure {
				t.Fatalf("reply after result: %+v %v", both, err)
			}
			if n, err := q.MarkProjectChatReadThrough(ctx, db.MarkProjectChatReadThroughParams{WorkspaceID: f.ws, CreatorID: f.owner, SessionID: f.session, MessageID: row.MessageID}); err != nil || n != 1 {
				t.Fatalf("mark read %d: %v", n, err)
			}
			if after, err := q.ListProjectChatActivity(ctx, query); err != nil || len(after) != 1 || after[0].MessageID == row.MessageID || after[0].UnreadFailure {
				t.Fatalf("newer message lost: %v %v", after, err)
			}
		})
	}
}

func TestProjectChatSelfHandled(t *testing.T) {
	f := newChatWakeupFixture(t)
	ctx := t.Context()
	f.svc.Tasks.FeatureFlags = projectWorkbenchFlags(f.fx.WorkspaceID)
	project := f.fx.Project(t, "Project")
	f.fx.Exec(t, "update project set lead_agent_id=$1,chat_session_id=$2 where id=$3", f.source.AgentID, f.session, project)
	f.fx.Exec(t, "update chat_session set is_project_main=true,project_id=$2,last_read_at=now() where id=$1", f.session, project)
	issue := f.fx.Issue(t, "Watch me")
	f.fx.Exec(t, "update issue set project_id=$2 where id=$1", issue, project)
	cond, _ := json.Marshal(map[string]any{"type": "issue", "issue_id": issue, "state": "done"})
	w := f.create(t, ChatWakeupInput{Condition: cond})
	check := func(want int) {
		t.Helper()
		prompt := f.svc.turnInput(ctx, w, ChatWakeupReasonCondition, nil, false)
		if strings.Contains(prompt, "--silent") != (want == 1) {
			t.Fatalf("unexpected silent instruction: %s", prompt)
		}
		if got := f.svc.detectRequesterSelfHandledIssues(ctx, w, true); len(got) != want {
			t.Fatalf("signals %v, want %d", got, want)
		}
	}
	f.fx.Exec(t, "insert into comment(issue_id,workspace_id,author_type,author_id,content) values ($1,$2,'member',$3,'ordinary comment')", issue, w.WorkspaceID, w.RequesterID)
	check(0)
	f.fx.Exec(t, `insert into comment(issue_id,workspace_id,author_type,author_id,content,question,question_answer_comment_id,question_answered_at)
 select issue_id,workspace_id,'agent',$2,'Decision','{}',id,now() from comment where issue_id=$1`, issue, f.source.AgentID)
	check(1)
	f.fx.Exec(t, "update comment set deleted_at=now() where issue_id=$1 and question is not null", issue)
	check(0)
	f.fx.Exec(t, "update issue set status='done' where id=$1", issue)
	f.fx.Exec(t, "insert into activity_log(issue_id,workspace_id,actor_type,actor_id,action) values ($1,$2,'member',gen_random_uuid(),'status_changed')", issue, w.WorkspaceID)
	check(0)
	f.fx.Exec(t, "insert into activity_log(issue_id,workspace_id,actor_type,actor_id,action) values ($1,$2,'member',$3,'status_changed')", issue, w.WorkspaceID, w.RequesterID)
	check(1)
	f.dueNow(t, w.ID)
	task, input := f.turn(t, f.process(t, w.ID))
	if !strings.Contains(input.Content, "--silent") {
		t.Fatal("missing project silent instruction")
	}
	if _, err := f.svc.FinishSilent(ctx, task, w.ID, "Already handled on the issue"); err != nil {
		t.Fatal(err)
	}
	row, err := f.svc.Tasks.writeChatCompletionOutcome(ctx, f.q, task, []byte(`{"output":"Already complete"}`))
	if err != nil || row != nil {
		t.Fatalf("unexpected project echo: %v, %v", row, err)
	}
	if n := f.fx.Count(t, "select count(*) from chat_message where task_id=$1", task.ID); n != 0 {
		t.Fatalf("silent task left %d messages", n)
	}
}

// Model two existing main sessions without invoking project provisioning.
func TestProjectChatConcurrentOwners(t *testing.T) {
	f := newManualCheckin(t)
	ctx := t.Context()
	primary, err := f.Tasks.Queries.GetChatSession(ctx, f.session)
	if err != nil {
		t.Fatal(err)
	}
	lead, err := f.Tasks.Queries.GetAgent(ctx, primary.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	peer := f.fx.User(t, "Peer", util.UUIDToString(f.ws)+"@example.test")
	f.fx.Member(t, util.UUIDToString(f.ws), peer, "member")
	f.fx.Exec(t, "update agent set permission_mode='public_to' where id=$1", lead.ID)
	f.fx.Exec(t, "insert into agent_invocation_target(agent_id,target_type,target_id) values($1,'member',$2)", lead.ID, peer)
	second := f.fx.ChatSession(t, util.UUIDToString(lead.ID), testutil.Cols{"project_id": f.project, "creator_id": peer, "is_project_main": true})
	f.fx.Exec(t, "insert into project_member_chat(project_id,user_id,workspace_id,lead_agent_id,chat_session_id) values($1,$2,$3,$4,$5)", f.project, peer, f.ws, lead.ID, second)
	sessions := []pgtype.UUID{f.session, util.MustParseUUID(second)}
	owners := []pgtype.UUID{f.owner, util.MustParseUUID(peer)}
	signals := make(chan events.Event, 4)
	f.Tasks.Bus.Subscribe(protocol.EventProjectChatActivity, func(e events.Event) { signals <- e })
	// Start at task settlement. Creation of a second member's conversation
	// and its first task belongs to the project workbench.
	var tasks []pgtype.UUID
	for _, sid := range sessions {
		id := f.fx.Task(t, util.UUIDToString(lead.ID), testutil.Cols{"runtime_id": f.runtime, "chat_session_id": sid, "status": "running"})
		f.fx.Exec(t, "update agent_task_queue set started_at=now(),chat_input_task_id=id where id=$1", id)
		f.fx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": sid, "role": "user", "content": "Hello", "task_id": id})
		tasks = append(tasks, util.MustParseUUID(id))
	}
	pool := sharedTestPool(t)
	t.Cleanup(func() {
		pool.Exec(context.Background(), "DELETE FROM chat_message WHERE chat_session_id=$1", second)
		pool.Exec(context.Background(), testutil.DeleteTasksWhere("chat_session_id=$1"), second)
	})
	finished := make(chan error, 2)
	go func() {
		_, err := f.Tasks.CompleteTask(ctx, tasks[0], []byte(`{"output":"User result"}`), "", "", "", false, "", "")
		finished <- err
	}()
	go func() {
		_, err := f.Tasks.FailTask(ctx, tasks[1], "private diagnostic", "", "", "", "agent_error.model", false, "", "")
		finished <- err
	}()
	for range sessions {
		if err := <-finished; err != nil {
			t.Error(err)
		}
	}
	close(signals)
	delivered := map[string]string{}
	for e := range signals {
		delivered[e.ChatSessionID] = e.ChatSessionOwnerID
	}
	for i, sid := range sessions {
		if delivered[util.UUIDToString(sid)] != util.UUIDToString(owners[i]) {
			t.Errorf("wrong recipient for session %d", i)
		}
		rows, err := f.Tasks.Queries.ListProjectChatActivity(ctx, db.ListProjectChatActivityParams{WorkspaceID: f.ws, CreatorID: owners[i]})
		if err != nil || len(rows) != 1 || rows[0].SessionID != sid || rows[0].Failed != (i == 1) {
			t.Fatalf("owner %d: %v, %v", i, rows, err)
		}
		if err := f.Tasks.Queries.MarkChatSessionRead(ctx, sid); err != nil {
			t.Fatal(err)
		}
	}
}
