package handler

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/mikamigration"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/skillbundle"
)

func makeCompatReq(t *testing.T, wsID, userID, method, path string, body any) *http.Request {
	t.Helper()
	member, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
		UserID: parseUUID(userID), WorkspaceID: parseUUID(wsID),
	})
	if err != nil {
		t.Fatalf("load member: %v", err)
	}
	req := newRequestAs(userID, method, path, body)
	req.Header.Set("X-Workspace-ID", wsID)
	return req.WithContext(middleware.SetMemberContext(req.Context(), wsID, member))
}

func TestMikaCompatShimCreatesOrdinaryAgentAndNoOpOnboarding(t *testing.T) {
	if testHandler == nil {
		t.Fatal("database-backed handler fixture is required")
	}

	wsID := dbfx.Workspace(t, "Mika Compat Shim WS", "mika-compat-"+uuid.NewString())
	userID := dbfx.User(t, "Mika Compat User", uuid.NewString()+"@multica.test")
	dbfx.Member(t, wsID, userID, "owner")
	fx := testutil.New(testPool, wsID, userID)
	runtimeID := fx.Runtime(t, "Shim Runtime", testutil.Cols{
		"owner_id": userID, "visibility": "private", "status": "online",
	})

	var first mikaCompatAgentResponse
	testutil.Call(t, testHandler.CreateMikaAgent, makeCompatReq(t, wsID, userID, "POST", "/api/agents/mika", map[string]any{
		"runtime_id":    runtimeID,
		"language":      "en",
		"session_title": "Legacy title",
	})).Want(http.StatusCreated).JSON(&first)

	if first.Name != mikaCompatDefaultName {
		t.Fatalf("name = %q, want %q", first.Name, mikaCompatDefaultName)
	}
	if first.OnboardingSession == nil || first.OnboardingSession.ID == "" {
		t.Fatalf("expected onboarding_session in response, got %+v", first.OnboardingSession)
	}
	if !strings.Contains(first.Instructions, "Chief of Staff") {
		t.Fatalf("expected materialized ordinary instructions, got %q", first.Instructions)
	}

	// Verify the DB row is a completely ordinary user agent with system_key NULL.
	var kind string
	var sysKey *string
	if err := testPool.QueryRow(context.Background(),
		`SELECT kind, system_key FROM agent WHERE id = $1`, first.ID,
	).Scan(&kind, &sysKey); err != nil {
		t.Fatalf("query created agent: %v", err)
	}
	if kind != "user" || sysKey != nil {
		t.Fatalf("agent row = (kind=%q, system_key=%v), want (user, NULL)", kind, sysKey)
	}

	// Retrying reuses the ordinary agent and the same blank session.
	var second mikaCompatAgentResponse
	testutil.Call(t, testHandler.CreateMikaAgent, makeCompatReq(t, wsID, userID, "POST", "/api/agents/mika", map[string]any{
		"runtime_id": runtimeID,
		"language":   "zh",
	})).Want(http.StatusOK).JSON(&second)
	if second.ID != first.ID {
		t.Fatalf("retry created a second agent: first=%s second=%s", first.ID, second.ID)
	}
	if second.OnboardingSession == nil || second.OnboardingSession.ID != first.OnboardingSession.ID {
		t.Fatalf("retry did not reuse session: first=%+v second=%+v", first.OnboardingSession, second.OnboardingSession)
	}

	// StartMikaOnboarding is a clean no-op that writes zero chat_message rows.
	onboardReq := testutil.WithURLParams(
		makeCompatReq(t, wsID, userID, "POST", "/api/chat/sessions/"+first.OnboardingSession.ID+"/onboarding", map[string]any{"language": "en"}),
		"sessionId", first.OnboardingSession.ID,
	)
	var onboardResp startMikaCompatOnboardingResponse
	testutil.Call(t, testHandler.StartMikaOnboarding, onboardReq).Want(http.StatusOK).JSON(&onboardResp)
	if onboardResp.Started {
		t.Fatal("expected legacy StartMikaOnboarding shim to return started=false")
	}
	if got := fx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id = $1`, first.OnboardingSession.ID); got != 0 {
		t.Fatalf("legacy StartMikaOnboarding wrote %d message(s), want 0", got)
	}
}

func TestMikaCompatShimDoesNotTakeOverHistoryOrCustomAgentAndSerializesConcurrentRetries(t *testing.T) {
	if testHandler == nil {
		t.Fatal("database-backed handler fixture is required")
	}

	t.Run("does not take over historical conversation on same-named Mika", func(t *testing.T) {
		wsID := dbfx.Workspace(t, "Mika History WS", "mika-hist-"+uuid.NewString())
		userID := dbfx.User(t, "Mika History User", uuid.NewString()+"@multica.test")
		dbfx.Member(t, wsID, userID, "owner")
		fx := testutil.New(testPool, wsID, userID)
		runtimeID := fx.Runtime(t, "History Runtime", testutil.Cols{
			"owner_id": userID, "visibility": "private", "status": "online",
		})

		// Seed a graduated ordinary Mika with a historical non-empty conversation.
		existingAgentID := fx.Agent(t, "Mika", runtimeID, testutil.Cols{
			"instructions":    mikamigration.ComposeGraduatedInstructions("Mika", ""),
			"visibility":      "workspace",
			"permission_mode": "public_to",
		})
		fx.Exec(t,
			`INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by) VALUES ($1, 'workspace', $2, $3)`,
			existingAgentID, wsID, userID,
		)
		historicalSessionID := fx.ChatSession(t, existingAgentID)
		fx.Exec(t, `UPDATE chat_session SET explicitly_created_at = now() WHERE id = $1`, historicalSessionID)
		fx.Exec(t,
			`INSERT INTO chat_message (chat_session_id, role, content, message_kind) VALUES ($1, 'user', 'Existing conversation', 'message')`,
			historicalSessionID,
		)

		var resp mikaCompatAgentResponse
		testutil.Call(t, testHandler.CreateMikaAgent, makeCompatReq(t, wsID, userID, "POST", "/api/agents/mika", map[string]any{
			"runtime_id": runtimeID,
			"language":   "en",
		})).Want(http.StatusOK).JSON(&resp)

		if resp.OnboardingSession == nil || resp.OnboardingSession.ID == "" {
			t.Fatalf("expected blank onboarding session, got %+v", resp.OnboardingSession)
		}
		if resp.OnboardingSession.ID == historicalSessionID {
			t.Fatalf("compat shim hijacked historical non-empty session %s", historicalSessionID)
		}
		if got := fx.Count(t, `SELECT count(*) FROM chat_message WHERE chat_session_id = $1`, resp.OnboardingSession.ID); got != 0 {
			t.Fatalf("new onboarding session is not empty: %d messages", got)
		}
	})

	t.Run("does not hijack unrelated custom agent named Mika", func(t *testing.T) {
		wsID := dbfx.Workspace(t, "Custom Mika WS", "mika-custom-"+uuid.NewString())
		userID := dbfx.User(t, "Custom Mika User", uuid.NewString()+"@multica.test")
		dbfx.Member(t, wsID, userID, "owner")
		fx := testutil.New(testPool, wsID, userID)
		rt1 := fx.Runtime(t, "Selected Runtime", testutil.Cols{"owner_id": userID, "status": "online"})
		rt2 := fx.Runtime(t, "Other Runtime", testutil.Cols{"owner_id": userID, "status": "online"})

		customMikaID := fx.Agent(t, "Mika", rt2, testutil.Cols{
			"instructions":    "You are a dedicated SQL reviewer.",
			"visibility":      "workspace",
			"permission_mode": "public_to",
		})
		customSessionID := fx.ChatSession(t, customMikaID)
		fx.Exec(t, `UPDATE chat_session SET explicitly_created_at = now() WHERE id = $1`, customSessionID)
		fx.Exec(t,
			`INSERT INTO chat_message (chat_session_id, role, content, message_kind) VALUES ($1, 'user', 'Check index', 'message')`,
			customSessionID,
		)

		var resp mikaCompatAgentResponse
		testutil.Call(t, testHandler.CreateMikaAgent, makeCompatReq(t, wsID, userID, "POST", "/api/agents/mika", map[string]any{
			"runtime_id": rt1,
			"language":   "en",
		})).Want(http.StatusCreated).JSON(&resp)

		if resp.ID == customMikaID {
			t.Fatalf("compat shim hijacked unrelated custom agent %s on another runtime", customMikaID)
		}
		if resp.RuntimeID != rt1 {
			t.Fatalf("compat shim bound runtime %q, want selected %q", resp.RuntimeID, rt1)
		}
		if resp.Name != "Mika 2" {
			t.Fatalf("compat shim name = %q, want %q", resp.Name, "Mika 2")
		}
		if resp.OnboardingSession == nil || resp.OnboardingSession.ID == customSessionID {
			t.Fatalf("compat shim returned invalid or hijacked session: %+v", resp.OnboardingSession)
		}
	})

	t.Run("concurrent retries converge on one agent and one blank session", func(t *testing.T) {
		wsID := dbfx.Workspace(t, "Mika Concurrency WS", "mika-conc-"+uuid.NewString())
		userID := dbfx.User(t, "Mika Concurrency User", uuid.NewString()+"@multica.test")
		dbfx.Member(t, wsID, userID, "owner")
		fx := testutil.New(testPool, wsID, userID)
		runtimeID := fx.Runtime(t, "Concurrency Runtime", testutil.Cols{
			"owner_id": userID, "visibility": "private", "status": "online",
		})

		const callers = 4
		start := make(chan struct{})
		results := make([]mikaCompatAgentResponse, callers)
		statuses := make([]int, callers)
		var wg sync.WaitGroup
		wg.Add(callers)
		for i := range callers {
			go func(idx int) {
				defer wg.Done()
				<-start
				rec := testutil.Call(t, testHandler.CreateMikaAgent, makeCompatReq(t, wsID, userID, "POST", "/api/agents/mika", map[string]any{
					"runtime_id": runtimeID,
					"language":   "en",
				}))
				statuses[idx] = rec.Code
				rec.JSON(&results[idx])
			}(i)
		}
		close(start)
		wg.Wait()

		wantAgentID := results[0].ID
		wantSessionID := ""
		if results[0].OnboardingSession != nil {
			wantSessionID = results[0].OnboardingSession.ID
		}
		if wantAgentID == "" || wantSessionID == "" {
			t.Fatalf("first concurrent call returned empty ids: %+v", results[0])
		}
		for i := range callers {
			if statuses[i] != http.StatusCreated && statuses[i] != http.StatusOK {
				t.Fatalf("caller %d status = %d, want 201 or 200", i, statuses[i])
			}
			if results[i].ID != wantAgentID {
				t.Fatalf("caller %d got agent %s, want %s", i, results[i].ID, wantAgentID)
			}
			if results[i].OnboardingSession == nil || results[i].OnboardingSession.ID != wantSessionID {
				t.Fatalf("caller %d got session %+v, want %s", i, results[i].OnboardingSession, wantSessionID)
			}
		}
		if got := fx.Count(t, `SELECT count(*) FROM agent WHERE workspace_id = $1 AND archived_at IS NULL`, wsID); got != 1 {
			t.Fatalf("concurrent retries left %d active agents, want 1", got)
		}
		if got := fx.Count(t, `SELECT count(*) FROM chat_session WHERE workspace_id = $1 AND creator_id = $2`, wsID, userID); got != 1 {
			t.Fatalf("concurrent retries left %d visible sessions, want 1", got)
		}
	})
}

func TestMikaCompatShimRequiresChatOwnerAccess(t *testing.T) {
	if testHandler == nil {
		t.Fatal("database-backed handler fixture is required")
	}

	wsID := dbfx.Workspace(t, "Mika Owner Gate WS", "mika-owner-gate-"+uuid.NewString())
	ownerID := dbfx.User(t, "Runtime Owner", uuid.NewString()+"@multica.test")
	otherHumanID := dbfx.User(t, "Other Human", uuid.NewString()+"@multica.test")
	dbfx.Member(t, wsID, ownerID, "owner")
	dbfx.Member(t, wsID, otherHumanID, "member")
	fx := testutil.New(testPool, wsID, ownerID)
	runtimeID := fx.Runtime(t, "Owner Runtime", testutil.Cols{"owner_id": ownerID, "status": "online"})
	workerAgentID := fx.Agent(t, "Worker", runtimeID)

	// Simulate an agent task token running on ownerID's runtime whose human
	// originator is otherHumanID (not ownerID). CreateMikaAgent must enforce
	// requireChatOwnerAccess just like CreateChatSession.
	taskID := uuid.NewString()
	fx.Exec(t, `
		INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, initiator_user_id, originator_user_id, accountable_user_id)
		VALUES ($1, $2, $3, 'running', 0, $4, $4, $4)`,
		taskID, workerAgentID, runtimeID, otherHumanID,
	)

	req := makeCompatReq(t, wsID, ownerID, "POST", "/api/agents/mika", map[string]any{
		"runtime_id": runtimeID,
		"language":   "en",
	})
	req.Header.Set("X-Actor-Source", "task_token")
	req.Header.Set("X-Task-ID", taskID)
	req.Header.Set("X-Agent-ID", workerAgentID)

	testutil.Call(t, testHandler.CreateMikaAgent, req).Want(http.StatusForbidden)
	if got := fx.Count(t, `SELECT count(*) FROM chat_session WHERE workspace_id = $1`, wsID); got != 0 {
		t.Fatalf("unauthorized task token created %d chat sessions, want 0", got)
	}
}

func TestRollingUpgradeHidesLateKickoffAndPreservesUndrainedMika(t *testing.T) {
	if testHandler == nil {
		t.Fatal("database-backed handler fixture is required")
	}

	wsID := dbfx.Workspace(t, "Rolling Upgrade WS", "mika-rolling-"+uuid.NewString())
	userID := dbfx.User(t, "Rolling Upgrade User", uuid.NewString()+"@multica.test")
	dbfx.Member(t, wsID, userID, "owner")
	fx := testutil.New(testPool, wsID, userID)
	runtimeID := fx.Runtime(t, "Rolling Runtime", testutil.Cols{"owner_id": userID, "status": "online"})

	// 1. Graduated agent (system_key IS NULL) receives a late-committed hidden
	// onboarding_kickoff and onboarding_opening after migration 954.
	graduatedID := fx.Agent(t, "Mika", runtimeID, testutil.Cols{
		"instructions":    mikamigration.ComposeGraduatedInstructions("Mika", ""),
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})
	sessionID := fx.ChatSession(t, graduatedID)
	fx.Exec(t, `UPDATE chat_session SET explicitly_created_at = now() WHERE id = $1`, sessionID)
	fx.Exec(t, `
		INSERT INTO chat_message (chat_session_id, role, content, message_kind, created_at) VALUES
		($1, 'user', 'SECRET INTERNAL ONBOARDING PROMPT', 'onboarding_kickoff', now() - interval '3 seconds'),
		($1, 'assistant', 'Welcome aboard!', 'onboarding_opening', now() - interval '2 seconds'),
		($1, 'user', 'Hello Mika', 'message', now() - interval '1 second')`,
		sessionID,
	)

	// Ordinary list must hide onboarding_kickoff and normalize onboarding_opening.
	var listResp []ChatMessageResponse
	testutil.Call(t, testHandler.ListChatMessages, testutil.WithURLParams(
		makeCompatReq(t, wsID, userID, "GET", "/api/chat/sessions/"+sessionID+"/messages", nil),
		"sessionId", sessionID,
	)).Want(http.StatusOK).JSON(&listResp)
	if len(listResp) != 2 {
		t.Fatalf("ListChatMessages returned %d messages, want 2 (kickoff hidden): %+v", len(listResp), listResp)
	}
	for _, m := range listResp {
		if strings.Contains(m.Content, "SECRET INTERNAL ONBOARDING PROMPT") {
			t.Fatalf("ListChatMessages leaked hidden onboarding_kickoff: %+v", m)
		}
	}
	if listResp[0].Content != "Welcome aboard!" || listResp[0].MessageKind != "message" {
		t.Fatalf("unexpected opening row in ListChatMessages: %+v", listResp[0])
	}

	// Paginated list must also hide onboarding_kickoff without distorting page size.
	var pageResp ChatMessagesPageResponse
	testutil.Call(t, testHandler.ListChatMessagesPage, testutil.WithURLParams(
		makeCompatReq(t, wsID, userID, "GET", "/api/chat/sessions/"+sessionID+"/messages/page?limit=2", nil),
		"sessionId", sessionID,
	)).Want(http.StatusOK).JSON(&pageResp)
	if len(pageResp.Messages) != 2 || pageResp.HasMore {
		t.Fatalf("ListChatMessagesPage = (len=%d, has_more=%v), want (2, false): %+v", len(pageResp.Messages), pageResp.HasMore, pageResp.Messages)
	}
	for _, m := range pageResp.Messages {
		if strings.Contains(m.Content, "SECRET INTERNAL ONBOARDING PROMPT") {
			t.Fatalf("ListChatMessagesPage leaked hidden onboarding_kickoff: %+v", m)
		}
	}

	// 2. Un-drained legacy Mika created by an old pod during rolling deploy
	// serves materialized instructions on read and clears system_key if edited.
	undrainedID := fx.Agent(t, "Mika Legacy", runtimeID, testutil.Cols{
		"instructions":    "",
		"kind":            "user",
		"system_key":      "mika",
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})

	var agentResp AgentResponse
	testutil.Call(t, testHandler.GetAgent, testutil.WithURLParams(
		makeCompatReq(t, wsID, userID, "GET", "/api/agents/"+undrainedID, nil),
		"id", undrainedID,
	)).Want(http.StatusOK).JSON(&agentResp)
	if !strings.HasPrefix(agentResp.Instructions, "You are Mika Legacy, the Chief of Staff for a Multica workspace.") {
		t.Fatalf("GetAgent on undrained legacy Mika returned %q, want materialized instructions", agentResp.Instructions)
	}

	// Editing instructions clears system_key so a subsequent drain pass cannot
	// double-prepend Chief of Staff instructions.
	var updated AgentResponse
	testutil.Call(t, testHandler.UpdateAgent, testutil.WithURLParams(
		makeCompatReq(t, wsID, userID, "PATCH", "/api/agents/"+undrainedID, map[string]any{
			"instructions": "Edited full prompt",
		}),
		"id", undrainedID,
	)).Want(http.StatusOK).JSON(&updated)
	if updated.Instructions != "Edited full prompt" {
		t.Fatalf("updated instructions = %q, want %q", updated.Instructions, "Edited full prompt")
	}
	var sysKey *string
	if err := testPool.QueryRow(context.Background(), `SELECT system_key FROM agent WHERE id = $1`, undrainedID).Scan(&sysKey); err != nil {
		t.Fatal(err)
	}
	if sysKey != nil {
		t.Fatalf("UpdateAgent left system_key=%q on edited undrained Mika, want NULL", *sysKey)
	}
}

func TestResolveTaskSkillBundlesServesRetiredMulticaOnboarding(t *testing.T) {
	if testHandler == nil {
		t.Fatal("database-backed handler fixture is required")
	}

	wsID := dbfx.Workspace(t, "Retired Skill Resolve WS", "mika-skill-resolve-"+uuid.NewString())
	userID := dbfx.User(t, "Retired Skill User", uuid.NewString()+"@multica.test")
	dbfx.Member(t, wsID, userID, "owner")
	fx := testutil.New(testPool, wsID, userID)
	runtimeID := fx.Runtime(t, "Resolve Runtime", testutil.Cols{"owner_id": userID, "status": "online"})
	agentID := fx.Agent(t, "Assistant", runtimeID)
	sessionID := fx.ChatSession(t, agentID)

	taskID := uuid.NewString()
	fx.Exec(t, `
		INSERT INTO agent_task_queue (id, agent_id, runtime_id, chat_session_id, status, priority, initiator_user_id, originator_user_id, accountable_user_id)
		VALUES ($1, $2, $3, $4, 'dispatched', 0, $5, $5, $5)`,
		taskID, agentID, runtimeID, sessionID, userID,
	)

	req := makeCompatReq(t, wsID, userID, "POST",
		"/api/daemon/runtimes/"+runtimeID+"/tasks/"+taskID+"/skill-bundles/resolve",
		map[string]any{
			"skills": []map[string]any{
				{
					"source": skillbundle.SourceBuiltin,
					"id":     service.BuiltinSkillID("multica-onboarding"),
					"hash":   "stale-pre-deploy-hash",
				},
			},
		},
	)
	req = testutil.WithURLParams(req, "runtimeId", runtimeID, "taskId", taskID)

	var resp struct {
		Bundles []service.AgentSkillData `json:"bundles"`
	}
	testutil.Call(t, testHandler.ResolveTaskSkillBundles, req).Want(http.StatusOK).JSON(&resp)
	if len(resp.Bundles) != 1 {
		t.Fatalf("resolved %d bundles, want 1", len(resp.Bundles))
	}
	got := resp.Bundles[0]
	if got.Source != skillbundle.SourceBuiltin || got.ID != service.BuiltinSkillID("multica-onboarding") || got.Hash == "" {
		t.Fatalf("unexpected resolved retired onboarding bundle: %+v", got)
	}
}

func TestCreateChatSessionReuseIfEmptyAndProjectExclusion(t *testing.T) {
	if testHandler == nil {
		t.Fatal("database-backed handler fixture is required")
	}

	wsID := dbfx.Workspace(t, "Reuse Chat Session WS", "chat-reuse-"+uuid.NewString())
	userID := dbfx.User(t, "Reuse Chat User", uuid.NewString()+"@multica.test")
	dbfx.Member(t, wsID, userID, "owner")
	fx := testutil.New(testPool, wsID, userID)
	runtimeID := fx.Runtime(t, "Reuse Runtime", testutil.Cols{"owner_id": userID, "status": "online"})
	agentID := fx.Agent(t, "Assistant", runtimeID, testutil.Cols{
		"instructions":    mikamigration.ComposeGraduatedInstructions("Mika", ""),
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})
	fx.Exec(t,
		`INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by) VALUES ($1, 'workspace', $2, $3)`,
		agentID, wsID, userID,
	)

	// 1. Seed an empty active chat session bound to a project. Neither
	// CreateChatSession(reuse_if_empty=true) nor POST /api/agents/mika may reuse it.
	projectID := fx.Project(t, "Alpha Project")
	projectSessionID := fx.ChatSession(t, agentID)
	fx.Exec(t, `UPDATE chat_session SET explicitly_created_at = now(), project_id = $2 WHERE id = $1`, projectSessionID, projectID)

	// Combining reuse_if_empty with project_id is rejected explicitly.
	testutil.Call(t, testHandler.CreateChatSession, makeCompatReq(t, wsID, userID, "POST", "/api/chat/sessions", map[string]any{
		"agent_id":       agentID,
		"project_id":     projectID,
		"reuse_if_empty": true,
	})).Want(http.StatusBadRequest)

	// 2. Concurrent onboarding tabs with reuse_if_empty=true converge on ONE
	// brand-new non-project blank session (never reusing projectSessionID).
	const tabs = 4
	start := make(chan struct{})
	sessions := make([]ChatSessionResponse, tabs)
	statuses := make([]int, tabs)
	var wg sync.WaitGroup
	wg.Add(tabs)
	for i := range tabs {
		go func(idx int) {
			defer wg.Done()
			<-start
			rec := testutil.Call(t, testHandler.CreateChatSession, makeCompatReq(t, wsID, userID, "POST", "/api/chat/sessions", map[string]any{
				"agent_id":       agentID,
				"reuse_if_empty": true,
			}))
			statuses[idx] = rec.Code
			rec.JSON(&sessions[idx])
		}(i)
	}
	close(start)
	wg.Wait()

	wantSessionID := sessions[0].ID
	if wantSessionID == "" {
		t.Fatalf("first reuse_if_empty call returned empty session id: %+v", sessions[0])
	}
	if wantSessionID == projectSessionID {
		t.Fatalf("reuse_if_empty reused project-scoped empty session %s", projectSessionID)
	}
	createdCount := 0
	for i := range tabs {
		if statuses[i] == http.StatusCreated {
			createdCount++
		} else if statuses[i] != http.StatusOK {
			t.Fatalf("tab %d status = %d, want 201 or 200", i, statuses[i])
		}
		if sessions[i].ID != wantSessionID {
			t.Fatalf("tab %d got session %s, want %s", i, sessions[i].ID, wantSessionID)
		}
		if sessions[i].ProjectID != nil {
			t.Fatalf("tab %d returned project-scoped session %+v", i, sessions[i])
		}
	}
	if createdCount != 1 {
		t.Fatalf("expected exactly 1 tab to create (201), got %d (statuses=%v)", createdCount, statuses)
	}
	if got := fx.Count(t, `SELECT count(*) FROM chat_session WHERE workspace_id = $1 AND creator_id = $2 AND project_id IS NULL`, wsID, userID); got != 1 {
		t.Fatalf("concurrent reuse_if_empty left %d non-project sessions, want 1", got)
	}

	// 3. Ordinary "New Chat" (reuse_if_empty omitted/false) still creates a
	// distinct blank session alongside the existing one.
	var secondBlank ChatSessionResponse
	testutil.Call(t, testHandler.CreateChatSession, makeCompatReq(t, wsID, userID, "POST", "/api/chat/sessions", map[string]any{
		"agent_id": agentID,
	})).Want(http.StatusCreated).JSON(&secondBlank)
	if secondBlank.ID == "" || secondBlank.ID == wantSessionID {
		t.Fatalf("ordinary CreateChatSession did not open a second session: got=%q first=%q", secondBlank.ID, wantSessionID)
	}

	// 4. Legacy POST /api/agents/mika also skips an empty project-scoped session.
	mikaAgentID := fx.Agent(t, "Mika", runtimeID, testutil.Cols{
		"instructions":    mikamigration.ComposeGraduatedInstructions("Mika", ""),
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})
	fx.Exec(t,
		`INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by) VALUES ($1, 'workspace', $2, $3)`,
		mikaAgentID, wsID, userID,
	)
	mikaProjectSessionID := fx.ChatSession(t, mikaAgentID)
	fx.Exec(t, `UPDATE chat_session SET explicitly_created_at = now(), project_id = $2 WHERE id = $1`, mikaProjectSessionID, projectID)

	var compatResp mikaCompatAgentResponse
	testutil.Call(t, testHandler.CreateMikaAgent, makeCompatReq(t, wsID, userID, "POST", "/api/agents/mika", map[string]any{
		"runtime_id": runtimeID,
		"language":   "en",
	})).Want(http.StatusOK).JSON(&compatResp)
	if compatResp.OnboardingSession == nil || compatResp.OnboardingSession.ID == "" {
		t.Fatalf("compat shim returned empty session: %+v", compatResp.OnboardingSession)
	}
	if compatResp.OnboardingSession.ID == mikaProjectSessionID {
		t.Fatalf("compat shim reused project-scoped empty session %s", mikaProjectSessionID)
	}
	if compatResp.OnboardingSession.ProjectID != nil {
		t.Fatalf("compat shim returned session with project_id=%v, want nil", compatResp.OnboardingSession.ProjectID)
	}
}

func TestRollingUpgradeTaskClaimAndRetryExcludeAdoptedOnboardingKickoff(t *testing.T) {
	if testHandler == nil {
		t.Fatal("database-backed handler fixture is required")
	}

	wsID := dbfx.Workspace(t, "Kickoff Input Exclusion WS", "mika-input-excl-"+uuid.NewString())
	userID := dbfx.User(t, "Kickoff Input User", uuid.NewString()+"@multica.test")
	dbfx.Member(t, wsID, userID, "owner")
	fx := testutil.New(testPool, wsID, userID)
	runtimeID := fx.Runtime(t, "Input Exclusion Runtime", testutil.Cols{"owner_id": userID, "status": "online"})
	agentID := fx.Agent(t, "Mika", runtimeID, testutil.Cols{
		"instructions":    mikamigration.ComposeGraduatedInstructions("Mika", ""),
		"visibility":      "workspace",
		"permission_mode": "public_to",
	})
	sessionID := fx.ChatSession(t, agentID)
	fx.Exec(t, `UPDATE chat_session SET explicitly_created_at = now() WHERE id = $1`, sessionID)

	// Simulate an old server pod that adopted a hidden onboarding_kickoff row
	// alongside the member's first real message onto rootTaskID before drain.
	rootTaskID := uuid.NewString()
	fx.Exec(t, `
		INSERT INTO agent_task_queue (
			id, agent_id, runtime_id, chat_session_id, chat_input_task_id,
			status, priority, initiator_user_id, originator_user_id, accountable_user_id
		) VALUES ($1, $2, $3, $4, $1, 'queued', 0, $5, $5, $5)`,
		rootTaskID, agentID, runtimeID, sessionID, userID,
	)
	fx.Exec(t, `
		INSERT INTO chat_message (chat_session_id, role, content, task_id, message_kind, created_at) VALUES
		($1, 'user', 'LOAD RETIRED multica-onboarding SKILL NOW', $2, 'onboarding_kickoff', now() - interval '2 seconds'),
		($1, 'user', 'Build our roadmap', $2, 'message', now() - interval '1 second')`,
		sessionID, rootTaskID,
	)

	// Direct query used by claim and retry must exclude onboarding_kickoff.
	inputs, err := testHandler.Queries.ListChatInputMessages(context.Background(), parseUUID(rootTaskID))
	if err != nil {
		t.Fatalf("ListChatInputMessages: %v", err)
	}
	if len(inputs) != 1 || inputs[0].Content != "Build our roadmap" {
		t.Fatalf("ListChatInputMessages returned %+v, want only real member message", inputs)
	}

	// Claim the root task on the new server before drain runs.
	var claimResp struct {
		Task struct {
			ID          string `json:"id"`
			ChatMessage string `json:"chat_message"`
		} `json:"task"`
	}
	claimReq := testutil.WithURLParams(
		makeCompatReq(t, wsID, userID, "POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", map[string]any{}),
		"runtimeId", runtimeID,
	)
	testutil.Call(t, testHandler.ClaimTaskByRuntime, claimReq).Want(http.StatusOK).JSON(&claimResp)
	if claimResp.Task.ID != rootTaskID {
		t.Fatalf("claimed task %q, want %q", claimResp.Task.ID, rootTaskID)
	}
	if strings.Contains(claimResp.Task.ChatMessage, "multica-onboarding") || strings.TrimSpace(claimResp.Task.ChatMessage) != "Build our roadmap" {
		t.Fatalf("initial claim leaked hidden kickoff into chat_message: %q", claimResp.Task.ChatMessage)
	}

	// Mark root task failed and enqueue an auto-retry child sharing
	// chat_input_task_id = rootTaskID; claiming the retry must also exclude
	// the hidden onboarding_kickoff row.
	fx.Exec(t, `UPDATE agent_task_queue SET status = 'failed', completed_at = now() WHERE id = $1`, rootTaskID)
	retryTaskID := uuid.NewString()
	fx.Exec(t, `
		INSERT INTO agent_task_queue (
			id, agent_id, runtime_id, chat_session_id, chat_input_task_id, parent_task_id,
			status, priority, initiator_user_id, originator_user_id, accountable_user_id
		) VALUES ($1, $2, $3, $4, $5, $5, 'queued', 0, $6, $6, $6)`,
		retryTaskID, agentID, runtimeID, sessionID, rootTaskID, userID,
	)

	var retryClaimResp struct {
		Task struct {
			ID          string `json:"id"`
			ChatMessage string `json:"chat_message"`
		} `json:"task"`
	}
	retryClaimReq := testutil.WithURLParams(
		makeCompatReq(t, wsID, userID, "POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", map[string]any{}),
		"runtimeId", runtimeID,
	)
	testutil.Call(t, testHandler.ClaimTaskByRuntime, retryClaimReq).Want(http.StatusOK).JSON(&retryClaimResp)
	if retryClaimResp.Task.ID != retryTaskID {
		t.Fatalf("claimed retry task %q, want %q", retryClaimResp.Task.ID, retryTaskID)
	}
	if strings.Contains(retryClaimResp.Task.ChatMessage, "multica-onboarding") || strings.TrimSpace(retryClaimResp.Task.ChatMessage) != "Build our roadmap" {
		t.Fatalf("retry claim leaked hidden kickoff into chat_message: %q", retryClaimResp.Task.ChatMessage)
	}
}
