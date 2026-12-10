package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func TestGetCurrentTask_RejectsNonTaskCredentials(t *testing.T) {
	// Human session / non-task request without TaskRun context must be rejected.
	req := asUser(newRequest(http.MethodGet, "/api/tasks/current", nil), testUserID)
	testutil.Call(t, testHandler.GetCurrentTask, req).Want(http.StatusForbidden)

	// Spoofed X-Actor-Source header without server-populated TaskRun context must also be rejected.
	spoofed := testutil.WithHeaders(
		asUser(newRequest(http.MethodGet, "/api/tasks/current", nil), testUserID),
		"X-Actor-Source", "task_token",
		"X-Task-ID", uuid.NewString(),
		"X-Workspace-ID", testWorkspaceID,
		"X-Agent-ID", uuid.NewString(),
	)
	testutil.Call(t, testHandler.GetCurrentTask, spoofed).Want(http.StatusForbidden)
}

func TestGetCurrentTask_SharedRuntimeOriginator(t *testing.T) {
	suffix := uuid.NewString()[:8]
	ownerEmail := "task-current-owner-" + suffix + "@example.test"
	ownerName := "Runtime Owner"
	ownerID := dbfx.User(t, ownerName, ownerEmail)
	dbfx.Member(t, testWorkspaceID, ownerID, "member")

	originatorEmail := "task-current-originator-" + suffix + "@example.test"
	originatorName := "Task Originator"
	originatorID := dbfx.User(t, originatorName, originatorEmail)
	dbfx.Member(t, testWorkspaceID, originatorID, "member")

	runtimeID := dbfx.Runtime(t, "task-current runtime "+suffix, testutil.Cols{"owner_id": ownerID})
	agentID := dbfx.Agent(t, "task-current agent "+suffix, runtimeID, testutil.Cols{"owner_id": ownerID})
	issueID := dbfx.Issue(t, "task-current issue "+suffix)
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id":            issueID,
		"runtime_id":          runtimeID,
		"status":              "running",
		"originator_user_id":  originatorID,
		"accountable_user_id": originatorID,
	})

	rawToken := "mat_test_current_" + suffix
	if _, err := testHandler.Queries.CreateTaskToken(context.Background(), db.CreateTaskTokenParams{
		ID:          dbid.NewV7(),
		TokenHash:   auth.HashToken(rawToken),
		TaskID:      parseUUID(taskID),
		AgentID:     parseUUID(agentID),
		WorkspaceID: parseUUID(testWorkspaceID),
		UserID:      parseUUID(ownerID),
		ExpiresAt:   pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
	}); err != nil {
		t.Fatalf("CreateTaskToken: %v", err)
	}
	dbfx.Cleanup(t, `DELETE FROM task_token WHERE task_id = $1`, taskID)

	protected := middleware.Auth(testHandler.Queries, nil, nil)(http.HandlerFunc(testHandler.GetCurrentTask))
	// Supply forged X-Task-ID and X-Agent-ID headers to verify Auth overrides them from the token.
	req := testutil.WithHeaders(
		newRequest(http.MethodGet, "/api/tasks/current", nil),
		"Authorization", "Bearer "+rawToken,
		"X-Task-ID", uuid.NewString(),
		"X-Agent-ID", uuid.NewString(),
	)

	var got CurrentTaskResponse
	testutil.Call(t, protected.ServeHTTP, req).Want(http.StatusOK).JSON(&got)

	if got.TaskID != taskID || got.WorkspaceID != testWorkspaceID || got.AgentID != agentID {
		t.Fatalf("binding = (%s, %s, %s), want (%s, %s, %s)",
			got.TaskID, got.WorkspaceID, got.AgentID, taskID, testWorkspaceID, agentID)
	}
	if got.Status != "running" || got.Kind != "direct" {
		t.Fatalf("status/kind = (%q, %q), want (running, direct)", got.Status, got.Kind)
	}
	if got.RuntimeOwner == nil || got.RuntimeOwner.ID != ownerID || got.RuntimeOwner.Email != ownerEmail || got.RuntimeOwner.Name != ownerName {
		t.Fatalf("runtime_owner = %+v, want owner (%s, %s)", got.RuntimeOwner, ownerID, ownerEmail)
	}
	if got.AgentOwner == nil || got.AgentOwner.ID != ownerID || got.AgentOwner.Email != ownerEmail {
		t.Fatalf("agent_owner = %+v, want owner (%s, %s)", got.AgentOwner, ownerID, ownerEmail)
	}
	if got.Originator == nil || got.Originator.ID != originatorID || got.Originator.Email != originatorEmail || got.Originator.Name != originatorName {
		t.Fatalf("originator = %+v, want originator (%s, %s)", got.Originator, originatorID, originatorEmail)
	}
	if got.Accountable == nil || got.Accountable.ID != originatorID || got.Accountable.Email != originatorEmail {
		t.Fatalf("accountable = %+v, want accountable (%s, %s)", got.Accountable, originatorID, originatorEmail)
	}
}

func TestGetCurrentTask_UnattendedRunNilOriginator(t *testing.T) {
	suffix := uuid.NewString()[:8]
	ownerEmail := "task-current-auto-owner-" + suffix + "@example.test"
	ownerID := dbfx.User(t, "Auto Owner", ownerEmail)
	dbfx.Member(t, testWorkspaceID, ownerID, "member")

	runtimeID := dbfx.Runtime(t, "task-current auto runtime "+suffix, testutil.Cols{"owner_id": ownerID})
	agentID := dbfx.Agent(t, "task-current auto agent "+suffix, runtimeID, testutil.Cols{"owner_id": ownerID})
	issueID := dbfx.Issue(t, "task-current auto issue "+suffix)
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id":            issueID,
		"runtime_id":          runtimeID,
		"status":              "running",
		"originator_user_id":  nil,
		"accountable_user_id": ownerID,
	})

	rawToken := "mat_test_current_auto_" + suffix
	if _, err := testHandler.Queries.CreateTaskToken(context.Background(), db.CreateTaskTokenParams{
		ID:          dbid.NewV7(),
		TokenHash:   auth.HashToken(rawToken),
		TaskID:      parseUUID(taskID),
		AgentID:     parseUUID(agentID),
		WorkspaceID: parseUUID(testWorkspaceID),
		UserID:      parseUUID(ownerID),
		ExpiresAt:   pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
	}); err != nil {
		t.Fatalf("CreateTaskToken: %v", err)
	}
	dbfx.Cleanup(t, `DELETE FROM task_token WHERE task_id = $1`, taskID)

	protected := middleware.Auth(testHandler.Queries, nil, nil)(http.HandlerFunc(testHandler.GetCurrentTask))
	req := testutil.WithHeaders(
		newRequest(http.MethodGet, "/api/tasks/current", nil),
		"Authorization", "Bearer "+rawToken,
	)

	var got CurrentTaskResponse
	testutil.Call(t, protected.ServeHTTP, req).Want(http.StatusOK).JSON(&got)

	if got.Originator != nil {
		t.Fatalf("originator = %+v, want nil for unattended run", got.Originator)
	}
	if got.Accountable == nil || got.Accountable.ID != ownerID || got.Accountable.Email != ownerEmail {
		t.Fatalf("accountable = %+v, want (%s, %s)", got.Accountable, ownerID, ownerEmail)
	}
}

func TestGetCurrentTask_RejectsInvalidAndHumanPAT(t *testing.T) {
	protected := middleware.Auth(testHandler.Queries, nil, nil)(http.HandlerFunc(testHandler.GetCurrentTask))

	// Unknown mat_ token -> 401.
	badReq := testutil.WithHeaders(
		newRequest(http.MethodGet, "/api/tasks/current", nil),
		"Authorization", "Bearer mat_nonexistent_"+uuid.NewString()[:8],
	)
	testutil.Call(t, protected.ServeHTTP, badReq).Want(http.StatusUnauthorized)

	// Valid mul_ PAT -> authenticates as human, rejected with 403 by GetCurrentTask.
	patRaw := "mul_test_current_" + uuid.NewString()[:8]
	if _, err := testHandler.Queries.CreatePersonalAccessToken(context.Background(), db.CreatePersonalAccessTokenParams{
		UserID:      parseUUID(testUserID),
		Name:        "task-current-pat-test",
		TokenHash:   auth.HashToken(patRaw),
		TokenPrefix: patRaw[:12],
	}); err != nil {
		t.Fatalf("CreatePersonalAccessToken: %v", err)
	}
	dbfx.Cleanup(t, `DELETE FROM personal_access_token WHERE token_hash = $1`, auth.HashToken(patRaw))

	patReq := testutil.WithHeaders(
		newRequest(http.MethodGet, "/api/tasks/current", nil),
		"Authorization", "Bearer "+patRaw,
	)
	testutil.Call(t, protected.ServeHTTP, patReq).Want(http.StatusForbidden)
}
