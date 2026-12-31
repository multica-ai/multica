package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestProjectLeadKickoff_UsesMemberUILanguageOverProjectTitle(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	ctx := t.Context()

	zhUser := createWorkspaceMemberUser(t, "Member ZH", fmt.Sprintf("kickoff-zh-%d@example.test", time.Now().UnixNano()))
	enUser := createWorkspaceMemberUser(t, "Member EN", fmt.Sprintf("kickoff-en-%d@example.test", time.Now().UnixNano()))
	unsetUser := createWorkspaceMemberUser(t, "Member Unset", fmt.Sprintf("kickoff-unset-%d@example.test", time.Now().UnixNano()))

	dbfx.Exec(t, `UPDATE "user" SET language = 'zh-Hans' WHERE id = $1`, zhUser)
	dbfx.Exec(t, `UPDATE "user" SET language = 'en' WHERE id = $1`, enUser)
	dbfx.Exec(t, `UPDATE "user" SET language = NULL WHERE id = $1`, unsetUser)

	makeAgent := func(name, owner string) string {
		rt := dbfx.Runtime(t, name+" runtime", testutil.Cols{"owner_id": owner, "status": "online"})
		return dbfx.Agent(t, name, rt, testutil.Cols{"owner_id": owner, "visibility": "workspace"})
	}
	leadZH := makeAgent("Kickoff Lead ZH", zhUser)
	leadEN := makeAgent("Kickoff Lead EN", enUser)
	leadUnset := makeAgent("Kickoff Lead Unset", unsetUser)

	readKickoffPrompt := func(sessionID string) string {
		t.Helper()
		var prompt string
		if err := testPool.QueryRow(ctx,
			`SELECT content FROM chat_message WHERE chat_session_id = $1 AND message_kind = $2 ORDER BY created_at DESC LIMIT 1`,
			sessionID, protocol.ChatMessageKindProjectKickoff,
		).Scan(&prompt); err != nil {
			t.Fatalf("load kickoff prompt for session %s: %v", sessionID, err)
		}
		return prompt
	}

	t.Run("Chinese UI member creates English-named description-less project", func(t *testing.T) {
		req := withMemberEvalCtx(t, newRequestAs(zhUser, http.MethodPost, "/api/projects", map[string]any{
			"title":                "Project Phoenix",
			"lead_agent_id":        leadZH,
			"trigger_lead_kickoff": true,
		}), zhUser)
		// Saved user.language='zh-Hans' must beat browser Accept-Language='en-US'.
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")

		var created ProjectResponse
		testutil.Call(t, h.CreateProject, req).Want(http.StatusCreated).JSON(&created)
		cleanupCreatedProject(t, created.ID, created.ChatSessionID)
		if created.ChatSessionID == nil {
			t.Fatal("expected chat session to be created")
		}
		prompt := readKickoffPrompt(*created.ChatSessionID)
		if !strings.Contains(prompt, "Respond in the member's UI language: Simplified Chinese (zh-Hans)") {
			t.Fatalf("expected Simplified Chinese UI language in kickoff prompt, got:\n%s", prompt)
		}
		if strings.Contains(prompt, "same language as the project title/context") {
			t.Fatalf("prompt must not infer language from project title:\n%s", prompt)
		}
	})

	t.Run("English UI member first adopts Chinese-named no-lead project created by Chinese member", func(t *testing.T) {
		createReq := withMemberEvalCtx(t, newRequestAs(zhUser, http.MethodPost, "/api/projects", map[string]any{
			"title": "星河发布计划",
		}), zhUser)
		var created ProjectResponse
		testutil.Call(t, h.CreateProject, createReq).Want(http.StatusCreated).JSON(&created)
		cleanupCreatedProject(t, created.ID, nil)

		adoptReq := withURLParam(withMemberEvalCtx(t, newRequestAs(enUser, http.MethodPut, "/api/projects/"+created.ID, map[string]any{
			"lead_agent_id":        leadEN,
			"trigger_lead_kickoff": true,
		}), enUser), "id", created.ID)
		adoptReq.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")

		var adopted ProjectResponse
		testutil.Call(t, h.UpdateProject, adoptReq).Want(http.StatusOK).JSON(&adopted)
		if adopted.ChatSessionID == nil {
			t.Fatal("expected chat session on adoption")
		}
		cleanupProjectChat(t, *adopted.ChatSessionID)
		prompt := readKickoffPrompt(*adopted.ChatSessionID)
		if !strings.Contains(prompt, "Respond in the member's UI language: English (en)") {
			t.Fatalf("expected adopting member's English UI language in kickoff prompt, got:\n%s", prompt)
		}
	})

	t.Run("member with unset user.language falls back to multica-locale cookie then Accept-Language", func(t *testing.T) {
		req := withMemberEvalCtx(t, newRequestAs(unsetUser, http.MethodPost, "/api/projects", map[string]any{
			"title":                "Cookie Fallback Project",
			"lead_agent_id":        leadUnset,
			"trigger_lead_kickoff": true,
		}), unsetUser)
		req.AddCookie(&http.Cookie{Name: "multica-locale", Value: "zh-Hans"})
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")

		var created ProjectResponse
		testutil.Call(t, h.CreateProject, req).Want(http.StatusCreated).JSON(&created)
		cleanupCreatedProject(t, created.ID, created.ChatSessionID)
		if created.ChatSessionID == nil {
			t.Fatal("expected chat session")
		}
		prompt := readKickoffPrompt(*created.ChatSessionID)
		if !strings.Contains(prompt, "Respond in the member's UI language: Simplified Chinese (zh-Hans)") {
			t.Fatalf("expected cookie locale zh-Hans in kickoff prompt, got:\n%s", prompt)
		}

		reqAL := withMemberEvalCtx(t, newRequestAs(unsetUser, http.MethodPost, "/api/projects", map[string]any{
			"title":                "Accept-Language Fallback Project",
			"lead_agent_id":        leadUnset,
			"trigger_lead_kickoff": true,
		}), unsetUser)
		reqAL.Header.Set("Accept-Language", "ja-JP,ja;q=0.9,en;q=0.8")
		var createdAL ProjectResponse
		testutil.Call(t, h.CreateProject, reqAL).Want(http.StatusCreated).JSON(&createdAL)
		cleanupCreatedProject(t, createdAL.ID, createdAL.ChatSessionID)
		if createdAL.ChatSessionID == nil {
			t.Fatal("expected chat session")
		}
		promptAL := readKickoffPrompt(*createdAL.ChatSessionID)
		if !strings.Contains(promptAL, "Respond in the member's UI language: Japanese (ja)") {
			t.Fatalf("expected Accept-Language locale ja in kickoff prompt, got:\n%s", promptAL)
		}
	})
}

func TestClaimChatTask_ProjectChatMemberLocaleIsolation(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)

	memberZH := createWorkspaceMemberUser(t, "Claim ZH", fmt.Sprintf("claim-zh-%d@example.test", time.Now().UnixNano()))
	memberEN := createWorkspaceMemberUser(t, "Claim EN", fmt.Sprintf("claim-en-%d@example.test", time.Now().UnixNano()))
	memberUnset := createWorkspaceMemberUser(t, "Claim Unset", fmt.Sprintf("claim-unset-%d@example.test", time.Now().UnixNano()))
	dbfx.Exec(t, `UPDATE "user" SET language = 'zh-Hans' WHERE id = $1`, memberZH)
	dbfx.Exec(t, `UPDATE "user" SET language = 'en' WHERE id = $1`, memberEN)
	dbfx.Exec(t, `UPDATE "user" SET language = NULL WHERE id = $1`, memberUnset)

	makeLead := func(name, owner string) (string, string) {
		rt := dbfx.Runtime(t, name+" rt", testutil.Cols{"owner_id": owner, "status": "online"})
		ag := dbfx.Agent(t, name, rt, testutil.Cols{"owner_id": owner, "visibility": "private"})
		return rt, ag
	}
	rtZH, leadZH := makeLead("Claim Lead ZH", memberZH)
	rtEN, leadEN := makeLead("Claim Lead EN", memberEN)
	rtUnset, leadUnset := makeLead("Claim Lead Unset", memberUnset)

	// Member ZH creates English-named project without kickoff.
	var proj ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequestAs(memberZH, http.MethodPost, "/api/projects", map[string]any{
		"title":         "Shared English Project",
		"lead_agent_id": leadZH,
	}), memberZH)).Want(http.StatusCreated).JSON(&proj)
	cleanupCreatedProject(t, proj.ID, proj.ChatSessionID)

	// Member EN and Member Unset each join the same project.
	var projEN ProjectResponse
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequestAs(memberEN, http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": leadEN,
	}), memberEN), "id", proj.ID)).Want(http.StatusOK).JSON(&projEN)
	cleanupProjectChat(t, *projEN.ChatSessionID)

	var projUnset ProjectResponse
	testutil.Call(t, h.UpdateProject, withURLParam(withMemberEvalCtx(t, newRequestAs(memberUnset, http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"lead_agent_id": leadUnset,
	}), memberUnset), "id", proj.ID)).Want(http.StatusOK).JSON(&projUnset)
	cleanupProjectChat(t, *projUnset.ChatSessionID)

	// Also create a regular non-project chat for memberZH on its own agent/runtime.
	rtRegular, leadRegular := makeLead("Claim Regular ZH", memberZH)
	var regularSession ChatSessionResponse
	testutil.Call(t, h.CreateChatSession, withMemberEvalCtx(t, newRequestAs(memberZH, http.MethodPost, "/api/chat/sessions", map[string]any{
		"agent_id": leadRegular,
	}), memberZH)).Want(http.StatusCreated).JSON(&regularSession)
	cleanupProjectChat(t, regularSession.ID)

	sendAndClaim := func(userID, sessionID, runtimeID string) AgentTaskResponse {
		t.Helper()
		wSend := httptest.NewRecorder()
		h.SendChatMessage(wSend, withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodPost, "/api/chat/sessions/"+sessionID+"/messages", map[string]any{
			"content": "hello",
		}), userID), "sessionId", sessionID))
		if wSend.Code != http.StatusCreated {
			t.Fatalf("send chat message in %s = %d: %s", sessionID, wSend.Code, wSend.Body.String())
		}
		var claimResp struct {
			Task *AgentTaskResponse `json:"task"`
		}
		claimReq := withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/claim", nil), userID), "runtimeId", runtimeID)
		testutil.Call(t, h.ClaimTaskByRuntime, claimReq).Want(http.StatusOK).JSON(&claimResp)
		if claimResp.Task == nil {
			t.Fatalf("expected claimed task for runtime %s", runtimeID)
		}
		return *claimResp.Task
	}

	taskZH := sendAndClaim(memberZH, *proj.ChatSessionID, rtZH)
	if !taskZH.IsProjectMainChat || taskZH.ProjectChatMemberLocale != "zh-Hans" {
		t.Fatalf("memberZH claim = (isProjectMain=%v, locale=%q), want (true, zh-Hans)", taskZH.IsProjectMainChat, taskZH.ProjectChatMemberLocale)
	}

	taskEN := sendAndClaim(memberEN, *projEN.ChatSessionID, rtEN)
	if !taskEN.IsProjectMainChat || taskEN.ProjectChatMemberLocale != "en" {
		t.Fatalf("memberEN claim = (isProjectMain=%v, locale=%q), want (true, en)", taskEN.IsProjectMainChat, taskEN.ProjectChatMemberLocale)
	}

	taskUnset := sendAndClaim(memberUnset, *projUnset.ChatSessionID, rtUnset)
	if !taskUnset.IsProjectMainChat || taskUnset.ProjectChatMemberLocale != "" {
		t.Fatalf("memberUnset claim = (isProjectMain=%v, locale=%q), want (true, empty)", taskUnset.IsProjectMainChat, taskUnset.ProjectChatMemberLocale)
	}

	// Ordinary non-project chat must NOT receive project_chat_member_locale.
	taskRegular := sendAndClaim(memberZH, regularSession.ID, rtRegular)
	if taskRegular.IsProjectMainChat || taskRegular.ProjectChatMemberLocale != "" {
		t.Fatalf("regular chat claim = (isProjectMain=%v, locale=%q), want (false, empty)", taskRegular.IsProjectMainChat, taskRegular.ProjectChatMemberLocale)
	}
}
