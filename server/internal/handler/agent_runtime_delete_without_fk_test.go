package handler

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The relationships an agent, runtime, run or legacy lark installation delete
// used to leave to foreign keys (MUL-11575): 7 into agent, 3 into
// agent_runtime, 5 into lark_installation, and the 6 into agent_task_queue
// shared with the issue delete tests (taskForeignRefs). Migrations 993-1007 and
// 1019-1026 dropped them (MUL-11577). These tests check that they are gone
// from the shared database, so no cascade can do the work the delete paths
// must do themselves.
var (
	agentSkillAgentRef  = testutil.Reference{Table: "agent_skill", Column: "agent_id", Parent: "agent"}
	chatSessionAgentRef = testutil.Reference{Table: "chat_session", Column: "agent_id", Parent: "agent"}
	squadLeaderRef      = testutil.Reference{Table: "squad", Column: "leader_id", Parent: "agent"}
	agentForeignRefs    = []testutil.Reference{
		agentSkillAgentRef,
		{Table: "agent_task_queue", Column: "agent_id", Parent: "agent"},
		chatSessionAgentRef,
		{Table: "daemon_connection", Column: "agent_id", Parent: "agent"},
		{Table: "lark_installation", Column: "agent_id", Parent: "agent"},
		squadLeaderRef,
		{Table: "task_token", Column: "agent_id", Parent: "agent"},
	}
	runtimeForeignRefs = []testutil.Reference{
		{Table: "agent", Column: "runtime_id", Parent: "agent_runtime"},
		{Table: "agent_task_queue", Column: "runtime_id", Parent: "agent_runtime"},
		{Table: "chat_session", Column: "runtime_id", Parent: "agent_runtime"},
	}
	larkInstallationForeignRefs = []testutil.Reference{
		{Table: "lark_binding_token", Column: "installation_id", Parent: "lark_installation"},
		{Table: "lark_chat_session_binding", Column: "installation_id", Parent: "lark_installation"},
		{Table: "lark_inbound_audit", Column: "installation_id", Parent: "lark_installation"},
		{Table: "lark_inbound_message_dedup", Column: "installation_id", Parent: "lark_installation"},
		{Table: "lark_user_binding", Column: "installation_id", Parent: "lark_installation"},
	}
)

// newNoFKAgentEnv is a handler and a workspace of the test's own on the shared
// database, which no longer has the 21 foreign keys.
func newNoFKAgentEnv(t *testing.T) *fkFreeEnv {
	t.Helper()
	if testPool == nil {
		t.Skip("database not available")
	}
	refs := slices.Concat(agentForeignRefs, runtimeForeignRefs, taskForeignRefs, larkInstallationForeignRefs)
	if len(refs) != 21 {
		t.Fatalf("%d references, want the 21 of MUL-11575", len(refs))
	}
	requireNoForeignKeys(t, refs...)
	pool := testPool
	seed := testutil.New(pool, "", "")
	e := &fkFreeEnv{pool: pool}
	suffix := uuid.NewString()
	e.userID = seed.User(t, "No FK Agent Owner", "nofk-agent-owner-"+suffix+"@multica.test")
	e.wsID = seed.Workspace(t, "No FK Agents", "nofk-agents-"+suffix)
	e.fx = testutil.New(pool, e.wsID, e.userID)
	e.fx.Member(t, e.wsID, e.userID, "owner")

	e.h = New(db.New(pool), pool, testHandler.Hub, events.New(), service.NewEmailService(), nil, nil, analytics.NoopClient{}, Config{})
	member, err := e.h.Queries.GetMemberByUserAndWorkspace(t.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID: parseUUID(e.userID), WorkspaceID: parseUUID(e.wsID),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.member = member
	return e
}

// systemAgentRows is a Builder carrier with a row in every table that names it
// or one of its runs.
type systemAgentRows struct {
	agent, session string
	tasks          []string
}

func seedSystemAgent(t *testing.T, fx *testutil.Fixture, runtimeID, name string) systemAgentRows {
	t.Helper()
	a := systemAgentRows{agent: fx.Agent(t, name, runtimeID, testutil.Cols{
		"kind": "system", "system_key": "agent_builder:" + uuid.NewString(),
	})}
	a.session = fx.ChatSession(t, a.agent, testutil.Cols{"runtime_id": runtimeID})
	skill := fx.Insert(t, "skill", testutil.Cols{"workspace_id": fx.WorkspaceID, "name": "skill " + uuid.NewString()})
	fx.InsertNoID(t, "agent_skill", testutil.Cols{"agent_id": a.agent, "skill_id": skill}, "agent_id = $1", a.agent)
	fx.Insert(t, "daemon_connection", testutil.Cols{"agent_id": a.agent, "daemon_id": "daemon-" + uuid.NewString()})
	// One run in the conversation and one outside it, which only the agent's
	// own cleanup reaches.
	for i, cols := range []testutil.Cols{{"chat_session_id": a.session}, {}} {
		cols["runtime_id"], cols["status"], cols["completed_at"] = runtimeID, "completed", testutil.Raw("now()")
		task := fx.Task(t, a.agent, cols)
		a.tasks = append(a.tasks, task)
		fx.Insert(t, "task_message", testutil.Cols{"task_id": task, "seq": i, "type": "text"})
		fx.Insert(t, "task_usage", testutil.Cols{"task_id": task, "model": "m"})
		fx.Insert(t, "task_token", taskTokenCols(fx, task, a.agent))
		fx.Insert(t, "lark_outbound_card_message", testutil.Cols{
			"chat_session_id": a.session, "task_id": task, "lark_chat_id": "oc_" + task, "lark_card_message_id": "om_" + task,
		})
	}
	return a
}

func taskTokenCols(fx *testutil.Fixture, task, agent string) testutil.Cols {
	return testutil.Cols{
		"token_hash": "nofk-" + uuid.NewString(), "task_id": task, "agent_id": agent, "workspace_id": fx.WorkspaceID,
		"user_id": fx.UserID, "expires_at": testutil.Raw("now() + interval '1 hour'"),
	}
}

// survivorRows are another agent's rows that point into a system agent and
// its runs. The run and the autopilot run outlive them, detached the way the
// keys' ON DELETE SET NULL did; the token, issued to the system agent, goes.
type survivorRows struct{ task, run, token string }

func seedSurvivors(t *testing.T, fx *testutil.Fixture, agent, runtimeID string, carrier systemAgentRows) survivorRows {
	t.Helper()
	var s survivorRows
	s.task = fx.Task(t, agent, testutil.Cols{
		"runtime_id": runtimeID, "status": "completed", "completed_at": testutil.Raw("now()"), "parent_task_id": carrier.tasks[1],
	})
	autopilot := fx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": fx.WorkspaceID, "title": "survivor", "assignee_id": agent,
		"created_by_type": "member", "created_by_id": fx.UserID,
	})
	s.run = fx.Insert(t, "autopilot_run", testutil.Cols{
		"autopilot_id": autopilot, "source": "manual", "status": "completed", "task_id": carrier.tasks[1],
	})
	s.token = fx.Insert(t, "task_token", taskTokenCols(fx, s.task, carrier.agent))
	return s
}

func requireSurvivorsDetached(t *testing.T, fx *testutil.Fixture, s survivorRows) {
	t.Helper()
	if n := fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = $1 AND parent_task_id IS NULL`, s.task); n != 1 {
		t.Error("another agent's run should stay, detached from the deleted parent run")
	}
	if n := fx.Count(t, `SELECT count(*) FROM autopilot_run WHERE id = $1 AND task_id IS NULL`, s.run); n != 1 {
		t.Error("the autopilot run should stay as history, detached from the deleted run")
	}
	if n := fx.Count(t, `SELECT count(*) FROM task_token WHERE id = $1`, s.token); n != 0 {
		t.Error("a token issued to the deleted agent should go with it")
	}
}

// requireSystemAgentGone checks that the agent, its runs and every row that
// named either are gone.
func requireSystemAgentGone(t *testing.T, fx *testutil.Fixture, a systemAgentRows) {
	t.Helper()
	if n := fx.Count(t, `SELECT count(*) FROM agent WHERE id = $1`, a.agent); n != 0 {
		t.Fatal("the system agent survived its delete")
	}
	if n := fx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = ANY($1::uuid[])`, a.tasks); n != 0 {
		t.Errorf("%d of the agent's runs survived it", n)
	}
	for _, ref := range agentForeignRefs {
		if n := fx.References(t, ref, a.agent); n != 0 {
			t.Errorf("%d rows of %s name the deleted agent", n, ref)
		}
	}
	for _, ref := range taskForeignRefs {
		if n := fx.References(t, ref, a.tasks...); n != 0 {
			t.Errorf("%d rows of %s name a deleted run", n, ref)
		}
	}
}

// referenceCounts snapshots a system agent's rows, to show that a delete of
// something else left them alone.
func referenceCounts(t *testing.T, fx *testutil.Fixture, a systemAgentRows) map[string]int {
	t.Helper()
	counts := map[string]int{"agent": fx.Count(t, `SELECT count(*) FROM agent WHERE id = $1`, a.agent)}
	for _, ref := range agentForeignRefs {
		counts[ref.String()] = fx.References(t, ref, a.agent)
	}
	for _, ref := range taskForeignRefs {
		counts[ref.String()] = fx.References(t, ref, a.tasks...)
	}
	return counts
}

func requireUnchanged(t *testing.T, fx *testutil.Fixture, a systemAgentRows, before map[string]int) {
	t.Helper()
	if after := referenceCounts(t, fx, a); !maps.Equal(after, before) {
		t.Errorf("rows of an agent that was not deleted changed: %v, want %v", after, before)
	}
}

func requireRuntimeGone(t *testing.T, fx *testutil.Fixture, runtimeID string) {
	t.Helper()
	if n := fx.Count(t, `SELECT count(*) FROM agent_runtime WHERE id = $1`, runtimeID); n != 0 {
		t.Fatal("the runtime survived its delete")
	}
	for _, ref := range runtimeForeignRefs {
		if n := fx.References(t, ref, runtimeID); n != 0 {
			t.Errorf("%d rows of %s name the deleted runtime", n, ref)
		}
	}
}

func (e *fkFreeEnv) deleteChatSession(t *testing.T, sessionID string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	e.h.DeleteChatSession(w, e.request(http.MethodDelete, "/api/chat/sessions/"+sessionID, "sessionId", sessionID))
	return w
}

func (e *fkFreeEnv) deleteRuntime(t *testing.T, runtimeID string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	e.h.DeleteAgentRuntime(w, e.request(http.MethodDelete, "/api/runtimes/"+runtimeID, "runtimeId", runtimeID))
	return w
}

// TestAgentRuntimeDeletesWithoutForeignKeys runs every path that deletes an
// agent, a runtime, a run or a legacy lark installation on a database without
// the foreign keys that used to clean up after them, and the writes that used
// to lean on those keys against those deletes. Its cases share one
// workspace.
func TestAgentRuntimeDeletesWithoutForeignKeys(t *testing.T) {
	e := newNoFKAgentEnv(t)
	t.Run("builder chat delete", func(t *testing.T) { testBuilderChatDeleteCleansUp(t, e) })
	t.Run("runtime delete", func(t *testing.T) { testRuntimeDeleteCleansUp(t, e) })
	t.Run("runtime profile delete", func(t *testing.T) { testRuntimeProfileDeleteCleansUp(t, e) })
	t.Run("workspace delete", func(t *testing.T) { testWorkspaceDeleteCleansUpAgents(t, e) })
	t.Run("squad leader is not deleted", func(t *testing.T) { testSquadLeaderRefusesDelete(t, e) })
	t.Run("referenced runtime is not deleted", func(t *testing.T) { testReferencedRuntimeRefusesDelete(t, e) })

	runtime := e.fx.Runtime(t, "Race runtime")
	carrier := func(t *testing.T) (string, ownerDelete) {
		a := seedSystemAgent(t, e.fx, runtime, "Raced carrier")
		return a.agent, func(ctx context.Context, q *db.Queries) error {
			session, err := q.GetChatSession(ctx, parseUUID(a.session))
			if err != nil {
				return err
			}
			_, err = service.DeleteChatSessionRows(ctx, q, session)
			return err
		}
	}
	run := func(t *testing.T) (string, ownerDelete) {
		agent := e.fx.Agent(t, "Raced run owner", runtime)
		task := e.fx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "status": "failed", "completed_at": testutil.Raw("now()")})
		return task, func(ctx context.Context, q *db.Queries) error {
			return service.DeleteOwnerTasks(ctx, q, service.AgentTasks, parseUUID(agent))
		}
	}
	agentWriters, taskWriters := agentChildWriters(e), taskChildWriters(e)
	t.Run("agent child write waits for delete", func(t *testing.T) { testChildWriteWaitsForDelete(t, e, agentWriters, carrier) })
	t.Run("delete waits for agent child write", func(t *testing.T) { testDeleteWaitsForChildWrite(t, e, agentWriters, carrier) })
	t.Run("run child write waits for delete", func(t *testing.T) { testChildWriteWaitsForDelete(t, e, taskWriters, run) })
	t.Run("delete waits for run child write", func(t *testing.T) { testDeleteWaitsForChildWrite(t, e, taskWriters, run) })
}

// testBuilderChatDeleteCleansUp: deleting a Builder conversation deletes its
// carrier agent with everything keyed by it and by its runs, detaches what
// another agent keeps, and leaves another carrier alone.
func testBuilderChatDeleteCleansUp(t *testing.T, e *fkFreeEnv) {
	fx := e.fx
	runtime := fx.Runtime(t, "Builder runtime")
	bystander := fx.Agent(t, "Bystander", runtime)
	carrier := seedSystemAgent(t, fx, runtime, "Builder carrier")
	other := seedSystemAgent(t, fx, runtime, "Other carrier")
	survivors := seedSurvivors(t, fx, bystander, runtime, carrier)
	before := referenceCounts(t, fx, other)

	if w := e.deleteChatSession(t, carrier.session); w.Code != http.StatusNoContent {
		t.Fatalf("DeleteChatSession: %d %s", w.Code, w.Body.String())
	}
	requireSystemAgentGone(t, fx, carrier)
	requireSurvivorsDetached(t, fx, survivors)
	requireUnchanged(t, fx, other, before)
}

// testRuntimeDeleteCleansUp: deleting a runtime deletes its system agents with
// everything keyed by them, and unbinds what a user keeps: the agent, its runs
// and its conversations.
func testRuntimeDeleteCleansUp(t *testing.T, e *fkFreeEnv) {
	fx := e.fx
	runtime := fx.Runtime(t, "Retired runtime")
	elsewhere := fx.Runtime(t, "Surviving runtime")
	archived := fx.Agent(t, "Archived on the retired runtime", runtime, testutil.Cols{"archived_at": testutil.Raw("now()")})
	history := fx.Task(t, archived, testutil.Cols{"runtime_id": runtime, "status": "completed", "completed_at": testutil.Raw("now()")})
	chat := fx.ChatSession(t, archived, testutil.Cols{"runtime_id": runtime})
	carrier := seedSystemAgent(t, fx, runtime, "Retired runtime carrier")
	bystander := fx.Agent(t, "Bystander elsewhere", elsewhere)
	survivors := seedSurvivors(t, fx, bystander, elsewhere, carrier)
	other := seedSystemAgent(t, fx, elsewhere, "Carrier elsewhere")
	before := referenceCounts(t, fx, other)

	if w := e.deleteRuntime(t, runtime); w.Code != http.StatusOK {
		t.Fatalf("DeleteAgentRuntime: %d %s", w.Code, w.Body.String())
	}
	requireRuntimeGone(t, fx, runtime)
	requireSystemAgentGone(t, fx, carrier)
	requireSurvivorsDetached(t, fx, survivors)
	requireUnchanged(t, fx, other, before)
	for table, id := range map[string]string{"agent": archived, "agent_task_queue": history, "chat_session": chat} {
		if n := fx.Count(t, `SELECT count(*) FROM `+table+` WHERE id = $1 AND runtime_id IS NULL`, id); n != 1 {
			t.Errorf("the user's %s row should stay, unbound from the deleted runtime", table)
		}
	}
}

// testRuntimeProfileDeleteCleansUp: a profile delete removes its runtimes in
// one statement, after the same teardown and checks as a runtime delete.
func testRuntimeProfileDeleteCleansUp(t *testing.T, e *fkFreeEnv) {
	fx := e.fx
	profile := fx.Insert(t, "runtime_profile", testutil.Cols{
		"workspace_id": e.wsID, "display_name": "Retired profile", "protocol_family": "codex",
		"command_name": "codex", "created_by": e.userID,
	})
	runtime := fx.Runtime(t, "Profile runtime", testutil.Cols{"profile_id": profile})
	archived := fx.Agent(t, "Archived on the profile", runtime, testutil.Cols{"archived_at": testutil.Raw("now()")})
	chat := fx.ChatSession(t, archived, testutil.Cols{"runtime_id": runtime})
	carrier := seedSystemAgent(t, fx, runtime, "Profile carrier")

	w := httptest.NewRecorder()
	e.h.DeleteRuntimeProfile(w, e.request(http.MethodDelete,
		"/api/workspaces/"+e.wsID+"/runtime-profiles/"+profile, "id", e.wsID, "profileId", profile))
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteRuntimeProfile: %d %s", w.Code, w.Body.String())
	}
	requireRuntimeGone(t, fx, runtime)
	requireSystemAgentGone(t, fx, carrier)
	if n := fx.Count(t, `SELECT count(*) FROM chat_session WHERE id = $1 AND runtime_id IS NULL`, chat); n != 1 {
		t.Error("the user's conversation should stay, unbound from the deleted runtime")
	}
}

// testWorkspaceDeleteCleansUpAgents: workspace teardown is the one path that
// deletes user agents, runtimes and lark installations; nothing that named
// them is left.
func testWorkspaceDeleteCleansUpAgents(t *testing.T, e *fkFreeEnv) {
	ws := e.fx.Workspace(t, "Deleted with its agents", "nofk-agents-deleted-"+uuid.NewString())
	fx := testutil.New(e.pool, ws, e.userID)
	fx.Member(t, ws, e.userID, "owner")
	runtime := fx.Runtime(t, "Workspace runtime")
	agent := fx.Agent(t, "Workspace agent", runtime)
	carrier := seedSystemAgent(t, fx, runtime, "Workspace carrier")
	seedSurvivors(t, fx, agent, runtime, carrier)
	fx.Squad(t, "Workspace squad", agent)
	skill := fx.Insert(t, "skill", testutil.Cols{"workspace_id": ws, "name": "workspace skill"})
	fx.InsertNoID(t, "agent_skill", testutil.Cols{"agent_id": agent, "skill_id": skill}, "agent_id = $1", agent)
	chat := fx.ChatSession(t, agent, testutil.Cols{"runtime_id": runtime})
	installation := fx.Insert(t, "lark_installation", testutil.Cols{
		"workspace_id": ws, "agent_id": agent, "app_id": "cli_" + uuid.NewString(),
		"app_secret_encrypted": []byte("secret"), "bot_open_id": "ou_bot", "installer_user_id": e.userID,
	})
	tokenHash := "nofk-" + uuid.NewString()
	fx.InsertNoID(t, "lark_binding_token", testutil.Cols{
		"workspace_id": ws, "token_hash": tokenHash, "installation_id": installation,
		"lark_open_id": "ou_user", "expires_at": testutil.Raw("now() + interval '10 minutes'"),
	}, "token_hash = $1", tokenHash)
	fx.Insert(t, "lark_chat_session_binding", testutil.Cols{
		"chat_session_id": chat, "installation_id": installation, "lark_chat_id": "oc_chat", "lark_chat_type": "p2p",
	})
	fx.Insert(t, "lark_inbound_audit", testutil.Cols{
		"installation_id": installation, "event_type": "im.message.receive_v1", "drop_reason": "test",
	})
	fx.InsertNoID(t, "lark_inbound_message_dedup", testutil.Cols{
		"installation_id": installation, "message_id": "om_" + uuid.NewString(),
	}, "installation_id = $1", installation)
	fx.Insert(t, "lark_user_binding", testutil.Cols{
		"workspace_id": ws, "multica_user_id": e.userID, "installation_id": installation, "lark_open_id": "ou_user",
	})

	ids := func(sql string) []string {
		rows, err := e.pool.Query(t.Context(), sql, ws)
		if err != nil {
			t.Fatal(err)
		}
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	agents := ids(`SELECT id::text FROM agent WHERE workspace_id = $1`)
	tasks := ids(`SELECT t.id::text FROM agent_task_queue t JOIN agent a ON a.id = t.agent_id WHERE a.workspace_id = $1`)

	if err := e.h.deleteWorkspaceData(t.Context(), parseUUID(ws), e.userID, securityaudit.Event{}); err != nil {
		t.Fatalf("delete workspace: %v", err)
	}
	for _, check := range []struct {
		refs []testutil.Reference
		ids  []string
	}{
		{agentForeignRefs, agents},
		{runtimeForeignRefs, []string{runtime}},
		{taskForeignRefs, tasks},
		{larkInstallationForeignRefs, []string{installation}},
	} {
		for _, ref := range check.refs {
			if n := fx.References(t, ref, check.ids...); n != 0 {
				t.Errorf("%d rows of %s name a row of the deleted workspace", n, ref)
			}
		}
	}
}

// testSquadLeaderRefusesDelete: squad.leader_id was ON DELETE RESTRICT, so an
// agent that leads a squad is still not deleted, by any path, and nothing of
// it is.
func testSquadLeaderRefusesDelete(t *testing.T, e *fkFreeEnv) {
	fx := e.fx
	runtime := fx.Runtime(t, "Runtime of a leading carrier")
	carrier := seedSystemAgent(t, fx, runtime, "Leading carrier")
	squad := fx.Squad(t, "Led by a carrier", carrier.agent)
	before := referenceCounts(t, fx, carrier)

	session, err := e.h.Queries.GetChatSession(t.Context(), parseUUID(carrier.session))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := e.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.DeleteChatSessionRows(t.Context(), e.h.Queries.WithTx(tx), session)
	tx.Rollback(t.Context())
	if !errors.Is(err, service.ErrAgentLeadsSquad) {
		t.Fatalf("delete a squad leader's conversation: %v, want %v", err, service.ErrAgentLeadsSquad)
	}
	if w := e.deleteChatSession(t, carrier.session); w.Code != http.StatusInternalServerError {
		t.Errorf("DeleteChatSession: %d %s, want 500", w.Code, w.Body.String())
	}
	if w := e.deleteRuntime(t, runtime); w.Code != http.StatusInternalServerError {
		t.Errorf("DeleteAgentRuntime: %d %s, want 500", w.Code, w.Body.String())
	}

	requireUnchanged(t, fx, carrier, before)
	if n := fx.Count(t, `SELECT count(*) FROM squad WHERE id = $1 AND leader_id = $2`, squad, carrier.agent); n != 1 {
		t.Error("the squad should keep its leader")
	}
	if n := fx.Count(t, `SELECT count(*) FROM agent_runtime WHERE id = $1`, runtime); n != 1 {
		t.Error("the leader's runtime should not be deleted")
	}
}

// testReferencedRuntimeRefusesDelete: agent.runtime_id was ON DELETE RESTRICT,
// and no path may let agent_task_queue.runtime_id's cascade delete history,
// so a runtime an agent or a run still names is not deleted.
func testReferencedRuntimeRefusesDelete(t *testing.T, e *fkFreeEnv) {
	ctx := t.Context()
	fx := e.fx
	bound := fx.Runtime(t, "Runtime an agent is bound to")
	fx.Agent(t, "Bound agent", bound)
	named := fx.Runtime(t, "Runtime a run names")
	fx.Task(t, fx.Agent(t, "Unbound agent", ""), testutil.Cols{"runtime_id": named, "status": "completed"})
	for name, runtime := range map[string]string{"bound agent": bound, "run": named} {
		tx, err := e.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		qtx := e.h.Queries.WithTx(tx)
		if _, err := qtx.LockAgentRuntime(ctx, parseUUID(runtime)); err != nil {
			tx.Rollback(ctx)
			t.Fatal(err)
		}
		err = service.DeleteAgentRuntime(ctx, qtx, parseUUID(runtime))
		tx.Rollback(ctx)
		if !errors.Is(err, service.ErrRuntimeStillReferenced) {
			t.Errorf("delete a runtime a %s names: %v, want %v", name, err, service.ErrRuntimeStillReferenced)
		}
	}
}

// ownerDelete deletes a parent in the caller's transaction.
type ownerDelete func(ctx context.Context, q *db.Queries) error

// ownerChildWriter is one write that used to lean on a foreign key to an agent
// or a run: the key's FOR KEY SHARE lock made it wait for a delete of the
// parent and then fail. setup runs on the test goroutine and returns the
// write; a write that finds its parent gone reports pgx.ErrNoRows or writes
// nothing. refused is what a delete that waited for the write returns.
type ownerChildWriter struct {
	name    string
	ref     testutil.Reference
	setup   func(t *testing.T, parent string) func(ctx context.Context, q *db.Queries) error
	refused error
}

func agentChildWriters(e *fkFreeEnv) []ownerChildWriter {
	ws, user := parseUUID(e.wsID), parseUUID(e.userID)
	return []ownerChildWriter{
		{name: "skill", ref: agentSkillAgentRef, setup: func(t *testing.T, agent string) func(context.Context, *db.Queries) error {
			skill := parseUUID(e.fx.Insert(t, "skill", testutil.Cols{"workspace_id": e.wsID, "name": "race " + uuid.NewString()}))
			return func(ctx context.Context, q *db.Queries) error {
				return q.AddAgentSkill(ctx, db.AddAgentSkillParams{AgentID: parseUUID(agent), SkillID: skill})
			}
		}},
		{name: "chat session", ref: chatSessionAgentRef, setup: func(t *testing.T, agent string) func(context.Context, *db.Queries) error {
			return func(ctx context.Context, q *db.Queries) error {
				_, err := q.CreateChatSession(ctx, db.CreateChatSessionParams{
					ID: parseUUID(uuid.NewString()), WorkspaceID: ws, AgentID: parseUUID(agent), CreatorID: user, Title: "race",
				})
				return err
			}
		}},
		{name: "squad", ref: squadLeaderRef, refused: service.ErrAgentLeadsSquad, setup: func(t *testing.T, agent string) func(context.Context, *db.Queries) error {
			return func(ctx context.Context, q *db.Queries) error {
				_, err := q.CreateSquad(ctx, db.CreateSquadParams{
					WorkspaceID: ws, Name: "race " + uuid.NewString(), LeaderID: parseUUID(agent), CreatorID: user,
				})
				return err
			}
		}},
	}
}

func taskChildWriters(e *fkFreeEnv) []ownerChildWriter {
	usageRef := testutil.Reference{Table: "task_usage", Column: "task_id", Parent: "agent_task_queue"}
	runRef := testutil.Reference{Table: "autopilot_run", Column: "task_id", Parent: "agent_task_queue"}
	autopilotRun := func(t *testing.T) pgtype.UUID {
		autopilot := e.fx.Insert(t, "autopilot", testutil.Cols{
			"workspace_id": e.wsID, "title": "race", "assignee_id": e.fx.Agent(t, "Autopilot agent", ""),
			"created_by_type": "member", "created_by_id": e.userID,
		})
		return parseUUID(e.fx.Insert(t, "autopilot_run", testutil.Cols{
			"autopilot_id": autopilot, "source": "manual", "status": "issue_created",
		}))
	}
	return []ownerChildWriter{
		{name: "usage", ref: usageRef, setup: func(t *testing.T, task string) func(context.Context, *db.Queries) error {
			return func(ctx context.Context, q *db.Queries) error {
				_, err := q.UpsertTaskUsage(ctx, db.UpsertTaskUsageParams{TaskID: parseUUID(task), Provider: "p", Model: "m", InputTokens: 1})
				return err
			}
		}},
		{name: "quota refusal usage", ref: usageRef, setup: func(t *testing.T, task string) func(context.Context, *db.Queries) error {
			return func(ctx context.Context, q *db.Queries) error {
				_, err := q.InsertTaskQuotaRefusalUsage(ctx, db.InsertTaskQuotaRefusalUsageParams{TaskID: parseUUID(task), Provider: "p", Model: "m"})
				return err
			}
		}},
		{name: "autopilot dispatch link", ref: runRef, setup: func(t *testing.T, task string) func(context.Context, *db.Queries) error {
			run := autopilotRun(t)
			return func(ctx context.Context, q *db.Queries) error {
				_, err := q.SetAutopilotRunDispatchTask(ctx, db.SetAutopilotRunDispatchTaskParams{ID: run, TaskID: parseUUID(task)})
				return err
			}
		}},
		{name: "autopilot run start", ref: runRef, setup: func(t *testing.T, task string) func(context.Context, *db.Queries) error {
			run := autopilotRun(t)
			return func(ctx context.Context, q *db.Queries) error {
				_, err := q.UpdateAutopilotRunRunning(ctx, db.UpdateAutopilotRunRunningParams{ID: run, TaskID: parseUUID(task)})
				return err
			}
		}},
		{name: "autopilot run settle", ref: runRef, setup: func(t *testing.T, task string) func(context.Context, *db.Queries) error {
			// The run lost its link to the task, as when the server stopped
			// between creating the task and UpdateAutopilotRunRunning.
			run := autopilotRun(t)
			e.fx.Exec(t, `UPDATE agent_task_queue SET autopilot_run_id = $2, status = 'completed', completed_at = now() WHERE id = $1`, task, run)
			return func(ctx context.Context, q *db.Queries) error {
				_, err := q.SettleAutopilotRunFromTask(ctx, db.SettleAutopilotRunFromTaskParams{RunID: run, TaskID: parseUUID(task)})
				return err
			}
		}},
		{name: "retry", ref: taskForeignRefs[0], setup: func(t *testing.T, task string) func(context.Context, *db.Queries) error {
			return func(ctx context.Context, q *db.Queries) error {
				_, err := q.CreateRetryTask(ctx, db.CreateRetryTaskParams{ID: parseUUID(task)})
				return err
			}
		}},
	}
}

// testChildWriteWaitsForDelete: a write that arrives while its parent is being
// deleted waits for the delete, then writes nothing, instead of leaving a row
// that names the deleted parent.
func testChildWriteWaitsForDelete(t *testing.T, e *fkFreeEnv, writers []ownerChildWriter, newParent func(*testing.T) (string, ownerDelete)) {
	for _, writer := range writers {
		t.Run(writer.name, func(t *testing.T) {
			ctx := t.Context()
			parent, del := newParent(t)
			write := writer.setup(t, parent)

			tx, err := e.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			if err := del(ctx, e.h.Queries.WithTx(tx)); err != nil {
				t.Fatal(err)
			}

			var wg sync.WaitGroup
			var writeErr error
			writerPID := make(chan int32, 1)
			wg.Add(1)
			go func() {
				defer wg.Done()
				conn, err := e.pool.Acquire(ctx)
				if err != nil {
					writeErr = err
					close(writerPID)
					return
				}
				defer conn.Release()
				var pid int32
				if err := conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
					writeErr = err
					close(writerPID)
					return
				}
				writerPID <- pid
				writeErr = write(ctx, db.New(conn))
			}()
			pid, ok := <-writerPID
			if !ok {
				wg.Wait()
				t.Fatalf("writer could not start: %v", writeErr)
			}
			waitForBlockedWriter(t, ctx, pid)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			wg.Wait()

			if writeErr != nil && !errors.Is(writeErr, pgx.ErrNoRows) {
				t.Fatalf("write after the parent was deleted: %v, want nothing written and no error", writeErr)
			}
			if n := e.fx.References(t, writer.ref, parent); n != 0 {
				t.Errorf("%d rows of %s name the deleted parent", n, writer.ref)
			}
		})
	}
}

// testDeleteWaitsForChildWrite: a write that locked the parent first holds
// the delete until it commits; the delete then sees the new row and cleans it
// up, or, where the key was RESTRICT, refuses.
func testDeleteWaitsForChildWrite(t *testing.T, e *fkFreeEnv, writers []ownerChildWriter, newParent func(*testing.T) (string, ownerDelete)) {
	for _, writer := range writers {
		t.Run(writer.name, func(t *testing.T) {
			ctx := t.Context()
			parent, del := newParent(t)
			write := writer.setup(t, parent)
			before := e.fx.References(t, writer.ref, parent)

			tx, err := e.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			var writerPID int32
			if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&writerPID); err != nil {
				t.Fatal(err)
			}
			if err := write(ctx, e.h.Queries.WithTx(tx)); err != nil {
				t.Fatalf("write: %v", err)
			}
			var written int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{writer.ref.Table}.Sanitize()+
				` WHERE `+pgx.Identifier{writer.ref.Column}.Sanitize()+` = $1`, parent).Scan(&written); err != nil {
				t.Fatal(err)
			}
			if written <= before {
				t.Fatal("the write wrote nothing while its parent was there")
			}

			var wg sync.WaitGroup
			var deleteErr error
			wg.Add(1)
			go func() {
				defer wg.Done()
				dtx, err := e.pool.Begin(ctx)
				if err != nil {
					deleteErr = err
					return
				}
				defer dtx.Rollback(ctx)
				if deleteErr = del(ctx, e.h.Queries.WithTx(dtx)); deleteErr == nil {
					deleteErr = dtx.Commit(ctx)
				}
			}()
			waitForBackendBlockedBy(t, ctx, writerPID)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			wg.Wait()

			if writer.refused != nil {
				if !errors.Is(deleteErr, writer.refused) {
					t.Fatalf("delete after the write: %v, want %v", deleteErr, writer.refused)
				}
				return
			}
			if deleteErr != nil {
				t.Fatalf("delete after the write: %v", deleteErr)
			}
			if n := e.fx.References(t, writer.ref, parent); n != 0 {
				t.Errorf("%d rows of %s name the deleted parent", n, writer.ref)
			}
		})
	}
}
