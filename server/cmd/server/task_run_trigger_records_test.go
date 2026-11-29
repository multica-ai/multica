package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/auth"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

// mintRunToken issues a task token for a running task of agentID on
// runtimeID, triggered by originator and authenticating as runtimeOwner.
func mintRunToken(t *testing.T, db *dbfx.Fixture, runtimeOwner, runtimeID, agentID, originator string) string {
	t.Helper()
	task := db.Task(t, agentID, dbfx.Cols{
		"runtime_id": runtimeID, "status": "running",
		"originator_user_id": originator, "accountable_user_id": originator,
	})
	token := "mat_" + uuid.NewString()
	db.InsertNoID(t, "task_token", dbfx.Cols{
		"token_hash": auth.HashToken(token), "task_id": task, "agent_id": agentID,
		"workspace_id": db.WorkspaceID, "user_id": runtimeOwner,
		"expires_at": dbfx.Raw("now() + interval '1 hour'"),
	}, "token_hash = $1", auth.HashToken(token))
	return token
}

func createdID(t *testing.T, name string, rec interface{ Bytes() []byte }) string {
	t.Helper()
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("%s: no id in response: %v", name, err)
	}
	return out.ID
}

// A member runs their own agent on a runtime the workspace owner shares, as a
// company does with a runtime its staff share. The person's own records (pins,
// saved views, preferences) are kept for the member, not the runtime owner.
// A run of someone else's agent still cannot touch them, and the profile stays
// with runs the person started on their own runtime.
func TestTaskRunKeepsItsTriggersOwnRecords(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db
	ownAgent := mintRunToken(t, db, db.UserID, f.runtimeID, f.agentB, f.memberB)
	othersAgent := mintRunToken(t, db, db.UserID, f.runtimeID, f.agentB, f.adminC)

	rec := f.call(t, ownAgent, http.MethodPost, "/api/pins", map[string]any{"item_type": "issue", "item_id": f.issue})
	f.want(t, "pin by the member's own run", rec, http.StatusCreated)
	if n := db.Count(t, `SELECT count(*) FROM pinned_item WHERE workspace_id = $1 AND user_id = $2`, db.WorkspaceID, f.memberB); n != 1 {
		t.Errorf("the member has %d pins after their run pinned an issue, want 1", n)
	}
	if n := db.Count(t, `SELECT count(*) FROM pinned_item WHERE workspace_id = $1 AND user_id = $2`, db.WorkspaceID, db.UserID); n != 0 {
		t.Error("the member's run pinned an item for the runtime owner")
	}

	rec = f.call(t, ownAgent, http.MethodPost, "/api/issue-views", map[string]any{
		"name": "Member view", "scope_type": "workspace", "query": map[string]any{},
	})
	f.want(t, "saved view created by the member's own run", rec, http.StatusCreated)
	view := createdID(t, "create view", rec.Body)
	var owner string
	db.QueryRow(t, `SELECT owner_id FROM issue_view WHERE id = $1`, view).Scan(&owner)
	if owner != f.memberB {
		t.Errorf("view owner is %s, want the member %s", owner, f.memberB)
	}
	f.want(t, "member's own run opening the member's private view",
		f.call(t, ownAgent, http.MethodGet, "/api/issue-views/"+view, nil), http.StatusOK)
	f.want(t, "run of the owner's agent the member triggered opening the member's private view",
		f.call(t, f.byMember, http.MethodGet, "/api/issue-views/"+view, nil), http.StatusNotFound)
	f.want(t, "member's own run deleting the member's view",
		f.call(t, ownAgent, http.MethodDelete, "/api/issue-views/"+view, nil), http.StatusNoContent)

	for _, route := range []struct {
		method, path string
		body         any
		status       int
	}{
		{http.MethodPut, "/api/issue-view-preferences", map[string]any{"scope_type": "workspace", "prefs": map[string]any{}}, http.StatusOK},
		{http.MethodGet, "/api/notification-preferences", nil, http.StatusOK},
		{http.MethodPost, "/api/chat/pinned-agents", map[string]any{"agent_id": f.agentB}, http.StatusOK},
		{http.MethodPost, "/api/me/whats-new/seen", map[string]any{"version": "1.0.0"}, http.StatusOK},
	} {
		f.want(t, "member's own run: "+route.method+" "+route.path,
			f.call(t, ownAgent, route.method, route.path, route.body), route.status)
	}
	if n := db.Count(t, `SELECT count(*) FROM chat_pinned_agent WHERE workspace_id = $1 AND user_id = $2`, db.WorkspaceID, f.memberB); n != 1 {
		t.Errorf("the member has %d pinned chat agents after their run pinned one, want 1", n)
	}

	// The admin triggered the member's agent: it follows the member's
	// instructions, so it keeps nobody's records.
	f.want(t, "admin-triggered run of the member's agent pinning an item",
		f.call(t, othersAgent, http.MethodPost, "/api/pins", map[string]any{"item_type": "issue", "item_id": f.issue}), http.StatusForbidden)
	if n := db.Count(t, `SELECT count(*) FROM pinned_item WHERE workspace_id = $1 AND user_id = $2`, db.WorkspaceID, f.adminC); n != 0 {
		t.Error("a run of another person's agent pinned an item for its trigger")
	}

	f.want(t, "member's own run on the owner's runtime renaming its runtime owner",
		f.call(t, ownAgent, http.MethodPatch, "/api/me", map[string]any{"name": "Hijacked"}), http.StatusForbidden)
	f.want(t, "member's own run on the owner's runtime creating a workspace",
		f.call(t, ownAgent, http.MethodPost, "/api/workspaces/", map[string]any{"name": "Hijacked", "slug": "hijacked-" + uuid.NewString()}), http.StatusForbidden)
}

// The member's own run on the owner's runtime manages what the member owns and
// records what it creates for the member, while what the runtime owner owns
// stays out of reach.
func TestTaskRunJudgesOwnershipByItsTrigger(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db
	ownAgent := mintRunToken(t, db, db.UserID, f.runtimeID, f.agentB, f.memberB)

	f.want(t, "member's own run editing the member's agent",
		f.call(t, ownAgent, http.MethodPut, "/api/agents/"+f.agentB, map[string]any{"description": "edited by its owner's run"}), http.StatusOK)
	f.want(t, "member's own run editing the owner's private agent",
		f.call(t, ownAgent, http.MethodPut, "/api/agents/"+f.privateAgentA, map[string]any{"description": "Hijacked"}), http.StatusForbidden)

	memberSkill := db.Insert(t, "skill", dbfx.Cols{"workspace_id": db.WorkspaceID, "name": "member-skill-" + uuid.NewString(), "created_by": f.memberB})
	ownerSkill := db.Insert(t, "skill", dbfx.Cols{"workspace_id": db.WorkspaceID, "name": "owner-skill-" + uuid.NewString(), "created_by": db.UserID})
	f.want(t, "member's own run editing the member's skill",
		f.call(t, ownAgent, http.MethodPut, "/api/skills/"+memberSkill, map[string]any{"description": "edited by its creator's run"}), http.StatusOK)
	f.want(t, "member's own run editing the owner's skill",
		f.call(t, ownAgent, http.MethodPut, "/api/skills/"+ownerSkill, map[string]any{"description": "Hijacked"}), http.StatusForbidden)

	rec := f.call(t, ownAgent, http.MethodPost, "/api/skills", map[string]any{"name": "created-by-run-" + uuid.NewString(), "content": "# Skill"})
	f.want(t, "member's own run creating a skill", rec, http.StatusCreated)
	var creator string
	db.QueryRow(t, `SELECT created_by FROM skill WHERE id = $1`, createdID(t, "create skill", rec.Body)).Scan(&creator)
	if creator != f.memberB {
		t.Errorf("skill created by the member's run is credited to %s, want the member %s", creator, f.memberB)
	}

	ownerWorkflow := db.Insert(t, "issue_workflow", dbfx.Cols{
		"workspace_id": db.WorkspaceID, "name": "Owner workflow", "initial_status_key": "todo", "owner_id": db.UserID,
	})
	memberWorkflow := db.Insert(t, "issue_workflow", dbfx.Cols{
		"workspace_id": db.WorkspaceID, "name": "Member workflow", "initial_status_key": "todo", "owner_id": f.memberB,
	})
	f.want(t, "member's own run deleting the owner's workflow",
		f.call(t, ownAgent, http.MethodDelete, "/api/issue-workflows/"+ownerWorkflow, nil), http.StatusForbidden)
	f.want(t, "member's own run deleting the member's workflow",
		f.call(t, ownAgent, http.MethodDelete, "/api/issue-workflows/"+memberWorkflow, nil), http.StatusNoContent)

	// The runtime is still the owner's, and the member's run cannot lend it out.
	f.want(t, "member's own run sharing the owner's runtime",
		f.call(t, ownAgent, http.MethodPatch, "/api/runtimes/"+f.runtimeID, map[string]any{"visibility": "public"}), http.StatusForbidden)

	// The member's chats stay out of a run on a runtime someone else owns.
	session := db.ChatSession(t, f.agentB, dbfx.Cols{"creator_id": f.memberB})
	chatTask := db.Task(t, f.agentB, dbfx.Cols{
		"runtime_id": f.runtimeID, "status": "completed", "chat_session_id": session,
		"originator_user_id": f.memberB, "accountable_user_id": f.memberB,
		"result": dbfx.Raw(`'{"output":"member private chat reply"}'::jsonb`),
	})
	rec = f.call(t, ownAgent, http.MethodGet, "/api/agents/"+f.agentB+"/tasks", nil)
	f.want(t, "member's own run listing the member's agent tasks", rec, http.StatusOK)
	var tasks []struct {
		ID     string `json:"id"`
		Result any    `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tasks); err != nil {
		t.Fatalf("decode agent tasks: %v", err)
	}
	for _, task := range tasks {
		if task.ID == chatTask && task.Result != nil {
			t.Errorf("a run on the owner's runtime sees the member's chat reply: %v", task.Result)
		}
	}
}

// A run recorded for its trigger is still capped at everyone behind it: the
// admin's own agent on a runtime a plain member owns holds the member role.
func TestTaskRunRecordedForItsTriggerKeepsTheRoleCap(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db
	memberRuntime := db.Runtime(t, "Member runtime", dbfx.Cols{"owner_id": f.memberB, "visibility": "public"})
	adminAgent := db.Agent(t, "Admin agent on the member's runtime", memberRuntime, dbfx.Cols{"owner_id": f.adminC})
	adminOwnRun := mintRunToken(t, db, f.memberB, memberRuntime, adminAgent, f.adminC)

	f.want(t, "admin's own run on a member's runtime editing the owner's agent",
		f.call(t, adminOwnRun, http.MethodPut, "/api/agents/"+f.agentA, map[string]any{"description": "Hijacked"}), http.StatusForbidden)
	f.want(t, "admin's own run on a member's runtime editing the admin's agent",
		f.call(t, adminOwnRun, http.MethodPut, "/api/agents/"+adminAgent, map[string]any{"description": "edited by its owner's run"}), http.StatusOK)
	// Control: on the owner's runtime the same kind of run keeps the admin role.
	adminOwnRunOnOwnerRuntime := mintRunToken(t, db, db.UserID, f.runtimeID, f.agentC, f.adminC)
	f.want(t, "admin's own run on the owner's runtime editing the owner's agent",
		f.call(t, adminOwnRunOnOwnerRuntime, http.MethodPut, "/api/agents/"+f.agentA, map[string]any{"description": "edited by an admin's run"}), http.StatusOK)
}
