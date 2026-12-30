package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func createPresetForTest(t *testing.T, body map[string]any) AgentPresetResponse {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.CreateAgentPreset(w, newRequest("POST", "/api/agent-presets", body))
	if w.Code != http.StatusCreated {
		t.Fatalf("create preset %v: %d %s", body["name"], w.Code, w.Body.String())
	}
	var p AgentPresetResponse
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatalf("decode preset: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_preset_binding WHERE preset_id = $1`, p.ID)
		testPool.Exec(context.Background(), `DELETE FROM issue_run_preset WHERE preset_id = $1`, p.ID)
		testPool.Exec(context.Background(), `DELETE FROM chat_session_run_preset WHERE preset_id = $1`, p.ID)
		testPool.Exec(context.Background(), `DELETE FROM agent_preset WHERE id = $1`, p.ID)
	})
	return p
}

func setAgentPresetsForTest(t *testing.T, agentID string, body map[string]any) (int, AgentPresetsResponse, string) {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.SetAgentPresets(w, withURLParam(newRequest("PUT", "/api/agents/"+agentID+"/presets", body), "id", agentID))
	var resp AgentPresetsResponse
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode agent presets: %v", err)
		}
	}
	return w.Code, resp, w.Body.String()
}

func TestAgentPresetCRUDAndValidation(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	base := createPresetForTest(t, map[string]any{
		"name":     "Preset CRUD base",
		"settings": map[string]any{"model": "base-model", "instructions": "Base rules."},
	})
	child := createPresetForTest(t, map[string]any{
		"name":      "Preset CRUD child",
		"parent_id": base.Name, // by name
		"settings":  map[string]any{"thinking_level": "high"},
	})
	if child.ParentID == nil || *child.ParentID != base.ID {
		t.Fatalf("child parent = %v, want %s", child.ParentID, base.ID)
	}

	// Duplicate name, any case.
	w := httptest.NewRecorder()
	testHandler.CreateAgentPreset(w, newRequest("POST", "/api/agent-presets", map[string]any{"name": "preset crud BASE"}))
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate name: %d %s", w.Code, w.Body.String())
	}

	// Unknown settings field and a credential in args are refused.
	for _, settings := range []map[string]any{
		{"modle": "x"},
		{"custom_args": []string{"--" + "to" + "ken=" + strings.Repeat("z", 16)}},
	} {
		w = httptest.NewRecorder()
		testHandler.CreateAgentPreset(w, newRequest("POST", "/api/agent-presets", map[string]any{"name": "Preset CRUD bad", "settings": settings}))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("bad settings %v: %d %s", settings, w.Code, w.Body.String())
		}
	}

	// A cycle is refused: base cannot extend its own child.
	w = httptest.NewRecorder()
	testHandler.UpdateAgentPreset(w, withURLParam(newRequest("PUT", "/api/agent-presets/"+base.ID, map[string]any{
		"name": base.Name, "parent_id": child.ID, "settings": base.Settings,
	}), "presetId", base.ID))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "cycle") {
		t.Fatalf("cycle update: %d %s", w.Code, w.Body.String())
	}
	// Nor can a preset extend itself.
	w = httptest.NewRecorder()
	testHandler.UpdateAgentPreset(w, withURLParam(newRequest("PUT", "/api/agent-presets/"+base.ID, map[string]any{
		"name": base.Name, "parent_id": base.ID,
	}), "presetId", base.ID))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("self parent: %d %s", w.Code, w.Body.String())
	}

	// Deleting a preset that still has a child is refused.
	w = httptest.NewRecorder()
	testHandler.DeleteAgentPreset(w, withURLParam(newRequest("DELETE", "/api/agent-presets/"+base.ID, nil), "presetId", base.ID))
	if w.Code != http.StatusConflict {
		t.Fatalf("delete in use: %d %s", w.Code, w.Body.String())
	}

	// List and get by name.
	w = httptest.NewRecorder()
	testHandler.GetAgentPreset(w, withURLParam(newRequest("GET", "/api/agent-presets/x", nil), "presetId", "preset crud child"))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"thinking_level":"high"`) {
		t.Fatalf("get by name: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	testHandler.ListAgentPresets(w, newRequest("GET", "/api/agent-presets", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Preset CRUD child") {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}

	// Delete the child, then the base.
	for _, id := range []string{child.ID, base.ID} {
		w = httptest.NewRecorder()
		testHandler.DeleteAgentPreset(w, withURLParam(newRequest("DELETE", "/api/agent-presets/"+id, nil), "presetId", id))
		if w.Code != http.StatusNoContent {
			t.Fatalf("delete %s: %d %s", id, w.Code, w.Body.String())
		}
	}
}

func TestAgentPresetWritesNeedAdmin(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	memberID := dbfx.User(t, "Preset Plain Member", "preset-plain-member@multica.ai")
	dbfx.Member(t, testWorkspaceID, memberID, "member")

	w := httptest.NewRecorder()
	testHandler.CreateAgentPreset(w, newRequestAs(memberID, "POST", "/api/agent-presets", map[string]any{"name": "Preset member write"}))
	if w.Code != http.StatusForbidden {
		t.Fatalf("member create: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	testHandler.ListAgentPresets(w, newRequestAs(memberID, "GET", "/api/agent-presets", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("member list: %d %s", w.Code, w.Body.String())
	}

	// Binding presets to an agent the member does not own is refused.
	runtimeID := dbfx.Runtime(t, "Preset admin runtime")
	agentID := dbfx.Agent(t, "Preset admin agent", runtimeID)
	w = httptest.NewRecorder()
	testHandler.SetAgentPresets(w, withURLParam(newRequestAs(memberID, "PUT", "/api/agents/"+agentID+"/presets", map[string]any{}), "id", agentID))
	if w.Code != http.StatusForbidden {
		t.Fatalf("member bind: %d %s", w.Code, w.Body.String())
	}
}

func claimAgentForPresetTest(t *testing.T, runtimeID string) (taskID string, agent map[string]any) {
	t.Helper()
	req := newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	req = withURLParam(req, "runtimeId", runtimeID)
	w := testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK)
	var resp struct {
		Task *struct {
			ID    string         `json:"id"`
			Agent map[string]any `json:"agent"`
		} `json:"task"`
	}
	w.JSON(&resp)
	if resp.Task == nil {
		t.Fatalf("expected a claimable task: %s", w.Body.String())
	}
	return resp.Task.ID, resp.Task.Agent
}

// One agent, two issues, two different run settings: each claim carries the
// settings its issue selected, layered on the agent's base preset and its own
// fields; an issue with no selection runs on base + agent.
func TestClaimAppliesBaseAndRunPresets(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	base := createPresetForTest(t, map[string]any{
		"name": "Claim base",
		"settings": map[string]any{
			"model":        "base-model",
			"instructions": "Shared rules.",
			"custom_args":  []string{"--verbose"},
		},
	})
	ultra := createPresetForTest(t, map[string]any{
		"name": "Claim ultra",
		"settings": map[string]any{
			"thinking_level": "max",
			"custom_args":    []string{"--settings", `{"mode":"deep"}`},
		},
	})
	light := createPresetForTest(t, map[string]any{
		"name": "Claim light",
		"settings": map[string]any{
			"model":             "small-model",
			"instructions":      "Keep it short.",
			"custom_args_mode":  "replace",
			"instructions_mode": "append",
		},
	})
	other := createPresetForTest(t, map[string]any{"name": "Claim not allowed", "settings": map[string]any{"model": "nope"}})

	runtimeID := createClaimReclaimRuntime(t, ctx, "Preset claim runtime")
	agentID, issueA := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Preset claim agent")
	dbfx.Exec(t, `UPDATE agent SET max_concurrent_tasks = 5, instructions = 'Agent rules.' WHERE id = $1`, agentID)
	_, issueB := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Preset claim agent second issue")
	_, issueC := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Preset claim agent third issue")
	for _, id := range []string{issueA, issueB, issueC} {
		dbfx.Exec(t, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, id, agentID)
	}

	code, bound, body := setAgentPresetsForTest(t, agentID, map[string]any{
		"base_preset_id": base.ID,
		"run_preset_ids": []string{ultra.Name, light.ID},
	})
	if code != http.StatusOK {
		t.Fatalf("bind presets: %d %s", code, body)
	}
	if bound.Base == nil || bound.Base.ID != base.ID || len(bound.RunPresets) != 2 {
		t.Fatalf("bindings = %+v", bound)
	}
	if bound.Effective.Model != "base-model" || bound.Effective.Sources.Model != "preset:Claim base" {
		t.Fatalf("effective model = %q from %q", bound.Effective.Model, bound.Effective.Sources.Model)
	}
	if bound.Effective.Instructions != "Shared rules.\n\nAgent rules." {
		t.Fatalf("effective instructions = %q", bound.Effective.Instructions)
	}

	// A preset the agent does not allow is refused on the issue.
	w := httptest.NewRecorder()
	testHandler.SetIssueRunPreset(w, withURLParam(newRequest("PUT", "/api/issues/"+issueA+"/run-preset", map[string]any{"preset_id": other.ID}), "id", issueA))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Claim light") {
		t.Fatalf("not-allowed selection: %d %s", w.Code, w.Body.String())
	}
	for issueID, preset := range map[string]string{issueA: ultra.Name, issueB: light.ID} {
		w = httptest.NewRecorder()
		testHandler.SetIssueRunPreset(w, withURLParam(newRequest("PUT", "/api/issues/"+issueID+"/run-preset", map[string]any{"preset_id": preset}), "id", issueID))
		if w.Code != http.StatusOK {
			t.Fatalf("select %s on %s: %d %s", preset, issueID, w.Code, w.Body.String())
		}
	}
	w = httptest.NewRecorder()
	testHandler.GetIssueRunPreset(w, withURLParam(newRequest("GET", "/api/issues/"+issueA+"/run-preset", nil), "id", issueA))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Claim ultra") {
		t.Fatalf("get selection: %d %s", w.Code, w.Body.String())
	}

	want := map[string]struct {
		model, thinking, instructions, runPreset string
		args                                     []string
	}{
		issueA: {"base-model", "max", "Shared rules.\n\nAgent rules.", "Claim ultra", []string{"--verbose", "--settings", `{"mode":"deep"}`}},
		issueB: {"small-model", "", "Shared rules.\n\nAgent rules.\n\nKeep it short.", "Claim light", []string{}},
		issueC: {"base-model", "", "Shared rules.\n\nAgent rules.", "", []string{"--verbose"}},
	}
	for _, issueID := range []string{issueA, issueB, issueC} {
		dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})
	}
	for range want {
		taskID, agent := claimAgentForPresetTest(t, runtimeID)
		var issueID string
		dbfx.QueryRow(t, `SELECT issue_id FROM agent_task_queue WHERE id = $1`, taskID).Scan(&issueID)
		exp, ok := want[issueID]
		if !ok {
			t.Fatalf("claimed unexpected task %s for issue %s", taskID, issueID)
		}
		delete(want, issueID)
		model, _ := agent["model"].(string)
		thinking, _ := agent["thinking_level"].(string)
		instructions, _ := agent["instructions"].(string)
		runPreset, _ := agent["run_preset"].(string)
		args := toStrings(agent["custom_args"])
		if model != exp.model || thinking != exp.thinking || runPreset != exp.runPreset || !reflect.DeepEqual(args, exp.args) {
			t.Fatalf("issue %s claim: model=%q thinking=%q run_preset=%q args=%v; want %+v", issueID, model, thinking, runPreset, args, exp)
		}
		if !strings.HasPrefix(instructions, exp.instructions) {
			t.Fatalf("issue %s instructions = %q, want prefix %q", issueID, instructions, exp.instructions)
		}
	}

	// Clearing the selection works.
	w = httptest.NewRecorder()
	testHandler.SetIssueRunPreset(w, withURLParam(newRequest("PUT", "/api/issues/"+issueA+"/run-preset", map[string]any{"preset_id": nil}), "id", issueA))
	if w.Code != http.StatusOK || dbfx.Count(t, `SELECT count(*) FROM issue_run_preset WHERE issue_id = $1`, issueA) != 0 {
		t.Fatalf("clear selection: %d %s", w.Code, w.Body.String())
	}
}

// An agent with no presets claims exactly as before.
func TestClaimWithoutPresetsIsUnchanged(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "No preset runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "No preset agent")
	dbfx.Exec(t, `UPDATE agent SET model = 'own-model', thinking_level = 'low', instructions = 'Own rules.' WHERE id = $1`, agentID)
	dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})
	_, agent := claimAgentForPresetTest(t, runtimeID)
	if agent["model"] != "own-model" || agent["thinking_level"] != "low" {
		t.Fatalf("claim agent = %v", agent)
	}
	if _, ok := agent["run_preset"]; ok {
		t.Fatalf("run_preset present without presets: %v", agent["run_preset"])
	}
	if instr, _ := agent["instructions"].(string); !strings.HasPrefix(instr, "Own rules.") {
		t.Fatalf("instructions = %q", instr)
	}
}

// A chat session can select a run preset the agent allows.
func TestChatSessionRunPreset(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	deep := createPresetForTest(t, map[string]any{"name": "Chat deep", "settings": map[string]any{"thinking_level": "high"}})
	runtimeID := createClaimReclaimRuntime(t, ctx, "Chat preset runtime")
	agentID, _ := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Chat preset agent")
	sessionID := createHandlerTestChatSession(t, agentID)
	dbfx.Exec(t, `UPDATE chat_session SET runtime_id = $2 WHERE id = $1`, sessionID, runtimeID)

	w := httptest.NewRecorder()
	req := withChatTestWorkspaceCtx(t, withURLParam(newRequest("PUT", "/api/chat/sessions/"+sessionID+"/run-preset", map[string]any{"preset_id": deep.ID}), "sessionId", sessionID))
	testHandler.SetChatSessionRunPreset(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "allows no run presets") {
		t.Fatalf("selection before the agent allows it: %d %s", w.Code, w.Body.String())
	}
	if code, _, body := setAgentPresetsForTest(t, agentID, map[string]any{"run_preset_ids": []string{deep.ID}}); code != http.StatusOK {
		t.Fatalf("bind: %d %s", code, body)
	}
	w = httptest.NewRecorder()
	req = withChatTestWorkspaceCtx(t, withURLParam(newRequest("PUT", "/api/chat/sessions/"+sessionID+"/run-preset", map[string]any{"preset_id": deep.ID}), "sessionId", sessionID))
	testHandler.SetChatSessionRunPreset(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("select on chat: %d %s", w.Code, w.Body.String())
	}
	dbfx.Exec(t, `INSERT INTO chat_message (chat_session_id, role, content) VALUES ($1, 'user', 'hello')`, sessionID)
	dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "chat_session_id": sessionID})
	_, agent := claimAgentForPresetTest(t, runtimeID)
	if agent["thinking_level"] != "high" || agent["run_preset"] != "Chat deep" {
		t.Fatalf("chat claim agent = %v", agent)
	}
}

// run_preset on issue create and update is written before the run is queued,
// so the run the request starts already uses it.
func TestIssueCreateAndUpdateWithRunPreset(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	deep := createPresetForTest(t, map[string]any{"name": "Issue deep", "settings": map[string]any{"thinking_level": "high"}})
	fast := createPresetForTest(t, map[string]any{"name": "Issue fast", "settings": map[string]any{"model": "fast-model"}})
	runtimeID := createClaimReclaimRuntime(t, ctx, "Issue preset runtime")
	agentID, _ := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Issue preset agent")
	dbfx.Exec(t, `UPDATE agent SET max_concurrent_tasks = 5 WHERE id = $1`, agentID)
	if code, _, body := setAgentPresetsForTest(t, agentID, map[string]any{"run_preset_ids": []string{deep.ID, fast.ID}}); code != http.StatusOK {
		t.Fatalf("bind: %d %s", code, body)
	}

	// Refused when the assignee does not allow it; nothing is created.
	other := createPresetForTest(t, map[string]any{"name": "Issue other"})
	w := httptest.NewRecorder()
	testHandler.CreateIssue(w, newRequest("POST", "/api/issues", map[string]any{
		"title": "Run preset refused", "status": "todo", "assignee_type": "agent", "assignee_id": agentID, "run_preset": other.Name,
	}))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("create with disallowed preset: %d %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	testHandler.CreateIssue(w, newRequest("POST", "/api/issues", map[string]any{
		"title": "Run preset create", "status": "todo", "assignee_type": "agent", "assignee_id": agentID, "run_preset": "issue deep",
	}))
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	json.Unmarshal(w.Body.Bytes(), &created)
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE issue_id = $1`, created.ID)
		testPool.Exec(ctx, `DELETE FROM issue_run_preset WHERE issue_id = $1`, created.ID)
		testPool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, created.ID)
	})
	_, agent := claimAgentForPresetTest(t, runtimeID)
	if agent["thinking_level"] != "high" || agent["run_preset"] != "Issue deep" {
		t.Fatalf("create claim agent = %v", agent)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed' WHERE issue_id = $1`, created.ID)

	// Switch the preset on update; a comment-free rerun picks it up.
	w = httptest.NewRecorder()
	testHandler.UpdateIssue(w, withURLParam(newRequest("PUT", "/api/issues/"+created.ID, map[string]any{"run_preset": fast.ID}), "id", created.ID))
	if w.Code != http.StatusOK {
		t.Fatalf("update preset: %d %s", w.Code, w.Body.String())
	}
	var selected string
	dbfx.QueryRow(t, `SELECT preset_id::text FROM issue_run_preset WHERE issue_id = $1`, created.ID).Scan(&selected)
	if selected != fast.ID {
		t.Fatalf("selected preset = %s, want %s", selected, fast.ID)
	}
	// Clear it.
	w = httptest.NewRecorder()
	testHandler.UpdateIssue(w, withURLParam(newRequest("PUT", "/api/issues/"+created.ID, map[string]any{"run_preset": nil}), "id", created.ID))
	if w.Code != http.StatusOK || dbfx.Count(t, `SELECT count(*) FROM issue_run_preset WHERE issue_id = $1`, created.ID) != 0 {
		t.Fatalf("clear on update: %d %s", w.Code, w.Body.String())
	}

	// Deleting the issue removes its selection.
	w = httptest.NewRecorder()
	testHandler.UpdateIssue(w, withURLParam(newRequest("PUT", "/api/issues/"+created.ID, map[string]any{"run_preset": deep.Name}), "id", created.ID))
	if w.Code != http.StatusOK {
		t.Fatalf("reselect: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	testHandler.DeleteIssue(w, withURLParam(newRequest("DELETE", "/api/issues/"+created.ID, nil), "id", created.ID))
	if w.Code != http.StatusNoContent && w.Code != http.StatusOK {
		t.Fatalf("delete issue: %d %s", w.Code, w.Body.String())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM issue_run_preset WHERE issue_id = $1`, created.ID); n != 0 {
		t.Fatalf("selection survived issue delete: %d", n)
	}
}

// Presets carry instructions, model and launch arguments, so on a protected
// machine changing them asks for the same verification as the agent's own.
func TestAgentPresetsOnAProtectedMachineNeedAVerification(t *testing.T) {
	m := newProtectedMachine(t)
	dbfx.Exec(t, `UPDATE member SET role = 'admin' WHERE user_id = $1 AND workspace_id = $2`, m.owner, testWorkspaceID)
	endWindow := func() { dbfx.Exec(t, `DELETE FROM two_factor_grant WHERE user_id = $1`, m.owner) }
	suffix := " " + m.runtimeID[:8]
	root := createPresetForTest(t, map[string]any{"name": "Gate root" + suffix, "settings": map[string]any{"instructions": "Root."}})
	base := createPresetForTest(t, map[string]any{"name": "Gate base" + suffix, "parent_id": root.ID})
	run := createPresetForTest(t, map[string]any{"name": "Gate run" + suffix, "settings": map[string]any{"model": "one"}})
	other := createPresetForTest(t, map[string]any{"name": "Gate other" + suffix})

	// code is the second factor's secret; empty sends none.
	bind := func(agentID string, body map[string]any, code string) *testutil.Response {
		req := inSession(newRequestAs(m.owner, http.MethodPut, "/", body), m.owner)
		return testutil.Call(t, testHandler.SetAgentPresets, withURLParam(withProof(t, req, m.owner, code), "id", agentID))
	}
	edit := func(p AgentPresetResponse, change map[string]any, code string) *testutil.Response {
		body := map[string]any{"name": p.Name, "parent_id": p.ParentID, "settings": p.Settings}
		for k, v := range change {
			body[k] = v
		}
		req := inSession(newRequestAs(m.owner, http.MethodPut, "/", body), m.owner)
		return testutil.Call(t, testHandler.UpdateAgentPreset, withURLParam(withProof(t, req, m.owner, code), "presetId", p.ID))
	}
	settings := func(instructions string) map[string]any {
		return map[string]any{"settings": map[string]any{"instructions": instructions}}
	}
	bindings := map[string]any{"base_preset_id": base.ID, "run_preset_ids": []string{run.ID}}

	// No agent on the machine uses the preset yet.
	edit(root, settings("Root, unused."), "").Want(http.StatusOK)

	t.Run("binding", func(t *testing.T) {
		endWindow()
		wantCode(t, bind(m.agentID, bindings, ""), http.StatusForbidden, secondFactorRequiredCode)
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_preset_binding WHERE agent_id = $1`, m.agentID); n != 0 {
			t.Fatalf("a refused request stored %d bindings", n)
		}
		bind(m.agentID, bindings, m.secret).Want(http.StatusOK)
		endWindow()
		bind(m.agentID, bindings, "").Want(http.StatusOK)
		for name, body := range map[string]map[string]any{
			"remove all":       {},
			"another base":     {"base_preset_id": other.ID, "run_preset_ids": []string{run.ID}},
			"one more run":     {"base_preset_id": base.ID, "run_preset_ids": []string{run.ID, other.ID}},
			"kinds exchanged":  {"base_preset_id": run.ID, "run_preset_ids": []string{base.ID}},
			"run preset swaps": {"base_preset_id": base.ID, "run_preset_ids": []string{other.ID}},
		} {
			t.Run(name, func(t *testing.T) {
				wantCode(t, bind(m.agentID, body, ""), http.StatusForbidden, secondFactorRequiredCode)
			})
		}
	})

	t.Run("editing", func(t *testing.T) {
		// In this order: the last case takes base away from root.
		for _, tc := range []struct {
			name   string
			preset AgentPresetResponse
			change map[string]any
		}{
			{"base", base, settings("Base, edited.")},
			{"ancestor", root, settings("Root, edited.")},
			{"run", run, map[string]any{"settings": map[string]any{"model": "two"}}},
			{"base parent", base, map[string]any{"parent_id": other.ID}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				endWindow()
				wantCode(t, edit(tc.preset, tc.change, ""), http.StatusForbidden, secondFactorRequiredCode)
				m.verify(t, m.owner, m.secret)
				// The window covers the person, not their tokens.
				body := map[string]any{"name": tc.preset.Name, "parent_id": tc.preset.ParentID, "settings": tc.preset.Settings}
				for k, v := range tc.change {
					body[k] = v
				}
				req := withURLParam(newRequestAs(m.owner, http.MethodPut, "/", body), "presetId", tc.preset.ID)
				wantCode(t, testutil.Call(t, testHandler.UpdateAgentPreset, req), http.StatusForbidden, sessionRequiredCode)
				edit(tc.preset, tc.change, "").Want(http.StatusOK)
				endWindow()
				// The same settings under a new description change no run.
				change := map[string]any{"description": "noted"}
				for k, v := range tc.change {
					change[k] = v
				}
				edit(tc.preset, change, "").Want(http.StatusOK)
			})
		}
		endWindow()
		// base extends other now, no longer root.
		wantCode(t, edit(other, settings("Reaches base."), ""), http.StatusForbidden, secondFactorRequiredCode)
		edit(root, settings("Reaches nobody."), "").Want(http.StatusOK)
	})

	t.Run("archived agents count", func(t *testing.T) {
		endWindow()
		dbfx.Exec(t, `UPDATE agent SET archived_at = now() WHERE id = $1`, m.agentID)
		wantCode(t, edit(run, map[string]any{"settings": map[string]any{"model": "three"}}, ""), http.StatusForbidden, secondFactorRequiredCode)
		dbfx.Exec(t, `UPDATE agent SET archived_at = NULL WHERE id = $1`, m.agentID)
	})

	t.Run("other machines", func(t *testing.T) {
		endWindow()
		free := dbfx.Runtime(t, "unprotected", testutil.Cols{"owner_id": m.owner, "daemon_id": "free-" + m.runtimeID, "visibility": "public"})
		agentID := m.addAgent(t, free)
		unrelated := createPresetForTest(t, map[string]any{"name": "Gate free" + suffix})
		bind(agentID, map[string]any{"base_preset_id": unrelated.ID}, "").Want(http.StatusOK)
		edit(unrelated, settings("Free."), "").Want(http.StatusOK)
	})
}
