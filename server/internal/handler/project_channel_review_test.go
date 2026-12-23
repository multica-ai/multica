package handler

import (
	"errors"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestReviewProjectPrivateRecipient(t *testing.T) {
	f := newChannelFixture(t, "")
	b := createHandlerTestAgent(t, "New lead", []byte("[]"))
	path := "/api/projects/" + f.p.ID
	r := newRequestAs(f.peer, "PUT", path, map[string]any{"lead_agent_id": b})
	testutil.Call(t, f.h.UpdateProject, withURLParam(withMemberEvalCtx(t, r, f.peer), "id", f.p.ID)).Want(200)
	var p ProjectResponse
	testutil.Call(t, f.h.GetProject, withURLParam(withMemberEvalCtx(t, newRequest("GET", path, nil), testUserID), "id", f.p.ID)).Want(200).JSON(&p)
	if p.ChatSessionAgentID == nil || *p.ChatSessionAgentID != f.agent || *p.LeadAgentID != b {
		t.Fatal("wrong project metadata")
	}
	var sent SendChatMessageResponse
	room := *p.ChatSessionID
	req := newRequest("POST", "/api/chat/sessions/"+room+"/messages", map[string]any{"content": "Private question"})
	testutil.Call(t, f.h.SendChatMessage, withURLParam(withMemberEvalCtx(t, req, testUserID), "sessionId", room)).Want(201).JSON(&sent)
	task, err := f.h.Queries.GetAgentTask(t.Context(), parseUUID(sent.TaskID))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("project lead B = %t, original private agent A = %t, new send actually goes to A = %t", *p.LeadAgentID == b, *p.ChatSessionAgentID == f.agent, uuidToString(task.AgentID) == f.agent)
	if uuidToString(task.AgentID) != *p.ChatSessionAgentID {
		t.Error("wrong private recipient")
	}
}

func TestReviewProjectCheckinResume(t *testing.T) {
	for _, surface := range []string{"channel", "private"} {
		t.Run(surface, func(t *testing.T) {
			f := newChannelFixture(t, "")
			dbfx.Exec(t, "UPDATE project SET checkin_enabled=false,checkin_paused_reason='idle_paused',checkin_next_at=NULL WHERE id=$1", f.p.ID)
			if surface == "channel" {
				f.post(t, f.peer, channelInput{Body: "Project activity", Lead: parseUUID(f.agent)})
			} else {
				room := *f.p.ChatSessionID
				req := newRequest("POST", "/api/chat/sessions/"+room+"/messages", map[string]any{"content": "Private question"})
				testutil.Call(t, f.h.SendChatMessage, withURLParam(withMemberEvalCtx(t, req, testUserID), "sessionId", room)).Want(201)
			}
			var enabled, public, scheduled bool
			if err := testPool.QueryRow(t.Context(), "SELECT checkin_enabled,channel_checkin_user_id IS NOT NULL,checkin_next_at IS NOT NULL FROM project WHERE id=$1", f.p.ID).Scan(&enabled, &public, &scheduled); err != nil {
				t.Fatal(err)
			}
			t.Logf("public=%v enabled=%v scheduled=%v", public, enabled, scheduled)
			if !public || enabled != (surface == "channel") || scheduled != enabled {
				t.Error("activity did not match check-in destination")
			}
		})
	}
}

func TestReviewProjectCheckinReply(t *testing.T) {
	f := newChannelFixture(t, "")
	dbfx.Exec(t, "UPDATE agent_runtime SET status='online' WHERE id=$1", handlerTestRuntimeID(t))
	svc := service.ProjectCheckinService{Tasks: f.h.TaskService, FeatureFlags: f.h.FeatureFlags}
	if _, err := svc.ProjectCheckin(t.Context(), parseUUID(testWorkspaceID), parseUUID(f.p.ID), parseUUID(testUserID), "en", true); err != nil {
		t.Fatal(err)
	}
	root := f.feed(t, f.peer)[0]
	startChannelTask(t, root.Task)
	f.post(t, f.peer, channelInput{Body: "Follow up please", Root: root.ID, Reply: root.ID, Lead: parseUUID(f.agent)})
	rows := f.feed(t, f.peer)
	if len(rows) != 2 {
		t.Fatalf("before silence = %d", len(rows))
	}
	completeChannelTask(t, f, root.Task, "")
	completeChannelTask(t, f, rows[1].Task, "Follow up answer")
	rows = f.feed(t, testUserID)
	roots := 0
	for _, m := range rows {
		if m.ID == m.Root {
			roots++
		}
	}
	t.Logf("after silence and answer: %d messages and %d visible roots", len(rows), roots)
	if roots != 1 || len(rows) != 3 || rows[0].ID != root.ID || rows[1].Root != root.ID || rows[2].Root != root.ID ||
		rows[1].Body != "Follow up please" || rows[2].Body != "Follow up answer" {
		t.Fatalf("silent check-in lost the discussion: %+v", rows)
	}
}

func TestReviewProjectCheckinArchived(t *testing.T) {
	for _, stage := range []string{"queued", "running"} {
		t.Run(stage, func(t *testing.T) {
			f := newChannelFixture(t, "")
			dbfx.Exec(t, "UPDATE agent_runtime SET status='online' WHERE id=$1", handlerTestRuntimeID(t))
			svc := service.ProjectCheckinService{Tasks: f.h.TaskService, FeatureFlags: f.h.FeatureFlags}
			if _, err := svc.ProjectCheckin(t.Context(), parseUUID(testWorkspaceID), parseUUID(f.p.ID), parseUUID(testUserID), "en", true); err != nil {
				t.Fatal(err)
			}
			task := f.feed(t, f.peer)[0].Task
			if stage == "running" {
				if code, body := claimChannelTask(t, f.h); code != 200 || !strings.Contains(body, uuidToString(task)) {
					t.Fatalf("claim %d", code)
				}
				startChannelTask(t, task)
			}
			req := newRequest("POST", "/api/projects/"+f.p.ID+"/archive", nil)
			testutil.Call(t, f.h.ArchiveProject, withURLParam(withMemberEvalCtx(t, req, testUserID), "id", f.p.ID)).Want(200)
			if status := channelTaskStatus(t, task); status != "cancelled" {
				t.Fatalf("after archive: %s", status)
			}
			if stage == "running" {
				_, _ = f.h.TaskService.CompleteTask(t.Context(), task, completeResult(t, "Post-archive report"), "", "", "", false, "", "")
				if channelTaskStatus(t, task) != "cancelled" {
					t.Fatal("late receipt revived a cancelled check-in")
				}
			}
			for _, m := range f.feed(t, f.peer) {
				if m.Body != "" {
					t.Fatalf("post-archive report leaked: %s", m.Body)
				}
			}
		})
	}
}

func TestReviewProjectSilentCheckinWithNoReplies(t *testing.T) {
	f := newChannelFixture(t, "")
	dbfx.Exec(t, "UPDATE agent_runtime SET status='online' WHERE id=$1", handlerTestRuntimeID(t))
	svc := service.ProjectCheckinService{Tasks: f.h.TaskService, FeatureFlags: f.h.FeatureFlags}
	if _, err := svc.ProjectCheckin(t.Context(), parseUUID(testWorkspaceID), parseUUID(f.p.ID), parseUUID(testUserID), "en", true); err != nil {
		t.Fatal(err)
	}
	completeChannelTask(t, f, f.feed(t, f.peer)[0].Task, "")
	if got := f.feed(t, f.peer); len(got) != 0 {
		t.Fatal("unanswered quiet check-in should disappear")
	}
}

func TestReviewProjectCheckinDestinationPrivacy(t *testing.T) {
	for _, mode := range []string{"change lead", "change cadence", "replace instructions"} {
		t.Run(mode, func(t *testing.T) {
			f := newChannelFixture(t, "")
			dbfx.Exec(t, "UPDATE agent_runtime SET status='online' WHERE id=$1", handlerTestRuntimeID(t))
			dbfx.Exec(t, "UPDATE project SET channel_checkin_user_id=NULL,checkin_instructions='private-directive',checkin_enabled=false,checkin_paused_reason='idle_paused' WHERE id=$1", f.p.ID)
			f.post(t, f.peer, channelInput{Body: "Public conversation"})
			if dbfx.Count(t, "SELECT count(*) FROM project WHERE id=$1 AND checkin_enabled", f.p.ID) != 0 {
				t.Fatal("channel resumed private schedule")
			}
			if p, err := f.h.touchProjectCheckin(t.Context(), db.TouchProjectCheckinActivityParams{WorkspaceID: parseUUID(testWorkspaceID), ProjectID: parseUUID(f.p.ID), SessionID: parseUUID(*f.p.ChatSessionID)}); err != nil || !p.CheckinEnabled {
				t.Fatalf("private resume failed: %v", err)
			}
			svc := service.ProjectCheckinService{Tasks: f.h.TaskService, FeatureFlags: f.h.FeatureFlags}
			status := func(user string, run bool) service.ProjectCheckinStatus {
				t.Helper()
				got, err := svc.ProjectCheckin(t.Context(), parseUUID(testWorkspaceID), parseUUID(f.p.ID), parseUUID(user), "en", run)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			if _, err := svc.ProjectCheckin(t.Context(), parseUUID(testWorkspaceID), parseUUID(f.p.ID), parseUUID(f.peer), "en", true); !errors.Is(err, service.ErrCheckinForbidden) {
				t.Fatalf("private run by peer: %v", err)
			}
			status(testUserID, true)
			var task string
			if err := testPool.QueryRow(t.Context(), "SELECT checkin_last_task_id FROM project WHERE id=$1", f.p.ID).Scan(&task); err != nil {
				t.Fatal(err)
			}
			completeChannelTask(t, f, parseUUID(task), "private-brief")
			if got := status(testUserID, false); got.Brief != "private-brief" || got.Instructions != "private-directive" {
				t.Fatalf("missing private fixture: %+v", got)
			}
			if got := status(f.peer, false); got.Brief != "" || got.Instructions != "" {
				t.Fatal("teammate saw private status")
			}
			dbfx.Exec(t, "UPDATE project SET checkin_last_note='private-note',checkin_last_outcome='checked_in_silent' WHERE id=$1", f.p.ID)
			for _, viewer := range []string{testUserID, f.peer} {
				req := newRequestAs(viewer, "GET", "/api/projects/"+f.p.ID, nil)
				var view ProjectResponse
				testutil.Call(t, f.h.GetProject, withURLParam(withMemberEvalCtx(t, req, viewer), "id", f.p.ID)).Want(200).JSON(&view)
				if (view.CheckinLastNote != nil) != (viewer == testUserID) {
					t.Fatal("private check-in note should only be visible to the owner")
				}
			}
			patch := map[string]any{}
			want := ""
			switch mode {
			case "change lead":
				patch["lead_agent_id"] = createHandlerTestAgent(t, "Next", []byte("[]"))
			case "change cadence":
				patch["checkin_interval_seconds"] = 1800
			case "replace instructions":
				want = "Public instructions"
				patch["checkin_instructions"] = want
			}
			req := newRequestAs(f.peer, "PUT", "/api/projects/"+f.p.ID, patch)
			var promoted ProjectResponse
			testutil.Call(t, f.h.UpdateProject, withURLParam(withMemberEvalCtx(t, req, f.peer), "id", f.p.ID)).Want(200).JSON(&promoted)
			if !promoted.ChannelCheckin || promoted.CheckinLastNote != nil {
				t.Fatal("promotion exposed a private note")
			}
			if got := status(f.peer, false); got.Brief != "" || got.Instructions != want {
				t.Fatalf("wrong public status: %+v", got)
			}
			status(f.peer, true)
			feed := f.feed(t, f.peer)
			if len(feed) != 2 {
				t.Fatalf("unexpected topics: %+v", feed)
			}
			code, prompt := claimChannelTask(t, f.h)
			if code != 200 || !strings.Contains(prompt, uuidToString(feed[1].Task)) || strings.Contains(prompt, "private-brief") || strings.Contains(prompt, "private-directive") || !strings.Contains(prompt, want) {
				t.Fatalf("wrong public input (claim %d)", code)
			}
			completeChannelTask(t, f, feed[1].Task, "shared-brief")
			status(f.peer, true)
			if code, prompt = claimChannelTask(t, f.h); code != 200 || !strings.Contains(prompt, "shared-brief") || strings.Contains(prompt, "private-brief") {
				t.Fatalf("public continuity failed (claim %d)", code)
			}
		})
	}
}
