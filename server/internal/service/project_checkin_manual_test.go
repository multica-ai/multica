package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/composio"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type manualCheckinFixture struct {
	*ProjectCheckinService
	fx                          *testutil.Fixture
	ws, owner, project, session pgtype.UUID
	runtime                     string
}

func newManualCheckin(t *testing.T) manualCheckinFixture {
	t.Helper()
	pool := sharedTestPool(t)
	fx := testutil.New(pool, "", "")
	key := fmt.Sprint(time.Now().UnixNano())
	owner := fx.User(t, "Check-in owner", "check-"+key+"@example.test")
	ws := fx.Workspace(t, "Manual check-in", "check-"+key)
	fx.UserID, fx.WorkspaceID = owner, ws
	fx.Member(t, ws, owner, "owner")
	rt := fx.Runtime(t, "Check-in runtime", testutil.Cols{"owner_id": owner, "status": "online"})
	agent := fx.Agent(t, "Check-in Lead", rt, testutil.Cols{"owner_id": owner})
	p := fx.Project(t, "Manual review")
	sid := fx.ChatSession(t, agent, testutil.Cols{"creator_id": owner, "project_id": p, "is_project_main": true})
	fx.Exec(t, `UPDATE project SET lead_agent_id=$2,chat_session_id=$3, checkin_enabled=false,
		checkin_last_checked_at=now(),checkin_next_at=NULL,checkin_last_overview_hash=md5(coalesce(description,'')),checkin_last_resources_hash='' WHERE id=$1`, p, agent, sid)
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM chat_message WHERE chat_session_id=$1`, sid)
		pool.Exec(context.Background(), testutil.DeleteTasksWhere(`chat_session_id=$1`), sid)
	})
	flags := projectWorkbenchFlags(ws)
	svc := &ProjectCheckinService{Tasks: &TaskService{Queries: db.New(pool), TxStarter: pool, Bus: events.New(), FeatureFlags: flags}, FeatureFlags: flags}
	return manualCheckinFixture{svc, fx, util.MustParseUUID(ws), util.MustParseUUID(owner), util.MustParseUUID(p), util.MustParseUUID(sid), rt}
}

func (f manualCheckinFixture) load(t *testing.T) db.Project {
	t.Helper()
	p, err := f.Tasks.Queries.GetProjectInWorkspace(t.Context(), db.GetProjectInWorkspaceParams{ID: f.project, WorkspaceID: f.ws})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f manualCheckinFixture) check(t *testing.T, run bool, want string) ProjectCheckinStatus {
	t.Helper()
	got, err := f.ProjectCheckin(t.Context(), f.ws, f.project, f.owner, "", run)
	if err != nil || got.Status != want {
		t.Fatalf("run=%t got %+v, %v, want %s", run, got, err, want)
	}
	return got
}

func (f manualCheckinFixture) complete(t *testing.T, output string) {
	t.Helper()
	id := f.load(t).CheckinLastTaskID
	f.fx.Exec(t, `UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1`, id)
	if _, err := f.Tasks.CompleteTask(t.Context(), id, []byte(output), "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
}

func TestProjectCheckinManual_OffPausedSilentAndReport(t *testing.T) {
	f := newManualCheckin(t)
	for _, paused := range []bool{false, true} {
		if paused {
			f.fx.Exec(t, `UPDATE project SET checkin_paused_reason='idle_paused' WHERE id=$1`, f.project)
		}
		before := f.load(t)
		if got := f.check(t, true, "running"); !got.Manual || got.NextAt != nil {
			t.Fatalf("manual state %+v", got)
		}
		p := f.load(t)
		task, err := f.Tasks.Queries.GetAgentTask(t.Context(), p.CheckinLastTaskID)
		if err != nil {
			t.Fatal(err)
		}
		var prompt string
		if err := sharedTestPool(t).QueryRow(t.Context(), `SELECT content FROM chat_message WHERE chat_session_id=$1 AND task_id=$2 AND message_kind='project_checkin'`, f.session, task.ID).Scan(&prompt); err != nil {
			t.Fatal(err)
		}
		for _, token := range []string{"Manual review", "blocked ones", "waiting for my decision or review", "stalled", "unchanged", "checkin-silent", "Do not create issues", "mention://issue/"} {
			if !strings.Contains(prompt, token) {
				t.Errorf("missing %q in %s", token, prompt)
			}
		}
		if !paused {
			f.fx.Exec(t, `UPDATE agent_task_queue SET status='running' WHERE id=$1`, task.ID)
			if _, err := f.RecordSilentCheckin(t.Context(), task, f.project, "Nothing pending"); err != nil {
				t.Fatal(err)
			}
			f.check(t, false, "running")
			f.complete(t, `{"output":"discard this"}`)
			f.check(t, false, "silent")
			if n := f.fx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id=$1`, f.session); n != 0 {
				t.Fatalf("silent turn left %d rows", n)
			}
			if n := f.fx.Count(t, `SELECT count(*) FROM chat_session WHERE id=$1 AND unread_since IS NOT NULL`, f.session); n != 0 {
				t.Fatal("silent turn marked unread")
			}
		} else {
			f.complete(t, `{"output":"Review [AC-1](mention://issue/1) before publishing."}`)
			got := f.check(t, false, "reported")
			if got.MessageID == "" || !strings.Contains(got.Brief, "AC-1") || !got.Manual || got.At == nil {
				t.Fatalf("bad brief %+v", got)
			}
			if n := f.fx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id=$1 AND role='assistant'`, f.session); n != 1 {
				t.Fatalf("got %d briefs", n)
			}
		}
		after := f.load(t)
		if after.CheckinEnabled || after.CheckinNextAt.Valid || after.CheckinPausedReason != before.CheckinPausedReason || after.CheckinIntervalSeconds != before.CheckinIntervalSeconds {
			t.Fatal("schedule changed")
		}
	}
}

// When all other connections are waiting for the project lock, the caller
// holding it must be able to enqueue using its transaction alone.
func TestProjectCheckinManual_SingleConnection(t *testing.T) {
	f := newManualCheckin(t)
	cfg := sharedTestPool(t).Config()
	cfg.MaxConns, cfg.MinConns, cfg.MinIdleConns = 1, 0, 0
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f.Tasks.Queries, f.Tasks.TxStarter = db.New(pool), pool
	// Exercise the production overlay's account and policy reads too. Even
	// without configured apps the initiating member gets a gateway.
	apps, err := connectedapps.New(connectedapps.Config{
		Queries: f.Tasks.Queries, Composio: &composio.Service{},
		TokenSecret: []byte("test"), PublicBaseURL: "https://example.test",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.Tasks.Composio = apps
	f.Tasks.FeatureFlags = composioMCPAppsTestFlags(true)

	ctx := t.Context()
	state, err := f.ProjectCheckin(ctx, f.ws, f.project, f.owner, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != "running" || !state.Manual {
		t.Fatalf("check-in did not enqueue: %+v", state)
	}
	task, err := f.Tasks.Queries.GetAgentTask(ctx, f.load(t).CheckinLastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.AccountableUserID != f.owner || len(task.RuntimeMcpOverlay) == 0 {
		t.Fatal("missing check-in attribution or connected apps gateway")
	}
}

func TestProjectCheckinManual_ConcurrentStartsAndDueSlot(t *testing.T) {
	for _, change := range []bool{false, true} {
		t.Run(fmt.Sprintf("change_during_run=%t", change), func(t *testing.T) {
			f := newManualCheckin(t)
			f.fx.Exec(t, `UPDATE project SET checkin_enabled=true,checkin_next_at=now()+interval '23 minutes',description='first edit' WHERE id=$1`, f.project)
			due := f.load(t).CheckinNextAt
			ctx := t.Context()
			start := make(chan struct{})
			done := make(chan error, 8)
			for range cap(done) {
				go func() {
					<-start
					state, err := f.ProjectCheckin(ctx, f.ws, f.project, f.owner, "", true)
					if err == nil && (state.Status != "running" || !state.Manual || state.NextAt == nil || !state.NextAt.Equal(due.Time)) {
						err = fmt.Errorf("state %+v", state)
					}
					done <- err
				}()
			}
			close(start)
			for range cap(done) {
				if err := <-done; err != nil {
					t.Error(err)
				}
			}
			if n := f.fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1`, f.session); n != 1 {
				t.Fatalf("started %d turns", n)
			}
			f.fx.Exec(t, `UPDATE project SET checkin_next_at=now()-interval '1 minute' WHERE id=$1`, f.project)
			p := f.load(t)
			if change {
				f.fx.Exec(t, `UPDATE project SET description='second edit' WHERE id=$1`, f.project)
			}
			if err := f.processProject(t.Context(), f.project); err != nil {
				t.Fatal(err)
			}
			if f.load(t).CheckinNextAt != p.CheckinNextAt {
				t.Fatal("consumed due slot while running")
			}
			f.complete(t, `{"output":""}`)
			if !f.check(t, false, "silent").Overdue {
				t.Fatal("lost overdue slot")
			}
			if err := f.processProject(t.Context(), f.project); err != nil {
				t.Fatal(err)
			}
			after := f.load(t)
			if !after.CheckinNextAt.Time.Equal(p.CheckinNextAt.Time.Add(time.Duration(p.CheckinIntervalSeconds) * time.Second)) {
				t.Fatal("catch-up shifted the scheduled cadence")
			}
			if (after.CheckinLastTaskID != p.CheckinLastTaskID) != change {
				t.Fatalf("unexpected catch-up %v", after.CheckinLastOutcome)
			}
			if change {
				if f.check(t, true, "running").Manual || f.load(t).CheckinLastTaskID != after.CheckinLastTaskID {
					t.Fatal("did not join scheduled run")
				}
			} else if after.CheckinLastOutcome.String != "skipped_no_change" {
				t.Fatalf("covered changes checked twice")
			}
		})
	}
}

func TestProjectCheckinManual_BusyOfflineAndFailure(t *testing.T) {
	f := newManualCheckin(t)
	ctx := t.Context()
	p := f.load(t)
	for _, status := range []string{"running", "queued", "deferred"} {
		id := f.fx.Task(t, util.UUIDToString(p.LeadAgentID), testutil.Cols{"runtime_id": f.runtime, "chat_session_id": util.UUIDToString(f.session), "status": status})
		if _, err := f.ProjectCheckin(ctx, f.ws, f.project, f.owner, "", true); !errors.Is(err, ErrCheckinBusy) {
			t.Fatalf("status %s: %v", status, err)
		}
		f.fx.Exec(t, testutil.DeleteTaskByID, id)
	}
	f.fx.Exec(t, `UPDATE project SET description='pending' WHERE id=$1`, f.project)
	f.fx.Exec(t, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, f.runtime)
	if _, err := f.ProjectCheckin(ctx, f.ws, f.project, f.owner, "", true); !errors.Is(err, ErrCheckinOffline) {
		t.Fatalf("offline: %v", err)
	}
	if n := f.fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1`, f.session); n != 0 {
		t.Fatalf("busy/offline left %d turns", n)
	}
	f.fx.Exec(t, `UPDATE agent_runtime SET status='online' WHERE id=$1`, f.runtime)
	f.check(t, true, "running")
	f.fx.Exec(t, `UPDATE agent_task_queue SET status='failed',failure_reason='timeout',completed_at=now() WHERE chat_session_id=$1`, f.session)
	f.check(t, false, "timeout")
	if f.load(t).CheckinLastCheckedAt != p.CheckinLastCheckedAt {
		t.Fatal("failed check-in swallowed an edit")
	}
	f.fx.Exec(t, `UPDATE project SET checkin_enabled=true,checkin_next_at=now()-interval '1 minute' WHERE id=$1`, f.project)
	if err := f.processProject(ctx, f.project); err != nil {
		t.Fatal(err)
	}
	if f.check(t, false, "running").Manual {
		t.Fatal("pending edit not picked up by scheduler")
	}
}

func TestProjectCheckinSilentAppliesOnlyToCompletingAttempt(t *testing.T) {
	for _, retrySilent := range []bool{false, true} {
		t.Run(fmt.Sprintf("retry_silent=%t", retrySilent), func(t *testing.T) {
			f := newManualCheckin(t)
			ctx := t.Context()
			f.check(t, true, "running")
			root := f.load(t).CheckinLastTaskID
			start := func(id pgtype.UUID, silent bool) {
				t.Helper()
				f.fx.Exec(t, `UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1`, id)
				task, err := f.Tasks.Queries.GetAgentTask(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				if silent {
					if _, err := f.RecordSilentCheckin(ctx, task, f.project, "Nothing pending"); err != nil {
						t.Fatal(err)
					}
				}
			}
			start(root, true)
			if _, err := f.Tasks.FailTask(ctx, root, "connection reset", "", "", "", "agent_error.provider_network", false, "", ""); err != nil {
				t.Fatal(err)
			}
			var retry pgtype.UUID
			if err := sharedTestPool(t).QueryRow(ctx, `SELECT id FROM agent_task_queue WHERE parent_task_id=$1 AND retry_of_task_id=$1 AND chat_input_task_id=$1`, root).Scan(&retry); err != nil {
				t.Fatal(err)
			}
			start(retry, retrySilent)
			if advisory, err := f.Tasks.Queries.IsProjectCheckinTask(ctx, retry); err != nil || !advisory {
				t.Fatalf("retry lost advisory guard: %v", err)
			}
			if _, err := f.Tasks.CompleteTask(ctx, retry, []byte(`{"output":"Release blocked"}`), "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			n := f.fx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id=$1 AND role='assistant'`, f.session)
			if retrySilent {
				f.check(t, false, "silent")
				if n != 0 {
					t.Fatalf("silent retry left %d replies", n)
				}
			} else if got := f.check(t, false, "reported"); n != 1 || got.Brief != "Release blocked" || got.MessageID == "" {
				t.Fatalf("got %d replies and %+v", n, got)
			}
		})
	}
}

func TestProjectCheckinLegacyInput(t *testing.T) {
	t.Run("missing context", func(t *testing.T) {
		f := newManualCheckin(t)
		f.check(t, true, "running")
		id := f.load(t).CheckinLastTaskID
		f.fx.Exec(t, `UPDATE agent_task_queue SET context=NULL WHERE id=$1`, id)
		if advisory, err := f.Tasks.Queries.IsProjectCheckinTask(t.Context(), id); err != nil || !advisory {
			t.Fatalf("missing context lost advisory guard: %v", err)
		}
		f.check(t, false, "running")
		f.complete(t, `{"output":"Saved report"}`)
		if got := f.check(t, false, "reported"); got.Brief != "Saved report" {
			t.Fatalf("lost report: %+v", got)
		}
	})
	t.Run("pending steer cannot be claimed", func(t *testing.T) {
		f := newManualCheckin(t)
		ctx := t.Context()
		f.check(t, true, "running")
		id := f.load(t).CheckinLastTaskID
		f.fx.Exec(t, `UPDATE agent_task_queue SET status='running' WHERE id=$1`, id)
		f.addLegacySupplement(t, id, "pending")
		state, err := f.Tasks.Queries.GetTaskSupplementClaimState(ctx, db.GetTaskSupplementClaimStateParams{TaskID: id})
		if err != nil || state.HasClaimable {
			t.Fatalf("unexpected check-in claim state: %+v, %v", state, err)
		}
		if _, err := f.Tasks.Queries.ClaimNextChatTaskSupplement(ctx, id); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("expected no claimable supplement, got %v", err)
		}
		f.complete(t, `{"output":""}`)
		if n := f.fx.Count(t, `SELECT count(*) FROM agent_task_queue t JOIN chat_message m ON m.task_id=t.id
			WHERE t.chat_session_id=$1 AND t.status='queued' AND m.content='What is next?'`, f.session); n != 1 {
			t.Fatalf("expected one independent follow-up, got %d", n)
		}
	})
	for _, silent := range []bool{false, true} {
		t.Run(fmt.Sprintf("mixed_silent=%t", silent), func(t *testing.T) {
			f := newManualCheckin(t)
			ctx := t.Context()
			f.check(t, true, "running")
			id := f.load(t).CheckinLastTaskID
			f.fx.Exec(t, `UPDATE agent_task_queue SET status='running' WHERE id=$1`, id)
			task, err := f.Tasks.Queries.GetAgentTask(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if silent {
				if _, err := f.RecordSilentCheckin(ctx, task, f.project, "No blockers"); err != nil {
					t.Fatal(err)
				}
			}
			// Older servers could admit a human message into a running check-in.
			if silent {
				f.addLegacySupplement(t, id, "delivered")
			} else {
				f.fx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": f.session, "task_id": id, "role": "user", "content": "What is next?"})
			}
			f.complete(t, `{"output":"Human answer"}`)
			if n := f.fx.Count(t, `SELECT count(*) FROM chat_message WHERE task_id=$1 AND role='assistant' AND content='Human answer'`, id); n != 1 {
				t.Fatalf("expected one visible answer, got %d", n)
			}
			if got := f.check(t, false, "silent"); got.MessageID != "" || got.Brief != "" {
				t.Fatalf("human answer shown as a brief: %+v", got)
			}
		})
	}
}

func (f manualCheckinFixture) addLegacySupplement(t *testing.T, id pgtype.UUID, status string) {
	t.Helper()
	msg := f.fx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": f.session, "task_id": id, "role": "user", "content": "What is next?"})
	f.fx.Exec(t, `INSERT INTO chat_task_supplement(task_id,message_id,chat_session_id,workspace_id,author_id,status)
		VALUES($1,$2,$3,$4,$5,$6)`, id, msg, f.session, f.ws, f.owner, status)
	f.fx.Cleanup(t, `DELETE FROM chat_task_supplement WHERE message_id=$1`, msg)
}

func TestProjectCheckin_InboxNeedsMeDedupeAlignsWithV1Sections(t *testing.T) {
	f := newManualCheckin(t)
	ctx := t.Context()
	now := time.Now().UTC()
	since := now.Add(-10 * time.Minute)
	oldTime := now.Add(-2 * time.Hour)
	recentTime := now.Add(-2 * time.Minute)

	agentID := f.load(t).LeadAgentID
	addInbox := func(issueID, itemType string, archived bool, snoozedUntil *time.Time) {
		cols := testutil.Cols{
			"workspace_id":   util.UUIDToString(f.ws),
			"recipient_type": "member",
			"recipient_id":   util.UUIDToString(f.owner),
			"type":           itemType,
			"issue_id":       issueID,
			"title":          "Inbox " + itemType,
			"archived":       archived,
		}
		if snoozedUntil != nil {
			cols["snoozed_until"] = *snoozedUntil
		}
		f.fx.Insert(t, "inbox_item", cols)
	}
	createIssue := func(title string, ts time.Time) (string, string) {
		id := f.fx.Issue(t, title, testutil.Cols{"project_id": util.UUIDToString(f.project)})
		f.fx.Exec(t, `UPDATE issue SET updated_at = $2, last_activity_at = $2 WHERE id = $1`, id, ts)
		var ident string
		if err := f.fx.Pool.QueryRow(ctx, `SELECT ws.issue_prefix || '-' || i.number FROM issue i JOIN workspace ws ON ws.id = i.workspace_id WHERE i.id = $1`, id).Scan(&ident); err != nil {
			t.Fatalf("read identifier: %v", err)
		}
		return id, ident
	}

	// Seed 16 older unrelated issues in Inbox to ensure a fixed LIMIT 15 could
	// never crowd out relevant issues changed during this check-in window.
	for i := range 16 {
		oldID, _ := createIssue(fmt.Sprintf("Older inbox issue %02d", i), oldTime)
		addInbox(oldID, "comment", false, nil)
	}

	// 1) Pure Needs me: changed issue with live inbox notification and no active task.
	needsMeID, needsMeIdent := createIssue("Needs decision", recentTime)
	addInbox(needsMeID, "mention", false, nil)

	// 2) Working: changed issue with live inbox notification AND active running task,
	//    no agent_question and no pending app request -> MUST NOT be treated as Needs me.
	workingID, workingIdent := createIssue("Currently working", recentTime)
	addInbox(workingID, "comment", false, nil)
	f.fx.Task(t, util.UUIDToString(agentID), testutil.Cols{
		"runtime_id": f.runtime,
		"issue_id":   workingID,
		"status":     "running",
	})

	// 3) Action-required priority over Working (agent_question): running task +
	//    unarchived agent_question -> MUST stay in Needs me.
	questionID, questionIdent := createIssue("Waiting on question", recentTime)
	addInbox(questionID, "agent_question", false, nil)
	f.fx.Task(t, util.UUIDToString(agentID), testutil.Cols{
		"runtime_id": f.runtime,
		"issue_id":   questionID,
		"status":     "running",
	})

	// 4) Action-required priority over Working (pending Connected Apps request):
	//    running task + live inbox item + decidable pending app_action_request -> MUST stay in Needs me.
	appReqID, appReqIdent := createIssue("Waiting on app approval", recentTime)
	addInbox(appReqID, "app_action_requested", false, nil)
	appTaskID := f.fx.Task(t, util.UUIDToString(agentID), testutil.Cols{
		"runtime_id": f.runtime,
		"issue_id":   appReqID,
		"status":     "running",
	})
	f.fx.Insert(t, "app_action_request", testutil.Cols{
		"workspace_id":     util.UUIDToString(f.ws),
		"kind":             "action",
		"task_id":          appTaskID,
		"agent_id":         util.UUIDToString(agentID),
		"issue_id":         appReqID,
		"approver_user_id": util.UUIDToString(f.owner),
		"account_scope":    "personal",
		"toolkit_slug":     "github",
		"tool_slug":        "create_issue",
		"action_class":     "write",
		"arguments":        []byte(`{}`),
		"summary":          "Create GitHub issue",
		"status":           "pending",
		"expires_at":       now.Add(time.Hour),
	})

	// 5) Snoozed item -> MUST NOT be treated as Needs me.
	snoozedID, snoozedIdent := createIssue("Snoozed issue", recentTime)
	future := now.Add(time.Hour)
	addInbox(snoozedID, "mention", false, &future)

	// 6) Results stay in Needs me while a run is active on the issue. A squad
	//    handoff is progress, and a newer run the user started settles the
	//    earlier results; a run anyone else started does not.
	resultIssue := func(title, itemType, details string, run testutil.Cols) string {
		t.Helper()
		id, ident := createIssue(title, recentTime)
		f.fx.Insert(t, "inbox_item", testutil.Cols{
			"workspace_id": util.UUIDToString(f.ws), "recipient_type": "member", "recipient_id": util.UUIDToString(f.owner),
			"type": itemType, "issue_id": id, "title": title, "details": []byte(details), "created_at": recentTime,
		})
		cols := testutil.Cols{"runtime_id": f.runtime, "issue_id": id, "status": "running", "created_at": now}
		for name, value := range run {
			cols[name] = value
		}
		f.fx.Task(t, util.UUIDToString(agentID), cols)
		return ident
	}
	own := testutil.Cols{"originator_source": "direct_human", "originator_user_id": util.UUIDToString(f.owner), "accountable_user_id": util.UUIDToString(f.owner)}
	ownEarlier := testutil.Cols{"created_at": oldTime}
	for name, value := range own {
		ownEarlier[name] = value
	}
	held := []string{
		resultIssue("Agent result", "new_comment", `{}`, nil),
		resultIssue("Mention", "mentioned", `{}`, nil),
		resultIssue("Follow-up", "question_follow_up", `{}`, nil),
		resultIssue("Failed run", "task_failed", `{}`, nil),
		resultIssue("Result after the user's run started", "new_comment", `{}`, ownEarlier),
	}
	released := []string{
		resultIssue("Squad handoff", "new_comment", `{"squad_handoff":"true"}`, nil),
		resultIssue("Asked again", "new_comment", `{}`, own),
		resultIssue("Followed up", "question_follow_up", `{}`, own),
	}

	// 7) A question the user set aside no longer holds a running issue, until a
	//    snooze that ends later brings it back.
	question := func(title string, settledAt time.Time, snoozedUntil *time.Time) string {
		t.Helper()
		id, ident := createIssue(title, recentTime)
		cols := testutil.Cols{
			"workspace_id": util.UUIDToString(f.ws), "recipient_type": "member", "recipient_id": util.UUIDToString(f.owner),
			"type": "agent_question", "issue_id": id, "title": title, "created_at": oldTime, "settled_at": settledAt,
		}
		if snoozedUntil != nil {
			cols["snoozed_until"] = *snoozedUntil
		}
		f.fx.Insert(t, "inbox_item", cols)
		f.fx.Task(t, util.UUIDToString(agentID), testutil.Cols{"runtime_id": f.runtime, "issue_id": id, "status": "running"})
		return ident
	}
	snoozeEnded := now.Add(-time.Minute)
	held = append(held, question("Question back from a snooze", recentTime, &snoozeEnded))
	released = append(released,
		question("Question set aside", recentTime, nil),
		question("Question set aside after its snooze", now, &snoozeEnded),
	)

	proj := f.load(t)
	var got []string
	err := f.inTx(ctx, func(tx pgx.Tx, qtx *db.Queries) error {
		changes, err := f.precheckChanges(ctx, tx, proj, since, now)
		if err != nil {
			return err
		}
		got, err = f.listInboxNeedsMeIssuesForCheckin(ctx, tx, qtx, f.ws, f.project, f.owner, changes.RelevantIssueIDs, now)
		return err
	})
	if err != nil {
		t.Fatalf("evaluate inbox dedupe: %v", err)
	}

	gotSet := make(map[string]bool, len(got))
	for _, ident := range got {
		gotSet[ident] = true
	}
	for _, want := range append(held, needsMeIdent, questionIdent, appReqIdent) {
		if !gotSet[want] {
			t.Errorf("expected Needs me issue %s in %v", want, got)
		}
	}
	for _, exclude := range append(released, workingIdent, snoozedIdent) {
		if gotSet[exclude] {
			t.Errorf("expected non-Needs-me issue %s to be excluded from %v", exclude, got)
		}
	}
	if want := len(held) + 3; len(got) != want {
		t.Errorf("got %d Needs me issues (%v), want exactly %d", len(got), got, want)
	}
}
