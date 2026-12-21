package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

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

	member, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
		UserID: parseUUID(userID), WorkspaceID: parseUUID(wsID),
	})
	if err != nil {
		t.Fatalf("load member: %v", err)
	}

	makeReq := func(method, path string, body any) *http.Request {
		req := newRequestAs(userID, method, path, body)
		req.Header.Set("X-Workspace-ID", wsID)
		return req.WithContext(middleware.SetMemberContext(req.Context(), wsID, member))
	}

	var first mikaCompatAgentResponse
	testutil.Call(t, testHandler.CreateMikaAgent, makeReq("POST", "/api/agents/mika", map[string]any{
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

	// Retrying reuses the ordinary agent and the same session.
	var second mikaCompatAgentResponse
	testutil.Call(t, testHandler.CreateMikaAgent, makeReq("POST", "/api/agents/mika", map[string]any{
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
		makeReq("POST", "/api/chat/sessions/"+first.OnboardingSession.ID+"/onboarding", map[string]any{"language": "en"}),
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
