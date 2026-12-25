package handler

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func skillAccessMember(t *testing.T, label string) string {
	t.Helper()
	return createPlainMember(t, "skill-access-"+label+"-"+uuid.NewString()[:8]+"@multica.test")
}

func skillAccessMemberWithRole(t *testing.T, label, role string) string {
	t.Helper()
	userID := skillAccessMember(t, label)
	dbfx.Exec(t, `UPDATE member SET role = $1 WHERE workspace_id = $2 AND user_id = $3`, role, testWorkspaceID, userID)
	return userID
}

func createSkillAs(t *testing.T, userID string, body map[string]any) *testutil.Response {
	t.Helper()
	if _, ok := body["name"]; !ok {
		body["name"] = "skill-access-" + uuid.NewString()[:8]
	}
	name := body["name"].(string)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteSkillsWhere("workspace_id = $1 AND name = $2"), testWorkspaceID, name)
	})
	return testutil.Call(t, testHandler.CreateSkill, newRequestAs(userID, http.MethodPost, "/api/skills", body))
}

func createRestrictedSkillAs(t *testing.T, userID string, visibleTo ...string) SkillWithFilesResponse {
	t.Helper()
	if visibleTo == nil {
		visibleTo = []string{}
	}
	var skill SkillWithFilesResponse
	createSkillAs(t, userID, map[string]any{
		"content": "restricted body", "visibility": "members", "visible_to": visibleTo,
	}).Want(http.StatusCreated).JSON(&skill)
	return skill
}

func updateSkillAs(t *testing.T, userID, skillID string, body map[string]any) *testutil.Response {
	t.Helper()
	req := withURLParam(newRequestAs(userID, http.MethodPut, "/api/skills/"+skillID, body), "id", skillID)
	return testutil.Call(t, testHandler.UpdateSkill, req)
}

func listSkillIDsAs(t *testing.T, userID string) []string {
	t.Helper()
	var skills []SkillSummaryResponse
	testutil.Call(t, testHandler.ListSkills, newRequestAs(userID, http.MethodGet, "/api/skills", nil)).Want(http.StatusOK).JSON(&skills)
	ids := make([]string, 0, len(skills))
	for _, s := range skills {
		ids = append(ids, s.ID)
	}
	return ids
}

func wantSkillAccessDenied(t *testing.T, resp *testutil.Response) {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	resp.Want(http.StatusForbidden).JSON(&body)
	if body.Code != skillAccessDeniedCode {
		t.Fatalf("body = %s, want code %s", resp.Text(), skillAccessDeniedCode)
	}
}

func storedSkillAccess(t *testing.T, skillID string) (string, []string) {
	t.Helper()
	skill, err := testHandler.Queries.GetSkill(context.Background(), parseUUID(skillID))
	if err != nil {
		t.Fatalf("load skill: %v", err)
	}
	return skill.Visibility, skillVisibleToStrings(skill.CreatedBy, skill.VisibleTo)
}

func sortedSkillUserIDs(ids ...string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

// Who sees a members-only skill: its creator, listed members and workspace
// owners/admins; nobody else, in the list, the detail and every sub-route.
func TestSkillVisibilityMatrix(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	creator := skillAccessMember(t, "creator")
	listed := skillAccessMember(t, "listed")
	outsider := skillAccessMember(t, "outsider")
	admin := skillAccessMemberWithRole(t, "admin", "admin")

	skill := createRestrictedSkillAs(t, creator, listed, creator)
	if skill.Visibility != "members" || !slices.Equal(skill.VisibleTo, []string{listed}) {
		t.Fatalf("created access = %s %v, want members [%s] (creator dropped)", skill.Visibility, skill.VisibleTo, listed)
	}
	var open SkillWithFilesResponse
	createSkillAs(t, creator, map[string]any{"content": "open"}).Want(http.StatusCreated).JSON(&open)
	if open.Visibility != "workspace" || open.VisibleTo == nil || len(open.VisibleTo) != 0 {
		t.Fatalf("default access = %s %v, want workspace []", open.Visibility, open.VisibleTo)
	}

	for _, tc := range []struct {
		name   string
		userID string
		sees   bool
	}{
		{"creator", creator, true},
		{"listed member", listed, true},
		{"admin", admin, true},
		{"owner", testUserID, true},
		{"other member", outsider, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids := listSkillIDsAs(t, tc.userID)
			if slices.Contains(ids, skill.ID) != tc.sees {
				t.Fatalf("list contains restricted skill = %v, want %v", !tc.sees, tc.sees)
			}
			if !slices.Contains(ids, open.ID) {
				t.Fatal("list is missing the workspace skill")
			}
			get := testutil.Call(t, testHandler.GetSkill, withURLParam(newRequestAs(tc.userID, http.MethodGet, "/api/skills/"+skill.ID, nil), "id", skill.ID))
			files := testutil.Call(t, testHandler.ListSkillFiles, withURLParam(newRequestAs(tc.userID, http.MethodGet, "/api/skills/"+skill.ID+"/files", nil), "id", skill.ID))
			versions := testutil.Call(t, testHandler.ListSkillVersions, withURLParam(newRequestAs(tc.userID, http.MethodGet, "/api/skills/"+skill.ID+"/versions", nil), "id", skill.ID))
			if tc.sees {
				get.Want(http.StatusOK)
				files.Want(http.StatusOK)
				versions.Want(http.StatusOK)
				return
			}
			wantSkillAccessDenied(t, get)
			wantSkillAccessDenied(t, files)
			wantSkillAccessDenied(t, versions)
			wantSkillAccessDenied(t, updateSkillAs(t, tc.userID, skill.ID, map[string]any{"description": "x"}))
		})
	}

	missing := uuid.NewString()
	testutil.Call(t, testHandler.GetSkill, withURLParam(newRequestAs(outsider, http.MethodGet, "/api/skills/"+missing, nil), "id", missing)).Want(http.StatusNotFound)
}

func TestUpdateSkillVisibilityValidation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	member := skillAccessMember(t, "member")
	other := skillAccessMember(t, "other")
	guest := skillAccessMemberWithRole(t, "guest", "guest")

	var skill SkillWithFilesResponse
	createSkillAs(t, testUserID, map[string]any{"content": "body"}).Want(http.StatusCreated).JSON(&skill)

	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"visible_to on a workspace skill", map[string]any{"visible_to": []string{member}}},
		{"unknown visibility", map[string]any{"visibility": "private"}},
		{"invalid id", map[string]any{"visibility": "members", "visible_to": []string{"not-a-uuid"}}},
		{"not a member", map[string]any{"visibility": "members", "visible_to": []string{uuid.NewString()}}},
		{"guest", map[string]any{"visibility": "members", "visible_to": []string{guest}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			updateSkillAs(t, testUserID, skill.ID, tc.body).Want(http.StatusBadRequest)
			if visibility, _ := storedSkillAccess(t, skill.ID); visibility != "workspace" {
				t.Fatalf("rejected update changed visibility to %s", visibility)
			}
		})
	}

	// A member who cannot manage the skill gets the ordinary 403.
	wantPlainForbidden(t, updateSkillAs(t, member, skill.ID, map[string]any{"visibility": "members"}))

	var updated SkillWithFilesResponse
	updateSkillAs(t, testUserID, skill.ID, map[string]any{
		"visibility": "members", "visible_to": []string{other, testUserID, member, other},
	}).Want(http.StatusOK).JSON(&updated)
	if want := sortedSkillUserIDs(member, other); !slices.Equal(updated.VisibleTo, want) {
		t.Fatalf("visible_to = %v, want %v (deduped, sorted, creator dropped)", updated.VisibleTo, want)
	}

	// visible_to alone replaces the list of a members skill; members alone
	// keeps it.
	updateSkillAs(t, testUserID, skill.ID, map[string]any{"visible_to": []string{member}}).Want(http.StatusOK)
	updateSkillAs(t, testUserID, skill.ID, map[string]any{"visibility": "members"}).Want(http.StatusOK)
	if visibility, visibleTo := storedSkillAccess(t, skill.ID); visibility != "members" || !slices.Equal(visibleTo, []string{member}) {
		t.Fatalf("access = %s %v, want members [%s]", visibility, visibleTo, member)
	}

	// Workspace clears the list, and content edits never touch access.
	updateSkillAs(t, testUserID, skill.ID, map[string]any{"visibility": "workspace"}).Want(http.StatusOK)
	updateSkillAs(t, testUserID, skill.ID, map[string]any{"content": "new body"}).Want(http.StatusOK)
	if visibility, visibleTo := storedSkillAccess(t, skill.ID); visibility != "workspace" || len(visibleTo) != 0 {
		t.Fatalf("access = %s %v, want workspace []", visibility, visibleTo)
	}
}

// Each addition to skill_access_members runs through the feature matrix:
// creating a members skill, switching one to members and adding someone.
func TestSkillAccessMembersAdditionsUnderEachAction(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	member := skillAccessMember(t, "feature-a")
	other := skillAccessMember(t, "feature-b")

	additions := []struct {
		operation string
		// setup runs before the decision is installed and returns the skill
		// the addition acts on, if any.
		setup func(t *testing.T) string
		act   func(t *testing.T, skillID string) *testutil.Response
	}{
		{"create", func(t *testing.T) string { return "" }, func(t *testing.T, _ string) *testutil.Response {
			return createSkillAs(t, testUserID, map[string]any{"visibility": "members", "visible_to": []string{member}})
		}},
		{"restrict", func(t *testing.T) string {
			var skill SkillWithFilesResponse
			createSkillAs(t, testUserID, map[string]any{}).Want(http.StatusCreated).JSON(&skill)
			return skill.ID
		}, func(t *testing.T, skillID string) *testutil.Response {
			return updateSkillAs(t, testUserID, skillID, map[string]any{"visibility": "members"})
		}},
		{"add_members", func(t *testing.T) string {
			return createRestrictedSkillAs(t, testUserID, member).ID
		}, func(t *testing.T, skillID string) *testutil.Response {
			return updateSkillAs(t, testUserID, skillID, map[string]any{"visible_to": []string{member, other}})
		}},
	}
	for _, addition := range additions {
		for _, tc := range featureCases {
			t.Run(addition.operation+"/"+tc.name, func(t *testing.T) {
				usePaidFeatureOn(t, testHandler, entitlement.FeatureSkillAccessMembers, nil)
				skillID := addition.setup(t)
				usePaidFeatureOn(t, testHandler, entitlement.FeatureSkillAccessMembers, tc.decision)
				resp := addition.act(t, skillID)
				if tc.locked {
					wantFeatureLockedFor(t, resp, entitlement.FeatureSkillAccessMembers)
					wantAttempts(t, entitlement.FeatureSkillAccessMembers, featureAttemptCounts{enforced: 1, lastOperation: addition.operation})
					if skillID != "" {
						if visibility, visibleTo := storedSkillAccess(t, skillID); addition.operation == "restrict" && visibility != "workspace" ||
							addition.operation == "add_members" && !slices.Equal(visibleTo, []string{member}) {
							t.Fatalf("rejected addition changed access to %s %v", visibility, visibleTo)
						}
					}
					return
				}
				resp.WantOneOf(http.StatusOK, http.StatusCreated)
				want := featureAttemptCounts{}
				if tc.observed > 0 {
					want = featureAttemptCounts{observed: 1, lastOperation: addition.operation}
				}
				wantAttempts(t, entitlement.FeatureSkillAccessMembers, want)
			})
		}
	}
}

// Reductions and edits that leave access unchanged are never restricted or
// recorded, even under enforce.
func TestSkillAccessMembersReductionsAreNeverRestricted(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	member := skillAccessMember(t, "reduce-a")
	other := skillAccessMember(t, "reduce-b")
	skill := createRestrictedSkillAs(t, testUserID, member, other)

	usePaidFeatureOn(t, testHandler, entitlement.FeatureSkillAccessMembers, enforced())
	for _, body := range []map[string]any{
		{"visibility": "members", "visible_to": []string{other, member}},
		{"visible_to": []string{member}},
		{"description": "edited"},
		{"visibility": "workspace"},
	} {
		updateSkillAs(t, testUserID, skill.ID, body).Want(http.StatusOK)
	}
	req := withURLParam(newRequest(http.MethodDelete, "/api/skills/"+skill.ID, nil), "id", skill.ID)
	testutil.Call(t, testHandler.DeleteSkill, req).Want(http.StatusNoContent)
	wantNoAttempts(t, entitlement.FeatureSkillAccessMembers)
}

func skillMemberAccessConfigFlag(t *testing.T) bool {
	t.Helper()
	var config struct {
		FeatureFlags map[string]bool `json:"feature_flags"`
	}
	testutil.Call(t, testHandler.GetConfig, newRequest(http.MethodGet, "/api/config", nil)).Want(http.StatusOK).JSON(&config)
	on, ok := config.FeatureFlags[SkillMemberAccessConfigKey]
	if !ok {
		t.Fatalf("config is missing %s", SkillMemberAccessConfigKey)
	}
	return on
}

// On Cloud before the commercial launch, additions are refused with
// skill_access_disabled while reductions keep working.
func TestSkillAccessReleaseSwitch(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	member := skillAccessMember(t, "release")
	usePaidFeatureOn(t, testHandler, entitlement.FeatureSkillAccessMembers, nil)
	if !skillMemberAccessConfigFlag(t) {
		t.Fatal("self-host config skill_member_access = false, want true")
	}
	skill := createRestrictedSkillAs(t, testUserID, member)

	usePaidFeatureOn(t, testHandler, entitlement.FeatureSkillAccessMembers, &entitlement.FeatureDecision{Action: entitlement.ActionOff})
	useCloudURL(t, "https://cloud.example.test")
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, false)
	if skillMemberAccessConfigFlag(t) {
		t.Fatal("Cloud config skill_member_access before launch = true, want false")
	}
	wantDisabled := func(resp *testutil.Response) {
		t.Helper()
		if resp.Code != http.StatusForbidden || !strings.Contains(resp.Text(), "skill_access_disabled") {
			t.Fatalf("addition before launch = %d %s, want 403 skill_access_disabled", resp.Code, resp.Text())
		}
	}
	wantDisabled(createSkillAs(t, testUserID, map[string]any{"visibility": "members"}))
	other := skillAccessMember(t, "release-other")
	wantDisabled(updateSkillAs(t, testUserID, skill.ID, map[string]any{"visible_to": []string{member, other}}))
	createSkillAs(t, testUserID, map[string]any{"visibility": "workspace"}).Want(http.StatusCreated)
	updateSkillAs(t, testUserID, skill.ID, map[string]any{"visible_to": []string{}}).Want(http.StatusOK)
	updateSkillAs(t, testUserID, skill.ID, map[string]any{"visibility": "workspace"}).Want(http.StatusOK)

	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	if !skillMemberAccessConfigFlag(t) {
		t.Fatal("Cloud config skill_member_access after launch = false, want true")
	}
	updateSkillAs(t, testUserID, skill.ID, map[string]any{"visibility": "members"}).Want(http.StatusOK)
}

// An agent's skills are shown as the viewer may see them: a skill the
// viewer cannot open keeps only its name, marked restricted. A manager who
// cannot see a binding cannot create it, but can keep, toggle and remove it.
func TestAgentSkillsShowRestrictedSkillsByName(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	creator := skillAccessMember(t, "agent-creator")
	manager := skillAccessMember(t, "agent-manager")
	hidden := createRestrictedSkillAs(t, creator)
	var open SkillWithFilesResponse
	createSkillAs(t, creator, map[string]any{"content": "open"}).Want(http.StatusCreated).JSON(&open)
	var unbound SkillWithFilesResponse
	createSkillAs(t, creator, map[string]any{"content": "unbound", "visibility": "members"}).Want(http.StatusCreated).JSON(&unbound)

	agentID := dbfx.Agent(t, "skill-access-agent-"+uuid.NewString()[:8], handlerTestRuntimeID(t), testutil.Cols{"owner_id": manager})
	dbfx.Exec(t, `INSERT INTO agent_skill (agent_id, skill_id, enabled) VALUES ($1, $2, false), ($1, $3, true)`, agentID, hidden.ID, open.ID)
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM agent_skill WHERE agent_id = $1`, agentID) })

	getAgent := func(userID string) AgentResponse {
		t.Helper()
		var resp AgentResponse
		testutil.Call(t, testHandler.GetAgent, withURLParam(newRequestAs(userID, http.MethodGet, "/api/agents/"+agentID, nil), "id", agentID)).Want(http.StatusOK).JSON(&resp)
		return resp
	}
	wantSkills := func(where string, skills []AgentSkillSummary, restrictedID string) {
		t.Helper()
		if len(skills) != 2 {
			t.Fatalf("%s: skills = %+v, want both bindings", where, skills)
		}
		for _, s := range skills {
			restricted := s.ID == restrictedID
			if s.Restricted != restricted || s.Name == "" || (restricted && s.Description != "") {
				t.Fatalf("%s: skill %+v, want restricted=%v with a name and no description when restricted", where, s, restricted)
			}
		}
	}
	wantSkills("manager get", getAgent(manager).Skills, hidden.ID)
	wantSkills("owner get", getAgent(testUserID).Skills, "")
	var listed []AgentResponse
	testutil.Call(t, testHandler.ListAgents, newRequestAs(manager, http.MethodGet, "/api/agents", nil)).Want(http.StatusOK).JSON(&listed)
	for _, a := range listed {
		if a.ID == agentID {
			wantSkills("manager list", a.Skills, hidden.ID)
		}
	}
	var agentSkills []SkillSummaryResponse
	testutil.Call(t, testHandler.ListAgentSkills, withURLParam(newRequestAs(manager, http.MethodGet, "/api/agents/"+agentID+"/skills", nil), "id", agentID)).Want(http.StatusOK).JSON(&agentSkills)
	for _, s := range agentSkills {
		if s.ID == hidden.ID && (!s.Restricted || s.Name == "" || s.Description != "" || s.CreatedBy != nil || s.Enabled == nil || *s.Enabled) {
			t.Fatalf("restricted agent skill for manager = %+v, want name and enabled flag only", s)
		}
	}
	if len(agentSkills) != 2 {
		t.Fatalf("agent skills for manager = %+v, want both bindings", agentSkills)
	}

	agentReq := func(method, path string, body any, params ...string) *http.Request {
		return withURLParams(newRequestAs(manager, method, path, body), params...)
	}
	// Binding a skill the caller cannot see answers like a missing skill.
	testutil.Call(t, testHandler.AddAgentSkills, agentReq(http.MethodPost, "/api/agents/"+agentID+"/skills/add", map[string]any{"skill_ids": []string{unbound.ID}}, "id", agentID)).Want(http.StatusNotFound)
	testutil.Call(t, testHandler.SetAgentSkills, agentReq(http.MethodPut, "/api/agents/"+agentID+"/skills", map[string]any{"skill_ids": []string{hidden.ID, unbound.ID}}, "id", agentID)).Want(http.StatusNotFound)

	// An existing hidden binding can be toggled and kept when replacing the set.
	testutil.Call(t, testHandler.SetAgentSkillEnabled, agentReq(http.MethodPut, "/api/agents/"+agentID+"/skills/"+hidden.ID+"/enabled", map[string]any{"enabled": true}, "id", agentID, "skillId", hidden.ID)).Want(http.StatusOK)
	testutil.Call(t, testHandler.SetAgentSkills, agentReq(http.MethodPut, "/api/agents/"+agentID+"/skills", map[string]any{"skill_ids": []string{hidden.ID}}, "id", agentID)).Want(http.StatusOK)
	var n int
	testPool.QueryRow(context.Background(), `SELECT count(*) FROM agent_skill WHERE agent_id = $1 AND skill_id = $2`, agentID, hidden.ID).Scan(&n)
	if n != 1 {
		t.Fatalf("hidden binding after keeping it in the set: %d rows, want 1", n)
	}

	// Removing works on a binding the caller cannot see.
	testutil.Call(t, testHandler.RemoveAgentSkill, agentReq(http.MethodDelete, "/api/agents/"+agentID+"/skills/"+hidden.ID, nil, "id", agentID, "skillId", hidden.ID)).Want(http.StatusOK)
	testPool.QueryRow(context.Background(), `SELECT count(*) FROM agent_skill WHERE agent_id = $1`, agentID).Scan(&n)
	if n != 0 {
		t.Fatalf("bindings after remove = %d, want 0", n)
	}
}

func taskTokenRequest(method, path, agentID, taskID string) *http.Request {
	req := newRequest(method, path, nil)
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Agent-ID", agentID)
	req.Header.Set("X-Task-ID", taskID)
	return req
}

// An agent run sees a restricted skill bound to its agent, and an unbound one
// only when every person it acts for can see it.
func TestAgentRunSkillAccess(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	creator := skillAccessMember(t, "run-creator")
	originator := skillAccessMember(t, "run-originator")
	bound := createRestrictedSkillAs(t, creator)
	shared := createRestrictedSkillAs(t, creator, originator)
	private := createRestrictedSkillAs(t, creator)

	// The agent owner is the workspace owner, who sees every skill; the
	// originator decides.
	agentID := dbfx.Agent(t, "skill-access-run-"+uuid.NewString()[:8], handlerTestRuntimeID(t))
	dbfx.Exec(t, `INSERT INTO agent_skill (agent_id, skill_id) VALUES ($1, $2)`, agentID, bound.ID)
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM agent_skill WHERE agent_id = $1`, agentID) })
	taskID := dbfx.Task(t, agentID, testutil.Cols{"originator_user_id": originator, "accountable_user_id": originator, "runtime_id": handlerTestRuntimeID(t)})

	get := func(skillID string) *testutil.Response {
		return testutil.Call(t, testHandler.GetSkill, withURLParam(taskTokenRequest(http.MethodGet, "/api/skills/"+skillID, agentID, taskID), "id", skillID))
	}
	get(bound.ID).Want(http.StatusOK)
	get(shared.ID).Want(http.StatusOK)
	wantSkillAccessDenied(t, get(private.ID))

	var skills []SkillSummaryResponse
	testutil.Call(t, testHandler.ListSkills, taskTokenRequest(http.MethodGet, "/api/skills", agentID, taskID)).Want(http.StatusOK).JSON(&skills)
	seen := map[string]bool{}
	for _, s := range skills {
		seen[s.ID] = true
	}
	if !seen[bound.ID] || !seen[shared.ID] || seen[private.ID] {
		t.Fatalf("run list sees bound=%v shared=%v private=%v, want true true false", seen[bound.ID], seen[shared.ID], seen[private.ID])
	}

	// A run whose originator has left sees only what is bound to its agent.
	dbfx.Exec(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, originator)
	get(bound.ID).Want(http.StatusOK)
	wantSkillAccessDenied(t, get(shared.ID))
}

func TestRemovingMemberPrunesSkillVisibleTo(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	leaving := skillAccessMember(t, "leaving")
	staying := skillAccessMember(t, "staying")
	skill := createRestrictedSkillAs(t, testUserID, leaving, staying)

	var memberID string
	dbfx.QueryRow(t, `SELECT id FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, leaving).Scan(&memberID)
	if _, err := testHandler.revokeAndRemoveMember(context.Background(), parseUUID(testWorkspaceID), parseUUID(leaving), parseUUID(memberID), parseUUID(testUserID)); err != nil {
		t.Fatalf("remove member: %v", err)
	}
	if _, visibleTo := storedSkillAccess(t, skill.ID); !slices.Equal(visibleTo, []string{staying}) {
		t.Fatalf("visible_to after removal = %v, want [%s]", visibleTo, staying)
	}
}

// Workspace-wide realtime never carries a restricted skill's content: its
// events name it by id only, and agent payloads show only its name.
func TestRestrictedSkillRealtimePayloads(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	skill := createRestrictedSkillAs(t, testUserID)

	var mu sync.Mutex
	var payloads []map[string]any
	testHandler.Bus.Subscribe(protocol.EventSkillUpdated, func(e events.Event) {
		if p, ok := e.Payload.(map[string]any); ok && (p["skill_id"] == skill.ID || p["skill"] != nil) {
			mu.Lock()
			payloads = append(payloads, p)
			mu.Unlock()
		}
	})
	var agentSkills [][]SkillSummaryResponse
	testHandler.Bus.Subscribe(protocol.EventAgentStatus, func(e events.Event) {
		if p, ok := e.Payload.(map[string]any); ok {
			if skills, ok := p["skills"].([]SkillSummaryResponse); ok {
				mu.Lock()
				agentSkills = append(agentSkills, skills)
				mu.Unlock()
			}
		}
	})

	updateSkillAs(t, testUserID, skill.ID, map[string]any{"description": "changed"}).Want(http.StatusOK)
	agentID := dbfx.Agent(t, "skill-access-rt-"+uuid.NewString()[:8], handlerTestRuntimeID(t))
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM agent_skill WHERE agent_id = $1`, agentID) })
	req := withURLParam(newRequest(http.MethodPost, "/api/agents/"+agentID+"/skills/add", map[string]any{"skill_ids": []string{skill.ID}}), "id", agentID)
	var resp []SkillSummaryResponse
	testutil.Call(t, testHandler.AddAgentSkills, req).Want(http.StatusOK).JSON(&resp)
	if len(resp) != 1 {
		t.Fatalf("owner add response = %+v, want the skill", resp)
	}

	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, p := range payloads {
		if s, ok := p["skill"].(SkillWithFilesResponse); ok && s.ID == skill.ID {
			t.Fatalf("restricted skill published with content: %+v", p)
		}
		if p["skill_id"] == skill.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("no id-only skill:updated for the restricted skill")
	}
	if len(agentSkills) == 0 {
		t.Fatal("no agent:status for the binding")
	}
	for _, skills := range agentSkills {
		for _, s := range skills {
			if s.ID == skill.ID && (!s.Restricted || s.Description != "") {
				t.Fatalf("agent:status carried the restricted skill unmasked: %+v", s)
			}
		}
	}
}

func skillArchiveImportWithAccess(t *testing.T, name, onConflict string, fields map[string][]string) *testutil.Response {
	t.Helper()
	archive := buildTestZip(t, map[string]string{name + "/SKILL.md": skillMdWithName(name, "From archive")})
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, _ := writer.CreateFormFile("file", name+".skill")
	_, _ = part.Write(archive)
	_ = writer.WriteField("on_conflict", onConflict)
	for key, values := range fields {
		for _, v := range values {
			_ = writer.WriteField(key, v)
		}
	}
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/skills/import", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-User-ID", testUserID)
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	return testutil.Call(t, testHandler.ImportSkill, req)
}

// An import creates the skill with the requested access, gated like a
// create; overwriting an existing skill keeps its access.
func TestImportSkillWithAccess(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	member := skillAccessMember(t, "import")
	name := "skill-access-import-" + uuid.NewString()[:8]
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteSkillsWhere("workspace_id = $1 AND name = $2"), testWorkspaceID, name)
	})
	fields := map[string][]string{"visibility": {"members"}, "visible_to": {member}}

	usePaidFeatureOn(t, testHandler, entitlement.FeatureSkillAccessMembers, enforced())
	wantFeatureLockedFor(t, skillArchiveImportWithAccess(t, name, "fail", fields), entitlement.FeatureSkillAccessMembers)

	usePaidFeatureOn(t, testHandler, entitlement.FeatureSkillAccessMembers, nil)
	var created SkillImportResult
	skillArchiveImportWithAccess(t, name, "fail", fields).Want(http.StatusCreated).JSON(&created)
	if created.Skill == nil || created.Skill.Visibility != "members" || !slices.Equal(created.Skill.VisibleTo, []string{member}) {
		t.Fatalf("import result = %+v, want members [%s]", created.Skill, member)
	}

	// An overwrite keeps the existing access whatever it asks for,
	// and is not an addition even under enforce.
	usePaidFeatureOn(t, testHandler, entitlement.FeatureSkillAccessMembers, enforced())
	var overwritten SkillImportResult
	skillArchiveImportWithAccess(t, name, "overwrite", map[string][]string{"visibility": {"members"}, "visible_to": {member}}).Want(http.StatusOK).JSON(&overwritten)
	if visibility, visibleTo := storedSkillAccess(t, created.Skill.ID); overwritten.Status != "updated" || visibility != "members" || !slices.Equal(visibleTo, []string{member}) {
		t.Fatalf("overwrite = %s, access %s %v, want updated with members [%s]", overwritten.Status, visibility, visibleTo, member)
	}
	wantNoAttempts(t, entitlement.FeatureSkillAccessMembers)
}
