package handler

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// Manual reruns read the exact source row. Follow-ups query historical rows,
// including failures stored before the server could normalize the daemon label.
func TestContentFilterResume(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	const filtered = `HTTP 400 {"error":{"type":"invalid_request_error","code":"content_filter","param":"prompt"}}`
	for _, tc := range []struct {
		name, reason, raw string
		resumable         bool
	}{
		{"legacy", "api_invalid_request", filtered, true},
		{"normalized", "agent_error.provider_content_filter", filtered, true},
		{"parenthesized", "api_invalid_request", "HTTP 400 invalid_request_error (reason: content_filter)", true},
		{"longer value", "api_invalid_request", `HTTP 400 {"type":"invalid_request_error","reason":"content_filter service unavailable"}`, false},
		{"malformed image", "agent_error.unknown", `HTTP 400 {"type":"invalid_request_error","message":"Could not process image"}`, false},
		{"damaged history", "api_invalid_request", filtered + " invalid conversation history", false},
		{"structured Claude refusal", "api_invalid_request", taskfailure.ClaudeModelRefusalMarker + ": " + filtered, false},
		{"independent unsafe label", "codex_resume_oversized", filtered, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if unsafe := service.ResumeUnsafeFailure(tc.reason, tc.raw); unsafe == tc.resumable {
				t.Errorf("manual rerun: unsafe=%v, want resumable=%v", unsafe, tc.resumable)
			}
			issue := dbfx.Issue(t, "content filter resume")
			chat := dbfx.ChatSession(t, agentID)
			doc := createDocForTest(t).ID
			for column, id := range map[string]string{"issue_id": issue, "chat_session_id": chat, "doc_id": doc} {
				dbfx.Task(t, agentID, testutil.Cols{
					column: id, "runtime_id": runtimeID, "session_id": "prior", "status": "failed",
					"failure_reason": tc.reason, "error": tc.raw, "completed_at": testutil.Raw("now()"),
				})
			}
			check := func(scope, session string, err error) {
				t.Helper()
				if !tc.resumable && errors.Is(err, pgx.ErrNoRows) {
					return
				}
				if !tc.resumable || err != nil || session != "prior" {
					t.Errorf("%s session=%q, err=%v, want resumable=%v", scope, session, err, tc.resumable)
				}
			}
			issueRow, err := testHandler.Queries.GetLastTaskSession(ctx, db.GetLastTaskSessionParams{AgentID: parseUUID(agentID), IssueID: parseUUID(issue)})
			check("issue", issueRow.SessionID.String, err)
			chatRow, err := testHandler.Queries.GetLastChatTaskSession(ctx, db.GetLastChatTaskSessionParams{ChatSessionID: parseUUID(chat)})
			check("chat", chatRow.SessionID.String, err)
			docRow, err := testHandler.Queries.GetLastDocTaskSession(ctx, db.GetLastDocTaskSessionParams{AgentID: parseUUID(agentID), DocID: parseUUID(doc)})
			check("doc", docRow.SessionID.String, err)
		})
	}
}

func TestContentFilterLegacy400Report(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID, runtimeID, daemonID := createRuntimeGuardAgent(t, ctx)
	issue := dbfx.Issue(t, "filtered request")
	task := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issue, "runtime_id": runtimeID, "status": "running", "attempt": 1, "max_attempts": 3})
	raw := `HTTP 400 {"error":{"type":"invalid_request_error","code":"content_filter"}}`
	failed, err := testHandler.TaskService.FailTask(ctx, parseUUID(task), raw, "prior", "/review-workdir", "", "api_invalid_request", false, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := failed.FailureReason.String; got != taskfailure.ReasonAgentProviderContentFilter.String() {
		t.Fatalf("stored reason=%q", got)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE parent_task_id=$1", task); n != 0 {
		t.Fatalf("got %d automatic retries", n)
	}
	if id, ok := lastIssueSession(t, agentID, issue); !ok || id != "prior" {
		t.Fatalf("next comment session=%q, found=%v", id, ok)
	}
	dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": issue, "runtime_id": runtimeID, "rerun_of_task_id": task, "force_fresh_session": true,
	})
	claimed := claimTaskForRuntimeGuard(t, runtimeID, daemonID)
	if claimed.PriorSessionID != "prior" {
		t.Fatalf("manual rerun session=%q, want prior", claimed.PriorSessionID)
	}
}
