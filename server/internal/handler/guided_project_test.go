package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestGuidedProjectCopy(t *testing.T) {
	for language := range mikaOnboardingLanguages {
		if _, ok := guidedProjectCopies[language]; !ok {
			t.Fatalf("no copy for %s", language)
		}
		overview := guidedProjectOverview(language, "Nova")
		if strings.Contains(overview, "%!") || strings.Count(overview, "- [ ] ") != 3 || !strings.Contains(overview, "Nova") {
			t.Errorf("%s overview:\n%s", language, overview)
		}
		online, offline := guidedProjectGreeting(language, "Nova", "Lin", true), guidedProjectGreeting(language, "Nova", "Lin", false)
		if strings.Contains(offline, "%!") || !strings.Contains(online, "Lin") || !strings.HasPrefix(offline, online) || offline == online {
			t.Errorf("%s greeting:\n%s", language, offline)
		}
	}
}

func TestGuidedProjectWaitsForAReviewableResult(t *testing.T) {
	for _, prompt := range []string{buildGuidedProjectKickoff("English", "p1", "Hello", ""), guidedProjectRules("p1")} {
		for _, required := range []string{
			"chat wakeup create --until-issues <issue-id> --state ready",
			"Ask for acceptance only after showing it",
			"multica project status p1 completed",
		} {
			if !strings.Contains(prompt, required) {
				t.Errorf("missing %q in %s", required, prompt)
			}
		}
	}
}

func TestRenameInGuidedProjectLeavesEditsAlone(t *testing.T) {
	overview := guidedProjectOverview("en", "Mika")
	overview = strings.Replace(overview, "- [ ] See how", "- [x] See how", 1)
	overview = strings.Replace(overview, "- One thing at a time, and you see it before anyone else", "- Mika's cat stays out of it", 1)
	title, got := renameInGuidedProject("Get the first thing done with Mika", overview, "Mika", "Nova")
	if title != "Get the first thing done with Nova" {
		t.Errorf("title = %q", title)
	}
	for _, want := range []string{"- [x] See how Nova plans", "finish it with Nova", "- Mika's cat stays out of it"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if title, _ := renameInGuidedProject("My Mika project", "", "Mika", "Nova"); title != "My Mika project" {
		t.Errorf("an edited title changed to %q", title)
	}
}

func startGuided(t *testing.T, h *Handler, body map[string]any, code int) ProjectResponse {
	t.Helper()
	var out guidedProjectResponse
	res := testutil.Call(t, h.StartGuidedProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects/guided", body), testUserID)).Want(code)
	if code < 300 {
		res.JSON(&out)
	}
	if out.Project == nil {
		return ProjectResponse{}
	}
	return *out.Project
}

func TestStartGuidedProject(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	rt := dbfx.Runtime(t, "Guided runtime", testutil.Cols{"owner_id": testUserID, "status": "offline"})
	lead := dbfx.Agent(t, "Nova guide", rt, testutil.Cols{"owner_id": testUserID, "visibility": "private"})

	startGuided(t, h, map[string]any{"lead_agent_id": lead, "language": "xx"}, http.StatusBadRequest)
	project := startGuided(t, h, map[string]any{"lead_agent_id": lead, "language": "zh"}, http.StatusCreated)
	cleanupCreatedProject(t, project.ID, project.ChatSessionID)
	if project.Title != "和 Nova guide 做成第一件事" || project.Status != "in_progress" || strOr(project.LeadID) != testUserID || strOr(project.LeadAgentID) != lead {
		t.Fatalf("project = %+v", project)
	}
	session := *project.ChatSessionID

	// The computer is offline, so the greeting says so and the turn waits.
	var greeting string
	if err := testPool.QueryRow(t.Context(), `SELECT content FROM chat_message WHERE chat_session_id=$1 AND message_kind=$2`,
		session, protocol.ChatMessageKindProjectOpening).Scan(&greeting); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(greeting, "电脑连上后") {
		t.Errorf("greeting = %q", greeting)
	}
	tasks := func() int {
		return dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1`, session)
	}
	if n := tasks(); n != 1 {
		t.Fatalf("queued %d turns, want 1", n)
	}

	// A repeat finds the same project and adds nothing.
	if again := startGuided(t, h, map[string]any{"lead_agent_id": lead, "language": "en"}, http.StatusOK); again.ID != project.ID {
		t.Fatalf("a repeat made another project %s", again.ID)
	}
	if n := tasks(); n != 1 {
		t.Fatalf("a repeat queued another turn: %d", n)
	}
	var got guidedProjectResponse
	testutil.Call(t, h.GetGuidedProject, withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/guided", nil), testUserID)).Want(http.StatusOK).JSON(&got)
	if got.Project == nil || got.Project.ID != project.ID {
		t.Fatalf("guided project = %+v", got.Project)
	}

	// The teammate's new name reaches the project.
	req := withURLParam(withMemberEvalCtx(t, newRequest(http.MethodPut, "/api/agents/"+lead, map[string]any{"name": "Vega guide"}), testUserID), "id", lead)
	testutil.Call(t, h.UpdateAgent, req).Want(http.StatusOK)
	testutil.Call(t, h.GetGuidedProject, withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/projects/guided", nil), testUserID)).Want(http.StatusOK).JSON(&got)
	if got.Project.Title != "和 Vega guide 做成第一件事" || strings.Contains(strOr(got.Project.Description), "Nova") {
		t.Fatalf("after the rename: %q\n%s", got.Project.Title, strOr(got.Project.Description))
	}

	off, _ := newWorkbenchHandler(t, false)
	startGuided(t, off, map[string]any{"lead_agent_id": lead, "language": "en"}, http.StatusForbidden)
}

func TestFirstResultNotice(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	rt := dbfx.Runtime(t, "Notice runtime", testutil.Cols{"status": "offline"})
	lead := dbfx.Agent(t, "Notice lead", rt)
	p := startGuided(t, h, map[string]any{"lead_agent_id": lead, "language": "en"}, http.StatusCreated)
	cleanupCreatedProject(t, p.ID, p.ChatSessionID)
	dbfx.Cleanup(t, `DELETE FROM notification_preference WHERE workspace_id=$1 AND user_id=$2`, testWorkspaceID, testUserID)
	claim := func() bool {
		t.Helper()
		req := withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects/guided/first-result/claim", nil), testUserID)
		var result struct{ Show bool }
		testutil.Call(t, h.ClaimFirstResultNotice, req).Want(http.StatusOK).JSON(&result)
		return result.Show
	}
	if claim() {
		t.Fatal("the result has not been accepted")
	}
	dbfx.Exec(t, `UPDATE project SET status='completed' WHERE id=$1`, p.ID)
	testutil.Call(t, h.PatchNotificationPreferences, notificationPreferenceRequest(t, http.MethodPatch, map[string]string{"comments": "muted"})).Want(http.StatusOK)
	if !claim() || claim() {
		t.Fatal("exactly one device should show the notice")
	}
	var pref struct{ Preferences map[string]string }
	testutil.Call(t, h.GetNotificationPreferences, notificationPreferenceRequest(t, http.MethodGet, nil)).Want(http.StatusOK).JSON(&pref)
	if pref.Preferences["comments"] != "muted" || pref.Preferences["first_result_shown"] != "" {
		t.Fatalf("unexpected public preferences: %v", pref.Preferences)
	}
	testutil.Call(t, h.UpdateNotificationPreferences, notificationPreferenceRequest(t, http.MethodPut, map[string]string{})).Want(http.StatusOK)
	if claim() {
		t.Fatal("an older client's settings update reset the notice")
	}
}

func TestRuntimeTrial(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	other := addSecondWorkspaceMember(t, "trial-other@example.test")
	runtime := dbfx.Runtime(t, "Trial runtime", testutil.Cols{"owner_id": testUserID, "status": "online"})
	private := dbfx.Runtime(t, "Someone else's runtime", testutil.Cols{"owner_id": other, "status": "online"})
	offline := dbfx.Runtime(t, "Offline runtime", testutil.Cols{"owner_id": testUserID, "status": "offline"})
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM chat_message WHERE chat_session_id IN (SELECT s.id FROM chat_session s JOIN agent a ON a.id=s.agent_id WHERE a.runtime_id=$1)`,
			testutil.DeleteTasksWhere(`runtime_id = $1`),
			testutil.DeleteChatSessionsWhere(`agent_id IN (SELECT id FROM agent WHERE runtime_id = $1)`),
			`DELETE FROM agent WHERE runtime_id = $1`,
		} {
			if _, err := testPool.Exec(context.Background(), q, runtime); err != nil {
				t.Log(err)
			}
		}
	})
	trialRequest := func(id string) *http.Request {
		t.Helper()
		req := newRequest(http.MethodPost, "/api/runtimes/"+id+"/trial", nil)
		return withURLParam(withMemberEvalCtx(t, req, testUserID), "runtimeId", id)
	}
	start := func(id string, code int) RuntimeTrialResponse {
		t.Helper()
		var out RuntimeTrialResponse
		res := testutil.Call(t, h.StartRuntimeTrial, trialRequest(id)).Want(code)
		if code < 300 {
			res.JSON(&out)
		}
		return out
	}
	latest := func() RuntimeTrialResponse {
		t.Helper()
		var out struct {
			Trials []RuntimeTrialResponse `json:"trials"`
		}
		testutil.Call(t, h.ListRuntimeTrials, withMemberEvalCtx(t, newRequest(http.MethodGet, "/api/runtimes/trials", nil), testUserID)).Want(http.StatusOK).JSON(&out)
		for _, trial := range out.Trials {
			if trial.RuntimeID == runtime {
				return trial
			}
		}
		t.Fatal("no trial listed")
		return RuntimeTrialResponse{}
	}
	set := func(taskID, set string) {
		t.Helper()
		if _, err := testPool.Exec(t.Context(), `UPDATE agent_task_queue SET `+set+` WHERE id=$1`, taskID); err != nil {
			t.Fatal(err)
		}
	}

	for _, actor := range []string{"task_token", "mcp"} {
		req := trialRequest(private)
		req.Header.Set("X-Actor-Source", actor)
		testutil.Call(t, h.StartRuntimeTrial, req).Want(http.StatusNotFound)
		req = trialRequest(runtime)
		req.Header.Set("X-Actor-Source", actor)
		testutil.Call(t, h.StartRuntimeTrial, req).Want(http.StatusForbidden)
	}
	start(private, http.StatusForbidden)
	start(offline, http.StatusConflict)

	first := start(runtime, http.StatusCreated)
	if got := start(runtime, http.StatusOK); got.TaskID != first.TaskID {
		t.Fatal("a second press started a second trial")
	}
	set(first.TaskID, `status='failed', completed_at=now(), failure_reason='agent_error.provider_auth_or_access'`)
	if got := latest(); got.Status != runtimeTrialFailed || got.Reason != "agent_error.provider_auth_or_access" {
		t.Fatalf("after a sign-in failure: %+v", got)
	}

	set(first.TaskID, `created_at=now()-interval '20 minutes'`)
	second := start(runtime, http.StatusCreated)
	set(second.TaskID, `created_at=now()-interval '10 minutes'`)
	if got := latest(); got.Status != runtimeTrialFailed || got.Reason != "timeout" {
		t.Fatalf("a trial that never ends: %+v", got)
	}
	third := start(runtime, http.StatusCreated)
	if got := latest(); got.TaskID != third.TaskID || got.Status != runtimeTrialRunning {
		t.Fatalf("a retry after a timeout: %+v", got)
	}
	finish := func(taskID, output string) {
		t.Helper()
		markTaskRunning(t, t.Context(), taskID)
		result, _ := json.Marshal(map[string]string{"output": output})
		if _, err := h.TaskService.CompleteTask(t.Context(), parseUUID(taskID), result, "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	// A run can end well and still say nothing.
	finish(third.TaskID, "   ")
	if got := latest(); got.Status != runtimeTrialFailed || got.Reason != "agent_error.empty_or_unparseable_output" {
		t.Fatalf("after an empty reply: %+v", got)
	}
	fourth := start(runtime, http.StatusCreated)
	if fourth.TaskID == third.TaskID {
		t.Fatal("an empty reply cannot be tried again")
	}
	finish(fourth.TaskID, "OK")
	if got := latest(); got.TaskID != fourth.TaskID || got.Status != runtimeTrialPassed {
		t.Fatalf("after a reply: %+v", got)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent WHERE runtime_id=$1`, runtime); n != 1 {
		t.Fatalf("four trials left %d agents", n)
	}
}
