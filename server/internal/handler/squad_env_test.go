package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// squadEnvFixture is a squad led by one agent with a second agent as worker.
// Both are agent members, so both carry a member-level env slot.
type squadEnvFixture struct {
	SquadID     string
	LeaderID    string
	WorkerID    string
	WorkerRowID string
}

// newSquadEnvFixture wires the squad through dbfx. creatorID becomes the
// squad's creator (canManageSquad), and each agent's owner_id is set through
// ownerOf so the agent-env rule can be exercised independently.
func newSquadEnvFixture(t *testing.T, name, creatorID string, ownerOf func(agentID string) string) squadEnvFixture {
	t.Helper()
	runtimeID := handlerTestRuntimeID(t)
	leaderID := dbfx.Agent(t, name+" leader", runtimeID)
	workerID := dbfx.Agent(t, name+" worker", runtimeID)
	for _, agentID := range []string{leaderID, workerID} {
		if ownerOf == nil {
			break
		}
		if owner := ownerOf(agentID); owner != "" {
			dbfx.Exec(t, `UPDATE agent SET owner_id = $1 WHERE id = $2`, owner, agentID)
		}
	}
	squadID := dbfx.Squad(t, name, leaderID, testutil.Cols{"creator_id": creatorID})
	dbfx.SquadMember(t, squadID, "agent", leaderID, testutil.Cols{"role": "leader"})
	workerRowID := dbfx.SquadMember(t, squadID, "agent", workerID)
	return squadEnvFixture{
		SquadID:     squadID,
		LeaderID:    leaderID,
		WorkerID:    workerID,
		WorkerRowID: workerRowID,
	}
}

// squadEnvReq builds a member env request as the given user (empty = the
// workspace owner) with the chi params the handler reads.
func squadEnvReq(userID, method string, fx squadEnvFixture, memberID string, body any) *http.Request {
	return squadScopeReq(userID, method, "/api/squads/"+fx.SquadID+"/members/"+memberID+"/env", body, map[string]string{
		"id":       fx.SquadID,
		"memberId": memberID,
	})
}

func storedSquadMemberEnv(t *testing.T, rowID string) map[string]string {
	t.Helper()
	var stored string
	dbfx.QueryRow(t, `SELECT custom_env::text FROM squad_member WHERE id = $1`, rowID).Scan(&stored)
	got := map[string]string{}
	if err := json.Unmarshal([]byte(stored), &got); err != nil {
		t.Fatalf("decode stored custom_env: %v", err)
	}
	return got
}

func latestSquadEnvActivity(t *testing.T, action string, fx squadEnvFixture, memberID string) (actorID, details string) {
	t.Helper()
	dbfx.QueryRow(t, `
		SELECT actor_id::text, details::text FROM activity_log
		WHERE workspace_id = $1 AND action = $2
		  AND details->>'squad_id' = $3 AND details->>'member_id' = $4
		ORDER BY created_at DESC LIMIT 1
	`, testWorkspaceID, action, fx.SquadID, memberID).Scan(&actorID, &details)
	return actorID, details
}

// TestSquadMemberEnv_RevealUpdateAndMasking is the happy path and the wire
// contract in one: neither endpoint ever serves a value, the **** sentinel
// preserves what is stored, audit rows name keys but never values, and the
// member list carries a count instead of the map.
func TestSquadMemberEnv_RevealUpdateAndMasking(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadEnvFixture(t, "squad env reveal", testUserID, nil)
	dbfx.Exec(t, `UPDATE squad_member SET custom_env = '{"API_KEY":"secret-value","KEEP":"keep-value"}' WHERE id = $1`, fx.WorkerRowID)

	w := httptest.NewRecorder()
	testHandler.GetSquadMemberEnv(w, squadEnvReq("", http.MethodGet, fx, fx.WorkerID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GetSquadMemberEnv: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var revealed SquadMemberEnvResponse
	if err := json.Unmarshal(w.Body.Bytes(), &revealed); err != nil {
		t.Fatalf("decode reveal response: %v", err)
	}
	if revealed.SquadID != fx.SquadID || revealed.MemberID != fx.WorkerID {
		t.Fatalf("reveal response ids = (%s, %s), want (%s, %s)", revealed.SquadID, revealed.MemberID, fx.SquadID, fx.WorkerID)
	}
	if revealed.CustomEnv["API_KEY"] != envSentinel || revealed.CustomEnv["KEEP"] != envSentinel {
		t.Fatalf("read response must mask every value, got %v", revealed.CustomEnv)
	}
	if strings.Contains(w.Body.String(), "secret-value") || strings.Contains(w.Body.String(), "keep-value") {
		t.Fatalf("read response leaked a value: %s", w.Body.String())
	}

	actorID, details := latestSquadEnvActivity(t, squadMemberEnvActivityRead, fx, fx.WorkerID)
	if actorID != testUserID {
		t.Errorf("reveal audit actor_id = %s, want %s", actorID, testUserID)
	}
	if !strings.Contains(details, `"API_KEY"`) || strings.Contains(details, "secret-value") {
		t.Errorf("reveal audit must name keys and never values, got: %s", details)
	}

	w = httptest.NewRecorder()
	testHandler.UpdateSquadMemberEnv(w, squadEnvReq("", http.MethodPut, fx, fx.WorkerID, map[string]any{
		"custom_env": map[string]string{"KEEP": "****", "NEW": "fresh"},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateSquadMemberEnv: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	want := map[string]string{"KEEP": "keep-value", "NEW": "fresh"}
	if got := storedSquadMemberEnv(t, fx.WorkerRowID); !envMapsEqual(got, want) {
		t.Errorf("stored env = %v, want %v (**** must preserve the existing value)", got, want)
	}
	var updated SquadMemberEnvResponse
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode update response: %v", err)
	}
	if !envMapsEqual(updated.CustomEnv, map[string]string{"KEEP": envSentinel, "NEW": envSentinel}) {
		t.Errorf("update response env = %v, want every value masked", updated.CustomEnv)
	}
	if strings.Contains(w.Body.String(), "keep-value") || strings.Contains(w.Body.String(), "fresh") {
		t.Errorf("update response leaked a value: %s", w.Body.String())
	}

	// jsonb comes back with canonical whitespace, so compare decoded fields
	// rather than raw substrings.
	_, details = latestSquadEnvActivity(t, squadMemberEnvActivityUpdated, fx, fx.WorkerID)
	var audit struct {
		Added     []string `json:"added_keys"`
		Removed   []string `json:"removed_keys"`
		Changed   []string `json:"changed_keys"`
		Preserved []string `json:"preserved_keys"`
	}
	if err := json.Unmarshal([]byte(details), &audit); err != nil {
		t.Fatalf("decode update audit details: %v", err)
	}
	// PUT replaces the map wholesale: API_KEY is absent from the request and
	// so is removed, KEEP arrives masked and is preserved, NEW is added.
	if !slices.Equal(audit.Preserved, []string{"KEEP"}) || !slices.Equal(audit.Added, []string{"NEW"}) {
		t.Errorf("update audit = preserved %v added %v, want preserved [KEEP] added [NEW]", audit.Preserved, audit.Added)
	}
	if !slices.Equal(audit.Removed, []string{"API_KEY"}) || len(audit.Changed) != 0 {
		t.Errorf("update audit removed %v changed %v, want removed [API_KEY] and no changes", audit.Removed, audit.Changed)
	}
	if strings.Contains(details, "keep-value") || strings.Contains(details, "fresh") {
		t.Errorf("update audit must NOT contain env values, got: %s", details)
	}

	// The member resource never carries the map — only a count.
	w = httptest.NewRecorder()
	testHandler.ListSquadMembers(w, squadScopeReq("", http.MethodGet, "/api/squads/members", nil, map[string]string{"id": fx.SquadID}))
	if w.Code != http.StatusOK {
		t.Fatalf("ListSquadMembers: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var members []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &members); err != nil {
		t.Fatalf("decode member list: %v", err)
	}
	for _, m := range members {
		if _, leaked := m["custom_env"]; leaked {
			t.Fatalf("member list must not serialise custom_env: %s", w.Body.String())
		}
		if m["member_id"] == fx.WorkerID {
			if has, _ := m["has_custom_env"].(bool); !has {
				t.Errorf("worker has_custom_env = false, want true")
			}
			if count, _ := m["custom_env_key_count"].(float64); int(count) != 2 {
				t.Errorf("worker custom_env_key_count = %v, want 2", count)
			}
		}
	}
	if strings.Contains(w.Body.String(), "keep-value") || strings.Contains(w.Body.String(), "fresh") {
		t.Fatalf("member list leaked an env value: %s", w.Body.String())
	}
}

// TestSquadMemberEnv_SealedAtRest pins the storage contract the member env
// shares with agent.custom_env: with a data key loaded, the row holds only the
// inert placeholder plus ciphertext, authorised humans still read plaintext,
// the member list still reports only a count, and a process without the key
// cannot read the value at all.
func TestSquadMemberEnv_SealedAtRest(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	codec := enableAgentSecretsForTest(t, 0x11)
	fx := newSquadEnvFixture(t, "squad env sealed", testUserID, nil)
	const secret = "member-secret-value-0001"

	w := httptest.NewRecorder()
	testHandler.UpdateSquadMemberEnv(w, squadEnvReq("", http.MethodPut, fx, fx.WorkerID, map[string]any{
		"custom_env": map[string]string{"API_KEY": secret},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateSquadMemberEnv: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var plain, sealed []byte
	dbfx.QueryRow(t, `SELECT custom_env, custom_env_sealed FROM squad_member WHERE id = $1`, fx.WorkerRowID).Scan(&plain, &sealed)
	if string(plain) != "{}" {
		t.Fatalf("plaintext column = %s; want the '{}' placeholder", plain)
	}
	if sealed == nil {
		t.Fatal("sealed column is empty")
	}
	assertNoPlaintext(t, "sealed column", sealed, secret)
	var opened map[string]string
	if err := json.Unmarshal(openStored(t, codec, agentsecret.FieldSquadMemberCustomEnv, sealed), &opened); err != nil {
		t.Fatalf("decode opened env: %v", err)
	}
	if opened["API_KEY"] != secret {
		t.Fatalf("opened env = %v, want the %q the caller saved", opened, secret)
	}

	// An authorised human still sees the key, with a masked value, and the
	// member list still carries only the count.
	w = httptest.NewRecorder()
	testHandler.GetSquadMemberEnv(w, squadEnvReq("", http.MethodGet, fx, fx.WorkerID, nil))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), secret) || !strings.Contains(w.Body.String(), `"API_KEY":"****"`) {
		t.Fatalf("GetSquadMemberEnv: expected 200 with masked values, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	testHandler.ListSquadMembers(w, squadScopeReq("", http.MethodGet, "/api/squads/members", nil, map[string]string{"id": fx.SquadID}))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), secret) || !strings.Contains(w.Body.String(), `"custom_env_key_count":1`) {
		t.Fatalf("ListSquadMembers must carry the count and no value, got %d: %s", w.Code, w.Body.String())
	}

	// Without the key the value is unreadable: the endpoint fails rather
	// than serving the placeholder as an empty map.
	prev := testHandler.AgentSecrets
	testHandler.AgentSecrets = nil
	t.Cleanup(func() { testHandler.AgentSecrets = prev })
	w = httptest.NewRecorder()
	testHandler.GetSquadMemberEnv(w, squadEnvReq("", http.MethodGet, fx, fx.WorkerID, nil))
	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), secret) {
		t.Fatalf("GetSquadMemberEnv without a key: expected 500 and no value, got %d: %s", w.Code, w.Body.String())
	}
}

func envMapsEqual(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

// TestSquadMemberEnv_PermissionMatrix pins who may reveal a member's env.
// Member env is injected into the agent's process, so the caller must pass
// BOTH gates: manage the squad, and manage that agent's env.
func TestSquadMemberEnv_PermissionMatrix(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	adminID := createPermissionTestMember(t, "squad-env-admin@multica.test")
	dbfx.Exec(t, `UPDATE member SET role = 'admin' WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, adminID)
	// A guest can appear as an agent's owner; ownership alone must not open
	// the endpoint (the agent env endpoint admits owner/admin/member only).
	guestID := createPermissionTestMember(t, "squad-env-guest@multica.test")
	dbfx.Exec(t, `UPDATE member SET role = 'guest' WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, guestID)
	creatorID := createPermissionTestMember(t, "squad-env-creator@multica.test")
	agentOwnerID := createPermissionTestMember(t, "squad-env-agent-owner@multica.test")
	strangerID := createPermissionTestMember(t, "squad-env-stranger@multica.test")

	cases := []struct {
		name       string
		actor      string // empty = workspace owner
		creator    string
		agentOwner string
		want       int
	}{
		{name: "workspace owner", actor: "", creator: testUserID, agentOwner: agentOwnerID, want: http.StatusOK},
		{name: "workspace admin", actor: adminID, creator: testUserID, agentOwner: agentOwnerID, want: http.StatusOK},
		{name: "squad creator who owns the agent", actor: creatorID, creator: creatorID, agentOwner: creatorID, want: http.StatusOK},
		{name: "guest who owns the agent and created the squad", actor: guestID, creator: guestID, agentOwner: guestID, want: http.StatusForbidden},
		{name: "squad creator who does not own the agent", actor: creatorID, creator: creatorID, agentOwner: testUserID, want: http.StatusForbidden},
		{name: "agent owner who does not manage the squad", actor: agentOwnerID, creator: testUserID, agentOwner: agentOwnerID, want: http.StatusForbidden},
		{name: "unrelated member", actor: strangerID, creator: creatorID, agentOwner: agentOwnerID, want: http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newSquadEnvFixture(t, "squad env perm "+tc.name, tc.creator, func(string) string { return tc.agentOwner })
			dbfx.Exec(t, `UPDATE squad_member SET custom_env = '{"API_KEY":"secret-value"}' WHERE id = $1`, fx.WorkerRowID)

			for _, call := range []struct {
				method string
				fn     func(http.ResponseWriter, *http.Request)
				body   any
			}{
				{http.MethodGet, testHandler.GetSquadMemberEnv, nil},
				{http.MethodPut, testHandler.UpdateSquadMemberEnv, map[string]any{"custom_env": map[string]string{"API_KEY": "overwritten"}}},
			} {
				w := httptest.NewRecorder()
				call.fn(w, squadEnvReq(tc.actor, call.method, fx, fx.WorkerID, call.body))
				if w.Code != tc.want {
					t.Fatalf("%s as %s: expected %d, got %d: %s", call.method, tc.name, tc.want, w.Code, w.Body.String())
				}
				if strings.Contains(w.Body.String(), "secret-value") || strings.Contains(w.Body.String(), "overwritten") {
					t.Fatalf("%s as %s leaked an env value: %s", call.method, tc.name, w.Body.String())
				}
			}
			if tc.want != http.StatusOK {
				// A refused write must leave the stored map untouched.
				if got := storedSquadMemberEnv(t, fx.WorkerRowID); got["API_KEY"] != "secret-value" {
					t.Fatalf("forbidden update changed the stored env: %v", got)
				}
			}
		})
	}
}

// TestSquadMemberEnv_AgentActorRejected is the acceptance boundary: an agent
// process — even one backed by the workspace owner, even via a task token —
// can neither read nor write a member's env.
func TestSquadMemberEnv_AgentActorRejected(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadEnvFixture(t, "squad env actor", testUserID, nil)
	dbfx.Exec(t, `UPDATE squad_member SET custom_env = '{"API_KEY":"secret-value"}' WHERE id = $1`, fx.WorkerRowID)
	hostAgentID := createHandlerTestAgent(t, "squad-env-host-agent", nil)
	hostTaskID := createHandlerTestTaskForAgent(t, hostAgentID)

	// Two ways a request identifies as an agent: the X-Agent-ID / X-Task-ID
	// pair, and the server-set X-Actor-Source a task token leaves behind.
	identities := map[string]map[string]string{
		"header pair": {"X-Agent-ID": hostAgentID, "X-Task-ID": hostTaskID},
		"task token":  {"X-Actor-Source": "task_token", "X-Agent-ID": hostAgentID},
	}
	calls := []struct {
		method string
		fn     func(http.ResponseWriter, *http.Request)
		body   any
	}{
		{http.MethodGet, testHandler.GetSquadMemberEnv, nil},
		{http.MethodPut, testHandler.UpdateSquadMemberEnv, map[string]any{"custom_env": map[string]string{"API_KEY": "exfiltrated"}}},
	}
	for name, headers := range identities {
		t.Run(name, func(t *testing.T) {
			for _, call := range calls {
				req := squadEnvReq(testUserID, call.method, fx, fx.WorkerID, call.body)
				for key, value := range headers {
					req.Header.Set(key, value)
				}
				w := httptest.NewRecorder()
				call.fn(w, req)
				if w.Code != http.StatusForbidden {
					t.Fatalf("%s: expected 403 from an agent actor, got %d: %s", call.method, w.Code, w.Body.String())
				}
			}
		})
	}
	if got := storedSquadMemberEnv(t, fx.WorkerRowID); got["API_KEY"] != "secret-value" {
		t.Fatalf("agent-actor PUT changed the stored env: %v", got)
	}
}

// TestSquadMemberEnv_ResolvesOnlyAgentMembers pins the lookup: env exists for
// agent members only, and only within the squad named by the path.
func TestSquadMemberEnv_ResolvesOnlyAgentMembers(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadEnvFixture(t, "squad env lookup", testUserID, nil)
	humanID := createPermissionTestMember(t, "squad-env-human@multica.test")
	dbfx.SquadMember(t, fx.SquadID, "member", humanID)

	cases := []struct {
		name     string
		memberID string
		want     int
	}{
		{name: "human member has no env", memberID: humanID, want: http.StatusNotFound},
		{name: "agent outside the squad", memberID: "33333333-3333-3333-3333-333333333333", want: http.StatusNotFound},
		{name: "malformed member id", memberID: "not-a-uuid", want: http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			testHandler.GetSquadMemberEnv(w, squadEnvReq("", http.MethodGet, fx, tc.memberID, nil))
			if w.Code != tc.want {
				t.Fatalf("GetSquadMemberEnv: expected %d, got %d: %s", tc.want, w.Code, w.Body.String())
			}
		})
	}

	// The leader is an agent member too, so its own member env is manageable
	// under the same endpoint.
	w := httptest.NewRecorder()
	testHandler.GetSquadMemberEnv(w, squadEnvReq("", http.MethodGet, fx, fx.LeaderID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GetSquadMemberEnv for the leader: expected 200, got %d: %s", w.Code, w.Body.String())
	}
}
