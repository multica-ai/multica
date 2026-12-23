package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// The lead promises to report back. The report must reach the same thread.
func TestProjectChannelWakeupReportsToThread(t *testing.T) {
	f := newChannelFixture(t, "")
	f.post(t, testUserID, channelInput{Body: "Split this and report when it is done", Lead: parseUUID(f.agent)})
	root := f.feed(t, testUserID)[0]
	startChannelTask(t, root.Task)
	source, err := f.h.Queries.GetAgentTask(t.Context(), root.Task)
	if err != nil {
		t.Fatal(err)
	}
	svc := &service.ChatWakeupService{Tasks: f.h.TaskService}
	wakeup, err := svc.Create(t.Context(), source, service.ChatWakeupInput{Title: "Issues ready", Instruction: "Report the result", AfterSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM chat_wakeup WHERE id=$1", wakeup.ID) })
	completeChannelTask(t, f, root.Task, "Two issues created")
	dbfx.Exec(t, "UPDATE chat_wakeup SET fire_at=now()-interval '1 second', next_eval_at=now()-interval '1 second' WHERE id=$1", wakeup.ID)
	if err := svc.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if wakeup, err = f.h.Queries.GetChatWakeup(t.Context(), wakeup.ID); err != nil || !wakeup.LastTaskID.Valid {
		t.Fatalf("wakeup did not fire: %+v %v", wakeup, err)
	}
	code, body := claimChannelTask(t, f.h)
	if code != http.StatusOK || !strings.Contains(body, uuidToString(wakeup.LastTaskID)) {
		t.Fatalf("report turn was not dispatched: %d %.200s, run is %s", code, body, channelTaskStatus(t, wakeup.LastTaskID))
	}
	completeChannelTask(t, f, wakeup.LastTaskID, "Both issues are done")
	for _, m := range f.feed(t, f.peer) {
		if m.Agent && m.Body == "Both issues are done" && m.Root == root.ID {
			return
		}
	}
	t.Fatalf("teammate cannot see the report in the thread: %+v", f.feed(t, f.peer))
}

// The lead belongs to the project, not to whoever opened its chat first.
func TestProjectChannelLeadBelongsToProject(t *testing.T) {
	for _, removed := range []bool{false, true} {
		t.Run(map[bool]string{false: "opener present", true: "opener removed"}[removed], func(t *testing.T) {
			f := newChannelFixture(t, "")
			next := createHandlerTestAgent(t, "Successor", []byte("[]"))
			dbfx.Exec(t, "UPDATE chat_session SET creator_id=$2 WHERE id=$1", *f.p.ChatSessionID, f.peer)
			if removed {
				var member string
				if err := testPool.QueryRow(t.Context(), "SELECT id::text FROM member WHERE user_id=$1 AND workspace_id=$2", f.peer, testWorkspaceID).Scan(&member); err != nil {
					t.Fatal(err)
				}
				req := newRequest(http.MethodDelete, "/api/workspaces/"+testWorkspaceID+"/members/"+member, nil)
				testutil.Call(t, f.h.DeleteMember, testutil.WithURLParams(req, "id", testWorkspaceID, "memberId", member)).Want(http.StatusNoContent)
			}
			req := newRequest(http.MethodPut, "/api/projects/"+f.p.ID, map[string]any{"lead_agent_id": next})
			testutil.Call(t, f.h.UpdateProject, withURLParam(withMemberEvalCtx(t, req, testUserID), "id", f.p.ID)).Want(http.StatusOK)
			var agent string
			if err := testPool.QueryRow(t.Context(), "SELECT agent_id::text FROM chat_session WHERE id=$1", *f.p.ChatSessionID).Scan(&agent); err != nil {
				t.Fatal(err)
			}
			if agent != f.agent {
				t.Fatal("changing the project lead handed the opener's private chat to another agent")
			}
		})
	}
}

func TestProjectChannelCheckinTopic(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{true: "failure", false: "report"}[fail], func(t *testing.T) {
			f := newChannelFixture(t, "")
			dbfx.Exec(t, "UPDATE agent_runtime SET status='online' WHERE id=$1", handlerTestRuntimeID(t))
			svc := service.ProjectCheckinService{Tasks: f.h.TaskService, FeatureFlags: f.h.FeatureFlags}
			state, err := svc.ProjectCheckin(t.Context(), parseUUID(testWorkspaceID), parseUUID(f.p.ID), parseUUID(f.peer), "en", true)
			if err != nil || state.Status != "running" {
				t.Fatalf("run: %+v %v", state, err)
			}
			feed := f.feed(t, testUserID)
			if len(feed) != 1 || feed[0].ID != feed[0].Root || !feed[0].Agent || feed[0].Body != "" {
				t.Fatalf("expected a fresh topic without the internal prompt: %+v", feed)
			}
			task := feed[0].Task
			if code, body := claimChannelTask(t, f.h); code != 200 || !strings.Contains(body, uuidToString(task)) || !strings.Contains(body, `"is_project_main_chat":true`) {
				t.Fatalf("claim %d: %.400s", code, body)
			}
			if fail {
				startChannelTask(t, task)
				if _, err := f.h.TaskService.FailTask(t.Context(), task, "offline", "", "", "", "agent_error.unknown", false, "", ""); err != nil {
					t.Fatal(err)
				}
			} else {
				completeChannelTask(t, f, task, "One issue needs a decision")
			}
			feed = f.feed(t, f.peer)
			if len(feed) != 1 || feed[0].ID != feed[0].Root || !feed[0].Agent || (fail && feed[0].Status != "failed") || (!fail && feed[0].Body != "One issue needs a decision") {
				t.Fatalf("unexpected check-in result: %+v", feed)
			}
		})
	}
}

func TestProjectChannelArchivedBeforeClaim(t *testing.T) {
	f := newChannelFixture(t, "")
	f.post(t, testUserID, channelInput{Body: "Report", Lead: parseUUID(f.agent)})
	task := f.feed(t, testUserID)[0].Task
	dbfx.Exec(t, "UPDATE project SET archived_at=now() WHERE id=$1", f.p.ID)
	if code, body := claimChannelTask(t, f.h); code == 200 && strings.Contains(body, uuidToString(task)) {
		t.Fatal("archived project request was dispatched")
	}
	if got := channelTaskStatus(t, task); got != "failed" {
		t.Fatalf("archived project task status=%s", got)
	}
}

// Project membership alone is enough to talk. Adopting the project later
// neither emits an opening nor replays existing messages to the new lead.
func TestProjectChannelWithoutLead(t *testing.T) {
	h, _ := newWorkbenchHandler(t, true)
	f := channelFixture{h: h}
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest("POST", "/api/projects", map[string]any{"title": "Existing project"}), testUserID)).Want(201).JSON(&f.p)
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM project_channel_post WHERE project_id=$1", f.p.ID) })
	if f.p.ChatSessionID != nil || f.p.LeadAgentID != nil {
		t.Fatal("unexpected private binding")
	}
	f.peer = createWorkspaceMemberUser(t, "Teammate", f.p.ID+"@example.test")
	f.post(t, testUserID, channelInput{Body: "Team planning"})
	feed := f.feed(t, f.peer)
	if len(feed) != 1 || feed[0].Task.Valid {
		t.Fatalf("human post: %+v", feed)
	}
	lead := createHandlerTestAgent(t, "New lead", []byte("[]"))
	update := func(actor string, values map[string]any, code int) ProjectResponse {
		var result ProjectResponse
		r := newRequestAs(actor, "PUT", "/api/projects/"+f.p.ID, values)
		res := testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, r, actor), "id", f.p.ID)).Want(code)
		if code == 200 {
			res.JSON(&result)
		}
		return result
	}
	project := update(f.peer, map[string]any{"lead_agent_id": lead, "expected_lead_agent_id": nil, "trigger_lead_kickoff": true}, 200)
	if !project.ChannelCheckin || project.ChatSessionID == nil {
		t.Fatal("missing public checkin destination or legacy compatibility binding")
	}
	cleanupCreatedProject(t, f.p.ID, project.ChatSessionID)
	update(testUserID, map[string]any{"lead_agent_id": lead, "expected_lead_agent_id": nil}, 409)
	update(testUserID, map[string]any{"lead_agent_id": nil}, 403)
	if got := f.feed(t, testUserID); len(got) != 1 || got[0].Body != "Team planning" || got[0].Task.Valid {
		t.Fatalf("unexpected replay: %+v", got)
	}
}
