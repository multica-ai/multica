package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Two members of one project each run a scheduled check-in with their own lead
// (MUL-12129).
func TestProjectCheckin_TwoMembersStayApart(t *testing.T) {
	f := newManualCheckin(t)
	ctx := t.Context()
	member := f.fx.User(t, "Second member", fmt.Sprintf("second-%d@example.test", time.Now().UnixNano()))
	f.fx.Member(t, util.UUIDToString(f.ws), member, "member")
	rt := f.fx.Runtime(t, "Second runtime", testutil.Cols{"owner_id": member, "status": "online"})
	lead := f.fx.Agent(t, "Second lead", rt, testutil.Cols{"owner_id": member})
	sid := f.fx.ChatSession(t, lead, testutil.Cols{"creator_id": member, "project_id": f.project, "is_project_main": true})
	f.fx.Exec(t, `INSERT INTO project_member_chat(project_id,user_id,workspace_id,lead_agent_id,chat_session_id) VALUES($1,$2,$3,$4,$5)`,
		f.project, member, f.ws, lead, sid)
	t.Cleanup(func() {
		bg := context.Background()
		f.fx.Pool.Exec(bg, `DELETE FROM project_member_chat WHERE chat_session_id=$1`, sid)
		f.fx.Pool.Exec(bg, `DELETE FROM chat_message WHERE chat_session_id=$1`, sid)
		f.fx.Pool.Exec(bg, testutil.DeleteTasksWhere(`chat_session_id=$1`), sid)
	})
	memberID, session := util.MustParseUUID(member), util.MustParseUUID(sid)
	f.fx.Issue(t, "Something to report", testutil.Cols{"project_id": f.project})

	audience := map[string]int{}
	f.Tasks.Bus.Subscribe(protocol.EventProjectUpdated, func(e events.Event) { audience[e.MemberPrivateUserID]++ })

	due := func(own bool) {
		t.Helper()
		if own {
			f.fx.Exec(t, `UPDATE project SET checkin_enabled=true,checkin_next_at=now()-interval '1 second',checkin_last_checked_at=NULL WHERE id=$1`, f.project)
		}
		f.fx.Exec(t, `UPDATE project_member_chat SET checkin_enabled=true,checkin_next_at=now()-interval '1 second',checkin_last_checked_at=NULL WHERE chat_session_id=$1`, session)
	}
	runs := func(chat any) int {
		t.Helper()
		return f.fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1`, chat)
	}
	row := func() db.ProjectMemberChat {
		t.Helper()
		got, err := f.Tasks.Queries.GetProjectMemberChat(ctx, db.GetProjectMemberChatParams{ProjectID: f.project, UserID: memberID, WorkspaceID: f.ws})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	due(true)
	listed := false
	members, err := f.Tasks.Queries.ListDueProjectMemberChatCheckins(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		listed = listed || m.ProjectID == f.project && m.UserID == memberID
	}
	if !listed {
		t.Fatal("the scheduler does not see the second member's due check-in")
	}
	for i := 0; i < 2; i++ {
		if err := f.processProject(ctx, f.project); err != nil {
			t.Fatal(err)
		}
		if err := f.evaluate(ctx, f.project, memberID, nil); err != nil {
			t.Fatal(err)
		}
	}
	if a, b := runs(f.session), runs(session); a != 1 || b != 1 {
		t.Fatalf("scheduled runs = %d and %d, want one in each chat", a, b)
	}
	if got := f.fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1 AND agent_id=$2 AND initiator_user_id=$3`, session, lead, member); got != 1 {
		t.Fatal("the second member's check-in did not run with their own lead, for them")
	}
	if len(audience) != 2 || audience[member] == 0 || audience[util.UUIDToString(f.owner)] == 0 {
		t.Fatalf("check-in events reached %v, want each owner only", audience)
	}

	// Each result lands in its own chat, and only its owner can read it.
	finish := func(task db.AgentTaskQueue, text string) {
		t.Helper()
		f.fx.Exec(t, `UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1`, task.ID)
		if _, err := f.Tasks.CompleteTask(ctx, task.ID, []byte(text), "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	task, err := f.Tasks.Queries.GetAgentTask(ctx, row().CheckinLastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	finish(task, `{"output":"Second brief"}`)
	f.complete(t, `{"output":"First brief"}`)
	if got := f.check(t, false, "reported"); got.Brief != "First brief" {
		t.Fatalf("first member reads %q", got.Brief)
	}
	got, err := f.ProjectCheckin(ctx, f.ws, f.project, memberID, "", false)
	if err != nil || got.Brief != "Second brief" {
		t.Fatalf("second member reads %+v, %v", got, err)
	}
	stranger := f.fx.User(t, "Stranger", fmt.Sprintf("stranger-%d@example.test", time.Now().UnixNano()))
	if _, err := f.ProjectCheckin(ctx, f.ws, f.project, util.MustParseUUID(stranger), "", false); !errors.Is(err, ErrCheckinForbidden) {
		t.Fatalf("a member without a chat = %v", err)
	}

	// The first member turning theirs off leaves the other running, and a silent
	// finish is recorded on the right one.
	f.fx.Exec(t, `UPDATE project SET checkin_enabled=false,checkin_next_at=NULL WHERE id=$1`, f.project)
	f.fx.Exec(t, `UPDATE issue SET updated_at=now(),last_activity_at=now() WHERE project_id=$1`, f.project)
	due(false)
	if err := f.evaluate(ctx, f.project, memberID, nil); err != nil {
		t.Fatal(err)
	}
	if a, b := runs(f.session), runs(session); a != 1 || b != 2 {
		t.Fatalf("after one was turned off, runs = %d and %d, want 1 and 2", a, b)
	}
	task, err = f.Tasks.Queries.GetAgentTask(ctx, row().CheckinLastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	f.fx.Exec(t, `UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1`, task.ID)
	if _, err := f.RecordSilentCheckin(ctx, task, f.project, "Nothing new"); err != nil {
		t.Fatal(err)
	}
	finish(task, `{"output":"Should stay unseen"}`)
	if n := f.fx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id=$1 AND role='assistant'`, session); n != 1 {
		t.Fatalf("a silent check-in posted: %d messages", n)
	}
	if p := f.load(t); p.CheckinLastNote.String == "Nothing new" {
		t.Fatal("the silent note landed on the first member's check-in")
	}

	// Losing the lead stops this member's check-in and nobody else's.
	f.fx.Exec(t, `UPDATE project SET checkin_enabled=true,checkin_next_at=now()+interval '1 hour' WHERE id=$1`, f.project)
	due(false)
	f.fx.Exec(t, `UPDATE agent SET owner_id=$2 WHERE id=$1`, lead, f.owner)
	if err := f.evaluate(ctx, f.project, memberID, nil); err != nil {
		t.Fatal(err)
	}
	if r := row(); r.CheckinEnabled || r.CheckinPausedReason.String != "permission_revoked" {
		t.Fatalf("after losing the lead: %+v", r)
	}
	if !f.load(t).CheckinEnabled {
		t.Fatal("one member losing access paused the other's check-in")
	}
}

type silentCheckinQuery struct {
	db.DBTX
	sql string
}

func (d *silentCheckinQuery) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	d.sql = sql
	return d.DBTX.QueryRow(ctx, sql, args...)
}

// Every finished check-in looks its session up on project. The index for that
// starts with workspace_id, so the session alone reads all projects on the
// server.
func TestSilentCheckinReadsOnlyItsWorkspacesProjects(t *testing.T) {
	pool := sharedTestPool(t)
	query := &silentCheckinQuery{DBTX: pool}
	if _, err := db.New(query).ShouldSilenceProjectCheckin(t.Context(), db.ShouldSilenceProjectCheckinParams{
		ChatSessionID: dbid.NewV7(), TaskID: dbid.NewV7(), InputTaskID: dbid.NewV7(),
	}); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	// The test database has few projects. Pricing sequential scans out shows
	// whether an index can serve the lookup at all.
	if _, err := tx.Exec(t.Context(), `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	// The simple protocol leaves the placeholders unbound, as GENERIC_PLAN expects.
	results, err := tx.Conn().PgConn().Exec(t.Context(), "EXPLAIN (GENERIC_PLAN, COSTS OFF) "+query.sql).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var plan strings.Builder
	for _, row := range results[0].Rows {
		plan.Write(row[0])
		plan.WriteByte('\n')
	}
	if !regexp.MustCompile(`Index Cond: \(+workspace_id = `).MatchString(plan.String()) {
		t.Fatalf("projects are read across workspaces:\n%s", plan.String())
	}
}
