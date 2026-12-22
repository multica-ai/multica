package handler

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestCompactProjectChat_PermissionsAndHandoff(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h, _ := newWorkbenchHandler(t, true)
	off, _ := newWorkbenchHandler(t, false)
	other := createWorkspaceMemberUser(t, "Other member", fmt.Sprintf("compact-%d@example.test", time.Now().UnixNano()))
	rt := dbfx.Runtime(t, "Compact runtime", testutil.Cols{"owner_id": testUserID, "status": "online"})
	lead := dbfx.Agent(t, "Compact Lead", rt, testutil.Cols{"owner_id": testUserID, "visibility": "workspace", "permission_mode": "public_to"})

	var project ProjectResponse
	testutil.Call(t, h.CreateProject, withMemberEvalCtx(t, newRequest(http.MethodPost, "/api/projects", map[string]any{
		"title": "Compact Test", "lead_agent_id": lead,
	}), testUserID)).Want(http.StatusCreated).JSON(&project)
	cleanupCreatedProject(t, project.ID, project.ChatSessionID)

	// Seed a settled exchange and warm provider session on the project chat.
	if project.ChatSessionID == nil || *project.ChatSessionID == "" {
		t.Fatal("expected project chat_session_id")
	}
	sessUUID := parseUUID(*project.ChatSessionID)
	agentUUID := parseUUID(lead)
	rtUUID := parseUUID(rt)
	taskID := dbid.NewV7()
	dbfx.Exec(t, `UPDATE chat_session SET session_id='warm-sess-1', runtime_id=$2 WHERE id=$1`, sessUUID, rtUUID)
	dbfx.Exec(t, `
		INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, chat_session_id, chat_input_task_id, session_id, completed_at, created_at)
		VALUES ($1, $2, $3, 'completed', 1, $4, $1, 'warm-sess-1', now(), now())`,
		taskID, agentUUID, rtUUID, sessUUID,
	)
	dbfx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'user', 'Decided to ship Option B.', $3, 'message', now())`,
		dbid.NewV7(), sessUUID, taskID)
	dbfx.Exec(t, `INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at) VALUES ($1, $2, 'assistant', 'Understood, implementing Option B.', $3, 'message', now() + interval '1 millisecond')`,
		dbid.NewV7(), sessUUID, taskID)

	callCompact := func(handler *Handler, userID string, wantStatus int) CompactProjectChatResponse {
		t.Helper()
		req := withURLParam(withMemberEvalCtx(t, newRequestAs(userID, http.MethodPost, "/api/projects/"+project.ID+"/chat/compact", nil), userID), "id", project.ID)
		resp := testutil.Call(t, handler.CompactProjectChat, req).Want(wantStatus)
		var body CompactProjectChatResponse
		if wantStatus == http.StatusOK {
			resp.JSON(&body)
		}
		return body
	}

	// Feature flag off -> 403; another member -> 403.
	callCompact(off, testUserID, http.StatusForbidden)
	callCompact(h, other, http.StatusForbidden)

	// Owner succeeds -> rotates session and emits canonical divider notice.
	got := callCompact(h, testUserID, http.StatusOK)
	if !got.Compacted || got.AlreadyCompact {
		t.Fatalf("expected compacted=true, got %+v", got)
	}
	if got.NoticeMessage == nil || got.NoticeMessage.MessageKind != protocol.ChatMessageKindProjectNotice || got.NoticeMessage.Content != protocol.ChatContextCompactedNoticeText {
		t.Fatalf("unexpected notice message: %+v", got.NoticeMessage)
	}

	// Simulate rolling summary persisted on the session and verify cold-start
	// handoff combines Rolling Summary + Recent Verbatim while skipping the
	// synthetic divider notice.
	dbfx.Exec(t, `UPDATE chat_session SET rolling_summary='Decisions:\n- Ship Option B for MUL-11913.' WHERE id=$1`, sessUUID)
	cs, err := h.Queries.GetChatSession(t.Context(), sessUUID)
	if err != nil {
		t.Fatal(err)
	}
	handoff := h.buildProjectLeadHandoffPrefix(t.Context(), cs, nil)
	if !strings.Contains(handoff, "[Project Conversation Rolling Summary") ||
		!strings.Contains(handoff, "Ship Option B for MUL-11913.") ||
		!strings.Contains(handoff, "[Recent Conversation — latest turns verbatim]") ||
		!strings.Contains(handoff, "Understood, implementing Option B.") {
		t.Fatalf("unexpected rolling summary handoff:\n%s", handoff)
	}
	if strings.Contains(handoff, protocol.ChatContextCompactedNoticeText) {
		t.Fatalf("handoff must exclude synthetic compaction divider:\n%s", handoff)
	}

	// Verify warm-session isolated check-in update prefix picks up posted briefs.
	checkinTaskID := dbid.NewV7()
	dbfx.Exec(t, `
		INSERT INTO agent_task_queue (id, agent_id, runtime_id, status, priority, chat_session_id, chat_input_task_id, context, completed_at, created_at)
		VALUES ($1, $2, $3, 'completed', 1, $4, $1, '{"project_checkin":true,"isolated_session":true}'::jsonb, now() + interval '2 seconds', now() + interval '2 seconds')`,
		checkinTaskID, agentUUID, rtUUID, sessUUID,
	)
	dbfx.Exec(t, `
		INSERT INTO chat_message (id, chat_session_id, role, content, task_id, message_kind, created_at)
		VALUES ($1, $2, 'assistant', 'Check-in brief: MUL-11913 ready for review.', $3, 'message', now() + interval '2 seconds')`,
		dbid.NewV7(), sessUUID, checkinTaskID,
	)
	checkinPrefix := h.buildProjectIsolatedCheckinPrefix(t.Context(), sessUUID, agentUUID)
	if !strings.Contains(checkinPrefix, "[Recent Project Check-in Updates") ||
		!strings.Contains(checkinPrefix, "MUL-11913 ready for review.") {
		t.Fatalf("unexpected isolated check-in prefix:\n%s", checkinPrefix)
	}

	// Ensure GetLastChatTaskSession sees the completed isolated check-in as excluded.
	if prior, err := h.Queries.GetLastChatTaskSession(t.Context(), db.GetLastChatTaskSessionParams{
		ChatSessionID: sessUUID, AgentID: agentUUID,
	}); err == nil {
		t.Fatalf("expected isolated check-in and pre-rollover tasks excluded from resume, got %q", prior.SessionID.String)
	}
}
