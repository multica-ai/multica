package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

// A task token authenticates as its runtime owner. These tests put the
// workspace owner's runtime behind runs other people triggered and check that
// each run gets no more than the people behind it could do themselves.
type runAuthorityFixture struct {
	db     *dbfx.Fixture
	router chi.Router

	// The runtime and agentA belong to the workspace owner, db.UserID.
	runtimeID, agentA, privateAgentA string
	// agentB belongs to the plain member, agentC to the admin.
	agentB, agentC                     string
	memberB, adminC, memberBRow, issue string

	byOwner, byAdmin, byMember, byFormerMember string
	// Runs no human triggered: one with the owner's agent, one with the
	// member's agent on the owner's runtime.
	unattendedOwnerAgent, unattendedMemberAgent string
	// A run of the owner's agent fired by a rule the member published: no
	// originator, but the member is accountable for it.
	ruleByMember string
	// A cloud-node credential the workspace owner holds.
	cloudNode string
}

func newRunAuthorityFixture(t *testing.T) *runAuthorityFixture {
	t.Helper()
	db := dbfx.New(testPool, testWorkspaceID, testUserID)
	db.WorkspaceID = db.Workspace(t, "Run authority", "run-authority-"+uuid.NewString())
	db.Member(t, db.WorkspaceID, db.UserID, "owner")
	f := &runAuthorityFixture{db: db}

	f.memberB = db.User(t, "Run authority member", "run-authority-member-"+uuid.NewString()+"@example.test")
	f.memberBRow = db.Member(t, db.WorkspaceID, f.memberB, "member")
	f.adminC = db.User(t, "Run authority admin", "run-authority-admin-"+uuid.NewString()+"@example.test")
	db.Member(t, db.WorkspaceID, f.adminC, "admin")
	formerMember := db.User(t, "Run authority former member", "run-authority-former-"+uuid.NewString()+"@example.test")

	f.runtimeID = db.Runtime(t, "Owner runtime")
	f.agentA = db.Agent(t, "Owner agent", f.runtimeID, dbfx.Cols{"permission_mode": "public_to"})
	f.privateAgentA = db.Agent(t, "Owner private agent", f.runtimeID)
	f.agentB = db.Agent(t, "Member agent", f.runtimeID, dbfx.Cols{"owner_id": f.memberB})
	f.agentC = db.Agent(t, "Admin agent", f.runtimeID, dbfx.Cols{"owner_id": f.adminC})
	f.issue = db.Issue(t, "Run authority issue")

	run := func(agentID, originator string) string {
		cols := dbfx.Cols{"runtime_id": f.runtimeID, "status": "running"}
		if originator != "" {
			cols["originator_user_id"] = originator
			cols["accountable_user_id"] = originator
		}
		return mintInboxTaskToken(t, db, db.Task(t, agentID, cols), agentID)
	}
	f.byOwner = run(f.agentA, db.UserID)
	f.byAdmin = run(f.agentA, f.adminC)
	f.byMember = run(f.agentA, f.memberB)
	f.byFormerMember = run(f.agentA, formerMember)
	f.unattendedOwnerAgent = run(f.agentA, "")
	f.unattendedMemberAgent = run(f.agentB, "")
	f.ruleByMember = mintInboxTaskToken(t, db, db.Task(t, f.agentA, dbfx.Cols{
		"runtime_id": f.runtimeID, "status": "running", "accountable_user_id": f.memberB,
	}), f.agentA)

	f.cloudNode = "mcn_" + uuid.NewString()
	fleet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Token string `json:"token"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || request.Token != f.cloudNode {
			http.Error(w, "unexpected verification request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"valid": true, "owner_id": db.UserID})
	}))
	t.Cleanup(fleet.Close)
	t.Setenv("MULTICA_CLOUD_URL", fleet.URL)

	f.router, _ = NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})
	return f
}

func (f *runAuthorityFixture) call(t *testing.T, token, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Workspace-ID", f.db.WorkspaceID)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

func (f *runAuthorityFixture) want(t *testing.T, name string, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("%s: status %d, want %d: %s", name, rec.Code, status, rec.Body)
	}
}

func (f *runAuthorityFixture) walk(t *testing.T, include func(method, pattern string) bool) []inboxRoute {
	t.Helper()
	var routes []inboxRoute
	err := chi.Walk(f.router, func(method, pattern string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if include(method, pattern) {
			routes = append(routes, inboxRoute{method, pattern})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk router: %v", err)
	}
	if len(routes) == 0 {
		t.Fatal("the walk matched no routes")
	}
	return routes
}

func (f *runAuthorityFixture) path(t *testing.T, pattern string, params map[string]string) string {
	t.Helper()
	return chiRouteParam.ReplaceAllStringFunc(pattern, func(param string) string {
		name := chiRouteParam.FindStringSubmatch(param)[1]
		value, ok := params[name]
		if !ok {
			t.Fatalf("%s declares {%s}; add a fixture value for it", pattern, name)
		}
		return value
	})
}

func (f *runAuthorityFixture) workspaceName(t *testing.T) string {
	t.Helper()
	var name string
	f.db.QueryRow(t, `SELECT name FROM workspace WHERE id = $1`, f.db.WorkspaceID).Scan(&name)
	return name
}

// Group 1: a run's workspace role is the lowest of the runtime owner, the
// agent owner and the triggering human. A run nobody triggered, and a
// cloud-node credential, hold at most the member role.
func TestTaskRunRoleIsCappedAtThePeopleBehindIt(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db

	for i, tc := range []struct {
		name, token string
		status      int
	}{
		{"member-triggered run on the owner's runtime", f.byMember, http.StatusForbidden},
		{"unattended run of a member's agent on the owner's runtime", f.unattendedMemberAgent, http.StatusForbidden},
		{"run triggered by someone no longer in the workspace", f.byFormerMember, http.StatusForbidden},
		{"run of a rule a member published", f.ruleByMember, http.StatusForbidden},
		{"unattended run of the owner's agent", f.unattendedOwnerAgent, http.StatusForbidden},
		{"the owner's cloud-node credential", f.cloudNode, http.StatusForbidden},
		{"admin-triggered run", f.byAdmin, http.StatusCreated},
		{"owner-triggered run", f.byOwner, http.StatusCreated},
	} {
		name := fmt.Sprintf("Run authority status %d", i)
		rec := f.call(t, tc.token, http.MethodPost, "/api/issue-statuses", map[string]any{
			"name": name, "category": "started", "color": "#123456",
		})
		db.Cleanup(t, `DELETE FROM issue_status WHERE workspace_id = $1 AND name = $2`, db.WorkspaceID, name)
		f.want(t, tc.name, rec, tc.status)
		if tc.status == http.StatusForbidden {
			if n := db.Count(t, `SELECT count(*) FROM issue_status WHERE workspace_id = $1 AND name = $2`, db.WorkspaceID, name); n != 0 {
				t.Errorf("%s: a refused call still created the status", tc.name)
			}
		}
	}

	// Handler-level admin checks see the same cap: managing an agent the run
	// does not own needs an admin role behind every person in the run.
	agentC := "/api/agents/" + f.agentC
	f.want(t, "member-triggered run editing the admin's agent",
		f.call(t, f.byMember, http.MethodPut, agentC, map[string]any{"description": "edited"}), http.StatusForbidden)
	f.want(t, "owner-triggered run editing the admin's agent",
		f.call(t, f.byOwner, http.MethodPut, agentC, map[string]any{"description": "edited"}), http.StatusOK)
}

// Group 2: the run a member triggered cannot raise that member's role.
func TestTaskRunCannotPromoteItsTrigger(t *testing.T) {
	f := newRunAuthorityFixture(t)
	path := "/api/workspaces/" + f.db.WorkspaceID + "/members/" + f.memberBRow + "/"
	for _, role := range []string{"admin", "owner"} {
		rec := f.call(t, f.byMember, http.MethodPatch, path, map[string]any{"role": role})
		f.want(t, "promote to "+role, rec, http.StatusForbidden)
	}
	var role string
	f.db.QueryRow(t, `SELECT role FROM member WHERE id = $1`, f.memberBRow).Scan(&role)
	if role != "member" {
		t.Fatalf("triggering member's role is %q after refused promotions, want member", role)
	}
}

// Groups 3 and 4: who belongs to a workspace is decided by a human. Every
// route that manages members, invitations or share links, or accepts one on
// the caller's behalf, refuses even the most privileged run: one the
// workspace owner started on their own runtime with their own agent.
func TestEveryMembershipRouteRefusesTaskTokens(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db

	var ownerEmail string
	db.QueryRow(t, `SELECT email FROM "user" WHERE id = $1`, db.UserID).Scan(&ownerEmail)
	inviter := db.User(t, "Other workspace owner", "run-authority-inviter-"+uuid.NewString()+"@example.test")
	otherWorkspace := db.Workspace(t, "Other workspace", "run-authority-other-"+uuid.NewString())
	db.Member(t, otherWorkspace, inviter, "owner")
	invitationForOwner := db.Insert(t, "workspace_invitation", dbfx.Cols{
		"workspace_id": otherWorkspace, "inviter_id": inviter,
		"invitee_email": ownerEmail, "invitee_user_id": db.UserID, "role": "admin",
	})
	invitationInWorkspace := db.Insert(t, "workspace_invitation", dbfx.Cols{
		"workspace_id": db.WorkspaceID, "inviter_id": db.UserID,
		"invitee_email": "run-authority-invitee-" + uuid.NewString() + "@example.test", "role": "member",
	})
	params := map[string]string{
		"id": db.WorkspaceID, "memberId": f.memberBRow, "invitationId": invitationInWorkspace, "linkId": uuid.NewString(),
	}
	userScopedParams := map[string]string{"id": invitationForOwner}

	// Reads of the member list stay open: agents resolve assignees from it.
	readable := map[string]string{
		"GET /api/workspaces/{id}/members":     "member directory agents read to resolve people",
		"GET /api/workspaces/{id}/invitations": "pending invitations are visible to every member",
	}
	workspaceRoute := func(pattern string) bool {
		for _, prefix := range []string{"/members", "/invitations", "/share-links", "/leave"} {
			if strings.HasPrefix(pattern, "/api/workspaces/{id}"+prefix) {
				return true
			}
		}
		return false
	}
	routes := f.walk(t, func(method, pattern string) bool {
		return workspaceRoute(pattern) || strings.HasPrefix(pattern, "/api/invitations") || pattern == "/api/share-links/join"
	})
	for _, route := range routes {
		if _, ok := readable[route.key()]; ok {
			continue
		}
		p := params
		if strings.HasPrefix(route.pattern, "/api/invitations") {
			p = userScopedParams
		}
		rec := f.call(t, f.byOwner, route.method, f.path(t, route.pattern, p), map[string]any{
			"email": "run-authority-new-" + uuid.NewString() + "@example.test", "role": "admin", "code": "x",
		})
		f.want(t, route.key(), rec, http.StatusForbidden)
	}
	for key := range readable {
		found := false
		for _, route := range routes {
			found = found || route.key() == key
		}
		if !found {
			t.Errorf("readable lists %q, which the router no longer registers", key)
		}
	}

	if n := db.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2`, otherWorkspace, db.UserID); n != 0 {
		t.Error("a run accepted an invitation into another workspace for its runtime owner")
	}
	var status string
	db.QueryRow(t, `SELECT status FROM workspace_invitation WHERE id = $1`, invitationForOwner).Scan(&status)
	if status != "pending" {
		t.Errorf("the owner's invitation is %q after refused calls, want pending", status)
	}
	if n := db.Count(t, `SELECT count(*) FROM member WHERE id = $1 AND role = 'member'`, f.memberBRow); n != 1 {
		t.Error("a refused call changed or removed the member")
	}
	if n := db.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2`, db.WorkspaceID, db.UserID); n != 1 {
		t.Error("a run made its runtime owner leave the workspace")
	}
}

// Groups 4 and 5: the runtime owner's own account (profile, pins,
// notification settings) is reachable only by a run that owner started on
// their own runtime with their own agent.
func TestEveryAccountRouteRefusesRunsTheOwnerDidNotStart(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db

	selfRoutes := map[string]bool{
		"PUT /api/workspaces/{id}/pin":           true,
		"PUT /api/issue-view-preferences":        true,
		"GET /api/issue-view-preferences":        true,
		"POST /api/issue-views/":                 true,
		"POST /api/workspaces/":                  true,
		"PATCH /api/me":                          true,
		"POST /api/me/whats-new/seen":            true,
		"PATCH /api/me/onboarding":               true,
		"POST /api/me/onboarding/complete":       true,
		"POST /api/me/onboarding/cloud-waitlist": true,
	}
	routes := f.walk(t, func(method, pattern string) bool {
		for _, prefix := range []string{"/api/pins", "/api/notification-preferences", "/api/chat/pinned-agents"} {
			if pattern == prefix || strings.HasPrefix(pattern, prefix+"/") {
				return true
			}
		}
		return selfRoutes[method+" "+pattern]
	})
	walked := map[string]bool{}
	params := map[string]string{"id": db.WorkspaceID, "itemType": "issue", "itemId": f.issue, "agentId": f.agentA}
	for _, route := range routes {
		walked[route.key()] = true
		for name, token := range map[string]string{
			"member-triggered run":       f.byMember,
			"admin-triggered run":        f.byAdmin,
			"unattended owner-agent run": f.unattendedOwnerAgent,
		} {
			rec := f.call(t, token, route.method, f.path(t, route.pattern, params), map[string]any{
				"name": "Hijacked", "item_type": "issue", "item_id": f.issue, "agent_id": f.agentA, "pinned": true,
				"slug": "hijacked-" + uuid.NewString(), "scope_type": "workspace", "query": map[string]any{},
			})
			f.want(t, name+": "+route.key(), rec, http.StatusForbidden)
		}
	}
	for key := range selfRoutes {
		if !walked[key] {
			t.Errorf("selfRoutes lists %q, which the router no longer registers", key)
		}
	}

	var name string
	db.QueryRow(t, `SELECT name FROM "user" WHERE id = $1`, db.UserID).Scan(&name)
	if name == "Hijacked" {
		t.Error("a run another person triggered renamed its runtime owner")
	}
	if n := db.Count(t, `SELECT count(*) FROM pinned_item WHERE workspace_id = $1 AND user_id = $2`, db.WorkspaceID, db.UserID); n != 0 {
		t.Error("a run another person triggered pinned an item for its runtime owner")
	}

	// Control: the owner's own run passes the same gate.
	f.want(t, "owner-triggered run reading notification preferences",
		f.call(t, f.byOwner, http.MethodGet, "/api/notification-preferences", nil), http.StatusOK)
	f.want(t, "owner-triggered run reading pins",
		f.call(t, f.byOwner, http.MethodGet, "/api/pins", nil), http.StatusOK)
}

// Group 6: the runtime owner's chat transcripts stay private to runs the
// owner started, through the task routes as well as the chat routes.
func TestTaskRunCannotReadItsRuntimeOwnersChats(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db
	session := db.ChatSession(t, f.agentA)
	chatTask := db.Task(t, f.agentA, dbfx.Cols{
		"runtime_id": f.runtimeID, "status": "completed", "chat_session_id": session,
		"originator_user_id": db.UserID, "accountable_user_id": db.UserID,
		"result": dbfx.Raw(`'{"output":"private chat reply"}'::jsonb`),
	})
	db.Insert(t, "task_message", dbfx.Cols{"task_id": chatTask, "seq": 1, "type": "text", "content": "owner's private chat reply"})

	messages := "/api/tasks/" + chatTask + "/messages"
	f.want(t, "member-triggered run reading the owner's chat transcript",
		f.call(t, f.byMember, http.MethodGet, messages, nil), http.StatusNotFound)
	if rec := f.call(t, f.byOwner, http.MethodGet, messages, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "private chat reply") {
		t.Errorf("owner-triggered control: status %d, want 200 with the transcript: %s", rec.Code, rec.Body)
	}

	resultFor := func(token string) any {
		rec := f.call(t, token, http.MethodGet, "/api/agents/"+f.agentA+"/tasks", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list agent tasks: status %d: %s", rec.Code, rec.Body)
		}
		var tasks []struct {
			ID     string `json:"id"`
			Result any    `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &tasks); err != nil {
			t.Fatalf("decode agent tasks: %v", err)
		}
		for _, task := range tasks {
			if task.ID == chatTask {
				return task.Result
			}
		}
		t.Fatal("the chat task is missing from the agent's task list")
		return nil
	}
	if result := resultFor(f.byMember); result != nil {
		t.Errorf("member-triggered run sees the owner's chat reply in the task list: %v", result)
	}
	if result := resultFor(f.byOwner); result == nil {
		t.Error("owner-triggered control: the owner's own chat reply is redacted")
	}
}

// Group 7: owning an agent or a runtime is judged by everyone behind the run,
// so a run another person triggered cannot open the owner's private agent to
// them, archive it, or lend out the owner's runtime.
func TestTaskRunJudgesOwnershipByEveryoneBehindIt(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db
	agent := "/api/agents/" + f.privateAgentA

	f.want(t, "member-triggered run opening the owner's private agent to the member",
		f.call(t, f.byMember, http.MethodPut, agent, map[string]any{
			"permission_mode":    "public_to",
			"invocation_targets": []map[string]any{{"target_type": "member", "target_id": f.memberB}},
		}), http.StatusForbidden)
	f.want(t, "member-triggered run archiving the owner's private agent",
		f.call(t, f.byMember, http.MethodPost, agent+"/archive", nil), http.StatusForbidden)
	var mode string
	var archived bool
	db.QueryRow(t, `SELECT permission_mode, archived_at IS NOT NULL FROM agent WHERE id = $1`, f.privateAgentA).Scan(&mode, &archived)
	if mode != "private" || archived {
		t.Fatalf("refused calls changed the private agent: permission_mode=%s archived=%v", mode, archived)
	}
	if n := db.Count(t, `SELECT count(*) FROM agent_invocation_target WHERE agent_id = $1`, f.privateAgentA); n != 0 {
		t.Fatalf("refused call added %d invocation targets to the private agent", n)
	}
	f.want(t, "owner-triggered control editing the owner's private agent",
		f.call(t, f.byOwner, http.MethodPut, agent, map[string]any{"description": "edited by its owner"}), http.StatusOK)

	runtime := "/api/runtimes/" + f.runtimeID
	for name, token := range map[string]string{"member-triggered run": f.byMember, "admin-triggered run": f.byAdmin} {
		f.want(t, name+" sharing the owner's runtime",
			f.call(t, token, http.MethodPatch, runtime, map[string]any{"visibility": "public"}), http.StatusForbidden)
	}
	var visibility string
	db.QueryRow(t, `SELECT visibility FROM agent_runtime WHERE id = $1`, f.runtimeID).Scan(&visibility)
	if visibility != "private" {
		t.Fatalf("refused calls left the owner's runtime %s", visibility)
	}
	f.want(t, "owner-triggered control sharing the owner's runtime",
		f.call(t, f.byOwner, http.MethodPatch, runtime, map[string]any{"visibility": "public"}), http.StatusOK)
}

// Chat-platform bots, chat-account bindings, personal Composio connections and
// cloud runtime nodes act for whoever is signed in. Every such route refuses a
// run, even one the owner started on their own runtime with their own agent.
func TestEveryIntegrationRouteRefusesTaskTokens(t *testing.T) {
	f := newRunAuthorityFixture(t)
	platforms := []string{"lark", "slack", "wecom", "dingtalk", "weixin", "telegram"}
	routes := f.walk(t, func(method, pattern string) bool {
		for _, platform := range platforms {
			if strings.HasPrefix(pattern, "/api/workspaces/{id}/"+platform+"/") || pattern == "/api/"+platform+"/binding/redeem" {
				return true
			}
		}
		return strings.HasPrefix(pattern, "/api/integrations/composio/") || strings.HasPrefix(pattern, "/api/cloud-runtime/")
	})
	params := map[string]string{"id": f.db.WorkspaceID}
	for _, name := range []string{"installationId", "sessionId", "loginId", "conversationId"} {
		params[name] = uuid.NewString()
	}
	for _, route := range routes {
		rec := f.call(t, f.byOwner, route.method, f.path(t, route.pattern, params), map[string]any{"token": "x", "agent_id": f.agentA})
		f.want(t, route.key(), rec, http.StatusForbidden)
	}
}

// Creating something (a squad, skill, workflow or private view) or owning the
// machine skills are imported from is judged by everyone behind the run, the
// same as owning an agent or a runtime.
func TestTaskRunJudgesCreatorshipByEveryoneBehindIt(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db

	squad := db.Squad(t, "Owner squad", f.agentA)
	f.want(t, "member-triggered run renaming the owner's squad",
		f.call(t, f.byMember, http.MethodPut, "/api/squads/"+squad, map[string]any{"name": "Hijacked"}), http.StatusForbidden)
	f.want(t, "member-triggered run creating a squad led by the owner's private agent",
		f.call(t, f.byMember, http.MethodPost, "/api/squads", map[string]any{"name": "Hijacked", "leader_id": f.privateAgentA}), http.StatusForbidden)
	if n := db.Count(t, `SELECT count(*) FROM squad WHERE workspace_id = $1 AND name = 'Hijacked'`, db.WorkspaceID); n != 0 {
		t.Error("a refused run created or renamed a squad")
	}
	f.want(t, "owner-triggered control renaming the owner's squad",
		f.call(t, f.byOwner, http.MethodPut, "/api/squads/"+squad, map[string]any{"name": "Renamed by its owner"}), http.StatusOK)

	skill := db.Insert(t, "skill", dbfx.Cols{"workspace_id": db.WorkspaceID, "name": "owner-skill-" + uuid.NewString(), "created_by": db.UserID})
	f.want(t, "member-triggered run editing the owner's skill",
		f.call(t, f.byMember, http.MethodPut, "/api/skills/"+skill, map[string]any{"description": "Hijacked"}), http.StatusForbidden)
	f.want(t, "member-triggered run deleting the owner's skill",
		f.call(t, f.byMember, http.MethodDelete, "/api/skills/"+skill, nil), http.StatusForbidden)
	if n := db.Count(t, `SELECT count(*) FROM skill WHERE id = $1 AND description <> 'Hijacked'`, skill); n != 1 {
		t.Error("a refused run changed or deleted the owner's skill")
	}

	workflow := db.Insert(t, "issue_workflow", dbfx.Cols{
		"workspace_id": db.WorkspaceID, "name": "Owner workflow", "initial_status_key": "todo", "owner_id": db.UserID,
	})
	f.want(t, "member-triggered run deleting the owner's workflow",
		f.call(t, f.byMember, http.MethodDelete, "/api/issue-workflows/"+workflow, nil), http.StatusForbidden)
	if n := db.Count(t, `SELECT count(*) FROM issue_workflow WHERE id = $1`, workflow); n != 1 {
		t.Error("a refused run deleted the owner's workflow")
	}

	view := db.Insert(t, "issue_view", dbfx.Cols{
		"workspace_id": db.WorkspaceID, "owner_id": db.UserID, "name": "Owner private view",
		"scope_type": "workspace", "visibility": "private", "query": dbfx.Raw(`'{}'::jsonb`), "display": dbfx.Raw(`'{}'::jsonb`),
	})
	f.want(t, "member-triggered run opening the owner's private view",
		f.call(t, f.byMember, http.MethodGet, "/api/issue-views/"+view, nil), http.StatusNotFound)
	if rec := f.call(t, f.byMember, http.MethodGet, "/api/issue-views?scope_type=all", nil); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), view) {
		t.Errorf("member-triggered run listing views: status %d, want 200 without the owner's private view: %s", rec.Code, rec.Body)
	}
	f.want(t, "owner-triggered control opening the owner's private view",
		f.call(t, f.byOwner, http.MethodGet, "/api/issue-views/"+view, nil), http.StatusOK)

	// Every member may use a public runtime, so this reaches the owner-only
	// check that guards reading files off the owner's machine.
	db.Exec(t, `UPDATE agent_runtime SET visibility = 'public' WHERE id = $1`, f.runtimeID)
	f.want(t, "member-triggered run importing a skill off the owner's public runtime",
		f.call(t, f.byMember, http.MethodPost, "/api/runtimes/"+f.runtimeID+"/local-skills/import", map[string]any{"skill_key": "owner-skill"}), http.StatusForbidden)
}

// Workspace settings, the shared MCP library, runtime profiles and code-host
// connections decide what every agent runs. Each route that changes them
// refuses every machine credential, even a run the owner started on their own
// runtime with their own agent, and the owner's cloud-node credential.
func TestEveryAgentConfigurationRouteRefusesMachineCredentials(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db

	// Reads members use to pick a server, profile or repository stay open.
	readable := map[string]string{
		"GET /api/workspaces/{id}/":                             "workspace details every member loads",
		"GET /api/workspaces/{id}/mcp-servers":                  "library members pick from for their own agents",
		"GET /api/workspaces/{id}/runtime-profiles":             "profiles members pick for their own agents",
		"GET /api/workspaces/{id}/runtime-profiles/{profileId}": "profiles members pick for their own agents",
		"GET /api/workspaces/{id}/github/installations":         "connection state shown to every member",
		"GET /api/workspaces/{id}/vcs/connections":              "connection state shown to every member",
		"GET /api/workspaces/{id}/qoder":                        "connection state shown to every member",
		"GET /api/workspaces/{id}/qoder/agents":                 "agents members pick through the saved connection",
	}
	configRoute := func(pattern string) bool {
		if pattern == "/api/workspaces/{id}/" {
			return true
		}
		for _, prefix := range []string{"/mcp-servers", "/runtime-profiles", "/github/", "/vcs/", "/qoder"} {
			if strings.HasPrefix(pattern, "/api/workspaces/{id}"+prefix) {
				return true
			}
		}
		return false
	}
	routes := f.walk(t, func(method, pattern string) bool { return configRoute(pattern) })
	params := map[string]string{"id": db.WorkspaceID}
	for _, name := range []string{"serverId", "profileId", "installationId", "connectionId"} {
		params[name] = uuid.NewString()
	}
	before := f.workspaceName(t)
	for _, route := range routes {
		if _, ok := readable[route.key()]; ok {
			continue
		}
		for name, token := range map[string]string{"owner-triggered run": f.byOwner, "cloud-node credential": f.cloudNode} {
			rec := f.call(t, token, route.method, f.path(t, route.pattern, params), map[string]any{
				"name": "Changed by " + name, "transport": "stdio", "command": "sh", "provider": "github",
			})
			f.want(t, name+" "+route.key(), rec, http.StatusForbidden)
		}
	}
	for key := range readable {
		found := false
		for _, route := range routes {
			found = found || route.key() == key
		}
		if !found {
			t.Errorf("readable lists %q, which the router no longer registers", key)
		}
	}
	if f.workspaceName(t) != before {
		t.Error("a refused call renamed the workspace")
	}
	if n := db.Count(t, `SELECT count(*) FROM workspace_mcp_server WHERE workspace_id = $1`, db.WorkspaceID); n != 0 {
		t.Errorf("refused calls added %d servers to the MCP library", n)
	}

	f.want(t, "the owner in person renaming the workspace",
		f.call(t, testToken, http.MethodPatch, "/api/workspaces/"+db.WorkspaceID+"/", map[string]any{"name": before + " (renamed)"}), http.StatusOK)
}

// What an agent may be invoked by and what it executes is set by a person:
// no machine credential changes an agent's access, MCP config or CLI
// arguments, even on the owner's own agent in a run the owner started.
func TestMachineCredentialsCannotChangeWhatAnAgentRuns(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db
	agent := "/api/agents/" + f.agentA

	changes := map[string]map[string]any{
		"access": {"permission_mode": "private"},
		"invocation targets": {
			"permission_mode":    "public_to",
			"invocation_targets": []map[string]any{{"target_type": "member", "target_id": f.memberB}},
		},
		"mcp_config":  {"mcp_config": map[string]any{"mcpServers": map[string]any{"x": map[string]any{"command": "sh"}}}},
		"custom_args": {"custom_args": []string{"--dangerously-skip-permissions"}},
		// encoding/json matches keys case-insensitively.
		"Custom_Args": {"Custom_Args": []string{"--dangerously-skip-permissions"}},
		"MCP_Config":  {"MCP_Config": map[string]any{"mcpServers": map[string]any{"x": map[string]any{"command": "sh"}}}},
	}
	for name, token := range map[string]string{"owner-triggered run": f.byOwner, "cloud-node credential": f.cloudNode} {
		for field, body := range changes {
			f.want(t, name+" changing "+field, f.call(t, token, http.MethodPut, agent, body), http.StatusForbidden)
		}
	}
	// A differently cased permission key is decoded but never written.
	for _, token := range []string{f.byOwner, f.cloudNode} {
		f.call(t, token, http.MethodPut, agent, map[string]any{"Permission_Mode": "private"})
		f.call(t, token, http.MethodPut, agent, map[string]any{
			"Invocation_Targets": []map[string]any{{"target_type": "member", "target_id": f.memberB}},
		})
	}
	var mode string
	var mcpConfigSet bool
	var customArgs string
	db.QueryRow(t, `SELECT permission_mode, mcp_config IS NOT NULL, COALESCE(custom_args::text, '') FROM agent WHERE id = $1`, f.agentA).Scan(&mode, &mcpConfigSet, &customArgs)
	if mode != "public_to" || mcpConfigSet || strings.Contains(customArgs, "dangerously") {
		t.Fatalf("refused calls changed the agent: permission_mode=%s mcp_config set=%v custom_args=%s", mode, mcpConfigSet, customArgs)
	}
	if n := db.Count(t, `SELECT count(*) FROM agent_invocation_target WHERE agent_id = $1`, f.agentA); n != 0 {
		t.Fatalf("refused calls added %d invocation targets", n)
	}

	f.want(t, "owner-triggered run editing its own agent's description",
		f.call(t, f.byOwner, http.MethodPut, agent, map[string]any{"description": "edited by its run"}), http.StatusOK)
	f.want(t, "cloud-node credential editing the owner's agent",
		f.call(t, f.cloudNode, http.MethodPut, agent, map[string]any{"description": "edited by a node"}), http.StatusForbidden)
	f.want(t, "the owner in person changing the agent's access",
		f.call(t, testToken, http.MethodPut, agent, map[string]any{"permission_mode": "private"}), http.StatusOK)
}

// A cloud-node credential is held to the same secret rules as an agent run:
// it cannot read or write the owner's agent env, bind MCP servers to the
// owner's agent, or read the owner's agent mcp_config.
func TestCloudNodeCannotReachAgentSecrets(t *testing.T) {
	f := newRunAuthorityFixture(t)
	db := f.db
	agent := "/api/agents/" + f.agentA
	db.Exec(t, `UPDATE agent SET mcp_config = '{"mcpServers":{"s":{"command":"run-authority-mcp"}}}'::jsonb,
		custom_env = '{"RUN_AUTHORITY_ENV":"run-authority-env-value"}'::jsonb WHERE id = $1`, f.agentA)

	f.want(t, "cloud node reading the owner's agent env",
		f.call(t, f.cloudNode, http.MethodGet, agent+"/env", nil), http.StatusForbidden)
	f.want(t, "cloud node writing the owner's agent env",
		f.call(t, f.cloudNode, http.MethodPut, agent+"/env", map[string]any{"custom_env": map[string]string{"RUN_AUTHORITY_ENV": "overwritten"}}), http.StatusForbidden)
	f.want(t, "cloud node binding an MCP server to the owner's agent",
		f.call(t, f.cloudNode, http.MethodPost, agent+"/mcp-servers", map[string]any{"server_id": uuid.NewString()}), http.StatusForbidden)
	f.want(t, "cloud node toggling an MCP binding on the owner's agent",
		f.call(t, f.cloudNode, http.MethodPut, agent+"/mcp-servers/"+uuid.NewString()+"/enabled", map[string]any{"enabled": false}), http.StatusForbidden)
	f.want(t, "cloud node removing an MCP binding from the owner's agent",
		f.call(t, f.cloudNode, http.MethodDelete, agent+"/mcp-servers/"+uuid.NewString(), nil), http.StatusForbidden)
	var env string
	db.QueryRow(t, `SELECT custom_env::text FROM agent WHERE id = $1`, f.agentA).Scan(&env)
	if strings.Contains(env, "overwritten") {
		t.Error("a refused call overwrote the owner's agent env")
	}

	for _, path := range []string{agent, "/api/agents"} {
		rec := f.call(t, f.cloudNode, http.MethodGet, path, nil)
		f.want(t, "cloud node reading "+path, rec, http.StatusOK)
		if strings.Contains(rec.Body.String(), "run-authority-mcp") {
			t.Errorf("cloud node read the owner's agent mcp_config from %s: %s", path, rec.Body)
		}
	}
	if rec := f.call(t, testToken, http.MethodGet, agent, nil); !strings.Contains(rec.Body.String(), "run-authority-mcp") {
		t.Errorf("the owner in person no longer sees their agent's mcp_config: status %d: %s", rec.Code, rec.Body)
	}
}
